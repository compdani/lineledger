package ledger_test

import (
	"context"
	"strings"
	"testing"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/audit"
	"github.com/compdani/lineledger/internal/ledger"
	"github.com/compdani/lineledger/internal/quickbooks"
)

func seedContactsFromFixture(t *testing.T, app core.App, companyID string, file quickbooks.ContactsFile) {
	t.Helper()
	col, err := app.FindCollectionByNameOrId(ledger.CollectionContacts)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range file.Rows {
		existing, _ := app.FindFirstRecordByFilter(
			ledger.CollectionContacts,
			"company = {:company} && display_name = {:name}",
			dbx.Params{"company": companyID, "name": row.DisplayName},
		)
		if existing != nil {
			if file.Role == quickbooks.ContactRoleCustomer {
				existing.Set("is_customer", true)
			} else {
				existing.Set("is_vendor", true)
			}
			if err := app.Save(existing); err != nil {
				t.Fatal(err)
			}
			continue
		}
		pubID, err := ledger.NextSequence(app, "contacts.public_id")
		if err != nil {
			t.Fatal(err)
		}
		rec := core.NewRecord(col)
		rec.Set("public_id", pubID)
		rec.Set("company", companyID)
		rec.Set("display_name", row.DisplayName)
		rec.Set("is_customer", file.Role == quickbooks.ContactRoleCustomer)
		rec.Set("is_vendor", file.Role == quickbooks.ContactRoleVendor)
		rec.Set("is_employee", false)
		rec.Set("is_active", row.IsActive)
		if err := app.Save(rec); err != nil {
			t.Fatal(err)
		}
	}
}

func countTableRows(t *testing.T, app core.App, table, companyID string) int {
	t.Helper()
	var n int
	if err := app.DB().NewQuery("SELECT COUNT(*) FROM " + table + " WHERE company = {:company}").
		Bind(dbx.Params{"company": companyID}).Row(&n); err != nil {
		t.Fatalf("count %s: %v", table, err)
	}
	return n
}

func TestQuickBooksFullHistoryReconstructionMatchesBothGoldenOracles(t *testing.T) {
	for _, format := range []string{"csv", "iif"} {
		t.Run(format, func(t *testing.T) {
			env := newAccountEnv(t)
			svc := ledger.NewService(env.app, env.access)
			ctx := context.Background()

			// Start full_history wizard run so rollback & lock tests use the real lifecycle.
			if _, err := svc.StartOrResumeQuickBooksMigration(ctx, env.actor, env.company.Id, ledger.QuickBooksModeFullHistory, ""); err != nil {
				t.Fatalf("start full_history run: %v", err)
			}
			histStart := "2024-01-01"
			if _, err := svc.UpdateQuickBooksMigrationSetup(ctx, env.actor, env.company.Id, ledger.QuickBooksMigrationSetupInput{
				HistoryStartDate: &histStart,
			}); err != nil {
				t.Fatalf("update setup: %v", err)
			}

			// 1. Import accounts from full-history-reconstruction/accounts.csv.
			chartBytes := openQuickBooksFixture(t, "full-history-reconstruction", "accounts.csv")
			chart, err := quickbooks.ParseChart(strings.NewReader(string(chartBytes)))
			if err != nil {
				t.Fatalf("parse chart: %v", err)
			}
			chartRes, err := svc.CommitQuickBooksChart(ctx, env.actor, env.company.Id, chart)
			if err != nil || !chartRes.OK() {
				t.Fatalf("commit chart = %+v, err=%v", chartRes, err)
			}

			// 2. Seed customers and vendors from full-history-reconstruction/customers.csv & vendors.csv.
			custFile, err := quickbooks.ParseCustomers(strings.NewReader(string(openQuickBooksFixture(t, "full-history-reconstruction", "customers.csv"))))
			if err != nil {
				t.Fatalf("parse customers: %v", err)
			}
			vendFile, err := quickbooks.ParseVendors(strings.NewReader(string(openQuickBooksFixture(t, "full-history-reconstruction", "vendors.csv"))))
			if err != nil {
				t.Fatalf("parse vendors: %v", err)
			}
			seedContactsFromFixture(t, env.app, env.company.Id, custFile)
			seedContactsFromFixture(t, env.app, env.company.Id, vendFile)

			var sources []ledger.QuickBooksReplaySource
			if format == "csv" {
				sources = []ledger.QuickBooksReplaySource{
					journalCSVSource(openQuickBooksFixture(t, "full-history-reconstruction", "journal-2024.csv")),
					journalCSVSource(openQuickBooksFixture(t, "full-history-reconstruction", "journal-2025.csv")),
				}
			} else {
				sources = []ledger.QuickBooksReplaySource{
					iifSource(openQuickBooksFixture(t, "full-history-reconstruction", "journal-2024.iif")),
					iifSource(openQuickBooksFixture(t, "full-history-reconstruction", "journal-2025.iif")),
				}
			}

			opts := ledger.QuickBooksReplayOptions{
				AutoCreateAccounts:   false,
				LinkContactNames:     true,
				ReconstructDocuments: true,
			}

			// 3. Preview writes nothing.
			preview, err := svc.PreviewQuickBooksReplay(ctx, env.actor, env.company.Id, sources, opts)
			if err != nil || !preview.OK() || len(preview.CreatedIDs) != 0 {
				t.Fatalf("preview = %+v, err=%v", preview, err)
			}
			if countTableRows(t, env.app, ledger.CollectionJournalEntries, env.company.Id) != 0 {
				t.Fatal("preview must not create journal entries")
			}

			// 4. Commit full-history replay + reconstruction + FIFO application.
			replay, err := svc.CommitQuickBooksReplay(ctx, env.actor, env.company.Id, sources, opts)
			if err != nil {
				t.Fatalf("commit replay: %v", err)
			}
			if !replay.OK() || replay.Summary.Committed != 23 || replay.Summary.DocumentsCreated != 19 {
				t.Fatalf("replay summary = %+v, errors=%+v (want committed=23, documents_created=19)", replay.Summary, replay.Errors)
			}
			if replay.Summary.ARBalanceCents != 225000 || replay.Summary.APBalanceCents != 40000 {
				t.Fatalf("control totals = (ar=%d, ap=%d), want (225000, 40000)", replay.Summary.ARBalanceCents, replay.Summary.APBalanceCents)
			}

			// Verify all 7 reconstructed document types exist and 4 entries stayed plain JEs (23 - 19 = 4).
			for _, table := range []string{
				ledger.CollectionInvoices,
				ledger.CollectionCreditMemos,
				ledger.CollectionCustomerReceipts,
				ledger.CollectionBills,
				ledger.CollectionBillPayments,
				ledger.CollectionDeposits,
				ledger.CollectionCheques,
			} {
				if n := countTableRows(t, env.app, table, env.company.Id); n == 0 {
					t.Fatalf("expected reconstructed rows in %s, got 0", table)
				}
			}
			var fallbackCount int
			if err := env.app.DB().NewQuery(`
				SELECT COUNT(*) FROM journal_entries
				WHERE company = {:company} AND source_kind = 'qbd_import'
			`).Bind(dbx.Params{"company": env.company.Id}).Row(&fallbackCount); err != nil {
				t.Fatal(err)
			}
			if fallbackCount != 4 {
				t.Fatalf("fallback plain JEs = %d, want 4", fallbackCount)
			}

			// Verify exact FIFO application counts (3 receipt applications, 4 bill payment applications).
			if got := countTableRows(t, env.app, ledger.CollectionReceiptApplications, env.company.Id); got != 3 {
				t.Fatalf("receipt_applications = %d, want 3", got)
			}
			if got := countTableRows(t, env.app, ledger.CollectionBillPaymentApplications, env.company.Id); got != 4 {
				t.Fatalf("bill_payment_applications = %d, want 4", got)
			}

			// 5. ContactLinkBackfiller: first pass updates 5, second pass updates 0.
			pass1, err := svc.BackfillQuickBooksControlContacts(ctx, env.actor, env.company.Id)
			if err != nil {
				t.Fatalf("backfill pass 1: %v", err)
			}
			if pass1 != 5 {
				t.Fatalf("backfill pass 1 updated = %d, want 5", pass1)
			}
			pass2, err := svc.BackfillQuickBooksControlContacts(ctx, env.actor, env.company.Id)
			if err != nil {
				t.Fatalf("backfill pass 2: %v", err)
			}
			if pass2 != 0 {
				t.Fatalf("backfill pass 2 updated = %d, want 0", pass2)
			}

			// 6. Idempotency: repeat replay commits 0.
			repeat, err := svc.CommitQuickBooksReplay(ctx, env.actor, env.company.Id, sources, opts)
			if err != nil || !repeat.OK() || repeat.Summary.Committed != 0 || repeat.Summary.DocumentsCreated != 0 {
				t.Fatalf("repeat replay = %+v, err=%v", repeat, err)
			}

			// 7. Rollback removes all 23 replay journals and all 19 reconstructed documents + applications.
			removed, err := svc.RollbackQuickBooksFullHistory(ctx, env.actor, env.company.Id)
			if err != nil || removed != 23 {
				t.Fatalf("rollback removed=%d err=%v, want 23", removed, err)
			}
			for _, table := range []string{
				ledger.CollectionJournalEntries,
				ledger.CollectionInvoices,
				ledger.CollectionCreditMemos,
				ledger.CollectionCustomerReceipts,
				ledger.CollectionReceiptApplications,
				ledger.CollectionBills,
				ledger.CollectionBillPayments,
				ledger.CollectionBillPaymentApplications,
				ledger.CollectionDeposits,
				ledger.CollectionCheques,
			} {
				if n := countTableRows(t, env.app, table, env.company.Id); n != 0 {
					t.Fatalf("after rollback %s still has %d rows", table, n)
				}
			}

			// 8. Re-import restores all 23 journals, 19 documents, and 7 applications identically.
			reimport, err := svc.CommitQuickBooksReplay(ctx, env.actor, env.company.Id, sources, opts)
			if err != nil || !reimport.OK() || reimport.Summary.Committed != 23 || reimport.Summary.DocumentsCreated != 19 {
				t.Fatalf("reimport = %+v, err=%v", reimport, err)
			}
			if got := countTableRows(t, env.app, ledger.CollectionReceiptApplications, env.company.Id); got != 3 {
				t.Fatalf("reimport receipt_applications = %d, want 3", got)
			}
			if got := countTableRows(t, env.app, ledger.CollectionBillPaymentApplications, env.company.Id); got != 4 {
				t.Fatalf("reimport bill_payment_applications = %d, want 4", got)
			}

			integrity, err := ledger.CheckIntegrity(ctx, env.app, env.company.Id)
			if err != nil || !integrity.OK || integrity.CheckedEntries != 23 {
				t.Fatalf("integrity = %+v, err=%v", integrity, err)
			}
			auditRep, err := audit.Verify(env.app, env.company.Id)
			if err != nil || !auditRep.OK {
				t.Fatalf("audit = %+v, err=%v", auditRep, err)
			}
		})
	}
}

func TestQuickBooksFullHistorySeparateOpenItemsAndRollbackPreservation(t *testing.T) {
	for _, format := range []string{"csv", "iif"} {
		t.Run(format, func(t *testing.T) {
			env := newAccountEnv(t)
			svc := ledger.NewService(env.app, env.access)
			ctx := context.Background()

			if _, err := svc.StartOrResumeQuickBooksMigration(ctx, env.actor, env.company.Id, ledger.QuickBooksModeFullHistory, ""); err != nil {
				t.Fatalf("start full_history run: %v", err)
			}
			histStart := "2024-01-01"
			if _, err := svc.UpdateQuickBooksMigrationSetup(ctx, env.actor, env.company.Id, ledger.QuickBooksMigrationSetupInput{
				HistoryStartDate: &histStart,
			}); err != nil {
				t.Fatalf("update setup: %v", err)
			}

			// Seed baseline Opening Balance Equity (as a freshly created company has)
			// and remap AR/AP control roles to the imported 7003/7004 accounts.
			env.insertAccount(t, env.company, 9201, "3200", "Opening Balance Equity", "equity", "equity", "credit", false)

			chart, err := quickbooks.ParseChart(strings.NewReader(string(openQuickBooksFixture(t, "full-history-reconstruction", "accounts.csv"))))
			if err != nil {
				t.Fatalf("parse chart: %v", err)
			}
			if res, err := svc.CommitQuickBooksChart(ctx, env.actor, env.company.Id, chart); err != nil || !res.OK() {
				t.Fatalf("commit chart = %+v, err=%v", res, err)
			}
			arImported := accountByCode(t, env.app, env.company.Id, "7003")
			apImported := accountByCode(t, env.app, env.company.Id, "7004")
			if _, err := svc.CommitQuickBooksControlAccounts(ctx, env.actor, env.company.Id, map[string]int64{
				"accounts_receivable": int64(arImported.GetFloat("public_id")),
				"accounts_payable":    int64(apImported.GetFloat("public_id")),
			}); err != nil {
				t.Fatalf("commit control accounts: %v", err)
			}

			custFile, err := quickbooks.ParseCustomers(strings.NewReader(string(openQuickBooksFixture(t, "full-history-reconstruction", "customers.csv"))))
			if err != nil {
				t.Fatalf("parse customers: %v", err)
			}
			if res, err := svc.CommitQuickBooksContacts(ctx, env.actor, env.company.Id, custFile); err != nil || !res.OK() {
				t.Fatalf("commit customers = %+v, err=%v", res, err)
			}
			vendFile, err := quickbooks.ParseVendors(strings.NewReader(string(openQuickBooksFixture(t, "full-history-reconstruction", "vendors.csv"))))
			if err != nil {
				t.Fatalf("parse vendors: %v", err)
			}
			if res, err := svc.CommitQuickBooksContacts(ctx, env.actor, env.company.Id, vendFile); err != nil || !res.OK() {
				t.Fatalf("commit vendors = %+v, err=%v", res, err)
			}

			var sources []ledger.QuickBooksReplaySource
			if format == "csv" {
				sources = []ledger.QuickBooksReplaySource{
					journalCSVSource(openQuickBooksFixture(t, "full-history-reconstruction", "journal-2024.csv")),
					journalCSVSource(openQuickBooksFixture(t, "full-history-reconstruction", "journal-2025.csv")),
				}
			} else {
				sources = []ledger.QuickBooksReplaySource{
					iifSource(openQuickBooksFixture(t, "full-history-reconstruction", "journal-2024.iif")),
					iifSource(openQuickBooksFixture(t, "full-history-reconstruction", "journal-2025.iif")),
				}
			}
			opts := ledger.QuickBooksReplayOptions{
				AutoCreateAccounts:   false,
				LinkContactNames:     true,
				ReconstructDocuments: true,
			}

			replay, err := svc.CommitQuickBooksReplay(ctx, env.actor, env.company.Id, sources, opts)
			if err != nil || !replay.OK() || replay.Summary.Committed != 23 || replay.Summary.DocumentsCreated != 19 {
				t.Fatalf("replay = %+v, err=%v", replay, err)
			}

			// Import independent open invoices & open bills alongside full history.
			openInvFile, err := quickbooks.ParseOpenInvoices(strings.NewReader(string(openQuickBooksFixture(t, "full-history-reconstruction", "open-invoices.csv"))))
			if err != nil {
				t.Fatalf("parse open invoices: %v", err)
			}
			openInvRes, err := svc.CommitQuickBooksOpenInvoices(ctx, env.actor, env.company.Id, "2025-12-31", true, openInvFile)
			if err != nil || !openInvRes.OK() || openInvRes.Summary.Created != 2 || openInvRes.Summary.TotalARCents != 92000 {
				t.Fatalf("open invoices = %+v, err=%v", openInvRes, err)
			}

			openBillFile, err := quickbooks.ParseOpenBills(strings.NewReader(string(openQuickBooksFixture(t, "full-history-reconstruction", "open-bills.csv"))))
			if err != nil {
				t.Fatalf("parse open bills: %v", err)
			}
			openBillRes, err := svc.CommitQuickBooksOpenBills(ctx, env.actor, env.company.Id, "2025-12-31", true, openBillFile)
			if err != nil || !openBillRes.OK() || openBillRes.Summary.Created != 2 || openBillRes.Summary.TotalAPCents != 90000 {
				t.Fatalf("open bills = %+v, err=%v", openBillRes, err)
			}

			// Verify combined control totals match the golden snapshot:
			// replayed (AR=225000, AP=40000) + open (AR=92000, AP=90000) == posted (AR=317000, AP=130000).
			arAcc := accountByCode(t, env.app, env.company.Id, "7003")
			apAcc := accountByCode(t, env.app, env.company.Id, "7004")
			if got := int64(arAcc.GetFloat("balance_cents")); got != 317000 {
				t.Fatalf("combined AR balance = %d, want 317000", got)
			}
			if got := int64(apAcc.GetFloat("balance_cents")); got != 130000 {
				t.Fatalf("combined AP balance = %d, want 130000", got)
			}

			// Verify zero overlap between replayed and separate open document numbers.
			invNums := documentNumbers(t, env.app, env.company.Id, ledger.CollectionInvoices, "invoice_no")
			billNums := documentNumbers(t, env.app, env.company.Id, ledger.CollectionBills, "bill_no")
			if len(invNums) != 7 || len(billNums) != 5 {
				t.Fatalf("invoice count=%d (%v), bill count=%d (%v); want 7 invoices (5 replayed + 2 open) and 5 bills (3 replayed + 2 open)", len(invNums), invNums, len(billNums), billNums)
			}

			// Rollback removes ONLY the 23 replay journals and 19 reconstructed docs;
			// independent open invoices and open bills remain untouched!
			removed, err := svc.RollbackQuickBooksFullHistory(ctx, env.actor, env.company.Id)
			if err != nil || removed != 23 {
				t.Fatalf("rollback removed=%d err=%v, want 23", removed, err)
			}
			if got := countTableRows(t, env.app, ledger.CollectionJournalEntries, env.company.Id); got != 4 {
				t.Fatalf("journal entries after rollback = %d, want 4 (2 open invoices + 2 open bills)", got)
			}
			if got := countTableRows(t, env.app, ledger.CollectionInvoices, env.company.Id); got != 2 {
				t.Fatalf("invoices after rollback = %d, want 2 independent open invoices", got)
			}
			if got := countTableRows(t, env.app, ledger.CollectionBills, env.company.Id); got != 2 {
				t.Fatalf("bills after rollback = %d, want 2 independent open bills", got)
			}
			if got := int64(accountByCode(t, env.app, env.company.Id, "7003").GetFloat("balance_cents")); got != 92000 {
				t.Fatalf("AR balance after rollback = %d, want 92000", got)
			}
			if got := int64(accountByCode(t, env.app, env.company.Id, "7004").GetFloat("balance_cents")); got != 90000 {
				t.Fatalf("AP balance after rollback = %d, want 90000", got)
			}

			// Re-import restores full combined balances and finalization honors lockBooks=true at history_start_date.
			if reimp, err := svc.CommitQuickBooksReplay(ctx, env.actor, env.company.Id, sources, opts); err != nil || !reimp.OK() || reimp.Summary.Committed != 23 {
				t.Fatalf("reimport = %+v, err=%v", reimp, err)
			}
			fin, err := svc.FinalizeQuickBooksMigration(ctx, env.actor, env.company.Id, true)
			if err != nil || fin.Status != ledger.QuickBooksStatusCompleted {
				t.Fatalf("finalize = %+v, err=%v", fin, err)
			}
			comp, err := env.app.FindRecordById("companies", env.company.Id)
			if err != nil {
				t.Fatal(err)
			}
			if got := comp.GetString("lock_date"); got != "2024-01-01" {
				t.Fatalf("lock_date = %q, want 2024-01-01", got)
			}

			integrity, err := ledger.CheckIntegrity(ctx, env.app, env.company.Id)
			if err != nil || !integrity.OK || integrity.CheckedEntries != 27 {
				t.Fatalf("integrity = %+v, err=%v (want 27 entries)", integrity, err)
			}
			auditRep, err := audit.Verify(env.app, env.company.Id)
			if err != nil || !auditRep.OK {
				t.Fatalf("audit = %+v, err=%v", auditRep, err)
			}
		})
	}
}
