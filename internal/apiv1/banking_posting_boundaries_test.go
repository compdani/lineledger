package apiv1

import (
	"net/http"
	"strings"
	"testing"

	"github.com/compdani/lineledger/internal/ledger"
)

func TestV1BankingForeignDepositRateAndChequeGuard(t *testing.T) {
	a := newAPITest(t)
	key := a.issue(a.path, a.token, `["banking:write"]`)
	a.bankRecAccount(a.company.Id, 201, "1000", "US Bank", "asset", "bank", "debit", "USD")
	a.bankRecAccount(a.company.Id, 204, "4000", "Income", "income", "income", "credit", "")
	a.bankRecAccount(a.company.Id, 210, "6100", "Utilities", "expense", "expense", "debit", "")

	missing := a.request(http.MethodPost, depositsURL, key.Plaintext, "", depositBody(201, 204, 500, true), http.StatusUnprocessableEntity)
	if !strings.Contains(missing.Body.String(), "No USD exchange rate is on file for this date.") {
		t.Fatalf("missing-rate rejection: %s", missing.Body.String())
	}
	cheque := a.request(http.MethodPost, chequesURL, key.Plaintext, "", `{"bank_account_id":201,"cheque_no":"1001","cheque_date":"2026-05-20","payee_name":"Utility","lines":[{"account_id":210,"amount_cents":500}]}`, http.StatusUnprocessableEntity)
	if !strings.Contains(cheque.Body.String(), "No USD exchange rate is on file for this date.") {
		t.Fatalf("cheque rejection: %s", cheque.Body.String())
	}
	// The API still requires the number; the staff form's suggestion is not
	// applied to v1 (StoreChequeRequest's required rule).
	missingNumber := a.request(http.MethodPost, chequesURL, key.Plaintext, "",
		`{"bank_account_id":201,"cheque_date":"2026-05-20","payee_name":"Utility","lines":[{"account_id":210,"amount_cents":500}]}`,
		http.StatusUnprocessableEntity)
	if !strings.Contains(missingNumber.Body.String(), "The cheque no field is required.") {
		t.Fatalf("missing cheque number: %s", missingNumber.Body.String())
	}
	entries, err := a.app.FindAllRecords(ledger.CollectionJournalEntries)
	if err != nil || len(entries) != 0 {
		t.Fatalf("rejected posting left journals = %d, error = %v", len(entries), err)
	}
	cheques, err := a.app.FindAllRecords(ledger.CollectionCheques)
	if err != nil || len(cheques) != 0 {
		t.Fatalf("missing-rate cheque post left cheques = %d, error = %v", len(cheques), err)
	}
	deposits, err := a.app.FindAllRecords(ledger.CollectionDeposits)
	if err != nil || len(deposits) != 0 {
		t.Fatalf("missing-rate post left deposits = %d, error = %v", len(deposits), err)
	}

	if _, err := ledger.UpsertExchangeRate(a.app, ledger.ExchangeRateWriteInput{
		CompanyID: a.company.Id,
		BaseCode:  "USD",
		QuoteCode: "CAD",
		Rate:      "1.40",
		RateDate:  "2026-05-20",
		Source:    ledger.ExchangeRateSourceManual,
	}); err != nil {
		t.Fatal(err)
	}
	posted := readData[depositResource](t, a.request(http.MethodPost, depositsURL, key.Plaintext, "", depositBody(201, 204, 500, true), http.StatusCreated))
	if posted.Status != "posted" || posted.AmountCents != 500 || posted.JournalEntryID == nil {
		t.Fatalf("foreign deposit = %+v", posted)
	}
	lines := journalLinesByPublicID(t, a, *posted.JournalEntryID)
	if len(lines) != 2 || lines[0].GetString("currency_code") != "USD" || lines[0].GetString("fx_rate") != "1.4" ||
		int64(lines[0].GetFloat("debit_cents")) != 700 || int64(lines[0].GetFloat("foreign_debit_cents")) != 500 ||
		int64(lines[1].GetFloat("credit_cents")) != 700 || int64(lines[1].GetFloat("foreign_credit_cents")) != 500 {
		t.Fatalf("foreign deposit journal = debit %v/%v rate %q credit %v/%v",
			lines[0].GetFloat("debit_cents"), lines[0].GetFloat("foreign_debit_cents"), lines[0].GetString("fx_rate"),
			lines[1].GetFloat("credit_cents"), lines[1].GetFloat("foreign_credit_cents"))
	}
	// The foreign bank leg carries the same composed BankLineMemo.
	foundDepositBankLeg := false
	for _, line := range lines {
		if line.GetString("currency_code") == "USD" && int64(line.GetFloat("debit_cents")) == 700 {
			foundDepositBankLeg = true
			if line.GetString("memo") != "Deposit: Owner contribution" {
				t.Fatalf("foreign deposit bank memo = %q", line.GetString("memo"))
			}
		}
	}
	if !foundDepositBankLeg {
		t.Fatal("foreign deposit has no USD bank leg")
	}
	// The foreign bank leg carries the same composed BankLineMemo.
	foreignCheque := readData[chequeResource](t, a.request(http.MethodPost, chequesURL, key.Plaintext, "",
		`{"post":true,"bank_account_id":201,"cheque_no":"1002","cheque_date":"2026-05-20","payee_name":"US Supplier","memo":"USD cheque","lines":[{"account_id":210,"amount_cents":500}]}`,
		http.StatusCreated))
	if foreignCheque.JournalEntryID == nil {
		t.Fatalf("foreign cheque = %+v", foreignCheque)
	}
	foundBankLeg := false
	for _, line := range journalLinesByPublicID(t, a, *foreignCheque.JournalEntryID) {
		if line.GetString("currency_code") == "USD" && int64(line.GetFloat("credit_cents")) == 700 {
			foundBankLeg = true
			if line.GetString("memo") != "Cheque 1002: USD cheque" {
				t.Fatalf("foreign cheque bank memo = %q", line.GetString("memo"))
			}
		}
	}
	if !foundBankLeg {
		t.Fatal("foreign cheque has no USD bank leg")
	}
}

func TestV1BankingRejectsChangingSourceLinkedCheque(t *testing.T) {
	a := newAPITest(t)
	key := a.issue(a.path, a.token, `["banking:write"]`)
	bank := a.bankRecAccount(a.company.Id, 201, "1000", "Bank", "asset", "bank", "debit", "")
	a.bankRecAccount(a.company.Id, 210, "6100", "Utilities", "expense", "expense", "debit", "")
	customer := a.save(ledger.CollectionContacts, map[string]any{
		"public_id": 401, "company": a.company.Id, "display_name": "Customer",
		"is_customer": true, "is_active": true,
	})
	receipt := a.save(ledger.CollectionCustomerReceipts, map[string]any{
		"public_id": 501, "company": a.company.Id, "contact": customer.Id, "receipt_no": "R-1",
		"receipt_date": "2026-05-01", "deposit_to_account": bank.Id, "amount_cents": 500, "status": "posted",
	})
	body := chequeBody("1001", 210, 500, false)
	cheque := readData[chequeResource](t, a.request(http.MethodPost, chequesURL, key.Plaintext, "", body, http.StatusCreated))
	record, err := a.app.FindFirstRecordByData(ledger.CollectionCheques, "public_id", cheque.ID)
	if err != nil {
		t.Fatal(err)
	}
	record.Set("refunded_receipt", receipt.Id)
	if err := a.app.Save(record); err != nil {
		t.Fatal(err)
	}
	path := chequesURL + "/" + itoa(cheque.ID)
	a.request(http.MethodPatch, path, key.Plaintext, "", body, http.StatusConflict)
	a.request(http.MethodPost, path+"/post", key.Plaintext, "", "", http.StatusConflict)
	a.request(http.MethodDelete, path, key.Plaintext, "", "", http.StatusConflict)
	persisted, err := a.app.FindRecordById(ledger.CollectionCheques, record.Id)
	if err != nil {
		t.Fatal(err)
	}
	if persisted.GetString("status") != "draft" || persisted.GetString("refunded_receipt") != receipt.Id {
		t.Fatal("rejected requests changed the linked draft")
	}
}

func TestV1BankingRejectsChangingChequeInFiledTaxPeriod(t *testing.T) {
	a := newAPITest(t)
	key := a.issue(a.path, a.token, `["banking:write"]`)
	a.bankRecAccount(a.company.Id, 201, "1000", "Bank", "asset", "bank", "debit", "")
	a.bankRecAccount(a.company.Id, 210, "6100", "Utilities", "expense", "expense", "debit", "")
	payable := a.bankRecAccount(a.company.Id, 212, "2200", "GST Payable", "liability", "tax_payable", "credit", "")
	agency := a.save(ledger.CollectionTaxAgencies, map[string]any{
		"public_id": 701, "company": a.company.Id, "name": "State Revenue", "is_active": true,
		"liability_account": payable.Id,
	})
	a.save(ledger.CollectionTaxCodes, map[string]any{
		"public_id": 801, "company": a.company.Id, "tax_agency": agency.Id, "code": "HST",
		"name": "HST", "rate": "13", "is_recoverable": true, "is_active": true, "applies_to": "both",
	})
	const original = `{"bank_account_id":201,"cheque_no":"1001","cheque_date":"2026-05-20","payee_name":"Utility","lines":[{"account_id":210,"amount_cents":10000,"tax_code_id":801}]}`
	cheque := readData[chequeResource](t, a.request(http.MethodPost, chequesURL, key.Plaintext, "", original, http.StatusCreated))
	a.save(ledger.CollectionTaxReturns, map[string]any{
		"public_id": 901, "company": a.company.Id, "tax_agency": agency.Id,
		"period_start": "2026-05-01", "period_end": "2026-05-31", "status": "filed",
	})
	path := chequesURL + "/" + itoa(cheque.ID)
	const replacement = `{"bank_account_id":201,"cheque_no":"1001","cheque_date":"2026-06-20","payee_name":"Utility","lines":[{"account_id":210,"amount_cents":10000}]}`
	update := a.request(http.MethodPatch, path, key.Plaintext, "", replacement, http.StatusUnprocessableEntity)
	deletion := a.request(http.MethodDelete, path, key.Plaintext, "", "", http.StatusUnprocessableEntity)
	for _, body := range []string{update.Body.String(), deletion.Body.String()} {
		if !strings.Contains(body, "This tax period has already been filed.") {
			t.Fatalf("unexpected rejection: %s", body)
		}
	}
	unchanged := readData[chequeResource](t, a.request(http.MethodGet, path, key.Plaintext, "", "", http.StatusOK))
	if unchanged.Status != "posted" || unchanged.ChequeDate != "2026-05-20" || unchanged.AmountCents != 11300 {
		t.Fatalf("rejected requests changed posted cheque: %+v", unchanged)
	}
}
