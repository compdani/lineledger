package auth

import (
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/apis"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/types"
)

const CollectionStaffAuthLimits = "ll_staff_auth_limits"

type staffLimit struct {
	key    string
	max    int
	window time.Duration
}

// takeStaffLimits tests all the buckets before incrementing any of them.
// PocketBase serializes write transactions, including concurrent requests
// for different identities on the same IP.
func takeStaffLimits(app core.App, now time.Time, limits ...staffLimit) (time.Duration, error) {
	var retry time.Duration
	err := app.RunInTransaction(func(tx core.App) error {
		stamp := now.UTC().Format(types.DefaultDateLayout)
		for _, limit := range limits {
			var expires string
			err := tx.DB().NewQuery(`
				SELECT expires_at FROM ll_staff_auth_limits
				WHERE bucket = {:key} AND attempts >= {:max} AND expires_at > {:now}
			`).Bind(dbx.Params{"key": limit.key, "max": limit.max, "now": stamp}).Row(&expires)
			if errors.Is(err, sql.ErrNoRows) {
				continue
			}
			if err != nil {
				return err
			}
			until, err := time.Parse(types.DefaultDateLayout, expires)
			if err != nil {
				return err
			}
			retry = until.Sub(now)
			return nil
		}
		for _, limit := range limits {
			_, err := tx.DB().NewQuery(`
				INSERT INTO ll_staff_auth_limits (id, bucket, attempts, expires_at)
				VALUES ({:id}, {:key}, 1, {:until})
				ON CONFLICT(bucket) DO UPDATE SET
					attempts = CASE WHEN expires_at <= {:now} THEN 1 ELSE attempts + 1 END,
					expires_at = CASE WHEN expires_at <= {:now} THEN excluded.expires_at ELSE expires_at END
			`).Bind(dbx.Params{
				"id": core.GenerateDefaultRandomId(), "key": limit.key, "now": stamp,
				"until": now.UTC().Add(limit.window).Format(types.DefaultDateLayout),
			}).Execute()
			if err != nil {
				return err
			}
		}
		return nil
	})
	return retry, err
}

func staffBucket(users *core.Collection, parts ...string) string {
	mac := hmac.New(sha256.New, []byte(users.AuthToken.Secret))
	for _, part := range parts {
		_, _ = mac.Write([]byte(strconv.Itoa(len(part)) + ":" + part))
	}
	return hex.EncodeToString(mac.Sum(nil))
}

func staffLimitError(e *core.RequestEvent, retry time.Duration, err error) error {
	if err != nil {
		return e.InternalServerError("Couldn't check the request limit.", err)
	}
	if retry <= 0 {
		return nil
	}
	e.Response.Header().Set("Retry-After", strconv.Itoa(int((retry+time.Second-1)/time.Second)))
	return e.TooManyRequestsError("Too many attempts. Try again later.", nil)
}

// LimitStaffTwoFactorConfirmation counts every authenticated step-up attempt
// before validation. It shares a budget across the user's devices.
func LimitStaffTwoFactorConfirmation(e *core.RequestEvent, userID string) error {
	users, err := e.App.FindCachedCollectionByNameOrId(CollectionUsers)
	if err != nil {
		return staffLimitError(e, 0, err)
	}
	retry, err := takeStaffLimits(e.App, time.Now(), staffLimit{staffBucket(users, "step-up", userID), 5, time.Minute})
	return staffLimitError(e, retry, err)
}

func staffAuthLimits(e *core.RequestEvent, turnstile *TurnstilePolicy) error {
	if e.Request.Method != http.MethodPost {
		return e.Next()
	}
	parts := strings.Split(strings.Trim(e.Request.URL.Path, "/"), "/")
	if len(parts) == 5 && parts[0] == "api" && parts[1] == "lineledger" &&
		parts[2] == "invitations" && parts[4] == "register" {
		users, err := e.App.FindCachedCollectionByNameOrId(CollectionUsers)
		if err != nil {
			return staffLimitError(e, 0, err)
		}
		return limitStaffRegistration(e, users)
	}
	if len(parts) == 5 && parts[0] == "api" && parts[1] == "collections" &&
		parts[3] == "oauth2-server" && parts[4] == "authorize" {
		users, err := e.App.FindCachedCollectionByNameOrId(parts[2])
		if err != nil || users.Name != CollectionUsers {
			return e.Next()
		}
		return limitHostedStaffSignIn(e, users)
	}
	if len(parts) != 4 || parts[0] != "api" || parts[1] != "collections" {
		return e.Next()
	}
	users, err := e.App.FindCachedCollectionByNameOrId(parts[2])
	if err != nil || users.Name != CollectionUsers {
		return e.Next()
	}
	switch parts[3] {
	case "records":
		if e.HasSuperuserAuth() {
			return e.Next()
		}
		return limitStaffRegistration(e, users)
	case "auth-with-password":
		var form struct {
			Identity string `form:"identity" json:"identity"`
		}
		if err := e.BindBody(&form); err != nil {
			return e.BadRequestError("Invalid sign-in request.", err)
		}
		if err := takeStaffPasswordLimits(e, users, form.Identity); err != nil {
			return err
		}
	case "auth-with-otp":
		return completeStaffOTP(e, users)
	case "request-password-reset":
		if err := turnstile.Check(e.Request.Context(), TurnstilePasswordReset, e); err != nil {
			return e.BadRequestError("Verification challenge failed.", nil)
		}
		return staffMailboxRequest(e, users, false)
	case "request-verification":
		return staffMailboxRequest(e, users, true)
	}
	return e.Next()
}

func takeStaffPasswordLimits(e *core.RequestEvent, users *core.Collection, identity string) error {
	email := NormalizeEmail(identity)
	retry, err := takeStaffLimits(e.App, time.Now(),
		staffLimit{staffBucket(users, "login-ip", email, e.RealIP()), 5, time.Minute},
		staffLimit{staffBucket(users, "login-email", email), 10, time.Minute},
	)
	return staffLimitError(e, retry, err)
}

// limitHostedStaffSignIn gives the OAuth2 server's hosted sign-in page the
// same durable budgets as the staff API routes, sharing their buckets: a
// password attempt counts like auth-with-password and an emailed-code attempt
// like auth-with-otp. Passkey assertions and the account chooser go through.
func limitHostedStaffSignIn(e *core.RequestEvent, users *core.Collection) error {
	var form struct {
		Action         string `form:"action"`
		Identity       string `form:"identity"`
		Provider       string `form:"provider"`
		PasskeySession string `form:"passkey_session"`
		MFAID          string `form:"mfaId"`
	}
	if err := e.BindBody(&form); err != nil {
		return e.BadRequestError("Invalid sign-in request.", err)
	}
	switch {
	case form.Action == "continue" || form.Action == "signout" || form.Provider != "" || form.PasskeySession != "":
		return e.Next()
	case form.Action == "otp":
		mfa, err := e.App.FindMFAById(form.MFAID)
		if err != nil || mfa.CollectionRef() != users.Id {
			// The page rejects an unknown verification step itself.
			return e.Next()
		}
		retry, err := takeStaffLimits(e.App, time.Now(),
			staffLimit{staffBucket(users, "login-otp", mfa.RecordRef()), 5, time.Minute})
		if err := staffLimitError(e, retry, err); err != nil {
			return err
		}
		return e.Next()
	default:
		if err := takeStaffPasswordLimits(e, users, form.Identity); err != nil {
			return err
		}
		return e.Next()
	}
}

// PocketBase's native OTP route hard-codes a per-IP three-minute bucket
// before invoking its auth hook. Staff use the durable one-minute account
// limit here. Portal collections still go through PocketBase's native route.
func completeStaffOTP(e *core.RequestEvent, users *core.Collection) error {
	if !users.OTP.Enabled || !StaffMFAConfigured(users) {
		return e.ForbiddenError("Staff sign-in requires both factors.", nil)
	}
	mfaID, mismatch := extractMFAID(e)
	if mismatch || mfaID == "" {
		return e.BadRequestError("A password-first MFA challenge is required.", nil)
	}
	mfa, err := e.App.FindMFAById(mfaID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return staffLimitError(e, 0, err)
	}
	if mfa == nil || mfa.CollectionRef() != users.Id || mfa.Method() != core.MFAMethodPassword ||
		mfa.HasExpired(users.MFA.DurationTime()) {
		return e.BadRequestError("Invalid or expired MFA challenge.", nil)
	}

	retry, err := takeStaffLimits(e.App, time.Now(),
		staffLimit{staffBucket(users, "login-otp", mfa.RecordRef()), 5, time.Minute})
	if err := staffLimitError(e, retry, err); err != nil {
		return err
	}
	var form struct {
		OTPID    string `form:"otpId" json:"otpId"`
		Password string `form:"password" json:"password"`
	}
	if err := e.BindBody(&form); err != nil {
		return e.BadRequestError("Invalid OTP request.", err)
	}
	if form.OTPID == "" || len(form.OTPID) > 255 || form.Password == "" || len(form.Password) > 71 {
		return e.BadRequestError("Invalid or expired OTP.", nil)
	}
	otp, err := e.App.FindOTPById(form.OTPID)
	if err != nil || otp.CollectionRef() != users.Id || otp.RecordRef() != mfa.RecordRef() ||
		otp.HasExpired(users.OTP.DurationTime()) || !otp.ValidatePassword(form.Password) {
		// Laravel's TwoFactorAuthenticationFailed. The password was right, so
		// this is an attempt on a known account.
		event := securityEventInput{Event: EventTwoFactorFailed, ActorCollection: CollectionUsers, ActorID: mfa.RecordRef(),
			UserID: mfa.RecordRef(), Metadata: map[string]any{"reason": "invalid_code"}}
		if user, err := e.App.FindRecordById(users, mfa.RecordRef()); err == nil {
			event.AttemptedEmail = user.Email()
		}
		recordSecurityEvent(e.App, e, event)
		return e.BadRequestError("Invalid or expired OTP.", nil)
	}
	user, err := e.App.FindRecordById(users, mfa.RecordRef())
	if err != nil {
		return e.BadRequestError("Invalid or expired OTP.", nil)
	}
	e.Set(core.RequestEventKeyInfoContext, core.RequestInfoContextOTP)
	event := &core.RecordAuthWithOTPRequestEvent{RequestEvent: e, Collection: users, Record: user, OTP: otp}
	return e.App.OnRecordAuthWithOTPRequest().Trigger(event, func(event *core.RecordAuthWithOTPRequestEvent) error {
		if err := event.App.Delete(event.OTP); err != nil {
			return e.InternalServerError("Couldn't consume the staff sign-in code.", err)
		}
		return apis.RecordAuthResponse(event.RequestEvent, event.Record, core.MFAMethodOTP, nil)
	})
}

func limitStaffRegistration(e *core.RequestEvent, users *core.Collection) error {
	enabled, err := RegistrationsEnabled(e.App)
	if err != nil {
		return e.InternalServerError("Failed to read registration setting.", err)
	}
	if !enabled {
		recordSecurityEvent(e.App, e, securityEventInput{
			Event: EventSignupBlocked, ActorCollection: CollectionUsers,
			Metadata: map[string]any{"reason": "registrations_closed"},
		})
		return e.ForbiddenError("Registration is currently closed.", nil)
	}
	// LineLedger provisions its first administrator out of band. An
	// installation with open registration still limits the public endpoint.
	retry, err := takeStaffLimits(e.App, time.Now(),
		staffLimit{staffBucket(users, "register", e.RealIP()), 5, 10 * time.Minute})
	if err := staffLimitError(e, retry, err); err != nil {
		return err
	}
	return e.Next()
}

func pruneStaffAuthLimits(app core.App, now time.Time) error {
	_, err := app.NonconcurrentDB().Delete(CollectionStaffAuthLimits,
		dbx.NewExp("expires_at <= {:now}", dbx.Params{"now": now.UTC().Format(types.DefaultDateLayout)})).Execute()
	return err
}
