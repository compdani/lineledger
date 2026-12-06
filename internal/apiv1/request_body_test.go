package apiv1

import (
	"net/http"
	"strings"
	"testing"

	"ganigeorgiev.com/pocketbase/dbx"
)

func TestDocumentBodyIgnoresUnvalidatedFields(t *testing.T) {
	a := newAPITest(t)
	key := a.issue(a.path, a.token, `["invoices:write"]`).Plaintext
	customer := setupInvoiceBooks(t, a)
	other := a.createCompany("other")
	original := invoiceBody("INV-API", customer.GetInt("public_id"), false)
	body := strings.Replace(original, `{"post":false`, `{"post":false,"id":99999,"status":"posted","company":"`+other.Id+
		`","new_contact_name":"Injected contact","idempotency_key":"unchecked","write_back":true,"Future":{"nested":true}`, 1)
	body = strings.Replace(body, `"account_id":4000`, `"account_id":4000,"id":99999,"company":"`+other.Id+`","NewContactName":"Injected line contact"`, 1)
	doc := readData[invoiceResource](t, a.request(http.MethodPost, "/api/v1/invoices", key, "", body, http.StatusCreated))
	if doc.ID == 99999 || doc.Status != "draft" || doc.ContactID != customer.GetInt64("public_id") {
		t.Fatalf("unvalidated input influenced the document: %+v", doc)
	}
	for _, check := range []struct {
		collection string
		filter     dbx.HashExp
	}{
		{"invoices", dbx.HashExp{"company": other.Id}},
		{"contacts", dbx.HashExp{"company": a.company.Id, "display_name": "Injected contact"}},
		{"contacts", dbx.HashExp{"company": a.company.Id, "display_name": "Injected line contact"}},
	} {
		count, err := a.app.CountRecords(check.collection, check.filter)
		if err != nil || count != 0 {
			t.Fatalf("unvalidated input wrote to %s: count=%d error=%v", check.collection, count, err)
		}
	}
}

func TestDocumentBodyRejectsInvalidJSON(t *testing.T) {
	a := newAPITest(t)
	key := a.issue(a.path, a.token, `["invoices:write"]`).Plaintext
	customer := setupInvoiceBooks(t, a)
	valid := invoiceBody("INV-BOUNDARY", customer.GetInt("public_id"), false)
	for _, tc := range []struct{ name, body string }{
		{"duplicate", strings.Replace(valid, `"post":false`, `"post":true,"post":false`, 1)},
		{"duplicate escaped key", strings.Replace(valid, `"post":false`, `"post":true,"p\u006fst":false`, 1)},
		{"duplicate inside ignored field", strings.Replace(valid, `"post":false`, `"post":false,"unknown":{"key":1,"key":2}`, 1)},
		{"trailing object", valid + " {}"},
		{"wrong known field type", strings.Replace(valid, `"post":false`, `"post":"false"`, 1)},
		{"oversized", valid[:len(valid)-1] + `,"extra":"` + strings.Repeat("a", 1<<20) + `"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a.request(http.MethodPost, "/api/v1/invoices", key, "", tc.body, http.StatusUnprocessableEntity)
		})
	}
	count, err := a.app.CountRecords("invoices", dbx.HashExp{"company": a.company.Id})
	if err != nil || count != 0 {
		t.Fatalf("invalid body saved an invoice: count=%d error=%v", count, err)
	}
}
