package apiv1

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/compdani/lineledger/internal/ledger"
)

// Each bad reference or date names its own field. The IDs really exist, in the
// wrong company or the wrong role, so only the rule under test refuses them.
func TestDocumentReferencesNameTheFieldAtFault(t *testing.T) {
	a := newAPITest(t)
	key := a.issue(a.path, a.token, `["*"]`).Plaintext
	setupInvoiceBooks(t, a)
	a.bankRecAccount(a.company.Id, 6000, "6000", "Supplies", "expense", "expense", "debit", "")
	a.bankRecAccount(a.company.Id, 1000, "1000", "Checking", "asset", "bank", "debit", "")
	other := a.createCompany("other")
	for _, c := range []struct {
		id      int64
		company string
		role    string
	}{{701, a.company.Id, "is_vendor"}, {702, a.company.Id, "is_employee"}, {703, other.Id, "is_employee"}, {704, other.Id, "is_vendor"}} {
		a.save(ledger.CollectionContacts, map[string]any{"public_id": c.id, "company": c.company, "display_name": c.role, c.role: true, "is_active": true})
	}
	liability := a.bankRecAccount(other.Id, 2999, "2200", "Tax", "liability", "tax_payable", "credit", "")
	agency := a.journalTaxAgency(other.Id, 990, "Other agency", liability.Id)
	a.journalTaxCode(other.Id, agency.Id, 991, "OTH", "Other tax", "5", true)
	a.save(ledger.CollectionItems, map[string]any{"public_id": 992, "company": other.Id, "name": "Other item", "type": "service", "is_active": true})

	line := func(account int64, extra map[string]any) []map[string]any {
		row := map[string]any{"description": "Work", "quantity": "1", "unit_price_cents": 1000, "account_id": account}
		for field, value := range extra {
			row[field] = value
		}
		return []map[string]any{row}
	}
	type document struct {
		path    string
		account int64
		body    map[string]any
	}
	documents := []document{
		{"invoices", 4000, map[string]any{"contact_id": 501, "invoice_date": "2026-05-01", "due_date": "2026-05-31", "post": false}},
		{"credit-memos", 4000, map[string]any{"contact_id": 501, "credit_memo_date": "2026-05-01", "post": false}},
		{"bills", 6000, map[string]any{"contact_id": 701, "bill_date": "2026-05-01", "due_date": "2026-05-31", "post": false}},
	}
	send := func(doc document, changes, lineChanges map[string]any, want int) []byte {
		t.Helper()
		body := map[string]any{"lines": line(doc.account, lineChanges)}
		for _, values := range []map[string]any{doc.body, changes} {
			for field, value := range values {
				body[field] = value
			}
		}
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		return a.request(http.MethodPost, "/api/v1/"+doc.path, key, "", string(raw), want).Body.Bytes()
	}
	refuse := func(doc document, field string, changes, lineChanges map[string]any) {
		t.Helper()
		assertFieldError(t, send(doc, changes, lineChanges, http.StatusUnprocessableEntity), field)
	}
	for _, doc := range documents {
		send(doc, nil, nil, http.StatusCreated)
		refuse(doc, "lines.0.item_id", nil, map[string]any{"item_id": 992})
		refuse(doc, "lines.0.tax_code_id", nil, map[string]any{"tax_code_id": 991})
		refuse(doc, "lines.0.secondary_tax_code_id", nil, map[string]any{"secondary_tax_code_id": 991})
		refuse(doc, "lines.0.quantity", nil, map[string]any{"quantity": "0"})
		refuse(doc, "lines.0.quantity", nil, map[string]any{"quantity": "1000000.0001"})
		refuse(doc, "lines.0.unit_price_cents", nil, map[string]any{"unit_price_cents": int64(1000000000000)})
		refuse(doc, "lines.0.unit_price_cents", nil, map[string]any{"unit_price_cents": nil})
		if doc.path == "bills" {
			refuse(doc, "contact_id", map[string]any{"contact_id": 501}, nil)
			refuse(doc, "contact_id", map[string]any{"contact_id": 704}, nil)
			refuse(doc, "contact_id", map[string]any{"contact_id": 701, "bill_type": "reimbursement"}, nil)
		} else {
			refuse(doc, "contact_id", map[string]any{"contact_id": 701}, nil)
			refuse(doc, "sales_rep_id", map[string]any{"sales_rep_id": 701}, nil)
			refuse(doc, "sales_rep_id", map[string]any{"sales_rep_id": 703}, nil)
			send(doc, map[string]any{"sales_rep_id": 702}, nil, http.StatusCreated)
		}
		if _, dated := doc.body["due_date"]; dated {
			refuse(doc, "due_date", map[string]any{"due_date": "2026-04-30"}, nil)
			send(doc, map[string]any{"due_date": "2026-05-01"}, nil, http.StatusCreated)
		}
	}
	order := document{"sales-orders", 4000, map[string]any{"contact_id": 501, "order_date": "2026-05-01"}}
	send(order, nil, nil, http.StatusCreated)
	refuse(order, "expected_date", map[string]any{"expected_date": "2026-04-30"}, nil)
	receipt := document{"receipts", 0, map[string]any{"contact_id": 501, "receipt_date": "2026-05-03", "deposit_to_account_id": 1000, "amount_cents": 100, "post": false}}
	send(receipt, nil, nil, http.StatusCreated)
	refuse(receipt, "contact_id", map[string]any{"contact_id": 701}, nil)
	refuse(receipt, "applications.0.amount_cents", map[string]any{"amount_cents": 999999999999, "applications": []map[string]any{{"invoice_id": 1, "amount_cents": int64(1000000000000)}}}, nil)

	// An invoice of another customer. Both invoices can take a payment.
	a.save(ledger.CollectionContacts, map[string]any{"public_id": 502, "company": a.company.Id, "display_name": "Second customer", "is_customer": true, "is_active": true})
	posted := readData[invoiceResource](t, a.request(http.MethodPost, "/api/v1/invoices", key, "", invoiceBody("INV-OPEN", 501, true), http.StatusCreated))
	body := send(receipt, map[string]any{"contact_id": 502, "applications": []map[string]any{{"invoice_id": posted.ID, "amount_cents": 1}}}, nil, http.StatusUnprocessableEntity)
	assertFieldError(t, body, "applications.0.invoice_id")
	if !strings.Contains(string(body), "Invoice does not belong to the same customer.") {
		t.Fatalf("receipt of another customer's invoice: %s", body)
	}
	refuse(documents[0], "lines.0.unit_price_cents", nil, map[string]any{"unit_price_cents": "2/1"})
	a.request(http.MethodPost, "/api/v1/deposits", key, "", `{"bank_account_id":1000,"deposit_date":"2026-05-03","post":false,"lines":[{"account_id":4000,"contact_id":501,"amount_cents":100}]}`, http.StatusCreated)
	assertFieldError(t, a.request(http.MethodPost, "/api/v1/deposits", key, "",
		`{"bank_account_id":1000,"deposit_date":"2026-05-03","post":false,"lines":[{"account_id":4000,"contact_id":704,"amount_cents":100}]}`, http.StatusUnprocessableEntity).Body.Bytes(), "lines.0.contact_id")
	a.request(http.MethodPost, "/api/v1/invoices", key, "", `[]`, http.StatusUnprocessableEntity)
	a.request(http.MethodPost, "/api/v1/invoices", key, "", `"text"`, http.StatusUnprocessableEntity)
}

func TestUpdatesIgnoreWhatOnlyACreateMaySet(t *testing.T) {
	a := newAPITest(t)
	key := a.issue(a.path, a.token, `["*"]`).Plaintext
	a.bankRecAccount(a.company.Id, 1000, "1000", "Checking", "asset", "bank", "debit", "")
	a.bankRecAccount(a.company.Id, 1010, "1010", "Savings", "asset", "bank", "debit", "")
	a.save(ledger.CollectionContacts, map[string]any{"public_id": 801, "company": a.company.Id, "display_name": "Employee", "is_employee": true, "is_active": true})
	update := func(path, field string, created, updated string, want any) {
		t.Helper()
		doc := readData[map[string]any](t, a.request(http.MethodPost, "/api/v1/"+path, key, "", created, http.StatusCreated))
		got := readData[map[string]any](t, a.request(http.MethodPatch, "/api/v1/"+path+"/"+itoa(int64(doc["id"].(float64))), key, "", updated, http.StatusOK))
		if got[field] != want {
			t.Fatalf("%s update left %s = %v, want %v", path, field, got[field], want)
		}
	}
	transfer := transferBody(1000, 1010, 500, 500, false)
	update("transfers", "status", transfer, strings.Replace(transfer, `"post":false`, `"post":"ignored"`, 1), "draft")
	payment := `{"post":false,"payment_type":"reimbursement","payment_no":"PAY-KEEP","contact_id":801,"payment_date":"2026-05-03","paid_from_account_id":1000,"amount_cents":100}`
	update("bill-payments", "payment_type", payment, strings.Replace(payment, `"payment_type":"reimbursement",`, "", 1), "reimbursement")
}

// Issuing a key stays strict: a misspelled field must not be ignored.
func TestIssuingAKeyRefusesUnknownFields(t *testing.T) {
	a := newAPITest(t)
	a.confirmPassword(a.token)
	a.request(http.MethodPost, a.path, a.token, "", `{"label":"Strict","abilities":["invoices:read"],"abilites":["*"]}`, http.StatusUnprocessableEntity)
	a.request(http.MethodPost, a.path, a.token, "", `{"label":"Strict","abilities":["invoices:read"]}`, http.StatusCreated)
}
