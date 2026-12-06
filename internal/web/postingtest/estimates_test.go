package postingtest

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/apis"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/ledger"
	"github.com/compdani/lineledger/internal/web"
	_ "github.com/compdani/lineledger/migrations"
)

// TestEstimateStaffRoutes mirrors tests/Feature/Sales/EstimateTest.php,
// EstimateConversionTest.php, and ConvertEstimateToSalesOrderTest.php through
// the staff HTTP surface: list, show, create, edit, accept, reject, convert to
// a draft invoice or sales order, and soft delete.
func TestEstimateStaffRoutes(t *testing.T) {
	app := core.NewBaseApp(core.BaseAppConfig{DataDir: migratedTemplate(t)})
	if err := app.Bootstrap(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = app.ClearBootstrap() })
	app.Settings().Logs.MaxDays = 0
	if err := app.RunAppMigrations(); err != nil {
		t.Fatal(err)
	}
	policy := access.New()
	router, err := apis.NewRouter(app)
	if err != nil {
		t.Fatal(err)
	}
	service := ledger.NewService(app, policy)
	web.RegisterEstimateRoutes(router, policy, service)
	mux, err := router.BuildMux()
	if err != nil {
		t.Fatal(err)
	}

	company := saveJournalRouteRecord(t, app, "companies", map[string]any{
		"name": "Estimate Co", "slug": "estimate-co", "active": true,
		"currency_code": "USD", "timezone": "UTC", "fiscal_year_start_month": 1,
		"setup_completed_at": time.Now().UTC(),
	})
	other := saveJournalRouteRecord(t, app, "companies", map[string]any{
		"name": "Other Estimate Co", "slug": "other-estimate", "active": true,
		"currency_code": "USD", "timezone": "UTC", "fiscal_year_start_month": 1,
		"setup_completed_at": time.Now().UTC(),
	})
	staff := saveJournalRouteRecord(t, app, "users", map[string]any{
		"name": "Estimate Owner", "email": "estimate@example.test", "password": "Example!12345",
		"verified": true, "active": true,
	})
	saveJournalRouteRecord(t, app, "company_members", map[string]any{
		"company": company.Id, "user": staff.Id, "role": string(auth.RoleOwner), "active": true,
	})
	for _, doc := range policy.Options().RequiredLegalDocs {
		saveJournalRouteRecord(t, app, "legal_acceptances", map[string]any{
			"user": staff.Id, "document_key": doc.Key, "version": doc.Version,
			"accepted_at": time.Now().UTC(),
		})
	}
	token, err := staff.NewAuthToken()
	if err != nil {
		t.Fatal(err)
	}
	accounting := saveJournalRouteRecord(t, app, "users", map[string]any{
		"name": "Accounting Only", "email": "estimate-accounting@example.test", "password": "Example!12345",
		"verified": true, "active": true,
	})
	saveJournalRouteRecord(t, app, "company_members", map[string]any{
		"company": company.Id, "user": accounting.Id, "role": string(auth.RoleCustom),
		"sections": []string{string(auth.SectionAccounting)}, "active": true,
	})
	for _, doc := range policy.Options().RequiredLegalDocs {
		saveJournalRouteRecord(t, app, "legal_acceptances", map[string]any{
			"user": accounting.Id, "document_key": doc.Key, "version": doc.Version,
			"accepted_at": time.Now().UTC(),
		})
	}
	accountingToken, err := accounting.NewAuthToken()
	if err != nil {
		t.Fatal(err)
	}

	income := saveJournalRouteRecord(t, app, ledger.CollectionAccounts, map[string]any{
		"public_id": 9921, "company": company.Id, "code": "4000", "name": "Sales",
		"type": "income", "subtype": "income", "normal_balance": "credit",
		"is_active": true, "is_system": false, "balance_cents": 0,
	})
	taxPay := saveJournalRouteRecord(t, app, ledger.CollectionAccounts, map[string]any{
		"public_id": 9922, "company": company.Id, "code": "2200", "name": "Sales Tax Payable",
		"type": "liability", "subtype": "tax_payable", "normal_balance": "credit",
		"is_active": true, "is_system": false, "balance_cents": 0,
	})
	agency := saveJournalRouteRecord(t, app, ledger.CollectionTaxAgencies, map[string]any{
		"public_id": 9923, "company": company.Id, "name": "State Revenue",
		"liability_account": taxPay.Id, "is_active": true,
	})
	taxCode := saveJournalRouteRecord(t, app, ledger.CollectionTaxCodes, map[string]any{
		"public_id": 9924, "company": company.Id, "code": "GST", "name": "GST 5%",
		"rate": "5", "tax_agency": agency.Id, "is_recoverable": true, "is_active": true,
		"applies_to": "both",
	})
	customer := saveJournalRouteRecord(t, app, ledger.CollectionContacts, map[string]any{
		"public_id": 9925, "company": company.Id, "display_name": "Acme Corp",
		"is_customer": true, "is_active": true, "deleted_at": "",
	})
	_ = other

	doJSON := func(method, path, body, authToken string, want int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if authToken != "" {
			req.Header.Set("Authorization", "Bearer "+authToken)
		}
		res := httptest.NewRecorder()
		mux.ServeHTTP(res, req)
		if res.Code != want {
			t.Fatalf("%s %s: status=%d want %d; body=%s", method, path, res.Code, want, res.Body)
		}
		return res
	}
	decodeEstimate := func(res *httptest.ResponseRecorder) ledger.EstimateResult {
		t.Helper()
		var estimate ledger.EstimateResult
		if err := json.Unmarshal(res.Body.Bytes(), &estimate); err != nil {
			t.Fatalf("decode estimate: %v; body=%s", err, res.Body)
		}
		return estimate
	}
	const base = web.APIPrefix + "/companies/estimate-co/estimates"
	const otherBase = web.APIPrefix + "/companies/other-estimate/estimates"

	// Anonymous, cross-tenant, and accounting-only access are refused.
	doJSON(http.MethodGet, base, "", "", http.StatusUnauthorized)
	doJSON(http.MethodGet, otherBase, "", token, http.StatusNotFound)
	doJSON(http.MethodGet, base, "", accountingToken, http.StatusForbidden)

	body := `{"contact_id":9925,"estimate_no":"","estimate_date":"2026-05-01","expires_on":"2027-05-31",` +
		`"customer_po":"PO-9","memo":"Quote","customer_message":"Thanks",` +
		`"lines":[{"account_id":9921,"description":"Service A","quantity":"2","unit_price_cents":5000,"tax_code_id":9924},` +
		`{"account_id":9921,"description":"Service B","quantity":"1","unit_price_cents":2500}]}`
	created := decodeEstimate(doJSON(http.MethodPost, base, body, token, http.StatusCreated))
	if created.EstimateNo != "EST-000001" || created.Status != ledger.EstimateStatusPending || created.RecordID == "" ||
		created.SubtotalCents != 12500 || created.TaxCents != 500 || created.TotalCents != 13000 ||
		created.CustomerPO != "PO-9" || len(created.Lines) != 2 {
		t.Fatalf("created = %+v", created)
	}
	if created.Lines[0].LineTaxCents != 500 || created.Lines[0].LineSubtotalCents != 10000 {
		t.Fatalf("created line = %+v", created.Lines[0])
	}

	list := doJSON(http.MethodGet, base+"?search=acme", "", token, http.StatusOK)
	var listed struct {
		Items []ledger.EstimateResult `json:"items"`
	}
	if err := json.Unmarshal(list.Body.Bytes(), &listed); err != nil {
		t.Fatal(err)
	}
	if len(listed.Items) != 1 || listed.Items[0].ID != created.ID {
		t.Fatalf("list = %+v", listed)
	}
	byStatus := doJSON(http.MethodGet, base+"?status=pending", "", token, http.StatusOK)
	if err := json.Unmarshal(byStatus.Body.Bytes(), &listed); err != nil {
		t.Fatal(err)
	}
	if len(listed.Items) != 1 || listed.Items[0].ID != created.ID {
		t.Fatalf("pending list = %+v", listed)
	}
	shown := decodeEstimate(doJSON(http.MethodGet, base+"/"+strconv.FormatInt(created.ID, 10), "", token, http.StatusOK))
	if shown.ID != created.ID || shown.EffectiveStatus != ledger.EstimateStatusPending {
		t.Fatalf("show = %+v", shown)
	}

	// Edit keeps the stored status and recalculates totals.
	edit := `{"contact_id":9925,"estimate_no":"EST-000001","estimate_date":"2026-05-02",` +
		`"expires_on":"","memo":"Revised",` +
		`"lines":[{"account_id":9921,"description":"Revised line","quantity":"3","unit_price_cents":5000}]}`
	updated := decodeEstimate(doJSON(http.MethodPut, base+"/"+strconv.FormatInt(created.ID, 10), edit, token, http.StatusOK))
	if updated.Memo != "Revised" || updated.TotalCents != 15000 || updated.Status != ledger.EstimateStatusPending {
		t.Fatalf("updated = %+v", updated)
	}

	accepted := decodeEstimate(doJSON(http.MethodPost, base+"/"+strconv.FormatInt(created.ID, 10)+"/actions/accept", "", token, http.StatusOK))
	if accepted.Status != ledger.EstimateStatusAccepted {
		t.Fatalf("accepted = %+v", accepted)
	}
	invoiceRes := doJSON(http.MethodPost, base+"/"+strconv.FormatInt(created.ID, 10)+"/actions/convert", "", token, http.StatusOK)
	var invoice ledger.InvoiceResult
	if err := json.Unmarshal(invoiceRes.Body.Bytes(), &invoice); err != nil {
		t.Fatal(err)
	}
	if invoice.Status != "draft" || invoice.JournalEntryID != 0 || invoice.TotalCents != 15000 {
		t.Fatalf("invoice = %+v", invoice)
	}
	if rows, err := app.FindRecordsByFilter(ledger.CollectionJournalEntries, "company = {:company}", "", 0, 0,
		dbx.Params{"company": company.Id}); err != nil || len(rows) != 0 {
		t.Fatalf("conversion posted a journal: rows=%d err=%v", len(rows), err)
	}
	converted := decodeEstimate(doJSON(http.MethodGet, base+"/"+strconv.FormatInt(created.ID, 10), "", token, http.StatusOK))
	if converted.Status != ledger.EstimateStatusConverted || converted.ConvertedInvoiceID != invoice.ID {
		t.Fatalf("converted = %+v", converted)
	}
	// A second conversion is a conflict.
	doJSON(http.MethodPost, base+"/"+strconv.FormatInt(created.ID, 10)+"/actions/convert", "", token, http.StatusConflict)
	// A converted estimate cannot be edited or deleted.
	doJSON(http.MethodPut, base+"/"+strconv.FormatInt(created.ID, 10), edit, token, http.StatusConflict)
	doJSON(http.MethodDelete, base+"/"+strconv.FormatInt(created.ID, 10), "", token, http.StatusConflict)

	// A second estimate converts to an open sales order.
	orderEstimate := decodeEstimate(doJSON(http.MethodPost, base,
		`{"contact_id":9925,"estimate_no":"","estimate_date":"2026-05-03","lines":[{"account_id":9921,"description":"Order line","quantity":"2","unit_price_cents":10000}]}`,
		token, http.StatusCreated))
	orderRes := doJSON(http.MethodPost, base+"/"+strconv.FormatInt(orderEstimate.ID, 10)+"/actions/convert-to-sales-order", "", token, http.StatusOK)
	var order ledger.SalesOrderResult
	if err := json.Unmarshal(orderRes.Body.Bytes(), &order); err != nil {
		t.Fatal(err)
	}
	if order.Status != "open" || order.TotalCents != 20000 {
		t.Fatalf("order = %+v", order)
	}
	convertedOrder := decodeEstimate(doJSON(http.MethodGet, base+"/"+strconv.FormatInt(orderEstimate.ID, 10), "", token, http.StatusOK))
	if convertedOrder.ConvertedSalesOrderID != order.ID || convertedOrder.ConvertedInvoiceID != 0 {
		t.Fatalf("converted order estimate = %+v", convertedOrder)
	}

	// Reject and soft delete.
	rejectable := decodeEstimate(doJSON(http.MethodPost, base,
		`{"contact_id":9925,"estimate_no":"","estimate_date":"2026-05-04","lines":[{"account_id":9921,"description":"Reject me","quantity":"1","unit_price_cents":1000}]}`,
		token, http.StatusCreated))
	rejected := decodeEstimate(doJSON(http.MethodPost, base+"/"+strconv.FormatInt(rejectable.ID, 10)+"/actions/reject", "", token, http.StatusOK))
	if rejected.Status != ledger.EstimateStatusRejected {
		t.Fatalf("rejected = %+v", rejected)
	}
	deletable := decodeEstimate(doJSON(http.MethodPost, base,
		`{"contact_id":9925,"estimate_no":"","estimate_date":"2026-05-05","lines":[{"account_id":9921,"description":"Delete me","quantity":"1","unit_price_cents":1000}]}`,
		token, http.StatusCreated))
	doJSON(http.MethodGet, base+"/"+strconv.FormatInt(deletable.ID, 10), "", token, http.StatusOK)
	doJSON(http.MethodDelete, base+"/"+strconv.FormatInt(deletable.ID, 10), "", token, http.StatusNoContent)
	doJSON(http.MethodGet, base+"/"+strconv.FormatInt(deletable.ID, 10), "", token, http.StatusNotFound)

	_ = income
	_ = taxCode
	_ = customer
}
