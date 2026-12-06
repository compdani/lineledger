package apiv1

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/compdani/lineledger/internal/ledger"
)

func TestInvoiceAndBillQuantityMatchesLaravel(t *testing.T) {
	a := newAPITest(t)
	key := a.issue(a.path, a.token, `["*"]`).Plaintext
	customer := setupInvoiceBooks(t, a)
	a.bankRecAccount(a.company.Id, 6000, "6000", "Supplies", "expense", "expense", "debit", "")
	a.save(ledger.CollectionContacts, map[string]any{
		"public_id": 701, "company": a.company.Id, "display_name": "Vendor", "is_vendor": true, "is_active": true,
	})
	for _, tc := range []struct {
		resource, body string
		subtotal       int64
	}{
		{"invoices", invoiceBody("INV-QTY", customer.GetInt("public_id"), false), 30865},
		{"bills", billBody(701, 6000, false), 12346},
	} {
		t.Run(tc.resource, func(t *testing.T) {
			path := "/api/v1/" + tc.resource
			for _, rejected := range []struct{ qty, message string }{
				{`"0"`, "must be greater than 0."},
				{`-0.25`, "must be greater than 0."},
				{`"1000000.00001"`, "must not be greater than 1000000."},
				{`false`, "must be a number."},
			} {
				body := strings.Replace(tc.body, `"quantity":"1"`, `"quantity":`+rejected.qty, 1)
				errs := readValidation(t, a.request(http.MethodPost, path, key, "", body, http.StatusUnprocessableEntity))
				values := errs["lines.0.quantity"]
				if len(values) != 1 || values[0] != "The lines.0.quantity field "+rejected.message {
					t.Fatalf("quantity %s errors: %v", rejected.qty, errs)
				}
			}
			create := strings.Replace(tc.body, `"quantity":"1"`, `"quantity":1.23456`, 1)
			doc := readData[quantityDocument](t, a.request(http.MethodPost, path, key, "", create, http.StatusCreated))
			if doc.Lines[0].Quantity != "1.2346" || doc.Subtotal != tc.subtotal {
				t.Fatalf("rounded quantity = %q and subtotal = %d", doc.Lines[0].Quantity, doc.Subtotal)
			}
			update := strings.Replace(tc.body, `"quantity":"1"`, `"quantity":"1000000"`, 1)
			doc = readData[quantityDocument](t, a.request(http.MethodPatch, path+"/"+itoa(doc.ID), key, "", update, http.StatusOK))
			if doc.Lines[0].Quantity != "1000000.0000" {
				t.Fatalf("quantity at upper bound = %q", doc.Lines[0].Quantity)
			}
		})
	}
}

type quantityDocument struct {
	ID       int64 `json:"id"`
	Subtotal int64 `json:"subtotal_cents"`
	Lines    []struct {
		Quantity string `json:"quantity"`
	} `json:"lines"`
}

func TestSalesDocumentsRequireAccountWithItem(t *testing.T) {
	a := newAPITest(t)
	key := a.issue(a.path, a.token, `["*"]`).Plaintext
	customer := setupInvoiceBooks(t, a)
	income := bankingRecord(t, a, ledger.CollectionAccounts, 4000)
	a.save(ledger.CollectionItems, map[string]any{
		"company": a.company.Id, "public_id": 321, "name": "Service",
		"type": "service", "income_account": income.Id, "is_active": true, "default_price_cents": 5000,
	})
	for _, tc := range []struct{ resource, body string }{
		{"invoices", invoiceBody("INV-ITEM", customer.GetInt("public_id"), false)},
		{"credit-memos", creditMemoBody("CM-ITEM", customer.GetInt("public_id"), false)},
	} {
		t.Run(tc.resource, func(t *testing.T) {
			path := "/api/v1/" + tc.resource
			body := strings.Replace(tc.body, `"account_id":4000`, `"item_id":321`, 1)
			errs := readValidation(t, a.request(http.MethodPost, path, key, "", body, http.StatusUnprocessableEntity))
			if len(errs["lines.0.account_id"]) != 1 {
				t.Fatalf("missing account validation: %v", errs)
			}
			body = strings.Replace(body, `"item_id":321`, `"account_id":4000,"item_id":321`, 1)
			a.request(http.MethodPost, path, key, "", body, http.StatusCreated)
			missingPrice := strings.Replace(body, `,"unit_price_cents":25000`, "", 1)
			refusal := a.request(http.MethodPost, path, key, "", missingPrice, http.StatusUnprocessableEntity)
			assertFieldError(t, refusal.Body.Bytes(), "lines.0.unit_price_cents")

			freeLine := `,{"account_id":4000,"item_id":321,"quantity":1,"unit_price_cents":0}`
			free := readData[map[string]any](t, a.request(http.MethodPost, path, key, "",
				strings.Replace(strings.Replace(body, "-ITEM", "-FREE", 1), `25000}]}`, `25000}`+freeLine+`]}`, 1), http.StatusCreated))
			if got := free["lines"].([]any)[1].(map[string]any)["unit_price_cents"]; got != float64(0) {
				t.Fatalf("explicit zero price was replaced by the catalog default: %v", got)
			}
		})
	}
}

func TestInvoiceValidationNamesCompanyScopedReferences(t *testing.T) {
	a := newAPITest(t)
	key := a.issue(a.path, a.token, `["invoices:write"]`).Plaintext
	customer := setupInvoiceBooks(t, a)
	other := a.createCompany("other")
	a.save(ledger.CollectionContacts, map[string]any{
		"company": other.Id, "public_id": 601, "display_name": "Other customer",
		"is_customer": true, "is_active": true,
	})
	a.bankRecAccount(other.Id, 6000, "4000", "Other sales", "income", "income", "credit", "")
	path := "/api/v1/invoices"
	valid := invoiceBody("INV-REFERENCES", customer.GetInt("public_id"), false)
	foreignContact := strings.Replace(valid, `"contact_id":501`, `"contact_id":601`, 1)
	foreignBoth := strings.Replace(foreignContact, `"account_id":4000`, `"account_id":6000`, 1)
	for _, tc := range []struct {
		body, message string
		fields        []string
	}{
		{foreignContact, "The selected contact id is invalid.", []string{"contact_id"}},
		{foreignBoth, "The selected contact id is invalid. (and 1 more error)", []string{"contact_id", "lines.0.account_id"}},
	} {
		response := a.request(http.MethodPost, path, key, "", tc.body, http.StatusUnprocessableEntity)
		var payload struct {
			Message string              `json:"message"`
			Errors  map[string][]string `json:"errors"`
		}
		if err := json.Unmarshal(response.Body.Bytes(), &payload); err != nil {
			t.Fatal(err)
		}
		if payload.Message != tc.message || len(payload.Errors) != len(tc.fields) {
			t.Fatalf("unexpected validation envelope: %+v", payload)
		}
		for _, field := range tc.fields {
			if len(payload.Errors[field]) != 1 {
				t.Fatalf("missing %s validation: %+v", field, payload)
			}
		}
	}
	a.request(http.MethodPost, path, key, "", valid, http.StatusCreated)
}
