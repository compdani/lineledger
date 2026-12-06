package ledger_test

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"

	"github.com/compdani/lineledger/internal/ledger"
)

func TestCheckIntegrityHealthyPostedDraftAndVoid(t *testing.T) {
	env := newJournalEnv(t)
	service := ledger.NewService(env.app, env.access)
	bank := env.createAccount(env.company, 1001, "1000", "Operating Bank", "asset", "bank", "debit")
	sales := env.createAccount(env.company, 4001, "4000", "Sales Revenue", "income", "income", "credit")
	idle := env.createAccount(env.company, 1901, "1900", "Undeposited Funds", "asset", "undeposited_funds", "debit")

	kept := postIntegrity(t, env, service, "2026-04-01", 10_000, bank, sales)
	draft, err := execute(t, service, env.actor, env.company.Id, ledger.Command{
		Action: ledger.ActionCreateDraft,
		Date:   "2026-04-02",
		Memo:   "synthetic integrity draft",
		Lines:  balancedTwoLine(env.accountPublicID(bank), env.accountPublicID(sales), 5_000),
	})
	requireNoError(t, err, "create unbalanced-target draft")
	draftDebit := debitLine(t, env, draft.EntryID)
	execIntegritySQL(t, env, `
		UPDATE journal_lines
		SET debit_cents = debit_cents + 7
		WHERE id = {:id}
	`, dbx.Params{"id": draftDebit.Id})

	voided := postIntegrity(t, env, service, "2026-04-03", 8_000, bank, sales)
	_, err = execute(t, service, env.actor, env.company.Id, ledger.Command{
		Action:   ledger.ActionVoid,
		EntryID:  voided.EntryID,
		Revision: voided.Revision,
		Date:     "2026-04-04",
	})
	requireNoError(t, err, "void posted journal")

	if env.accountBalance(bank) != 10_000 || env.accountBalance(sales) != 10_000 || env.accountBalance(idle) != 0 {
		t.Fatalf("balances before check = bank %d sales %d idle %d, want 10000/10000/0",
			env.accountBalance(bank), env.accountBalance(sales), env.accountBalance(idle))
	}

	report, err := ledger.CheckIntegrity(context.Background(), env.app, env.company.Id)
	requireNoError(t, err, "check healthy ledger")
	assertHealthy(t, report, env.company.Id, 4, 3)
	withNilCtx, err := ledger.CheckIntegrity(nil, env.app, env.company.Id)
	requireNoError(t, err, "check healthy ledger with a nil context")
	if !reflect.DeepEqual(report, withNilCtx) {
		t.Fatalf("nil context report = %#v, background report = %#v", withNilCtx, report)
	}
	again, err := ledger.CheckIntegrity(context.Background(), env.app, env.company.Id)
	requireNoError(t, err, "recheck healthy ledger")
	if !reflect.DeepEqual(report, again) {
		t.Fatalf("repeated integrity reports differ:\nfirst=%#v\nsecond=%#v", report, again)
	}

	reloaded, err := env.app.FindRecordById(testJournalLinesCollection, draftDebit.Id)
	if err != nil {
		t.Fatalf("reload draft debit line: %v", err)
	}
	if got := reloaded.GetInt("debit_cents"); got != 5_007 {
		t.Fatalf("draft debit after check = %d, want 5007", got)
	}
	if env.accountBalance(bank) != 10_000 || env.accountBalance(sales) != 10_000 {
		t.Fatalf("check changed balances to bank %d sales %d", env.accountBalance(bank), env.accountBalance(sales))
	}
	if kept.EntryID == 0 {
		t.Fatal("posted journal public id was empty")
	}

	blob, err := json.Marshal(report)
	if err != nil {
		t.Fatalf("marshal report: %v", err)
	}
	var payload map[string]any
	if err := json.Unmarshal(blob, &payload); err != nil {
		t.Fatalf("unmarshal report: %v", err)
	}
	for _, key := range []string{"company_id", "ok", "checked_entries", "checked_accounts", "issues"} {
		if _, ok := payload[key]; !ok {
			t.Fatalf("report JSON missing %s: %s", key, blob)
		}
	}
	issues, ok := payload["issues"].([]any)
	if !ok || len(issues) != 0 {
		t.Fatalf("issues JSON = %#v, want an empty array", payload["issues"])
	}
}

func TestCheckIntegrityImbalanceAndNaturalBalanceCache(t *testing.T) {
	env := newJournalEnv(t)
	service := ledger.NewService(env.app, env.access)
	bank := env.createAccount(env.company, 1001, "1000", "Operating Bank", "asset", "bank", "debit")
	sales := env.createAccount(env.company, 4001, "4000", "Sales Revenue", "income", "income", "credit")
	posted := postIntegrity(t, env, service, "2026-05-01", 10_000, bank, sales)
	debit := debitLine(t, env, posted.EntryID)
	execIntegritySQL(t, env, `
		UPDATE journal_lines SET debit_cents = debit_cents + 50 WHERE id = {:id}
	`, dbx.Params{"id": debit.Id})

	report, err := ledger.CheckIntegrity(context.Background(), env.app, env.company.Id)
	requireNoError(t, err, "check imbalanced journal")
	assertCodes(t, report,
		ledger.IssuePostedEntryImbalance,
		ledger.IssueBalanceCacheMismatch,
	)
	imbalance := soleIssue(t, report, ledger.IssuePostedEntryImbalance)
	if imbalance.DebitCents == nil || imbalance.CreditCents == nil ||
		*imbalance.DebitCents != 10_050 || *imbalance.CreditCents != 10_000 {
		t.Fatalf("imbalance cents = %#v, want debit 10050 credit 10000", imbalance)
	}
	if ref := imbalance.Records[0]; ref.Collection != testJournalEntriesCollection || ref.PublicID != posted.EntryID {
		t.Fatalf("imbalance record = %#v", imbalance.Records)
	}
	mismatch := soleIssue(t, report, ledger.IssueBalanceCacheMismatch)
	if mismatch.ExpectedCents == nil || mismatch.ActualCents == nil ||
		*mismatch.ExpectedCents != 10_050 || *mismatch.ActualCents != 10_000 {
		t.Fatalf("debit cache mismatch = %#v, want expected 10050 actual 10000", mismatch)
	}
	if mismatch.Records[0].PublicID != env.accountPublicID(bank) {
		t.Fatalf("cache mismatch account = %#v, want bank", mismatch.Records)
	}
	if env.accountBalance(bank) != 10_000 {
		t.Fatalf("integrity check repaired bank balance to %d", env.accountBalance(bank))
	}

	execIntegritySQL(t, env, `
		UPDATE journal_lines SET debit_cents = 10000 WHERE id = {:id}
	`, dbx.Params{"id": debit.Id})
	execIntegritySQL(t, env, `
		UPDATE accounts SET balance_cents = 40 WHERE id = {:id}
	`, dbx.Params{"id": sales.Id})
	report, err = ledger.CheckIntegrity(context.Background(), env.app, env.company.Id)
	requireNoError(t, err, "check credit-normal cache")
	assertCodes(t, report, ledger.IssueBalanceCacheMismatch)
	credit := soleIssue(t, report, ledger.IssueBalanceCacheMismatch)
	if credit.ExpectedCents == nil || credit.ActualCents == nil ||
		*credit.ExpectedCents != 10_000 || *credit.ActualCents != 40 {
		t.Fatalf("credit-normal cache = %#v, want expected 10000 actual 40", credit)
	}
	if credit.Records[0].PublicID != env.accountPublicID(sales) {
		t.Fatalf("credit cache record = %#v, want sales", credit.Records)
	}
}

func TestCheckIntegrityDenormalizedLineState(t *testing.T) {
	t.Run("date", func(t *testing.T) {
		env, _, posted, line := postedIntegrityPair(t)
		execIntegritySQL(t, env, `
			UPDATE journal_lines SET entry_date = '2020-01-01' WHERE id = {:id}
		`, dbx.Params{"id": line.Id})
		report, err := ledger.CheckIntegrity(context.Background(), env.app, env.company.Id)
		requireNoError(t, err, "check denormalized date")
		assertCodes(t, report, ledger.IssueLineEntryDateMismatch)
		issue := soleIssue(t, report, ledger.IssueLineEntryDateMismatch)
		if issue.Records[0].ID != line.Id || issue.Records[0].Field != "entry_date" {
			t.Fatalf("date issue records = %#v", issue.Records)
		}
		if issue.Records[1].PublicID != posted.EntryID {
			t.Fatalf("date issue header = %#v", issue.Records[1])
		}
	})

	t.Run("posted state", func(t *testing.T) {
		env, bank, posted, line := postedIntegrityPair(t)
		execIntegritySQL(t, env, `
			UPDATE journal_lines SET is_posted = 0 WHERE id = {:id}
		`, dbx.Params{"id": line.Id})
		report, err := ledger.CheckIntegrity(context.Background(), env.app, env.company.Id)
		requireNoError(t, err, "check denormalized posted flag")
		assertCodes(t, report,
			ledger.IssueLinePostedStateMismatch,
			ledger.IssueBalanceCacheMismatch,
		)
		state := soleIssue(t, report, ledger.IssueLinePostedStateMismatch)
		if state.Records[0].ID != line.Id || state.Records[1].PublicID != posted.EntryID {
			t.Fatalf("posted-state records = %#v", state.Records)
		}
		cache := soleIssue(t, report, ledger.IssueBalanceCacheMismatch)
		if cache.Records[0].PublicID != env.accountPublicID(bank) ||
			cache.ExpectedCents == nil || *cache.ExpectedCents != 0 {
			t.Fatalf("posted-state cache issue = %#v", cache)
		}
	})
}

func TestCheckIntegrityMissingLines(t *testing.T) {
	env, bank, posted, _ := postedIntegrityPair(t)
	sales := env.entryLines(env.entry(posted.EntryID))
	execIntegritySQL(t, env, `
		DELETE FROM journal_lines WHERE journal_entry = {:entry}
	`, dbx.Params{"entry": env.entry(posted.EntryID).Id})
	report, err := ledger.CheckIntegrity(context.Background(), env.app, env.company.Id)
	requireNoError(t, err, "check journal with no lines")
	assertCodes(t, report,
		ledger.IssuePostedEntryMissingLines,
		ledger.IssueBalanceCacheMismatch,
		ledger.IssueBalanceCacheMismatch,
	)
	missing := soleIssue(t, report, ledger.IssuePostedEntryMissingLines)
	if missing.Records[0].PublicID != posted.EntryID {
		t.Fatalf("missing-lines record = %#v", missing.Records)
	}
	if len(sales) != 2 {
		t.Fatalf("fixture lines = %d, want 2", len(sales))
	}
	got := make([]int64, 0, 2)
	for _, issue := range report.Issues {
		if issue.Code == ledger.IssueBalanceCacheMismatch {
			got = append(got, issue.Records[0].PublicID)
		}
	}
	if !slices.Equal(got, []int64{env.accountPublicID(bank), 4001}) {
		t.Fatalf("mismatch accounts = %v, want bank then sales", got)
	}
}

func TestCheckIntegrityReferencesAndTenantIsolation(t *testing.T) {
	t.Run("missing account", func(t *testing.T) {
		env, bank, _, line := postedIntegrityPair(t)
		execIntegritySQL(t, env, `
			UPDATE journal_lines SET account = 'missingaccount1' WHERE id = {:id}
		`, dbx.Params{"id": line.Id})
		report, err := ledger.CheckIntegrity(context.Background(), env.app, env.company.Id)
		requireNoError(t, err, "check missing account")
		assertCodes(t, report, ledger.IssueAccountMissing, ledger.IssueBalanceCacheMismatch)
		missing := soleIssue(t, report, ledger.IssueAccountMissing)
		if missing.Records[0].ID != line.Id || missing.Records[0].Field != "account" ||
			missing.Records[0].ReferenceID != "missingaccount1" {
			t.Fatalf("missing account record = %#v", missing.Records)
		}
		cache := soleIssue(t, report, ledger.IssueBalanceCacheMismatch)
		if cache.Records[0].ID != bank.Id {
			t.Fatalf("missing-account cache record = %#v", cache.Records)
		}
	})

	t.Run("missing journal entry", func(t *testing.T) {
		env, _, posted, line := postedIntegrityPair(t)
		execIntegritySQL(t, env, `
			UPDATE journal_lines SET journal_entry = 'missingentry001' WHERE id = {:id}
		`, dbx.Params{"id": line.Id})
		report, err := ledger.CheckIntegrity(context.Background(), env.app, env.company.Id)
		requireNoError(t, err, "check missing journal entry")
		assertCodes(t, report,
			ledger.IssueJournalEntryMissing,
			ledger.IssuePostedEntryMissingLines,
			ledger.IssuePostedEntryImbalance,
			ledger.IssueBalanceCacheMismatch,
		)
		missing := soleIssue(t, report, ledger.IssueJournalEntryMissing)
		if missing.Records[0].ReferenceID != "missingentry001" || missing.Records[0].ID != line.Id {
			t.Fatalf("missing entry record = %#v", missing.Records)
		}
		if soleIssue(t, report, ledger.IssuePostedEntryMissingLines).Records[0].PublicID != posted.EntryID {
			t.Fatal("missing entry was not attributed to the posted journal")
		}
	})

	t.Run("cross-tenant account", func(t *testing.T) {
		env, _, _, line := postedIntegrityPair(t)
		other := env.createCompany("Foreign Tenant Zeta", "foreign-tenant-zeta")
		otherAccount := env.createAccount(other, 8001, "8100", "Foreign Cash Zeta", "asset", "bank", "debit")
		execIntegritySQL(t, env, `
			UPDATE journal_lines SET account = {:account} WHERE id = {:id}
		`, dbx.Params{"account": otherAccount.Id, "id": line.Id})

		report, err := ledger.CheckIntegrity(context.Background(), env.app, env.company.Id)
		requireNoError(t, err, "check cross-tenant account")
		assertCodes(t, report, ledger.IssueAccountCrossTenant, ledger.IssueBalanceCacheMismatch)
		cross := soleIssue(t, report, ledger.IssueAccountCrossTenant)
		if cross.Records[0].ID != line.Id || cross.Records[0].ReferenceID != otherAccount.Id ||
			cross.Records[0].Field != "account" {
			t.Fatalf("cross-tenant account record = %#v", cross.Records)
		}
		assertNoForeignData(t, report, other, otherAccount)
		otherReport, err := ledger.CheckIntegrity(context.Background(), env.app, other.Id)
		requireNoError(t, err, "check foreign company after account retarget")
		assertHealthy(t, otherReport, other.Id, 0, 1)
	})

	t.Run("cross-tenant journal entry", func(t *testing.T) {
		env, _, _, line := postedIntegrityPair(t)
		other := env.createCompany("Foreign Tenant Zeta", "foreign-tenant-zeta")
		otherBank := env.createAccount(other, 8101, "8100", "Foreign Cash Zeta", "asset", "bank", "debit")
		otherSales := env.createAccount(other, 8102, "8200", "Foreign Sales Zeta", "income", "income", "credit")
		// The fixture actor starts as a member of the first company only.
		env.addMembership(other, env.staff)
		otherActor := env.authorize(other)
		otherService := ledger.NewService(env.app, env.access)
		otherPosted := postIntegrity(t, &journalEnv{
			t: env.t, app: env.app, access: env.access, staff: env.staff, company: other, actor: otherActor,
		}, otherService, "2026-05-02", 4_000, otherBank, otherSales)
		foreignEntry := env.entryForCompany(other, otherPosted.EntryID)
		execIntegritySQL(t, env, `
			UPDATE journal_lines SET journal_entry = {:entry} WHERE id = {:id}
		`, dbx.Params{"entry": foreignEntry.Id, "id": line.Id})

		report, err := ledger.CheckIntegrity(context.Background(), env.app, env.company.Id)
		requireNoError(t, err, "check cross-tenant journal entry")
		assertCodes(t, report,
			ledger.IssueJournalEntryCrossTenant,
			ledger.IssuePostedEntryMissingLines,
			ledger.IssuePostedEntryImbalance,
			ledger.IssueBalanceCacheMismatch,
		)
		cross := soleIssue(t, report, ledger.IssueJournalEntryCrossTenant)
		if cross.Records[0].ReferenceID != foreignEntry.Id || cross.Records[0].Field != "journal_entry" {
			t.Fatalf("cross-tenant entry record = %#v", cross.Records)
		}
		assertNoForeignData(t, report, other, otherBank)
		otherReport, err := ledger.CheckIntegrity(context.Background(), env.app, other.Id)
		requireNoError(t, err, "check foreign company after entry retarget")
		assertHealthy(t, otherReport, other.Id, 1, 2)
	})
}

func TestCheckIntegrityAccountParentReferences(t *testing.T) {
	t.Run("missing", func(t *testing.T) {
		env := newJournalEnv(t)
		account := env.createAccount(env.company, 2101, "2100", "Parented Cash", "asset", "bank", "debit")
		execIntegritySQL(t, env, `
			UPDATE accounts SET parent = 'missingparent01' WHERE id = {:id}
		`, dbx.Params{"id": account.Id})
		report, err := ledger.CheckIntegrity(context.Background(), env.app, env.company.Id)
		requireNoError(t, err, "check missing parent")
		assertCodes(t, report, ledger.IssueAccountParentMissing)
		issue := soleIssue(t, report, ledger.IssueAccountParentMissing)
		if issue.Records[0].ID != account.Id || issue.Records[0].Field != "parent" ||
			issue.Records[0].ReferenceID != "missingparent01" {
			t.Fatalf("parent record = %#v", issue.Records)
		}
	})

	t.Run("cross-tenant", func(t *testing.T) {
		env := newJournalEnv(t)
		account := env.createAccount(env.company, 2101, "2100", "Parented Cash", "asset", "bank", "debit")
		other := env.createCompany("Foreign Tenant Zeta", "foreign-tenant-zeta")
		otherAccount := env.createAccount(other, 8801, "8800", "Foreign Parent Zeta", "asset", "bank", "debit")
		execIntegritySQL(t, env, `
			UPDATE accounts SET parent = {:parent} WHERE id = {:id}
		`, dbx.Params{"parent": otherAccount.Id, "id": account.Id})
		report, err := ledger.CheckIntegrity(context.Background(), env.app, env.company.Id)
		requireNoError(t, err, "check cross-tenant parent")
		assertCodes(t, report, ledger.IssueAccountParentCrossTenant)
		issue := soleIssue(t, report, ledger.IssueAccountParentCrossTenant)
		if issue.Records[0].ReferenceID != otherAccount.Id || issue.Records[0].ID != account.Id {
			t.Fatalf("cross-tenant parent record = %#v", issue.Records)
		}
		assertNoForeignData(t, report, other, otherAccount)
		otherReport, err := ledger.CheckIntegrity(context.Background(), env.app, other.Id)
		requireNoError(t, err, "check foreign parent company")
		assertHealthy(t, otherReport, other.Id, 0, 1)
	})
}

func TestCheckIntegrityAmountDefects(t *testing.T) {
	t.Run("non-integer", func(t *testing.T) {
		env, bank, _, line := postedIntegrityPair(t)
		execIntegritySQL(t, env, `
			UPDATE journal_lines SET debit_cents = 10.5 WHERE id = {:id}
		`, dbx.Params{"id": line.Id})
		report, err := ledger.CheckIntegrity(context.Background(), env.app, env.company.Id)
		requireNoError(t, err, "check fractional debit")
		assertCodes(t, report, ledger.IssuePostedLineAmountInvalid, ledger.IssueBalanceCacheUnchecked)
		if soleIssue(t, report, ledger.IssuePostedLineAmountInvalid).Records[0].ID != line.Id {
			t.Fatal("fractional amount was not attributed to the line")
		}
		unchecked := soleIssue(t, report, ledger.IssueBalanceCacheUnchecked)
		if unchecked.Records[0].ID != bank.Id || unchecked.ExpectedCents != nil {
			t.Fatalf("unchecked cache issue = %#v", unchecked)
		}
	})

	t.Run("both sides", func(t *testing.T) {
		env, bank, posted, line := postedIntegrityPair(t)
		execIntegritySQL(t, env, `
			UPDATE journal_lines SET credit_cents = debit_cents WHERE id = {:id}
		`, dbx.Params{"id": line.Id})
		report, err := ledger.CheckIntegrity(context.Background(), env.app, env.company.Id)
		requireNoError(t, err, "check two-sided line")
		assertCodes(t, report,
			ledger.IssuePostedLineAmountShape,
			ledger.IssuePostedEntryImbalance,
			ledger.IssueBalanceCacheMismatch,
		)
		if soleIssue(t, report, ledger.IssuePostedLineAmountShape).Records[0].ID != line.Id {
			t.Fatal("shape issue was not attributed to the line")
		}
		imbalance := soleIssue(t, report, ledger.IssuePostedEntryImbalance)
		if imbalance.Records[0].PublicID != posted.EntryID ||
			imbalance.DebitCents == nil || imbalance.CreditCents == nil ||
			*imbalance.DebitCents != 10_000 || *imbalance.CreditCents != 20_000 {
			t.Fatalf("two-sided imbalance = %#v", imbalance)
		}
		cache := soleIssue(t, report, ledger.IssueBalanceCacheMismatch)
		if cache.Records[0].ID != bank.Id || cache.ExpectedCents == nil || *cache.ExpectedCents != 0 {
			t.Fatalf("two-sided cache = %#v", cache)
		}
	})
}

func TestCheckIntegrityBalanceSumOverflow(t *testing.T) {
	env := newJournalEnv(t)
	debitAccount := env.createAccount(env.company, 7001, "7001", "Overflow Debit", "asset", "current_asset", "debit")
	creditAccount := env.createAccount(env.company, 7002, "7002", "Overflow Credit", "income", "income", "credit")
	amount := int64(ledger.MaxSafeCents)
	for i, date := range []string{"2026-01-01", "2026-01-02"} {
		saveRawPostedEntry(t, env, env.company, 900000+int64(i), "OVERFLOW-"+date, date, []trialBalanceRawLine{
			{account: debitAccount, debit: amount},
			{account: creditAccount, credit: amount},
		})
	}

	report, err := ledger.CheckIntegrity(context.Background(), env.app, env.company.Id)
	requireNoError(t, err, "check overflowing posted sums")
	assertCodes(t, report, ledger.IssueBalanceSumOverflow, ledger.IssueBalanceSumOverflow)
	if report.CheckedEntries != 2 || report.CheckedAccounts != 2 {
		t.Fatalf("checked = entries %d accounts %d, want 2/2", report.CheckedEntries, report.CheckedAccounts)
	}
	got := []int64{report.Issues[0].Records[0].PublicID, report.Issues[1].Records[0].PublicID}
	if !slices.Equal(got, []int64{7001, 7002}) {
		t.Fatalf("overflow accounts = %v, want 7001 then 7002", got)
	}
	for _, issue := range report.Issues {
		if issue.ExpectedCents != nil || issue.ActualCents != nil {
			t.Fatalf("overflow issue carried a safe cent value: %#v", issue)
		}
	}
}

func TestCheckIntegrityInvalidAccountFields(t *testing.T) {
	env := newJournalEnv(t)
	service := ledger.NewService(env.app, env.access)
	bank := env.createAccount(env.company, 1001, "1000", "Operating Bank", "asset", "bank", "debit")
	sales := env.createAccount(env.company, 4001, "4000", "Sales Revenue", "income", "income", "credit")
	normal := env.createAccount(env.company, 1801, "1800", "Odd Normal", "asset", "current_asset", "debit")
	cache := env.createAccount(env.company, 1802, "1801", "Odd Cache", "asset", "current_asset", "debit")
	postIntegrity(t, env, service, "2026-06-01", 2_500, bank, sales)
	execIntegritySQL(t, env, `
		UPDATE accounts SET normal_balance = 'sideways' WHERE id = {:id}
	`, dbx.Params{"id": normal.Id})
	execIntegritySQL(t, env, `
		UPDATE accounts SET balance_cents = 1.25 WHERE id = {:id}
	`, dbx.Params{"id": cache.Id})

	report, err := ledger.CheckIntegrity(context.Background(), env.app, env.company.Id)
	requireNoError(t, err, "check invalid account fields")
	assertCodes(t, report, ledger.IssueNormalBalanceInvalid, ledger.IssueBalanceCacheInvalid)
	if soleIssue(t, report, ledger.IssueNormalBalanceInvalid).Records[0].ID != normal.Id {
		t.Fatal("normal balance issue was attributed to the wrong account")
	}
	if soleIssue(t, report, ledger.IssueBalanceCacheInvalid).Records[0].ID != cache.Id {
		t.Fatal("cache issue was attributed to the wrong account")
	}
	if report.OK || report.CheckedAccounts != 4 || report.CheckedEntries != 1 {
		t.Fatalf("report counts = entries %d accounts %d ok %v", report.CheckedEntries, report.CheckedAccounts, report.OK)
	}
}

func TestCheckIntegrityArgumentsAndContext(t *testing.T) {
	if _, err := ledger.CheckIntegrity(context.Background(), nil, "company"); !errors.Is(err, ledger.ErrInvalidApp) {
		t.Fatalf("nil app error = %v, want ErrInvalidApp", err)
	}
	env := newJournalEnv(t)
	if _, err := ledger.CheckIntegrity(context.Background(), env.app, "  "); !errors.Is(err, ledger.ErrInvalidCompanyID) {
		t.Fatalf("blank company error = %v, want ErrInvalidCompanyID", err)
	}
	report, err := ledger.CheckIntegrity(context.Background(), env.app, "missing-company")
	if !errors.Is(err, ledger.ErrCompanyNotFound) {
		t.Fatalf("missing company error = %v, want ErrCompanyNotFound", err)
	}
	if !reflect.DeepEqual(report, ledger.IntegrityReport{}) {
		t.Fatalf("unfinished report = %#v, want zero", report)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = ledger.CheckIntegrity(ctx, env.app, env.company.Id)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled context error = %v, want context.Canceled", err)
	}
}

func postIntegrity(
	t *testing.T,
	env *journalEnv,
	service *ledger.Service,
	date string,
	amount ledger.Cents,
	debitAccount, creditAccount *core.Record,
) ledger.Result {
	t.Helper()
	draft, err := execute(t, service, env.actor, env.company.Id, ledger.Command{
		Action: ledger.ActionCreateDraft,
		Date:   date,
		Memo:   "synthetic integrity journal",
		Lines:  balancedTwoLine(env.accountPublicID(debitAccount), env.accountPublicID(creditAccount), amount),
	})
	requireNoError(t, err, "create integrity draft")
	posted, err := execute(t, service, env.actor, env.company.Id, ledger.Command{
		Action:   ledger.ActionPost,
		EntryID:  draft.EntryID,
		Revision: draft.Revision,
	})
	requireNoError(t, err, "post integrity draft")
	return posted
}

func postedIntegrityPair(t *testing.T) (*journalEnv, *core.Record, ledger.Result, *core.Record) {
	t.Helper()
	env := newJournalEnv(t)
	service := ledger.NewService(env.app, env.access)
	bank := env.createAccount(env.company, 1001, "1000", "Operating Bank", "asset", "bank", "debit")
	sales := env.createAccount(env.company, 4001, "4000", "Sales Revenue", "income", "income", "credit")
	posted := postIntegrity(t, env, service, "2026-05-01", 10_000, bank, sales)
	return env, bank, posted, debitLine(t, env, posted.EntryID)
}

func debitLine(t *testing.T, env *journalEnv, entryPublicID int64) *core.Record {
	t.Helper()
	for _, line := range env.entryLines(env.entry(entryPublicID)) {
		if line.GetInt("debit_cents") > 0 {
			return line
		}
	}
	t.Fatal("posted journal has no debit line")
	return nil
}

func execIntegritySQL(t *testing.T, env *journalEnv, query string, params dbx.Params) {
	t.Helper()
	if _, err := env.app.DB().NewQuery(query).Bind(params).Execute(); err != nil {
		t.Fatalf("apply integrity fixture SQL: %v", err)
	}
}

func assertHealthy(t *testing.T, report ledger.IntegrityReport, companyID string, entries, accounts int64) {
	t.Helper()
	if !report.OK || len(report.Issues) != 0 {
		t.Fatalf("healthy report = %#v", report)
	}
	if report.CompanyID != companyID || report.CheckedEntries != entries || report.CheckedAccounts != accounts {
		t.Fatalf("report identity = company %s entries %d accounts %d, want %s/%d/%d",
			report.CompanyID, report.CheckedEntries, report.CheckedAccounts, companyID, entries, accounts)
	}
}

func assertCodes(t *testing.T, report ledger.IntegrityReport, want ...ledger.IssueCode) {
	t.Helper()
	if report.OK {
		t.Fatalf("report ok with issues wanted %v", want)
	}
	got := make([]ledger.IssueCode, len(report.Issues))
	for i, issue := range report.Issues {
		got[i] = issue.Code
		if len(issue.Records) == 0 || issue.Records[0].Collection == "" || issue.Records[0].ID == "" || issue.Message == "" {
			t.Fatalf("issue missing scoped reference: %#v", issue)
		}
	}
	wantSorted := append([]ledger.IssueCode(nil), want...)
	slices.Sort(got)
	slices.Sort(wantSorted)
	if !slices.Equal(got, wantSorted) {
		t.Fatalf("codes = %v, want %v\nissues=%#v", got, wantSorted, report.Issues)
	}
}

func soleIssue(t *testing.T, report ledger.IntegrityReport, code ledger.IssueCode) ledger.IntegrityIssue {
	t.Helper()
	var found ledger.IntegrityIssue
	n := 0
	for _, issue := range report.Issues {
		if issue.Code == code {
			found = issue
			n++
		}
	}
	if n != 1 {
		t.Fatalf("issue %s count = %d, want 1 in %#v", code, n, report.Issues)
	}
	return found
}

func assertNoForeignData(t *testing.T, report ledger.IntegrityReport, company, account *core.Record) {
	t.Helper()
	blob, err := json.Marshal(report)
	if err != nil {
		t.Fatalf("marshal report: %v", err)
	}
	text := string(blob)
	for _, forbidden := range []string{
		company.Id,
		company.GetString("slug"),
		company.GetString("name"),
		account.GetString("name"),
	} {
		if forbidden == "" {
			t.Fatal("foreign fixture identifier was empty")
		}
		if strings.Contains(text, forbidden) {
			t.Fatalf("report leaked %q: %s", forbidden, text)
		}
	}
}
