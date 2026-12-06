package auth_test

import (
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/compdani/lineledger/internal/auth"
)

type screeningTransport func(*http.Request) (*http.Response, error)

func (f screeningTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestPasswordScreeningProductionDefault(t *testing.T) {
	t.Setenv("PWNED_PASSWORDS_URL", "")
	t.Setenv("PWNED_PASSWORDS_ENABLED", "")
	for _, environment := range []string{"", "local", "testing", "production"} {
		t.Setenv("LINELEDGER_ENV", environment)
		if enabled := auth.PasswordScreenerFromEnv() != nil; enabled != (environment == "production") {
			t.Fatalf("environment %q: screening enabled = %v", environment, enabled)
		}
	}
	const custom = "https://provider.example.test/range"
	t.Setenv("PWNED_PASSWORDS_URL", custom)
	if s := auth.PasswordScreenerFromEnv(); s == nil || s.URL != custom {
		t.Fatalf("custom provider was not applied: %+v", s)
	}
	t.Setenv("PWNED_PASSWORDS_ENABLED", "false")
	if s := auth.PasswordScreenerFromEnv(); s != nil {
		t.Fatal("explicit opt-out did not disable screening")
	}
}

func TestPasswordScreeningSendsOnlyPaddedPrefix(t *testing.T) {
	const password = "CompromisedPassword!1"
	sum := sha1.Sum([]byte(password))
	hash := strings.ToUpper(hex.EncodeToString(sum[:]))
	screener := &auth.PasswordScreener{
		URL: "https://provider.example.test/range",
		Client: &http.Client{Transport: screeningTransport(func(r *http.Request) (*http.Response, error) {
			if r.Method != http.MethodGet || r.URL.Path != "/range/"+hash[:5] || r.URL.RawQuery != "" || r.Body != nil {
				t.Fatalf("unexpected provider request %s %s", r.Method, r.URL)
			}
			if r.Header.Get("Add-Padding") != "true" || r.Header.Get("User-Agent") != "pwned-passwords-client" ||
				r.Header.Get("Cookie") != "" || r.Header.Get("Authorization") != "" {
				t.Fatalf("unexpected provider headers %v", r.Header)
			}
			if _, ok := r.Context().Deadline(); !ok {
				t.Fatal("provider request has no deadline")
			}
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(hash[5:] + ":3\n"))}, nil
		})},
	}
	if err := screener.Check(t.Context(), password); !errors.Is(err, auth.ErrCompromisedPassword) {
		t.Fatalf("screening returned %v, want compromised-password error", err)
	}
}

func TestPasswordScreeningRefusesRedirects(t *testing.T) {
	calls := 0
	screener := &auth.PasswordScreener{
		URL: "https://provider.example.test/range",
		Client: &http.Client{Transport: screeningTransport(func(r *http.Request) (*http.Response, error) {
			calls++
			return &http.Response{
				StatusCode: http.StatusFound,
				Header:     http.Header{"Location": {"https://redirect.example.test/range"}},
				Body:       io.NopCloser(strings.NewReader("")),
			}, nil
		})},
	}
	if err := screener.Check(t.Context(), "CompromisedPassword!1"); err != nil || calls != 1 {
		t.Fatalf("redirect screening = %v with %d provider requests", err, calls)
	}
}

func TestNativeOperatorStaffPasswordsAreScreened(t *testing.T) {
	env := newTestEnv(t)
	user := env.createStaff("screened@example.test", true, true)
	operator := env.createSuperuser("screening-op@example.test", "OperatorSuperPass9!")
	token, err := operator.NewAuthToken()
	if err != nil {
		t.Fatal(err)
	}
	const password = "CompromisedPassword!1"
	sum := sha1.Sum([]byte(password))
	suffix := strings.ToUpper(hex.EncodeToString(sum[:]))[5:]
	auth.SetPasswordScreener(&auth.PasswordScreener{
		URL: "https://provider.example.test/range",
		Client: &http.Client{Transport: screeningTransport(func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(suffix + ":1"))}, nil
		})},
	})
	t.Cleanup(func() { auth.SetPasswordScreener(nil) })
	payload := map[string]string{
		"email": "screened-create@example.test", "password": password, "passwordConfirm": password,
	}
	for method, path := range map[string]string{
		http.MethodPost:  "/api/collections/users/records",
		http.MethodPatch: "/api/collections/users/records/" + user.Id,
	} {
		res := env.do(method, path, payload, token)
		expectStatus(t, res, http.StatusBadRequest, "compromised password in operator request")
		if !strings.Contains(string(res.body), auth.CompromisedPasswordMessage) {
			t.Fatalf("%s password screening response = %s", method, res.body)
		}
	}
}

func TestCompromisedPasswordScreening(t *testing.T) {
	password := "CompromisedPassword!1"
	sum := sha1.Sum([]byte(password))
	hash := strings.ToUpper(hex.EncodeToString(sum[:]))
	prefix, suffix := hash[:5], hash[5:]

	var requestedPaths []string
	auth.SetPasswordScreener(&auth.PasswordScreener{
		URL: "https://provider.example.test/range/",
		Client: &http.Client{Transport: screeningTransport(func(r *http.Request) (*http.Response, error) {
			requestedPaths = append(requestedPaths, r.URL.Path)
			body := "0000000000000000000000000000000000A:1\r\n"
			if r.URL.Path == "/range/"+prefix {
				body += suffix + ":42\r\n"
			}
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
		})},
	})
	t.Cleanup(func() { auth.SetPasswordScreener(nil) })

	if err := auth.ValidateNewStaffPassword(t.Context(), password); err == nil || !strings.Contains(err.Error(), "data leak") {
		t.Fatalf("compromised password err = %v, want data-leak error", err)
	}
	if len(requestedPaths) != 1 || requestedPaths[0] != "/range/"+prefix {
		t.Fatalf("range requests = %v, want exactly /range/%s", requestedPaths, prefix)
	}
	for _, path := range requestedPaths {
		if strings.Contains(path, suffix) {
			t.Fatalf("full hash suffix leaked in request path %q", path)
		}
	}

	requestedPaths = nil
	if err := auth.ValidateNewStaffPassword(t.Context(), "UnlistedPassword!9"); err != nil {
		t.Fatalf("unlisted password should pass: %v", err)
	}
}

func TestCompromisedPasswordScreeningFailsOpenAndIsOffWhenUnconfigured(t *testing.T) {
	auth.SetPasswordScreener(nil)
	if err := auth.ValidateNewStaffPassword(t.Context(), "CompromisedPassword!1"); err != nil {
		t.Fatalf("screening must be off when unconfigured: %v", err)
	}

	auth.SetPasswordScreener(&auth.PasswordScreener{
		URL: "https://provider.example.test/range/",
		Client: &http.Client{Transport: screeningTransport(func(r *http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: http.StatusInternalServerError, Body: http.NoBody}, nil
		})},
	})
	t.Cleanup(func() { auth.SetPasswordScreener(nil) })
	if err := auth.ValidateNewStaffPassword(t.Context(), "CompromisedPassword!1"); err != nil {
		t.Fatalf("a provider outage must fail open: %v", err)
	}
}

func TestStaffSignupRejectsCompromisedPassword(t *testing.T) {
	env := newTestEnv(t)
	if err := auth.SetRegistrationsEnabled(env.app, true); err != nil {
		t.Fatal(err)
	}
	password := "CompromisedPassword!1"
	sum := sha1.Sum([]byte(password))
	hash := strings.ToUpper(hex.EncodeToString(sum[:]))
	auth.SetPasswordScreener(&auth.PasswordScreener{
		URL: "https://provider.example.test/range/",
		Client: &http.Client{Transport: screeningTransport(func(r *http.Request) (*http.Response, error) {
			if r.URL.Path != "/range/"+hash[:5] {
				t.Fatalf("signup screening path = %q", r.URL.Path)
			}
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(hash[5:] + ":7\r\n"))}, nil
		})},
	})
	t.Cleanup(func() { auth.SetPasswordScreener(nil) })

	res := env.do(http.MethodPost, "/api/collections/users/records", map[string]any{
		"name": "Leaked Password", "email": "leaked.password@example.test",
		"password": password, "passwordConfirm": password,
		"terms": true,
	}, "")
	expectStatus(t, res, http.StatusBadRequest, "compromised signup password")
	if !strings.Contains(string(res.body), "data leak") {
		t.Fatalf("signup body = %s, want data-leak message", string(res.body))
	}
	if _, err := env.app.FindAuthRecordByEmail(auth.CollectionUsers, "leaked.password@example.test"); err == nil {
		t.Fatal("compromised signup created an account")
	}
}

func TestStaffSignInMintsDistinctSessionTokens(t *testing.T) {
	env := newTestEnv(t)
	staff := env.createStaff("distinct.sessions@example.test", true, true)

	first := env.signInStaff(staff.Email(), testStaffPass, map[string]string{"User-Agent": "First/1.0"})
	second := env.signInStaff(staff.Email(), testStaffPass, map[string]string{"User-Agent": "Second/2.0"})
	if first == second {
		t.Fatal("two sign-ins in the same second returned the same bearer token")
	}
	rows, err := env.app.FindRecordsByFilter(auth.CollectionStaffSessions, "user = {:u}", "", 0, 0, map[string]any{"u": staff.Id})
	if err != nil || len(rows) != 2 {
		t.Fatalf("session rows = %d, err=%v", len(rows), err)
	}
	seen := map[string]bool{}
	for _, row := range rows {
		fingerprint := row.GetString("token_fingerprint")
		if fingerprint == "" || seen[fingerprint] {
			t.Fatalf("session fingerprints = %+v", rows)
		}
		seen[fingerprint] = true
	}
	expectStatus(t, env.do(http.MethodGet, "/api/collections/users/records/"+staff.Id, nil, first), http.StatusOK, "first session")
	expectStatus(t, env.do(http.MethodGet, "/api/collections/users/records/"+staff.Id, nil, second), http.StatusOK, "second session")
}
