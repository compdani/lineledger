package ledger_test

import (
	"context"
	"testing"

	"github.com/compdani/lineledger/internal/ledger"
)

// One test per row of the earning-branch table in migration/lane-notes/parity-fixes-3.md.
// Each worked example is in cents and traces app/Services/Payroll/CalculatePayRun.php.

func TestPayrollRegularEarningsFollowPayBasis(t *testing.T) {
	env, svc := payrollTimeService(t)
	ctx := context.Background()
	for _, tc := range []struct {
		name        string
		basis       string
		rate        ledger.Cents
		hours       string
		wantGross   ledger.Cents
		wantRegular ledger.Cents
	}{
		{"salary", "salary", 2600000, "", 100000, 100000},
		{"hourly", "hourly", 2000, "10", 20000, 20000},
		{"commission", "commission", 0, "", 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			employee := payrollTestEmployee(t, env, svc, "Regular "+tc.name)
			payrollTestProfile(t, env, svc, employee.ID, tc.basis, int64(tc.rate))
			run, err := svc.CreateAndCalculatePayRun(ctx, env.actor, env.company.Id, ledger.PayRunInput{
				PayFrequency: "biweekly", PeriodStart: "2025-07-01", PeriodEnd: "2025-07-14", PayDate: "2025-07-18",
				Items: []ledger.PayRunLineInput{{ContactID: employee.ID, Hours: tc.hours}},
			})
			if err != nil {
				t.Fatal(err)
			}
			item := run.Items[0]
			if run.GrossCents != tc.wantGross || item.GrossCents != tc.wantGross || item.RegularPayCents != tc.wantRegular ||
				run.NetCents != tc.wantGross {
				t.Fatalf("%s: run=%+v item=%+v", tc.name, run, item)
			}
		})
	}
}

func TestPayrollOvertimeMultipliers(t *testing.T) {
	env, svc := payrollTimeService(t)
	ctx := context.Background()
	for _, tc := range []struct {
		code string
		want ledger.Cents
	}{{"overtime", 6000}, {"overtime_double", 8000}} {
		t.Run(tc.code, func(t *testing.T) {
			employee := payrollTestEmployee(t, env, svc, "Overtime "+tc.code)
			payrollTestProfile(t, env, svc, employee.ID, "hourly", 2000)
			run, err := svc.CreateAndCalculatePayRun(ctx, env.actor, env.company.Id, ledger.PayRunInput{
				PayFrequency: "biweekly", PeriodStart: "2025-07-01", PeriodEnd: "2025-07-14", PayDate: "2025-07-18",
				Items: []ledger.PayRunLineInput{{ContactID: employee.ID, Hours: "10",
					ManualEarnings: []ledger.PayrollManualEarningInput{{Code: tc.code, CalcKind: "hours", Hours: "2"}}}},
			})
			if err != nil {
				t.Fatal(err)
			}
			if len(run.Items[0].ManualEarnings) != 1 || run.Items[0].ManualEarnings[0].AmountCents != tc.want ||
				run.GrossCents != 20000+tc.want {
				t.Fatalf("%s manual earnings = %+v gross=%d", tc.code, run.Items[0].ManualEarnings, run.GrossCents)
			}
		})
	}
}

func TestPayrollBankedOvertimePaysNoCash(t *testing.T) {
	env, svc := payrollTimeService(t)
	ctx := context.Background()
	if _, err := ledger.BackfillPayrollAccounts(ctx, env.app, env.company.Id); err != nil {
		t.Fatal(err)
	}
	employee := payrollTestEmployee(t, env, svc, "Banked Bea")
	if _, err := svc.SaveEmployeePayrollProfile(ctx, env.actor, env.company.Id, ledger.EmployeePayrollProfileInput{
		ContactID: employee.ID, PayFrequency: "biweekly", PayType: "hourly", RateCents: 2000,
		Active: true, BankedOvertimeEnabled: true, BankedOvertimeAgreementDate: "2025-01-02",
	}); err != nil {
		t.Fatal(err)
	}
	run, err := svc.CreateAndCalculatePayRun(ctx, env.actor, env.company.Id, ledger.PayRunInput{
		PayFrequency: "biweekly", PeriodStart: "2025-07-01", PeriodEnd: "2025-07-14", PayDate: "2025-07-18",
		Items: []ledger.PayRunLineInput{{ContactID: employee.ID, Hours: "10",
			ManualEarnings: []ledger.PayrollManualEarningInput{{Code: "overtime_banked", CalcKind: "hours", Hours: "2"}}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if earning := run.Items[0].ManualEarnings; len(earning) != 1 || earning[0].AmountCents != 0 || earning[0].Hours != "2" {
		t.Fatalf("banked earning = %+v", run.Items[0].ManualEarnings)
	}
	if run.GrossCents != 20000 {
		t.Fatalf("banked overtime gross = %d, want 20000", run.GrossCents)
	}
	accruals, err := env.app.FindRecordsByFilter("pay_run_line_accruals",
		"company = {:company} && code = 'banked'", "", 0, 0, map[string]any{"company": env.company.Id})
	if err != nil || len(accruals) != 1 || accruals[0].GetInt64("hours_hundredths") != 300 {
		t.Fatalf("banked accrual = %+v, %v", accruals, err)
	}
}

func TestPayrollUnpaidLeavePaysNothing(t *testing.T) {
	env, svc := payrollTimeService(t)
	ctx := context.Background()
	if _, err := svc.SaveTimeOffPolicy(ctx, env.actor, env.company.Id, ledger.TimeOffPolicyInput{
		Code: "unpaid_hours", Name: "Unpaid", Category: "unpaid", Unit: "hours",
		AccrualMethod: "manual", RateHours: "0", Paid: false, IsActive: true,
	}); err != nil {
		t.Fatal(err)
	}
	employee := payrollTestEmployee(t, env, svc, "Unpaid Uma")
	payrollTestProfile(t, env, svc, employee.ID, "hourly", 2000)
	run, err := svc.CreateAndCalculatePayRun(ctx, env.actor, env.company.Id, ledger.PayRunInput{
		PayFrequency: "biweekly", PeriodStart: "2025-07-01", PeriodEnd: "2025-07-14", PayDate: "2025-07-18",
		Items: []ledger.PayRunLineInput{{ContactID: employee.ID, Hours: "10",
			ManualEarnings: []ledger.PayrollManualEarningInput{{Code: "unpaid_hours", CalcKind: "amount", AmountCents: 9000}}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if run.Items[0].ManualEarnings[0].AmountCents != 0 || run.GrossCents != 20000 {
		t.Fatalf("unpaid leave = %+v gross=%d", run.Items[0].ManualEarnings, run.GrossCents)
	}
}

func TestPayrollStatHolidayOperatorAndPulledSalary(t *testing.T) {
	env, svc := payrollTimeService(t)
	ctx := context.Background()
	for _, tc := range []struct {
		name        string
		hours       string
		wantEarning ledger.Cents
		wantGross   ledger.Cents
	}{{"operator", "1", 1250, 101250}, {"pulled", "8", 0, 100000}} {
		t.Run(tc.name, func(t *testing.T) {
			employee := payrollTestEmployee(t, env, svc, "Holiday "+tc.name)
			payrollTestProfile(t, env, svc, employee.ID, "salary", 2600000)
			line := ledger.PayRunLineInput{ContactID: employee.ID}
			if tc.name == "operator" {
				line.ManualEarnings = []ledger.PayrollManualEarningInput{{Code: "stat_holiday", CalcKind: "hours", Hours: tc.hours}}
			} else {
				if _, err := svc.SaveTimeEntry(ctx, env.actor, env.company.Id, ledger.TimeEntryInput{
					ContactID: employee.ID, DateWorked: "2025-07-02", Hours: tc.hours, PayCode: "stat_holiday",
				}); err != nil {
					t.Fatal(err)
				}
			}
			run, err := svc.CreateAndCalculatePayRun(ctx, env.actor, env.company.Id, ledger.PayRunInput{
				PayFrequency: "biweekly", PeriodStart: "2025-07-01", PeriodEnd: "2025-07-14", PayDate: "2025-07-18",
				Items: []ledger.PayRunLineInput{line},
			})
			if err != nil {
				t.Fatal(err)
			}
			if tc.name == "pulled" {
				if _, err := svc.PullTimeEntriesIntoPayRun(ctx, env.actor, env.company.Id, run.ID); err != nil {
					t.Fatal(err)
				}
				detail, err := svc.PayRunDetail(ctx, env.actor, env.company.Id, run.ID)
				if err != nil {
					t.Fatal(err)
				}
				run = detail
			}
			var earned ledger.Cents
			for _, earning := range run.Items[0].ManualEarnings {
				if earning.Code == "stat_holiday" {
					earned = earning.AmountCents
					if tc.name == "pulled" && (earning.Hours != "8.00" || earning.Source != ledger.PullTimeEntriesSource) {
						t.Fatalf("pulled holiday row = %+v", earning)
					}
				}
			}
			if earned != tc.wantEarning || run.GrossCents != tc.wantGross {
				t.Fatalf("%s stat holiday = %d gross %d, want %d/%d", tc.name, earned, run.GrossCents, tc.wantEarning, tc.wantGross)
			}
		})
	}
}

func TestPayrollEffectiveHourlyRateUsesCompanyStandardHours(t *testing.T) {
	env, svc := payrollTimeService(t)
	ctx := context.Background()
	env.company.Set("payroll_standard_annual_hours", 2000)
	if err := env.app.Save(env.company); err != nil {
		t.Fatal(err)
	}
	employee := payrollTestEmployee(t, env, svc, "Rate Rae")
	payrollTestProfile(t, env, svc, employee.ID, "salary", 2600000)
	run, err := svc.CreateAndCalculatePayRun(ctx, env.actor, env.company.Id, ledger.PayRunInput{
		PayFrequency: "biweekly", PeriodStart: "2025-07-01", PeriodEnd: "2025-07-14", PayDate: "2025-07-18",
		Items: []ledger.PayRunLineInput{{ContactID: employee.ID,
			ManualEarnings: []ledger.PayrollManualEarningInput{{Code: "stat_holiday", CalcKind: "hours", Hours: "1"}}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := run.Items[0].ManualEarnings[0].AmountCents; got != 1300 {
		t.Fatalf("effective hourly rate = %d, want 1300", got)
	}
}

func TestPulledSalariedLeaveSettlesAccruedDollarsAtZeroCash(t *testing.T) {
	env, svc := payrollTimeService(t)
	ctx := context.Background()
	if _, err := ledger.BackfillPayrollAccounts(ctx, env.app, env.company.Id); err != nil {
		t.Fatal(err)
	}
	vacationPayable := accountByCode(t, env.app, env.company.Id, "2430")
	policy, err := svc.SaveTimeOffPolicy(ctx, env.actor, env.company.Id, ledger.TimeOffPolicyInput{
		Code: "vacation_pay", Name: "Vacation pay", Category: "vacation", Unit: "dollars",
		AccrualMethod: "manual", RateHours: "0", Paid: true, IsActive: true,
		LiabilityAccountID: vacationPayable.GetInt64("public_id"),
	})
	if err != nil {
		t.Fatal(err)
	}
	employee := payrollTestEmployee(t, env, svc, "Settled Sal")
	rows := []ledger.TimeOffPolicyAssignmentInput{{TimeOffPolicyID: policy.ID, OpeningBalance: "100.00"}}
	if _, err := svc.SaveEmployeePayrollProfile(ctx, env.actor, env.company.Id, ledger.EmployeePayrollProfileInput{
		ContactID: employee.ID, PayFrequency: "biweekly", PayType: "salary", RateCents: 2600000,
		Active: true, TimeOffPolicies: &rows,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SaveTimeEntry(ctx, env.actor, env.company.Id, ledger.TimeEntryInput{
		ContactID: employee.ID, DateWorked: "2025-07-02", Hours: "8", PayCode: "vacation_pay",
	}); err != nil {
		t.Fatal(err)
	}
	run, err := svc.CreateAndCalculatePayRun(ctx, env.actor, env.company.Id, ledger.PayRunInput{
		PayFrequency: "biweekly", PeriodStart: "2025-07-01", PeriodEnd: "2025-07-14", PayDate: "2025-07-18",
		Items: []ledger.PayRunLineInput{{ContactID: employee.ID}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.PullTimeEntriesIntoPayRun(ctx, env.actor, env.company.Id, run.ID); err != nil {
		t.Fatal(err)
	}
	detail, err := svc.PayRunDetail(ctx, env.actor, env.company.Id, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if detail.GrossCents != 100000 || detail.NetCents != 100000 {
		t.Fatalf("settled leave gross/net = %d/%d", detail.GrossCents, detail.NetCents)
	}
	if earning := detail.Items[0].ManualEarnings; len(earning) != 1 || earning[0].AmountCents != 0 || earning[0].Hours != "8.00" {
		t.Fatalf("settled leave earning = %+v", detail.Items[0].ManualEarnings)
	}
	posted, err := svc.PostPayRun(ctx, env.actor, env.company.Id, run.ID, ledger.PayRunPostingAccounts{})
	if err != nil {
		t.Fatal(err)
	}
	entry, err := env.app.FindFirstRecordByFilter(ledger.CollectionJournalEntries, "company = {:company} && public_id = {:id}",
		map[string]any{"company": env.company.Id, "id": posted.JournalEntryID})
	if err != nil {
		t.Fatal(err)
	}
	lines, err := env.app.FindRecordsByFilter(ledger.CollectionJournalLines, "company = {:company} && journal_entry = {:entry}",
		"", 0, 0, map[string]any{"company": env.company.Id, "entry": entry.Id})
	if err != nil {
		t.Fatal(err)
	}
	byAccount := map[string]int64{}
	for _, line := range lines {
		byAccount[line.GetString("account")] += line.GetInt64("debit_cents") - line.GetInt64("credit_cents")
	}
	if byAccount[vacationPayable.Id] != 10000 || byAccount[accountByCode(t, env.app, env.company.Id, "6200").Id] != 90000 {
		t.Fatalf("accrual settlement legs = %+v", byAccount)
	}
}
