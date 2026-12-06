package ledger_test

// Phase 2 integration tests for the disposable PocketBase journal service.
//
// The fixture deliberately applies the registered Go migrations (never a
// synthetic in-test schema) and resolves the executing staff member through the
// real access service, including active membership, completed company setup and
// the standard current legal acceptance. All names, companies, accounts and
// amounts below are synthetic.

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"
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

const (
	testAccountsCollection       = "accounts"
	testJournalEntriesCollection = "journal_entries"
	testJournalLinesCollection   = "journal_lines"
	testOutboxCollection         = "ll_outbox"
	testAuditCollection          = "ll_audit_rows"
	testCommandResultsCollection = "ll_command_results"
	testSequencesCollection      = "ll_sequences"

	testStaffPassword = "CorrectHorseBattery9!"
	testStaffEmail    = "journal.staff@example.test"
)

type journalEnv struct {
	t       *testing.T
	app     core.App
	access  *access.Access
	staff   *core.Record
	company *core.Record
	actor   *access.Principal
}

func newJournalEnv(t *testing.T) *journalEnv {
	t.Helper()

	app := core.NewBaseApp(core.BaseAppConfig{DataDir: migratedTemplate(t)})
	if err := app.Bootstrap(); err != nil {
		t.Fatalf("bootstrap disposable PocketBase app: %v", err)
	}
	t.Cleanup(func() {
		_ = app.ClearBootstrap()
	})

	if err := app.RunAppMigrations(); err != nil {
		t.Fatalf("apply registered PocketBase and LineLedger migrations: %v", err)
	}
	if err := app.ReloadCachedCollections(); err != nil {
		t.Fatalf("reload cached collections: %v", err)
	}
	app.Settings().Logs.MaxDays = 0

	env := &journalEnv{
		t:      t,
		app:    app,
		access: access.New(),
	}
	env.staff = env.createStaff(testStaffEmail)
	env.acceptCurrentLegal(env.staff)
	env.company = env.createCompany("Journal Alpha Ltd", "journal-alpha")
	env.addMembership(env.company, env.staff)
	env.actor = env.authorize(env.company)
	return env
}

// ---------------------------------------------------------------------------
// Fixture
// ---------------------------------------------------------------------------

func (e *journalEnv) collection(name string) *core.Collection {
	e.t.Helper()
	col, err := e.app.FindCachedCollectionByNameOrId(name)
	if err != nil || col == nil {
		e.t.Fatalf("find migrated collection %q: %v", name, err)
	}
	return col
}

func (e *journalEnv) field(collection string, candidates ...string) string {
	e.t.Helper()
	col := e.collection(collection)
	for _, name := range candidates {
		if col.Fields.GetByName(name) != nil {
			return name
		}
	}
	e.t.Fatalf("migrated collection %q has none of the expected fields %v", collection, candidates)
	return ""
}

func (e *journalEnv) optionalField(collection string, candidates ...string) string {
	e.t.Helper()
	col := e.collection(collection)
	for _, name := range candidates {
		if col.Fields.GetByName(name) != nil {
			return name
		}
	}
	return ""
}

func (e *journalEnv) save(record *core.Record, label string) {
	e.t.Helper()
	if err := e.app.Save(record); err != nil {
		e.t.Fatalf("save %s: %v", label, err)
	}
}

func (e *journalEnv) createStaff(email string) *core.Record {
	e.t.Helper()

	record := core.NewRecord(e.collection(auth.CollectionUsers))
	record.Set("name", "Journal Integration Staff")
	record.SetEmail(email)
	record.SetPassword(testStaffPassword)
	record.Set("active", true)
	record.Set("site_admin", false)
	record.Set("locale", "en")
	record.SetVerified(true)
	e.save(record, "synthetic staff account")
	return record
}

func (e *journalEnv) acceptCurrentLegal(staff *core.Record) {
	e.t.Helper()

	for _, document := range []struct {
		key     string
		version string
	}{
		{key: "terms", version: access.DefaultLegalTermsVersion},
		{key: "privacy", version: access.DefaultLegalPrivacyVersion},
	} {
		record := core.NewRecord(e.collection(auth.CollectionLegalAcceptances))
		record.Set("user", staff.Id)
		record.Set("document_key", document.key)
		record.Set("version", document.version)
		record.Set("accepted_at", time.Now().UTC())
		e.save(record, "legal acceptance "+document.key)
	}
}

func (e *journalEnv) createCompany(name, slug string) *core.Record {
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
	record.Set("setup_completed_at", time.Now().UTC())
	e.save(record, "synthetic company "+slug)
	return record
}

func (e *journalEnv) addMembership(company, staff *core.Record) *core.Record {
	e.t.Helper()

	record := core.NewRecord(e.collection(auth.CollectionCompanyMembers))
	record.Set("company", company.Id)
	record.Set("user", staff.Id)
	record.Set("role", string(auth.RoleOwner))
	record.Set("sections", []string{})
	record.Set("active", true)
	e.save(record, "synthetic company membership")
	return record
}

func (e *journalEnv) authorize(company *core.Record) *access.Principal {
	e.t.Helper()

	base, err := e.access.ResolvePrincipal(e.app, e.staff)
	if err != nil {
		e.t.Fatalf("resolve real staff principal: %v", err)
	}
	tenant, err := e.access.AuthorizeCompanyByID(e.app, base, company.Id, access.CompanyAuthOptions{})
	if err != nil {
		e.t.Fatalf("authorize real staff principal for company %q: %v", company.GetString("slug"), err)
	}
	return tenant.Principal
}

// createAccount inserts the native account shape required by the posting
// service. public_id is the immutable numeric ID exposed by the command API.
func (e *journalEnv) createAccount(
	company *core.Record,
	publicID int64,
	code, name, accountType, subtype, normalBalance string,
) *core.Record {
	e.t.Helper()

	record := core.NewRecord(e.collection(testAccountsCollection))
	record.Set(e.field(testAccountsCollection, "public_id"), publicID)
	record.Set(e.field(testAccountsCollection, "company"), company.Id)
	record.Set(e.field(testAccountsCollection, "code"), code)
	record.Set(e.field(testAccountsCollection, "name"), name)
	record.Set(e.field(testAccountsCollection, "type"), accountType)
	record.Set(e.field(testAccountsCollection, "subtype"), subtype)
	record.Set(e.field(testAccountsCollection, "normal_balance"), normalBalance)
	record.Set(e.field(testAccountsCollection, "is_active"), true)
	if field := e.optionalField(testAccountsCollection, "is_system"); field != "" {
		record.Set(field, false)
	}
	if field := e.optionalField(testAccountsCollection, "balance_cents"); field != "" {
		record.Set(field, 0)
	}
	e.save(record, "synthetic account "+code)
	return record
}

func (e *journalEnv) accountPublicID(account *core.Record) int64 {
	e.t.Helper()
	return int64(account.GetInt(e.field(testAccountsCollection, "public_id")))
}

func (e *journalEnv) companyLockField() string {
	e.t.Helper()
	return e.field(auth.CollectionCompanies, "lock_date", "period_lock_date", "locked_through")
}

func (e *journalEnv) setCompanyLockDate(date string) {
	e.t.Helper()

	record, err := e.app.FindRecordById(auth.CollectionCompanies, e.company.Id)
	if err != nil {
		e.t.Fatalf("reload company for lock date: %v", err)
	}
	record.Set(e.companyLockField(), date)
	e.save(record, "company period lock "+date)
}

func (e *journalEnv) entry(publicID int64) *core.Record {
	e.t.Helper()

	record, err := e.app.FindFirstRecordByFilter(
		testJournalEntriesCollection,
		"company = {:company} && public_id = {:publicId}",
		dbx.Params{"company": e.company.Id, "publicId": publicID},
	)
	if err != nil {
		e.t.Fatalf("find journal entry public_id=%d: %v", publicID, err)
	}
	return record
}

func (e *journalEnv) entryForCompany(company *core.Record, publicID int64) *core.Record {
	e.t.Helper()

	record, err := e.app.FindFirstRecordByFilter(
		testJournalEntriesCollection,
		"company = {:company} && public_id = {:publicId}",
		dbx.Params{"company": company.Id, "publicId": publicID},
	)
	if err != nil {
		e.t.Fatalf("find company %q journal entry public_id=%d: %v", company.GetString("slug"), publicID, err)
	}
	return record
}

func (e *journalEnv) entryLines(entry *core.Record) []*core.Record {
	e.t.Helper()

	parentField := e.field(testJournalLinesCollection, "journal_entry", "journal_entry_id")
	lines, err := e.app.FindRecordsByFilter(
		testJournalLinesCollection,
		parentField+" = {:entry}",
		"",
		0,
		0,
		dbx.Params{"entry": entry.Id},
	)
	if err != nil {
		e.t.Fatalf("load journal lines for entry %s: %v", entry.Id, err)
	}
	return lines
}

func (e *journalEnv) accountBalance(account *core.Record) int64 {
	e.t.Helper()

	field := e.field(testAccountsCollection, "balance_cents", "balance")
	record, err := e.app.FindRecordById(testAccountsCollection, account.Id)
	if err != nil {
		e.t.Fatalf("reload synthetic account %s: %v", account.Id, err)
	}
	return int64(record.GetInt(field))
}

func (e *journalEnv) posted(entry *core.Record) bool {
	e.t.Helper()
	return entry.GetBool(e.field(testJournalEntriesCollection, "is_posted", "posted"))
}

func (e *journalEnv) revision(entry *core.Record) int64 {
	e.t.Helper()
	return int64(entry.GetInt(e.field(testJournalEntriesCollection, "revision")))
}

func (e *journalEnv) entryNo(entry *core.Record) string {
	e.t.Helper()
	return entry.GetString(e.field(testJournalEntriesCollection, "entry_no", "number"))
}

// ---------------------------------------------------------------------------
// Command helpers
// ---------------------------------------------------------------------------

// journalCommandService is the command boundary under test. Keeping the helper
// on the interface means the fixture does not depend on whether NewService
// returns a value or a pointer.
type journalCommandService interface {
	Execute(ctx context.Context, actor *access.Principal, companyID string, command ledger.Command) (ledger.Result, error)
}

func execute(
	t *testing.T,
	service journalCommandService,
	actor *access.Principal,
	companyID string,
	command ledger.Command,
) (ledger.Result, error) {
	t.Helper()
	return service.Execute(context.Background(), actor, companyID, command)
}

func requireNoError(t *testing.T, err error, label string) {
	t.Helper()
	if err != nil {
		t.Fatalf("%s: unexpected error: %v", label, err)
	}
}

func requireErrorIs(t *testing.T, err error, target error, label string) {
	t.Helper()
	if err == nil {
		t.Fatalf("%s: expected %v, got nil", label, target)
	}
	if !errors.Is(err, target) {
		t.Fatalf("%s: error = %v, want errors.Is(..., %v)", label, err, target)
	}
}

func requireJournalError(t *testing.T, err error, label string, targets ...error) {
	t.Helper()
	if err == nil {
		t.Fatalf("%s: expected an error, got nil", label)
	}
	for _, target := range targets {
		if errors.Is(err, target) {
			return
		}
	}
	t.Fatalf("%s: error = %v, want one of %v", label, err, targets)
}

func isBusyError(err error) bool {
	if err == nil {
		return false
	}
	message := strings.ToLower(err.Error())
	return strings.Contains(message, "database is locked") ||
		strings.Contains(message, "database table is locked") ||
		strings.Contains(message, "sqlite_busy") ||
		strings.Contains(message, "sqlite_locked")
}

func balancedTwoLine(accountA, accountB int64, amount ledger.Cents) []ledger.LineInput {
	return []ledger.LineInput{
		{AccountID: accountA, DebitCents: amount, Memo: "synthetic debit"},
		{AccountID: accountB, CreditCents: amount, Memo: "synthetic credit"},
	}
}

// ---------------------------------------------------------------------------
// Stored-state snapshots
// ---------------------------------------------------------------------------

type journalLineState struct {
	Account string
	Debit   int64
	Credit  int64
	Memo    string
}

type journalEntryState struct {
	Revision int64
	Posted   bool
	EntryNo  string
	Memo     string
	Lines    map[string]journalLineState
}

type journalSnapshot struct {
	Counts    map[string]int64
	Sequences map[string]int64
	Balances  map[int64]int64
	Entry     journalEntryState
}

func (e *journalEnv) snapshot(entry *core.Record, accounts ...*core.Record) journalSnapshot {
	e.t.Helper()

	counts := make(map[string]int64, 7)
	for _, collection := range []string{
		testAccountsCollection,
		testJournalEntriesCollection,
		testJournalLinesCollection,
		testAuditCollection,
		testOutboxCollection,
		testCommandResultsCollection,
		testSequencesCollection,
	} {
		count, err := e.app.CountRecords(collection)
		if err != nil {
			e.t.Fatalf("count %s: %v", collection, err)
		}
		counts[collection] = count
	}

	sequences := make(map[string]int64)
	sequenceRecords, err := e.app.FindAllRecords(testSequencesCollection)
	if err != nil {
		e.t.Fatalf("load %s: %v", testSequencesCollection, err)
	}
	sequenceValueField := e.field(testSequencesCollection, "value")
	for _, sequence := range sequenceRecords {
		sequences[sequence.GetString(e.field(testSequencesCollection, "scope"))] = int64(sequence.GetInt(sequenceValueField))
	}

	balances := make(map[int64]int64, len(accounts))
	for _, account := range accounts {
		balances[e.accountPublicID(account)] = e.accountBalance(account)
	}

	state := journalEntryState{
		Revision: e.revision(entry),
		Posted:   e.posted(entry),
		EntryNo:  e.entryNo(entry),
		Memo:     entry.GetString(e.field(testJournalEntriesCollection, "memo")),
		Lines:    make(map[string]journalLineState),
	}
	accountField := e.field(testJournalLinesCollection, "account", "account_id")
	debitField := e.field(testJournalLinesCollection, "debit_cents")
	creditField := e.field(testJournalLinesCollection, "credit_cents")
	memoField := e.optionalField(testJournalLinesCollection, "memo")
	for _, line := range e.entryLines(entry) {
		lineState := journalLineState{
			Account: line.GetString(accountField),
			Debit:   int64(line.GetInt(debitField)),
			Credit:  int64(line.GetInt(creditField)),
		}
		if memoField != "" {
			lineState.Memo = line.GetString(memoField)
		}
		state.Lines[line.Id] = lineState
	}

	return journalSnapshot{Counts: counts, Sequences: sequences, Balances: balances, Entry: state}
}

func requireSnapshotEqual(t *testing.T, before, after journalSnapshot, label string) {
	t.Helper()
	if !reflect.DeepEqual(before, after) {
		t.Fatalf("%s changed across the rolled-back command:\nbefore=%#v\nafter=%#v", label, before, after)
	}
}

// ---------------------------------------------------------------------------
// 1. Successful draft/create and post, exact normal-balance caches, idempotency
// ---------------------------------------------------------------------------

func TestJournalCreatePostBalancesAndIdempotency(t *testing.T) {
	env := newJournalEnv(t)
	service := ledger.NewService(env.app, env.access)

	bank := env.createAccount(env.company, 1001, "1000", "Operating Bank", "asset", "bank", "debit")
	sales := env.createAccount(env.company, 4000, "4000", "Sales Revenue", "income", "income", "credit")
	taxPayable := env.createAccount(env.company, 2200, "2200", "Sales Tax Payable", "liability", "tax_payable", "credit")

	command := ledger.Command{
		Action:         ledger.ActionCreateDraft,
		IdempotencyKey: "create-invoice-shaped-journal",
		Date:           "2026-02-15",
		Memo:           "synthetic sale with sales tax",
		Lines: []ledger.LineInput{
			{AccountID: env.accountPublicID(bank), DebitCents: 112_500, Memo: "customer deposit"},
			{AccountID: env.accountPublicID(sales), CreditCents: 100_000, Memo: "taxable sale"},
			{AccountID: env.accountPublicID(taxPayable), CreditCents: 12_500, Memo: "sales tax"},
		},
	}

	draft, err := execute(t, service, env.actor, env.company.Id, command)
	requireNoError(t, err, "create balanced draft")

	if draft.EntryID <= 0 {
		t.Fatalf("created entry public ID = %d, want > 0", draft.EntryID)
	}
	if draft.EntryNo == "" {
		t.Fatal("created entry number is empty")
	}
	if draft.Posted {
		t.Fatal("new draft reported Posted=true")
	}
	if draft.Replayed {
		t.Fatal("first create reported Replayed=true")
	}
	if draft.Revision < 1 {
		t.Fatalf("created revision = %d, want >= 1", draft.Revision)
	}

	entry := env.entry(draft.EntryID)
	if env.posted(entry) {
		t.Fatal("stored entry is posted after ActionCreateDraft")
	}
	if got := env.revision(entry); got != draft.Revision {
		t.Fatalf("stored revision = %d, create result revision = %d", got, draft.Revision)
	}
	if got := env.entryNo(entry); got != draft.EntryNo {
		t.Fatalf("stored entry number = %q, create result = %q", got, draft.EntryNo)
	}

	lines := env.entryLines(entry)
	if len(lines) != 3 {
		t.Fatalf("stored line count = %d, want 3", len(lines))
	}
	var debits, credits int64
	for _, line := range lines {
		debits += int64(line.GetInt(env.field(testJournalLinesCollection, "debit_cents")))
		credits += int64(line.GetInt(env.field(testJournalLinesCollection, "credit_cents")))
	}
	if debits != 112_500 || credits != 112_500 {
		t.Fatalf("stored draft debits/credits = %d/%d, want 112500/112500", debits, credits)
	}

	// A draft must not move any normal-balance cache.
	for _, account := range []*core.Record{bank, sales, taxPayable} {
		if balance := env.accountBalance(account); balance != 0 {
			t.Fatalf("draft changed account %s balance to %d, want 0", account.GetString("code"), balance)
		}
	}

	// An exact retry replays the stored result without writing anything.
	countsBeforeReplay := env.snapshot(entry, bank, sales, taxPayable).Counts
	replay, err := execute(t, service, env.actor, env.company.Id, command)
	requireNoError(t, err, "replay identical create")
	if !replay.Replayed {
		t.Fatal("identical create retry did not report Replayed=true")
	}
	if replay.EntryID != draft.EntryID || replay.EntryNo != draft.EntryNo || replay.Revision != draft.Revision || replay.Posted != draft.Posted {
		t.Fatalf("replayed create result = %+v, want stored result %+v", replay, draft)
	}
	countsAfterReplay := env.snapshot(env.entry(draft.EntryID), bank, sales, taxPayable).Counts
	if !reflect.DeepEqual(countsBeforeReplay, countsAfterReplay) {
		t.Fatalf("identical create retry wrote records: before=%v after=%v", countsBeforeReplay, countsAfterReplay)
	}

	// Reusing the key with a different canonical body is a conflict.
	changed := command
	changed.Memo = "different synthetic memo"
	_, err = execute(t, service, env.actor, env.company.Id, changed)
	requireErrorIs(t, err, ledger.ErrJournalConflict, "changed body under an existing idempotency key")
	stored := env.entry(draft.EntryID)
	if got := stored.GetString(env.field(testJournalEntriesCollection, "memo")); got != command.Memo {
		t.Fatalf("conflicting retry changed stored memo to %q, want %q", got, command.Memo)
	}
	if got := len(env.entryLines(stored)); got != 3 {
		t.Fatalf("conflicting retry changed stored line count to %d, want 3", got)
	}

	// Post with the current revision.
	post := ledger.Command{
		Action:         ledger.ActionPost,
		EntryID:        draft.EntryID,
		Revision:       draft.Revision,
		IdempotencyKey: "post-invoice-shaped-journal",
	}
	posted, err := execute(t, service, env.actor, env.company.Id, post)
	requireNoError(t, err, "post draft")
	if !posted.Posted {
		t.Fatal("post result reported Posted=false")
	}
	if posted.EntryID != draft.EntryID {
		t.Fatalf("posted entry ID = %d, want %d", posted.EntryID, draft.EntryID)
	}
	if posted.EntryNo != draft.EntryNo {
		t.Fatalf("posting changed entry number from %q to %q", draft.EntryNo, posted.EntryNo)
	}
	if posted.Revision <= draft.Revision {
		t.Fatalf("post revision = %d, want > draft revision %d", posted.Revision, draft.Revision)
	}

	postedEntry := env.entry(draft.EntryID)
	if !env.posted(postedEntry) {
		t.Fatal("stored entry is not posted after ActionPost")
	}
	if got := env.revision(postedEntry); got != posted.Revision {
		t.Fatalf("stored posted revision = %d, result = %d", got, posted.Revision)
	}

	// Exact normal balances: debit-normal asset is positive on its debit side;
	// credit-normal income and liability are positive on their credit side.
	wantBalances := map[string]int64{
		"1000": 112_500,
		"4000": 100_000,
		"2200": 12_500,
	}
	for _, account := range []*core.Record{bank, sales, taxPayable} {
		code := account.GetString("code")
		if got := env.accountBalance(account); got != wantBalances[code] {
			t.Fatalf("account %s normal balance = %d, want %d", code, got, wantBalances[code])
		}
	}

	// Replaying the exact post is a no-op; changing its canonical body conflicts.
	countsBeforePostReplay := env.snapshot(postedEntry, bank, sales, taxPayable).Counts
	postReplay, err := execute(t, service, env.actor, env.company.Id, post)
	requireNoError(t, err, "replay identical post")
	if !postReplay.Replayed {
		t.Fatal("identical post retry did not report Replayed=true")
	}
	if postReplay.EntryID != posted.EntryID || postReplay.Revision != posted.Revision || !postReplay.Posted {
		t.Fatalf("replayed post result = %+v, want %+v", postReplay, posted)
	}
	countsAfterPostReplay := env.snapshot(env.entry(draft.EntryID), bank, sales, taxPayable).Counts
	if !reflect.DeepEqual(countsBeforePostReplay, countsAfterPostReplay) {
		t.Fatalf("identical post retry wrote records: before=%v after=%v", countsBeforePostReplay, countsAfterPostReplay)
	}

	// Drafts can be saved and edited before the amounts balance. Only posted
	// journals contribute to account balances.
	unbalanced := ledger.Command{
		Action:         ledger.ActionCreateDraft,
		IdempotencyKey: "unbalanced-journal",
		Date:           "2026-02-16",
		Memo:           "synthetic unbalanced entry",
		Lines: []ledger.LineInput{
			{AccountID: env.accountPublicID(bank), DebitCents: 10_000},
			{AccountID: env.accountPublicID(sales), CreditCents: 9_999},
		},
	}
	incomplete, err := execute(t, service, env.actor, env.company.Id, unbalanced)
	requireNoError(t, err, "save unbalanced draft")
	edit := unbalanced
	edit.Action = ledger.ActionUpdate
	edit.EntryID = incomplete.EntryID
	edit.Revision = incomplete.Revision
	edit.IdempotencyKey = "edit-unbalanced-draft"
	edit.Lines[1].CreditCents = 9_998
	incomplete, err = execute(t, service, env.actor, env.company.Id, edit)
	requireNoError(t, err, "edit unbalanced draft")
	if incomplete.Posted || env.accountBalance(bank) != wantBalances["1000"] ||
		env.accountBalance(sales) != wantBalances["4000"] {
		t.Fatalf("draft changed posted balances: %+v", incomplete)
	}

	tryPost := ledger.Command{
		Action: ledger.ActionPost, EntryID: incomplete.EntryID,
		Revision: incomplete.Revision, IdempotencyKey: "post-unbalanced-draft",
	}
	before := env.snapshot(env.entry(incomplete.EntryID), bank, sales, taxPayable)
	_, err = execute(t, service, env.actor, env.company.Id, tryPost)
	requireErrorIs(t, err, ledger.ErrUnbalanced, "post unbalanced draft")
	after := env.snapshot(env.entry(incomplete.EntryID), bank, sales, taxPayable)
	if !reflect.DeepEqual(before, after) {
		t.Fatalf("unbalanced post mutated the draft or ledger: before=%+v after=%+v", before, after)
	}

	edit.EntryID = posted.EntryID
	edit.Revision = posted.Revision
	edit.IdempotencyKey = "edit-posted-to-unbalanced"
	before = env.snapshot(env.entry(posted.EntryID), bank, sales, taxPayable)
	_, err = execute(t, service, env.actor, env.company.Id, edit)
	requireErrorIs(t, err, ledger.ErrUnbalanced, "edit posted journal to an unbalanced state")
	after = env.snapshot(env.entry(posted.EntryID), bank, sales, taxPayable)
	if !reflect.DeepEqual(before, after) {
		t.Fatalf("unbalanced posted edit mutated the ledger: before=%+v after=%+v", before, after)
	}
}

func TestJournalReverseAndVoidBalanceEffects(t *testing.T) {
	env := newJournalEnv(t)
	service := ledger.NewService(env.app, env.access)
	bank := env.createAccount(env.company, 1001, "1000", "Operating Bank", "asset", "bank", "debit")
	sales := env.createAccount(env.company, 4000, "4000", "Sales Revenue", "income", "income", "credit")

	run := func(cmd ledger.Command) ledger.Result {
		t.Helper()
		result, err := execute(t, service, env.actor, env.company.Id, cmd)
		requireNoError(t, err, string(cmd.Action))
		return result
	}
	postDraft := func(entry ledger.Result) ledger.Result {
		t.Helper()
		return run(ledger.Command{Action: ledger.ActionPost, EntryID: entry.EntryID, Revision: entry.Revision})
	}
	postOriginal := func() ledger.Result {
		t.Helper()
		return postDraft(run(ledger.Command{
			Action: ledger.ActionCreateDraft, Date: "2026-02-15",
			Lines: balancedTwoLine(env.accountPublicID(bank), env.accountPublicID(sales), 1250),
		}))
	}
	checkBalances := func(want int64) {
		t.Helper()
		for _, account := range []*core.Record{bank, sales} {
			if got := env.accountBalance(account); got != want {
				t.Fatalf("account %s balance = %d, want %d", account.GetString("code"), got, want)
			}
		}
	}

	original := postOriginal()
	draftReversal := run(ledger.Command{
		Action: ledger.ActionReverse, EntryID: original.EntryID,
		Revision: original.Revision, Date: "2026-03-01",
	})
	storedOriginal := env.entry(original.EntryID)
	if draftReversal.Posted || storedOriginal.GetString("reversed_by_entry") != "" ||
		env.revision(storedOriginal) != original.Revision {
		t.Fatal("creating an accrual reversal changed the posted original")
	}
	checkBalances(1250)
	reversal := postDraft(draftReversal)
	storedOriginal = env.entry(original.EntryID)
	if storedOriginal.GetString("reversed_by_entry") != env.entry(reversal.EntryID).Id ||
		storedOriginal.GetString("voided_at") != "" {
		t.Fatal("posting the reversal should link the original and leave it unvoided")
	}
	checkBalances(0)

	original = postOriginal()
	voided := run(ledger.Command{
		Action: ledger.ActionVoid, EntryID: original.EntryID,
		Revision: original.Revision, Date: "2026-03-01",
	})
	storedOriginal = env.entry(original.EntryID)
	storedReversal := env.entry(voided.ReversalID)
	if storedOriginal.GetString("voided_at") == "" || !env.posted(storedReversal) ||
		storedOriginal.GetString("reversed_by_entry") != storedReversal.Id ||
		storedReversal.GetString("reverses_entry") != storedOriginal.Id {
		t.Fatal("void did not commit both reversal links and posting state")
	}
	checkBalances(0)
}

// ---------------------------------------------------------------------------
// 2. Revision checks and tenant isolation
// ---------------------------------------------------------------------------

func TestJournalRevisionAndTenantIsolation(t *testing.T) {
	env := newJournalEnv(t)
	service := ledger.NewService(env.app, env.access)

	bank := env.createAccount(env.company, 1001, "1000", "Operating Bank", "asset", "bank", "debit")
	sales := env.createAccount(env.company, 4000, "4000", "Sales Revenue", "income", "income", "credit")

	draft, err := execute(t, service, env.actor, env.company.Id, ledger.Command{
		Action:         ledger.ActionCreateDraft,
		IdempotencyKey: "revision-tenant-draft",
		Date:           "2026-03-01",
		Memo:           "original memo",
		Lines:          balancedTwoLine(env.accountPublicID(bank), env.accountPublicID(sales), 25_000),
	})
	requireNoError(t, err, "create draft for revision tests")

	// A future revision is stale/conflicting and must not mutate the entry.
	_, err = execute(t, service, env.actor, env.company.Id, ledger.Command{
		Action:         ledger.ActionUpdate,
		EntryID:        draft.EntryID,
		Revision:       draft.Revision + 1,
		Date:           "2026-03-02",
		Memo:           "stale revision write",
		Lines:          balancedTwoLine(env.accountPublicID(bank), env.accountPublicID(sales), 10_000),
		IdempotencyKey: "stale-revision-update",
	})
	requireErrorIs(t, err, ledger.ErrJournalConflict, "update with a future revision")

	entry := env.entry(draft.EntryID)
	if got := env.revision(entry); got != draft.Revision {
		t.Fatalf("stale update changed revision to %d, want %d", got, draft.Revision)
	}
	if got := entry.GetString(env.field(testJournalEntriesCollection, "memo")); got != "original memo" {
		t.Fatalf("stale update changed memo to %q", got)
	}
	if got := len(env.entryLines(entry)); got != 2 {
		t.Fatalf("stale update changed line count to %d, want 2", got)
	}

	// The current revision is accepted and advances the revision.
	updated, err := execute(t, service, env.actor, env.company.Id, ledger.Command{
		Action:         ledger.ActionUpdate,
		EntryID:        draft.EntryID,
		Revision:       draft.Revision,
		Date:           "2026-03-02",
		Memo:           "updated memo",
		Lines:          balancedTwoLine(env.accountPublicID(bank), env.accountPublicID(sales), 40_000),
		IdempotencyKey: "current-revision-update",
	})
	requireNoError(t, err, "update with the current revision")
	if updated.EntryID != draft.EntryID {
		t.Fatalf("update changed entry public ID from %d to %d", draft.EntryID, updated.EntryID)
	}
	if updated.Revision <= draft.Revision {
		t.Fatalf("updated revision = %d, want > %d", updated.Revision, draft.Revision)
	}
	if updated.Posted {
		t.Fatal("updating a draft reported Posted=true")
	}

	// Posting with the now-stale revision conflicts and leaves the entry a draft.
	_, err = execute(t, service, env.actor, env.company.Id, ledger.Command{
		Action:         ledger.ActionPost,
		EntryID:        draft.EntryID,
		Revision:       draft.Revision,
		IdempotencyKey: "stale-revision-post",
	})
	requireErrorIs(t, err, ledger.ErrJournalConflict, "post with a stale revision")
	if env.posted(env.entry(draft.EntryID)) {
		t.Fatal("stale-revision post changed the stored entry to posted")
	}

	// A second company and its account IDs are invisible to company A.
	companyB := env.createCompany("Journal Beta Ltd", "journal-beta")
	env.addMembership(companyB, env.staff)
	actorB := env.authorize(companyB)
	bankB := env.createAccount(companyB, 9001, "1000", "Beta Bank", "asset", "bank", "debit")
	salesB := env.createAccount(companyB, 9400, "4000", "Beta Sales", "income", "income", "credit")

	countsBeforeForeignAccount := env.snapshot(env.entry(draft.EntryID), bank, sales).Counts
	_, err = execute(t, service, env.actor, env.company.Id, ledger.Command{
		Action:         ledger.ActionCreateDraft,
		IdempotencyKey: "foreign-account-create",
		Date:           "2026-03-03",
		Memo:           "synthetic foreign account attempt",
		Lines:          balancedTwoLine(env.accountPublicID(bankB), env.accountPublicID(salesB), 5_000),
	})
	requireJournalError(t, err, "create using another company's account public IDs",
		ledger.ErrInvalidCommand,
		ledger.ErrJournalNotFound,
		access.ErrCrossTenantRecord,
		access.ErrAccessDenied,
	)
	countsAfterForeignAccount := env.snapshot(env.entry(draft.EntryID), bank, sales).Counts
	if !reflect.DeepEqual(countsBeforeForeignAccount, countsAfterForeignAccount) {
		t.Fatalf("foreign-account create wrote records: before=%v after=%v", countsBeforeForeignAccount, countsAfterForeignAccount)
	}

	// Create a real draft under company B, then try to address its public ID
	// from company A. It must behave exactly like a missing entry.
	draftB, err := execute(t, service, actorB, companyB.Id, ledger.Command{
		Action:         ledger.ActionCreateDraft,
		IdempotencyKey: "beta-draft",
		Date:           "2026-03-04",
		Memo:           "beta synthetic memo",
		Lines:          balancedTwoLine(env.accountPublicID(bankB), env.accountPublicID(salesB), 7_500),
	})
	requireNoError(t, err, "create company B draft")

	_, err = execute(t, service, env.actor, env.company.Id, ledger.Command{
		Action:         ledger.ActionUpdate,
		EntryID:        draftB.EntryID,
		Revision:       draftB.Revision,
		Date:           "2026-03-05",
		Memo:           "cross-tenant update",
		Lines:          balancedTwoLine(env.accountPublicID(bank), env.accountPublicID(sales), 1_000),
		IdempotencyKey: "cross-tenant-update",
	})
	requireJournalError(t, err, "update another company's entry public ID",
		ledger.ErrJournalNotFound,
		access.ErrCrossTenantRecord,
		access.ErrAccessDenied,
	)

	_, err = execute(t, service, env.actor, env.company.Id, ledger.Command{
		Action:         ledger.ActionPost,
		EntryID:        draftB.EntryID,
		Revision:       draftB.Revision,
		IdempotencyKey: "cross-tenant-post",
	})
	requireJournalError(t, err, "post another company's entry public ID",
		ledger.ErrJournalNotFound,
		access.ErrCrossTenantRecord,
		access.ErrAccessDenied,
	)

	storedB := env.entryForCompany(companyB, draftB.EntryID)
	if env.posted(storedB) {
		t.Fatal("cross-tenant post changed company B's draft to posted")
	}
	if got := env.revision(storedB); got != draftB.Revision {
		t.Fatalf("cross-tenant attempt changed company B's revision to %d, want %d", got, draftB.Revision)
	}
	if got := len(env.entryLines(storedB)); got != 2 {
		t.Fatalf("cross-tenant attempt changed company B's line count to %d, want 2", got)
	}
}

// ---------------------------------------------------------------------------
// 3. Period lock
// ---------------------------------------------------------------------------

func TestJournalPeriodLockRejectsPostingAtBoundary(t *testing.T) {
	env := newJournalEnv(t)
	service := ledger.NewService(env.app, env.access)

	bank := env.createAccount(env.company, 1001, "1000", "Operating Bank", "asset", "bank", "debit")
	sales := env.createAccount(env.company, 4000, "4000", "Sales Revenue", "income", "income", "credit")

	lockedDraft, err := execute(t, service, env.actor, env.company.Id, ledger.Command{
		Action:         ledger.ActionCreateDraft,
		IdempotencyKey: "locked-period-draft",
		Date:           "2026-01-31",
		Memo:           "synthetic entry inside the closed period",
		Lines:          balancedTwoLine(env.accountPublicID(bank), env.accountPublicID(sales), 15_000),
	})
	requireNoError(t, err, "create draft before locking the period")

	env.setCompanyLockDate("2026-01-31")

	before := env.snapshot(env.entry(lockedDraft.EntryID), bank, sales)
	_, err = execute(t, service, env.actor, env.company.Id, ledger.Command{
		Action:         ledger.ActionPost,
		EntryID:        lockedDraft.EntryID,
		Revision:       lockedDraft.Revision,
		IdempotencyKey: "locked-period-post",
	})
	requireErrorIs(t, err, ledger.ErrPeriodLocked, "post dated on the lock-date boundary")
	after := env.snapshot(env.entry(lockedDraft.EntryID), bank, sales)
	requireSnapshotEqual(t, before, after, "locked-period rejection")

	// The lock date is inclusive, so the next calendar day remains open.
	openDraft, err := execute(t, service, env.actor, env.company.Id, ledger.Command{
		Action:         ledger.ActionCreateDraft,
		IdempotencyKey: "open-period-draft",
		Date:           "2026-02-01",
		Memo:           "synthetic entry after the closed period",
		Lines:          balancedTwoLine(env.accountPublicID(bank), env.accountPublicID(sales), 20_000),
	})
	requireNoError(t, err, "create draft after the lock date")
	posted, err := execute(t, service, env.actor, env.company.Id, ledger.Command{
		Action:         ledger.ActionPost,
		EntryID:        openDraft.EntryID,
		Revision:       openDraft.Revision,
		IdempotencyKey: "open-period-post",
	})
	requireNoError(t, err, "post the day after the lock date")
	if !posted.Posted {
		t.Fatal("post after the lock date reported Posted=false")
	}
	if got := env.accountBalance(bank); got != 20_000 {
		t.Fatalf("open-period asset balance = %d, want 20000", got)
	}
	if got := env.accountBalance(sales); got != 20_000 {
		t.Fatalf("open-period income balance = %d, want 20000", got)
	}
}

// ---------------------------------------------------------------------------
// 4. Concurrent posting
// ---------------------------------------------------------------------------

func TestJournalConcurrentPostingCommitsExactlyOnce(t *testing.T) {
	env := newJournalEnv(t)
	service := ledger.NewService(env.app, env.access)

	bank := env.createAccount(env.company, 1001, "1000", "Operating Bank", "asset", "bank", "debit")
	sales := env.createAccount(env.company, 4000, "4000", "Sales Revenue", "income", "income", "credit")

	draft, err := execute(t, service, env.actor, env.company.Id, ledger.Command{
		Action:         ledger.ActionCreateDraft,
		IdempotencyKey: "concurrent-draft",
		Date:           "2026-04-01",
		Memo:           "synthetic concurrent posting",
		Lines:          balancedTwoLine(env.accountPublicID(bank), env.accountPublicID(sales), 33_000),
	})
	requireNoError(t, err, "create draft for concurrent posting")

	before := env.snapshot(env.entry(draft.EntryID), bank, sales)

	const workers = 6
	results := make([]ledger.Result, workers)
	errs := make([]error, workers)
	commands := make([]ledger.Command, workers)
	for i := 0; i < workers; i++ {
		commands[i] = ledger.Command{
			Action:         ledger.ActionPost,
			EntryID:        draft.EntryID,
			Revision:       draft.Revision,
			IdempotencyKey: fmt.Sprintf("concurrent-post-%d", i),
		}
	}

	start := make(chan struct{})
	var wait sync.WaitGroup
	for i := 0; i < workers; i++ {
		wait.Add(1)
		go func(i int) {
			defer wait.Done()
			<-start
			results[i], errs[i] = service.Execute(context.Background(), env.actor, env.company.Id, commands[i])
		}(i)
	}
	close(start)
	wait.Wait()

	successes := 0
	winner := -1
	for i, err := range errs {
		if err == nil {
			successes++
			winner = i
			continue
		}
		if !errors.Is(err, ledger.ErrJournalConflict) &&
			!errors.Is(err, ledger.ErrJournalNotFound) &&
			!isBusyError(err) {
			t.Fatalf("concurrent post %d failed unexpectedly: %v", i, err)
		}
	}
	if successes != 1 {
		t.Fatalf("concurrent posting succeeded %d times, want exactly 1; errors=%v", successes, errs)
	}
	if !results[winner].Posted {
		t.Fatalf("winning concurrent post result = %+v, want Posted=true", results[winner])
	}

	entry := env.entry(draft.EntryID)
	if !env.posted(entry) {
		t.Fatal("entry is not posted after the concurrent winner")
	}
	if got := env.revision(entry); got <= draft.Revision {
		t.Fatalf("posted revision = %d, want > %d", got, draft.Revision)
	}
	if got := len(env.entryLines(entry)); got != 2 {
		t.Fatalf("posted line count = %d, want 2; concurrent posting duplicated lines", got)
	}

	after := env.snapshot(entry, bank, sales)
	if got, want := after.Counts[testJournalEntriesCollection], before.Counts[testJournalEntriesCollection]; got != want {
		t.Fatalf("journal entry rows after concurrent post = %d, want %d", got, want)
	}
	if got, want := after.Counts[testJournalLinesCollection], before.Counts[testJournalLinesCollection]; got != want {
		t.Fatalf("journal line rows after concurrent post = %d, want %d", got, want)
	}
	if got, want := after.Counts[testAuditCollection], before.Counts[testAuditCollection]+1; got != want {
		t.Fatalf("audit rows after concurrent post = %d, want %d", got, want)
	}
	if got, want := after.Counts[testOutboxCollection], before.Counts[testOutboxCollection]+1; got != want {
		t.Fatalf("outbox rows after concurrent post = %d, want %d", got, want)
	}
	if got, want := after.Counts[testCommandResultsCollection], before.Counts[testCommandResultsCollection]+1; got != want {
		t.Fatalf("command-result rows after concurrent post = %d, want %d", got, want)
	}
	if got := env.accountBalance(bank); got != 33_000 {
		t.Fatalf("concurrent asset balance = %d, want 33000", got)
	}
	if got := env.accountBalance(sales); got != 33_000 {
		t.Fatalf("concurrent income balance = %d, want 33000", got)
	}

	// The winning command's stored result is replayed, not applied twice.
	replayed, err := service.Execute(context.Background(), env.actor, env.company.Id, commands[winner])
	requireNoError(t, err, "replay winning concurrent post")
	if !replayed.Replayed || !replayed.Posted {
		t.Fatalf("winning post replay = %+v, want Replayed=true and Posted=true", replayed)
	}
	final := env.snapshot(env.entry(draft.EntryID), bank, sales)
	requireSnapshotEqual(t, after, final, "winning post replay")
}

// ---------------------------------------------------------------------------
// 5. Failure atomicity at the outbox write boundary
// ---------------------------------------------------------------------------

func TestJournalFailedOutboxSaveRollsBackRecordsAuditOutboxAndCaches(t *testing.T) {
	env := newJournalEnv(t)
	service := ledger.NewService(env.app, env.access)

	bank := env.createAccount(env.company, 1001, "1000", "Operating Bank", "asset", "bank", "debit")
	sales := env.createAccount(env.company, 4000, "4000", "Sales Revenue", "income", "income", "credit")

	draft, err := execute(t, service, env.actor, env.company.Id, ledger.Command{
		Action:         ledger.ActionCreateDraft,
		IdempotencyKey: "atomicity-draft",
		Date:           "2026-05-01",
		Memo:           "synthetic atomicity draft",
		Lines:          balancedTwoLine(env.accountPublicID(bank), env.accountPublicID(sales), 44_000),
	})
	requireNoError(t, err, "create draft before failure injection")

	entry := env.entry(draft.EntryID)
	before := env.snapshot(entry, bank, sales)

	// Fail only the outbox record creation. The service must perform that write
	// inside its transaction, so the posted flag, audit row, command result,
	// sequence allocation and balance caches all have to roll back together.
	var fired bool
	var firedMu sync.Mutex
	outboxHook := env.app.OnRecordCreate(testOutboxCollection)
	hookID := outboxHook.BindFunc(func(_ *core.RecordEvent) error {
		firedMu.Lock()
		fired = true
		firedMu.Unlock()
		return errors.New("synthetic test failure: ll_outbox save rejected")
	})
	t.Cleanup(func() {
		outboxHook.Unbind(hookID)
	})

	post := ledger.Command{
		Action:         ledger.ActionPost,
		EntryID:        draft.EntryID,
		Revision:       draft.Revision,
		IdempotencyKey: "atomicity-post",
	}
	_, err = execute(t, service, env.actor, env.company.Id, post)
	if err == nil {
		t.Fatal("post succeeded even though the injected ll_outbox save failed")
	}
	outboxHook.Unbind(hookID)
	firedMu.Lock()
	hookFired := fired
	firedMu.Unlock()
	if !hookFired {
		t.Fatalf("ll_outbox OnRecordCreate hook never fired; the command did not reach the atomic outbox boundary (error=%v)", err)
	}

	after := env.snapshot(env.entry(draft.EntryID), bank, sales)
	requireSnapshotEqual(t, before, after, "failed outbox transaction")

	// The retry with the same idempotency key must not be poisoned by the rolled-
	// back idempotency result, and must now commit exactly once.
	posted, err := execute(t, service, env.actor, env.company.Id, post)
	requireNoError(t, err, "retry atomicity post without the injected failure")
	if posted.Replayed {
		t.Fatal("rolled-back post was incorrectly replayed; its command result should not have committed")
	}
	if !posted.Posted {
		t.Fatal("retried post reported Posted=false")
	}
	final := env.snapshot(env.entry(draft.EntryID), bank, sales)
	if final.Counts[testJournalEntriesCollection] != before.Counts[testJournalEntriesCollection] {
		t.Fatalf("journal entries after retry = %d, want %d", final.Counts[testJournalEntriesCollection], before.Counts[testJournalEntriesCollection])
	}
	if final.Counts[testJournalLinesCollection] != before.Counts[testJournalLinesCollection] {
		t.Fatalf("journal lines after retry = %d, want %d", final.Counts[testJournalLinesCollection], before.Counts[testJournalLinesCollection])
	}
	if got, want := final.Counts[testAuditCollection], before.Counts[testAuditCollection]+1; got != want {
		t.Fatalf("audit rows after retry = %d, want %d", got, want)
	}
	if got, want := final.Counts[testOutboxCollection], before.Counts[testOutboxCollection]+1; got != want {
		t.Fatalf("outbox rows after retry = %d, want %d", got, want)
	}
	if got, want := final.Counts[testCommandResultsCollection], before.Counts[testCommandResultsCollection]+1; got != want {
		t.Fatalf("command-result rows after retry = %d, want %d", got, want)
	}
	if got := env.accountBalance(bank); got != 44_000 {
		t.Fatalf("asset balance after retry = %d, want 44000", got)
	}
	if got := env.accountBalance(sales); got != 44_000 {
		t.Fatalf("income balance after retry = %d, want 44000", got)
	}
}
