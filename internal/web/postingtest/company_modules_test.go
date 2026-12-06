package postingtest

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"

	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/editlock"
)

func addCompanyStaff(t *testing.T, env *companyTestEnv, companyID, email, role string, sections []auth.Section) (*core.Record, string) {
	t.Helper()
	user := saveJournalRouteRecord(t, env.app, "users", map[string]any{
		"name": email, "email": email, "password": "Example!12345",
		"verified": true, "active": true,
	})
	member := map[string]any{"company": companyID, "user": user.Id, "role": role, "active": true}
	if len(sections) > 0 {
		values := make([]any, 0, len(sections))
		for _, section := range sections {
			values = append(values, string(section))
		}
		member["sections"] = values
	}
	saveJournalRouteRecord(t, env.app, "company_members", member)
	for _, doc := range access.New().Options().RequiredLegalDocs {
		saveJournalRouteRecord(t, env.app, "legal_acceptances", map[string]any{
			"user": user.Id, "document_key": doc.Key, "version": doc.Version,
			"accepted_at": time.Now().UTC(),
		})
	}
	token, err := user.NewAuthToken()
	if err != nil {
		t.Fatal(err)
	}
	return user, token
}

func requestJSON(t *testing.T, env *companyTestEnv, method, path, body, token string, want int) map[string]any {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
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
		t.Fatalf("decode %s: %v: %s", path, err, res.Body)
	}
	return payload
}

func companySettingsBlock(t *testing.T, env *companyTestEnv, companyID string) map[string]any {
	t.Helper()
	company, err := env.app.FindRecordById("companies", companyID)
	if err != nil {
		t.Fatal(err)
	}
	var settings map[string]any
	if err := company.UnmarshalJSONField("settings", &settings); err != nil {
		t.Fatal(err)
	}
	return settings
}

func incomeAccount(t *testing.T, env *companyTestEnv, companyID string, publicID int64, active bool) *core.Record {
	t.Helper()
	return saveJournalRouteRecord(t, env.app, "accounts", map[string]any{
		"company": companyID, "public_id": publicID, "code": fmt.Sprintf("%d", 8000+publicID),
		"name": "Sales", "type": "income", "subtype": "income", "normal_balance": "credit",
		"is_active": active,
	})
}

func TestInvoiceSettingsDefaultsMergeValidationAndLease(t *testing.T) {
	env := newCompanyTestEnv(t)
	created := env.doJSON(t, http.MethodPost, "/api/lineledger/companies",
		`{"name":"Invoice Settings Co","region":"WA","start_mode":"fresh"}`, http.StatusCreated)
	companyID := created["id"].(string)
	slug := created["slug"].(string)
	path := "/api/lineledger/companies/" + slug + "/invoice-settings"

	defaults := env.doJSON(t, http.MethodGet, path, "", http.StatusOK)
	if defaults["show_logo"] != true || defaults["show_company_name"] != true ||
		defaults["show_legal_name"] != false || defaults["show_company_email"] != false ||
		defaults["show_item_column"] != true || defaults["show_tax_column"] != false ||
		defaults["show_service_date_column"] != false || defaults["show_template"] != true ||
		defaults["default_sales_account_id"] != nil {
		t.Fatalf("invoice settings defaults = %#v", defaults)
	}

	// Seed unrelated settings keys and an unknown invoice key, then write one
	// field as a partial save and prove nothing else was dropped.
	company, err := env.app.FindRecordById("companies", companyID)
	if err != nil {
		t.Fatal(err)
	}
	company.Set("settings", map[string]any{
		"accounting_basis": "cash",
		"mcp":              map[string]any{"agentic_writes": true},
		"reminders":        map[string]any{"days": 7},
		"invoice_settings": map[string]any{"show_account_column": false, "custom_future_key": "keep"},
	})
	if err := env.app.Save(company); err != nil {
		t.Fatal(err)
	}
	saved := env.doJSON(t, http.MethodPut, path, `{"footer_message":"Thanks for your business"}`, http.StatusOK)
	if saved["footer_message"] != "Thanks for your business" || saved["show_account_column"] != false {
		t.Fatalf("partial save = %#v", saved)
	}
	settings := companySettingsBlock(t, env, companyID)
	if settings["accounting_basis"] != "cash" || settings["reminders"] == nil || settings["mcp"] == nil {
		t.Fatalf("partial save dropped top-level settings: %#v", settings)
	}
	block, ok := settings["invoice_settings"].(map[string]any)
	if !ok || block["custom_future_key"] != "keep" || block["show_account_column"] != false {
		t.Fatalf("partial save dropped invoice keys: %#v", block)
	}

	account := incomeAccount(t, env, companyID, 900101, true)
	otherCreated := env.doJSON(t, http.MethodPost, "/api/lineledger/companies",
		`{"name":"Other Invoice Co","region":"WA","start_mode":"fresh"}`, http.StatusCreated)
	otherAccount := incomeAccount(t, env, otherCreated["id"].(string), 900102, true)
	inactive := incomeAccount(t, env, companyID, 900103, false)

	for _, body := range []string{
		fmt.Sprintf(`{"default_sales_account_id":%d}`, otherAccount.GetInt64("public_id")),
		fmt.Sprintf(`{"default_sales_account_id":%d}`, inactive.GetInt64("public_id")),
		`{"email_from_address":"not-an-email"}`,
		`{"tax_number":"` + strings.Repeat("x", 51) + `"}`,
	} {
		invalid := env.doJSON(t, http.MethodPut, path, body, http.StatusUnprocessableEntity)
		if fields, ok := invalid["errors"].(map[string]any); !ok || len(fields) == 0 {
			t.Fatalf("validation response = %#v", invalid)
		}
	}

	all := env.doJSON(t, http.MethodPut, path, fmt.Sprintf(`{
		"default_sales_account_id":%d,
		"show_logo":false,
		"show_company_name":false,
		"show_legal_name":true,
		"show_company_address":false,
		"show_company_phone":false,
		"show_company_email":true,
		"show_company_website":true,
		"show_tax_number":false,
		"show_item_column":false,
		"show_qty_column":false,
		"show_tax_column":true,
		"show_service_date_column":true,
		"hide_zero_qty_lines":true,
		"show_template":false,
		"tax_number":"  EIN-123  ",
		"footer_message":"  Footer  ",
		"email_from_name":"  Billing  ",
		"email_from_address":" billing@example.test ",
		"email_default_message":"  Here is your invoice.  ",
		"payment_instructions":"  Wire it.  ",
		"statement_columns":{"open-invoices":["paid","bogus","memo"],"activity":["memo","bogus"],"junk":["x"]}
	}`, account.GetInt64("public_id")), http.StatusOK)
	if all["default_sales_account_id"] != float64(account.GetInt64("public_id")) ||
		all["show_logo"] != false || all["show_legal_name"] != true ||
		all["show_tax_column"] != true || all["show_service_date_column"] != true ||
		all["hide_zero_qty_lines"] != true || all["show_template"] != false ||
		all["tax_number"] != "EIN-123" || all["footer_message"] != "Footer" ||
		all["email_from_name"] != "Billing" || all["email_from_address"] != "billing@example.test" ||
		all["email_default_message"] != "Here is your invoice." || all["payment_instructions"] != "Wire it." {
		t.Fatalf("saved invoice settings = %#v", all)
	}
	columns, ok := all["statement_columns"].(map[string]any)
	if !ok {
		t.Fatalf("statement columns = %#v", all["statement_columns"])
	}
	openColumns, _ := columns["open-invoices"].([]any)
	activityColumns, _ := columns["activity"].([]any)
	if len(openColumns) != 2 || openColumns[0] != "memo" || openColumns[1] != "paid" ||
		len(activityColumns) != 1 || activityColumns[0] != "memo" || columns["junk"] != nil {
		t.Fatalf("sanitized statement columns = %#v", columns)
	}
	settings = companySettingsBlock(t, env, companyID)
	block = settings["invoice_settings"].(map[string]any)
	if block["show_logo"] != false || block["default_sales_account_id"] != float64(account.GetInt64("public_id")) {
		t.Fatalf("stored invoice block = %#v", block)
	}
	cleared := env.doJSON(t, http.MethodPut, path, `{"default_sales_account_id":null}`, http.StatusOK)
	if cleared["default_sales_account_id"] != nil {
		t.Fatalf("clearing the default sales account = %#v", cleared["default_sales_account_id"])
	}

	// An accountant may read but not save; an admin may save.
	_, readerToken := addCompanyStaff(t, env, companyID, "invoice-reader@example.test", string(auth.RoleCustom), []auth.Section{auth.SectionSettings})
	readerView := requestJSON(t, env, http.MethodGet, path, "", readerToken, http.StatusOK)
	if readerView["can_edit"] != false {
		t.Fatalf("read-only invoice settings can_edit = %#v", readerView["can_edit"])
	}
	requestJSON(t, env, http.MethodPut, path, `{"footer_message":"nope"}`, readerToken, http.StatusForbidden)
	_, adminToken := addCompanyStaff(t, env, companyID, "invoice-admin@example.test", string(auth.RoleAdmin), nil)
	adminView := requestJSON(t, env, http.MethodGet, path, "", adminToken, http.StatusOK)
	if adminView["can_edit"] != true {
		t.Fatalf("admin invoice settings can_edit = %#v", adminView["can_edit"])
	}
	requestJSON(t, env, http.MethodPut, path, `{"footer_message":"admin saved"}`, adminToken, http.StatusOK)

	// The company edit lease also guards this screen.
	leaseAdmin, _ := addCompanyStaff(t, env, companyID, "invoice-lease@example.test", string(auth.RoleAdmin), nil)
	manager := editlock.New(nil, nil)
	held, err := manager.Acquire(env.app, leaseAdmin.Id, companyID, "companies", companyID, false)
	if err != nil || !held.Acquired {
		t.Fatalf("acquire company lease = %#v, %v", held, err)
	}
	defer func() { _ = manager.Release(env.app, leaseAdmin.Id, held.Token) }()
	lockedReq := httptest.NewRequest(http.MethodPut, path, strings.NewReader(`{"footer_message":"locked"}`))
	lockedReq.Header.Set("Content-Type", "application/json")
	lockedReq.Header.Set("Authorization", "Bearer "+env.token)
	lockedRes := httptest.NewRecorder()
	env.mux.ServeHTTP(lockedRes, lockedReq)
	if lockedRes.Code != http.StatusLocked {
		t.Fatalf("leased invoice save status = %d: %s", lockedRes.Code, lockedRes.Body)
	}
}

func TestInvoiceSettingsConcurrentSavesKeepEveryKey(t *testing.T) {
	env := newCompanyTestEnv(t)
	created := env.doJSON(t, http.MethodPost, "/api/lineledger/companies",
		`{"name":"Concurrent Invoice Co","region":"WA","start_mode":"fresh"}`, http.StatusCreated)
	companyID := created["id"].(string)
	path := "/api/lineledger/companies/" + created["slug"].(string) + "/invoice-settings"
	company, err := env.app.FindRecordById("companies", companyID)
	if err != nil {
		t.Fatal(err)
	}
	company.Set("settings", map[string]any{"accounting_basis": "accrual", "mcp": map[string]any{"agentic_writes": true}})
	if err := env.app.Save(company); err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	statuses := make(chan int, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			body := fmt.Sprintf(`{"footer_message":"footer %d"}`, i)
			if i%2 == 1 {
				body = fmt.Sprintf(`{"email_default_message":"message %d"}`, i)
			}
			req := httptest.NewRequest(http.MethodPut, path, strings.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Authorization", "Bearer "+env.token)
			res := httptest.NewRecorder()
			env.mux.ServeHTTP(res, req)
			statuses <- res.Code
		}(i)
	}
	wg.Wait()
	close(statuses)
	for status := range statuses {
		if status != http.StatusOK {
			t.Fatalf("concurrent save status = %d", status)
		}
	}
	settings := companySettingsBlock(t, env, companyID)
	if settings["accounting_basis"] != "accrual" || settings["mcp"] == nil {
		t.Fatalf("concurrent saves dropped top-level settings: %#v", settings)
	}
	block := settings["invoice_settings"].(map[string]any)
	if block["footer_message"] == nil || block["email_default_message"] == nil {
		t.Fatalf("concurrent saves dropped invoice keys: %#v", block)
	}
}

func TestCompanyModuleSwitchesGateNavigation(t *testing.T) {
	env := newCompanyTestEnv(t)
	recordCompanyStepUp(t, env.app, env.token)
	created := env.doJSON(t, http.MethodPost, "/api/lineledger/companies",
		`{"name":"Module Co","region":"WA","start_mode":"fresh"}`, http.StatusCreated)
	slug := created["slug"].(string)
	settingsPath := "/api/lineledger/companies/" + slug + "/settings"
	navPath := "/api/lineledger/companies/" + slug + "/navigation"
	updated := created["updated"].(string)

	// Direct company creation uses Laravel's migration defaults.
	settings := env.doJSON(t, http.MethodGet, settingsPath, "", http.StatusOK)
	for _, key := range []string{"features_employees", "features_inventory", "features_fixed_assets",
		"features_payroll", "features_estimates", "features_sales_orders", "features_purchase_orders",
		"features_recurring_invoices", "features_recurring_bills", "features_budgets"} {
		if settings[key] != true {
			t.Fatalf("%s default = %#v, want true", key, settings[key])
		}
	}
	for _, key := range []string{"features_classes", "features_locations", "features_membership", "features_fundraising"} {
		if settings[key] != false {
			t.Fatalf("%s default = %#v, want false", key, settings[key])
		}
	}

	navKeys := func() map[string]bool {
		nav := env.doJSON(t, http.MethodGet, navPath, "", http.StatusOK)
		keys := map[string]bool{}
		for _, rawGroup := range nav["groups"].([]any) {
			group := rawGroup.(map[string]any)
			for _, rawItem := range group["items"].([]any) {
				keys[rawItem.(map[string]any)["key"].(string)] = true
			}
		}
		return keys
	}
	if !navKeys()["sales.estimates"] || !navKeys()["purchases.purchase_orders"] {
		t.Fatalf("default navigation missing modules: %#v", navKeys())
	}

	cases := []struct{ feature, navKey string }{
		{"features_employees", "employees.employees"},
		{"features_inventory", "inventory.stock_on_hand"},
		{"features_fixed_assets", "accounting.fixed_assets"},
		{"features_estimates", "sales.estimates"},
		{"features_sales_orders", "sales.sales_orders"},
		{"features_purchase_orders", "purchases.purchase_orders"},
		{"features_recurring_invoices", "sales.recurring_invoices"},
		{"features_recurring_bills", "purchases.recurring_bills"},
		{"features_budgets", "reports.budgets"},
		{"features_payroll", "payroll.overview"},
	}
	for _, tc := range cases {
		off := env.doJSON(t, http.MethodPut, settingsPath,
			fmt.Sprintf(`{"%s":false,"expected_updated":"%s"}`, tc.feature, updated), http.StatusOK)
		updated = off["updated"].(string)
		if navKeys()[tc.navKey] {
			t.Fatalf("%s still in navigation after switching %s off", tc.navKey, tc.feature)
		}
		on := env.doJSON(t, http.MethodPut, settingsPath,
			fmt.Sprintf(`{"%s":true,"expected_updated":"%s"}`, tc.feature, updated), http.StatusOK)
		updated = on["updated"].(string)
		if !navKeys()[tc.navKey] {
			t.Fatalf("%s missing after switching %s on", tc.navKey, tc.feature)
		}
	}

	// Payroll is a real server section: switching it off refuses its routes, not
	// only its navigation entry.
	off := env.doJSON(t, http.MethodPut, settingsPath,
		fmt.Sprintf(`{"features_payroll":false,"expected_updated":"%s"}`, updated), http.StatusOK)
	updated = off["updated"].(string)
	env.doJSON(t, http.MethodGet, "/api/lineledger/companies/"+slug+"/payroll/profile-options", "", http.StatusNotFound)
	on := env.doJSON(t, http.MethodPut, settingsPath,
		fmt.Sprintf(`{"features_payroll":true,"expected_updated":"%s"}`, updated), http.StatusOK)
	updated = on["updated"].(string)

	// The feature read endpoint mirrors the switches for presentation-only gates.
	features := env.doJSON(t, http.MethodGet, "/api/lineledger/companies/"+slug+"/features", "", http.StatusOK)
	flags := features["features"].(map[string]any)
	if flags["features_employees"] != true || flags["features_classes"] != false {
		t.Fatalf("feature flags = %#v", flags)
	}
}

func TestCompanyModuleSwitchesGateReportCatalog(t *testing.T) {
	env := newCompanyTestEnv(t)
	recordCompanyStepUp(t, env.app, env.token)
	created := env.doJSON(t, http.MethodPost, "/api/lineledger/companies",
		`{"name":"Report Modules Co","region":"WA","start_mode":"fresh"}`, http.StatusCreated)
	slug := created["slug"].(string)
	settingsPath := "/api/lineledger/companies/" + slug + "/settings"
	catalogPath := "/api/lineledger/companies/" + slug + "/reports"
	updated := created["updated"].(string)

	catalogKeys := func() map[string]bool {
		payload := env.doJSON(t, http.MethodGet, catalogPath, "", http.StatusOK)
		keys := map[string]bool{}
		for _, rawCategory := range payload["categories"].([]any) {
			category := rawCategory.(map[string]any)
			for _, rawReport := range category["reports"].([]any) {
				keys[rawReport.(map[string]any)["key"].(string)] = true
			}
		}
		return keys
	}
	if !catalogKeys()["reports.inventory-stock-status"] || !catalogKeys()["reports.open-purchase-orders"] {
		t.Fatalf("default catalog missing inventory or purchase-order reports: %#v", catalogKeys())
	}
	saved := env.doJSON(t, http.MethodPut, settingsPath,
		fmt.Sprintf(`{"features_inventory":false,"features_purchase_orders":false,"expected_updated":"%s"}`, updated), http.StatusOK)
	updated = saved["updated"].(string)
	keys := catalogKeys()
	if keys["reports.inventory-stock-status"] || keys["reports.inventory-valuation"] || keys["reports.open-purchase-orders"] {
		t.Fatalf("module reports still catalogued after switching off: %#v", keys)
	}
	saved = env.doJSON(t, http.MethodPut, settingsPath,
		fmt.Sprintf(`{"features_inventory":true,"features_purchase_orders":true,"expected_updated":"%s"}`, updated), http.StatusOK)
	_ = saved
	if !catalogKeys()["reports.inventory-stock-status"] || !catalogKeys()["reports.open-purchase-orders"] {
		t.Fatalf("module reports missing after switching back on: %#v", catalogKeys())
	}
}

func TestCompanyModuleSwitchOffKeepsStoredDimensionTags(t *testing.T) {
	env := newCompanyTestEnv(t)
	recordCompanyStepUp(t, env.app, env.token)
	created := env.doJSON(t, http.MethodPost, "/api/lineledger/companies",
		`{"name":"Tagged Co","region":"WA","start_mode":"fresh"}`, http.StatusCreated)
	companyID := created["id"].(string)
	slug := created["slug"].(string)
	settingsPath := "/api/lineledger/companies/" + slug + "/settings"
	updated := created["updated"].(string)

	classification := saveJournalRouteRecord(t, env.app, "classifications", map[string]any{
		"company": companyID, "public_id": 950001, "name": "Consulting", "is_active": true,
	})
	location := saveJournalRouteRecord(t, env.app, "locations", map[string]any{
		"company": companyID, "public_id": 950002, "name": "Downtown", "is_active": true,
	})
	account := saveJournalRouteRecord(t, env.app, "accounts", map[string]any{
		"company": companyID, "public_id": 950003, "code": "9999", "name": "Cash",
		"type": "asset", "subtype": "bank", "normal_balance": "debit", "is_active": true,
	})
	entry := saveJournalRouteRecord(t, env.app, "journal_entries", map[string]any{
		"company": companyID, "public_id": 950004, "entry_no": "JE-TAG-1",
		"entry_date": "2026-06-01", "revision": 1,
	})
	line := saveJournalRouteRecord(t, env.app, "journal_lines", map[string]any{
		"company": companyID, "public_id": 950005, "journal_entry": entry.Id,
		"account": account.Id, "debit_cents": 100, "credit_cents": 0,
		"class": classification.Id, "location": location.Id,
	})

	for _, flags := range []bool{false, true} {
		body := fmt.Sprintf(`{"features_classes":%t,"features_locations":%t,"expected_updated":"%s"}`, flags, flags, updated)
		saved := env.doJSON(t, http.MethodPut, settingsPath, body, http.StatusOK)
		updated = saved["updated"].(string)
	}
	reloaded, err := env.app.FindRecordById("journal_lines", line.Id)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.GetString("class") != classification.Id || reloaded.GetString("location") != location.Id {
		t.Fatalf("dimension tags were erased: class=%q location=%q", reloaded.GetString("class"), reloaded.GetString("location"))
	}
}

func TestCompanyCreationWizardOrganizationAndModules(t *testing.T) {
	env := newCompanyTestEnv(t)
	recordCompanyStepUp(t, env.app, env.token)
	created := env.doJSON(t, http.MethodPost, "/api/lineledger/companies", `{
		"name":"Wizard Non Profit","region":"WA","start_mode":"fresh",
		"organization_type":"non_profit","contribution_method":"restricted_fund",
		"features_inventory":true,"features_classes":true,"features_budgets":false
	}`, http.StatusCreated)
	settings := env.doJSON(t, http.MethodGet, "/api/lineledger/companies/"+created["slug"].(string)+"/settings", "", http.StatusOK)
	if settings["organization_type"] != "non_profit" || settings["contribution_method"] != "restricted_fund" ||
		settings["features_inventory"] != true || settings["features_classes"] != true ||
		settings["features_budgets"] != false || settings["features_purchase_orders"] != true {
		t.Fatalf("wizard settings = %#v", settings)
	}

	invalid := env.doJSON(t, http.MethodPost, "/api/lineledger/companies",
		`{"name":"Charity Co","region":"WA","organization_type":"charity"}`, http.StatusUnprocessableEntity)
	if fields, ok := invalid["errors"].(map[string]any); !ok || fields["organization_type"] == nil {
		t.Fatalf("charity validation = %#v", invalid)
	}
	invalidMethod := env.doJSON(t, http.MethodPost, "/api/lineledger/companies",
		`{"name":"Solo Co","region":"WA","organization_type":"sole_proprietorship","contribution_method":"banana"}`, http.StatusUnprocessableEntity)
	if fields, ok := invalidMethod["errors"].(map[string]any); !ok || fields["contribution_method"] == nil {
		t.Fatalf("contribution method validation = %#v", invalidMethod)
	}
	env.doJSON(t, http.MethodPost, "/api/lineledger/companies",
		`{"name":"Quiet Co","region":"WA","organization_type":"sole_proprietorship","contribution_method":"deferral"}`, http.StatusCreated)
	settings = env.doJSON(t, http.MethodGet, "/api/lineledger/companies/quiet-co/settings", "", http.StatusOK)
	if settings["contribution_method"] != "" {
		t.Fatalf("profit company contribution method = %#v", settings["contribution_method"])
	}
}

func TestCompanyModuleSaveBackfillsAccountsAndPreservesDefaults(t *testing.T) {
	env := newCompanyTestEnv(t)
	recordCompanyStepUp(t, env.app, env.token)
	create := func(name string) map[string]any {
		return env.doJSON(t, http.MethodPost, "/api/lineledger/companies",
			fmt.Sprintf(`{"name":%q,"region":"WA","start_mode":"fresh","chart_mode":"minimal","features_inventory":false}`, name), http.StatusCreated)
	}
	target, foreign := create("Module Backfill"), create("Unchanged Books")
	companyID, slug := target["id"].(string), target["slug"].(string)
	foreignID := foreign["id"].(string)
	settingsPath := "/api/lineledger/companies/" + slug + "/settings"
	seed := func(company, code, name, kind, subtype string, publicID int, active bool) *core.Record {
		return saveJournalRouteRecord(t, env.app, "accounts", map[string]any{
			"company": company, "public_id": publicID, "code": code, "name": name,
			"type": kind, "subtype": subtype, "normal_balance": "credit", "is_active": active,
		})
	}
	occupied := seed(companyID, "4900", "Unrelated revenue", "income", "income", 89101, true)
	existingGrant := seed(companyID, "7000", "Prior grants", "income", "income", 89102, false)
	cogs := seed(companyID, "5000", "Renamed inactive cost account", "expense", "cost_of_goods_sold", 89103, false)
	override := seed(companyID, "5005", "Custom cost account", "expense", "cost_of_goods_sold", 89104, true)
	seed(foreignID, "1400", "Inventory Asset", "asset", "inventory", 89105, true)
	seed(foreignID, "4901", "Donations & Contributions", "income", "income", 89106, true)
	company, err := env.app.FindRecordById("companies", companyID)
	if err != nil {
		t.Fatal(err)
	}
	company.Set("default_cogs_account", override.Id)
	if err := env.app.Save(company); err != nil {
		t.Fatal(err)
	}

	save := func(updated string) map[string]any {
		return env.doJSON(t, http.MethodPut, settingsPath,
			fmt.Sprintf(`{"features_inventory":true,"features_fundraising":true,"expected_updated":%q}`, updated), http.StatusOK)
	}
	auditCount := func(companyID string) int64 {
		t.Helper()
		count, err := env.app.CountRecords("ll_audit_rows", dbx.HashExp{"company": companyID})
		if err != nil {
			t.Fatal(err)
		}
		return count
	}
	ownBefore, foreignBefore := auditCount(companyID), auditCount(foreignID)
	result := save(company.GetString("updated"))
	account := func(code string) *core.Record {
		t.Helper()
		rec, err := env.app.FindFirstRecordByFilter("accounts", "company = {:c} && code = {:code}", dbx.Params{"c": companyID, "code": code})
		if err != nil {
			t.Fatal(err)
		}
		return rec
	}
	company, _ = env.app.FindRecordById("companies", companyID)
	if inv := account("1400"); inv.GetString("subtype") != "inventory" || company.GetString("default_inventory_asset_account") != inv.Id {
		t.Fatal("inventory account or default missing")
	}
	if account("5000").Id != cogs.Id || company.GetString("default_cogs_account") != override.Id {
		t.Fatal("renamed inventory code or saved override changed")
	}
	if account("4900").Id != occupied.Id || account("4901").GetString("name") != "Donations & Contributions" ||
		account("7000").Id != existingGrant.Id || account("2500").GetString("name") != "Deferred / Restricted Grants" {
		t.Fatal("fundraising backfill failed to preserve existing accounts and allocate a free code")
	}
	if grants, err := env.app.CountRecords("accounts", dbx.HashExp{"company": companyID, "name": "Grant Revenue"}); err != nil || grants != 0 {
		t.Fatalf("inactive grant match should suppress a duplicate: %d, %v", grants, err)
	}
	if got := auditCount(companyID) - ownBefore; got != 4 {
		t.Fatalf("backfilled audit rows = %d, want three accounts and the inventory default", got)
	}
	save(result["updated"].(string))
	if auditCount(companyID) != ownBefore+4 || auditCount(foreignID) != foreignBefore {
		t.Fatal("a repeated save or another company's audit trail changed")
	}
}
