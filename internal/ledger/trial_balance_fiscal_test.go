package ledger_test

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"

	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/ledger"
)

func setCompanyFiscalYearStartMonth(t *testing.T, env *journalEnv, company *core.Record, month int) {
	t.Helper()

	record, err := env.app.FindRecordById(auth.CollectionCompanies, company.Id)
	if err != nil {
		t.Fatalf("reload company for fiscal_year_start_month: %v", err)
	}
	record.Set("fiscal_year_start_month", month)
	env.save(record, "company fiscal year start month")
}

func createTrialBalanceContact(env *journalEnv, id int64, name string, customer bool) {
	contact := core.NewRecord(env.collection(ledger.CollectionContacts))
	contact.Set("company", env.company.Id)
	contact.Set("public_id", id)
	contact.Set("display_name", name)
	contact.Set("is_customer", customer)
	contact.Set("is_vendor", !customer)
	contact.Set("is_active", true)
	env.save(contact, name)
}

func postTrialBalanceEntry(
	t *testing.T,
	service *ledger.Service,
	actor *access.Principal,
	companyID string,
	date string,
	lines []ledger.LineInput,
) ledger.Result {
	t.Helper()

	draft, err := execute(t, service, actor, companyID, ledger.Command{
		Action: ledger.ActionCreateDraft,
		Date:   date,
		Memo:   "synthetic fiscal trial balance entry",
		Lines:  lines,
	})
	requireNoError(t, err, "create synthetic fiscal trial balance draft")
	posted, err := execute(t, service, actor, companyID, ledger.Command{
		Action:   ledger.ActionPost,
		EntryID:  draft.EntryID,
		Revision: draft.Revision,
	})
	requireNoError(t, err, "post synthetic fiscal trial balance draft")
	return posted
}

// ---------------------------------------------------------------------------
// Source Laravel FiscalYearReportingTest synthetic fixture & cumulative compat
// ---------------------------------------------------------------------------

func TestFiscalTrialBalanceLaravelFiscalYearFixtureAndCumulativeBackwardsCompat(t *testing.T) {
	// Mirrors tests/Feature/Reporting/FiscalYearReportingTest.php:
	//   - fiscal_year_start_month = 8 (August)
	//   - FY2025 (2024-08-01..2025-07-31): income 100,000; expense 30,000 -> prior net 70,000
	//   - FY2026 (2025-08-01..2026-07-31): expense 290,000
	//   - Retained earnings has zero direct postings
	//   - as_of = 2026-05-22
	env := newJournalEnv(t)
	setCompanyFiscalYearStartMonth(t, env, env.company, 8)
	service := ledger.NewService(env.app, env.access)

	bank := env.createAccount(env.company, 1001, "1000", "Operating Bank", "asset", "bank", "debit")
	retained := env.createAccount(env.company, 3101, "3100", "Retained Earnings", "equity", "retained_earnings", "credit")
	income := env.createAccount(env.company, 4001, "4000", "Sales Revenue", "income", "income", "credit")
	expense := env.createAccount(env.company, 5001, "5000", "Operating Expense", "expense", "expense", "debit")

	// Prior fiscal year (FY2025: Aug 2024 – Jul 2025).
	postTrialBalanceEntry(t, service, env.actor, env.company.Id, "2025-01-15",
		balancedTwoLine(env.accountPublicID(bank), env.accountPublicID(income), 100_000))
	postTrialBalanceEntry(t, service, env.actor, env.company.Id, "2025-02-15",
		balancedTwoLine(env.accountPublicID(expense), env.accountPublicID(bank), 30_000))

	// Current fiscal year (FY2026: Aug 2025 – Jul 2026).
	postTrialBalanceEntry(t, service, env.actor, env.company.Id, "2025-11-04",
		balancedTwoLine(env.accountPublicID(expense), env.accountPublicID(bank), 290_000))

	// Draft and post-as_of posted entries must be excluded from both reports.
	_, err := execute(t, service, env.actor, env.company.Id, ledger.Command{
		Action: ledger.ActionCreateDraft,
		Date:   "2026-01-10",
		Memo:   "synthetic draft excluded",
		Lines:  balancedTwoLine(env.accountPublicID(bank), env.accountPublicID(income), 555_000),
	})
	requireNoError(t, err, "create excluded draft")
	postTrialBalanceEntry(t, service, env.actor, env.company.Id, "2026-05-23",
		balancedTwoLine(env.accountPublicID(bank), env.accountPublicID(income), 888_000))

	// FiscalTrialBalance: P&L scoped to FY2026, prior net income rolled into
	// Retained Earnings, zero-balance income row omitted, debits == credits.
	fiscal, err := service.FiscalTrialBalance(context.Background(), env.actor, env.company.Id, " 2026-05-22 ")
	requireNoError(t, err, "load fiscal trial balance")

	if fiscal.AsOf != "2026-05-22" {
		t.Fatalf("fiscal as_of = %q, want 2026-05-22", fiscal.AsOf)
	}
	wantFiscalRows := []ledger.TrialBalanceAccount{
		{
			ID: env.accountPublicID(bank), Code: "1000", Name: "Operating Bank", Type: "asset",
			CreditCents: 220_000, // 100,000 - 30,000 - 290,000 = -220,000 -> credit column
		},
		{
			ID: env.accountPublicID(retained), Code: "3100", Name: "Retained Earnings", Type: "equity",
			CreditCents: 70_000, // prior-only retained row inserted in code order
		},
		{
			ID: env.accountPublicID(expense), Code: "5000", Name: "Operating Expense", Type: "expense",
			DebitCents: 290_000, // current FY2026 only
		},
	}
	if !reflect.DeepEqual(fiscal.Accounts, wantFiscalRows) {
		t.Fatalf("fiscal rows =\n%#v\nwant:\n%#v", fiscal.Accounts, wantFiscalRows)
	}
	if fiscal.TotalDebitCents != 290_000 || fiscal.TotalCreditCents != 290_000 {
		t.Fatalf("fiscal totals = %d/%d, want 290000/290000", fiscal.TotalDebitCents, fiscal.TotalCreditCents)
	}

	// Cumulative TrialBalance keeps its existing semantics on the exact same ledger.
	cumulative, err := service.TrialBalance(context.Background(), env.actor, env.company.Id, "2026-05-22")
	requireNoError(t, err, "load cumulative trial balance")

	wantCumulativeRows := []ledger.TrialBalanceAccount{
		{
			ID: env.accountPublicID(bank), Code: "1000", Name: "Operating Bank", Type: "asset",
			CreditCents: 220_000,
		},
		{
			ID: env.accountPublicID(income), Code: "4000", Name: "Sales Revenue", Type: "income",
			CreditCents: 100_000,
		},
		{
			ID: env.accountPublicID(expense), Code: "5000", Name: "Operating Expense", Type: "expense",
			DebitCents: 320_000, // cumulative 30,000 + 290,000
		},
	}
	if !reflect.DeepEqual(cumulative.Accounts, wantCumulativeRows) {
		t.Fatalf("cumulative rows =\n%#v\nwant:\n%#v", cumulative.Accounts, wantCumulativeRows)
	}
	if cumulative.TotalDebitCents != 320_000 || cumulative.TotalCreditCents != 320_000 {
		t.Fatalf("cumulative totals = %d/%d, want 320000/320000", cumulative.TotalDebitCents, cumulative.TotalCreditCents)
	}

	// Repeated reads are deterministic.
	again, err := service.FiscalTrialBalance(context.Background(), env.actor, env.company.Id, "2026-05-22")
	requireNoError(t, err, "second deterministic fiscal read")
	if !reflect.DeepEqual(fiscal, again) {
		t.Fatalf("repeated fiscal trial balances differ:\nfirst=%#v\nsecond=%#v", fiscal, again)
	}
}

// ---------------------------------------------------------------------------
// Source Laravel ReportsTest synthetic scenario (same FY vs next FY rollover)
// ---------------------------------------------------------------------------

func TestFiscalTrialBalanceReportsScenarioSameYearAndNextYearRollover(t *testing.T) {
	// Mirrors the synthetic invoice + bill journal impact from
	// tests/Feature/Accounting/ReportsTest.php::reportsScenario():
	//   - 2026-03-01: AR Dr 105,000 / Income Cr 100,000 + Tax Payable Cr 5,000
	//   - 2026-03-05: Expense Dr 30,000 + Tax Payable Dr 1,500 / AP Cr 31,500
	env := newJournalEnv(t)
	service := ledger.NewService(env.app, env.access)

	ar := env.createAccount(env.company, 1200, "1200", "Accounts Receivable", "asset", "accounts_receivable", "debit")
	ap := env.createAccount(env.company, 2000, "2000", "Accounts Payable", "liability", "accounts_payable", "credit")
	tax := env.createAccount(env.company, 2100, "2100", "Sales Tax Payable", "liability", "tax_payable", "credit")
	retained := env.createAccount(env.company, 3100, "3100", "Retained Earnings", "equity", "retained_earnings", "credit")
	income := env.createAccount(env.company, 4000, "4000", "Service Income", "income", "income", "credit")
	expense := env.createAccount(env.company, 5000, "5000", "Supplies Expense", "expense", "expense", "debit")

	createTrialBalanceContact(env, 10, "Fiscal Customer", true)
	createTrialBalanceContact(env, 11, "Fiscal Vendor", false)
	postTrialBalanceEntry(t, service, env.actor, env.company.Id, "2026-03-01", []ledger.LineInput{
		{AccountID: env.accountPublicID(ar), DebitCents: 105_000, ContactID: 10},
		{AccountID: env.accountPublicID(income), CreditCents: 100_000},
		{AccountID: env.accountPublicID(tax), CreditCents: 5_000},
	})
	postTrialBalanceEntry(t, service, env.actor, env.company.Id, "2026-03-05", []ledger.LineInput{
		{AccountID: env.accountPublicID(expense), DebitCents: 30_000},
		{AccountID: env.accountPublicID(tax), DebitCents: 1_500},
		{AccountID: env.accountPublicID(ap), CreditCents: 31_500, ContactID: 11},
	})

	// Within FY2026 (2026-04-01), fiscal and cumulative reports agree exactly.
	fiscalSameYear, err := service.FiscalTrialBalance(context.Background(), env.actor, env.company.Id, "2026-04-01")
	requireNoError(t, err, "fiscal trial balance within FY2026")
	cumulativeSameYear, err := service.TrialBalance(context.Background(), env.actor, env.company.Id, "2026-04-01")
	requireNoError(t, err, "cumulative trial balance within FY2026")

	if !reflect.DeepEqual(fiscalSameYear, cumulativeSameYear) {
		t.Fatalf("same-FY fiscal and cumulative differ:\nfiscal=%#v\ncumulative=%#v", fiscalSameYear, cumulativeSameYear)
	}
	if fiscalSameYear.TotalDebitCents != 135_000 || fiscalSameYear.TotalCreditCents != 135_000 {
		t.Fatalf("FY2026 totals = %d/%d, want 135000/135000", fiscalSameYear.TotalDebitCents, fiscalSameYear.TotalCreditCents)
	}

	// On 2027-01-01 (first day of FY2027), FY2026 net income (100,000 - 30,000 = 70,000)
	// rolls into Retained Earnings while AR, AP, and Tax Payable carry forward.
	fiscalNextYear, err := service.FiscalTrialBalance(context.Background(), env.actor, env.company.Id, "2027-01-01")
	requireNoError(t, err, "fiscal trial balance on FY2027 start")
	wantNextYear := []ledger.TrialBalanceAccount{
		{ID: env.accountPublicID(ar), Code: "1200", Name: "Accounts Receivable", Type: "asset", DebitCents: 105_000},
		{ID: env.accountPublicID(ap), Code: "2000", Name: "Accounts Payable", Type: "liability", CreditCents: 31_500},
		{ID: env.accountPublicID(tax), Code: "2100", Name: "Sales Tax Payable", Type: "liability", CreditCents: 3_500},
		{ID: env.accountPublicID(retained), Code: "3100", Name: "Retained Earnings", Type: "equity", CreditCents: 70_000},
	}
	if !reflect.DeepEqual(fiscalNextYear.Accounts, wantNextYear) {
		t.Fatalf("FY2027 fiscal rows =\n%#v\nwant:\n%#v", fiscalNextYear.Accounts, wantNextYear)
	}
	if fiscalNextYear.TotalDebitCents != 105_000 || fiscalNextYear.TotalCreditCents != 105_000 {
		t.Fatalf("FY2027 fiscal totals = %d/%d, want 105000/105000", fiscalNextYear.TotalDebitCents, fiscalNextYear.TotalCreditCents)
	}
}

// ---------------------------------------------------------------------------
// Non-January starts, leap-year and multi-year calendar date boundaries
// ---------------------------------------------------------------------------

func TestFiscalTrialBalanceCalendarBoundariesAndNonJanuaryStarts(t *testing.T) {
	cases := []struct {
		name           string
		startMonth     int
		priorEntryDate string
		lastDayOldFY   string
		firstDayNewFY  string
	}{
		{
			name:           "january_start",
			startMonth:     1,
			priorEntryDate: "2024-06-15",
			lastDayOldFY:   "2025-12-31",
			firstDayNewFY:  "2026-01-01",
		},
		{
			name:           "march_start_leap_year",
			startMonth:     3,
			priorEntryDate: "2023-02-28",
			lastDayOldFY:   "2024-02-29",
			firstDayNewFY:  "2024-03-01",
		},
		{
			name:           "april_start_uk",
			startMonth:     4,
			priorEntryDate: "2025-03-31",
			lastDayOldFY:   "2026-03-31",
			firstDayNewFY:  "2026-04-01",
		},
		{
			name:           "august_start",
			startMonth:     8,
			priorEntryDate: "2024-07-31",
			lastDayOldFY:   "2025-07-31",
			firstDayNewFY:  "2025-08-01",
		},
		{
			name:           "december_start",
			startMonth:     12,
			priorEntryDate: "2024-11-30",
			lastDayOldFY:   "2025-11-30",
			firstDayNewFY:  "2025-12-01",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := newJournalEnv(t)
			setCompanyFiscalYearStartMonth(t, env, env.company, tc.startMonth)
			service := ledger.NewService(env.app, env.access)

			bank := env.createAccount(env.company, 1000, "1000", "Bank", "asset", "bank", "debit")
			retained := env.createAccount(env.company, 3100, "3100", "Retained Earnings", "equity", "retained_earnings", "credit")
			income := env.createAccount(env.company, 4000, "4000", "Sales", "income", "income", "credit")
			expense := env.createAccount(env.company, 5000, "5000", "Expense", "expense", "expense", "debit")

			// Two fiscal years before new FY: net +10,000.
			postTrialBalanceEntry(t, service, env.actor, env.company.Id, tc.priorEntryDate,
				balancedTwoLine(env.accountPublicID(bank), env.accountPublicID(income), 10_000))
			// Last day of previous FY: income +25,000, expense +5,000 -> net +20,000.
			postTrialBalanceEntry(t, service, env.actor, env.company.Id, tc.lastDayOldFY,
				balancedTwoLine(env.accountPublicID(bank), env.accountPublicID(income), 25_000))
			postTrialBalanceEntry(t, service, env.actor, env.company.Id, tc.lastDayOldFY,
				balancedTwoLine(env.accountPublicID(expense), env.accountPublicID(bank), 5_000))
			// First day of new FY: income +4,000.
			postTrialBalanceEntry(t, service, env.actor, env.company.Id, tc.firstDayNewFY,
				balancedTwoLine(env.accountPublicID(bank), env.accountPublicID(income), 4_000))

			// On the last day of the old FY:
			//   - priorEntryDate (+10,000) is in Retained Earnings
			//   - lastDayOldFY income (+25,000) and expense (+5,000) stay in current FY P&L
			//   - firstDayNewFY (+4,000) is in the future -> excluded
			oldEnd, err := service.FiscalTrialBalance(context.Background(), env.actor, env.company.Id, tc.lastDayOldFY)
			requireNoError(t, err, "load fiscal trial balance on old FY end")
			byCode := trialBalanceAccountsByCode(oldEnd)
			if byCode["1000"].DebitCents != 30_000 ||
				byCode["3100"].CreditCents != 10_000 ||
				byCode["4000"].CreditCents != 25_000 ||
				byCode["5000"].DebitCents != 5_000 {
				t.Fatalf("%s on %s unexpected accounts: %#v", tc.name, tc.lastDayOldFY, oldEnd.Accounts)
			}
			if oldEnd.TotalDebitCents != 35_000 || oldEnd.TotalCreditCents != 35_000 {
				t.Fatalf("%s on %s totals = %d/%d, want 35000/35000",
					tc.name, tc.lastDayOldFY, oldEnd.TotalDebitCents, oldEnd.TotalCreditCents)
			}

			// On the first day of the new FY:
			//   - BOTH prior years (+10,000 and +20,000 = +30,000) roll into Retained Earnings
			//   - expense has no new-FY activity -> omitted
			//   - income shows ONLY firstDayNewFY (+4,000)
			newStart, err := service.FiscalTrialBalance(context.Background(), env.actor, env.company.Id, tc.firstDayNewFY)
			requireNoError(t, err, "load fiscal trial balance on new FY start")
			byCode = trialBalanceAccountsByCode(newStart)
			if len(newStart.Accounts) != 3 ||
				byCode["1000"].DebitCents != 34_000 ||
				byCode["3100"].ID != env.accountPublicID(retained) ||
				byCode["3100"].CreditCents != 30_000 ||
				byCode["4000"].CreditCents != 4_000 {
				t.Fatalf("%s on %s unexpected accounts: %#v", tc.name, tc.firstDayNewFY, newStart.Accounts)
			}
			if _, hasExpense := byCode["5000"]; hasExpense {
				t.Fatalf("%s on %s included prior-only expense row: %#v", tc.name, tc.firstDayNewFY, newStart.Accounts)
			}
			if newStart.TotalDebitCents != 34_000 || newStart.TotalCreditCents != 34_000 {
				t.Fatalf("%s on %s totals = %d/%d, want 34000/34000",
					tc.name, tc.firstDayNewFY, newStart.TotalDebitCents, newStart.TotalCreditCents)
			}
		})
	}

	// Date validation matches TrialBalance.
	env := newJournalEnv(t)
	service := ledger.NewService(env.app, env.access)
	for _, bad := range []string{"", "2026-02-30", "2026/01/01", "not-a-date"} {
		if _, err := service.FiscalTrialBalance(context.Background(), env.actor, env.company.Id, bad); !errors.Is(err, ledger.ErrInvalidDate) {
			t.Fatalf("bad as_of %q error = %v, want ErrInvalidDate", bad, err)
		}
	}
}

// ---------------------------------------------------------------------------
// Deterministic retained selection, direct lines, prior loss, zero filtering
// ---------------------------------------------------------------------------

func TestFiscalTrialBalanceRetainedEarningsSelectionDirectLinesLossAndZeroFiltering(t *testing.T) {
	t.Run("multiple_retained_accounts_lowest_code_wins_over_lower_public_id", func(t *testing.T) {
		env := newJournalEnv(t)
		service := ledger.NewService(env.app, env.access)

		bank := env.createAccount(env.company, 1001, "1000", "Bank", "asset", "bank", "debit")
		// Higher code created first with lower public_id.
		reLater := env.createAccount(env.company, 100, "3200", "Retained Earnings Reserve", "equity", "retained_earnings", "credit")
		// Lower code created second with higher public_id; must win per ORDER BY code ASC.
		reFirst := env.createAccount(env.company, 900, "3100", "Retained Earnings Primary", "equity", "retained_earnings", "credit")
		income := env.createAccount(env.company, 4001, "4000", "Sales", "income", "income", "credit")

		postTrialBalanceEntry(t, service, env.actor, env.company.Id, "2025-06-01",
			balancedTwoLine(env.accountPublicID(bank), env.accountPublicID(income), 40_000))
		// Direct posting only to the second retained earnings account.
		postTrialBalanceEntry(t, service, env.actor, env.company.Id, "2026-02-01",
			balancedTwoLine(env.accountPublicID(bank), env.accountPublicID(reLater), 15_000))

		report, err := service.FiscalTrialBalance(context.Background(), env.actor, env.company.Id, "2026-03-31")
		requireNoError(t, err, "load fiscal trial balance with multiple retained accounts")

		want := []ledger.TrialBalanceAccount{
			{ID: env.accountPublicID(bank), Code: "1000", Name: "Bank", Type: "asset", DebitCents: 55_000},
			{ID: env.accountPublicID(reFirst), Code: "3100", Name: "Retained Earnings Primary", Type: "equity", CreditCents: 40_000},
			{ID: env.accountPublicID(reLater), Code: "3200", Name: "Retained Earnings Reserve", Type: "equity", CreditCents: 15_000},
		}
		if !reflect.DeepEqual(report.Accounts, want) {
			t.Fatalf("multiple retained accounts =\n%#v\nwant:\n%#v", report.Accounts, want)
		}
		if report.TotalDebitCents != 55_000 || report.TotalCreditCents != 55_000 {
			t.Fatalf("totals = %d/%d, want 55000/55000", report.TotalDebitCents, report.TotalCreditCents)
		}
	})

	t.Run("soft_deleted_retained_account_still_selected_like_withoutGlobalScopes", func(t *testing.T) {
		env := newJournalEnv(t)
		service := ledger.NewService(env.app, env.access)

		bank := env.createAccount(env.company, 1001, "1000", "Bank", "asset", "bank", "debit")
		reSoftDeleted := env.createAccount(env.company, 3100, "3100", "Legacy Retained Earnings", "equity", "retained_earnings", "credit")
		reSoftDeleted.Set("deleted_at", time.Now().UTC())
		env.save(reSoftDeleted, "soft-delete retained earnings")
		_ = env.createAccount(env.company, 3200, "3200", "Newer Retained Earnings", "equity", "retained_earnings", "credit")
		income := env.createAccount(env.company, 4001, "4000", "Sales", "income", "income", "credit")

		postTrialBalanceEntry(t, service, env.actor, env.company.Id, "2025-05-01",
			balancedTwoLine(env.accountPublicID(bank), env.accountPublicID(income), 12_000))

		report, err := service.FiscalTrialBalance(context.Background(), env.actor, env.company.Id, "2026-02-01")
		requireNoError(t, err, "load fiscal trial balance with soft-deleted retained earnings")
		byCode := trialBalanceAccountsByCode(report)
		if byCode["3100"].ID != env.accountPublicID(reSoftDeleted) || byCode["3100"].CreditCents != 12_000 {
			t.Fatalf("expected soft-deleted 3100 to receive prior earnings, got: %#v", report.Accounts)
		}
		if _, ok := byCode["3200"]; ok {
			t.Fatalf("secondary 3200 should not appear: %#v", report.Accounts)
		}
	})

	t.Run("direct_lines_cancel_prior_earnings_and_prior_loss_flips_to_debit", func(t *testing.T) {
		env := newJournalEnv(t)
		service := ledger.NewService(env.app, env.access)

		bank := env.createAccount(env.company, 1001, "1000", "Bank", "asset", "bank", "debit")
		retained := env.createAccount(env.company, 3101, "3100", "Retained Earnings", "equity", "retained_earnings", "credit")
		income := env.createAccount(env.company, 4001, "4000", "Sales", "income", "income", "credit")
		expense := env.createAccount(env.company, 5001, "5000", "Expense", "expense", "expense", "debit")

		// FY2025 profit = 50,000.
		postTrialBalanceEntry(t, service, env.actor, env.company.Id, "2025-04-01",
			balancedTwoLine(env.accountPublicID(bank), env.accountPublicID(income), 50_000))
		// Direct debit distribution on Retained Earnings = 50,000 -> cancels prior profit to 0!
		postTrialBalanceEntry(t, service, env.actor, env.company.Id, "2026-01-15",
			balancedTwoLine(env.accountPublicID(retained), env.accountPublicID(bank), 50_000))

		zeroed, err := service.FiscalTrialBalance(context.Background(), env.actor, env.company.Id, "2026-01-31")
		requireNoError(t, err, "load fiscal trial balance when retained cancels to zero")
		if len(zeroed.Accounts) != 0 || zeroed.TotalDebitCents != 0 || zeroed.TotalCreditCents != 0 {
			t.Fatalf("cancelled retained earnings should produce empty trial balance, got: %#v", zeroed)
		}

		// Now add an FY2025 expense of 80,000 so prior FY2025 is a net LOSS of -30,000,
		// plus the 50,000 direct debit on Retained Earnings => natural balance -80,000 => Debit 80,000!
		postTrialBalanceEntry(t, service, env.actor, env.company.Id, "2025-05-01",
			balancedTwoLine(env.accountPublicID(expense), env.accountPublicID(bank), 80_000))

		lossReport, err := service.FiscalTrialBalance(context.Background(), env.actor, env.company.Id, "2026-01-31")
		requireNoError(t, err, "load fiscal trial balance with prior loss")
		wantLoss := []ledger.TrialBalanceAccount{
			{ID: env.accountPublicID(bank), Code: "1000", Name: "Bank", Type: "asset", CreditCents: 80_000},
			{ID: env.accountPublicID(retained), Code: "3100", Name: "Retained Earnings", Type: "equity", DebitCents: 80_000},
		}
		if !reflect.DeepEqual(lossReport.Accounts, wantLoss) {
			t.Fatalf("prior loss rows =\n%#v\nwant:\n%#v", lossReport.Accounts, wantLoss)
		}
		if lossReport.TotalDebitCents != 80_000 || lossReport.TotalCreditCents != 80_000 {
			t.Fatalf("prior loss totals = %d/%d, want 80000/80000", lossReport.TotalDebitCents, lossReport.TotalCreditCents)
		}
	})

	t.Run("prior_only_retained_row_when_balance_sheet_nets_to_zero", func(t *testing.T) {
		env := newJournalEnv(t)
		service := ledger.NewService(env.app, env.access)

		bank := env.createAccount(env.company, 1001, "1000", "Bank", "asset", "bank", "debit")
		retained := env.createAccount(env.company, 3101, "3100", "Retained Earnings", "equity", "retained_earnings", "credit")
		income := env.createAccount(env.company, 4001, "4000", "Sales", "income", "income", "credit")
		expense := env.createAccount(env.company, 5001, "5000", "Expense", "expense", "expense", "debit")

		// FY2025: Bank +1000 / Income +1000. FY2026: Expense +1000 / Bank -1000.
		// Bank cumulative nets to 0 (omitted); Income has no FY2026 activity (omitted);
		// Retained Earnings has no direct lines but must appear from FY2025 profit.
		postTrialBalanceEntry(t, service, env.actor, env.company.Id, "2025-10-01",
			balancedTwoLine(env.accountPublicID(bank), env.accountPublicID(income), 100_000))
		postTrialBalanceEntry(t, service, env.actor, env.company.Id, "2026-02-01",
			balancedTwoLine(env.accountPublicID(expense), env.accountPublicID(bank), 100_000))

		report, err := service.FiscalTrialBalance(context.Background(), env.actor, env.company.Id, "2026-03-31")
		requireNoError(t, err, "load fiscal trial balance with zero-net bank")
		want := []ledger.TrialBalanceAccount{
			{ID: env.accountPublicID(retained), Code: "3100", Name: "Retained Earnings", Type: "equity", CreditCents: 100_000},
			{ID: env.accountPublicID(expense), Code: "5000", Name: "Expense", Type: "expense", DebitCents: 100_000},
		}
		if !reflect.DeepEqual(report.Accounts, want) {
			t.Fatalf("zero-net bank fiscal rows =\n%#v\nwant:\n%#v", report.Accounts, want)
		}
		if report.TotalDebitCents != 100_000 || report.TotalCreditCents != 100_000 {
			t.Fatalf("totals = %d/%d, want 100000/100000", report.TotalDebitCents, report.TotalCreditCents)
		}
	})

	t.Run("void_across_fiscal_boundary_and_draft_reversal", func(t *testing.T) {
		env := newJournalEnv(t)
		service := ledger.NewService(env.app, env.access)

		bank := env.createAccount(env.company, 1001, "1000", "Bank", "asset", "bank", "debit")
		retained := env.createAccount(env.company, 3101, "3100", "Retained Earnings", "equity", "retained_earnings", "credit")
		income := env.createAccount(env.company, 4001, "4000", "Sales", "income", "income", "credit")

		// Original posted in FY2025, voided on 2026-01-10 in FY2026.
		orig := postTrialBalanceEntry(t, service, env.actor, env.company.Id, "2025-12-20",
			balancedTwoLine(env.accountPublicID(bank), env.accountPublicID(income), 25_000))
		_, err := execute(t, service, env.actor, env.company.Id, ledger.Command{
			Action:   ledger.ActionVoid,
			EntryID:  orig.EntryID,
			Revision: orig.Revision,
			Date:     "2026-01-10",
		})
		requireNoError(t, err, "void prior-year entry in new FY")

		// On 2026-01-10: Bank = 0 (omitted), Retained Earnings = Credit 25,000 (from FY2025),
		// Income = Debit 25,000 (reversal leg posted in FY2026). Balanced!
		report, err := service.FiscalTrialBalance(context.Background(), env.actor, env.company.Id, "2026-01-10")
		requireNoError(t, err, "load fiscal trial balance after cross-FY void")
		want := []ledger.TrialBalanceAccount{
			{ID: env.accountPublicID(retained), Code: "3100", Name: "Retained Earnings", Type: "equity", CreditCents: 25_000},
			{ID: env.accountPublicID(income), Code: "4000", Name: "Sales", Type: "income", DebitCents: 25_000},
		}
		if !reflect.DeepEqual(report.Accounts, want) {
			t.Fatalf("cross-FY void fiscal rows =\n%#v\nwant:\n%#v", report.Accounts, want)
		}
		if report.TotalDebitCents != 25_000 || report.TotalCreditCents != 25_000 {
			t.Fatalf("cross-FY void totals = %d/%d, want 25000/25000", report.TotalDebitCents, report.TotalCreditCents)
		}

		// Cumulative TrialBalance nets the original and void to empty.
		cum, err := service.TrialBalance(context.Background(), env.actor, env.company.Id, "2026-01-10")
		requireNoError(t, err, "load cumulative trial balance after cross-FY void")
		if len(cum.Accounts) != 0 {
			t.Fatalf("cumulative cross-FY void should be empty, got: %#v", cum.Accounts)
		}
	})
}

// ---------------------------------------------------------------------------
// Absent retained earnings account behavior
// ---------------------------------------------------------------------------

func TestFiscalTrialBalanceAbsentRetainedEarningsAccount(t *testing.T) {
	env := newJournalEnv(t)
	setCompanyFiscalYearStartMonth(t, env, env.company, 8)
	service := ledger.NewService(env.app, env.access)

	// Deliberately create NO account with subtype = "retained_earnings".
	bank := env.createAccount(env.company, 1001, "1000", "Operating Bank", "asset", "bank", "debit")
	equity := env.createAccount(env.company, 3001, "3000", "Owner Equity", "equity", "equity", "credit")
	income := env.createAccount(env.company, 4001, "4000", "Sales Revenue", "income", "income", "credit")
	expense := env.createAccount(env.company, 5001, "5000", "Operating Expense", "expense", "expense", "debit")

	// Direct equity contribution so generic equity exists in the report.
	postTrialBalanceEntry(t, service, env.actor, env.company.Id, "2025-01-01",
		balancedTwoLine(env.accountPublicID(bank), env.accountPublicID(equity), 50_000))
	// Prior FY2025 P&L: net +70,000.
	postTrialBalanceEntry(t, service, env.actor, env.company.Id, "2025-01-15",
		balancedTwoLine(env.accountPublicID(bank), env.accountPublicID(income), 100_000))
	postTrialBalanceEntry(t, service, env.actor, env.company.Id, "2025-02-15",
		balancedTwoLine(env.accountPublicID(expense), env.accountPublicID(bank), 30_000))
	// Current FY2026 P&L: expense 290,000.
	postTrialBalanceEntry(t, service, env.actor, env.company.Id, "2025-11-04",
		balancedTwoLine(env.accountPublicID(expense), env.accountPublicID(bank), 290_000))

	report, err := service.FiscalTrialBalance(context.Background(), env.actor, env.company.Id, "2026-05-22")
	requireNoError(t, err, "load fiscal trial balance with absent retained earnings")

	// Matches Laravel ReportCalculator::trialBalance(): no error, no synthetic
	// retained earnings row, generic equity untouched, P&L still current-FY only.
	want := []ledger.TrialBalanceAccount{
		{ID: env.accountPublicID(bank), Code: "1000", Name: "Operating Bank", Type: "asset", CreditCents: 170_000},
		{ID: env.accountPublicID(equity), Code: "3000", Name: "Owner Equity", Type: "equity", CreditCents: 50_000},
		{ID: env.accountPublicID(expense), Code: "5000", Name: "Operating Expense", Type: "expense", DebitCents: 290_000},
	}
	if !reflect.DeepEqual(report.Accounts, want) {
		t.Fatalf("absent retained rows =\n%#v\nwant:\n%#v", report.Accounts, want)
	}
	if report.TotalDebitCents != 290_000 || report.TotalCreditCents != 220_000 {
		t.Fatalf("absent retained totals = %d/%d, want 290000/220000", report.TotalDebitCents, report.TotalCreditCents)
	}
}

// ---------------------------------------------------------------------------
// Account normal-balance conventions and raw debit/credit projection
// ---------------------------------------------------------------------------

func TestFiscalTrialBalanceNormalBalanceConventionsAndRawProjection(t *testing.T) {
	t.Run("contra_balance_sheet_and_flipped_normal_columns", func(t *testing.T) {
		env := newJournalEnv(t)
		service := ledger.NewService(env.app, env.access)

		bank := env.createAccount(env.company, 1001, "1000", "Bank", "asset", "bank", "debit")
		// Contra-asset with credit normal_balance.
		accumDep := env.createAccount(env.company, 1590, "1590", "Accumulated Depreciation", "asset", "fixed_asset", "credit")
		// Liability that ends in a debit balance (vendor prepayment).
		ap := env.createAccount(env.company, 2001, "2000", "Accounts Payable", "liability", "accounts_payable", "credit")
		// Contra-equity with debit normal_balance.
		draws := env.createAccount(env.company, 3050, "3050", "Owner Draws", "equity", "equity", "debit")
		retained := env.createAccount(env.company, 3100, "3100", "Retained Earnings", "equity", "retained_earnings", "credit")
		income := env.createAccount(env.company, 4001, "4000", "Sales", "income", "income", "credit")
		expense := env.createAccount(env.company, 5001, "5000", "Depreciation Expense", "expense", "expense", "debit")

		// Prior FY2025: Bank Dr 100,000 / Income Cr 100,000; Expense Dr 12,000 / AccumDep Cr 12,000.
		// Prior net income = 100,000 - 12,000 = 88,000.
		postTrialBalanceEntry(t, service, env.actor, env.company.Id, "2025-06-01",
			balancedTwoLine(env.accountPublicID(bank), env.accountPublicID(income), 100_000))
		postTrialBalanceEntry(t, service, env.actor, env.company.Id, "2025-12-31",
			balancedTwoLine(env.accountPublicID(expense), env.accountPublicID(accumDep), 12_000))

		// Current FY2026:
		//   - Owner Draws Dr 20,000 / Bank Cr 20,000
		//   - AP prepayment Dr 5,000 / Bank Cr 5,000
		//   - Sales return (debit on income) Dr 3,000 / Bank Cr 3,000
		//   - Expense refund (credit on expense) Bank Dr 2,000 / Expense Cr 2,000
		postTrialBalanceEntry(t, service, env.actor, env.company.Id, "2026-02-01",
			balancedTwoLine(env.accountPublicID(draws), env.accountPublicID(bank), 20_000))
		createTrialBalanceContact(env, 10, "Fiscal Vendor", false)
		postTrialBalanceEntry(t, service, env.actor, env.company.Id, "2026-02-02", []ledger.LineInput{
			{AccountID: env.accountPublicID(ap), DebitCents: 5_000, ContactID: 10},
			{AccountID: env.accountPublicID(bank), CreditCents: 5_000},
		})
		postTrialBalanceEntry(t, service, env.actor, env.company.Id, "2026-02-03",
			balancedTwoLine(env.accountPublicID(income), env.accountPublicID(bank), 3_000))
		postTrialBalanceEntry(t, service, env.actor, env.company.Id, "2026-02-04",
			balancedTwoLine(env.accountPublicID(bank), env.accountPublicID(expense), 2_000))

		report, err := service.FiscalTrialBalance(context.Background(), env.actor, env.company.Id, "2026-03-31")
		requireNoError(t, err, "load fiscal trial balance with contra accounts")

		want := []ledger.TrialBalanceAccount{
			{ID: env.accountPublicID(bank), Code: "1000", Name: "Bank", Type: "asset", DebitCents: 74_000},
			{ID: env.accountPublicID(accumDep), Code: "1590", Name: "Accumulated Depreciation", Type: "asset", CreditCents: 12_000},
			{ID: env.accountPublicID(ap), Code: "2000", Name: "Accounts Payable", Type: "liability", DebitCents: 5_000},
			{ID: env.accountPublicID(draws), Code: "3050", Name: "Owner Draws", Type: "equity", DebitCents: 20_000},
			{ID: env.accountPublicID(retained), Code: "3100", Name: "Retained Earnings", Type: "equity", CreditCents: 88_000},
			{ID: env.accountPublicID(income), Code: "4000", Name: "Sales", Type: "income", DebitCents: 3_000},
			{ID: env.accountPublicID(expense), Code: "5000", Name: "Depreciation Expense", Type: "expense", CreditCents: 2_000},
		}
		if !reflect.DeepEqual(report.Accounts, want) {
			t.Fatalf("contra fiscal rows =\n%#v\nwant:\n%#v", report.Accounts, want)
		}
		if report.TotalDebitCents != 102_000 || report.TotalCreditCents != 102_000 {
			t.Fatalf("contra totals = %d/%d, want 102000/102000", report.TotalDebitCents, report.TotalCreditCents)
		}
	})

	t.Run("non_standard_prior_pl_normal_balance_matches_sumNaturalForType", func(t *testing.T) {
		env := newJournalEnv(t)
		service := ledger.NewService(env.app, env.access)

		bank := env.createAccount(env.company, 1001, "1000", "Bank", "asset", "bank", "debit")
		retained := env.createAccount(env.company, 3100, "3100", "Retained Earnings", "equity", "retained_earnings", "credit")
		// Raw DB account with type=income and normal_balance=debit.
		// ReportCalculator::sumNaturalForType sums debit-normal rows as +(debit-credit).
		debitIncome := env.createAccount(env.company, 4100, "4100", "Debit-Normal Income", "income", "income", "debit")

		saveRawPostedEntry(t, env, env.company, 810001, "RAW-NB-1", "2025-06-01", []trialBalanceRawLine{
			{account: debitIncome, debit: 5_000},
			{account: bank, credit: 5_000},
		})

		report, err := service.FiscalTrialBalance(context.Background(), env.actor, env.company.Id, "2026-01-31")
		requireNoError(t, err, "load fiscal trial balance with non-standard normal balance")

		byCode := trialBalanceAccountsByCode(report)
		// Laravel: sumNaturalForType(Income) = +5,000 -> priorRetainedEarnings = +5,000 -> Retained Credit 5,000.
		if byCode["3100"].ID != env.accountPublicID(retained) || byCode["3100"].CreditCents != 5_000 {
			t.Fatalf("expected Retained Earnings CreditCents 5000 matching sumNaturalForType, got: %#v", report.Accounts)
		}
	})
}

// ---------------------------------------------------------------------------
// Live tenant/report authorization, cross-tenant isolation, and config guards
// ---------------------------------------------------------------------------

func TestFiscalTrialBalanceAuthorizationTenantIsolationAndGuards(t *testing.T) {
	env := newJournalEnv(t)
	setCompanyFiscalYearStartMonth(t, env, env.company, 8)
	service := ledger.NewService(env.app, env.access)

	bank := env.createAccount(env.company, 1001, "1000", "Alpha Bank", "asset", "bank", "debit")
	retained := env.createAccount(env.company, 3101, "3100", "Alpha Retained Earnings", "equity", "retained_earnings", "credit")
	sales := env.createAccount(env.company, 4001, "4000", "Alpha Sales", "income", "income", "credit")

	postTrialBalanceEntry(t, service, env.actor, env.company.Id, "2025-05-01",
		balancedTwoLine(env.accountPublicID(bank), env.accountPublicID(sales), 12_345))

	// Nil service / actor / cancelled context fail closed.
	var nilService *ledger.Service
	if _, err := nilService.FiscalTrialBalance(context.Background(), env.actor, env.company.Id, "2026-05-31"); !errors.Is(err, access.ErrInvalidActor) {
		t.Fatalf("nil service error = %v, want ErrInvalidActor", err)
	}
	if _, err := service.FiscalTrialBalance(context.Background(), nil, env.company.Id, "2026-05-31"); !errors.Is(err, access.ErrInvalidActor) {
		t.Fatalf("nil actor error = %v, want ErrInvalidActor", err)
	}
	cancelledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := service.FiscalTrialBalance(cancelledCtx, env.actor, env.company.Id, "2026-05-31"); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled ctx error = %v, want context.Canceled", err)
	}

	// Foreign company denied.
	foreign := env.createCompany("Fiscal Foreign Ltd", "fiscal-foreign")
	if _, err := service.FiscalTrialBalance(context.Background(), env.actor, foreign.Id, "2026-05-31"); !errors.Is(err, access.ErrAccessDenied) {
		t.Fatalf("foreign company error = %v, want ErrAccessDenied", err)
	}

	// Accounting-only custom member denied; reports-section member allowed.
	accountingOnly := env.createStaff("fiscal.accounting@example.test")
	env.acceptCurrentLegal(accountingOnly)
	addTrialBalanceMembership(t, env, env.company, accountingOnly, auth.RoleCustom, []string{string(auth.SectionAccounting)})
	accountingActor := authorizeTrialBalanceStaff(t, env, accountingOnly, env.company)
	if _, err := service.FiscalTrialBalance(context.Background(), accountingActor, env.company.Id, "2026-05-31"); !errors.Is(err, access.ErrSectionForbidden) {
		t.Fatalf("accounting-only member error = %v, want ErrSectionForbidden", err)
	}

	reportsOnly := env.createStaff("fiscal.reports@example.test")
	env.acceptCurrentLegal(reportsOnly)
	addTrialBalanceMembership(t, env, env.company, reportsOnly, auth.RoleCustom, []string{string(auth.SectionReports)})
	reportsActor := authorizeTrialBalanceStaff(t, env, reportsOnly, env.company)
	if _, err := service.FiscalTrialBalance(context.Background(), reportsActor, env.company.Id, "2026-05-31"); err != nil {
		t.Fatalf("reports-section member could not read fiscal trial balance: %v", err)
	}

	// API key scope enforcement matches TrialBalance.
	key, err := access.NewAPIKeyPrincipal(env.app, "fiscal-tb-key", env.company.Id, []string{"accounting:read"})
	requireNoError(t, err, "create accounting:read API key")
	if _, err := service.FiscalTrialBalance(context.Background(), key, env.company.Id, "2026-05-31"); err != nil {
		t.Fatalf("accounting:read key failed: %v", err)
	}
	wrongScope, err := access.NewAPIKeyPrincipal(env.app, "fiscal-tb-wrong-key", env.company.Id, []string{"customers:read"})
	requireNoError(t, err, "create customers:read API key")
	if _, err := service.FiscalTrialBalance(context.Background(), wrongScope, env.company.Id, "2026-05-31"); !errors.Is(err, access.ErrPermissionDenied) {
		t.Fatalf("wrong-scope key error = %v, want ErrPermissionDenied", err)
	}

	// Company B with a DIFFERENT fiscal year start (January) and a lower-code
	// retained_earnings account ("0100") must never leak into Company A.
	companyB := env.createCompany("Fiscal Beta Ltd", "fiscal-beta")
	staffB := env.createStaff("fiscal.beta@example.test")
	env.acceptCurrentLegal(staffB)
	env.addMembership(companyB, staffB)
	actorB := authorizeTrialBalanceStaff(t, env, staffB, companyB)

	bankB := env.createAccount(companyB, 9001, "1000", "Beta Bank", "asset", "bank", "debit")
	retainedB := env.createAccount(companyB, 9002, "0100", "Beta Retained Earnings", "equity", "retained_earnings", "credit")
	salesB := env.createAccount(companyB, 9400, "4000", "Beta Sales", "income", "income", "credit")
	entryB := postTrialBalanceEntry(t, service, actorB, companyB.Id, "2025-10-01",
		balancedTwoLine(env.accountPublicID(bankB), env.accountPublicID(salesB), 77_000))

	// Malformed cross-tenant line carrying Alpha's company ID but Beta's entry/account
	// must be ignored by both companies.
	malformed := core.NewRecord(env.collection(testJournalLinesCollection))
	malformed.Set("public_id", int64(888001))
	malformed.Set("company", env.company.Id)
	malformed.Set("journal_entry", env.entryForCompany(companyB, entryB.EntryID).Id)
	malformed.Set("account", salesB.Id)
	malformed.Set("debit_cents", int64(0))
	malformed.Set("credit_cents", int64(99_999))
	malformed.Set("line_order", 0)
	malformed.Set("is_posted", true)
	malformed.Set("entry_date", "2025-05-01")
	env.save(malformed, "synthetic cross-tenant malformed fiscal line")

	reportA, err := service.FiscalTrialBalance(context.Background(), env.actor, env.company.Id, "2026-05-31")
	requireNoError(t, err, "alpha fiscal trial balance")
	wantA := []ledger.TrialBalanceAccount{
		{ID: env.accountPublicID(bank), Code: "1000", Name: "Alpha Bank", Type: "asset", DebitCents: 12_345},
		{ID: env.accountPublicID(retained), Code: "3100", Name: "Alpha Retained Earnings", Type: "equity", CreditCents: 12_345},
	}
	if !reflect.DeepEqual(reportA.Accounts, wantA) || reportA.TotalDebitCents != 12_345 || reportA.TotalCreditCents != 12_345 {
		t.Fatalf("alpha fiscal trial balance leaked or corrupted: %#v", reportA)
	}

	// Beta (January start): 2025-10-01 is prior FY on 2026-05-31 -> rolls into Beta's 0100 Retained Earnings.
	reportB, err := service.FiscalTrialBalance(context.Background(), actorB, companyB.Id, "2026-05-31")
	requireNoError(t, err, "beta fiscal trial balance")
	wantB := []ledger.TrialBalanceAccount{
		{ID: env.accountPublicID(retainedB), Code: "0100", Name: "Beta Retained Earnings", Type: "equity", CreditCents: 77_000},
		{ID: env.accountPublicID(bankB), Code: "1000", Name: "Beta Bank", Type: "asset", DebitCents: 77_000},
	}
	if !reflect.DeepEqual(reportB.Accounts, wantB) || reportB.TotalDebitCents != 77_000 || reportB.TotalCreditCents != 77_000 {
		t.Fatalf("beta fiscal trial balance unexpected: %#v", reportB)
	}

	// Company fiscal_year_start_month raw DB guards:
	//   - 0 defaults to January (1), matching Laravel's `?? 1`
	//   - out-of-range values fail closed without wrapping ErrInvalidDate
	_, err = env.app.DB().NewQuery("UPDATE companies SET fiscal_year_start_month = 0 WHERE id = {:id}").
		Bind(dbx.Params{"id": env.company.Id}).Execute()
	requireNoError(t, err, "set raw fiscal_year_start_month = 0")
	// With January start, 2025-05-01 is still in prior FY on 2026-05-31.
	defaulted, err := service.FiscalTrialBalance(context.Background(), env.actor, env.company.Id, "2026-05-31")
	requireNoError(t, err, "fiscal trial balance with zero start month defaulted to January")
	if !slices.EqualFunc(defaulted.Accounts, wantA, func(a, b ledger.TrialBalanceAccount) bool { return a == b }) {
		t.Fatalf("defaulted start month rows = %#v, want %#v", defaulted.Accounts, wantA)
	}

	_, err = env.app.DB().NewQuery("UPDATE companies SET fiscal_year_start_month = 13 WHERE id = {:id}").
		Bind(dbx.Params{"id": env.company.Id}).Execute()
	requireNoError(t, err, "set raw fiscal_year_start_month = 13")
	_, err = service.FiscalTrialBalance(context.Background(), env.actor, env.company.Id, "2026-05-31")
	if err == nil {
		t.Fatal("expected error for invalid fiscal_year_start_month=13, got nil")
	}
	if errors.Is(err, ledger.ErrInvalidDate) {
		t.Fatalf("invalid company fiscal_year_start_month must not wrap ErrInvalidDate: %v", err)
	}
}

// ---------------------------------------------------------------------------
// Safe integer math and overflow bounds for prior retained earnings & totals
// ---------------------------------------------------------------------------

func TestFiscalTrialBalanceSafeIntegerRangeAndOverflow(t *testing.T) {
	t.Run("cancelling_large_prior_pl_does_not_spuriously_overflow", func(t *testing.T) {
		env := newJournalEnv(t)
		service := ledger.NewService(env.app, env.access)

		bank := env.createAccount(env.company, 7001, "1000", "Bank", "asset", "bank", "debit")
		_ = env.createAccount(env.company, 7002, "3100", "Retained Earnings", "equity", "retained_earnings", "credit")
		income := env.createAccount(env.company, 7003, "4000", "Income", "income", "income", "credit")
		expense := env.createAccount(env.company, 7004, "5000", "Expense", "expense", "expense", "debit")

		amount := int64(ledger.MaxSafeCents)
		// Two huge prior income entries and two equal prior expense entries:
		// intermediate priorIncome/priorExpense each exceed MaxSafeCents,
		// but net priorEarnings = 0 and bank net = 0!
		saveRawPostedEntry(t, env, env.company, 920001, "BIG-INC-1", "2025-01-01", []trialBalanceRawLine{
			{account: bank, debit: amount},
			{account: income, credit: amount},
		})
		saveRawPostedEntry(t, env, env.company, 920002, "BIG-INC-2", "2025-01-02", []trialBalanceRawLine{
			{account: bank, debit: amount},
			{account: income, credit: amount},
		})
		saveRawPostedEntry(t, env, env.company, 920003, "BIG-EXP-1", "2025-01-03", []trialBalanceRawLine{
			{account: expense, debit: amount},
			{account: bank, credit: amount},
		})
		saveRawPostedEntry(t, env, env.company, 920004, "BIG-EXP-2", "2025-01-04", []trialBalanceRawLine{
			{account: expense, debit: amount},
			{account: bank, credit: amount},
		})

		report, err := service.FiscalTrialBalance(context.Background(), env.actor, env.company.Id, "2026-01-31")
		requireNoError(t, err, "cancelling large prior P&L should succeed")
		if len(report.Accounts) != 0 || report.TotalDebitCents != 0 || report.TotalCreditCents != 0 {
			t.Fatalf("expected empty cancelled report, got: %#v", report)
		}
	})

	t.Run("retained_earnings_direct_plus_prior_overflow", func(t *testing.T) {
		env := newJournalEnv(t)
		service := ledger.NewService(env.app, env.access)

		bankA := env.createAccount(env.company, 7101, "1000", "Bank A", "asset", "bank", "debit")
		bankB := env.createAccount(env.company, 7102, "1001", "Bank B", "asset", "bank", "debit")
		retained := env.createAccount(env.company, 7103, "3100", "Retained Earnings", "equity", "retained_earnings", "credit")
		income := env.createAccount(env.company, 7104, "4000", "Income", "income", "income", "credit")

		// Bank A fits MaxSafeCents and Bank B fits 1, but Retained Earnings receives
		// direct credit 1 + prior earnings MaxSafeCents = MaxSafeCents + 1 -> overflow!
		saveRawPostedEntry(t, env, env.company, 930001, "RE-OVF-1", "2025-06-01", []trialBalanceRawLine{
			{account: bankA, debit: int64(ledger.MaxSafeCents)},
			{account: income, credit: int64(ledger.MaxSafeCents)},
		})
		saveRawPostedEntry(t, env, env.company, 930002, "RE-OVF-2", "2026-01-05", []trialBalanceRawLine{
			{account: bankB, debit: 1},
			{account: retained, credit: 1},
		})

		_, err := service.FiscalTrialBalance(context.Background(), env.actor, env.company.Id, "2026-01-31")
		if !errors.Is(err, ledger.ErrAmountRange) {
			t.Fatalf("retained earnings overflow error = %v, want ErrAmountRange", err)
		}
	})

	t.Run("fiscal_report_totals_overflow", func(t *testing.T) {
		env := newJournalEnv(t)
		service := ledger.NewService(env.app, env.access)

		bankA := env.createAccount(env.company, 7201, "1000", "Bank A", "asset", "bank", "debit")
		bankB := env.createAccount(env.company, 7202, "1001", "Bank B", "asset", "bank", "debit")
		_ = env.createAccount(env.company, 7203, "3100", "Retained Earnings", "equity", "retained_earnings", "credit")
		income := env.createAccount(env.company, 7204, "4000", "Income", "income", "income", "credit")

		amount := int64(5_000_000_000_000_000)
		// Prior FY profit = 5e15 (in Retained Earnings), current FY income = 5e15:
		// every single account row fits within MaxSafeCents, but total debits/credits = 1e16 > MaxSafeCents.
		saveRawPostedEntry(t, env, env.company, 940001, "FTOT-1", "2025-06-01", []trialBalanceRawLine{
			{account: bankA, debit: amount},
			{account: income, credit: amount},
		})
		saveRawPostedEntry(t, env, env.company, 940002, "FTOT-2", "2026-02-01", []trialBalanceRawLine{
			{account: bankB, debit: amount},
			{account: income, credit: amount},
		})

		_, err := service.FiscalTrialBalance(context.Background(), env.actor, env.company.Id, "2026-02-28")
		if !errors.Is(err, ledger.ErrAmountRange) {
			t.Fatalf("fiscal totals overflow error = %v, want ErrAmountRange", err)
		}
	})
}
