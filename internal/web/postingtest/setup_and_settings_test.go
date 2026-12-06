package postingtest

import (
	"encoding/json"
	"errors"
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
	"github.com/compdani/lineledger/internal/apiv1"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/companies"
	"github.com/compdani/lineledger/internal/web"
	_ "github.com/compdani/lineledger/migrations"
)

type personalEnv struct {
	app     core.App
	mux     http.Handler
	policy  *access.Access
	owner   *core.Record
	token   string
	company *core.Record
}

func newPersonalEnv(t *testing.T) *personalEnv {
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
	router.BindFunc(auth.StaffSessionRevocationGuard)
	service := companies.New(app, policy)
	web.RegisterCompanyRoutes(router, policy, service)
	web.RegisterPersonalSettingsRoutes(router, policy, service)
	web.RegisterWorkspaceRoutes(router, policy)
	web.RegisterQuickBooksTemplates(router, policy)
	web.RegisterSessionRoutes(router, policy)
	apiv1.RegisterRoutes(router, policy)
	mux, err := router.BuildMux()
	if err != nil {
		t.Fatal(err)
	}
	owner := saveJournalRouteRecord(t, app, "users", map[string]any{
		"name": "Setup Owner", "email": "owner@example.test", "password": "Example!12345",
		"verified": true, "active": true,
	})
	for _, doc := range policy.Options().RequiredLegalDocs {
		saveJournalRouteRecord(t, app, "legal_acceptances", map[string]any{
			"user": owner.Id, "document_key": doc.Key, "version": doc.Version,
			"accepted_at": time.Now().UTC(),
		})
	}
	company := saveJournalRouteRecord(t, app, "companies", map[string]any{
		"name": "Cedar Ridge Books", "slug": "cedar-ridge-books", "active": true,
		"address_country": "US", "address_region": "WA", "currency_code": "USD",
		"fiscal_year_start_month": 1, "timezone": "America/Los_Angeles",
		"setup_completed_at": time.Now().UTC(), "industry": "general",
	})
	saveJournalRouteRecord(t, app, "company_members", map[string]any{
		"company": company.Id, "user": owner.Id, "role": string(auth.RoleOwner), "active": true,
	})
	owner.Set("current_company", company.Id)
	if err := app.Save(owner); err != nil {
		t.Fatal(err)
	}
	token, err := owner.NewAuthToken()
	if err != nil {
		t.Fatal(err)
	}
	return &personalEnv{app: app, mux: mux, policy: policy, owner: owner, token: token, company: company}
}

func (env *personalEnv) do(t *testing.T, method, path, body, token string, want int) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	res := httptest.NewRecorder()
	env.mux.ServeHTTP(res, req)
	if res.Code != want {
		t.Fatalf("%s %s: got %d want %d: %s", method, path, res.Code, want, res.Body)
	}
	return res
}

func (env *personalEnv) json(t *testing.T, method, path, body, token string, want int) map[string]any {
	t.Helper()
	res := env.do(t, method, path, body, token, want)
	if res.Body.Len() == 0 {
		return map[string]any{}
	}
	var payload map[string]any
	if err := json.Unmarshal(res.Body.Bytes(), &payload); err != nil {
		t.Fatalf("%s %s: invalid JSON: %v: %s", method, path, err, res.Body)
	}
	return payload
}

func (env *personalEnv) addStaff(t *testing.T, companyID, email, role string, sections []auth.Section) (*core.Record, string) {
	t.Helper()
	user, token := addCompanyStaff(t, &companyTestEnv{app: env.app}, companyID, email, role, sections)
	return user, token
}

func TestStaffSessionListAndSingleSessionRevocation(t *testing.T) {
	env := newPersonalEnv(t)
	owner, err := env.app.FindRecordById(auth.CollectionUsers, env.owner.Id)
	if err != nil {
		t.Fatal(err)
	}
	first, err := auth.NewStaffSessionToken(owner)
	if err != nil {
		t.Fatal(err)
	}
	second, err := auth.NewStaffSessionToken(owner)
	if err != nil {
		t.Fatal(err)
	}
	for _, token := range []string{first, second} {
		if err := auth.RecordStaffSession(env.app, owner.Id, token, "TestBrowser/1.0", "198.51.100.9"); err != nil {
			t.Fatal(err)
		}
		if err := auth.RecordStaffTwoFactorConfirmed(env.app, owner, token, time.Now().UTC()); err != nil {
			t.Fatal(err)
		}
	}

	list := env.json(t, http.MethodGet, web.APIPrefix+"/settings/security/sessions", "", first, http.StatusOK)
	rows, _ := list["sessions"].([]any)
	if len(rows) != 2 {
		t.Fatalf("sessions = %v, want 2", list["sessions"])
	}
	var otherID string
	current := 0
	for _, raw := range rows {
		row, _ := raw.(map[string]any)
		if row["current"] == true {
			current++
		} else if id, _ := row["id"].(string); id != "" {
			otherID = id
		}
	}
	if current != 1 || otherID == "" {
		t.Fatalf("sessions = %v, want one current and one revocable", list["sessions"])
	}
	env.do(t, http.MethodDelete, web.APIPrefix+"/settings/security/sessions/"+otherID, "", first, http.StatusNoContent)
	env.do(t, http.MethodGet, web.APIPrefix+"/settings/legal", "", second, http.StatusUnauthorized)
	env.do(t, http.MethodGet, web.APIPrefix+"/settings/legal", "", first, http.StatusOK)
	// The scheme is optional in PocketBase, and the last character of a signature
	// has bits that do not count. Neither brings the session back.
	const letters = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_"
	at := strings.IndexByte(letters, second[len(second)-1])
	for _, header := range []string{second, "bearer " + second, "Bearer " + second[:len(second)-1] + string(letters[at^1]), second[:len(second)-1] + string(letters[at^1])} {
		request := httptest.NewRequest(http.MethodGet, web.APIPrefix+"/settings/legal", nil)
		request.Header.Set("Authorization", header)
		response := httptest.NewRecorder()
		env.mux.ServeHTTP(response, request)
		if response.Code != http.StatusUnauthorized {
			t.Fatalf("a signed-out session answered %d", response.Code)
		}
	}
	// Activity is stored as a time the rest of the system can read.
	if _, err := env.app.DB().NewQuery("UPDATE staff_sessions SET last_seen = '2020-01-01 00:00:00.000Z' WHERE revoked_at = ''").Execute(); err != nil {
		t.Fatal(err)
	}
	env.do(t, http.MethodGet, web.APIPrefix+"/settings/legal", "", first, http.StatusOK)
	seen, err := env.app.FindFirstRecordByFilter(auth.CollectionStaffSessions, "user = {:u} && revoked_at = ''", map[string]any{"u": owner.Id})
	if err != nil || time.Since(seen.GetDateTime("last_seen").Time()).Abs() > time.Minute {
		t.Fatalf("last seen = %v, %v", seen.GetDateTime("last_seen"), err)
	}

	// Another user's session row is never revocable through this endpoint.
	otherUser, _ := env.addStaff(t, env.company.Id, "other.sessions@example.test", string(auth.RoleAccountant), nil)
	otherToken, err := auth.NewStaffSessionToken(otherUser)
	if err != nil {
		t.Fatal(err)
	}
	if err := auth.RecordStaffSession(env.app, otherUser.Id, otherToken, "Other/1.0", "198.51.100.10"); err != nil {
		t.Fatal(err)
	}
	otherSessions, err := env.app.FindRecordsByFilter(auth.CollectionStaffSessions, "user = {:u}", "", 0, 0, map[string]any{"u": otherUser.Id})
	if err != nil || len(otherSessions) != 1 {
		t.Fatalf("other session rows = %d, err=%v", len(otherSessions), err)
	}
	env.do(t, http.MethodDelete, web.APIPrefix+"/settings/security/sessions/"+otherSessions[0].Id, "", first, http.StatusNotFound)
	env.do(t, http.MethodGet, web.APIPrefix+"/settings/legal", "", otherToken, http.StatusOK)

	// The current session cannot be revoked here.
	var currentID string
	for _, raw := range list["sessions"].([]any) {
		row, _ := raw.(map[string]any)
		if row["current"] == true {
			currentID, _ = row["id"].(string)
		}
	}
	env.do(t, http.MethodDelete, web.APIPrefix+"/settings/security/sessions/"+currentID, "", first, http.StatusBadRequest)
}

func strList(t *testing.T, value any) []string {
	t.Helper()
	raw, ok := value.([]any)
	if !ok {
		t.Fatalf("value is not a list: %#v", value)
	}
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		text, _ := item.(string)
		out = append(out, text)
	}
	return out
}

func TestSetupOptionsExposeIndustriesChartModesAndMembershipSources(t *testing.T) {
	env := newPersonalEnv(t)
	second := saveJournalRouteRecord(t, env.app, "companies", map[string]any{
		"name": "Alder Studio", "slug": "alder-studio", "active": true, "address_country": "US",
		"currency_code": "USD", "fiscal_year_start_month": 1, "timezone": "UTC",
		"setup_completed_at": time.Now().UTC(),
	})
	saveJournalRouteRecord(t, env.app, "company_members", map[string]any{
		"company": second.Id, "user": env.owner.Id, "role": string(auth.RoleAccountant), "active": true,
	})
	foreign := saveJournalRouteRecord(t, env.app, "companies", map[string]any{
		"name": "Hidden Foreign Books", "slug": "hidden-foreign-books", "active": true,
		"address_country": "US", "currency_code": "USD", "fiscal_year_start_month": 1,
		"timezone": "UTC", "setup_completed_at": time.Now().UTC(),
	})

	body := env.json(t, http.MethodGet, "/api/lineledger/company-setup", "", env.token, http.StatusOK)
	industries, _ := body["industries"].([]any)
	if len(industries) != 10 {
		t.Fatalf("industries = %d, want 10", len(industries))
	}
	modes, _ := body["chart_modes"].([]any)
	if len(modes) != 3 {
		t.Fatalf("chart modes = %d, want 3", len(modes))
	}
	sources, _ := body["source_companies"].([]any)
	if len(sources) != 2 {
		t.Fatalf("source companies = %d, want 2 (own memberships only): %s", len(sources), body)
	}
	raw, _ := json.Marshal(body)
	if strings.Contains(string(raw), "Hidden Foreign Books") || strings.Contains(string(raw), foreign.Id) {
		t.Fatal("setup options leaked a company the actor cannot open")
	}
	defaults, _ := body["defaults"].(map[string]any)
	if defaults["industry"] != "general" || defaults["chart_mode"] != "standard" || defaults["charges_tax"] != true {
		t.Fatalf("defaults = %#v", defaults)
	}
	contractor := map[string]any{}
	for _, item := range industries {
		row := item.(map[string]any)
		if row["value"] == "contractor" {
			contractor = row
		}
	}
	recommended, _ := contractor["recommended_features"].(map[string]any)
	if recommended["inventory"] != true || recommended["fixed_assets"] != true || recommended["estimates"] != true || recommended["employees"] != true || recommended["membership"] != false {
		t.Fatalf("contractor recommended features = %#v", recommended)
	}
}

func TestSetupChartPreviewCopyAuthorisesTheSourceCompany(t *testing.T) {
	env := newPersonalEnv(t)
	system := saveJournalRouteRecord(t, env.app, "accounts", map[string]any{
		"company": env.company.Id, "public_id": 991001, "code": "1000", "name": "Checking",
		"type": "asset", "subtype": "bank", "normal_balance": "debit", "is_system": true, "is_active": true,
	})
	saveJournalRouteRecord(t, env.app, "accounts", map[string]any{
		"company": env.company.Id, "public_id": 991002, "code": "7100", "name": "Custom Research",
		"type": "expense", "subtype": "expense", "normal_balance": "debit", "is_active": true,
		"parent": system.Id,
	})
	saveJournalRouteRecord(t, env.app, "accounts", map[string]any{
		"company": env.company.Id, "public_id": 991003, "code": "7200", "name": "Deleted Account",
		"type": "expense", "subtype": "expense", "normal_balance": "debit", "is_active": true,
		"deleted_at": time.Now().UTC(),
	})
	foreign := saveJournalRouteRecord(t, env.app, "companies", map[string]any{
		"name": "Foreign Books", "slug": "foreign-books", "active": true, "address_country": "US",
		"currency_code": "USD", "fiscal_year_start_month": 1, "timezone": "UTC",
		"setup_completed_at": time.Now().UTC(),
	})
	saveJournalRouteRecord(t, env.app, "accounts", map[string]any{
		"company": foreign.Id, "public_id": 991004, "code": "9000", "name": "Foreign Secret",
		"type": "expense", "subtype": "expense", "normal_balance": "debit", "is_active": true,
	})

	preview := env.json(t, http.MethodPost, "/api/lineledger/company-setup/chart-preview",
		fmt.Sprintf(`{"industry":"general","chart_mode":"copy","source_company_id":%q}`, env.company.Id),
		env.token, http.StatusOK)
	accounts, _ := preview["accounts"].([]any)
	codes := map[string]map[string]any{}
	for _, raw := range accounts {
		row := raw.(map[string]any)
		codes[row["code"].(string)] = row
	}
	if codes["1000"] == nil || codes["7100"] == nil || codes["7200"] != nil {
		t.Fatalf("copy preview = %#v", codes)
	}
	if codes["7100"]["parent_code"] != "1000" || codes["1000"]["locked"] != true {
		t.Fatalf("copy preview parent/lock = %#v", codes["7100"])
	}
	if strings.Contains(fmt.Sprint(preview), "Foreign Secret") {
		t.Fatal("copy preview leaked a foreign account")
	}
	foreignBody := fmt.Sprintf(`{"industry":"general","chart_mode":"copy","source_company_id":%q}`, foreign.Id)
	res := env.do(t, http.MethodPost, "/api/lineledger/company-setup/chart-preview", foreignBody, env.token, http.StatusUnprocessableEntity)
	if strings.Contains(res.Body.String(), "Foreign Secret") || strings.Contains(res.Body.String(), "Foreign Books") {
		t.Fatal("foreign source error leaked the company or its accounts")
	}
	env.do(t, http.MethodPost, "/api/lineledger/company-setup/chart-preview",
		`{"industry":"general","chart_mode":"copy"}`, env.token, http.StatusUnprocessableEntity)
}

func TestCompanyCreationStoresIndustryChartSelectionAndSalesTax(t *testing.T) {
	env := newPersonalEnv(t)
	body := env.json(t, http.MethodPost, "/api/lineledger/companies", `{
		"name":"No Tax Retail","region":"WA","start_mode":"fresh","industry":"retail",
		"chart_mode":"standard","charges_tax":false,"tax_number":"  WA-123  ",
		"features_inventory":true,"features_fixed_assets":false,
		"selected_accounts":["4000","4100"]
	}`, env.token, http.StatusCreated)
	companyID := body["id"].(string)
	company, err := env.app.FindRecordById("companies", companyID)
	if err != nil {
		t.Fatal(err)
	}
	if company.GetString("industry") != "retail" || company.GetString("tax_number") != "WA-123" {
		t.Fatalf("company industry/tax = %q/%q", company.GetString("industry"), company.GetString("tax_number"))
	}
	// Stored, because an archive without a method restores as FIFO.
	if method := company.GetString("inventory_costing_method"); method != "weighted_average" {
		t.Fatalf("new company costing method = %q", method)
	}
	settings := companySettingsBlock(t, &companyTestEnv{app: env.app}, companyID)
	setup, _ := settings["setup"].(map[string]any)
	if setup["charges_tax"] != false {
		t.Fatalf("charges_tax = %#v", setup["charges_tax"])
	}
	records, err := env.app.FindRecordsByFilter("accounts", "company = {:company}", "code", 0, 0, dbx.Params{"company": companyID})
	if err != nil {
		t.Fatal(err)
	}
	codes := map[string]bool{}
	for _, record := range records {
		codes[record.GetString("code")] = true
	}
	for _, code := range []string{"1000", "1100", "2000", "3900", "5000", "1400", "4000", "4100"} {
		if !codes[code] {
			t.Fatalf("selected/locked account %s missing from %v", code, codes)
		}
	}
	for _, code := range []string{"2200", "4200", "6000", "1500"} {
		if codes[code] {
			t.Fatalf("unselected or gated account %s was seeded", code)
		}
	}
	if countRecords(t, env.app, "tax_agencies", `company = "`+companyID+`"`) != 0 ||
		countRecords(t, env.app, "tax_codes", `company = "`+companyID+`"`) != 0 {
		t.Fatal("a company that does not charge sales tax must not receive tax agencies or codes")
	}

	taxed := env.json(t, http.MethodPost, "/api/lineledger/companies", `{
		"name":"Taxed Retail","region":"WA","start_mode":"fresh","industry":"retail",
		"chart_mode":"standard","charges_tax":true,"tax_number":"WA-999"
	}`, env.token, http.StatusCreated)
	taxedID := taxed["id"].(string)
	agency, err := env.app.FindFirstRecordByFilter("tax_agencies", "company = {:company}", dbx.Params{"company": taxedID})
	if err != nil {
		t.Fatal(err)
	}
	if agency.GetString("registration_number") != "WA-999" {
		t.Fatalf("agency registration = %q", agency.GetString("registration_number"))
	}
	payable, err := env.app.FindFirstRecordByFilter("accounts", "company = {:company} && code = '2200'", dbx.Params{"company": taxedID})
	if err != nil {
		t.Fatal(err)
	}
	if agency.GetString("liability_account") != payable.Id {
		t.Fatal("agency must point at the seeded Sales Tax Payable account")
	}

	minimal := env.json(t, http.MethodPost, "/api/lineledger/companies", `{
		"name":"Minimal Co","region":"CA","start_mode":"fresh","chart_mode":"minimal"
	}`, env.token, http.StatusCreated)
	if got := countRecords(t, env.app, "accounts", `company = "`+minimal["id"].(string)+`"`); got != 10 {
		t.Fatalf("minimal chart seeded %d accounts, want 10", got)
	}
}

func TestCompanyCreationCopiesLiveSourceChartOnly(t *testing.T) {
	env := newPersonalEnv(t)
	parent := saveJournalRouteRecord(t, env.app, "accounts", map[string]any{
		"company": env.company.Id, "public_id": 992001, "code": "1500", "name": "Equipment",
		"type": "asset", "subtype": "fixed_asset", "normal_balance": "debit", "is_active": true,
	})
	saveJournalRouteRecord(t, env.app, "accounts", map[string]any{
		"company": env.company.Id, "public_id": 992002, "code": "1520", "name": "Equipment — Shop",
		"type": "asset", "subtype": "fixed_asset", "normal_balance": "debit", "is_active": true,
		"parent": parent.Id,
	})
	saveJournalRouteRecord(t, env.app, "accounts", map[string]any{
		"company": env.company.Id, "public_id": 992003, "code": "1530", "name": "Sold Equipment",
		"type": "asset", "subtype": "fixed_asset", "normal_balance": "debit", "is_active": true,
		"deleted_at": time.Now().UTC(),
	})
	saveJournalRouteRecord(t, env.app, "accounts", map[string]any{
		"company": env.company.Id, "public_id": 992004, "code": "2210", "name": "Tax Payable",
		"type": "liability", "subtype": "tax_payable", "normal_balance": "credit", "is_system": true, "is_active": true,
	})
	created := env.json(t, http.MethodPost, "/api/lineledger/companies", fmt.Sprintf(`{
		"name":"Copied Co","region":"WA","start_mode":"fresh","chart_mode":"copy",
		"source_company_id":%q
	}`, env.company.Id), env.token, http.StatusCreated)
	companyID := created["id"].(string)
	records, err := env.app.FindRecordsByFilter("accounts", "company = {:company}", "code", 0, 0, dbx.Params{"company": companyID})
	if err != nil {
		t.Fatal(err)
	}
	byCode := map[string]*core.Record{}
	for _, record := range records {
		byCode[record.GetString("code")] = record
	}
	if byCode["1520"] == nil || byCode["1520"].GetString("parent") != byCode["1500"].Id {
		t.Fatalf("copied child did not keep its parent link: %#v", byCode["1520"])
	}
	if byCode["1530"] != nil {
		t.Fatal("soft-deleted source account was copied")
	}
	agency, agencyErr := env.app.FindFirstRecordByFilter("tax_agencies", "company = {:company}", dbx.Params{"company": companyID})
	if agencyErr != nil {
		t.Fatalf("copied chart with a system tax-payable account did not seed an agency: %v", agencyErr)
	}
	if agency.GetString("liability_account") != byCode["2210"].Id {
		t.Fatal("copied chart agency must point at the source chart's system tax-payable account")
	}

	foreign := saveJournalRouteRecord(t, env.app, "companies", map[string]any{
		"name": "Not Mine", "slug": "not-mine", "active": true, "address_country": "US",
		"currency_code": "USD", "fiscal_year_start_month": 1, "timezone": "UTC",
		"setup_completed_at": time.Now().UTC(),
	})
	before := countRecords(t, env.app, "companies", "")
	env.do(t, http.MethodPost, "/api/lineledger/companies", fmt.Sprintf(`{
		"name":"Should Fail","region":"WA","start_mode":"fresh","chart_mode":"copy",
		"source_company_id":%q
	}`, foreign.Id), env.token, http.StatusUnprocessableEntity)
	if after := countRecords(t, env.app, "companies", ""); after != before {
		t.Fatalf("failed copy created a company: %d -> %d", before, after)
	}

	// Any live role may copy: an accountant member of the source qualifies.
	sourceMember := saveJournalRouteRecord(t, env.app, "users", map[string]any{
		"name": "Source Accountant", "email": "source-accountant@example.test", "password": "Example!12345",
		"verified": true, "active": true,
	})
	for _, doc := range env.policy.Options().RequiredLegalDocs {
		saveJournalRouteRecord(t, env.app, "legal_acceptances", map[string]any{
			"user": sourceMember.Id, "document_key": doc.Key, "version": doc.Version, "accepted_at": time.Now().UTC(),
		})
	}
	saveJournalRouteRecord(t, env.app, "company_members", map[string]any{
		"company": env.company.Id, "user": sourceMember.Id, "role": string(auth.RoleAccountant), "active": true,
	})
	memberToken, _ := sourceMember.NewAuthToken()
	env.do(t, http.MethodPost, "/api/lineledger/companies", fmt.Sprintf(`{
		"name":"Accountant Copy","region":"WA","start_mode":"fresh","chart_mode":"copy",
		"source_company_id":%q
	}`, env.company.Id), memberToken, http.StatusCreated)
}

func TestCompanyListSwitchAndDeleteAuthorization(t *testing.T) {
	env := newPersonalEnv(t)
	second := saveJournalRouteRecord(t, env.app, "companies", map[string]any{
		"name": "Alpha Books", "slug": "alpha-books", "active": true, "address_country": "US",
		"currency_code": "USD", "fiscal_year_start_month": 1, "timezone": "UTC",
		"setup_completed_at": time.Now().UTC(),
	})
	admin, adminToken := addCompanyStaff(t, &companyTestEnv{app: env.app}, env.company.Id, "admin@example.test", string(auth.RoleAdmin), nil)
	saveJournalRouteRecord(t, env.app, "company_members", map[string]any{
		"company": second.Id, "user": env.owner.Id, "role": string(auth.RoleOwner), "active": true,
	})

	list := env.json(t, http.MethodGet, "/api/lineledger/settings/companies", "", env.token, http.StatusOK)
	rows, _ := list["companies"].([]any)
	if len(rows) != 2 {
		t.Fatalf("memberships = %d, want 2: %s", len(rows), list)
	}
	for _, raw := range rows {
		row := raw.(map[string]any)
		if row["name"] == "Cedar Ridge Books" && row["is_current"] != true {
			t.Fatalf("current company not marked: %#v", row)
		}
	}
	foreign := saveJournalRouteRecord(t, env.app, "companies", map[string]any{
		"name": "Foreign", "slug": "foreign", "active": true, "address_country": "US",
		"currency_code": "USD", "fiscal_year_start_month": 1, "timezone": "UTC",
		"setup_completed_at": time.Now().UTC(),
	})
	env.do(t, http.MethodPost, "/api/lineledger/companies/"+foreign.GetString("slug")+"/switch", `{}`, env.token, http.StatusNotFound)
	switched := env.json(t, http.MethodPost, "/api/lineledger/companies/alpha-books/switch", `{"from":"cedar-ridge-books"}`, env.token, http.StatusOK)
	if switched["next"] != "/alpha-books/dashboard" {
		t.Fatalf("switch next = %#v", switched["next"])
	}

	user, err := env.app.FindRecordById("users", env.owner.Id)
	if err != nil {
		t.Fatal(err)
	}
	if user.GetString("current_company") != second.Id {
		t.Fatal("switch did not remember the chosen company")
	}
	event, err := env.app.FindFirstRecordByFilter("security_events", "event = {:event} && user = {:user}", dbx.Params{"event": auth.EventCompanySwitched, "user": env.owner.Id})
	if err != nil {
		t.Fatal(err)
	}
	var metadata map[string]any
	if err := event.UnmarshalJSONField("metadata", &metadata); err != nil {
		t.Fatal(err)
	}
	if metadata["from_company_slug"] != "cedar-ridge-books" || metadata["to_company_slug"] != "alpha-books" {
		t.Fatalf("switch metadata = %#v", metadata)
	}

	// A foreign from slug is ignored; a switch to the company already current
	// records no event.
	before := countRecords(t, env.app, "security_events", `event = "company_switched"`)
	env.json(t, http.MethodPost, "/api/lineledger/companies/alpha-books/switch", `{"from":"foreign"}`, env.token, http.StatusOK)
	if after := countRecords(t, env.app, "security_events", `event = "company_switched"`); after != before {
		t.Fatal("switching to the current company recorded an event")
	}

	// The admin passes the step-up, so it is the role that refuses.
	adminUser, err := env.app.FindAuthRecordByToken(adminToken)
	if err != nil {
		t.Fatal(err)
	}
	if err := auth.RecordStaffTwoFactorConfirmed(env.app, adminUser, adminToken, time.Now()); err != nil {
		t.Fatal(err)
	}
	env.do(t, http.MethodDelete, "/api/lineledger/companies/cedar-ridge-books", `{"name":"Cedar Ridge Books"}`, adminToken, http.StatusForbidden)
	if company, err := env.app.FindFirstRecordByData("companies", "slug", "cedar-ridge-books"); err != nil || !company.GetDateTime("deleted_at").IsZero() {
		t.Fatalf("an admin deleted the company: %v", err)
	}
	// A session alone, even with a fresh password, cannot delete a company.
	if err := auth.RecordStaffPasswordConfirmed(env.app, env.owner, env.token); err != nil {
		t.Fatal(err)
	}
	env.do(t, http.MethodDelete, "/api/lineledger/companies/alpha-books", `{"name":"Alpha Books"}`, env.token, http.StatusForbidden)
	if company, err := env.app.FindFirstRecordByData("companies", "slug", "alpha-books"); err != nil || !company.GetDateTime("deleted_at").IsZero() {
		t.Fatalf("company deleted without the step-up: %v", err)
	}
	env.stepUp(t)
	env.do(t, http.MethodDelete, "/api/lineledger/companies/cedar-ridge-books", `{"name":"Wrong Name"}`, env.token, http.StatusUnprocessableEntity)
	env.do(t, http.MethodDelete, "/api/lineledger/companies/foreign", `{"name":"Foreign"}`, env.token, http.StatusNotFound)
	env.do(t, http.MethodDelete, "/api/lineledger/companies/alpha-books", `{"name":"Alpha Books"}`, env.token, http.StatusNoContent)

	deleted, err := env.app.FindRecordById("companies", second.Id)
	if err != nil {
		t.Fatal(err)
	}
	if deleted.GetDateTime("deleted_at").IsZero() {
		t.Fatal("deleted company was not soft-deleted")
	}
	if countRecords(t, env.app, "company_members", `company = "`+second.Id+`"`) != 1 {
		t.Fatal("membership rows must survive a soft delete, as in Laravel")
	}
	env.do(t, http.MethodPost, "/api/lineledger/companies/alpha-books/switch", `{}`, env.token, http.StatusNotFound)
	// A second delete sees the soft-deleted company as unavailable.
	env.do(t, http.MethodDelete, "/api/lineledger/companies/alpha-books", `{"name":"Alpha Books"}`, env.token, http.StatusNotFound)
	user, _ = env.app.FindRecordById("users", env.owner.Id)
	if user.GetString("current_company") != env.company.Id {
		t.Fatalf("deleting the current company did not fall back to the remaining company: %q", user.GetString("current_company"))
	}
	_ = admin
}

func TestProfileSettingsSaveNameAndEnglishOnly(t *testing.T) {
	env := newPersonalEnv(t)
	env.do(t, http.MethodGet, web.APIPrefix+"/settings/profile", "", "", http.StatusUnauthorized)
	profile := env.json(t, http.MethodGet, web.APIPrefix+"/settings/profile", "", env.token, http.StatusOK)
	if profile["email"] != env.owner.Email() || profile["name"] != env.owner.GetString("name") || profile["locale"] != "en" {
		t.Fatalf("profile = %#v", profile)
	}
	saved := env.json(t, http.MethodPut, web.APIPrefix+"/settings/profile", `{"name":"Renamed Owner","locale":"en"}`, env.token, http.StatusOK)
	if saved["name"] != "Renamed Owner" {
		t.Fatalf("saved profile = %#v", saved)
	}
	user, err := env.app.FindRecordById("users", env.owner.Id)
	if err != nil || user.GetString("name") != "Renamed Owner" {
		t.Fatalf("stored name = %q, err=%v", user.GetString("name"), err)
	}
	env.do(t, http.MethodPut, web.APIPrefix+"/settings/profile", `{"name":"","locale":"fr"}`, env.token, http.StatusUnprocessableEntity)
	env.do(t, http.MethodPut, web.APIPrefix+"/settings/profile", `{"name":"Owner","locale":"fr"}`, env.token, http.StatusUnprocessableEntity)
}

func TestAppearanceSavesBothPreferencesAndRejectsUnknownMode(t *testing.T) {
	env := newPersonalEnv(t)
	initial := env.json(t, http.MethodGet, "/api/lineledger/settings/appearance", "", env.token, http.StatusOK)
	if initial["calculator_mode"] != "standard" || initial["escape_goes_back"] != true {
		t.Fatalf("appearance defaults = %#v", initial)
	}
	saved := env.json(t, http.MethodPut, "/api/lineledger/settings/appearance",
		`{"calculator_mode":"adding_machine","escape_goes_back":false}`, env.token, http.StatusOK)
	if saved["calculator_mode"] != "adding_machine" || saved["escape_goes_back"] != false {
		t.Fatalf("saved appearance = %#v", saved)
	}
	reloaded := env.json(t, http.MethodGet, "/api/lineledger/settings/appearance", "", env.token, http.StatusOK)
	if reloaded["calculator_mode"] != "adding_machine" || reloaded["escape_goes_back"] != false {
		t.Fatalf("reloaded appearance = %#v", reloaded)
	}
	user, _ := env.app.FindRecordById("users", env.owner.Id)
	if user.GetString("calculator_mode") != "adding_machine" || user.GetString("escape_goes_back") != "false" {
		t.Fatal("appearance save did not persist to the user row")
	}
	env.do(t, http.MethodPut, "/api/lineledger/settings/appearance", `{"calculator_mode":"scientific"}`, env.token, http.StatusUnprocessableEntity)
	user, _ = env.app.FindRecordById("users", env.owner.Id)
	if user.GetString("calculator_mode") != "adding_machine" || user.GetString("escape_goes_back") != "false" {
		t.Fatal("invalid appearance save changed stored values")
	}
}

func TestNavigationPreferencesFilterTheSidebarAndStayPerUser(t *testing.T) {
	env := newPersonalEnv(t)
	initial := env.json(t, http.MethodGet, "/api/lineledger/settings/navigation", "", env.token, http.StatusOK)
	if initial["company"] == nil {
		t.Fatal("navigation settings did not resolve the current company")
	}
	nav := env.json(t, http.MethodGet, "/api/lineledger/companies/cedar-ridge-books/navigation", "", env.token, http.StatusOK)
	if !strings.Contains(fmt.Sprint(nav), "banking.transfers") {
		t.Fatalf("navigation before hiding = %s", nav)
	}
	saved := env.json(t, http.MethodPut, "/api/lineledger/settings/navigation",
		`{"hidden":["banking","banking.transfers","not.a.real.key"]}`, env.token, http.StatusOK)
	if fmt.Sprint(saved["hidden"]) != "[banking banking.transfers]" {
		t.Fatalf("hidden = %#v", saved["hidden"])
	}
	nav = env.json(t, http.MethodGet, "/api/lineledger/companies/cedar-ridge-books/navigation", "", env.token, http.StatusOK)
	for _, rawGroup := range nav["groups"].([]any) {
		group := rawGroup.(map[string]any)
		if group["key"] == "banking" {
			t.Fatalf("hidden banking group still rendered: %v", group)
		}
	}
	other, otherToken := addCompanyStaff(t, &companyTestEnv{app: env.app}, env.company.Id, "other-nav@example.test", string(auth.RoleOwner), nil)
	otherNav := env.json(t, http.MethodGet, "/api/lineledger/companies/cedar-ridge-books/navigation", "", otherToken, http.StatusOK)
	if !strings.Contains(fmt.Sprint(otherNav), "banking.transfers") {
		t.Fatal("one user's sidebar preference hid another user's link")
	}
	_ = other
	foreign := saveJournalRouteRecord(t, env.app, "companies", map[string]any{
		"name": "Separate sidebar", "slug": "separate-sidebar", "active": true,
		"address_country": "US", "currency_code": "USD", "fiscal_year_start_month": 1,
		"setup_completed_at": time.Now().UTC(),
	})
	env.do(t, http.MethodPut, "/api/lineledger/settings/navigation",
		fmt.Sprintf(`{"company_id":%q,"reset":true}`, foreign.Id), env.token, http.StatusConflict)
	reset := env.json(t, http.MethodPut, "/api/lineledger/settings/navigation", `{"hidden":[],"reset":true}`, env.token, http.StatusOK)
	if len(strList(t, reset["hidden"])) != 0 {
		t.Fatalf("reset left hidden keys: %#v", reset["hidden"])
	}
	nav = env.json(t, http.MethodGet, "/api/lineledger/companies/cedar-ridge-books/navigation", "", env.token, http.StatusOK)
	if !strings.Contains(fmt.Sprint(nav), "banking.transfers") {
		t.Fatal("reset did not restore the sidebar")
	}

	// A user with no remembered company gets an empty page, and saving is refused.
	homeless := saveJournalRouteRecord(t, env.app, "users", map[string]any{
		"name": "No Company", "email": "no-company@example.test", "password": "Example!12345",
		"verified": true, "active": true,
	})
	for _, doc := range env.policy.Options().RequiredLegalDocs {
		saveJournalRouteRecord(t, env.app, "legal_acceptances", map[string]any{
			"user": homeless.Id, "document_key": doc.Key, "version": doc.Version, "accepted_at": time.Now().UTC(),
		})
	}
	homelessToken, _ := homeless.NewAuthToken()
	empty := env.json(t, http.MethodGet, "/api/lineledger/settings/navigation", "", homelessToken, http.StatusOK)
	if empty["company"] != nil || len(strList(t, empty["hidden"])) != 0 {
		t.Fatalf("no-company navigation = %#v", empty)
	}
}

func TestLegalSettingsListsAcceptanceState(t *testing.T) {
	env := newPersonalEnv(t)
	body := env.json(t, http.MethodGet, "/api/lineledger/settings/legal", "", env.token, http.StatusOK)
	documents, _ := body["documents"].([]any)
	if len(documents) != 2 {
		t.Fatalf("documents = %d, want terms and privacy", len(documents))
	}
	for _, raw := range documents {
		document := raw.(map[string]any)
		if document["requires_acceptance"] != true || document["accepted_at"] == "" || document["stale"] != false {
			t.Fatalf("document = %#v", document)
		}
	}
}

func (env *personalEnv) otp(t *testing.T) *core.OTP {
	t.Helper()
	otp := core.NewOTP(env.app)
	otp.SetCollectionRef(env.owner.Collection().Id)
	otp.SetRecordRef(env.owner.Id)
	otp.SetSentTo(env.owner.Email())
	otp.SetPassword("123456")
	if err := env.app.Save(otp); err != nil {
		t.Fatal(err)
	}
	return otp
}

func (env *personalEnv) stepUp(t *testing.T) {
	t.Helper()
	otp := env.otp(t)
	env.do(t, http.MethodPost, "/api/lineledger/auth/two-factor/confirm", fmt.Sprintf(`{"otp_id":%q,"code":"123456"}`, otp.Id), env.token, http.StatusNoContent)
}

// A code sent to someone else confirms nothing.
func TestTwoFactorCodeBelongsToItsAccount(t *testing.T) {
	env := newPersonalEnv(t)
	other := saveJournalRouteRecord(t, env.app, "users", map[string]any{
		"name": "Other", "email": "other-code@example.test", "password": "Example!12345", "verified": true, "active": true,
	})
	otp := env.otp(t)
	otp.SetRecordRef(other.Id)
	if err := env.app.Save(otp); err != nil {
		t.Fatal(err)
	}
	env.do(t, http.MethodPost, "/api/lineledger/auth/two-factor/confirm", fmt.Sprintf(`{"otp_id":%q,"code":"123456"}`, otp.Id), env.token, http.StatusUnprocessableEntity)
	env.do(t, http.MethodGet, "/api/lineledger/settings/security", "", env.token, http.StatusForbidden)
}

// An emailed code never stands in for the password.
func TestTwoFactorCodeIsNotAPassword(t *testing.T) {
	env := newPersonalEnv(t)
	env.stepUp(t)
	if _, err := auth.RequirePrivilegedStaff(env.app, env.token, time.Now()); !errors.Is(err, auth.ErrRecentAuthRequired) {
		t.Fatalf("privileged command after a code = %v", err)
	}
	if err := auth.RecordStaffPasswordConfirmed(env.app, env.owner, env.token); err != nil {
		t.Fatal(err)
	}
	if _, err := auth.RequirePrivilegedStaff(env.app, env.token, time.Now()); err != nil {
		t.Fatalf("privileged command after the password = %v", err)
	}
}

// Rotating the session keeps the original confirmation time, the change is
// logged, and wrong passwords run out.
func TestPasswordChangeKeepsTheWindowAndIsLimited(t *testing.T) {
	env := newPersonalEnv(t)
	started := time.Now().Add(-10 * time.Minute)
	if err := auth.RecordStaffTwoFactorConfirmed(env.app, env.owner, env.token, started); err != nil {
		t.Fatal(err)
	}
	changed := env.json(t, http.MethodPut, "/api/lineledger/settings/security/password",
		`{"current_password":"Example!12345","password":"NewPassword!123","password_confirmation":"NewPassword!123"}`, env.token, http.StatusOK)
	check := func(token string) {
		t.Helper()
		at, err := auth.TwoFactorConfirmedAt(env.app, token, time.Now())
		if err != nil || at.Sub(started).Abs() > time.Second {
			t.Fatalf("confirmed at %v, want %v (%v)", at, started, err)
		}
	}
	token := changed["token"].(string)
	check(token)
	if countRecords(t, env.app, auth.CollectionSecurityEvents, "event = 'password_changed'") != 1 {
		t.Fatal("the password change was not logged")
	}
	out := env.json(t, http.MethodPost, "/api/lineledger/auth/logout-all", `{"password":"NewPassword!123"}`, token, http.StatusOK)
	token = out["token"].(string)
	check(token)
	bad := `{"current_password":"wrong","password":"NewPassword!124","password_confirmation":"NewPassword!124"}`
	for range 4 {
		env.do(t, http.MethodPut, "/api/lineledger/settings/security/password", bad, token, http.StatusUnprocessableEntity)
	}
	env.do(t, http.MethodPut, "/api/lineledger/settings/security/password", bad, token, http.StatusTooManyRequests)
}

func TestSecurityStepUpPasswordChangeAndSessionRevocation(t *testing.T) {
	env := newPersonalEnv(t)
	env.do(t, http.MethodGet, "/api/lineledger/settings/security", "", env.token, http.StatusForbidden)
	status := env.json(t, http.MethodGet, "/api/lineledger/auth/two-factor/status", "", env.token, http.StatusOK)
	if status["required"] != true || status["confirmed"] != false {
		t.Fatalf("status = %#v", status)
	}
	otp := env.otp(t)
	env.do(t, http.MethodPost, "/api/lineledger/auth/two-factor/confirm",
		fmt.Sprintf(`{"otp_id":%q,"code":"000000"}`, otp.Id), env.token, http.StatusUnprocessableEntity)
	env.do(t, http.MethodPost, "/api/lineledger/auth/two-factor/confirm",
		fmt.Sprintf(`{"otp_id":%q,"code":"123456"}`, otp.Id), env.token, http.StatusNoContent)
	security := env.json(t, http.MethodGet, "/api/lineledger/settings/security", "", env.token, http.StatusOK)
	twoFactor, _ := security["two_factor"].(map[string]any)
	if twoFactor["confirmed"] != true {
		t.Fatalf("security = %#v", security)
	}

	env.do(t, http.MethodPut, "/api/lineledger/settings/security/password",
		`{"current_password":"wrong","password":"NewPassword!123","password_confirmation":"NewPassword!123"}`,
		env.token, http.StatusUnprocessableEntity)
	env.do(t, http.MethodPut, "/api/lineledger/settings/security/password",
		`{"current_password":"Example!12345","password":"weak","password_confirmation":"weak"}`,
		env.token, http.StatusUnprocessableEntity)
	changed := env.json(t, http.MethodPut, "/api/lineledger/settings/security/password",
		`{"current_password":"Example!12345","password":"NewPassword!123","password_confirmation":"NewPassword!123"}`,
		env.token, http.StatusOK)
	newToken, _ := changed["token"].(string)
	if newToken == "" {
		t.Fatal("password change did not return a continuing token")
	}
	user, _ := env.app.FindRecordById("users", env.owner.Id)
	if !user.ValidatePassword("NewPassword!123") {
		t.Fatal("password change did not persist")
	}
	// PocketBase rotates tokenKey on a password change, so the old token dies
	// and the returned token carries the step-up confirmation.
	env.do(t, http.MethodGet, "/api/lineledger/settings/security", "", env.token, http.StatusUnauthorized)
	env.do(t, http.MethodGet, "/api/lineledger/settings/security", "", newToken, http.StatusOK)

	// Signing out other sessions rotates the token again and keeps the
	// continuing session confirmed.
	user, _ = env.app.FindRecordById("users", env.owner.Id)
	secondToken, _ := user.NewAuthToken()
	revoked := env.json(t, http.MethodPost, "/api/lineledger/auth/logout-all", `{"password":"NewPassword!123"}`, newToken, http.StatusOK)
	thirdToken, _ := revoked["token"].(string)
	env.do(t, http.MethodGet, "/api/lineledger/settings/security", "", secondToken, http.StatusUnauthorized)
	env.do(t, http.MethodGet, "/api/lineledger/settings/security", "", thirdToken, http.StatusOK)
}

func TestImportTemplateHeadersAndSectionGates(t *testing.T) {
	env := newPersonalEnv(t)
	accountTemplate := env.do(t, http.MethodGet, "/api/lineledger/companies/cedar-ridge-books/accounts/template", "", env.token, http.StatusOK)
	if accountTemplate.Header().Get("Content-Disposition") != `attachment; filename="chart-of-accounts-import-template.csv"` ||
		accountTemplate.Header().Get("Content-Type") != "text/csv; charset=UTF-8" ||
		accountTemplate.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("account template headers = %v", accountTemplate.Header())
	}
	if !strings.HasPrefix(accountTemplate.Body.String(), "code,name,subtype,parent_code,description\n") {
		t.Fatalf("account template header = %q", accountTemplate.Body.String())
	}
	items := env.do(t, http.MethodGet, "/api/lineledger/companies/cedar-ridge-books/settings/lists/items/template", "", env.token, http.StatusOK)
	wantItems := "sku,name,description,type,item_category,is_inventory,income_account_code,expense_account_code,inventory_asset_account_code,cogs_account_code,default_price,default_tax_code,reorder_point\n"
	if !strings.HasPrefix(items.Body.String(), wantItems) {
		t.Fatalf("items header = %q", items.Body.String())
	}
	if !strings.Contains(items.Body.String(), ",TAX,") || strings.Contains(items.Body.String(), ",GST,") {
		t.Fatalf("items template is not US-only: %s", items.Body)
	}
	categories := env.do(t, http.MethodGet, "/api/lineledger/companies/cedar-ridge-books/settings/lists/item-categories/template", "", env.token, http.StatusOK)
	if !strings.HasPrefix(categories.Body.String(), "name,parent_name,is_active\n") {
		t.Fatalf("category header = %q", categories.Body.String())
	}
	env.do(t, http.MethodGet, "/api/lineledger/companies/cedar-ridge-books/settings/lists/tax-codes/template", "", env.token, http.StatusNotFound)

	wantHeaders := map[string]string{
		"chart_of_accounts":         "code,name,subtype,parent_code,description\n",
		"customers":                 "display_name,company_name,first_name,last_name,email,phone,tax_number,billing_line1,billing_line2,billing_city,billing_region,billing_postal_code,billing_country,shipping_line1,shipping_line2,shipping_city,shipping_region,shipping_postal_code,shipping_country,notes\n",
		"vendors":                   "display_name,company_name,first_name,last_name,email,phone,tax_number,billing_line1,billing_line2,billing_city,billing_region,billing_postal_code,billing_country,shipping_line1,shipping_line2,shipping_city,shipping_region,shipping_postal_code,shipping_country,notes\n",
		"items":                     wantItems,
		"open_invoices":             "customer_display_name,invoice_no,invoice_date,due_date,balance_remaining,memo\n",
		"open_bills":                "vendor_display_name,bill_no,vendor_reference,bill_date,due_date,balance_remaining,memo\n",
		"general_ledger":            "trans_no,type,date,num,name,memo,account,debit,credit\n",
		"inventory_opening_balance": "sku,qty_on_hand,unit_cost\n",
		"fixed_assets":              "asset_no,name,category_name,asset_account_code,accum_depreciation_account_code,depreciation_expense_account_code,acquired_date,in_service_date,cost,salvage_value,useful_life_months,accumulated_depreciation_to_date,serial_number,location,description\n",
		"trial_balance":             "account_code,debit,credit\n",
	}
	for step, header := range wantHeaders {
		res := env.do(t, http.MethodGet, "/api/lineledger/companies/cedar-ridge-books/import-from-quickbooks/templates/"+step, "", env.token, http.StatusOK)
		if !strings.HasPrefix(res.Body.String(), header) {
			t.Fatalf("%s header = %q, want %q", step, firstLine(res.Body.String()), header)
		}
	}
	env.do(t, http.MethodGet, "/api/lineledger/companies/cedar-ridge-books/import-from-quickbooks/templates/setup", "", env.token, http.StatusNotFound)

	bankingUser, bankingToken := addCompanyStaff(t, &companyTestEnv{app: env.app}, env.company.Id, "banking-only@example.test", string(auth.RoleCustom), []auth.Section{auth.SectionBanking})
	_ = bankingUser
	env.do(t, http.MethodGet, "/api/lineledger/companies/cedar-ridge-books/accounts/template", "", bankingToken, http.StatusForbidden)
	env.do(t, http.MethodGet, "/api/lineledger/companies/cedar-ridge-books/settings/lists/items/template", "", bankingToken, http.StatusForbidden)
	env.do(t, http.MethodGet, "/api/lineledger/companies/cedar-ridge-books/import-from-quickbooks/templates/items", "", bankingToken, http.StatusForbidden)

	other := saveJournalRouteRecord(t, env.app, "companies", map[string]any{
		"name": "Other Template Co", "slug": "other-template-co", "active": true, "address_country": "US",
		"currency_code": "USD", "fiscal_year_start_month": 1, "timezone": "UTC",
		"setup_completed_at": time.Now().UTC(),
	})
	_, otherToken := addCompanyStaff(t, &companyTestEnv{app: env.app}, other.Id, "other-template@example.test", string(auth.RoleOwner), nil)
	// Cross-tenant authorization is a uniform 404, like the rest of the access layer.
	env.do(t, http.MethodGet, "/api/lineledger/companies/cedar-ridge-books/accounts/template", "", otherToken, http.StatusNotFound)
}

func firstLine(body string) string {
	if index := strings.IndexByte(body, '\n'); index >= 0 {
		return body[:index+1]
	}
	return body
}

func countRecords(t *testing.T, app core.App, collection, filter string) int {
	t.Helper()
	if filter == "" {
		filter = "id != ''"
	}
	records, err := app.FindRecordsByFilter(collection, filter, "", 0, 0)
	if err != nil {
		t.Fatalf("count %s: %v", collection, err)
	}
	return len(records)
}

func TestTwoFactorConfirmationBudgetSharedAcrossTokens(t *testing.T) {
	env := newPersonalEnv(t)
	secondToken, err := auth.NewStaffSessionToken(env.owner)
	if err != nil {
		t.Fatal(err)
	}
	const path = "/api/lineledger/auth/two-factor/confirm"
	otp := env.otp(t)
	for range 5 {
		env.do(t, http.MethodPost, path, fmt.Sprintf(`{"otp_id":%q,"code":"000000"}`, otp.Id),
			env.token, http.StatusUnprocessableEntity)
	}
	env.do(t, http.MethodPost, path, fmt.Sprintf(`{"otp_id":%q,"code":"123456"}`, otp.Id),
		secondToken, http.StatusTooManyRequests)
}
