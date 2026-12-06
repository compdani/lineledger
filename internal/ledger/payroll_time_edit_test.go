package ledger_test

import (
	"context"
	"testing"

	"github.com/compdani/lineledger/internal/ledger"
)

// Dropping an employee from a run releases the time it had pulled for them, a
// second pull keeps a salary the operator typed, and typed overtime is never
// paid on top of pulled overtime.
func TestPayRunEditsKeepPulledTimePayable(t *testing.T) {
	env, svc := payrollTimeService(t)
	ctx := context.Background()
	hourly := payrollTestEmployee(t, env, svc, "Hourly")
	salaried := payrollTestEmployee(t, env, svc, "Salaried")
	payrollTestProfile(t, env, svc, hourly.ID, "hourly", 3000)
	payrollTestProfile(t, env, svc, salaried.ID, "salary", 5200000)
	entry := func(contact int64, date, code string) {
		t.Helper()
		if _, err := svc.SaveTimeEntry(ctx, env.actor, env.company.Id, ledger.TimeEntryInput{ContactID: contact, DateWorked: date, Hours: "8", PayCode: code}); err != nil {
			t.Fatal(err)
		}
	}
	entry(hourly.ID, "2025-06-02", "regular")
	entry(hourly.ID, "2025-06-03", "overtime")
	entry(salaried.ID, "2025-06-02", "overtime")
	typed := []ledger.PayrollManualEarningInput{
		{Code: "overtime", Name: "Typed overtime", CalcKind: "hours", Hours: "5", MultiplierBP: 15000},
		{Code: "bonus", Name: "Bonus", CalcKind: "amount", AmountCents: 1000},
	}
	input := ledger.PayRunInput{PayFrequency: "biweekly", PeriodStart: "2025-06-01", PeriodEnd: "2025-06-14", PayDate: "2025-06-20",
		Items: []ledger.PayRunLineInput{{ContactID: hourly.ID, Hours: "1", ManualEarnings: typed}, {ContactID: salaried.ID, RegularPayCents: 123400}}}
	run, err := svc.CreateAndCalculatePayRun(ctx, env.actor, env.company.Id, input)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, err := svc.PullTimeEntriesIntoPayRun(ctx, env.actor, env.company.Id, run.ID); err != nil {
			t.Fatal(err)
		}
	}
	detail, err := svc.PayRunDetail(ctx, env.actor, env.company.Id, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range detail.Items {
		if item.ContactID == salaried.ID {
			if item.RegularPayCents != 123400 {
				t.Errorf("typed salary = %d", item.RegularPayCents)
			}
			continue
		}
		hours, bonus := 0.0, 0
		for _, earning := range item.ManualEarnings {
			if earning.Code == "overtime" {
				hours += parseTestFloat(earning.Hours)
			}
			if earning.Code == "bonus" {
				bonus++
			}
		}
		if hours != 8 || bonus != 1 || item.Hours != "8.00" {
			t.Errorf("hourly line = %.2f overtime, %d bonus, %s hours", hours, bonus, item.Hours)
		}
	}
	assertPayRunTimeEntries(t, env, run.ID, 3)

	input.Items = []ledger.PayRunLineInput{{ContactID: salaried.ID, RegularPayCents: 123400}}
	if _, err := svc.RecalculatePayRun(ctx, env.actor, env.company.Id, run.ID, input); err != nil {
		t.Fatal(err)
	}
	assertPayRunTimeEntries(t, env, run.ID, 1)
	input.Items = []ledger.PayRunLineInput{{ContactID: hourly.ID}}
	other, err := svc.CreateAndCalculatePayRun(ctx, env.actor, env.company.Id, input)
	if err != nil {
		t.Fatal(err)
	}
	pulled, err := svc.PullTimeEntriesIntoPayRun(ctx, env.actor, env.company.Id, other.ID)
	if err != nil || pulled.Entries != 2 {
		t.Fatalf("released time = %+v, %v", pulled, err)
	}
}

// Editing a policy on the screen must not drop its posting accounts.
func TestTimeOffPolicyEditKeepsItsAccounts(t *testing.T) {
	env, svc := payrollTimeService(t)
	ctx := context.Background()
	input := ledger.TimeOffPolicyInput{Name: "Leave", Code: "leave", Category: "vacation", Unit: "hours", AccrualMethod: "manual", RateHours: "1", Paid: true, IsActive: true}
	saved, err := svc.SaveTimeOffPolicy(ctx, env.actor, env.company.Id, input)
	if err != nil {
		t.Fatal(err)
	}
	account := env.insertAccount(t, env.company, 9907001, "6299", "Leave expense", "expense", "expense", "debit", false)
	rec, err := env.app.FindFirstRecordByData("time_off_policies", "public_id", saved.ID)
	if err != nil {
		t.Fatal(err)
	}
	rec.Set("expense_account", account.Id)
	rec.Set("liability_account", account.Id)
	if err := env.app.Save(rec); err != nil {
		t.Fatal(err)
	}
	input.ID, input.Name = saved.ID, "Renamed"
	if _, err := svc.SaveTimeOffPolicy(ctx, env.actor, env.company.Id, input); err != nil {
		t.Fatal(err)
	}
	rec, err = env.app.FindRecordById("time_off_policies", rec.Id)
	if err != nil || rec.GetString("name") != "Renamed" || rec.GetString("expense_account") != account.Id || rec.GetString("liability_account") != account.Id {
		t.Fatalf("policy = %v, %v", rec, err)
	}
}

// Leave cancelled after its run posted keeps its history, but a void must not
// let a later run pay it.
func TestCancelledLeaveIsNotPulledAgainAfterAVoid(t *testing.T) {
	env, svc := payrollTimeService(t)
	ctx := context.Background()
	employee := payrollTestEmployee(t, env, svc, "Leave")
	payrollTestProfile(t, env, svc, employee.ID, "hourly", 3000)
	policy, err := svc.SaveTimeOffPolicy(ctx, env.actor, env.company.Id, ledger.TimeOffPolicyInput{
		Name: "Vacation", Code: "holiday", Category: "vacation", Unit: "hours", AccrualMethod: "manual", RateHours: "0", Paid: true, IsActive: true})
	if err != nil {
		t.Fatal(err)
	}
	request, err := svc.SaveTimeOffRequest(ctx, env.actor, env.company.Id, ledger.TimeOffRequestInput{
		ContactID: employee.ID, TimeOffPolicyID: policy.ID, StartDate: "2025-06-02", EndDate: "2025-06-02", HoursPerDay: "8"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.DecideTimeOffRequest(ctx, env.actor, env.company.Id, request.ID, "approve", "", true); err != nil {
		t.Fatal(err)
	}
	// The state a void leaves behind: the entry is released, the request closed.
	rec, err := env.app.FindFirstRecordByData("time_off_requests", "public_id", request.ID)
	if err != nil {
		t.Fatal(err)
	}
	rec.Set("status", "cancelled")
	if err := env.app.Save(rec); err != nil {
		t.Fatal(err)
	}
	run, err := svc.CreateAndCalculatePayRun(ctx, env.actor, env.company.Id, ledger.PayRunInput{PayFrequency: "biweekly",
		PeriodStart: "2025-06-01", PeriodEnd: "2025-06-14", PayDate: "2025-06-20", Items: []ledger.PayRunLineInput{{ContactID: employee.ID}}})
	if err != nil {
		t.Fatal(err)
	}
	pulled, err := svc.PullTimeEntriesIntoPayRun(ctx, env.actor, env.company.Id, run.ID)
	if err != nil || pulled.Entries != 0 {
		t.Fatalf("cancelled leave pulled: %+v, %v", pulled, err)
	}
}
