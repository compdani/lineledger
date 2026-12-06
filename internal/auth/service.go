package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/security"
	"github.com/spf13/cast"
)

// ---------------------------------------------------------------------------
// Live eligibility, roles, and memberships
// ---------------------------------------------------------------------------

// IsStaffActiveNotDisabled reports whether a staff record is active and not
// administratively disabled (independent of email verification).
func IsStaffActiveNotDisabled(record *core.Record) bool {
	if record == nil || record.Collection() == nil || record.Collection().Name != CollectionUsers {
		return false
	}
	return record.GetBool("active") && record.GetDateTime("disabled_at").IsZero()
}

// IsStaffEligible reports whether a staff record is verified, active, and not disabled.
func IsStaffEligible(record *core.Record) bool {
	return IsStaffActiveNotDisabled(record) && record.Verified()
}

// IsCompanyActive reports whether a company record is active and not soft-deleted.
func IsCompanyActive(company *core.Record) bool {
	if company == nil || company.Collection() == nil || company.Collection().Name != CollectionCompanies {
		return false
	}
	return company.GetBool("active") && company.GetDateTime("deleted_at").IsZero()
}

// IsPortalAccountEligible checks live eligibility for a portal auth account:
// the account must belong to the audience's collection, have active=true and
// has_active_link=true, and have at least one active portal_contact_links row
// attached to an active, non-deleted company.
func IsPortalAccountEligible(app core.App, audience PortalAudience, account *core.Record) (bool, error) {
	if !audience.IsValid() || account == nil || account.Collection() == nil {
		return false, nil
	}
	if account.Collection().Name != audience.CollectionName() {
		return false, nil
	}
	if !account.GetBool("active") || !account.GetBool("has_active_link") {
		return false, nil
	}

	return hasLiveActivePortalLink(app, audience, account.Id)
}

func hasLiveActivePortalLink(app core.App, audience PortalAudience, accountID string) (bool, error) {
	var exists int
	err := app.DB().NewQuery(`
		SELECT 1
		FROM ` + CollectionPortalContactLinks + ` l
		INNER JOIN ` + CollectionCompanies + ` c ON c.id = l.company
		WHERE l.audience = {:audience}
		  AND l.account_id = {:accountId}
		  AND l.status = {:status}
		  AND c.active = 1
		  AND c.deleted_at = ''
		LIMIT 1
	`).Bind(dbx.Params{
		"audience":  string(audience),
		"accountId": accountID,
		"status":    PortalLinkActive,
	}).Row(&exists)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return exists > 0, nil
}

// FindActiveMembership reloads live staff, company, and company_members rows
// and returns the membership only when all three are active and eligible.
func FindActiveMembership(app core.App, companyID, userID string) (*core.Record, error) {
	user, err := app.FindRecordById(CollectionUsers, userID)
	if err != nil || !IsStaffEligible(user) {
		return nil, ErrIneligibleAccount
	}

	company, err := app.FindRecordById(CollectionCompanies, companyID)
	if err != nil || !IsCompanyActive(company) {
		return nil, ErrCompanyInactive
	}

	membership, err := app.FindFirstRecordByFilter(
		CollectionCompanyMembers,
		"company = {:company} && user = {:user} && active = true && revoked_at = ''",
		dbx.Params{
			"company": companyID,
			"user":    userID,
		},
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrMembershipNotFound
		}
		return nil, err
	}

	return membership, nil
}

// CanAccessSection reports whether an active membership record grants section.
func CanAccessSection(membership *core.Record, section Section) bool {
	if membership == nil || !membership.GetBool("active") || !membership.GetDateTime("revoked_at").IsZero() {
		return false
	}
	if !section.IsValid() {
		return false
	}
	role := CompanyRole(membership.GetString("role"))
	if !role.IsValid() {
		return false
	}
	if role == RoleOwner {
		return true
	}
	return slices.Contains(EffectiveSections(role, membership.GetStringSlice("sections")), section)
}

// HasCompanyPermission reports whether an active membership record grants perm.
func HasCompanyPermission(membership *core.Record, perm CompanyPermission) bool {
	if membership == nil || !membership.GetBool("active") || !membership.GetDateTime("revoked_at").IsZero() {
		return false
	}
	role := CompanyRole(membership.GetString("role"))
	return role.HasPermission(perm)
}

// ---------------------------------------------------------------------------
// Logout-all, token-key rotation, suspension, and step-up verification
// ---------------------------------------------------------------------------

// LogoutAll rotates the auth record's tokenKey and clears all pending MFAs
// (PocketBase's built-in hook clears pending OTPs on tokenKey rotation),
// immediately invalidating every existing auth and protected-file token for
// that identity. Administrative revocation uses this. A staff member signing
// out other devices uses LogoutOtherSessions so the caller keeps a session.
func LogoutAll(app core.App, collectionName, recordID, reason string) error {
	if !isAppAuthCollection(collectionName) {
		return fmt.Errorf("unsupported auth collection %q", collectionName)
	}

	return app.RunInTransaction(func(txApp core.App) error {
		_, err := rotateAuthTokens(txApp, collectionName, recordID, reason)
		return err
	})
}

// LogoutOtherSessions matches Laravel's logoutOtherDevices. Rotation
// invalidates every auth and file token already issued for the identity,
// including the bearer that called the endpoint, because PocketBase signs
// them all with one tokenKey. The returned token is signed with the new key
// and is the caller's current session. Every other device stays signed out.
func LogoutOtherSessions(app core.App, collectionName, recordID, reason string) (string, error) {
	if !isAppAuthCollection(collectionName) {
		return "", fmt.Errorf("unsupported auth collection %q", collectionName)
	}

	var token string
	err := app.RunInTransaction(func(txApp core.App) error {
		rec, err := rotateAuthTokens(txApp, collectionName, recordID, reason)
		if err != nil {
			return err
		}
		token, err = NewStaffSessionToken(rec)
		return err
	})
	if err != nil {
		return "", err
	}
	return token, nil
}

// RotateAuthRecordTokensTx invalidates every auth token for a record by rotating
// its tokenKey and clears pending OTP/MFA challenges. The caller must provide an
// active transaction; password changes use it to sign out every other session.
func RotateAuthRecordTokensTx(txApp core.App, collectionName, recordID, reason string) (*core.Record, error) {
	if !isAppAuthCollection(collectionName) {
		return nil, fmt.Errorf("unsupported auth collection %q", collectionName)
	}
	return rotateAuthTokens(txApp, collectionName, recordID, reason)
}

func rotateAuthTokens(txApp core.App, collectionName, recordID, reason string) (*core.Record, error) {
	rec, err := txApp.FindRecordById(collectionName, recordID)
	if err != nil {
		return nil, err
	}

	rec.RefreshTokenKey()
	if err := txApp.Save(rec); err != nil {
		return nil, err
	}
	// Save writes the generated tokenKey. Reload so a continuation token is
	// signed with the key that was stored, not the pre-refresh value.
	rec, err = txApp.FindRecordById(collectionName, recordID)
	if err != nil {
		return nil, err
	}

	if err := txApp.DeleteAllMFAsByRecord(rec); err != nil {
		return nil, err
	}
	if err := txApp.DeleteAllOTPsByRecord(rec); err != nil {
		return nil, err
	}

	userID := ""
	if collectionName == CollectionUsers {
		userID = rec.Id
	}

	if err := saveSecurityEvent(txApp, nil, securityEventInput{
		Event:           EventLogoutAll,
		ActorCollection: collectionName,
		ActorID:         rec.Id,
		UserID:          userID,
		AttemptedEmail:  rec.Email(),
		Metadata:        map[string]any{"reason": reason},
	}); err != nil {
		return nil, err
	}
	return rec, nil
}

// SuspendStaff deactivates a staff account, records disabled_at/reason, rotates
// its tokenKey, clears pending challenges, and records a user_disabled event.
func SuspendStaff(app core.App, userID, actorID, reason string) error {
	return app.RunInTransaction(func(txApp core.App) error {
		user, err := txApp.FindRecordById(CollectionUsers, userID)
		if err != nil {
			return err
		}

		user.Set("active", false)
		user.Set("disabled_at", time.Now().UTC())
		user.Set("disabled_reason", strings.TrimSpace(reason))
		user.RefreshTokenKey()

		if err := txApp.Save(user); err != nil {
			return err
		}
		if err := txApp.DeleteAllMFAsByRecord(user); err != nil {
			return err
		}
		if err := txApp.DeleteAllOTPsByRecord(user); err != nil {
			return err
		}

		return saveSecurityEvent(txApp, nil, securityEventInput{
			Event:           EventUserDisabled,
			ActorCollection: CollectionUsers,
			ActorID:         actorID,
			UserID:          user.Id,
			AttemptedEmail:  user.Email(),
			Metadata:        map[string]any{"reason": strings.TrimSpace(reason)},
		})
	})
}

// EnableStaff re-enables a previously suspended staff account and logs user_enabled.
func EnableStaff(app core.App, userID, actorID string) error {
	return app.RunInTransaction(func(txApp core.App) error {
		user, err := txApp.FindRecordById(CollectionUsers, userID)
		if err != nil {
			return err
		}

		user.Set("active", true)
		user.Set("disabled_at", "")
		user.Set("disabled_reason", "")
		if err := txApp.Save(user); err != nil {
			return err
		}

		return saveSecurityEvent(txApp, nil, securityEventInput{
			Event:           EventUserEnabled,
			ActorCollection: CollectionUsers,
			ActorID:         actorID,
			UserID:          user.Id,
			AttemptedEmail:  user.Email(),
		})
	})
}

// RotateCollectionAuthSecret rotates the signing secret for an app auth
// collection, immediately invalidating all existing auth tokens for that collection.
func RotateCollectionAuthSecret(app core.App, collectionName string) error {
	if !isAppAuthCollection(collectionName) {
		return fmt.Errorf("unsupported auth collection %q", collectionName)
	}

	col, err := app.FindCollectionByNameOrId(collectionName)
	if err != nil {
		return err
	}
	col.AuthToken.Secret = security.RandomString(50)
	return app.Save(col)
}

// VerifyRecentStaffToken verifies a PocketBase-signed staff auth token and
// enforces migration plan item 12.4 for privileged step-up actions:
//   - verified by PocketBase (signature, expiry, live tokenKey)
//   - belongs to the staff "users" collection (not superuser or portal)
//   - live staff record is verified, active, and not disabled
//   - normal refreshable token (rejects static/impersonation tokens)
//   - derived issue time (exp - AuthToken.Duration) is within maxAge of now
func VerifyRecentStaffToken(app core.App, rawToken string, maxAge time.Duration, now time.Time) (*core.Record, error) {
	if maxAge <= 0 {
		maxAge = StepUpMaxAge
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}

	token := strings.TrimSpace(rawToken)
	if strings.HasPrefix(strings.ToLower(token), "bearer ") {
		token = strings.TrimSpace(token[7:])
	}
	if token == "" {
		return nil, ErrTokenInvalid
	}

	record, err := app.FindAuthRecordByToken(token, core.TokenTypeAuth)
	if err != nil || record == nil {
		return nil, ErrTokenInvalid
	}

	if record.Collection().Name != CollectionUsers {
		return nil, ErrTokenInvalid
	}

	if !IsStaffEligible(record) {
		return nil, ErrIneligibleAccount
	}

	claims, err := security.ParseUnverifiedJWT(token)
	if err != nil {
		return nil, ErrTokenInvalid
	}

	if !cast.ToBool(claims[core.TokenClaimRefreshable]) {
		return nil, ErrTokenNotRefreshable
	}

	expUnix := cast.ToInt64(claims["exp"])
	if expUnix <= 0 {
		return nil, ErrTokenInvalid
	}

	lifetime := record.Collection().AuthToken.DurationTime()
	if lifetime <= 0 {
		return nil, ErrTokenInvalid
	}

	issuedAt := time.Unix(expUnix, 0).UTC().Add(-lifetime)
	// Reject tokens minted in the future beyond minor clock skew (e.g. a custom
	// longer-lived token whose derived issue time would appear artificially recent).
	if issuedAt.After(now.UTC().Add(time.Minute)) {
		return nil, ErrTokenInvalid
	}

	if now.UTC().Sub(issuedAt) > maxAge {
		return nil, ErrTokenTooOld
	}

	return record, nil
}

// ---------------------------------------------------------------------------
// Site settings (public registration gate)
// ---------------------------------------------------------------------------

// RegistrationsEnabled reports whether public staff registration is currently open.
// Defaults to closed (false) if the site_settings row is absent.
func RegistrationsEnabled(app core.App) (bool, error) {
	rec, err := app.FindFirstRecordByFilter(
		CollectionSiteSettings,
		"key = {:key}",
		dbx.Params{"key": SiteSettingRegistrationsEnabled},
	)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return rec.GetBool("enabled"), nil
}

// SetRegistrationsEnabled toggles public staff registration in site_settings.
func SetRegistrationsEnabled(app core.App, enabled bool) error {
	return app.RunInTransaction(func(txApp core.App) error {
		rec, err := txApp.FindFirstRecordByFilter(
			CollectionSiteSettings,
			"key = {:key}",
			dbx.Params{"key": SiteSettingRegistrationsEnabled},
		)
		if errors.Is(err, sql.ErrNoRows) {
			col, colErr := txApp.FindCachedCollectionByNameOrId(CollectionSiteSettings)
			if colErr != nil {
				return colErr
			}
			rec = core.NewRecord(col)
			rec.Set("key", SiteSettingRegistrationsEnabled)
		} else if err != nil {
			return err
		}

		rec.Set("enabled", enabled)
		rec.Set("value", enabled)
		return txApp.Save(rec)
	})
}

// ---------------------------------------------------------------------------
// Company invitations (hashed single-use transactional redemption)
// ---------------------------------------------------------------------------

// CreateInvitationInput defines parameters for creating a company invitation.
type CreateInvitationInput struct {
	CompanyID string
	Email     string
	Role      CompanyRole
	Sections  []Section
	InvitedBy string
	TTL       time.Duration
}

// CreatedInvitation returns the persisted invitation record alongside the
// one-time plaintext token to send via email (never stored in the database).
type CreatedInvitation struct {
	Record     *core.Record
	PlainToken string
}

// CreateInvitation persists a new company invitation with a SHA-256 hashed
// opaque token and records a company_member_invited security event.
func CreateInvitation(app core.App, in CreateInvitationInput) (*CreatedInvitation, error) {
	normEmail := NormalizeEmail(in.Email)
	if normEmail == "" || !strings.Contains(normEmail, "@") {
		return nil, ErrInvalidEmail
	}
	if !in.Role.IsAssignable() {
		return nil, ErrInvalidRole
	}

	sectionValues, err := normalizeInvitationSections(in.Role, in.Sections)
	if err != nil {
		return nil, err
	}

	ttl := in.TTL
	if ttl <= 0 {
		ttl = DefaultInvitationTTL
	}

	plainToken, err := generateOpaqueToken(32)
	if err != nil {
		return nil, err
	}
	tokenHash := hashOpaqueToken(plainToken)

	var created *core.Record

	txErr := app.RunInTransaction(func(txApp core.App) error {
		company, err := txApp.FindRecordById(CollectionCompanies, in.CompanyID)
		if err != nil || !IsCompanyActive(company) {
			return ErrCompanyInactive
		}

		now := time.Now().UTC()

		_, err = txApp.FindFirstRecordByFilter(CollectionCompanyMembers,
			"company = {:company} && user.email = {:email} && active = true && revoked_at = ''",
			dbx.Params{"company": in.CompanyID, "email": normEmail})
		if err == nil {
			return ErrAlreadyCompanyMember
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}

		// Cancel any expired pending invitations for the same company + email so a
		// fresh invitation can be issued cleanly without tripping the pending unique index.
		existing, err := txApp.FindFirstRecordByFilter(
			CollectionCompanyInvitations,
			"company = {:company} && normalized_email = {:email} && accepted_at = '' && cancelled_at = ''",
			dbx.Params{
				"company": in.CompanyID,
				"email":   normEmail,
			},
		)
		if err == nil && existing != nil {
			if existing.GetDateTime("expires_at").Time().After(now) {
				return ErrInvitationDuplicate
			}
			existing.Set("cancelled_at", now)
			if err := txApp.Save(existing); err != nil {
				return err
			}
		} else if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}

		col, err := txApp.FindCachedCollectionByNameOrId(CollectionCompanyInvitations)
		if err != nil {
			return err
		}

		rec := core.NewRecord(col)
		rec.Set("company", in.CompanyID)
		rec.Set("email", normEmail)
		rec.Set("normalized_email", normEmail)
		rec.Set("role", string(in.Role))
		rec.Set("sections", sectionValues)
		rec.Set("token_hash", tokenHash)
		if in.InvitedBy != "" {
			rec.Set("invited_by", in.InvitedBy)
		}
		rec.Set("expires_at", now.Add(ttl))

		if err := txApp.Save(rec); err != nil {
			if strings.Contains(strings.ToLower(err.Error()), "unique constraint") {
				return ErrInvitationDuplicate
			}
			return err
		}

		if err := saveSecurityEvent(txApp, nil, securityEventInput{
			Event:           EventCompanyMemberInvited,
			ActorCollection: CollectionUsers,
			ActorID:         in.InvitedBy,
			UserID:          in.InvitedBy,
			CompanyID:       in.CompanyID,
			AttemptedEmail:  normEmail,
			Metadata: map[string]any{
				"invitation_id": rec.Id,
				"role":          string(in.Role),
			},
		}); err != nil {
			return err
		}

		created = rec
		return nil
	})
	if txErr != nil {
		return nil, txErr
	}

	return &CreatedInvitation{
		Record:     created,
		PlainToken: plainToken,
	}, nil
}

// CancelInvitation cancels a pending invitation and logs company_invitation_cancelled.
func CancelInvitation(app core.App, invitationID, actorID string) error {
	return app.RunInTransaction(func(txApp core.App) error {
		inv, err := txApp.FindRecordById(CollectionCompanyInvitations, invitationID)
		if err != nil {
			return ErrInvitationInvalid
		}
		if !inv.GetDateTime("accepted_at").IsZero() {
			return ErrInvitationAlreadyAccepted
		}
		if !inv.GetDateTime("cancelled_at").IsZero() {
			return nil
		}

		inv.Set("cancelled_at", time.Now().UTC())
		if err := txApp.Save(inv); err != nil {
			return err
		}

		return saveSecurityEvent(txApp, nil, securityEventInput{
			Event:           EventCompanyInvitationCancelled,
			ActorCollection: CollectionUsers,
			ActorID:         actorID,
			UserID:          actorID,
			CompanyID:       inv.GetString("company"),
			AttemptedEmail:  inv.GetString("normalized_email"),
			Metadata:        map[string]any{"invitation_id": inv.Id},
		})
	})
}

// RedeemInvitation redeems an invitation exactly once inside a single database
// transaction, comparing the SHA-256 token hash in constant time and verifying
// that the receiving staff account is verified, active, and matches the invited email.
func RedeemInvitation(app core.App, userID, rawToken string) (*core.Record, error) {
	var membership *core.Record
	txErr := app.RunInTransaction(func(txApp core.App) error {
		var err error
		membership, err = redeemInvitationTx(txApp, userID, rawToken)
		return err
	})
	if txErr != nil {
		return nil, txErr
	}
	return membership, nil
}

// redeemInvitationTx is the transactional core shared by RedeemInvitation and
// invitation-link registration.
func redeemInvitationTx(txApp core.App, userID, rawToken string) (*core.Record, error) {
	rawToken = strings.TrimSpace(rawToken)
	if rawToken == "" {
		return nil, ErrInvitationInvalid
	}

	submittedHash := hashOpaqueToken(rawToken)
	var membership *core.Record

	user, err := txApp.FindRecordById(CollectionUsers, userID)
	if err != nil || !IsStaffEligible(user) {
		return nil, ErrIneligibleAccount
	}

	inv, err := txApp.FindFirstRecordByFilter(
		CollectionCompanyInvitations,
		"token_hash = {:hash}",
		dbx.Params{"hash": submittedHash},
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrInvitationInvalid
		}
		return nil, err
	}

	storedHash := inv.GetString("token_hash")
	if len(storedHash) != len(submittedHash) ||
		subtle.ConstantTimeCompare([]byte(storedHash), []byte(submittedHash)) != 1 {
		return nil, ErrInvitationInvalid
	}

	if !inv.GetDateTime("accepted_at").IsZero() {
		return nil, ErrInvitationAlreadyAccepted
	}
	if !inv.GetDateTime("cancelled_at").IsZero() {
		return nil, ErrInvitationCancelled
	}

	now := time.Now().UTC()
	if !inv.GetDateTime("expires_at").Time().After(now) {
		return nil, ErrInvitationExpired
	}

	if NormalizeEmail(user.Email()) != inv.GetString("normalized_email") {
		return nil, ErrInvitationEmailMismatch
	}

	companyID := inv.GetString("company")
	company, err := txApp.FindRecordById(CollectionCompanies, companyID)
	if err != nil || !IsCompanyActive(company) {
		return nil, ErrCompanyInactive
	}

	inv.Set("accepted_at", now)
	inv.Set("accepted_by", user.Id)
	if err := txApp.Save(inv); err != nil {
		return nil, err
	}

	existing, err := txApp.FindFirstRecordByFilter(
		CollectionCompanyMembers,
		"company = {:company} && user = {:user}",
		dbx.Params{
			"company": companyID,
			"user":    user.Id,
		},
	)
	if errors.Is(err, sql.ErrNoRows) {
		membersCol, colErr := txApp.FindCachedCollectionByNameOrId(CollectionCompanyMembers)
		if colErr != nil {
			return nil, colErr
		}
		member := core.NewRecord(membersCol)
		member.Set("company", companyID)
		member.Set("user", user.Id)
		member.Set("role", inv.GetString("role"))
		member.Set("sections", inv.GetStringSlice("sections"))
		member.Set("active", true)
		member.Set("revoked_at", "")
		if err := txApp.Save(member); err != nil {
			return nil, err
		}
		membership = member
	} else if err != nil {
		return nil, err
	} else {
		if existing.GetBool("active") && existing.GetDateTime("revoked_at").IsZero() {
			membership = existing
			return membership, nil
		}
		existing.Set("role", inv.GetString("role"))
		existing.Set("sections", inv.GetStringSlice("sections"))
		existing.Set("active", true)
		existing.Set("revoked_at", "")
		if err := txApp.Save(existing); err != nil {
			return nil, err
		}
		membership = existing
	}

	return membership, saveSecurityEvent(txApp, nil, securityEventInput{
		Event:           EventCompanyMemberJoined,
		ActorCollection: CollectionUsers,
		ActorID:         user.Id,
		UserID:          user.Id,
		CompanyID:       companyID,
		AttemptedEmail:  user.Email(),
		Metadata: map[string]any{
			"invitation_id": inv.Id,
			"role":          membership.GetString("role"),
		},
	})
}

// ---------------------------------------------------------------------------
// Portal contact enrollment, ambiguity reconciliation, revocation, and lookup
// ---------------------------------------------------------------------------

// EnrollPortalContactInput defines explicit staff enrollment of an eligible
// customer or employee contact into its corresponding OTP-only portal.
type EnrollPortalContactInput struct {
	Audience    PortalAudience
	CompanyID   string
	ContactRef  string
	Email       string
	DisplayName string
	EnrolledBy  string
}

// PortalEnrollResult reports the outcome of EnrollPortalContact.
type PortalEnrollResult struct {
	Account   *core.Record
	Link      *core.Record
	Ambiguous bool
}

// PortalAccessContext holds the server-resolved tenant, portal identity, and
// active contact link for an authorized portal request.
type PortalAccessContext struct {
	Audience   PortalAudience
	Company    *core.Record
	Account    *core.Record
	Link       *core.Record
	ContactRef string
}

// EnrollPortalContact explicitly enrolls an eligible contact into a portal
// audience within a company:
//   - Uses one PocketBase portal identity per normalized email per audience.
//   - Enforces unique active (audience, company, account).
//   - If the same normalized email in the same company is already actively
//     linked to a different contact, moves both links into "reconciliation"
//     status and suspends access until explicitly resolved.
//   - If the same contact previously held an active link to a different email,
//     revokes the prior link immediately and rotates the prior account's
//     tokenKey if it has no remaining valid links.
func EnrollPortalContact(app core.App, in EnrollPortalContactInput) (*PortalEnrollResult, error) {
	if !in.Audience.IsValid() {
		return nil, ErrInvalidAudience
	}
	normEmail := NormalizeEmail(in.Email)
	if normEmail == "" || !strings.Contains(normEmail, "@") {
		return nil, ErrInvalidEmail
	}
	contactRef := strings.TrimSpace(in.ContactRef)
	if contactRef == "" {
		return nil, errors.New("contact_ref is required")
	}

	// An automated send enrolls without a person.
	actorCollection := CollectionUsers
	if in.EnrolledBy == "" {
		actorCollection = ""
	}

	var result PortalEnrollResult

	txErr := app.RunInTransaction(func(txApp core.App) error {
		company, err := txApp.FindRecordById(CollectionCompanies, in.CompanyID)
		if err != nil || !IsCompanyActive(company) {
			return ErrCompanyInactive
		}

		now := time.Now().UTC()

		account, err := findOrCreatePortalAccountTx(txApp, in.Audience, normEmail, in.DisplayName)
		if err != nil {
			return err
		}

		// If this contact already had a current link under a different account
		// (address changed), revoke the prior link immediately and rotate the
		// prior account's tokenKey when it has no remaining valid links.
		priorContactLink, err := txApp.FindFirstRecordByFilter(
			CollectionPortalContactLinks,
			"audience = {:audience} && company = {:company} && contact_ref = {:contact} && status != {:revoked}",
			dbx.Params{
				"audience": string(in.Audience),
				"company":  in.CompanyID,
				"contact":  contactRef,
				"revoked":  PortalLinkRevoked,
			},
		)
		if err == nil && priorContactLink != nil {
			if priorContactLink.GetString("account_id") == account.Id {
				// Preserve the existing active or pending link on retry.
				if err := syncPortalAccountLinkStateTx(txApp, in.Audience, account.Id, false); err != nil {
					return err
				}
				reloaded, reloadErr := txApp.FindRecordById(in.Audience.CollectionName(), account.Id)
				if reloadErr != nil {
					return reloadErr
				}
				result = PortalEnrollResult{Account: reloaded, Link: priorContactLink, Ambiguous: priorContactLink.GetString("status") == PortalLinkReconciliation}
				return nil
			}

			priorAccountID := priorContactLink.GetString("account_id")
			priorContactLink.Set("status", PortalLinkRevoked)
			priorContactLink.Set("revoked_at", now)
			priorContactLink.Set("revoked_by", in.EnrolledBy)
			priorContactLink.Set("revoked_reason", "contact_email_changed")
			if err := txApp.Save(priorContactLink); err != nil {
				return err
			}
			if err := syncPortalAccountLinkStateTx(txApp, in.Audience, priorAccountID, true); err != nil {
				return err
			}
			if err := saveSecurityEvent(txApp, nil, securityEventInput{
				Event:           EventPortalLinkRevoked,
				ActorCollection: actorCollection,
				ActorID:         in.EnrolledBy,
				UserID:          in.EnrolledBy,
				CompanyID:       in.CompanyID,
				AttemptedEmail:  priorContactLink.GetString("normalized_email"),
				Metadata: map[string]any{
					"audience":    string(in.Audience),
					"contact_ref": contactRef,
					"reason":      "contact_email_changed",
				},
			}); err != nil {
				return err
			}
		} else if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}

		// Detect ambiguity: another contact in the same tenant already owns an
		// active or reconciliation link for this normalized email + audience.
		conflictingLinks, err := txApp.FindRecordsByFilter(
			CollectionPortalContactLinks,
			"audience = {:audience} && company = {:company} && account_id = {:account} && (status = {:active} || status = {:recon}) && contact_ref != {:contact}",
			"",
			0,
			0,
			dbx.Params{
				"audience": string(in.Audience),
				"company":  in.CompanyID,
				"account":  account.Id,
				"active":   PortalLinkActive,
				"recon":    PortalLinkReconciliation,
				"contact":  contactRef,
			},
		)
		if err != nil {
			return err
		}

		linksCol, err := txApp.FindCachedCollectionByNameOrId(CollectionPortalContactLinks)
		if err != nil {
			return err
		}

		if len(conflictingLinks) > 0 {
			for _, existing := range conflictingLinks {
				if existing.GetString("status") != PortalLinkReconciliation {
					existing.Set("status", PortalLinkReconciliation)
					existing.Set("reconciliation_reason", "duplicate_tenant_email")
					if err := txApp.Save(existing); err != nil {
						return err
					}
				}
			}

			link := newPortalLinkRecord(linksCol, in, account.Id, normEmail, contactRef, PortalLinkReconciliation, now)
			link.Set("reconciliation_reason", "duplicate_tenant_email")
			if err := txApp.Save(link); err != nil {
				return err
			}

			if err := syncPortalAccountLinkStateTx(txApp, in.Audience, account.Id, true); err != nil {
				return err
			}
			reloaded, err := txApp.FindRecordById(in.Audience.CollectionName(), account.Id)
			if err != nil {
				return err
			}

			if err := saveSecurityEvent(txApp, nil, securityEventInput{
				Event:           EventPortalLinkReconciliation,
				ActorCollection: actorCollection,
				ActorID:         in.EnrolledBy,
				UserID:          in.EnrolledBy,
				CompanyID:       in.CompanyID,
				AttemptedEmail:  normEmail,
				Metadata: map[string]any{
					"audience":    string(in.Audience),
					"contact_ref": contactRef,
					"link_id":     link.Id,
				},
			}); err != nil {
				return err
			}

			result = PortalEnrollResult{
				Account:   reloaded,
				Link:      link,
				Ambiguous: true,
			}
			return nil
		}

		link := newPortalLinkRecord(linksCol, in, account.Id, normEmail, contactRef, PortalLinkActive, now)
		if err := txApp.Save(link); err != nil {
			return err
		}

		if !account.GetBool("active") {
			account.Set("active", true)
		}
		account.Set("has_active_link", true)
		if err := txApp.Save(account); err != nil {
			return err
		}

		if err := saveSecurityEvent(txApp, nil, securityEventInput{
			Event:           EventPortalLinkEnrolled,
			ActorCollection: actorCollection,
			ActorID:         in.EnrolledBy,
			UserID:          in.EnrolledBy,
			CompanyID:       in.CompanyID,
			AttemptedEmail:  normEmail,
			Metadata: map[string]any{
				"audience":    string(in.Audience),
				"contact_ref": contactRef,
				"link_id":     link.Id,
			},
		}); err != nil {
			return err
		}

		result = PortalEnrollResult{
			Account:   account,
			Link:      link,
			Ambiguous: false,
		}
		return nil
	})
	if txErr != nil {
		return nil, txErr
	}

	return &result, nil
}

// RevokePortalContactLink immediately revokes any active or reconciliation
// portal links for a contact in a company, updates has_active_link on affected
// portal identities, and rotates tokenKey (clearing pending OTPs/MFAs) whenever
// an identity has zero remaining valid active links.
func RevokePortalContactLink(app core.App, audience PortalAudience, companyID, contactRef, actorID, reason string) error {
	if !audience.IsValid() {
		return ErrInvalidAudience
	}
	contactRef = strings.TrimSpace(contactRef)
	if contactRef == "" {
		return errors.New("contact_ref is required")
	}

	return app.RunInTransaction(func(txApp core.App) error {
		links, err := txApp.FindRecordsByFilter(
			CollectionPortalContactLinks,
			"audience = {:audience} && company = {:company} && contact_ref = {:contact} && status != {:revoked}",
			"",
			0,
			0,
			dbx.Params{
				"audience": string(audience),
				"company":  companyID,
				"contact":  contactRef,
				"revoked":  PortalLinkRevoked,
			},
		)
		if err != nil {
			return err
		}

		now := time.Now().UTC()
		affectedAccounts := make(map[string]struct{}, len(links))

		for _, link := range links {
			link.Set("status", PortalLinkRevoked)
			link.Set("revoked_at", now)
			if actorID != "" {
				link.Set("revoked_by", actorID)
			}
			link.Set("revoked_reason", strings.TrimSpace(reason))
			if err := txApp.Save(link); err != nil {
				return err
			}

			affectedAccounts[link.GetString("account_id")] = struct{}{}

			if err := saveSecurityEvent(txApp, nil, securityEventInput{
				Event:           EventPortalLinkRevoked,
				ActorCollection: CollectionUsers,
				ActorID:         actorID,
				UserID:          actorID,
				CompanyID:       companyID,
				AttemptedEmail:  link.GetString("normalized_email"),
				Metadata: map[string]any{
					"audience":    string(audience),
					"contact_ref": contactRef,
					"link_id":     link.Id,
					"reason":      strings.TrimSpace(reason),
				},
			}); err != nil {
				return err
			}
		}

		for accountID := range affectedAccounts {
			if err := syncPortalAccountLinkStateTx(txApp, audience, accountID, true); err != nil {
				return err
			}
		}

		return nil
	})
}

// ResolvePortalLinkAmbiguity explicitly resolves a same-tenant duplicate email
// reconciliation by activating the link for chosenContactRef and revoking all
// other pending reconciliation links for that (audience, company, email).
func ResolvePortalLinkAmbiguity(
	app core.App,
	audience PortalAudience,
	companyID string,
	email string,
	chosenContactRef string,
	actorID string,
) (*core.Record, error) {
	if !audience.IsValid() {
		return nil, ErrInvalidAudience
	}
	normEmail := NormalizeEmail(email)
	chosenContactRef = strings.TrimSpace(chosenContactRef)
	if normEmail == "" || chosenContactRef == "" {
		return nil, ErrPortalAccessDenied
	}

	var activated *core.Record

	txErr := app.RunInTransaction(func(txApp core.App) error {
		company, err := txApp.FindRecordById(CollectionCompanies, companyID)
		if err != nil || !IsCompanyActive(company) {
			return ErrCompanyInactive
		}

		links, err := txApp.FindRecordsByFilter(
			CollectionPortalContactLinks,
			"audience = {:audience} && company = {:company} && normalized_email = {:email} && (status = {:recon} || status = {:active})",
			"",
			0,
			0,
			dbx.Params{
				"audience": string(audience),
				"company":  companyID,
				"email":    normEmail,
				"recon":    PortalLinkReconciliation,
				"active":   PortalLinkActive,
			},
		)
		if err != nil {
			return err
		}
		if len(links) == 0 {
			return ErrPortalAccessDenied
		}

		now := time.Now().UTC()
		var chosen *core.Record
		for _, link := range links {
			if link.GetString("contact_ref") == chosenContactRef {
				chosen = link
				continue
			}
			link.Set("status", PortalLinkRevoked)
			link.Set("revoked_at", now)
			if actorID != "" {
				link.Set("revoked_by", actorID)
			}
			link.Set("revoked_reason", "reconciliation_rejected")
			if err := txApp.Save(link); err != nil {
				return err
			}
		}

		if chosen == nil {
			return ErrPortalAccessDenied
		}

		chosen.Set("status", PortalLinkActive)
		chosen.Set("reconciliation_reason", "")
		if err := txApp.Save(chosen); err != nil {
			return err
		}

		accountID := chosen.GetString("account_id")
		account, err := txApp.FindRecordById(audience.CollectionName(), accountID)
		if err != nil {
			return err
		}
		if !account.GetBool("active") {
			account.Set("active", true)
			if err := txApp.Save(account); err != nil {
				return err
			}
		}
		if err := syncPortalAccountLinkStateTx(txApp, audience, chosen.GetString("account_id"), false); err != nil {
			return err
		}

		if err := saveSecurityEvent(txApp, nil, securityEventInput{
			Event:           EventPortalLinkEnrolled,
			ActorCollection: CollectionUsers,
			ActorID:         actorID,
			UserID:          actorID,
			CompanyID:       companyID,
			AttemptedEmail:  normEmail,
			Metadata: map[string]any{
				"audience":    string(audience),
				"contact_ref": chosenContactRef,
				"link_id":     chosen.Id,
				"resolved":    true,
			},
		}); err != nil {
			return err
		}

		activated = chosen
		return nil
	})
	if txErr != nil {
		return nil, txErr
	}

	return activated, nil
}

// ResolvePortalAccess resolves a requested tenant slug and active portal
// contact link strictly on the server for an authenticated portal account.
func ResolvePortalAccess(app core.App, audience PortalAudience, accountID, companySlug string) (*PortalAccessContext, error) {
	if !audience.IsValid() {
		return nil, ErrInvalidAudience
	}

	account, err := app.FindRecordById(audience.CollectionName(), accountID)
	if err != nil || !account.Verified() || !account.GetBool("active") || !account.GetBool("has_active_link") {
		return nil, ErrPortalAccessDenied
	}

	company, err := app.FindFirstRecordByFilter(
		CollectionCompanies,
		"slug = {:slug}",
		dbx.Params{"slug": strings.TrimSpace(companySlug)},
	)
	if err != nil || !IsCompanyActive(company) {
		return nil, ErrPortalAccessDenied
	}

	link, err := app.FindFirstRecordByFilter(
		CollectionPortalContactLinks,
		"audience = {:audience} && company = {:company} && account_id = {:account} && status = {:status}",
		dbx.Params{
			"audience": string(audience),
			"company":  company.Id,
			"account":  account.Id,
			"status":   PortalLinkActive,
		},
	)
	if err != nil {
		return nil, ErrPortalAccessDenied
	}

	return &PortalAccessContext{
		Audience:   audience,
		Company:    company,
		Account:    account,
		Link:       link,
		ContactRef: link.GetString("contact_ref"),
	}, nil
}

// ---------------------------------------------------------------------------
// Internal helpers
// ---------------------------------------------------------------------------

func isAppAuthCollection(name string) bool {
	return name == CollectionUsers || name == CollectionCustomerPortal || name == CollectionEmployeePortal
}

func normalizeInvitationSections(role CompanyRole, sections []Section) ([]string, error) {
	if role != RoleCustom {
		if len(sections) > 0 {
			return nil, ErrInvalidSections
		}
		return []string{}, nil
	}
	if len(sections) == 0 {
		return nil, ErrInvalidSections
	}

	seen := make(map[string]struct{}, len(sections))
	out := make([]string, 0, len(sections))
	for _, s := range sections {
		if !s.IsValid() {
			return nil, ErrInvalidSections
		}
		v := string(s)
		if _, dup := seen[v]; dup {
			continue
		}
		seen[v] = struct{}{}
		out = append(out, v)
	}
	return out, nil
}

func generateOpaqueToken(numBytes int) (string, error) {
	buf := make([]byte, numBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

func hashOpaqueToken(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

func findOrCreatePortalAccountTx(
	txApp core.App,
	audience PortalAudience,
	normEmail, displayName string,
) (*core.Record, error) {
	colName := audience.CollectionName()
	col, err := txApp.FindCachedCollectionByNameOrId(colName)
	if err != nil {
		return nil, err
	}

	existing, err := txApp.FindAuthRecordByEmail(col, normEmail)
	if err == nil && existing != nil {
		return existing, nil
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}

	rec := core.NewRecord(col)
	rec.SetEmail(normEmail)
	rec.Set("name", strings.TrimSpace(displayName))
	rec.Set("active", true)
	rec.Set("has_active_link", false)
	rec.SetVerified(false)
	rec.SetRandomPassword()

	if err := txApp.Save(rec); err != nil {
		return nil, err
	}
	return rec, nil
}

func newPortalLinkRecord(
	col *core.Collection,
	in EnrollPortalContactInput,
	accountID, normEmail, contactRef, status string,
	now time.Time,
) *core.Record {
	link := core.NewRecord(col)
	link.Set("audience", string(in.Audience))
	link.Set("company", in.CompanyID)
	link.Set(in.Audience.LinkAccountField(), accountID)
	link.Set("account_id", accountID)
	link.Set("normalized_email", normEmail)
	link.Set("contact_ref", contactRef)
	link.Set("status", status)
	if in.EnrolledBy != "" {
		link.Set("enrolled_by", in.EnrolledBy)
	}
	link.Set("enrolled_at", now)
	return link
}

func syncPortalAccountLinkStateTx(txApp core.App, audience PortalAudience, accountID string, rotateWhenNone bool) error {
	account, err := txApp.FindRecordById(audience.CollectionName(), accountID)
	if err != nil {
		return err
	}

	hasActive, err := hasLiveActivePortalLink(txApp, audience, accountID)
	if err != nil {
		return err
	}

	changed := account.GetBool("has_active_link") != hasActive
	account.Set("has_active_link", hasActive)

	rotated := false
	if !hasActive && rotateWhenNone {
		account.RefreshTokenKey()
		changed = true
		rotated = true
	}

	if changed {
		if err := txApp.Save(account); err != nil {
			return err
		}
	}

	if rotated {
		if err := txApp.DeleteAllMFAsByRecord(account); err != nil {
			return err
		}
		if err := txApp.DeleteAllOTPsByRecord(account); err != nil {
			return err
		}
		if err := saveSecurityEvent(txApp, nil, securityEventInput{
			Event:           EventTokenKeyRotated,
			ActorCollection: audience.CollectionName(),
			ActorID:         account.Id,
			AttemptedEmail:  account.Email(),
			Metadata: map[string]any{
				"audience": string(audience),
				"reason":   "no_remaining_active_links",
			},
		}); err != nil {
			return err
		}
	}

	return nil
}
