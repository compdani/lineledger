package maintenance

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/mail"
	"net/url"
	"strconv"
	"strings"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/jobs"
	"github.com/compdani/lineledger/internal/salesmail"
)

type invoiceMailData struct {
	CompanyName string `db:"company_name"`
	Slug        string `db:"slug"`
	Currency    string `db:"currency"`
	Number      string `db:"invoice_no"`
	InvoiceID   int64  `db:"invoice_id"`
	DueDate     string `db:"due_date"`
	Balance     int64  `db:"balance"`
	Recipient   string `db:"email"`
	Subject     string `db:"subject"`
	Body        string `db:"body"`
}

const invoiceMailJoin = `
	FROM invoices i
	JOIN companies c ON c.id = i.company AND c.active = 1 AND c.deleted_at = ''
	JOIN contacts contact ON contact.id = i.contact AND contact.company = i.company
		AND contact.deleted_at = '' AND trim(contact.email) != ''
`
const invoiceMailColumns = `COALESCE(NULLIF(c.brand_name, ''), c.name) AS company_name, c.slug, COALESCE(NULLIF(i.currency_code, ''), c.currency_code) AS currency,
	i.invoice_no, i.public_id AS invoice_id, i.due_date, i.total_cents - i.amount_paid_cents - i.reconciled_cents AS balance, trim(contact.email) AS email`

func (s *Service) sendReminder(ctx context.Context, lease *jobs.Lease) error {
	work := lease.Work()
	var payload ReminderEmail
	if err := json.Unmarshal(work.Payload, &payload); err != nil || payload.InvoiceID == "" || payload.TierID == "" {
		return jobs.ErrPermanent
	}
	message, eligible, err := s.reminderMessage(ctx, work.CompanyID, payload)
	if err != nil || !eligible {
		return err
	}
	return s.deliverMail(ctx, lease, message, nil)
}

func (s *Service) reminderMessage(ctx context.Context, company string, payload ReminderEmail) (mailDelivery, bool, error) {
	var invoice invoiceMailData
	query := `SELECT ` + invoiceMailColumns + `, t.subject, t.body` + invoiceMailJoin + `
		JOIN reminder_tiers t ON t.id = {:tier} AND t.company = i.company AND t.is_active = 1
		WHERE i.company = {:company} AND i.id = {:invoice} AND i.deleted_at = ''
			AND i.reminders_muted = 0
			AND i.status IN ('posted', 'partial') AND i.total_cents > i.amount_paid_cents + i.reconciled_cents
	`
	// The scheduled path requires consent; a human-initiated "send now" passes
	// BypassOptIn and skips only this clause, leaving every other guard.
	if !payload.BypassOptIn {
		query += ` AND contact.reminder_emails_enabled = 1`
	}
	err := s.app.DB().NewQuery(query).WithContext(ctx).Bind(dbx.Params{"company": company, "invoice": payload.InvoiceID, "tier": payload.TierID}).One(&invoice)
	if errors.Is(err, sql.ErrNoRows) {
		return mailDelivery{}, false, nil
	}
	if err != nil {
		return mailDelivery{}, false, err
	}
	companyRecord, err := s.app.FindRecordById("companies", company)
	if err != nil {
		return mailDelivery{}, false, err
	}
	settings := salesmail.InvoiceSettings(companyRecord)
	var cc []string
	if settings.EmailCcSelf && settings.EmailFromAddress != "" {
		cc = append(cc, settings.EmailFromAddress)
	}
	replace := ReminderPlaceholders(invoice.Number, invoice.Balance, invoice.Currency, invoice.DueDate, invoice.CompanyName)
	amount := centsForEmail(invoice.Balance) + " " + invoice.Currency
	body := replace.Replace(invoice.Body) + "\n\n" +
		fmt.Sprintf("Invoice %s — %s outstanding, due %s.\n%s", invoice.Number, amount, invoice.DueDate,
			s.customerPortalURL(invoice.Slug)+"/invoices/"+strconv.FormatInt(invoice.InvoiceID, 10))
	return mailDelivery{
		To: []string{invoice.Recipient}, Cc: cc, Subject: replace.Replace(invoice.Subject),
		Text: body, ReplyTo: settings.EmailFromAddress, SenderName: settings.EmailFromName,
	}, true, nil
}

// ReminderPlaceholders renders the tier text consistently in the worklist and email.
func ReminderPlaceholders(number string, balance int64, currency, due, company string) *strings.Replacer {
	if due == "" {
		due = "on receipt"
	}
	amount := strings.TrimSpace(centsForEmail(balance) + " " + currency)
	return strings.NewReplacer(":invoice", number, ":amount", amount, ":due", due, ":company", company)
}

// sendRecurringInvoice delivers the recurring post-and-email intent through
// the same sender as the staff invoice modal, with the PDF attached and the
// portal link. The contact's invoice_emails_enabled flag gates the automated
// send; an opted-out or missing contact cancels the intent instead of recording
// a delivery.
func (s *Service) sendRecurringInvoice(ctx context.Context, lease *jobs.Lease) error {
	work := lease.Work()
	var payload InvoiceEmail
	if err := json.Unmarshal(work.Payload, &payload); err != nil || payload.InvoiceID <= 0 {
		return jobs.ErrPermanent
	}
	company, err := s.app.FindRecordById("companies", work.CompanyID)
	if errors.Is(err, sql.ErrNoRows) {
		return jobs.ErrCancelled
	}
	if err != nil {
		return err
	}
	if !company.GetBool("active") || company.GetString("deleted_at") != "" {
		return jobs.ErrCancelled
	}
	invoice, err := s.app.FindFirstRecordByFilter("invoices",
		"company = {:company} && public_id = {:invoice} && deleted_at = '' && journal_entry != '' && recurring_document != '' && (status = 'posted' || status = 'partial' || status = 'paid')",
		dbx.Params{"company": company.Id, "invoice": payload.InvoiceID})
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return jobs.ErrCancelled
		}
		return err
	}
	contact, err := s.app.FindRecordById("contacts", invoice.GetString("contact"))
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if err != nil || contact.GetString("company") != company.Id || contact.GetString("deleted_at") != "" {
		return jobs.ErrCancelled
	}
	recipient := strings.TrimSpace(payload.Recipient)
	if recipient == "" {
		recipient = strings.TrimSpace(contact.GetString("email"))
	}
	address, err := mail.ParseAddress(recipient)
	if err != nil {
		return jobs.ErrCancelled
	}
	sent, err := salesmail.SendInvoice(s.app, company, invoice, contact, salesmail.InvoiceSendInput{
		To: []mail.Address{*address}, Message: salesmail.InvoiceSettings(company).DefaultMessage(),
		Enroll: true,
	}, func(app core.App, company *core.Record, email salesmail.Email) (bool, error) {
		return true, s.deliverSalesEmail(ctx, lease, email)
	})
	if err != nil {
		return err
	}
	if !sent {
		return jobs.ErrCancelled
	}
	return nil
}

func (s *Service) deliverSalesEmail(ctx context.Context, lease *jobs.Lease, email salesmail.Email) error {
	delivery := mailDelivery{
		Subject: email.Subject, Text: email.Text, HTML: email.HTML,
		ReplyTo: email.ReplyTo, SenderName: email.SenderName,
	}
	for _, address := range email.To {
		delivery.To = append(delivery.To, address.String())
	}
	for _, address := range email.Cc {
		delivery.Cc = append(delivery.Cc, address.Address)
	}
	for _, address := range email.Bcc {
		delivery.Bcc = append(delivery.Bcc, address.Address)
	}
	for name, data := range email.Attachments {
		delivery.Attachments = append(delivery.Attachments, mailAttachment{name: name, mimeType: "application/pdf", data: data})
	}
	return s.deliverMail(ctx, lease, delivery, nil)
}

func (s *Service) customerPortalURL(slug string) string {
	return strings.TrimRight(s.app.Settings().Meta.AppURL, "/") + "/pay/" + url.PathEscape(slug)
}

func centsForEmail(cents int64) string {
	whole := strconv.FormatInt(cents/100, 10)
	for at := len(whole) - 3; at > 0; at -= 3 {
		whole = whole[:at] + "," + whole[at:]
	}
	return fmt.Sprintf("%s.%02d", whole, cents%100)
}
