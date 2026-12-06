package ledger_test

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/audit"
	"github.com/compdani/lineledger/internal/ledger"
	"github.com/compdani/lineledger/internal/payroll"
)

type fixedPayrollTax struct{}

func (fixedPayrollTax) Calculate(payroll.TaxInput) (payroll.TaxAmounts, error) {
	return payroll.TaxAmounts{WithheldCents: 1500, EmployerCents: 300}, nil
}

func TestPayRunCustomTaxPostsAndVoidsBalancedJournal(t *testing.T) {
	env := newAccountEnv(t)
	svc := ledger.NewServiceWithTaxCalculator(env.app, env.access, fixedPayrollTax{})
	ctx := context.Background()

	env.insertAccount(t, env.company, 9903, "2420", "Income Tax Payable", "liability", "current_liability", "credit", true)
	env.insertAccount(t, env.company, 9907, "2440", "Net Pay Clearing", "liability", "current_liability", "credit", true)
	env.insertAccount(t, env.company, 9908, "6200", "Wages Expense", "expense", "expense", "debit", false)
	env.insertAccount(t, env.company, 9909, "6210", "Employer Payroll Taxes", "expense", "expense", "debit", false)

	salaried, err := svc.SaveContact(ctx, env.actor, env.company.Id, ledger.ContactInput{DisplayName: "Alice", IsEmployee: true, Active: true})
	if err != nil {
		t.Fatal(err)
	}
	hourly, err := svc.SaveContact(ctx, env.actor, env.company.Id, ledger.ContactInput{DisplayName: "Ben", IsEmployee: true, Active: true})
	if err != nil {
		t.Fatal(err)
	}

	_, err = svc.SaveEmployeePayrollProfile(ctx, env.actor, env.company.Id, ledger.EmployeePayrollProfileInput{
		ContactID: salaried.ID, PayFrequency: "biweekly", PayType: "salary",
		RateCents: 7800000, VacationRateBps: 400, Active: true,
	})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := svc.SaveEmployeePayrollProfile(ctx, env.actor, env.company.Id, ledger.EmployeePayrollProfileInput{
		ContactID: hourly.ID, PayFrequency: "biweekly", PayType: "hourly",
		RateCents: 4000, VacationRateBps: 400, Active: true,
	}); err != nil {
		t.Fatalf("save hourly profile: %v", err)
	}

	run, err := svc.CreateAndCalculatePayRun(ctx, env.actor, env.company.Id, ledger.PayRunInput{
		PayFrequency: "biweekly", PeriodStart: "2026-02-01", PeriodEnd: "2026-02-14", PayDate: "2026-02-15",
		Items: []ledger.PayRunLineInput{
			{ContactID: salaried.ID},
			{ContactID: hourly.ID, Hours: "75.0000"},
		},
	})
	if err != nil || len(run.Items) != 2 || run.GrossCents <= 0 || run.NetCents >= run.GrossCents {
		t.Fatalf("calculate pay run = %+v, err=%v", run, err)
	}
	if run.EmployeeDeductionsCents != 3000 || run.EmployerContributionsCents != 600 || run.NetCents != run.GrossCents-3000 {
		t.Fatalf("custom tax totals: %+v", run)
	}

	posted, err := svc.PostPayRun(ctx, env.actor, env.company.Id, run.ID, ledger.PayRunPostingAccounts{
		WagesExpenseAccountID:       9908,
		EmployerTaxExpenseAccountID: 9909,
		IncomeTaxPayableAccountID:   9903,
		NetPayClearingAccountID:     9907,
	})
	if err != nil || posted.Status != "posted" || posted.JournalEntryID == 0 {
		t.Fatalf("post pay run = %+v, err=%v", posted, err)
	}
	if got := int64(accountByCode(t, env.app, env.company.Id, "6200").GetFloat("balance_cents")); got != int64(run.GrossCents) {
		t.Fatalf("wages expense = %d, want %d", got, run.GrossCents)
	}
	if got := int64(accountByCode(t, env.app, env.company.Id, "2440").GetFloat("balance_cents")); got != int64(run.NetCents) {
		t.Fatalf("net pay clearing = %d, want %d", got, run.NetCents)
	}

	// Voiding reverses every balance cleanly back to 0.
	voided, err := svc.VoidPayRun(ctx, env.actor, env.company.Id, run.ID)
	if err != nil || voided.Status != "voided" {
		t.Fatalf("void pay run = %+v, err=%v", voided, err)
	}
	for _, code := range []string{"2420", "2440", "6200", "6210"} {
		if got := int64(accountByCode(t, env.app, env.company.Id, code).GetFloat("balance_cents")); got != 0 {
			t.Fatalf("account %s balance = %d after voiding pay run, want 0", code, got)
		}
	}

	integrity, err := ledger.CheckIntegrity(ctx, env.app, env.company.Id)
	if err != nil || !integrity.OK {
		t.Fatalf("integrity = %+v, err=%v", integrity, err)
	}
	auditRep, err := audit.Verify(env.app, env.company.Id)
	if err != nil || !auditRep.OK {
		t.Fatalf("audit = %+v, err=%v", auditRep, err)
	}
}

func TestPayRunYTDOrderStalenessAndVacationReversal(t *testing.T) {
	env := newAccountEnv(t)
	svc := ledger.NewService(env.app, env.access)
	ctx := context.Background()
	for _, code := range []string{"2430", "2440"} {
		env.insertAccount(t, env.company, mustPayrollCode(t, code), code, code, "liability", "current_liability", "credit", true)
	}
	for _, code := range []string{"6200", "6230"} {
		env.insertAccount(t, env.company, mustPayrollCode(t, code), code, code, "expense", "expense", "debit", true)
	}
	emp, err := svc.SaveContact(ctx, env.actor, env.company.Id, ledger.ContactInput{DisplayName: "Capped employee", IsEmployee: true, Active: true})
	if err != nil {
		t.Fatal(err)
	}
	profile, err := svc.SaveEmployeePayrollProfile(ctx, env.actor, env.company.Id, ledger.EmployeePayrollProfileInput{
		ContactID: emp.ID, PayFrequency: "biweekly", PayType: "salary", Active: true,
		AccrueVacation: true, VacationRateBps: 400, OpeningBalancesAsOf: "2026-02-01",
		OpeningYTD: &ledger.PayrollYTDAmounts{GrossCents: 7460000, NetPayCents: 7460000},
	})
	if err != nil {
		t.Fatal(err)
	}
	rawProfile, err := env.app.FindFirstRecordByFilter(ledger.CollectionEmployeePayrollProfiles, "public_id = {:id}", dbx.Params{"id": profile.ID})
	if err != nil {
		t.Fatal(err)
	}
	save := func(collection string, fields map[string]any) *core.Record {
		t.Helper()
		col, err := env.app.FindCollectionByNameOrId(collection)
		if err != nil {
			t.Fatal(err)
		}
		record := core.NewRecord(col)
		record.Set("company", env.company.Id)
		for key, value := range fields {
			record.Set(key, value)
		}
		if err := env.app.Save(record); err != nil {
			t.Fatal(err)
		}
		return record
	}
	dollars := save("time_off_policies", map[string]any{
		"public_id": 101, "code": "paid_leave", "name": "Paid leave", "unit": "dollars", "accrual_method": "per_pay_period",
		"rate_hundredths": 200, "annual_cap_cents": "3300", "is_active": true,
	})
	hours := save("time_off_policies", map[string]any{
		"public_id": 102, "code": "sick", "name": "Sick leave", "unit": "hours", "accrual_method": "per_pay_period",
		"rate_hundredths": 400, "is_active": true,
	})
	for _, policy := range []*core.Record{dollars, hours} {
		save("employee_time_off_policies", map[string]any{"profile": rawProfile.Id, "policy": policy.Id, "is_active": true})
	}

	input := ledger.PayRunInput{PayFrequency: "biweekly", PeriodStart: "2026-02-01", PeriodEnd: "2026-02-14", PayDate: "2026-02-15",
		Items: []ledger.PayRunLineInput{{ContactID: emp.ID, RegularPayCents: 200000}}}
	first, err := svc.CreateAndCalculatePayRun(ctx, env.actor, env.company.Id, input)
	if err != nil {
		t.Fatal(err)
	}
	second, err := svc.CreateAndCalculatePayRun(ctx, env.actor, env.company.Id, input)
	if err != nil {
		t.Fatal(err)
	}
	if row := first.Items[0]; row.TaxWithheldCents != 0 || row.NetPayCents != 200000 || row.VacationAccruedCents != 8000 || row.GrossCents != 200000 {
		t.Fatalf("first run: %+v", row)
	}
	if row := second.Items[0]; row.TaxWithheldCents != 0 || row.NetPayCents != 200000 {
		t.Fatalf("second run: %+v", row)
	}
	post := func(id int64) (ledger.PayRunResult, error) {
		return svc.PostPayRun(ctx, env.actor, env.company.Id, id, ledger.PayRunPostingAccounts{})
	}
	if _, err := post(second.ID); !errors.Is(err, ledger.ErrDocumentConflict) {
		t.Fatalf("posting same-day run out of order: %v", err)
	}
	posted, err := post(first.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got := accountByCode(t, env.app, env.company.Id, "2430").GetInt64("balance_cents"); got != 11300 {
		t.Fatalf("vacation and policy payable after posting = %d", got)
	}
	env.company.Set("lock_date", "2026-02-15")
	if err := env.app.Save(env.company); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.VoidPayRun(ctx, env.actor, env.company.Id, first.ID); err != nil {
		t.Fatal(err)
	}
	journal, err := env.app.FindFirstRecordByFilter(ledger.CollectionJournalEntries, "public_id = {:id}", dbx.Params{"id": posted.JournalEntryID})
	if err != nil {
		t.Fatal(err)
	}
	reversal, err := env.app.FindRecordById(ledger.CollectionJournalEntries, journal.GetString("reversed_by_entry"))
	location, tzErr := time.LoadLocation(env.company.GetString("timezone"))
	if tzErr != nil {
		t.Fatal(tzErr)
	}
	if err != nil || reversal.GetString("entry_date") != journal.GetDateTime("voided_at").Time().In(location).Format(time.DateOnly) {
		t.Fatalf("reversal entry = %v, error = %v", reversal, err)
	}
	env.company.Set("lock_date", "")
	if err := env.app.Save(env.company); err != nil {
		t.Fatal(err)
	}
	if _, err := post(second.ID); !errors.Is(err, ledger.ErrDocumentConflict) || !strings.Contains(err.Error(), "year-to-date changed") {
		t.Fatalf("posting stale run: %v", err)
	}
	recalculated, err := svc.RecalculatePayRun(ctx, env.actor, env.company.Id, second.ID, input)
	if err != nil || recalculated.Items[0].NetPayCents != 200000 {
		t.Fatalf("recalculation: %+v, %v", recalculated, err)
	}
	if got := accountByCode(t, env.app, env.company.Id, "2430").GetInt64("balance_cents"); got != 0 {
		t.Fatalf("vacation payable after reversal = %d", got)
	}
	for _, code := range []string{"vacation", "paid_leave", "sick"} {
		balance, err := env.app.FindFirstRecordByFilter("employee_accrual_balances", "company = {:company} && code = {:code}", dbx.Params{"company": env.company.Id, "code": code})
		if err != nil || balance.GetInt64("balance_cents") != 0 || balance.GetInt64("accrued_ytd_cents") != 0 ||
			balance.GetInt64("balance_hundredths") != 0 || balance.GetInt64("accrued_ytd_hundredths") != 0 {
			t.Fatalf("%s accrual balance after reversal: %v, %v", code, balance, err)
		}
	}
	if _, err := post(second.ID); err != nil {
		t.Fatal(err)
	}
}

func mustPayrollCode(t *testing.T, code string) int64 {
	t.Helper()
	id, err := strconv.ParseInt(code, 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// Mirrors tests/Feature/Payroll/WorkersCompTest.php and
// tests/Feature/Payroll/PayrollRemittanceTest.php.
func TestPayrollBackfillAccountsIsIdempotent(t *testing.T) {
	env := newAccountEnv(t)
	ctx := context.Background()
	env.insertAccount(t, env.company, 9955, "6200", "Existing wages", "expense", "expense", "debit", false)
	count, err := ledger.BackfillPayrollAccounts(ctx, env.app, env.company.Id)
	if err != nil || count != 9 {
		t.Fatalf("backfill created %d accounts: %v", count, err)
	}
	count, err = ledger.BackfillPayrollAccounts(ctx, env.app, env.company.Id)
	if err != nil || count != 0 {
		t.Fatalf("second backfill created %d accounts: %v", count, err)
	}
	existing := accountByCode(t, env.app, env.company.Id, "6200")
	if existing.GetString("name") != "Existing wages" || existing.GetBool("is_system") {
		t.Fatal("backfill changed the existing wages account")
	}
	tax := accountByCode(t, env.app, env.company.Id, "2420")
	if !tax.GetBool("is_system") || tax.GetString("subtype") != "current_liability" || tax.GetString("normal_balance") != "credit" {
		t.Fatal("backfill did not create the payroll tax liability account")
	}
	if accountByCode(t, env.app, env.company.Id, "2470").GetBool("is_system") {
		t.Fatal("voluntary deduction accounts must remain selectable")
	}
}

func TestPayRunManualEarnings(t *testing.T) {
	env := newAccountEnv(t)
	ctx := context.Background()
	svc := ledger.NewService(env.app, env.access)
	if _, err := ledger.BackfillPayrollAccounts(ctx, env.app, env.company.Id); err != nil {
		t.Fatal(err)
	}
	overtimeAccount := env.insertAccount(t, env.company, 9811, "7000", "Overtime", "expense", "expense", "debit", false)
	emp, err := svc.SaveContact(ctx, env.actor, env.company.Id, ledger.ContactInput{DisplayName: "Salaried employee", IsEmployee: true, Active: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SaveEmployeePayrollProfile(ctx, env.actor, env.company.Id, ledger.EmployeePayrollProfileInput{
		ContactID: emp.ID, PayFrequency: "biweekly", PayType: "salary", RateCents: 7800000, VacationRateBps: 400, Active: true,
	}); err != nil {
		t.Fatal(err)
	}
	input := ledger.PayRunInput{PayFrequency: "biweekly", PeriodStart: "2026-03-01", PeriodEnd: "2026-03-14", PayDate: "2026-03-15",
		Items: []ledger.PayRunLineInput{{ContactID: emp.ID, ManualEarnings: []ledger.PayrollManualEarningInput{
			{Code: "overtime", Hours: "4", ExpenseAccountID: overtimeAccount.GetInt64("public_id")},
			{Code: "bonus", AmountCents: 60000},
		}}},
	}
	run, err := svc.CreateAndCalculatePayRun(ctx, env.actor, env.company.Id, input)
	if err != nil {
		t.Fatal(err)
	}
	line := run.Items[0]
	if len(line.ManualEarnings) != 2 || line.ManualEarnings[0].AmountCents != 22500 || line.VacationPayCents != 15300 ||
		line.GrossCents != 397800 || line.NetPayCents != 397800 || line.EmployeeDeductionsCents != 0 {
		t.Fatalf("manual earnings payroll line: %+v", line)
	}
	if _, err := svc.PostPayRun(ctx, env.actor, env.company.Id, run.ID, ledger.PayRunPostingAccounts{}); err != nil {
		t.Fatal(err)
	}
	if got := accountByCode(t, env.app, env.company.Id, "7000").GetInt64("balance_cents"); got != 22500 {
		t.Fatalf("overtime expense = %d", got)
	}
	if got := accountByCode(t, env.app, env.company.Id, "6200").GetInt64("balance_cents"); got != 375300 {
		t.Fatalf("default wages expense = %d", got)
	}
}

func TestPayrollRecurringBenefitDeductionAndAccruedPaySettlement(t *testing.T) {
	env := newAccountEnv(t)
	ctx := context.Background()
	svc := ledger.NewService(env.app, env.access)
	if _, err := ledger.BackfillPayrollAccounts(ctx, env.app, env.company.Id); err != nil {
		t.Fatal(err)
	}
	employee, err := svc.SaveContact(ctx, env.actor, env.company.Id, ledger.ContactInput{DisplayName: "Recurring employee", IsEmployee: true, Active: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SaveEmployeePayrollProfile(ctx, env.actor, env.company.Id, ledger.EmployeePayrollProfileInput{
		ContactID: employee.ID, PayFrequency: "biweekly", PayType: "salary", Active: true,
	}); err != nil {
		t.Fatal(err)
	}
	policies, err := env.app.FindCollectionByNameOrId("time_off_policies")
	if err != nil {
		t.Fatal(err)
	}
	policy := core.NewRecord(policies)
	for key, value := range map[string]any{"public_id": 103, "company": env.company.Id, "code": "leave_pay", "name": "Leave pay", "unit": "dollars",
		"accrual_method": "manual", "paid": true, "is_active": true} {
		policy.Set(key, value)
	}
	if err := env.app.Save(policy); err != nil {
		t.Fatal(err)
	}
	maxDeduction := ledger.Cents(3500)
	taxable := true
	recurring := []ledger.PayrollRecurringItem{
		{Kind: "contribution", Code: "group_life", Name: "Group life insurance", Type: "insurance", Taxable: &taxable, AmountCents: 20000, Active: true},
		{Kind: "deduction", Code: "union", Name: "Union dues", Type: "union", AmountCents: 3500, AnnualMaximumCents: &maxDeduction, Active: true},
		{Kind: "accrual", Code: "leave_pay", Name: "Leave pay", CalcBasis: "dollars", AmountCents: 8000, Active: true},
	}
	if err := svc.SetPayrollRecurringItems(ctx, env.actor, env.company.Id, employee.ID, recurring); err != nil {
		t.Fatal(err)
	}
	first, err := svc.CreateAndCalculatePayRun(ctx, env.actor, env.company.Id, ledger.PayRunInput{
		PayFrequency: "biweekly", PeriodStart: "2026-03-01", PeriodEnd: "2026-03-14", PayDate: "2026-03-15",
		Items: []ledger.PayRunLineInput{{ContactID: employee.ID, RegularPayCents: 200000}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if row := first.Items[0]; row.GrossCents != 200000 || row.EmployeeDeductionsCents != 3500 || row.EmployerContributionsCents != 20000 ||
		row.TaxWithheldCents != 0 || row.NetPayCents != 196500 {
		t.Fatalf("recurring benefit calculation: %+v", row)
	}
	post := func(id int64) {
		t.Helper()
		if _, err := svc.PostPayRun(ctx, env.actor, env.company.Id, id, ledger.PayRunPostingAccounts{}); err != nil {
			t.Fatal(err)
		}
	}
	post(first.ID)
	if got := accountByCode(t, env.app, env.company.Id, "2470").GetInt64("balance_cents"); got != 23500 {
		t.Fatalf("employee benefits liability = %d", got)
	}
	if err := svc.SetPayrollRecurringItems(ctx, env.actor, env.company.Id, employee.ID, recurring[:2]); err != nil {
		t.Fatal(err)
	}
	second, err := svc.CreateAndCalculatePayRun(ctx, env.actor, env.company.Id, ledger.PayRunInput{
		PayFrequency: "biweekly", PeriodStart: "2026-03-01", PeriodEnd: "2026-03-14", PayDate: "2026-03-15",
		Items: []ledger.PayRunLineInput{{ContactID: employee.ID, RegularPayCents: 200000,
			ManualEarnings: []ledger.PayrollManualEarningInput{{Code: "leave_pay", AmountCents: 10000}}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(second.Items[0].RecurringDeductions) != 0 {
		t.Fatal("annual recurring deduction maximum was exceeded")
	}
	post(second.ID)
	if got := accountByCode(t, env.app, env.company.Id, "2430").GetInt64("balance_cents"); got != 0 {
		t.Fatalf("leave payable after settlement = %d", got)
	}
	if got := accountByCode(t, env.app, env.company.Id, "6200").GetInt64("balance_cents"); got != 402000 {
		t.Fatalf("wages after settlement = %d", got)
	}
	if _, err := svc.VoidPayRun(ctx, env.actor, env.company.Id, second.ID); err != nil {
		t.Fatal(err)
	}
	if got := accountByCode(t, env.app, env.company.Id, "2430").GetInt64("balance_cents"); got != 8000 {
		t.Fatalf("leave payable after reversal = %d", got)
	}
	balance, err := env.app.FindFirstRecordByFilter("employee_accrual_balances", "company = {:company} && code = 'leave_pay'",
		dbx.Params{"company": env.company.Id})
	if err != nil || balance.GetInt64("balance_cents") != 8000 || balance.GetInt64("used_ytd_cents") != 0 {
		t.Fatalf("leave balance after reversal: %v, %v", balance, err)
	}
}

// Mirrors tests/Feature/Payroll/BankedTimeTest.php.
func TestPayRunBankedOvertimeLiabilityAndVoid(t *testing.T) {
	env := newAccountEnv(t)
	ctx := context.Background()
	svc := ledger.NewService(env.app, env.access)
	if _, err := ledger.BackfillPayrollAccounts(ctx, env.app, env.company.Id); err != nil {
		t.Fatal(err)
	}
	env.company.Set("payroll_banked_overtime_liability", true)
	if err := env.app.Save(env.company); err != nil {
		t.Fatal(err)
	}
	employee, err := svc.SaveContact(ctx, env.actor, env.company.Id, ledger.ContactInput{DisplayName: "Banked employee", IsEmployee: true, Active: true})
	if err != nil {
		t.Fatal(err)
	}
	profile := ledger.EmployeePayrollProfileInput{ContactID: employee.ID, PayFrequency: "biweekly", PayType: "hourly",
		RateCents: 2500, Active: true, BankedOvertimeEnabled: true}
	if _, err := svc.SaveEmployeePayrollProfile(ctx, env.actor, env.company.Id, profile); err != nil {
		t.Fatal(err)
	}
	input := ledger.PayRunInput{PayFrequency: "biweekly", PeriodStart: "2026-03-01", PeriodEnd: "2026-03-14", PayDate: "2026-03-15",
		Items: []ledger.PayRunLineInput{{ContactID: employee.ID, Hours: "80",
			ManualEarnings: []ledger.PayrollManualEarningInput{{Code: "overtime_banked", Hours: "4"}}}},
	}
	if _, err := svc.CreateAndCalculatePayRun(ctx, env.actor, env.company.Id, input); !errors.Is(err, ledger.ErrInvalidDocument) {
		t.Fatalf("banking without an agreement: %v", err)
	}
	profile.BankedOvertimeAgreementDate = "2026-01-01"
	if _, err := svc.SaveEmployeePayrollProfile(ctx, env.actor, env.company.Id, profile); err != nil {
		t.Fatal(err)
	}
	run, err := svc.CreateAndCalculatePayRun(ctx, env.actor, env.company.Id, input)
	if err != nil {
		t.Fatal(err)
	}
	if row := run.Items[0]; row.GrossCents != 200000 || row.ManualEarnings[0].BankedHoursHundredths != 600 || row.ManualEarnings[0].AmountCents != 0 {
		t.Fatalf("banked overtime earning: %+v", row)
	}
	if _, err := svc.PostPayRun(ctx, env.actor, env.company.Id, run.ID, ledger.PayRunPostingAccounts{}); err != nil {
		t.Fatal(err)
	}
	if got := accountByCode(t, env.app, env.company.Id, "2435").GetInt64("balance_cents"); got != 15000 {
		t.Fatalf("banked overtime liability = %d", got)
	}
	if _, err := svc.VoidPayRun(ctx, env.actor, env.company.Id, run.ID); err != nil {
		t.Fatal(err)
	}
	if got := accountByCode(t, env.app, env.company.Id, "2435").GetInt64("balance_cents"); got != 0 {
		t.Fatalf("banked overtime liability after void = %d", got)
	}
}

func TestPayRunPostsEmployeeWagesToProfileAccount(t *testing.T) {
	env := newAccountEnv(t)
	svc := ledger.NewServiceWithTaxCalculator(env.app, env.access, fixedPayrollTax{})
	ctx := context.Background()
	env.insertAccount(t, env.company, 9953, "2420", "Income Tax Payable", "liability", "current_liability", "credit", true)
	env.insertAccount(t, env.company, 9957, "2440", "Net Pay Clearing", "liability", "current_liability", "credit", true)
	env.insertAccount(t, env.company, 9958, "6200", "Wages Expense", "expense", "expense", "debit", false)
	env.insertAccount(t, env.company, 9959, "6210", "Employer Payroll Taxes", "expense", "expense", "debit", false)
	env.insertAccount(t, env.company, 9960, "6250", "Field Wages", "expense", "expense", "debit", false)

	employee, err := svc.SaveContact(ctx, env.actor, env.company.Id, ledger.ContactInput{DisplayName: "Carla", IsEmployee: true, Active: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SaveEmployeePayrollProfile(ctx, env.actor, env.company.Id, ledger.EmployeePayrollProfileInput{
		ContactID: employee.ID, PayFrequency: "biweekly", PayType: "salary", RateCents: 5200000,
		VacationRateBps: 0, Active: true, WageExpenseAccountID: 9960,
	}); err != nil {
		t.Fatal(err)
	}
	run, err := svc.CreateAndCalculatePayRun(ctx, env.actor, env.company.Id, ledger.PayRunInput{
		PayFrequency: "biweekly", PeriodStart: "2026-03-01", PeriodEnd: "2026-03-14", PayDate: "2026-03-15",
		Items: []ledger.PayRunLineInput{{ContactID: employee.ID}},
	})
	if err != nil || run.GrossCents <= 0 {
		t.Fatalf("calculate run = %+v, err=%v", run, err)
	}
	if _, err := svc.PostPayRun(ctx, env.actor, env.company.Id, run.ID, ledger.PayRunPostingAccounts{
		WagesExpenseAccountID: 9958, EmployerTaxExpenseAccountID: 9959,
		IncomeTaxPayableAccountID: 9953, NetPayClearingAccountID: 9957,
	}); err != nil {
		t.Fatal(err)
	}
	if got := int64(accountByCode(t, env.app, env.company.Id, "6200").GetFloat("balance_cents")); got != 0 {
		t.Fatalf("default wages balance = %d, want 0", got)
	}
	if got := int64(accountByCode(t, env.app, env.company.Id, "6250").GetFloat("balance_cents")); got != int64(run.GrossCents) {
		t.Fatalf("profile wage balance = %d, want %d", got, run.GrossCents)
	}
}
