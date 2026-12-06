package auth

import (
	"context"
	"database/sql"
	"errors"
	"net/mail"
	"strings"
	"time"
	"unicode/utf8"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/project"
)

// InvitationRegistrationInput is the public invitation-link registration body.
// Terms must be accepted because Laravel's Fortify CreateNewUser records both
// legal documents on every public signup.
type InvitationRegistrationInput struct {
	Name            string
	Email           string
	Password        string
	PasswordConfirm string
	Terms           bool
	IPAddress       string
	UserAgent       string
}

// InvitationRegistrationResult reports the new staff identity and membership.
type InvitationRegistrationResult struct {
	User       *core.Record
	Membership *core.Record
	Company    *core.Record
}

// RegisterInvitationUser creates a staff identity from a valid invitation token
// and redeems the invitation in one transaction. Laravel has no dedicated
// invitation registration route (invitees use Fortify /register and then accept
// with a verified account); the port keeps the same registrations-enabled and
// legal-acceptance gates while treating possession of the emailed invitation
// token as mailbox proof, so the new account starts verified.
func RegisterInvitationUser(app core.App, rawToken string, in InvitationRegistrationInput) (*InvitationRegistrationResult, error) {
	return RegisterInvitationUserContext(context.Background(), app, rawToken, in)
}

// RegisterInvitationUserContext is RegisterInvitationUser with the caller's
// request context so the optional compromised-password check is cancellable.
func RegisterInvitationUserContext(ctx context.Context, app core.App, rawToken string, in InvitationRegistrationInput) (*InvitationRegistrationResult, error) {
	enabled, err := RegistrationsEnabled(app)
	if err != nil {
		return nil, err
	}
	if !enabled {
		return nil, ErrRegistrationsClosed
	}

	normEmail := NormalizeEmail(in.Email)
	if normEmail == "" || !validStaffEmail(normEmail) {
		return nil, ErrInvalidEmail
	}
	name := strings.TrimSpace(in.Name)
	if name == "" || utf8.RuneCountInString(name) > 255 {
		return nil, ErrInvalidName
	}
	if in.Password != in.PasswordConfirm {
		return nil, ErrPasswordMismatch
	}
	if err := ValidateNewStaffPassword(ctx, in.Password); err != nil {
		return nil, err
	}
	if !in.Terms {
		return nil, ErrTermsNotAccepted
	}

	var result InvitationRegistrationResult
	txErr := app.RunInTransaction(func(txApp core.App) error {
		inv, err := FindInvitationByToken(txApp, rawToken)
		if err != nil {
			return err
		}
		if !inv.GetDateTime("accepted_at").IsZero() {
			return ErrInvitationAlreadyAccepted
		}
		if !inv.GetDateTime("cancelled_at").IsZero() {
			return ErrInvitationCancelled
		}
		if !inv.GetDateTime("expires_at").Time().After(time.Now().UTC()) {
			return ErrInvitationExpired
		}
		if normEmail != inv.GetString("normalized_email") {
			return ErrInvitationEmailMismatch
		}
		company, err := txApp.FindRecordById(CollectionCompanies, inv.GetString("company"))
		if err != nil || !IsCompanyActive(company) {
			return ErrCompanyInactive
		}

		usersCol, err := txApp.FindCachedCollectionByNameOrId(CollectionUsers)
		if err != nil {
			return err
		}
		if existing, findErr := txApp.FindAuthRecordByEmail(usersCol, normEmail); findErr == nil && existing != nil {
			return ErrEmailAlreadyRegistered
		} else if findErr != nil && !errors.Is(findErr, sql.ErrNoRows) {
			return findErr
		}

		user := core.NewRecord(usersCol)
		user.Set("name", name)
		user.SetEmail(normEmail)
		user.SetPassword(in.Password)
		user.Set("active", true)
		user.Set("site_admin", false)
		user.Set("disabled_at", "")
		user.Set("disabled_reason", "")
		user.SetVerified(true)
		if err := txApp.Save(user); err != nil {
			if strings.Contains(strings.ToLower(err.Error()), "unique constraint") {
				return ErrEmailAlreadyRegistered
			}
			return err
		}

		if err := recordLegalAcceptances(txApp, user.Id, in.IPAddress, truncateString(in.UserAgent, 512),
			project.TermsVersion, project.PrivacyVersion); err != nil {
			return err
		}
		if err := saveSecurityEvent(txApp, nil, securityEventInput{
			Event:           EventSignupCompleted,
			ActorCollection: CollectionUsers,
			ActorID:         user.Id,
			UserID:          user.Id,
			CompanyID:       company.Id,
			AttemptedEmail:  user.Email(),
			Metadata:        map[string]any{"invitation_id": inv.Id, "via": "invitation"},
		}); err != nil {
			return err
		}

		membership, err := redeemInvitationTx(txApp, user.Id, rawToken)
		if err != nil {
			return err
		}
		result = InvitationRegistrationResult{User: user, Membership: membership, Company: company}
		return nil
	})
	if txErr != nil {
		return nil, txErr
	}
	return &result, nil
}

// FindInvitationCompany resolves the company for a pending invitation so the
// acceptance screen can redirect after a successful sign-in.
func FindInvitationCompany(app core.App, invitationID string) (*core.Record, error) {
	inv, err := app.FindRecordById(CollectionCompanyInvitations, invitationID)
	if err != nil {
		return nil, ErrInvitationInvalid
	}
	company, err := app.FindRecordById(CollectionCompanies, inv.GetString("company"))
	if err != nil {
		return nil, ErrInvitationInvalid
	}
	return company, nil
}

// LookupInvitationByID is a tenant-scoped invitation lookup shared by the
// resend and revoke handlers.
func LookupInvitationByCompany(app core.App, companyID, invitationID string) (*core.Record, error) {
	inv, err := app.FindFirstRecordByFilter(
		CollectionCompanyInvitations,
		"id = {:id} && company = {:company}",
		dbx.Params{"id": invitationID, "company": companyID},
	)
	if err != nil {
		return nil, ErrInvitationInvalid
	}
	return inv, nil
}

func validStaffEmail(email string) bool {
	address, err := mail.ParseAddress(email)
	return err == nil && strings.EqualFold(address.Address, email)
}
