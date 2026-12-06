package apiv1

import (
	"net/http"
	"strings"
	"testing"

	"github.com/compdani/lineledger/internal/ledger"
)

func TestBillUpdatePreservesReimbursementTypeAndContactRole(t *testing.T) {
	a := newAPITest(t)
	key := a.issue(a.path, a.token, `["bills:write"]`).Plaintext
	other := a.createCompany("other")
	a.bankRecAccount(a.company.Id, 6000, "6000", "Supplies", "expense", "expense", "debit", "")
	for _, c := range []struct {
		id, name, company, role string
	}{
		{"701", "Employee", a.company.Id, "is_employee"},
		{"702", "Vendor", a.company.Id, "is_vendor"},
		{"703", "Other employee", other.Id, "is_employee"},
	} {
		a.save(ledger.CollectionContacts, map[string]any{
			"public_id": c.id, "company": c.company, "display_name": c.name, c.role: true, "is_active": true,
		})
	}
	store := strings.Replace(billBody(701, 6000, false), `{"post":false`, `{"post":false,"bill_type":"reimbursement"`, 1)
	bill := readData[billResource](t, a.request(http.MethodPost, "/api/v1/bills", key, "", store, http.StatusCreated))
	path := "/api/v1/bills/" + itoa(bill.ID)

	for _, patch := range []string{billBody(701, 6000, false), strings.Replace(store, "reimbursement", "vendor", 1)} {
		updated := readData[billResource](t, a.request(http.MethodPatch, path, key, "", patch, http.StatusOK))
		if updated.BillType != "reimbursement" || updated.ContactID != 701 {
			t.Fatalf("PATCH changed the stored type or contact: %+v", updated)
		}
	}
	a.request(http.MethodPatch, path, key, "", billBody(702, 6000, false), http.StatusUnprocessableEntity)
	a.request(http.MethodPatch, path, key, "", billBody(703, 6000, false), http.StatusUnprocessableEntity)
	unchanged := readData[billResource](t, a.request(http.MethodGet, path, key, "", "", http.StatusOK))
	if unchanged.BillType != "reimbursement" || unchanged.ContactID != 701 {
		t.Fatalf("rejected PATCH changed the bill: %+v", unchanged)
	}
}

func TestDocumentUpdateIgnoresCreateOnlyFields(t *testing.T) {
	a := newAPITest(t)
	key := a.issue(a.path, a.token, `["*"]`).Plaintext
	customer := setupInvoiceBooks(t, a)
	a.bankRecAccount(a.company.Id, 6000, "6000", "Supplies", "expense", "expense", "debit", "")
	a.bankRecAccount(a.company.Id, 1000, "1000", "Checking", "asset", "bank", "debit", "")
	a.save(ledger.CollectionContacts, map[string]any{
		"public_id": 701, "company": a.company.Id, "display_name": "Vendor", "is_vendor": true, "is_active": true,
	})
	for _, tc := range []struct {
		resource, field, number, body string
	}{
		{"invoices", "invoice_no", "INV-API", invoiceBody("INV-API", customer.GetInt("public_id"), false)},
		{"credit-memos", "credit_memo_no", "CM-API", creditMemoBody("CM-API", customer.GetInt("public_id"), false)},
		{"bills", "bill_no", "BILL-API", billBody(701, 6000, false)},
		{"bill-payments", "payment_no", "PAY-API", `{"post":false,"payment_no":"PAY-API","contact_id":701,"payment_date":"2026-05-03","paid_from_account_id":1000,"amount_cents":4000,"memo":"Part"}`},
		{"receipts", "receipt_no", "RCPT-API", `{"post":false,"receipt_no":"RCPT-API","contact_id":501,"receipt_date":"2026-05-03","deposit_to_account_id":1000,"amount_cents":4000}`},
	} {
		t.Run(tc.resource, func(t *testing.T) {
			path := "/api/v1/" + tc.resource
			created := readData[map[string]any](t, a.request(http.MethodPost, path, key, "", tc.body, http.StatusCreated))
			path += "/" + itoa(int64(created["id"].(float64)))
			for _, edit := range []struct{ method, number string }{
				{http.MethodPatch, `"replacement"`}, {http.MethodPut, `{"unexpected":"type"}`},
			} {
				body := strings.Replace(tc.body, `"`+tc.number+`"`, edit.number, 1)
				body = strings.Replace(body, `"post":false`, `"post":"ignored"`, 1)
				body = strings.Replace(body, `"customer_po":"PO-100",`, "", 1)
				updated := readData[map[string]any](t, a.request(edit.method, path, key, "", body, http.StatusOK))
				if updated[tc.field] != tc.number || updated["status"] != "draft" || updated["customer_po"] != nil {
					t.Fatalf("edit wrote create-only fields: %v", updated)
				}
			}
		})
	}
}
