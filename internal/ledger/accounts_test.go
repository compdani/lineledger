package ledger_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	_ "ganigeorgiev.com/pocketbase/pocketbase/migrations"

	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/ledger"
	_ "github.com/compdani/lineledger/migrations"
)

func TestSaveAccount(t *testing.T) {
	env := newAccountEnv(t)
	svc := ledger.NewService(env.app, env.access)
	ctx := context.Background()

	created, err := svc.SaveAccount(ctx, env.actor, env.company.Id, ledger.AccountInput{
		Code:        "1000",
		Name:        "Operating Bank",
		Subtype:     "bank",
		Description: "Main chequing",
		Active:      true,
	})
	if err != nil {
		t.Fatalf("create account: %v", err)
	}
	if created.ID != 1 || created.ParentID != 0 || created.Type != "asset" || created.Subtype != "bank" ||
		created.NormalBalance != "debit" || !created.Active || created.System || created.BalanceCents != 0 || created.Updated == "" {
		t.Fatalf("create result = %+v", created)
	}
	env.assertAudit(t, "account.created", created.ID, `"code":"1000"`)

	second, err := svc.SaveAccount(ctx, env.actor, env.company.Id, ledger.AccountInput{
		Code:    "4000",
		Name:    "Sales",
		Subtype: "income",
		Active:  true,
	})
	if err != nil {
		t.Fatalf("create second account: %v", err)
	}
	if second.ID != 2 || second.Type != "income" || second.NormalBalance != "credit" {
		t.Fatalf("second account = %+v", second)
	}

	if _, err := svc.SaveAccount(ctx, env.actor, env.company.Id, ledger.AccountInput{
		Code: "1000", Name: "Duplicate", Subtype: "bank", Active: true,
	}); !errors.Is(err, ledger.ErrAccountConflict) {
		t.Fatalf("duplicate code err = %v", err)
	}
	third, err := svc.SaveAccount(ctx, env.actor, env.company.Id, ledger.AccountInput{
		Code: "1100", Name: "Payroll Bank", Subtype: "bank", Active: true,
	})
	if err != nil {
		t.Fatalf("create after rolled-back duplicate: %v", err)
	}
	if third.ID != 3 {
		t.Fatalf("public id after rolled-back duplicate = %d, want 3", third.ID)
	}

	renamed, err := svc.SaveAccount(ctx, env.actor, env.company.Id, ledger.AccountInput{
		ID:              created.ID,
		ExpectedUpdated: created.Updated,
		Code:            "1000",
		Name:            "Operating Account",
		Subtype:         "bank",
		Description:     "Main chequing",
		Active:          true,
	})
	if err != nil {
		t.Fatalf("rename: %v", err)
	}
	if renamed.Name != "Operating Account" || renamed.Updated == created.Updated || renamed.BalanceCents != 0 || renamed.System {
		t.Fatalf("rename result = %+v", renamed)
	}

	unchanged, err := svc.SaveAccount(ctx, env.actor, env.company.Id, ledger.AccountInput{
		ID:              created.ID,
		ExpectedUpdated: "1999-01-01 00:00:00.000Z",
		Code:            "1000",
		Name:            "Operating Account",
		Subtype:         "bank",
		Description:     "Main chequing",
		Active:          true,
	})
	if err != nil {
		t.Fatalf("unchanged stale update: %v", err)
	}
	if unchanged.Updated != renamed.Updated {
		t.Fatalf("unchanged stale update rewrote timestamp %q -> %q", renamed.Updated, unchanged.Updated)
	}
	if got := env.auditCount(t, "account.updated"); got != 1 {
		t.Fatalf("account.updated audit rows = %d, want 1", got)
	}

	if _, err := svc.SaveAccount(ctx, env.actor, env.company.Id, ledger.AccountInput{
		ID:              created.ID,
		ExpectedUpdated: "1999-01-01 00:00:00.000Z",
		Code:            "1000",
		Name:            "Stale Name",
		Subtype:         "bank",
		Active:          true,
	}); !errors.Is(err, ledger.ErrAccountConflict) {
		t.Fatalf("stale update err = %v", err)
	}
	if env.accountByPublicID(t, env.company.Id, created.ID).GetString("name") != "Operating Account" {
		t.Fatal("stale update changed the stored name")
	}

	child, err := svc.SaveAccount(ctx, env.actor, env.company.Id, ledger.AccountInput{
		Code: "1010", Name: "Register Float", Subtype: "bank", ParentID: created.ID, Active: true,
	})
	if err != nil {
		t.Fatalf("create child: %v", err)
	}
	if child.ID != 4 || child.ParentID != created.ID || child.Type != "asset" {
		t.Fatalf("child = %+v", child)
	}
	if _, err := svc.SaveAccount(ctx, env.actor, env.company.Id, ledger.AccountInput{
		ID: created.ID, ExpectedUpdated: renamed.Updated,
		Code: "1000", Name: "Operating Account", Subtype: "current_liability", Active: true,
	}); !errors.Is(err, ledger.ErrInvalidAccount) {
		t.Fatalf("retyping a parent to a different type: %v", err)
	}
	otherParent, err := svc.SaveAccount(ctx, env.actor, env.company.Id, ledger.AccountInput{
		Code: "1020", Name: "Savings", Subtype: "bank", Active: true,
	})
	if err != nil {
		t.Fatalf("create other parent: %v", err)
	}
	moved, err := svc.SaveAccount(ctx, env.actor, env.company.Id, ledger.AccountInput{
		ID: child.ID, ExpectedUpdated: child.Updated, Code: "1010", Name: "Register Float",
		Subtype: "bank", ParentID: otherParent.ID, Active: true,
	})
	if err != nil {
		t.Fatalf("reparent: %v", err)
	}
	if moved.ParentID != otherParent.ID {
		t.Fatalf("reparent parent = %d, want %d", moved.ParentID, otherParent.ID)
	}
	cleared, err := svc.SaveAccount(ctx, env.actor, env.company.Id, ledger.AccountInput{
		ID: child.ID, ExpectedUpdated: moved.Updated, Code: "1010", Name: "Register Float",
		Subtype: "bank", ParentID: 0, Active: true,
	})
	if err != nil || cleared.ParentID != 0 {
		t.Fatalf("clear parent = %+v err=%v", cleared, err)
	}

	if _, err := svc.SaveAccount(ctx, env.actor, env.company.Id, ledger.AccountInput{
		ID: second.ID, ExpectedUpdated: second.Updated, Code: "4000", Name: "Sales",
		Subtype: "income", ParentID: created.ID, Active: true,
	}); !errors.Is(err, ledger.ErrInvalidAccount) {
		t.Fatalf("cross-type parent err = %v", err)
	}
	if env.accountByPublicID(t, env.company.Id, second.ID).GetString("parent") != "" {
		t.Fatal("rejected parent was stored")
	}

	if _, err := svc.SaveAccount(ctx, env.actor, env.company.Id, ledger.AccountInput{
		ID: created.ID, ExpectedUpdated: renamed.Updated, Code: "1000", Name: "Operating Account",
		Subtype: "bank", ParentID: created.ID, Active: true,
	}); !errors.Is(err, ledger.ErrInvalidAccount) {
		t.Fatalf("self-parent err = %v", err)
	}

	// 1000 -> 1010 -> 1020, then point 1000 at 1020.
	if _, err := svc.SaveAccount(ctx, env.actor, env.company.Id, ledger.AccountInput{
		ID: child.ID, ExpectedUpdated: cleared.Updated, Code: "1010", Name: "Register Float",
		Subtype: "bank", ParentID: created.ID, Active: true,
	}); err != nil {
		t.Fatalf("relink child: %v", err)
	}
	nested, err := svc.SaveAccount(ctx, env.actor, env.company.Id, ledger.AccountInput{
		ID: otherParent.ID, ExpectedUpdated: otherParent.Updated, Code: "1020", Name: "Savings",
		Subtype: "bank", ParentID: child.ID, Active: true,
	})
	if err != nil {
		t.Fatalf("nest savings: %v", err)
	}
	freshRoot := env.accountByPublicID(t, env.company.Id, created.ID)
	if _, err := svc.SaveAccount(ctx, env.actor, env.company.Id, ledger.AccountInput{
		ID: created.ID, ExpectedUpdated: freshRoot.GetDateTime("updated").String(),
		Code: "1000", Name: "Operating Account", Subtype: "bank", ParentID: nested.ID, Active: true,
	}); !errors.Is(err, ledger.ErrInvalidAccount) {
		t.Fatalf("cycle err = %v", err)
	}
	if env.accountByPublicID(t, env.company.Id, created.ID).GetString("parent") != "" {
		t.Fatal("cycle update stored a parent")
	}

	retyped, err := svc.SaveAccount(ctx, env.actor, env.company.Id, ledger.AccountInput{
		ID: third.ID, ExpectedUpdated: third.Updated, Code: "1100", Name: "Payroll Fees",
		Subtype: "expense", Active: true,
	})
	if err != nil {
		t.Fatalf("retype unused account: %v", err)
	}
	if retyped.Type != "expense" || retyped.NormalBalance != "debit" || retyped.Subtype != "expense" {
		t.Fatalf("retype result = %+v", retyped)
	}

	env.addJournalLine(t, env.company, env.accountByPublicID(t, env.company.Id, retyped.ID))
	if _, err := svc.SaveAccount(ctx, env.actor, env.company.Id, ledger.AccountInput{
		ID: retyped.ID, ExpectedUpdated: retyped.Updated, Code: "1100", Name: "Payroll Fees",
		Subtype: "income", Active: true,
	}); !errors.Is(err, ledger.ErrInvalidAccount) {
		t.Fatalf("retype with journal line err = %v", err)
	}
	kept, err := svc.SaveAccount(ctx, env.actor, env.company.Id, ledger.AccountInput{
		ID: retyped.ID, ExpectedUpdated: retyped.Updated, Code: "1100", Name: "Payroll Expense",
		Subtype: "expense", Active: false,
	})
	if err != nil {
		t.Fatalf("rename transacted account: %v", err)
	}
	if kept.Name != "Payroll Expense" || kept.Type != "expense" || kept.Active {
		t.Fatalf("transacted rename = %+v", kept)
	}

	systemRec := env.insertAccount(t, env.company, 800001, "1200", "Undeposited Funds", "asset", "undeposited_funds", "debit", true)
	systemRec.Set("balance_cents", 4242)
	systemRec.Set("currency_code", "USD")
	systemRec.Set("use_for_expenses", true)
	env.save(systemRec, "system account caches")
	systemRec = env.accountByPublicID(t, env.company.Id, 800001)
	if _, err := svc.SaveAccount(ctx, env.actor, env.company.Id, ledger.AccountInput{
		ID: 800001, ExpectedUpdated: systemRec.GetDateTime("updated").String(),
		Code: "1200", Name: "Undeposited Funds", Subtype: "bank", Active: true,
	}); !errors.Is(err, ledger.ErrInvalidAccount) {
		t.Fatalf("system subtype change err = %v", err)
	}
	systemSaved, err := svc.SaveAccount(ctx, env.actor, env.company.Id, ledger.AccountInput{
		ID: 800001, ExpectedUpdated: systemRec.GetDateTime("updated").String(),
		Code: "1210", Name: "Funds Clearing", Subtype: "undeposited_funds", Description: "Control", Active: true,
	})
	if err != nil {
		t.Fatalf("edit system account: %v", err)
	}
	if !systemSaved.System || systemSaved.BalanceCents != 4242 || systemSaved.Subtype != "undeposited_funds" || systemSaved.Code != "1210" {
		t.Fatalf("system edit = %+v", systemSaved)
	}
	reloaded := env.accountByPublicID(t, env.company.Id, 800001)
	if reloaded.GetString("currency_code") != "USD" || !reloaded.GetBool("use_for_expenses") || !reloaded.GetBool("is_system") {
		t.Fatalf("system save rewrote preserved fields currency=%q expenses=%v system=%v balance=%v",
			reloaded.GetString("currency_code"), reloaded.GetBool("use_for_expenses"), reloaded.GetBool("is_system"), reloaded.GetInt("balance_cents"))
	}

	foreignParent, err := svc.SaveAccount(ctx, env.otherActor, env.other.Id, ledger.AccountInput{
		Code: "1000", Name: "Other Bank", Subtype: "bank", Active: true,
	})
	if err != nil {
		t.Fatalf("create other tenant account: %v", err)
	}
	if _, err := svc.SaveAccount(ctx, env.actor, env.company.Id, ledger.AccountInput{
		Code: "1300", Name: "Cross Parent", Subtype: "bank", ParentID: foreignParent.ID, Active: true,
	}); !errors.Is(err, ledger.ErrInvalidAccount) {
		t.Fatalf("cross-tenant parent err = %v", err)
	}
	if _, err := svc.SaveAccount(ctx, env.actor, env.company.Id, ledger.AccountInput{
		ID: foreignParent.ID, ExpectedUpdated: foreignParent.Updated,
		Code: "1000", Name: "Stolen", Subtype: "bank", Active: true,
	}); !errors.Is(err, ledger.ErrAccountNotFound) {
		t.Fatalf("cross-tenant update err = %v", err)
	}
	if env.accountByPublicID(t, env.other.Id, foreignParent.ID).GetString("name") != "Other Bank" {
		t.Fatal("cross-tenant update changed the other company")
	}
	if _, err := svc.SaveAccount(ctx, env.actor, env.other.Id, ledger.AccountInput{
		Code: "2000", Name: "Should Fail", Subtype: "bank", Active: true,
	}); !errors.Is(err, access.ErrAccessDenied) {
		t.Fatalf("non-member company err = %v", err)
	}
	if _, err := svc.SaveAccount(ctx, env.salesActor, env.company.Id, ledger.AccountInput{
		Code: "2100", Name: "No Section", Subtype: "bank", Active: true,
	}); !errors.Is(err, access.ErrSectionForbidden) {
		t.Fatalf("sales section err = %v", err)
	}
	if _, err := svc.SaveAccount(ctx, env.setupActor, env.setupCompany.Id, ledger.AccountInput{
		Code: "2100", Name: "During Setup", Subtype: "bank", Active: true,
	}); !errors.Is(err, access.ErrCompanySetupIncomplete) {
		t.Fatalf("incomplete setup err = %v", err)
	}
}

type accountEnv struct {
	t            *testing.T
	app          core.App
	access       *access.Access
	company      *core.Record
	other        *core.Record
	setupCompany *core.Record
	actor        *access.Principal
	otherActor   *access.Principal
	salesActor   *access.Principal
	setupActor   *access.Principal
}

func newAccountEnv(t *testing.T) *accountEnv {
	t.Helper()
	app := core.NewBaseApp(core.BaseAppConfig{DataDir: migratedTemplate(t)})
	if err := app.Bootstrap(); err != nil {
		t.Fatalf("bootstrap: %v", err)
	}
	t.Cleanup(func() { _ = app.ClearBootstrap() })
	if err := app.RunAppMigrations(); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if err := app.ReloadCachedCollections(); err != nil {
		t.Fatalf("reload collections: %v", err)
	}
	app.Settings().Logs.MaxDays = 0

	env := &accountEnv{t: t, app: app, access: access.New()}
	owner := env.createStaff("accounts.owner@example.test")
	env.acceptLegal(owner)
	env.company = env.createCompany("Accounts Alpha Ltd", "accounts-alpha", true)
	env.addMembership(env.company, owner, auth.RoleOwner, nil)
	env.actor = env.principal(owner, env.company)

	otherStaff := env.createStaff("accounts.other@example.test")
	env.acceptLegal(otherStaff)
	env.other = env.createCompany("Accounts Beta Ltd", "accounts-beta", true)
	env.addMembership(env.other, otherStaff, auth.RoleOwner, nil)
	env.otherActor = env.principal(otherStaff, env.other)

	sales := env.createStaff("accounts.sales@example.test")
	env.acceptLegal(sales)
	env.addMembership(env.company, sales, auth.RoleCustom, []auth.Section{auth.SectionCustomers})
	env.salesActor = env.principal(sales, env.company)

	setupStaff := env.createStaff("accounts.setup@example.test")
	env.acceptLegal(setupStaff)
	env.setupCompany = env.createCompany("Accounts Setup Ltd", "accounts-setup", false)
	env.addMembership(env.setupCompany, setupStaff, auth.RoleOwner, nil)
	env.setupActor = env.principal(setupStaff, env.setupCompany)
	return env
}

func (e *accountEnv) collection(name string) *core.Collection {
	e.t.Helper()
	col, err := e.app.FindCachedCollectionByNameOrId(name)
	if err != nil || col == nil {
		e.t.Fatalf("collection %s: %v", name, err)
	}
	return col
}

func (e *accountEnv) save(record *core.Record, label string) {
	e.t.Helper()
	if err := e.app.Save(record); err != nil {
		e.t.Fatalf("save %s: %v", label, err)
	}
}

func (e *accountEnv) createStaff(email string) *core.Record {
	e.t.Helper()
	record := core.NewRecord(e.collection(auth.CollectionUsers))
	record.Set("name", "Accounts Staff")
	record.SetEmail(email)
	record.SetPassword("CorrectHorseBattery9!")
	record.Set("active", true)
	record.Set("site_admin", false)
	record.Set("locale", "en")
	record.SetVerified(true)
	e.save(record, email)
	return record
}

func (e *accountEnv) acceptLegal(staff *core.Record) {
	e.t.Helper()
	for _, document := range []struct{ key, version string }{
		{key: "terms", version: access.DefaultLegalTermsVersion},
		{key: "privacy", version: access.DefaultLegalPrivacyVersion},
	} {
		record := core.NewRecord(e.collection(auth.CollectionLegalAcceptances))
		record.Set("user", staff.Id)
		record.Set("document_key", document.key)
		record.Set("version", document.version)
		record.Set("accepted_at", time.Now().UTC())
		e.save(record, "legal "+document.key)
	}
}

func (e *accountEnv) createCompany(name, slug string, setup bool) *core.Record {
	e.t.Helper()
	record := core.NewRecord(e.collection(auth.CollectionCompanies))
	record.Set("name", name)
	record.Set("slug", slug)
	record.Set("active", true)
	record.Set("currency_code", "CAD")
	record.Set("locale", "en")
	record.Set("organization_type", "for_profit")
	record.Set("fiscal_year_start_month", 1)
	record.Set("timezone", "America/Toronto")
	record.Set("features_payroll", true)
	if setup {
		record.Set("setup_completed_at", time.Now().UTC())
	}
	e.save(record, slug)
	return record
}

func (e *accountEnv) addMembership(company, staff *core.Record, role auth.CompanyRole, sections []auth.Section) {
	e.t.Helper()
	record := core.NewRecord(e.collection(auth.CollectionCompanyMembers))
	record.Set("company", company.Id)
	record.Set("user", staff.Id)
	record.Set("role", string(role))
	if sections == nil {
		sections = []auth.Section{}
	}
	record.Set("sections", sections)
	record.Set("active", true)
	e.save(record, "membership "+string(role))
}

func (e *accountEnv) principal(staff, company *core.Record) *access.Principal {
	e.t.Helper()
	base, err := e.access.ResolvePrincipal(e.app, staff)
	if err != nil {
		e.t.Fatalf("resolve principal: %v", err)
	}
	opts := access.CompanyAuthOptions{}
	if company.GetDateTime("setup_completed_at").IsZero() {
		opts.AllowIncompleteSetup = true
	}
	tenant, err := e.access.AuthorizeCompanyByID(e.app, base, company.Id, opts)
	if err != nil {
		e.t.Fatalf("authorize %s: %v", company.GetString("slug"), err)
	}
	return tenant.Principal
}

func (e *accountEnv) insertAccount(t *testing.T, company *core.Record, publicID int64, code, name, accountType, subtype, normal string, system bool) *core.Record {
	t.Helper()
	record := core.NewRecord(e.collection(ledger.CollectionAccounts))
	record.Set("public_id", publicID)
	record.Set("company", company.Id)
	record.Set("code", code)
	record.Set("name", name)
	record.Set("type", accountType)
	record.Set("subtype", subtype)
	record.Set("normal_balance", normal)
	record.Set("is_active", true)
	record.Set("is_system", system)
	record.Set("balance_cents", 0)
	e.save(record, code)
	return record
}

func (e *accountEnv) addJournalLine(t *testing.T, company, account *core.Record) {
	t.Helper()
	entry := core.NewRecord(e.collection(ledger.CollectionJournalEntries))
	entry.Set("public_id", int64(910001))
	entry.Set("company", company.Id)
	entry.Set("entry_no", "JE-ACCOUNT-LOCK")
	entry.Set("entry_date", "2026-06-01")
	entry.Set("revision", 1)
	e.save(entry, "draft journal")

	line := core.NewRecord(e.collection(ledger.CollectionJournalLines))
	line.Set("public_id", int64(910001))
	line.Set("journal_entry", entry.Id)
	line.Set("account", account.Id)
	line.Set("company", company.Id)
	line.Set("debit_cents", 100)
	line.Set("credit_cents", 0)
	line.Set("line_order", 0)
	line.Set("is_posted", false)
	e.save(line, "draft journal line")
}

func (e *accountEnv) accountByPublicID(t *testing.T, companyID string, publicID int64) *core.Record {
	t.Helper()
	record, err := e.app.FindFirstRecordByFilter(
		ledger.CollectionAccounts,
		"company = {:company} && public_id = {:public_id}",
		dbx.Params{"company": companyID, "public_id": publicID},
	)
	if err != nil {
		t.Fatalf("find account %d: %v", publicID, err)
	}
	return record
}

func (e *accountEnv) auditCount(t *testing.T, action string) int {
	t.Helper()
	rows, err := e.app.FindRecordsByFilter(
		ledger.CollectionAuditRows,
		"action = {:action} && resource_type = 'account'",
		"",
		0,
		0,
		dbx.Params{"action": action},
	)
	if err != nil {
		t.Fatalf("list audit rows: %v", err)
	}
	return len(rows)
}

func (e *accountEnv) assertAudit(t *testing.T, action string, publicID int64, payloadSnippet string) {
	t.Helper()
	account := e.accountByPublicID(t, e.company.Id, publicID)
	rows, err := e.app.FindRecordsByFilter(
		ledger.CollectionAuditRows,
		"action = {:action} && resource_type = {:resource} && resource_id = {:id}",
		"",
		0,
		0,
		dbx.Params{"action": action, "resource": "account", "id": account.Id},
	)
	if err != nil {
		t.Fatalf("find audit %s: %v", action, err)
	}
	if len(rows) != 1 {
		t.Fatalf("audit %s rows = %d, want 1", action, len(rows))
	}
	raw, err := json.Marshal(rows[0].Get("payload"))
	if err != nil {
		t.Fatalf("marshal audit payload: %v", err)
	}
	if !strings.Contains(string(raw), payloadSnippet) {
		t.Fatalf("audit payload %s missing %s", raw, payloadSnippet)
	}
}
