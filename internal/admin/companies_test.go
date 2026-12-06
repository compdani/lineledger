package admin_test

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/filesystem"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/admin"
	"github.com/compdani/lineledger/internal/apiv1"
	"github.com/compdani/lineledger/internal/audit"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/reporting"
)

type companyJSON struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Slug        string `json:"slug"`
	Owner       string `json:"owner"`
	DeletedAt   string `json:"deleted_at"`
	PayrollFrom string `json:"payroll_admin_enabled_at"`
	PayrollBy   string `json:"payroll_admin_enabled_by"`
}

func TestAdminCompanyLifecycleAndPayrollOverride(t *testing.T) {
	env := newEnv(t)

	// Payroll override persists and is attributed.
	payload := env.expect(http.MethodPost, "/api/lineledger/admin/companies/"+env.company.Id+"/payroll-override",
		`{"enabled":true}`, env.adminTk, http.StatusOK)
	company := decode[companyJSON](t, payload)
	if company.PayrollFrom == "" || company.PayrollBy != env.admin.Email() {
		t.Fatalf("payroll override = %+v", company)
	}
	payload = env.expect(http.MethodPost, "/api/lineledger/admin/companies/"+env.company.Id+"/payroll-override",
		`{"enabled":false}`, env.adminTk, http.StatusOK)
	if decode[companyJSON](t, payload).PayrollFrom != "" {
		t.Fatal("payroll override was not removed")
	}

	// Delete makes a tenant unreachable for its owner/API key/worker while the
	// main company's memberships survive for the restore checks below.
	keyCompany := env.save("companies", map[string]any{
		"name": "Key Co", "slug": "key-co", "active": true, "currency_code": "USD",
		"timezone": "UTC", "fiscal_year_start_month": 1, "setup_completed_at": nowUTC(),
	})
	env.save("company_members", map[string]any{"company": keyCompany.Id, "user": env.owner.Id, "role": string(auth.RoleOwner), "active": true})
	manager, err := env.policy.ResolvePrincipal(env.app, env.owner)
	if err != nil {
		t.Fatal(err)
	}
	_, apiKey, err := apiv1.NewKeys(env.policy).Issue(env.app, manager, "key-co", apiv1.KeyInput{Label: "tenant key", Abilities: []string{"*"}})
	if err != nil {
		t.Fatal(err)
	}
	env.expect(http.MethodPost, "/api/lineledger/admin/companies/"+keyCompany.Id+"/delete", "", env.adminTk, http.StatusOK)
	if _, err := apiv1.NewKeys(env.policy).AuthenticateAPIKey(context.Background(), env.app, apiKey); err == nil {
		t.Fatal("API key still authenticates for a deleted company")
	}
	if _, err := access.NewWorkerPrincipal(env.app, "recurring.generate", "lease-token", keyCompany.Id); err == nil {
		t.Fatal("scheduled worker still authenticates for a deleted company")
	}

	env.expect(http.MethodPost, "/api/lineledger/admin/companies/"+env.company.Id+"/delete", "", env.adminTk, http.StatusOK)
	env.expect(http.MethodGet, "/api/lineledger/companies/acme/dashboard", "", env.ownerTk, http.StatusNotFound)
	if env.count("company_members", "company = '"+env.company.Id+"' AND user = '"+env.owner.Id+"'") != 1 {
		t.Fatal("membership was destroyed by the soft delete")
	}
	if env.count("security_events", "event = 'company_deleted' AND company = '"+env.company.Id+"'") != 1 {
		t.Fatal("delete was not audited")
	}

	// Restore gives access back.
	env.expect(http.MethodPost, "/api/lineledger/admin/companies/"+env.company.Id+"/restore", "", env.adminTk, http.StatusOK)
	env.expect(http.MethodGet, "/api/lineledger/companies/acme/dashboard", "", env.ownerTk, http.StatusOK)

	// Purging a live company is refused; a wrong name is refused.
	env.expect(http.MethodPost, "/api/lineledger/admin/companies/"+env.company.Id+"/purge", `{"name":"Acme Books"}`, env.adminTk, http.StatusForbidden)
	env.expect(http.MethodPost, "/api/lineledger/admin/companies/"+env.company.Id+"/delete", "", env.adminTk, http.StatusOK)
	env.expect(http.MethodPost, "/api/lineledger/admin/companies/"+env.company.Id+"/purge", `{"name":"Wrong"}`, env.adminTk, http.StatusUnprocessableEntity)

	// A company with no immutable accounting chain can be purged; tenant rows go
	// and the audit event keeps the identity after the row is gone.
	env.expect(http.MethodPost, "/api/lineledger/admin/companies/"+env.company.Id+"/purge", `{"name":"Acme Books"}`, env.adminTk, http.StatusOK)
	if env.count("companies", "id = '"+env.company.Id+"'") != 0 {
		t.Fatal("purged company still exists")
	}
	if env.count("company_members", "company = '"+env.company.Id+"'") != 0 {
		t.Fatal("purged company's memberships still exist")
	}
	if env.count("security_events", "event = 'company_purged' AND metadata LIKE '%"+env.company.Id+"%'") != 1 {
		t.Fatal("purge was not audited")
	}

	// The page-only delete/restore/purge routes are site-admin only.
	env.expect(http.MethodPost, "/api/lineledger/admin/companies/"+env.company.Id+"/restore", "", env.ownerTk, http.StatusNotFound)
}

// A purge takes the company's audit chain, sequences and stored files. Another
// company keeps all of its own, and the append-only guard is back afterwards.
func TestAdminCompanyPurgeRemovesEverythingOfOneCompany(t *testing.T) {
	env := newEnv(t)
	seed := func(company *core.Record, key string) string {
		t.Helper()
		if err := env.app.RunInTransaction(func(tx core.App) error {
			return audit.Append(tx, audit.Event{CompanyID: company.Id, ActorCollection: "users", ActorID: env.admin.Id,
				Action: "test.posted", ResourceType: "test", ResourceID: "1", OccurredAt: nowUTC()})
		}); err != nil {
			t.Fatal(err)
		}
		file, err := filesystem.NewFileFromBytes([]byte("%PDF-1.4 "+key), "a.pdf")
		if err != nil {
			t.Fatal(err)
		}
		row := env.save("attachments", map[string]any{"company": company.Id, "attachable_type": "invoice", "attachable_id": 1,
			"file": file, "original_filename": "a.pdf", "mime_type": "application/pdf", "size_bytes": 9})
		env.save("ll_sequences", map[string]any{"scope": "company:" + company.Id + ":invoices", "value": 7})
		env.save("ll_sequences", map[string]any{"scope": "journal:" + company.Id, "value": 7})
		return filepath.Join(env.app.DataDir(), "storage", row.BaseFilesPath(), row.GetString("file"))
	}
	other := env.save("companies", map[string]any{"name": "Other Co", "slug": "other-co", "active": true, "currency_code": "USD",
		"timezone": "UTC", "fiscal_year_start_month": 1, "setup_completed_at": nowUTC()})
	bundle := func(company *core.Record) string {
		t.Helper()
		name := filepath.Join(env.app.DataDir(), "tenant-bundles", "bundle-"+company.Id)
		if err := os.MkdirAll(filepath.Dir(name), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, []byte("zip"), 0o600); err != nil {
			t.Fatal(err)
		}
		env.save("ll_backup_operations", map[string]any{"company": company.Id, "requester": env.owner.Id, "kind": "export", "state": "ready", "archive": filepath.Base(name)})
		return name
	}
	goneBundle, keptBundle := bundle(env.company), bundle(other)
	gone, kept := seed(env.company, "gone"), seed(other, "kept")
	guards := env.count("sqlite_master", "type = 'trigger' AND tbl_name = 'll_audit_rows'")

	purge := "/api/lineledger/admin/companies/" + env.company.Id + "/purge"
	env.expect(http.MethodPost, "/api/lineledger/admin/companies/"+env.company.Id+"/delete", "", env.adminTk, http.StatusOK)
	// A failure anywhere puts everything back, the guard included.
	if _, err := env.app.DB().NewQuery("CREATE TRIGGER stop BEFORE DELETE ON companies BEGIN SELECT RAISE(ABORT, 'stop'); END").Execute(); err != nil {
		t.Fatal(err)
	}
	env.expect(http.MethodPost, purge, `{"name":"Acme Books"}`, env.adminTk, http.StatusInternalServerError)
	if _, err := os.Stat(gone); err != nil || env.count("ll_audit_rows", "company = '"+env.company.Id+"'") != 1 ||
		env.count("security_events", "event = 'company_purged'") != 0 {
		t.Fatalf("a failed purge changed something: %v", err)
	}
	if _, err := env.app.DB().NewQuery("DROP TRIGGER stop").Execute(); err != nil {
		t.Fatal(err)
	}
	if n := env.count("sqlite_master", "type = 'trigger' AND tbl_name = 'll_audit_rows'"); n != guards {
		t.Fatalf("%d audit triggers after a failed purge, want %d", n, guards)
	}

	env.expect(http.MethodPost, purge, `{"name":"Acme Books"}`, env.adminTk, http.StatusOK)
	for _, table := range []string{"ll_audit_rows", "attachments"} {
		if env.count(table, "company = '"+env.company.Id+"'") != 0 || env.count(table, "company = '"+other.Id+"'") != 1 {
			t.Fatalf("%s after the purge", table)
		}
	}
	if env.count("ll_sequences", "scope LIKE '%"+env.company.Id+"%'") != 0 || env.count("ll_sequences", "scope LIKE '%"+other.Id+"%'") != 2 {
		t.Fatal("sequences after the purge")
	}
	if _, err := os.Stat(gone); !os.IsNotExist(err) {
		t.Fatalf("the purged company's file remains: %v", err)
	}
	if _, err := os.Stat(goneBundle); !os.IsNotExist(err) {
		t.Fatalf("the purged company's backup remains: %v", err)
	}
	if _, err := os.Stat(keptBundle); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(kept); err != nil {
		t.Fatal(err)
	}
	if n := env.count("sqlite_master", "type = 'trigger' AND tbl_name = 'll_audit_rows'"); n != guards {
		t.Fatalf("%d audit triggers, want %d", n, guards)
	}
	if _, err := env.app.DB().NewQuery("DELETE FROM ll_audit_rows").Execute(); err == nil {
		t.Fatal("the audit chain can be deleted after a purge")
	}
	if report, err := audit.Verify(env.app, other.Id); err != nil || !report.OK {
		t.Fatalf("other chain = %+v, %v", report, err)
	}
}

// A wipe empties one live company's books and gives it the starting accounts
// of an import, keeping the company, its members and its backups. Only a
// site admin can do it, with the exact name and the confirmation phrase.
func TestAdminCompanyWipeEmptiesTheBooks(t *testing.T) {
	env := newEnv(t)
	other := env.save("companies", map[string]any{"name": "Other Co", "slug": "other-co", "active": true, "currency_code": "USD",
		"timezone": "UTC", "fiscal_year_start_month": 1, "setup_completed_at": nowUTC()})
	seed := func(company *core.Record, key string) string {
		t.Helper()
		if err := env.app.RunInTransaction(func(tx core.App) error {
			return audit.Append(tx, audit.Event{CompanyID: company.Id, ActorCollection: "users", ActorID: env.admin.Id,
				Action: "test.posted", ResourceType: "test", ResourceID: "1", OccurredAt: nowUTC()})
		}); err != nil {
			t.Fatal(err)
		}
		file, err := filesystem.NewFileFromBytes([]byte("%PDF-1.4 "+key), "a.pdf")
		if err != nil {
			t.Fatal(err)
		}
		row := env.save("attachments", map[string]any{"company": company.Id, "attachable_type": "invoice", "attachable_id": 1,
			"file": file, "original_filename": "a.pdf", "mime_type": "application/pdf", "size_bytes": 9})
		env.save("ll_sequences", map[string]any{"scope": "journal:" + company.Id, "value": 7})
		env.save("contacts", map[string]any{"company": company.Id, "display_name": "Customer " + key, "public_id": 900 + int(key[0]), "is_customer": true})
		return filepath.Join(env.app.DataDir(), "storage", row.BaseFilesPath(), row.GetString("file"))
	}
	gone, kept := seed(env.company, "gone"), seed(other, "kept")
	env.save("ll_backup_operations", map[string]any{"company": env.company.Id, "requester": env.owner.Id, "kind": "export", "state": "ready"})
	sales := env.save("accounts", map[string]any{
		"company": env.company.Id, "public_id": 920, "code": "4000", "name": "Sales",
		"type": "income", "subtype": "income", "normal_balance": "credit", "is_active": true,
	})
	fx := env.save("accounts", map[string]any{
		"company": env.company.Id, "public_id": 921, "code": "7100", "name": "Exchange Gain or Loss",
		"type": "expense", "subtype": "expense", "normal_balance": "debit", "is_active": true,
	})
	env.save("company_currencies", map[string]any{"company": env.company.Id, "currency_code": "CAD", "is_active": true, "gain_loss_account": fx.Id})
	env.company.Set("multicurrency_enabled", true)
	env.company.Set("exchange_gain_loss_account", fx.Id)
	env.company.Set("unrealized_gain_loss_account", fx.Id)
	env.company.Set("settings", map[string]any{"invoice_settings": map[string]any{
		"default_sales_account_id": sales.GetInt64("public_id"), "footer_message": "Thank you",
	}})
	otherSales := env.save("accounts", map[string]any{
		"company": other.Id, "public_id": 922, "code": "4000", "name": "Sales",
		"type": "income", "subtype": "income", "normal_balance": "credit", "is_active": true,
	})
	group := env.save("report_groups", map[string]any{
		"user": env.owner.Id, "name": "Combined books", "currency_code": "USD", "companies": []string{env.company.Id, other.Id},
		"settings": reporting.CombinedSettings{Lines: []reporting.CombinedLine{{
			Name: "Sales", Type: "income", Accounts: []reporting.CombinedAccount{
				{Company: env.company.Id, Account: sales.GetInt64("public_id")},
				{Company: other.Id, Account: otherSales.GetInt64("public_id")},
			},
		}}},
	})
	env.company.Set("lock_date", "2025-12-31")
	if err := env.app.Save(env.company); err != nil {
		t.Fatal(err)
	}

	wipe := "/api/lineledger/admin/companies/" + env.company.Id + "/wipe"
	env.expect(http.MethodPost, wipe, `{"name":"Acme Books","confirm":"WIPE"}`, env.ownerTk, http.StatusNotFound)
	env.expect(http.MethodPost, wipe, `{"name":"Wrong","confirm":"WIPE"}`, env.adminTk, http.StatusUnprocessableEntity)
	env.expect(http.MethodPost, wipe, `{"name":"Acme Books","confirm":"wipe"}`, env.adminTk, http.StatusUnprocessableEntity)
	if env.count("contacts", "company = '"+env.company.Id+"'") != 1 {
		t.Fatal("a refused wipe deleted something")
	}

	env.expect(http.MethodPost, wipe, `{"name":"Acme Books","confirm":"WIPE"}`, env.adminTk, http.StatusOK)
	for table, want := range map[string]int{"contacts": 0, "attachments": 0, "company_members": 1, "ll_backup_operations": 1, "companies": 1, "company_currencies": 0} {
		where := "company = '" + env.company.Id + "'"
		if table == "companies" {
			where = "id = '" + env.company.Id + "'"
		}
		if got := env.count(table, where); got < want || (want == 0 && got != 0) {
			t.Fatalf("%s: %d rows after the wipe, want %d", table, got, want)
		}
	}
	if env.count("contacts", "company = '"+other.Id+"'") != 1 || env.count("attachments", "company = '"+other.Id+"'") != 1 {
		t.Fatal("the wipe touched another company")
	}
	if _, err := os.Stat(gone); !os.IsNotExist(err) {
		t.Fatalf("the wiped company's file remains: %v", err)
	}
	if _, err := os.Stat(kept); err != nil {
		t.Fatal(err)
	}
	if env.count("ll_audit_rows", "company = '"+env.company.Id+"' AND action = 'test.posted'") != 0 {
		t.Fatal("the old audit chain remains")
	}
	if env.count("ll_sequences", "scope = 'journal:"+env.company.Id+"'") != 0 || env.count("ll_sequences", "scope = 'journal:"+other.Id+"'") != 1 {
		t.Fatal("sequences after the wipe")
	}
	// The starting accounts of an import, recorded on a fresh chain.
	if n := env.count("accounts", "company = '"+env.company.Id+"' AND is_system = 1"); n == 0 {
		t.Fatal("the wiped company has no required accounts")
	}
	if env.count("accounts", "company = '"+env.company.Id+"' AND name = 'Opening Balance Equity'") != 1 {
		t.Fatal("the wiped company has no Opening Balance Equity")
	}
	if report, err := audit.Verify(env.app, env.company.Id); err != nil || !report.OK {
		t.Fatalf("wiped chain = %+v, %v", report, err)
	}
	if report, err := audit.Verify(env.app, other.Id); err != nil || !report.OK {
		t.Fatalf("other chain = %+v, %v", report, err)
	}
	live, err := env.app.FindRecordById("companies", env.company.Id)
	if err != nil {
		t.Fatal(err)
	}
	if live.GetString("lock_date") != "" || live.GetString("default_cogs_account") == "" {
		t.Fatalf("company after the wipe: lock %q, COGS %q", live.GetString("lock_date"), live.GetString("default_cogs_account"))
	}
	var settings struct {
		Invoice struct {
			DefaultSalesAccount *int64 `json:"default_sales_account_id"`
			FooterMessage       string `json:"footer_message"`
		} `json:"invoice_settings"`
	}
	if err := live.UnmarshalJSONField("settings", &settings); err != nil {
		t.Fatal(err)
	}
	if live.GetBool("multicurrency_enabled") || live.GetString("exchange_gain_loss_account") != "" ||
		live.GetString("unrealized_gain_loss_account") != "" ||
		settings.Invoice.DefaultSalesAccount != nil || settings.Invoice.FooterMessage != "Thank you" {
		t.Fatalf("wiped currency and invoice settings = %v, %s", live.GetBool("multicurrency_enabled"), live.GetString("settings"))
	}
	group, err = env.app.FindRecordById("report_groups", group.Id)
	if err != nil {
		t.Fatal(err)
	}
	var report reporting.CombinedSettings
	if err := group.UnmarshalJSONField("settings", &report); err != nil {
		t.Fatal(err)
	}
	if len(report.Lines) != 1 || len(report.Lines[0].Accounts) != 1 ||
		report.Lines[0].Accounts[0] != (reporting.CombinedAccount{Company: other.Id, Account: otherSales.GetInt64("public_id")}) {
		t.Fatalf("combined report after wiping one company: %+v", report)
	}
	if env.count("security_events", "event = 'company_wiped' AND company = '"+env.company.Id+"'") != 1 {
		t.Fatal("the wipe was not audited")
	}
	env.expect(http.MethodGet, "/api/lineledger/companies/acme/dashboard", "", env.ownerTk, http.StatusOK)

	// A deleted company is not wiped.
	env.expect(http.MethodPost, "/api/lineledger/admin/companies/"+env.company.Id+"/delete", "", env.adminTk, http.StatusOK)
	env.expect(http.MethodPost, wipe, `{"name":"Acme Books","confirm":"WIPE"}`, env.adminTk, http.StatusForbidden)

	// The company now points at its default accounts, which point back at
	// the company. The permanent delete must not go round that loop.
	env.expect(http.MethodPost, "/api/lineledger/admin/companies/"+env.company.Id+"/purge", `{"name":"Acme Books"}`, env.adminTk, http.StatusOK)
	if env.count("companies", "id = '"+env.company.Id+"'") != 0 || env.count("accounts", "company = '"+env.company.Id+"'") != 0 {
		t.Fatal("the purge left the company or its accounts")
	}
}

func TestAdminCompanyPurgeRetriesFileCleanup(t *testing.T) {
	env := newEnv(t)
	file, err := filesystem.NewFileFromBytes([]byte("%PDF-1.4"), "a.pdf")
	if err != nil {
		t.Fatal(err)
	}
	row := env.save("attachments", map[string]any{"company": env.company.Id, "attachable_type": "invoice", "attachable_id": 1,
		"file": file, "original_filename": "a.pdf", "mime_type": "application/pdf", "size_bytes": 8})
	path := filepath.Join(env.app.DataDir(), "storage", row.BaseFilesPath(), row.GetString("file"))
	// A nonempty directory at the stored key causes a real filesystem failure.
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	blocker := filepath.Join(path, "blocker")
	if err := os.WriteFile(blocker, []byte("blocked"), 0600); err != nil {
		t.Fatal(err)
	}
	base := "/api/lineledger/admin/companies/" + env.company.Id
	env.expect(http.MethodPost, base+"/delete", "", env.adminTk, http.StatusOK)
	response := decode[struct {
		Purged         bool `json:"purged"`
		CleanupPending bool `json:"file_cleanup_pending"`
	}](t, env.expect(http.MethodPost, base+"/purge", `{"name":"Acme Books"}`, env.adminTk, http.StatusOK))
	if !response.Purged || !response.CleanupPending || env.count("ll_company_file_cleanup", "1=1") != 1 {
		t.Fatalf("purge did not retain pending cleanup: %+v", response)
	}
	if err := os.Remove(blocker); err != nil {
		t.Fatal(err)
	}
	if err := admin.New(env.app, env.policy, admin.Settings{}).RegisterCompanyFileCleanup(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) || env.count("ll_company_file_cleanup", "1=1") != 0 {
		t.Fatalf("purged file not cleared after retry: %v", err)
	}
}

func TestAdminDirectorySearchesLegalCompanyNames(t *testing.T) {
	env := newEnv(t)
	env.company.Set("legal_name", "A Legal Name Only")
	if err := env.app.Save(env.company); err != nil {
		t.Fatal(err)
	}
	path := "/api/lineledger/admin/companies?q=Legal%20Name%20Only"
	status, body := env.do(http.MethodGet, path, "", env.adminTk)
	if status != http.StatusOK || !strings.Contains(string(body), env.company.Id) {
		t.Fatalf("search did not find legal name: %d %s", status, body)
	}
	env.expect(http.MethodGet, path, "", env.ownerTk, http.StatusNotFound)
}
