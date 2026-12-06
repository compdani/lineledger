package apiv1

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/compdani/lineledger/internal/ledger"
)

func TestChequeForeignCurrencyPosting(t *testing.T) {
	a := newAPITest(t)
	key := a.issue(a.path, a.token, `["banking:write"]`)
	other := a.createCompany("fx-cheque-other")
	usd := a.bankRecAccount(a.company.Id, 201, "1000", "US Bank", "asset", "bank", "debit", "USD")
	home := a.bankRecAccount(a.company.Id, 202, "1010", "CAD Bank", "asset", "bank", "debit", "CAD")
	utilities := a.bankRecAccount(a.company.Id, 210, "6100", "Utilities", "expense", "expense", "debit", "")
	supplies := a.bankRecAccount(a.company.Id, 214, "6200", "Supplies", "expense", "expense", "debit", "")
	ar := a.bankRecAccount(a.company.Id, 211, "1200", "Accounts Receivable", "asset", "accounts_receivable", "debit", "")
	ar.Set("is_system", true)
	if err := a.app.Save(ar); err != nil {
		t.Fatal(err)
	}
	payable := a.bankRecAccount(a.company.Id, 212, "2200", "GST Payable", "liability", "tax_payable", "credit", "")
	agency := a.save(ledger.CollectionTaxAgencies, map[string]any{
		"public_id": 701, "company": a.company.Id, "name": "State Revenue", "is_active": true,
		"liability_account": payable.Id,
	})
	a.save(ledger.CollectionTaxCodes, map[string]any{
		"public_id": 801, "company": a.company.Id, "tax_agency": agency.Id, "code": "GST",
		"name": "GST", "rate": "13", "is_recoverable": true, "is_active": true, "applies_to": "both",
	})
	a.save(ledger.CollectionTaxCodes, map[string]any{
		"public_id": 802, "company": a.company.Id, "tax_agency": agency.Id, "code": "PST-NR",
		"name": "Non-recoverable PST", "rate": "5", "is_recoverable": false, "is_active": true, "applies_to": "both",
	})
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
	isolated := a.request(http.MethodPost, chequesURL, key.Plaintext, "", chequeFXBody("2026-05-20", "9001", 1000, true), http.StatusUnprocessableEntity)
	if !strings.Contains(isolated.Body.String(), "No USD exchange rate is on file for this date.") {
		t.Fatalf("other tenant rate was visible: %s", isolated.Body.String())
	}
	assertNoChequeLeak(t, a)

	draft := readData[chequeResource](t, a.request(http.MethodPost, chequesURL, key.Plaintext, "",
		`{"post":false,"bank_account_id":201,"cheque_no":"9002","cheque_date":"2026-01-01","payee_name":"Early","lines":[{"account_id":210,"amount_cents":1000}]}`,
		http.StatusCreated))
	if draft.Status != "draft" || draft.JournalEntryID != nil {
		t.Fatalf("draft should not need a rate yet: %+v", draft)
	}
	a.request(http.MethodPost, chequesURL+"/"+itoa(draft.ID)+"/post", key.Plaintext, "", "", http.StatusUnprocessableEntity)
	stillDraft, err := a.app.FindFirstRecordByFilter(ledger.CollectionCheques, "public_id = {:id}", dbx.Params{"id": draft.ID})
	if err != nil || stillDraft.GetString("status") != "draft" || stillDraft.GetString("journal_entry") != "" {
		t.Fatal("missing-rate post of a draft did not roll back")
	}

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

	const postedBody = `{"bank_account_id":201,"cheque_no":"4401","cheque_date":"2026-05-20","payee_name":"US Supplier","lines":[` +
		`{"account_id":210,"description":"Utilities","amount_cents":10000,"tax_code_id":801},` +
		`{"account_id":214,"description":"Supplies","amount_cents":2500,"secondary_tax_code_id":802},` +
		`{"account_id":211,"description":"Customer refund","amount_cents":5000,"contact_id":401}]}`
	posted := readData[chequeResource](t, a.request(http.MethodPost, chequesURL, key.Plaintext, "", postedBody, http.StatusCreated))
	if posted.AmountCents != 18925 || posted.Status != "posted" || posted.JournalEntryID == nil {
		t.Fatalf("posted = %+v", posted)
	}
	lines := journalLinesByPublicID(t, a, *posted.JournalEntryID)
	if len(lines) != 5 {
		t.Fatalf("journal lines = %d, want 5", len(lines))
	}
	assertFXLine(t, lines[0], utilities.Id, 14000, 0, "USD", "1.4", 10000, 0)
	assertFXLine(t, lines[1], supplies.Id, 3675, 0, "USD", "1.4", 2625, 0)
	assertFXLine(t, lines[2], ar.Id, 7000, 0, "USD", "1.4", 5000, 0)
	assertFXLine(t, lines[3], payable.Id, 1820, 0, "USD", "1.4", 1300, 0)
	assertFXLine(t, lines[4], usd.Id, 0, 26495, "USD", "1.4", 0, 18925)
	if lines[0].GetString("memo") != "Utilities" || lines[1].GetString("memo") != "Supplies" ||
		lines[2].GetString("memo") != "Customer refund" || lines[2].GetString("contact") != customer.Id ||
		lines[3].GetString("memo") != "Input tax credit" || lines[3].GetString("contact") != "" ||
		lines[4].GetString("memo") != "Cheque 4401" {
		t.Fatalf("leg memo/contact mismatch: %#v", []string{
			lines[0].GetString("memo"), lines[1].GetString("memo"), lines[2].GetString("memo"),
			lines[2].GetString("contact"), lines[3].GetString("memo"), lines[3].GetString("contact"), lines[4].GetString("memo"),
		})
	}
	if bal := accountBalance(t, a, 201); bal != -26495 {
		t.Fatalf("USD bank balance = %d, want -26495", bal)
	}
	if bal := accountBalance(t, a, 212); bal != -1820 {
		t.Fatalf("tax payable balance = %d, want -1820", bal)
	}
	audits, err := a.app.FindRecordsByFilter("ll_audit_rows", "action = 'cheque.posted'", "-created", 10, 0, nil)
	if err != nil || len(audits) == 0 {
		t.Fatalf("posted audit missing: %v", err)
	}
	assertChequeIntegrity(t, a)

	reposted := readData[chequeResource](t, a.request(http.MethodPatch, chequesURL+"/"+itoa(posted.ID), key.Plaintext, "",
		`{"bank_account_id":201,"cheque_no":"4401","cheque_date":"2026-04-15","payee_name":"US Supplier","lines":[{"account_id":210,"description":"Earlier","amount_cents":10000}]}`,
		http.StatusOK))
	if reposted.JournalEntryID == nil || *reposted.JournalEntryID != *posted.JournalEntryID || reposted.AmountCents != 10000 {
		t.Fatalf("repost = %+v", reposted)
	}
	edited := journalLinesByPublicID(t, a, *reposted.JournalEntryID)
	assertFXLine(t, edited[0], utilities.Id, 13000, 0, "USD", "1.3", 10000, 0)
	assertFXLine(t, edited[1], usd.Id, 0, 13000, "USD", "1.3", 0, 10000)
	if edited[0].GetString("memo") != "Earlier" || edited[1].GetString("memo") != "Cheque 4401" {
		t.Fatalf("reposted memo = %q / %q", edited[0].GetString("memo"), edited[1].GetString("memo"))
	}
	if bal := accountBalance(t, a, 201); bal != -13000 {
		t.Fatalf("USD bank balance after repost = %d, want -13000", bal)
	}
	if bal := accountBalance(t, a, 214); bal != 0 || accountBalance(t, a, 211) != 0 || accountBalance(t, a, 212) != 0 {
		t.Fatalf("removed legs still have balances supplies=%d ar=%d tax=%d", accountBalance(t, a, 214), accountBalance(t, a, 211), accountBalance(t, a, 212))
	}

	beforeMissing := journalLinesByPublicID(t, a, *reposted.JournalEntryID)
	missingEdit := a.request(http.MethodPatch, chequesURL+"/"+itoa(posted.ID), key.Plaintext, "",
		`{"bank_account_id":201,"cheque_no":"4401","cheque_date":"2026-01-01","payee_name":"US Supplier","lines":[{"account_id":210,"amount_cents":1000}]}`,
		http.StatusUnprocessableEntity)
	if !strings.Contains(missingEdit.Body.String(), "No USD exchange rate is on file for this date.") {
		t.Fatalf("missing-rate edit: %s", missingEdit.Body.String())
	}
	unchanged := readData[chequeResource](t, a.request(http.MethodGet, chequesURL+"/"+itoa(posted.ID), key.Plaintext, "", "", http.StatusOK))
	if unchanged.ChequeDate != "2026-04-15" || unchanged.AmountCents != 10000 {
		t.Fatalf("missing-rate edit changed the cheque: %+v", unchanged)
	}
	kept := journalLinesByPublicID(t, a, *reposted.JournalEntryID)
	assertFXLine(t, kept[0], beforeMissing[0].GetString("account"), 13000, 0, "USD", "1.3", 10000, 0)

	voided := readData[chequeResource](t, a.request(http.MethodDelete, chequesURL+"/"+itoa(posted.ID), key.Plaintext, "", "", http.StatusOK))
	if voided.Status != "void" {
		t.Fatalf("void status = %s", voided.Status)
	}
	original := journalLinesByPublicID(t, a, *posted.JournalEntryID)
	assertFXLine(t, original[0], utilities.Id, 13000, 0, "USD", "1.3", 10000, 0)
	assertFXLine(t, original[1], usd.Id, 0, 13000, "USD", "1.3", 0, 10000)
	reversal := reversalLines(t, a, *posted.JournalEntryID)
	assertFXLine(t, reversal[0], utilities.Id, 0, 13000, "USD", "1.3", 0, 10000)
	assertFXLine(t, reversal[1], usd.Id, 13000, 0, "USD", "1.3", 10000, 0)
	if bal := accountBalance(t, a, 201); bal != 0 {
		t.Fatalf("USD bank balance after void = %d", bal)
	}
	if bal := accountBalance(t, a, 210); bal != 0 {
		t.Fatalf("utilities balance after void = %d", bal)
	}
	assertChequeIntegrity(t, a)

	if _, err := ledger.UpsertExchangeRate(a.app, ledger.ExchangeRateWriteInput{
		CompanyID: a.company.Id, BaseCode: "USD", QuoteCode: "CAD", Rate: "1.005",
		RateDate: "2026-08-01", Source: ledger.ExchangeRateSourceManual,
	}); err != nil {
		t.Fatal(err)
	}
	rounded := readData[chequeResource](t, a.request(http.MethodPost, chequesURL, key.Plaintext, "",
		`{"bank_account_id":201,"cheque_no":"4402","cheque_date":"2026-08-01","payee_name":"Rounded","lines":[{"account_id":210,"description":"First","amount_cents":100},{"account_id":210,"description":"Second","amount_cents":100}]}`,
		http.StatusCreated))
	roundLines := journalLinesByPublicID(t, a, *rounded.JournalEntryID)
	assertFXLine(t, roundLines[0], utilities.Id, 100, 0, "USD", "1.005", 100, 0)
	assertFXLine(t, roundLines[1], utilities.Id, 101, 0, "USD", "1.005", 100, 0)
	assertFXLine(t, roundLines[2], usd.Id, 0, 201, "USD", "1.005", 0, 200)
	if roundLines[0].GetString("memo") != "First" || roundLines[1].GetString("memo") != "Second" {
		t.Fatalf("rounding kept separate legs but memos = %q %q", roundLines[0].GetString("memo"), roundLines[1].GetString("memo"))
	}

	homeChq := readData[chequeResource](t, a.request(http.MethodPost, chequesURL, key.Plaintext, "",
		`{"bank_account_id":202,"cheque_no":"4403","cheque_date":"2026-05-20","payee_name":"Local","lines":[{"account_id":210,"description":"Utilities","amount_cents":25000}]}`,
		http.StatusCreated))
	homeLines := journalLinesByPublicID(t, a, *homeChq.JournalEntryID)
	if homeChq.AmountCents != 25000 || homeLines[0].GetString("currency_code") != "" || homeLines[0].GetString("fx_rate") != "" ||
		int64(homeLines[0].GetFloat("debit_cents")) != 25000 || int64(homeLines[0].GetFloat("foreign_debit_cents")) != 0 ||
		homeLines[1].GetString("account") != home.Id || int64(homeLines[1].GetFloat("credit_cents")) != 25000 ||
		homeLines[1].GetString("currency_code") != "" {
		t.Fatalf("home-currency cheque picked up a foreign memo: %+v debit %v", homeChq, homeLines[0].GetFloat("debit_cents"))
	}

	a.company.Set("lock_date", "2026-12-31")
	if err := a.app.Save(a.company); err != nil {
		t.Fatal(err)
	}
	chequesBefore, err := a.app.FindRecordsByFilter(ledger.CollectionCheques, "company = {:company}", "", 100, 0, dbx.Params{"company": a.company.Id})
	if err != nil {
		t.Fatal(err)
	}
	a.request(http.MethodPost, chequesURL, key.Plaintext, "", chequeFXBody("2026-08-01", "4404", 800, true), http.StatusUnprocessableEntity)
	chequesAfter, err := a.app.FindRecordsByFilter(ledger.CollectionCheques, "company = {:company}", "", 100, 0, dbx.Params{"company": a.company.Id})
	if err != nil || len(chequesAfter) != len(chequesBefore) {
		t.Fatalf("locked foreign post left a cheque: before %d after %d err %v", len(chequesBefore), len(chequesAfter), err)
	}
	a.company.Set("lock_date", "")
	if err := a.app.Save(a.company); err != nil {
		t.Fatal(err)
	}

	locked := readData[chequeResource](t, a.request(http.MethodPost, chequesURL, key.Plaintext, "",
		`{"bank_account_id":201,"cheque_no":"4405","cheque_date":"2026-05-21","payee_name":"Locked","lines":[{"account_id":210,"amount_cents":1000}]}`,
		http.StatusCreated))
	lockedLines := journalLinesByPublicID(t, a, *locked.JournalEntryID)
	rec := a.save(ledger.CollectionBankReconciliations, map[string]any{
		"public_id": 901, "company": a.company.Id, "account": usd.Id,
		"statement_date": "2026-05-31", "beginning_balance_cents": int64(0), "ending_balance_cents": int64(1400),
		"status": "completed", "marked_line_ids": "[]", "completed_at": time.Now().UTC(),
	})
	bankLine := lockedLines[len(lockedLines)-1]
	bankLine.Set("bank_reconciliation", rec.Id)
	if err := a.app.Save(bankLine); err != nil {
		t.Fatal(err)
	}
	path := chequesURL + "/" + itoa(locked.ID)
	edit := a.request(http.MethodPatch, path, key.Plaintext, "",
		`{"bank_account_id":201,"cheque_no":"4405","cheque_date":"2026-05-21","payee_name":"Locked","lines":[{"account_id":210,"amount_cents":2000}]}`,
		http.StatusUnprocessableEntity)
	del := a.request(http.MethodDelete, path, key.Plaintext, "", "", http.StatusUnprocessableEntity)
	for _, body := range []string{edit.Body.String(), del.Body.String()} {
		if !strings.Contains(body, "reconciled bank line") {
			t.Fatalf("reconciliation lock: %s", body)
		}
	}
	keptLocked := journalLinesByPublicID(t, a, *locked.JournalEntryID)
	assertFXLine(t, keptLocked[0], utilities.Id, 1400, 0, "USD", "1.4", 1000, 0)
	assertFXLine(t, keptLocked[1], usd.Id, 0, 1400, "USD", "1.4", 0, 1000)
	assertChequeIntegrity(t, a)
}

func chequeFXBody(date, number string, amount int64, post bool) string {
	flag := "true"
	if !post {
		flag = "false"
	}
	return `{"post":` + flag + `,"bank_account_id":201,"cheque_no":"` + number + `","cheque_date":"` + date + `","payee_name":"Utility","lines":[{"account_id":210,"amount_cents":` + itoa(amount) + `}]}`
}

func assertChequeIntegrity(t *testing.T, a *apiTest) {
	t.Helper()
	report, err := ledger.CheckIntegrity(context.Background(), a.app, a.company.Id)
	if err != nil {
		t.Fatal(err)
	}
	if !report.OK || len(report.Issues) != 0 {
		t.Fatalf("integrity ok=%v issues=%+v", report.OK, report.Issues)
	}
}

func assertNoChequeLeak(t *testing.T, a *apiTest) {
	t.Helper()
	cheques, err := a.app.FindRecordsByFilter(ledger.CollectionCheques, "company = {:company}", "", 20, 0, dbx.Params{"company": a.company.Id})
	if err != nil {
		t.Fatal(err)
	}
	if len(cheques) != 0 {
		t.Fatalf("failed post left %d cheques", len(cheques))
	}
	entries, err := a.app.FindRecordsByFilter(ledger.CollectionJournalEntries, "company = {:company}", "", 20, 0, dbx.Params{"company": a.company.Id})
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("failed post left %d journals", len(entries))
	}
}
