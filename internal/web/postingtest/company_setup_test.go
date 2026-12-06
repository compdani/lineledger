package postingtest

import (
	"context"
	"encoding/json"
	"errors"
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
	"github.com/compdani/lineledger/internal/editlock"
	"github.com/compdani/lineledger/internal/ledger"
	"github.com/compdani/lineledger/internal/web"
	_ "github.com/compdani/lineledger/migrations"
)

type companyTestEnv struct {
	app     core.App
	mux     http.Handler
	staff   *core.Record
	token   string
	policy  *access.Access
	service *companies.Service
}

func newCompanyTestEnv(t *testing.T) *companyTestEnv {
	t.Helper()
	app := core.NewBaseApp(core.BaseAppConfig{DataDir: migratedTemplate(t)})
	if err := app.Bootstrap(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = app.ClearBootstrap() })
	app.Settings().Logs.MaxDays = 7
	if err := app.RunAppMigrations(); err != nil {
		t.Fatal(err)
	}
	policy := access.New()
	router, err := apis.NewRouter(app)
	if err != nil {
		t.Fatal(err)
	}
	web.RegisterCompanyRoutes(router, policy, companies.New(app, policy))
	web.RegisterCompanyFeatureRoutes(router, policy)
	web.RegisterInvoiceSettingsRoutes(router, policy, companies.New(app, policy))
	web.RegisterWorkspaceRoutes(router, policy)
	web.RegisterReportingRoutes(router, policy)
	web.RegisterInvitationRoutes(router, policy)
	journals := ledger.NewService(app, policy)
	web.RegisterAccountRoutes(router, policy, journals)
	web.RegisterPayrollRoutes(router, policy, journals)
	mux, err := router.BuildMux()
	if err != nil {
		t.Fatal(err)
	}
	staff := saveJournalRouteRecord(t, app, "users", map[string]any{
		"name": "Setup Owner", "email": "setup-owner@example.test", "password": "Example!12345",
		"verified": true, "active": true,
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
	return &companyTestEnv{app: app, mux: mux, staff: staff, token: token, policy: policy, service: companies.New(app, policy)}
}

func (env *companyTestEnv) doJSON(t *testing.T, method, path, body string, want int) map[string]any {
	t.Helper()
	return env.doJSONRaw(t, method, path, body, "", "", want)
}

func (env *companyTestEnv) doJSONRaw(t *testing.T, method, path, body, lockToken, lockVersion string, want int) map[string]any {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+env.token)
	if lockToken != "" {
		req.Header.Set("X-Edit-Lock-Token", lockToken)
	}
	if lockVersion != "" {
		req.Header.Set("X-Edit-Lock-Version", lockVersion)
	}
	res := httptest.NewRecorder()
	env.mux.ServeHTTP(res, req)
	if res.Code != want {
		t.Fatalf("%s %s: got %d want %d: %s", method, path, res.Code, want, res.Body)
	}
	if res.Body.Len() == 0 {
		return map[string]any{}
	}
	var payload map[string]any
	if err := json.Unmarshal(res.Body.Bytes(), &payload); err != nil {
		t.Fatalf("%s %s: invalid JSON: %v: %s", method, path, err, res.Body)
	}
	return payload
}

type companyDefaultsGolden struct {
	Evidence struct {
		Company struct {
			Name                 string         `json:"name"`
			Slug                 string         `json:"slug"`
			AddressCountry       string         `json:"address_country"`
			AddressRegion        string         `json:"address_region"`
			CurrencyCode         string         `json:"currency_code"`
			FiscalYearStartMonth int            `json:"fiscal_year_start_month"`
			Timezone             string         `json:"timezone"`
			Onboarding           map[string]any `json:"onboarding"`
		} `json:"company"`
		Accounts []struct {
			Code          string `json:"code"`
			Name          string `json:"name"`
			Type          string `json:"type"`
			Subtype       string `json:"subtype"`
			NormalBalance string `json:"normal_balance"`
			IsSystem      bool   `json:"is_system"`
			Description   string `json:"description"`
			ParentCode    string `json:"parent_code"`
		} `json:"accounts"`
		PaymentTerms []struct {
			Name     string `json:"name"`
			Days     int64  `json:"days"`
			IsActive bool   `json:"is_active"`
		} `json:"payment_terms"`
		PaymentMethods []struct {
			Name     string `json:"name"`
			IsCheque bool   `json:"is_cheque"`
			IsCard   bool   `json:"is_card"`
			IsActive bool   `json:"is_active"`
		} `json:"payment_methods"`
		TaxAgencies []struct {
			Name               string `json:"name"`
			RegistrationNumber string `json:"registration_number"`
			PayableAccountCode string `json:"payable_account_code"`
			IsActive           bool   `json:"is_active"`
		} `json:"tax_agencies"`
		TaxCodes []struct {
			Code            string `json:"code"`
			Name            string `json:"name"`
			RateBasisPoints int64  `json:"rate_basis_points"`
			IsRecoverable   bool   `json:"is_recoverable"`
			AppliesTo       string `json:"applies_to"`
			Agency          string `json:"agency"`
			IsActive        bool   `json:"is_active"`
		} `json:"tax_codes"`
		InventoryDefaults struct {
			InventoryAssetAccountCode string `json:"inventory_asset_account_code"`
			COGSAccountCode           string `json:"cogs_account_code"`
		} `json:"inventory_defaults"`
		Capabilities map[string]bool `json:"capabilities"`
	} `json:"evidence"`
}

func TestUSCompanyCreationSeedsLaravelGoldenDefaults(t *testing.T) {
	env := newCompanyTestEnv(t)
	var golden companyDefaultsGolden
	readReportOracle(t, "company-defaults-us", &golden)

	created := env.doJSON(t, http.MethodPost, "/api/lineledger/companies", `{
		"name":"Cedar Ridge Trading",
		"region":"WA",
		"currency_code":"USD",
		"fiscal_year_start_month":1,
		"start_mode":"fresh",
		"start_date":"2026-01-01"
	}`, http.StatusCreated)

	for field, want := range map[string]any{
		"name":                    golden.Evidence.Company.Name,
		"slug":                    golden.Evidence.Company.Slug,
		"country":                 golden.Evidence.Company.AddressCountry,
		"region":                  golden.Evidence.Company.AddressRegion,
		"currency_code":           golden.Evidence.Company.CurrencyCode,
		"fiscal_year_start_month": float64(golden.Evidence.Company.FiscalYearStartMonth),
		"timezone":                golden.Evidence.Company.Timezone,
		"accounting_basis":        companies.BasisAccrual,
	} {
		if created[field] != want {
			t.Fatalf("created company %s = %#v, want %#v", field, created[field], want)
		}
	}
	if created["next"] != "/cedar-ridge-trading/dashboard" {
		t.Fatalf("created next = %#v", created["next"])
	}
	capabilities, ok := created["capabilities"].(map[string]any)
	if !ok || capabilities["form_1099"] != true || capabilities["vendor_1099_tracking"] != true {
		t.Fatalf("created capabilities = %#v", created["capabilities"])
	}
	companyID := created["id"].(string)

	// The creator is the owner of the new company.
	membership, err := env.app.FindFirstRecordByFilter("company_members",
		"company = {:company} && user = {:user}", dbx.Params{"company": companyID, "user": env.staff.Id})
	if err != nil {
		t.Fatal(err)
	}
	if membership.GetString("role") != string(auth.RoleOwner) || !membership.GetBool("active") {
		t.Fatalf("membership role=%q active=%v", membership.GetString("role"), membership.GetBool("active"))
	}
	company, err := env.app.FindRecordById("companies", companyID)
	if err != nil {
		t.Fatal(err)
	}
	if company.GetDateTime("setup_completed_at").IsZero() {
		t.Fatal("setup_completed_at must be set")
	}
	var settings map[string]any
	if err := company.UnmarshalJSONField("settings", &settings); err != nil {
		t.Fatal(err)
	}
	if settings["accounting_basis"] != companies.BasisAccrual {
		t.Fatalf("settings accounting_basis = %#v", settings["accounting_basis"])
	}
	onboarding, ok := settings["onboarding"].(map[string]any)
	if !ok || onboarding["enabled"] != golden.Evidence.Company.Onboarding["enabled"] ||
		onboarding["dismissed"] != golden.Evidence.Company.Onboarding["dismissed"] {
		t.Fatalf("settings onboarding = %#v", settings["onboarding"])
	}
	completed, ok := onboarding["completed"].([]any)
	if !ok || len(completed) != 0 {
		t.Fatalf("settings onboarding completed = %#v", onboarding["completed"])
	}

	assertChartMatchesGolden(t, env.app, companyID, golden)
	seeded, err := env.app.CountRecords("accounts", dbx.HashExp{"company": companyID})
	if err != nil {
		t.Fatal(err)
	}
	rows := observedRouteAudits(t, env.app, companyID, "account.created")
	if int64(len(rows)) != seeded || seeded == 0 {
		t.Fatalf("seeded %d accounts with %d audit rows", seeded, len(rows))
	}
	for _, row := range rows {
		attributes := row.payload(t).Attributes
		if row.ActorID != env.staff.Id || attributes["company_id"] != companyID || attributes["name"] == "" {
			t.Fatalf("seeded account attribution = %+v, attributes = %+v", row, attributes)
		}
	}

	assertLookupsMatchGolden(t, env.app, companyID, golden)
	// The observer's setInventoryDefaults wiring: posting looks these up by
	// company column, so a new company must point at its system inventory and
	// COGS accounts.
	for column, subtype := range map[string]string{
		"default_inventory_asset_account": "inventory",
		"default_cogs_account":            "cost_of_goods_sold",
	} {
		accountID := company.GetString(column)
		if accountID == "" {
			t.Fatalf("%s is not wired after creation", column)
		}
		account, err := env.app.FindRecordById(ledger.CollectionAccounts, accountID)
		if err != nil {
			t.Fatal(err)
		}
		if account.GetString("company") != companyID || account.GetString("subtype") != subtype || !account.GetBool("is_system") {
			t.Fatalf("%s = %s/%s/%v", column, account.GetString("company"), account.GetString("subtype"), account.GetBool("is_system"))
		}
	}
}

func TestUSImportCompanySeedsOnlyThePostingCore(t *testing.T) {
	env := newCompanyTestEnv(t)
	var golden companyDefaultsGolden
	readReportOracle(t, "company-defaults-us", &golden)

	created := env.doJSON(t, http.MethodPost, "/api/lineledger/companies", `{
		"name":"Import Ready Co",
		"region":"TX",
		"start_mode":"import",
		"import_mode":"full_history"
	}`, http.StatusCreated)
	if created["next"] != "/import-ready-co/import-from-quickbooks?mode=full_history" {
		t.Fatalf("created next = %#v", created["next"])
	}
	companyID := created["id"].(string)
	records, err := env.app.FindRecordsByFilter(ledger.CollectionAccounts,
		"company = {:company}", "code", 0, 0, dbx.Params{"company": companyID})
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != len(companies.USCoreChart()) {
		t.Fatalf("import company accounts = %d, want %d", len(records), len(companies.USCoreChart()))
	}
	for i, seed := range companies.USCoreChart() {
		if records[i].GetString("code") != seed.Code || records[i].GetString("name") != seed.Name {
			t.Fatalf("account %d = %s %s, want %s %s", i,
				records[i].GetString("code"), records[i].GetString("name"), seed.Code, seed.Name)
		}
	}
	// Payment terms, methods and sales tax still seed for the import branch.
	assertLookupsMatchGolden(t, env.app, companyID, golden)
}

func TestCompanySlugRulesReservedNamesAndDuplicates(t *testing.T) {
	env := newCompanyTestEnv(t)
	for _, row := range []map[string]any{
		{"name": "Acme One", "slug": "acme-1", "fiscal_year_start_month": 1},
		{"name": "Acme Ten", "slug": "acme-10", "fiscal_year_start_month": 1},
		{"name": "Acme Gone", "slug": "acme-5", "fiscal_year_start_month": 1, "deleted_at": time.Now().UTC()},
	} {
		saveJournalRouteRecord(t, env.app, "companies", row)
	}
	created := env.doJSON(t, http.MethodPost, "/api/lineledger/companies",
		`{"name":"Acme","region":"CA","start_mode":"fresh"}`, http.StatusCreated)
	if created["slug"] != "acme-11" {
		t.Fatalf("duplicate slug = %#v, want acme-11", created["slug"])
	}
	second := env.doJSON(t, http.MethodPost, "/api/lineledger/companies",
		`{"name":"Acme","region":"CA","start_mode":"fresh"}`, http.StatusCreated)
	if second["slug"] != "acme-12" {
		t.Fatalf("second duplicate slug = %#v, want acme-12", second["slug"])
	}

	reserved := env.doJSON(t, http.MethodPost, "/api/lineledger/companies",
		`{"name":"Settings","region":"CA"}`, http.StatusUnprocessableEntity)
	if fields, ok := reserved["errors"].(map[string]any); !ok || fields["name"] == nil {
		t.Fatalf("reserved name errors = %#v", reserved["errors"])
	}

	invalid := env.doJSON(t, http.MethodPost, "/api/lineledger/companies", `{
		"name":"Bad Co","region":"QC","currency_code":"JPY","fiscal_year_start_month":13,
		"timezone":"Mars/Base","accounting_basis":"modified","start_mode":"import","import_mode":"partial"
	}`, http.StatusUnprocessableEntity)
	fields, ok := invalid["errors"].(map[string]any)
	if !ok {
		t.Fatalf("validation errors = %#v", invalid)
	}
	for _, key := range []string{"region", "currency_code", "fiscal_year_start_month", "timezone", "accounting_basis", "import_mode"} {
		if fields[key] == nil {
			t.Fatalf("missing validation error for %s: %#v", key, fields)
		}
	}
}

func TestCompanySettingsReadUpdateOwnerAndStaleGuard(t *testing.T) {
	env := newCompanyTestEnv(t)
	recordCompanyStepUp(t, env.app, env.token)
	created := env.doJSON(t, http.MethodPost, "/api/lineledger/companies",
		`{"name":"Cedar Ridge Trading","region":"WA","start_mode":"fresh"}`, http.StatusCreated)
	slug := created["slug"].(string)
	updated := created["updated"].(string)

	settings := env.doJSON(t, http.MethodGet, "/api/lineledger/companies/"+slug+"/settings", "", http.StatusOK)
	if settings["name"] != "Cedar Ridge Trading" || settings["accounting_basis"] != "accrual" ||
		settings["lock_date"] != "" || settings["warn_date"] != "" {
		t.Fatalf("settings = %#v", settings)
	}
	if settings["updated"] != updated {
		t.Fatalf("settings updated = %#v, want %#v", settings["updated"], updated)
	}

	saved := env.doJSON(t, http.MethodPut, "/api/lineledger/companies/"+slug+"/settings", `{
		"name":"Cedar Ridge Holdings",
		"region":"OR",
		"currency_code":"USD",
		"fiscal_year_start_month":7,
		"timezone":"America/Los_Angeles",
		"accounting_basis":"cash",
		"lock_date":"2026-01-31",
		"lock_mode":"warn",
		"warn_date":"2026-02-28",
		"expected_updated":"`+updated+`"
	}`, http.StatusOK)
	if saved["name"] != "Cedar Ridge Holdings" || saved["slug"] != "cedar-ridge-holdings" {
		t.Fatalf("saved name/slug = %#v %#v", saved["name"], saved["slug"])
	}
	if saved["region"] != "OR" || saved["fiscal_year_start_month"] != float64(7) ||
		saved["accounting_basis"] != "cash" || saved["lock_date"] != "2026-01-31" ||
		saved["lock_mode"] != "warn" || saved["warn_date"] != "2026-02-28" {
		t.Fatalf("saved settings = %#v", saved)
	}

	// The renamed company is reachable under the new slug.
	if got := env.doJSON(t, http.MethodGet, "/api/lineledger/companies/cedar-ridge-holdings/settings", "", http.StatusOK); got["name"] != "Cedar Ridge Holdings" {
		t.Fatalf("renamed lookup = %#v", got)
	}

	stale := env.doJSON(t, http.MethodPut, "/api/lineledger/companies/cedar-ridge-holdings/settings", `{
		"name":"Stale Edit","expected_updated":"`+updated+`"
	}`, http.StatusConflict)
	if stale["message"] == nil {
		t.Fatalf("stale response = %#v", stale)
	}

	badMode := env.doJSON(t, http.MethodPut, "/api/lineledger/companies/cedar-ridge-holdings/settings", `{
		"lock_mode":"sometimes","expected_updated":"`+saved["updated"].(string)+`"
	}`, http.StatusUnprocessableEntity)
	if fields, ok := badMode["errors"].(map[string]any); !ok || fields["lock_mode"] == nil {
		t.Fatalf("lock mode validation = %#v", badMode)
	}

	// Changing the close-the-books behaviour is recorded on the audit trail.
	auditRows, err := env.app.FindRecordsByFilter("ll_audit_rows",
		"company = {:company} && action = 'period.lock_changed'", "", 0, 0,
		map[string]any{"company": created["id"].(string)})
	if err != nil || len(auditRows) != 1 {
		t.Fatalf("period.lock_changed rows = %d err=%v", len(auditRows), err)
	}
	if !strings.Contains(auditRows[0].GetString("payload"), `"mode_to":"warn"`) ||
		!strings.Contains(auditRows[0].GetString("payload"), `"mode_from":"block"`) {
		t.Fatalf("lock audit payload = %s", auditRows[0].GetString("payload"))
	}

	badWarn := env.doJSON(t, http.MethodPut, "/api/lineledger/companies/cedar-ridge-holdings/settings", `{
		"lock_date":"2026-03-31","warn_date":"2026-02-01","expected_updated":"`+saved["updated"].(string)+`"
	}`, http.StatusUnprocessableEntity)
	if fields, ok := badWarn["errors"].(map[string]any); !ok || fields["warn_date"] == nil {
		t.Fatalf("warn date validation = %#v", badWarn)
	}

	// An admin (settings section, not owner) may view and update the general
	// settings (Laravel's CompanyPolicy grants company:update to Admin), but
	// may not manage members: only Owner holds member:update.
	admin := saveJournalRouteRecord(t, env.app, "users", map[string]any{
		"name": "Company Admin", "email": "company-admin@example.test", "password": "Example!12345",
		"verified": true, "active": true,
	})
	saveJournalRouteRecord(t, env.app, "company_members", map[string]any{
		"company": created["id"].(string), "user": admin.Id, "role": string(auth.RoleAdmin), "active": true,
	})
	for _, doc := range access.DefaultOptions().RequiredLegalDocs {
		saveJournalRouteRecord(t, env.app, "legal_acceptances", map[string]any{
			"user": admin.Id, "document_key": doc.Key, "version": doc.Version,
			"accepted_at": time.Now().UTC(),
		})
	}
	adminToken, err := admin.NewAuthToken()
	if err != nil {
		t.Fatal(err)
	}
	recordCompanyStepUp(t, env.app, adminToken)
	req := httptest.NewRequest(http.MethodGet, "/api/lineledger/companies/cedar-ridge-holdings/settings", nil)
	req.Header.Set("Authorization", "Bearer "+adminToken)
	res := httptest.NewRecorder()
	env.mux.ServeHTTP(res, req)
	if res.Code != http.StatusOK {
		t.Fatalf("admin settings read status = %d: %s", res.Code, res.Body)
	}
	var adminSettings map[string]any
	if err := json.Unmarshal(res.Body.Bytes(), &adminSettings); err != nil {
		t.Fatal(err)
	}
	adminUpdated, _ := adminSettings["updated"].(string)
	req = httptest.NewRequest(http.MethodPut, "/api/lineledger/companies/cedar-ridge-holdings/settings",
		strings.NewReader(`{"features_inventory":true,"expected_updated":"`+adminUpdated+`"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+adminToken)
	res = httptest.NewRecorder()
	env.mux.ServeHTTP(res, req)
	if res.Code != http.StatusOK {
		t.Fatalf("admin settings write status = %d: %s", res.Code, res.Body)
	}
	// The AI-write switch stays Owner-only, in both directions, through the
	// route and the service.
	setWrites := func(enabled bool) {
		t.Helper()
		record, err := env.app.FindRecordById("companies", created["id"].(string))
		if err != nil {
			t.Fatal(err)
		}
		stored := map[string]any{}
		_ = record.UnmarshalJSONField("settings", &stored)
		stored["mcp"] = map[string]any{"agentic_writes": enabled}
		record.Set("settings", stored)
		if err := env.app.Save(record); err != nil {
			t.Fatal(err)
		}
	}
	adminPrincipal, err := env.policy.ResolvePrincipal(env.app, admin)
	if err != nil {
		t.Fatal(err)
	}
	ownerPrincipal, err := env.policy.ResolvePrincipal(env.app, env.staff)
	if err != nil {
		t.Fatal(err)
	}
	for _, stored := range []bool{false, true} {
		setWrites(stored)
		flipped := !stored
		if _, err := env.service.UpdateSettings(context.Background(), adminPrincipal, "cedar-ridge-holdings",
			companies.UpdateInput{AgenticWrites: &flipped}, nil); !errors.Is(err, access.ErrPermissionDenied) {
			t.Fatalf("admin AI switch %t -> %t error = %v, want permission denied", stored, flipped, err)
		}
		if _, err := env.service.UpdateSettings(context.Background(), adminPrincipal, "cedar-ridge-holdings",
			companies.UpdateInput{AgenticWrites: &stored}, nil); errors.Is(err, access.ErrPermissionDenied) {
			t.Fatalf("admin resending the stored AI switch was refused")
		}
	}
	off := false
	current, err := env.service.GetSettings(context.Background(), ownerPrincipal, "cedar-ridge-holdings")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := env.service.UpdateSettings(context.Background(), ownerPrincipal, "cedar-ridge-holdings",
		companies.UpdateInput{AgenticWrites: &off, ExpectedUpdated: current.Updated}, nil); err != nil {
		t.Fatalf("owner AI switch off: %v", err)
	}
	req = httptest.NewRequest(http.MethodPut, "/api/lineledger/companies/cedar-ridge-holdings/settings", strings.NewReader(`{"agentic_writes":true}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+adminToken)
	res = httptest.NewRecorder()
	env.mux.ServeHTTP(res, req)
	if res.Code != http.StatusForbidden {
		t.Fatalf("admin AI switch status = %d: %s", res.Code, res.Body)
	}
	// An admin can invite, but never an owner.
	req = httptest.NewRequest(http.MethodPost, "/api/lineledger/companies/cedar-ridge-holdings/invitations",
		strings.NewReader(`{"email":"new-owner@example.test","role":"owner"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+adminToken)
	res = httptest.NewRecorder()
	env.mux.ServeHTTP(res, req)
	if res.Code < 400 {
		t.Fatalf("admin invited an owner: %d: %s", res.Code, res.Body)
	}
	// Member management stays Owner-only.
	req = httptest.NewRequest(http.MethodPut, "/api/lineledger/companies/cedar-ridge-holdings/members/"+admin.Id,
		strings.NewReader(`{"role":"accountant"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+adminToken)
	res = httptest.NewRecorder()
	env.mux.ServeHTTP(res, req)
	if res.Code != http.StatusForbidden {
		t.Fatalf("admin member update status = %d: %s", res.Code, res.Body)
	}

	// A custom member with Settings may view the page but not save it; the
	// read-only flag is part of the payload so the Vue hides its controls.
	custom := saveJournalRouteRecord(t, env.app, "users", map[string]any{
		"name": "Custom Settings", "email": "custom-settings@example.test", "password": "Example!12345",
		"verified": true, "active": true,
	})
	saveJournalRouteRecord(t, env.app, "company_members", map[string]any{
		"company": created["id"].(string), "user": custom.Id, "role": string(auth.RoleCustom),
		"sections": []string{string(auth.SectionSettings)}, "active": true,
	})
	for _, doc := range access.DefaultOptions().RequiredLegalDocs {
		saveJournalRouteRecord(t, env.app, "legal_acceptances", map[string]any{
			"user": custom.Id, "document_key": doc.Key, "version": doc.Version,
			"accepted_at": time.Now().UTC(),
		})
	}
	customToken, err := custom.NewAuthToken()
	if err != nil {
		t.Fatal(err)
	}
	recordCompanyStepUp(t, env.app, customToken)
	req = httptest.NewRequest(http.MethodGet, "/api/lineledger/companies/cedar-ridge-holdings/settings", nil)
	req.Header.Set("Authorization", "Bearer "+customToken)
	res = httptest.NewRecorder()
	env.mux.ServeHTTP(res, req)
	if res.Code != http.StatusOK {
		t.Fatalf("custom settings read status = %d: %s", res.Code, res.Body)
	}
	var customSettings map[string]any
	if err := json.Unmarshal(res.Body.Bytes(), &customSettings); err != nil || customSettings["can_write"] != false {
		t.Fatalf("custom settings can_write = %#v", customSettings["can_write"])
	}
	// The service layer enforces company:update even if a handler forgets it.
	customPrincipal, err := env.policy.ResolvePrincipal(env.app, custom)
	if err != nil {
		t.Fatal(err)
	}
	customName := "Custom Edit"
	if _, err := env.service.UpdateSettings(context.Background(), customPrincipal, "cedar-ridge-holdings",
		companies.UpdateInput{Name: &customName}, nil); !errors.Is(err, access.ErrPermissionDenied) {
		t.Fatalf("custom service settings write error = %v, want permission denied", err)
	}
	req = httptest.NewRequest(http.MethodPut, "/api/lineledger/companies/cedar-ridge-holdings/settings",
		strings.NewReader(`{"name":"Custom Edit"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+customToken)
	res = httptest.NewRecorder()
	env.mux.ServeHTTP(res, req)
	if res.Code != http.StatusForbidden {
		t.Fatalf("custom settings write status = %d: %s", res.Code, res.Body)
	}
}

// Mirrors companies.edit: the modules turn on here, the organization type is
// set once, and funds need a company that is already a non-profit.
func TestCompanySettingsTurnModulesOn(t *testing.T) {
	env := newCompanyTestEnv(t)
	recordCompanyStepUp(t, env.app, env.token)
	created := env.doJSON(t, http.MethodPost, "/api/lineledger/companies", `{"name":"Harbour Club","region":"WA","start_mode":"fresh"}`, http.StatusCreated)
	path := "/api/lineledger/companies/" + created["slug"].(string) + "/settings"
	updated := created["updated"].(string)
	put := func(fields string, want int) map[string]any {
		t.Helper()
		got := env.doJSON(t, http.MethodPut, path, `{`+fields+`,"expected_updated":"`+updated+`"}`, want)
		if want == http.StatusOK {
			updated = got["updated"].(string)
		}
		return got
	}
	put(`"features_funds":true`, http.StatusUnprocessableEntity)
	put(`"contribution_method":"deferral"`, http.StatusUnprocessableEntity)
	put(`"organization_type":"cooperative"`, http.StatusUnprocessableEntity)
	got := put(`"organization_type":"club","features_membership":true,"features_fundraising":true`, http.StatusOK)
	if got["organization_type"] != "club" || got["features_membership"] != true || got["features_fundraising"] != true {
		t.Fatalf("modules = %v", got)
	}
	put(`"organization_type":"corporation"`, http.StatusUnprocessableEntity)
	for range 2 {
		got = put(`"contribution_method":"restricted_fund","features_funds":true`, http.StatusOK)
	}
	if got["contribution_method"] != "restricted_fund" || got["features_funds"] != true || got["features_membership"] != true {
		t.Fatalf("funds = %v", got)
	}
	funds, err := env.app.FindAllRecords("funds")
	if err != nil || len(funds) != 1 || funds[0].GetString("name") != "General Fund" || !funds[0].GetBool("is_default") {
		t.Fatalf("default fund = %v, %v", funds, err)
	}
}

func TestCompanySettingsWriteRespectsEditLease(t *testing.T) {
	env := newCompanyTestEnv(t)
	recordCompanyStepUp(t, env.app, env.token)
	created := env.doJSON(t, http.MethodPost, "/api/lineledger/companies",
		`{"name":"Lease Guard Co","region":"WA","start_mode":"fresh"}`, http.StatusCreated)
	companyID := created["id"].(string)
	slug := created["slug"].(string)
	updated := created["updated"].(string)

	admin := saveJournalRouteRecord(t, env.app, "users", map[string]any{
		"name": "Lease Admin", "email": "lease-admin@example.test", "password": "Example!12345",
		"verified": true, "active": true,
	})
	saveJournalRouteRecord(t, env.app, "company_members", map[string]any{
		"company": companyID, "user": admin.Id, "role": string(auth.RoleAdmin), "active": true,
	})
	for _, doc := range access.New().Options().RequiredLegalDocs {
		saveJournalRouteRecord(t, env.app, "legal_acceptances", map[string]any{
			"user": admin.Id, "document_key": doc.Key, "version": doc.Version,
			"accepted_at": time.Now().UTC(),
		})
	}
	manager := editlock.New(nil, nil)
	held, err := manager.Acquire(env.app, admin.Id, companyID, editlock.ResourceCompanies, companyID, false)
	if err != nil || !held.Acquired {
		t.Fatalf("acquire admin company lease = %#v, %v", held, err)
	}
	if res := env.doJSONRaw(t, http.MethodPut, "/api/lineledger/companies/"+slug+"/settings",
		`{"name":"Lease Blocked","expected_updated":"`+updated+`"}`, "", "", http.StatusLocked); res == nil {
		t.Fatal("expected a locked response")
	}

	if err := manager.Release(env.app, admin.Id, held.Token); err != nil {
		t.Fatal(err)
	}
	ownerLease, err := manager.Acquire(env.app, env.staff.Id, companyID, editlock.ResourceCompanies, companyID, false)
	if err != nil || !ownerLease.Acquired {
		t.Fatalf("acquire owner company lease = %#v, %v", ownerLease, err)
	}
	saved := env.doJSONRaw(t, http.MethodPut, "/api/lineledger/companies/"+slug+"/settings",
		`{"name":"Lease Saved","expected_updated":"`+updated+`"}`, ownerLease.Token, ownerLease.Version, http.StatusOK)
	if saved["name"] != "Lease Saved" {
		t.Fatalf("leased save = %#v", saved)
	}
}

func TestCompanyCreationRequiresCurrentLegalAcceptance(t *testing.T) {
	env := newCompanyTestEnv(t)
	pending := saveJournalRouteRecord(t, env.app, "users", map[string]any{
		"name": "Pending Legal", "email": "pending-legal@example.test", "password": "Example!12345",
		"verified": true, "active": true,
	})
	token, err := pending.NewAuthToken()
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/lineledger/companies", strings.NewReader(`{"name":"Blocked Co","region":"WA"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	res := httptest.NewRecorder()
	env.mux.ServeHTTP(res, req)
	if res.Code != http.StatusForbidden {
		t.Fatalf("creation without legal acceptance status = %d: %s", res.Code, res.Body)
	}
	if _, err := env.app.FindFirstRecordByFilter("companies", "slug = 'blocked-co'"); err == nil {
		t.Fatal("a company must not be created before legal acceptance")
	}
}

func TestCompanySetupOptionsAreUSOnly(t *testing.T) {
	env := newCompanyTestEnv(t)
	options := env.doJSON(t, http.MethodGet, "/api/lineledger/company-setup", "", http.StatusOK)
	if options["country"] != "US" || options["country_label"] != "United States" {
		t.Fatalf("setup options country = %#v", options["country"])
	}
	defaults, ok := options["defaults"].(map[string]any)
	if !ok || defaults["currency_code"] != "USD" || defaults["accounting_basis"] != "accrual" ||
		defaults["fiscal_year_start_month"] != float64(1) {
		t.Fatalf("setup defaults = %#v", options["defaults"])
	}
	regions, ok := options["regions"].([]any)
	if !ok || len(regions) != len(companies.USRegions) {
		t.Fatalf("regions = %#v", options["regions"])
	}
	foundWA := false
	for _, raw := range regions {
		region := raw.(map[string]any)
		if region["code"] == "QC" {
			t.Fatal("setup options must not offer Canadian provinces")
		}
		if region["code"] == "WA" && region["name"] == "Washington" {
			foundWA = true
		}
	}
	if !foundWA {
		t.Fatal("setup options are missing Washington")
	}
	orgTypes, ok := options["organization_types"].([]any)
	if !ok || len(orgTypes) != 6 {
		t.Fatalf("organization types = %#v", options["organization_types"])
	}
	for _, raw := range orgTypes {
		if raw.(map[string]any)["value"] == "charity" {
			t.Fatal("setup options must not offer the Canada-only charity type")
		}
	}
	modules, ok := options["modules"].([]any)
	if !ok || len(modules) != 12 {
		t.Fatalf("setup modules = %#v", options["modules"])
	}
	features, ok := defaults["features"].(map[string]any)
	if !ok || len(features) != 12 {
		t.Fatalf("setup default features = %#v", defaults["features"])
	}
	for key, value := range features {
		if value != false {
			t.Fatalf("wizard default %s = %#v, want false", key, value)
		}
	}
	if defaults["organization_type"] != "sole_proprietorship" || defaults["contribution_method"] != "deferral" {
		t.Fatalf("setup organization defaults = %#v", defaults)
	}
}

func assertChartMatchesGolden(t *testing.T, app core.App, companyID string, golden companyDefaultsGolden) {
	t.Helper()
	records, err := app.FindRecordsByFilter(ledger.CollectionAccounts,
		"company = {:company}", "code", 0, 0, dbx.Params{"company": companyID})
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != len(golden.Evidence.Accounts) {
		t.Fatalf("seeded account count = %d, want %d", len(records), len(golden.Evidence.Accounts))
	}
	for i, want := range golden.Evidence.Accounts {
		rec := records[i]
		got := struct {
			Code, Name, Type, Subtype, NormalBalance, Description, ParentCode string
			IsSystem                                                          bool
		}{
			Code: rec.GetString("code"), Name: rec.GetString("name"),
			Type: rec.GetString("type"), Subtype: rec.GetString("subtype"),
			NormalBalance: rec.GetString("normal_balance"),
			Description:   rec.GetString("description"),
			IsSystem:      rec.GetBool("is_system"),
		}
		if rec.GetString("parent") != "" {
			parent, err := app.FindRecordById(ledger.CollectionAccounts, rec.GetString("parent"))
			if err != nil {
				t.Fatal(err)
			}
			got.ParentCode = parent.GetString("code")
		}
		if got.Code != want.Code || got.Name != want.Name || got.Type != want.Type ||
			got.Subtype != want.Subtype || got.NormalBalance != want.NormalBalance ||
			got.IsSystem != want.IsSystem || got.Description != want.Description ||
			got.ParentCode != want.ParentCode {
			t.Fatalf("account %d = %#v, want %#v", i, got, want)
		}
		if !rec.GetBool("is_active") {
			t.Fatalf("account %s is not active", got.Code)
		}
	}
}

func assertLookupsMatchGolden(t *testing.T, app core.App, companyID string, golden companyDefaultsGolden) {
	t.Helper()

	terms, err := app.FindRecordsByFilter(access.CollectionPaymentTerms,
		"company = {:company}", "days,name", 0, 0, dbx.Params{"company": companyID})
	if err != nil {
		t.Fatal(err)
	}
	if len(terms) != len(golden.Evidence.PaymentTerms) {
		t.Fatalf("payment terms = %d, want %d", len(terms), len(golden.Evidence.PaymentTerms))
	}
	for i, want := range golden.Evidence.PaymentTerms {
		if terms[i].GetString("name") != want.Name || int64(terms[i].GetInt("days")) != want.Days ||
			terms[i].GetBool("is_active") != want.IsActive {
			t.Fatalf("payment term %d = %s/%d/%v", i, terms[i].GetString("name"), terms[i].GetInt("days"), terms[i].GetBool("is_active"))
		}
	}

	methods, err := app.FindRecordsByFilter(access.CollectionPaymentMethods,
		"company = {:company}", "public_id", 0, 0, dbx.Params{"company": companyID})
	if err != nil {
		t.Fatal(err)
	}
	if len(methods) != len(golden.Evidence.PaymentMethods) {
		t.Fatalf("payment methods = %d, want %d", len(methods), len(golden.Evidence.PaymentMethods))
	}
	for i, want := range golden.Evidence.PaymentMethods {
		rec := methods[i]
		if rec.GetString("name") != want.Name || rec.GetBool("is_cheque") != want.IsCheque ||
			rec.GetBool("is_card") != want.IsCard || rec.GetBool("is_active") != want.IsActive {
			t.Fatalf("payment method %d = %#v", i, rec)
		}
	}

	agencies, err := app.FindRecordsByFilter(access.CollectionTaxAgencies,
		"company = {:company}", "public_id", 0, 0, dbx.Params{"company": companyID})
	if err != nil {
		t.Fatal(err)
	}
	if len(agencies) != len(golden.Evidence.TaxAgencies) {
		t.Fatalf("tax agencies = %d, want %d", len(agencies), len(golden.Evidence.TaxAgencies))
	}
	agencyNameByID := map[string]string{}
	for i, want := range golden.Evidence.TaxAgencies {
		rec := agencies[i]
		payableCode := ""
		if id := rec.GetString("liability_account"); id != "" {
			account, err := app.FindRecordById(ledger.CollectionAccounts, id)
			if err != nil {
				t.Fatal(err)
			}
			payableCode = account.GetString("code")
		}
		if rec.GetString("name") != want.Name || rec.GetString("registration_number") != want.RegistrationNumber ||
			payableCode != want.PayableAccountCode || rec.GetBool("is_active") != want.IsActive {
			t.Fatalf("tax agency %d = %s/%s/%s", i, rec.GetString("name"), rec.GetString("registration_number"), payableCode)
		}
		agencyNameByID[rec.Id] = rec.GetString("name")
	}

	codes, err := app.FindRecordsByFilter(access.CollectionTaxCodes,
		"company = {:company}", "public_id", 0, 0, dbx.Params{"company": companyID})
	if err != nil {
		t.Fatal(err)
	}
	if len(codes) != len(golden.Evidence.TaxCodes) {
		t.Fatalf("tax codes = %d, want %d", len(codes), len(golden.Evidence.TaxCodes))
	}
	for i, want := range golden.Evidence.TaxCodes {
		rec := codes[i]
		if rec.GetString("code") != want.Code || rec.GetString("name") != want.Name ||
			rec.GetString("rate") != "0" || int64(want.RateBasisPoints) != 0 ||
			rec.GetBool("is_recoverable") != want.IsRecoverable ||
			rec.GetString("applies_to") != want.AppliesTo || rec.GetBool("is_active") != want.IsActive ||
			agencyNameByID[rec.GetString("tax_agency")] != want.Agency {
			t.Fatalf("tax code %d = %#v", i, rec)
		}
	}
}
