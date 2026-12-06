package pbproof

import (
	"bytes"
	"fmt"
	"net/http"
	"sync"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/security"
)

func TestStaffPasswordAndOTPMFA(t *testing.T) {
	env := newProofEnv(t)
	staff := env.createStaff("mfa.staff@example.test", true, true)

	// Unverified staff cannot obtain even the first-factor challenge.
	unverified := env.createStaff("unverified.staff@example.test", true, false)
	res := env.do(http.MethodPost, "/api/collections/"+staffCollection+"/auth-with-password", map[string]any{
		"identity": unverified.Email(),
		"password": staffPassword,
	}, "")
	env.expectStatus(t, res, http.StatusForbidden, "unverified staff password auth")
	if _, ok := res.json(t)["mfaId"]; ok {
		t.Fatalf("unverified staff should not receive an MFA challenge: %s", string(res.body))
	}

	// Inactive staff are denied by the same AuthRule.
	inactive := env.createStaff("inactive.staff@example.test", false, true)
	res = env.do(http.MethodPost, "/api/collections/"+staffCollection+"/auth-with-password", map[string]any{
		"identity": inactive.Email(),
		"password": staffPassword,
	}, "")
	env.expectStatus(t, res, http.StatusForbidden, "inactive staff password auth")

	// Wrong password fails before any MFA challenge is created.
	res = env.do(http.MethodPost, "/api/collections/"+staffCollection+"/auth-with-password", map[string]any{
		"identity": staff.Email(),
		"password": "definitely-wrong",
	}, "")
	env.expectStatus(t, res, http.StatusBadRequest, "wrong staff password")
	if _, ok := res.json(t)["mfaId"]; ok {
		t.Fatalf("wrong password should not receive an MFA challenge: %s", string(res.body))
	}

	// First factor: password returns a challenge, not a token.
	res = env.do(http.MethodPost, "/api/collections/"+staffCollection+"/auth-with-password", map[string]any{
		"identity": staff.Email(),
		"password": staffPassword,
	}, "")
	env.expectStatus(t, res, http.StatusUnauthorized, "staff password first factor")
	body := res.json(t)
	mfaID, _ := body["mfaId"].(string)
	if mfaID == "" {
		t.Fatalf("staff password first factor has no mfaId: %s", string(res.body))
	}
	if _, ok := body["token"]; ok {
		t.Fatalf("staff password first factor must not return a token: %s", string(res.body))
	}
	mfa, err := env.app.FindMFAById(mfaID)
	if err != nil {
		t.Fatalf("find password MFA challenge: %v", err)
	}
	if mfa.Method() != core.MFAMethodPassword || mfa.RecordRef() != staff.Id || mfa.CollectionRef() != staff.Collection().Id {
		t.Fatalf("unexpected MFA challenge: method=%q record=%q collection=%q", mfa.Method(), mfa.RecordRef(), mfa.CollectionRef())
	}

	// A second staff member gets their own challenge; it must not authorize the first.
	other := env.createStaff("other.staff@example.test", true, true)
	res = env.do(http.MethodPost, "/api/collections/"+staffCollection+"/auth-with-password", map[string]any{
		"identity": other.Email(),
		"password": staffPassword,
	}, "")
	env.expectStatus(t, res, http.StatusUnauthorized, "other staff password first factor")
	otherMFAID, _ := res.json(t)["mfaId"].(string)
	if otherMFAID == "" || otherMFAID == mfaID {
		t.Fatalf("expected a distinct MFA challenge for the second staff member")
	}

	// Second factor: an emailed OTP.
	otpID := env.requestOTP(t, staffCollection, staff.Email())
	mail := env.waitForMail(t, staff.Email(), 3*time.Second)
	code := otpFromMail(t, mail)
	if len(code) != 8 {
		t.Fatalf("expected the configured 8-digit OTP, got %q", code)
	}

	// The OTP method cannot be used without the password-first MFA challenge.
	res = env.do(http.MethodPost, "/api/collections/"+staffCollection+"/auth-with-otp", map[string]any{
		"otpId":    otpID,
		"password": code,
	}, "")
	env.expectStatus(t, res, http.StatusBadRequest, "staff OTP without MFA challenge")

	// Nor with an unknown challenge.
	res = env.do(http.MethodPost, "/api/collections/"+staffCollection+"/auth-with-otp", map[string]any{
		"otpId":    otpID,
		"password": code,
		"mfaId":    "missingmfa00000",
	}, "")
	env.expectStatus(t, res, http.StatusBadRequest, "staff OTP with unknown MFA challenge")

	// Nor with another staff member's challenge.
	res = env.do(http.MethodPost, "/api/collections/"+staffCollection+"/auth-with-otp", map[string]any{
		"otpId":    otpID,
		"password": code,
		"mfaId":    otherMFAID,
	}, "")
	env.expectStatus(t, res, http.StatusBadRequest, "staff OTP with another record's MFA challenge")

	// Correct challenge + correct OTP succeeds.
	res = env.do(http.MethodPost, "/api/collections/"+staffCollection+"/auth-with-otp", map[string]any{
		"otpId":    otpID,
		"password": code,
		"mfaId":    mfaID,
	}, "")
	env.expectStatus(t, res, http.StatusOK, "staff OTP + MFA challenge")
	if got := res.json(t)["record"].(map[string]any)["email"]; got != staff.Email() {
		t.Fatalf("unexpected authenticated email: %#v", got)
	}
	if bytes.Contains(res.body, []byte("tokenKey")) || bytes.Contains(res.body, []byte(`"password"`)) {
		t.Fatalf("auth response leaked hidden auth fields: %s", string(res.body))
	}
	token := authToken(t, res)

	claims := tokenClaims(t, token)
	if claims["type"] != core.TokenTypeAuth || claims["collectionId"] != staff.Collection().Id || claims["id"] != staff.Id {
		t.Fatalf("unexpected staff token claims: %#v", claims)
	}
	if claims["refreshable"] != true {
		t.Fatalf("expected a refreshable token, got %#v", claims["refreshable"])
	}
	if _, ok := claims["iat"]; ok {
		t.Fatalf("pinned PocketBase unexpectedly added an iat claim: %#v", claims)
	}
	exp, _ := claims["exp"].(float64)
	if remaining := time.Until(time.Unix(int64(exp), 0)); remaining < staffTokenDuration-time.Minute || remaining > staffTokenDuration {
		t.Fatalf("staff token lifetime = %v, want %v", remaining, staffTokenDuration)
	}

	// The MFA challenge and OTP are single-use.
	res = env.do(http.MethodPost, "/api/collections/"+staffCollection+"/auth-with-otp", map[string]any{
		"otpId":    otpID,
		"password": code,
		"mfaId":    mfaID,
	}, "")
	env.expectStatus(t, res, http.StatusBadRequest, "reused staff OTP/MFA")

	if mfas, err := env.app.FindAllMFAsByRecord(staff); err != nil || len(mfas) != 0 {
		t.Fatalf("expected no remaining MFA challenges for staff, got %d, err=%v", len(mfas), err)
	}

	// App-user token refresh is denied by the boundary hook.
	res = env.do(http.MethodPost, "/api/collections/"+staffCollection+"/auth-refresh", nil, token)
	env.expectStatus(t, res, http.StatusForbidden, "staff auth-refresh denial")

	// Logout-all / revocation via the record tokenKey.
	staff.RefreshTokenKey()
	if err := env.app.Save(staff); err != nil {
		t.Fatalf("rotate staff tokenKey: %v", err)
	}
	res = env.do(http.MethodGet, "/api/collections/"+staffCollection+"/records?perPage=1", nil, token)
	env.expectStatus(t, res, http.StatusUnauthorized, "old staff token after tokenKey rotation")

	// A fresh full sign-in works after rotation.
	newToken := env.signInStaff(t, staff.Email())
	res = env.do(http.MethodGet, "/api/collections/"+staffCollection+"/records?perPage=1", nil, newToken)
	env.expectStatus(t, res, http.StatusOK, "fresh staff token after tokenKey rotation")

	// Rotating the collection auth secret invalidates every existing auth token.
	staff.Collection().AuthToken.Secret = security.RandomString(50)
	if err := env.app.Save(staff.Collection()); err != nil {
		t.Fatalf("rotate staff collection auth secret: %v", err)
	}
	res = env.do(http.MethodGet, "/api/collections/"+staffCollection+"/records?perPage=1", nil, newToken)
	env.expectStatus(t, res, http.StatusUnauthorized, "old staff token after collection secret rotation")
}

func TestStaffConcurrentMFACompletion(t *testing.T) {
	env := newProofEnv(t)
	staff := env.createStaff("concurrent.staff@example.test", true, true)

	res := env.do(http.MethodPost, "/api/collections/"+staffCollection+"/auth-with-password", map[string]any{
		"identity": staff.Email(),
		"password": staffPassword,
	}, "")
	env.expectStatus(t, res, http.StatusUnauthorized, "concurrent staff password first factor")
	mfaID, _ := res.json(t)["mfaId"].(string)
	if mfaID == "" {
		t.Fatal("missing MFA challenge")
	}

	otpID := env.requestOTP(t, staffCollection, staff.Email())
	mail := env.waitForMail(t, staff.Email(), 3*time.Second)
	code := otpFromMail(t, mail)

	body := map[string]any{"otpId": otpID, "password": code, "mfaId": mfaID}
	start := make(chan struct{})
	statuses := make([]int, 2)
	var wg sync.WaitGroup
	for i := range statuses {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			statuses[i] = env.do(http.MethodPost, "/api/collections/"+staffCollection+"/auth-with-otp", body, "").status
		}(i)
	}
	close(start)
	wg.Wait()

	successes := 0
	for _, status := range statuses {
		switch status {
		case http.StatusOK:
			successes++
		case http.StatusBadRequest:
			// expected loser in the single-use case
		default:
			t.Fatalf("unexpected concurrent MFA status %d (all: %v)", status, statuses)
		}
	}
	t.Logf("concurrent MFA statuses: %v", statuses)
	if successes == 0 {
		t.Fatalf("no concurrent MFA completion succeeded: %v", statuses)
	}
	if successes > 1 {
		// Characterization of the pinned upstream behavior, not an assertion:
		// the native OTP/MFA consumption is not atomic across concurrent
		// requests, so the application boundary needs its own single-use guard.
		t.Logf("[GAP] both concurrent requests redeemed the same OTP+MFA challenge: %v", statuses)
	}
}

func TestPortalOTPOnlyAndCollectionSeparation(t *testing.T) {
	env := newProofEnv(t)
	const email = "portal.customer@example.test"

	portal := env.createPortalAccount(email, true, false, true)
	staff := env.createStaff(email, true, true)

	// Password auth is disabled for portal collections.
	res := env.do(http.MethodPost, "/api/collections/"+portalCollection+"/auth-with-password", map[string]any{
		"identity": email,
		"password": portalPassword,
	}, "")
	env.expectStatus(t, res, http.StatusForbidden, "portal password auth disabled")

	// Native passwordless OTP sign-in.
	portalToken := env.signInPortal(t, email)
	portalRecord, err := env.app.FindRecordById(portalCollection, portal.Id)
	if err != nil {
		t.Fatal(err)
	}
	if !portalRecord.Verified() {
		t.Fatal("portal mailbox should be marked verified after OTP")
	}
	claims := tokenClaims(t, portalToken)
	if claims["type"] != core.TokenTypeAuth || claims["collectionId"] != portal.Collection().Id || claims["id"] != portal.Id {
		t.Fatalf("unexpected portal token claims: %#v", claims)
	}
	if _, ok := claims["mfaId"]; ok {
		t.Fatalf("portal token unexpectedly carries MFA data: %#v", claims)
	}
	if _, ok := claims["iat"]; ok {
		t.Fatalf("pinned PocketBase unexpectedly added an iat claim: %#v", claims)
	}
	exp, _ := claims["exp"].(float64)
	if remaining := time.Until(time.Unix(int64(exp), 0)); remaining < portalTokenDuration-time.Minute || remaining > portalTokenDuration {
		t.Fatalf("portal token lifetime = %v, want %v", remaining, portalTokenDuration)
	}

	// Same mailbox can exist in the staff collection without sharing an identity.
	staffToken := env.signInStaff(t, email)
	staffClaims := tokenClaims(t, staffToken)
	if staffClaims["id"] == claims["id"] || staffClaims["collectionId"] == claims["collectionId"] {
		t.Fatalf("staff and portal identities must be distinct: staff=%#v portal=%#v", staffClaims, claims)
	}
	_ = staff

	// Tokens are collection-scoped for auth-refresh (refresh itself is denied for app users).
	res = env.do(http.MethodPost, "/api/collections/"+staffCollection+"/auth-refresh", nil, portalToken)
	env.expectStatus(t, res, http.StatusForbidden, "portal token on staff auth-refresh")
	res = env.do(http.MethodPost, "/api/collections/"+portalCollection+"/auth-refresh", nil, staffToken)
	env.expectStatus(t, res, http.StatusForbidden, "staff token on portal auth-refresh")

	// A portal token does not satisfy staff/tenant relation rules.
	res = env.do(http.MethodGet, "/api/collections/"+documentsCollection+"/records", nil, portalToken)
	env.expectStatus(t, res, http.StatusOK, "portal token on tenant collection")
	if total := res.json(t)["totalItems"].(float64); total != 0 {
		t.Fatalf("portal token saw %v tenant documents, want 0", total)
	}

	// An OTP issued for the staff collection cannot be redeemed on the portal collection.
	staffOTPID := env.requestOTP(t, staffCollection, email)
	staffMail := env.waitForMail(t, email, 3*time.Second)
	staffCode := otpFromMail(t, staffMail)
	res = env.do(http.MethodPost, "/api/collections/"+portalCollection+"/auth-with-otp", map[string]any{
		"otpId":    staffOTPID,
		"password": staffCode,
	}, "")
	env.expectStatus(t, res, http.StatusBadRequest, "staff OTP on portal collection")

	// Unknown emails produce a dummy response and no mail.
	env.app.TestMailer.Reset()
	res = env.do(http.MethodPost, "/api/collections/"+portalCollection+"/request-otp", map[string]any{
		"email": "unknown.portal@example.test",
	}, "")
	env.expectStatus(t, res, http.StatusOK, "unknown portal email request OTP")
	fakeID, _ := res.json(t)["otpId"].(string)
	if fakeID == "" {
		t.Fatalf("unknown portal email did not receive a dummy otpId: %s", string(res.body))
	}
	time.Sleep(50 * time.Millisecond)
	if got := env.app.TestMailer.TotalSend(); got != 0 {
		t.Fatalf("unknown portal email produced %d mail(s), want 0", got)
	}
	res = env.do(http.MethodPost, "/api/collections/"+portalCollection+"/auth-with-otp", map[string]any{
		"otpId":    fakeID,
		"password": "00000000",
	}, "")
	env.expectStatus(t, res, http.StatusBadRequest, "unknown portal OTP auth")

	// Mail verification alone does not grant access without a server-controlled contact link and active state.
	unlinked := env.createPortalAccount("unlinked.portal@example.test", false, false, false)
	res = env.do(http.MethodPost, "/api/collections/"+portalCollection+"/request-otp", map[string]any{
		"email": unlinked.Email(),
	}, "")
	env.expectStatus(t, res, http.StatusOK, "unlinked portal request OTP")
	unlinkedOTPID, _ := res.json(t)["otpId"].(string)
	unlinkedMail := env.waitForMail(t, unlinked.Email(), 3*time.Second)
	unlinkedCode := otpFromMail(t, unlinkedMail)
	res = env.do(http.MethodPost, "/api/collections/"+portalCollection+"/auth-with-otp", map[string]any{
		"otpId":    unlinkedOTPID,
		"password": unlinkedCode,
	}, "")
	env.expectStatus(t, res, http.StatusForbidden, "unlinked portal OTP auth")
	unlinkedRecord, err := env.app.FindRecordById(portalCollection, unlinked.Id)
	if err != nil {
		t.Fatal(err)
	}
	if !unlinkedRecord.Verified() {
		t.Fatal("native OTP should still prove the mailbox even when the AuthRule denies access")
	}

	// Linking the contact while inactive still denies access.
	unlinkedRecord.Set("contact_linked", true)
	if err := env.app.Save(unlinkedRecord); err != nil {
		t.Fatal(err)
	}
	otpID := env.requestOTP(t, portalCollection, unlinked.Email())
	mail := env.waitForMail(t, unlinked.Email(), 3*time.Second)
	res = env.do(http.MethodPost, "/api/collections/"+portalCollection+"/auth-with-otp", map[string]any{
		"otpId":    otpID,
		"password": otpFromMail(t, mail),
	}, "")
	env.expectStatus(t, res, http.StatusForbidden, "inactive linked portal OTP auth")

	// Enabling the account completes the native portal OTP flow.
	unlinkedRecord.Set("active", true)
	if err := env.app.Save(unlinkedRecord); err != nil {
		t.Fatal(err)
	}
	otpID = env.requestOTP(t, portalCollection, unlinked.Email())
	mail = env.waitForMail(t, unlinked.Email(), 3*time.Second)
	res = env.do(http.MethodPost, "/api/collections/"+portalCollection+"/auth-with-otp", map[string]any{
		"otpId":    otpID,
		"password": otpFromMail(t, mail),
	}, "")
	env.expectStatus(t, res, http.StatusOK, "active linked portal OTP auth")
}

func TestNativeVerificationAndPasswordReset(t *testing.T) {
	env := newProofEnv(t)

	t.Run("verification", func(t *testing.T) {
		staff := env.createStaff("verify.staff@example.test", true, false)

		res := env.do(http.MethodPost, "/api/collections/"+staffCollection+"/auth-with-password", map[string]any{
			"identity": staff.Email(),
			"password": staffPassword,
		}, "")
		env.expectStatus(t, res, http.StatusForbidden, "unverified password sign-in")

		env.app.TestMailer.Reset()
		res = env.do(http.MethodPost, "/api/collections/"+staffCollection+"/request-verification", map[string]any{
			"email": staff.Email(),
		}, "")
		env.expectStatus(t, res, http.StatusNoContent, "request verification")
		mail := env.waitForMail(t, staff.Email(), 3*time.Second)
		for _, want := range []string{canonicalAppURL, "/_/#/auth/confirm-verification/"} {
			if !bytes.Contains([]byte(mail), []byte(want)) {
				t.Fatalf("verification mail does not contain %q: %s", want, mail)
			}
		}
		verificationToken := tokenFromMail(t, mail, "/_/#/auth/confirm-verification/")

		// A staff verification token is rejected on the portal collection path.
		res = env.do(http.MethodPost, "/api/collections/"+portalCollection+"/confirm-verification", map[string]any{
			"token": verificationToken,
		}, "")
		env.expectStatus(t, res, http.StatusBadRequest, "staff verification token on portal path")

		res = env.do(http.MethodPost, "/api/collections/"+staffCollection+"/confirm-verification", map[string]any{
			"token": verificationToken,
		}, "")
		env.expectStatus(t, res, http.StatusNoContent, "confirm verification")

		verified, err := env.app.FindRecordById(staffCollection, staff.Id)
		if err != nil {
			t.Fatal(err)
		}
		if !verified.Verified() {
			t.Fatal("record was not marked verified")
		}

		// The native confirmation is idempotent while the token is valid.
		res = env.do(http.MethodPost, "/api/collections/"+staffCollection+"/confirm-verification", map[string]any{
			"token": verificationToken,
		}, "")
		env.expectStatus(t, res, http.StatusNoContent, "repeat confirm verification")

		res = env.do(http.MethodPost, "/api/collections/"+staffCollection+"/auth-with-password", map[string]any{
			"identity": staff.Email(),
			"password": staffPassword,
		}, "")
		env.expectStatus(t, res, http.StatusUnauthorized, "verified password first factor")
		if mfaID, _ := res.json(t)["mfaId"].(string); mfaID == "" {
			t.Fatalf("verified staff did not receive MFA challenge: %s", string(res.body))
		}
	})

	t.Run("password reset", func(t *testing.T) {
		staff := env.createStaff("reset.staff@example.test", true, true)
		oldToken := env.signInStaff(t, staff.Email())

		env.app.TestMailer.Reset()
		res := env.do(http.MethodPost, "/api/collections/"+staffCollection+"/request-password-reset", map[string]any{
			"email": staff.Email(),
		}, "")
		env.expectStatus(t, res, http.StatusNoContent, "request password reset")
		mail := env.waitForMail(t, staff.Email(), 3*time.Second)
		for _, want := range []string{canonicalAppURL, "/_/#/auth/confirm-password-reset/"} {
			if !bytes.Contains([]byte(mail), []byte(want)) {
				t.Fatalf("reset mail does not contain %q: %s", want, mail)
			}
		}
		resetToken := tokenFromMail(t, mail, "/_/#/auth/confirm-password-reset/")

		res = env.do(http.MethodPost, "/api/collections/"+portalCollection+"/confirm-password-reset", map[string]any{
			"token":           resetToken,
			"password":        "NewPortalPassword9!",
			"passwordConfirm": "NewPortalPassword9!",
		}, "")
		env.expectStatus(t, res, http.StatusBadRequest, "staff reset token on portal path")

		const newPassword = "NewStaffPassword9!"
		res = env.do(http.MethodPost, "/api/collections/"+staffCollection+"/confirm-password-reset", map[string]any{
			"token":           resetToken,
			"password":        newPassword,
			"passwordConfirm": newPassword,
		}, "")
		env.expectStatus(t, res, http.StatusNoContent, "confirm password reset")

		// Password change rotates the record tokenKey, invalidating old auth and reset tokens.
		res = env.do(http.MethodGet, "/api/collections/"+staffCollection+"/records?perPage=1", nil, oldToken)
		env.expectStatus(t, res, http.StatusUnauthorized, "pre-reset auth token")

		res = env.do(http.MethodPost, "/api/collections/"+staffCollection+"/confirm-password-reset", map[string]any{
			"token":           resetToken,
			"password":        "AnotherPassword9!",
			"passwordConfirm": "AnotherPassword9!",
		}, "")
		env.expectStatus(t, res, http.StatusBadRequest, "reused password reset token")

		res = env.do(http.MethodPost, "/api/collections/"+staffCollection+"/auth-with-password", map[string]any{
			"identity": staff.Email(),
			"password": staffPassword,
		}, "")
		env.expectStatus(t, res, http.StatusBadRequest, "old password after reset")

		res = env.do(http.MethodPost, "/api/collections/"+staffCollection+"/auth-with-password", map[string]any{
			"identity": staff.Email(),
			"password": newPassword,
		}, "")
		env.expectStatus(t, res, http.StatusUnauthorized, "new password first factor after reset")

		// Complete the flow to prove the new password and MFA both work.
		env.signInStaffWithPassword(t, staff.Email(), newPassword)
	})
}

func TestOTPAttemptRateLimit(t *testing.T) {
	env := newProofEnv(t)
	staff := env.createStaff("otp.limit@example.test", true, true)

	otpID := env.requestOTP(t, staffCollection, staff.Email())

	for i := 0; i < 5; i++ {
		res := env.do(http.MethodPost, "/api/collections/"+staffCollection+"/auth-with-otp", map[string]any{
			"otpId":    otpID,
			"password": "00000000",
			"mfaId":    "missingmfa00000",
		}, "")
		env.expectStatus(t, res, http.StatusBadRequest, fmt.Sprintf("wrong OTP attempt %d", i+1))
	}

	res := env.do(http.MethodPost, "/api/collections/"+staffCollection+"/auth-with-otp", map[string]any{
		"otpId":    otpID,
		"password": "00000000",
		"mfaId":    "missingmfa00000",
	}, "")
	env.expectStatus(t, res, http.StatusTooManyRequests, "OTP attempt rate limit")
}
