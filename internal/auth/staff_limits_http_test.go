package auth_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/compdani/lineledger/internal/auth"
)

func TestStaffPasswordLimitsCountNormalizedEmailAndTrustedIP(t *testing.T) {
	env := newTestEnv(t)
	user := env.createStaff("rate-check@example.test", true, true)
	users := user.Collection()
	try := func(collection, email, ip string) httpRes {
		return env.doWithHeaders(http.MethodPost, "/api/collections/"+collection+"/auth-with-password",
			map[string]any{"Identity": email, "password": "wrong-password-9"}, "",
			map[string]string{"X-Forwarded-For": "192.0.2.90, " + ip})
	}
	for _, email := range []string{user.Email(), "missing@example.test"} {
		var last httpRes
		for i := 0; i < 5; i++ {
			last = try("users", email, "192.0.2.10")
			expectStatus(t, last, http.StatusBadRequest, "first client has five attempts")
		}
		first := try(users.Id, strings.ToUpper(email), "192.0.2.10")
		expectStatus(t, first, http.StatusTooManyRequests, "first client has exhausted the normalized mailbox budget")
		if first.header.Get("Retry-After") == "" {
			t.Fatal("missing Retry-After header")
		}
		for i := 0; i < 5; i++ {
			last = try(users.Id, email, "192.0.2.11")
			expectStatus(t, last, http.StatusBadRequest, "another client still has five attempts")
		}
		last = try("users", email, "192.0.2.12")
		expectStatus(t, last, http.StatusTooManyRequests, "ten attempts across clients exhaust the mailbox budget")
		if string(last.body) != string(first.body) {
			t.Fatal("per-address and combined limits respond differently")
		}
	}
	expectStatus(t, try("users", "another@example.test", "192.0.2.10"), http.StatusBadRequest, "another mailbox has independent budgets")
}

func TestStaffOTPBudgetSurvivesNewPasswordChallengesAndCodes(t *testing.T) {
	env := newTestEnv(t)
	user := env.createStaff("pending@example.test", true, true)
	mfaID := env.startStaffPasswordMFA(user.Email(), testStaffPass)
	verify := func(collection, mfa, otp string, n int) httpRes {
		return env.doWithHeaders(http.MethodPost, "/api/collections/"+collection+"/auth-with-otp",
			map[string]string{"mfaId": mfa, "otpId": otp, "password": "11111111"}, "",
			map[string]string{"X-Forwarded-For": fmt.Sprintf("192.0.2.%d", n+10)})
	}
	for i := range 5 {
		// The attempt counts even when the OTP is invalid or expired.
		expectStatus(t, verify("users", mfaID, "invalidotpxxxxx", i), http.StatusBadRequest, "first five OTP attempts")
	}
	failed, err := env.app.FindRecordsByFilter("security_events", "event = 'two_factor_failed' && user = {:user}", "", 0, 0, map[string]any{"user": user.Id})
	if err != nil || len(failed) != 5 || failed[0].GetString("attempted_email") != user.Email() {
		t.Fatalf("wrong codes in the security log = %d, %v; want 5", len(failed), err)
	}
	restarted := env.startStaffPasswordMFA(user.Email(), testStaffPass)
	newOTP := env.requestOTP("users", user.Email())
	env.waitForMail(user.Email(), 3*time.Second)
	expectStatus(t, verify(user.Collection().Id, restarted, newOTP, 6), http.StatusTooManyRequests, "new challenge and OTP don't restore the account budget")
	expectStatus(t, verify("users", "", newOTP, 7), http.StatusBadRequest, "OTP without password challenge")

	super := env.createSuperuser("staff-limit-operator@example.test", "OperatorSuperPass9!")
	token, err := super.NewAuthToken()
	if err != nil {
		t.Fatal(err)
	}
	expectStatus(t, env.do(http.MethodPost, "/api/collections/users/impersonate/"+user.Id, map[string]any{}, token),
		http.StatusForbidden, "operator cannot use impersonation to mint a staff token")
}

func TestStaffRegistrationLimitSharedAcrossInvitationsAndNativeAliases(t *testing.T) {
	env := newTestEnv(t)
	if err := auth.SetRegistrationsEnabled(env.app, true); err != nil {
		t.Fatal(err)
	}
	users, err := env.app.FindCachedCollectionByNameOrId("users")
	if err != nil {
		t.Fatal(err)
	}
	native := "/api/collections/users/records"
	alias := "/api/collections/" + users.Id + "/records"
	invite := "/api/lineledger/invitations/invalid-token/register"
	for _, path := range []string{native, invite, alias, invite, native} {
		result := env.do(http.MethodPost, path, "{", "")
		if result.status == http.StatusTooManyRequests || result.status >= 500 {
			t.Fatalf("registration at %s returned %d before five attempts", path, result.status)
		}
	}
	expectStatus(t, env.do(http.MethodPost, invite, "{", ""), http.StatusTooManyRequests, "invitation signup limited")
	expectStatus(t, env.do(http.MethodPost, alias, "{", ""), http.StatusTooManyRequests, "collection id alias limited")
	expectStatus(t, env.doWithHeaders(http.MethodPost, native, "{", "", map[string]string{"X-Forwarded-For": "192.0.2.1"}),
		http.StatusBadRequest, "a different client can still attempt registration")
}

func (env *testEnv) verificationRequestToken(email string) string {
	env.t.Helper()
	res := env.do(http.MethodPost, "/api/collections/users/auth-with-password",
		map[string]string{"identity": email, "password": testStaffPass}, "")
	expectStatus(env.t, res, http.StatusForbidden, "staff verification continuation")
	data, _ := res.json(env.t)["data"].(map[string]any)
	token, _ := data["verification_request_token"].(string)
	if token == "" {
		env.t.Fatalf("no email verification continuation received: %s", res.body)
	}
	return token
}

func TestStaffMailboxLimitsDoNotRevealAccountExistence(t *testing.T) {
	env := newTestEnv(t)
	user := env.createStaff("mail-limits@example.test", true, false)
	for _, email := range []string{user.Email(), "absent@example.test"} {
		payload := map[string]string{"email": email}
		expectStatus(t, env.do(http.MethodPost, "/api/collections/users/request-verification", payload, ""),
			http.StatusForbidden, "verification resend requires proof for any mailbox")
		expectStatus(t, env.do(http.MethodPost, "/api/collections/users/request-password-reset", payload, ""),
			http.StatusNoContent, "first password reset request")
		payload["email"] = strings.ToUpper(email)
		expectStatus(t, env.do(http.MethodPost, "/api/collections/users/request-password-reset", payload, ""),
			http.StatusTooManyRequests, "normalized password reset cooldown")
	}
	env.waitForMail(user.Email(), 3*time.Second)
}

func TestStaffVerificationResendTokenOnlyAuthorizesItsOwnMailbox(t *testing.T) {
	env := newTestEnv(t)
	user := env.createStaff("resend-limit@example.test", true, false)
	other := env.createStaff("different-mailbox@example.test", true, false)
	token := env.verificationRequestToken(user.Email())
	path := "/api/collections/" + user.Collection().Id + "/request-verification"
	payload := map[string]string{"email": other.Email(), "verification_request_token": token}
	expectStatus(t, env.do(http.MethodPost, path, payload, ""), http.StatusForbidden, "continuation for a different mailbox")
	expectStatus(t, env.do(http.MethodGet, "/api/collections/users/records/"+user.Id, nil, token),
		http.StatusUnauthorized, "verification continuation is not a native staff token")
	payload["email"] = user.Email()
	for range 6 {
		expectStatus(t, env.do(http.MethodPost, path, payload, ""), http.StatusNoContent, "verification resend")
	}
	env.waitForMail(user.Email(), 3*time.Second)
	payload["email"] = strings.ToUpper(user.Email())
	expectStatus(t, env.do(http.MethodPost, path, payload, ""), http.StatusTooManyRequests, "verification resend limit")
}
