package salesmail_test

import (
	"net/mail"
	"strings"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/pocketbase/core"

	"github.com/compdani/lineledger/internal/pbtest"
	"github.com/compdani/lineledger/internal/reporting"
	"github.com/compdani/lineledger/internal/salesmail"
	_ "github.com/compdani/lineledger/migrations"
)

type mailTestEnv struct {
	app     core.App
	company *core.Record
	contact *core.Record
	invoice *core.Record
}

func newMailTestEnv(t *testing.T) *mailTestEnv {
	t.Helper()
	app := core.NewBaseApp(core.BaseAppConfig{DataDir: pbtest.Dir(t)})
	if err := app.Bootstrap(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = app.ClearBootstrap() })
	app.Settings().Meta.AppURL = "https://books.test"
	company := save(t, app, "companies", map[string]any{
		"name": "Northwind Studio", "slug": "northwind", "active": true, "currency_code": "USD",
		"timezone": "UTC", "fiscal_year_start_month": 1, "setup_completed_at": time.Now().UTC(),
		"settings": map[string]any{"invoice_settings": map[string]any{
			"email_from_address": "billing@northwind.test", "email_from_name": "Northwind Billing",
		}},
	})
	account := save(t, app, "accounts", map[string]any{
		"public_id": 4000, "company": company.Id, "code": "4000", "name": "Services",
		"type": "income", "subtype": "income", "normal_balance": "credit", "is_active": true,
	})
	contact := save(t, app, "contacts", map[string]any{
		"public_id": 11, "company": company.Id, "display_name": "Harbour Supply",
		"email": "buyer@harbour.test", "is_customer": true, "is_active": true,
	})
	invoice := save(t, app, "invoices", map[string]any{
		"public_id": 19, "company": company.Id, "contact": contact.Id, "invoice_no": "INV-SHARED-1",
		"invoice_date": "2026-06-01", "due_date": "2026-06-30", "status": "posted",
		"subtotal_cents": 10000, "tax_cents": 0, "total_cents": 10000, "amount_paid_cents": 0,
		"reconciled_cents": 0, "customer_message": "Thank you!",
	})
	save(t, app, "invoice_lines", map[string]any{
		"public_id": 20, "company": company.Id, "invoice": invoice.Id, "account": account.Id,
		"description": "Consulting", "quantity": "1.0000", "unit_price_cents": 10000,
		"line_subtotal_cents": 10000, "line_tax_cents": 0, "line_total_cents": 10000, "line_order": 0,
	})
	return &mailTestEnv{app: app, company: company, contact: contact, invoice: invoice}
}

func save(t *testing.T, app core.App, collection string, values map[string]any) *core.Record {
	t.Helper()
	col, err := app.FindCollectionByNameOrId(collection)
	if err != nil {
		t.Fatal(err)
	}
	record := core.NewRecord(col)
	for key, value := range values {
		record.Set(key, value)
	}
	if err := app.Save(record); err != nil {
		t.Fatalf("save %s: %v", collection, err)
	}
	return record
}

func TestSendInvoiceRequiresOptInAndComposesSharedTemplate(t *testing.T) {
	env := newMailTestEnv(t)
	to := []mail.Address{{Name: "Buyer", Address: "buyer@harbour.test"}}
	cc := []mail.Address{{Address: "cc@harbour.test"}}
	bcc := []mail.Address{{Address: "audit@harbour.test"}}

	var sent salesmail.Email
	transport := func(app core.App, company *core.Record, email salesmail.Email) (bool, error) {
		sent = email
		return true, nil
	}
	ok, err := salesmail.SendInvoice(env.app, env.company, env.invoice, env.contact, salesmail.InvoiceSendInput{
		To: to, Cc: cc, Bcc: bcc, Message: "Here is your invoice.",
	}, transport)
	if err != nil || ok {
		t.Fatalf("automated send to an opted-out customer = %v, %v", ok, err)
	}
	if sent.Subject != "" {
		t.Fatal("opted-out send composed a message")
	}

	env.contact.Set("invoice_emails_enabled", true)
	if err := env.app.Save(env.contact); err != nil {
		t.Fatal(err)
	}
	ok, err = salesmail.SendInvoice(env.app, env.company, env.invoice, env.contact, salesmail.InvoiceSendInput{
		To: to, Cc: cc, Bcc: bcc, Message: "Here is your invoice.",
	}, transport)
	if err != nil || !ok {
		t.Fatalf("opted-in send = %v, %v", ok, err)
	}
	if sent.Subject != "Invoice INV-SHARED-1 from Northwind Studio" {
		t.Fatalf("subject = %q", sent.Subject)
	}
	for _, want := range []string{
		"Hello!", "Here is your invoice.", "Invoice INV-SHARED-1 — 100.00 USD, due 2026-06-30.",
		"View & pay invoice", "https://books.test/pay/northwind/invoices/19", "Northwind Studio",
	} {
		if !strings.Contains(sent.Text, want) {
			t.Errorf("text missing %q: %s", want, sent.Text)
		}
	}
	if len(sent.To) != 1 || sent.To[0].Address != "buyer@harbour.test" || len(sent.Cc) != 1 || len(sent.Bcc) != 1 {
		t.Fatalf("recipients = %+v %+v %+v", sent.To, sent.Cc, sent.Bcc)
	}
	if !strings.Contains(sent.ReplyTo, "billing@northwind.test") || !strings.Contains(sent.ReplyTo, "Northwind Billing") {
		t.Fatalf("reply-to = %q", sent.ReplyTo)
	}
	pdf, found := sent.Attachments["invoice-INV-SHARED-1.pdf"]
	if !found || !strings.HasPrefix(string(pdf), "%PDF-") {
		t.Fatalf("invoice attachment = %v", sent.Attachments)
	}
}

func TestStatementEmailUsesLaravelSubjectBalanceAndFilename(t *testing.T) {
	env := newMailTestEnv(t)
	doc := reporting.NewDocumentPDF(env.company, "Customer Statement", "")
	doc.AddTotal("Total Due", 12345)
	var sent salesmail.Email
	ok, err := salesmail.SendStatement(env.app, env.company, env.contact, doc, salesmail.StatementFilename(env.contact, "2026-06-30"), salesmail.StatementSendInput{
		To: []mail.Address{{Address: "buyer@harbour.test"}}, Message: "Your statement is attached.",
		Type: "open", Start: "2026-01-01", End: "2026-06-30",
	}, func(app core.App, company *core.Record, email salesmail.Email) (bool, error) {
		sent = email
		return true, nil
	})
	if err != nil || !ok {
		t.Fatalf("statement send = %v, %v", ok, err)
	}
	if sent.Subject != "Statement from Northwind Studio" {
		t.Fatalf("subject = %q", sent.Subject)
	}
	if !strings.Contains(sent.Text, "Statement as of 2026-06-30 — balance 123.45 USD.") {
		t.Fatalf("statement text = %s", sent.Text)
	}
	if _, found := sent.Attachments["statement-harbour-supply-2026-06-30.pdf"]; !found {
		t.Fatalf("statement attachment = %v", sent.Attachments)
	}
}
