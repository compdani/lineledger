package auth_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/compdani/lineledger/internal/auth"
)

func TestTurnstilePolicyConfigurationFailOpenAndHTTPVerifier(t *testing.T) {
	t.Setenv("TURNSTILE_ENABLED", "")
	t.Setenv("TURNSTILE_SITE_KEY", "")
	t.Setenv("PUBLIC_TURNSTILE_SITE_KEY", "1x00000000000000000000AA")
	t.Setenv("TURNSTILE_SECRET_KEY", "1x0000000000000000000000000000000AA")
	policy := auth.TurnstileFromEnv()
	if !policy.Active() || policy.PublicSiteKey() != "1x00000000000000000000AA" {
		t.Fatalf("public-key fallback did not activate Turnstile: %+v", policy)
	}
	t.Setenv("TURNSTILE_ENABLED", "false")
	if auth.TurnstileFromEnv().Active() {
		t.Fatal("TURNSTILE_ENABLED=false must be a hard kill switch")
	}
	t.Setenv("TURNSTILE_ENABLED", "true")
	t.Setenv("TURNSTILE_SECRET_KEY", "")
	if auth.TurnstileFromEnv().Active() {
		t.Fatal("Turnstile without a secret key must stay inert")
	}

	var mu sync.Mutex
	var forms []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		mu.Lock()
		forms = append(forms, r.Form.Encode())
		mu.Unlock()
		switch r.Form.Get("response") {
		case "good":
			_, _ = w.Write([]byte(`{"success":true}`))
		case "slow":
			time.Sleep(150 * time.Millisecond)
			_, _ = w.Write([]byte(`{"success":true}`))
		case "boom":
			w.WriteHeader(http.StatusBadGateway)
		default:
			_, _ = w.Write([]byte(`{"success":false,"error-codes":["invalid-input-response"]}`))
		}
	}))
	defer server.Close()

	policy = &auth.TurnstilePolicy{
		Enabled: true, SiteKey: "site", SecretKey: "secret",
		VerifyURL: server.URL, Timeout: 50 * time.Millisecond,
	}
	if err := policy.VerifyTurnstileToken(context.Background(), "good", "203.0.113.9", false); err != nil {
		t.Fatalf("valid token: %v", err)
	}
	mu.Lock()
	sent := strings.Join(forms, "\n")
	mu.Unlock()
	if !strings.Contains(sent, "secret=secret") || !strings.Contains(sent, "response=good") ||
		!strings.Contains(sent, "remoteip=203.0.113.9") {
		t.Fatalf("siteverify form = %q", sent)
	}
	if err := policy.VerifyTurnstileToken(context.Background(), "", "", false); !errors.Is(err, auth.ErrTurnstileRequired) {
		t.Fatalf("blank token = %v, want ErrTurnstileRequired", err)
	}
	if err := policy.VerifyTurnstileToken(context.Background(), "bad", "", false); err == nil {
		t.Fatal("explicitly rejected token passed")
	}
	if err := policy.VerifyTurnstileToken(context.Background(), "bad", "", true); err == nil {
		t.Fatal("explicit rejection must fail even when fail-open is set")
	}
	if err := policy.VerifyTurnstileToken(context.Background(), "boom", "", true); err != nil {
		t.Fatalf("5xx with fail-open = %v, want pass", err)
	}
	if err := policy.VerifyTurnstileToken(context.Background(), "boom", "", false); err == nil {
		t.Fatal("5xx without fail-open passed")
	}
	if err := policy.VerifyTurnstileToken(context.Background(), "slow", "", true); err != nil {
		t.Fatalf("timeout with fail-open = %v, want pass", err)
	}
	if err := policy.VerifyTurnstileToken(context.Background(), "slow", "", false); err == nil {
		t.Fatal("timeout without fail-open passed")
	}
}

func TestTurnstileGatesLoginAndPasswordResetWithLaravelPolicy(t *testing.T) {
	var failOpenSeen []bool
	policy := &auth.TurnstilePolicy{
		Enabled: true,
		Verify: func(_ context.Context, token, _ string, failOpen bool) error {
			failOpenSeen = append(failOpenSeen, failOpen)
			if token != "valid-turnstile-token" {
				return errors.New("bad token")
			}
			return nil
		},
	}
	env := newTestEnv(t, auth.Options{Turnstile: policy})
	staff := env.createStaff("turnstile.staff@example.test", true, true)

	// Login: missing and rejected tokens are refused before the password check;
	// a valid token still has to pass the password and email MFA.
	expectStatus(t, env.do(http.MethodPost, "/api/collections/users/auth-with-password", map[string]any{
		"identity": staff.Email(), "password": testStaffPass,
	}, ""), http.StatusBadRequest, "login without Turnstile token")
	expectStatus(t, env.do(http.MethodPost, "/api/collections/users/auth-with-password", map[string]any{
		"identity": staff.Email(), "password": testStaffPass, "turnstileToken": "wrong",
	}, ""), http.StatusBadRequest, "login with rejected Turnstile token")
	res := env.do(http.MethodPost, "/api/collections/users/auth-with-password", map[string]any{
		"identity": staff.Email(), "password": testStaffPass, "turnstileToken": "valid-turnstile-token",
	}, "")
	expectStatus(t, res, http.StatusUnauthorized, "login with valid Turnstile token")
	if mfa, _ := res.json(t)["mfaId"].(string); mfa == "" {
		t.Fatalf("valid Turnstile login did not reach the password/MFA check: %s", res.body)
	}

	// Password reset: missing token is refused before the email lookup, so an
	// unknown address cannot become an existence oracle, and the configured
	// token sends the mail.
	env.mailer.Reset()
	expectStatus(t, env.do(http.MethodPost, "/api/collections/users/request-password-reset", map[string]any{
		"email": "missing.account@example.test",
	}, ""), http.StatusBadRequest, "unknown address without Turnstile token")
	expectStatus(t, env.do(http.MethodPost, "/api/collections/users/request-password-reset", map[string]any{
		"email": staff.Email(),
	}, ""), http.StatusBadRequest, "password reset without Turnstile token")
	expectStatus(t, env.do(http.MethodPost, "/api/collections/users/request-password-reset", map[string]any{
		"email": staff.Email(), "cf-turnstile-response": "valid-turnstile-token",
	}, ""), http.StatusNoContent, "password reset with Turnstile token")
	env.waitForMail(staff.Email(), 3*time.Second)

	// The collection's ID and a trailing slash are the same form.
	users, err := env.app.FindCollectionByNameOrId("users")
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/api/collections/" + users.Id + "/request-password-reset", "/api/collections/users/request-password-reset/"} {
		before := len(failOpenSeen)
		res := env.do(http.MethodPost, path, map[string]any{"email": staff.Email(), "turnstileToken": "wrong"}, "")
		if res.status == http.StatusNoContent || len(failOpenSeen) == before && res.status != http.StatusNotFound {
			t.Fatalf("%s skipped the challenge: %d", path, res.status)
		}
	}
	// Login and reset fail open; registration is covered above and fails closed.
	if len(failOpenSeen) < 3 {
		t.Fatalf("verifier calls = %v, want login and password-reset attempts", failOpenSeen)
	}
	for _, open := range failOpenSeen {
		if !open {
			t.Fatalf("fail-open decisions = %v, want login and password reset true", failOpenSeen)
		}
	}
}

// Signing up from an invitation is a registration: it is checked and fails
// closed.
func TestTurnstileGatesInvitationRegistration(t *testing.T) {
	calls := 0
	policy := &auth.TurnstilePolicy{Enabled: true, Verify: func(_ context.Context, token, _ string, failOpen bool) error {
		calls++
		if failOpen {
			t.Error("invitation registration must fail closed")
		}
		return errors.New("bad token")
	}}
	env := newTestEnv(t, auth.Options{Turnstile: policy})
	if err := auth.SetRegistrationsEnabled(env.app, true); err != nil {
		t.Fatal(err)
	}
	path := "/api/lineledger/invitations/sometoken/register"
	expectStatus(t, env.do(http.MethodPost, path, map[string]any{"name": "A"}, ""), http.StatusBadRequest, "no token")
	expectStatus(t, env.do(http.MethodPost, path, map[string]any{"name": "A", "turnstileToken": "x"}, ""), http.StatusBadRequest, "bad token")
	if calls != 1 {
		t.Fatalf("verifier calls = %d, want 1", calls)
	}
}
