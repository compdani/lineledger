package auth

import (
	"database/sql"
	"errors"
	"net/http"
	"time"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/mails"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/routine"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/security"
	"github.com/golang-jwt/jwt/v5"
)

const staffVerificationRequestPurpose = "staff-verification-request"

func staffVerificationSigningKey(user *core.Record) string {
	return staffBucket(user.Collection(), staffVerificationRequestPurpose, user.TokenKey())
}

func staffVerificationRequired(e *core.RecordAuthWithPasswordRequestEvent) error {
	token, err := security.NewJWT(jwt.MapClaims{
		"sub": e.Record.Id, "purpose": staffVerificationRequestPurpose,
	}, staffVerificationSigningKey(e.Record), 10*time.Minute)
	if err != nil {
		return e.InternalServerError("Couldn't prepare email verification.", err)
	}
	e.Response.Header().Set("Cache-Control", "no-store")
	refusal := e.ForbiddenError("Verify your email before signing in.", nil)
	refusal.Data["verification_request_token"] = token
	return refusal
}

func staffMailboxRequest(e *core.RequestEvent, users *core.Collection, verification bool) error {
	e.Response.Header().Set("Cache-Control", "no-store")
	var form struct {
		Email string `form:"email" json:"email"`
		Token string `form:"verification_request_token" json:"verification_request_token"`
	}
	if err := e.BindBody(&form); err != nil {
		return e.BadRequestError("Invalid email request.", err)
	}
	email := NormalizeEmail(form.Email)
	if len(email) > 255 || !validStaffEmail(email) {
		return e.BadRequestError("Enter a valid email address.", nil)
	}
	if verification {
		return requestStaffVerification(e, users, email, form.Token)
	}

	// The password broker limits delivery independently of client IP, with
	// the same response and budget for existing and missing accounts.
	retry, err := takeStaffLimits(e.App, time.Now(),
		staffLimit{staffBucket(users, "request-password-reset", email), 1, time.Minute})
	if err := staffLimitError(e, retry, err); err != nil {
		return err
	}
	user, err := e.App.FindAuthRecordByEmail(users, email)
	if errors.Is(err, sql.ErrNoRows) || err == nil && !IsStaffActiveNotDisabled(user) {
		return e.NoContent(http.StatusNoContent)
	}
	if err != nil {
		return e.InternalServerError("Couldn't request a password reset.", err)
	}
	event := &core.RecordRequestPasswordResetRequestEvent{RequestEvent: e, Collection: users, Record: user}
	return e.App.OnRecordRequestPasswordResetRequest().Trigger(event, func(event *core.RecordRequestPasswordResetRequestEvent) error {
		app, record := event.App, event.Record
		routine.FireAndForget(func() {
			if err := mails.SendRecordPasswordReset(app, record); err != nil {
				app.Logger().Warn("Failed to send staff password reset email", "error", err)
			}
		})
		return event.NoContent(http.StatusNoContent)
	})
}

func requestStaffVerification(e *core.RequestEvent, users *core.Collection, email, token string) error {
	if token == "" || len(token) > 2048 {
		return e.ForbiddenError("Enter your password to request a verification email.", nil)
	}
	user, err := e.App.FindAuthRecordByEmail(users, email)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return e.InternalServerError("Couldn't request email verification.", err)
	}
	if !IsStaffActiveNotDisabled(user) || user.Verified() {
		return e.ForbiddenError("Enter your password to request a verification email.", nil)
	}
	claims, err := security.ParseJWT(token, staffVerificationSigningKey(user))
	if err != nil || claims["sub"] != user.Id || claims["purpose"] != staffVerificationRequestPurpose {
		return e.ForbiddenError("Enter your password to request a verification email.", nil)
	}
	retry, err := takeStaffLimits(e.App, time.Now(),
		staffLimit{staffBucket(users, "request-verification", user.Id), 6, time.Minute})
	if err := staffLimitError(e, retry, err); err != nil {
		return err
	}
	event := &core.RecordRequestVerificationRequestEvent{RequestEvent: e, Collection: users, Record: user}
	return e.App.OnRecordRequestVerificationRequest().Trigger(event, func(event *core.RecordRequestVerificationRequestEvent) error {
		sendStaffVerification(event.App, event.Record)
		return event.NoContent(http.StatusNoContent)
	})
}

func sendStaffVerification(app core.App, user *core.Record) {
	routine.FireAndForget(func() {
		if err := mails.SendRecordVerification(app, user); err != nil {
			app.Logger().Warn("Failed to send staff verification email", "error", err)
		}
	})
}
