package auth_test

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/pocketbase/core"

	"github.com/compdani/lineledger/internal/auth"
)

const (
	hostedClient   = "crm-app"
	hostedRedirect = "https://crm.example.test/callback"
	hostedVerifier = "hosted-sign-in-pkce-verifier-for-juniper-tally-tests"
	hostedLogin    = "/api/collections/users/oauth2-server/authorize"
)

func enableHostedSignIn(t *testing.T, env *testEnv) {
	t.Helper()
	users, err := env.app.FindCollectionByNameOrId(auth.CollectionUsers)
	if err != nil {
		t.Fatal(err)
	}
	users.OAuth2Server.Enabled = true
	users.OAuth2Server.Clients = []core.OAuth2ServerClient{{
		Id: hostedClient, Name: "CRM", Public: true, RedirectURIs: []string{hostedRedirect},
	}}
	if err := env.app.Save(users); err != nil {
		t.Fatal(err)
	}
}

func hostedForm(email, password string) url.Values {
	challenge := sha256.Sum256([]byte(hostedVerifier))
	return url.Values{
		"client_id": {hostedClient}, "response_type": {"code"}, "redirect_uri": {hostedRedirect},
		"state": {"hosted-state"}, "scope": {"openid email"},
		"code_challenge": {base64.RawURLEncoding.EncodeToString(challenge[:])}, "code_challenge_method": {"S256"},
		"identity": {email}, "password": {password},
	}
}

func (e *testEnv) hostedPost(form url.Values) *httptest.ResponseRecorder {
	e.t.Helper()
	req := httptest.NewRequest(http.MethodPost, testAppURL+hostedLogin, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", testAppURL)
	req.RemoteAddr = "198.51.100.10:12345"
	rec := httptest.NewRecorder()
	e.mux.ServeHTTP(rec, req)
	return rec
}

func hostedField(t *testing.T, res *httptest.ResponseRecorder, field string) string {
	t.Helper()
	match := regexp.MustCompile(`name="` + regexp.QuoteMeta(field) + `" value="([^"]+)"`).FindStringSubmatch(res.Body.String())
	if len(match) != 2 {
		t.Fatalf("no %s on the hosted page: %d %s", field, res.Code, res.Body)
	}
	return html.UnescapeString(match[1])
}

func TestHostedSignInNeedsBothStaffFactors(t *testing.T) {
	env := newTestEnv(t)
	enableHostedSignIn(t, env)
	user := env.createStaff("hosted@example.test", true, true)

	form := hostedForm(user.Email(), testStaffPass)
	first := env.hostedPost(form)
	if first.Code != http.StatusUnauthorized || first.Header().Get("Location") != "" {
		t.Fatalf("password alone on the hosted page = %d %s", first.Code, first.Body)
	}
	form.Set("mfaId", hostedField(t, first, "mfaId"))
	form.Set("mfaToken", hostedField(t, first, "mfaToken"))

	otpID := env.requestOTP(auth.CollectionUsers, user.Email())
	code := extractOTP(t, env.waitForMail(user.Email(), 3*time.Second))
	form.Set("action", "otp")
	form.Set("otpId", otpID)
	form.Set("password", code)
	done := env.hostedPost(form)
	if done.Code != http.StatusSeeOther {
		t.Fatalf("hosted code step = %d %s", done.Code, done.Body)
	}
	location, err := url.Parse(done.Header().Get("Location"))
	if err != nil || location.Query().Get("code") == "" {
		t.Fatalf("hosted sign-in redirect = %q", done.Header().Get("Location"))
	}

	exchange := env.doWithHeaders(http.MethodPost, "/api/collections/users/oauth2-server/token", url.Values{
		"client_id": {hostedClient}, "grant_type": {"authorization_code"}, "code": {location.Query().Get("code")},
		"redirect_uri": {hostedRedirect}, "code_verifier": {hostedVerifier},
	}.Encode(), "", map[string]string{"Content-Type": "application/x-www-form-urlencoded"})
	expectStatus(t, exchange, http.StatusOK, "token exchange")
	var sessions int
	if err := env.app.DB().NewQuery("SELECT COUNT(*) FROM staff_sessions").Row(&sessions); err != nil || sessions != 0 {
		t.Fatalf("hosted sign-in left %d staff session rows (%v)", sessions, err)
	}
	access, _ := exchange.json(t)["access_token"].(string)
	info := env.do(http.MethodGet, "/api/collections/users/oauth2-server/userinfo", nil, "Bearer "+access)
	expectStatus(t, info, http.StatusOK, "userinfo")
	if info.json(t)["email"] != user.Email() {
		t.Fatalf("userinfo = %s", info.body)
	}
}

func TestHostedSignInWorksWhenTheLoginChallengeIsOn(t *testing.T) {
	env := newTestEnv(t, auth.Options{Turnstile: &auth.TurnstilePolicy{
		Enabled: true,
		Verify: func(context.Context, string, string, bool) error {
			return errors.New("no challenge in this test")
		},
	}})
	enableHostedSignIn(t, env)
	user := env.createStaff("hosted-turnstile@example.test", true, true)
	expectStatus(t, env.do(http.MethodPost, "/api/collections/users/auth-with-password",
		map[string]any{"identity": user.Email(), "password": testStaffPass}, ""), http.StatusBadRequest, "API without the challenge")
	if res := env.hostedPost(hostedForm(user.Email(), testStaffPass)); res.Code != http.StatusUnauthorized ||
		!strings.Contains(res.Body.String(), `name="mfaId"`) {
		t.Fatalf("hosted password step with the challenge on = %d %s", res.Code, res.Body)
	}
}

func TestHostedSignInKeepsTheStaffPasswordLimit(t *testing.T) {
	env := newTestEnv(t)
	enableHostedSignIn(t, env)
	user := env.createStaff("hosted-limit@example.test", true, true)
	for i := 0; i < 5; i++ {
		if res := env.hostedPost(hostedForm(user.Email(), "wrong-password-9")); res.Code != http.StatusBadRequest {
			t.Fatalf("wrong password %d on the hosted page = %d %s", i, res.Code, res.Body)
		}
	}
	if res := env.hostedPost(hostedForm(user.Email(), testStaffPass)); res.Code != http.StatusTooManyRequests {
		t.Fatalf("sixth hosted attempt = %d, want the staff per-address limit", res.Code)
	}
	// The hosted page and the API share one budget.
	expectStatus(t, env.do(http.MethodPost, "/api/collections/users/auth-with-password",
		map[string]any{"identity": user.Email(), "password": testStaffPass}, ""), http.StatusTooManyRequests, "API after hosted attempts")
}
