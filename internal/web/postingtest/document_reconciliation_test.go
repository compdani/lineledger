package postingtest

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/audit"
	"github.com/compdani/lineledger/internal/ledger"
	"github.com/compdani/lineledger/internal/web"
)

const settledTestBase = web.APIPrefix + "/companies/juniper-co"

func newSettlementFixture(t *testing.T) (*bankRecTestEnv, *core.Record) {
	t.Helper()
	env := newPurchasingRouteEnv(t)
	env.company.Set("currency_code", "USD")
	if err := env.app.Save(env.company); err != nil {
		t.Fatal(err)
	}
	env.insertAccount(env.company, 1000, "1000", "Operating Bank", "asset", "bank", "debit", "")
	for _, acct := range []*core.Record{
		env.insertAccount(env.company, 1200, "1200", "Receivables", "asset", "accounts_receivable", "debit", ""),
		env.insertAccount(env.company, 2000, "2000", "Payables", "liability", "accounts_payable", "credit", ""),
	} {
		acct.Set("is_system", true)
		if err := env.app.Save(acct); err != nil {
			t.Fatal(err)
		}
	}
	env.insertAccount(env.company, 4000, "4000", "Sales", "income", "income", "credit", "")
	env.insertAccount(env.company, 6000, "6000", "Expenses", "expense", "expense", "debit", "")
	contact := env.saveRecord("contacts", map[string]any{
		"public_id": 21, "company": env.company.Id, "display_name": "Common contact",
		"is_customer": true, "is_vendor": true, "is_active": true,
	})
	return env, contact
}

func settledTestPost(t *testing.T, env *bankRecTestEnv, path, body string) int64 {
	t.Helper()
	result := env.doJSON(http.MethodPost, settledTestBase+"/"+path, body, env.ownerTok, http.StatusCreated)
	var document struct{ ID int64 }
	if err := json.Unmarshal(result.Body.Bytes(), &document); err != nil || document.ID == 0 {
		t.Fatalf("create %s: %s (%v)", path, result.Body, err)
	}
	settledTestAction(env, path, document.ID, "post")
	return document.ID
}

func settledTestAction(env *bankRecTestEnv, path string, id int64, action string) []byte {
	return env.doJSON(http.MethodPost, fmt.Sprintf("%s/%s/%d/actions/%s", settledTestBase, path, id, action), "", env.ownerTok, http.StatusOK).Body.Bytes()
}

func assertSettled(t *testing.T, env *bankRecTestEnv, collection string, id, amount, paid int64, status string) {
	t.Helper()
	rec, err := env.app.FindFirstRecordByFilter(collection, "company = {:company} && public_id = {:id}",
		dbx.Params{"company": env.company.Id, "id": id})
	if err != nil {
		t.Fatal(err)
	}
	if rec.GetInt64("reconciled_cents") != amount || rec.GetInt64("amount_paid_cents") != paid || rec.GetString("status") != status {
		t.Fatalf("%s %d: reconciled=%d paid=%d status=%s, want %d/%d/%s",
			collection, id, rec.GetInt64("reconciled_cents"), rec.GetInt64("amount_paid_cents"), rec.GetString("status"), amount, paid, status)
	}
}

// Mirrors InvoiceReconcilerTest.php and BillReconcilerTest.php (write-offs,
// refusing genuine debt, and oldest-first bulk reconciliation).
func TestInvoiceAndBillReconciliationWriteOff(t *testing.T) {
	for _, domain := range []struct {
		path, dateField, kind string
		account               int64
		writeoff              []ledger.V1JournalLineInput
	}{
		{"invoices", "invoice_date", "receivable", 4000, []ledger.V1JournalLineInput{
			{AccountID: 6000, DebitCents: 12000}, {AccountID: 1200, ContactID: 21, CreditCents: 12000},
		}},
		{"bills", "bill_date", "payable", 6000, []ledger.V1JournalLineInput{
			{AccountID: 2000, ContactID: 21, DebitCents: 12000}, {AccountID: 4000, CreditCents: 12000},
		}},
	} {
		t.Run(domain.path, func(t *testing.T) {
			env, _ := newSettlementFixture(t)
			first := settledTestPost(t, env, domain.path, fmt.Sprintf(
				`{"contact_id":21,"%s":"2026-01-01","due_date":"2026-02-01","lines":[{"account_id":%d,"quantity":"1","unit_price_cents":10000}]}`,
				domain.dateField, domain.account))
			second := settledTestPost(t, env, domain.path, fmt.Sprintf(
				`{"contact_id":21,"%s":"2026-01-02","due_date":"2026-02-02","lines":[{"account_id":%d,"quantity":"1","unit_price_cents":10000}]}`,
				domain.dateField, domain.account))
			var refused ledger.ReconciliationResult
			if err := json.Unmarshal(settledTestAction(env, domain.path, first, "reconcile"), &refused); err != nil || refused.Documents != 0 || refused.Cents != 0 {
				t.Fatalf("reconcile genuine debt: %+v, %v", refused, err)
			}
			_, err := env.service.V1CreateJournalEntry(context.Background(), env.actor, env.company.Id, ledger.V1JournalSaveInput{
				Post: true, EntryDate: "2026-01-20", Memo: "Write off uncollectible balance", Lines: domain.writeoff,
			})
			if err != nil {
				t.Fatal(err)
			}
			journals := countSettlementRows(t, env, "journal_entries", "")
			body := env.doJSON(http.MethodPost, settledTestBase+"/reports/open-"+domain.path+"/reconcile", "", env.ownerTok, http.StatusOK).Body.Bytes()
			var closed ledger.ReconciliationResult
			if err := json.Unmarshal(body, &closed); err != nil || closed.Cents != 12000 || closed.Documents != 2 {
				t.Fatalf("reconciliation = %+v, err=%v", closed, err)
			}
			assertSettled(t, env, domain.path, first, 10000, 0, "paid")
			assertSettled(t, env, domain.path, second, 2000, 0, "partial")
			body = env.doJSON(http.MethodGet, settledTestBase+"/reports/aging?kind="+domain.kind+"&as_of=2026-03-01", "", env.ownerTok, http.StatusOK).Body.Bytes()
			var aging ledger.AgingReportResult
			if err := json.Unmarshal(body, &aging); err != nil || aging.Totals.Total != 8000 {
				t.Fatalf("aging = %+v, err=%v", aging, err)
			}
			if got := countSettlementRows(t, env, "journal_entries", ""); got != journals {
				t.Fatalf("reconciliation posted journals: before %d, after %d", journals, got)
			}
			if got := countSettlementRows(t, env, audit.CollectionAuditRows, domain.path[:len(domain.path)-1]+".reconciled"); got != 2 {
				t.Fatalf("reconciliation audit rows = %d, want 2", got)
			}
		})
	}
}

// Mirrors InvoiceReconcilerTest.php and BillReconcilerTest.php (netting credit
// documents, releasing the reconciliation on void, and counting both journals).
func TestInvoiceAndBillReconciliationReleasesVoidedCredit(t *testing.T) {
	env, _ := newSettlementFixture(t)
	invoice := settledTestPost(t, env, "invoices", `{"contact_id":21,"invoice_date":"2026-01-01","due_date":"2026-02-01","lines":[{"account_id":4000,"quantity":"1","unit_price_cents":5000}]}`)
	credit := settledTestPost(t, env, "credit-memos", `{"contact_id":21,"credit_memo_date":"2026-01-10","lines":[{"account_id":4000,"quantity":"1","unit_price_cents":5000}]}`)
	bill := settledTestPost(t, env, "bills", `{"contact_id":21,"bill_date":"2026-01-01","lines":[{"account_id":6000,"quantity":"1","unit_price_cents":5000}]}`)
	vendorCredit := settledTestPost(t, env, "vendor-credits", `{"contact_id":21,"vendor_credit_date":"2026-01-10","lines":[{"account_id":6000,"quantity":"1","unit_price_cents":5000}]}`)
	for _, d := range []struct {
		target, source, action string
		targetID, sourceID     int64
	}{
		{"invoices", "credit-memos", "invoice.reconciled", invoice, credit},
		{"bills", "vendor-credits", "bill.reconciled", bill, vendorCredit},
	} {
		settledTestAction(env, d.target, d.targetID, "reconcile")
		assertSettled(t, env, d.target, d.targetID, 5000, 0, "paid")
		settledTestAction(env, d.source, d.sourceID, "void")
		assertSettled(t, env, d.target, d.targetID, 0, 0, "posted")
		settledTestAction(env, d.target, d.targetID, "reconcile")
		assertSettled(t, env, d.target, d.targetID, 0, 0, "posted")
		if got := countSettlementRows(t, env, audit.CollectionAuditRows, d.action); got != 2 {
			t.Fatalf("reconciliation audit rows = %d, want 2", got)
		}
	}
}

// Mirrors InvoiceReconcilerTest.php (applying an unapplied customer payment)
// and ChequePostingTest.php's contact-tagged control accounts.
func TestReconciliationReleasesVoidedReceiptAndControlCheque(t *testing.T) {
	env, _ := newSettlementFixture(t)
	invoice := settledTestPost(t, env, "invoices", `{"contact_id":21,"invoice_date":"2026-01-01","due_date":"2026-02-01","lines":[{"account_id":4000,"quantity":"1","unit_price_cents":4000}]}`)
	receipt := settledTestPost(t, env, "customer-receipts", `{"contact_id":21,"receipt_date":"2026-01-10","deposit_to_account_id":1000,"amount_cents":4000}`)
	settledTestAction(env, "invoices", invoice, "reconcile")
	assertSettled(t, env, "invoices", invoice, 4000, 0, "paid")
	settledTestAction(env, "customer-receipts", receipt, "void")
	assertSettled(t, env, "invoices", invoice, 0, 0, "posted")

	bill := settledTestPost(t, env, "bills", `{"contact_id":21,"bill_date":"2026-01-01","lines":[{"account_id":6000,"quantity":"1","unit_price_cents":2500}]}`)
	ctx := context.Background()
	cheque, err := env.service.V1CreateCheque(ctx, env.actor, env.company.Id, ledger.V1ChequeSaveInput{
		BankAccountID: 1000, PayeeContactID: 21, ChequeNo: "CHK-21", ChequeDate: "2026-01-10", Post: true,
		Lines: []ledger.V1ChequeLineInput{{AccountID: 2000, ContactID: 21, AmountCents: 2500}},
	})
	if err != nil {
		t.Fatal(err)
	}
	settledTestAction(env, "bills", bill, "reconcile")
	assertSettled(t, env, "bills", bill, 2500, 0, "paid")
	if _, err := env.service.V1DeleteCheque(ctx, env.actor, env.company.Id, cheque); err != nil {
		t.Fatal(err)
	}
	assertSettled(t, env, "bills", bill, 0, 0, "posted")
}

func countSettlementRows(t *testing.T, env *bankRecTestEnv, table, action string) int {
	t.Helper()
	query := "SELECT COUNT(*) FROM " + table + " WHERE company = {:company}"
	params := dbx.Params{"company": env.company.Id}
	if action != "" {
		query += " AND action = {:action}"
		params["action"] = action
	}
	var count int
	if err := env.app.DB().NewQuery(query).Bind(params).Row(&count); err != nil {
		t.Fatal(err)
	}
	return count
}

// Exercises the hard GL safety rule in InvoiceReconcilerTest.php using the
// read-only integrity check on an invoice with an unsupported stored amount.
func TestIntegrityReportsUnsupportedDocumentReconciliation(t *testing.T) {
	env, _ := newSettlementFixture(t)
	invoice := settledTestPost(t, env, "invoices", `{"contact_id":21,"invoice_date":"2026-01-01","due_date":"2026-02-01","lines":[{"account_id":4000,"quantity":"1","unit_price_cents":4000}]}`)
	record, err := env.app.FindFirstRecordByFilter("invoices", "company = {:company} && public_id = {:id}",
		dbx.Params{"company": env.company.Id, "id": invoice})
	if err != nil {
		t.Fatal(err)
	}
	record.Set("reconciled_cents", 500)
	record.Set("status", "partial")
	if err := env.app.Save(record); err != nil {
		t.Fatal(err)
	}
	result, err := ledger.CheckIntegrity(context.Background(), env.app, env.company.Id)
	if err != nil {
		t.Fatal(err)
	}
	for _, issue := range result.Issues {
		if issue.Code == ledger.IssueDocumentReconciliationUnsupported && len(issue.Records) == 1 && issue.Records[0].ID == record.Id {
			assertSettled(t, env, "invoices", invoice, 500, 0, "partial")
			return
		}
	}
	t.Fatalf("missing unsupported reconciliation issue: %+v", result.Issues)
}

// Extends the bulk cleanup cases in InvoiceReconcilerTest.php and
// BillReconcilerTest.php through the full-history import's finalization step.
func TestQuickBooksCleanupReconcilesImportedBalances(t *testing.T) {
	env, _ := newSettlementFixture(t)
	invoice := settledTestPost(t, env, "invoices", `{"contact_id":21,"invoice_date":"2026-01-01","due_date":"2026-02-01","lines":[{"account_id":4000,"quantity":"1","unit_price_cents":3000}]}`)
	bill := settledTestPost(t, env, "bills", `{"contact_id":21,"bill_date":"2026-01-01","lines":[{"account_id":6000,"quantity":"1","unit_price_cents":6000}]}`)
	ctx := context.Background()
	_, err := env.service.V1CreateJournalEntry(ctx, env.actor, env.company.Id, ledger.V1JournalSaveInput{
		Post: true, EntryDate: "2026-01-20", Memo: "Settled in legacy book",
		Lines: []ledger.V1JournalLineInput{
			{AccountID: 6000, DebitCents: 3000}, {AccountID: 1200, ContactID: 21, CreditCents: 3000},
			{AccountID: 2000, ContactID: 21, DebitCents: 5000}, {AccountID: 4000, CreditCents: 5000},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	journals := countSettlementRows(t, env, "journal_entries", "")
	for i := 0; i < 2; i++ {
		if _, err := env.service.BackfillQuickBooksControlContacts(ctx, env.actor, env.company.Id); err != nil {
			t.Fatal(err)
		}
	}
	assertSettled(t, env, "invoices", invoice, 3000, 0, "paid")
	assertSettled(t, env, "bills", bill, 5000, 0, "partial")
	if got := countSettlementRows(t, env, "journal_entries", ""); got != journals {
		t.Fatalf("cleanup posted journals: before %d, after %d", journals, got)
	}
	for _, action := range []string{"invoice.reconciled", "bill.reconciled"} {
		if got := countSettlementRows(t, env, audit.CollectionAuditRows, action); got != 1 {
			t.Fatalf("%s audit rows = %d, want 1", action, got)
		}
	}
}
