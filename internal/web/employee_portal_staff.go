package web

import (
	"database/sql"
	"errors"
	"net/http"
	"net/mail"
	"net/url"
	"strings"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/router"

	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/ledger"
	"github.com/compdani/lineledger/internal/reporting"
)

const (
	staffEmployeePortalInvitePath = APIPrefix + "/companies/{slug}/payroll/employees/{id}/portal-invite"
	staffPayStubPreviewPath       = APIPrefix + "/companies/{slug}/pay-runs/lines/{id}/stub"
)

// registerEmployeePortalStaffRoutes mounts the staff side of the employee
// portal: the Payroll-section "Send portal invite" action and the pay-stub
// preview. Both use the same ledger projection and PDF renderer as the portal.
func registerEmployeePortalStaffRoutes(r *router.Router[*core.RequestEvent], policy *access.Access, service *ledger.Service) {
	r.POST(staffEmployeePortalInvitePath, func(e *core.RequestEvent) error {
		return sendEmployeePortalInvite(e, policy)
	})
	r.GET(staffPayStubPreviewPath, func(e *core.RequestEvent) error {
		return printStaffPayStub(e, policy, service)
	})
}

func sendEmployeePortalInvite(e *core.RequestEvent, policy *access.Access) error {
	tenant, err := authorizeSectionRoute(e, policy, auth.SectionPayroll)
	if err != nil {
		return err
	}
	id, err := positivePublicID(e.Request.PathValue("id"))
	if err != nil {
		return e.NotFoundError("The requested employee wasn't found.", nil)
	}
	contact, err := e.App.FindFirstRecordByFilter(
		ledger.CollectionContacts,
		"company = {:company} && public_id = {:id} && deleted_at = ''",
		dbx.Params{"company": tenant.Company.Id, "id": id},
	)
	if errors.Is(err, sql.ErrNoRows) {
		return e.NotFoundError("The requested employee wasn't found.", nil)
	}
	if err != nil {
		return err
	}
	profile, err := e.App.FindFirstRecordByFilter(
		ledger.CollectionEmployeePayrollProfiles,
		"company = {:company} && contact = {:contact}",
		dbx.Params{"company": tenant.Company.Id, "contact": contact.Id},
	)
	if errors.Is(err, sql.ErrNoRows) {
		return e.BadRequestError("Add an email address and save the profile before inviting this employee.", nil)
	}
	if err != nil {
		return err
	}
	if !ledger.EmployeePortalEligible(contact, profile) {
		return e.BadRequestError("Add an email address and save the profile before inviting this employee.", nil)
	}
	email := strings.TrimSpace(contact.GetString("email"))
	if _, parseErr := mail.ParseAddress(email); parseErr != nil {
		return e.BadRequestError("Add a valid email address before inviting this employee.", nil)
	}

	result, err := auth.EnrollPortalContact(e.App, auth.EnrollPortalContactInput{
		Audience:    auth.AudienceEmployee,
		CompanyID:   tenant.Company.Id,
		ContactRef:  portalContactRef(contact),
		Email:       email,
		DisplayName: contact.GetString("display_name"),
		EnrolledBy:  tenant.Principal.ActorID,
	})
	if err != nil {
		return portalStaffError(e, err)
	}
	if result.Ambiguous {
		return e.Error(http.StatusConflict, "Another contact in this company already uses that email. Resolve the duplicate before inviting this employee.", nil)
	}
	sent, err := sendEmployeePortalInvitationEmail(e.App, tenant.Company, contact)
	if err != nil {
		return e.InternalServerError("The portal account was created but the invitation email could not be sent.", err)
	}
	return e.JSON(http.StatusOK, struct {
		Status string `json:"status"`
		Sent   bool   `json:"sent"`
		Email  string `json:"email"`
	}{Status: result.Link.GetString("status"), Sent: sent, Email: email})
}

// sendEmployeePortalInvitationEmail points the employee at the portal sign-in
// page. The port is OTP-only, so the message never carries a magic-link token.
func sendEmployeePortalInvitationEmail(app core.App, company, contact *core.Record) (bool, error) {
	email := strings.TrimSpace(contact.GetString("email"))
	if email == "" {
		return false, errors.New("contact has no email address")
	}
	brand := portalCompanyBrand(company)
	base := strings.TrimRight(strings.TrimSpace(app.Settings().Meta.AppURL), "/")
	if base == "" {
		base = "http://localhost:8090"
	}
	link := base + "/my-pay/" + url.PathEscape(company.GetString("slug")) + "/login"
	text := "You can now view your pay statements online for " + brand + ".\n\n" +
		"Open the portal: " + link + "\n\n" +
		"Enter this email address and we will send you a one-time sign-in code. No password is needed."
	htmlBody := portalEmailHTML(brand, text, "Open the portal", link)
	return sendPortalMail(app, company, []mail.Address{{Address: email}}, nil, nil,
		"Sign in to your "+brand+" pay portal", text, htmlBody, "", nil)
}

func printStaffPayStub(e *core.RequestEvent, policy *access.Access, service *ledger.Service) error {
	tenant, err := authorizeSectionRoute(e, policy, auth.SectionPayroll)
	if err != nil {
		return err
	}
	id, err := positivePublicID(e.Request.PathValue("id"))
	if err != nil {
		return e.NotFoundError("The requested pay statement wasn't found.", nil)
	}
	stub, err := service.StaffPayStub(e.Request.Context(), tenant.Principal, tenant.Company.Id, id)
	if err != nil {
		return employeePortalError(e, err)
	}
	doc, filename := reporting.EmployeePayStubDocument(e.App, tenant.Company, stub)
	return portalStreamPDF(e, doc, filename, "inline")
}
