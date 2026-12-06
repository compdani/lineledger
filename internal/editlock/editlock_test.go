package editlock_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/apis"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	_ "ganigeorgiev.com/pocketbase/pocketbase/migrations"

	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/editlock"
	"github.com/compdani/lineledger/internal/pbtest"
	_ "github.com/compdani/lineledger/migrations"
)

const staffPass = "CorrectHorseBattery9!"

type env struct {
	t          *testing.T
	app        *core.BaseApp
	mgr        *editlock.Manager
	mux        http.Handler
	now        time.Time
	company    *core.Record
	other      *core.Record
	owner      *core.Record
	admin      *core.Record
	jane       *core.Record
	bob        *core.Record
	outsider   *core.Record
	janeMember *core.Record
	ownerTok   string
	adminTok   string
	janeTok    string
	bobTok     string
	outTok     string
	account    *core.Record
	journal    *core.Record
	foreign    *core.Record
}

func newEnv(t *testing.T) *env {
	t.Helper()
	app := core.NewBaseApp(core.BaseAppConfig{DataDir: pbtest.Dir(t)})
	if err := app.Bootstrap(); err != nil {
		t.Fatalf("bootstrap: %v", err)
	}
	if err := app.RunAppMigrations(); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if err := app.ReloadCachedCollections(); err != nil {
		t.Fatalf("reload collections: %v", err)
	}
	app.Settings().Logs.MaxDays = 0
	t.Cleanup(func() { _ = app.ClearBootstrap() })

	e := &env{t: t, app: app, now: time.Date(2026, 11, 27, 15, 0, 0, 0, time.UTC)}
	cfg := editlock.Config{
		Enabled:    true,
		TTL:        120 * time.Second,
		Heartbeat:  30 * time.Second,
		Idle:       15 * time.Minute,
		PruneAfter: 7 * 24 * time.Hour,
	}
	e.mgr = editlock.New(access.New(), &cfg)
	e.mgr.SetClock(func() time.Time { return e.now })

	auth.Register(app)
	app.OnServe().BindFunc(func(se *core.ServeEvent) error {
		editlock.Mount(se.Router, e.mgr)
		se.Router.POST("/api/lineledger/edit-lock-probe", e.probe)
		return se.Next()
	})
	router, err := apis.NewRouter(app)
	if err != nil {
		t.Fatalf("router: %v", err)
	}
	serveEvent := new(core.ServeEvent)
	serveEvent.App = app
	serveEvent.Router = router
	app.OnServe().Unbind("__pbCronStart__")
	if err := app.OnServe().Trigger(serveEvent, func(se *core.ServeEvent) error { return se.Next() }); err != nil {
		t.Fatalf("serve: %v", err)
	}
	mux, err := router.BuildMux()
	if err != nil {
		t.Fatalf("mux: %v", err)
	}
	e.mux = mux

	e.company = e.createCompany("Acme", "acme")
	e.other = e.createCompany("Other", "other")
	e.owner = e.createStaff("Olivia Owner", "olivia@example.com")
	e.admin = e.createStaff("Adam Admin", "adam@example.com")
	e.jane = e.createStaff("Quinlan Holder", "quinlan@example.com")
	e.bob = e.createStaff("Bob Bookkeeper", "bob@example.com")
	e.outsider = e.createStaff("Uma Outsider", "uma@example.com")
	e.member(e.company.Id, e.owner.Id, auth.RoleOwner)
	e.member(e.company.Id, e.admin.Id, auth.RoleAdmin)
	e.janeMember = e.member(e.company.Id, e.jane.Id, auth.RoleAccountant)
	e.member(e.company.Id, e.bob.Id, auth.RoleAccountant)
	e.member(e.other.Id, e.outsider.Id, auth.RoleOwner)
	e.ownerTok = e.token(e.owner)
	e.adminTok = e.token(e.admin)
	e.janeTok = e.token(e.jane)
	e.bobTok = e.token(e.bob)
	e.outTok = e.token(e.outsider)
	e.account = e.createAccount(e.company.Id, 1, "1000")
	e.journal = e.createJournal(e.company.Id, 2, "JE-1")
	e.foreign = e.createAccount(e.other.Id, 3, "1000")
	return e
}

func (e *env) probe(re *core.RequestEvent) error {
	resource := re.Request.URL.Query().Get("resource")
	if resource == "" {
		resource = editlock.ResourceAccounts
	}
	recordID := e.account.Id
	if resource == editlock.ResourceJournalEntries {
		recordID = e.journal.Id
	}
	called := false
	err := re.App.RunInTransaction(func(tx core.App) error {
		return e.mgr.GuardMachineWrite(tx, e.company.Id, resource, recordID, func() error {
			called = true
			return nil
		})
	})
	var locked *editlock.Locked
	if errors.As(err, &locked) {
		return editlock.WriteAPILocked(re, locked)
	}
	if err != nil {
		return re.JSON(http.StatusInternalServerError, map[string]string{"message": err.Error()})
	}
	if called {
		re.Response.Header().Set("X-Write", "1")
	}
	return re.NoContent(http.StatusNoContent)
}

func (e *env) createCompany(name, slug string) *core.Record {
	e.t.Helper()
	col, err := e.app.FindCollectionByNameOrId(auth.CollectionCompanies)
	if err != nil {
		e.t.Fatal(err)
	}
	rec := core.NewRecord(col)
	rec.Set("name", name)
	rec.Set("slug", slug)
	rec.Set("fiscal_year_start_month", 1)
	rec.Set("active", true)
	rec.Set("currency_code", "CAD")
	rec.Set("locale", "en")
	rec.Set("organization_type", "for_profit")
	rec.Set("setup_completed_at", e.now)
	if err := e.app.Save(rec); err != nil {
		e.t.Fatalf("company %s: %v", slug, err)
	}
	return rec
}

func (e *env) createStaff(name, email string) *core.Record {
	e.t.Helper()
	col, err := e.app.FindCollectionByNameOrId(auth.CollectionUsers)
	if err != nil {
		e.t.Fatal(err)
	}
	rec := core.NewRecord(col)
	rec.Set("name", name)
	rec.SetEmail(email)
	rec.SetPassword(staffPass)
	rec.Set("active", true)
	rec.SetVerified(true)
	if err := e.app.Save(rec); err != nil {
		e.t.Fatalf("staff %s: %v", email, err)
	}
	e.acceptLegal(rec.Id)
	return rec
}

func (e *env) acceptLegal(userID string) {
	e.t.Helper()
	col, err := e.app.FindCollectionByNameOrId(auth.CollectionLegalAcceptances)
	if err != nil {
		e.t.Fatal(err)
	}
	for _, doc := range []struct{ key, version string }{
		{"terms", access.DefaultLegalTermsVersion},
		{"privacy", access.DefaultLegalPrivacyVersion},
	} {
		rec := core.NewRecord(col)
		rec.Set("user", userID)
		rec.Set("document_key", doc.key)
		rec.Set("version", doc.version)
		rec.Set("accepted_at", e.now)
		if err := e.app.Save(rec); err != nil {
			e.t.Fatalf("legal %s: %v", doc.key, err)
		}
	}
}

func (e *env) member(companyID, userID string, role auth.CompanyRole) *core.Record {
	e.t.Helper()
	col, err := e.app.FindCollectionByNameOrId(auth.CollectionCompanyMembers)
	if err != nil {
		e.t.Fatal(err)
	}
	rec := core.NewRecord(col)
	rec.Set("company", companyID)
	rec.Set("user", userID)
	rec.Set("role", string(role))
	rec.Set("active", true)
	if err := e.app.Save(rec); err != nil {
		e.t.Fatalf("member: %v", err)
	}
	return rec
}

func (e *env) token(user *core.Record) string {
	e.t.Helper()
	fresh, err := e.app.FindRecordById(auth.CollectionUsers, user.Id)
	if err != nil {
		e.t.Fatal(err)
	}
	tok, err := fresh.NewAuthToken()
	if err != nil {
		e.t.Fatal(err)
	}
	return tok
}

func (e *env) createAccount(companyID string, publicID int, code string) *core.Record {
	e.t.Helper()
	col, err := e.app.FindCollectionByNameOrId("accounts")
	if err != nil {
		e.t.Fatal(err)
	}
	rec := core.NewRecord(col)
	rec.Set("public_id", publicID)
	rec.Set("company", companyID)
	rec.Set("code", code)
	rec.Set("name", "Operating")
	rec.Set("type", "asset")
	rec.Set("subtype", "bank")
	rec.Set("normal_balance", "debit")
	rec.Set("is_active", true)
	if err := e.app.Save(rec); err != nil {
		e.t.Fatalf("account: %v", err)
	}
	return rec
}

func (e *env) createAssetCategory(companyID string, publicID int, name string) *core.Record {
	e.t.Helper()
	col, err := e.app.FindCollectionByNameOrId("asset_categories")
	if err != nil {
		e.t.Fatal(err)
	}
	rec := core.NewRecord(col)
	rec.Set("public_id", publicID)
	rec.Set("company", companyID)
	rec.Set("name", name)
	rec.Set("is_active", true)
	rec.Set("deleted_at", "")
	if err := e.app.Save(rec); err != nil {
		e.t.Fatalf("asset category: %v", err)
	}
	return rec
}

func (e *env) createJournal(companyID string, publicID int, entryNo string) *core.Record {
	e.t.Helper()
	col, err := e.app.FindCollectionByNameOrId("journal_entries")
	if err != nil {
		e.t.Fatal(err)
	}
	rec := core.NewRecord(col)
	rec.Set("public_id", publicID)
	rec.Set("company", companyID)
	rec.Set("entry_no", entryNo)
	rec.Set("entry_date", "2026-11-01")
	rec.Set("revision", 1)
	if err := e.app.Save(rec); err != nil {
		e.t.Fatalf("journal: %v", err)
	}
	return rec
}

func (e *env) acquire(user *core.Record, resource, recordID string, takeOver bool) editlock.Result {
	e.t.Helper()
	result, err := e.mgr.Acquire(e.app, user.Id, e.company.Id, resource, recordID, takeOver)
	if err != nil {
		e.t.Fatalf("acquire: %v", err)
	}
	return result
}

func (e *env) lockCount() int {
	e.t.Helper()
	rows, err := e.app.FindRecordsByFilter(editlock.Collection, "id != ''", "", 0, 0)
	if err != nil {
		e.t.Fatalf("count locks: %v", err)
	}
	return len(rows)
}

func (e *env) lockRow(recordID string) *core.Record {
	e.t.Helper()
	row, err := e.app.FindFirstRecordByFilter(editlock.Collection, "record_id = {:id}", dbx.Params{"id": recordID})
	if err != nil {
		e.t.Fatalf("lock row: %v", err)
	}
	return row
}

type httpRes struct {
	status int
	body   []byte
	header http.Header
}

func (e *env) do(method, path, token, body string) httpRes {
	e.t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	e.mux.ServeHTTP(rec, req)
	res := rec.Result()
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	return httpRes{status: res.StatusCode, body: raw, header: res.Header.Clone()}
}

func (e *env) jsonBody(res httpRes) map[string]any {
	e.t.Helper()
	out := map[string]any{}
	if err := json.Unmarshal(res.body, &out); err != nil {
		e.t.Fatalf("json %s: %v", res.body, err)
	}
	return out
}

func TestCollectionIsLockedAndAllowlisted(t *testing.T) {
	e := newEnv(t)
	col, err := e.app.FindCollectionByNameOrId(editlock.Collection)
	if err != nil {
		t.Fatal(err)
	}
	if col.ListRule != nil || col.ViewRule != nil || col.CreateRule != nil || col.UpdateRule != nil || col.DeleteRule != nil {
		t.Fatalf("edit_locks rules must stay nil: list=%v view=%v create=%v update=%v delete=%v",
			col.ListRule, col.ViewRule, col.CreateRule, col.UpdateRule, col.DeleteRule)
	}
	resource, ok := col.Fields.GetByName("resource").(*core.SelectField)
	if !ok || !equalStrings(resource.Values, editlock.SupportedResources()) {
		t.Fatalf("resource allowlist = %#v, want %v", col.Fields.GetByName("resource"), editlock.SupportedResources())
	}
	tokenField, ok := col.Fields.GetByName("token").(*core.TextField)
	if !ok || !tokenField.Hidden {
		t.Fatal("token must be a hidden text field")
	}
	joined := strings.Join(col.Indexes, "\n")
	for _, needle := range []string{"company", "resource", "record_id", "token", "expires_at_ms"} {
		if !strings.Contains(joined, needle) {
			t.Fatalf("indexes missing %s: %s", needle, joined)
		}
	}
	scope, ok := editlock.RequiredWriteScope(editlock.ResourceAccounts)
	if !ok || scope != "accounts:write" {
		t.Fatalf("accounts scope = %q ok=%v", scope, ok)
	}
	scope, ok = editlock.RequiredWriteScope(editlock.ResourceJournalEntries)
	if !ok || scope != "journal-entries:write" {
		t.Fatalf("journal scope = %q ok=%v", scope, ok)
	}
	scope, ok = editlock.RequiredWriteScope(editlock.ResourceAssetCategories)
	if !ok || scope != "asset-categories:write" {
		t.Fatalf("asset category scope = %q ok=%v", scope, ok)
	}
	scope, ok = editlock.RequiredWriteScope(editlock.ResourceInvoices)
	if !ok || scope != "invoices:write" {
		t.Fatalf("invoice scope = %q ok=%v", scope, ok)
	}
	if editlock.Noun(editlock.ResourceInvoices) != "invoice" {
		t.Fatalf("invoice noun = %q", editlock.Noun(editlock.ResourceInvoices))
	}
	section, ok := editlock.RequiredStaffSection(editlock.ResourceInvoices)
	if !ok || section != auth.SectionCustomers {
		t.Fatalf("invoice staff section = %q ok=%v", section, ok)
	}
	if editlock.Noun(editlock.ResourceAssetCategories) != "asset category" {
		t.Fatalf("asset category noun = %q", editlock.Noun(editlock.ResourceAssetCategories))
	}
	for _, resource := range []string{editlock.ResourceAccounts, editlock.ResourceJournalEntries} {
		section, ok := editlock.RequiredStaffSection(resource)
		if !ok || section != auth.SectionAccounting {
			t.Fatalf("%s staff section = %q ok=%v", resource, section, ok)
		}
	}
	section, ok = editlock.RequiredStaffSection(editlock.ResourceAssetCategories)
	if !ok || section != auth.SectionLists {
		t.Fatalf("asset category staff section = %q ok=%v", section, ok)
	}
	masterData := []struct {
		resource string
		scope    string
		noun     string
	}{
		{editlock.ResourcePaymentTerms, "payment-terms:write", "payment term"},
		{editlock.ResourcePaymentMethods, "payment-methods:write", "payment method"},
		{editlock.ResourceTaxAgencies, "tax-agencies:write", "tax agency"},
		{editlock.ResourceTaxCodes, "tax-codes:write", "tax code"},
	}
	for _, item := range masterData {
		scope, ok := editlock.RequiredWriteScope(item.resource)
		if !ok || scope != item.scope {
			t.Fatalf("%s scope = %q ok=%v, want %q", item.resource, scope, ok, item.scope)
		}
		section, ok := editlock.RequiredStaffSection(item.resource)
		if !ok || section != auth.SectionLists {
			t.Fatalf("%s staff section = %q ok=%v, want lists", item.resource, section, ok)
		}
		if noun := editlock.Noun(item.resource); noun != item.noun {
			t.Fatalf("%s noun = %q, want %q", item.resource, noun, item.noun)
		}
		if !editlock.Supports(item.resource) {
			t.Fatalf("%s is missing from Supports", item.resource)
		}
	}
}

func TestAssetCategoryLeaseUsesListsSection(t *testing.T) {
	e := newEnv(t)
	category := e.createAssetCategory(e.company.Id, 11, "Vehicles")
	listsUser := e.createStaff("Lisa Lists", "lisa@example.com")
	accountingUser := e.createStaff("Andy Accounting", "andy@example.com")
	listsMember := e.member(e.company.Id, listsUser.Id, auth.RoleCustom)
	accountingMember := e.member(e.company.Id, accountingUser.Id, auth.RoleCustom)
	listsMember.Set("sections", []string{string(auth.SectionLists)})
	accountingMember.Set("sections", []string{string(auth.SectionAccounting)})
	if err := e.app.Save(listsMember); err != nil {
		t.Fatal(err)
	}
	if err := e.app.Save(accountingMember); err != nil {
		t.Fatal(err)
	}

	if _, err := e.mgr.Acquire(e.app, accountingUser.Id, e.company.Id, editlock.ResourceAssetCategories, category.Id, false); !errors.Is(err, access.ErrSectionForbidden) {
		t.Fatalf("accounting-only acquire = %v, want section forbidden", err)
	}
	if _, err := e.mgr.Acquire(e.app, listsUser.Id, e.company.Id, editlock.ResourceAccounts, e.account.Id, false); !errors.Is(err, access.ErrSectionForbidden) {
		t.Fatalf("lists-only account acquire = %v, want section forbidden", err)
	}
	accountLease, err := e.mgr.Acquire(e.app, accountingUser.Id, e.company.Id, editlock.ResourceAccounts, e.account.Id, false)
	if err != nil || !accountLease.Acquired {
		t.Fatalf("accounting member account lease = %+v err=%v", accountLease, err)
	}
	journalLease, err := e.mgr.Acquire(e.app, accountingUser.Id, e.company.Id, editlock.ResourceJournalEntries, e.journal.Id, false)
	if err != nil || !journalLease.Acquired {
		t.Fatalf("accounting member journal lease = %+v err=%v", journalLease, err)
	}

	acquired := e.do(http.MethodPost, "/api/lineledger/companies/acme/edit-locks", e.token(listsUser),
		`{"resource":"asset_categories","record_id":"`+category.Id+`"}`)
	if acquired.status != http.StatusOK {
		t.Fatalf("lists acquire = %d %s", acquired.status, acquired.body)
	}
	body := e.jsonBody(acquired)
	if body["acquired"] != true || body["noun"] != "asset category" || body["token"] == "" {
		t.Fatalf("lists acquire payload = %#v", body)
	}
	token, _ := body["token"].(string)
	beat, err := e.mgr.Heartbeat(e.app, listsUser.Id, token, true)
	if err != nil || beat.Status != editlock.StatusHeld {
		t.Fatalf("lists heartbeat = %+v err=%v", beat, err)
	}
	denied := e.do(http.MethodPost, "/api/lineledger/companies/acme/edit-locks", e.token(accountingUser),
		`{"resource":"asset_categories","record_id":"`+category.Id+`"}`)
	if denied.status != http.StatusForbidden {
		t.Fatalf("accounting-only HTTP acquire = %d %s", denied.status, denied.body)
	}
	if e.lockRow(e.account.Id).GetString("token") != accountLease.Token || e.lockRow(e.journal.Id).GetString("token") != journalLease.Token {
		t.Fatal("asset category permission checks changed account or journal leases")
	}
}

func TestExpiryIdleReleaseAndSameHolderRetake(t *testing.T) {
	e := newEnv(t)
	first := e.acquire(e.jane, editlock.ResourceAccounts, e.account.Id, false)
	if !first.Acquired || len(first.Token) != 40 || len(first.Version) != 20 {
		t.Fatalf("first lease = %+v", first)
	}
	if !tokenAlphabet(first.Token) || !tokenAlphabet(first.Version) {
		t.Fatalf("token or version is not url-safe: %+v", first)
	}
	blocked := e.acquire(e.bob, editlock.ResourceAccounts, e.account.Id, false)
	if blocked.Acquired || blocked.Holder == nil || blocked.Holder.Name != e.jane.GetString("name") {
		t.Fatalf("blocked = %+v", blocked)
	}
	if e.lockCount() != 1 {
		t.Fatalf("lock rows = %d", e.lockCount())
	}

	e.now = e.now.Add(121 * time.Second)
	bob := e.acquire(e.bob, editlock.ResourceAccounts, e.account.Id, false)
	if !bob.Acquired {
		t.Fatal("expired lease should be free")
	}
	lost, err := e.mgr.Heartbeat(e.app, e.jane.Id, first.Token, true)
	if err != nil || lost.Status != editlock.StatusLost {
		t.Fatalf("replaced token heartbeat = %+v err=%v", lost, err)
	}
	e.now = e.now.Add(121 * time.Second)
	expired, err := e.mgr.Heartbeat(e.app, e.bob.Id, bob.Token, false)
	if err != nil || expired.Status != editlock.StatusExpired {
		t.Fatalf("expired heartbeat = %+v err=%v", expired, err)
	}

	live := e.acquire(e.jane, editlock.ResourceAccounts, e.account.Id, false)
	// Inactive heartbeats renew the TTL without moving last_active, until idle.
	for minute := 1; minute < 15; minute++ {
		e.now = e.now.Add(time.Minute)
		held, err := e.mgr.Heartbeat(e.app, e.jane.Id, live.Token, false)
		if err != nil || held.Status != editlock.StatusHeld || held.Version != live.Version {
			t.Fatalf("minute %d heartbeat = %+v err=%v", minute, held, err)
		}
	}
	e.now = e.now.Add(time.Minute)
	idle, err := e.mgr.Heartbeat(e.app, e.jane.Id, live.Token, false)
	if err != nil || idle.Status != editlock.StatusIdle || idle.Version != "" {
		t.Fatalf("idle heartbeat = %+v err=%v", idle, err)
	}

	again := e.acquire(e.jane, editlock.ResourceAccounts, e.account.Id, false)
	if again.Token == live.Token || again.Version == live.Version {
		t.Fatal("retake must replace token and version")
	}
	err = e.mgr.Verify(e.app, e.jane.Id, e.company.Id, editlock.ResourceAccounts, e.account.Id, live.Token, live.Version, true)
	var old *editlock.Lost
	if !errors.As(err, &old) || old.State != editlock.StateElsewhere {
		t.Fatalf("old page verify = %v", err)
	}
	if err := e.mgr.Release(e.app, e.jane.Id, live.Token); err != nil {
		t.Fatal(err)
	}
	if e.acquire(e.bob, editlock.ResourceAccounts, e.account.Id, false).Acquired {
		t.Fatal("late release freed the replacement lease")
	}
	if err := e.mgr.Release(e.app, e.jane.Id, again.Token); err != nil {
		t.Fatal(err)
	}
	if err := e.mgr.Release(e.app, e.jane.Id, again.Token); err != nil {
		t.Fatal(err)
	}
	freed := e.acquire(e.bob, editlock.ResourceAccounts, e.account.Id, false)
	if !freed.Acquired {
		t.Fatal("matching release should free the record")
	}
	if err := e.mgr.Release(e.app, e.bob.Id, freed.Token); err != nil {
		t.Fatal(err)
	}
	e.now = e.now.Add(8 * 24 * time.Hour)
	kept := e.acquire(e.jane, editlock.ResourceJournalEntries, e.journal.Id, false)
	pruned, err := e.mgr.Prune(e.app, 7)
	if err != nil || pruned != 1 || e.lockCount() != 1 {
		t.Fatalf("prune removed %d rows, count %d, err %v", pruned, e.lockCount(), err)
	}
	if e.lockRow(e.journal.Id).GetString("token") != kept.Token {
		t.Fatal("prune removed the live journal lease")
	}
}

func TestRetentionConfigMatchesLaravelDefaultsAndOverrides(t *testing.T) {
	t.Setenv("EDIT_LOCKS_PRUNE_AFTER_DAYS", "")
	cfg := editlock.LoadConfig()
	if cfg.PruneAfter != 7*24*time.Hour {
		t.Fatalf("default edit-lock retention = %s, want Laravel's 7 days", cfg.PruneAfter)
	}
	t.Setenv("EDIT_LOCKS_PRUNE_AFTER_DAYS", "14")
	if cfg = editlock.LoadConfig(); cfg.PruneAfter != 14*24*time.Hour {
		t.Fatalf("EDIT_LOCKS_PRUNE_AFTER_DAYS override = %s, want 14 days", cfg.PruneAfter)
	}
	if editlock.PruneExpression != "0 0 * * *" || editlock.PruneJobID != "ll_prune_edit_locks" {
		t.Fatalf("prune schedule = %s/%s, want Laravel's daily midnight job", editlock.PruneJobID, editlock.PruneExpression)
	}
}

func TestPruneRegistrationCatchesUpAndKeepsLiveLeases(t *testing.T) {
	t.Setenv("EDIT_LOCKS_PRUNE_AFTER_DAYS", "2")
	e := newEnv(t)
	now := time.Now().UTC()
	e.now = now.Add(-3 * 24 * time.Hour)
	e.acquire(e.jane, editlock.ResourceAccounts, e.account.Id, false)
	e.now = now
	live := e.acquire(e.jane, editlock.ResourceJournalEntries, e.journal.Id, false)

	if err := editlock.RegisterPrune(e.app); err != nil {
		t.Fatal(err)
	}
	if e.lockCount() != 1 || e.lockRow(e.journal.Id).GetString("token") != live.Token {
		t.Fatal("startup cleanup did not prune the expired account lease and preserve the live journal lease")
	}

	e.now = now.Add(-3 * 24 * time.Hour)
	e.acquire(e.jane, editlock.ResourceAccounts, e.account.Id, false)
	for _, job := range e.app.Cron().Jobs() {
		if job.Id() != editlock.PruneJobID {
			continue
		}
		if job.Expression() != "0 0 * * *" {
			t.Fatalf("prune schedule = %s, want midnight UTC", job.Expression())
		}
		job.Run()
		if e.lockCount() != 1 || e.lockRow(e.journal.Id).GetString("token") != live.Token {
			t.Fatal("scheduled sweep did not prune the expired account lease and preserve the live journal lease")
		}
		return
	}
	t.Fatal("edit lease cron job is missing")
}

func TestConcurrentAcquireAndTakeover(t *testing.T) {
	e := newEnv(t)
	start := make(chan struct{})
	var wg sync.WaitGroup
	users := []*core.Record{e.jane, e.bob}
	results := make([]editlock.Result, 2)
	errs := make([]error, 2)
	for i, user := range users {
		wg.Add(1)
		go func(i int, user *core.Record) {
			defer wg.Done()
			<-start
			results[i], errs[i] = e.mgr.Acquire(e.app, user.Id, e.company.Id, editlock.ResourceJournalEntries, e.journal.Id, false)
		}(i, user)
	}
	close(start)
	wg.Wait()
	acquired := 0
	for i := range results {
		if errs[i] != nil {
			t.Fatalf("concurrent acquire: %v", errs[i])
		}
		if results[i].Acquired {
			acquired++
		}
	}
	if acquired != 1 || e.lockCount() != 1 {
		t.Fatalf("concurrent first acquire won %d rows %d results=%+v", acquired, e.lockCount(), results)
	}

	e.now = e.now.Add(121 * time.Second)
	if !e.acquire(e.jane, editlock.ResourceJournalEntries, e.journal.Id, false).Acquired {
		t.Fatal("setup holder")
	}
	takers := []*core.Record{e.owner, e.admin}
	taken := make([]editlock.Result, 2)
	takeErrs := make([]error, 2)
	start = make(chan struct{})
	for i, user := range takers {
		wg.Add(1)
		go func(i int, user *core.Record) {
			defer wg.Done()
			<-start
			taken[i], takeErrs[i] = e.mgr.Acquire(e.app, user.Id, e.company.Id, editlock.ResourceJournalEntries, e.journal.Id, true)
		}(i, user)
	}
	close(start)
	wg.Wait()
	verified := 0
	for i := range taken {
		if takeErrs[i] != nil {
			t.Fatalf("takeover: %v", takeErrs[i])
		}
		if !taken[i].Acquired {
			continue
		}
		err := e.mgr.Verify(e.app, takers[i].Id, e.company.Id, editlock.ResourceJournalEntries, e.journal.Id, taken[i].Token, taken[i].Version, true)
		if err == nil {
			verified++
		}
	}
	if verified != 1 || e.lockCount() != 1 {
		t.Fatalf("concurrent takeover verified %d rows %d results=%+v", verified, e.lockCount(), taken)
	}
}

func TestRevokedMemberAndCrossTenant(t *testing.T) {
	e := newEnv(t)
	lease := e.acquire(e.jane, editlock.ResourceAccounts, e.account.Id, false)
	before := e.lockRow(e.account.Id).GetFloat("expires_at_ms")

	beat := e.do(http.MethodPost, editlock.HeartbeatPath, e.outTok, `{"token":"`+lease.Token+`","active":true}`)
	if beat.status != http.StatusOK || e.jsonBody(beat)["status"] != editlock.StatusLost {
		t.Fatalf("cross-tenant heartbeat = %d %s", beat.status, beat.body)
	}
	if e.lockRow(e.account.Id).GetFloat("expires_at_ms") != before {
		t.Fatal("foreign heartbeat renewed the lease")
	}
	if e.acquire(e.bob, editlock.ResourceAccounts, e.account.Id, false).Acquired {
		t.Fatal("bob acquired a live lease")
	}

	foreign := e.do(http.MethodPost, "/api/lineledger/companies/acme/edit-locks", e.outTok,
		`{"resource":"accounts","record_id":"`+e.account.Id+`"}`)
	missing := e.do(http.MethodPost, "/api/lineledger/companies/acme/edit-locks", e.janeTok,
		`{"resource":"accounts","record_id":"missing-record"}`)
	wrong := e.do(http.MethodPost, "/api/lineledger/companies/acme/edit-locks", e.janeTok,
		`{"resource":"accounts","record_id":"`+e.foreign.Id+`"}`)
	if foreign.status != http.StatusNotFound || missing.status != http.StatusNotFound || wrong.status != http.StatusNotFound {
		t.Fatalf("cross-tenant statuses foreign=%d missing=%d wrong=%d", foreign.status, missing.status, wrong.status)
	}
	if !bytes.Equal(bytes.TrimSpace(foreign.body), bytes.TrimSpace(missing.body)) ||
		!bytes.Equal(bytes.TrimSpace(missing.body), bytes.TrimSpace(wrong.body)) ||
		e.jsonBody(foreign)["message"] != "Resource not found." {
		t.Fatalf("404 bodies differ: foreign=%s missing=%s wrong=%s", foreign.body, missing.body, wrong.body)
	}
	if _, err := e.mgr.Acquire(e.app, e.outsider.Id, e.company.Id, editlock.ResourceAccounts, e.account.Id, false); !errors.Is(err, access.ErrAccessDenied) {
		t.Fatalf("outsider acquire = %v", err)
	}
	if _, err := e.mgr.Acquire(e.app, e.jane.Id, e.company.Id, editlock.ResourceAccounts, e.foreign.Id, false); !errors.Is(err, access.ErrCrossTenantRecord) {
		t.Fatalf("foreign record acquire = %v", err)
	}

	denied := e.do(http.MethodPost, "/api/lineledger/companies/acme/edit-locks", e.janeTok,
		`{"resource":"accounts","record_id":"`+e.account.Id+`","take_over":true}`)
	if denied.status != http.StatusForbidden || e.jsonBody(denied)["message"] != "Only an owner or admin can take over editing." {
		t.Fatalf("takeover denial = %d %s", denied.status, denied.body)
	}

	e.janeMember.Set("active", false)
	e.janeMember.Set("revoked_at", time.Now().UTC())
	if err := e.app.Save(e.janeMember); err != nil {
		t.Fatal(err)
	}
	revoked := e.do(http.MethodPost, editlock.HeartbeatPath, e.janeTok, `{"token":"`+lease.Token+`","active":true}`)
	if revoked.status != http.StatusOK || e.jsonBody(revoked)["status"] != editlock.StatusLost {
		t.Fatalf("revoked heartbeat = %d %s", revoked.status, revoked.body)
	}
	if e.lockRow(e.account.Id).GetFloat("expires_at_ms") != before {
		t.Fatal("revoked member extended the lease")
	}
	refused := e.do(http.MethodPost, "/api/lineledger/companies/acme/edit-locks", e.janeTok,
		`{"resource":"accounts","record_id":"`+e.account.Id+`"}`)
	if refused.status != http.StatusNotFound || e.jsonBody(refused)["message"] != "Resource not found." {
		t.Fatalf("revoked acquire = %d %s", refused.status, refused.body)
	}
	formReq := httptest.NewRequest(http.MethodPost, editlock.ReleasePath, strings.NewReader("token="+lease.Token))
	formReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	formReq.Header.Set("Authorization", "Bearer "+e.janeTok)
	formRec := httptest.NewRecorder()
	e.mux.ServeHTTP(formRec, formReq)
	if formRec.Code != http.StatusNoContent {
		t.Fatalf("revoked release = %d %s", formRec.Code, formRec.Body.String())
	}
	if e.lockRow(e.account.Id).GetFloat("expires_at_ms") != 0 {
		t.Fatal("revoked holder could not release their own token")
	}
	if !e.acquire(e.bob, editlock.ResourceAccounts, e.account.Id, false).Acquired {
		t.Fatal("bob could not acquire after the revoked holder released")
	}
	owner := e.do(http.MethodPost, "/api/lineledger/companies/acme/edit-locks", e.ownerTok,
		`{"resource":"accounts","record_id":"`+e.account.Id+`","take_over":true}`)
	if owner.status != http.StatusOK || e.jsonBody(owner)["acquired"] != true {
		t.Fatalf("owner takeover = %d %s", owner.status, owner.body)
	}

	unauth := e.do(http.MethodPost, editlock.HeartbeatPath, "", `{"token":"`+lease.Token+`","active":true}`)
	if unauth.status != http.StatusUnauthorized || e.jsonBody(unauth)["message"] != "Unauthenticated" {
		t.Fatalf("unauthenticated heartbeat = %d %s", unauth.status, unauth.body)
	}
}

func TestMachineWriteExact423AndConflictVersion(t *testing.T) {
	e := newEnv(t)
	lease := e.acquire(e.jane, editlock.ResourceAccounts, e.account.Id, false)
	journalLease := e.acquire(e.jane, editlock.ResourceJournalEntries, e.journal.Id, false)
	e.now = e.now.Add(30 * time.Second)

	called := false
	err := e.mgr.GuardMachineWrite(e.app, e.company.Id, editlock.ResourceAccounts, e.account.Id, func() error {
		called = true
		return nil
	})
	var locked *editlock.Locked
	if !errors.As(err, &locked) || called {
		t.Fatalf("guard = %v called=%v", err, called)
	}
	if locked.RetryAfterSeconds != 90 {
		t.Fatalf("retry = %d, want 90", locked.RetryAfterSeconds)
	}
	if locked.ClientSafeMessage() != "This account is being edited by someone else in LineLedger. Try again shortly." {
		t.Fatalf("safe message = %q", locked.ClientSafeMessage())
	}
	if strings.Contains(locked.ClientSafeMessage(), e.jane.GetString("name")) || !strings.Contains(locked.Error(), e.jane.GetString("name")) {
		t.Fatalf("holder name leaked or missing: safe=%q staff=%q", locked.ClientSafeMessage(), locked.Error())
	}
	if e.lockRow(e.account.Id).GetString("version") != lease.Version {
		t.Fatal("a refused machine write changed the conflict version")
	}

	res := e.do(http.MethodPost, "/api/lineledger/edit-lock-probe", "", "")
	if res.status != http.StatusLocked {
		t.Fatalf("probe status = %d body=%s", res.status, res.body)
	}
	if res.header.Get("Retry-After") != "90" {
		t.Fatalf("Retry-After = %q", res.header.Get("Retry-After"))
	}
	if res.header.Get("X-Write") != "" {
		t.Fatal("423 probe wrote the record")
	}
	body := e.jsonBody(res)
	if len(body) != 1 || body["message"] != locked.ClientSafeMessage() {
		t.Fatalf("423 body = %#v", body)
	}

	journalRes := e.do(http.MethodPost, "/api/lineledger/edit-lock-probe?resource=journal_entries", "", "")
	if journalRes.status != http.StatusLocked || journalRes.header.Get("Retry-After") != "90" {
		t.Fatalf("journal 423 = %d retry=%q body=%s", journalRes.status, journalRes.header.Get("Retry-After"), journalRes.body)
	}
	if e.jsonBody(journalRes)["message"] != "This journal entry is being edited by someone else in LineLedger. Try again shortly." {
		t.Fatalf("journal message = %s", journalRes.body)
	}

	called = false
	err = e.mgr.GuardMachineWrite(e.app, e.company.Id, "stock_adjustments", e.account.Id, func() error {
		called = true
		return nil
	})
	if !errors.Is(err, editlock.ErrUnsupportedResource) || called {
		t.Fatalf("unsupported = %v called=%v", err, called)
	}
	called = false
	err = e.mgr.GuardMachineWrite(e.app, e.company.Id, editlock.ResourceAccounts, e.foreign.Id, func() error {
		called = true
		return nil
	})
	if !errors.Is(err, access.ErrCrossTenantRecord) || called {
		t.Fatalf("cross-tenant guard = %v called=%v", err, called)
	}

	e.now = e.now.Add(121 * time.Second)
	boom := errors.New("boom")
	err = e.mgr.GuardMachineWrite(e.app, e.company.Id, editlock.ResourceAccounts, e.account.Id, func() error {
		return boom
	})
	if !errors.Is(err, boom) {
		t.Fatalf("failed write = %v", err)
	}
	moved, err := e.mgr.CurrentVersion(e.app, e.company.Id, editlock.ResourceAccounts, e.account.Id)
	if err != nil || moved == "" || moved == lease.Version {
		t.Fatalf("version after failed write = %q err=%v", moved, err)
	}
	err = e.app.RunInTransaction(func(tx core.App) error {
		return e.mgr.GuardMachineWrite(tx, e.company.Id, editlock.ResourceAccounts, e.account.Id, func() error {
			return boom
		})
	})
	if !errors.Is(err, boom) {
		t.Fatalf("rolled back write = %v", err)
	}
	afterRollback, err := e.mgr.CurrentVersion(e.app, e.company.Id, editlock.ResourceAccounts, e.account.Id)
	if err != nil || afterRollback != moved {
		t.Fatalf("rollback kept version %q, want %q", afterRollback, moved)
	}

	if err := e.mgr.Verify(e.app, e.jane.Id, e.company.Id, editlock.ResourceJournalEntries, e.journal.Id, journalLease.Token, journalLease.Version, false); err != nil {
		t.Fatalf("holder verify after machine refusal: %v", err)
	}
	if got := e.lockRow(e.journal.Id).GetString("version"); got != journalLease.Version {
		t.Fatalf("holder verify moved version to %q", got)
	}
	activeBefore := e.lockRow(e.journal.Id).GetFloat("last_active_at_ms")
	e.now = e.now.Add(5 * time.Minute)
	if err := e.mgr.Verify(e.app, e.jane.Id, e.company.Id, editlock.ResourceJournalEntries, e.journal.Id, journalLease.Token, journalLease.Version, false); err != nil {
		t.Fatal(err)
	}
	if e.lockRow(e.journal.Id).GetFloat("last_active_at_ms") != activeBefore {
		t.Fatal("keeper verify counted as activity")
	}

	if err := e.mgr.AfterHolderCall(e.app, e.company.Id, editlock.ResourceJournalEntries, e.journal.Id, journalLease.Token); err != nil {
		t.Fatal(err)
	}
	if err := e.mgr.Verify(e.app, e.jane.Id, e.company.Id, editlock.ResourceJournalEntries, e.journal.Id, journalLease.Token, journalLease.Version, true); err != nil {
		t.Fatalf("holder call without takeover: %v", err)
	}
	admin := e.acquire(e.admin, editlock.ResourceJournalEntries, e.journal.Id, true)
	if err := e.mgr.AfterHolderCall(e.app, e.company.Id, editlock.ResourceJournalEntries, e.journal.Id, journalLease.Token); err != nil {
		t.Fatal(err)
	}
	err = e.mgr.Verify(e.app, e.admin.Id, e.company.Id, editlock.ResourceJournalEntries, e.journal.Id, admin.Token, admin.Version, true)
	if err == nil {
		t.Fatal("takeover during the holder call remained valid")
	}

	err = e.app.RunInTransaction(func(tx core.App) error {
		return editlock.GuardMachineWrite(tx, e.other.Id, editlock.ResourceAccounts, e.foreign.Id, func() error { return nil })
	})
	if err != nil {
		t.Fatalf("package guard: %v", err)
	}
	version, err := e.mgr.CurrentVersion(e.app, e.other.Id, editlock.ResourceAccounts, e.foreign.Id)
	if err != nil || version == "" {
		t.Fatalf("package guard version = %q err=%v", version, err)
	}

	off := editlock.New(access.New(), &editlock.Config{Enabled: false})
	called = false
	if err := off.GuardMachineWrite(e.app, e.company.Id, editlock.ResourceAccounts, e.account.Id, func() error {
		called = true
		return nil
	}); err != nil || !called {
		t.Fatalf("disabled guard err=%v called=%v", err, called)
	}
	if e.lockRow(e.account.Id).GetString("version") != moved {
		t.Fatal("disabled guard changed the conflict version")
	}
}

func tokenAlphabet(value string) bool {
	for _, r := range value {
		if (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') {
			return false
		}
	}
	return value != ""
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
