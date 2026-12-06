package web

import (
	"database/sql"
	"errors"
	"net/http"
	"sort"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/router"

	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/companies"
	"github.com/compdani/lineledger/internal/editlock"
)

const (
	companyMembersPath     = APIPrefix + "/companies/{slug}/members"
	companyMemberPath      = companyMembersPath + "/{userId}"
	companyInvitationsPath = APIPrefix + "/companies/{slug}/invitations"
	companyInvitationPath  = companyInvitationsPath + "/{id}"
)

// The company settings page is one route in Laravel, but its buttons are gated
// by different CompanyPolicy abilities. Settings members may view it; Owner and
// Admin hold company:update; only Owner holds member:update/remove; Owner and
// Admin hold invitation:create/cancel; only Owner holds company:delete.
var (
	companySettingsReadAuthOptions = access.CompanyAuthOptions{
		AllowedAudiences: []access.ActorKind{access.ActorStaff},
		AllSections:      []auth.Section{auth.SectionSettings},
	}
	companySettingsWriteAuthOptions = access.CompanyAuthOptions{
		AllowedAudiences:   []access.ActorKind{access.ActorStaff},
		AllSections:        []auth.Section{auth.SectionSettings},
		RequiredPermission: auth.PermUpdateCompany,
	}
	companyMemberWriteAuthOptions = access.CompanyAuthOptions{
		AllowedAudiences:   []access.ActorKind{access.ActorStaff},
		AllSections:        []auth.Section{auth.SectionSettings},
		RequiredPermission: auth.PermUpdateMember,
	}
	companyMemberRemoveAuthOptions = access.CompanyAuthOptions{
		AllowedAudiences:   []access.ActorKind{access.ActorStaff},
		AllSections:        []auth.Section{auth.SectionSettings},
		RequiredPermission: auth.PermRemoveMember,
	}
	companyInvitationCreateAuthOptions = access.CompanyAuthOptions{
		AllowedAudiences:   []access.ActorKind{access.ActorStaff},
		AllSections:        []auth.Section{auth.SectionSettings},
		RequiredPermission: auth.PermCreateInvitation,
	}
	companyInvitationCancelAuthOptions = access.CompanyAuthOptions{
		AllowedAudiences:   []access.ActorKind{access.ActorStaff},
		AllSections:        []auth.Section{auth.SectionSettings},
		RequiredPermission: auth.PermCancelInvitation,
	}
	companyOwnerAuthOptions = access.CompanyAuthOptions{
		AllowedAudiences:   []access.ActorKind{access.ActorStaff},
		MinRole:            auth.RoleOwner,
		AllSections:        []auth.Section{auth.SectionSettings},
		RequiredPermission: auth.PermDeleteCompany,
	}
)

type memberView struct {
	UserID          string   `json:"user_id"`
	Name            string   `json:"name"`
	Email           string   `json:"email"`
	Role            string   `json:"role"`
	Sections        []string `json:"sections"`
	CustomSections  []string `json:"custom_sections"`
	IsOwner         bool     `json:"is_owner"`
	MembershipSince string   `json:"membership_since"`
}

type invitationView struct {
	ID            string   `json:"id"`
	Email         string   `json:"email"`
	Role          string   `json:"role"`
	Sections      []string `json:"sections"`
	InvitedByName string   `json:"invited_by_name"`
	CreatedAt     string   `json:"created_at"`
	ExpiresAt     string   `json:"expires_at"`
	Status        string   `json:"status"`
	Expired       bool     `json:"expired"`
	EmailSent     bool     `json:"email_sent"`
}

func registerCompanyMemberRoutes(r *router.Router[*core.RequestEvent], policy *access.Access, service *companies.Service) {
	r.GET(companyMembersPath, func(e *core.RequestEvent) error {
		return listCompanyMembers(e, policy)
	})
	r.PUT(companyMemberPath, func(e *core.RequestEvent) error {
		return updateCompanyMember(e, policy, service)
	})
	r.DELETE(companyMemberPath, func(e *core.RequestEvent) error {
		return removeCompanyMember(e, policy, service)
	})
	r.GET(companyInvitationsPath, func(e *core.RequestEvent) error {
		return listCompanyInvitations(e, policy)
	})
	r.POST(companyInvitationsPath, func(e *core.RequestEvent) error {
		return createCompanyInvitation(e, policy, service)
	})
	r.POST(companyInvitationPath+"/resend", func(e *core.RequestEvent) error {
		return resendCompanyInvitation(e, policy, service)
	})
	r.DELETE(companyInvitationPath, func(e *core.RequestEvent) error {
		return revokeCompanyInvitation(e, policy)
	})
}

func listCompanyMembers(e *core.RequestEvent, policy *access.Access) error {
	e.Response.Header().Set("Cache-Control", "no-store")
	tenant, err := authorizeCompany(e, policy, companySettingsReadAuthOptions)
	if err != nil {
		return err
	}
	if err := requireCompanyTwoFactor(e); err != nil {
		return companyStepUpError(e, err)
	}
	members, err := companyMemberViews(e.App, tenant.Company)
	if err != nil {
		return e.InternalServerError("Couldn't load company members.", err)
	}
	return e.JSON(http.StatusOK, map[string]any{"members": members})
}

func updateCompanyMember(e *core.RequestEvent, policy *access.Access, service *companies.Service) error {
	e.Response.Header().Set("Cache-Control", "no-store")
	actor, err := policy.AuthenticateRequest(e.App, e)
	if err != nil {
		return access.ToAPIError(e, err)
	}
	if _, err := authorizeCompanyTx(e.App, policy, actor, e.Request.PathValue("slug"), companyMemberWriteAuthOptions); err != nil {
		return access.ToAPIError(e, err)
	}
	if err := requireCompanyTwoFactor(e); err != nil {
		return companyStepUpError(e, err)
	}
	var input struct {
		Role     string   `json:"role"`
		Sections []string `json:"sections"`
	}
	if err := decodeStrictJSON(e, &input); err != nil {
		return err
	}
	role := auth.CompanyRole(strings.TrimSpace(input.Role))
	if !role.IsValid() || role == auth.RoleOwner {
		return memberAdminError(e, auth.ErrInvalidRole)
	}
	var change *auth.MemberChange
	txErr := e.App.RunInTransaction(func(txApp core.App) error {
		tenant, err := authorizeCompanyTx(txApp, policy, actor, e.Request.PathValue("slug"), companyMemberWriteAuthOptions)
		if err != nil {
			return err
		}
		if tenant.Company.GetString("slug") != strings.TrimSpace(e.Request.PathValue("slug")) {
			return access.ErrAccessDenied
		}
		finish, err := beginStaffActionLease(e, txApp, tenant, editlock.ResourceCompanies, tenant.Company.Id)
		if err != nil {
			return err
		}
		change, err = auth.UpdateMemberAccess(txApp, tenant.Company.Id, actor.ActorID, e.Request.PathValue("userId"), role, input.Sections)
		if err != nil {
			return err
		}
		if finish != nil {
			return finish(txApp)
		}
		return nil
	})
	if txErr != nil {
		return memberAdminError(e, txErr)
	}
	view, err := companyMemberView(e.App, change.Membership)
	if err != nil {
		return e.InternalServerError("Couldn't load the updated member.", err)
	}
	return e.JSON(http.StatusOK, view)
}

func removeCompanyMember(e *core.RequestEvent, policy *access.Access, service *companies.Service) error {
	e.Response.Header().Set("Cache-Control", "no-store")
	actor, err := policy.AuthenticateRequest(e.App, e)
	if err != nil {
		return access.ToAPIError(e, err)
	}
	if _, err := authorizeCompanyTx(e.App, policy, actor, e.Request.PathValue("slug"), companyMemberRemoveAuthOptions); err != nil {
		return access.ToAPIError(e, err)
	}
	if err := requireCompanyTwoFactor(e); err != nil {
		return companyStepUpError(e, err)
	}
	txErr := e.App.RunInTransaction(func(txApp core.App) error {
		tenant, err := authorizeCompanyTx(txApp, policy, actor, e.Request.PathValue("slug"), companyMemberRemoveAuthOptions)
		if err != nil {
			return err
		}
		finish, err := beginStaffActionLease(e, txApp, tenant, editlock.ResourceCompanies, tenant.Company.Id)
		if err != nil {
			return err
		}
		if _, err := auth.RemoveMember(txApp, tenant.Company.Id, actor.ActorID, e.Request.PathValue("userId")); err != nil {
			return err
		}
		if finish != nil {
			return finish(txApp)
		}
		return nil
	})
	if txErr != nil {
		return memberAdminError(e, txErr)
	}
	return e.NoContent(http.StatusNoContent)
}

func listCompanyInvitations(e *core.RequestEvent, policy *access.Access) error {
	e.Response.Header().Set("Cache-Control", "no-store")
	tenant, err := authorizeCompany(e, policy, companySettingsReadAuthOptions)
	if err != nil {
		return err
	}
	if err := requireCompanyTwoFactor(e); err != nil {
		return companyStepUpError(e, err)
	}
	invitations, err := companyInvitationViews(e.App, tenant.Company.Id)
	if err != nil {
		return e.InternalServerError("Couldn't load invitations.", err)
	}
	return e.JSON(http.StatusOK, map[string]any{"invitations": invitations})
}

func createCompanyInvitation(e *core.RequestEvent, policy *access.Access, service *companies.Service) error {
	e.Response.Header().Set("Cache-Control", "no-store")
	actor, err := policy.AuthenticateRequest(e.App, e)
	if err != nil {
		return access.ToAPIError(e, err)
	}
	if _, err := authorizeCompanyTx(e.App, policy, actor, e.Request.PathValue("slug"), companyInvitationCreateAuthOptions); err != nil {
		return access.ToAPIError(e, err)
	}
	if err := requireCompanyTwoFactor(e); err != nil {
		return companyStepUpError(e, err)
	}
	var input struct {
		Email    string   `json:"email"`
		Role     string   `json:"role"`
		Sections []string `json:"sections"`
	}
	if err := decodeStrictJSON(e, &input); err != nil {
		return err
	}
	role := auth.CompanyRole(strings.TrimSpace(input.Role))
	if !role.IsValid() || role == auth.RoleOwner {
		return memberAdminError(e, auth.ErrInvalidRole)
	}
	sections := make([]auth.Section, 0, len(input.Sections))
	for _, value := range input.Sections {
		sections = append(sections, auth.Section(strings.TrimSpace(value)))
	}

	var created *auth.CreatedInvitation
	txErr := e.App.RunInTransaction(func(txApp core.App) error {
		tenant, err := authorizeCompanyTx(txApp, policy, actor, e.Request.PathValue("slug"), companyInvitationCreateAuthOptions)
		if err != nil {
			return err
		}
		finish, err := beginStaffActionLease(e, txApp, tenant, editlock.ResourceCompanies, tenant.Company.Id)
		if err != nil {
			return err
		}
		created, err = auth.CreateInvitation(txApp, auth.CreateInvitationInput{
			CompanyID: tenant.Company.Id,
			Email:     input.Email,
			Role:      role,
			Sections:  sections,
			InvitedBy: actor.ActorID,
			TTL:       auth.DefaultInvitationTTL,
		})
		if err != nil {
			return err
		}
		if finish != nil {
			return finish(txApp)
		}
		return nil
	})
	if txErr != nil {
		return memberAdminError(e, txErr)
	}

	emailSent, mailErr := auth.SendInvitationEmail(e.App, created)
	if mailErr != nil {
		e.App.Logger().Warn("Failed to send invitation email", "invitation", created.Record.Id, "error", mailErr)
	}
	view, err := companyInvitationView(e.App, created.Record, emailSent)
	if err != nil {
		return e.InternalServerError("Couldn't load the invitation.", err)
	}
	return e.JSON(http.StatusCreated, view)
}

func resendCompanyInvitation(e *core.RequestEvent, policy *access.Access, service *companies.Service) error {
	e.Response.Header().Set("Cache-Control", "no-store")
	actor, err := policy.AuthenticateRequest(e.App, e)
	if err != nil {
		return access.ToAPIError(e, err)
	}
	if _, err := authorizeCompanyTx(e.App, policy, actor, e.Request.PathValue("slug"), companyInvitationCreateAuthOptions); err != nil {
		return access.ToAPIError(e, err)
	}
	if err := requireCompanyTwoFactor(e); err != nil {
		return companyStepUpError(e, err)
	}
	var created *auth.CreatedInvitation
	txErr := e.App.RunInTransaction(func(txApp core.App) error {
		tenant, err := authorizeCompanyTx(txApp, policy, actor, e.Request.PathValue("slug"), companyInvitationCreateAuthOptions)
		if err != nil {
			return err
		}
		finish, err := beginStaffActionLease(e, txApp, tenant, editlock.ResourceCompanies, tenant.Company.Id)
		if err != nil {
			return err
		}
		created, err = auth.ResendInvitation(txApp, tenant.Company.Id, e.Request.PathValue("id"), actor.ActorID, auth.DefaultInvitationTTL)
		if err != nil {
			return err
		}
		if finish != nil {
			return finish(txApp)
		}
		return nil
	})
	if txErr != nil {
		return memberAdminError(e, txErr)
	}
	emailSent, mailErr := auth.SendInvitationEmail(e.App, created)
	if mailErr != nil {
		e.App.Logger().Warn("Failed to resend invitation email", "invitation", created.Record.Id, "error", mailErr)
	}
	view, err := companyInvitationView(e.App, created.Record, emailSent)
	if err != nil {
		return e.InternalServerError("Couldn't load the invitation.", err)
	}
	return e.JSON(http.StatusOK, view)
}

func revokeCompanyInvitation(e *core.RequestEvent, policy *access.Access) error {
	e.Response.Header().Set("Cache-Control", "no-store")
	actor, err := policy.AuthenticateRequest(e.App, e)
	if err != nil {
		return access.ToAPIError(e, err)
	}
	if _, err := authorizeCompanyTx(e.App, policy, actor, e.Request.PathValue("slug"), companyInvitationCancelAuthOptions); err != nil {
		return access.ToAPIError(e, err)
	}
	if err := requireCompanyTwoFactor(e); err != nil {
		return companyStepUpError(e, err)
	}
	txErr := e.App.RunInTransaction(func(txApp core.App) error {
		tenant, err := authorizeCompanyTx(txApp, policy, actor, e.Request.PathValue("slug"), companyInvitationCancelAuthOptions)
		if err != nil {
			return err
		}
		finish, err := beginStaffActionLease(e, txApp, tenant, editlock.ResourceCompanies, tenant.Company.Id)
		if err != nil {
			return err
		}
		invitation, err := auth.LookupInvitationByCompany(txApp, tenant.Company.Id, e.Request.PathValue("id"))
		if err != nil {
			return err
		}
		if err := auth.CancelInvitation(txApp, invitation.Id, actor.ActorID); err != nil {
			return err
		}
		if finish != nil {
			return finish(txApp)
		}
		return nil
	})
	if txErr != nil {
		return memberAdminError(e, txErr)
	}
	return e.NoContent(http.StatusNoContent)
}

func authorizeCompany(e *core.RequestEvent, policy *access.Access, options access.CompanyAuthOptions) (*access.AuthorizedTenant, error) {
	actor, err := policy.AuthenticateRequest(e.App, e)
	if err != nil {
		return nil, access.ToAPIError(e, err)
	}
	tenant, err := policy.AuthorizeCompanyBySlug(e.App, actor, e.Request.PathValue("slug"), options)
	if err != nil {
		return nil, access.ToAPIError(e, err)
	}
	return tenant, nil
}

func authorizeCompanyTx(app core.App, policy *access.Access, actor *access.Principal, slug string, options access.CompanyAuthOptions) (*access.AuthorizedTenant, error) {
	return policy.AuthorizeCompanyBySlug(app, actor, slug, options)
}

func companyMemberViews(app core.App, company *core.Record) ([]memberView, error) {
	records, err := app.FindRecordsByFilter(
		auth.CollectionCompanyMembers,
		"company = {:company} && active = true && revoked_at = ''",
		"",
		0,
		0,
		dbx.Params{"company": company.Id},
	)
	if err != nil {
		return nil, err
	}
	out := make([]memberView, 0, len(records))
	for _, record := range records {
		view, err := companyMemberView(app, record)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				continue
			}
			return nil, err
		}
		out = append(out, view)
	}
	sort.Slice(out, func(i, j int) bool {
		if strings.EqualFold(out[i].Name, out[j].Name) {
			return out[i].Email < out[j].Email
		}
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	return out, nil
}

func companyMemberView(app core.App, membership *core.Record) (memberView, error) {
	role := auth.CompanyRole(membership.GetString("role"))
	if !role.IsValid() {
		return memberView{}, auth.ErrInvalidRole
	}
	user, err := app.FindRecordById(auth.CollectionUsers, membership.GetString("user"))
	if err != nil {
		return memberView{}, err
	}
	custom := membership.GetStringSlice("sections")
	effective := auth.EffectiveSections(role, custom)
	sections := make([]string, 0, len(effective))
	for _, section := range effective {
		sections = append(sections, string(section))
	}
	since := ""
	if created := membership.GetDateTime("created"); !created.IsZero() {
		since = created.Time().UTC().Format(time.RFC3339)
	}
	return memberView{
		UserID:          user.Id,
		Name:            user.GetString("name"),
		Email:           user.Email(),
		Role:            string(role),
		Sections:        sections,
		CustomSections:  custom,
		IsOwner:         role == auth.RoleOwner,
		MembershipSince: since,
	}, nil
}

func companyInvitationViews(app core.App, companyID string) ([]invitationView, error) {
	records, err := app.FindRecordsByFilter(
		auth.CollectionCompanyInvitations,
		"company = {:company} && accepted_at = '' && cancelled_at = ''",
		"-created",
		0,
		0,
		dbx.Params{"company": companyID},
	)
	if err != nil {
		return nil, err
	}
	out := make([]invitationView, 0, len(records))
	for _, record := range records {
		view, err := companyInvitationView(app, record, false)
		if err != nil {
			return nil, err
		}
		out = append(out, view)
	}
	return out, nil
}

func companyInvitationView(app core.App, invitation *core.Record, emailSent bool) (invitationView, error) {
	inviterName := ""
	if invitedBy := invitation.GetString("invited_by"); invitedBy != "" {
		if inviter, err := app.FindRecordById(auth.CollectionUsers, invitedBy); err == nil {
			inviterName = inviter.GetString("name")
		}
	}
	expired := !invitation.GetDateTime("expires_at").Time().After(time.Now().UTC())
	created := ""
	if value := invitation.GetDateTime("created"); !value.IsZero() {
		created = value.Time().UTC().Format(time.RFC3339)
	}
	expires := ""
	if value := invitation.GetDateTime("expires_at"); !value.IsZero() {
		expires = value.Time().UTC().Format(time.RFC3339)
	}
	status := "pending"
	if expired {
		status = "expired"
	}
	if !invitation.GetDateTime("accepted_at").IsZero() {
		status = "accepted"
	}
	if !invitation.GetDateTime("cancelled_at").IsZero() {
		status = "cancelled"
	}
	return invitationView{
		ID:            invitation.Id,
		Email:         invitation.GetString("normalized_email"),
		Role:          invitation.GetString("role"),
		Sections:      invitation.GetStringSlice("sections"),
		InvitedByName: inviterName,
		CreatedAt:     created,
		ExpiresAt:     expires,
		Status:        status,
		Expired:       expired,
		EmailSent:     emailSent,
	}, nil
}

func memberAdminError(e *core.RequestEvent, err error) error {
	var validation *companies.ValidationError
	var locked *editlock.Locked
	var lost *editlock.Lost
	switch {
	case errors.As(err, &validation):
		return e.JSON(http.StatusUnprocessableEntity, map[string]any{
			"message": "The given data was invalid.",
			"errors":  validation.Fields,
		})
	case errors.As(err, &locked):
		return writeStaffLocked(e, locked)
	case errors.As(err, &lost):
		return e.JSON(http.StatusConflict, map[string]any{"message": lost.Error(), "state": lost.State})
	case errors.Is(err, companies.ErrCompanyChanged):
		return e.Error(http.StatusConflict, "The company changed since you opened it. Reload before saving.", nil)
	case errors.Is(err, auth.ErrLastOwner):
		return validationError(e, "role", "A company must keep at least one active owner.")
	case errors.Is(err, auth.ErrCannotModifySelf):
		return e.ForbiddenError("You cannot change or remove your own company membership.", nil)
	case errors.Is(err, auth.ErrMemberNotFound):
		return e.NotFoundError("The requested member wasn't found.", nil)
	case errors.Is(err, auth.ErrMemberPermissionDenied):
		return e.ForbiddenError("You are not authorized to manage company members.", nil)
	case errors.Is(err, auth.ErrInvitationDuplicate):
		return validationError(e, "email", "An invitation has already been sent to this email address.")
	case errors.Is(err, auth.ErrAlreadyCompanyMember):
		return validationError(e, "email", "This user is already a member of the company.")
	case errors.Is(err, auth.ErrInvitationInvalid):
		return e.NotFoundError("The requested invitation wasn't found.", nil)
	case errors.Is(err, auth.ErrInvitationAlreadyAccepted),
		errors.Is(err, auth.ErrInvitationExpired),
		errors.Is(err, auth.ErrInvitationCancelled),
		errors.Is(err, auth.ErrInvitationEmailMismatch):
		return validationError(e, "invitation", auth.InvitationErrorMessage(err))
	case errors.Is(err, auth.ErrInvalidRole):
		return validationError(e, "role", "Select a role other than owner.")
	case errors.Is(err, auth.ErrInvalidSections):
		return validationError(e, "sections", "Choose at least one section for a custom role.")
	case errors.Is(err, auth.ErrInvalidEmail):
		return validationError(e, "email", "Enter a valid email address.")
	case errors.Is(err, auth.ErrInvalidName):
		return validationError(e, "name", "Enter a name.")
	case errors.Is(err, auth.ErrPasswordMismatch):
		return validationError(e, "password", "The password confirmation does not match.")
	case errors.Is(err, auth.ErrWeakPassword):
		return validationError(e, "password", auth.PasswordPolicyMessage)
	case errors.Is(err, auth.ErrCompromisedPassword):
		return validationError(e, "password", auth.CompromisedPasswordMessage)
	case errors.Is(err, auth.ErrTermsNotAccepted):
		return validationError(e, "terms", "You must accept the Terms of Service and Privacy Policy.")
	case errors.Is(err, auth.ErrEmailAlreadyRegistered):
		return validationError(e, "email", "This email address is already registered. Sign in to accept the invitation.")
	case errors.Is(err, auth.ErrRegistrationsClosed):
		return e.ForbiddenError("Registration is currently closed.", nil)
	case errors.Is(err, auth.ErrCompanyInactive):
		return e.NotFoundError("The requested company wasn't found.", nil)
	default:
		return access.ToAPIError(e, err)
	}
}

func validationError(e *core.RequestEvent, field, message string) error {
	return e.JSON(http.StatusUnprocessableEntity, map[string]any{
		"message": "The given data was invalid.",
		"errors":  map[string][]string{field: {message}},
	})
}
