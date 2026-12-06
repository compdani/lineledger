package apiv1

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/ledger"
)

func TestChequesV1LifecycleTaxAndControls(t *testing.T) {
	a := newAPITest(t)
	other := a.createCompany("second")
	_, otherToken := a.createMember(other.Id, "second-owner", auth.RoleOwner, access.New())
	bankingWrite := a.issue(a.path, a.token, `["banking:write"]`)
	bankingRead := a.issue(a.path, a.token, `["banking:read"]`)
	chequesWrite := a.issue(a.path, a.token, `["cheques:write"]`)
	otherWrite := a.issue("/api/lineledger/companies/second/api-keys", otherToken, `["banking:write"]`)

	a.bankRecAccount(a.company.Id, 201, "1000", "Chequing", "asset", "bank", "debit", "")
	a.bankRecAccount(a.company.Id, 210, "6100", "Utilities", "expense", "expense", "debit", "")
	ar := a.bankRecAccount(a.company.Id, 211, "1200", "Accounts Receivable", "asset", "accounts_receivable", "debit", "")
	ar.Set("is_system", true)
	if err := a.app.Save(ar); err != nil {
		t.Fatal(err)
	}
	taxPayable := a.bankRecAccount(a.company.Id, 212, "2200", "GST Payable", "liability", "tax_payable", "credit", "")
	systemPayable := a.bankRecAccount(a.company.Id, 213, "2210", "System Tax Payable", "liability", "tax_payable", "credit", "")
	systemPayable.Set("is_system", true)
	if err := a.app.Save(systemPayable); err != nil {
		t.Fatal(err)
	}
	a.bankRecAccount(other.Id, 301, "1000", "Other Bank", "asset", "bank", "debit", "")
	a.bankRecAccount(other.Id, 310, "6100", "Other Expense", "expense", "expense", "debit", "")
	agency := a.save("tax_agencies", map[string]any{
		"public_id": 701, "company": a.company.Id, "name": "State Revenue", "is_active": true,
		"liability_account": taxPayable.Id,
	})
	a.save(ledger.CollectionTaxCodes, map[string]any{
		"public_id": 801, "company": a.company.Id, "tax_agency": agency.Id, "code": "HST",
		"name": "HST", "rate": "13", "is_recoverable": true, "is_active": true, "applies_to": "both",
	})
	customer := a.save(ledger.CollectionContacts, map[string]any{
		"public_id": 401, "company": a.company.Id, "display_name": "Hydro One",
		"is_customer": true, "is_vendor": true, "is_active": true,
		"billing_line1": "10 King St", "billing_city": "Toronto", "billing_region": "ON",
		"billing_postal_code": "M5V", "billing_country": "ca",
	})

	a.request(http.MethodGet, chequesURL, bankingRead.Plaintext, "", "", http.StatusOK)
	a.request(http.MethodPost, chequesURL, bankingRead.Plaintext, "", chequeBody("1001", 210, 7500, true), http.StatusForbidden)
	a.request(http.MethodPost, chequesURL, bankingWrite.Plaintext, "",
		`{"bank_account_id":201,"cheque_no":"1000","cheque_date":"2026-05-20","lines":[{"account_id":210,"amount_cents":100}]}`,
		http.StatusUnprocessableEntity)
	invalidAddress := a.request(http.MethodPost, chequesURL, bankingWrite.Plaintext, "",
		`{"post":false,"bank_account_id":201,"cheque_no":"1000","cheque_date":"2026-05-20","payee_contact_id":401,"payee_address":null,"lines":[{"account_id":210,"amount_cents":100}]}`,
		http.StatusUnprocessableEntity)
	assertFieldError(t, invalidAddress.Body.Bytes(), "payee_address")

	created := readData[chequeResource](t, a.request(http.MethodPost, chequesURL, bankingWrite.Plaintext, "", chequeBody("1001", 210, 7500, true), http.StatusCreated))
	if created.Status != "posted" || created.AmountCents != 7500 || created.JournalEntryID == nil || created.PayeeName != "Hydro One" {
		t.Fatalf("posted cheque = %+v", created)
	}
	if created.PayeeAddress.Line1 == nil || created.PayeeAddress.Country == nil || *created.PayeeAddress.Country != "CA" {
		t.Fatalf("payee snapshot = %+v", created.PayeeAddress)
	}
	shown := readData[chequeResource](t, a.request(http.MethodGet, chequesURL+"/"+itoa(created.ID), bankingRead.Plaintext, "", "", http.StatusOK))
	if shown.ID != created.ID || shown.AmountCents != 7500 {
		t.Fatalf("show = %+v", shown)
	}

	draft := readData[chequeResource](t, a.request(http.MethodPost, chequesURL, chequesWrite.Plaintext, "",
		`{"post":false,"bank_account_id":201,"cheque_no":"1002","cheque_date":"2026-05-21","payee_name":"Draft Payee","lines":[{"account_id":210,"amount_cents":9900,"CONTACT_ID":401}]}`,
		http.StatusCreated))
	if draft.Status != "draft" || draft.JournalEntryID != nil || draft.Lines[0].ContactID != nil {
		t.Fatalf("draft = %+v", draft)
	}
	updated := readData[chequeResource](t, a.request(http.MethodPatch, chequesURL+"/"+itoa(draft.ID), chequesWrite.Plaintext, "",
		`{"bank_account_id":201,"cheque_no":"1002","cheque_date":"2026-05-21","payee_name":"Draft Payee","memo":"Updated memo","lines":[{"account_id":210,"amount_cents":8800}]}`,
		http.StatusOK))
	if updated.Status != "draft" || updated.Memo == nil || *updated.Memo != "Updated memo" || updated.AmountCents != 8800 {
		t.Fatalf("updated draft = %+v", updated)
	}
	posted := readData[chequeResource](t, a.request(http.MethodPost, chequesURL+"/"+itoa(draft.ID)+"/post", chequesWrite.Plaintext, "", "", http.StatusOK))
	if posted.Status != "posted" || posted.JournalEntryID == nil {
		t.Fatalf("post action = %+v", posted)
	}

	reposted := readData[chequeResource](t, a.request(http.MethodPatch, chequesURL+"/"+itoa(created.ID), bankingWrite.Plaintext, "",
		`{"bank_account_id":201,"cheque_no":"1001","cheque_date":"2026-05-22","payee_contact_id":`+itoa(int64(customer.GetFloat("public_id")))+`,"memo":"Corrected","lines":[{"account_id":210,"amount_cents":12500}]}`,
		http.StatusOK))
	if reposted.Status != "posted" || reposted.AmountCents != 12500 || reposted.JournalEntryID == nil || *reposted.JournalEntryID != *created.JournalEntryID {
		t.Fatalf("repost = %+v", reposted)
	}
	if err := assertJournalBalanced(a, *reposted.JournalEntryID, 12500); err != nil {
		t.Fatal(err)
	}

	voided := readData[chequeResource](t, a.request(http.MethodDelete, chequesURL+"/"+itoa(created.ID), bankingWrite.Plaintext, "", "", http.StatusOK))
	if voided.Status != "void" {
		t.Fatalf("void status = %s", voided.Status)
	}
	a.request(http.MethodPatch, chequesURL+"/"+itoa(created.ID), bankingWrite.Plaintext, "", chequeBody("1001", 210, 100, true), http.StatusConflict)
	discardable := readData[chequeResource](t, a.request(http.MethodPost, chequesURL, chequesWrite.Plaintext, "",
		`{"post":false,"bank_account_id":201,"cheque_no":"1003","cheque_date":"2026-05-26","payee_name":"Discard","lines":[{"account_id":210,"amount_cents":100}]}`,
		http.StatusCreated))
	a.request(http.MethodDelete, chequesURL+"/"+itoa(discardable.ID), bankingWrite.Plaintext, "", "", http.StatusNoContent)
	a.request(http.MethodGet, chequesURL+"/"+itoa(discardable.ID), bankingRead.Plaintext, "", "", http.StatusNotFound)

	dupA := readData[chequeResource](t, a.request(http.MethodPost, chequesURL, bankingWrite.Plaintext, "", chequeBody("1001", 210, 500, true), http.StatusCreated))
	dupB := readData[chequeResource](t, a.request(http.MethodPost, chequesURL, bankingWrite.Plaintext, "", chequeBody("1001", 210, 700, true), http.StatusCreated))
	if dupA.ChequeNo != "1001" || dupB.ChequeNo != "1001" || dupA.ID == dupB.ID {
		t.Fatalf("duplicate cheque numbers = %+v %+v", dupA, dupB)
	}

	taxed := readData[chequeResource](t, a.request(http.MethodPost, chequesURL, bankingWrite.Plaintext, "",
		`{"bank_account_id":201,"cheque_no":"2001","cheque_date":"2026-05-23","payee_name":"Taxed","lines":[{"account_id":210,"amount_cents":10000,"tax_code_id":801,"description":"Utilities"}]}`,
		http.StatusCreated))
	if taxed.AmountCents != 11300 || len(taxed.Lines) != 1 || taxed.Lines[0].TaxCents != 1300 || taxed.Lines[0].TaxCodeID == nil || *taxed.Lines[0].TaxCodeID != 801 {
		t.Fatalf("taxed cheque = %+v", taxed)
	}
	if err := assertJournalBalanced(a, *taxed.JournalEntryID, 11300); err != nil {
		t.Fatal(err)
	}

	for id, want := range map[string]int{taxPayable.Id: -1300, systemPayable.Id: 0} {
		account, err := a.app.FindRecordById(ledger.CollectionAccounts, id)
		if err != nil {
			t.Fatal(err)
		}
		if got := account.GetInt("balance_cents"); got != want {
			t.Errorf("tax account %s balance = %d, want %d", id, got, want)
		}
	}

	a.request(http.MethodPost, chequesURL, bankingWrite.Plaintext, "",
		`{"bank_account_id":201,"cheque_no":"3001","cheque_date":"2026-05-24","payee_name":"AR","lines":[{"account_id":211,"amount_cents":1000}]}`,
		http.StatusUnprocessableEntity)
	arDraft := readData[chequeResource](t, a.request(http.MethodPost, chequesURL, bankingWrite.Plaintext, "",
		`{"post":false,"bank_account_id":201,"cheque_no":"3001","cheque_date":"2026-05-24","payee_name":"AR","lines":[{"account_id":211,"amount_cents":1000}]}`,
		http.StatusCreated))
	if arDraft.Status != "draft" {
		t.Fatalf("ar draft = %+v", arDraft)
	}

	a.request(http.MethodGet, chequesURL+"/"+itoa(dupA.ID), otherWrite.Plaintext, "", "", http.StatusNotFound)
	list := decodeChequeList(t, a.request(http.MethodGet, chequesURL+"?search=Taxed&sort=cheque_no&direction=asc", bankingRead.Plaintext, "", "", http.StatusOK))
	if list.Meta.Total != 1 || list.Data[0].ChequeNo != "2001" {
		t.Fatalf("search list = %+v", list)
	}
}

type chequePage struct {
	Data []chequeResource `json:"data"`
	Meta pageMeta         `json:"meta"`
}

func decodeChequeList(t *testing.T, res *httptest.ResponseRecorder) chequePage {
	t.Helper()
	var page chequePage
	if err := json.Unmarshal(res.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	return page
}

func chequeBody(number string, account, amount int64, post bool) string {
	flag := "true"
	if !post {
		flag = "false"
	}
	return `{"post":` + flag + `,"bank_account_id":201,"cheque_no":"` + number + `","cheque_date":"2026-05-20","payee_contact_id":401,"lines":[{"account_id":` + itoa(account) + `,"description":"Utilities","amount_cents":` + itoa(amount) + `}]}`
}
