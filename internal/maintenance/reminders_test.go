package maintenance

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/jobs"
	"github.com/compdani/lineledger/internal/ledger"
)

func TestReminderTiersUseCompanyDayAndRecheckCustomerConsent(t *testing.T) {
	app := maintenanceApp(t)
	makeForeignCompany(t, app, "reminder-books")
	company, err := app.FindFirstRecordByData("companies", "slug", "reminder-books")
	if err != nil {
		t.Fatal(err)
	}
	company.Set("settings", map[string]any{"invoice_settings": map[string]any{
		"email_cc_self": true, "email_from_address": "billing@example.test", "email_from_name": "Billing",
	}})
	if err := app.Save(company); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	actor, err := access.NewWorkerPrincipal(app, RecurringCompanyKind, "test-token", company.Id)
	if err != nil {
		t.Fatal(err)
	}
	insert := func(name string, data map[string]any) *core.Record {
		t.Helper()
		col, err := app.FindCollectionByNameOrId(name)
		if err != nil {
			t.Fatal(err)
		}
		record := core.NewRecord(col)
		record.Set("company", company.Id)
		for key, value := range data {
			record.Set(key, value)
		}
		if err := app.Save(record); err != nil {
			t.Fatal(err)
		}
		return record
	}
	insert("accounts", map[string]any{"public_id": 1, "code": "1200", "name": "Receivables",
		"subtype": "accounts_receivable", "type": "asset", "normal_balance": "debit", "is_active": true, "is_system": true})
	insert("accounts", map[string]any{"public_id": 2, "code": "4000", "name": "Sales",
		"subtype": "income", "type": "income", "normal_balance": "credit", "is_active": true})
	contact := insert("contacts", map[string]any{"public_id": 8, "display_name": "Customer", "is_customer": true,
		"is_active": true, "reminder_emails_enabled": true, "email": "customer@example.test"})
	svc := ledger.NewService(app, nil)
	for _, due := range []string{"2026-06-01", "2026-05-01"} {
		invoice, err := svc.SaveInvoice(ctx, actor, company.Id, ledger.InvoiceInput{
			ContactID: 8, InvoiceDate: "2026-05-01", DueDate: due,
			Lines: []ledger.DocumentLineInput{{AccountID: 2, Quantity: "1", UnitPriceCents: 123456}},
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := svc.PostInvoice(ctx, actor, company.Id, invoice.ID); err != nil {
			t.Fatal(err)
		}
	}
	run := func(at time.Time) {
		t.Helper()
		if err := app.RunInTransaction(func(tx core.App) error {
			return queueDueReminders(ctx, tx, company, at)
		}); err != nil {
			t.Fatal(err)
		}
	}
	read := func(want int) []*core.Record {
		t.Helper()
		rows, err := app.FindRecordsByFilter(string(jobs.Outbox), "kind = {:kind}", "dedupe_key", 0, 0,
			dbx.Params{"kind": ReminderEmailKind})
		if err != nil || len(rows) != want {
			t.Fatalf("got %d reminders, want %d (%v)", len(rows), want, err)
		}
		return rows
	}
	asOf := time.Date(2026, 5, 29, 4, 0, 0, 0, time.UTC)
	run(asOf.Add(-time.Minute))
	read(1)
	run(asOf)
	run(asOf)
	rows := read(2)
	service := New(app, Settings{})
	for _, row := range rows {
		var payload ReminderEmail
		if err := json.Unmarshal([]byte(row.GetString("payload")), &payload); err != nil {
			t.Fatal(err)
		}
		tier, err := app.FindRecordById("reminder_tiers", payload.TierID)
		if err != nil {
			t.Fatal(err)
		}
		offset := tier.GetInt("offset_days")
		if offset != -3 && offset != 14 {
			t.Fatalf("unexpected reminder offset %d", offset)
		}
		message, eligible, err := service.reminderMessage(ctx, company.Id, payload)
		if err != nil || !eligible || len(message.To) != 1 || message.To[0] != "customer@example.test" ||
			len(message.Cc) != 1 || message.Cc[0] != "billing@example.test" || !strings.Contains(message.Text, "1,234.56 CAD") || !strings.Contains(message.Text, "/pay/reminder-books") {
			t.Fatalf("message=%+v eligible=%t error=%v", message, eligible, err)
		}
		_, eligible, err = service.reminderMessage(ctx, "another-tenant", payload)
		if err != nil || eligible {
			t.Fatalf("cross-tenant eligibility=%t error=%v", eligible, err)
		}
	}
	// A foreign invoice names its own currency, and no copy goes out when the
	// company hasn't asked for one.
	company.Set("settings", map[string]any{"invoice_settings": map[string]any{"email_from_address": "billing@example.test"}})
	if err := app.Save(company); err != nil {
		t.Fatal(err)
	}
	if _, err := app.DB().NewQuery("UPDATE invoices SET currency_code = 'EUR' WHERE company = {:company}").
		Bind(dbx.Params{"company": company.Id}).Execute(); err != nil {
		t.Fatal(err)
	}
	var foreign ReminderEmail
	if err := json.Unmarshal([]byte(rows[0].GetString("payload")), &foreign); err != nil {
		t.Fatal(err)
	}
	if message, eligible, err := service.reminderMessage(ctx, company.Id, foreign); err != nil || !eligible ||
		len(message.Cc) != 0 || !strings.Contains(message.Text, "1,234.56 EUR") {
		t.Fatalf("foreign message=%+v eligible=%t error=%v", message, eligible, err)
	}
	contact.Set("reminder_emails_enabled", false)
	if err := app.Save(contact); err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		var payload ReminderEmail
		if err := json.Unmarshal([]byte(row.GetString("payload")), &payload); err != nil {
			t.Fatal(err)
		}
		_, eligible, err := service.reminderMessage(ctx, company.Id, payload)
		if err != nil || eligible {
			t.Fatalf("opted-out eligibility=%t error=%v", eligible, err)
		}
	}
}
