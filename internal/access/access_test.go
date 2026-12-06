package access_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"sort"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/pocketbase/apis"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	_ "ganigeorgiev.com/pocketbase/pocketbase/migrations"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/subscriptions"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/types"

	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/pbtest"
	_ "github.com/compdani/lineledger/migrations"
)

const testStaffPass = "CorrectHorseBattery9!"

type testEnv struct {
	t      testing.TB
	app    *core.BaseApp
	access *access.Access
	mux    http.Handler
}

func newTestEnv(t testing.TB, opts ...access.Options) *testEnv {
	t.Helper()

	app := core.NewBaseApp(core.BaseAppConfig{
		DataDir: pbtest.Dir(t),
	})
	if err := app.Bootstrap(); err != nil {
		t.Fatalf("bootstrap test app: %v", err)
	}
	if err := app.RunAppMigrations(); err != nil {
		t.Fatalf("run app migrations: %v", err)
	}
	if err := app.ReloadCachedCollections(); err != nil {
		t.Fatalf("reload cached collections: %v", err)
	}
	app.Settings().Logs.MaxDays = 0

	auth.Register(app)
	var acc *access.Access
	if len(opts) == 0 {
		access.Register(app)
		acc = access.New()
	} else {
		acc = access.New(opts...)
		acc.Register(app)
	}

	t.Cleanup(func() {
		_ = app.ClearBootstrap()
	})

	router, err := apis.NewRouter(app)
	if err != nil {
		t.Fatalf("build router: %v", err)
	}
	serveEvent := new(core.ServeEvent)
	serveEvent.App = app
	serveEvent.Router = router
	app.OnServe().Unbind("__pbCronStart__")
	if err := app.OnServe().Trigger(serveEvent, func(se *core.ServeEvent) error {
		return se.Next()
	}); err != nil {
		t.Fatalf("trigger OnServe: %v", err)
	}
	mux, err := router.BuildMux()
	if err != nil {
		t.Fatalf("build mux: %v", err)
	}

	return &testEnv{
		t:      t,
		app:    app,
		access: acc,
		mux:    mux,
	}
}

type httpRes struct {
	status int
	body   []byte
	header http.Header
}

func (r httpRes) json(t testing.TB) map[string]any {
	t.Helper()
	out := map[string]any{}
	if len(r.body) > 0 {
		if err := json.Unmarshal(r.body, &out); err != nil {
			t.Fatalf("decode JSON %q: %v", string(r.body), err)
		}
	}
	return out
}

func (e *testEnv) do(method, path string, body any, token string) httpRes {
	e.t.Helper()

	var reader *bytes.Reader
	switch v := body.(type) {
	case nil:
		reader = bytes.NewReader(nil)
	case string:
		reader = bytes.NewReader([]byte(v))
	case []byte:
		reader = bytes.NewReader(v)
	default:
		raw, err := json.Marshal(body)
		if err != nil {
			e.t.Fatalf("marshal body: %v", err)
		}
		reader = bytes.NewReader(raw)
	}

	req := httptest.NewRequest(method, path, reader)
	req.Header.Set("Content-Type", "application/json")
	req.RemoteAddr = "198.51.100.25:44321"
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}

	rec := httptest.NewRecorder()
	e.mux.ServeHTTP(rec, req)
	res := rec.Result()
	defer res.Body.Close()

	return httpRes{
		status: res.StatusCode,
		body:   rec.Body.Bytes(),
		header: res.Header.Clone(),
	}
}

func expectStatus(t testing.TB, res httpRes, want int, label string) {
	t.Helper()
	if res.status != want {
		t.Fatalf("%s: status = %d, want %d; body=%s", label, res.status, want, string(res.body))
	}
}

func (e *testEnv) createStaff(name, email, _ string, active, verified, siteAdmin bool) *core.Record {
	e.t.Helper()
	col, err := e.app.FindCachedCollectionByNameOrId(auth.CollectionUsers)
	if err != nil {
		e.t.Fatal(err)
	}
	rec := core.NewRecord(col)
	rec.Set("name", name)
	rec.SetEmail(email)
	rec.SetPassword(testStaffPass)
	rec.Set("active", active)
	rec.Set("site_admin", siteAdmin)
	rec.SetVerified(verified)
	if err := e.app.Save(rec); err != nil {
		e.t.Fatalf("create staff %q: %v", email, err)
	}
	return rec
}

func (e *testEnv) createSuperuser(email string) *core.Record {
	e.t.Helper()
	col, err := e.app.FindCachedCollectionByNameOrId(core.CollectionNameSuperusers)
	if err != nil {
		e.t.Fatal(err)
	}
	rec := core.NewRecord(col)
	rec.SetEmail(email)
	rec.SetPassword(testStaffPass)
	if err := e.app.Save(rec); err != nil {
		e.t.Fatalf("create superuser %q: %v", email, err)
	}
	return rec
}

func (e *testEnv) acceptLegal(userID, docKey, version string) {
	e.t.Helper()
	col, err := e.app.FindCachedCollectionByNameOrId(auth.CollectionLegalAcceptances)
	if err != nil {
		e.t.Fatal(err)
	}
	rec := core.NewRecord(col)
	rec.Set("user", userID)
	rec.Set("document_key", docKey)
	rec.Set("version", version)
	rec.Set("accepted_at", time.Now().UTC())
	if err := e.app.Save(rec); err != nil {
		e.t.Fatalf("accept legal %s@%s for %s: %v", docKey, version, userID, err)
	}
}

func (e *testEnv) acceptAllCurrentLegal(userID string) {
	e.t.Helper()
	e.acceptLegal(userID, "terms", access.DefaultLegalTermsVersion)
	e.acceptLegal(userID, "privacy", access.DefaultLegalPrivacyVersion)
}

func (e *testEnv) createCompany(name, slug string, active, setupComplete bool) *core.Record {
	e.t.Helper()
	col, err := e.app.FindCachedCollectionByNameOrId(auth.CollectionCompanies)
	if err != nil {
		e.t.Fatal(err)
	}
	rec := core.NewRecord(col)
	rec.Set("name", name)
	rec.Set("slug", slug)
	rec.Set("fiscal_year_start_month", 1)
	rec.Set("active", active)
	rec.Set("currency_code", "CAD")
	rec.Set("organization_type", "for_profit")
	// Payroll is on by default in the US port; the switch exists per company.
	if col.Fields.GetByName("features_payroll") != nil {
		rec.Set("features_payroll", true)
	}
	if setupComplete {
		rec.Set("setup_completed_at", time.Now().UTC())
	}
	if err := e.app.Save(rec); err != nil {
		e.t.Fatalf("create company %q: %v", slug, err)
	}
	return rec
}

func (e *testEnv) createMembership(companyID, userID string, role auth.CompanyRole, sections []auth.Section, active bool) *core.Record {
	e.t.Helper()
	col, err := e.app.FindCachedCollectionByNameOrId(auth.CollectionCompanyMembers)
	if err != nil {
		e.t.Fatal(err)
	}
	rec := core.NewRecord(col)
	rec.Set("company", companyID)
	rec.Set("user", userID)
	rec.Set("role", string(role))
	secStrings := make([]string, 0, len(sections))
	for _, s := range sections {
		secStrings = append(secStrings, string(s))
	}
	rec.Set("sections", secStrings)
	rec.Set("active", active)
	if err := e.app.Save(rec); err != nil {
		e.t.Fatalf("create membership: %v", err)
	}
	return rec
}

func (e *testEnv) enrollVerifiedPortal(audience auth.PortalAudience, companyID, contactRef, email, name, _ string) (*core.Record, *core.Record) {
	e.t.Helper()
	res, err := auth.EnrollPortalContact(e.app, auth.EnrollPortalContactInput{
		Audience:    audience,
		CompanyID:   companyID,
		ContactRef:  contactRef,
		Email:       email,
		DisplayName: name,
	})
	if err != nil {
		e.t.Fatalf("enroll portal %s %q: %v", audience, email, err)
	}
	acct, err := e.app.FindRecordById(audience.CollectionName(), res.Account.Id)
	if err != nil {
		e.t.Fatal(err)
	}
	if !acct.Verified() {
		acct.SetVerified(true)
		if err := e.app.Save(acct); err != nil {
			e.t.Fatalf("verify portal account: %v", err)
		}
	}
	return acct, res.Link
}

func (e *testEnv) mintToken(rec *core.Record) string {
	e.t.Helper()
	tok, err := rec.NewAuthToken()
	if err != nil {
		e.t.Fatalf("mint auth token for %s/%s: %v", rec.Collection().Name, rec.Id, err)
	}
	return tok
}

func (e *testEnv) setMaintenanceMode(enabled bool) {
	e.t.Helper()
	rec, err := e.app.FindFirstRecordByFilter(auth.CollectionSiteSettings, "key = 'maintenance_mode'")
	if err != nil {
		e.t.Fatalf("find maintenance_mode setting: %v", err)
	}
	rec.Set("enabled", enabled)
	rec.Set("value", enabled)
	if err := e.app.Save(rec); err != nil {
		e.t.Fatalf("save maintenance_mode=%v: %v", enabled, err)
	}
}

func (e *testEnv) setDisabledSections(sections []string) {
	e.t.Helper()
	rec, err := e.app.FindFirstRecordByFilter(auth.CollectionSiteSettings, "key = 'disabled_sections'")
	if err != nil {
		col, colErr := e.app.FindCachedCollectionByNameOrId(auth.CollectionSiteSettings)
		if colErr != nil {
			e.t.Fatal(colErr)
		}
		rec = core.NewRecord(col)
		rec.Set("key", access.SiteSettingDisabledSections)
	}
	rec.Set("enabled", len(sections) > 0)
	rec.Set("value", sections)
	if err := e.app.Save(rec); err != nil {
		e.t.Fatalf("save disabled_sections: %v", err)
	}
}

// ---------------------------------------------------------------------------
// 1. Schema Manifest & Fail-Closed Drift Detection
// ---------------------------------------------------------------------------

func TestManifestValidatesMigratedSchemaAndFailsClosedOnDrift(t *testing.T) {
	env := newTestEnv(t)

	if err := access.ValidateSchema(env.app); err != nil {
		t.Fatalf("ValidateSchema on freshly migrated DB failed: %v", err)
	}

	// Verify deferred Phase 2 reference lookups are explicitly tracked.
	deferred := access.DeferredPhase2Projections()
	gotDeferred := make([]string, 0, len(deferred))
	for _, d := range deferred {
		gotDeferred = append(gotDeferred, d.Collection)
	}
	for _, want := range []string{"payment_terms", "payment_methods", "item_categories", "classes", "locations"} {
		if !slices.Contains(gotDeferred, want) {
			t.Fatalf("DeferredPhase2Projections missing %q; got %v", want, gotDeferred)
		}
	}

	// Drift 1: an unmanifested collection fails closed.
	rogue := core.NewBaseCollection("unmanifested_table")
	if err := env.app.Save(rogue); err != nil {
		t.Fatal(err)
	}
	if err := access.ValidateSchema(env.app); err == nil {
		t.Fatal("ValidateSchema succeeded despite unmanifested collection")
	}
	if err := env.app.Delete(rogue); err != nil {
		t.Fatal(err)
	}

	// Drift 2: unlocking a locked collection fails closed.
	companies, err := env.app.FindCollectionByNameOrId(auth.CollectionCompanies)
	if err != nil {
		t.Fatal(err)
	}
	companies.ListRule = types.Pointer("@request.auth.id != ''")
	if err := env.app.Save(companies); err != nil {
		t.Fatal(err)
	}
	if err := access.ValidateSchema(env.app); err == nil {
		t.Fatal("ValidateSchema succeeded despite unlocked companies collection")
	}
	companies.ListRule = nil
	if err := env.app.Save(companies); err != nil {
		t.Fatal(err)
	}

	// Drift 3: enabling native batch API fails closed.
	env.app.Settings().Batch.Enabled = true
	if err := access.ValidateSchema(env.app); err == nil {
		t.Fatal("ValidateSchema succeeded with Batch.Enabled=true")
	}
	env.app.Settings().Batch.Enabled = false

	if err := access.ValidateSchema(env.app); err != nil {
		t.Fatalf("ValidateSchema failed after restoring clean state: %v", err)
	}
}

// ---------------------------------------------------------------------------
// 2. GET /api/lineledger/me: Audiences, Auth Separation, Live Revocation
// ---------------------------------------------------------------------------

func TestMeEndpointAudiencesRevocationAndIsolation(t *testing.T) {
	env := newTestEnv(t)

	coAlpha := env.createCompany("Alpha Corp", "alpha-corp", true, true)
	coBeta := env.createCompany("Beta Setup Pending", "beta-setup", true, false)
	coInactive := env.createCompany("Inactive Co", "inactive-co", false, true)
	coDeleted := env.createCompany("Deleted Co", "deleted-co", true, true)
	coDeleted.Set("deleted_at", time.Now().UTC())
	if err := env.app.Save(coDeleted); err != nil {
		t.Fatal(err)
	}
	coForeign := env.createCompany("Foreign Co", "foreign-co", true, true)

	// Same email used across staff, customer portal, and employee portal to prove
	// strict audience separation.
	sharedEmail := "shared.person@example.test"
	staff := env.createStaff("Shared Staff", sharedEmail, "fr", true, true, false)
	staffToken := env.mintToken(staff)

	// Note: staff has NOT accepted legal documents yet, and coBeta has incomplete setup.
	// /api/lineledger/me must still bootstrap identity and live allowed companies.
	memAlpha := env.createMembership(coAlpha.Id, staff.Id, auth.RoleOwner, nil, true)
	env.createMembership(coBeta.Id, staff.Id, auth.RoleAccountant, nil, true)
	env.createMembership(coInactive.Id, staff.Id, auth.RoleAdmin, nil, true)
	env.createMembership(coDeleted.Id, staff.Id, auth.RoleAdmin, nil, true)
	revokedMem := env.createMembership(coForeign.Id, staff.Id, auth.RoleAdmin, nil, true)
	revokedMem.Set("revoked_at", time.Now().UTC())
	if err := env.app.Save(revokedMem); err != nil {
		t.Fatal(err)
	}

	customer, _ := env.enrollVerifiedPortal(auth.AudienceCustomer, coForeign.Id, "cust-100", sharedEmail, "Shared Customer", "en")
	_, _ = env.enrollVerifiedPortal(auth.AudienceCustomer, coAlpha.Id, "cust-101", sharedEmail, "Shared Customer", "en")
	customerToken := env.mintToken(customer)

	employee, _ := env.enrollVerifiedPortal(auth.AudienceEmployee, coAlpha.Id, "emp-200", sharedEmail, "Shared Employee", "")
	employeeToken := env.mintToken(employee)

	superuser := env.createSuperuser("operator@example.test")
	superuserToken := env.mintToken(superuser)

	t.Run("unauthenticated and invalid tokens fail closed", func(t *testing.T) {
		res := env.do(http.MethodGet, access.MePath, nil, "")
		expectStatus(t, res, http.StatusUnauthorized, "guest /me")
		if got := res.header.Get("Cache-Control"); got != "no-store" {
			t.Fatalf("Cache-Control = %q, want no-store", got)
		}

		res = env.do(http.MethodGet, access.MePath, nil, "not-a-jwt-token")
		expectStatus(t, res, http.StatusUnauthorized, "malformed token /me")

		// PocketBase operator superusers never assume application roles.
		res = env.do(http.MethodGet, access.MePath, nil, superuserToken)
		expectStatus(t, res, http.StatusForbidden, "superuser /me")
	})

	t.Run("staff receives exact contract and only live allowed companies", func(t *testing.T) {
		res := env.do(http.MethodGet, access.MePath, nil, staffToken)
		expectStatus(t, res, http.StatusOK, "staff /me")
		if got := res.header.Get("Cache-Control"); got != "no-store" {
			t.Fatalf("Cache-Control = %q, want no-store", got)
		}

		raw := res.json(t)
		keys := sortedMapKeys(raw)
		wantKeys := []string{"audience", "companies", "company_access", "email", "id", "locale", "name", "outstandingLegal", "site_admin"}
		if !slices.Equal(keys, wantKeys) {
			t.Fatalf("/me top-level keys = %v, want %v", keys, wantKeys)
		}

		var body access.MeResponse
		if err := json.Unmarshal(res.body, &body); err != nil {
			t.Fatalf("unmarshal MeResponse: %v", err)
		}
		if body.ID != staff.Id || body.Email != sharedEmail || body.Name != "Shared Staff" || body.Locale != "en" || body.Audience != "staff" {
			t.Fatalf("unexpected staff /me payload: %+v", body)
		}
		wantCompanies := []access.MeCompany{
			{ID: coAlpha.Id, Slug: "alpha-corp", Name: "Alpha Corp", Role: "owner"},
			{ID: coBeta.Id, Slug: "beta-setup", Name: "Beta Setup Pending", Role: "accountant"},
		}
		if !slices.Equal(body.Companies, wantCompanies) {
			t.Fatalf("staff /me companies = %+v, want %+v", body.Companies, wantCompanies)
		}

		if !slices.Equal(body.CompanyAccess["alpha-corp"].Sections, auth.AllSections()) ||
			!slices.Equal(body.CompanyAccess["beta-setup"].Sections, auth.RoleAccountant.Sections()) ||
			len(body.CompanyAccess) != len(wantCompanies) {
			t.Fatalf("staff /me company section grants = %+v", body.CompanyAccess)
		}

		// A member sees which sections are off, per company and for the platform.
		meDisabled := func() []auth.Section {
			t.Helper()
			got := env.do(http.MethodGet, access.MePath, nil, staffToken)
			expectStatus(t, got, http.StatusOK, "staff /me disabled sections")
			var body access.MeResponse
			if err := json.Unmarshal(got.body, &body); err != nil {
				t.Fatal(err)
			}
			return body.CompanyAccess["alpha-corp"].DisabledSections
		}
		hasSwitch := coAlpha.Collection().Fields.GetByName("features_payroll") != nil
		hasOverride := coAlpha.Collection().Fields.GetByName("payroll_admin_enabled_at") != nil
		if !hasSwitch || !hasOverride {
			t.Fatal("companies schema lacks the payroll switches")
		}
		save := func(field string, value any) {
			t.Helper()
			coAlpha.Set(field, value)
			if err := env.app.Save(coAlpha); err != nil {
				t.Fatal(err)
			}
		}
		save("features_payroll", false)
		if got := meDisabled(); !slices.Equal(got, []auth.Section{auth.SectionPayroll}) {
			t.Fatalf("payroll switched off = %v", got)
		}
		env.setDisabledSections([]string{"banking", "payroll"})
		if got := meDisabled(); !slices.Equal(got, []auth.Section{auth.SectionBanking, auth.SectionPayroll}) {
			t.Fatalf("platform disabled = %v", got)
		}
		save("payroll_admin_enabled_at", time.Now().UTC())
		if got := meDisabled(); !slices.Equal(got, []auth.Section{auth.SectionBanking}) {
			t.Fatalf("payroll enabled by an administrator = %v", got)
		}
		save("payroll_admin_enabled_at", "")
		save("features_payroll", true)
		env.setDisabledSections(nil)

		// Live membership revocation immediately removes coAlpha on the same token.
		memAlpha.Set("active", false)
		if err := env.app.Save(memAlpha); err != nil {
			t.Fatal(err)
		}
		res = env.do(http.MethodGet, access.MePath, nil, staffToken)
		expectStatus(t, res, http.StatusOK, "staff /me after revoking alpha")
		var afterRevoke access.MeResponse
		if err := json.Unmarshal(res.body, &afterRevoke); err != nil {
			t.Fatal(err)
		}
		if len(afterRevoke.Companies) != 1 || afterRevoke.Companies[0].ID != coBeta.Id {
			t.Fatalf("expected only beta after alpha revoke, got %+v", afterRevoke.Companies)
		}

		// Restore alpha membership and change role live to prove /me reflects role updates on the same token.
		memAlpha.Set("active", true)
		memAlpha.Set("role", string(auth.RoleAdmin))
		if err := env.app.Save(memAlpha); err != nil {
			t.Fatal(err)
		}
		res = env.do(http.MethodGet, access.MePath, nil, staffToken)
		expectStatus(t, res, http.StatusOK, "staff /me after role change")
		var afterRoleChange access.MeResponse
		if err := json.Unmarshal(res.body, &afterRoleChange); err != nil {
			t.Fatal(err)
		}
		if len(afterRoleChange.Companies) != 2 || afterRoleChange.Companies[0].Role != "admin" {
			t.Fatalf("expected updated live role=admin on alpha, got %+v", afterRoleChange.Companies)
		}
		memAlpha.Set("role", string(auth.RoleOwner))
		if err := env.app.Save(memAlpha); err != nil {
			t.Fatal(err)
		}

		// Staff with zero companies gets non-null empty JSON array [].
		loner := env.createStaff("No Company", "loner@example.test", "", true, true, false)
		res = env.do(http.MethodGet, access.MePath, nil, env.mintToken(loner))
		expectStatus(t, res, http.StatusOK, "zero-company staff /me")
		if !bytes.Contains(res.body, []byte(`"companies":[]`)) {
			t.Fatalf("expected empty JSON array companies:[], got %s", string(res.body))
		}
		if got := res.json(t)["locale"]; got != "en" {
			t.Fatalf("default locale = %v, want en", got)
		}
	})

	t.Run("customer portal isolation, reconciliation exclusion, and live revocation", func(t *testing.T) {
		// Create ambiguity on coAlpha by enrolling a second contact with the same email.
		ambRes, err := auth.EnrollPortalContact(env.app, auth.EnrollPortalContactInput{
			Audience:    auth.AudienceCustomer,
			CompanyID:   coAlpha.Id,
			ContactRef:  "cust-102-dup",
			Email:       sharedEmail,
			DisplayName: "Duplicate Contact",
		})
		if err != nil || !ambRes.Ambiguous {
			t.Fatalf("expected ambiguous enrollment on coAlpha: res=%+v err=%v", ambRes, err)
		}

		res := env.do(http.MethodGet, access.MePath, nil, customerToken)
		expectStatus(t, res, http.StatusOK, "customer /me")
		var body access.MeResponse
		if err := json.Unmarshal(res.body, &body); err != nil {
			t.Fatal(err)
		}
		if body.Audience != "customer" || body.ID != customer.Id {
			t.Fatalf("unexpected customer /me identity: %+v", body)
		}
		// Only coForeign is active; coAlpha is in reconciliation and must not appear.
		want := []access.MeCompany{
			{ID: coForeign.Id, Slug: "foreign-co", Name: "Foreign Co", Role: "customer"},
		}
		if !slices.Equal(body.Companies, want) {
			t.Fatalf("customer /me companies = %+v, want %+v", body.Companies, want)
		}

		// Revoking the last active link rotates tokenKey and invalidates existing token immediately.
		if err := auth.RevokePortalContactLink(env.app, auth.AudienceCustomer, coForeign.Id, "cust-100", staff.Id, "offboarded"); err != nil {
			t.Fatal(err)
		}
		res = env.do(http.MethodGet, access.MePath, nil, customerToken)
		expectStatus(t, res, http.StatusUnauthorized, "customer /me after last link revoked (tokenKey rotated)")
	})

	t.Run("employee portal isolation, payroll kill switch, and deleted company revocation", func(t *testing.T) {
		res := env.do(http.MethodGet, access.MePath, nil, employeeToken)
		expectStatus(t, res, http.StatusOK, "employee /me")
		var body access.MeResponse
		if err := json.Unmarshal(res.body, &body); err != nil {
			t.Fatal(err)
		}
		if body.Audience != "employee" || body.ID != employee.Id || body.Locale != "en" {
			t.Fatalf("unexpected employee /me identity: %+v", body)
		}
		want := []access.MeCompany{
			{ID: coAlpha.Id, Slug: "alpha-corp", Name: "Alpha Corp", Role: "employee"},
		}
		if !slices.Equal(body.Companies, want) {
			t.Fatalf("employee /me companies = %+v, want %+v", body.Companies, want)
		}

		// Platform-wide Payroll kill switch hides employee portal companies.
		env.setDisabledSections([]string{"payroll"})
		res = env.do(http.MethodGet, access.MePath, nil, employeeToken)
		expectStatus(t, res, http.StatusOK, "employee /me with payroll disabled")
		var disabledBody access.MeResponse
		if err := json.Unmarshal(res.body, &disabledBody); err != nil {
			t.Fatal(err)
		}
		if len(disabledBody.Companies) != 0 {
			t.Fatalf("expected 0 companies when payroll disabled, got %+v", disabledBody.Companies)
		}
		env.setDisabledSections(nil)

		// Soft-deleting the employee's only linked company immediately blocks /me even
		// without touching employee_portal_accounts.has_active_link or tokenKey.
		coAlpha.Set("deleted_at", time.Now().UTC())
		if err := env.app.Save(coAlpha); err != nil {
			t.Fatal(err)
		}
		res = env.do(http.MethodGet, access.MePath, nil, employeeToken)
		expectStatus(t, res, http.StatusForbidden, "employee /me after sole company soft-deleted")

		// Restore coAlpha.
		coAlpha.Set("deleted_at", "")
		if err := env.app.Save(coAlpha); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("staff deactivation and logout-all invalidate existing token immediately", func(t *testing.T) {
		unverified := env.createStaff("Unverified", "unverified@example.test", "en", true, false, false)
		res := env.do(http.MethodGet, access.MePath, nil, env.mintToken(unverified))
		expectStatus(t, res, http.StatusForbidden, "unverified staff /me")

		// Direct DB deactivation triggers auth deactivation hook (tokenKey rotation -> 401);
		// even if tokenKey were somehow preserved, ResolvePrincipal rejects with 403.
		if err := auth.SuspendStaff(env.app, staff.Id, staff.Id, "suspended"); err != nil {
			t.Fatal(err)
		}
		res = env.do(http.MethodGet, access.MePath, nil, staffToken)
		expectStatus(t, res, http.StatusUnauthorized, "suspended staff /me")
	})
}

// ---------------------------------------------------------------------------
// 3. Go Authorization Layer: Principal, Tenant, Section, Legal, Setup, Tx, Combined Reports
// ---------------------------------------------------------------------------

func TestAuthorizationLayerRolesSectionsLegalSetupMaintenanceAndTransactions(t *testing.T) {
	env := newTestEnv(t)

	coA := env.createCompany("Acme A", "acme-a", true, true)
	coB := env.createCompany("Acme B", "acme-b", true, true)
	coIncomplete := env.createCompany("Acme Setup", "acme-setup", true, false)

	owner := env.createStaff("Owner", "owner@example.test", "en", true, true, false)
	siteAdmin := env.createStaff("Site Admin", "siteadmin@example.test", "en", true, true, true)
	accountant := env.createStaff("Accountant", "accountant@example.test", "en", true, true, false)
	customUser := env.createStaff("Custom", "custom@example.test", "en", true, true, false)
	outsider := env.createStaff("Outsider", "outsider@example.test", "en", true, true, false)

	for _, u := range []*core.Record{owner, siteAdmin, accountant, customUser, outsider} {
		env.acceptAllCurrentLegal(u.Id)
	}

	env.createMembership(coA.Id, owner.Id, auth.RoleOwner, nil, true)
	env.createMembership(coB.Id, owner.Id, auth.RoleOwner, nil, true)
	env.createMembership(coIncomplete.Id, owner.Id, auth.RoleOwner, nil, true)
	env.createMembership(coA.Id, siteAdmin.Id, auth.RoleAdmin, nil, true)
	env.createMembership(coA.Id, accountant.Id, auth.RoleAccountant, nil, true)
	env.createMembership(coB.Id, accountant.Id, auth.RoleAccountant, nil, true)
	env.createMembership(coA.Id, customUser.Id, auth.RoleCustom, []auth.Section{auth.SectionCustomers, auth.SectionReports}, true)
	env.createMembership(coB.Id, customUser.Id, auth.RoleCustom, []auth.Section{auth.SectionCustomers}, true)

	t.Run("forged unverified principal fails closed", func(t *testing.T) {
		forged := &access.Principal{
			Kind:      access.ActorStaff,
			ActorID:   owner.Id,
			SiteAdmin: true,
			CompanyID: coA.Id,
			Role:      auth.RoleOwner,
		}
		if forged.IsVerified() || forged.IsStaff() || forged.IsSiteAdmin() || forged.CanAccessSection(auth.SectionAccounting) {
			t.Fatal("forged principal must fail closed on all predicates")
		}
		if _, err := env.access.AuthorizeCompanyBySlug(env.app, forged, "acme-a", access.CompanyAuthOptions{}); !errors.Is(err, access.ErrInvalidActor) {
			t.Fatalf("forged AuthorizeCompanyBySlug err = %v, want ErrInvalidActor", err)
		}
		if _, err := env.access.AuthorizeSiteAdmin(env.app, forged); !errors.Is(err, access.ErrInvalidActor) {
			t.Fatalf("forged AuthorizeSiteAdmin err = %v, want ErrInvalidActor", err)
		}
	})

	t.Run("legal acceptance and company setup gates", func(t *testing.T) {
		unaccepted := env.createStaff("Pending Legal", "pending.legal@example.test", "en", true, true, false)
		env.createMembership(coA.Id, unaccepted.Id, auth.RoleAdmin, nil, true)
		p, err := env.access.ResolvePrincipal(env.app, unaccepted)
		if err != nil {
			t.Fatalf("ResolvePrincipal pending legal staff: %v", err)
		}

		// Default blocks until both current legal documents are accepted.
		if _, err := env.access.AuthorizeCompanyBySlug(env.app, p, "acme-a", access.CompanyAuthOptions{}); !errors.Is(err, access.ErrLegalAcceptanceRequired) {
			t.Fatalf("expected ErrLegalAcceptanceRequired, got %v", err)
		}

		// Only accepting terms (missing privacy) still fails closed.
		env.acceptLegal(unaccepted.Id, "terms", access.DefaultLegalTermsVersion)
		if _, err := env.access.AuthorizeCompanyBySlug(env.app, p, "acme-a", access.CompanyAuthOptions{}); !errors.Is(err, access.ErrLegalAcceptanceRequired) {
			t.Fatalf("expected ErrLegalAcceptanceRequired with partial legal, got %v", err)
		}

		// Stale privacy version still fails closed.
		env.acceptLegal(unaccepted.Id, "privacy", "2024-01-01")
		if _, err := env.access.AuthorizeCompanyBySlug(env.app, p, "acme-a", access.CompanyAuthOptions{}); !errors.Is(err, access.ErrLegalAcceptanceRequired) {
			t.Fatalf("expected ErrLegalAcceptanceRequired with stale privacy version, got %v", err)
		}

		// Explicit exemption succeeds (used by legal acceptance / edit-lock release).
		if _, err := env.access.AuthorizeCompanyBySlug(env.app, p, "acme-a", access.CompanyAuthOptions{AllowPendingLegal: true}); err != nil {
			t.Fatalf("expected AllowPendingLegal to pass, got %v", err)
		}

		// Accepting current privacy unblocks.
		env.acceptLegal(unaccepted.Id, "privacy", access.DefaultLegalPrivacyVersion)
		if _, err := env.access.AuthorizeCompanyBySlug(env.app, p, "acme-a", access.CompanyAuthOptions{}); err != nil {
			t.Fatalf("expected authorized after accepting both legal docs, got %v", err)
		}

		// Setup gate: active member sees ErrCompanySetupIncomplete unless AllowIncompleteSetup.
		ownerP, err := env.access.ResolvePrincipal(env.app, owner)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := env.access.AuthorizeCompanyBySlug(env.app, ownerP, "acme-setup", access.CompanyAuthOptions{}); !errors.Is(err, access.ErrCompanySetupIncomplete) {
			t.Fatalf("expected ErrCompanySetupIncomplete for member, got %v", err)
		}
		if _, err := env.access.AuthorizeCompanyBySlug(env.app, ownerP, "acme-setup", access.CompanyAuthOptions{AllowIncompleteSetup: true}); err != nil {
			t.Fatalf("expected AllowIncompleteSetup to pass, got %v", err)
		}

		// Non-member receives uniform ErrAccessDenied (NEVER ErrCompanySetupIncomplete) — zero existence leak!
		outsiderP, err := env.access.ResolvePrincipal(env.app, outsider)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := env.access.AuthorizeCompanyBySlug(env.app, outsiderP, "acme-setup", access.CompanyAuthOptions{}); !errors.Is(err, access.ErrAccessDenied) {
			t.Fatalf("outsider on incomplete company got %v, want uniform ErrAccessDenied", err)
		}
		if _, err := env.access.AuthorizeCompanyBySlug(env.app, outsiderP, "does-not-exist", access.CompanyAuthOptions{}); !errors.Is(err, access.ErrAccessDenied) {
			t.Fatalf("outsider on nonexistent company got %v, want uniform ErrAccessDenied", err)
		}
	})

	t.Run("role, permission, section matrix, and kill switch", func(t *testing.T) {
		ownerP, _ := env.access.ResolvePrincipal(env.app, owner)
		acctP, _ := env.access.ResolvePrincipal(env.app, accountant)
		custP, _ := env.access.ResolvePrincipal(env.app, customUser)

		// Accountant has Accounting, not Settings or UpdateCompany.
		if _, err := env.access.AuthorizeSection(env.app, acctP, "acme-a", auth.SectionAccounting); err != nil {
			t.Fatalf("accountant accounting access failed: %v", err)
		}
		if _, err := env.access.AuthorizeSection(env.app, acctP, "acme-a", auth.SectionSettings); !errors.Is(err, access.ErrSectionForbidden) {
			t.Fatalf("accountant settings access = %v, want ErrSectionForbidden", err)
		}
		if _, err := env.access.AuthorizeCompanyBySlug(env.app, acctP, "acme-a", access.CompanyAuthOptions{
			RequiredPermission: auth.PermUpdateCompany,
		}); !errors.Is(err, access.ErrPermissionDenied) {
			t.Fatalf("accountant PermUpdateCompany = %v, want ErrPermissionDenied", err)
		}

		// Custom member with [customers, reports] passes recurring AnySection([customers, vendors])
		// but fails vendors-only.
		recurringSecs := access.RouteSections("recurring.index")
		if !slices.Equal(recurringSecs, []auth.Section{auth.SectionCustomers, auth.SectionVendors}) {
			t.Fatalf("RouteSections(recurring.index) = %v", recurringSecs)
		}
		if _, err := env.access.AuthorizeCompanyBySlug(env.app, custP, "acme-a", access.CompanyAuthOptions{
			AnySection: recurringSecs,
		}); err != nil {
			t.Fatalf("custom member recurring AnySection failed: %v", err)
		}
		if _, err := env.access.AuthorizeSection(env.app, custP, "acme-a", auth.SectionVendors); !errors.Is(err, access.ErrSectionForbidden) {
			t.Fatalf("custom member vendors = %v, want ErrSectionForbidden", err)
		}

		// Platform-wide kill switch disables Payroll (404/ErrSectionDisabled) even for Owner,
		// while Settings can never be disabled.
		env.setDisabledSections([]string{"payroll", "settings"})
		if _, err := env.access.AuthorizeSection(env.app, ownerP, "acme-a", auth.SectionPayroll); !errors.Is(err, access.ErrSectionDisabled) {
			t.Fatalf("owner payroll while disabled = %v, want ErrSectionDisabled", err)
		}
		if _, err := env.access.AuthorizeSection(env.app, ownerP, "acme-a", auth.SectionSettings); err != nil {
			t.Fatalf("settings must never be disabled: %v", err)
		}
		env.setDisabledSections(nil)
	})

	t.Run("maintenance mode, site admin, and transactional reload", func(t *testing.T) {
		ownerP, _ := env.access.ResolvePrincipal(env.app, owner)
		adminP, _ := env.access.ResolvePrincipal(env.app, siteAdmin)

		if _, err := env.access.AuthorizeSiteAdmin(env.app, ownerP); !errors.Is(err, access.ErrPermissionDenied) {
			t.Fatalf("non-admin AuthorizeSiteAdmin = %v, want ErrPermissionDenied", err)
		}
		if got, err := env.access.AuthorizeSiteAdmin(env.app, adminP); err != nil || !got.IsSiteAdmin() {
			t.Fatalf("site admin AuthorizeSiteAdmin failed: got=%+v err=%v", got, err)
		}

		env.setMaintenanceMode(true)
		if _, err := env.access.AuthorizeCompanyBySlug(env.app, ownerP, "acme-a", access.CompanyAuthOptions{}); !errors.Is(err, access.ErrMaintenanceMode) {
			t.Fatalf("regular staff during maintenance = %v, want ErrMaintenanceMode", err)
		}
		if _, err := env.access.AuthorizeCompanyBySlug(env.app, adminP, "acme-a", access.CompanyAuthOptions{}); err != nil {
			t.Fatalf("site admin during maintenance failed: %v", err)
		}
		env.setMaintenanceMode(false)

		// Reload inside mutating transaction sees live revocation immediately.
		txErr := env.app.RunInTransaction(func(txApp core.App) error {
			mem, err := txApp.FindFirstRecordByFilter(auth.CollectionCompanyMembers, "company = {:c} && user = {:u}", map[string]any{"c": coA.Id, "u": accountant.Id})
			if err != nil {
				return err
			}
			mem.Set("active", false)
			if err := txApp.Save(mem); err != nil {
				return err
			}
			acctP, _ := env.access.ResolvePrincipal(txApp, accountant)
			_, authErr := env.access.AuthorizeInTx(txApp, acctP, coA.Id, access.CompanyAuthOptions{})
			if !errors.Is(authErr, access.ErrAccessDenied) {
				t.Fatalf("AuthorizeInTx after in-tx revocation = %v, want ErrAccessDenied", authErr)
			}
			return errors.New("rollback test tx")
		})
		if txErr == nil {
			t.Fatal("expected sentinel rollback error")
		}
	})

	t.Run("combined report verification and cross-tenant record lookup", func(t *testing.T) {
		ownerP, _ := env.access.ResolvePrincipal(env.app, owner)
		custP, _ := env.access.ResolvePrincipal(env.app, customUser)
		outsiderP, _ := env.access.ResolvePrincipal(env.app, outsider)

		// Owner has Reports in both coA and coB -> succeeds.
		tenants, err := env.access.AuthorizeCombinedReport(env.app, ownerP, []string{coA.Id, coB.Id})
		if err != nil || len(tenants) != 2 {
			t.Fatalf("owner combined report failed: tenants=%d err=%v", len(tenants), err)
		}

		// Custom user has Reports in coA, only Customers in coB -> ErrSectionForbidden.
		if _, err := env.access.AuthorizeCombinedReport(env.app, custP, []string{coA.Id, coB.Id}); !errors.Is(err, access.ErrSectionForbidden) {
			t.Fatalf("custom user combined report = %v, want ErrSectionForbidden", err)
		}

		// Bundling a foreign or nonexistent company returns identical ErrAccessDenied (no existence leak).
		if _, err := env.access.AuthorizeCombinedReport(env.app, outsiderP, []string{coA.Id}); !errors.Is(err, access.ErrAccessDenied) {
			t.Fatalf("outsider combined report on real ID = %v, want ErrAccessDenied", err)
		}
		if _, err := env.access.AuthorizeCombinedReport(env.app, outsiderP, []string{"nonexistent_co_id"}); !errors.Is(err, access.ErrAccessDenied) {
			t.Fatalf("outsider combined report on fake ID = %v, want ErrAccessDenied", err)
		}
		if _, err := env.access.AuthorizeCombinedReport(env.app, ownerP, []string{coA.Id, coIncomplete.Id}); !errors.Is(err, access.ErrCompanySetupIncomplete) {
			t.Fatalf("owner combined report with incomplete company = %v, want ErrCompanySetupIncomplete", err)
		}

		// LoadCompanyScopedRecord returns identical ErrCrossTenantRecord for foreign and nonexistent IDs.
		tenantA, err := env.access.AuthorizeCompanyByID(env.app, ownerP, coA.Id, access.CompanyAuthOptions{})
		if err != nil {
			t.Fatal(err)
		}
		prefCol, _ := env.app.FindCachedCollectionByNameOrId(auth.CollectionUserPreferences)
		prefA := core.NewRecord(prefCol)
		prefA.Set("user", owner.Id)
		prefA.Set("company", coA.Id)
		prefA.Set("pref_key", "banking.last_account")
		prefA.Set("value", 1)
		if err := env.app.Save(prefA); err != nil {
			t.Fatal(err)
		}
		prefB := core.NewRecord(prefCol)
		prefB.Set("user", owner.Id)
		prefB.Set("company", coB.Id)
		prefB.Set("pref_key", "banking.last_account")
		prefB.Set("value", 2)
		if err := env.app.Save(prefB); err != nil {
			t.Fatal(err)
		}

		if got, err := env.access.LoadCompanyScopedRecord(env.app, tenantA, auth.CollectionUserPreferences, prefA.Id, "company"); err != nil || got.Id != prefA.Id {
			t.Fatalf("LoadCompanyScopedRecord own tenant failed: got=%v err=%v", got, err)
		}
		if _, err := env.access.LoadCompanyScopedRecord(env.app, tenantA, auth.CollectionUserPreferences, prefB.Id, "company"); !errors.Is(err, access.ErrCrossTenantRecord) {
			t.Fatalf("LoadCompanyScopedRecord foreign tenant = %v, want ErrCrossTenantRecord", err)
		}
		if _, err := env.access.LoadCompanyScopedRecord(env.app, tenantA, auth.CollectionUserPreferences, "missing_rec_id", "company"); !errors.Is(err, access.ErrCrossTenantRecord) {
			t.Fatalf("LoadCompanyScopedRecord missing ID = %v, want ErrCrossTenantRecord", err)
		}
	})

	t.Run("portal authorization and future non-interactive actor principals", func(t *testing.T) {
		custAcct, _ := env.enrollVerifiedPortal(auth.AudienceCustomer, coA.Id, "c-01", "portal.c@example.test", "Cust", "en")
		empAcct, _ := env.enrollVerifiedPortal(auth.AudienceEmployee, coA.Id, "e-01", "portal.e@example.test", "Emp", "en")

		custP, err := env.access.ResolvePrincipal(env.app, custAcct)
		if err != nil {
			t.Fatal(err)
		}
		empP, err := env.access.ResolvePrincipal(env.app, empAcct)
		if err != nil {
			t.Fatal(err)
		}

		// Portal principal rejected on default (staff-only) company authorization.
		if _, err := env.access.AuthorizeCompanyBySlug(env.app, custP, "acme-a", access.CompanyAuthOptions{}); !errors.Is(err, access.ErrAudienceForbidden) {
			t.Fatalf("customer on staff route = %v, want ErrAudienceForbidden", err)
		}
		// Customer passes customer-portal route on coA, fails on coB (uniform ErrAccessDenied), fails on employee-only route.
		custTenant, err := env.access.AuthorizeCompanyBySlug(env.app, custP, "acme-a", access.CompanyAuthOptions{
			AllowedAudiences: []access.ActorKind{access.ActorCustomer},
		})
		if err != nil || custTenant.Principal.ContactRef != "c-01" {
			t.Fatalf("customer portal auth failed: tenant=%+v err=%v", custTenant, err)
		}
		if _, err := env.access.AuthorizeCompanyBySlug(env.app, custP, "acme-b", access.CompanyAuthOptions{
			AllowedAudiences: []access.ActorKind{access.ActorCustomer},
		}); !errors.Is(err, access.ErrAccessDenied) {
			t.Fatalf("customer foreign tenant = %v, want ErrAccessDenied", err)
		}
		if _, err := env.access.AuthorizeCompanyBySlug(env.app, custP, "acme-a", access.CompanyAuthOptions{
			AllowedAudiences: []access.ActorKind{access.ActorEmployee},
		}); !errors.Is(err, access.ErrAudienceForbidden) {
			t.Fatalf("customer on employee route = %v, want ErrAudienceForbidden", err)
		}

		// Employee passes employee route and respects Payroll kill switch.
		if _, err := env.access.AuthorizeCompanyBySlug(env.app, empP, "acme-a", access.CompanyAuthOptions{
			AllowedAudiences: []access.ActorKind{access.ActorEmployee},
		}); err != nil {
			t.Fatalf("employee portal auth failed: %v", err)
		}
		env.setDisabledSections([]string{"payroll"})
		if _, err := env.access.AuthorizeCompanyBySlug(env.app, empP, "acme-a", access.CompanyAuthOptions{
			AllowedAudiences: []access.ActorKind{access.ActorEmployee},
		}); !errors.Is(err, access.ErrSectionDisabled) {
			t.Fatalf("employee portal with payroll disabled = %v, want ErrSectionDisabled", err)
		}
		env.setDisabledSections(nil)

		// Future API key, integration, and worker principals fail closed on empty scopes
		// and inactive/nonexistent companies.
		if _, err := access.NewAPIKeyPrincipal(env.app, "key_bad", "missing_company", []string{"sales:read"}); !errors.Is(err, access.ErrAccessDenied) {
			t.Fatalf("NewAPIKeyPrincipal missing company = %v, want ErrAccessDenied", err)
		}
		emptyScopeKey, err := access.NewAPIKeyPrincipal(env.app, "key_empty", coA.Id, nil)
		if err != nil {
			t.Fatalf("NewAPIKeyPrincipal empty scopes: %v", err)
		}
		if emptyScopeKey.HasScope("sales:read") {
			t.Fatal("API key with empty scopes must fail closed")
		}

		keyP, err := access.NewAPIKeyPrincipal(env.app, "key_01", coA.Id, []string{"sales:write"})
		if err != nil {
			t.Fatalf("NewAPIKeyPrincipal: %v", err)
		}
		if !keyP.HasScope("sales:read") || !keyP.HasScope("invoices:read") || !keyP.HasScope("invoices:write") || keyP.HasScope("purchases:read") {
			t.Fatalf("unexpected API key scope resolution: %+v", keyP.Scopes)
		}
		if _, err := env.access.AuthorizeCompanyBySlug(env.app, keyP, "acme-a", access.CompanyAuthOptions{
			AllowedAudiences: []access.ActorKind{access.ActorAPIKey},
			RequiredScopes:   []string{"invoices:write"},
		}); err != nil {
			t.Fatalf("API key authorized tenant failed: %v", err)
		}
		if _, err := env.access.AuthorizeCompanyBySlug(env.app, keyP, "acme-b", access.CompanyAuthOptions{
			AllowedAudiences: []access.ActorKind{access.ActorAPIKey},
		}); !errors.Is(err, access.ErrAccessDenied) {
			t.Fatalf("API key cross-tenant = %v, want ErrAccessDenied", err)
		}
		if _, err := env.access.AuthorizeCompanyBySlug(env.app, keyP, "acme-a", access.CompanyAuthOptions{
			AllowedAudiences: []access.ActorKind{access.ActorAPIKey},
			RequiredScopes:   []string{"purchases:read"},
		}); !errors.Is(err, access.ErrPermissionDenied) {
			t.Fatalf("API key missing scope = %v, want ErrPermissionDenied", err)
		}

		intP, err := access.NewIntegrationPrincipal(env.app, "mcp_oauth_1", coA.Id, []string{"accounting:read"})
		if err != nil {
			t.Fatalf("NewIntegrationPrincipal: %v", err)
		}
		if !intP.HasScope("accounts:read") || intP.HasScope("accounts:write") {
			t.Fatalf("unexpected integration scope resolution")
		}
		if _, err := env.access.AuthorizeCompanyBySlug(env.app, intP, "acme-a", access.CompanyAuthOptions{
			AllowedAudiences: []access.ActorKind{access.ActorIntegration},
			RequiredScopes:   []string{"accounts:read"},
		}); err != nil {
			t.Fatalf("integration auth failed: %v", err)
		}

		workerP, err := access.NewWorkerPrincipal(env.app, "recurring_docs", "lease-abc", coA.Id)
		if err != nil {
			t.Fatalf("NewWorkerPrincipal: %v", err)
		}
		if _, err := env.access.AuthorizeCompanyByID(env.app, workerP, coA.Id, access.CompanyAuthOptions{
			AllowedAudiences: []access.ActorKind{access.ActorWorker},
		}); err != nil {
			t.Fatalf("worker auth own company failed: %v", err)
		}
		if _, err := env.access.AuthorizeCompanyByID(env.app, workerP, coB.Id, access.CompanyAuthOptions{
			AllowedAudiences: []access.ActorKind{access.ActorWorker},
		}); !errors.Is(err, access.ErrAccessDenied) {
			t.Fatalf("worker cross-tenant = %v, want ErrAccessDenied", err)
		}
	})
}

// ---------------------------------------------------------------------------
// 4. Native PocketBase API: Locked Collections, company_nav_summaries, Filter, Expand, Revocation
// ---------------------------------------------------------------------------

func TestNativeAPICompanyNavSummariesLockedCollectionsFilterExpandAndRevocation(t *testing.T) {
	env := newTestEnv(t)

	coA := env.createCompany("Northwind A", "northwind-a", true, true)
	coB := env.createCompany("Southwind B", "southwind-b", true, true)
	coSetup := env.createCompany("Setup Pending", "setup-pending", true, false)

	alice := env.createStaff("Alice", "alice.nav@example.test", "en", true, true, false)
	bob := env.createStaff("Bob", "bob.nav@example.test", "en", true, true, false)
	admin := env.createStaff("Admin", "admin.nav@example.test", "en", true, true, true)
	noLegal := env.createStaff("No Legal", "nolegal.nav@example.test", "en", true, true, false)

	env.acceptAllCurrentLegal(alice.Id)
	env.acceptAllCurrentLegal(bob.Id)
	env.acceptAllCurrentLegal(admin.Id)
	// Give noLegal ONLY terms (missing privacy) while Bob has privacy, proving
	// aliased legal joins cannot be satisfied across different users.
	env.acceptLegal(noLegal.Id, "terms", access.DefaultLegalTermsVersion)

	memAliceA := env.createMembership(coA.Id, alice.Id, auth.RoleOwner, nil, true)
	env.createMembership(coSetup.Id, alice.Id, auth.RoleOwner, nil, true)
	env.createMembership(coB.Id, bob.Id, auth.RoleOwner, nil, true)
	env.createMembership(coA.Id, admin.Id, auth.RoleAdmin, nil, true)
	env.createMembership(coA.Id, noLegal.Id, auth.RoleAdmin, nil, true)

	// Add a revoked membership for Alice on coB to prove multi-row @collection.company_members
	// predicates bind to the same row (Alice's active row on coA must NOT unlock coB).
	revokedAliceB := env.createMembership(coB.Id, alice.Id, auth.RoleAdmin, nil, false)
	revokedAliceB.Set("revoked_at", time.Now().UTC())
	if err := env.app.Save(revokedAliceB); err != nil {
		t.Fatal(err)
	}

	customer, _ := env.enrollVerifiedPortal(auth.AudienceCustomer, coA.Id, "c-nav", "cust.nav@example.test", "Cust", "en")
	employee, _ := env.enrollVerifiedPortal(auth.AudienceEmployee, coA.Id, "e-nav", "emp.nav@example.test", "Emp", "en")

	aliceTok := env.mintToken(alice)
	bobTok := env.mintToken(bob)
	adminTok := env.mintToken(admin)
	noLegalTok := env.mintToken(noLegal)
	custTok := env.mintToken(customer)
	empTok := env.mintToken(employee)

	t.Run("all locked base collections reject non-superusers across audiences", func(t *testing.T) {
		locked := []string{
			auth.CollectionCompanies,
			auth.CollectionCompanyMembers,
			auth.CollectionSiteSettings,
			auth.CollectionChallengeReservations,
			auth.CollectionPortalContactLinks,
			auth.CollectionCompanyInvitations,
			auth.CollectionLegalAcceptances,
			auth.CollectionSecurityEvents,
			auth.CollectionAuditRows,
		}
		for _, col := range locked {
			for label, tok := range map[string]string{
				"guest":    "",
				"staff":    aliceTok,
				"admin":    adminTok,
				"customer": custTok,
				"employee": empTok,
			} {
				res := env.do(http.MethodGet, "/api/collections/"+col+"/records", nil, tok)
				expectStatus(t, res, http.StatusForbidden, col+" list as "+label)

				res = env.do(http.MethodPost, "/api/collections/"+col+"/records", map[string]any{}, tok)
				expectStatus(t, res, http.StatusForbidden, col+" create as "+label)
			}
		}
	})

	t.Run("company_nav_summaries list, view, filter, setup, legal, maintenance, and auth separation", func(t *testing.T) {
		// Alice sees ONLY coA (coSetup excluded by setup_completed_at, coB excluded by revoked membership).
		res := env.do(http.MethodGet, "/api/collections/"+access.CollectionCompanyNavSummaries+"/records", nil, aliceTok)
		expectStatus(t, res, http.StatusOK, "alice nav list")
		ids := listIDs(t, res)
		if !slices.Equal(ids, []string{coA.Id}) {
			t.Fatalf("alice company_nav_summaries ids = %v, want [%s]", ids, coA.Id)
		}

		// Verify only safe projection fields are returned (no sensitive base fields).
		items := res.json(t)["items"].([]any)
		row := items[0].(map[string]any)
		for _, forbidden := range []string{"active", "deleted_at", "address_country", "address_region", "fiscal_year_start_month", "timezone"} {
			if _, exists := row[forbidden]; exists {
				t.Fatalf("company_nav_summaries unexpectedly leaked field %q", forbidden)
			}
		}

		// Cross-tenant filter and view probing produce zero items and uniform 404.
		filter := url.QueryEscape(`slug="southwind-b"`)
		res = env.do(http.MethodGet, "/api/collections/"+access.CollectionCompanyNavSummaries+"/records?filter="+filter, nil, aliceTok)
		expectStatus(t, res, http.StatusOK, "alice cross-tenant slug filter")
		if total := res.json(t)["totalItems"].(float64); total != 0 {
			t.Fatalf("alice cross-tenant filter leaked %v rows", total)
		}

		resForeign := env.do(http.MethodGet, "/api/collections/"+access.CollectionCompanyNavSummaries+"/records/"+coB.Id, nil, aliceTok)
		expectStatus(t, resForeign, http.StatusNotFound, "alice view foreign company nav summary")
		resMissing := env.do(http.MethodGet, "/api/collections/"+access.CollectionCompanyNavSummaries+"/records/nonexistent1234", nil, aliceTok)
		expectStatus(t, resMissing, http.StatusNotFound, "alice view missing company nav summary")
		if string(resForeign.body) != string(resMissing.body) {
			t.Fatalf("foreign vs missing 404 body mismatch: %q vs %q", string(resForeign.body), string(resMissing.body))
		}

		// Incomplete setup company is not exposed via view.
		res = env.do(http.MethodGet, "/api/collections/"+access.CollectionCompanyNavSummaries+"/records/"+coSetup.Id, nil, aliceTok)
		expectStatus(t, res, http.StatusNotFound, "alice view incomplete-setup company")

		// Missing/partial legal acceptance blocks native read even though user is an active member.
		res = env.do(http.MethodGet, "/api/collections/"+access.CollectionCompanyNavSummaries+"/records", nil, noLegalTok)
		expectStatus(t, res, http.StatusOK, "noLegal nav list")
		if total := res.json(t)["totalItems"].(float64); total != 0 {
			t.Fatalf("partial-legal staff saw %v nav summaries, want 0", total)
		}

		// Portal tokens and guests see 0 items and 404 on view.
		for label, tok := range map[string]string{"guest": "", "customer": custTok, "employee": empTok} {
			res = env.do(http.MethodGet, "/api/collections/"+access.CollectionCompanyNavSummaries+"/records", nil, tok)
			expectStatus(t, res, http.StatusOK, label+" nav list")
			if total := res.json(t)["totalItems"].(float64); total != 0 {
				t.Fatalf("%s saw %v nav summaries, want 0", label, total)
			}
			res = env.do(http.MethodGet, "/api/collections/"+access.CollectionCompanyNavSummaries+"/records/"+coA.Id, nil, tok)
			expectStatus(t, res, http.StatusNotFound, label+" nav view")
		}

		// Maintenance mode blocks regular staff (Alice) while allowing site_admin (Admin).
		env.setMaintenanceMode(true)
		res = env.do(http.MethodGet, "/api/collections/"+access.CollectionCompanyNavSummaries+"/records", nil, aliceTok)
		expectStatus(t, res, http.StatusOK, "alice nav list during maintenance")
		if total := res.json(t)["totalItems"].(float64); total != 0 {
			t.Fatalf("non-admin saw %v nav summaries during maintenance, want 0", total)
		}
		res = env.do(http.MethodGet, "/api/collections/"+access.CollectionCompanyNavSummaries+"/records", nil, adminTok)
		expectStatus(t, res, http.StatusOK, "site admin nav list during maintenance")
		if !slices.Equal(listIDs(t, res), []string{coA.Id}) {
			t.Fatalf("site admin should see coA during maintenance, got %v", listIDs(t, res))
		}
		env.setMaintenanceMode(false)

		// View is read-only: native POST/PATCH/DELETE rejected.
		res = env.do(http.MethodPost, "/api/collections/"+access.CollectionCompanyNavSummaries+"/records", map[string]any{"name": "x"}, aliceTok)
		expectStatus(t, res, http.StatusBadRequest, "nav view create blocked")

		// Live membership revocation immediately blocks existing token.
		memAliceA.Set("revoked_at", time.Now().UTC())
		if err := env.app.Save(memAliceA); err != nil {
			t.Fatal(err)
		}
		res = env.do(http.MethodGet, "/api/collections/"+access.CollectionCompanyNavSummaries+"/records/"+coA.Id, nil, aliceTok)
		expectStatus(t, res, http.StatusNotFound, "alice nav view after revocation")
		memAliceA.Set("revoked_at", "")
		if err := env.app.Save(memAliceA); err != nil {
			t.Fatal(err)
		}

		// Auth collection separation: staff cannot view bob or portal records; portal cannot view staff.
		res = env.do(http.MethodGet, "/api/collections/"+auth.CollectionUsers+"/records/"+bob.Id, nil, aliceTok)
		expectStatus(t, res, http.StatusNotFound, "alice view bob user")
		res = env.do(http.MethodGet, "/api/collections/"+auth.CollectionUsers+"/records/"+alice.Id, nil, custTok)
		expectStatus(t, res, http.StatusNotFound, "customer view staff user")
		res = env.do(http.MethodGet, "/api/collections/"+auth.CollectionCustomerPortal+"/records/"+customer.Id, nil, empTok)
		expectStatus(t, res, http.StatusNotFound, "employee view customer portal record")
		res = env.do(http.MethodGet, "/api/collections/"+auth.CollectionCustomerPortal+"/records/"+customer.Id, nil, custTok)
		expectStatus(t, res, http.StatusOK, "customer view own portal record")

		// Soft-deleting customer's sole linked company blocks native portal self-read immediately.
		coA.Set("deleted_at", time.Now().UTC())
		if err := env.app.Save(coA); err != nil {
			t.Fatal(err)
		}
		res = env.do(http.MethodGet, "/api/collections/"+auth.CollectionCustomerPortal+"/records/"+customer.Id, nil, custTok)
		expectStatus(t, res, http.StatusNotFound, "customer self view after sole company deleted")
		res = env.do(http.MethodGet, "/api/collections/"+auth.CollectionCustomerPortal+"/records", nil, custTok)
		expectStatus(t, res, http.StatusOK, "customer self list after sole company deleted")
		if total := res.json(t)["totalItems"].(float64); total != 0 {
			t.Fatalf("customer saw %v records after sole company deleted, want 0", total)
		}
		_ = bobTok
	})
}

// ---------------------------------------------------------------------------
// 5. Native user_preferences: Self-Owned CRUD, Field Injection, Expand, Revocation
// ---------------------------------------------------------------------------

func TestNativeUserPreferencesCRUDFieldInjectionExpandAndRevocation(t *testing.T) {
	env := newTestEnv(t)

	coA := env.createCompany("Pref Co A", "pref-co-a", true, true)
	coB := env.createCompany("Pref Co B", "pref-co-b", true, true)
	coSetup := env.createCompany("Pref Setup", "pref-setup", true, false)

	alice := env.createStaff("Alice Pref", "alice.pref@example.test", "en", true, true, false)
	bob := env.createStaff("Bob Pref", "bob.pref@example.test", "en", true, true, false)
	noLegal := env.createStaff("No Legal Pref", "nolegal.pref@example.test", "en", true, true, false)

	env.acceptAllCurrentLegal(alice.Id)
	env.acceptAllCurrentLegal(bob.Id)

	memAliceA := env.createMembership(coA.Id, alice.Id, auth.RoleOwner, nil, true)
	env.createMembership(coSetup.Id, alice.Id, auth.RoleOwner, nil, true)
	env.createMembership(coA.Id, bob.Id, auth.RoleAdmin, nil, true)
	env.createMembership(coB.Id, bob.Id, auth.RoleOwner, nil, true)
	env.createMembership(coA.Id, noLegal.Id, auth.RoleAdmin, nil, true)

	customer, _ := env.enrollVerifiedPortal(auth.AudienceCustomer, coA.Id, "c-pref", "cust.pref@example.test", "Cust", "en")

	aliceTok := env.mintToken(alice)
	bobTok := env.mintToken(bob)
	noLegalTok := env.mintToken(noLegal)
	custTok := env.mintToken(customer)

	// 1. Alice creates a global preference (company omitted) and a company-scoped preference (coA).
	resGlobal := env.do(http.MethodPost, "/api/collections/"+auth.CollectionUserPreferences+"/records", map[string]any{
		"pref_key": "ui.sidebar.collapsed",
		"value":    true,
	}, aliceTok)
	expectStatus(t, resGlobal, http.StatusOK, "alice create global preference")
	globalRec := resGlobal.json(t)
	if globalRec["user"] != alice.Id || globalRec["company"] != "" {
		t.Fatalf("unexpected server-managed global preference keys: %#v", globalRec)
	}
	globalID := globalRec["id"].(string)

	resCoA := env.do(http.MethodPost, "/api/collections/"+auth.CollectionUserPreferences+"/records", map[string]any{
		"company":  coA.Id,
		"pref_key": "banking.register.show_cleared",
		"value":    true,
	}, aliceTok)
	expectStatus(t, resCoA, http.StatusOK, "alice create company-scoped preference")
	coARec := resCoA.json(t)
	if coARec["user"] != alice.Id || coARec["company"] != coA.Id {
		t.Fatalf("unexpected server-managed tenant preference keys: %#v", coARec)
	}
	coAPrefID := coARec["id"].(string)

	// Bob creates his own preference with the same company + pref_key and another in coB.
	resBobA := env.do(http.MethodPost, "/api/collections/"+auth.CollectionUserPreferences+"/records", map[string]any{
		"company":  coA.Id,
		"pref_key": "banking.register.show_cleared",
		"value":    false,
	}, bobTok)
	expectStatus(t, resBobA, http.StatusOK, "bob create own preference in shared coA")

	resBobB := env.do(http.MethodPost, "/api/collections/"+auth.CollectionUserPreferences+"/records", map[string]any{
		"company":  coB.Id,
		"pref_key": "banking.last_account",
		"value":    99,
	}, bobTok)
	expectStatus(t, resBobB, http.StatusOK, "bob create preference in coB")
	bobBPrefID := resBobB.json(t)["id"].(string)

	// 2. Isolation on list, view, filter, and expand (expand=company must NOT leak locked companies).
	t.Run("list, view, filter, and expand isolation", func(t *testing.T) {
		res := env.do(http.MethodGet, "/api/collections/"+auth.CollectionUserPreferences+"/records?expand=company,user", nil, aliceTok)
		expectStatus(t, res, http.StatusOK, "alice list preferences with expand")
		wantIDs := []string{globalID, coAPrefID}
		sort.Strings(wantIDs)
		if got := listIDs(t, res); !slices.Equal(got, wantIDs) {
			t.Fatalf("alice preference ids = %v, want %v", got, wantIDs)
		}
		for _, raw := range res.json(t)["items"].([]any) {
			item := raw.(map[string]any)
			if exp, ok := item["expand"].(map[string]any); ok {
				if comp, has := exp["company"]; has && comp != nil {
					t.Fatalf("expand=company leaked locked companies base record: %#v", comp)
				}
				if u, has := exp["user"].(map[string]any); has {
					if u["id"] != alice.Id {
						t.Fatalf("expand=user leaked non-self user: %#v", u)
					}
					if _, hasSecret := u["tokenKey"]; hasSecret {
						t.Fatal("expand=user leaked tokenKey")
					}
				}
			}
		}

		// Cross-user / cross-tenant scalar filters return 0 items.
		for _, f := range []string{
			`user="` + bob.Id + `"`,
			`company="` + coB.Id + `"`,
		} {
			res := env.do(http.MethodGet, "/api/collections/"+auth.CollectionUserPreferences+"/records?filter="+url.QueryEscape(f), nil, aliceTok)
			expectStatus(t, res, http.StatusOK, "alice filtered "+f)
			if total := res.json(t)["totalItems"].(float64); total != 0 {
				t.Fatalf("filter %s leaked %v rows", f, total)
			}
		}

		// Relation filter traversal into the locked companies base collection is
		// rejected symmetrically (400) for both foreign and own companies, preventing
		// blind probing of private base company columns.
		resFilterForeign := env.do(http.MethodGet, "/api/collections/"+auth.CollectionUserPreferences+"/records?filter="+url.QueryEscape(`company.name~"Pref Co B"`), nil, aliceTok)
		resFilterOwn := env.do(http.MethodGet, "/api/collections/"+auth.CollectionUserPreferences+"/records?filter="+url.QueryEscape(`company.name~"Pref Co A"`), nil, aliceTok)
		expectStatus(t, resFilterForeign, http.StatusBadRequest, "alice relation filter foreign company")
		expectStatus(t, resFilterOwn, http.StatusBadRequest, "alice relation filter own company")
		if string(resFilterForeign.body) != string(resFilterOwn.body) {
			t.Fatalf("locked relation filter error mismatch: %q vs %q", string(resFilterForeign.body), string(resFilterOwn.body))
		}

		// Viewing/updating/deleting Bob's preference returns 404 (no existence leak).
		expectStatus(t, env.do(http.MethodGet, "/api/collections/"+auth.CollectionUserPreferences+"/records/"+bobBPrefID, nil, aliceTok), http.StatusNotFound, "alice view bob pref")
		expectStatus(t, env.do(http.MethodPatch, "/api/collections/"+auth.CollectionUserPreferences+"/records/"+bobBPrefID, map[string]any{"value": 0}, aliceTok), http.StatusNotFound, "alice patch bob pref")
		expectStatus(t, env.do(http.MethodDelete, "/api/collections/"+auth.CollectionUserPreferences+"/records/"+bobBPrefID, nil, aliceTok), http.StatusNotFound, "alice delete bob pref")
	})

	// 3. Synthetic defensive field-injection matrix on Create and Update.
	t.Run("field injection and server-managed key enforcement", func(t *testing.T) {
		badCreates := []struct {
			name string
			body map[string]any
		}{
			{"inject other user", map[string]any{"user": bob.Id, "pref_key": "ui.a", "value": 1}},
			{"supply own user", map[string]any{"user": alice.Id, "pref_key": "ui.b", "value": 1}},
			{"modifier user+", map[string]any{"user+": bob.Id, "pref_key": "ui.c", "value": 1}},
			{"inject record id", map[string]any{"id": "forged123456789", "pref_key": "ui.d", "value": 1}},
			{"inject created", map[string]any{"created": "2020-01-01 00:00:00.000Z", "pref_key": "ui.e", "value": 1}},
			{"inject updated", map[string]any{"updated": "2020-01-01 00:00:00.000Z", "pref_key": "ui.f", "value": 1}},
			{"inject unknown site_admin", map[string]any{"pref_key": "ui.g", "value": 1, "site_admin": true}},
			{"inject unknown role", map[string]any{"pref_key": "ui.h", "value": 1, "role": "owner"}},
			{"invalid pref_key uppercase", map[string]any{"pref_key": "BAD.KEY", "value": 1}},
			{"invalid pref_key traversal", map[string]any{"pref_key": "../secret", "value": 1}},
			{"foreign company", map[string]any{"company": coB.Id, "pref_key": "ui.i", "value": 1}},
			{"nonexistent company", map[string]any{"company": "nonexistent1234", "pref_key": "ui.j", "value": 1}},
			{"incomplete setup company", map[string]any{"company": coSetup.Id, "pref_key": "ui.k", "value": 1}},
		}
		var foreignErrBody, missingErrBody string
		for _, tc := range badCreates {
			res := env.do(http.MethodPost, "/api/collections/"+auth.CollectionUserPreferences+"/records", tc.body, aliceTok)
			expectStatus(t, res, http.StatusBadRequest, "create "+tc.name)
			if tc.name == "foreign company" {
				foreignErrBody = string(res.body)
			}
			if tc.name == "nonexistent company" {
				missingErrBody = string(res.body)
			}
		}
		if foreignErrBody != missingErrBody {
			t.Fatalf("create foreign vs nonexistent company response differed: %q vs %q", foreignErrBody, missingErrBody)
		}

		// Valid PATCH updates value (including falsy false / null).
		res := env.do(http.MethodPatch, "/api/collections/"+auth.CollectionUserPreferences+"/records/"+coAPrefID, map[string]any{"value": false}, aliceTok)
		expectStatus(t, res, http.StatusOK, "alice patch own preference value=false")
		if got := res.json(t)["value"]; got != false {
			t.Fatalf("patched value = %v, want false", got)
		}

		// Disallowed PATCH injections must be rejected without mutating stored keys/value.
		badUpdates := []struct {
			name string
			body map[string]any
		}{
			{"reparent user", map[string]any{"user": bob.Id, "value": true}},
			{"reparent company foreign", map[string]any{"company": coB.Id, "value": true}},
			{"reparent company clear", map[string]any{"company": "", "value": true}},
			{"modifier company-", map[string]any{"company-": coA.Id, "value": true}},
			{"mutate pref_key", map[string]any{"pref_key": "ui.hijacked", "value": true}},
			{"modifier pref_key+", map[string]any{"pref_key+": "x", "value": true}},
			{"inject id", map[string]any{"id": "otherid12345678", "value": true}},
			{"inject unknown field", map[string]any{"value": true, "site_admin": true}},
			{"empty body", map[string]any{}},
		}
		for _, tc := range badUpdates {
			res := env.do(http.MethodPatch, "/api/collections/"+auth.CollectionUserPreferences+"/records/"+coAPrefID, tc.body, aliceTok)
			if res.status != http.StatusBadRequest && res.status != http.StatusNotFound {
				t.Fatalf("update %s: status = %d, want 400 or 404; body=%s", tc.name, res.status, string(res.body))
			}
		}

		// Confirm the stored record stayed intact, then verify null JSON value update works.
		stored, err := env.app.FindRecordById(auth.CollectionUserPreferences, coAPrefID)
		if err != nil {
			t.Fatal(err)
		}
		if stored.GetString("user") != alice.Id || stored.GetString("company") != coA.Id || stored.GetString("pref_key") != "banking.register.show_cleared" || stored.GetBool("value") != false {
			t.Fatalf("preference mutated despite rejected updates: user=%s company=%s key=%s val=%v",
				stored.GetString("user"), stored.GetString("company"), stored.GetString("pref_key"), stored.Get("value"))
		}
		resNull := env.do(http.MethodPatch, "/api/collections/"+auth.CollectionUserPreferences+"/records/"+coAPrefID, map[string]any{"value": nil}, aliceTok)
		expectStatus(t, resNull, http.StatusOK, "alice patch preference value=null")
	})

	// 4. Legal gate, portal separation, live membership revocation, and self-delete.
	t.Run("legal gate, audience separation, revocation, and self delete", func(t *testing.T) {
		// Staff without legal acceptance cannot create preferences.
		expectStatus(t, env.do(http.MethodPost, "/api/collections/"+auth.CollectionUserPreferences+"/records", map[string]any{
			"pref_key": "ui.theme",
			"value":    "dark",
		}, noLegalTok), http.StatusBadRequest, "noLegal create preference")

		// Portal account cannot create/list preferences.
		expectStatus(t, env.do(http.MethodPost, "/api/collections/"+auth.CollectionUserPreferences+"/records", map[string]any{
			"pref_key": "ui.theme",
			"value":    "dark",
		}, custTok), http.StatusBadRequest, "customer create preference")

		// Revoking Alice's coA membership immediately blocks reading/updating/deleting her coA preference,
		// while her global (company='') preference remains manageable.
		memAliceA.Set("active", false)
		if err := env.app.Save(memAliceA); err != nil {
			t.Fatal(err)
		}
		expectStatus(t, env.do(http.MethodGet, "/api/collections/"+auth.CollectionUserPreferences+"/records/"+coAPrefID, nil, aliceTok), http.StatusNotFound, "alice view coA pref after revoke")
		expectStatus(t, env.do(http.MethodPatch, "/api/collections/"+auth.CollectionUserPreferences+"/records/"+coAPrefID, map[string]any{"value": true}, aliceTok), http.StatusNotFound, "alice patch coA pref after revoke")
		expectStatus(t, env.do(http.MethodDelete, "/api/collections/"+auth.CollectionUserPreferences+"/records/"+coAPrefID, nil, aliceTok), http.StatusNotFound, "alice delete coA pref after revoke")

		// Global preference still works and can be deleted by its owner, except during maintenance mode.
		env.setMaintenanceMode(true)
		expectStatus(t, env.do(http.MethodGet, "/api/collections/"+auth.CollectionUserPreferences+"/records/"+globalID, nil, aliceTok), http.StatusNotFound, "alice view global pref during maintenance")
		expectStatus(t, env.do(http.MethodPost, "/api/collections/"+auth.CollectionUserPreferences+"/records", map[string]any{
			"pref_key": "ui.maint",
			"value":    true,
		}, aliceTok), http.StatusBadRequest, "alice create pref during maintenance")
		env.setMaintenanceMode(false)

		expectStatus(t, env.do(http.MethodGet, "/api/collections/"+auth.CollectionUserPreferences+"/records/"+globalID, nil, aliceTok), http.StatusOK, "alice view global pref after coA revoke")
		expectStatus(t, env.do(http.MethodDelete, "/api/collections/"+auth.CollectionUserPreferences+"/records/"+globalID, nil, aliceTok), http.StatusNoContent, "alice delete own global pref")
	})
}

// ---------------------------------------------------------------------------
// 6. Native Batch Disabled, Realtime Subscription Denial, and Protected File Guards
// ---------------------------------------------------------------------------

func TestBatchRealtimeAndFileGuards(t *testing.T) {
	env := newTestEnv(t)

	coA := env.createCompany("Guard Co", "guard-co", true, true)
	alice := env.createStaff("Alice Guard", "alice.guard@example.test", "en", true, true, false)
	env.acceptAllCurrentLegal(alice.Id)
	env.createMembership(coA.Id, alice.Id, auth.RoleOwner, nil, true)
	aliceTok := env.mintToken(alice)

	superuser := env.createSuperuser("ops.guard@example.test")
	superuserTok := env.mintToken(superuser)

	t.Run("native batch is always forbidden", func(t *testing.T) {
		payload := map[string]any{
			"requests": []map[string]any{
				{
					"method": "POST",
					"url":    "/api/collections/user_preferences/records",
					"body":   map[string]any{"pref_key": "ui.batch", "value": true},
				},
			},
		}
		expectStatus(t, env.do(http.MethodPost, "/api/batch", payload, aliceTok), http.StatusForbidden, "batch denied by setting")

		// Defense in depth: even if settings.Batch.Enabled were flipped on, OnBatchRequest blocks it.
		env.app.Settings().Batch.Enabled = true
		env.app.Settings().Batch.MaxRequests = 10
		defer func() {
			env.app.Settings().Batch.Enabled = false
		}()
		expectStatus(t, env.do(http.MethodPost, "/api/batch", payload, aliceTok), http.StatusForbidden, "batch denied by OnBatchRequest hook")
	})

	t.Run("realtime subscriptions disabled for app users across sensitive collections", func(t *testing.T) {
		companiesCol, err := env.app.FindCachedCollectionByNameOrId(auth.CollectionCompanies)
		if err != nil {
			t.Fatal(err)
		}

		client := subscriptions.NewDefaultClient()
		env.app.SubscriptionsBroker().Register(client)
		t.Cleanup(func() {
			env.app.SubscriptionsBroker().Unregister(client.Id())
		})

		blockedTopics := []string{
			auth.CollectionCompanies,
			companiesCol.Id + "/" + coA.Id,
			auth.CollectionCompanyMembers + "/*",
			auth.CollectionUsers + "/" + alice.Id,
			auth.CollectionSecurityEvents,
			auth.CollectionUserPreferences + "?filter=user!=%22%22",
			access.CollectionCompanyNavSummaries,
			"@oauth2",
		}
		for _, topic := range blockedTopics {
			res := env.do(http.MethodPost, "/api/realtime", map[string]any{
				"clientId":      client.Id(),
				"subscriptions": []string{topic},
			}, aliceTok)
			expectStatus(t, res, http.StatusForbidden, "realtime subscribe "+topic)
		}

		// Empty unsubscribe list succeeds.
		res := env.do(http.MethodPost, "/api/realtime", map[string]any{
			"clientId":      client.Id(),
			"subscriptions": []string{},
		}, aliceTok)
		expectStatus(t, res, http.StatusNoContent, "realtime unsubscribe")

		// Operator superuser retains Dashboard realtime functionality.
		opClient := subscriptions.NewDefaultClient()
		env.app.SubscriptionsBroker().Register(opClient)
		t.Cleanup(func() {
			env.app.SubscriptionsBroker().Unregister(opClient.Id())
		})
		res = env.do(http.MethodPost, "/api/realtime", map[string]any{
			"clientId":      opClient.Id(),
			"subscriptions": []string{auth.CollectionCompanies},
		}, superuserTok)
		expectStatus(t, res, http.StatusNoContent, "superuser realtime subscribe")
	})

	t.Run("file token issuance requires live eligible principal", func(t *testing.T) {
		res := env.do(http.MethodPost, "/api/files/token", nil, aliceTok)
		expectStatus(t, res, http.StatusOK, "eligible staff file token")

		unverified := env.createStaff("Unverified File", "unverified.file@example.test", "en", true, false, false)
		res = env.do(http.MethodPost, "/api/files/token", nil, env.mintToken(unverified))
		expectStatus(t, res, http.StatusForbidden, "unverified staff file token denied")

		customer, _ := env.enrollVerifiedPortal(auth.AudienceCustomer, coA.Id, "c-file", "cust.file@example.test", "Cust", "en")
		custTok := env.mintToken(customer)
		res = env.do(http.MethodPost, "/api/files/token", nil, custTok)
		expectStatus(t, res, http.StatusOK, "eligible portal file token")

		// Soft-delete sole linked company -> portal token can no longer mint file tokens.
		coA.Set("deleted_at", time.Now().UTC())
		if err := env.app.Save(coA); err != nil {
			t.Fatal(err)
		}
		res = env.do(http.MethodPost, "/api/files/token", nil, custTok)
		expectStatus(t, res, http.StatusForbidden, "portal file token denied after sole company deleted")
	})
}

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

func listIDs(t testing.TB, res httpRes) []string {
	t.Helper()
	items, _ := res.json(t)["items"].([]any)
	ids := make([]string, 0, len(items))
	for _, raw := range items {
		m := raw.(map[string]any)
		ids = append(ids, m["id"].(string))
	}
	sort.Strings(ids)
	return ids
}

func sortedMapKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func TestStaffLegalAcceptanceRequiresDisplayedVersionsAndIsIdempotent(t *testing.T) {
	env := newTestEnv(t)
	alice := env.createStaff("Alice", "legal.alice@example.test", "en", true, true, false)
	bob := env.createStaff("Bob", "legal.bob@example.test", "en", true, true, false)
	token := env.mintToken(alice)
	endpoint := "/api/lineledger/legal/accept"
	company := env.createCompany("Legal Review", "legal-review", true, true)
	env.createMembership(company.Id, alice.Id, auth.RoleOwner, nil, true)
	portal, _ := env.enrollVerifiedPortal(auth.AudienceCustomer, company.Id, "legal-contact", "legal.portal@example.test", "Portal", "en")
	current := []map[string]string{
		{"key": "terms", "version": access.DefaultLegalTermsVersion},
		{"key": "privacy", "version": access.DefaultLegalPrivacyVersion},
	}
	body := map[string]any{"accepted": true, "documents": current}

	expectStatus(t, env.do(http.MethodPost, endpoint, body, ""), http.StatusUnauthorized, "anonymous legal acceptance")
	expectStatus(t, env.do(http.MethodPost, endpoint, body, env.mintToken(portal)), http.StatusForbidden, "portal legal acceptance")
	expectStatus(t, env.do(http.MethodPost, endpoint, map[string]any{"accepted": false, "documents": current}, token), http.StatusBadRequest, "explicit confirmation required")
	expectStatus(t, env.do(http.MethodPost, endpoint, map[string]any{"accepted": true, "documents": current[:1]}, token), http.StatusConflict, "partial acceptance")
	stale := []map[string]string{{"key": "terms", "version": "2025-01-01"}, current[1]}
	expectStatus(t, env.do(http.MethodPost, endpoint, map[string]any{"accepted": true, "documents": stale}, token), http.StatusConflict, "stale version")
	before := env.do(http.MethodGet, access.MePath, nil, token).json(t)
	if got := len(before["outstandingLegal"].([]any)); got != 2 {
		t.Fatalf("pending documents after invalid requests = %d, want 2", got)
	}
	for _, item := range before["outstandingLegal"].([]any) {
		doc := item.(map[string]any)
		key, ok := doc["key"].(string)
		if !ok || doc["url"] != "/"+key+".html" {
			t.Fatalf("legal document should link to the same-origin fork notice: %v", doc)
		}
	}

	expectStatus(t, env.do(http.MethodPost, endpoint, body, token), http.StatusNoContent, "record legal acceptance")
	expectStatus(t, env.do(http.MethodPost, endpoint, body, token), http.StatusNoContent, "replay legal acceptance")
	rows, err := env.app.FindRecordsByFilter(auth.CollectionLegalAcceptances, "user = {:user}", "", 0, 0, map[string]any{"user": alice.Id})
	if err != nil || len(rows) != 2 {
		t.Fatalf("acceptance should record one row per current version, got %d: %v", len(rows), err)
	}

	after := env.do(http.MethodGet, access.MePath, nil, token).json(t)
	if _, present := after["outstandingLegal"]; present {
		t.Fatalf("accepted staff still has outstanding documents: %v", after["outstandingLegal"])
	}
	principal, err := env.access.ResolvePrincipal(env.app, alice)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := env.access.AuthorizeCompanyByID(env.app, principal, company.Id, access.CompanyAuthOptions{}); err != nil {
		t.Fatalf("accepted staff cannot enter their company: %v", err)
	}
	bobMe := env.do(http.MethodGet, access.MePath, nil, env.mintToken(bob)).json(t)
	if got := len(bobMe["outstandingLegal"].([]any)); got != 2 {
		t.Fatalf("first staff acceptance changed another account's requirements: %d", got)
	}
}

// TestEveryStaffSectionRequiresCurrentLegalAcceptance enumerates every staff
// section plus the onboarding and company settings routes through the same
// authorization function each of those handlers calls. A pending or stale
// acceptance must fail closed for all of them; only the acceptance endpoint
// itself is exempt.
func TestEveryStaffSectionRequiresCurrentLegalAcceptance(t *testing.T) {
	env := newTestEnv(t)
	company := env.createCompany("Legal Gate Co", "legal-gate-co", true, true)
	user := env.createStaff("Legal Gate", "legal-gate@example.test", "en", true, true, false)
	env.createMembership(company.Id, user.Id, auth.RoleOwner, auth.AllSections(), true)
	principal, err := env.access.ResolvePrincipal(env.app, user)
	if err != nil {
		t.Fatal(err)
	}
	gate := func(label string, err error) {
		t.Helper()
		if !errors.Is(err, access.ErrLegalAcceptanceRequired) {
			t.Fatalf("%s: error = %v, want ErrLegalAcceptanceRequired", label, err)
		}
	}
	for _, section := range auth.AllSections() {
		_, err := env.access.AuthorizeSection(env.app, principal, company.GetString("slug"), section)
		gate("section "+string(section), err)
	}
	_, err = env.access.AuthorizeCompanyBySlug(env.app, principal, company.GetString("slug"), access.CompanyAuthOptions{
		AllowedAudiences: []access.ActorKind{access.ActorStaff},
	})
	gate("company route", err)
	_, err = env.access.AuthorizeStaffOnboarding(env.app, principal)
	gate("onboarding route", err)
	_, err = env.access.AuthorizeSiteAdmin(env.app, principal)
	if err == nil {
		t.Fatal("site admin route admitted a non-admin")
	}

	// One of two current documents is not enough: a stale version keeps the gate.
	env.acceptLegal(user.Id, "terms", access.DefaultLegalTermsVersion)
	_, err = env.access.AuthorizeCompanyBySlug(env.app, principal, company.GetString("slug"), access.CompanyAuthOptions{
		AllowedAudiences: []access.ActorKind{access.ActorStaff},
	})
	gate("partial acceptance", err)
	env.acceptLegal(user.Id, "privacy", "2000-01-01")
	_, err = env.access.AuthorizeCompanyBySlug(env.app, principal, company.GetString("slug"), access.CompanyAuthOptions{
		AllowedAudiences: []access.ActorKind{access.ActorStaff},
	})
	gate("stale acceptance", err)

	documents := make([]map[string]string, 0, len(env.access.Options().RequiredLegalDocs))
	for _, document := range env.access.Options().RequiredLegalDocs {
		documents = append(documents, map[string]string{"key": document.Key, "version": document.Version})
	}
	res := env.do(http.MethodPost, "/api/lineledger/legal/accept", map[string]any{
		"accepted": true, "documents": documents,
	}, env.mintToken(user))
	expectStatus(t, res, http.StatusNoContent, "accept all current documents")
	if _, err := env.access.AuthorizeCompanyBySlug(env.app, principal, company.GetString("slug"), access.CompanyAuthOptions{
		AllowedAudiences: []access.ActorKind{access.ActorStaff},
	}); err != nil {
		t.Fatalf("current acceptance did not clear the gate: %v", err)
	}
}
