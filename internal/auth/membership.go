package auth

import (
	"errors"
	"html"
	"net/mail"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/mailer"
)

// MemberChange reports the outcome of UpdateMemberAccess.
type MemberChange struct {
	Membership       *core.Record
	User             *core.Record
	PreviousRole     CompanyRole
	PreviousSections []string
	Changed          bool
	Downgraded       bool
}

// UpdateMemberAccess changes one active member's role and custom sections.
// Mirrors the Laravel companies.edit updateMember command and its authorization
// (member:update is owner-only), with the additional last-owner and
// self-modification guards the port enforces.
func UpdateMemberAccess(app core.App, companyID, actorID, targetUserID string, role CompanyRole, sections []string) (*MemberChange, error) {
	if !role.IsAssignable() {
		return nil, ErrInvalidRole
	}
	var sectionValues []string
	if role == RoleCustom {
		values, err := normalizeMemberSections(role, sections)
		if err != nil {
			return nil, err
		}
		sectionValues = values
	} else {
		// Laravel's updateMember stores null sections for every preset role,
		// even when the form sends a stale selection.
		sectionValues = []string{}
	}
	if strings.TrimSpace(targetUserID) == "" || targetUserID == strings.TrimSpace(actorID) {
		return nil, ErrCannotModifySelf
	}

	var change MemberChange
	txErr := app.RunInTransaction(func(txApp core.App) error {
		company, err := txApp.FindRecordById(CollectionCompanies, companyID)
		if err != nil || !IsCompanyActive(company) {
			return ErrCompanyInactive
		}
		actorMembership, err := FindActiveMembership(txApp, company.Id, actorID)
		if err != nil {
			return err
		}
		if !HasCompanyPermission(actorMembership, PermUpdateMember) {
			return ErrMemberPermissionDenied
		}

		target, err := txApp.FindFirstRecordByFilter(
			CollectionCompanyMembers,
			"company = {:company} && user = {:user} && active = true && revoked_at = ''",
			dbx.Params{"company": company.Id, "user": targetUserID},
		)
		if err != nil || target == nil {
			return ErrMemberNotFound
		}
		user, err := txApp.FindRecordById(CollectionUsers, targetUserID)
		if err != nil {
			return ErrMemberNotFound
		}

		previousRole := CompanyRole(target.GetString("role"))
		if !previousRole.IsValid() {
			return ErrInvalidRole
		}
		previousSections := target.GetStringSlice("sections")

		if previousRole == RoleOwner {
			owners, err := countActiveOwners(txApp, company.Id)
			if err != nil {
				return err
			}
			if owners <= 1 {
				return ErrLastOwner
			}
		}

		if previousRole == role && equalStringSlices(previousSections, sectionValues) {
			change = MemberChange{
				Membership:       target,
				User:             user,
				PreviousRole:     previousRole,
				PreviousSections: previousSections,
			}
			return nil
		}

		downgraded := role.Level() < previousRole.Level() ||
			(len(previousSections) > 0 && removedSection(previousSections, sectionValues))

		target.Set("role", string(role))
		target.Set("sections", sectionValues)
		if err := txApp.Save(target); err != nil {
			return err
		}

		if err := saveSecurityEvent(txApp, nil, securityEventInput{
			Event:           EventCompanyMemberRoleChanged,
			ActorCollection: CollectionUsers,
			ActorID:         actorID,
			UserID:          actorID,
			CompanyID:       company.Id,
			AttemptedEmail:  user.Email(),
			Metadata: map[string]any{
				"company_id":     company.Id,
				"target_user_id": user.Id,
				"from_role":      string(previousRole),
				"to_role":        string(role),
				"from_sections":  previousSections,
				"to_sections":    sectionValues,
			},
		}); err != nil {
			return err
		}

		if downgraded {
			if err := invalidateStaffSessionsTx(txApp, user, "membership_downgrade"); err != nil {
				return err
			}
		}

		change = MemberChange{
			Membership:       target,
			User:             user,
			PreviousRole:     previousRole,
			PreviousSections: previousSections,
			Changed:          true,
			Downgraded:       downgraded,
		}
		return nil
	})
	if txErr != nil {
		return nil, txErr
	}
	return &change, nil
}

// RemoveMember deactivates one active company membership. Mirrors Laravel's
// remove-member-modal removeMember command: member:remove is owner-only, and an
// owner can only be removed while another active owner remains.
func RemoveMember(app core.App, companyID, actorID, targetUserID string) (*core.Record, error) {
	if strings.TrimSpace(targetUserID) == "" || targetUserID == strings.TrimSpace(actorID) {
		return nil, ErrCannotModifySelf
	}

	var removed *core.Record
	txErr := app.RunInTransaction(func(txApp core.App) error {
		company, err := txApp.FindRecordById(CollectionCompanies, companyID)
		if err != nil || !IsCompanyActive(company) {
			return ErrCompanyInactive
		}
		actorMembership, err := FindActiveMembership(txApp, company.Id, actorID)
		if err != nil {
			return err
		}
		if !HasCompanyPermission(actorMembership, PermRemoveMember) {
			return ErrMemberPermissionDenied
		}

		target, err := txApp.FindFirstRecordByFilter(
			CollectionCompanyMembers,
			"company = {:company} && user = {:user} && active = true && revoked_at = ''",
			dbx.Params{"company": company.Id, "user": targetUserID},
		)
		if err != nil || target == nil {
			return ErrMemberNotFound
		}
		user, err := txApp.FindRecordById(CollectionUsers, targetUserID)
		if err != nil {
			return ErrMemberNotFound
		}

		if CompanyRole(target.GetString("role")) == RoleOwner {
			owners, err := countActiveOwners(txApp, company.Id)
			if err != nil {
				return err
			}
			if owners <= 1 {
				return ErrLastOwner
			}
		}

		target.Set("active", false)
		target.Set("revoked_at", time.Now().UTC())
		if err := txApp.Save(target); err != nil {
			return err
		}

		if err := invalidateStaffSessionsTx(txApp, user, "membership_removed"); err != nil {
			return err
		}

		if err := saveSecurityEvent(txApp, nil, securityEventInput{
			Event:           EventCompanyMemberRemoved,
			ActorCollection: CollectionUsers,
			ActorID:         actorID,
			UserID:          actorID,
			CompanyID:       company.Id,
			AttemptedEmail:  user.Email(),
			Metadata: map[string]any{
				"company_id":         company.Id,
				"removed_user_id":    user.Id,
				"removed_user_email": user.Email(),
			},
		}); err != nil {
			return err
		}

		removed = user
		return nil
	})
	if txErr != nil {
		return nil, txErr
	}
	return removed, nil
}

func countActiveOwners(app core.App, companyID string) (int, error) {
	var count int
	err := app.DB().NewQuery(`
		SELECT COUNT(*) FROM ` + CollectionCompanyMembers + `
		WHERE company = {:company} AND role = {:role} AND active = 1 AND revoked_at = ''
	`).Bind(dbx.Params{"company": companyID, "role": string(RoleOwner)}).Row(&count)
	return count, err
}

func normalizeMemberSections(role CompanyRole, sections []string) ([]string, error) {
	parsed := make([]Section, 0, len(sections))
	for _, raw := range sections {
		parsed = append(parsed, Section(strings.TrimSpace(raw)))
	}
	return normalizeInvitationSections(role, parsed)
}

func removedSection(previous, next []string) bool {
	remaining := make(map[string]struct{}, len(next))
	for _, value := range next {
		remaining[value] = struct{}{}
	}
	for _, value := range previous {
		if _, ok := remaining[value]; !ok {
			return true
		}
	}
	return false
}

func equalStringSlices(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// invalidateStaffSessionsTx rotates a staff account's tokenKey and clears
// pending MFA/OTP challenges so credentials provisioned under the old access
// level stop working on the next request (Laravel's AccessRevoker::forgetSessions).
func invalidateStaffSessionsTx(txApp core.App, user *core.Record, reason string) error {
	if user == nil {
		return ErrMemberNotFound
	}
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
		Event:           EventTokenKeyRotated,
		ActorCollection: CollectionUsers,
		ActorID:         user.Id,
		UserID:          user.Id,
		AttemptedEmail:  user.Email(),
		Metadata:        map[string]any{"reason": reason},
	})
}

// ---------------------------------------------------------------------------
// Invitation lookup, resend, preview and mail
// ---------------------------------------------------------------------------

// InvitationPreview is the public, token-keyed projection rendered by the
// invitation acceptance screen. It never exposes the token hash or inviter id.
type InvitationPreview struct {
	ID               string   `json:"id"`
	CompanyID        string   `json:"company_id"`
	CompanyName      string   `json:"company_name"`
	CompanySlug      string   `json:"company_slug"`
	Email            string   `json:"email"`
	Role             string   `json:"role"`
	Sections         []string `json:"sections"`
	InvitedByName    string   `json:"invited_by_name"`
	ExpiresAt        string   `json:"expires_at"`
	Status           string   `json:"status"`
	Expired          bool     `json:"expired"`
	Accepted         bool     `json:"accepted"`
	Cancelled        bool     `json:"cancelled"`
	RegistrationOpen bool     `json:"registration_open"`
}

// FindInvitationByToken resolves the plaintext invitation token to its locked,
// hashed record. Unknown tokens return ErrInvitationInvalid.
func FindInvitationByToken(app core.App, rawToken string) (*core.Record, error) {
	rawToken = strings.TrimSpace(rawToken)
	if rawToken == "" {
		return nil, ErrInvitationInvalid
	}
	submittedHash := hashOpaqueToken(rawToken)
	inv, err := app.FindFirstRecordByFilter(
		CollectionCompanyInvitations,
		"token_hash = {:hash}",
		dbx.Params{"hash": submittedHash},
	)
	if err != nil {
		return nil, ErrInvitationInvalid
	}
	storedHash := inv.GetString("token_hash")
	if len(storedHash) != len(submittedHash) || !constantTimeHexEqual(storedHash, submittedHash) {
		return nil, ErrInvitationInvalid
	}
	return inv, nil
}

// PreviewInvitation returns the public acceptance-screen projection. Expired,
// cancelled and already-accepted invitations still render their status instead
// of leaking an existence oracle through a 404.
func PreviewInvitation(app core.App, rawToken string) (InvitationPreview, error) {
	inv, err := FindInvitationByToken(app, rawToken)
	if err != nil {
		return InvitationPreview{}, err
	}
	company, err := app.FindRecordById(CollectionCompanies, inv.GetString("company"))
	if err != nil {
		return InvitationPreview{}, ErrInvitationInvalid
	}
	inviterName := ""
	if invitedBy := inv.GetString("invited_by"); invitedBy != "" {
		if inviter, findErr := app.FindRecordById(CollectionUsers, invitedBy); findErr == nil {
			inviterName = inviter.GetString("name")
		}
	}
	registrationOpen, err := RegistrationsEnabled(app)
	if err != nil {
		return InvitationPreview{}, err
	}
	expired := !inv.GetDateTime("expires_at").Time().After(time.Now().UTC())
	accepted := !inv.GetDateTime("accepted_at").IsZero()
	cancelled := !inv.GetDateTime("cancelled_at").IsZero()
	status := "pending"
	switch {
	case accepted:
		status = "accepted"
	case cancelled:
		status = "cancelled"
	case expired:
		status = "expired"
	}
	expiresAt := ""
	if value := inv.GetDateTime("expires_at"); !value.IsZero() {
		expiresAt = value.Time().UTC().Format(time.RFC3339)
	}
	return InvitationPreview{
		ID:               inv.Id,
		CompanyID:        company.Id,
		CompanyName:      company.GetString("name"),
		CompanySlug:      company.GetString("slug"),
		Email:            inv.GetString("normalized_email"),
		Role:             inv.GetString("role"),
		Sections:         inv.GetStringSlice("sections"),
		InvitedByName:    inviterName,
		ExpiresAt:        expiresAt,
		Status:           status,
		Expired:          expired,
		Accepted:         accepted,
		Cancelled:        cancelled,
		RegistrationOpen: registrationOpen,
	}, nil
}

// ResendInvitation rotates a pending invitation's token and extends its expiry,
// then returns the new one-time plaintext token for the mail link. Mirrors the
// Laravel invite modal's fresh now()->addDays(3) expiry.
func ResendInvitation(app core.App, companyID, invitationID, actorID string, ttl time.Duration) (*CreatedInvitation, error) {
	if ttl <= 0 {
		ttl = DefaultInvitationTTL
	}
	plainToken, err := generateOpaqueToken(32)
	if err != nil {
		return nil, err
	}
	tokenHash := hashOpaqueToken(plainToken)

	var record *core.Record
	txErr := app.RunInTransaction(func(txApp core.App) error {
		company, err := txApp.FindRecordById(CollectionCompanies, companyID)
		if err != nil || !IsCompanyActive(company) {
			return ErrCompanyInactive
		}
		inv, err := txApp.FindFirstRecordByFilter(
			CollectionCompanyInvitations,
			"id = {:id} && company = {:company}",
			dbx.Params{"id": invitationID, "company": company.Id},
		)
		if err != nil {
			return ErrInvitationInvalid
		}
		if !inv.GetDateTime("accepted_at").IsZero() {
			return ErrInvitationAlreadyAccepted
		}
		if !inv.GetDateTime("cancelled_at").IsZero() {
			return ErrInvitationCancelled
		}

		inv.Set("token_hash", tokenHash)
		inv.Set("expires_at", time.Now().UTC().Add(ttl))
		if err := txApp.Save(inv); err != nil {
			return err
		}
		if err := saveSecurityEvent(txApp, nil, securityEventInput{
			Event:           EventCompanyMemberInvited,
			ActorCollection: CollectionUsers,
			ActorID:         actorID,
			UserID:          actorID,
			CompanyID:       company.Id,
			AttemptedEmail:  inv.GetString("normalized_email"),
			Metadata: map[string]any{
				"company_id":       company.Id,
				"invitation_id":    inv.Id,
				"invitation_email": inv.GetString("normalized_email"),
				"role":             inv.GetString("role"),
				"resent":           true,
			},
		}); err != nil {
			return err
		}
		record = inv
		return nil
	})
	if txErr != nil {
		return nil, txErr
	}
	return &CreatedInvitation{Record: record, PlainToken: plainToken}, nil
}

// InvitationAcceptanceURL builds the public acceptance link sent by email.
func InvitationAcceptanceURL(app core.App, plainToken string) string {
	base := strings.TrimRight(strings.TrimSpace(app.Settings().Meta.AppURL), "/")
	if base == "" {
		base = "http://localhost:8090"
	}
	return base + "/invitations/" + strings.TrimSpace(plainToken) + "/accept"
}

// SendInvitationEmail delivers the invitation through PocketBase's MailClient.
// When SMTP is not configured the message is logged and skipped, matching the
// rest of the port's operator mail paths rather than failing invitation
// creation on a development install.
func SendInvitationEmail(app core.App, invitation *CreatedInvitation) (bool, error) {
	if app == nil || invitation == nil || invitation.Record == nil {
		return false, ErrInvitationInvalid
	}
	inv := invitation.Record
	company, err := app.FindRecordById(CollectionCompanies, inv.GetString("company"))
	if err != nil {
		return false, err
	}
	if !app.Settings().SMTP.Enabled {
		app.Logger().Info("SMTP is not configured; invitation email not sent",
			"company", company.GetString("slug"),
			"email", inv.GetString("normalized_email"),
			"invitation", inv.Id,
		)
		return false, nil
	}

	inviterName := "A teammate"
	if invitedBy := inv.GetString("invited_by"); invitedBy != "" {
		if inviter, findErr := app.FindRecordById(CollectionUsers, invitedBy); findErr == nil {
			inviterName = strings.TrimSpace(inviter.GetString("name"))
			if inviterName == "" {
				inviterName = inviter.Email()
			}
		}
	}
	companyName := strings.TrimSpace(company.GetString("name"))
	link := InvitationAcceptanceURL(app, invitation.PlainToken)
	subject := "You've been invited to join " + companyName
	text := inviterName + " has invited you to join the " + companyName + " company.\n\n" +
		"Accept invitation: " + link + "\n\n" +
		"This invitation expires on " + inv.GetDateTime("expires_at").Time().UTC().Format("January 2, 2006") + "."
	htmlBody := `<p>` + html.EscapeString(inviterName) + ` has invited you to join the ` +
		html.EscapeString(companyName) + ` company.</p><p><a href="` + html.EscapeString(link) +
		`">Accept invitation</a></p><p>This invitation expires on ` +
		inv.GetDateTime("expires_at").Time().UTC().Format("January 2, 2006") + `.</p>`

	from := app.Settings().Meta.SenderAddress
	fromName := app.Settings().Meta.SenderName
	if _, parseErr := mail.ParseAddress(from); parseErr != nil {
		from = "no-reply@localhost"
	}
	message := &mailer.Message{
		From:    mail.Address{Name: fromName, Address: from},
		To:      []mail.Address{{Address: inv.GetString("normalized_email")}},
		Subject: subject,
		Text:    text,
		HTML:    htmlBody,
	}
	if err := app.NewMailClient().Send(message); err != nil {
		return false, err
	}
	return true, nil
}

func constantTimeHexEqual(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	var diff byte
	for i := 0; i < len(a); i++ {
		diff |= a[i] ^ b[i]
	}
	return diff == 0
}

// InvitationErrorStatus maps auth invitation errors to the Laravel-style
// validation messages used by the acceptance page.
func InvitationErrorMessage(err error) string {
	switch {
	case errors.Is(err, ErrInvitationAlreadyAccepted):
		return "This invitation has already been accepted."
	case errors.Is(err, ErrInvitationExpired):
		return "This invitation has expired."
	case errors.Is(err, ErrInvitationCancelled):
		return "This invitation has been cancelled."
	case errors.Is(err, ErrInvitationEmailMismatch):
		return "This invitation was sent to a different email address."
	case errors.Is(err, ErrInvitationInvalid):
		return "This invitation link is not valid."
	case errors.Is(err, ErrCompanyInactive):
		return "This company is no longer available."
	default:
		return ""
	}
}
