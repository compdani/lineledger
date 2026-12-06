package migrations_test

import (
	"bytes"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/apis"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	_ "ganigeorgiev.com/pocketbase/pocketbase/migrations"

	"github.com/compdani/lineledger/internal/audit"
	"github.com/compdani/lineledger/migrations"
)

func newFreshApp(t *testing.T) *core.BaseApp {
	t.Helper()

	app := core.NewBaseApp(core.BaseAppConfig{
		DataDir: t.TempDir(),
	})
	if err := app.Bootstrap(); err != nil {
		t.Fatalf("bootstrap fresh app: %v", err)
	}
	app.Settings().Logs.MaxDays = 0
	t.Cleanup(func() {
		_ = app.ClearBootstrap()
	})
	return app
}

func TestBaselineFreshInstall(t *testing.T) {
	app := newFreshApp(t)
	runner := core.NewMigrationsRunner(app, core.AppMigrations)
	applied, err := runner.Up()
	if err != nil {
		t.Fatalf("apply app migrations on fresh DB: %v", err)
	}
	if !slices.Equal(applied, []string{"1795700000_baseline.go", "1795700001_company_file_cleanup.go", "1795700002_staff_passkeys.go"}) {
		t.Fatalf("applied migrations = %v, want baseline, file cleanup and staff passkey migrations", applied)
	}
	if users, err := app.FindCollectionByNameOrId("users"); err != nil {
		t.Fatalf("find users: %v", err)
	} else if !users.Passkey.Enabled || !users.MFA.Enabled || users.MFA.Rule != `@request.context != "passkey"` {
		t.Fatalf("users passkey=%v mfa=%v rule=%q, want passkeys on and the code skipped only for passkeys",
			users.Passkey.Enabled, users.MFA.Enabled, users.MFA.Rule)
	}
	for _, check := range []struct {
		collection, field string
		want              []string
	}{
		{"items", "type", []string{"inventory", "non_inventory", "service", "other_charge", "bundle"}},
		{"stock_adjustments", "reason", []string{"opening_balance", "shrinkage", "damage", "recount", "write_off", "other"}},
	} {
		collection, err := app.FindCollectionByNameOrId(check.collection)
		if err != nil {
			t.Fatalf("find %s: %v", check.collection, err)
		}
		selectField, ok := collection.Fields.GetByName(check.field).(*core.SelectField)
		if !ok || !slices.Equal(selectField.Values, check.want) {
			t.Fatalf("%s.%s values = %v, want %v", check.collection, check.field, selectField.Values, check.want)
		}
	}

	// Re-running migrations must be a clean no-op.
	reapplied, err := runner.Up()
	if err != nil {
		t.Fatalf("re-run app migrations: %v", err)
	}
	if len(reapplied) != 0 {
		t.Fatalf("expected 0 re-applied migrations, got %v", reapplied)
	}

	if err := app.ReloadCachedCollections(); err != nil {
		t.Fatalf("reload cached collections: %v", err)
	}

	for _, check := range []struct {
		collection string
		fields     []string
	}{
		{"form_styles", []string{"public_id", "company", "name", "layout", "show_logo", "accent_color", "footer_message", "is_default", "is_active"}},
		{"invoice_templates", []string{"public_id", "company", "name", "is_active", "deleted_at"}},
		{"invoice_template_lines", []string{"public_id", "company", "invoice_template", "account", "description", "quantity", "unit_price_cents", "tax_code", "class", "location", "line_order"}},
		{"sales_orders", []string{"customer_po", "ship_date", "ship_via", "fob", "tracking_no"}},
		{"memorized_reports", []string{"sort_order"}},
		{"journal_entry_template_lines", []string{"tax_code"}},
		{"invoices", []string{"form_style", "customer_message", "ship_date", "ship_via", "fob", "tracking_no", "document_discount_cents", "document_discount_pct", "voided_at", "voided_by_user"}},
		{"invoice_payment_requests", []string{"public_id", "company", "invoice", "label", "request_type", "percent", "amount_cents", "due_date", "status", "sort_order", "deleted_at"}},
		{"employee_time_off_policies", []string{"effective_date"}},
		{"employee_payroll_profiles", []string{"class", "location", "payroll_schedule", "wage_expense_account", "termination_date"}},
		{"credit_memos", []string{"customer_message"}},
		{"companies", []string{"auto_apply_customer_credits", "warn_duplicate_bill_no", "require_two_factor"}},
		{"bill_lines", []string{"has_tax_override", "tax_override_cents", "has_secondary_tax_override", "secondary_tax_override_cents"}},
		{"companies", []string{"payroll_overtime_weekly_threshold_hours", "portal_team_calendar", "payroll_contact_name", "payroll_contact_email", "payroll_contact_phone", "payroll_work_location"}},
		{"employee_payroll_profiles", []string{"approver"}},
	} {
		collection, err := app.FindCollectionByNameOrId(check.collection)
		if err != nil {
			t.Fatalf("find %s collection: %v", check.collection, err)
		}
		for _, field := range check.fields {
			if collection.Fields.GetByName(field) == nil {
				t.Fatalf("%s is missing field %q", check.collection, field)
			}
		}
	}
	locks, err := app.FindCollectionByNameOrId("edit_locks")
	if err != nil {
		t.Fatal(err)
	}
	resourceField, ok := locks.Fields.GetByName("resource").(*core.SelectField)
	if !ok || resourceField == nil {
		t.Fatal("edit_locks.resource is not a select field")
	}
	for _, resource := range []string{"form_styles", "invoice_templates"} {
		if !slices.Contains(resourceField.Values, resource) {
			t.Fatalf("edit_locks.resource is missing %q", resource)
		}
	}

	// Verify native batch API is disabled.
	if app.Settings().Batch.Enabled {
		t.Fatal("expected native batch API to be disabled")
	}

	// Verify users (staff) auth collection configuration.
	users, err := app.FindCollectionByNameOrId("users")
	if err != nil {
		t.Fatalf("find users collection: %v", err)
	}
	if !users.IsAuth() {
		t.Fatal("users collection must be an auth collection")
	}
	if users.UpdateRule != nil || users.DeleteRule != nil || users.ManageRule != nil {
		t.Fatalf("users update/delete/manage rules must stay locked: update=%v delete=%v manage=%v",
			users.UpdateRule, users.DeleteRule, users.ManageRule)
	}
	if users.AuthRule == nil || *users.AuthRule != "verified = true && active = true && disabled_at = ''" {
		t.Fatalf("unexpected users AuthRule: %v", users.AuthRule)
	}
	if !users.PasswordAuth.Enabled || !users.OTP.Enabled || !users.MFA.Enabled || users.OAuth2.Enabled {
		t.Fatalf("unexpected users auth methods: password=%v otp=%v mfa=%v oauth2=%v",
			users.PasswordAuth.Enabled, users.OTP.Enabled, users.MFA.Enabled, users.OAuth2.Enabled)
	}
	if users.MFA.Rule != `@request.context != "passkey"` {
		t.Fatalf("staff MFA must apply to every sign-in but a passkey, got rule %q", users.MFA.Rule)
	}
	if users.OTP.Duration != 300 || users.MFA.Duration != 300 || users.OTP.Length != 8 {
		t.Fatalf("unexpected staff OTP/MFA windows: otp=%ds/%d mfa=%ds",
			users.OTP.Duration, users.OTP.Length, users.MFA.Duration)
	}
	if users.AuthToken.Duration != 8*3600 {
		t.Fatalf("staff auth token duration = %ds, want %ds", users.AuthToken.Duration, 8*3600)
	}
	if !users.AuthAlert.Enabled {
		t.Fatal("expected staff AuthAlert to be enabled")
	}
	if !strings.Contains(users.VerificationTemplate.Body, "{APP_URL}/auth/confirm-verification#token={TOKEN}") {
		t.Fatalf("unexpected staff verification template: %s", users.VerificationTemplate.Body)
	}
	if !strings.Contains(users.ResetPasswordTemplate.Body, "{APP_URL}/auth/confirm-password-reset#token={TOKEN}") {
		t.Fatalf("unexpected staff password reset template: %s", users.ResetPasswordTemplate.Body)
	}
	if !strings.Contains(users.ConfirmEmailChangeTemplate.Body, "{APP_URL}/auth/confirm-email-change#token={TOKEN}") {
		t.Fatalf("unexpected staff email change template: %s", users.ConfirmEmailChangeTemplate.Body)
	}
	if users.Fields.GetByName("avatar") != nil {
		t.Fatal("staff auth collection unexpectedly exposes avatar uploads")
	}
	assertHasIndexContaining(t, users, "COLLATE NOCASE")

	// Verify both separate OTP-only portal collections.
	for _, portalName := range []string{"customer_portal_accounts", "employee_portal_accounts"} {
		col, err := app.FindCollectionByNameOrId(portalName)
		if err != nil {
			t.Fatalf("find %s collection: %v", portalName, err)
		}
		if !col.IsAuth() {
			t.Fatalf("%s must be an auth collection", portalName)
		}
		if col.PasswordAuth.Enabled || col.OAuth2.Enabled || col.MFA.Enabled || !col.OTP.Enabled {
			t.Fatalf("%s must be OTP-only: password=%v oauth2=%v mfa=%v otp=%v",
				portalName, col.PasswordAuth.Enabled, col.OAuth2.Enabled, col.MFA.Enabled, col.OTP.Enabled)
		}
		if col.AuthToken.Duration != 3600 || col.OTP.Duration != 300 || col.OTP.Length != 8 {
			t.Fatalf("%s unexpected lifetimes: token=%ds otp=%ds/%d",
				portalName, col.AuthToken.Duration, col.OTP.Duration, col.OTP.Length)
		}
		if col.CreateRule != nil || col.UpdateRule != nil || col.DeleteRule != nil || col.ManageRule != nil {
			t.Fatalf("%s write/manage rules must stay locked", portalName)
		}
		assertHasIndexContaining(t, col, "COLLATE NOCASE")
	}

	// Verify every sensitive data, policy, and internal collection keeps ALL API rules locked (nil).
	lockedCollections := []string{
		"site_settings",
		"companies",
		"company_members",
		"ll_auth_challenge_reservations",
		"ll_staff_auth_limits",
		"ll_portal_password_sessions",
		"portal_contact_links",
		"company_invitations",
		"legal_acceptances",
		"daily_insights",
		"security_events",
		"ll_audit_rows",
		"mcp_write_proposals",
		"ll_oauth_clients",
		"ll_oauth_auth_codes",
		"ll_oauth_access_tokens",
		"ll_oauth_refresh_tokens",
		"ll_oauth_pkce",
		"ll_oauth_keys",
		"ll_oauth_consents",
	}
	for _, name := range lockedCollections {
		col, err := app.FindCollectionByNameOrId(name)
		if err != nil {
			t.Fatalf("find locked collection %q: %v", name, err)
		}
		if col.ListRule != nil || col.ViewRule != nil || col.CreateRule != nil || col.UpdateRule != nil || col.DeleteRule != nil {
			t.Fatalf("collection %q must have all API rules locked (nil), got list=%v view=%v create=%v update=%v delete=%v",
				name, col.ListRule, col.ViewRule, col.CreateRule, col.UpdateRule, col.DeleteRule)
		}
	}

	// Verify item 13 native projections: user_preferences self-owned rules and company_nav_summaries read-only view.
	prefsCol, err := app.FindCollectionByNameOrId("user_preferences")
	if err != nil {
		t.Fatalf("find user_preferences collection: %v", err)
	}
	if prefsCol.ListRule == nil || prefsCol.ViewRule == nil || prefsCol.CreateRule == nil || prefsCol.UpdateRule == nil || prefsCol.DeleteRule == nil {
		t.Fatalf("user_preferences must have declarative self-owned rules after migration 0004")
	}
	if !strings.Contains(*prefsCol.CreateRule, "@request.body.user:isset = false") ||
		!strings.Contains(*prefsCol.UpdateRule, "@request.body.company:isset = false") {
		t.Fatalf("user_preferences write rules must lock server-managed user/company keys")
	}

	navView, err := app.FindCollectionByNameOrId("company_nav_summaries")
	if err != nil {
		t.Fatalf("find company_nav_summaries view collection: %v", err)
	}
	if !navView.IsView() {
		t.Fatalf("company_nav_summaries must be a view collection, got type %q", navView.Type)
	}
	if navView.ListRule == nil || navView.ViewRule == nil {
		t.Fatalf("company_nav_summaries must define declarative ListRule and ViewRule")
	}
	if navView.CreateRule != nil || navView.UpdateRule != nil || navView.DeleteRule != nil {
		t.Fatalf("company_nav_summaries write rules must stay locked (nil)")
	}

	assertPhase2PostingSchema(t, app)
	assertPhase2AuditSchema(t, app)

	// Migration 1795700208 adds the Laravel companies.settings JSON document.
	companiesCol, err := app.FindCollectionByNameOrId("companies")
	if err != nil {
		t.Fatal(err)
	}
	settingsField, ok := companiesCol.Fields.GetByName("settings").(*core.JSONField)
	if !ok || settingsField == nil || settingsField.MaxSize != 262144 {
		t.Fatalf("companies.settings must stay a JSON field with the 256 KiB max size (logos live in protected file fields), got %#v", companiesCol.Fields.GetByName("settings"))
	}

	// Migration 1795700212 adds the Laravel branding columns and both protected
	// logo uploads (2 MiB each).
	for _, name := range []string{"brand_name", "brand_initials", "brand_text_color", "brand_background_color"} {
		field, ok := companiesCol.Fields.GetByName(name).(*core.TextField)
		if !ok || field == nil {
			t.Fatalf("companies.%s must be a TextField, got %#v", name, companiesCol.Fields.GetByName(name))
		}
	}
	if _, ok := companiesCol.Fields.GetByName("document_logo_max_height").(*core.NumberField); !ok {
		t.Fatal("companies.document_logo_max_height must be a NumberField")
	}
	for _, name := range []string{"logo", "document_logo"} {
		field, ok := companiesCol.Fields.GetByName(name).(*core.FileField)
		if !ok || field == nil {
			t.Fatalf("companies.%s must be a FileField, got %#v", name, companiesCol.Fields.GetByName(name))
		}
		if !field.Protected || field.MaxSelect != 1 || field.MaxSize != 2*1024*1024 {
			t.Fatalf("companies.%s must be one protected 2 MiB file, got %#v", name, field)
		}
	}

	// Migration 1795700750 adds Laravel's module feature switches.
	for _, name := range []string{
		"features_employees", "features_inventory", "features_fixed_assets",
		"features_estimates", "features_sales_orders", "features_purchase_orders",
		"features_recurring_invoices", "features_recurring_bills", "features_classes",
		"features_locations", "features_budgets",
	} {
		if _, ok := companiesCol.Fields.GetByName(name).(*core.BoolField); !ok {
			t.Fatalf("companies.%s must be a BoolField, got %#v", name, companiesCol.Fields.GetByName(name))
		}
	}

	// Verify company_members roles and sections match Laravel enums.
	membersCol, err := app.FindCollectionByNameOrId("company_members")
	if err != nil {
		t.Fatal(err)
	}
	roleField, ok := membersCol.Fields.GetByName("role").(*core.SelectField)
	if !ok {
		t.Fatal("company_members.role must be a SelectField")
	}
	wantRoles := []string{"owner", "admin", "accountant", "custom"}
	if !slices.Equal(roleField.Values, wantRoles) {
		t.Fatalf("company_members.role values = %v, want %v", roleField.Values, wantRoles)
	}
	sectionsField, ok := membersCol.Fields.GetByName("sections").(*core.SelectField)
	if !ok {
		t.Fatal("company_members.sections must be a SelectField")
	}
	wantSections := []string{
		"customers", "vendors", "employees", "payroll", "inventory",
		"accounting", "banking", "inbox", "fundraising", "reports",
		"lists", "documents", "settings",
	}
	if !slices.Equal(sectionsField.Values, wantSections) || sectionsField.MaxSelect != len(wantSections) {
		t.Fatalf("company_members.sections = %v (maxSelect=%d), want %v",
			sectionsField.Values, sectionsField.MaxSelect, wantSections)
	}
	assertHasIndexContaining(t, membersCol, "idx_company_members_company_user")

	// Verify single-use reservation unique indexes on both otp_id and mfa_id.
	resCol, err := app.FindCollectionByNameOrId("ll_auth_challenge_reservations")
	if err != nil {
		t.Fatal(err)
	}
	assertHasIndexContaining(t, resCol, "idx_ll_auth_res_otp_id")
	assertHasIndexContaining(t, resCol, "idx_ll_auth_res_mfa_id")

	// Migration 1795701250 adds the per-company employee portal password hash
	// (hidden from every API response) and its company-bound session table.
	portalLinks, err := app.FindCollectionByNameOrId("portal_contact_links")
	if err != nil {
		t.Fatal(err)
	}
	passwordField, ok := portalLinks.Fields.GetByName("portal_password_hash").(*core.TextField)
	if !ok || passwordField == nil || !passwordField.Hidden {
		t.Fatalf("portal_contact_links.portal_password_hash must be a hidden TextField, got %#v", portalLinks.Fields.GetByName("portal_password_hash"))
	}
	passwordSessions, err := app.FindCollectionByNameOrId("ll_portal_password_sessions")
	if err != nil {
		t.Fatalf("find ll_portal_password_sessions: %v", err)
	}
	if passwordSessions.ListRule != nil || passwordSessions.ViewRule != nil || passwordSessions.CreateRule != nil ||
		passwordSessions.UpdateRule != nil || passwordSessions.DeleteRule != nil {
		t.Fatal("ll_portal_password_sessions API rules must stay locked")
	}
	sessionField, ok := passwordSessions.Fields.GetByName("session_hash").(*core.TextField)
	if !ok || sessionField == nil || !sessionField.Hidden {
		t.Fatalf("ll_portal_password_sessions.session_hash must be a hidden TextField, got %#v", passwordSessions.Fields.GetByName("session_hash"))
	}
	assertHasIndexContaining(t, passwordSessions, "idx_ll_portal_password_sessions_hash")

	// Verify public registration defaults to closed in site_settings and that
	// users.CreateRule declaratively enforces it (even with another setting enabled).
	regSetting, err := app.FindFirstRecordByFilter("site_settings", "key = 'registrations_enabled'")
	if err != nil {
		t.Fatalf("find seeded registrations_enabled setting: %v", err)
	}
	if regSetting.GetBool("enabled") {
		t.Fatal("registrations_enabled must default to false")
	}
	if users.CreateRule == nil || !strings.Contains(*users.CreateRule, "@collection.site_settings.key ?= 'registrations_enabled'") {
		t.Fatalf("users.CreateRule must declaratively gate on site_settings registrations_enabled, got %v", users.CreateRule)
	}

	// Prove declaratively (without any Go auth hooks registered) that enabling an
	// unrelated site_settings row does NOT open public signup on users.CreateRule.
	maint, err := app.FindFirstRecordByFilter("site_settings", "key = 'maintenance_mode'")
	if err != nil {
		t.Fatalf("find maintenance_mode setting: %v", err)
	}
	if maint.GetBool("enabled") {
		t.Fatal("maintenance_mode must default to false")
	}
	version, err := app.FindFirstRecordByFilter("site_settings", "key = 'data_version'")
	if err != nil {
		t.Fatal(err)
	}
	var dataVersion int
	if err := version.UnmarshalJSONField("value", &dataVersion); err != nil {
		t.Fatal(err)
	}
	if !version.GetBool("enabled") || dataVersion != migrations.IdentityDataVersion {
		t.Fatal("missing baseline readiness version")
	}
	maint.Set("enabled", true)
	if err := app.Save(maint); err != nil {
		t.Fatalf("enable maintenance_mode: %v", err)
	}
	router, err := apis.NewRouter(app)
	if err != nil {
		t.Fatalf("build router: %v", err)
	}
	mux, err := router.BuildMux()
	if err != nil {
		t.Fatalf("build mux: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/collections/users/records", bytes.NewReader([]byte(`{
		"name": "Blocked Guest",
		"email": "blocked.guest@example.test",
		"password": "CorrectHorseBattery9!",
		"passwordConfirm": "CorrectHorseBattery9!"
	}`)))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("declarative users.CreateRule allowed signup while registrations_enabled=false: status=%d body=%s", rec.Code, rec.Body.String())
	}

	if _, err := runner.Down(1); err != nil {
		t.Fatalf("roll back staff passkey migration: %v", err)
	}
	if _, err := runner.Down(1); err != nil {
		t.Fatalf("roll back file cleanup migration: %v", err)
	}
	if _, err := runner.Down(1); err == nil || !strings.Contains(err.Error(), "baseline cannot be rolled back") {
		t.Fatalf("baseline rollback error = %v", err)
	}
	if reapplied, err := runner.Up(); err != nil || !slices.Equal(reapplied, []string{"1795700001_company_file_cleanup.go", "1795700002_staff_passkeys.go"}) {
		t.Fatalf("migration history changed after rejected rollback: %v, %v", reapplied, err)
	}
}

func newMigratedApp(t *testing.T) *core.BaseApp {
	t.Helper()
	app := newFreshApp(t)
	if err := app.RunAppMigrations(); err != nil {
		t.Fatal(err)
	}
	return app
}

func TestBaselineGeneratesInstallationKeys(t *testing.T) {
	oauthKey := func(app core.App) string {
		t.Helper()
		key, err := app.FindRecordById("ll_oauth_keys", "mcpoauthsecret0")
		if err != nil {
			t.Fatal(err)
		}
		secret := key.GetString("secret")
		if decoded, err := hex.DecodeString(secret); err != nil || len(decoded) != 32 {
			t.Fatal("baseline did not generate a 32-byte OAuth key")
		}
		return secret
	}

	first, second := newMigratedApp(t), newMigratedApp(t)
	if oauthKey(first) == oauthKey(second) {
		t.Fatal("OAuth signing keys are identical on separate installations")
	}
	for _, name := range []string{"users", "customer_portal_accounts", "employee_portal_accounts"} {
		a, err := first.FindCollectionByNameOrId(name)
		if err != nil {
			t.Fatal(err)
		}
		b, err := second.FindCollectionByNameOrId(name)
		if err != nil {
			t.Fatal(err)
		}
		if a.AuthToken.Secret == "" || b.AuthToken.Secret == "" || a.AuthToken.Secret == b.AuthToken.Secret {
			t.Fatalf("%s has no installation-specific auth token secret", name)
		}
	}
}

func assertPhase2PostingSchema(t *testing.T, app *core.BaseApp) {
	t.Helper()

	const maxSafe = float64(9007199254740991)
	locked := []string{"accounts", "journal_entries", "journal_lines", "ll_sequences", "ll_command_results", "ll_outbox"}
	for _, name := range locked {
		col, err := app.FindCollectionByNameOrId(name)
		if err != nil {
			t.Fatalf("find locked collection %q: %v", name, err)
		}
		if col.ListRule != nil || col.ViewRule != nil || col.CreateRule != nil || col.UpdateRule != nil || col.DeleteRule != nil {
			t.Fatalf("collection %q must have all API rules locked", name)
		}
	}

	companies, err := app.FindCollectionByNameOrId("companies")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"lock_date", "warn_date"} {
		field, ok := companies.Fields.GetByName(name).(*core.TextField)
		if !ok || field.Required || field.Pattern != `^[0-9]{4}-[0-9]{2}-[0-9]{2}$` || field.Max != 10 {
			t.Fatalf("companies.%s = %#v, want optional ISO date text", name, companies.Fields.GetByName(name))
		}
	}

	accounts, err := app.FindCollectionByNameOrId("accounts")
	if err != nil {
		t.Fatal(err)
	}
	balance, ok := accounts.Fields.GetByName("normal_balance").(*core.SelectField)
	if !ok || !slices.Equal(balance.Values, []string{"debit", "credit"}) || !balance.Required {
		t.Fatalf("accounts.normal_balance = %#v", accounts.Fields.GetByName("normal_balance"))
	}
	active, ok := accounts.Fields.GetByName("is_active").(*core.BoolField)
	if !ok || active.Required {
		t.Fatal("accounts.is_active must be an optional bool so inactive accounts remain valid")
	}
	if accounts.Fields.GetByName("deleted_at") == nil || accounts.Fields.GetByName("parent") == nil {
		t.Fatal("accounts must store deleted_at and a parent relation")
	}
	parent, ok := accounts.Fields.GetByName("parent").(*core.RelationField)
	if !ok || parent.CascadeDelete || parent.CollectionId != accounts.Id || parent.Required {
		t.Fatalf("accounts.parent = %#v", parent)
	}
	for _, absent := range []string{"report_section"} {
		if accounts.Fields.GetByName(absent) != nil {
			t.Fatalf("accounts.%s should stay deferred", absent)
		}
	}
	accountTaxCodes, err := app.FindCollectionByNameOrId("tax_codes")
	if err != nil {
		t.Fatal(err)
	}
	defaultTax, ok := accounts.Fields.GetByName("default_tax_code").(*core.RelationField)
	if !ok || defaultTax.Required || defaultTax.CascadeDelete || defaultTax.MaxSelect != 1 || defaultTax.CollectionId != accountTaxCodes.Id {
		t.Fatalf("accounts.default_tax_code = %#v", accounts.Fields.GetByName("default_tax_code"))
	}
	assertHasIndexContaining(t, accounts, "idx_accounts_company_default_tax_code")
	assertNumber(t, accounts, "public_id", 1, maxSafe, true, true)
	assertNumber(t, accounts, "balance_cents", -maxSafe, maxSafe, true, false)
	assertHasIndexContaining(t, accounts, "idx_accounts_public_id")
	assertHasIndexContaining(t, accounts, "idx_accounts_company_code")
	assertHasIndexContaining(t, accounts, "idx_accounts_company_type")
	assertHasIndexContaining(t, accounts, "idx_accounts_company_subtype")

	journals, err := app.FindCollectionByNameOrId("journal_entries")
	if err != nil {
		t.Fatal(err)
	}
	assertNumber(t, journals, "revision", 1, maxSafe, true, true)
	assertNumber(t, journals, "source_public_id", 0, maxSafe, true, false)
	for _, name := range []string{"posted_by_user", "voided_by_user", "reversed_by_entry", "reverses_entry"} {
		rel, ok := journals.Fields.GetByName(name).(*core.RelationField)
		if !ok || rel.Required || rel.CascadeDelete || rel.MaxSelect != 1 {
			t.Fatalf("journal_entries.%s = %#v", name, journals.Fields.GetByName(name))
		}
	}
	reverses, _ := journals.Fields.GetByName("reverses_entry").(*core.RelationField)
	reversedBy, _ := journals.Fields.GetByName("reversed_by_entry").(*core.RelationField)
	if reverses.CollectionId != journals.Id || reversedBy.CollectionId != journals.Id {
		t.Fatal("journal reversal relations must target journal_entries")
	}
	if journals.Fields.GetByName("posted_at") == nil || journals.Fields.GetByName("voided_at") == nil {
		t.Fatal("journal_entries must store posted_at and voided_at")
	}
	recurring, err := app.FindCollectionByNameOrId("recurring_journal_entries")
	if err != nil {
		t.Fatal(err)
	}
	link, ok := journals.Fields.GetByName("recurring_journal_entry").(*core.RelationField)
	if !ok || link.CollectionId != recurring.Id || link.Required || link.CascadeDelete || link.MaxSelect != 1 {
		t.Fatalf("journal_entries.recurring_journal_entry = %#v", link)
	}
	assertHasIndexContaining(t, journals, "idx_journal_entries_public_id")
	assertHasIndexContaining(t, journals, "idx_journal_entries_company_public_id")
	assertHasIndexContaining(t, journals, "idx_journal_entries_company_entry_no")
	assertHasIndexContaining(t, journals, "`source_external_id` != ''")
	assertHasIndexContaining(t, journals, "idx_journal_entries_company_entry_date")
	assertHasIndexContaining(t, journals, "idx_journal_entries_company_source")

	lines, err := app.FindCollectionByNameOrId("journal_lines")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := lines.Fields.GetByName("cleared_at").(*core.DateField); !ok {
		t.Fatal("journal_lines.cleared_at must be a date field")
	}
	assertNumber(t, lines, "debit_cents", 0, maxSafe, true, false)
	assertNumber(t, lines, "credit_cents", 0, maxSafe, true, false)
	assertNumber(t, lines, "line_order", 0, 65535, true, false)
	companyRel, ok := lines.Fields.GetByName("company").(*core.RelationField)
	if !ok || !companyRel.Required || companyRel.CascadeDelete {
		t.Fatal("journal_lines.company must be a required non-cascading relation")
	}
	taxCodes, err := app.FindCollectionByNameOrId("tax_codes")
	if err != nil {
		t.Fatal(err)
	}
	taxCodeRel, ok := lines.Fields.GetByName("tax_code").(*core.RelationField)
	if !ok || taxCodeRel.Required || taxCodeRel.CascadeDelete || taxCodeRel.MaxSelect != 1 || taxCodeRel.CollectionId != taxCodes.Id {
		t.Fatal("journal_lines.tax_code must be an optional non-cascading tax code relation")
	}
	assertHasIndexContaining(t, lines, "idx_journal_lines_company_tax_code")
	reconciliations, err := app.FindCollectionByNameOrId("bank_reconciliations")
	if err != nil {
		t.Fatal(err)
	}
	reconciliationRel, ok := lines.Fields.GetByName("bank_reconciliation").(*core.RelationField)
	if !ok || reconciliationRel.Required || reconciliationRel.CascadeDelete || reconciliationRel.MaxSelect != 1 || reconciliationRel.CollectionId != reconciliations.Id {
		t.Fatal("journal_lines.bank_reconciliation must be an optional non-cascading reconciliation relation")
	}
	assertHasIndexContaining(t, lines, "idx_journal_lines_company_bank_reconciliation")
	for _, dimension := range []string{"class", "location", "fund"} {
		field, ok := lines.Fields.GetByName(dimension).(*core.RelationField)
		if !ok || field.Required || field.MaxSelect != 1 {
			t.Fatalf("journal_lines.%s must be an optional single relation, got %#v", dimension, lines.Fields.GetByName(dimension))
		}
	}
	assertHasIndexContaining(t, lines, "idx_journal_lines_public_id")
	assertHasIndexContaining(t, lines, "idx_journal_lines_account_entry")
	assertHasIndexContaining(t, lines, "idx_journal_lines_company_entry_order")
	assertHasIndexContaining(t, lines, "idx_journal_lines_company_account_posted_date")

	sequences, err := app.FindCollectionByNameOrId("ll_sequences")
	if err != nil {
		t.Fatal(err)
	}
	scope, ok := sequences.Fields.GetByName("scope").(*core.TextField)
	if !ok || !scope.Required {
		t.Fatal("ll_sequences.scope must be required text")
	}
	assertNumber(t, sequences, "value", 0, maxSafe, true, false)
	assertHasIndexContaining(t, sequences, "idx_ll_sequences_scope")

	results, err := app.FindCollectionByNameOrId("ll_command_results")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"actor_id", "operation", "key", "request_hash"} {
		field, ok := results.Fields.GetByName(name).(*core.TextField)
		if !ok || !field.Required {
			t.Fatalf("ll_command_results.%s must be required text", name)
		}
	}
	if _, ok := results.Fields.GetByName("result").(*core.JSONField); !ok {
		t.Fatal("ll_command_results.result must be JSON")
	}
	assertHasIndexContaining(t, results, "idx_ll_command_results_scope")

	outbox, err := app.FindCollectionByNameOrId("ll_outbox")
	if err != nil {
		t.Fatal(err)
	}
	state, ok := outbox.Fields.GetByName("state").(*core.SelectField)
	if !ok || state.Required || !slices.Equal(state.Values, []string{"pending", "leased", "delivered", "failed", "cancelled"}) {
		t.Fatalf("ll_outbox.state = %#v", outbox.Fields.GetByName("state"))
	}
	if _, ok := outbox.Fields.GetByName("payload").(*core.JSONField); !ok {
		t.Fatal("ll_outbox.payload must be JSON")
	}
	dedupe, ok := outbox.Fields.GetByName("dedupe_key").(*core.TextField)
	if !ok || !dedupe.Required {
		t.Fatal("ll_outbox.dedupe_key must be required")
	}
	assertHasIndexContaining(t, outbox, "idx_ll_outbox_dedupe_key")
}

func assertPhase2AuditSchema(t *testing.T, app *core.BaseApp) {
	t.Helper()

	col, err := app.FindCollectionByNameOrId(audit.CollectionAuditRows)
	if err != nil {
		t.Fatalf("find %s collection: %v", audit.CollectionAuditRows, err)
	}
	if col.ListRule != nil || col.ViewRule != nil || col.CreateRule != nil || col.UpdateRule != nil || col.DeleteRule != nil {
		t.Fatalf("%s must keep all API rules locked", audit.CollectionAuditRows)
	}

	companyRel, ok := col.Fields.GetByName("company").(*core.RelationField)
	if !ok || !companyRel.Required || companyRel.CascadeDelete || companyRel.MaxSelect != 1 {
		t.Fatalf("%s.company = %#v, want required single non-cascading relation", audit.CollectionAuditRows, col.Fields.GetByName("company"))
	}

	assertNumber(t, col, "sequence", 1, float64(audit.MaxSafeInt), true, true)
	assertNumber(t, col, "envelope_version", 1, float64(audit.MaxEnvelopeVersion), true, true)

	for _, name := range []string{"previous_hash", "row_hash"} {
		f, ok := col.Fields.GetByName(name).(*core.TextField)
		if !ok || !f.Required || f.Min != 64 || f.Max != 64 || f.Pattern != `^[0-9a-f]{64}$` {
			t.Fatalf("%s.%s = %#v, want required 64-char hex text", audit.CollectionAuditRows, name, col.Fields.GetByName(name))
		}
	}
	hashInput, ok := col.Fields.GetByName("hash_input").(*core.TextField)
	if !ok || !hashInput.Required || hashInput.Max != audit.MaxHashInputBytes {
		t.Fatalf("%s.hash_input = %#v, want required text max=%d", audit.CollectionAuditRows, col.Fields.GetByName("hash_input"), audit.MaxHashInputBytes)
	}

	assertHasIndexContaining(t, col, audit.IndexCompanySequence)
	assertHasIndexContaining(t, col, audit.IndexCompanyRowHash)

	for _, trig := range []string{audit.TriggerNoUpdate, audit.TriggerNoDelete, audit.TriggerInsertGuard} {
		if !hasSQLiteTrigger(t, app, trig) {
			t.Fatalf("missing SQLite trigger %q on %s", trig, audit.CollectionAuditRows)
		}
	}
}

func hasSQLiteTrigger(t *testing.T, app *core.BaseApp, name string) bool {
	t.Helper()
	var count int
	if err := app.DB().NewQuery(
		"SELECT COUNT(*) FROM sqlite_master WHERE type = 'trigger' AND name = {:name}",
	).Bind(dbx.Params{"name": name}).Row(&count); err != nil {
		t.Fatalf("query sqlite_master for trigger %q: %v", name, err)
	}
	return count == 1
}

func TestPhase2PostingValidationAndLockedAPI(t *testing.T) {
	app := newFreshApp(t)
	runner := core.NewMigrationsRunner(app, core.AppMigrations)
	if _, err := runner.Up(); err != nil {
		t.Fatalf("apply migrations: %v", err)
	}
	if err := app.ReloadCachedCollections(); err != nil {
		t.Fatalf("reload cached collections: %v", err)
	}

	companies, err := app.FindCollectionByNameOrId("companies")
	if err != nil {
		t.Fatal(err)
	}
	company := core.NewRecord(companies)
	company.Set("name", "Posting Co")
	company.Set("slug", "posting-co")
	company.Set("fiscal_year_start_month", 1)
	company.Set("active", true)
	company.Set("lock_date", "2026-11-26")
	company.Set("warn_date", "2026-11-01")
	if err := app.Save(company); err != nil {
		t.Fatalf("save company dates: %v", err)
	}
	company.Set("lock_date", "2026-11-26T00:00:00Z")
	if err := app.Save(company); err == nil {
		t.Fatal("lock_date accepted a timestamp instead of ISO date text")
	}
	company.Set("lock_date", "2026-11-26")

	users, err := app.FindCollectionByNameOrId("users")
	if err != nil {
		t.Fatal(err)
	}
	staff := core.NewRecord(users)
	staff.Set("name", "Poster")
	staff.SetEmail("poster@example.test")
	staff.SetPassword("CorrectHorseBattery9!")
	staff.Set("active", true)
	staff.SetVerified(true)
	if err := app.Save(staff); err != nil {
		t.Fatalf("save staff: %v", err)
	}

	accountsCol, err := app.FindCollectionByNameOrId("accounts")
	if err != nil {
		t.Fatal(err)
	}
	account := core.NewRecord(accountsCol)
	account.Set("public_id", 1)
	account.Set("company", company.Id)
	account.Set("code", "1000")
	account.Set("name", "Bank")
	account.Set("type", "asset")
	account.Set("subtype", "bank")
	account.Set("normal_balance", "debit")
	account.Set("is_active", true)
	if err := app.Save(account); err != nil {
		t.Fatalf("save account: %v", err)
	}
	if !account.GetBool("is_active") {
		t.Fatal("saved account should keep the explicit active flag")
	}
	child := core.NewRecord(accountsCol)
	child.Set("public_id", 2)
	child.Set("company", company.Id)
	child.Set("parent", account.Id)
	child.Set("code", "1100")
	child.Set("name", "Operating")
	child.Set("type", "asset")
	child.Set("subtype", "bank")
	child.Set("normal_balance", "debit")
	child.Set("is_active", true)
	if err := app.Save(child); err != nil {
		t.Fatalf("save child account: %v", err)
	}
	child.Set("normal_balance", "left")
	if err := app.Save(child); err == nil {
		t.Fatal("normal_balance accepted a value outside debit/credit")
	}
	child.Set("normal_balance", "debit")
	child.Set("balance_cents", float64(int64(1)<<53))
	if err := app.Save(child); err == nil {
		t.Fatal("balance_cents accepted a value above 2^53-1")
	}

	journalsCol, err := app.FindCollectionByNameOrId("journal_entries")
	if err != nil {
		t.Fatal(err)
	}
	entry := core.NewRecord(journalsCol)
	entry.Set("public_id", 1)
	entry.Set("company", company.Id)
	entry.Set("entry_no", "JE-1")
	entry.Set("entry_date", "2026-11-26")
	entry.Set("revision", 1)
	entry.Set("posted_by_user", staff.Id)
	entry.Set("posted_at", time.Date(2026, 11, 26, 15, 0, 0, 0, time.UTC))
	if err := app.Save(entry); err != nil {
		t.Fatalf("save journal: %v", err)
	}
	entry.Set("revision", 0)
	if err := app.Save(entry); err == nil {
		t.Fatal("journal revision accepted 0")
	}
	entry.Set("revision", 1)
	reversal := core.NewRecord(journalsCol)
	reversal.Set("public_id", 2)
	reversal.Set("company", company.Id)
	reversal.Set("entry_no", "JE-2")
	reversal.Set("entry_date", "2026-11-26")
	reversal.Set("revision", 1)
	reversal.Set("reverses_entry", entry.Id)
	reversal.Set("voided_by_user", staff.Id)
	reversal.Set("voided_at", time.Date(2026, 11, 26, 16, 0, 0, 0, time.UTC))
	if err := app.Save(reversal); err != nil {
		t.Fatalf("save reversal: %v", err)
	}
	entry.Set("reversed_by_entry", reversal.Id)
	if err := app.Save(entry); err != nil {
		t.Fatalf("link reversed_by_entry: %v", err)
	}
	blankExternal := core.NewRecord(journalsCol)
	blankExternal.Set("public_id", 3)
	blankExternal.Set("company", company.Id)
	blankExternal.Set("entry_no", "JE-3")
	blankExternal.Set("entry_date", "2026-11-26")
	blankExternal.Set("revision", 1)
	if err := app.Save(blankExternal); err != nil {
		t.Fatalf("second blank source_external_id should be allowed: %v", err)
	}
	dupExternal := core.NewRecord(journalsCol)
	dupExternal.Set("public_id", 4)
	dupExternal.Set("company", company.Id)
	dupExternal.Set("entry_no", "JE-4")
	dupExternal.Set("entry_date", "2026-11-26")
	dupExternal.Set("revision", 1)
	dupExternal.Set("source_external_id", "qb-1")
	if err := app.Save(dupExternal); err != nil {
		t.Fatalf("save source fingerprint: %v", err)
	}
	dupExternalAgain := core.NewRecord(journalsCol)
	dupExternalAgain.Set("public_id", 5)
	dupExternalAgain.Set("company", company.Id)
	dupExternalAgain.Set("entry_no", "JE-5")
	dupExternalAgain.Set("entry_date", "2026-11-26")
	dupExternalAgain.Set("revision", 1)
	dupExternalAgain.Set("source_external_id", "qb-1")
	if err := app.Save(dupExternalAgain); err == nil {
		t.Fatal("duplicate source_external_id was accepted")
	}

	linesCol, err := app.FindCollectionByNameOrId("journal_lines")
	if err != nil {
		t.Fatal(err)
	}
	line := core.NewRecord(linesCol)
	line.Set("public_id", 1)
	line.Set("journal_entry", entry.Id)
	line.Set("account", account.Id)
	line.Set("company", company.Id)
	line.Set("debit_cents", 100)
	line.Set("credit_cents", 0)
	line.Set("cleared_at", time.Date(2026, 11, 26, 17, 0, 0, 0, time.UTC))
	if err := app.Save(line); err != nil {
		t.Fatalf("save journal line: %v", err)
	}
	line.Set("debit_cents", -1)
	if err := app.Save(line); err == nil {
		t.Fatal("debit_cents accepted a negative amount")
	}
	line.Set("debit_cents", 1.5)
	if err := app.Save(line); err == nil {
		t.Fatal("debit_cents accepted a fractional amount")
	}

	seqCol, err := app.FindCollectionByNameOrId("ll_sequences")
	if err != nil {
		t.Fatal(err)
	}
	seq := core.NewRecord(seqCol)
	seq.Set("scope", "journal_entries.public_id")
	seq.Set("value", 5)
	if err := app.Save(seq); err != nil {
		t.Fatalf("save sequence: %v", err)
	}
	dupSeq := core.NewRecord(seqCol)
	dupSeq.Set("scope", "journal_entries.public_id")
	dupSeq.Set("value", 5)
	if err := app.Save(dupSeq); err == nil {
		t.Fatal("duplicate sequence scope was accepted")
	}
	seq.Set("value", -1)
	if err := app.Save(seq); err == nil {
		t.Fatal("sequence value accepted a negative integer")
	}

	resultsCol, err := app.FindCollectionByNameOrId("ll_command_results")
	if err != nil {
		t.Fatal(err)
	}
	result := core.NewRecord(resultsCol)
	result.Set("company", company.Id)
	result.Set("actor_id", staff.Id)
	result.Set("operation", "journal.create")
	result.Set("key", "idem-1")
	result.Set("request_hash", "abc123")
	result.Set("result", map[string]any{"ok": true})
	if err := app.Save(result); err != nil {
		t.Fatalf("save command result: %v", err)
	}
	dupResult := core.NewRecord(resultsCol)
	dupResult.Set("company", company.Id)
	dupResult.Set("actor_id", staff.Id)
	dupResult.Set("operation", "journal.create")
	dupResult.Set("key", "idem-1")
	dupResult.Set("request_hash", "different")
	dupResult.Set("result", map[string]any{"ok": false})
	if err := app.Save(dupResult); err == nil {
		t.Fatal("duplicate command result key was accepted")
	}

	outboxCol, err := app.FindCollectionByNameOrId("ll_outbox")
	if err != nil {
		t.Fatal(err)
	}
	outbox := core.NewRecord(outboxCol)
	outbox.Set("company", company.Id)
	outbox.Set("kind", "journal.posted")
	outbox.Set("dedupe_key", "journal:1:posted")
	outbox.Set("payload", map[string]any{"public_id": 1})
	outbox.Set("state", "pending")
	if err := app.Save(outbox); err != nil {
		t.Fatalf("save outbox: %v", err)
	}
	outbox.Set("state", "not-a-state")
	if err := app.Save(outbox); err == nil {
		t.Fatal("outbox state accepted an unknown value")
	}
	dupOutbox := core.NewRecord(outboxCol)
	dupOutbox.Set("company", company.Id)
	dupOutbox.Set("kind", "journal.posted")
	dupOutbox.Set("dedupe_key", "journal:1:posted")
	dupOutbox.Set("payload", map[string]any{"public_id": 1})
	if err := app.Save(dupOutbox); err == nil {
		t.Fatal("duplicate outbox dedupe_key was accepted")
	}

	router, err := apis.NewRouter(app)
	if err != nil {
		t.Fatal(err)
	}
	mux, err := router.BuildMux()
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"accounts", "journal_entries", "journal_lines", "ll_sequences", "ll_command_results", "ll_outbox"} {
		req := httptest.NewRequest(http.MethodGet, "/api/collections/"+name+"/records", nil)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden && rec.Code != http.StatusUnauthorized {
			t.Fatalf("guest list %s status=%d body=%s", name, rec.Code, rec.Body.String())
		}
	}
}

func assertNumber(t *testing.T, col *core.Collection, name string, minValue, maxValue float64, onlyInt, required bool) {
	t.Helper()
	field, ok := col.Fields.GetByName(name).(*core.NumberField)
	if !ok {
		t.Fatalf("%s.%s must be a NumberField", col.Name, name)
	}
	if field.OnlyInt != onlyInt || field.Required != required || field.Min == nil || field.Max == nil || *field.Min != minValue || *field.Max != maxValue {
		t.Fatalf("%s.%s bounds onlyInt=%v required=%v min=%v max=%v, want onlyInt=%v required=%v min=%v max=%v",
			col.Name, name, field.OnlyInt, field.Required, field.Min, field.Max, onlyInt, required, minValue, maxValue)
	}
}

func assertHasIndexContaining(t *testing.T, col *core.Collection, needle string) {
	t.Helper()
	for _, idx := range col.Indexes {
		if strings.Contains(idx, needle) {
			return
		}
	}
	t.Fatalf("collection %q missing index containing %q; indexes=%v", col.Name, needle, col.Indexes)
}
