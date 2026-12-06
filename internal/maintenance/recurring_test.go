package maintenance

import (
	"context"
	"slices"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/jobs"
	"github.com/compdani/lineledger/internal/ledger"
)

func TestRecurringCatchUpAdvancesAndQueuesOnlyLatestPostedInvoice(t *testing.T) {
	app := maintenanceApp(t)
	makeForeignCompany(t, app, "recurring-books")
	company, err := app.FindFirstRecordByData("companies", "slug", "recurring-books")
	if err != nil {
		t.Fatal(err)
	}
	company.Set("lock_date", "2026-01-31")
	if err := app.Save(company); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	actor, err := access.NewWorkerPrincipal(app, RecurringCompanyKind, "test-token", company.Id)
	if err != nil {
		t.Fatal(err)
	}
	insert := func(table string, values map[string]any) *core.Record {
		t.Helper()
		col, err := app.FindCollectionByNameOrId(table)
		if err != nil {
			t.Fatal(err)
		}
		rec := core.NewRecord(col)
		rec.Set("company", company.Id)
		for key, value := range values {
			rec.Set(key, value)
		}
		if err := app.Save(rec); err != nil {
			t.Fatalf("create %s: %v", table, err)
		}
		return rec
	}
	for _, account := range []struct {
		id                           int
		code, subtype, kind, balance string
		system                       bool
	}{
		{1, "1200", "accounts_receivable", "asset", "debit", true},
		{2, "4000", "income", "income", "credit", false},
	} {
		insert("accounts", map[string]any{"public_id": account.id, "code": account.code, "name": account.subtype,
			"subtype": account.subtype, "type": account.kind, "normal_balance": account.balance,
			"is_active": true, "is_system": account.system})
	}
	insert("contacts", map[string]any{
		"public_id": 8, "display_name": "Customer", "is_customer": true, "is_active": true, "email": "customer@example.test",
	})
	term := insert("payment_terms", map[string]any{"public_id": 1, "name": "Net 15", "days": 15, "is_active": true})
	template := insert("recurring_documents", map[string]any{
		"name": "Customer subscription", "document_kind": "invoice", "terms": term.Id,
		"frequency": "monthly", "day_anchor": "day_of_month", "day_of_month": 31,
		"start_date": "2026-01-31", "next_run_date": "2026-01-31", "end_type": "after_occurrences",
		"max_occurrences": 3, "is_active": true, "automation_mode": "post_and_email",
		"template": recurringDocumentTemplate{ContactID: 8, Memo: "Monthly subscription",
			Lines: []ledger.DocumentLineInput{{AccountID: 2, Quantity: "1", UnitPriceCents: 1512}}},
	})
	window := time.Date(2026, 4, 3, 2, 0, 0, 0, time.UTC)
	for range 2 {
		if err := app.RunInTransaction(func(tx core.App) error {
			return generateRecurring(ctx, tx, actor, "recurring_documents", template.Id, window)
		}); err != nil {
			t.Fatal(err)
		}
	}
	var rows []struct {
		Date   string `db:"invoice_date"`
		Due    string `db:"due_date"`
		Status string `db:"status"`
		Total  int    `db:"total_cents"`
	}
	err = app.DB().NewQuery(`SELECT invoice_date, due_date, status, total_cents FROM invoices
		WHERE company = {:company} AND recurring_document = {:id} ORDER BY invoice_date`).
		Bind(dbx.Params{"company": company.Id, "id": template.Id}).All(&rows)
	if err != nil || len(rows) != 3 {
		t.Fatalf("occurrences = %v, error = %v", rows, err)
	}
	wantDates := []string{"2026-01-31", "2026-02-28", "2026-03-31"}
	wantDue := []string{"2026-02-15", "2026-03-15", "2026-04-15"}
	for i, rec := range rows {
		if rec.Date != wantDates[i] || rec.Due != wantDue[i] || rec.Total != 1512 ||
			(rec.Status == "draft") != (i == 0) {
			t.Fatalf("occurrence %d = %+v", i, rec)
		}
	}
	alerts, err := app.FindRecordsByFilter(string(jobs.Outbox), "kind = {:kind}", "", 0, 0, dbx.Params{"kind": InvoiceEmailKind})
	if err != nil || len(alerts) != 1 || alerts[0].GetString("dedupe_key") != "recurring-invoice:"+template.Id+":2026-03-31" {
		t.Fatalf("automated invoice outbox = %v, error = %v", alerts, err)
	}

	schedule := insert("recurring_journal_entries", map[string]any{
		"name": "Quarterly journal", "frequency": "quarterly", "day_anchor": "last_business_day",
		"start_date": "2025-11-28", "next_run_date": "2025-11-28", "end_type": "on_date",
		"end_date": "2026-02-28", "is_active": true,
		"template": recurringJournalTemplate{Memo: "Accrual", Lines: []ledger.V1JournalLineInput{
			{AccountID: 1, ContactID: 8, DebitCents: 45}, {AccountID: 2, CreditCents: 45},
		}},
	})
	if err := app.RunInTransaction(func(tx core.App) error {
		return generateRecurring(ctx, tx, actor, "recurring_journal_entries", schedule.Id, window)
	}); err != nil {
		t.Fatal(err)
	}
	// Simulate a stale schedule cursor after one of its draft dates was edited.
	// The durable occurrence must prevent a second draft for the original day.
	first, err := app.FindFirstRecordByFilter("journal_entries", "recurring_journal_entry = {:id} && entry_date = '2025-11-28'",
		dbx.Params{"id": schedule.Id})
	if err != nil {
		t.Fatal(err)
	}
	first.Set("entry_date", "2025-11-29")
	if err := app.Save(first); err != nil {
		t.Fatal(err)
	}
	schedule, err = app.FindRecordById("recurring_journal_entries", schedule.Id)
	if err != nil {
		t.Fatal(err)
	}
	schedule.Set("is_active", true)
	schedule.Set("next_run_date", "2025-11-28")
	if err := app.Save(schedule); err != nil {
		t.Fatal(err)
	}
	if err := app.RunInTransaction(func(tx core.App) error {
		return generateRecurring(ctx, tx, actor, "recurring_journal_entries", schedule.Id, window)
	}); err != nil {
		t.Fatal(err)
	}
	schedule, err = app.FindRecordById("recurring_journal_entries", schedule.Id)
	if err != nil || schedule.GetInt("occurrences_generated") != 2 || schedule.GetBool("is_active") {
		t.Fatalf("stale-cursor replay changed generation count or schedule state: %v, %v", schedule, err)
	}

	var journalDates []string
	err = app.DB().NewQuery(`SELECT entry_date FROM journal_entries
		WHERE company = {:company} AND recurring_journal_entry = {:id} AND is_posted = false ORDER BY entry_date`).
		Bind(dbx.Params{"company": company.Id, "id": schedule.Id}).Column(&journalDates)
	if err != nil || !slices.Equal(journalDates, []string{"2025-11-29", "2026-02-27"}) {
		t.Fatalf("recurring journal dates = %v, error = %v", journalDates, err)
	}
}
