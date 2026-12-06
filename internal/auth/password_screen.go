package auth

import (
	"bufio"
	"context"
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

// ErrCompromisedPassword means the password appears in a known data breach.
var ErrCompromisedPassword = errors.New("password appears in a data leak")

// CompromisedPasswordMessage mirrors Laravel's uncompromised() validation text.
const CompromisedPasswordMessage = "The password has appeared in a data leak. Please choose a different password."

const (
	defaultPwnedRangeURL = "https://api.pwnedpasswords.com/range/"
	pwnedRequestTimeout  = 3 * time.Second
	pwnedMaxResponse     = 1 << 20
)

// PasswordScreener performs Laravel's uncompromised() k-anonymity check: only
// the first five characters of the SHA-1 hash leave the process. It is disabled
// by default outside production, where Laravel omits uncompromised screening.
// Network or provider failures fail open,
// as Laravel's rule does, so a screening outage can never lock people out.
type PasswordScreener struct {
	URL    string
	Client *http.Client
}

var configuredPasswordScreener atomic.Pointer[PasswordScreener]

// PasswordScreenerFromEnv defaults to screening in production. A configured
// URL or explicit opt-in can enable it elsewhere. An explicit opt-out wins.
func PasswordScreenerFromEnv() *PasswordScreener {
	rawURL := strings.TrimSpace(os.Getenv("PWNED_PASSWORDS_URL"))
	production := strings.EqualFold(strings.TrimSpace(os.Getenv("LINELEDGER_ENV")), "production")
	if !envBoolDefault("PWNED_PASSWORDS_ENABLED", production || rawURL != "") {
		return nil
	}
	if rawURL == "" {
		rawURL = defaultPwnedRangeURL
	}
	return &PasswordScreener{URL: rawURL, Client: &http.Client{}}
}

// SetPasswordScreener installs the process screener. Nil disables screening.
func SetPasswordScreener(s *PasswordScreener) {
	configuredPasswordScreener.Store(s)
}

// PasswordScreenerEnabled reports whether a screener is configured.
func PasswordScreenerEnabled() bool {
	return configuredPasswordScreener.Load() != nil
}

// Check returns ErrCompromisedPassword when the provider lists the password's
// suffix. Any transport or format problem is treated as not compromised.
func (s *PasswordScreener) Check(ctx context.Context, password string) error {
	if s == nil || strings.TrimSpace(s.URL) == "" || password == "" {
		return nil
	}
	sum := sha1.Sum([]byte(password))
	hash := strings.ToUpper(hex.EncodeToString(sum[:]))
	prefix, suffix := hash[:5], hash[5:]

	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, pwnedRequestTimeout)
	defer cancel()
	endpoint, err := url.Parse(s.URL)
	if err != nil || endpoint.User != nil || endpoint.RawQuery != "" || endpoint.Fragment != "" ||
		(endpoint.Scheme != "https" && endpoint.Scheme != "http") || endpoint.Host == "" {
		return nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint.JoinPath(prefix).String(), nil)
	if err != nil {
		return nil
	}
	req.Header.Set("Add-Padding", "true")
	req.Header.Set("User-Agent", "pwned-passwords-client")
	client := http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	if s.Client != nil {
		client.Transport = s.Client.Transport
	}
	res, err := client.Do(req)
	if err != nil {
		return nil
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil
	}

	scanner := bufio.NewScanner(io.LimitReader(res.Body, pwnedMaxResponse))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		stored, countText, ok := strings.Cut(line, ":")
		if !ok || !strings.EqualFold(strings.TrimSpace(stored), suffix) {
			continue
		}
		count, err := strconv.ParseInt(strings.TrimSpace(countText), 10, 64)
		if err == nil && count > 0 {
			return ErrCompromisedPassword
		}
	}
	return nil
}

// ValidateNewStaffPassword enforces the staff password policy and, when
// configured, the compromised-password screen. Callers map the error to their
// own response shape.
func ValidateNewStaffPassword(ctx context.Context, password string) error {
	if err := ValidateStaffPassword(password); err != nil {
		return err
	}
	if screener := configuredPasswordScreener.Load(); screener != nil {
		return screener.Check(ctx, password)
	}
	return nil
}
