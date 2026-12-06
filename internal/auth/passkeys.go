package auth

import (
	"database/sql"
	"errors"
	"net/http"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/types"
)

const (
	// StaffMFARule asks for the emailed code after every staff sign-in except
	// a passkey. A passkey already proves possession and user verification.
	StaffMFARule = `@request.context != "passkey"`

	EventPasskeyAdded   = "passkey_added"
	EventPasskeyRemoved = "passkey_removed"

	// PasskeyEnrollmentWindow is how long after a full password + emailed-code
	// sign-in the session may add a passkey without another step-up.
	PasskeyEnrollmentWindow = 15 * time.Minute

	// passkeyStepUpMaxAge bounds how old the passkey sign-in handed to
	// ConfirmStaffTwoFactorWithPasskey may be.
	passkeyStepUpMaxAge = 2 * time.Minute
)

// ErrPasskeyEnrollmentStale means the session is too old to add a passkey.
var ErrPasskeyEnrollmentStale = errors.New("confirm with your emailed code before adding a passkey")

// StaffMFAConfigured reports whether the staff collection still asks every
// password sign-in for the emailed code.
func StaffMFAConfigured(users *core.Collection) bool {
	return users != nil && users.MFA.Enabled && (users.MFA.Rule == "" || users.MFA.Rule == StaffMFARule)
}

// PasskeyEnrollmentAllowed reports whether the session behind rawToken may add
// a passkey: it either finished a password + emailed-code sign-in within
// PasskeyEnrollmentWindow, or passed a two-factor step-up inside its window.
// A stolen long-lived token alone cannot plant a passkey on the account.
func PasskeyEnrollmentAllowed(app core.App, userID, rawToken string, now time.Time) (bool, error) {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	fingerprint := sessionFingerprint(rawToken)
	if fingerprint != "" {
		var created string
		err := app.DB().NewQuery(`
			SELECT created FROM staff_sessions
			WHERE token_fingerprint = {:fingerprint} AND user = {:user} AND revoked_at = ''
		`).Bind(dbx.Params{"fingerprint": fingerprint, "user": userID}).Row(&created)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return false, err
		}
		if err == nil {
			if at, err := types.ParseDateTime(created); err == nil && !at.IsZero() &&
				now.Sub(at.Time()) <= PasskeyEnrollmentWindow {
				return true, nil
			}
		}
	}
	confirmed, err := TwoFactorConfirmedAt(app, rawToken, now)
	if err != nil {
		return false, nil
	}
	return !confirmed.IsZero(), nil
}

// passkeyEnrollmentGuard stops a staff session from starting or finishing a
// passkey registration unless PasskeyEnrollmentAllowed.
func passkeyEnrollmentGuard(e *core.RequestEvent) error {
	if e.Request.Method != http.MethodPost {
		return e.Next()
	}
	path := e.Request.URL.Path
	if !strings.HasPrefix(path, "/api/collections/") ||
		(!strings.HasSuffix(path, "/request-passkey-registration") && !strings.HasSuffix(path, "/confirm-passkey-registration")) {
		return e.Next()
	}
	if e.Auth == nil || e.Auth.Collection() == nil || e.Auth.Collection().Name != CollectionUsers {
		// Other collections keep passkeys off; PocketBase answers them.
		return e.Next()
	}
	allowed, err := PasskeyEnrollmentAllowed(e.App, e.Auth.Id, requestToken(e.Request), time.Now().UTC())
	if err != nil {
		return e.InternalServerError("Couldn't check the session.", err)
	}
	if !allowed {
		return e.ForbiddenError(ErrPasskeyEnrollmentStale.Error(), map[string]any{"code": "two_factor_required"})
	}
	return e.Next()
}

// completeStaffPasskeySignIn loads the live account behind a verified passkey
// assertion. The staff session hook then mints the session token.
func completeStaffPasskeySignIn(e *core.RecordAuthRequestEvent) error {
	if !e.Collection.Passkey.Enabled || !StaffMFAConfigured(e.Collection) || e.Record == nil {
		return e.ForbiddenError("Passkey sign-in is not available.", nil)
	}
	live, err := e.App.FindRecordById(CollectionUsers, e.Record.Id)
	if err != nil || !IsStaffEligible(live) {
		recordSecurityEvent(e.App, e.RequestEvent, securityEventInput{
			Event: EventLoginFailed, ActorCollection: CollectionUsers, ActorID: e.Record.Id, UserID: e.Record.Id,
			AttemptedEmail: e.Record.Email(), Metadata: map[string]any{"method": core.MFAMethodPasskey, "reason": "ineligible"},
		})
		return e.ForbiddenError("The account is not eligible to authenticate.", nil)
	}
	e.Record = live
	return nil
}

// afterStaffPasskeySignIn records the sign-in. A passkey is possession plus
// user verification, so the new session starts with its two-factor step-up
// already confirmed.
func afterStaffPasskeySignIn(e *core.RecordAuthRequestEvent) error {
	if err := RecordStaffTwoFactorConfirmed(e.App, e.Record, e.Token, time.Now().UTC()); err != nil {
		return err
	}
	recordSecurityEvent(e.App, e.RequestEvent, securityEventInput{
		Event: EventLoginSucceeded, ActorCollection: CollectionUsers, ActorID: e.Record.Id, UserID: e.Record.Id,
		AttemptedEmail: e.Record.Email(), Metadata: map[string]any{"method": core.MFAMethodPasskey},
	})
	return nil
}

// ConfirmStaffTwoFactorWithPasskey carries the step-up of a passkey sign-in
// made moments ago by the same person onto the caller's session, then signs
// that passkey session out. The browser proves the passkey through the native
// auth-with-passkey route, so the WebAuthn checks stay PocketBase's own.
func ConfirmStaffTwoFactorWithPasskey(app core.App, user *core.Record, rawToken, passkeyToken string) error {
	if app == nil || user == nil || user.Collection() == nil || user.Collection().Name != CollectionUsers {
		return ErrTokenInvalid
	}
	now := time.Now().UTC()
	passkeyToken = strings.TrimSpace(passkeyToken)
	if passkeyToken == "" || passkeyToken == strings.TrimSpace(rawToken) {
		return ErrTwoFactorInvalid
	}
	signedIn, err := VerifyRecentStaffToken(app, passkeyToken, passkeyStepUpMaxAge, now)
	if err != nil || signedIn.Id != user.Id {
		return ErrTwoFactorInvalid
	}
	fingerprint := sessionFingerprint(passkeyToken)
	if fingerprint == "" {
		return ErrTwoFactorInvalid
	}
	return app.RunInTransaction(func(tx core.App) error {
		events, err := tx.FindRecordsByFilter(CollectionSecurityEvents,
			"event = {:event} && user = {:user} && recorded_at >= {:since}", "-recorded_at", 20, 0,
			dbx.Params{"event": EventLoginSucceeded, "user": user.Id, "since": now.Add(-passkeyStepUpMaxAge)})
		if err != nil {
			return err
		}
		viaPasskey := false
		for _, event := range events {
			var metadata map[string]any
			if event.UnmarshalJSONField("metadata", &metadata) == nil && metadata["method"] == core.MFAMethodPasskey {
				viaPasskey = true
				break
			}
		}
		confirmed, err := TwoFactorConfirmedAt(tx, passkeyToken, now)
		if err != nil || !viaPasskey || confirmed.IsZero() || now.Sub(confirmed) > passkeyStepUpMaxAge {
			return ErrTwoFactorInvalid
		}
		// Single use: the passkey session is signed out as it is spent.
		result, err := tx.DB().NewQuery(`
			UPDATE staff_sessions SET revoked_at = {:now}
			WHERE token_fingerprint = {:fingerprint} AND user = {:user} AND revoked_at = ''
		`).Bind(dbx.Params{"now": now.Format(types.DefaultDateLayout), "fingerprint": fingerprint, "user": user.Id}).Execute()
		if err != nil {
			return err
		}
		if n, _ := result.RowsAffected(); n != 1 {
			return ErrTwoFactorInvalid
		}
		return RecordStaffTwoFactorConfirmed(tx, user, rawToken, now)
	})
}

func registerPasskeyHooks(app core.App) {
	app.OnServe().BindFunc(func(e *core.ServeEvent) error {
		// Default priority: runs after PocketBase has loaded e.Auth.
		e.Router.BindFunc(passkeyEnrollmentGuard)
		return e.Next()
	})

	app.OnModelAfterCreateSuccess(core.CollectionNamePasskeys).BindFunc(func(e *core.ModelEvent) error {
		recordPasskeyEvent(e, EventPasskeyAdded)
		return e.Next()
	})
	app.OnModelAfterDeleteSuccess(core.CollectionNamePasskeys).BindFunc(func(e *core.ModelEvent) error {
		recordPasskeyEvent(e, EventPasskeyRemoved)
		return e.Next()
	})
}

func recordPasskeyEvent(e *core.ModelEvent, event string) {
	var passkey *core.Record
	switch model := e.Model.(type) {
	case *core.Record:
		passkey = model
	case core.RecordProxy:
		passkey = model.ProxyRecord()
	default:
		return
	}
	users, err := e.App.FindCachedCollectionByNameOrId(CollectionUsers)
	if err != nil || passkey.GetString("collectionRef") != users.Id {
		return
	}
	userID := passkey.GetString("recordRef")
	in := securityEventInput{
		Event: event, ActorCollection: CollectionUsers, ActorID: userID, UserID: userID,
		Metadata: map[string]any{"passkey_id": passkey.Id, "name": passkey.GetString("name")},
	}
	if user, err := e.App.FindRecordById(users, userID); err == nil {
		in.AttemptedEmail = user.Email()
	}
	recordSecurityEvent(e.App, nil, in)
}
