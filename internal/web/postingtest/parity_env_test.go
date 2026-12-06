package postingtest

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/pocketbase/apis"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/router"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/companies"
	"github.com/compdani/lineledger/internal/editlock"
	"github.com/compdani/lineledger/internal/ledger"
	"github.com/compdani/lineledger/internal/web"
	_ "github.com/compdani/lineledger/migrations"
)

// parityEnv is the shared live server for migration/parity-manifest row
// proofs. It mounts the staff API routes the Vue screens call (not every
// admin/document route) so each row subtest can exercise routing, auth,
// validation, transactions and JSON exactly as the browser does.
type parityEnv struct {
	t       *testing.T
	app     core.App
	policy  *access.Access
	service *ledger.Service
	router  *router.Router[*core.RequestEvent]
	mux     http.Handler
	server  *httptest.Server

	company *core.Record
	other   *core.Record

	owner         *core.Record
	ownerTok      string
	customers     *core.Record
	customersTok  string
	vendors       *core.Record
	vendorsTok    string
	reports       *core.Record
	reportsTok    string
	accounting    *core.Record
	accountingTok string
	payroll       *core.Record
	payrollTok    string
	banking       *core.Record
	bankingTok    string
	employees     *core.Record
	employeesTok  string
	otherTok      string
	multi         *core.Record
	multiTok      string

	bank       *core.Record
	savings    *core.Record
	ar         *core.Record
	ap         *core.Record
	income     *core.Record
	expense    *core.Record
	taxPayable *core.Record
	customer   *core.Record
	vendor     *core.Record
	employee   *core.Record
	agency     *core.Record
	tax5       *core.Record
}

func newParityEnv(t *testing.T) *parityEnv {
	t.Helper()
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
	companiesService := newParityCompanies(app, policy)

	web.RegisterLegacyRedirects(router)
	web.RegisterSessionRoutes(router, policy)
	web.RegisterWorkspaceRoutes(router, policy)
	web.RegisterGlobalSearchRoute(router, policy)
	web.RegisterReminderRoutes(router, policy)
	web.RegisterCompanyRoutes(router, policy, companiesService)
	web.RegisterContactDirectoryRoutes(router, policy, service)
	web.RegisterPersonalSettingsRoutes(router, policy, companiesService)
	web.RegisterCompanyFeatureRoutes(router, policy)
	web.RegisterInvoiceSettingsRoutes(router, policy, companiesService)
	web.RegisterInvitationRoutes(router, policy)
	web.RegisterJournalRoutes(router, policy, service)
	web.RegisterJournalEntryTemplateRoutes(router, policy, service)
	web.RegisterRecurringJournalRoutes(router, policy)
	web.RegisterRecurringDocumentRoutes(router, policy)
	web.RegisterAccountRoutes(router, policy, service)
	web.RegisterSubledgerDocumentRoutes(router, policy, service)
	web.RegisterBillPaymentPageRoutes(router, policy, service)
	web.RegisterSalesDocumentOptionsRoutes(router, policy)
	web.RegisterSalesTemplateRoutes(router, policy, service)
	web.RegisterReimbursementRoutes(router, policy, service)
	web.RegisterPurchaseOrderRoutes(router, policy, service)
	web.RegisterVendorCreditRoutes(router, policy, service)
	web.RegisterEstimateRoutes(router, policy, service)
	web.RegisterSalesOrderRoutes(router, policy, service)
	web.RegisterExpenseRoutes(router, policy, service)
	web.RegisterExpenseOptionRoutes(router, policy, service)
	web.RegisterReferenceListRoutes(router, policy)
	web.RegisterInventoryRoutes(router, policy, service)
	editlock.Mount(router, editlock.New(policy, nil))
	web.RegisterBankingAssetsReportsRoutes(router, policy, service)
	web.RegisterBankReconciliationRoutes(router, policy, service)
	web.RegisterBankStatementImportRoutes(router, policy, service)
	web.RegisterBankRuleRoutes(router, policy, service)
	web.RegisterPayrollRoutes(router, policy, service)
	web.RegisterTaxAndPortalRoutes(router, policy, service)
	web.RegisterTrialBalanceRoute(router, policy, service)
	web.RegisterReportingRoutes(router, policy)
	web.RegisterQuickBooksTemplates(router, policy)
	web.RegisterQuickBooksChart(router, policy, service)
	web.RegisterQuickBooksWizard(router, policy, service)
	mux, err := router.BuildMux()
	if err != nil {
		t.Fatal(err)
	}

	env := &parityEnv{t: t, app: app, policy: policy, service: service, router: router, mux: mux}
	env.server = httptest.NewServer(mux)
	t.Cleanup(env.server.Close)

	env.company = env.record("companies", map[string]any{
		"name": "Parity Co", "slug": "parity-co", "active": true,
		"currency_code": "USD", "timezone": "UTC", "fiscal_year_start_month": 1,
		"setup_completed_at": time.Now().UTC(),
		"features_employees": true, "features_inventory": true, "features_fixed_assets": true,
		"features_estimates": true, "features_sales_orders": true, "features_purchase_orders": true,
		"features_recurring_invoices": true, "features_recurring_bills": true,
		"features_classes": true, "features_locations": true, "features_budgets": true,
		"features_payroll": true,
	})
	env.other = env.record("companies", map[string]any{
		"name": "Other Parity Co", "slug": "other-parity", "active": true,
		"currency_code": "USD", "timezone": "UTC", "fiscal_year_start_month": 1,
		"setup_completed_at": time.Now().UTC(),
		"features_employees": true, "features_estimates": true, "features_sales_orders": true,
		"features_purchase_orders": true, "features_recurring_invoices": true, "features_recurring_bills": true,
		"features_payroll": true,
	})
	env.owner, env.ownerTok = env.member(env.company, "Parity Owner", "parity-owner@example.test", auth.RoleOwner, nil)
	env.customers, env.customersTok = env.member(env.company, "Parity Customers", "parity-customers@example.test", auth.RoleCustom, []string{string(auth.SectionCustomers)})
	env.vendors, env.vendorsTok = env.member(env.company, "Parity Vendors", "parity-vendors@example.test", auth.RoleCustom, []string{string(auth.SectionVendors)})
	env.reports, env.reportsTok = env.member(env.company, "Parity Reports", "parity-reports@example.test", auth.RoleCustom, []string{string(auth.SectionReports)})
	env.accounting, env.accountingTok = env.member(env.company, "Parity Accounting", "parity-accounting@example.test", auth.RoleCustom, []string{string(auth.SectionAccounting)})
	env.payroll, env.payrollTok = env.member(env.company, "Parity Payroll", "parity-payroll@example.test", auth.RoleCustom, []string{string(auth.SectionPayroll)})
	env.banking, env.bankingTok = env.member(env.company, "Parity Banking", "parity-banking@example.test", auth.RoleCustom, []string{string(auth.SectionBanking)})
	env.employees, env.employeesTok = env.member(env.company, "Parity Employees", "parity-employees@example.test", auth.RoleCustom, []string{string(auth.SectionEmployees)})
	_, env.otherTok = env.member(env.other, "Other Parity Owner", "other-parity-owner@example.test", auth.RoleOwner, nil)
	// A member of both companies is required for combined report groups.
	env.multi, env.multiTok = env.member(env.company, "Parity Multi", "parity-multi@example.test", auth.RoleOwner, nil)
	env.record("company_members", map[string]any{
		"company": env.other.Id, "user": env.multi.Id, "role": string(auth.RoleOwner), "active": true,
	})

	env.bank = env.account(1000, "1000", "Chequing", "asset", "bank", "debit")
	env.savings = env.account(1010, "1010", "Savings", "asset", "bank", "debit")
	env.ar = env.account(1100, "1100", "Accounts receivable", "asset", "accounts_receivable", "debit")
	env.ap = env.account(2000, "2000", "Accounts payable", "liability", "accounts_payable", "credit")
	env.taxPayable = env.account(2100, "2100", "Sales tax payable", "liability", "tax_payable", "credit")
	env.income = env.account(4000, "4000", "Sales", "income", "income", "credit")
	env.expense = env.account(5000, "5000", "Supplies", "expense", "expense", "debit")
	for _, rec := range []*core.Record{env.ar, env.ap} {
		rec.Set("is_system", true)
		if err := app.Save(rec); err != nil {
			t.Fatal(err)
		}
	}
	env.customer = env.contact(6001, "Acme Customer", map[string]any{"is_customer": true, "email": "acme@example.test"})
	env.vendor = env.contact(6002, "Paper Vendor", map[string]any{"is_vendor": true})
	env.employee = env.contact(6003, "Pat Employee", map[string]any{"is_employee": true})
	env.contact(6101, "Other Customer", map[string]any{"is_customer": true}, env.other)
	env.account(6001, "1000", "Other Chequing", "asset", "bank", "debit", env.other)
	env.agency = env.record("tax_agencies", map[string]any{
		"public_id": 300, "company": env.company.Id, "name": "State Revenue",
		"liability_account": env.taxPayable.Id, "is_active": true,
	})
	env.tax5 = env.record("tax_codes", map[string]any{
		"public_id": 301, "company": env.company.Id, "tax_agency": env.agency.Id,
		"code": "SALES5", "name": "Sales tax 5%", "rate": "5", "applies_to": "both",
		"is_recoverable": true, "is_active": true,
	})
	return env
}

func newParityCompanies(app core.App, policy *access.Access) *companies.Service {
	return companies.New(app, policy)
}

func (e *parityEnv) record(collection string, fields map[string]any) *core.Record {
	e.t.Helper()
	col, err := e.app.FindCollectionByNameOrId(collection)
	if err != nil {
		e.t.Fatalf("collection %s: %v", collection, err)
	}
	rec := core.NewRecord(col)
	for key, value := range fields {
		rec.Set(key, value)
	}
	if err := e.app.Save(rec); err != nil {
		e.t.Fatalf("save %s: %v", collection, err)
	}
	return rec
}

func (e *parityEnv) member(company *core.Record, name, email string, role auth.CompanyRole, sections []string) (*core.Record, string) {
	e.t.Helper()
	user := e.record("users", map[string]any{
		"name": name, "email": email, "password": "Password!12345", "verified": true, "active": true,
	})
	fields := map[string]any{"company": company.Id, "user": user.Id, "role": string(role), "active": true}
	if len(sections) > 0 {
		fields["sections"] = sections
	}
	e.record("company_members", fields)
	for _, doc := range e.policy.Options().RequiredLegalDocs {
		e.record("legal_acceptances", map[string]any{
			"user": user.Id, "document_key": doc.Key, "version": doc.Version, "accepted_at": time.Now().UTC(),
		})
	}
	token, err := user.NewAuthToken()
	if err != nil {
		e.t.Fatal(err)
	}
	return user, token
}

func (e *parityEnv) account(publicID int64, code, name, accountType, subtype, normal string, company ...*core.Record) *core.Record {
	e.t.Helper()
	owner := e.company
	if len(company) > 0 {
		owner = company[0]
	}
	return e.record(ledger.CollectionAccounts, map[string]any{
		"public_id": publicID, "company": owner.Id, "code": code, "name": name,
		"type": accountType, "subtype": subtype, "normal_balance": normal,
		"is_active": true, "balance_cents": 0,
	})
}

func (e *parityEnv) contact(publicID int64, name string, extra map[string]any, company ...*core.Record) *core.Record {
	e.t.Helper()
	owner := e.company
	if len(company) > 0 {
		owner = company[0]
	}
	fields := map[string]any{
		"public_id": publicID, "company": owner.Id, "display_name": name, "is_active": true,
	}
	for key, value := range extra {
		fields[key] = value
	}
	return e.record("contacts", fields)
}

func (e *parityEnv) do(method, path, body, token string, want int) *httptest.ResponseRecorder {
	e.t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	e.mux.ServeHTTP(rec, req)
	if rec.Code != want {
		e.t.Fatalf("%s %s: status=%d want %d; body=%s", method, path, rec.Code, want, rec.Body.String())
	}
	return rec
}

func (e *parityEnv) json(method, path, body, token string, want int, out any) {
	e.t.Helper()
	rec := e.do(method, path, body, token, want)
	if out != nil {
		if err := json.Unmarshal(rec.Body.Bytes(), out); err != nil {
			e.t.Fatalf("%s %s: decode: %v; body=%s", method, path, err, rec.Body.String())
		}
	}
}

func newJSONRequest(method, path, body string) *http.Request {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	return req
}

func (e *parityEnv) doRaw(req *http.Request) *httptest.ResponseRecorder {
	e.t.Helper()
	rec := httptest.NewRecorder()
	e.mux.ServeHTTP(rec, req)
	return rec
}

func serveJSON(e *parityEnv, req *http.Request, want int) *httptest.ResponseRecorder {
	e.t.Helper()
	rec := httptest.NewRecorder()
	e.mux.ServeHTTP(rec, req)
	if rec.Code != want {
		e.t.Fatalf("%s %s: status=%d want %d; body=%s", req.Method, req.URL.Path, rec.Code, want, rec.Body.String())
	}
	return rec
}

func decodeInto(t *testing.T, data []byte, out any) {
	t.Helper()
	if err := json.Unmarshal(data, out); err != nil {
		t.Fatalf("decode: %v; body=%s", err, data)
	}
}

func (e *parityEnv) base(slug string) string {
	return web.APIPrefix + "/companies/" + slug
}

func (e *parityEnv) id(rec *core.Record) int64 {
	return int64(rec.GetFloat("public_id"))
}
