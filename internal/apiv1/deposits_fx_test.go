package apiv1

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/ledger"
)

func TestDepositForeignCurrencyPosting(t *testing.T) {
	a := newAPITest(t)
	key := a.issue(a.path, a.token, `["banking:write"]`)
	other := a.createCompany("fx-other")
	usd := a.bankRecAccount(a.company.Id, 201, "1000", "US Bank", "asset", "bank", "debit", "USD")
	income := a.bankRecAccount(a.company.Id, 204, "4000", "Income", "income", "income", "credit", "")
	fees := a.bankRecAccount(a.company.Id, 205, "6100", "Bank Fees", "expense", "expense", "debit", "")
	home := a.bankRecAccount(a.company.Id, 202, "1010", "CAD Bank", "asset", "bank", "debit", "CAD")
	undep := a.bankRecAccount(a.company.Id, 206, "1200", "Undeposited Funds", "asset", "undeposited_funds", "debit", "")
	undep.Set("is_system", true)
	if err := a.app.Save(undep); err != nil {
		t.Fatal(err)
	}
	customer := a.save(ledger.CollectionContacts, map[string]any{
		"public_id": 401, "company": a.company.Id, "display_name": "North Customer",
		"is_customer": true, "is_active": true,
	})

	if _, err := ledger.UpsertExchangeRate(a.app, ledger.ExchangeRateWriteInput{
		CompanyID: other.Id, BaseCode: "USD", QuoteCode: "CAD", Rate: "9.99",
		RateDate: "2026-05-01", Source: ledger.ExchangeRateSourceManual,
	}); err != nil {
		t.Fatal(err)
	}
	isolated := a.request(http.MethodPost, depositsURL, key.Plaintext, "", depositBody(201, 204, 1000, true), http.StatusUnprocessableEntity)
	if !strings.Contains(isolated.Body.String(), "No USD exchange rate is on file for this date.") {
		t.Fatalf("other tenant rate was visible: %s", isolated.Body.String())
	}
	assertNoDepositLeak(t, a)

	if _, err := ledger.UpsertExchangeRate(a.app, ledger.ExchangeRateWriteInput{
		BaseCode: "USD", QuoteCode: "CAD", Rate: "1.30",
		RateDate: "2026-04-01", Source: ledger.ExchangeRateSourceAPI,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := ledger.UpsertExchangeRate(a.app, ledger.ExchangeRateWriteInput{
		CompanyID: a.company.Id, BaseCode: "USD", QuoteCode: "CAD", Rate: "1.40",
		RateDate: "2026-05-20", Source: ledger.ExchangeRateSourceManual,
	}); err != nil {
		t.Fatal(err)
	}

	draft := readData[depositResource](t, a.request(http.MethodPost, depositsURL, key.Plaintext, "",
		`{"post":false,"bank_account_id":201,"deposit_date":"2026-01-01","lines":[{"account_id":204,"amount_cents":1000}]}`,
		http.StatusCreated))
	if draft.Status != "draft" || draft.JournalEntryID != nil {
		t.Fatalf("draft should not need a rate yet: %+v", draft)
	}
	a.request(http.MethodPost, depositsURL+"/"+itoa(draft.ID)+"/post", key.Plaintext, "", "", http.StatusUnprocessableEntity)
	stillDraft, err := a.app.FindFirstRecordByFilter(ledger.CollectionDeposits, "public_id = {:id}", dbx.Params{"id": draft.ID})
	if err != nil || stillDraft.GetString("status") != "draft" || stillDraft.GetString("journal_entry") != "" {
		t.Fatal("missing-rate post of a draft did not roll back")
	}

	body := `{"bank_account_id":201,"deposit_date":"2026-05-20","memo":"Owner","lines":[{"account_id":204,"contact_id":401,"description":"Owner contribution","amount_cents":100000}]}`
	posted := readData[depositResource](t, a.request(http.MethodPost, depositsURL, key.Plaintext, "", body, http.StatusCreated))
	if posted.AmountCents != 100000 || posted.JournalEntryID == nil {
		t.Fatalf("posted = %+v", posted)
	}
	lines := journalLinesByPublicID(t, a, *posted.JournalEntryID)
	assertFXLine(t, lines[0], usd.Id, 140000, 0, "USD", "1.4", 100000, 0)
	assertFXLine(t, lines[1], income.Id, 0, 140000, "USD", "1.4", 0, 100000)
	if lines[1].GetString("contact") != customer.Id || lines[1].GetString("memo") != "Owner contribution" {
		t.Fatalf("offset line lost contact or memo: contact %q memo %q", lines[1].GetString("contact"), lines[1].GetString("memo"))
	}
	if bal := accountBalance(t, a, 201); bal != 140000 {
		t.Fatalf("USD bank balance = %d, want 140000", bal)
	}
	audits, err := a.app.FindRecordsByFilter("ll_audit_rows", "action = 'deposit.posted'", "-created", 10, 0, nil)
	if err != nil || len(audits) == 0 {
		t.Fatalf("posted audit missing: %v", err)
	}
	assertDepositIntegrity(t, a)

	reposted := readData[depositResource](t, a.request(http.MethodPatch, depositsURL+"/"+itoa(posted.ID), key.Plaintext, "",
		`{"bank_account_id":201,"deposit_date":"2026-04-15","lines":[{"account_id":204,"description":"Earlier","amount_cents":50000}]}`,
		http.StatusOK))
	if reposted.JournalEntryID == nil || *reposted.JournalEntryID != *posted.JournalEntryID || reposted.AmountCents != 50000 {
		t.Fatalf("repost = %+v", reposted)
	}
	edited := journalLinesByPublicID(t, a, *reposted.JournalEntryID)
	assertFXLine(t, edited[0], usd.Id, 65000, 0, "USD", "1.3", 50000, 0)
	assertFXLine(t, edited[1], income.Id, 0, 65000, "USD", "1.3", 0, 50000)
	if edited[1].GetString("memo") != "Earlier" {
		t.Fatalf("reposted memo = %q", edited[1].GetString("memo"))
	}
	if bal := accountBalance(t, a, 201); bal != 65000 {
		t.Fatalf("USD bank balance after repost = %d, want 65000", bal)
	}

	voided := readData[depositResource](t, a.request(http.MethodDelete, depositsURL+"/"+itoa(posted.ID), key.Plaintext, "", "", http.StatusOK))
	if voided.Status != "void" {
		t.Fatalf("void status = %s", voided.Status)
	}
	original := journalLinesByPublicID(t, a, *posted.JournalEntryID)
	assertFXLine(t, original[0], usd.Id, 65000, 0, "USD", "1.3", 50000, 0)
	reversal := reversalLines(t, a, *posted.JournalEntryID)
	assertFXLine(t, reversal[0], usd.Id, 0, 65000, "USD", "1.3", 0, 50000)
	assertFXLine(t, reversal[1], income.Id, 65000, 0, "USD", "1.3", 50000, 0)
	if bal := accountBalance(t, a, 201); bal != 0 {
		t.Fatalf("USD bank balance after void = %d", bal)
	}
	if bal := accountBalance(t, a, 204); bal != 0 {
		t.Fatalf("income balance after void = %d", bal)
	}
	assertDepositIntegrity(t, a)

	negative := readData[depositResource](t, a.request(http.MethodPost, depositsURL, key.Plaintext, "",
		`{"bank_account_id":201,"deposit_date":"2026-05-20","lines":[{"account_id":204,"amount_cents":10000},{"account_id":205,"description":"Refund","amount_cents":-15000}]}`,
		http.StatusCreated))
	negLines := journalLinesByPublicID(t, a, *negative.JournalEntryID)
	assertFXLine(t, negLines[0], usd.Id, 0, 7000, "USD", "1.4", 0, 5000)
	assertFXLine(t, negLines[1], income.Id, 0, 14000, "USD", "1.4", 0, 10000)
	assertFXLine(t, negLines[2], fees.Id, 21000, 0, "USD", "1.4", 15000, 0)
	if negative.AmountCents != -5000 || accountBalance(t, a, 201) != -7000 {
		t.Fatalf("signed deposit amount %d bank %d", negative.AmountCents, accountBalance(t, a, 201))
	}

	if _, err := ledger.UpsertExchangeRate(a.app, ledger.ExchangeRateWriteInput{
		CompanyID: a.company.Id, BaseCode: "USD", QuoteCode: "CAD", Rate: "1.005",
		RateDate: "2026-08-01", Source: ledger.ExchangeRateSourceManual,
	}); err != nil {
		t.Fatal(err)
	}
	rounded := readData[depositResource](t, a.request(http.MethodPost, depositsURL, key.Plaintext, "",
		`{"bank_account_id":201,"deposit_date":"2026-08-01","lines":[{"account_id":204,"amount_cents":100},{"account_id":204,"amount_cents":100}]}`,
		http.StatusCreated))
	roundLines := journalLinesByPublicID(t, a, *rounded.JournalEntryID)
	assertFXLine(t, roundLines[0], usd.Id, 201, 0, "USD", "1.005", 200, 0)
	assertFXLine(t, roundLines[1], income.Id, 0, 100, "USD", "1.005", 0, 100)
	assertFXLine(t, roundLines[2], income.Id, 0, 101, "USD", "1.005", 0, 100)

	a.save(ledger.CollectionCustomerReceipts, map[string]any{
		"public_id": 501, "company": a.company.Id, "contact": customer.Id, "receipt_no": "R-FX",
		"receipt_date": "2026-05-01", "deposit_to_account": undep.Id, "amount_cents": int64(4400), "status": "posted",
	})
	beforeReceipt, err := a.app.FindAllRecords(ledger.CollectionJournalEntries)
	if err != nil {
		t.Fatal(err)
	}
	rejected := a.request(http.MethodPost, depositsURL, key.Plaintext, "",
		`{"bank_account_id":201,"deposit_date":"2026-05-20","lines":[{"customer_receipt_id":501}]}`,
		http.StatusUnprocessableEntity)
	if !strings.Contains(rejected.Body.String(), "A foreign-currency deposit cannot batch Undeposited Funds receipts") {
		t.Fatalf("receipt rejection: %s", rejected.Body.String())
	}
	afterReceipt, err := a.app.FindAllRecords(ledger.CollectionJournalEntries)
	if err != nil || len(afterReceipt) != len(beforeReceipt) {
		t.Fatalf("receipt rejection posted a journal: before %d after %d", len(beforeReceipt), len(afterReceipt))
	}

	homeDep := readData[depositResource](t, a.request(http.MethodPost, depositsURL, key.Plaintext, "", depositBody(202, 204, 25000, true), http.StatusCreated))
	homeLines := journalLinesByPublicID(t, a, *homeDep.JournalEntryID)
	if homeDep.AmountCents != 25000 || homeLines[0].GetString("currency_code") != "" || homeLines[0].GetString("fx_rate") != "" ||
		int64(homeLines[0].GetFloat("debit_cents")) != 25000 || int64(homeLines[0].GetFloat("foreign_debit_cents")) != 0 ||
		homeLines[0].GetString("account") != home.Id {
		t.Fatalf("home-currency deposit picked up a foreign memo: %+v debit %v", homeDep, homeLines[0].GetFloat("debit_cents"))
	}

	a.company.Set("lock_date", "2026-12-31")
	if err := a.app.Save(a.company); err != nil {
		t.Fatal(err)
	}
	depositsBefore, err := a.app.FindRecordsByFilter(ledger.CollectionDeposits, "company = {:company}", "", 100, 0, dbx.Params{"company": a.company.Id})
	if err != nil {
		t.Fatal(err)
	}
	a.request(http.MethodPost, depositsURL, key.Plaintext, "", depositBody(201, 204, 800, true), http.StatusUnprocessableEntity)
	depositsAfter, err := a.app.FindRecordsByFilter(ledger.CollectionDeposits, "company = {:company}", "", 100, 0, dbx.Params{"company": a.company.Id})
	if err != nil || len(depositsAfter) != len(depositsBefore) {
		t.Fatalf("locked foreign post left a deposit: before %d after %d err %v", len(depositsBefore), len(depositsAfter), err)
	}
	a.company.Set("lock_date", "")
	if err := a.app.Save(a.company); err != nil {
		t.Fatal(err)
	}

	locked := readData[depositResource](t, a.request(http.MethodPost, depositsURL, key.Plaintext, "",
		`{"bank_account_id":201,"deposit_date":"2026-05-21","lines":[{"account_id":204,"amount_cents":1000}]}`,
		http.StatusCreated))
	lockedLines := journalLinesByPublicID(t, a, *locked.JournalEntryID)
	rec := a.save(ledger.CollectionBankReconciliations, map[string]any{
		"public_id": 901, "company": a.company.Id, "account": usd.Id,
		"statement_date": "2026-05-31", "beginning_balance_cents": int64(0), "ending_balance_cents": int64(1400),
		"status": "completed", "marked_line_ids": "[]", "completed_at": time.Now().UTC(),
	})
	lockedLines[0].Set("bank_reconciliation", rec.Id)
	if err := a.app.Save(lockedLines[0]); err != nil {
		t.Fatal(err)
	}
	path := depositsURL + "/" + itoa(locked.ID)
	edit := a.request(http.MethodPatch, path, key.Plaintext, "",
		`{"bank_account_id":201,"deposit_date":"2026-05-21","lines":[{"account_id":204,"amount_cents":2000}]}`,
		http.StatusUnprocessableEntity)
	del := a.request(http.MethodDelete, path, key.Plaintext, "", "", http.StatusUnprocessableEntity)
	for _, res := range []*struct{ body string }{{edit.Body.String()}, {del.Body.String()}} {
		if !strings.Contains(res.body, "reconciled bank line") {
			t.Fatalf("reconciliation lock: %s", res.body)
		}
	}
	unchanged := journalLinesByPublicID(t, a, *locked.JournalEntryID)
	assertFXLine(t, unchanged[0], usd.Id, 1400, 0, "USD", "1.4", 1000, 0)
	assertDepositIntegrity(t, a)
}

func journalLinesByPublicID(t *testing.T, a *apiTest, publicID int64) []*core.Record {
	t.Helper()
	entry, err := a.app.FindFirstRecordByFilter(ledger.CollectionJournalEntries, "public_id = {:id}", dbx.Params{"id": publicID})
	if err != nil {
		t.Fatal(err)
	}
	lines, err := a.app.FindRecordsByFilter(ledger.CollectionJournalLines, "journal_entry = {:entry}", "+line_order,+public_id", 20, 0, dbx.Params{"entry": entry.Id})
	if err != nil {
		t.Fatal(err)
	}
	if len(lines) == 0 {
		t.Fatalf("journal %d has no lines", publicID)
	}
	return lines
}

func reversalLines(t *testing.T, a *apiTest, originalPublicID int64) []*core.Record {
	t.Helper()
	original, err := a.app.FindFirstRecordByFilter(ledger.CollectionJournalEntries, "public_id = {:id}", dbx.Params{"id": originalPublicID})
	if err != nil {
		t.Fatal(err)
	}
	reversalID := original.GetString("reversed_by_entry")
	if reversalID == "" {
		t.Fatal("void did not link a reversal entry")
	}
	reversal, err := a.app.FindRecordById(ledger.CollectionJournalEntries, reversalID)
	if err != nil {
		t.Fatal(err)
	}
	return journalLinesByPublicID(t, a, int64(reversal.GetFloat("public_id")))
}

func assertFXLine(t *testing.T, line *core.Record, accountID string, debit, credit int64, currency, rate string, foreignDebit, foreignCredit int64) {
	t.Helper()
	if line.GetString("account") != accountID ||
		int64(line.GetFloat("debit_cents")) != debit || int64(line.GetFloat("credit_cents")) != credit ||
		line.GetString("currency_code") != currency || line.GetString("fx_rate") != rate ||
		int64(line.GetFloat("foreign_debit_cents")) != foreignDebit || int64(line.GetFloat("foreign_credit_cents")) != foreignCredit {
		t.Fatalf("journal line account=%s debit=%v credit=%v currency=%q rate=%q foreign=%v/%v, want account=%s %d/%d %s %s %d/%d",
			line.GetString("account"), line.GetFloat("debit_cents"), line.GetFloat("credit_cents"),
			line.GetString("currency_code"), line.GetString("fx_rate"),
			line.GetFloat("foreign_debit_cents"), line.GetFloat("foreign_credit_cents"),
			accountID, debit, credit, currency, rate, foreignDebit, foreignCredit)
	}
}

func accountBalance(t *testing.T, a *apiTest, publicID int64) int64 {
	t.Helper()
	rec, err := a.app.FindFirstRecordByFilter(ledger.CollectionAccounts, "company = {:company} && public_id = {:id}", dbx.Params{
		"company": a.company.Id, "id": publicID,
	})
	if err != nil {
		t.Fatal(err)
	}
	return int64(rec.GetFloat("balance_cents"))
}

func assertDepositIntegrity(t *testing.T, a *apiTest) {
	t.Helper()
	report, err := ledger.CheckIntegrity(context.Background(), a.app, a.company.Id)
	if err != nil {
		t.Fatal(err)
	}
	if !report.OK || len(report.Issues) != 0 {
		t.Fatalf("integrity ok=%v issues=%+v", report.OK, report.Issues)
	}
}

func assertNoDepositLeak(t *testing.T, a *apiTest) {
	t.Helper()
	deposits, err := a.app.FindRecordsByFilter(ledger.CollectionDeposits, "company = {:company}", "", 20, 0, dbx.Params{"company": a.company.Id})
	if err != nil {
		t.Fatal(err)
	}
	if len(deposits) != 0 {
		t.Fatalf("failed post left %d deposits", len(deposits))
	}
	entries, err := a.app.FindRecordsByFilter(ledger.CollectionJournalEntries, "company = {:company}", "", 20, 0, dbx.Params{"company": a.company.Id})
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("failed post left %d journals", len(entries))
	}
}
