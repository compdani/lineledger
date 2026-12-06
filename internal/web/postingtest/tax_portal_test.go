package postingtest

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/pocketbase/apis"
	"ganigeorgiev.com/pocketbase/pocketbase/core"

	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/ledger"
	"github.com/compdani/lineledger/internal/web"
	_ "github.com/compdani/lineledger/migrations"
)

func TestTaxHTTPRoutes(t *testing.T) {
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
	web.RegisterTaxAndPortalRoutes(router, policy, service)
	mux, err := router.BuildMux()
	if err != nil {
		t.Fatal(err)
	}

	company := saveJournalRouteRecord(t, app, "companies", map[string]any{
		"name": "Tax Co", "slug": "tax-co", "active": true,
		"currency_code": "CAD", "timezone": "UTC", "fiscal_year_start_month": 1,
		"setup_completed_at": time.Now().UTC(),
	})
	saveJournalRouteRecord(t, app, "companies", map[string]any{
		"name": "Other Tax", "slug": "other-tax", "active": true,
		"currency_code": "CAD", "timezone": "UTC", "fiscal_year_start_month": 1,
		"setup_completed_at": time.Now().UTC(),
	})
	saveJournalRouteRecord(t, app, "accounts", map[string]any{
		"company": company.Id, "public_id": 2200, "code": "2200", "name": "GST Payable",
		"type": "liability", "subtype": "tax_payable", "normal_balance": "credit",
		"is_active": true, "is_system": false, "balance_cents": 0,
	})
	saveJournalRouteRecord(t, app, "accounts", map[string]any{
		"company": company.Id, "public_id": 1000, "code": "1000", "name": "Bank",
		"type": "asset", "subtype": "bank", "normal_balance": "debit",
		"is_active": true, "is_system": false, "balance_cents": 0,
	})
	contact := saveJournalRouteRecord(t, app, "contacts", map[string]any{
		"company": company.Id, "public_id": 501, "display_name": "Tax Customer",
		"is_customer": true, "is_active": true,
	})
	saveJournalRouteRecord(t, app, "invoices", map[string]any{
		"company": company.Id, "contact": contact.Id, "public_id": 8101, "invoice_no": "INV-150",
		"invoice_date": "2026-02-01", "due_date": "2026-02-15", "status": "posted",
		"subtotal_cents": 1000, "tax_cents": 150, "total_cents": 1150,
	})
	saveJournalRouteRecord(t, app, "bills", map[string]any{
		"company": company.Id, "contact": contact.Id, "public_id": 8201, "bill_type": "vendor",
		"bill_no": "BILL-40", "bill_date": "2026-02-02", "due_date": "2026-02-16", "status": "posted",
		"subtotal_cents": 400, "tax_cents": 40, "total_cents": 440,
	})
	staff := saveJournalRouteRecord(t, app, "users", map[string]any{
		"name": "Tax Owner", "email": "tax-owner@example.test", "password": "Example!12345",
		"verified": true, "active": true,
	})
	member := saveJournalRouteRecord(t, app, "company_members", map[string]any{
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

	do := func(method, path, body string, want int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+token)
		res := httptest.NewRecorder()
		mux.ServeHTTP(res, req)
		if res.Code != want {
			t.Fatalf("%s %s: status = %d, want %d; body=%s", method, path, res.Code, want, res.Body)
		}
		if res.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%s %s Cache-Control = %q", method, path, res.Header().Get("Cache-Control"))
		}
		return res
	}
	doAnonymous := func(method, path string, want int) {
		t.Helper()
		req := httptest.NewRequest(method, path, nil)
		res := httptest.NewRecorder()
		mux.ServeHTTP(res, req)
		if res.Code != want {
			t.Fatalf("anonymous %s %s: status = %d, want %d; body=%s", method, path, res.Code, want, res.Body)
		}
		if res.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("anonymous Cache-Control = %q", res.Header().Get("Cache-Control"))
		}
	}

	const base = web.APIPrefix + "/companies/tax-co"
	const other = web.APIPrefix + "/companies/other-tax"
	doAnonymous(http.MethodGet, base+"/tax-agencies", http.StatusUnauthorized)
	do(http.MethodGet, other+"/tax-agencies", "", http.StatusNotFound)
	do(http.MethodPost, base+"/tax-agencies", `{"name":"Nope","liability_account_id":999}`, http.StatusBadRequest)

	var agency ledger.TaxAgencyResult
	if err := json.Unmarshal(do(http.MethodPost, base+"/tax-agencies", `{
		"name":"State Revenue","registration_number":"123","liability_account_id":2200,"is_active":true
	}`, http.StatusCreated).Body.Bytes(), &agency); err != nil {
		t.Fatal(err)
	}
	if agency.ID != 1 || agency.Name != "State Revenue" || agency.LiabilityAccountID != 2200 {
		t.Fatalf("agency = %+v", agency)
	}
	do(http.MethodPost, base+"/tax-agencies", `{"name":"state revenue","liability_account_id":2200,"is_active":true}`, http.StatusConflict)
	var agencies struct {
		Items []ledger.TaxAgencyResult `json:"items"`
	}
	if err := json.Unmarshal(do(http.MethodGet, base+"/tax-agencies", "", http.StatusOK).Body.Bytes(), &agencies); err != nil {
		t.Fatal(err)
	}
	if len(agencies.Items) != 1 || agencies.Items[0].ID != agency.ID {
		t.Fatalf("agencies = %+v", agencies)
	}

	do(http.MethodPost, base+"/tax-codes", `{"tax_agency_id":1,"code":"GST","name":"GST","rate":"nope","is_active":true}`, http.StatusBadRequest)
	var code ledger.TaxCodeResult
	if err := json.Unmarshal(do(http.MethodPost, base+"/tax-codes", `{
		"tax_agency_id":1,"code":"GST","name":"GST 5%","rate":"0.0500","is_recoverable":true,"is_active":true
	}`, http.StatusCreated).Body.Bytes(), &code); err != nil {
		t.Fatal(err)
	}
	if code.ID != 1 || code.Code != "GST" || code.Rate != "0.0500" || !code.IsRecoverable {
		t.Fatalf("code = %+v", code)
	}

	var prepared ledger.TaxReturnResult
	if err := json.Unmarshal(do(http.MethodPost, base+"/tax-returns", `{
		"tax_agency_id":1,"period_start":"2026-01-01","period_end":"2026-03-31","adjustments_cents":5,"notes":"Q1"
	}`, http.StatusCreated).Body.Bytes(), &prepared); err != nil {
		t.Fatal(err)
	}
	if prepared.SalesTaxCents != 150 || prepared.InputTaxCents != 40 || prepared.NetTaxCents != 115 || prepared.Status != "prepared" {
		t.Fatalf("prepared = %+v", prepared)
	}
	rows := observedRouteAudits(t, app, company.Id, "tax_return.created")
	if len(rows) != 1 {
		t.Fatalf("prepared return audit rows = %d", len(rows))
	}
	attributes := rows[0].payload(t).Attributes
	if attributes["net_tax_cents"] != float64(115) || attributes["status"] != "prepared" || attributes["notes"] != "Q1" {
		t.Fatalf("prepared return attributes = %+v", attributes)
	}

	var overlap ledger.TaxReturnResult
	if err := json.Unmarshal(do(http.MethodPost, base+"/tax-returns", `{
		"tax_agency_id":1,"period_start":"2026-03-01","period_end":"2026-03-31"
	}`, http.StatusCreated).Body.Bytes(), &overlap); err != nil {
		t.Fatal(err)
	}
	var filed ledger.TaxReturnResult
	if err := json.Unmarshal(do(http.MethodPost, base+"/tax-returns/1/actions/file", `{"settlement_account_id":1000}`, http.StatusOK).Body.Bytes(), &filed); err != nil {
		t.Fatal(err)
	}
	if filed.Status != "filed" || filed.JournalEntryID == 0 || filed.NetTaxCents != 115 {
		t.Fatalf("filed = %+v", filed)
	}
	do(http.MethodPost, base+"/tax-returns/"+jsonID(overlap.ID)+"/actions/file", `{"settlement_account_id":1000}`, http.StatusConflict)
	var voided ledger.TaxReturnResult
	if err := json.Unmarshal(do(http.MethodPost, base+"/tax-returns/1/actions/void", ``, http.StatusOK).Body.Bytes(), &voided); err != nil {
		t.Fatal(err)
	}
	if voided.Status != "voided" {
		t.Fatalf("voided = %+v", voided)
	}
	var refiled ledger.TaxReturnResult
	if err := json.Unmarshal(do(http.MethodPost, base+"/tax-returns/"+jsonID(overlap.ID)+"/actions/file", `{"settlement_account_id":1000}`, http.StatusOK).Body.Bytes(), &refiled); err != nil {
		t.Fatal(err)
	}
	if refiled.Status != "filed" {
		t.Fatalf("refiled = %+v", refiled)
	}

	company.Set("lock_date", "2026-04-30")
	if err := app.Save(company); err != nil {
		t.Fatal(err)
	}
	var locked ledger.TaxReturnResult
	if err := json.Unmarshal(do(http.MethodPost, base+"/tax-returns", `{
		"tax_agency_id":1,"period_start":"2026-04-01","period_end":"2026-04-30"
	}`, http.StatusCreated).Body.Bytes(), &locked); err != nil {
		t.Fatal(err)
	}
	do(http.MethodPost, base+"/tax-returns/"+jsonID(locked.ID)+"/actions/file", `{"settlement_account_id":1000}`, http.StatusLocked)
	company.Set("lock_date", "")
	if err := app.Save(company); err != nil {
		t.Fatal(err)
	}

	member.Set("active", false)
	if err := app.Save(member); err != nil {
		t.Fatal(err)
	}
	do(http.MethodGet, base+"/tax-agencies", "", http.StatusNotFound)
	do(http.MethodPost, base+"/tax-returns/1/actions/void", ``, http.StatusNotFound)
}

func TestPortalCustomerAndEmployeeIsolation(t *testing.T) {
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
	web.RegisterTaxAndPortalRoutes(router, policy, ledger.NewService(app, policy))
	mux, err := router.BuildMux()
	if err != nil {
		t.Fatal(err)
	}

	company := saveJournalRouteRecord(t, app, "companies", map[string]any{
		"name": "Portal Co", "slug": "portal-co", "active": true,
		"currency_code": "CAD", "timezone": "UTC", "fiscal_year_start_month": 1,
		"setup_completed_at": time.Now().UTC(),
	})
	saveJournalRouteRecord(t, app, "companies", map[string]any{
		"name": "Other Portal", "slug": "other-portal", "active": true,
		"currency_code": "CAD", "timezone": "UTC", "fiscal_year_start_month": 1,
		"setup_completed_at": time.Now().UTC(),
	})
	staff := saveJournalRouteRecord(t, app, "users", map[string]any{
		"name": "Portal Owner", "email": "portal-owner@example.test", "password": "Example!12345",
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
	staffToken, err := staff.NewAuthToken()
	if err != nil {
		t.Fatal(err)
	}

	customerA := saveJournalRouteRecord(t, app, "contacts", map[string]any{
		"company": company.Id, "public_id": 501, "display_name": "Customer A",
		"is_customer": true, "is_active": true,
	})
	customerB := saveJournalRouteRecord(t, app, "contacts", map[string]any{
		"company": company.Id, "public_id": 502, "display_name": "Customer B",
		"is_customer": true, "is_active": true,
	})
	employeeA := saveJournalRouteRecord(t, app, "contacts", map[string]any{
		"company": company.Id, "public_id": 601, "display_name": "Employee A",
		"email": "emp.a@example.test", "is_employee": true, "is_active": true,
	})
	employeeB := saveJournalRouteRecord(t, app, "contacts", map[string]any{
		"company": company.Id, "public_id": 602, "display_name": "Employee B",
		"email": "emp.b@example.test", "is_employee": true, "is_active": true,
	})
	for _, invoice := range []map[string]any{
		{"public_id": 7101, "invoice_no": "INV-MINE", "contact": customerA.Id, "status": "posted", "total_cents": 11111, "tax_cents": 500},
		{"public_id": 7102, "invoice_no": "INV-PART", "contact": customerA.Id, "status": "partial", "total_cents": 12000, "tax_cents": 200},
		{"public_id": 7103, "invoice_no": "INV-PAID", "contact": customerA.Id, "status": "paid", "total_cents": 13000, "tax_cents": 300},
		{"public_id": 7104, "invoice_no": "INV-DRAFT", "contact": customerA.Id, "status": "draft", "total_cents": 14000, "tax_cents": 400},
		{"public_id": 7105, "invoice_no": "INV-VOID", "contact": customerA.Id, "status": "voided", "total_cents": 15000, "tax_cents": 500},
		{"public_id": 7106, "invoice_no": "INV-THEIRS", "contact": customerB.Id, "status": "posted", "total_cents": 22222, "tax_cents": 900},
	} {
		invoice["company"] = company.Id
		invoice["invoice_date"] = "2026-02-01"
		invoice["due_date"] = "2026-02-15"
		invoice["subtotal_cents"] = 10000
		saveJournalRouteRecord(t, app, "invoices", invoice)
	}

	saveJournalRouteRecord(t, app, "employee_payroll_profiles", map[string]any{
		"company": company.Id, "contact": employeeA.Id, "public_id": 7601,
		"pay_frequency": "biweekly", "pay_type": "salary",
		"tax_id_encrypted": "TAX-ID-SECRET-DO-NOT-LEAK", "is_active": true,
	})
	postedRun := saveJournalRouteRecord(t, app, "pay_runs", map[string]any{
		"company": company.Id, "public_id": 7701, "pay_run_no": "PR-1",
		"pay_frequency": "biweekly", "period_start": "2026-02-01", "period_end": "2026-02-14",
		"pay_date": "2026-02-15", "status": "posted",
	})
	draftRun := saveJournalRouteRecord(t, app, "pay_runs", map[string]any{
		"company": company.Id, "public_id": 7702, "pay_run_no": "PR-DRAFT",
		"pay_frequency": "biweekly", "period_start": "2026-02-15", "period_end": "2026-02-28",
		"pay_date": "2026-02-28", "status": "draft",
	})
	saveJournalRouteRecord(t, app, "pay_run_items", map[string]any{
		"company": company.Id, "pay_run": postedRun.Id, "contact": employeeA.Id, "public_id": 7801,
		"hours": "80", "net_pay_cents": 33333, "gross_cents": 40000,
	})
	saveJournalRouteRecord(t, app, "pay_run_items", map[string]any{
		"company": company.Id, "pay_run": postedRun.Id, "contact": employeeB.Id, "public_id": 7802,
		"hours": "80", "net_pay_cents": 44444, "gross_cents": 50000,
	})
	saveJournalRouteRecord(t, app, "pay_run_items", map[string]any{
		"company": company.Id, "pay_run": draftRun.Id, "contact": employeeA.Id, "public_id": 7803,
		"hours": "80", "net_pay_cents": 55555, "gross_cents": 60000,
	})

	customerAToken := enrollPortalToken(t, app, auth.AudienceCustomer, company.Id, customerA.Id, "cust.a@example.test", "Customer A", staff.Id)
	customerBToken := enrollPortalToken(t, app, auth.AudienceCustomer, company.Id, strconv.FormatInt(502, 10), "cust.b@example.test", "Customer B", staff.Id)
	employeeToken := enrollPortalToken(t, app, auth.AudienceEmployee, company.Id, strconv.FormatInt(601, 10), "emp.a@example.test", "Employee A", staff.Id)
	unlinkedToken := unlinkedPortalToken(t, app)

	const invoices = web.APIPrefix + "/portal/customer/portal-co/invoices"
	const payStubs = web.APIPrefix + "/portal/employee/portal-co/pay-stubs"
	const otherInvoices = web.APIPrefix + "/portal/customer/other-portal/invoices"

	call := func(path, token string, want int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, path, nil)
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		res := httptest.NewRecorder()
		mux.ServeHTTP(res, req)
		if res.Code != want {
			t.Fatalf("GET %s: status = %d, want %d; body=%s", path, res.Code, want, res.Body)
		}
		if res.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("GET %s Cache-Control = %q", path, res.Header().Get("Cache-Control"))
		}
		return res
	}

	call(invoices, "", http.StatusUnauthorized)
	call(invoices, staffToken, http.StatusForbidden)
	call(payStubs, customerAToken, http.StatusForbidden)
	call(invoices, employeeToken, http.StatusForbidden)
	call(invoices, unlinkedToken, http.StatusForbidden)
	call(otherInvoices, customerAToken, http.StatusNotFound)

	body := call(invoices+"?contact_id=502", customerAToken, http.StatusOK).Body.String()
	if strings.Contains(body, "INV-THEIRS") || strings.Contains(body, "INV-DRAFT") || strings.Contains(body, "INV-VOID") || strings.Contains(body, "22222") {
		t.Fatalf("customer A leaked invoices: %s", body)
	}
	for _, want := range []string{"INV-MINE", "INV-PART", "INV-PAID"} {
		if !strings.Contains(body, want) {
			t.Fatalf("customer A missing %s: %s", want, body)
		}
	}
	var page struct {
		Items []struct {
			InvoiceNo string `json:"invoice_no"`
			Status    string `json:"status"`
		} `json:"items"`
	}
	if err := json.Unmarshal([]byte(body), &page); err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 3 {
		t.Fatalf("customer A items = %+v", page.Items)
	}

	theirs := call(invoices, customerBToken, http.StatusOK).Body.String()
	if strings.Contains(theirs, "INV-MINE") || !strings.Contains(theirs, "INV-THEIRS") {
		t.Fatalf("customer B invoices = %s", theirs)
	}

	stubs := call(payStubs, employeeToken, http.StatusOK).Body.String()
	if strings.Contains(stubs, "TAX-ID-SECRET-DO-NOT-LEAK") || strings.Contains(stubs, "tax_id_encrypted") ||
		strings.Contains(stubs, "44444") || strings.Contains(stubs, "55555") || !strings.Contains(stubs, "33333") {
		t.Fatalf("pay stubs = %s", stubs)
	}
	if strings.Contains(stubs, "PR-DRAFT") || !strings.Contains(stubs, "PR-1") {
		t.Fatalf("pay stub runs = %s", stubs)
	}
}

func enrollPortalToken(t *testing.T, app core.App, audience auth.PortalAudience, companyID, contactRef, email, name, enrolledBy string) string {
	t.Helper()
	res, err := auth.EnrollPortalContact(app, auth.EnrollPortalContactInput{
		Audience:    audience,
		CompanyID:   companyID,
		ContactRef:  contactRef,
		Email:       email,
		DisplayName: name,
		EnrolledBy:  enrolledBy,
	})
	if err != nil {
		t.Fatalf("enroll %s: %v", email, err)
	}
	res.Account.SetVerified(true)
	if err := app.Save(res.Account); err != nil {
		t.Fatal(err)
	}
	token, err := res.Account.NewAuthToken()
	if err != nil {
		t.Fatal(err)
	}
	return token
}

func unlinkedPortalToken(t *testing.T, app core.App) string {
	t.Helper()
	col, err := app.FindCollectionByNameOrId(auth.CollectionCustomerPortal)
	if err != nil {
		t.Fatal(err)
	}
	record := core.NewRecord(col)
	record.SetEmail("unlinked.portal@example.test")
	record.Set("name", "Unlinked")
	record.Set("active", true)
	record.Set("has_active_link", false)
	record.SetVerified(true)
	record.SetRandomPassword()
	if err := app.Save(record); err != nil {
		t.Fatal(err)
	}
	token, err := record.NewAuthToken()
	if err != nil {
		t.Fatal(err)
	}
	return token
}
