package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/security"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/types"
	"github.com/golang-jwt/jwt/v5"
)

// CollectionStaffSessions records each staff sign-in by a one-way fingerprint
// of its bearer token. The registry lets the security screen list and revoke an
// individual device even though PocketBase auth tokens are stateless.
const CollectionStaffSessions = "staff_sessions"

// EventSessionRevoked is written when one listed device is signed out.
const EventSessionRevoked = "session_revoked"

// ErrSessionNotFound means the requested session is not the caller's.
var ErrSessionNotFound = errors.New("session not found")

// StaffSession is one listed sign-in.
type StaffSession struct {
	ID        string `json:"id"`
	IP        string `json:"ip"`
	UserAgent string `json:"user_agent"`
	LastSeen  string `json:"last_seen"`
	Created   string `json:"created"`
	Current   bool   `json:"current"`
}

// NewStaffSessionToken mints a normal refreshable staff auth token with a
// random sid claim. PocketBase's own NewAuthToken embeds only second-precision
// timestamps, so two devices signing in within the same second would otherwise
// share one token — and one device could not be revoked without the other.
func NewStaffSessionToken(record *core.Record) (string, error) {
	if record == nil || record.Collection() == nil || record.Collection().Name != CollectionUsers {
		return "", ErrTokenInvalid
	}
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	key := record.TokenKey() + record.Collection().AuthToken.Secret
	if key == "" {
		return "", ErrTokenInvalid
	}
	duration := record.Collection().AuthToken.DurationTime()
	if duration <= 0 {
		return "", ErrTokenInvalid
	}
	return security.NewJWT(jwt.MapClaims{
		core.TokenClaimType:         core.TokenTypeAuth,
		core.TokenClaimId:           record.Id,
		core.TokenClaimCollectionId: record.Collection().Id,
		core.TokenClaimRefreshable:  true,
		"sid":                       hex.EncodeToString(raw),
	}, key, duration)
}

// sessionFingerprint identifies a session by its signed sid claim. The token's
// own text does not: a signature's last characters can be altered without
// invalidating it, which would make a signed-out token look like another one.
func sessionFingerprint(rawToken string) string {
	claims, err := security.ParseUnverifiedJWT(strings.TrimSpace(rawToken))
	if err != nil {
		return ""
	}
	sid, _ := claims["sid"].(string)
	if sid == "" {
		return ""
	}
	sum := sha256.Sum256([]byte("staff-session:" + sid))
	return hex.EncodeToString(sum[:])
}

// RecordStaffSession stores or refreshes the session row for one bearer token.
// It is idempotent: the OTP completion and a later continuation token for the
// same token never duplicate a row.
func RecordStaffSession(app core.App, userID, rawToken, userAgent, ip string) error {
	if app == nil || userID == "" {
		return ErrTokenInvalid
	}
	fingerprint := sessionFingerprint(rawToken)
	if fingerprint == "" {
		return ErrTokenInvalid
	}
	col, err := app.FindCollectionByNameOrId(CollectionStaffSessions)
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	// The first completed password + emailed-code sign-in is this account's
	// native two-factor enrollment, the port's two_factor_confirmed_at.
	if user, err := app.FindRecordById(CollectionUsers, userID); err == nil &&
		user.GetDateTime("two_factor_enrolled_at").IsZero() {
		user.Set("two_factor_enrolled_at", now)
		if err := app.Save(user); err != nil {
			return err
		}
	}
	rec, err := app.FindFirstRecordByFilter(CollectionStaffSessions,
		"token_fingerprint = {:fingerprint}",
		dbx.Params{"fingerprint": fingerprint})
	switch {
	case errors.Is(err, sql.ErrNoRows):
		// A token lives StaffTokenDuration; older rows can no longer be used.
		if _, err := app.DB().NewQuery("DELETE FROM staff_sessions WHERE user = {:user} AND created < {:old}").
			Bind(dbx.Params{"user": userID, "old": now.Add(-2 * StaffTokenDuration).Format(types.DefaultDateLayout)}).Execute(); err != nil {
			return err
		}
		rec = core.NewRecord(col)
		rec.Set("user", userID)
		rec.Set("token_fingerprint", fingerprint)
		rec.Set("user_agent", truncateSessionText(userAgent, 500))
		rec.Set("ip", truncateSessionText(ip, 100))
		rec.Set("last_seen", now)
		return app.Save(rec)
	case err != nil:
		return err
	}
	// Another identity somehow replayed the same fingerprint; never reuse it.
	if rec.GetString("user") != userID {
		return ErrTokenInvalid
	}
	rec.Set("last_seen", now)
	if ua := truncateSessionText(userAgent, 500); ua != "" {
		rec.Set("user_agent", ua)
	}
	if ipText := truncateSessionText(ip, 100); ipText != "" {
		rec.Set("ip", ipText)
	}
	return app.Save(rec)
}

// RotateStaffSessionToken moves the listed row to a continuation token after a
// password change or other deliberate rotation, so the device the person is
// using does not appear as a separate stale session.
func RotateStaffSessionToken(app core.App, oldToken, newToken string) error {
	oldFingerprint := sessionFingerprint(oldToken)
	newFingerprint := sessionFingerprint(newToken)
	if oldFingerprint == "" || newFingerprint == "" || oldFingerprint == newFingerprint {
		return nil
	}
	rec, err := app.FindFirstRecordByFilter(CollectionStaffSessions,
		"token_fingerprint = {:fingerprint}",
		dbx.Params{"fingerprint": oldFingerprint})
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	rec.Set("token_fingerprint", newFingerprint)
	rec.Set("last_seen", time.Now().UTC())
	rec.Set("revoked_at", "")
	rec.Set("revoked_by_user", "")
	return app.Save(rec)
}

// RevokeStaffSession marks one of userID's sessions revoked. A session owned by
// another user is ErrSessionNotFound, never a cross-user revocation. The
// caller's current session cannot be revoked from this list; signing out is a
// separate operation that clears the local token.
func RevokeStaffSession(app core.App, userID, sessionID, actorID, currentToken string) error {
	if app == nil || userID == "" || sessionID == "" {
		return ErrSessionNotFound
	}
	rec, err := app.FindFirstRecordByFilter(CollectionStaffSessions,
		"id = {:id} && user = {:user}",
		dbx.Params{"id": sessionID, "user": userID})
	if errors.Is(err, sql.ErrNoRows) {
		return ErrSessionNotFound
	}
	if err != nil {
		return err
	}
	if rec.GetString("token_fingerprint") == sessionFingerprint(currentToken) {
		return fmt.Errorf("%w: the current session cannot be revoked here", ErrTokenInvalid)
	}
	if !rec.GetDateTime("revoked_at").IsZero() {
		return nil
	}
	rec.Set("revoked_at", time.Now().UTC())
	rec.Set("revoked_by_user", actorID)
	if err := app.Save(rec); err != nil {
		return err
	}
	return saveSecurityEvent(app, nil, securityEventInput{
		Event:           EventSessionRevoked,
		ActorCollection: CollectionUsers,
		ActorID:         actorID,
		UserID:          userID,
		Metadata:        map[string]any{"session_id": rec.Id},
	})
}

// RevokeOtherStaffSessions marks every recorded device except the continuing
// token as revoked. Logout-all already rotates the token key, so their tokens
// are cryptographically dead; this keeps the security list truthful.
func RevokeOtherStaffSessions(app core.App, userID, currentToken, actorID string) error {
	if app == nil || userID == "" {
		return nil
	}
	fingerprint := sessionFingerprint(currentToken)
	records, err := app.FindRecordsByFilter(CollectionStaffSessions,
		"user = {:user} && revoked_at = '' && token_fingerprint != {:fingerprint}",
		"-last_seen",
		500,
		0,
		dbx.Params{"user": userID, "fingerprint": fingerprint})
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	now := time.Now().UTC()
	for _, rec := range records {
		rec.Set("revoked_at", now)
		rec.Set("revoked_by_user", actorID)
		if err := app.Save(rec); err != nil {
			return err
		}
	}
	return nil
}

// ListStaffSessions returns the caller's recorded devices, newest activity
// first. Legacy tokens minted before the registry existed do not appear until
// their next sign-in.
func ListStaffSessions(app core.App, userID, currentToken string) ([]StaffSession, error) {
	records, err := app.FindRecordsByFilter(CollectionStaffSessions,
		"user = {:user} && revoked_at = ''",
		"-last_seen",
		200,
		0,
		dbx.Params{"user": userID})
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	current := sessionFingerprint(currentToken)
	out := make([]StaffSession, 0, len(records))
	for _, rec := range records {
		out = append(out, StaffSession{
			ID:        rec.Id,
			IP:        rec.GetString("ip"),
			UserAgent: rec.GetString("user_agent"),
			LastSeen:  rec.GetDateTime("last_seen").String(),
			Created:   rec.GetDateTime("created").String(),
			Current:   rec.GetString("token_fingerprint") == current,
		})
	}
	return out, nil
}

// StaffSessionRevocationGuard rejects a token whose recorded session was
// revoked, on every route, before any handler runs. Tokens without a registry
// row (superusers, portals, legacy staff tokens) are left to the route's own
// authentication.
func StaffSessionRevocationGuard(e *core.RequestEvent) error {
	if e.App == nil {
		return e.Next()
	}
	fingerprint := sessionFingerprint(requestToken(e.Request))
	if fingerprint == "" {
		return e.Next()
	}
	var revoked string
	err := e.App.DB().NewQuery(`
		SELECT revoked_at FROM staff_sessions WHERE token_fingerprint = {:fingerprint}
	`).Bind(dbx.Params{"fingerprint": fingerprint}).Row(&revoked)
	if errors.Is(err, sql.ErrNoRows) {
		return e.Next()
	}
	if err != nil {
		return e.InternalServerError("Couldn't verify the session.", err)
	}
	if strings.TrimSpace(revoked) != "" {
		return e.UnauthorizedError("This session has been signed out.", nil)
	}
	// Refresh last activity at most every five minutes.
	now := time.Now().UTC()
	_, _ = e.App.DB().NewQuery(`
		UPDATE staff_sessions SET last_seen = {:now}
		WHERE token_fingerprint = {:fingerprint}
		  AND revoked_at = ''
		  AND (last_seen = '' OR last_seen < {:stale})
	`).Bind(dbx.Params{
		"now":         now.Format(types.DefaultDateLayout),
		"fingerprint": fingerprint,
		"stale":       now.Add(-5 * time.Minute).Format(types.DefaultDateLayout),
	}).Execute()
	return e.Next()
}

func registerStaffSessionHooks(app core.App) {
	app.OnRecordAuthRequest(CollectionUsers).BindFunc(func(e *core.RecordAuthRequestEvent) error {
		switch e.AuthMethod {
		case core.MFAMethodPassword:
			if !StaffMFAConfigured(e.Collection) {
				return e.ForbiddenError("Staff sign-in requires both factors.", nil)
			}
			return e.Next()
		case core.MFAMethodOTP:
			// The OTP request hook already verified the password-first
			// challenge and reserved both factors for single use.
		case core.MFAMethodPasskey:
			// A verified passkey stands in for both factors.
			if err := completeStaffPasskeySignIn(e); err != nil {
				return err
			}
		default:
			return e.ForbiddenError("Staff sign-in requires both factors.", nil)
		}
		if e.Record == nil || strings.TrimSpace(e.Token) == "" {
			return e.ForbiddenError("Staff sign-in requires both factors.", nil)
		}
		if isHostedSignIn(e.RequestEvent) {
			// The OAuth2 server's hosted page turns this sign-in into an
			// authorization code; no staff session token is handed out.
			return e.Next()
		}
		token, err := NewStaffSessionToken(e.Record)
		if err != nil {
			return e.InternalServerError("Couldn't start the session.", err)
		}
		e.Token = token
		if err := RecordStaffSession(e.App, e.Record.Id, e.Token, e.Request.UserAgent(), e.RealIP()); err != nil {
			return e.InternalServerError("Couldn't record the sign-in.", err)
		}
		if e.AuthMethod == core.MFAMethodPasskey {
			if err := afterStaffPasskeySignIn(e); err != nil {
				return e.InternalServerError("Couldn't record the sign-in.", err)
			}
		}
		return e.Next()
	})

	app.OnServe().BindFunc(func(e *core.ServeEvent) error {
		e.Router.BindFunc(StaffSessionRevocationGuard)
		return e.Next()
	})
}

// requestToken reads the token the way PocketBase does: the "Bearer" scheme is
// optional.
func requestToken(r *http.Request) string {
	if r == nil {
		return ""
	}
	token := r.Header.Get("Authorization")
	if len(token) > 7 && strings.EqualFold(token[:7], "Bearer ") {
		return token[7:]
	}
	return token
}

func truncateSessionText(value string, max int) string {
	value = strings.TrimSpace(value)
	if len([]rune(value)) <= max {
		return value
	}
	return string([]rune(value)[:max])
}
