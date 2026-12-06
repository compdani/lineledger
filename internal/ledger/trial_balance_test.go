package ledger_test

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"testing"

	"ganigeorgiev.com/pocketbase/pocketbase/core"

	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/ledger"
)

// ---------------------------------------------------------------------------
// Trial balance fixture helpers
// ---------------------------------------------------------------------------

type trialBalanceRawLine struct {
	account *core.Record
	debit   int64
	credit  int64
}

// saveRawPostedEntry inserts a posted journal header and its posted lines
// directly. It intentionally bypasses the command service so overflow fixtures
// can exceed the account balance-cache range while still using the migrated
// schema.
func saveRawPostedEntry(
	t *testing.T,
	env *journalEnv,
	company *core.Record,
	publicID int64,
	entryNo string,
	date string,
	lines []trialBalanceRawLine,
) *core.Record {
	t.Helper()

	entry := core.NewRecord(env.collection(testJournalEntriesCollection))
	entry.Set("public_id", publicID)
	entry.Set("company", company.Id)
	entry.Set("entry_no", entryNo)
	entry.Set("entry_date", date)
	entry.Set("is_posted", true)
	entry.Set("revision", int64(1))
	env.save(entry, "synthetic raw posted journal entry")

	for i, line := range lines {
		record := core.NewRecord(env.collection(testJournalLinesCollection))
		record.Set("public_id", publicID*100+int64(i))
		record.Set("company", company.Id)
		record.Set("journal_entry", entry.Id)
		record.Set("account", line.account.Id)
		record.Set("debit_cents", line.debit)
		record.Set("credit_cents", line.credit)
		record.Set("line_order", i)
		record.Set("is_posted", true)
		record.Set("entry_date", date)
		env.save(record, "synthetic raw posted journal line")
	}

	return entry
}

func authorizeTrialBalanceStaff(
	t *testing.T,
	env *journalEnv,
	staff *core.Record,
	company *core.Record,
) *access.Principal {
	t.Helper()

	base, err := env.access.ResolvePrincipal(env.app, staff)
	if err != nil {
		t.Fatalf("resolve staff principal: %v", err)
	}
	tenant, err := env.access.AuthorizeCompanyByID(env.app, base, company.Id, access.CompanyAuthOptions{})
	if err != nil {
		t.Fatalf("authorize staff principal for company %q: %v", company.GetString("slug"), err)
	}
	return tenant.Principal
}

func addTrialBalanceMembership(
	t *testing.T,
	env *journalEnv,
	company *core.Record,
	staff *core.Record,
	role auth.CompanyRole,
	sections []string,
) {
	t.Helper()

	record := core.NewRecord(env.collection(auth.CollectionCompanyMembers))
	record.Set("company", company.Id)
	record.Set("user", staff.Id)
	record.Set("role", string(role))
	record.Set("sections", sections)
	record.Set("active", true)
	env.save(record, "synthetic trial-balance membership")
}

func trialBalanceAccountsByCode(report ledger.TrialBalance) map[string]ledger.TrialBalanceAccount {
	out := make(map[string]ledger.TrialBalanceAccount, len(report.Accounts))
	for _, account := range report.Accounts {
		out[account.Code] = account
	}
	return out
}

// ---------------------------------------------------------------------------
// Scope, as-of boundaries, ordering, drafts and zero rows
// ---------------------------------------------------------------------------

func TestTrialBalanceAsOfScopeOrderingAndExclusion(t *testing.T) {
	env := newJournalEnv(t)
	service := ledger.NewService(env.app, env.access)

	// Public IDs intentionally do not follow code order so the test proves the
	// report orders by code and then public ID.
	bank := env.createAccount(env.company, 3000, "1000", "Operating Bank", "asset", "bank", "debit")
	expense := env.createAccount(env.company, 2000, "2000", "Office Expense", "expense", "expense", "debit")
	sales := env.createAccount(env.company, 4000, "4000", "Sales Revenue", "income", "income", "credit")
	idle := env.createAccount(env.company, 1000, "1500", "Undeposited Funds", "asset", "undeposited_funds", "debit")

	post := func(date string, lines []ledger.LineInput) ledger.Result {
		t.Helper()
		draft, err := execute(t, service, env.actor, env.company.Id, ledger.Command{
			Action: ledger.ActionCreateDraft,
			Date:   date,
			Memo:   "synthetic trial balance entry",
			Lines:  lines,
		})
		requireNoError(t, err, "create synthetic draft")
		posted, err := execute(t, service, env.actor, env.company.Id, ledger.Command{
			Action:   ledger.ActionPost,
			EntryID:  draft.EntryID,
			Revision: draft.Revision,
		})
		requireNoError(t, err, "post synthetic draft")
		return posted
	}

	post("2026-01-10", balancedTwoLine(env.accountPublicID(bank), env.accountPublicID(sales), 100_000))
	post("2026-02-15", balancedTwoLine(env.accountPublicID(bank), env.accountPublicID(sales), 50_000))
	post("2026-03-01", []ledger.LineInput{
		{AccountID: env.accountPublicID(expense), DebitCents: 20_000},
		{AccountID: env.accountPublicID(bank), CreditCents: 20_000},
	})

	// A draft must never reach the report.
	_, err := execute(t, service, env.actor, env.company.Id, ledger.Command{
		Action: ledger.ActionCreateDraft,
		Date:   "2026-02-20",
		Memo:   "synthetic draft excluded from trial balance",
		Lines:  balancedTwoLine(env.accountPublicID(bank), env.accountPublicID(sales), 999_999),
	})
	requireNoError(t, err, "create excluded draft")

	// A posted entry after the report date must also be excluded.
	post("2026-04-01", balancedTwoLine(env.accountPublicID(bank), env.accountPublicID(sales), 777_000))

	report, err := service.TrialBalance(context.Background(), env.actor, env.company.Id, "2026-03-31")
	requireNoError(t, err, "load trial balance through 2026-03-31")

	if report.AsOf != "2026-03-31" {
		t.Fatalf("report as_of = %q, want 2026-03-31", report.AsOf)
	}
	wantRows := []ledger.TrialBalanceAccount{
		{
			ID: env.accountPublicID(bank), Code: "1000", Name: "Operating Bank", Type: "asset",
			DebitCents: 130_000,
		},
		{
			ID: env.accountPublicID(expense), Code: "2000", Name: "Office Expense", Type: "expense",
			DebitCents: 20_000,
		},
		{
			ID: env.accountPublicID(sales), Code: "4000", Name: "Sales Revenue", Type: "income",
			CreditCents: 150_000,
		},
	}
	if !reflect.DeepEqual(report.Accounts, wantRows) {
		t.Fatalf("trial balance rows = %#v, want %#v", report.Accounts, wantRows)
	}
	if report.TotalDebitCents != 150_000 || report.TotalCreditCents != 150_000 {
		t.Fatalf(
			"trial balance totals = %d/%d, want 150000/150000",
			report.TotalDebitCents,
			report.TotalCreditCents,
		)
	}
	for _, account := range report.Accounts {
		if account.ID == env.accountPublicID(idle) {
			t.Fatal("account with no posted activity appeared on the trial balance")
		}
	}

	// Inclusive date boundaries: an entry dated on the report date is included;
	// the day before it is not.
	cases := []struct {
		asOf       string
		wantCodes  []string
		wantDebit  ledger.Cents
		wantCredit ledger.Cents
	}{
		{asOf: "2026-01-09", wantCodes: nil, wantDebit: 0, wantCredit: 0},
		{asOf: "2026-01-10", wantCodes: []string{"1000", "4000"}, wantDebit: 100_000, wantCredit: 100_000},
		{asOf: "2026-02-14", wantCodes: []string{"1000", "4000"}, wantDebit: 100_000, wantCredit: 100_000},
		{asOf: "2026-02-15", wantCodes: []string{"1000", "4000"}, wantDebit: 150_000, wantCredit: 150_000},
		{asOf: "2026-02-28", wantCodes: []string{"1000", "4000"}, wantDebit: 150_000, wantCredit: 150_000},
		{asOf: "2026-03-01", wantCodes: []string{"1000", "2000", "4000"}, wantDebit: 150_000, wantCredit: 150_000},
		{asOf: "2026-03-31", wantCodes: []string{"1000", "2000", "4000"}, wantDebit: 150_000, wantCredit: 150_000},
		{asOf: "2026-04-01", wantCodes: []string{"1000", "2000", "4000"}, wantDebit: 927_000, wantCredit: 927_000},
	}
	for _, tc := range cases {
		got, err := service.TrialBalance(context.Background(), env.actor, env.company.Id, tc.asOf)
		requireNoError(t, err, "load trial balance as of "+tc.asOf)
		codes := make([]string, len(got.Accounts))
		for i, account := range got.Accounts {
			codes[i] = account.Code
		}
		if !slices.Equal(codes, tc.wantCodes) {
			t.Fatalf("as_of %s codes = %v, want %v", tc.asOf, codes, tc.wantCodes)
		}
		if got.TotalDebitCents != tc.wantDebit || got.TotalCreditCents != tc.wantCredit {
			t.Fatalf(
				"as_of %s totals = %d/%d, want %d/%d",
				tc.asOf,
				got.TotalDebitCents,
				got.TotalCreditCents,
				tc.wantDebit,
				tc.wantCredit,
			)
		}
	}

	// Repeated reads are deterministic.
	first, err := service.TrialBalance(context.Background(), env.actor, env.company.Id, "2026-03-31")
	requireNoError(t, err, "first deterministic read")
	second, err := service.TrialBalance(context.Background(), env.actor, env.company.Id, "2026-03-31")
	requireNoError(t, err, "second deterministic read")
	if !reflect.DeepEqual(first, second) {
		t.Fatalf("repeated trial balances differ:\nfirst=%#v\nsecond=%#v", first, second)
	}

	if _, err := service.TrialBalance(context.Background(), env.actor, env.company.Id, "2026-02-30"); !errors.Is(err, ledger.ErrInvalidDate) {
		t.Fatalf("invalid as_of error = %v, want ErrInvalidDate", err)
	}
}

// ---------------------------------------------------------------------------
// Zero-net rows, void reversals, draft reversals, and inclusive dates
// ---------------------------------------------------------------------------

func TestTrialBalanceZeroNetVoidReverseAndBoundaries(t *testing.T) {
	env := newJournalEnv(t)
	service := ledger.NewService(env.app, env.access)

	bank := env.createAccount(env.company, 1001, "1000", "Operating Bank", "asset", "bank", "debit")
	sales := env.createAccount(env.company, 4001, "4000", "Sales Revenue", "income", "income", "credit")
	zero := env.createAccount(env.company, 1901, "1900", "Suspense Clearing", "asset", "current_asset", "debit")
	offset := env.createAccount(env.company, 4901, "4900", "Suspense Offset", "income", "other_income", "credit")

	post := func(date string, lines []ledger.LineInput) ledger.Result {
		t.Helper()
		draft, err := execute(t, service, env.actor, env.company.Id, ledger.Command{
			Action: ledger.ActionCreateDraft,
			Date:   date,
			Memo:   "synthetic trial balance lifecycle entry",
			Lines:  lines,
		})
		requireNoError(t, err, "create lifecycle draft")
		posted, err := execute(t, service, env.actor, env.company.Id, ledger.Command{
			Action:   ledger.ActionPost,
			EntryID:  draft.EntryID,
			Revision: draft.Revision,
		})
		requireNoError(t, err, "post lifecycle draft")
		return posted
	}

	// Two posted entries leave both suspense accounts at exactly zero. Laravel
	// filters zero balances, so neither row may appear.
	post("2026-01-05", []ledger.LineInput{
		{AccountID: env.accountPublicID(zero), DebitCents: 5_000},
		{AccountID: env.accountPublicID(offset), CreditCents: 5_000},
	})
	post("2026-01-06", []ledger.LineInput{
		{AccountID: env.accountPublicID(offset), DebitCents: 5_000},
		{AccountID: env.accountPublicID(zero), CreditCents: 5_000},
	})
	report, err := service.TrialBalance(context.Background(), env.actor, env.company.Id, "2026-01-31")
	requireNoError(t, err, "load zero-net trial balance")
	if len(report.Accounts) != 0 || report.TotalDebitCents != 0 || report.TotalCreditCents != 0 {
		t.Fatalf("zero-net activity appeared on the trial balance: %#v", report)
	}

	// Void posts its reversing entry on the void date. The original stays in the
	// balance through the day before; both entries net to zero on the void date.
	original := post("2026-03-05", balancedTwoLine(
		env.accountPublicID(bank), env.accountPublicID(sales), 10_000,
	))
	voided, err := execute(t, service, env.actor, env.company.Id, ledger.Command{
		Action:   ledger.ActionVoid,
		EntryID:  original.EntryID,
		Revision: original.Revision,
		Date:     "2026-03-06",
	})
	requireNoError(t, err, "void synthetic original")

	report, err = service.TrialBalance(context.Background(), env.actor, env.company.Id, "2026-03-05")
	requireNoError(t, err, "load trial balance on original date")
	if got := trialBalanceAccountsByCode(report); got["1000"].DebitCents != 10_000 || got["4000"].CreditCents != 10_000 {
		t.Fatalf("original voided entry not present on its own date: %#v", report.Accounts)
	}
	report, err = service.TrialBalance(context.Background(), env.actor, env.company.Id, "2026-03-06")
	requireNoError(t, err, "load trial balance on void date")
	if len(report.Accounts) != 0 {
		t.Fatalf("void and reversal did not net to zero on %s: %#v", voided.EntryNo, report.Accounts)
	}

	// Accrual reverse creates a draft reversal. Until it is posted the original
	// remains in the balance; posting both nets to zero.
	reverseOriginal := post("2026-03-10", balancedTwoLine(
		env.accountPublicID(bank), env.accountPublicID(sales), 7_000,
	))
	draftReversal, err := execute(t, service, env.actor, env.company.Id, ledger.Command{
		Action:   ledger.ActionReverse,
		EntryID:  reverseOriginal.EntryID,
		Revision: reverseOriginal.Revision,
		Date:     "2026-03-11",
	})
	requireNoError(t, err, "create draft reversal")
	if draftReversal.Posted {
		t.Fatal("accrual reversal was posted immediately")
	}

	report, err = service.TrialBalance(context.Background(), env.actor, env.company.Id, "2026-03-31")
	requireNoError(t, err, "load trial balance before posting reversal draft")
	if got := trialBalanceAccountsByCode(report); got["1000"].DebitCents != 7_000 || got["4000"].CreditCents != 7_000 {
		t.Fatalf("draft reversal changed the trial balance before posting: %#v", report.Accounts)
	}

	_, err = execute(t, service, env.actor, env.company.Id, ledger.Command{
		Action:   ledger.ActionPost,
		EntryID:  draftReversal.EntryID,
		Revision: draftReversal.Revision,
	})
	requireNoError(t, err, "post draft reversal")

	report, err = service.TrialBalance(context.Background(), env.actor, env.company.Id, "2026-03-31")
	requireNoError(t, err, "load trial balance after posting reversal draft")
	if len(report.Accounts) != 0 {
		t.Fatalf("posted reversal did not net the trial balance to zero: %#v", report.Accounts)
	}
}

// ---------------------------------------------------------------------------
// Live tenant and report authorization
// ---------------------------------------------------------------------------

func TestTrialBalanceLiveTenantAndAuthorization(t *testing.T) {
	env := newJournalEnv(t)
	service := ledger.NewService(env.app, env.access)

	bank := env.createAccount(env.company, 1001, "1000", "Operating Bank", "asset", "bank", "debit")
	sales := env.createAccount(env.company, 4001, "4000", "Sales Revenue", "income", "income", "credit")

	draft, err := execute(t, service, env.actor, env.company.Id, ledger.Command{
		Action: ledger.ActionCreateDraft,
		Date:   "2026-05-01",
		Memo:   "synthetic authorization entry",
		Lines:  balancedTwoLine(env.accountPublicID(bank), env.accountPublicID(sales), 12_345),
	})
	requireNoError(t, err, "create authorization draft")
	_, err = execute(t, service, env.actor, env.company.Id, ledger.Command{
		Action:   ledger.ActionPost,
		EntryID:  draft.EntryID,
		Revision: draft.Revision,
	})
	requireNoError(t, err, "post authorization draft")

	report, err := service.TrialBalance(context.Background(), env.actor, env.company.Id, "2026-05-31")
	requireNoError(t, err, "owner reads trial balance")
	if len(report.Accounts) != 2 {
		t.Fatalf("owner trial balance rows = %d, want 2", len(report.Accounts))
	}

	if _, err := service.TrialBalance(context.Background(), nil, env.company.Id, "2026-05-31"); !errors.Is(err, access.ErrInvalidActor) {
		t.Fatalf("nil actor error = %v, want ErrInvalidActor", err)
	}

	// A company without a live membership must deny before any ledger query.
	foreign := env.createCompany("Trial Balance Foreign Ltd", "tb-foreign")
	if _, err := service.TrialBalance(context.Background(), env.actor, foreign.Id, "2026-05-31"); !errors.Is(err, access.ErrAccessDenied) {
		t.Fatalf("foreign company error = %v, want ErrAccessDenied", err)
	}

	// The Laravel trial-balance page is behind the reports section, so an
	// accounting-only custom member must not read it.
	accountingOnly := env.createStaff("trial.accounting@example.test")
	env.acceptCurrentLegal(accountingOnly)
	addTrialBalanceMembership(t, env, env.company, accountingOnly, auth.RoleCustom, []string{string(auth.SectionAccounting)})
	accountingActor := authorizeTrialBalanceStaff(t, env, accountingOnly, env.company)
	if _, err := service.TrialBalance(context.Background(), accountingActor, env.company.Id, "2026-05-31"); !errors.Is(err, access.ErrSectionForbidden) {
		t.Fatalf("accounting-only member error = %v, want ErrSectionForbidden", err)
	}

	// A custom member with the reports section may read it.
	reportsOnly := env.createStaff("trial.reports@example.test")
	env.acceptCurrentLegal(reportsOnly)
	addTrialBalanceMembership(t, env, env.company, reportsOnly, auth.RoleCustom, []string{string(auth.SectionReports)})
	reportsActor := authorizeTrialBalanceStaff(t, env, reportsOnly, env.company)
	if _, err := service.TrialBalance(context.Background(), reportsActor, env.company.Id, "2026-05-31"); err != nil {
		t.Fatalf("reports-section member could not read trial balance: %v", err)
	}

	// Machine callers mirror the MCP tool: reports section enabled plus the
	// accounting:read scope.
	key, err := access.NewAPIKeyPrincipal(env.app, "trial-balance-key", env.company.Id, []string{"accounting:read"})
	requireNoError(t, err, "create accounting:read API key principal")
	if _, err := service.TrialBalance(context.Background(), key, env.company.Id, "2026-05-31"); err != nil {
		t.Fatalf("accounting:read key could not read trial balance: %v", err)
	}

	wrongScope, err := access.NewAPIKeyPrincipal(env.app, "trial-balance-wrong-key", env.company.Id, []string{"customers:read"})
	requireNoError(t, err, "create customers:read API key principal")
	if _, err := service.TrialBalance(context.Background(), wrongScope, env.company.Id, "2026-05-31"); !errors.Is(err, access.ErrPermissionDenied) {
		t.Fatalf("wrong-scope key error = %v, want ErrPermissionDenied", err)
	}

	// Company B data stays in company B even when the same user can read both.
	companyB := env.createCompany("Trial Balance Beta Ltd", "tb-beta")
	staffB := env.createStaff("trial.beta@example.test")
	env.acceptCurrentLegal(staffB)
	env.addMembership(companyB, staffB)
	actorB := authorizeTrialBalanceStaff(t, env, staffB, companyB)

	bankB := env.createAccount(companyB, 9001, "1000", "Beta Bank", "asset", "bank", "debit")
	salesB := env.createAccount(companyB, 9400, "4000", "Beta Sales", "income", "income", "credit")
	draftB, err := execute(t, service, actorB, companyB.Id, ledger.Command{
		Action: ledger.ActionCreateDraft,
		Date:   "2026-05-02",
		Memo:   "synthetic beta authorization entry",
		Lines:  balancedTwoLine(env.accountPublicID(bankB), env.accountPublicID(salesB), 77_000),
	})
	requireNoError(t, err, "create beta draft")
	_, err = execute(t, service, actorB, companyB.Id, ledger.Command{
		Action:   ledger.ActionPost,
		EntryID:  draftB.EntryID,
		Revision: draftB.Revision,
	})
	requireNoError(t, err, "post beta draft")

	reportB, err := service.TrialBalance(context.Background(), actorB, companyB.Id, "2026-05-31")
	requireNoError(t, err, "beta staff reads beta trial balance")
	if len(reportB.Accounts) != 2 ||
		reportB.Accounts[0].ID != env.accountPublicID(bankB) ||
		reportB.Accounts[1].ID != env.accountPublicID(salesB) ||
		reportB.TotalDebitCents != 77_000 ||
		reportB.TotalCreditCents != 77_000 {
		t.Fatalf("beta trial balance leaked or missed rows: %#v", reportB)
	}

	reportA, err := service.TrialBalance(context.Background(), env.actor, env.company.Id, "2026-05-31")
	requireNoError(t, err, "alpha staff rereads alpha trial balance")
	for _, account := range reportA.Accounts {
		if account.ID == env.accountPublicID(bankB) || account.ID == env.accountPublicID(salesB) {
			t.Fatalf("beta account leaked into alpha trial balance: %#v", account)
		}
	}

	// Defense in depth: even a line whose company matches alpha but whose header
	// and account belong to beta must not appear in either report.
	malformed := core.NewRecord(env.collection(testJournalLinesCollection))
	malformed.Set("public_id", int64(777001))
	malformed.Set("company", env.company.Id)
	malformed.Set("journal_entry", env.entryForCompany(companyB, draftB.EntryID).Id)
	malformed.Set("account", bankB.Id)
	malformed.Set("debit_cents", int64(999))
	malformed.Set("credit_cents", int64(0))
	malformed.Set("line_order", 0)
	malformed.Set("is_posted", true)
	malformed.Set("entry_date", "2026-05-02")
	env.save(malformed, "synthetic cross-tenant malformed line")

	reportA, err = service.TrialBalance(context.Background(), env.actor, env.company.Id, "2026-05-31")
	requireNoError(t, err, "alpha trial balance after malformed line")
	if reportA.TotalDebitCents != 12_345 || reportA.TotalCreditCents != 12_345 {
		t.Fatalf("malformed cross-tenant line changed alpha totals: %#v", reportA)
	}
	reportB, err = service.TrialBalance(context.Background(), actorB, companyB.Id, "2026-05-31")
	requireNoError(t, err, "beta trial balance after malformed line")
	if reportB.TotalDebitCents != 77_000 || reportB.TotalCreditCents != 77_000 {
		t.Fatalf("malformed cross-tenant line changed beta totals: %#v", reportB)
	}
}

// ---------------------------------------------------------------------------
// Exact aggregate range checks
// ---------------------------------------------------------------------------

func TestTrialBalanceOverflowReturnsAmountRange(t *testing.T) {
	t.Run("account net", func(t *testing.T) {
		env := newJournalEnv(t)
		service := ledger.NewService(env.app, env.access)

		debitAccount := env.createAccount(env.company, 7001, "7001", "Overflow Debit", "asset", "current_asset", "debit")
		creditAccount := env.createAccount(env.company, 7002, "7002", "Overflow Credit", "income", "income", "credit")

		amount := int64(ledger.MaxSafeCents)
		for i, date := range []string{"2026-01-01", "2026-01-02"} {
			saveRawPostedEntry(t, env, env.company, 900000+int64(i), "OVERFLOW-"+date, date,
				[]trialBalanceRawLine{
					{account: debitAccount, debit: amount},
					{account: creditAccount, credit: amount},
				})
		}

		_, err := service.TrialBalance(context.Background(), env.actor, env.company.Id, "2026-01-31")
		if !errors.Is(err, ledger.ErrAmountRange) {
			t.Fatalf("account net overflow error = %v, want ErrAmountRange", err)
		}
	})

	t.Run("report totals", func(t *testing.T) {
		env := newJournalEnv(t)
		service := ledger.NewService(env.app, env.access)

		debitA := env.createAccount(env.company, 7101, "7101", "Debit A", "asset", "current_asset", "debit")
		creditA := env.createAccount(env.company, 7102, "7102", "Credit A", "income", "income", "credit")
		debitB := env.createAccount(env.company, 7103, "7103", "Debit B", "asset", "current_asset", "debit")
		creditB := env.createAccount(env.company, 7104, "7104", "Credit B", "income", "income", "credit")

		amount := int64(5_000_000_000_000_000)
		saveRawPostedEntry(t, env, env.company, 910001, "TOTAL-1", "2026-02-01", []trialBalanceRawLine{
			{account: debitA, debit: amount},
			{account: creditA, credit: amount},
		})
		saveRawPostedEntry(t, env, env.company, 910002, "TOTAL-2", "2026-02-02", []trialBalanceRawLine{
			{account: debitB, debit: amount},
			{account: creditB, credit: amount},
		})

		// The first date fits within Cents; adding the second entry pushes both
		// report totals past MaxSafeCents while every account net still fits.
		report, err := service.TrialBalance(context.Background(), env.actor, env.company.Id, "2026-02-01")
		requireNoError(t, err, "single total-range trial balance")
		if report.TotalDebitCents != ledger.Cents(amount) || report.TotalCreditCents != ledger.Cents(amount) {
			t.Fatalf("single-entry totals = %d/%d, want %d/%d",
				report.TotalDebitCents, report.TotalCreditCents, amount, amount)
		}

		_, err = service.TrialBalance(context.Background(), env.actor, env.company.Id, "2026-02-02")
		if !errors.Is(err, ledger.ErrAmountRange) {
			t.Fatalf("report total overflow error = %v, want ErrAmountRange", err)
		}
	})
}

// ---------------------------------------------------------------------------
// JSON contract
// ---------------------------------------------------------------------------

func TestTrialBalanceJSONShape(t *testing.T) {
	payload, err := json.Marshal(ledger.TrialBalance{
		AsOf: "2026-06-30",
		Accounts: []ledger.TrialBalanceAccount{{
			ID:          42,
			Code:        "1000",
			Name:        "Operating Bank",
			Type:        "asset",
			DebitCents:  123,
			CreditCents: 0,
		}},
		TotalDebitCents:  123,
		TotalCreditCents: 123,
	})
	requireNoError(t, err, "marshal trial balance")

	var decoded map[string]json.RawMessage
	requireNoError(t, json.Unmarshal(payload, &decoded), "decode trial balance object")
	for _, key := range []string{"as_of", "accounts", "total_debit_cents", "total_credit_cents"} {
		if _, ok := decoded[key]; !ok {
			t.Fatalf("trial balance JSON missing %q: %s", key, payload)
		}
	}

	var rows []map[string]json.RawMessage
	requireNoError(t, json.Unmarshal(decoded["accounts"], &rows), "decode trial balance rows")
	if len(rows) != 1 {
		t.Fatalf("trial balance JSON rows = %d, want 1", len(rows))
	}
	for _, key := range []string{"id", "code", "name", "type", "debit_cents", "credit_cents"} {
		if _, ok := rows[0][key]; !ok {
			t.Fatalf("trial balance row JSON missing %q: %s", key, payload)
		}
	}
}
