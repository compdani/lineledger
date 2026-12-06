package ledger_test

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/jobs"
	"github.com/compdani/lineledger/internal/ledger"
)

func payrollTestPolicy(t *testing.T, env *accountEnv, svc *ledger.Service, code, name, category string) ledger.TimeOffPolicyResult {
	t.Helper()
	policy, err := svc.SaveTimeOffPolicy(context.Background(), env.actor, env.company.Id, ledger.TimeOffPolicyInput{
		Name: name, Code: code, Category: category, Unit: "hours", AccrualMethod: "manual",
		RateHours: "0", Paid: true, IsActive: true,
	})
	if err != nil {
		t.Fatalf("save policy %s: %v", code, err)
	}
	return policy
}

func TestTimeOffPolicySaveReloadCapsAndReservedCodes(t *testing.T) {
	env, svc := payrollTimeService(t)
	ctx := context.Background()

	capHours := "40.5"
	carryHours := "10.25"
	policy, err := svc.SaveTimeOffPolicy(ctx, env.actor, env.company.Id, ledger.TimeOffPolicyInput{
		Name: "Personal days", Code: "", Category: "personal", Unit: "hours", AccrualMethod: "per_pay_period",
		RateHours: "3.75", AnnualCapHours: &capHours, CarryoverMaxHours: &carryHours,
		Paid: true, IsDefault: true, IsActive: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if policy.ID == 0 || policy.Code != "personal_days" || policy.Category != "personal" ||
		policy.RateHours != "3.75" || policy.AnnualCapHours == nil || *policy.AnnualCapHours != "40.50" ||
		policy.CarryoverMaxHours == nil || *policy.CarryoverMaxHours != "10.25" || !policy.IsDefault ||
		!policy.Paid || !policy.IsActive {
		t.Fatalf("saved policy = %+v", policy)
	}
	listed, err := svc.ListTimeOffPolicies(ctx, env.actor, env.company.Id)
	if err != nil || len(listed) != 1 || listed[0].Code != "personal_days" {
		t.Fatalf("reloaded policies = %+v, %v", listed, err)
	}
	stored, err := env.app.FindFirstRecordByFilter("time_off_policies",
		"company = {:company} && code = 'personal_days'", dbx.Params{"company": env.company.Id})
	if err != nil || stored.GetInt64("rate_hundredths") != 375 || stored.GetString("annual_cap_hundredths") != "4050" ||
		stored.GetBool("is_default") == false || stored.GetString("category") != "personal" {
		t.Fatalf("stored policy = %+v, %v", stored, err)
	}

	dollars, err := svc.SaveTimeOffPolicy(ctx, env.actor, env.company.Id, ledger.TimeOffPolicyInput{
		Name: "Vacation pay", Code: "vacation_pay", Category: "vacation", Unit: "dollars", AccrualMethod: "per_pay_period",
		RateBp: 400, AnnualCapCents: int64Ptr(500000), CarryoverMaxCents: int64Ptr(100000),
		Paid: true, IsActive: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if dollars.RateBp != 400 || dollars.RateHours != "0.00" || dollars.AnnualCapCents == nil || *dollars.AnnualCapCents != 500000 {
		t.Fatalf("dollar policy = %+v", dollars)
	}
	if _, err := svc.SaveTimeOffPolicy(ctx, env.actor, env.company.Id, ledger.TimeOffPolicyInput{
		Name: "Overtime", Code: "overtime", Category: "other", Unit: "hours", AccrualMethod: "manual", Paid: true, IsActive: true,
	}); !errors.Is(err, ledger.ErrInvalidDocument) {
		t.Fatalf("reserved code = %v, want ErrInvalidDocument", err)
	}
	if _, err := svc.SaveTimeOffPolicy(ctx, env.actor, env.company.Id, ledger.TimeOffPolicyInput{
		Name: "Sick", Code: "sick", Category: "sick", Unit: "hours", AccrualMethod: "manual", Paid: true, IsActive: true,
	}); err != nil {
		t.Fatalf("sick must stay usable: %v", err)
	}
	if _, err := svc.SaveTimeOffPolicy(ctx, env.actor, env.company.Id, ledger.TimeOffPolicyInput{
		Name: "Duplicate", Code: "sick", Category: "sick", Unit: "hours", AccrualMethod: "manual", Paid: true, IsActive: true,
	}); !errors.Is(err, ledger.ErrDocumentConflict) {
		t.Fatalf("duplicate code = %v, want ErrDocumentConflict", err)
	}
	if _, err := svc.SaveTimeOffPolicy(ctx, env.otherActor, env.other.Id, ledger.TimeOffPolicyInput{
		ID: policy.ID, Name: "Hijack", Code: "hijack", Category: "other", Unit: "hours", AccrualMethod: "manual", Paid: true, IsActive: true,
	}); !errors.Is(err, ledger.ErrDocumentNotFound) {
		t.Fatalf("cross-company policy = %v, want ErrDocumentNotFound", err)
	}
}

func TestTimeOffRequestLifecycleProjectionEntriesAndPosting(t *testing.T) {
	env, svc := payrollTimeService(t)
	ctx := context.Background()
	employee := payrollTestEmployee(t, env, svc, "Vacay Vera")
	payrollTestProfile(t, env, svc, employee.ID, "hourly", 3000)
	policy := payrollTestPolicy(t, env, svc, "vacation_hours", "Vacation", "vacation")
	payrollTestBalance(t, env, employee.ID, "vacation_hours", "Vacation", 4000)

	request, err := svc.SaveTimeOffRequest(ctx, env.actor, env.company.Id, ledger.TimeOffRequestInput{
		ContactID: employee.ID, TimeOffPolicyID: policy.ID, StartDate: "2025-06-02", EndDate: "2025-06-04",
		HoursPerDay: "8", Note: "Cottage week",
	})
	if err != nil {
		t.Fatal(err)
	}
	if request.TotalHours != "24.00" || request.Status != "pending" || request.EmployeeName != "Vacay Vera" ||
		request.PolicyName != "Vacation" || request.EmployeeNote != "Cottage week" {
		t.Fatalf("saved request = %+v", request)
	}
	projection, err := svc.TimeOffBalanceProjection(ctx, env.actor, env.company.Id, employee.ID, policy.ID, 0)
	if err != nil || projection.Current != 40 || projection.Pending != 24 || projection.Projected != 16 {
		t.Fatalf("projection = %+v, %v; want 40/24/16", projection, err)
	}

	managed, err := svc.DecideTimeOffRequest(ctx, env.actor, env.company.Id, request.ID, "manager-approve", "Enjoy", true)
	if err != nil || managed.Status != "manager_approved" || managed.ManagerDecidedByName == "" ||
		managed.ManagerDecidedAt == "" || managed.ManagerNote != "Enjoy" {
		t.Fatalf("manager approval = %+v, %v", managed, err)
	}
	// A substantive edit invalidates the manager's decision.
	edited, err := svc.SaveTimeOffRequest(ctx, env.actor, env.company.Id, ledger.TimeOffRequestInput{
		ID: request.ID, ContactID: employee.ID, TimeOffPolicyID: policy.ID,
		StartDate: "2025-06-02", EndDate: "2025-06-05", HoursPerDay: "8", Note: "Longer",
	})
	if err != nil || edited.Status != "pending" || edited.ManagerDecidedByName != "" || edited.TotalHours != "32.00" {
		t.Fatalf("manager-approved edit = %+v, %v", edited, err)
	}

	approved, err := svc.DecideTimeOffRequest(ctx, env.actor, env.company.Id, request.ID, "approve", "Confirmed", true)
	if err != nil || approved.Status != "approved" || approved.DecidedByName == "" || approved.DecidedAt == "" {
		t.Fatalf("approval = %+v, %v", approved, err)
	}
	entries, err := svc.ListTimeEntries(ctx, env.actor, env.company.Id, ledger.TimeEntryFilter{})
	if err != nil || len(entries) != 4 {
		t.Fatalf("generated entries = %+v, %v; want 4", entries, err)
	}
	for _, entry := range entries {
		if entry.PayCode != "vacation_hours" || entry.Status != "approved" || entry.TimeOffRequestID == nil ||
			*entry.TimeOffRequestID != request.ID || entry.Hours != "8.00" {
			t.Fatalf("generated entry = %+v", entry)
		}
	}
	projection, err = svc.TimeOffBalanceProjection(ctx, env.actor, env.company.Id, employee.ID, policy.ID, 0)
	if err != nil || projection.Pending != 32 || projection.Projected != 8 {
		t.Fatalf("projection after approval = %+v, %v", projection, err)
	}

	// Pulling the generated days and posting draws the balance through the
	// existing accrual-settlement code.
	schedule := payrollTestSchedule(t, env, svc)
	run, err := svc.CreateAndCalculatePayRun(ctx, env.actor, env.company.Id, ledger.PayRunInput{
		PayrollScheduleID: schedule.ID, PayFrequency: "biweekly",
		PeriodStart: "2025-06-01", PeriodEnd: "2025-06-14", PayDate: "2025-06-20",
		Items: []ledger.PayRunLineInput{{ContactID: employee.ID}},
	})
	if err != nil {
		t.Fatal(err)
	}
	summary, err := svc.PullTimeEntriesIntoPayRun(ctx, env.actor, env.company.Id, run.ID)
	if err != nil || summary.ByCode["vacation_hours"] != 32 {
		t.Fatalf("leave pull = %+v, %v", summary, err)
	}
	detail, _ := svc.PayRunDetail(ctx, env.actor, env.company.Id, run.ID)
	if detail.Items[0].Hours != "0.00" || detail.Items[0].GrossCents != 96000 {
		t.Fatalf("leave run item = %+v", detail.Items[0])
	}
	env.insertAccount(t, env.company, 9913, "2420", "Income Tax Payable", "liability", "current_liability", "credit", true)
	env.insertAccount(t, env.company, 9917, "2440", "Net Pay Clearing", "liability", "current_liability", "credit", true)
	env.insertAccount(t, env.company, 9918, "6200", "Wages Expense", "expense", "expense", "debit", false)
	projection, _ = svc.TimeOffBalanceProjection(ctx, env.actor, env.company.Id, employee.ID, policy.ID, 0)
	if projection.Pending != 32 || projection.Projected != 8 {
		// A calculated run has not posted yet, so its hours still count as
		// pending in Laravel's projection.
		t.Fatalf("projection after draft pull = %+v", projection)
	}
	if _, err := svc.PostPayRun(ctx, env.actor, env.company.Id, run.ID, ledger.PayRunPostingAccounts{
		WagesExpenseAccountID: 9918, IncomeTaxPayableAccountID: 9913, NetPayClearingAccountID: 9917,
	}); err != nil {
		t.Fatal(err)
	}
	projection, err = svc.TimeOffBalanceProjection(ctx, env.actor, env.company.Id, employee.ID, policy.ID, 0)
	if err != nil || projection.Current != 8 || projection.Pending != 0 || projection.Projected != 8 {
		t.Fatalf("projection after posting = %+v, %v; want 8/0/8", projection, err)
	}

	// Cancelling a posted request keeps the paid entries; only a void releases
	// them.
	cancelled, err := svc.DecideTimeOffRequest(ctx, env.actor, env.company.Id, request.ID, "cancel", "Too late", false)
	if err != nil || cancelled.Status != "cancelled" {
		t.Fatalf("cancel after post = %+v, %v", cancelled, err)
	}
	entries, _ = svc.ListTimeEntries(ctx, env.actor, env.company.Id, ledger.TimeEntryFilter{})
	if len(entries) != 4 {
		t.Fatalf("posted entries were deleted on cancel: %d", len(entries))
	}
}

func TestTimeOffRequestCancelRepullsDraftRun(t *testing.T) {
	env, svc := payrollTimeService(t)
	ctx := context.Background()
	employee := payrollTestEmployee(t, env, svc, "Draft Dana")
	payrollTestProfile(t, env, svc, employee.ID, "hourly", 3000)
	policy := payrollTestPolicy(t, env, svc, "vacation_hours", "Vacation", "vacation")
	payrollTestBalance(t, env, employee.ID, "vacation_hours", "Vacation", 8000)
	request, err := svc.SaveTimeOffRequest(ctx, env.actor, env.company.Id, ledger.TimeOffRequestInput{
		ContactID: employee.ID, TimeOffPolicyID: policy.ID, StartDate: "2025-06-02", EndDate: "2025-06-04", HoursPerDay: "8",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.DecideTimeOffRequest(ctx, env.actor, env.company.Id, request.ID, "approve", "", true); err != nil {
		t.Fatal(err)
	}
	schedule := payrollTestSchedule(t, env, svc)
	run, err := svc.CreateAndCalculatePayRun(ctx, env.actor, env.company.Id, ledger.PayRunInput{
		PayrollScheduleID: schedule.ID, PayFrequency: "biweekly",
		PeriodStart: "2025-06-01", PeriodEnd: "2025-06-14", PayDate: "2025-06-20",
		Items: []ledger.PayRunLineInput{{ContactID: employee.ID}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.PullTimeEntriesIntoPayRun(ctx, env.actor, env.company.Id, run.ID); err != nil {
		t.Fatal(err)
	}
	assertPayRunTimeEntries(t, env, run.ID, 3)

	if _, err := svc.DecideTimeOffRequest(ctx, env.actor, env.company.Id, request.ID, "cancel", "Plans changed", false); err != nil {
		t.Fatal(err)
	}
	assertPayRunTimeEntries(t, env, run.ID, 0)
	entries, _ := svc.ListTimeEntries(ctx, env.actor, env.company.Id, ledger.TimeEntryFilter{})
	if len(entries) != 0 {
		t.Fatalf("cancelled request left %d entries", len(entries))
	}
	detail, _ := svc.PayRunDetail(ctx, env.actor, env.company.Id, run.ID)
	for _, earning := range detail.Items[0].ManualEarnings {
		if earning.Code == "vacation_hours" {
			t.Fatalf("cancelled leave stayed on the draft run: %+v", earning)
		}
	}
}

func TestTimeOffRequestValidationAndApprovalRules(t *testing.T) {
	env, svc := payrollTimeService(t)
	ctx := context.Background()
	employee := payrollTestEmployee(t, env, svc, "Rules Rita")
	payrollTestProfile(t, env, svc, employee.ID, "hourly", 3000)
	policy := payrollTestPolicy(t, env, svc, "sick", "Sick", "sick")
	customer := payrollTestCustomer(t, env, svc, "Not Staff")

	for _, tc := range []struct {
		name  string
		input ledger.TimeOffRequestInput
	}{
		{"weekend only", ledger.TimeOffRequestInput{ContactID: employee.ID, TimeOffPolicyID: policy.ID, StartDate: "2025-06-07", EndDate: "2025-06-08", HoursPerDay: "8"}},
		{"end before start", ledger.TimeOffRequestInput{ContactID: employee.ID, TimeOffPolicyID: policy.ID, StartDate: "2025-06-04", EndDate: "2025-06-02", HoursPerDay: "8"}},
		{"zero hours", ledger.TimeOffRequestInput{ContactID: employee.ID, TimeOffPolicyID: policy.ID, StartDate: "2025-06-02", EndDate: "2025-06-03", HoursPerDay: "0"}},
		{"more than a year", ledger.TimeOffRequestInput{ContactID: employee.ID, TimeOffPolicyID: policy.ID, StartDate: "2025-01-01", EndDate: "2026-06-01", HoursPerDay: "8"}},
		{"not an employee", ledger.TimeOffRequestInput{ContactID: customer.ID, TimeOffPolicyID: policy.ID, StartDate: "2025-06-02", EndDate: "2025-06-03", HoursPerDay: "8"}},
		{"cross-company contact", ledger.TimeOffRequestInput{ContactID: 999999, TimeOffPolicyID: policy.ID, StartDate: "2025-06-02", EndDate: "2025-06-03", HoursPerDay: "8"}},
		{"cross-company policy", ledger.TimeOffRequestInput{ContactID: employee.ID, TimeOffPolicyID: 999999, StartDate: "2025-06-02", EndDate: "2025-06-03", HoursPerDay: "8"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := svc.SaveTimeOffRequest(ctx, env.actor, env.company.Id, tc.input); !errors.Is(err, ledger.ErrInvalidDocument) && !errors.Is(err, ledger.ErrDocumentNotFound) {
				t.Fatalf("save = %v, want a validation/not-found error", err)
			}
		})
	}

	request, err := svc.SaveTimeOffRequest(ctx, env.actor, env.company.Id, ledger.TimeOffRequestInput{
		ContactID: employee.ID, TimeOffPolicyID: policy.ID, StartDate: "2025-06-02", EndDate: "2025-06-03", HoursPerDay: "8",
	})
	if err != nil {
		t.Fatal(err)
	}
	// Any payroll user may decide a request, including the staff member who
	// recorded it; Laravel has no self-approval block.
	if _, err := svc.DecideTimeOffRequest(ctx, env.actor, env.company.Id, request.ID, "approve", "Self", false); err != nil {
		t.Fatalf("self-approval = %v", err)
	}
	if _, err := svc.DecideTimeOffRequest(ctx, env.actor, env.company.Id, request.ID, "deny", "Late", false); !errors.Is(err, ledger.ErrDocumentConflict) {
		t.Fatalf("deciding an approved request = %v, want conflict", err)
	}
	if _, err := svc.SaveTimeOffRequest(ctx, env.actor, env.company.Id, ledger.TimeOffRequestInput{
		ID: request.ID, ContactID: employee.ID, TimeOffPolicyID: policy.ID,
		StartDate: "2025-06-02", EndDate: "2025-06-04", HoursPerDay: "8",
	}); !errors.Is(err, ledger.ErrInvalidDocument) {
		t.Fatalf("editing an approved request = %v, want invalid", err)
	}
	if _, err := svc.DecideTimeOffRequest(ctx, env.salesActor, env.company.Id, request.ID, "deny", "", false); err == nil {
		t.Fatal("a customer-section member decided a request")
	}
	if _, err := svc.DecideTimeOffRequest(ctx, env.otherActor, env.other.Id, request.ID, "deny", "", false); !errors.Is(err, ledger.ErrDocumentNotFound) {
		t.Fatalf("cross-company decision = %v, want ErrDocumentNotFound", err)
	}
	if _, err := svc.ListTimeOffRequests(ctx, env.salesActor, env.company.Id, ledger.TimeOffRequestFilter{}); err == nil {
		t.Fatal("a customer-section member listed requests")
	}
}

func TestTimeOffPolicyDefaultsAssignedToNewProfiles(t *testing.T) {
	env, svc := payrollTimeService(t)
	ctx := context.Background()
	policy, err := svc.SaveTimeOffPolicy(ctx, env.actor, env.company.Id, ledger.TimeOffPolicyInput{
		Name: "Sick default", Code: "sick_default", Category: "sick", Unit: "hours", AccrualMethod: "manual",
		Paid: true, IsDefault: true, IsActive: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	employee := payrollTestEmployee(t, env, svc, "New Nadia")
	payrollTestProfile(t, env, svc, employee.ID, "hourly", 2500)
	profileID := payrollContactRecordID(t, env, employee.ID)
	profile, err := env.app.FindFirstRecordByFilter(ledger.CollectionEmployeePayrollProfiles,
		"company = {:company} && contact = {:contact}", dbx.Params{"company": env.company.Id, "contact": profileID})
	if err != nil {
		t.Fatal(err)
	}
	count, err := env.app.CountRecords("employee_time_off_policies", dbx.HashExp{"company": env.company.Id, "profile": profile.Id})
	if err != nil || count != 1 {
		t.Fatalf("default assignments = %d, %v; want 1", count, err)
	}
	assignment, err := env.app.FindFirstRecordByFilter("employee_time_off_policies",
		"company = {:company} && profile = {:profile}", dbx.Params{"company": env.company.Id, "profile": profile.Id})
	if err != nil {
		t.Fatal(err)
	}
	policyRecord, _ := env.app.FindRecordById("time_off_policies", assignment.GetString("policy"))
	if policyRecord == nil || policyRecord.GetString("code") != policy.Code {
		t.Fatalf("assigned policy = %+v", policyRecord)
	}
}

func TestStaffCalendarListFiltersOverlapAndOrder(t *testing.T) {
	env, svc := payrollTimeService(t)
	ctx := context.Background()
	one := payrollTestEmployee(t, env, svc, "Cal One")
	two := payrollTestEmployee(t, env, svc, "Cal Two")
	payrollTestProfile(t, env, svc, one.ID, "hourly", 3000)
	payrollTestProfile(t, env, svc, two.ID, "hourly", 3000)
	vacation := payrollTestPolicy(t, env, svc, "vacation_hours", "Vacation", "vacation")
	sick := payrollTestPolicy(t, env, svc, "sick", "Sick", "sick")
	june, err := svc.SaveTimeOffRequest(ctx, env.actor, env.company.Id, ledger.TimeOffRequestInput{
		ContactID: one.ID, TimeOffPolicyID: vacation.ID, StartDate: "2025-06-02", EndDate: "2025-06-06", HoursPerDay: "8",
	})
	if err != nil {
		t.Fatal(err)
	}
	july, err := svc.SaveTimeOffRequest(ctx, env.actor, env.company.Id, ledger.TimeOffRequestInput{
		ContactID: two.ID, TimeOffPolicyID: sick.ID, StartDate: "2025-07-01", EndDate: "2025-07-02", HoursPerDay: "8",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.DecideTimeOffRequest(ctx, env.actor, env.company.Id, july.ID, "approve", "", false); err != nil {
		t.Fatal(err)
	}

	// Overlap, not containment: the grid ending on the first day still sees it.
	items, err := svc.ListTimeOffRequests(ctx, env.actor, env.company.Id, ledger.TimeOffRequestFilter{
		Statuses: []string{"approved", "pending", "manager_approved"}, From: "2025-06-06", To: "2025-06-30",
	})
	if err != nil || len(items) != 1 || items[0].ID != june.ID {
		t.Fatalf("overlap list = %+v, %v", items, err)
	}
	items, err = svc.ListTimeOffRequests(ctx, env.actor, env.company.Id, ledger.TimeOffRequestFilter{ContactID: two.ID})
	if err != nil || len(items) != 1 || items[0].ID != july.ID || items[0].Status != "approved" {
		t.Fatalf("employee list = %+v, %v", items, err)
	}
	approvedOnly, err := svc.ListTimeOffRequests(ctx, env.actor, env.company.Id, ledger.TimeOffRequestFilter{Statuses: []string{"approved"}})
	if err != nil || len(approvedOnly) != 1 || approvedOnly[0].ID != july.ID {
		t.Fatalf("approved-only list = %+v, %v; the status filter must exclude pending", approvedOnly, err)
	}
	items, err = svc.ListTimeOffRequests(ctx, env.actor, env.company.Id, ledger.TimeOffRequestFilter{PolicyID: vacation.ID})
	if err != nil || len(items) != 1 || items[0].ID != june.ID {
		t.Fatalf("policy list = %+v, %v", items, err)
	}
	// Pending sorts before approved regardless of start date.
	all, err := svc.ListTimeOffRequests(ctx, env.actor, env.company.Id, ledger.TimeOffRequestFilter{
		Statuses: []string{"approved", "pending"},
	})
	if err != nil || len(all) != 2 || all[0].ID != june.ID || all[1].ID != july.ID {
		t.Fatalf("status order = %+v, %v", all, err)
	}
}

func TestConcurrentTimeOffApprovalsGenerateEachDayOnce(t *testing.T) {
	env, svc := payrollTimeService(t)
	ctx := context.Background()
	employee := payrollTestEmployee(t, env, svc, "Concurrent Cara")
	payrollTestProfile(t, env, svc, employee.ID, "hourly", 3000)
	policy := payrollTestPolicy(t, env, svc, "vacation_hours", "Vacation", "vacation")
	request, err := svc.SaveTimeOffRequest(ctx, env.actor, env.company.Id, ledger.TimeOffRequestInput{
		ContactID: employee.ID, TimeOffPolicyID: policy.ID, StartDate: "2025-06-02", EndDate: "2025-06-03", HoursPerDay: "8",
	})
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, errs[i] = svc.DecideTimeOffRequest(ctx, env.actor, env.company.Id, request.ID, "approve", "", true)
		}(i)
	}
	wg.Wait()
	if (errs[0] == nil) == (errs[1] == nil) {
		t.Fatalf("concurrent approvals = %v/%v; want exactly one success", errs[0], errs[1])
	}
	entries, err := svc.ListTimeEntries(ctx, env.actor, env.company.Id, ledger.TimeEntryFilter{})
	if err != nil || len(entries) != 2 {
		t.Fatalf("generated entries = %d, %v; want 2", len(entries), err)
	}
	final, err := svc.ListTimeOffRequests(ctx, env.actor, env.company.Id, ledger.TimeOffRequestFilter{Statuses: []string{"approved", "pending", "manager_approved"}})
	if err != nil || len(final) != 1 || final[0].Status != "approved" {
		t.Fatalf("final request = %+v, %v", final, err)
	}
}

func TestTimeOffDecisionsQueueDedupedOutboxNotices(t *testing.T) {
	env, svc := payrollTimeService(t)
	ctx := context.Background()
	employee := payrollTestEmployee(t, env, svc, "Notified Nia")
	policy := payrollTestPolicy(t, env, svc, "personal_hours", "Personal", "personal")
	_ = policy
	extra := env.createStaff("payroll.notify@example.test")
	env.acceptLegal(extra)
	env.addMembership(env.company, extra, auth.RoleCustom, []auth.Section{auth.SectionPayroll})
	inactive := env.createStaff("payroll.inactive@example.test")
	env.acceptLegal(inactive)
	env.addMembership(env.company, inactive, auth.RoleCustom, []auth.Section{auth.SectionPayroll})
	inactive.Set("active", false)
	env.save(inactive, "inactive payroll user")
	noPayroll := env.createStaff("payroll.none@example.test")
	env.acceptLegal(noPayroll)
	env.addMembership(env.company, noPayroll, auth.RoleCustom, []auth.Section{auth.SectionCustomers})

	newRequest := func() ledger.TimeOffRequestResult {
		request, err := svc.SaveTimeOffRequest(ctx, env.actor, env.company.Id, ledger.TimeOffRequestInput{
			ContactID: employee.ID, TimeOffPolicyID: policy.ID,
			StartDate: "2025-07-07", EndDate: "2025-07-08", HoursPerDay: "8",
		})
		if err != nil {
			t.Fatal(err)
		}
		return request
	}
	awaiting := func() []ledger.TimeOffNoticePayload {
		return timeOffNoticeRows(t, env.app, env.company.Id, ledger.TimeOffAwaitingOutboxKind)
	}
	decided := func() []ledger.TimeOffNoticePayload {
		return timeOffNoticeRows(t, env.app, env.company.Id, ledger.TimeOffDecidedOutboxKind)
	}

	first := newRequest()
	if _, err := svc.DecideTimeOffRequest(ctx, env.actor, env.company.Id, first.ID, "manager-approve", "OK", false); err != nil {
		t.Fatal(err)
	}
	rows := awaiting()
	if len(rows) != 2 {
		t.Fatalf("awaiting notices = %d (%+v), want owner and the active payroll member only", len(rows), rows)
	}
	for _, row := range rows {
		if row.RequestID == "" || row.UserID == "" || row.UserID == inactive.Id || row.UserID == noPayroll.Id {
			t.Fatalf("awaiting recipient = %+v", row)
		}
	}
	if _, err := svc.DecideTimeOffRequest(ctx, env.actor, env.company.Id, first.ID, "approve", "Approved", false); err != nil {
		t.Fatal(err)
	}
	if rows := decided(); len(rows) != 1 || rows[0].RequestID == "" {
		t.Fatalf("decided notices = %+v", rows)
	}
	// Approving again is refused and queues nothing.
	if _, err := svc.DecideTimeOffRequest(ctx, env.actor, env.company.Id, first.ID, "approve", "", false); err == nil || len(decided()) != 1 {
		t.Fatalf("second approval = %v, notices %+v", err, decided())
	}

	second := newRequest()
	if _, err := svc.DecideTimeOffRequest(ctx, env.actor, env.company.Id, second.ID, "manager-approve", "", false); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.DecideTimeOffRequest(ctx, env.actor, env.company.Id, second.ID, "deny", "No coverage", false); err != nil {
		t.Fatal(err)
	}
	if rows := awaiting(); len(rows) != 4 {
		t.Fatalf("awaiting notices after deny = %d", len(rows))
	}
	if rows := decided(); len(rows) != 2 {
		t.Fatalf("decided notices after deny = %d", len(rows))
	}

	third := newRequest()
	if _, err := svc.DecideTimeOffRequest(ctx, env.actor, env.company.Id, third.ID, "cancel", "", false); err != nil {
		t.Fatal(err)
	}
	if rows := decided(); len(rows) != 3 {
		t.Fatalf("decided notices after cancel = %d", len(rows))
	}

	// Withdrawing an approved request tells the employee again, and a request
	// approved again after an edit tells payroll again.
	if _, err := svc.DecideTimeOffRequest(ctx, env.actor, env.company.Id, first.ID, "cancel", "", false); err != nil {
		t.Fatal(err)
	}
	if rows := decided(); len(rows) != 4 || rows[0].Status == "" {
		t.Fatalf("notices after cancelling an approved request = %+v", rows)
	}
	fourth := newRequest()
	before := len(awaiting())
	for _, hours := range []string{"8", "4"} {
		if _, err := svc.SaveTimeOffRequest(ctx, env.actor, env.company.Id, ledger.TimeOffRequestInput{
			ID: fourth.ID, ContactID: employee.ID, TimeOffPolicyID: policy.ID, StartDate: "2025-07-07", EndDate: "2025-07-08", HoursPerDay: hours}); err != nil {
			t.Fatal(err)
		}
		if _, err := svc.DecideTimeOffRequest(ctx, env.actor, env.company.Id, fourth.ID, "manager-approve", "", false); err != nil {
			t.Fatal(err)
		}
		time.Sleep(2 * time.Millisecond)
	}
	if rows := awaiting(); len(rows) != before+4 {
		t.Fatalf("awaiting notices after a second approval = %d, want %d", len(rows), before+4)
	}
}

func timeOffNoticeRows(t *testing.T, app core.App, companyID, kind string) []ledger.TimeOffNoticePayload {
	t.Helper()
	records, err := app.FindRecordsByFilter(string(jobs.Outbox),
		"company = {:company} && kind = {:kind}", "dedupe_key", 0, 0,
		dbx.Params{"company": companyID, "kind": kind})
	if err != nil {
		t.Fatal(err)
	}
	out := make([]ledger.TimeOffNoticePayload, 0, len(records))
	for _, record := range records {
		var payload ledger.TimeOffNoticePayload
		if err := json.Unmarshal([]byte(record.GetString("payload")), &payload); err != nil {
			t.Fatal(err)
		}
		out = append(out, payload)
	}
	return out
}

func recordIDForPublicID(t *testing.T, env *accountEnv, collection string, publicID int64) string {
	t.Helper()
	record, err := env.app.FindFirstRecordByFilter(collection,
		"company = {:company} && public_id = {:id}", dbx.Params{"company": env.company.Id, "id": publicID})
	if err != nil {
		t.Fatal(err)
	}
	return record.Id
}

func TestTimeOffApprovalSkipsDaysWithExistingEntries(t *testing.T) {
	env, svc := payrollTimeService(t)
	ctx := context.Background()
	employee := payrollTestEmployee(t, env, svc, "Overlap Opal")
	payrollTestProfile(t, env, svc, employee.ID, "hourly", 3000)
	policy := payrollTestPolicy(t, env, svc, "vacation_hours", "Vacation", "vacation")
	if _, err := svc.SaveTimeEntry(ctx, env.actor, env.company.Id, ledger.TimeEntryInput{
		ContactID: employee.ID, DateWorked: "2025-06-03", Hours: "8", Description: "Already logged",
	}); err != nil {
		t.Fatal(err)
	}
	request, err := svc.SaveTimeOffRequest(ctx, env.actor, env.company.Id, ledger.TimeOffRequestInput{
		ContactID: employee.ID, TimeOffPolicyID: policy.ID, StartDate: "2025-06-02", EndDate: "2025-06-03", HoursPerDay: "8",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.DecideTimeOffRequest(ctx, env.actor, env.company.Id, request.ID, "approve", "", true); err != nil {
		t.Fatal(err)
	}
	entries, err := svc.ListTimeEntries(ctx, env.actor, env.company.Id, ledger.TimeEntryFilter{})
	if err != nil || len(entries) != 2 {
		t.Fatalf("entries = %d, %v; want the logged day plus one generated leave day", len(entries), err)
	}
	generated := 0
	for _, entry := range entries {
		if entry.TimeOffRequestID != nil && *entry.TimeOffRequestID == request.ID {
			generated++
		}
	}
	if generated != 1 {
		t.Fatalf("generated leave days = %d, want 1", generated)
	}
	payload := latestAuditPayload(t, env.app, env.company.Id, "time_off_request.approved")
	if payload["generated_entries"] != float64(1) || payload["skipped_days_with_existing_entries"] != float64(1) {
		t.Fatalf("approval audit counts = %+v", payload)
	}
}
