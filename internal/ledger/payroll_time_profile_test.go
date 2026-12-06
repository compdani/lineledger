package ledger_test

import (
	"context"
	"errors"
	"testing"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/compdani/lineledger/internal/ledger"
)

func TestEmployeeProfileApproverAndExplicitTimeOffPolicies(t *testing.T) {
	env, svc := payrollTimeService(t)
	ctx := context.Background()
	employee := payrollTestEmployee(t, env, svc, "Assigned Ana")
	hours, err := svc.SaveTimeOffPolicy(ctx, env.actor, env.company.Id, ledger.TimeOffPolicyInput{
		Name: "Vacation hours", Code: "vacation_hours", Category: "vacation", Unit: "hours",
		AccrualMethod: "manual", RateHours: "0", RateBp: 0, Paid: true, IsActive: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	dollars, err := svc.SaveTimeOffPolicy(ctx, env.actor, env.company.Id, ledger.TimeOffPolicyInput{
		Name: "Vacation pay", Code: "vacation_pay", Category: "vacation", Unit: "dollars",
		AccrualMethod: "manual", RateHours: "0", RateBp: 0, Paid: true, IsActive: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	approver := env.actor.ActorID
	rows := []ledger.TimeOffPolicyAssignmentInput{
		{TimeOffPolicyID: hours.ID, OpeningBalance: "5"},
		{TimeOffPolicyID: dollars.ID, OpeningBalance: "25.50"},
	}
	saved, err := svc.SaveEmployeePayrollProfile(ctx, env.actor, env.company.Id, ledger.EmployeePayrollProfileInput{
		ContactID: employee.ID, PayFrequency: "biweekly", PayType: "salary", RateCents: 500000,
		Active: true, ApproverUserID: &approver, TimeOffPolicies: &rows,
	})
	if err != nil {
		t.Fatal(err)
	}
	if saved.ApproverUserID != approver || len(saved.TimeOffPolicies) != 2 {
		t.Fatalf("saved profile = %+v", saved)
	}
	profileRec, err := env.app.FindFirstRecordByFilter(ledger.CollectionEmployeePayrollProfiles,
		"company = {:company} && contact = {:contact}",
		dbx.Params{"company": env.company.Id, "contact": payrollContactRecordID(t, env, employee.ID)})
	if err != nil {
		t.Fatal(err)
	}
	if profileRec.GetString("approver") != approver {
		t.Fatalf("stored approver = %q", profileRec.GetString("approver"))
	}

	// Save -> reload -> effect: the opening landed on each unit's own side.
	if balance := accrualBalance(t, env, profileRec.Id, "vacation_hours"); balance != 500 {
		t.Fatalf("hours opening = %d, want 500", balance)
	}
	if balance := accrualBalance(t, env, profileRec.Id, "vacation_pay"); balance != 2550 {
		t.Fatalf("dollar opening = %d, want 2550", balance)
	}
	assignments, err := ledger.EmployeeTimeOffPolicyAssignments(env.app, env.company.Id, profileRec.Id)
	if err != nil {
		t.Fatal(err)
	}
	if profileRec.GetString("approver") != approver || len(assignments) != 2 ||
		assignments[0].OpeningBalance != "5" || assignments[1].OpeningBalance != "25.5" {
		t.Fatalf("reloaded assignments = %+v", assignments)
	}

	// Editing the opening moves the balance by the difference; removing the
	// dollar assignment deactivates it without deleting its applied opening.
	rows = []ledger.TimeOffPolicyAssignmentInput{{TimeOffPolicyID: hours.ID, OpeningBalance: "8"}}
	updated, err := svc.SaveEmployeePayrollProfile(ctx, env.actor, env.company.Id, ledger.EmployeePayrollProfileInput{
		ContactID: employee.ID, PayFrequency: "biweekly", PayType: "salary", RateCents: 500000,
		Active: true, TimeOffPolicies: &rows,
	})
	if err != nil {
		t.Fatal(err)
	}
	if updated.ApproverUserID != approver {
		t.Fatalf("an omitted approver was cleared: %+v", updated)
	}
	if balance := accrualBalance(t, env, profileRec.Id, "vacation_hours"); balance != 800 {
		t.Fatalf("edited hours opening = %d, want 800", balance)
	}
	if balance := accrualBalance(t, env, profileRec.Id, "vacation_pay"); balance != 2550 {
		t.Fatalf("removed dollar opening changed to %d", balance)
	}
	if len(updated.TimeOffPolicies) != 1 || updated.TimeOffPolicies[0].TimeOffPolicyID != hours.ID {
		t.Fatalf("active assignments = %+v", updated.TimeOffPolicies)
	}
	assignment, err := env.app.FindFirstRecordByFilter("employee_time_off_policies",
		"company = {:company} && profile = {:profile} && policy = {:policy}",
		dbx.Params{"company": env.company.Id, "profile": profileRec.Id, "policy": policyRecordID(t, env, dollars.ID)})
	if err != nil || assignment.GetBool("is_active") {
		t.Fatalf("removed assignment remains active: %+v, %v", assignment, err)
	}

	// A caller that omits both pointers leaves everything intact.
	again, err := svc.SaveEmployeePayrollProfile(ctx, env.actor, env.company.Id, ledger.EmployeePayrollProfileInput{
		ContactID: employee.ID, PayFrequency: "biweekly", PayType: "salary", RateCents: 500000, Active: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if again.ApproverUserID != approver || len(again.TimeOffPolicies) != 1 {
		t.Fatalf("omitted optional fields changed the profile: %+v", again)
	}

	// The approver must be a live member of THIS company.
	outsider := env.otherActor.ActorID
	if _, err := svc.SaveEmployeePayrollProfile(ctx, env.actor, env.company.Id, ledger.EmployeePayrollProfileInput{
		ContactID: employee.ID, PayFrequency: "biweekly", PayType: "salary", RateCents: 500000,
		Active: true, ApproverUserID: &outsider,
	}); !errors.Is(err, ledger.ErrInvalidDocument) {
		t.Fatalf("outsider approver error = %v", err)
	}
	if _, err := svc.SaveEmployeePayrollProfile(ctx, env.actor, env.company.Id, ledger.EmployeePayrollProfileInput{
		ContactID: employee.ID, PayFrequency: "biweekly", PayType: "salary", RateCents: 500000,
		Active: true, TimeOffPolicies: &[]ledger.TimeOffPolicyAssignmentInput{{TimeOffPolicyID: hours.ID, OpeningBalance: "-1"}},
	}); !errors.Is(err, ledger.ErrInvalidDocument) {
		t.Fatalf("negative opening error = %v", err)
	}
}

func accrualBalance(t *testing.T, env *accountEnv, profileID, code string) int64 {
	t.Helper()
	rec, err := env.app.FindFirstRecordByFilter("employee_accrual_balances",
		"company = {:company} && profile = {:profile} && code = {:code}",
		dbx.Params{"company": env.company.Id, "profile": profileID, "code": code})
	if err != nil {
		t.Fatalf("balance %s: %v", code, err)
	}
	if rec.GetInt64("balance_cents") != 0 {
		return rec.GetInt64("balance_cents")
	}
	return rec.GetInt64("balance_hundredths")
}

func policyRecordID(t *testing.T, env *accountEnv, publicID int64) string {
	t.Helper()
	rec, err := env.app.FindFirstRecordByFilter("time_off_policies",
		"company = {:company} && public_id = {:id}", dbx.Params{"company": env.company.Id, "id": publicID})
	if err != nil {
		t.Fatal(err)
	}
	return rec.Id
}
