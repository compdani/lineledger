package ledger_test

import (
	"context"
	"errors"
	"testing"

	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/ledger"
	"github.com/compdani/lineledger/internal/payroll"
	"github.com/compdani/lineledger/internal/reporting"
)

type recordingTaxCalculator struct {
	input payroll.TaxInput
}

func (r *recordingTaxCalculator) Calculate(input payroll.TaxInput) (payroll.TaxAmounts, error) {
	r.input = input
	return payroll.TaxAmounts{}, nil
}

func TestPulledTimeOffCashDependsOnPayBasisAndSource(t *testing.T) {
	env, svc := payrollTimeService(t)
	ctx := context.Background()
	for _, policy := range []struct {
		code string
		paid bool
	}{{"vacation_hours", true}, {"unpaid_hours", false}} {
		_, err := svc.SaveTimeOffPolicy(ctx, env.actor, env.company.Id, ledger.TimeOffPolicyInput{
			Code: policy.code, Name: policy.code, Category: "vacation", Unit: "hours", AccrualMethod: "manual",
			RateHours: "0", Paid: policy.paid, IsActive: true,
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		basis                                   string
		rate, pulledPay, regular, manualHourPay ledger.Cents
	}{{"salary", 2600000, 0, 100000, 1250}, {"hourly", 2000, 16000, 0, 2000}, {"commission", 0, 0, 0, 0}} {
		t.Run(tc.basis, func(t *testing.T) {
			employee := payrollTestEmployee(t, env, svc, tc.basis)
			payrollTestProfile(t, env, svc, employee.ID, tc.basis, int64(tc.rate))
			for i, code := range []string{"vacation_hours", "stat_holiday", "unpaid_hours"} {
				date := []string{"2025-06-02", "2025-06-03", "2025-06-04"}[i]
				if _, err := svc.SaveTimeEntry(ctx, env.actor, env.company.Id, ledger.TimeEntryInput{
					ContactID: employee.ID, DateWorked: date, Hours: "8", PayCode: code,
				}); err != nil {
					t.Fatal(err)
				}
			}
			run, err := svc.CreateAndCalculatePayRun(ctx, env.actor, env.company.Id, ledger.PayRunInput{
				PayFrequency: "biweekly", PeriodStart: "2025-06-01", PeriodEnd: "2025-06-14", PayDate: "2025-06-20",
				Items: []ledger.PayRunLineInput{{ContactID: employee.ID, ManualEarnings: []ledger.PayrollManualEarningInput{
					{Code: "vacation_hours", CalcKind: "amount", AmountCents: 5000},
					{Code: "unpaid_hours", CalcKind: "amount", AmountCents: 9000},
					{Code: "stat_holiday", CalcKind: "hours", Hours: "1"},
				}}},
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
			wants := map[string]ledger.Cents{
				"vacation_hours": 5000, "unpaid_hours": 0, "stat_holiday": tc.manualHourPay,
				"time_entries:vacation_hours": tc.pulledPay, "time_entries:stat_holiday": tc.pulledPay, "time_entries:unpaid_hours": 0,
			}
			for _, earning := range detail.Items[0].ManualEarnings {
				key := earning.Code
				if earning.Source == ledger.PullTimeEntriesSource {
					key = earning.Source + ":" + key
					if earning.Hours != "8.00" {
						t.Errorf("%s hours = %q, want 8.00", key, earning.Hours)
					}
				}
				if want, ok := wants[key]; !ok || earning.AmountCents != want {
					t.Errorf("%s pays %d cents, want %d", key, earning.AmountCents, want)
				}
				delete(wants, key)
			}
			if want := tc.regular + 5000 + tc.manualHourPay + 2*tc.pulledPay; len(wants) != 0 || detail.GrossCents != want || detail.NetCents != want {
				t.Fatalf("gross/net = %d/%d, want %d, missing rows %v", detail.GrossCents, detail.NetCents, want, wants)
			}
			if _, err := svc.PullTimeEntriesIntoPayRun(ctx, env.otherActor, env.other.Id, run.ID); !errors.Is(err, ledger.ErrDocumentNotFound) {
				t.Fatalf("foreign payroll pull = %v", err)
			}
		})
	}
}

func TestPayrollReportableGrossAndCashJournal(t *testing.T) {
	env := newAccountEnv(t)
	recording := &recordingTaxCalculator{}
	svc := ledger.NewServiceWithTaxCalculator(env.app, env.access, recording)
	ctx := context.Background()
	if _, err := ledger.BackfillPayrollAccounts(ctx, env.app, env.company.Id); err != nil {
		t.Fatal(err)
	}
	env.insertAccount(t, env.company, 9950, "6250", "Reimbursed expenses", "expense", "expense", "debit", false)
	employee := payrollTestEmployee(t, env, svc, "Reimbursement recipient")
	_, err := svc.SaveEmployeePayrollProfile(ctx, env.actor, env.company.Id, ledger.EmployeePayrollProfileInput{
		ContactID: employee.ID, PayFrequency: "biweekly", PayType: "salary", RateCents: 2600000,
		VacationRateBps: 400, Active: true, OpeningBalancesAsOf: "2026-01-01",
		OpeningYTD: &ledger.PayrollYTDAmounts{GrossCents: 20000, NetPayCents: 21000},
	})
	if err != nil {
		t.Fatal(err)
	}
	netOnly := true
	items := []ledger.PayrollRecurringItem{
		{Kind: "earning", Code: "reimbursement", Name: "Reimbursement", AmountCents: 15000, ExpenseAccountID: 9950, NetPayOnly: &netOnly, Active: true},
		{Kind: "earning", Code: "non_cash", Name: "Noncash benefit", AmountCents: 7000, BasesOnly: true, Active: true},
		{Kind: "deduction", Code: "union", Name: "Union dues", CalcType: "percent_of_gross", PercentBP: 500, Active: true},
	}
	if err := svc.SetPayrollRecurringItems(ctx, env.actor, env.company.Id, employee.ID, items); err != nil {
		t.Fatal(err)
	}
	run, err := svc.CreateAndCalculatePayRun(ctx, env.actor, env.company.Id, ledger.PayRunInput{
		PayFrequency: "biweekly", PeriodStart: "2026-03-01", PeriodEnd: "2026-03-14", PayDate: "2026-03-15",
		Items: []ledger.PayRunLineInput{{ContactID: employee.ID}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if run.GrossCents != 104000 || run.NetCents != 113800 || run.EmployeeDeductionsCents != 5200 || run.Items[0].VacationPayCents != 4000 {
		t.Fatalf("payroll totals = %+v", run)
	}
	if recording.input.GrossCents != 119000 || recording.input.TaxableCents != 111000 {
		t.Fatalf("tax input gross/taxable = %d/%d, want 119000/111000", recording.input.GrossCents, recording.input.TaxableCents)
	}
	if _, err := svc.PostPayRun(ctx, env.otherActor, env.other.Id, run.ID, ledger.PayRunPostingAccounts{}); !errors.Is(err, ledger.ErrDocumentNotFound) {
		t.Fatalf("foreign payroll post = %v", err)
	}
	if _, err := svc.PostPayRun(ctx, env.actor, env.company.Id, run.ID, ledger.PayRunPostingAccounts{}); err != nil {
		t.Fatal(err)
	}
	tenant, err := env.access.AuthorizeInTx(env.app, env.actor, env.company.Id, access.CompanyAuthOptions{
		AllowedAudiences: []access.ActorKind{access.ActorStaff},
		AllSections:      []auth.Section{auth.SectionPayroll},
	})
	if err != nil {
		t.Fatal(err)
	}
	tables, err := reporting.PayrollRegister(ctx, env.app, tenant, reporting.Parameters{
		Period: reporting.Period{Start: "2026-03-01", End: "2026-03-31"},
	})
	if err != nil || len(tables) != 1 || len(tables[0].Rows) != 1 {
		t.Fatalf("payroll register = %+v, %v", tables, err)
	}
	if gross, net := tables[0].Rows[0].Values["gross_cents"], tables[0].Rows[0].Values["net_cents"]; gross != ledger.Cents(104000) || net != ledger.Cents(113800) {
		t.Fatalf("register gross/net = %v/%v", gross, net)
	}
	stub, err := svc.StaffPayStub(ctx, env.actor, env.company.Id, run.Items[0].ID)
	if err != nil || stub.GrossCents != 104000 || stub.YTDGrossCents != 104000 || stub.YTDNetCents != 113800 {
		t.Fatalf("pay stub = %+v, %v", stub, err)
	}
	check := func(code string, want int64) {
		t.Helper()
		if got := accountByCode(t, env.app, env.company.Id, code).GetInt64("balance_cents"); got != want {
			t.Fatalf("account %s = %d cents, want %d", code, got, want)
		}
	}
	check("6200", 104000)
	check("6250", 15000)
	check("2440", 113800)
	check("2470", 5200)
	if _, err := svc.VoidPayRun(ctx, env.actor, env.company.Id, run.ID); err != nil {
		t.Fatal(err)
	}
	for _, code := range []string{"6200", "6250", "2440", "2470"} {
		check(code, 0)
	}
}

func TestLegacyStoredGrossStillPostsAndYTDChecksAcceptIt(t *testing.T) {
	env, svc := payrollTimeService(t)
	ctx := context.Background()
	if _, err := ledger.BackfillPayrollAccounts(ctx, env.app, env.company.Id); err != nil {
		t.Fatal(err)
	}
	env.insertAccount(t, env.company, 9950, "6250", "Reimbursed expenses", "expense", "expense", "debit", false)
	employee := payrollTestEmployee(t, env, svc, "Legacy Lee")
	if _, err := svc.SaveEmployeePayrollProfile(ctx, env.actor, env.company.Id, ledger.EmployeePayrollProfileInput{
		ContactID: employee.ID, PayFrequency: "biweekly", PayType: "salary", RateCents: 2600000,
		Active: true,
	}); err != nil {
		t.Fatal(err)
	}
	netOnly := true
	if err := svc.SetPayrollRecurringItems(ctx, env.actor, env.company.Id, employee.ID, []ledger.PayrollRecurringItem{{
		Kind: "earning", Code: "reimbursement", Name: "Reimbursement", AmountCents: 15000,
		ExpenseAccountID: 9950, NetPayOnly: &netOnly, Active: true,
	}}); err != nil {
		t.Fatal(err)
	}
	first, err := svc.CreateAndCalculatePayRun(ctx, env.actor, env.company.Id, ledger.PayRunInput{
		PayFrequency: "biweekly", PeriodStart: "2026-04-01", PeriodEnd: "2026-04-14", PayDate: "2026-04-15",
		Items: []ledger.PayRunLineInput{{ContactID: employee.ID}},
	})
	if err != nil {
		t.Fatal(err)
	}
	// Simulate a run calculated before reportable gross excluded net-pay-only
	// earnings: its stored line and run gross include the 150.00 reimbursement.
	storedItem, err := env.app.FindFirstRecordByFilter(ledger.CollectionPayRunItems,
		"company = {:company} && public_id = {:id}", map[string]any{"company": env.company.Id, "id": first.Items[0].ID})
	if err != nil {
		t.Fatal(err)
	}
	storedItem.Set("gross_cents", 115000)
	if err := env.app.Save(storedItem); err != nil {
		t.Fatal(err)
	}
	storedRun, err := env.app.FindFirstRecordByFilter(ledger.CollectionPayRuns,
		"company = {:company} && public_id = {:id}", map[string]any{"company": env.company.Id, "id": first.ID})
	if err != nil {
		t.Fatal(err)
	}
	storedRun.Set("gross_cents", 115000)
	if err := env.app.Save(storedRun); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.PostPayRun(ctx, env.actor, env.company.Id, first.ID, ledger.PayRunPostingAccounts{}); err != nil {
		t.Fatal(err)
	}
	legacyRun, err := env.app.FindFirstRecordByFilter(ledger.CollectionPayRuns,
		"company = {:company} && public_id = {:id}", map[string]any{"company": env.company.Id, "id": first.ID})
	if err != nil || legacyRun.GetInt64("gross_cents") != 115000 {
		t.Fatalf("legacy stored gross changed: %+v, %v", legacyRun, err)
	}
	if got := accountByCode(t, env.app, env.company.Id, "6200").GetInt64("balance_cents"); got != 100000 {
		t.Fatalf("legacy wages debit = %d, want 100000", got)
	}
	if got := accountByCode(t, env.app, env.company.Id, "6250").GetInt64("balance_cents"); got != 15000 {
		t.Fatalf("legacy reimbursement debit = %d, want 15000", got)
	}
	if got := accountByCode(t, env.app, env.company.Id, "2440").GetInt64("balance_cents"); got != 115000 {
		t.Fatalf("legacy net clearing credit = %d, want 115000", got)
	}
	second, err := svc.CreateAndCalculatePayRun(ctx, env.actor, env.company.Id, ledger.PayRunInput{
		PayFrequency: "biweekly", PeriodStart: "2026-04-15", PeriodEnd: "2026-04-28", PayDate: "2026-04-30",
		Items: []ledger.PayRunLineInput{{ContactID: employee.ID}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.PostPayRun(ctx, env.actor, env.company.Id, second.ID, ledger.PayRunPostingAccounts{}); err != nil {
		t.Fatalf("YTD check rejected a run after a legacy posted gross: %v", err)
	}
	if _, err := svc.VoidPayRun(ctx, env.actor, env.company.Id, second.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.VoidPayRun(ctx, env.actor, env.company.Id, first.ID); err != nil {
		t.Fatal(err)
	}
	for _, code := range []string{"6200", "6250", "2440"} {
		if got := accountByCode(t, env.app, env.company.Id, code).GetInt64("balance_cents"); got != 0 {
			t.Fatalf("account %s after voiding both runs = %d", code, got)
		}
	}
}
