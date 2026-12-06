// Package salesmail is the one invoice and customer-statement sender shared by
// the staff portal actions and the recurring post-and-email worker. It composes
// the same recipients, Reply-To, subject, message body, portal link and PDF that
// Laravel's InvoiceSharedNotification and CustomerStatementNotification send.
package salesmail

import (
	"bytes"
	"errors"
	"fmt"
	"html"
	"io"
	"net/mail"
	"net/url"
	"strings"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/mailer"

	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/reporting"
)

// DefaultInvoiceMessage is Laravel's fallback intro for an invoice email.
const DefaultInvoiceMessage = "Please find your invoice attached. You can view and pay it online using the button below."

const invoiceDefaultMessage = DefaultInvoiceMessage

var (
	// ErrRecipientMissing means the composed message has no primary recipient.
	ErrRecipientMissing = errors.New("add an email address before sending")
)

// Settings is the subset of InvoiceSetting the sender reads.
type Settings struct {
	EmailCcSelf         bool
	EmailFromAddress    string
	EmailFromName       string
	EmailDefaultMessage string
}

// InvoiceSettings reads companies.settings.invoice_settings. A company without
// the block has no reply-to and no custom message.
func InvoiceSettings(company *core.Record) Settings {
	var document struct {
		InvoiceSettings struct {
			EmailCcSelf         bool   `json:"email_cc_self"`
			EmailFromAddress    string `json:"email_from_address"`
			EmailFromName       string `json:"email_from_name"`
			EmailDefaultMessage string `json:"email_default_message"`
		} `json:"invoice_settings"`
	}
	_ = company.UnmarshalJSONField("settings", &document)
	return Settings{
		EmailCcSelf:         document.InvoiceSettings.EmailCcSelf,
		EmailFromAddress:    strings.TrimSpace(document.InvoiceSettings.EmailFromAddress),
		EmailFromName:       strings.TrimSpace(document.InvoiceSettings.EmailFromName),
		EmailDefaultMessage: strings.TrimSpace(document.InvoiceSettings.EmailDefaultMessage),
	}
}

// DefaultMessage is the recurring post-and-email intro, falling back to
// Laravel's standard sentence.
func (s Settings) DefaultMessage() string {
	if s.EmailDefaultMessage != "" {
		return s.EmailDefaultMessage
	}
	return invoiceDefaultMessage
}

// Email is one composed customer message. Attachments are keyed by filename.
type Email struct {
	To          []mail.Address
	Cc          []mail.Address
	Bcc         []mail.Address
	Subject     string
	Text        string
	HTML        string
	ReplyTo     string
	SenderName  string
	Attachments map[string][]byte
}

// Transport delivers a composed message. The boolean reports whether SMTP was
// configured (PocketBase logs and skips when it is not).
type Transport func(app core.App, company *core.Record, email Email) (bool, error)

// InvoiceSendInput carries the staff send-modal fields. BypassOptIn is set by a
// human clicking Send; automated callers leave it false.
type InvoiceSendInput struct {
	To          []mail.Address
	Cc          []mail.Address
	Bcc         []mail.Address
	Message     string
	BypassOptIn bool
	// Enroll prepares the portal identity before an automated send links to
	// it. Staff sends prepare it themselves, so the member is recorded.
	Enroll bool
}

// SendInvoice composes and sends one invoice email. It returns false,nil when
// the customer has not opted in to automated invoice email; no message was sent
// and nothing should be recorded as sent.
func SendInvoice(app core.App, company, invoice, contact *core.Record, input InvoiceSendInput, transport Transport) (bool, error) {
	if !input.BypassOptIn && !contact.GetBool("invoice_emails_enabled") {
		return false, nil
	}
	if input.Enroll && eligibleContact(contact) {
		// No person took this action, so none is recorded. A duplicate email is
		// parked for reconciliation and the invoice is still delivered.
		if _, err := auth.EnrollPortalContact(app, auth.EnrollPortalContactInput{
			Audience:    auth.AudienceCustomer,
			CompanyID:   company.Id,
			ContactRef:  ContactRef(contact),
			Email:       contact.GetString("email"),
			DisplayName: contact.GetString("display_name"),
		}); err != nil {
			return false, err
		}
	}
	email, err := ComposeInvoice(app, company, invoice, contact, input)
	if err != nil {
		return false, err
	}
	return transport(app, company, email)
}

// ComposeInvoice builds the exact invoice email body. The caller has already
// applied the opt-in rule and prepared any portal identity.
func ComposeInvoice(app core.App, company, invoice, contact *core.Record, input InvoiceSendInput) (Email, error) {
	if len(input.To) == 0 {
		return Email{}, ErrRecipientMissing
	}
	settings := InvoiceSettings(company)
	brand := Brand(company)
	senderName := settings.EmailFromName
	if senderName == "" {
		senderName = brand
	}
	currency := strings.TrimSpace(invoice.GetString("currency_code"))
	if currency == "" {
		currency = company.GetString("currency_code")
	}
	amount := reporting.DocumentMoney(invoice.GetInt64("total_cents")) + " " + currency
	due := strings.TrimSpace(invoice.GetString("due_date"))
	if due == "" {
		due = "on receipt"
	}
	detail := fmt.Sprintf("Invoice %s — %s, due %s.", invoice.GetString("invoice_no"), amount, due)
	link := PortalURL(app, company, fmt.Sprintf("/invoices/%d", int64(invoice.GetFloat("public_id"))))

	email := Email{
		To: input.To, Cc: input.Cc, Bcc: input.Bcc,
		Subject:    fmt.Sprintf("Invoice %s from %s", invoice.GetString("invoice_no"), brand),
		SenderName: senderName,
	}
	if settings.EmailFromAddress != "" {
		email.ReplyTo = formatAddress(mail.Address{Name: senderName, Address: settings.EmailFromAddress})
	}
	body := composeBody(brand, input.Message, detail, "View & pay invoice", link)
	email.Text = body.Text
	email.HTML = body.HTML

	pdf, filename, err := InvoicePDF(app, company, invoice)
	if err != nil {
		return Email{}, err
	}
	email.Attachments = map[string][]byte{filename: pdf}
	return email, nil
}

// StatementSendInput is the statement email form: Laravel has To, CC, message
// and the statement range; BCC is kept for the port's existing clients.
type StatementSendInput struct {
	To      []mail.Address
	Cc      []mail.Address
	Bcc     []mail.Address
	Message string
	Type    string
	Start   string
	End     string
}

// SendStatement composes and delivers one customer statement. There is no
// opt-in gate because every call is a human send.
func SendStatement(app core.App, company, contact *core.Record, doc reporting.DocumentPDF, filename string, input StatementSendInput, transport Transport) (bool, error) {
	if len(input.To) == 0 {
		return false, ErrRecipientMissing
	}
	settings := InvoiceSettings(company)
	brand := Brand(company)
	senderName := settings.EmailFromName
	if senderName == "" {
		senderName = brand
	}
	currency := company.GetString("currency_code")
	detail := fmt.Sprintf("Statement as of %s — balance %s %s.", input.End,
		reporting.DocumentMoney(doc.TotalCents()), currency)
	link := PortalURL(app, company, "/statement?start="+url.QueryEscape(input.Start)+"&end="+url.QueryEscape(input.End))
	email := Email{
		To: input.To, Cc: input.Cc, Bcc: input.Bcc,
		Subject:    "Statement from " + brand,
		SenderName: senderName,
	}
	if settings.EmailFromAddress != "" {
		email.ReplyTo = formatAddress(mail.Address{Name: senderName, Address: settings.EmailFromAddress})
	}
	body := composeBody(brand, input.Message, detail, "View statement online", link)
	email.Text = body.Text
	email.HTML = body.HTML
	var pdf bytes.Buffer
	if err := reporting.PrintDocumentPDF(&pdf, doc); err != nil {
		return false, err
	}
	email.Attachments = map[string][]byte{filename: pdf.Bytes()}
	return transport(app, company, email)
}

type bodyParts struct{ Text, HTML string }

func composeBody(brand, intro, detail, actionLabel, actionURL string) bodyParts {
	var text strings.Builder
	text.WriteString("Hello!\n\n")
	if intro = strings.TrimSpace(intro); intro != "" {
		text.WriteString(intro)
		text.WriteString("\n\n")
	}
	text.WriteString(detail)
	text.WriteString("\n\n")
	text.WriteString(actionLabel + ": " + actionURL)
	text.WriteString("\n\nIf you’re having trouble clicking the \"" + actionLabel +
		"\" button, copy and paste the URL below into your web browser:\n" + actionURL)
	text.WriteString("\n\n" + brand + "\n")

	var body strings.Builder
	body.WriteString(`<p><strong>` + html.EscapeString(brand) + `</strong></p>`)
	body.WriteString(`<p>Hello!</p>`)
	if intro != "" {
		for _, paragraph := range strings.Split(strings.ReplaceAll(html.EscapeString(intro), "\r\n", "\n"), "\n\n") {
			if strings.TrimSpace(paragraph) == "" {
				continue
			}
			body.WriteString("<p>" + strings.ReplaceAll(paragraph, "\n", "<br>") + "</p>")
		}
	}
	body.WriteString("<p>" + html.EscapeString(detail) + "</p>")
	body.WriteString(`<p><a href="` + html.EscapeString(actionURL) + `">` + html.EscapeString(actionLabel) + `</a></p>`)
	body.WriteString(`<p style="font-size:12px;color:#6b7280">If you’re having trouble clicking the "` + html.EscapeString(actionLabel) +
		`" button, copy and paste the URL below into your web browser:<br><a href="` + html.EscapeString(actionURL) + `">` +
		html.EscapeString(actionURL) + `</a></p>`)
	body.WriteString(`<p>` + html.EscapeString(brand) + `</p>`)
	return bodyParts{Text: text.String(), HTML: body.String()}
}

// DeliverWithMailClient is the staff transport: PocketBase's MailClient sends
// through the configured SMTP settings. A missing SMTP configuration logs and
// skips the message, like the other operator mail paths.
func DeliverWithMailClient(app core.App, company *core.Record, email Email) (bool, error) {
	if !app.Settings().SMTP.Enabled {
		app.Logger().Info("SMTP is not configured; customer email not sent",
			"company", company.GetString("slug"),
			"to", addressList(email.To),
			"subject", email.Subject)
		return false, nil
	}
	from := strings.TrimSpace(app.Settings().Meta.SenderAddress)
	fromName := strings.TrimSpace(email.SenderName)
	if fromName == "" {
		fromName = Brand(company)
	}
	if _, err := mail.ParseAddress(from); err != nil || from == "" {
		from = "no-reply@localhost"
	}
	// Laravel sends from a no-reply mailbox on the verified platform domain and
	// surfaces the company through the display name and Reply-To.
	if at := strings.LastIndex(from, "@"); at >= 0 {
		from = "no-reply" + from[at:]
	}
	message := &mailer.Message{
		From:        mail.Address{Name: fromName, Address: from},
		To:          email.To,
		Cc:          email.Cc,
		Bcc:         email.Bcc,
		Subject:     email.Subject,
		Text:        email.Text,
		HTML:        email.HTML,
		Attachments: make(map[string]io.Reader, len(email.Attachments)),
	}
	for name, data := range email.Attachments {
		message.Attachments[name] = bytes.NewReader(data)
	}
	if email.ReplyTo != "" {
		message.Headers = map[string]string{"Reply-To": email.ReplyTo}
	}
	if err := app.NewMailClient().Send(message); err != nil {
		return false, err
	}
	return true, nil
}

// Brand is the company display name used in subjects and the message body.
func Brand(company *core.Record) string {
	if brand := strings.TrimSpace(company.GetString("brand_name")); brand != "" {
		return brand
	}
	return strings.TrimSpace(company.GetString("name"))
}

// PortalURL builds the portal deep link rooted at the configured app URL.
func PortalURL(app core.App, company *core.Record, suffix string) string {
	base := strings.TrimRight(strings.TrimSpace(app.Settings().Meta.AppURL), "/")
	if base == "" {
		base = "http://localhost:8090"
	}
	return base + "/pay/" + url.PathEscape(company.GetString("slug")) + suffix
}

// ContactRef is the stable contact reference stored on portal links.
func ContactRef(contact *core.Record) string {
	if contact == nil {
		return ""
	}
	if publicID := contact.GetInt64("public_id"); publicID > 0 {
		return fmt.Sprintf("%d", publicID)
	}
	return contact.Id
}

// StatementFilename matches Laravel's CustomerStatementPdfRenderer name:
// statement-<contact-slug>-<end>.pdf.
func StatementFilename(contact *core.Record, end string) string {
	name := strings.ToLower(strings.Trim(sanitizeFilename(strings.ReplaceAll(contact.GetString("display_name"), " ", "-")), "-"))
	if name == "" || name == "invoice" {
		name = "customer"
	}
	return "statement-" + name + "-" + end + ".pdf"
}

func eligibleContact(contact *core.Record) bool {
	return contact.GetBool("is_customer") && contact.GetBool("is_active") &&
		strings.TrimSpace(contact.GetString("email")) != ""
}

// InvoicePDF renders the attachment with the same loader as staff print.
func InvoicePDF(app core.App, company, invoice *core.Record) ([]byte, string, error) {
	doc, filename, err := reporting.LoadDocument(app, company, reporting.DocumentSpecs[0], invoice.GetInt64("public_id"), false)
	if err != nil {
		return nil, "", err
	}
	var pdf bytes.Buffer
	if err := reporting.PrintDocumentPDF(&pdf, doc); err != nil {
		return nil, "", err
	}
	return pdf.Bytes(), reporting.DocumentFilenameCharacters.ReplaceAllString(filename, "") + ".pdf", nil
}

func sanitizeFilename(value string) string {
	var out strings.Builder
	for _, r := range value {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-' {
			out.WriteRune(r)
		}
	}
	if out.Len() == 0 {
		return "invoice"
	}
	return out.String()
}

func formatAddress(address mail.Address) string {
	return address.String()
}

func addressList(addresses []mail.Address) string {
	values := make([]string, 0, len(addresses))
	for _, address := range addresses {
		values = append(values, address.Address)
	}
	return strings.Join(values, ",")
}
