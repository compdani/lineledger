package web

import (
	"database/sql"
	"errors"
	"html"
	"io"
	"net/http"
	"net/mail"
	"net/url"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/mailer"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/router"

	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/ledger"
	"github.com/compdani/lineledger/internal/reporting"
	"github.com/compdani/lineledger/internal/salesmail"
	"github.com/compdani/lineledger/internal/stripe"
)

const (
	staffPortalPath        = APIPrefix + "/companies/{slug}/contacts/{id}/portal"
	staffInvoiceSendPath   = APIPrefix + "/companies/{slug}/invoices/{id}/actions/send-portal"
	staffStatementSendPath = APIPrefix + "/companies/{slug}/customers/{id}/statement/email"
)

type portalStaffStatus struct {
	Audience             string `json:"audience"`
	Eligible             bool   `json:"eligible"`
	Email                string `json:"email"`
	DisplayName          string `json:"display_name"`
	Status               string `json:"status"`
	ReconciliationReason string `json:"reconciliation_reason,omitempty"`
	PaymentsEnabled      bool   `json:"payments_enabled"`
}

type portalSendInput struct {
	To      string `json:"to"`
	Cc      string `json:"cc"`
	Bcc     string `json:"bcc"`
	Message string `json:"message"`
}

type portalStatementSendInput struct {
	portalSendInput
	Start   string `json:"start"`
	End     string `json:"end"`
	Type    string `json:"type"`
	Range   string `json:"range"`
	Columns string `json:"cols"`
	CcSelf  bool   `json:"cc_self"`
}

func registerPortalStaffRoutes(r *router.Router[*core.RequestEvent], policy *access.Access, payments *stripe.Service) {
	r.GET(staffPortalPath, func(e *core.RequestEvent) error {
		return viewContactPortal(e, policy, payments)
	})
	r.POST(staffPortalPath+"/invite", func(e *core.RequestEvent) error {
		return inviteContactPortal(e, policy, payments)
	})
	r.DELETE(staffPortalPath, func(e *core.RequestEvent) error {
		return revokeContactPortal(e, policy)
	})
	r.POST(staffInvoiceSendPath, func(e *core.RequestEvent) error {
		return sendInvoicePortalEmail(e, policy)
	})
	r.POST(staffStatementSendPath, func(e *core.RequestEvent) error {
		return sendStatementPortalEmail(e, policy)
	})
}

func viewContactPortal(e *core.RequestEvent, policy *access.Access, payments *stripe.Service) error {
	tenant, contact, err := staffPortalContactContext(e, policy)
	if err != nil {
		return err
	}
	return e.JSON(http.StatusOK, portalContactStatus(e.App, tenant.Company, contact, payments))
}

func inviteContactPortal(e *core.RequestEvent, policy *access.Access, payments *stripe.Service) error {
	tenant, contact, err := staffPortalContactContext(e, policy)
	if err != nil {
		return err
	}
	if !portalStaffEligible(contact) {
		return e.BadRequestError("Add an active customer email address before inviting this contact to the portal.", nil)
	}
	result, err := auth.EnrollPortalContact(e.App, auth.EnrollPortalContactInput{
		Audience:    auth.AudienceCustomer,
		CompanyID:   tenant.Company.Id,
		ContactRef:  portalContactRef(contact),
		Email:       contact.GetString("email"),
		DisplayName: contact.GetString("display_name"),
		EnrolledBy:  tenant.Principal.ActorID,
	})
	if err != nil {
		return portalStaffError(e, err)
	}
	if result.Ambiguous {
		return e.Error(http.StatusConflict, "Another contact in this company already uses that email. Resolve the duplicate before inviting this contact.", nil)
	}
	sent, err := sendPortalInvitationEmail(e.App, tenant.Company, contact)
	if err != nil {
		return e.InternalServerError("The portal account was created but the invitation email could not be sent.", err)
	}
	return e.JSON(http.StatusOK, struct {
		Status          string `json:"status"`
		Sent            bool   `json:"sent"`
		Email           string `json:"email"`
		PaymentsEnabled bool   `json:"payments_enabled"`
	}{Status: result.Link.GetString("status"), Sent: sent, Email: contact.GetString("email"), PaymentsEnabled: payments.PaymentsEnabled(e.App, tenant.Company)})
}

func revokeContactPortal(e *core.RequestEvent, policy *access.Access) error {
	tenant, contact, err := staffPortalContactContext(e, policy)
	if err != nil {
		return err
	}
	if err := auth.RevokePortalContactLink(e.App, auth.AudienceCustomer, tenant.Company.Id, portalContactRef(contact),
		tenant.Principal.ActorID, "staff_revoked"); err != nil {
		return portalStaffError(e, err)
	}
	return e.JSON(http.StatusOK, struct {
		Status string `json:"status"`
	}{Status: auth.PortalLinkRevoked})
}

func staffPortalContactContext(e *core.RequestEvent, policy *access.Access) (*access.AuthorizedTenant, *core.Record, error) {
	tenant, err := authorizeContactRoute(e, policy, auth.SectionCustomers)
	if err != nil {
		return nil, nil, err
	}
	id, err := positivePublicID(e.Request.PathValue("id"))
	if err != nil {
		return nil, nil, e.NotFoundError("The requested contact wasn't found.", nil)
	}
	contact, err := e.App.FindFirstRecordByFilter(
		ledger.CollectionContacts,
		"company = {:company} && public_id = {:id} && deleted_at = ''",
		dbx.Params{"company": tenant.Company.Id, "id": id},
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil, e.NotFoundError("The requested contact wasn't found.", nil)
	}
	if err != nil {
		return nil, nil, err
	}
	if !contact.GetBool("is_customer") {
		return nil, nil, e.NotFoundError("The requested contact wasn't found.", nil)
	}
	return tenant, contact, nil
}

func portalContactStatus(app core.App, company, contact *core.Record, payments *stripe.Service) portalStaffStatus {
	status := portalStaffStatus{
		Audience:        string(auth.AudienceCustomer),
		Eligible:        portalStaffEligible(contact),
		Email:           contact.GetString("email"),
		DisplayName:     contact.GetString("display_name"),
		Status:          "none",
		PaymentsEnabled: payments.PaymentsEnabled(app, company),
	}
	links, err := app.FindRecordsByFilter(
		auth.CollectionPortalContactLinks,
		"audience = {:audience} && company = {:company} && contact_ref = {:contact}",
		"-created",
		1,
		0,
		dbx.Params{"audience": string(auth.AudienceCustomer), "company": company.Id, "contact": portalContactRef(contact)},
	)
	if err != nil || len(links) == 0 {
		return status
	}
	link := links[0]
	status.Status = link.GetString("status")
	status.ReconciliationReason = link.GetString("reconciliation_reason")
	if status.Status == "" {
		status.Status = "none"
	}
	return status
}

func portalStaffEligible(contact *core.Record) bool {
	return contact.GetBool("is_customer") && contact.GetBool("is_active") &&
		strings.TrimSpace(contact.GetString("email")) != ""
}

var errPortalContactAmbiguous = errors.New("portal email belongs to another contact")

// ensurePortalEnrollment gives an eligible customer a portal identity before a
// document email links them to it. Laravel mints a magic link for any contact;
// the port uses native OTP, so the contact needs a live enrolled link first.
func ensurePortalEnrollment(app core.App, company, contact *core.Record, actorID string) error {
	if !portalStaffEligible(contact) {
		return nil
	}
	result, err := auth.EnrollPortalContact(app, auth.EnrollPortalContactInput{
		Audience:    auth.AudienceCustomer,
		CompanyID:   company.Id,
		ContactRef:  portalContactRef(contact),
		Email:       contact.GetString("email"),
		DisplayName: contact.GetString("display_name"),
		EnrolledBy:  actorID,
	})
	if err != nil {
		return err
	}
	if result.Ambiguous {
		return errPortalContactAmbiguous
	}
	return nil
}

func sendInvoicePortalEmail(e *core.RequestEvent, policy *access.Access) error {
	tenant, err := authorizeContactRoute(e, policy, auth.SectionCustomers)
	if err != nil {
		return err
	}
	id, err := positivePublicID(e.Request.PathValue("id"))
	if err != nil {
		return e.NotFoundError("The requested invoice wasn't found.", nil)
	}
	var input portalSendInput
	if err := decodeStrictJSON(e, &input); err != nil {
		return err
	}
	if len(input.Message) > 5000 {
		return e.BadRequestError("Keep the message under 5,000 characters.", nil)
	}
	record, err := e.App.FindFirstRecordByFilter(
		ledger.CollectionInvoices,
		"company = {:company} && public_id = {:id} && deleted_at = ''",
		dbx.Params{"company": tenant.Company.Id, "id": id},
	)
	if errors.Is(err, sql.ErrNoRows) {
		return e.NotFoundError("The requested invoice wasn't found.", nil)
	}
	if err != nil {
		return err
	}
	if !slicesContains(portalInvoiceStatuses, record.GetString("status")) {
		return e.NotFoundError("The requested invoice wasn't found.", nil)
	}
	contact, err := e.App.FindRecordById(ledger.CollectionContacts, record.GetString("contact"))
	if err != nil || contact.GetString("company") != tenant.Company.Id {
		return e.NotFoundError("The requested invoice wasn't found.", nil)
	}
	if err := ensurePortalEnrollment(e.App, tenant.Company, contact, tenant.Principal.ActorID); err != nil {
		if errors.Is(err, errPortalContactAmbiguous) {
			return e.Error(http.StatusConflict, "Another contact in this company already uses that email. Resolve the duplicate before sending the portal link.", nil)
		}
		return e.InternalServerError("The portal account could not be prepared.", err)
	}
	to, err := portalRecipients(input.To, contact.GetString("email"))
	if err != nil {
		return e.BadRequestError("Enter a valid recipient email address.", nil)
	}
	if len(to) == 0 {
		return e.BadRequestError("Add an email address to this customer before sending the invoice.", nil)
	}
	cc, err := portalRecipients(input.Cc, "")
	if err != nil {
		return e.BadRequestError("Enter a valid CC email address.", nil)
	}
	bcc, err := portalRecipients(input.Bcc, "")
	if err != nil {
		return e.BadRequestError("Enter a valid BCC email address.", nil)
	}
	sent, err := salesmail.SendInvoice(e.App, tenant.Company, record, contact, salesmail.InvoiceSendInput{
		To: to, Cc: cc, Bcc: bcc, Message: input.Message, BypassOptIn: true,
	}, salesmail.DeliverWithMailClient)
	if err != nil {
		return e.InternalServerError("The invoice email could not be sent.", err)
	}
	return e.JSON(http.StatusOK, struct {
		Sent bool `json:"sent"`
	}{Sent: sent})
}

func sendStatementPortalEmail(e *core.RequestEvent, policy *access.Access) error {
	tenant, err := authorizeContactRoute(e, policy, auth.SectionCustomers)
	if err != nil {
		return err
	}
	id, err := positivePublicID(e.Request.PathValue("id"))
	if err != nil {
		return e.NotFoundError("The requested customer wasn't found.", nil)
	}
	contact, err := e.App.FindFirstRecordByFilter(
		ledger.CollectionContacts,
		"company = {:company} && public_id = {:id} && deleted_at = '' && is_customer = true",
		dbx.Params{"company": tenant.Company.Id, "id": id},
	)
	if errors.Is(err, sql.ErrNoRows) {
		return e.NotFoundError("The requested customer wasn't found.", nil)
	}
	if err != nil {
		return err
	}
	if err := ensurePortalEnrollment(e.App, tenant.Company, contact, tenant.Principal.ActorID); err != nil {
		if errors.Is(err, errPortalContactAmbiguous) {
			return e.Error(http.StatusConflict, "Another contact in this company already uses that email. Resolve the duplicate before sending the portal link.", nil)
		}
		return e.InternalServerError("The portal account could not be prepared.", err)
	}
	var input portalStatementSendInput
	if err := decodeStrictJSON(e, &input); err != nil {
		return err
	}
	if len(input.Message) > 5000 {
		return e.BadRequestError("Keep the message under 5,000 characters.", nil)
	}
	to, err := portalRecipients(input.To, contact.GetString("email"))
	if err != nil {
		return e.BadRequestError("Enter a valid recipient email address.", nil)
	}
	if len(to) == 0 {
		return e.BadRequestError("Add an email address to this customer before sending the statement.", nil)
	}
	cc, err := portalRecipients(input.Cc, "")
	if err != nil {
		return e.BadRequestError("Enter a valid CC email address.", nil)
	}
	if input.CcSelf {
		self := strings.TrimSpace(tenant.Principal.Email)
		present := false
		for _, recipients := range [][]mail.Address{to, cc} {
			for _, recipient := range recipients {
				present = present || strings.EqualFold(recipient.Address, self)
			}
		}
		if self != "" && !present {
			cc = append(cc, mail.Address{Address: self})
		}
	}
	bcc, err := portalRecipients(input.Bcc, "")
	if err != nil {
		return e.BadRequestError("Enter a valid BCC email address.", nil)
	}
	kind := strings.TrimSpace(input.Type)
	if kind == "" {
		kind = "activity"
	}
	if kind != "activity" && kind != "open" {
		return e.BadRequestError("Choose the open invoices or account activity statement.", nil)
	}
	values := url.Values{"start": {input.Start}, "end": {input.End}, "range": {input.Range}, "cols": {input.Columns}, "type": {kind}}
	now := time.Now()
	start, end, err := reporting.CustomerStatementPeriod(tenant.Company, values, now, kind == "activity")
	if err != nil {
		return e.BadRequestError("Choose a valid statement date range.", nil)
	}
	doc, _, err := reporting.CustomerStatementDocument(e.Request.Context(), e.App, tenant, int64(contact.GetFloat("public_id")), values, now)
	if err != nil {
		return portalDocumentError(e, err)
	}
	filename := salesmail.StatementFilename(contact, end)
	sent, err := salesmail.SendStatement(e.App, tenant.Company, contact, doc, filename, salesmail.StatementSendInput{
		To: to, Cc: cc, Bcc: bcc, Message: input.Message, Type: kind, Start: start, End: end,
	}, salesmail.DeliverWithMailClient)
	if err != nil {
		return e.InternalServerError("The statement email could not be sent.", err)
	}
	return e.JSON(http.StatusOK, struct {
		Sent bool `json:"sent"`
	}{Sent: sent})
}

func sendPortalInvitationEmail(app core.App, company, contact *core.Record) (bool, error) {
	email := strings.TrimSpace(contact.GetString("email"))
	if email == "" {
		return false, errors.New("contact has no email address")
	}
	brand := portalCompanyBrand(company)
	link := portalPortalURL(app, company, "")
	text := "You can now view your invoices and account statement online for " + brand + ".\n\n" +
		"Open the portal: " + link + "\n\n" +
		"Enter this email address and we will send you a one-time sign-in code. No password is needed."
	htmlBody := portalEmailHTML(brand, text, "Open the portal", link)
	return sendPortalMail(app, company, []mail.Address{{Address: email}}, nil, nil,
		"Sign in to "+brand, text, htmlBody, "", nil)
}

// sendPortalMail delivers one message through PocketBase's MailClient. Like
// the other operator mail paths, an install without SMTP logs and skips the
// message instead of failing the staff action that produced it.
func sendPortalMail(app core.App, company *core.Record, to, cc, bcc []mail.Address, subject, text, htmlBody, replyTo string, attachments map[string]io.Reader) (bool, error) {
	if !app.Settings().SMTP.Enabled {
		app.Logger().Info("SMTP is not configured; portal email not sent",
			"company", company.GetString("slug"),
			"to", portalAddressList(to),
			"subject", subject)
		return false, nil
	}
	from := strings.TrimSpace(app.Settings().Meta.SenderAddress)
	fromName := strings.TrimSpace(app.Settings().Meta.SenderName)
	if _, err := mail.ParseAddress(from); err != nil || from == "" {
		from = "no-reply@localhost"
	}
	if fromName == "" {
		fromName = portalCompanyBrand(company)
	}
	message := &mailer.Message{
		From:        mail.Address{Name: fromName, Address: from},
		To:          to,
		Cc:          cc,
		Bcc:         bcc,
		Subject:     subject,
		Text:        text,
		HTML:        htmlBody,
		Attachments: attachments,
	}
	if _, err := mail.ParseAddress(replyTo); err == nil && replyTo != "" {
		message.Headers = map[string]string{"Reply-To": replyTo}
	}
	if err := app.NewMailClient().Send(message); err != nil {
		return false, err
	}
	return true, nil
}

func portalEmailHTML(brand, text, actionLabel, actionURL string) string {
	escaped := html.EscapeString(strings.ReplaceAll(text, "\r\n", "\n"))
	paragraphs := strings.Split(escaped, "\n\n")
	var body strings.Builder
	body.WriteString(`<p><strong>`)
	body.WriteString(html.EscapeString(brand))
	body.WriteString(`</strong></p>`)
	for _, paragraph := range paragraphs {
		if strings.TrimSpace(paragraph) == "" {
			continue
		}
		body.WriteString("<p>")
		body.WriteString(strings.ReplaceAll(paragraph, "\n", "<br>"))
		body.WriteString("</p>")
	}
	if actionLabel != "" && actionURL != "" {
		body.WriteString(`<p><a href="`)
		body.WriteString(html.EscapeString(actionURL))
		body.WriteString(`">`)
		body.WriteString(html.EscapeString(actionLabel))
		body.WriteString(`</a></p>`)
	}
	return body.String()
}

func portalRecipients(raw, fallback string) ([]mail.Address, error) {
	value := strings.TrimSpace(raw)
	if value == "" {
		value = strings.TrimSpace(fallback)
	}
	if value == "" {
		return nil, nil
	}
	list, err := mail.ParseAddressList(value)
	if err != nil {
		return nil, err
	}
	addresses := make([]mail.Address, 0, len(list))
	for _, address := range list {
		if address != nil {
			addresses = append(addresses, *address)
		}
	}
	return addresses, nil
}

func portalAddressList(addresses []mail.Address) string {
	values := make([]string, 0, len(addresses))
	for _, address := range addresses {
		values = append(values, address.Address)
	}
	return strings.Join(values, ",")
}

func portalCompanyBrand(company *core.Record) string {
	brand := strings.TrimSpace(company.GetString("brand_name"))
	if brand == "" {
		brand = strings.TrimSpace(company.GetString("name"))
	}
	return brand
}

func portalPortalURL(app core.App, company *core.Record, suffix string) string {
	base := strings.TrimRight(strings.TrimSpace(app.Settings().Meta.AppURL), "/")
	if base == "" {
		base = "http://localhost:8090"
	}
	return base + "/pay/" + url.PathEscape(company.GetString("slug")) + suffix
}

func portalStaffError(e *core.RequestEvent, err error) error {
	switch {
	case errors.Is(err, auth.ErrInvalidAudience), errors.Is(err, auth.ErrInvalidEmail),
		errors.Is(err, auth.ErrInvalidName), errors.Is(err, auth.ErrCompanyInactive):
		return e.BadRequestError("The portal enrollment details are invalid.", nil)
	default:
		return access.ToAPIError(e, err)
	}
}
