package auth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
)

// TurnstileForm names one public form protected by Cloudflare Turnstile.
// Laravel's config/turnstile.php protects exactly registration (fail closed),
// staff login and the password-reset link request (both fail open).
type TurnstileForm string

const (
	TurnstileRegister      TurnstileForm = "register"
	TurnstileLogin         TurnstileForm = "login"
	TurnstilePasswordReset TurnstileForm = "password-reset"
)

const (
	TurnstileResponseField = "cf-turnstile-response"
	DefaultTurnstileURL    = "https://challenges.cloudflare.com/turnstile/v0/siteverify"
)

var (
	ErrTurnstileRequired = errors.New("human verification challenge is required")
	ErrTurnstileFailed   = errors.New("human verification challenge failed")
)

// TurnstileVerifier checks one widget token. failOpen only applies when the
// verifier cannot get an answer (timeout, connection error, 5xx); an explicit
// rejection always fails. Tests inject this function; production leaves it nil
// and uses VerifyTurnstileToken.
type TurnstileVerifier func(ctx context.Context, token, remoteIP string, failOpen bool) error

// TurnstilePolicy mirrors config/turnstile.php. A zero value is inert, so an
// install that never configures the keys behaves exactly as before.
type TurnstilePolicy struct {
	Enabled   bool
	SiteKey   string
	SecretKey string
	VerifyURL string
	Timeout   time.Duration
	Verify    TurnstileVerifier
}

// TurnstileFromEnv reads Laravel's environment names. The published site key
// falls back to PUBLIC_TURNSTILE_SITE_KEY, matching Laravel's alias.
func TurnstileFromEnv() *TurnstilePolicy {
	enabled := envBoolDefault("TURNSTILE_ENABLED", true)
	site := strings.TrimSpace(os.Getenv("TURNSTILE_SITE_KEY"))
	if site == "" {
		site = strings.TrimSpace(os.Getenv("PUBLIC_TURNSTILE_SITE_KEY"))
	}
	secret := strings.TrimSpace(os.Getenv("TURNSTILE_SECRET_KEY"))
	verifyURL := strings.TrimSpace(os.Getenv("TURNSTILE_VERIFY_URL"))
	if verifyURL == "" {
		verifyURL = DefaultTurnstileURL
	}
	timeout := 5 * time.Second
	if raw := strings.TrimSpace(os.Getenv("TURNSTILE_TIMEOUT")); raw != "" {
		if seconds, err := strconv.Atoi(raw); err == nil && seconds > 0 && seconds <= 60 {
			timeout = time.Duration(seconds) * time.Second
		}
	}
	return &TurnstilePolicy{
		Enabled:   enabled && site != "" && secret != "",
		SiteKey:   site,
		SecretKey: secret,
		VerifyURL: verifyURL,
		Timeout:   timeout,
	}
}

func envBoolDefault(key string, fallback bool) bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(key))) {
	case "":
		return fallback
	case "1", "true", "yes", "on":
		return true
	case "0", "false", "no", "off":
		return false
	default:
		return fallback
	}
}

// Active reports whether the widget and server verification are both on.
func (p *TurnstilePolicy) Active() bool {
	if p == nil || !p.Enabled {
		return false
	}
	if p.Verify != nil {
		return true
	}
	return strings.TrimSpace(p.SecretKey) != ""
}

// PublicSiteKey is the browser-visible key, empty while Turnstile is off.
func (p *TurnstilePolicy) PublicSiteKey() string {
	if !p.Active() {
		return ""
	}
	return p.SiteKey
}

func (p *TurnstilePolicy) failOpen(form TurnstileForm) bool {
	switch form {
	case TurnstileLogin, TurnstilePasswordReset:
		return true
	default:
		// Registration fails closed: blocking fake signups is the point.
		return false
	}
}

// Check verifies the token on one request. It is inert when Turnstile is not
// configured. Callers run it before opening any write transaction.
func (p *TurnstilePolicy) Check(ctx context.Context, form TurnstileForm, e *core.RequestEvent) error {
	if !p.Active() {
		return nil
	}
	token := turnstileToken(e)
	if token == "" {
		return ErrTurnstileRequired
	}
	verify := p.Verify
	if verify == nil {
		verify = p.VerifyTurnstileToken
	}
	if err := verify(ctx, token, e.RealIP(), p.failOpen(form)); err != nil {
		return fmt.Errorf("%w: %v", ErrTurnstileFailed, err)
	}
	return nil
}

// FormMiddleware checks the invitation signup form. The registration
// rate limiter runs first so failed challenges count as attempts.
func (p *TurnstilePolicy) FormMiddleware(e *core.RequestEvent) error {
	if e == nil || e.Request == nil || e.Request.Method != http.MethodPost {
		return e.Next()
	}
	parts := strings.Split(strings.Trim(e.Request.URL.Path, "/"), "/")
	if len(parts) == 5 && parts[0] == "api" && parts[1] == "lineledger" && parts[2] == "invitations" && parts[4] == "register" {
		if err := p.Check(e.Request.Context(), TurnstileRegister, e); err != nil {
			return e.BadRequestError("Verification challenge failed.", nil)
		}
	}
	return e.Next()
}

// VerifyTurnstileToken is the production verifier: a form POST to Cloudflare's
// siteverify endpoint under a bounded timeout. A transport failure or 5xx is
// the only case that can fail open; a token Cloudflare rejects always fails.
func (p *TurnstilePolicy) VerifyTurnstileToken(ctx context.Context, token, remoteIP string, failOpen bool) error {
	if p == nil || strings.TrimSpace(token) == "" {
		return ErrTurnstileRequired
	}
	timeout := p.Timeout
	if timeout <= 0 || timeout > 60*time.Second {
		timeout = 5 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	form := url.Values{
		"secret":   {p.SecretKey},
		"response": {token},
	}
	if strings.TrimSpace(remoteIP) != "" {
		form.Set("remoteip", strings.TrimSpace(remoteIP))
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.VerifyURL, strings.NewReader(form.Encode()))
	if err != nil {
		return turnstileUnavailable(err, failOpen)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	client := &http.Client{Timeout: timeout}
	response, err := client.Do(req)
	if err != nil {
		return turnstileUnavailable(err, failOpen)
	}
	defer response.Body.Close()

	if response.StatusCode >= 500 {
		return turnstileUnavailable(fmt.Errorf("siteverify status %d", response.StatusCode), failOpen)
	}
	var result struct {
		Success bool `json:"success"`
	}
	if err := json.NewDecoder(response.Body).Decode(&result); err != nil {
		return fmt.Errorf("%w: invalid siteverify response", ErrTurnstileFailed)
	}
	if !result.Success {
		return ErrTurnstileFailed
	}
	return nil
}

func turnstileUnavailable(err error, failOpen bool) error {
	if failOpen {
		return nil
	}
	return fmt.Errorf("%w: %v", ErrTurnstileFailed, err)
}

func turnstileToken(e *core.RequestEvent) string {
	if e == nil || e.Request == nil {
		return ""
	}
	info, err := e.RequestInfo()
	if err != nil {
		return ""
	}
	for _, key := range []string{"turnstileToken", TurnstileResponseField} {
		if raw, ok := info.Body[key].(string); ok && strings.TrimSpace(raw) != "" {
			return strings.TrimSpace(raw)
		}
	}
	return ""
}
