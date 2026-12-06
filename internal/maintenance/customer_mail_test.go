package maintenance

import (
	"bufio"
	"fmt"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/jobs"
)

// TestRecurringInvoiceEmailUsesSharedSenderWithPDFAndPortalLink proves the
// post_and_email outbox intent reaches the shared invoice sender: opt-in,
// subject, portal link and PDF attachment all match the staff send.
func TestRecurringInvoiceEmailUsesSharedSenderWithPDFAndPortalLink(t *testing.T) {
	app, messages, stop := recurringMailApp(t)
	defer stop()
	company, contact, invoice := recurringMailRecords(t, app, true)

	service := New(app, Settings{})
	if err := service.Bind(); err != nil {
		t.Fatal(err)
	}
	intent, err := jobs.Enqueue(app, jobs.Outbox, jobs.Intent{
		CompanyID: company.Id, Kind: InvoiceEmailKind, DedupeKey: "recurring-invoice:" + invoice.Id + ":2026-06-30",
		Payload: InvoiceEmail{InvoiceID: invoice.GetInt64("public_id"), Recipient: contact.GetString("email")},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := app.OnServe().Trigger(&core.ServeEvent{App: app}); err != nil {
		t.Fatal(err)
	}
	var raw string
	select {
	case raw = <-messages:
	case <-time.After(15 * time.Second):
		rows, _ := app.FindRecordsByFilter(string(jobs.Outbox), "company = {:company}", "", 0, 0, map[string]any{"company": company.Id})
		for _, row := range rows {
			t.Logf("outbox state=%s attempts=%d last_error=%q delivery=%q", row.GetString("state"), row.GetInt("attempts"), row.GetString("last_error"), row.GetString("delivery_receipt"))
		}
		t.Fatal("SMTP relay did not receive the recurring invoice")
	}
	for _, want := range []string{
		"Subject: Invoice INV-MAIL-1 from Recurring Books",
		"no-reply@example.test",
		"multipart/mixed",
		"invoice-INV-MAIL-1.pdf",
		"https://books.test/pay/recurring-books/invoices/41",
		"Invoice INV-MAIL-1",
	} {
		if !strings.Contains(raw, want) {
			t.Errorf("recurring invoice mail missing %q:\n%s", want, raw)
		}
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		row, err := app.FindRecordById(string(jobs.Outbox), intent.ID)
		if err != nil {
			t.Fatal(err)
		}
		if row.GetString("state") == "delivered" {
			if row.GetString("delivery_receipt") != "smtp-accepted" {
				t.Fatalf("delivery receipt = %q", row.GetString("delivery_receipt"))
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("recurring invoice outbox state = %q", row.GetString("state"))
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestRecurringInvoiceEmailIsCancelledWhenCustomerOptedOut(t *testing.T) {
	app, messages, stop := recurringMailApp(t)
	defer stop()
	company, contact, invoice := recurringMailRecords(t, app, false)

	service := New(app, Settings{})
	if err := service.Bind(); err != nil {
		t.Fatal(err)
	}
	intent, err := jobs.Enqueue(app, jobs.Outbox, jobs.Intent{
		CompanyID: company.Id, Kind: InvoiceEmailKind, DedupeKey: "recurring-invoice:" + invoice.Id + ":2026-06-30",
		Payload: InvoiceEmail{InvoiceID: invoice.GetInt64("public_id"), Recipient: contact.GetString("email")},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := app.OnServe().Trigger(&core.ServeEvent{App: app}); err != nil {
		t.Fatal(err)
	}
	select {
	case message := <-messages:
		t.Fatalf("opted-out customer received mail: %s", message)
	case <-time.After(2 * time.Second):
	}
	row, err := app.FindRecordById(string(jobs.Outbox), intent.ID)
	if err != nil {
		t.Fatal(err)
	}
	if state := row.GetString("state"); state != "cancelled" {
		t.Fatalf("opted-out outbox state = %q, last_error=%q, want cancelled", state, row.GetString("last_error"))
	}
	if row.GetString("delivery_receipt") != "" {
		t.Fatalf("opted-out intent recorded a delivery: %q", row.GetString("delivery_receipt"))
	}
}

// A suspended company, or a contact deleted since, sends nothing.
func TestRecurringInvoiceEmailIsCancelledForClosedRecords(t *testing.T) {
	for _, closed := range []string{"company", "contact"} {
		t.Run(closed, func(t *testing.T) { testClosedRecurringMail(t, closed) })
	}
}

func testClosedRecurringMail(t *testing.T, closed string) {
	app, messages, stop := recurringMailApp(t)
	defer stop()
	company, contact, invoice := recurringMailRecords(t, app, true)

	if closed == "company" {
		company.Set("active", false)
		if err := app.Save(company); err != nil {
			t.Fatal(err)
		}
	} else {
		contact.Set("deleted_at", time.Now().UTC())
		if err := app.Save(contact); err != nil {
			t.Fatal(err)
		}
	}
	service := New(app, Settings{})
	if err := service.Bind(); err != nil {
		t.Fatal(err)
	}
	intent, err := jobs.Enqueue(app, jobs.Outbox, jobs.Intent{
		CompanyID: company.Id, Kind: InvoiceEmailKind, DedupeKey: "recurring-invoice:" + invoice.Id + ":2026-06-30",
		Payload: InvoiceEmail{InvoiceID: invoice.GetInt64("public_id"), Recipient: contact.GetString("email")},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := app.OnServe().Trigger(&core.ServeEvent{App: app}); err != nil {
		t.Fatal(err)
	}
	select {
	case message := <-messages:
		t.Fatalf("opted-out customer received mail: %s", message)
	case <-time.After(2 * time.Second):
	}
	row, err := app.FindRecordById(string(jobs.Outbox), intent.ID)
	if err != nil {
		t.Fatal(err)
	}
	if state := row.GetString("state"); state != "cancelled" {
		t.Fatalf("opted-out outbox state = %q, last_error=%q, want cancelled", state, row.GetString("last_error"))
	}
	if row.GetString("delivery_receipt") != "" {
		t.Fatalf("opted-out intent recorded a delivery: %q", row.GetString("delivery_receipt"))
	}
}

func recurringMailApp(t *testing.T) (core.App, chan string, func()) {
	t.Helper()
	app := maintenanceApp(t)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	host, port, err := net.SplitHostPort(listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	portN, err := strconv.Atoi(port)
	if err != nil {
		t.Fatal(err)
	}
	app.Settings().SMTP.Enabled = true
	app.Settings().SMTP.Host = host
	app.Settings().SMTP.Port = portN
	app.Settings().Meta.SenderAddress = "sender@example.test"
	app.Settings().Meta.SenderName = "LineLedger"
	app.Settings().Meta.AppURL = "https://books.test"
	if err := app.Save(app.Settings()); err != nil {
		t.Fatal(err)
	}
	messages := make(chan string, 2)
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			_ = conn.SetDeadline(time.Now().Add(15 * time.Second))
			fmt.Fprint(conn, "220 localhost\r\n")
			scanner := bufio.NewScanner(conn)
			for scanner.Scan() {
				switch line := scanner.Text(); {
				case line == "DATA":
					fmt.Fprint(conn, "354 Send message\r\n")
					var message strings.Builder
					for scanner.Scan() && scanner.Text() != "." {
						message.WriteString(scanner.Text() + "\n")
					}
					messages <- message.String()
					fmt.Fprint(conn, "250 accepted\r\n")
				default:
					fmt.Fprint(conn, "250 ok\r\n")
				}
			}
			_ = conn.Close()
		}
	}()
	return app, messages, func() { _ = listener.Close() }
}

func recurringMailRecords(t *testing.T, app core.App, optIn bool) (*core.Record, *core.Record, *core.Record) {
	t.Helper()
	company := saveMaintenance(t, app, "companies", map[string]any{
		"name": "Recurring Books", "slug": "recurring-books", "active": true, "currency_code": "USD",
		"timezone": "UTC", "fiscal_year_start_month": 1, "setup_completed_at": time.Now().UTC(),
		"settings": map[string]any{"invoice_settings": map[string]any{
			"email_from_address": "billing@recurring.test", "email_from_name": "Recurring Billing",
		}},
	})
	account := saveMaintenance(t, app, "accounts", map[string]any{
		"public_id": 4000, "company": company.Id, "code": "4000", "name": "Services",
		"type": "income", "subtype": "income", "normal_balance": "credit", "is_active": true,
	})
	contact := saveMaintenance(t, app, "contacts", map[string]any{
		"public_id": 8, "company": company.Id, "display_name": "Customer",
		"email": "customer@example.test", "is_customer": true, "is_active": true,
		"invoice_emails_enabled": optIn,
	})
	schedule := saveMaintenance(t, app, "recurring_documents", map[string]any{
		"company": company.Id, "name": "Subscription", "document_kind": "invoice",
		"frequency": "monthly", "day_anchor": "last_day", "start_date": "2026-01-31",
		"end_type": "never", "is_active": true, "automation_mode": "post_and_email",
		"template": map[string]any{"memo": "Subscription"},
	})
	journal := saveMaintenance(t, app, "journal_entries", map[string]any{
		"public_id": 90, "company": company.Id, "entry_no": "JE-000090", "entry_date": "2026-06-30",
		"is_posted": true, "posted_at": time.Now().UTC(), "revision": 1,
	})
	invoice := saveMaintenance(t, app, "invoices", map[string]any{
		"public_id": 41, "company": company.Id, "contact": contact.Id, "invoice_no": "INV-MAIL-1",
		"invoice_date": "2026-06-30", "due_date": "2026-07-30", "status": "posted",
		"subtotal_cents": 5000, "tax_cents": 0, "total_cents": 5000, "amount_paid_cents": 0,
		"reconciled_cents": 0, "journal_entry": journal.Id, "recurring_document": schedule.Id,
	})
	saveMaintenance(t, app, "invoice_lines", map[string]any{
		"public_id": 42, "company": company.Id, "invoice": invoice.Id, "account": account.Id,
		"description": "Subscription", "quantity": "1.0000", "unit_price_cents": 5000,
		"line_subtotal_cents": 5000, "line_tax_cents": 0, "line_total_cents": 5000, "line_order": 0,
	})
	return company, contact, invoice
}

func saveMaintenance(t *testing.T, app core.App, collection string, values map[string]any) *core.Record {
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
