package apiv1

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/ledger"
)

const (
	depositsURL = "/api/v1/deposits"
	chequesURL  = "/api/v1/cheques"
)

func TestDepositsAndChequesBaselineSchema(t *testing.T) {
	app := newAPITest(t).app
	lines, err := app.FindCollectionByNameOrId(ledger.CollectionDepositLines)
	if err != nil {
		t.Fatal(err)
	}
	if lines.Fields.GetByName("customer_receipt") == nil {
		t.Fatal("deposit_lines.customer_receipt missing")
	}
	account, ok := lines.Fields.GetByName("account").(*core.RelationField)
	if !ok || account.Required {
		t.Fatal("deposit line account must be optional for receipt-source lines")
	}
	deposits, err := app.FindCollectionByNameOrId(ledger.CollectionDeposits)
	if err != nil {
		t.Fatal(err)
	}
	amount, ok := deposits.Fields.GetByName("amount_cents").(*core.NumberField)
	if !ok || amount.Min == nil || *amount.Min >= 0 {
		t.Fatalf("deposit amount min = %v", amount.Min)
	}
	cheques, err := app.FindCollectionByNameOrId(ledger.CollectionCheques)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"payee_line1", "payee_country", "credit_memo", "refunded_receipt", "from_invoice"} {
		if cheques.Fields.GetByName(name) == nil {
			t.Fatalf("cheques.%s missing", name)
		}
	}
	chequeLines, err := app.FindCollectionByNameOrId(ledger.CollectionChequeLines)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"tax_code", "secondary_tax_code", "secondary_tax_cents"} {
		if chequeLines.Fields.GetByName(name) == nil {
			t.Fatalf("cheque_lines.%s missing", name)
		}
	}
}

func TestDepositsV1LifecycleFiltersAndRollback(t *testing.T) {
	a := newAPITest(t)
	other := a.createCompany("second")
	_, otherToken := a.createMember(other.Id, "second-owner", auth.RoleOwner, access.New())
	bankingWrite := a.issue(a.path, a.token, `["banking:write"]`)
	bankingRead := a.issue(a.path, a.token, `["banking:read"]`)
	depositsWrite := a.issue(a.path, a.token, `["deposits:write"]`)
	otherWrite := a.issue("/api/lineledger/companies/second/api-keys", otherToken, `["banking:write"]`)

	a.bankRecAccount(a.company.Id, 201, "1000", "Chequing", "asset", "bank", "debit", "")
	a.bankRecAccount(a.company.Id, 204, "4000", "Sales", "income", "income", "credit", "")
	a.bankRecAccount(a.company.Id, 205, "6100", "Bank Fees", "expense", "expense", "debit", "")
	undep := a.bankRecAccount(a.company.Id, 206, "1200", "Undeposited Funds", "asset", "undeposited_funds", "debit", "")
	undep.Set("is_system", true)
	if err := a.app.Save(undep); err != nil {
		t.Fatal(err)
	}
	a.bankRecAccount(other.Id, 301, "1000", "Other Bank", "asset", "bank", "debit", "")
	a.bankRecAccount(other.Id, 304, "4000", "Other Sales", "income", "income", "credit", "")
	customer := a.save(ledger.CollectionContacts, map[string]any{
		"public_id": 401, "company": a.company.Id, "display_name": "North Customer",
		"is_customer": true, "is_active": true, "billing_line1": "10 King St", "billing_city": "Toronto", "billing_country": "ca",
	})

	a.request(http.MethodGet, depositsURL, bankingRead.Plaintext, "", "", http.StatusOK)
	a.request(http.MethodPost, depositsURL, bankingRead.Plaintext, "", depositBody(201, 204, 25000, true), http.StatusForbidden)

	created := readData[depositResource](t, a.request(http.MethodPost, depositsURL, bankingWrite.Plaintext, "", depositBody(201, 204, 25000, true), http.StatusCreated))
	if created.Status != "posted" || created.AmountCents != 25000 || created.JournalEntryID == nil || created.Lines[0].AccountID == nil {
		t.Fatalf("posted deposit = %+v", created)
	}
	shown := readData[depositResource](t, a.request(http.MethodGet, depositsURL+"/"+itoa(created.ID), bankingRead.Plaintext, "", "", http.StatusOK))
	if shown.ID != created.ID || shown.AmountCents != 25000 {
		t.Fatalf("show = %+v", shown)
	}
	audits, err := a.app.FindRecordsByFilter("ll_audit_rows", "action = 'deposit.posted'", "-created", 10, 0, nil)
	if err != nil || len(audits) == 0 {
		t.Fatalf("posted audit missing: %v %d", err, len(audits))
	}

	draft := readData[depositResource](t, a.request(http.MethodPost, depositsURL, depositsWrite.Plaintext, "",
		`{"post":false,"bank_account_id":201,"deposit_date":"2026-05-21","memo":"Hold","lines":[{"account_id":204,"description":"Owner","amount_cents":9900}]}`,
		http.StatusCreated))
	if draft.Status != "draft" || draft.JournalEntryID != nil || draft.AmountCents != 9900 {
		t.Fatalf("draft = %+v", draft)
	}
	updated := readData[depositResource](t, a.request(http.MethodPatch, depositsURL+"/"+itoa(draft.ID), depositsWrite.Plaintext, "",
		`{"bank_account_id":201,"deposit_date":"2026-05-21","memo":"Updated memo","lines":[{"account_id":204,"amount_cents":8800}]}`,
		http.StatusOK))
	if updated.Status != "draft" || updated.Memo == nil || *updated.Memo != "Updated memo" || updated.AmountCents != 8800 {
		t.Fatalf("updated draft = %+v", updated)
	}
	posted := readData[depositResource](t, a.request(http.MethodPost, depositsURL+"/"+itoa(draft.ID)+"/post", depositsWrite.Plaintext, "", "", http.StatusOK))
	if posted.Status != "posted" || posted.JournalEntryID == nil {
		t.Fatalf("post action = %+v", posted)
	}
	reposted := readData[depositResource](t, a.request(http.MethodPatch, depositsURL+"/"+itoa(created.ID), bankingWrite.Plaintext, "",
		`{"bank_account_id":201,"deposit_no":"DEP-KEEP","deposit_date":"2026-05-22","memo":"Reposted","lines":[{"account_id":204,"amount_cents":30000}]}`,
		http.StatusOK))
	if reposted.Status != "posted" || reposted.AmountCents != 30000 || reposted.JournalEntryID == nil || *reposted.JournalEntryID != *created.JournalEntryID {
		t.Fatalf("repost = %+v want journal %d", reposted, *created.JournalEntryID)
	}
	if err := assertJournalBalanced(a, *reposted.JournalEntryID, 30000); err != nil {
		t.Fatal(err)
	}

	voided := readData[depositResource](t, a.request(http.MethodDelete, depositsURL+"/"+itoa(created.ID), bankingWrite.Plaintext, "", "", http.StatusOK))
	if voided.Status != "void" {
		t.Fatalf("void status = %s", voided.Status)
	}
	a.request(http.MethodPatch, depositsURL+"/"+itoa(created.ID), bankingWrite.Plaintext, "", depositBody(201, 204, 100, true), http.StatusConflict)
	discardable := readData[depositResource](t, a.request(http.MethodPost, depositsURL, depositsWrite.Plaintext, "",
		`{"post":false,"bank_account_id":201,"deposit_date":"2026-05-26","lines":[{"account_id":204,"amount_cents":100}]}`,
		http.StatusCreated))
	a.request(http.MethodDelete, depositsURL+"/"+itoa(discardable.ID), bankingWrite.Plaintext, "", "", http.StatusNoContent)
	a.request(http.MethodGet, depositsURL+"/"+itoa(discardable.ID), bankingRead.Plaintext, "", "", http.StatusNotFound)

	negative := readData[depositResource](t, a.request(http.MethodPost, depositsURL, bankingWrite.Plaintext, "",
		`{"bank_account_id":201,"deposit_date":"2026-05-23","lines":[{"account_id":204,"amount_cents":10000},{"account_id":205,"description":"Refund","amount_cents":-15000}]}`,
		http.StatusCreated))
	if negative.AmountCents != -5000 || negative.Status != "posted" {
		t.Fatalf("negative deposit = %+v", negative)
	}

	a.save(ledger.CollectionCustomerReceipts, map[string]any{
		"public_id": 501, "company": a.company.Id, "contact": customer.Id, "receipt_no": "R-1",
		"receipt_date": "2026-05-01", "deposit_to_account": undep.Id, "amount_cents": int64(4400), "status": "posted",
	})
	badReceiptLine := a.request(http.MethodPost, depositsURL, bankingWrite.Plaintext, "",
		`{"post":false,"bank_account_id":201,"deposit_date":"2026-05-24","lines":[{"customer_receipt_id":501,"account_id":304}]}`,
		http.StatusUnprocessableEntity)
	assertFieldError(t, badReceiptLine.Body.Bytes(), "lines.0.account_id")
	receiptDep := readData[depositResource](t, a.request(http.MethodPost, depositsURL, bankingWrite.Plaintext, "",
		`{"post":false,"bank_account_id":201,"deposit_date":"2026-05-24","lines":[{"customer_receipt_id":501,"account_id":204,"contact_id":401}]}`,
		http.StatusCreated))
	if len(receiptDep.Lines) != 1 || receiptDep.Lines[0].CustomerReceiptID == nil || *receiptDep.Lines[0].CustomerReceiptID != 501 ||
		receiptDep.Lines[0].AccountID != nil || receiptDep.Lines[0].ContactID != nil || receiptDep.Lines[0].AmountCents != 4400 || receiptDep.AmountCents != 4400 {
		t.Fatalf("receipt deposit = %+v", receiptDep)
	}
	a.request(http.MethodPost, depositsURL, bankingWrite.Plaintext, "",
		`{"post":false,"bank_account_id":201,"deposit_date":"2026-05-24","lines":[{"customer_receipt_id":501,"amount_cents":100}]}`,
		http.StatusUnprocessableEntity)

	a.request(http.MethodPost, depositsURL, bankingWrite.Plaintext, "",
		`{"bank_account_id":204,"deposit_date":"2026-05-20","lines":[{"account_id":204,"amount_cents":100}]}`,
		http.StatusUnprocessableEntity)
	a.request(http.MethodPost, depositsURL, bankingWrite.Plaintext, "", depositBody(301, 304, 100, true), http.StatusUnprocessableEntity)
	a.request(http.MethodGet, depositsURL+"/"+itoa(negative.ID), otherWrite.Plaintext, "", "", http.StatusNotFound)

	a.company.Set("lock_date", "2026-12-31")
	if err := a.app.Save(a.company); err != nil {
		t.Fatal(err)
	}
	before, err := a.app.FindRecordsByFilter(ledger.CollectionDeposits, "company = {:company}", "", 100, 0, dbx.Params{"company": a.company.Id})
	if err != nil {
		t.Fatal(err)
	}
	a.request(http.MethodPost, depositsURL, bankingWrite.Plaintext, "", depositBody(201, 204, 111, true), http.StatusUnprocessableEntity)
	after, err := a.app.FindRecordsByFilter(ledger.CollectionDeposits, "company = {:company}", "", 100, 0, dbx.Params{"company": a.company.Id})
	if err != nil {
		t.Fatal(err)
	}
	if len(after) != len(before) {
		t.Fatalf("locked post left a deposit: before %d after %d", len(before), len(after))
	}

	a.company.Set("lock_date", "")
	if err := a.app.Save(a.company); err != nil {
		t.Fatal(err)
	}
	a.request(http.MethodPost, depositsURL, bankingWrite.Plaintext, "",
		`{"bank_account_id":201,"deposit_no":"DEP-KEEP","deposit_date":"2026-05-25","lines":[{"account_id":204,"amount_cents":100}]}`,
		http.StatusUnprocessableEntity)

	list := decodeDepositList(t, a.request(http.MethodGet, depositsURL+"?search=Reposted&status=void&sort=deposit_date&direction=asc&per_page=10", bankingRead.Plaintext, "", "", http.StatusOK))
	if list.Meta.Total != 1 || list.Data[0].Status != "void" {
		t.Fatalf("filtered list = %+v", list)
	}
}

type depositPage struct {
	Data []depositResource `json:"data"`
	Meta pageMeta          `json:"meta"`
}

func decodeDepositList(t *testing.T, res *httptest.ResponseRecorder) depositPage {
	t.Helper()
	var page depositPage
	if err := json.Unmarshal(res.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	return page
}

func depositBody(bank, account, amount int64, post bool) string {
	flag := "true"
	if !post {
		flag = "false"
	}
	return `{"post":` + flag + `,"bank_account_id":` + itoa(bank) + `,"deposit_date":"2026-05-20","memo":"Owner contribution","lines":[{"account_id":` + itoa(account) + `,"description":"Owner contribution","amount_cents":` + itoa(amount) + `}]}`
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

func assertJournalBalanced(a *apiTest, publicID, eachSide int64) error {
	entry, err := a.app.FindFirstRecordByFilter(ledger.CollectionJournalEntries, "public_id = {:id}", dbx.Params{"id": publicID})
	if err != nil {
		return err
	}
	lines, err := a.app.FindRecordsByFilter(ledger.CollectionJournalLines, "journal_entry = {:entry}", "", 50, 0, dbx.Params{"entry": entry.Id})
	if err != nil {
		return err
	}
	var debit, credit int64
	for _, line := range lines {
		debit += int64(line.GetFloat("debit_cents"))
		credit += int64(line.GetFloat("credit_cents"))
	}
	if debit != eachSide || credit != eachSide {
		return fmt.Errorf("journal %d debits %d credits %d, want %d", publicID, debit, credit, eachSide)
	}
	return nil
}
