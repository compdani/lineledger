package ledger_test

import (
	"context"
	"errors"
	"strconv"
	"sync"
	"testing"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/ledger"
)

func payrollTimeService(t *testing.T) (*accountEnv, *ledger.Service) {
	t.Helper()
	env := newAccountEnv(t)
	return env, ledger.NewService(env.app, env.access)
}

func payrollTestEmployee(t *testing.T, env *accountEnv, svc *ledger.Service, name string) ledger.ContactResult {
	t.Helper()
	contact, err := svc.SaveContact(context.Background(), env.actor, env.company.Id,
		ledger.ContactInput{DisplayName: name, IsEmployee: true, Active: true})
	if err != nil {
		t.Fatalf("create employee %s: %v", name, err)
	}
	return contact
}

func payrollTestCustomer(t *testing.T, env *accountEnv, svc *ledger.Service, name string) ledger.ContactResult {
	t.Helper()
	contact, err := svc.SaveContact(context.Background(), env.actor, env.company.Id,
		ledger.ContactInput{DisplayName: name, IsCustomer: true, Active: true})
	if err != nil {
		t.Fatalf("create customer %s: %v", name, err)
	}
	return contact
}

func payrollTestProfile(t *testing.T, env *accountEnv, svc *ledger.Service, contactID int64, payType string, rateCents int64) {
	t.Helper()
	payrollTestProfileFrequency(t, env, svc, contactID, "biweekly", payType, rateCents)
}

func payrollTestProfileFrequency(t *testing.T, env *accountEnv, svc *ledger.Service, contactID int64, frequency, payType string, rateCents int64) {
	t.Helper()
	if _, err := svc.SaveEmployeePayrollProfile(context.Background(), env.actor, env.company.Id, ledger.EmployeePayrollProfileInput{
		ContactID: contactID, PayFrequency: frequency, PayType: payType,
		RateCents: ledger.Cents(rateCents), Active: true,
	}); err != nil {
		t.Fatalf("save profile: %v", err)
	}
}

func payrollTestSchedule(t *testing.T, env *accountEnv, svc *ledger.Service) ledger.PayrollScheduleResult {
	t.Helper()
	schedule, err := svc.SavePayrollSchedule(context.Background(), env.actor, env.company.Id, ledger.PayrollScheduleInput{
		Name: "Biweekly", Frequency: "biweekly", AnchorPeriodEndDate: "2025-06-14", DefaultPayOffsetDays: 5, IsActive: true,
	})
	if err != nil {
		t.Fatalf("save schedule: %v", err)
	}
	return schedule
}

func payrollTestItem(t *testing.T, env *accountEnv, publicID int64, name string) int64 {
	t.Helper()
	col := env.collection("items")
	rec := core.NewRecord(col)
	rec.Set("public_id", publicID)
	rec.Set("company", env.company.Id)
	rec.Set("name", name)
	rec.Set("type", "service")
	rec.Set("is_active", true)
	env.save(rec, "item "+name)
	return publicID
}

func payrollTestDimension(t *testing.T, env *accountEnv, collection string, publicID int64, name string) int64 {
	t.Helper()
	rec := core.NewRecord(env.collection(collection))
	rec.Set("public_id", publicID)
	rec.Set("company", env.company.Id)
	rec.Set("name", name)
	rec.Set("is_active", true)
	env.save(rec, collection+" "+name)
	return publicID
}

func payrollTestBalance(t *testing.T, env *accountEnv, contactID int64, code, name string, hundredths int64) {
	t.Helper()
	profile, err := env.app.FindFirstRecordByFilter(ledger.CollectionEmployeePayrollProfiles,
		"company = {:company} && contact = {:contact}",
		dbx.Params{"company": env.company.Id, "contact": payrollContactRecordID(t, env, contactID)})
	if err != nil {
		t.Fatal(err)
	}
	rec := core.NewRecord(env.collection("employee_accrual_balances"))
	rec.Set("company", env.company.Id)
	rec.Set("profile", profile.Id)
	rec.Set("code", code)
	rec.Set("name", name)
	rec.Set("balance_hundredths", hundredths)
	env.save(rec, "balance "+code)
}

func payrollContactRecordID(t *testing.T, env *accountEnv, publicID int64) string {
	t.Helper()
	rec, err := env.app.FindFirstRecordByFilter(ledger.CollectionContacts,
		"company = {:company} && public_id = {:id}",
		dbx.Params{"company": env.company.Id, "id": publicID})
	if err != nil {
		t.Fatal(err)
	}
	return rec.Id
}

func TestPayrollScheduleSaveReloadAndPayRunLink(t *testing.T) {
	env, svc := payrollTimeService(t)
	ctx := context.Background()

	schedule, err := svc.SavePayrollSchedule(ctx, env.actor, env.company.Id, ledger.PayrollScheduleInput{
		Name: "Every other Friday", Frequency: "biweekly", AnchorPeriodEndDate: "2025-01-10",
		DefaultPayOffsetDays: 5, IsActive: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if schedule.ID == 0 || schedule.Name != "Every other Friday" || schedule.Frequency != "biweekly" ||
		schedule.PeriodsPerYear != 26 || schedule.AnchorPeriodEndDate != "2025-01-10" ||
		schedule.DefaultPayOffsetDays != 5 || !schedule.IsActive {
		t.Fatalf("saved schedule = %+v", schedule)
	}
	// Save -> reload -> effect.
	listed, err := svc.ListPayrollSchedules(ctx, env.actor, env.company.Id)
	if err != nil || len(listed) != 1 || listed[0] != schedule {
		t.Fatalf("reloaded schedules = %+v, %v", listed, err)
	}

	updated, err := svc.SavePayrollSchedule(ctx, env.actor, env.company.Id, ledger.PayrollScheduleInput{
		ID: schedule.ID, Name: "Monthly close", Frequency: "monthly", AnchorPeriodEndDate: "2025-01-31",
		DefaultPayOffsetDays: 10, IsActive: false,
	})
	if err != nil {
		t.Fatal(err)
	}
	if updated.ID != schedule.ID || updated.Frequency != "monthly" || updated.PeriodsPerYear != 12 ||
		updated.DefaultPayOffsetDays != 10 || updated.IsActive {
		t.Fatalf("updated schedule = %+v", updated)
	}
	stored, err := env.app.FindFirstRecordByFilter(ledger.CollectionPayrollSchedules,
		"company = {:company} && public_id = {:id}", dbx.Params{"company": env.company.Id, "id": schedule.ID})
	if err != nil || stored.GetString("name") != "Monthly close" || stored.GetInt("periods_per_year") != 12 {
		t.Fatalf("stored schedule = %+v, %v", stored, err)
	}

	// A pay run records the schedule link and reports it back on detail.
	employee := payrollTestEmployee(t, env, svc, "Scheduled Sam")
	payrollTestProfileFrequency(t, env, svc, employee.ID, "monthly", "salary", 6000000)
	run, err := svc.CreateAndCalculatePayRun(ctx, env.actor, env.company.Id, ledger.PayRunInput{
		PayrollScheduleID: schedule.ID, PayFrequency: "monthly",
		PeriodStart: "2025-01-01", PeriodEnd: "2025-01-31", PayDate: "2025-02-10",
		Items: []ledger.PayRunLineInput{{ContactID: employee.ID}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if run.PayrollScheduleID != schedule.ID {
		t.Fatalf("pay run schedule = %d, want %d", run.PayrollScheduleID, schedule.ID)
	}
	detail, err := svc.PayRunDetail(ctx, env.actor, env.company.Id, run.ID)
	if err != nil || detail.PayrollScheduleID != schedule.ID {
		t.Fatalf("pay run detail schedule = %d, %v; want %d", detail.PayrollScheduleID, err, schedule.ID)
	}

	// Cross-company id and a member without Payroll are both refused.
	if _, err := svc.SavePayrollSchedule(ctx, env.otherActor, env.other.Id, ledger.PayrollScheduleInput{
		ID: schedule.ID, Name: "Hijack", Frequency: "weekly", AnchorPeriodEndDate: "2025-01-01", IsActive: true,
	}); !errors.Is(err, ledger.ErrDocumentNotFound) {
		t.Fatalf("cross-company schedule save = %v, want ErrDocumentNotFound", err)
	}
	if _, err := svc.SavePayrollSchedule(ctx, env.salesActor, env.company.Id, ledger.PayrollScheduleInput{
		Name: "No payroll", Frequency: "weekly", AnchorPeriodEndDate: "2025-01-01", IsActive: true,
	}); err == nil {
		t.Fatal("a member without Payroll saved a schedule")
	}
}

func TestTimeEntrySaveReloadBillableFieldsAndAudit(t *testing.T) {
	env, svc := payrollTimeService(t)
	ctx := context.Background()
	employee := payrollTestEmployee(t, env, svc, "Hourly Hank")
	customer := payrollTestCustomer(t, env, svc, "Bill Me Co")
	itemID := payrollTestItem(t, env, 9001, "Consulting")
	classID := payrollTestDimension(t, env, "classifications", 9101, "Project A")
	locationID := payrollTestDimension(t, env, "locations", 9201, "Main office")

	rate := int64(12500)
	entry, err := svc.SaveTimeEntry(ctx, env.actor, env.company.Id, ledger.TimeEntryInput{
		ContactID: employee.ID, DateWorked: "2025-06-02", Hours: "7.5", PayCode: "regular",
		Description: "Client work", Billable: true, CustomerID: customer.ID, ItemID: itemID,
		BillableRateCents: &rate, ClassID: classID, LocationID: locationID,
	})
	if err != nil {
		t.Fatal(err)
	}
	if entry.ID == 0 || entry.ContactID != employee.ID || entry.DateWorked != "2025-06-02" ||
		entry.Hours != "7.50" || entry.PayCode != "regular" || entry.Description != "Client work" ||
		!entry.Billable || entry.CustomerID == nil || *entry.CustomerID != customer.ID ||
		entry.ItemID == nil || *entry.ItemID != itemID || entry.BillableRateCents == nil || *entry.BillableRateCents != rate ||
		entry.ClassID == nil || *entry.ClassID != classID || entry.LocationID == nil || *entry.LocationID != locationID ||
		entry.Status != "approved" {
		t.Fatalf("saved entry = %+v", entry)
	}
	// Save -> reload -> effect: read the row back through the list projection.
	listed, err := svc.ListTimeEntries(ctx, env.actor, env.company.Id, ledger.TimeEntryFilter{})
	if err != nil || len(listed) != 1 || listed[0].Hours != "7.50" || *listed[0].BillableRateCents != rate {
		t.Fatalf("reloaded entries = %+v, %v", listed, err)
	}
	payload := latestAuditPayload(t, env.app, env.company.Id, "time_entry.created")
	attributes, _ := payload["attributes"].(map[string]any)
	if attributes["pay_code"] != "regular" || attributes["hours"] != 7.5 || attributes["customer_id"] != float64(customer.ID) {
		t.Fatalf("created audit attributes = %+v", attributes)
	}

	// A non-billable update clears the stray customer, item and rate and audits
	// the from/to diff of the fields that changed.
	updated, err := svc.SaveTimeEntry(ctx, env.actor, env.company.Id, ledger.TimeEntryInput{
		ID: entry.ID, ContactID: employee.ID, DateWorked: "2025-06-03", Hours: "8", PayCode: "regular",
		Description: "Client work", Billable: false, CustomerID: customer.ID, ItemID: itemID,
		BillableRateCents: &rate, ClassID: classID, LocationID: locationID,
	})
	if err != nil {
		t.Fatal(err)
	}
	if updated.Billable || updated.CustomerID != nil || updated.ItemID != nil || updated.BillableRateCents != nil ||
		updated.DateWorked != "2025-06-03" || updated.Hours != "8.00" {
		t.Fatalf("updated entry = %+v", updated)
	}
	payload = latestAuditPayload(t, env.app, env.company.Id, "time_entry.updated")
	changes, _ := payload["changes"].(map[string]any)
	if changes["billable"] == nil || changes["customer_id"] == nil || changes["date_worked"] == nil {
		t.Fatalf("updated audit changes = %+v", changes)
	}

	if _, err := svc.SaveTimeEntry(ctx, env.actor, env.company.Id, ledger.TimeEntryInput{
		ContactID: employee.ID, DateWorked: "2025-06-04", Hours: "8", PayCode: "no_such_code",
	}); !errors.Is(err, ledger.ErrInvalidDocument) {
		t.Fatalf("unknown pay code = %v, want ErrInvalidDocument", err)
	}
	// A consumed entry is frozen: editing it would diverge the paid/billed
	// record from the timesheet.
	record, err := env.app.FindFirstRecordByFilter(ledger.CollectionTimeEntries,
		"company = {:company} && public_id = {:id}", dbx.Params{"company": env.company.Id, "id": entry.ID})
	if err != nil {
		t.Fatal(err)
	}
	runRecord := core.NewRecord(env.collection(ledger.CollectionPayRuns))
	runRecord.Set("public_id", 770002)
	runRecord.Set("company", env.company.Id)
	runRecord.Set("pay_run_no", "PR-EDIT-LOCK")
	runRecord.Set("pay_frequency", "biweekly")
	runRecord.Set("period_start", "2025-06-01")
	runRecord.Set("period_end", "2025-06-14")
	runRecord.Set("pay_date", "2025-06-20")
	runRecord.Set("status", "draft")
	env.save(runRecord, "edit-lock run")
	record.Set("pay_run", runRecord.Id)
	env.save(record, "stamp edited entry")
	if _, err := svc.SaveTimeEntry(ctx, env.actor, env.company.Id, ledger.TimeEntryInput{
		ID: entry.ID, ContactID: employee.ID, DateWorked: "2025-06-03", Hours: "9",
	}); !errors.Is(err, ledger.ErrDocumentConflict) {
		t.Fatalf("editing a consumed entry = %v, want ErrDocumentConflict", err)
	}
	if _, err := svc.SaveTimeEntry(ctx, env.otherActor, env.other.Id, ledger.TimeEntryInput{
		ContactID: employee.ID, DateWorked: "2025-06-04", Hours: "8",
	}); !errors.Is(err, ledger.ErrInvalidDocument) {
		t.Fatalf("cross-company contact = %v, want ErrInvalidDocument", err)
	}
}

func TestTimeEntryStatusLocksConsumedAndAudits(t *testing.T) {
	env, svc := payrollTimeService(t)
	ctx := context.Background()
	employee := payrollTestEmployee(t, env, svc, "Approval Ana")

	pending, err := svc.SaveTimeEntry(ctx, env.actor, env.company.Id, ledger.TimeEntryInput{
		ContactID: employee.ID, DateWorked: "2025-06-02", Hours: "8", Status: ptr("pending"),
	})
	if err != nil {
		t.Fatal(err)
	}
	approved, err := svc.SaveTimeEntry(ctx, env.actor, env.company.Id, ledger.TimeEntryInput{
		ContactID: employee.ID, DateWorked: "2025-06-03", Hours: "8",
	})
	if err != nil {
		t.Fatal(err)
	}
	consumed, err := svc.SaveTimeEntry(ctx, env.actor, env.company.Id, ledger.TimeEntryInput{
		ContactID: employee.ID, DateWorked: "2025-06-04", Hours: "8", Status: ptr("pending"),
	})
	if err != nil {
		t.Fatal(err)
	}
	// Consume one entry by stamping it onto a run directly; the status path must
	// ignore it exactly like Laravel's whereNull('pay_run_id').
	record, err := env.app.FindFirstRecordByFilter(ledger.CollectionTimeEntries,
		"company = {:company} && public_id = {:id}", dbx.Params{"company": env.company.Id, "id": consumed.ID})
	if err != nil {
		t.Fatal(err)
	}
	runCol := env.collection(ledger.CollectionPayRuns)
	run := core.NewRecord(runCol)
	run.Set("public_id", 770001)
	run.Set("company", env.company.Id)
	run.Set("pay_run_no", "PR-STATUS")
	run.Set("pay_frequency", "biweekly")
	run.Set("period_start", "2025-06-01")
	run.Set("period_end", "2025-06-14")
	run.Set("pay_date", "2025-06-20")
	run.Set("status", "draft")
	env.save(run, "status run")
	record.Set("pay_run", run.Id)
	env.save(record, "stamp consumed")

	changed, err := svc.SetTimeEntryStatus(ctx, env.actor, env.company.Id, []int64{pending.ID, approved.ID, consumed.ID}, "approved")
	if err != nil || changed != 1 {
		t.Fatalf("changed = %d, %v; want 1", changed, err)
	}
	entries, err := svc.ListTimeEntries(ctx, env.actor, env.company.Id, ledger.TimeEntryFilter{})
	if err != nil {
		t.Fatal(err)
	}
	statusByID := map[int64]string{}
	for _, entry := range entries {
		statusByID[entry.ID] = entry.Status
	}
	if statusByID[pending.ID] != "approved" || statusByID[approved.ID] != "approved" || statusByID[consumed.ID] != "pending" {
		t.Fatalf("statuses = %+v", statusByID)
	}
	payload := latestAuditPayload(t, env.app, env.company.Id, "time_entry.approved")
	if payload["from"] != "pending" || payload["to"] != "approved" {
		t.Fatalf("approval audit = %+v", payload)
	}

	if n, err := svc.SetTimeEntryStatus(ctx, env.actor, env.company.Id, []int64{pending.ID}, "rejected"); err != nil || n != 1 {
		t.Fatalf("reject = %d, %v", n, err)
	}
	if n, err := svc.SetTimeEntryStatus(ctx, env.otherActor, env.other.Id, []int64{approved.ID}, "approved"); err != nil || n != 0 {
		t.Fatalf("cross-company status = %d, %v; want 0", n, err)
	}
	payload = latestAuditPayload(t, env.app, env.company.Id, "time_entry.rejected")
	if payload["to"] != "rejected" {
		t.Fatalf("reject audit = %+v", payload)
	}
}

func TestTimeEntryPayCodesUseActivePoliciesAndEmployeeBankedGate(t *testing.T) {
	env, svc := payrollTimeService(t)
	ctx := context.Background()
	employee := payrollTestEmployee(t, env, svc, "Code Cora")
	payrollTestProfile(t, env, svc, employee.ID, "hourly", 3000)
	if _, err := svc.SaveTimeOffPolicy(ctx, env.actor, env.company.Id, ledger.TimeOffPolicyInput{
		Name: "Vacation hours", Code: "vacation_hours", Category: "vacation", Unit: "hours",
		AccrualMethod: "manual", RateHours: "0", Paid: true, IsActive: true,
	}); err != nil {
		t.Fatal(err)
	}
	options, err := svc.TimeEntryPayCodes(ctx, env.actor, env.company.Id)
	if err != nil {
		t.Fatal(err)
	}
	for _, code := range []string{"regular", "overtime", "overtime_double", "stat_holiday", "vacation_hours"} {
		if _, ok := options[code]; !ok {
			t.Fatalf("pay codes missing %q: %+v", code, options)
		}
	}
	if _, ok := options["overtime_banked"]; ok {
		t.Fatal("banked overtime appeared without an enrolled employee")
	}
	if _, err := svc.SaveTimeEntry(ctx, env.actor, env.company.Id, ledger.TimeEntryInput{
		ContactID: employee.ID, DateWorked: "2025-06-02", Hours: "8", PayCode: "overtime_banked",
	}); !errors.Is(err, ledger.ErrInvalidDocument) {
		t.Fatalf("banked overtime without agreement = %v", err)
	}
	// Assigning the policy happens when a leave-coded entry is saved, so the
	// pull can draw a balance.
	entry, err := svc.SaveTimeEntry(ctx, env.actor, env.company.Id, ledger.TimeEntryInput{
		ContactID: employee.ID, DateWorked: "2025-06-02", Hours: "8", PayCode: "vacation_hours",
	})
	if err != nil || entry.PayCode != "vacation_hours" {
		t.Fatalf("leave entry = %+v, %v", entry, err)
	}
	profileRecordID := payrollContactRecordID(t, env, employee.ID)
	profile, err := env.app.FindFirstRecordByFilter(ledger.CollectionEmployeePayrollProfiles,
		"company = {:company} && contact = {:contact}", dbx.Params{"company": env.company.Id, "contact": profileRecordID})
	if err != nil {
		t.Fatal(err)
	}
	count, err := env.app.CountRecords("employee_time_off_policies",
		dbx.HashExp{"company": env.company.Id, "profile": profile.Id})
	if err != nil || count != 1 {
		t.Fatalf("assignments = %d, %v; want 1", count, err)
	}
}

func TestPullTimeEntriesPaysOnceVoidsAndRepulls(t *testing.T) {
	env, svc := payrollTimeService(t)
	ctx := context.Background()
	employee := payrollTestEmployee(t, env, svc, "Hourly Hank")
	payrollTestProfile(t, env, svc, employee.ID, "hourly", 3000)
	schedule := payrollTestSchedule(t, env, svc)
	env.company.Set("payroll_overtime_weekly_threshold_hours", "44")
	env.save(env.company, "threshold")
	// Accounts for the post/void leg.
	env.insertAccount(t, env.company, 9903, "2420", "Income Tax Payable", "liability", "current_liability", "credit", true)
	env.insertAccount(t, env.company, 9907, "2440", "Net Pay Clearing", "liability", "current_liability", "credit", true)
	env.insertAccount(t, env.company, 9908, "6200", "Wages Expense", "expense", "expense", "debit", false)
	env.insertAccount(t, env.company, 9909, "6210", "Employer Payroll Taxes", "expense", "expense", "debit", false)

	for _, date := range []string{"2025-06-02", "2025-06-03", "2025-06-04", "2025-06-05", "2025-06-06"} {
		if _, err := svc.SaveTimeEntry(ctx, env.actor, env.company.Id, ledger.TimeEntryInput{
			ContactID: employee.ID, DateWorked: date, Hours: "10",
		}); err != nil {
			t.Fatal(err)
		}
	}
	newRun := func() ledger.PayRunResult {
		run, err := svc.CreateAndCalculatePayRun(ctx, env.actor, env.company.Id, ledger.PayRunInput{
			PayrollScheduleID: schedule.ID, PayFrequency: "biweekly",
			PeriodStart: "2025-06-01", PeriodEnd: "2025-06-14", PayDate: "2025-06-20",
			Items: []ledger.PayRunLineInput{{ContactID: employee.ID}},
		})
		if err != nil {
			t.Fatal(err)
		}
		return run
	}

	run := newRun()
	summary, err := svc.PullTimeEntriesIntoPayRun(ctx, env.actor, env.company.Id, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if summary.Employees != 1 || summary.Entries != 5 || summary.Hours != 50 || summary.HourlyEmployees != 1 ||
		summary.ByCode["regular"] != 44 || summary.ByCode["overtime"] != 6 {
		t.Fatalf("pull summary = %+v", summary)
	}
	detail, err := svc.PayRunDetail(ctx, env.actor, env.company.Id, run.ID)
	if err != nil || len(detail.Items) != 1 {
		t.Fatalf("detail = %+v, %v", detail, err)
	}
	item := detail.Items[0]
	if item.Hours != "44.00" || item.GrossCents != 159000 {
		t.Fatalf("pulled item = %+v", item)
	}
	var overtime *ledger.PayrollManualEarning
	for i := range item.ManualEarnings {
		if item.ManualEarnings[i].Code == "overtime" {
			overtime = &item.ManualEarnings[i]
		}
	}
	if overtime == nil || overtime.Hours != "6.00" || overtime.Source != ledger.PullTimeEntriesSource {
		t.Fatalf("overtime earning = %+v", overtime)
	}
	assertPayRunTimeEntries(t, env, run.ID, 5)

	// Idempotent re-pull: no duplicate overtime and still five stamps.
	again, err := svc.PullTimeEntriesIntoPayRun(ctx, env.actor, env.company.Id, run.ID)
	if err != nil || again.Entries != 5 {
		t.Fatalf("re-pull = %+v, %v", again, err)
	}
	detail, _ = svc.PayRunDetail(ctx, env.actor, env.company.Id, run.ID)
	if countPulledEarnings(detail.Items[0].ManualEarnings, "overtime") != 1 {
		t.Fatalf("re-pull duplicated overtime: %+v", detail.Items[0].ManualEarnings)
	}
	assertPayRunTimeEntries(t, env, run.ID, 5)

	// A plain recalculate (the staff form omits generated rows) must keep the
	// pulled overtime; only the pull owns and replaces those rows.
	recalculated, err := svc.RecalculatePayRun(ctx, env.actor, env.company.Id, run.ID, ledger.PayRunInput{
		PayrollScheduleID: schedule.ID, PayFrequency: "biweekly",
		PeriodStart: "2025-06-01", PeriodEnd: "2025-06-14", PayDate: "2025-06-20",
		Items: []ledger.PayRunLineInput{{ContactID: employee.ID, Hours: "44.00"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if recalculated.GrossCents != 159000 || countPulledEarnings(recalculated.Items[0].ManualEarnings, "overtime") != 1 {
		t.Fatalf("recalculate dropped or duplicated pulled time: %+v", recalculated.Items[0])
	}
	assertPayRunTimeEntries(t, env, run.ID, 5)

	// A second run cannot consume the same entries.
	otherRun := newRun()
	if _, err := svc.PullTimeEntriesIntoPayRun(ctx, env.actor, env.company.Id, otherRun.ID); err != nil {
		t.Fatalf("second run pull = %v", err)
	}
	otherDetail, _ := svc.PayRunDetail(ctx, env.actor, env.company.Id, otherRun.ID)
	if otherDetail.Items[0].Hours != "0.00" || len(otherDetail.Items[0].ManualEarnings) != 0 {
		t.Fatalf("second run was paid the same hours: %+v", otherDetail.Items[0])
	}

	// Post, then void: the void releases every consumed entry for a re-pull.
	posted, err := svc.PostPayRun(ctx, env.actor, env.company.Id, run.ID, ledger.PayRunPostingAccounts{
		WagesExpenseAccountID: 9908, EmployerTaxExpenseAccountID: 9909,
		IncomeTaxPayableAccountID: 9903, NetPayClearingAccountID: 9907,
	})
	if err != nil || posted.Status != "posted" {
		t.Fatalf("post = %+v, %v", posted, err)
	}
	if _, err := svc.VoidPayRun(ctx, env.actor, env.company.Id, run.ID); err != nil {
		t.Fatal(err)
	}
	assertPayRunTimeEntries(t, env, run.ID, 0)

	replacement := newRun()
	third, err := svc.PullTimeEntriesIntoPayRun(ctx, env.actor, env.company.Id, replacement.ID)
	if err != nil || third.Entries != 5 {
		t.Fatalf("re-pull after void = %+v, %v", third, err)
	}
	if _, err := svc.PullTimeEntriesIntoPayRun(ctx, env.otherActor, env.other.Id, replacement.ID); !errors.Is(err, ledger.ErrDocumentNotFound) {
		t.Fatalf("cross-company pull = %v, want ErrDocumentNotFound", err)
	}
}

func TestConcurrentPullsNeverPayTheSameEntryTwice(t *testing.T) {
	env, svc := payrollTimeService(t)
	ctx := context.Background()
	employee := payrollTestEmployee(t, env, svc, "Concurrent Cam")
	payrollTestProfile(t, env, svc, employee.ID, "hourly", 3000)
	schedule := payrollTestSchedule(t, env, svc)
	for _, date := range []string{"2025-06-02", "2025-06-03"} {
		if _, err := svc.SaveTimeEntry(ctx, env.actor, env.company.Id, ledger.TimeEntryInput{
			ContactID: employee.ID, DateWorked: date, Hours: "8",
		}); err != nil {
			t.Fatal(err)
		}
	}
	makeRun := func() int64 {
		run, err := svc.CreateAndCalculatePayRun(ctx, env.actor, env.company.Id, ledger.PayRunInput{
			PayrollScheduleID: schedule.ID, PayFrequency: "biweekly",
			PeriodStart: "2025-06-01", PeriodEnd: "2025-06-14", PayDate: "2025-06-20",
			Items: []ledger.PayRunLineInput{{ContactID: employee.ID}},
		})
		if err != nil {
			t.Fatal(err)
		}
		return run.ID
	}
	first, second := makeRun(), makeRun()

	var wg sync.WaitGroup
	results := make([]ledger.PullTimeEntriesResult, 2)
	errs := make([]error, 2)
	for i, runID := range []int64{first, second} {
		wg.Add(1)
		go func(i int, runID int64) {
			defer wg.Done()
			results[i], errs[i] = svc.PullTimeEntriesIntoPayRun(ctx, env.actor, env.company.Id, runID)
		}(i, runID)
	}
	wg.Wait()
	// A lost SQLite write lock is an acceptable outcome; a double payment is not.
	paidHours := 0.0
	for _, runID := range []int64{first, second} {
		detail, err := svc.PayRunDetail(ctx, env.actor, env.company.Id, runID)
		if err != nil {
			t.Fatal(err)
		}
		if detail.ID != 0 && len(detail.Items) == 1 && detail.Items[0].Hours != "" {
			paidHours += parseTestFloat(detail.Items[0].Hours)
		}
		for _, earning := range detail.Items[0].ManualEarnings {
			if earning.Source == ledger.PullTimeEntriesSource {
				paidHours += parseTestFloat(earning.Hours)
			}
		}
	}
	if paidHours != 16 {
		t.Fatalf("concurrent pulls paid %.2f hours, want 16 (errors: %v, results: %+v)", paidHours, errs, results)
	}
	stamped, err := env.app.FindRecordsByFilter(ledger.CollectionTimeEntries,
		"company = {:company} && pay_run != ''", "", 0, 0, dbx.Params{"company": env.company.Id})
	if err != nil || len(stamped) != 2 {
		t.Fatalf("stamped entries = %d, %v; want 2", len(stamped), err)
	}
	if stamped[0].GetString("pay_run") != stamped[1].GetString("pay_run") {
		t.Fatal("the two entries were paid by different runs")
	}
}

func assertPayRunTimeEntries(t *testing.T, env *accountEnv, runPublicID int64, want int) {
	t.Helper()
	run, err := env.app.FindFirstRecordByFilter(ledger.CollectionPayRuns,
		"company = {:company} && public_id = {:id}", dbx.Params{"company": env.company.Id, "id": runPublicID})
	if err != nil {
		t.Fatal(err)
	}
	count, err := env.app.CountRecords(ledger.CollectionTimeEntries, dbx.HashExp{"company": env.company.Id, "pay_run": run.Id})
	if err != nil || int(count) != want {
		t.Fatalf("time entries stamped to run = %d, %v; want %d", count, err, want)
	}
}

func countPulledEarnings(earnings []ledger.PayrollManualEarning, code string) int {
	count := 0
	for _, earning := range earnings {
		if earning.Code == code && earning.Source == ledger.PullTimeEntriesSource {
			count++
		}
	}
	return count
}

func parseTestFloat(raw string) float64 {
	value, _ := strconv.ParseFloat(raw, 64)
	return value
}

func ptr(value string) *string { return &value }

// TestTimeEntryAndRequestServicesRequirePayrollSection proves the service
// authorizer, independent of the HTTP route.
func TestTimeEntryAndRequestServicesRequirePayrollSection(t *testing.T) {
	env, svc := payrollTimeService(t)
	ctx := context.Background()
	employee := payrollTestEmployee(t, env, svc, "Section Sam")
	if _, err := svc.ListTimeEntries(ctx, env.salesActor, env.company.Id, ledger.TimeEntryFilter{}); err == nil {
		t.Fatal("a customer-section member listed time entries")
	}
	if _, err := svc.ListTimeOffPolicies(ctx, env.salesActor, env.company.Id); err == nil {
		t.Fatal("a customer-section member listed time-off policies")
	}
	if _, err := svc.TimeEntryPayCodes(ctx, env.salesActor, env.company.Id); err == nil {
		t.Fatal("a customer-section member listed pay codes")
	}
	if _, err := svc.SaveTimeEntry(ctx, env.salesActor, env.company.Id, ledger.TimeEntryInput{
		ContactID: employee.ID, DateWorked: "2025-06-02", Hours: "1",
	}); err == nil {
		t.Fatal("a customer-section member saved time")
	}
	if _, err := svc.PullTimeEntriesIntoPayRun(ctx, env.salesActor, env.company.Id, 1); err == nil {
		t.Fatal("a customer-section member pulled time")
	}
}
