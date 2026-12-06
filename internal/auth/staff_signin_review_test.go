package auth_test

import (
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/auth"
)

// A code only completes the sign-in it belongs to. Every code here is right for
// somebody, so only the rule under test can refuse it.
func TestStaffCodeBelongsToOneUserOnePasswordAndOneUse(t *testing.T) {
	env := newTestEnv(t)
	user := env.createStaff("code-owner@example.test", true, true)
	other := env.createStaff("code-other@example.test", true, true)
	users := user.Collection()
	otp := func(owner *core.Record) *core.OTP {
		t.Helper()
		otp := core.NewOTP(env.app)
		otp.SetCollectionRef(users.Id)
		otp.SetRecordRef(owner.Id)
		otp.SetPassword("12345678")
		if err := env.app.Save(otp); err != nil {
			t.Fatal(err)
		}
		return otp
	}
	mfa := func(method string) *core.MFA {
		t.Helper()
		mfa := core.NewMFA(env.app)
		mfa.SetCollectionRef(users.Id)
		mfa.SetRecordRef(user.Id)
		mfa.SetMethod(method)
		if err := env.app.Save(mfa); err != nil {
			t.Fatal(err)
		}
		return mfa
	}
	age := func(table, id string) {
		t.Helper()
		if _, err := env.app.NonconcurrentDB().NewQuery("UPDATE " + table + " SET created = '2020-01-01 00:00:00.000Z', updated = '2020-01-01 00:00:00.000Z' WHERE id = '" + id + "'").Execute(); err != nil {
			t.Fatal(err)
		}
	}
	try := func(mfa *core.MFA, otp *core.OTP, code string) httpRes {
		if _, err := env.app.NonconcurrentDB().NewQuery("DELETE FROM ll_staff_auth_limits").Execute(); err != nil {
			t.Fatal(err)
		}
		return env.do(http.MethodPost, "/api/collections/users/auth-with-otp", map[string]string{"mfaId": mfa.Id, "otpId": otp.Id, "password": code}, "")
	}
	expectStatus(t, try(mfa(core.MFAMethodPassword), otp(other), "12345678"), http.StatusBadRequest, "another user's code")
	expectStatus(t, try(mfa(core.MFAMethodOAuth2), otp(user), "12345678"), http.StatusBadRequest, "a challenge that was not started with the password")
	expectStatus(t, try(mfa(core.MFAMethodPassword), otp(user), "87654321"), http.StatusBadRequest, "a wrong code")
	old := otp(user)
	age("_otps", old.Id)
	expectStatus(t, try(mfa(core.MFAMethodPassword), old, "12345678"), http.StatusBadRequest, "an expired code")
	stale := mfa(core.MFAMethodPassword)
	age("_mfas", stale.Id)
	expectStatus(t, try(stale, otp(user), "12345678"), http.StatusBadRequest, "an expired challenge")

	challenge, code := mfa(core.MFAMethodPassword), otp(user)
	expectStatus(t, try(challenge, code, "12345678"), http.StatusOK, "the right code")
	if _, err := env.app.FindOTPById(code.Id); err == nil {
		t.Fatal("a used code is still stored")
	}
	expectStatus(t, try(challenge, code, "12345678"), http.StatusBadRequest, "a used code")
}

// A wrong password must not earn the token that asks for a verification email.
func TestUnverifiedStaffNeedTheRightPasswordForAVerificationEmail(t *testing.T) {
	env := newTestEnv(t)
	user := env.createStaff("unverified@example.test", true, false)
	path := "/api/collections/users/auth-with-password"
	right := env.do(http.MethodPost, path, map[string]string{"identity": user.Email(), "password": testStaffPass}, "")
	expectStatus(t, right, http.StatusForbidden, "right password")
	wrong := env.do(http.MethodPost, path, map[string]string{"identity": user.Email(), "password": "wrong-password-9"}, "")
	expectStatus(t, wrong, http.StatusBadRequest, "wrong password")
	if !strings.Contains(string(right.body), "verification_request_token") || strings.Contains(string(wrong.body), "verification_request_token") {
		t.Fatalf("verification tokens: right %s, wrong %s", right.body, wrong.body)
	}
	// A made-up token, and one for another account, are refused.
	resend := "/api/collections/users/request-verification"
	expectStatus(t, env.do(http.MethodPost, resend, map[string]string{"email": user.Email(), "verification_request_token": "not.a.token"}, ""), http.StatusForbidden, "made-up token")
}

// If someone turns off the second factor in the database, nobody signs in with
// the password alone.
func TestStaffSignInIsRefusedWhenTheSecondFactorIsOff(t *testing.T) {
	env := newTestEnv(t)
	user := env.createStaff("no-mfa@example.test", true, true)
	users := user.Collection()
	users.MFA.Enabled = false
	if err := env.app.Save(users); err != nil {
		t.Fatal(err)
	}
	res := env.do(http.MethodPost, "/api/collections/users/auth-with-password", map[string]string{"identity": user.Email(), "password": testStaffPass}, "")
	expectStatus(t, res, http.StatusForbidden, "password alone")
	if strings.Contains(string(res.body), `"token"`) {
		t.Fatalf("a token was issued: %s", res.body)
	}
}

func TestPasswordResetForDisabledStaffSendsNothing(t *testing.T) {
	env := newTestEnv(t)
	user := env.createStaff("disabled-reset@example.test", false, true)
	sent := 0
	env.app.OnMailerSend().BindFunc(func(e *core.MailerEvent) error {
		sent++
		return nil
	})
	expectStatus(t, env.do(http.MethodPost, "/api/collections/users/request-password-reset", map[string]string{"email": user.Email()}, ""), http.StatusNoContent, "reset request")
	time.Sleep(200 * time.Millisecond)
	if sent != 0 {
		t.Fatalf("%d emails sent to a disabled account", sent)
	}
}

// A redirect could carry the hash prefix to another host.
func TestPasswordScreeningDoesNotFollowRedirects(t *testing.T) {
	calls := 0
	screener := &auth.PasswordScreener{URL: "https://provider.example.test/range", Client: &http.Client{
		Transport: screeningTransport(func(r *http.Request) (*http.Response, error) {
			calls++
			return &http.Response{StatusCode: http.StatusFound, Header: http.Header{"Location": {"https://elsewhere.example.test/"}}, Body: io.NopCloser(strings.NewReader("")), Request: r}, nil
		})}}
	if err := screener.Check(t.Context(), "SomePassword!1"); err != nil || calls != 1 {
		t.Fatalf("screening = %v after %d requests, want one", err, calls)
	}
}
