package auth

import (
	"database/sql"
	"errors"
	"strings"
	"sync/atomic"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/security"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/types"
	"github.com/golang-jwt/jwt/v5"
	"golang.org/x/crypto/bcrypt"
)

// Employee portal password sign-in.
//
// The password belongs to one company enrollment, not to the mailbox: the
// bcrypt hash lives on the company's portal_contact_links row and the issued
// session is bound to that company. Emailed-code sessions have no row in the
// session table and keep their existing access.
const (
	// PortalPasswordHashField is the hidden portal_contact_links column that
	// stores the bcrypt hash. It is never serialized by an API response.
	PortalPasswordHashField = "portal_password_hash"

	// CollectionPortalPasswordSessions stores server-side password session
	// bindings. The table is excluded from backups.
	CollectionPortalPasswordSessions = "ll_portal_password_sessions"

	// PortalPasswordSessionClaim marks a PocketBase auth token as a password
	// session. Its value is the opaque session id; only its SHA-256 hash is
	// stored.
	PortalPasswordSessionClaim = "llPortalPasswordSession"

	// PortalPasswordBcryptCost matches Laravel's default bcrypt work factor.
	PortalPasswordBcryptCost = 12

	// PortalPasswordMaxBytes is bcrypt's hard input limit. A longer password is
	// refused instead of being silently truncated.
	PortalPasswordMaxBytes = 72
)

// portalPasswordDummyHash is compared for every credential refusal that has no
// stored hash, so unknown addresses do the same bcrypt work as known ones.
// It is a bcrypt hash of an unrelated random phrase and never matches input.
const portalPasswordDummyHash = "$2a$12$IOMpBYrwrGIDPlrmd.q51OVakfzeL0NdBmMqvrPwhvvk5IYZdA/Aa"

// HashPortalPassword validates bcrypt's byte limit and returns a bcrypt hash.
func HashPortalPassword(password string) (string, error) {
	if len([]byte(password)) > PortalPasswordMaxBytes {
		return "", ErrPasswordTooLong
	}
	hash, err := hashPasswordWithCost(password, PortalPasswordBcryptCost)
	if err != nil {
		return "", err
	}
	return hash, nil
}

// CheckPortalPassword verifies a plain password against a stored hash. An empty
// hash still performs one bcrypt comparison against the dummy hash and fails,
// so a missing password cannot be distinguished from a wrong one by work.
func CheckPortalPassword(hash, password string) bool {
	if hash == "" {
		compareDummyPassword(password)
		return false
	}
	if len([]byte(password)) > PortalPasswordMaxBytes {
		// bcrypt refuses long input anyway; spend the same comparison on a
		// truncated dummy so a too-long guess cannot succeed by prefix.
		compareDummyPassword(password)
		return false
	}
	return comparePasswordHash(hash, password)
}

var portalPasswordCompareHook atomic.Pointer[func()]

// SetPortalPasswordCompareHook lets a test observe when a password is compared.
func SetPortalPasswordCompareHook(hook func()) { portalPasswordCompareHook.Store(&hook) }

// PortalPasswordHashSet reports whether an enrollment has a password.
func PortalPasswordHashSet(link *core.Record) bool {
	return link != nil && strings.TrimSpace(link.GetString(PortalPasswordHashField)) != ""
}

// NewPortalPasswordSessionToken issues a PocketBase auth token carrying the
// password-session claim and stores the session binding to companyID. The
// caller should run it in the same transaction that changed the password or
// verified the credentials.
func NewPortalPasswordSessionToken(app core.App, account *core.Record, companyID string, now time.Time) (string, error) {
	if app == nil || account == nil || account.Collection() == nil {
		return "", ErrIneligibleAccount
	}
	audience, ok := PortalAudienceForCollection(account.Collection().Name)
	if !ok {
		return "", ErrInvalidAudience
	}
	companyID = strings.TrimSpace(companyID)
	if companyID == "" {
		return "", ErrCompanyInactive
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}

	sessionID := security.RandomString(48)
	duration := account.Collection().AuthToken.DurationTime()
	if duration <= 0 {
		return "", ErrTokenInvalid
	}
	key := account.TokenKey() + account.Collection().AuthToken.Secret
	if key == "" {
		return "", ErrTokenInvalid
	}
	token, err := security.NewJWT(jwt.MapClaims{
		core.TokenClaimType:         core.TokenTypeAuth,
		core.TokenClaimId:           account.Id,
		core.TokenClaimCollectionId: account.Collection().Id,
		core.TokenClaimRefreshable:  false,
		PortalPasswordSessionClaim:  sessionID,
	}, key, duration)
	if err != nil {
		return "", err
	}

	col, err := app.FindCachedCollectionByNameOrId(CollectionPortalPasswordSessions)
	if err != nil {
		return "", err
	}
	if _, err := app.NonconcurrentDB().NewQuery(
		"DELETE FROM " + CollectionPortalPasswordSessions + " WHERE expires_at <= {:now}",
	).Bind(dbx.Params{"now": now.UTC().Format(types.DefaultDateLayout)}).Execute(); err != nil {
		return "", err
	}
	rec := core.NewRecord(col)
	rec.Set("audience", string(audience))
	rec.Set("account_id", account.Id)
	rec.Set("company", companyID)
	rec.Set("session_hash", hashOpaqueToken(sessionID))
	rec.Set("expires_at", now.Add(duration).UTC())
	if err := app.Save(rec); err != nil {
		return "", err
	}
	return token, nil
}

// PortalPasswordSessionCompany resolves the company a password-session token
// was issued for. A token without the claim is an emailed-code session and
// returns an empty binding with no error. A token with the claim whose session
// row is missing, expired or for another account is invalid: deleting the row
// immediately revokes the token.
func PortalPasswordSessionCompany(app core.App, rawToken, accountID string, now time.Time) (string, error) {
	rawToken = strings.TrimSpace(rawToken)
	if rawToken == "" {
		return "", ErrTokenInvalid
	}
	claims, err := security.ParseUnverifiedJWT(rawToken)
	if err != nil {
		return "", ErrTokenInvalid
	}
	rawSession, exists := claims[PortalPasswordSessionClaim]
	if !exists {
		return "", nil
	}
	sessionID, ok := rawSession.(string)
	if !ok || strings.TrimSpace(sessionID) == "" {
		return "", ErrTokenInvalid
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}

	rec, err := app.FindFirstRecordByFilter(
		CollectionPortalPasswordSessions,
		"session_hash = {:hash} && account_id = {:account}",
		dbx.Params{"hash": hashOpaqueToken(sessionID), "account": accountID},
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return "", ErrTokenInvalid
		}
		return "", err
	}
	if !rec.GetDateTime("expires_at").Time().After(now.UTC()) {
		return "", ErrTokenInvalid
	}
	return rec.GetString("company"), nil
}

// DeletePortalPasswordSessionsForAccount removes every password session row for
// an account. Used when a password change rotates the token key.
func DeletePortalPasswordSessionsForAccount(app core.App, accountID string) error {
	if app == nil || strings.TrimSpace(accountID) == "" {
		return nil
	}
	_, err := app.NonconcurrentDB().NewQuery(
		"DELETE FROM " + CollectionPortalPasswordSessions + " WHERE account_id = {:account}",
	).Bind(dbx.Params{"account": accountID}).Execute()
	return err
}

func hashPasswordWithCost(password string, cost int) (string, error) {
	hash, err := bcrypt.GenerateFromPassword([]byte(password), cost)
	if err != nil {
		return "", err
	}
	return string(hash), nil
}

func comparePasswordHash(hash, password string) bool {
	if hook := portalPasswordCompareHook.Load(); hook != nil && *hook != nil {
		(*hook)()
	}
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) == nil
}

func compareDummyPassword(password string) {
	if hook := portalPasswordCompareHook.Load(); hook != nil && *hook != nil {
		(*hook)()
	}
	raw := []byte(password)
	if len(raw) > PortalPasswordMaxBytes {
		raw = raw[:PortalPasswordMaxBytes]
	}
	_ = bcrypt.CompareHashAndPassword([]byte(portalPasswordDummyHash), raw)
}
