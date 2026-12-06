package auth

import (
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"errors"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
)

const (
	// PasswordConfirmWindow matches Laravel's default auth.password_timeout.
	// A successful password confirmation authorizes privileged commands until
	// this window ends, even when the staff token itself is older than the
	// step-up age.
	PasswordConfirmWindow = 3 * time.Hour

	// TwoFactorConfirmWindow matches config('auth.two_factor_timeout'): a fresh
	// authenticator or email-OTP step-up lasts fifteen minutes, not the
	// three-hour password-confirmation window.
	TwoFactorConfirmWindow = 15 * time.Minute

	EventPasswordConfirmed = "password_confirmed"
)

var (
	// ErrRecentAuthRequired means a privileged command needs a staff token
	// issued within StepUpMaxAge or a password confirmation inside
	// PasswordConfirmWindow.
	ErrRecentAuthRequired = errors.New("recent authentication is required")

	// ErrPasswordIncorrect means the submitted staff password did not match.
	ErrPasswordIncorrect = errors.New("the provided password is incorrect")
)

// RequirePrivilegedStaff allows a privileged command (issuing or revoking API
// keys) only after the caller re-entered their password with this same token
// inside PasswordConfirmWindow. This matches Laravel's password.confirm gate,
// which is bound to the session: a fresh sign-in alone is not enough.
func RequirePrivilegedStaff(app core.App, rawToken string, now time.Time) (*core.Record, error) {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	record, err := VerifyRecentStaffToken(app, rawToken, StaffTokenDuration, now)
	if err != nil {
		if errors.Is(err, ErrTokenTooOld) {
			return nil, ErrRecentAuthRequired
		}
		return nil, err
	}
	confirmed, err := passwordConfirmedSince(app, record.Id, TokenFingerprint(rawToken), now.Add(-PasswordConfirmWindow))
	if err != nil {
		return nil, err
	}
	if !confirmed {
		return nil, ErrRecentAuthRequired
	}
	return record, nil
}

// TokenFingerprint identifies a bearer token without storing it.
func TokenFingerprint(rawToken string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(rawToken)))
	return hex.EncodeToString(sum[:])
}

// ConfirmStaffPassword checks the live staff password and records a
// password_confirmed security event bound to the token it was entered with.
func ConfirmStaffPassword(app core.App, user *core.Record, password, rawToken string) error {
	if app == nil || user == nil || user.Collection() == nil || user.Collection().Name != CollectionUsers {
		return ErrTokenInvalid
	}
	if !IsStaffEligible(user) {
		return ErrIneligibleAccount
	}
	if strings.TrimSpace(password) == "" || !user.ValidatePassword(password) {
		return ErrPasswordIncorrect
	}
	return RecordStaffPasswordConfirmed(app, user, rawToken)
}

// RecordStaffPasswordConfirmed stamps a token as step-up confirmed. It is used
// after the caller has already checked the password and the token rotated
// (password change or sign-out-others), so the continuing session keeps
// Laravel's password-confirmed window.
func RecordStaffPasswordConfirmed(app core.App, user *core.Record, rawToken string) error {
	if app == nil || user == nil || user.Collection() == nil || user.Collection().Name != CollectionUsers {
		return ErrTokenInvalid
	}
	return saveSecurityEvent(app, nil, securityEventInput{
		Event:           EventPasswordConfirmed,
		ActorCollection: CollectionUsers,
		ActorID:         user.Id,
		UserID:          user.Id,
		AttemptedEmail:  user.Email(),
		Metadata:        map[string]any{"token_fingerprint": TokenFingerprint(rawToken)},
	})
}

// passwordConfirmedSince accepts only a password. An emailed code does not
// stand in for it: API keys and AI app approvals always ask for the password.
func passwordConfirmedSince(app core.App, userID, fingerprint string, since time.Time) (bool, error) {
	return confirmedEventSince(app, userID, fingerprint, since, EventPasswordConfirmed)
}

func twoFactorConfirmedSince(app core.App, userID, fingerprint string, since time.Time) (bool, error) {
	return confirmedEventSince(app, userID, fingerprint, since, EventTwoFactorConfirmed)
}

func confirmedEventSince(app core.App, userID, fingerprint string, since time.Time, events ...string) (bool, error) {
	for _, event := range events {
		records, err := app.FindRecordsByFilter(
			CollectionSecurityEvents,
			"event = {:event} && user = {:user} && recorded_at >= {:since}",
			"-recorded_at",
			50,
			0,
			dbx.Params{
				"event": event,
				"user":  userID,
				"since": since.UTC(),
			},
		)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return false, err
		}
		for _, record := range records {
			var metadata map[string]any
			if err := record.UnmarshalJSONField("metadata", &metadata); err != nil {
				continue
			}
			if stored, _ := metadata["token_fingerprint"].(string); stored != "" && subtle.ConstantTimeCompare([]byte(stored), []byte(fingerprint)) == 1 {
				return true, nil
			}
		}
	}
	return false, nil
}

// TwoFactorConfirmed reports whether the token has passed two-factor step-up
// inside Laravel's password-confirmation window.
func TwoFactorConfirmed(app core.App, rawToken string, now time.Time) (bool, error) {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	record, err := VerifyRecentStaffToken(app, rawToken, StaffTokenDuration, now)
	if err != nil {
		return false, err
	}
	return twoFactorConfirmedSince(app, record.Id, TokenFingerprint(rawToken), now.Add(-TwoFactorConfirmWindow))
}
