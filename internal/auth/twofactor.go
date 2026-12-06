package auth

import (
	"errors"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
)

// ErrTwoFactorInvalid means the one-time code did not match, expired, or
// belonged to another account.
var (
	ErrTwoFactorInvalid  = errors.New("invalid or expired two-factor code")
	ErrTwoFactorRequired = errors.New("two-factor confirmation is required")
)

// ConfirmStaffTwoFactor validates a fresh email OTP issued for this staff
// account and records the step-up confirmation bound to the caller's token.
// The code is PocketBase's native OTP password; the account already completed
// the password + email-OTP sign-in, so no password is re-checked here.
func ConfirmStaffTwoFactor(app core.App, user *core.Record, otpID, code, rawToken string) error {
	if app == nil || user == nil || user.Collection() == nil || user.Collection().Name != CollectionUsers {
		return ErrTokenInvalid
	}
	if !IsStaffEligible(user) {
		return ErrIneligibleAccount
	}
	otpID = strings.TrimSpace(otpID)
	code = strings.TrimSpace(code)
	if otpID == "" || code == "" {
		return ErrTwoFactorInvalid
	}
	otp, err := app.FindOTPById(otpID)
	if err != nil {
		return ErrTwoFactorInvalid
	}
	if otp.CollectionRef() != user.Collection().Id || otp.RecordRef() != user.Id {
		return ErrTwoFactorInvalid
	}
	if otp.HasExpired(user.Collection().OTP.DurationTime()) {
		return ErrTwoFactorInvalid
	}
	if !otp.ValidatePassword(code) {
		return ErrTwoFactorInvalid
	}
	if err := app.Delete(otp); err != nil {
		return err
	}
	return saveSecurityEvent(app, nil, securityEventInput{
		Event:           EventTwoFactorConfirmed,
		ActorCollection: CollectionUsers,
		ActorID:         user.Id,
		UserID:          user.Id,
		AttemptedEmail:  user.Email(),
		Metadata:        map[string]any{"token_fingerprint": TokenFingerprint(rawToken)},
	})
}

// RequireTwoFactorConfirmed allows a sensitive settings command only when this
// token passed a fresh email-OTP step-up inside Laravel's confirmation window.
// API-key and OAuth commands ask for the password instead.
func RequireTwoFactorConfirmed(app core.App, rawToken string, now time.Time) (*core.Record, error) {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	record, err := VerifyRecentStaffToken(app, rawToken, StaffTokenDuration, now)
	if err != nil {
		return nil, err
	}
	confirmed, err := twoFactorConfirmedSince(app, record.Id, TokenFingerprint(rawToken), now.Add(-TwoFactorConfirmWindow))
	if err != nil {
		return nil, err
	}
	if !confirmed {
		return nil, ErrTwoFactorRequired
	}
	return record, nil
}

// RecordStaffTwoFactorConfirmed carries a completed step-up onto a token that
// replaced the old one after a password change or sign-out-others rotation. It
// keeps the original time, so rotating never extends the window.
func RecordStaffTwoFactorConfirmed(app core.App, user *core.Record, rawToken string, confirmedAt time.Time) error {
	if app == nil || user == nil || user.Collection() == nil || user.Collection().Name != CollectionUsers {
		return ErrTokenInvalid
	}
	return saveSecurityEvent(app, nil, securityEventInput{
		RecordedAt:      confirmedAt,
		Event:           EventTwoFactorConfirmed,
		ActorCollection: CollectionUsers,
		ActorID:         user.Id,
		UserID:          user.Id,
		AttemptedEmail:  user.Email(),
		Metadata:        map[string]any{"token_fingerprint": TokenFingerprint(rawToken)},
	})
}

// TwoFactorConfirmedAt returns the latest two-factor step-up confirmation for
// the token inside the window, or the zero time when none exists.
func TwoFactorConfirmedAt(app core.App, rawToken string, now time.Time) (time.Time, error) {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	record, err := VerifyRecentStaffToken(app, rawToken, StaffTokenDuration, now)
	if err != nil {
		return time.Time{}, err
	}
	records, err := app.FindRecordsByFilter(
		CollectionSecurityEvents,
		"event = {:event} && user = {:user} && recorded_at >= {:since}",
		"-recorded_at",
		20,
		0,
		map[string]any{
			"event": EventTwoFactorConfirmed,
			"user":  record.Id,
			"since": now.Add(-TwoFactorConfirmWindow).UTC(),
		},
	)
	if err != nil {
		return time.Time{}, nil
	}
	fingerprint := TokenFingerprint(rawToken)
	for _, event := range records {
		var metadata map[string]any
		if err := event.UnmarshalJSONField("metadata", &metadata); err != nil {
			continue
		}
		if stored, _ := metadata["token_fingerprint"].(string); stored == fingerprint {
			return event.GetDateTime("recorded_at").Time(), nil
		}
	}
	return time.Time{}, nil
}

// RecordStaffPasswordChanged writes the security event of a password change.
func RecordStaffPasswordChanged(app core.App, user *core.Record) error {
	return saveSecurityEvent(app, nil, securityEventInput{
		Event: EventPasswordChanged, ActorCollection: CollectionUsers, ActorID: user.Id, UserID: user.Id, AttemptedEmail: user.Email(),
	})
}
