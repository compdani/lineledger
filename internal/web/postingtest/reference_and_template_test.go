package postingtest

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/apis"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/companies"
	"github.com/compdani/lineledger/internal/documents"
	"github.com/compdani/lineledger/internal/editlock"
	"github.com/compdani/lineledger/internal/ledger"
	"github.com/compdani/lineledger/internal/web"
	_ "github.com/compdani/lineledger/migrations"
)

type templateRouteFixture struct {
	app          *core.BaseApp
	mux          http.Handler
	token        string
	otherCompany *core.Record
	clerkToken   string
	customToken  string
}

func newTemplateRouteFixture(t *testing.T, withWorkspace ...bool) *templateRouteFixture {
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
	web.RegisterJournalRoutes(router, policy, service)
	web.RegisterJournalEntryTemplateRoutes(router, policy, service)
	web.RegisterRecurringJournalRoutes(router, policy)
	web.RegisterRecurringDocumentRoutes(router, policy)
	web.RegisterAccountRoutes(router, policy, service)
	web.RegisterBankingAssetsReportsRoutes(router, policy, service)
	web.RegisterReferenceListRoutes(router, policy)
	web.RegisterSubledgerDocumentRoutes(router, policy, service)
	web.RegisterExpenseOptionRoutes(router, policy, service)
	web.RegisterReportingRoutes(router, policy)
	web.RegisterInventoryRoutes(router, policy, service)
	if len(withWorkspace) > 0 && withWorkspace[0] {
		documentService := documents.New(app, policy, service, documents.Config{})
		companyService := companies.New(app, policy)
		web.RegisterDocumentRoutes(router, policy, documentService)
		web.RegisterInboxRoutes(router, policy, documentService)
		web.RegisterWorkspaceRoutes(router, policy)
		web.RegisterGlobalSearchRoute(router, policy)
		web.RegisterCompanyFeatureRoutes(router, policy)
		web.RegisterExpenseRoutes(router, policy, service)
		web.RegisterReimbursementRoutes(router, policy, service)
		web.RegisterFundraisingRoutes(router, policy, service)
		web.RegisterMembershipRoutes(router, policy, service)
		web.RegisterPayrollRoutes(router, policy, service)
		web.RegisterInvoiceSettingsRoutes(router, policy, companyService)
		web.RegisterPayrollSettingsRoutes(router, policy, companyService)
		web.RegisterCompanyCurrencySettingsRoutes(router, policy, service)
		web.RegisterSalesDocumentOptionsRoutes(router, policy)
		web.RegisterTaxAndPortalRoutes(router, policy, service)
	}
	editlock.Mount(router, editlock.New(policy, nil))
	mux, err := router.BuildMux()
	if err != nil {
		t.Fatal(err)
	}

	company := saveJournalRouteRecord(t, app, "companies", map[string]any{
		"name": "Template fixture", "slug": "template-fixture", "active": true,
		"currency_code": "CAD", "timezone": "UTC", "fiscal_year_start_month": 1,
		"setup_completed_at": time.Now().UTC(),
	})
	staff := saveJournalRouteRecord(t, app, "users", map[string]any{
		"name": "Template Clerk", "email": "templates@example.test", "password": "Example!12345",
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

	other := saveJournalRouteRecord(t, app, "companies", map[string]any{
		"name": "Other fixture", "slug": "other-fixture", "active": true,
		"currency_code": "CAD", "timezone": "UTC", "fiscal_year_start_month": 1,
		"setup_completed_at": time.Now().UTC(),
	})
	// The same owner also belongs to the second company so record-level
	// scoping, not membership, is what refuses a cross-company id.
	saveJournalRouteRecord(t, app, "company_members", map[string]any{
		"company": other.Id, "user": staff.Id, "role": string(auth.RoleAccountant), "active": true,
	})

	clerk := saveJournalRouteRecord(t, app, "users", map[string]any{
		"name": "Second Accountant", "email": "second@example.test", "password": "Example!12345",
		"verified": true, "active": true,
	})
	saveJournalRouteRecord(t, app, "company_members", map[string]any{
		"company": company.Id, "user": clerk.Id, "role": string(auth.RoleAccountant), "active": true,
	})
	custom := saveJournalRouteRecord(t, app, "users", map[string]any{
		"name": "No Lists Clerk", "email": "nolists@example.test", "password": "Example!12345",
		"verified": true, "active": true,
	})
	saveJournalRouteRecord(t, app, "company_members", map[string]any{
		"company": company.Id, "user": custom.Id, "role": string(auth.RoleCustom),
		"active": true, "sections": []string{string(auth.SectionCustomers)},
	})
	for _, doc := range policy.Options().RequiredLegalDocs {
		for _, user := range []*core.Record{clerk, custom} {
			saveJournalRouteRecord(t, app, "legal_acceptances", map[string]any{
				"user": user.Id, "document_key": doc.Key, "version": doc.Version,
				"accepted_at": time.Now().UTC(),
			})
		}
	}
	clerkToken, err := clerk.NewAuthToken()
	if err != nil {
		t.Fatal(err)
	}
	customToken, err := custom.NewAuthToken()
	if err != nil {
		t.Fatal(err)
	}
	return &templateRouteFixture{
		app: app, mux: mux, token: token, otherCompany: other,
		clerkToken: clerkToken, customToken: customToken,
	}
}

func (f *templateRouteFixture) do(t *testing.T, method, path, body string, headers map[string]string, want int) *httptest.ResponseRecorder {
	t.Helper()
	return f.doAs(t, f.token, method, path, body, headers, want)
}

func (f *templateRouteFixture) doAs(t *testing.T, token, method, path, body string, headers map[string]string, want int) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	for key, value := range headers {
		req.Header.Set(key, value)
	}
	res := httptest.NewRecorder()
	f.mux.ServeHTTP(res, req)
	if res.Code != want {
		t.Fatalf("%s %s: status = %d, want %d; body=%s", method, path, res.Code, want, res.Body)
	}
	return res
}

func TestJournalEntryTemplateRoutesCreateDraftWithoutPosting(t *testing.T) {
	f := newTemplateRouteFixture(t)
	base := web.APIPrefix + "/companies/template-fixture"
	accounts := base + "/accounts"
	f.do(t, http.MethodPost, accounts, `{"code":"1000","name":"Cash","subtype":"bank","active":true}`, nil, http.StatusCreated)
	f.do(t, http.MethodPost, accounts, `{"code":"4000","name":"Sales","subtype":"income","active":true}`, nil, http.StatusCreated)

	templates := base + "/journal-entry-templates"
	invalid := f.do(t, http.MethodPost, templates, `{"name":"","lines":[]}`, nil, http.StatusUnprocessableEntity)
	if !strings.Contains(invalid.Body.String(), `"name"`) || !strings.Contains(invalid.Body.String(), `"lines"`) {
		t.Fatalf("expected field errors, got %s", invalid.Body)
	}

	created := f.do(t, http.MethodPost, templates, `{
		"name":"Monthly rent",
		"is_active":true,
		"lines":[
			{"account_id":1,"debit":"1200.50","credit":"","memo":"Rent"},
			{"account_id":2,"credit":"1200.50","debit":""}
		]}`, nil, http.StatusCreated)
	var template struct {
		ID        int64  `json:"id"`
		RecordID  string `json:"record_id"`
		Name      string `json:"name"`
		IsActive  bool   `json:"is_active"`
		LineCount int    `json:"line_count"`
		Lines     []struct {
			AccountID   int64        `json:"account_id"`
			DebitCents  ledger.Cents `json:"debit_cents"`
			CreditCents ledger.Cents `json:"credit_cents"`
			Memo        string       `json:"memo"`
		} `json:"lines"`
	}
	if err := json.Unmarshal(created.Body.Bytes(), &template); err != nil {
		t.Fatal(err)
	}
	if template.ID < 1 || template.Name != "Monthly rent" || !template.IsActive ||
		template.LineCount != 2 || len(template.Lines) != 2 || template.Lines[0].DebitCents != 120050 ||
		template.Lines[1].CreditCents != 120050 || template.Lines[0].Memo != "Rent" {
		t.Fatalf("unexpected template: %+v", template)
	}

	list := f.do(t, http.MethodGet, templates, "", nil, http.StatusOK)
	if !strings.Contains(list.Body.String(), `"line_count":2`) {
		t.Fatalf("list missing line count: %s", list.Body)
	}

	updated := f.do(t, http.MethodPut, fmt.Sprintf("%s/%d", templates, template.ID),
		`{"name":"Monthly rent revised","is_active":false,"lines":[{"account_id":1,"debit":"10.00"},{"account_id":2,"credit":"10.00"}]}`,
		nil, http.StatusOK)
	if !strings.Contains(updated.Body.String(), `"name":"Monthly rent revised"`) ||
		!strings.Contains(updated.Body.String(), `"is_active":false`) {
		t.Fatalf("unexpected update: %s", updated.Body)
	}

	// Applying a template follows the journal picker, which only offers active
	// templates.
	f.do(t, http.MethodPost, fmt.Sprintf("%s/%d/journal-drafts", templates, template.ID),
		`{"date":"2026-04-15"}`, nil, http.StatusUnprocessableEntity)
	f.do(t, http.MethodPut, fmt.Sprintf("%s/%d", templates, template.ID),
		`{"name":"Monthly rent revised","is_active":true,"lines":[{"account_id":1,"debit":"10.00"},{"account_id":2,"credit":"10.00"}]}`,
		nil, http.StatusOK)

	draftResponse := f.do(t, http.MethodPost, fmt.Sprintf("%s/%d/journal-drafts", templates, template.ID),
		`{"date":"2026-04-15","memo":"Rent from template"}`, nil, http.StatusCreated)
	var draft ledger.Result
	if err := json.Unmarshal(draftResponse.Body.Bytes(), &draft); err != nil {
		t.Fatal(err)
	}
	if draft.EntryID < 1 || draft.Posted || draft.EntryNo == "" {
		t.Fatalf("unexpected draft: %+v", draft)
	}

	detail := f.do(t, http.MethodGet, fmt.Sprintf("%s/%d", base+"/journal-entries", draft.EntryID), "", nil, http.StatusOK)
	if !strings.Contains(detail.Body.String(), `"posted":false`) ||
		!strings.Contains(detail.Body.String(), `"debit_cents":1000`) ||
		!strings.Contains(detail.Body.String(), `Rent from template`) {
		t.Fatalf("draft detail = %s", detail.Body)
	}

	f.do(t, http.MethodDelete, fmt.Sprintf("%s/%d", templates, template.ID), "", nil, http.StatusNoContent)
	f.do(t, http.MethodGet, fmt.Sprintf("%s/%d", templates, template.ID), "", nil, http.StatusNotFound)
}

func TestReferenceListStaffWritesReuseV1ValidationAndLease(t *testing.T) {
	f := newTemplateRouteFixture(t)
	base := web.APIPrefix + "/companies/template-fixture/reference-lists"

	terms := base + "/payment-terms"
	invalid := f.do(t, http.MethodPost, terms, `{"name":"","days":400}`, nil, http.StatusUnprocessableEntity)
	if !strings.Contains(invalid.Body.String(), `"days"`) || !strings.Contains(invalid.Body.String(), `"name"`) {
		t.Fatalf("expected v1 validation errors, got %s", invalid.Body)
	}

	created := f.do(t, http.MethodPost, terms, `{"name":"Net 30","days":30,"is_active":true}`, nil, http.StatusCreated)
	var term struct {
		Data struct {
			ID       int64  `json:"id"`
			Name     string `json:"name"`
			Days     int    `json:"days"`
			IsActive bool   `json:"is_active"`
		} `json:"data"`
	}
	if err := json.Unmarshal(created.Body.Bytes(), &term); err != nil {
		t.Fatal(err)
	}
	if term.Data.ID < 1 || term.Data.Name != "Net 30" || term.Data.Days != 30 || !term.Data.IsActive {
		t.Fatalf("unexpected term: %+v", term)
	}

	read := f.do(t, http.MethodGet, base+"/payment-terms", "", nil, http.StatusOK)
	if !strings.Contains(read.Body.String(), `"days":30`) {
		t.Fatalf("read projection missing term: %s", read.Body)
	}

	lease := f.do(t, http.MethodPost, web.APIPrefix+"/companies/template-fixture/edit-locks",
		fmt.Sprintf(`{"resource":"payment_terms","record_id":%q}`, termRecordID(t, f.app, term.Data.ID)), nil, http.StatusOK)
	var leaseBody struct {
		Acquired bool   `json:"acquired"`
		Token    string `json:"token"`
		Version  string `json:"version"`
	}
	if err := json.Unmarshal(lease.Body.Bytes(), &leaseBody); err != nil {
		t.Fatal(err)
	}
	if !leaseBody.Acquired || leaseBody.Token == "" || leaseBody.Version == "" {
		t.Fatalf("lease not acquired: %+v", leaseBody)
	}

	termPath := fmt.Sprintf("%s/%d", terms, term.Data.ID)
	updated := f.do(t, http.MethodPut, termPath, `{"name":"Net 45","days":45,"is_active":false}`, map[string]string{
		"X-Edit-Lock-Token": leaseBody.Token, "X-Edit-Lock-Version": leaseBody.Version,
	}, http.StatusOK)
	if !strings.Contains(updated.Body.String(), `"days":45`) || !strings.Contains(updated.Body.String(), `"is_active":false`) {
		t.Fatalf("unexpected update: %s", updated.Body)
	}

	method := f.do(t, http.MethodPost, base+"/payment-methods", `{"name":"Cheque","is_cheque":true,"is_active":true}`, nil, http.StatusCreated)
	if !strings.Contains(method.Body.String(), `"is_cheque":true`) {
		t.Fatalf("unexpected method: %s", method.Body)
	}

	asset := f.do(t, http.MethodPost, base+"/asset-categories",
		`{"name":"Vehicles","description":"Company cars","is_active":true}`, nil, http.StatusCreated)
	if !strings.Contains(asset.Body.String(), `"name":"Vehicles"`) {
		t.Fatalf("unexpected asset category: %s", asset.Body)
	}

	// Laravel's SaveTaxAgency creates the Tax Payable account when the staff
	// form leaves the payable account blank; the v1 API still requires it.
	agency := f.do(t, http.MethodPost, base+"/tax-agencies",
		`{"name":"Washington Department of Revenue","registration_number":"","payable_account_name":"WA Sales Tax Payable"}`, nil, http.StatusCreated)
	if !strings.Contains(agency.Body.String(), `"name":"Washington Department of Revenue"`) {
		t.Fatalf("unexpected tax agency: %s", agency.Body)
	}
	company, err := f.app.FindFirstRecordByFilter("companies", "slug = 'template-fixture'")
	if err != nil {
		t.Fatal(err)
	}
	createdAccount, err := f.app.FindFirstRecordByFilter("accounts",
		"company = {:company} && name = {:name}",
		map[string]any{"company": company.Id, "name": "WA Sales Tax Payable"})
	if err != nil || createdAccount.GetString("subtype") != "tax_payable" {
		t.Fatalf("auto-created payable account = %v, err=%v", createdAccount, err)
	}
	if createdAccount.GetString("code") != "2210" {
		t.Fatalf("auto-created payable code = %q, want 2210", createdAccount.GetString("code"))
	}
}

func TestReferenceListStaffWritesAreTenantScopedAndLeaseGuarded(t *testing.T) {
	f := newTemplateRouteFixture(t)
	baseA := web.APIPrefix + "/companies/template-fixture/reference-lists/payment-terms"
	baseB := web.APIPrefix + "/companies/other-fixture/reference-lists/payment-terms"

	createdA := f.do(t, http.MethodPost, baseA, `{"name":"Net 30","days":30,"is_active":true}`, nil, http.StatusCreated)
	termA := referenceListPublicID(t, createdA)
	createdB := f.do(t, http.MethodPost, baseB, `{"name":"Other tenant","days":10,"is_active":true}`, nil, http.StatusCreated)
	termB := referenceListPublicID(t, createdB)

	// A record id from another tenant must not resolve, even though the caller
	// is a member of that company.
	f.do(t, http.MethodPut, fmt.Sprintf("%s/%d", baseA, termB),
		`{"name":"Hijacked","days":1,"is_active":true}`, nil, http.StatusNotFound)

	f.doAs(t, f.customToken, http.MethodGet, baseA, "", nil, http.StatusForbidden)
	f.doAs(t, f.customToken, http.MethodPost, baseA, `{"name":"Nope","days":1}`, nil, http.StatusForbidden)

	lease := f.do(t, http.MethodPost, web.APIPrefix+"/companies/template-fixture/edit-locks",
		fmt.Sprintf(`{"resource":"payment_terms","record_id":%q}`, termRecordID(t, f.app, termA)), nil, http.StatusOK)
	var leaseBody struct {
		Acquired bool   `json:"acquired"`
		Token    string `json:"token"`
		Version  string `json:"version"`
	}
	if err := json.Unmarshal(lease.Body.Bytes(), &leaseBody); err != nil {
		t.Fatal(err)
	}
	if !leaseBody.Acquired {
		t.Fatalf("lease not acquired: %s", lease.Body)
	}

	// Another staff member cannot write while the owner holds the lease.
	locked := f.doAs(t, f.clerkToken, http.MethodPut, fmt.Sprintf("%s/%d", baseA, termA),
		`{"name":"Blocked","days":1,"is_active":true}`, nil, http.StatusLocked)
	if locked.Header().Get("Retry-After") == "" {
		t.Fatal("423 response is missing Retry-After")
	}
	// A stale token/version is a reloadable conflict, not a 500.
	f.doAs(t, f.clerkToken, http.MethodPut, fmt.Sprintf("%s/%d", baseA, termA),
		`{"name":"Stale","days":1,"is_active":true}`,
		map[string]string{"X-Edit-Lock-Token": strings.Repeat("z", 40), "X-Edit-Lock-Version": strings.Repeat("y", 20)},
		http.StatusConflict)

	// Deleting while holding the caller's own lease must work.
	f.do(t, http.MethodDelete, fmt.Sprintf("%s/%d", baseA, termA), "", map[string]string{
		"X-Edit-Lock-Token": leaseBody.Token, "X-Edit-Lock-Version": leaseBody.Version,
	}, http.StatusNoContent)

	list := f.do(t, http.MethodGet, baseA, "", nil, http.StatusOK)
	if strings.Contains(list.Body.String(), "Net 30") {
		t.Fatalf("deleted term still listed: %s", list.Body)
	}
}

func TestJournalTemplateRoutesTenantAndSectionGuards(t *testing.T) {
	f := newTemplateRouteFixture(t)
	base := web.APIPrefix + "/companies/template-fixture"
	f.do(t, http.MethodPost, base+"/accounts", `{"code":"1000","name":"Cash","subtype":"bank","active":true}`, nil, http.StatusCreated)
	f.do(t, http.MethodPost, base+"/accounts", `{"code":"4000","name":"Sales","subtype":"income","active":true}`, nil, http.StatusCreated)

	templates := base + "/journal-entry-templates"
	created := f.do(t, http.MethodPost, templates, `{
		"name":"Monthly rent",
		"is_active":true,
		"lines":[
			{"account_id":1,"debit":"10.00"},
			{"account_id":2,"credit":"10.00"}
		]}`, nil, http.StatusCreated)
	var template struct {
		ID int64 `json:"id"`
	}
	if err := json.Unmarshal(created.Body.Bytes(), &template); err != nil {
		t.Fatal(err)
	}

	otherBase := web.APIPrefix + "/companies/other-fixture/journal-entry-templates"
	f.do(t, http.MethodGet, fmt.Sprintf("%s/%d", otherBase, template.ID), "", nil, http.StatusNotFound)
	f.do(t, http.MethodDelete, fmt.Sprintf("%s/%d", otherBase, template.ID), "", nil, http.StatusNotFound)
	f.doAs(t, f.customToken, http.MethodGet, templates, "", nil, http.StatusForbidden)

	// A line account from another company is refused.
	otherAccount := f.do(t, http.MethodPost, web.APIPrefix+"/companies/other-fixture/accounts",
		`{"code":"1000","name":"Other Cash","subtype":"bank","active":true}`, nil, http.StatusCreated)
	var other struct {
		ID int64 `json:"id"`
	}
	if err := json.Unmarshal(otherAccount.Body.Bytes(), &other); err != nil {
		t.Fatal(err)
	}
	f.do(t, http.MethodPost, templates, fmt.Sprintf(`{"name":"Cross","lines":[{"account_id":%d,"debit":"1.00"}]}`, other.ID),
		nil, http.StatusUnprocessableEntity)

	// A line with both sides set is refused rather than silently dropped.
	dual := f.do(t, http.MethodPost, templates, `{
		"name":"Dual sided",
		"lines":[
			{"account_id":1,"debit":"5.00","credit":"5.00"},
			{"account_id":2,"credit":"5.00"}
		]}`, nil, http.StatusCreated)
	var dualTemplate struct {
		ID int64 `json:"id"`
	}
	if err := json.Unmarshal(dual.Body.Bytes(), &dualTemplate); err != nil {
		t.Fatal(err)
	}
	f.do(t, http.MethodPost, fmt.Sprintf("%s/%d/journal-drafts", templates, dualTemplate.ID),
		`{"date":"2026-04-15"}`, nil, http.StatusUnprocessableEntity)

	// An inactive template cannot be applied.
	f.do(t, http.MethodPut, fmt.Sprintf("%s/%d", templates, template.ID),
		`{"name":"Monthly rent","is_active":false,"lines":[{"account_id":1,"debit":"10.00"},{"account_id":2,"credit":"10.00"}]}`,
		nil, http.StatusOK)
	f.do(t, http.MethodPost, fmt.Sprintf("%s/%d/journal-drafts", templates, template.ID), `{"date":"2026-04-15"}`,
		nil, http.StatusUnprocessableEntity)
}

func referenceListPublicID(t *testing.T, body *httptest.ResponseRecorder) int64 {
	t.Helper()
	var parsed struct {
		Data struct {
			ID int64 `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body.Body.Bytes(), &parsed); err != nil {
		t.Fatalf("decode reference row: %v; body=%s", err, body.Body)
	}
	if parsed.Data.ID < 1 {
		t.Fatalf("missing reference row id: %s", body.Body)
	}
	return parsed.Data.ID
}

func termRecordID(t *testing.T, app core.App, publicID int64) string {
	t.Helper()
	rec, err := app.FindFirstRecordByFilter("payment_terms", "public_id = {:id}", dbx.Params{"id": publicID})
	if err != nil {
		t.Fatal(err)
	}
	return rec.Id
}

func TestItemCategoryHierarchyAndTaxAuthorityCatalog(t *testing.T) {
	f := newTemplateRouteFixture(t)
	base := web.APIPrefix + "/companies/template-fixture/reference-lists"
	categories := base + "/item-categories"
	other := web.APIPrefix + "/companies/other-fixture/reference-lists/item-categories"

	first := f.do(t, http.MethodPost, categories, `{"name":"Hardware"}`, nil, http.StatusCreated)
	var parent struct {
		Data struct {
			ID       int64  `json:"id"`
			Name     string `json:"name"`
			IsActive bool   `json:"is_active"`
		} `json:"data"`
	}
	if err := json.Unmarshal(first.Body.Bytes(), &parent); err != nil {
		t.Fatal(err)
	}
	if parent.Data.ID < 1 || !parent.Data.IsActive {
		t.Fatalf("created category = %+v", parent)
	}
	f.do(t, http.MethodPost, categories, `{"name":""}`, nil, http.StatusUnprocessableEntity)
	f.do(t, http.MethodPost, categories, `{"name":"Bad parent","parent_id":999999}`, nil, http.StatusUnprocessableEntity)
	f.do(t, http.MethodPost, other, `{"name":"Other company"}`, nil, http.StatusCreated)

	child := f.do(t, http.MethodPost, categories,
		`{"name":"Fasteners","parent_id":`+jsonID(parent.Data.ID)+`,"is_active":false}`, nil, http.StatusCreated)
	var childBody struct {
		Data struct {
			ID       int64 `json:"id"`
			ParentID int64 `json:"parent_id"`
			IsActive bool  `json:"is_active"`
		} `json:"data"`
	}
	if err := json.Unmarshal(child.Body.Bytes(), &childBody); err != nil {
		t.Fatal(err)
	}
	if childBody.Data.ParentID != parent.Data.ID || childBody.Data.IsActive {
		t.Fatalf("child category = %+v", childBody)
	}
	hierarchy := f.do(t, http.MethodGet, categories, "", nil, http.StatusOK)
	if !strings.Contains(hierarchy.Body.String(), `"parent_name":"Hardware"`) {
		t.Fatalf("category projection = %s", hierarchy.Body)
	}

	lockCategory := func(publicID int64) map[string]string {
		t.Helper()
		lease := f.do(t, http.MethodPost, web.APIPrefix+"/companies/template-fixture/edit-locks",
			fmt.Sprintf(`{"resource":"item_categories","record_id":%q}`, itemCategoryRecordID(t, f.app, publicID)), nil, http.StatusOK)
		var leaseBody struct {
			Token   string `json:"token"`
			Version string `json:"version"`
		}
		if err := json.Unmarshal(lease.Body.Bytes(), &leaseBody); err != nil {
			t.Fatal(err)
		}
		return map[string]string{"X-Edit-Lock-Token": leaseBody.Token, "X-Edit-Lock-Version": leaseBody.Version}
	}
	selfParent := f.do(t, http.MethodPut, categories+"/"+jsonID(childBody.Data.ID),
		`{"name":"Fasteners","parent_id":`+jsonID(childBody.Data.ID)+`}`, lockCategory(childBody.Data.ID), http.StatusUnprocessableEntity)
	if !strings.Contains(selfParent.Body.String(), "own parent") {
		t.Fatalf("self-parent response = %s", selfParent.Body)
	}
	f.do(t, http.MethodPut, categories+"/"+jsonID(parent.Data.ID),
		`{"name":"Hardware","parent_id":`+jsonID(childBody.Data.ID)+`}`, lockCategory(parent.Data.ID), http.StatusUnprocessableEntity)
	f.do(t, http.MethodPut, categories+"/"+jsonID(childBody.Data.ID),
		`{"name":"Fasteners","parent_id":null,"is_active":true}`, lockCategory(childBody.Data.ID), http.StatusOK)

	read := f.do(t, http.MethodGet, categories, "", nil, http.StatusOK)
	if !strings.Contains(read.Body.String(), `"is_active":true`) {
		t.Fatalf("category projection = %s", read.Body)
	}
	// The other company may not be used as a parent from this tenant.
	otherPage := f.do(t, http.MethodGet, other, "", nil, http.StatusOK)
	var otherRows struct {
		Items []struct {
			ID int64 `json:"id"`
		} `json:"items"`
	}
	if err := json.Unmarshal(otherPage.Body.Bytes(), &otherRows); err != nil || len(otherRows.Items) != 1 {
		t.Fatalf("other categories = %s err=%v", otherPage.Body, err)
	}
	f.do(t, http.MethodPut, categories+"/"+jsonID(childBody.Data.ID),
		`{"name":"Fasteners","parent_id":`+jsonID(otherRows.Items[0].ID)+`}`, lockCategory(childBody.Data.ID), http.StatusUnprocessableEntity)

	// Delete follows Laravel's rule: a category still used by an item or by a
	// sub-category is refused, and another company's id is a 404.
	f.do(t, http.MethodPut, categories+"/"+jsonID(childBody.Data.ID),
		`{"name":"Fasteners","parent_id":`+jsonID(parent.Data.ID)+`,"is_active":true}`, lockCategory(childBody.Data.ID), http.StatusOK)
	f.do(t, http.MethodDelete, categories+"/"+jsonID(parent.Data.ID), "", nil, http.StatusUnprocessableEntity)
	f.do(t, http.MethodDelete, categories+"/"+jsonID(otherRows.Items[0].ID), "", nil, http.StatusNotFound)
	f.doAs(t, f.customToken, http.MethodDelete, categories+"/"+jsonID(parent.Data.ID), "", nil, http.StatusForbidden)
	fixtureCompany, err := f.app.FindFirstRecordByFilter("companies", "slug = 'template-fixture'")
	if err != nil {
		t.Fatal(err)
	}
	usedItem := saveJournalRouteRecord(t, f.app, "items", map[string]any{
		"public_id": 9001, "company": fixtureCompany.Id, "name": "Bolt", "type": "service", "is_active": true,
		"item_category": itemCategoryRecordID(t, f.app, childBody.Data.ID),
	})
	f.do(t, http.MethodDelete, categories+"/"+jsonID(childBody.Data.ID), "", nil, http.StatusUnprocessableEntity)
	if err := f.app.Delete(usedItem); err != nil {
		t.Fatal(err)
	}
	f.do(t, http.MethodDelete, categories+"/"+jsonID(childBody.Data.ID), "", nil, http.StatusNoContent)
	f.do(t, http.MethodDelete, categories+"/"+jsonID(parent.Data.ID), "", nil, http.StatusNoContent)

	// The US authority catalog suggests every state except the ones already
	// set up, and pre-fills the agencies page rather than creating anything.
	f.doAs(t, f.customToken, http.MethodGet, base+"/tax-authorities", "", nil, http.StatusForbidden)
	f.doAs(t, "", http.MethodGet, base+"/tax-authorities", "", nil, http.StatusUnauthorized)
	catalog := f.do(t, http.MethodGet, base+"/tax-authorities", "", nil, http.StatusOK)
	if !strings.Contains(catalog.Body.String(), `"key":"US-CA"`) ||
		!strings.Contains(catalog.Body.String(), `"account_name":"California Sales Tax Payable"`) {
		t.Fatalf("authority catalog = %s", catalog.Body)
	}
	f.do(t, http.MethodPost, base+"/tax-agencies",
		`{"name":"California Department of Revenue","registration_number":"","payable_account_name":"California Sales Tax Payable"}`, nil, http.StatusCreated)
	catalog = f.do(t, http.MethodGet, base+"/tax-authorities", "", nil, http.StatusOK)
	if strings.Contains(catalog.Body.String(), `"key":"US-CA"`) {
		t.Fatalf("catalog still offers an existing agency: %s", catalog.Body)
	}
}

func itemCategoryRecordID(t *testing.T, app core.App, publicID int64) string {
	t.Helper()
	rec, err := app.FindFirstRecordByFilter("item_categories", "public_id = {:id}", map[string]any{"id": publicID})
	if err != nil {
		t.Fatal(err)
	}
	return rec.Id
}

// TestJournalTemplateLineTaxCode proves the template line's tax code is stored
// and returned, the Laravel column the port was missing.
func TestJournalTemplateLineTaxCode(t *testing.T) {
	f := newTemplateRouteFixture(t)
	base := web.APIPrefix + "/companies/template-fixture"
	f.do(t, http.MethodPost, base+"/accounts", `{"code":"1000","name":"Cash","subtype":"bank","active":true}`, nil, http.StatusCreated)
	f.do(t, http.MethodPost, base+"/accounts", `{"code":"4000","name":"Sales","subtype":"income","active":true}`, nil, http.StatusCreated)
	company, err := f.app.FindFirstRecordByFilter("companies", "slug = 'template-fixture'")
	if err != nil {
		t.Fatal(err)
	}
	saveJournalRouteRecord(t, f.app, "tax_codes", map[string]any{
		"company": company.Id, "public_id": 81, "code": "ST", "name": "State tax",
		"rate": "5", "is_recoverable": true, "is_active": true, "applies_to": "both",
	})
	templates := base + "/journal-entry-templates"
	created := f.do(t, http.MethodPost, templates, `{
		"name":"Tax-coded template","is_active":true,
		"lines":[
			{"account_id":1,"debit":"10.00","tax_code_id":81},
			{"account_id":2,"credit":"10.00"}
		]}`, nil, http.StatusCreated)
	var template struct {
		ID    int64 `json:"id"`
		Lines []struct {
			TaxCodeID int64 `json:"tax_code_id"`
		} `json:"lines"`
	}
	if err := json.Unmarshal(created.Body.Bytes(), &template); err != nil {
		t.Fatal(err)
	}
	if len(template.Lines) != 2 || template.Lines[0].TaxCodeID != 81 || template.Lines[1].TaxCodeID != 0 {
		t.Fatalf("template tax codes = %+v", template.Lines)
	}
	detail := f.do(t, http.MethodGet, fmt.Sprintf("%s/%d", templates, template.ID), "", nil, http.StatusOK)
	if !strings.Contains(detail.Body.String(), `"tax_code_id":81`) {
		t.Fatalf("detail missing tax code: %s", detail.Body)
	}
	// A tax code from another company is refused.
	other := saveJournalRouteRecord(t, f.app, "tax_codes", map[string]any{
		"company": f.otherCompany.Id, "public_id": 82, "code": "OT", "name": "Other tax",
		"rate": "5", "is_recoverable": true, "is_active": true, "applies_to": "both",
	})
	_ = other
	bad := f.do(t, http.MethodPost, templates, `{
		"name":"Bad tax template","is_active":true,
		"lines":[
			{"account_id":1,"debit":"10.00","tax_code_id":82},
			{"account_id":2,"credit":"10.00"}
		]}`, nil, http.StatusUnprocessableEntity)
	if !strings.Contains(bad.Body.String(), "tax_code_id") {
		t.Fatalf("foreign tax code error = %s", bad.Body)
	}
}
