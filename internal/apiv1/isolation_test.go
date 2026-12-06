package apiv1

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
)

const isolationMissingID = 999999

func shiftedGoldenChart() goldenChart {
	chart := defaultGoldenChart()
	chart.customer += 100000
	chart.vendor += 100000
	chart.employee += 100000
	chart.taxCode += 100000
	chart.agency += 100000
	chart.term += 100000
	chart.method += 100000
	chart.ar += 100000
	chart.ap += 100000
	chart.taxPayable += 100000
	chart.bank += 100000
	chart.savings += 100000
	chart.undeposited += 100000
	chart.reconcile += 100000
	chart.equity += 100000
	chart.income += 100000
	chart.expense += 100000
	chart.cogs += 100000
	chart.inventory += 100000
	chart.equipment += 100000
	chart.accumulated += 100000
	chart.depreciation += 100000
	return chart
}

func isolationRequest(t *testing.T, a *apiTest, key, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Content-Type", "application/json")
	res := httptest.NewRecorder()
	newV1Mux(t, a).ServeHTTP(res, req)
	return res
}

func isolationID(t *testing.T, a *apiTest, key, path, body string) int64 {
	t.Helper()
	res := isolationRequest(t, a, key, http.MethodPost, path, body)
	if res.Code != http.StatusCreated {
		t.Fatalf("seed POST %s = %d: %s", path, res.Code, res.Body.String())
	}
	decoded := decodeGoldenObject(t, "seed "+path, res.Body.Bytes())
	data, _ := decoded["data"].(map[string]any)
	id, ok := data["id"].(json.Number)
	if !ok {
		t.Fatalf("seed %s has no id: %s", path, res.Body.String())
	}
	value, err := id.Int64()
	if err != nil {
		t.Fatal(err)
	}
	return value
}

// seedIsolationCompany creates the minimum chart and one draft document per
// resource for a second company. Every public id is distinct from company A's.
func seedIsolationCompany(t *testing.T, a *apiTest, chart goldenChart, key string) map[string]int64 {
	t.Helper()
	ids := map[string]int64{
		"accounts":        chart.income,
		"customers":       chart.customer,
		"vendors":         chart.vendor,
		"employees":       chart.employee,
		"payment-terms":   chart.term,
		"payment-methods": chart.method,
		"tax-agencies":    chart.agency,
		"tax-codes":       chart.taxCode,
	}

	category := isolationID(t, a, key, "/api/v1/asset-categories",
		fmt.Sprintf(`{"name":"Foreign Vehicles","default_asset_account_id":%d}`, chart.equipment))
	ids["asset-categories"] = category
	ids["assets"] = isolationID(t, a, key, "/api/v1/assets",
		fmt.Sprintf(`{"name":"Foreign van","asset_category_id":%d,"asset_account_id":%d,"acquired_date":"2026-01-15","cost_cents":1000}`, category, chart.equipment))
	ids["items"] = isolationID(t, a, key, "/api/v1/items",
		fmt.Sprintf(`{"name":"Foreign widget","income_account_id":%d,"track_inventory":true,"inventory_asset_account_id":%d,"cogs_account_id":%d}`, chart.income, chart.inventory, chart.cogs))
	ids["invoices"] = isolationID(t, a, key, "/api/v1/invoices",
		fmt.Sprintf(`{"post":false,"contact_id":%d,"invoice_date":"2026-05-01","due_date":"2026-05-31","lines":[{"account_id":%d,"quantity":"1","unit_price_cents":1000}]}`, chart.customer, chart.income))
	ids["receipts"] = isolationID(t, a, key, "/api/v1/receipts",
		fmt.Sprintf(`{"post":false,"contact_id":%d,"receipt_date":"2026-05-02","deposit_to_account_id":%d,"amount_cents":1000}`, chart.customer, chart.bank))
	ids["credit-memos"] = isolationID(t, a, key, "/api/v1/credit-memos",
		fmt.Sprintf(`{"post":false,"contact_id":%d,"credit_memo_date":"2026-05-01","lines":[{"account_id":%d,"quantity":"1","unit_price_cents":500}]}`, chart.customer, chart.income))
	ids["sales-orders"] = isolationID(t, a, key, "/api/v1/sales-orders",
		fmt.Sprintf(`{"contact_id":%d,"order_date":"2026-05-01","lines":[{"account_id":%d,"quantity":"1","unit_price_cents":1000}]}`, chart.customer, chart.income))
	bill := isolationID(t, a, key, "/api/v1/bills",
		fmt.Sprintf(`{"post":true,"contact_id":%d,"bill_date":"2026-05-01","lines":[{"account_id":%d,"quantity":"1","unit_price_cents":1000}]}`, chart.vendor, chart.expense))
	ids["bills"] = bill
	ids["bill-payments"] = isolationID(t, a, key, "/api/v1/bill-payments",
		fmt.Sprintf(`{"post":false,"contact_id":%d,"payment_date":"2026-05-03","paid_from_account_id":%d,"amount_cents":400,"applications":[{"bill_id":%d,"amount_cents":400}]}`, chart.vendor, chart.bank, bill))
	ids["cheques"] = isolationID(t, a, key, "/api/v1/cheques",
		fmt.Sprintf(`{"post":false,"bank_account_id":%d,"cheque_no":"F-CHQ","cheque_date":"2026-05-20","payee_contact_id":%d,"lines":[{"account_id":%d,"amount_cents":500}]}`, chart.bank, chart.vendor, chart.expense))
	ids["deposits"] = isolationID(t, a, key, "/api/v1/deposits",
		fmt.Sprintf(`{"post":false,"bank_account_id":%d,"deposit_date":"2026-05-20","lines":[{"account_id":%d,"amount_cents":500}]}`, chart.bank, chart.equity))
	ids["transfers"] = isolationID(t, a, key, "/api/v1/transfers",
		fmt.Sprintf(`{"post":false,"from_account_id":%d,"to_account_id":%d,"transfer_date":"2026-05-20","from_amount_cents":500,"to_amount_cents":500}`, chart.bank, chart.savings))
	ids["bank-reconciliations"] = isolationID(t, a, key, "/api/v1/bank-reconciliations",
		fmt.Sprintf(`{"account_id":%d,"statement_date":"2026-05-31","ending_balance_cents":0}`, chart.reconcile))
	ids["journal-entries"] = isolationID(t, a, key, "/api/v1/journal-entries",
		fmt.Sprintf(`{"post":false,"entry_date":"2026-05-20","lines":[{"account_id":%d,"debit_cents":500,"credit_cents":0},{"account_id":%d,"debit_cents":0,"credit_cents":500}]}`, chart.expense, chart.bank))
	ids["tax-returns"] = isolationID(t, a, key, "/api/v1/tax-returns",
		fmt.Sprintf(`{"tax_agency_id":%d,"period_start":"2026-01-01","period_end":"2026-03-31"}`, chart.agency))
	if filed := isolationRequest(t, a, key, http.MethodPost,
		fmt.Sprintf("/api/v1/tax-returns/%d/file", ids["tax-returns"]), "{}"); filed.Code != http.StatusOK {
		t.Fatalf("seed file tax return = %d: %s", filed.Code, filed.Body.String())
	}
	ids["tax-return-payments"] = isolationID(t, a, key, "/api/v1/tax-return-payments",
		fmt.Sprintf(`{"post":false,"tax_return_id":%d,"payment_date":"2026-06-03","direction":"outgoing","bank_account_id":%d,"net_amount_cents":10}`, ids["tax-returns"], chart.bank))
	ids["stock-adjustments"] = isolationID(t, a, key, "/api/v1/stock-adjustments",
		fmt.Sprintf(`{"post":false,"adjustment_date":"2026-05-05","reason":"recount","lines":[{"item_id":%d,"qty_change":"1","unit_cost_cents":100}]}`, ids["items"]))
	return ids
}

func TestV1ForeignIDsAnswerExactlyLikeMissingIDs(t *testing.T) {
	a := newAPITest(t)
	seedGoldenChart(t, a, a.company, defaultGoldenChart())
	keyA := a.issue(a.path, a.token, `["*"]`).Plaintext

	other := a.createCompany("foreign")
	_, otherToken := a.createMember(other.Id, "foreign-owner", auth.RoleOwner, access.New())
	keyB := a.issue("/api/lineledger/companies/foreign/api-keys", otherToken, `["*"]`).Plaintext
	chartB := shiftedGoldenChart()
	seedGoldenChart(t, a, other, chartB)
	foreignIDs := seedIsolationCompany(t, a, chartB, keyB)

	if foreignIDs["invoices"] == 0 || len(foreignIDs) < 20 {
		t.Fatalf("foreign fixture is incomplete: %v", foreignIDs)
	}

	type pathProbe struct {
		resource string
		path     string
		actions  []string
	}
	pathProbes := []pathProbe{
		{"accounts", "/api/v1/accounts", nil},
		{"asset-categories", "/api/v1/asset-categories", nil},
		{"assets", "/api/v1/assets", nil},
		{"bank-reconciliations", "/api/v1/bank-reconciliations", []string{"complete"}},
		{"bill-payments", "/api/v1/bill-payments", []string{"post"}},
		{"bills", "/api/v1/bills", []string{"post"}},
		{"cheques", "/api/v1/cheques", []string{"post"}},
		{"customers", "/api/v1/customers", nil},
		{"credit-memos", "/api/v1/credit-memos", []string{"post", "refund"}},
		{"deposits", "/api/v1/deposits", []string{"post"}},
		{"employees", "/api/v1/employees", nil},
		{"invoices", "/api/v1/invoices", []string{"post", "refund"}},
		{"items", "/api/v1/items", nil},
		{"journal-entries", "/api/v1/journal-entries", []string{"post"}},
		{"payment-methods", "/api/v1/payment-methods", nil},
		{"payment-terms", "/api/v1/payment-terms", nil},
		{"receipts", "/api/v1/receipts", []string{"post"}},
		{"sales-orders", "/api/v1/sales-orders", []string{"fulfill", "cancel"}},
		{"stock-adjustments", "/api/v1/stock-adjustments", []string{"post"}},
		{"tax-agencies", "/api/v1/tax-agencies", nil},
		{"tax-codes", "/api/v1/tax-codes", nil},
		{"tax-returns", "/api/v1/tax-returns", []string{"file", "void"}},
		{"tax-return-payments", "/api/v1/tax-return-payments", []string{"post"}},
		{"transfers", "/api/v1/transfers", []string{"post"}},
		{"vendors", "/api/v1/vendors", nil},
	}

	compare := func(label, method, foreignPath, missingPath, body string) {
		t.Helper()
		foreign := isolationRequest(t, a, keyA, method, foreignPath, body)
		missing := isolationRequest(t, a, keyA, method, missingPath, body)
		if foreign.Code != missing.Code || foreign.Body.String() != missing.Body.String() {
			t.Fatalf("%s: foreign id answered %d %s; missing id answered %d %s",
				label, foreign.Code, foreign.Body.String(), missing.Code, missing.Body.String())
		}
		if foreign.Code != http.StatusNotFound || foreign.Body.String() != `{"message":"Resource not found."}` {
			t.Fatalf("%s: expected the uniform missing-resource response, got %d %s", label, foreign.Code, foreign.Body.String())
		}
	}

	for _, probe := range pathProbes {
		foreignID := foreignIDs[probe.resource]
		if foreignID == 0 {
			t.Fatalf("%s: no foreign fixture id", probe.resource)
		}
		foreignBase := fmt.Sprintf("%s/%d", probe.path, foreignID)
		missingBase := fmt.Sprintf("%s/%d", probe.path, isolationMissingID)
		compare(probe.resource+".show", http.MethodGet, foreignBase, missingBase, "")
		compare(probe.resource+".update", http.MethodPatch, foreignBase, missingBase, `{}`)
		compare(probe.resource+".put", http.MethodPut, foreignBase, missingBase, `{}`)
		compare(probe.resource+".destroy", http.MethodDelete, foreignBase, missingBase, "")
		for _, action := range probe.actions {
			compare(probe.resource+"."+action, http.MethodPost, foreignBase+"/"+action, missingBase+"/"+action, `{}`)
		}
	}

	// A foreign list never contains another company's rows, even when a filter
	// or search names their public ids or values.
	for resource, foreignID := range foreignIDs {
		path := "/api/v1/" + resource
		res := isolationRequest(t, a, keyA, http.MethodGet, path+"?search="+fmt.Sprint(foreignID), "")
		if res.Code != http.StatusOK {
			t.Fatalf("%s list = %d: %s", resource, res.Code, res.Body.String())
		}
		if strings.Contains(res.Body.String(), fmt.Sprintf(`"id":%d`, foreignID)) {
			t.Fatalf("%s list leaked the foreign row: %s", resource, res.Body.String())
		}
	}
	// The one relation filter v1 exposes compares a foreign id exactly like a
	// nonexistent one.
	foreign := isolationRequest(t, a, keyA, http.MethodGet,
		fmt.Sprintf("/api/v1/bank-reconciliations?account_id=%d", chartB.reconcile), "")
	missing := isolationRequest(t, a, keyA, http.MethodGet,
		fmt.Sprintf("/api/v1/bank-reconciliations?account_id=%d", isolationMissingID), "")
	if foreign.Code != missing.Code {
		t.Fatalf("account_id filter status differs: foreign %d, missing %d", foreign.Code, missing.Code)
	}
	foreignRows := decodeGoldenObject(t, "filter foreign", foreign.Body.Bytes())["data"]
	missingRows := decodeGoldenObject(t, "filter missing", missing.Body.Bytes())["data"]
	if fmt.Sprint(foreignRows) != fmt.Sprint(missingRows) {
		t.Fatalf("account_id filter data differs: foreign %v, missing %v", foreignRows, missingRows)
	}
	if strings.Contains(foreign.Body.String(), fmt.Sprintf(`"id":%d`, foreignIDs["bank-reconciliations"])) {
		t.Fatalf("account_id filter leaked a foreign reconciliation: %s", foreign.Body.String())
	}
}

// TestV1BodyIDsAnswerExactlyLikeMissingIDs replaces each relation id a request
// body can carry with a foreign company id and with an id that does not exist,
// and requires the two responses to be byte-identical. The body is otherwise
// valid, so only the relation differs.
func TestV1BodyIDsAnswerExactlyLikeMissingIDs(t *testing.T) {
	a := newAPITest(t)
	chart := seedGoldenChart(t, a, a.company, defaultGoldenChart())
	key := a.issue(a.path, a.token, `["*"]`).Plaintext

	other := a.createCompany("foreign")
	_, otherToken := a.createMember(other.Id, "foreign-owner", auth.RoleOwner, access.New())
	keyB := a.issue("/api/lineledger/companies/foreign/api-keys", otherToken, `["*"]`).Plaintext
	chartB := shiftedGoldenChart()
	seedGoldenChart(t, a, other, chartB)
	foreignIDs := seedIsolationCompany(t, a, chartB, keyB)

	// Company A references used as the control values.
	returnCreated := isolationID(t, a, key, "/api/v1/tax-returns", fmt.Sprintf(
		`{"tax_agency_id":%d,"period_start":"2026-01-01","period_end":"2026-03-31"}`, chart.agency))
	if filed := isolationRequest(t, a, key, http.MethodPost,
		fmt.Sprintf("/api/v1/tax-returns/%d/file", returnCreated), "{}"); filed.Code != http.StatusOK {
		t.Fatalf("file control return = %d: %s", filed.Code, filed.Body.String())
	}

	type bodyProbe struct {
		label   string
		method  string
		path    string
		body    func(id int64) string
		foreign int64
	}
	probes := []bodyProbe{
		{"accounts.parent_id", http.MethodPost, "/api/v1/accounts", func(id int64) string {
			return fmt.Sprintf(`{"code":"7801","name":"Child","subtype":"income","parent_id":%d}`, id)
		}, chartB.income},
		{"accounts.default_tax_code_id", http.MethodPost, "/api/v1/accounts", func(id int64) string {
			return fmt.Sprintf(`{"code":"7802","name":"Tagged","subtype":"income","default_tax_code_id":%d}`, id)
		}, chartB.taxCode},
		{"asset-categories.default_asset_account_id", http.MethodPost, "/api/v1/asset-categories", func(id int64) string {
			return fmt.Sprintf(`{"name":"Category","default_asset_account_id":%d}`, id)
		}, chartB.equipment},
		{"assets.asset_account_id", http.MethodPost, "/api/v1/assets", func(id int64) string {
			return fmt.Sprintf(`{"name":"Van","asset_account_id":%d,"acquired_date":"2026-01-15","cost_cents":100}`, id)
		}, chartB.equipment},
		{"assets.asset_category_id", http.MethodPost, "/api/v1/assets", func(id int64) string {
			return fmt.Sprintf(`{"name":"Van","asset_account_id":%d,"asset_category_id":%d,"acquired_date":"2026-01-15","cost_cents":100}`, chart.equipment, id)
		}, foreignIDs["asset-categories"]},
		{"assets.accumulated_depreciation_account_id", http.MethodPost, "/api/v1/assets", func(id int64) string {
			return fmt.Sprintf(`{"name":"Van","asset_account_id":%d,"accumulated_depreciation_account_id":%d,"acquired_date":"2026-01-15","cost_cents":100}`, chart.equipment, id)
		}, chartB.accumulated},
		{"items.expense_account_id", http.MethodPost, "/api/v1/items", func(id int64) string {
			return fmt.Sprintf(`{"name":"Probe item","income_account_id":%d,"expense_account_id":%d}`, chart.income, id)
		}, chartB.expense},
		{"items.inventory_asset_account_id", http.MethodPost, "/api/v1/items", func(id int64) string {
			return fmt.Sprintf(`{"name":"Probe item","income_account_id":%d,"track_inventory":true,"inventory_asset_account_id":%d,"cogs_account_id":%d}`, chart.income, id, chart.cogs)
		}, chartB.inventory},
		{"items.income_account_id", http.MethodPost, "/api/v1/items", func(id int64) string {
			return fmt.Sprintf(`{"name":"Probe item","income_account_id":%d}`, id)
		}, chartB.income},
		{"items.default_tax_code_id", http.MethodPost, "/api/v1/items", func(id int64) string {
			return fmt.Sprintf(`{"name":"Probe item","income_account_id":%d,"default_tax_code_id":%d}`, chart.income, id)
		}, chartB.taxCode},
		{"customers.default_terms_id", http.MethodPost, "/api/v1/customers", func(id int64) string {
			return fmt.Sprintf(`{"display_name":"Probe","default_terms_id":%d}`, id)
		}, chartB.term},
		{"vendors.default_tax_code_id", http.MethodPost, "/api/v1/vendors", func(id int64) string {
			return fmt.Sprintf(`{"display_name":"Probe","default_tax_code_id":%d}`, id)
		}, chartB.taxCode},
		{"employees.default_income_account_id", http.MethodPost, "/api/v1/employees", func(id int64) string {
			return fmt.Sprintf(`{"display_name":"Probe","default_income_account_id":%d}`, id)
		}, chartB.income},
		{"invoices.contact_id", http.MethodPost, "/api/v1/invoices", func(id int64) string {
			return fmt.Sprintf(`{"contact_id":%d,"invoice_date":"2026-05-01","lines":[{"account_id":%d,"quantity":"1","unit_price_cents":1000}]}`, id, chart.income)
		}, chartB.customer},
		{"invoices.lines.account_id", http.MethodPost, "/api/v1/invoices", func(id int64) string {
			return fmt.Sprintf(`{"contact_id":%d,"invoice_date":"2026-05-01","lines":[{"account_id":%d,"quantity":"1","unit_price_cents":1000}]}`, chart.customer, id)
		}, chartB.income},
		{"invoices.sales_rep_id", http.MethodPost, "/api/v1/invoices", func(id int64) string {
			return fmt.Sprintf(`{"contact_id":%d,"invoice_date":"2026-05-01","sales_rep_id":%d,"lines":[{"account_id":%d,"quantity":"1","unit_price_cents":1000}]}`, chart.customer, id, chart.income)
		}, chartB.employee},
		{"receipts.contact_id", http.MethodPost, "/api/v1/receipts", func(id int64) string {
			return fmt.Sprintf(`{"contact_id":%d,"receipt_date":"2026-05-02","deposit_to_account_id":%d,"amount_cents":100}`, id, chart.bank)
		}, chartB.customer},
		{"receipts.deposit_to_account_id", http.MethodPost, "/api/v1/receipts", func(id int64) string {
			return fmt.Sprintf(`{"contact_id":%d,"receipt_date":"2026-05-02","deposit_to_account_id":%d,"amount_cents":100}`, chart.customer, id)
		}, chartB.bank},
		{"receipts.applications.invoice_id", http.MethodPost, "/api/v1/receipts", func(id int64) string {
			return fmt.Sprintf(`{"contact_id":%d,"receipt_date":"2026-05-02","deposit_to_account_id":%d,"amount_cents":100,"applications":[{"invoice_id":%d,"amount_cents":10}]}`, chart.customer, chart.bank, id)
		}, foreignIDs["invoices"]},
		{"credit-memos.contact_id", http.MethodPost, "/api/v1/credit-memos", func(id int64) string {
			return fmt.Sprintf(`{"contact_id":%d,"credit_memo_date":"2026-05-01","lines":[{"account_id":%d,"quantity":"1","unit_price_cents":100}]}`, id, chart.income)
		}, chartB.customer},
		{"credit-memos.lines.tax_code_id", http.MethodPost, "/api/v1/credit-memos", func(id int64) string {
			return fmt.Sprintf(`{"contact_id":%d,"credit_memo_date":"2026-05-01","lines":[{"account_id":%d,"quantity":"1","unit_price_cents":100,"tax_code_id":%d}]}`, chart.customer, chart.income, id)
		}, chartB.taxCode},
		{"sales-orders.contact_id", http.MethodPost, "/api/v1/sales-orders", func(id int64) string {
			return fmt.Sprintf(`{"contact_id":%d,"order_date":"2026-05-01","lines":[{"account_id":%d,"quantity":"1","unit_price_cents":100}]}`, id, chart.income)
		}, chartB.customer},
		{"sales-orders.terms_id", http.MethodPost, "/api/v1/sales-orders", func(id int64) string {
			return fmt.Sprintf(`{"contact_id":%d,"order_date":"2026-05-01","terms_id":%d,"lines":[{"account_id":%d,"quantity":"1","unit_price_cents":100}]}`, chart.customer, id, chart.income)
		}, chartB.term},
		{"bills.contact_id", http.MethodPost, "/api/v1/bills", func(id int64) string {
			return fmt.Sprintf(`{"contact_id":%d,"bill_date":"2026-05-01","lines":[{"account_id":%d,"quantity":"1","unit_price_cents":100}]}`, id, chart.expense)
		}, chartB.vendor},
		{"bills.lines.account_id", http.MethodPost, "/api/v1/bills", func(id int64) string {
			return fmt.Sprintf(`{"contact_id":%d,"bill_date":"2026-05-01","lines":[{"account_id":%d,"quantity":"1","unit_price_cents":100}]}`, chart.vendor, id)
		}, chartB.expense},
		{"bills.lines.tax_code_id", http.MethodPost, "/api/v1/bills", func(id int64) string {
			return fmt.Sprintf(`{"contact_id":%d,"bill_date":"2026-05-01","lines":[{"account_id":%d,"quantity":"1","unit_price_cents":100,"tax_code_id":%d}]}`, chart.vendor, chart.expense, id)
		}, chartB.taxCode},
		{"bill-payments.contact_id", http.MethodPost, "/api/v1/bill-payments", func(id int64) string {
			return fmt.Sprintf(`{"contact_id":%d,"payment_date":"2026-05-03","paid_from_account_id":%d,"amount_cents":100}`, id, chart.bank)
		}, chartB.vendor},
		{"bill-payments.applications.bill_id", http.MethodPost, "/api/v1/bill-payments", func(id int64) string {
			return fmt.Sprintf(`{"contact_id":%d,"payment_date":"2026-05-03","paid_from_account_id":%d,"amount_cents":100,"applications":[{"bill_id":%d,"amount_cents":10}]}`, chart.vendor, chart.bank, id)
		}, foreignIDs["bills"]},
		{"bill-payments.payment_method_id", http.MethodPost, "/api/v1/bill-payments", func(id int64) string {
			return fmt.Sprintf(`{"contact_id":%d,"payment_date":"2026-05-03","paid_from_account_id":%d,"payment_method_id":%d,"amount_cents":100}`, chart.vendor, chart.bank, id)
		}, chartB.method},
		{"receipts.payment_method_id", http.MethodPost, "/api/v1/receipts", func(id int64) string {
			return fmt.Sprintf(`{"contact_id":%d,"receipt_date":"2026-05-02","deposit_to_account_id":%d,"payment_method_id":%d,"amount_cents":100}`, chart.customer, chart.bank, id)
		}, chartB.method},
		{"cheques.bank_account_id", http.MethodPost, "/api/v1/cheques", func(id int64) string {
			return fmt.Sprintf(`{"bank_account_id":%d,"cheque_no":"C","cheque_date":"2026-05-20","payee_contact_id":%d,"lines":[{"account_id":%d,"amount_cents":10}]}`, id, chart.vendor, chart.expense)
		}, chartB.bank},
		{"cheques.lines.contact_id", http.MethodPost, "/api/v1/cheques", func(id int64) string {
			return fmt.Sprintf(`{"bank_account_id":%d,"cheque_no":"C","cheque_date":"2026-05-20","payee_contact_id":%d,"lines":[{"account_id":%d,"contact_id":%d,"amount_cents":10}]}`, chart.bank, chart.vendor, chart.expense, id)
		}, chartB.vendor},
		{"cheques.lines.tax_code_id", http.MethodPost, "/api/v1/cheques", func(id int64) string {
			return fmt.Sprintf(`{"bank_account_id":%d,"cheque_no":"C","cheque_date":"2026-05-20","payee_contact_id":%d,"lines":[{"account_id":%d,"amount_cents":10,"tax_code_id":%d}]}`, chart.bank, chart.vendor, chart.expense, id)
		}, chartB.taxCode},
		{"deposits.bank_account_id", http.MethodPost, "/api/v1/deposits", func(id int64) string {
			return fmt.Sprintf(`{"bank_account_id":%d,"deposit_date":"2026-05-20","lines":[{"account_id":%d,"amount_cents":10}]}`, id, chart.equity)
		}, chartB.bank},
		{"deposits.lines.account_id", http.MethodPost, "/api/v1/deposits", func(id int64) string {
			return fmt.Sprintf(`{"bank_account_id":%d,"deposit_date":"2026-05-20","lines":[{"account_id":%d,"amount_cents":10}]}`, chart.bank, id)
		}, chartB.expense},
		{"deposits.lines.customer_receipt_id", http.MethodPost, "/api/v1/deposits", func(id int64) string {
			return fmt.Sprintf(`{"bank_account_id":%d,"deposit_date":"2026-05-20","lines":[{"customer_receipt_id":%d}]}`, chart.bank, id)
		}, foreignIDs["receipts"]},
		{"transfers.from_account_id", http.MethodPost, "/api/v1/transfers", func(id int64) string {
			return fmt.Sprintf(`{"from_account_id":%d,"to_account_id":%d,"transfer_date":"2026-05-20","from_amount_cents":10,"to_amount_cents":10}`, id, chart.savings)
		}, chartB.bank},
		{"transfers.to_account_id", http.MethodPost, "/api/v1/transfers", func(id int64) string {
			return fmt.Sprintf(`{"from_account_id":%d,"to_account_id":%d,"transfer_date":"2026-05-20","from_amount_cents":10,"to_amount_cents":10}`, chart.bank, id)
		}, chartB.savings},
		{"bank-reconciliations.account_id", http.MethodPost, "/api/v1/bank-reconciliations", func(id int64) string {
			return fmt.Sprintf(`{"account_id":%d,"statement_date":"2026-05-31","ending_balance_cents":0}`, id)
		}, chartB.reconcile},
		{"bank-reconciliations.service_charge.account_id", http.MethodPost, "/api/v1/bank-reconciliations", func(id int64) string {
			return fmt.Sprintf(`{"account_id":%d,"statement_date":"2026-05-31","ending_balance_cents":0,"service_charge":{"cents":10,"account_id":%d}}`, chart.reconcile, id)
		}, chartB.expense},
		{"bank-reconciliations.interest_earned.account_id", http.MethodPost, "/api/v1/bank-reconciliations", func(id int64) string {
			return fmt.Sprintf(`{"account_id":%d,"statement_date":"2026-05-31","ending_balance_cents":0,"interest_earned":{"cents":10,"account_id":%d}}`, chart.reconcile, id)
		}, chartB.expense},
		{"journal-entries.lines.account_id", http.MethodPost, "/api/v1/journal-entries", func(id int64) string {
			return fmt.Sprintf(`{"entry_date":"2026-05-20","lines":[{"account_id":%d,"debit_cents":10,"credit_cents":0},{"account_id":%d,"debit_cents":0,"credit_cents":10}]}`, id, chart.bank)
		}, chartB.expense},
		{"journal-entries.lines.contact_id", http.MethodPost, "/api/v1/journal-entries", func(id int64) string {
			return fmt.Sprintf(`{"entry_date":"2026-05-20","lines":[{"account_id":%d,"contact_id":%d,"debit_cents":10,"credit_cents":0},{"account_id":%d,"debit_cents":0,"credit_cents":10}]}`, chart.expense, id, chart.bank)
		}, chartB.customer},
		{"journal-entries.lines.tax_code_id", http.MethodPost, "/api/v1/journal-entries", func(id int64) string {
			return fmt.Sprintf(`{"entry_date":"2026-05-20","lines":[{"account_id":%d,"tax_code_id":%d,"debit_cents":10,"credit_cents":0},{"account_id":%d,"debit_cents":0,"credit_cents":10}]}`, chart.expense, id, chart.bank)
		}, chartB.taxCode},
		{"tax-agencies.payable_account_id", http.MethodPost, "/api/v1/tax-agencies", func(id int64) string {
			return fmt.Sprintf(`{"name":"Probe","payable_account_id":%d}`, id)
		}, chartB.taxPayable},
		{"tax-codes.agency_id", http.MethodPost, "/api/v1/tax-codes", func(id int64) string {
			return fmt.Sprintf(`{"code":"PX","name":"Probe","rate_basis_points":100,"agency_id":%d}`, id)
		}, chartB.agency},
		{"tax-returns.tax_agency_id", http.MethodPost, "/api/v1/tax-returns", func(id int64) string {
			return fmt.Sprintf(`{"tax_agency_id":%d,"period_start":"2026-01-01","period_end":"2026-01-31"}`, id)
		}, chartB.agency},
		{"tax-return-payments.tax_return_id", http.MethodPost, "/api/v1/tax-return-payments", func(id int64) string {
			return fmt.Sprintf(`{"tax_return_id":%d,"payment_date":"2026-06-03","direction":"outgoing","bank_account_id":%d,"net_amount_cents":10}`, id, chart.bank)
		}, foreignIDs["tax-returns"]},
		{"tax-return-payments.bank_account_id", http.MethodPost, "/api/v1/tax-return-payments", func(id int64) string {
			return fmt.Sprintf(`{"tax_return_id":%d,"payment_date":"2026-06-03","direction":"outgoing","bank_account_id":%d,"net_amount_cents":10}`, returnCreated, id)
		}, chartB.bank},
		{"tax-return-payments.interest_account_id", http.MethodPost, "/api/v1/tax-return-payments", func(id int64) string {
			return fmt.Sprintf(`{"tax_return_id":%d,"payment_date":"2026-06-03","direction":"outgoing","bank_account_id":%d,"net_amount_cents":10,"interest_cents":5,"interest_account_id":%d}`, returnCreated, chart.bank, id)
		}, chartB.expense},
		{"invoices.terms_id", http.MethodPost, "/api/v1/invoices", func(id int64) string {
			return fmt.Sprintf(`{"contact_id":%d,"invoice_date":"2026-05-01","terms_id":%d,"lines":[{"account_id":%d,"quantity":"1","unit_price_cents":100}]}`, chart.customer, id, chart.income)
		}, chartB.term},
		{"stock-adjustments.lines.item_id", http.MethodPost, "/api/v1/stock-adjustments", func(id int64) string {
			return fmt.Sprintf(`{"adjustment_date":"2026-05-05","reason":"recount","lines":[{"item_id":%d,"qty_change":"1","unit_cost_cents":10}]}`, id)
		}, foreignIDs["items"]},
	}
	for _, probe := range probes {
		probe := probe
		t.Run(probe.label, func(t *testing.T) {
			foreign := isolationRequest(t, a, key, probe.method, probe.path, probe.body(probe.foreign))
			missing := isolationRequest(t, a, key, probe.method, probe.path, probe.body(isolationMissingID))
			// The ledger echoes the requested public id in "not found" details;
			// normalize that one number so the two responses must be otherwise
			// byte-identical (no existence oracle, no tenant detail).
			foreignBody := strings.ReplaceAll(foreign.Body.String(), fmt.Sprint(probe.foreign), "<id>")
			missingBody := strings.ReplaceAll(missing.Body.String(), fmt.Sprint(isolationMissingID), "<id>")
			var foreignDecoded, missingDecoded any
			if err := json.Unmarshal([]byte(foreignBody), &foreignDecoded); err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal([]byte(missingBody), &missingDecoded); err != nil {
				t.Fatal(err)
			}
			if foreign.Code != missing.Code || !reflect.DeepEqual(foreignDecoded, missingDecoded) {
				t.Fatalf("foreign %d answered %d %s; missing answered %d %s",
					probe.foreign, foreign.Code, foreign.Body.String(), missing.Code, missing.Body.String())
			}
			if foreign.Code < 400 {
				t.Fatalf("foreign relation %d was accepted (%d %s)", probe.foreign, foreign.Code, foreign.Body.String())
			}
		})
	}
}
