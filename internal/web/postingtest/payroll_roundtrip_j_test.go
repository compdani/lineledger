package postingtest

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/ledger"
	"github.com/compdani/lineledger/internal/web"
)

// The bodies below mirror web/src/payroll/forms.test.ts, which runs the same
// payload builders the Vue screens call. Opening each stored record and saving
// it unchanged must not move a single stored column (the autodate updated stamp
// aside, which PocketBase necessarily advances).

func payrollRoundTripRecordID(t *testing.T, env *parityEnv, collection, where string, params map[string]any) string {
	t.Helper()
	record, err := env.app.FindFirstRecordByFilter(collection, where, params)
	if err != nil {
		t.Fatalf("find %s: %v", collection, err)
	}
	return record.Id
}

// TestPayrollEmployeeProfileRoundTripPreservesEveryColumn stores every generic
// field the Laravel employee form sets, then reopens the profile and saves the
// same payload. The profile row, its policy assignment, its accrual balance and
// its recurring templates must all be byte-for-byte unchanged.
func TestPayrollEmployeeProfileRoundTripPreservesEveryColumn(t *testing.T) {
	t.Setenv("LINELEDGER_PAYROLL_TAX_ID_KEY", "0123456789abcdef0123456789abcdef")
	env := newParityEnv(t)
	wages := env.account(40, "7998", "Wages expense", "expense", "expense", "debit")
	bonus := env.account(41, "7997", "Bonus expense", "expense", "expense", "debit")
	env.account(50, "7999", "Payroll payable", "liability", "current_liability", "credit")
	contact := env.contact(7001, "Ada Round Trip", map[string]any{"is_employee": true})
	policy := env.record("time_off_policies", map[string]any{
		"public_id": 5, "company": env.company.Id, "name": "Vacation", "code": "vacation",
		"category": "vacation", "unit": "hours", "accrual_method": "manual",
		"rate_hundredths": 0, "is_active": true, "is_default": false, "paid": true,
	})
	class := env.record(ledger.CollectionClassifications, map[string]any{"public_id": 71, "company": env.company.Id, "name": "Kitchen", "is_active": true})
	location := env.record(ledger.CollectionLocations, map[string]any{"public_id": 72, "company": env.company.Id, "name": "Downtown", "is_active": true})
	schedule := env.record(ledger.CollectionPayrollSchedules, map[string]any{"public_id": 73, "company": env.company.Id, "name": "Biweekly", "frequency": "biweekly", "periods_per_year": 26, "anchor_period_end_date": "2026-03-14", "is_active": true})
	otherClass := env.record(ledger.CollectionClassifications, map[string]any{"public_id": 74, "company": env.other.Id, "name": "Foreign", "is_active": true})
	const base = web.APIPrefix + "/companies/parity-co"

	var profileOptions struct {
		ExpenseAccounts []struct {
			Code string `json:"code"`
		} `json:"expense_accounts"`
		LiabilityAccounts []struct {
			Code string `json:"code"`
		} `json:"liability_accounts"`
	}
	env.json(http.MethodGet, base+"/payroll/profile-options", "", env.payrollTok, http.StatusOK, &profileOptions)
	if len(profileOptions.ExpenseAccounts) == 0 || len(profileOptions.LiabilityAccounts) == 0 {
		t.Fatalf("profile options did not load the account pickers: %+v", profileOptions)
	}

	profileBody := fmt.Sprintf(`{
		"contact_id": %d,
		"pay_frequency": "biweekly",
		"pay_type": "salary",
		"rate_cents": 7800000,
		"annual_salary_cents": 7800000,
		"hourly_rate_cents": null,
		"default_hours_per_period": "80.005",
		"vacation_rate_bps": 400,
		"tax_id": "TEST-ID-042",
		"active": true,
		"accrue_vacation": true,
		"date_of_birth": "1990-05-01",
		"hire_date": "2024-01-15",
		"termination_date": "2026-06-01",
		"class_id": 71,
		"location_id": 72,
		"payroll_schedule_id": 73,
		"wage_expense_account_id": 40,
		"employee_id": "EMP-7001",
		"job_title": "Machinist",
		"banked_overtime_enabled": true,
		"banked_overtime_agreement_date": "2026-01-02",
		"banked_overtime_multiplier_bp": 15000,
		"approver_user_id": %q,
		"time_off_policies": [{"time_off_policy_id": %d, "opening_balance": "12.5", "effective_date": "2026-01-01", "rate_override": "3.25"}]
	}`, int64(contact.GetInt("public_id")), env.payroll.Id, int64(policy.GetInt("public_id")))
	env.do(http.MethodPost, base+"/payroll/profiles", profileBody, env.payrollTok, http.StatusOK)

	env.do(http.MethodPost, base+"/payroll/profiles",
		strings.Replace(profileBody, `"class_id": 71`, fmt.Sprintf(`"class_id": %d`, otherClass.GetInt("public_id")), 1),
		env.payrollTok, http.StatusBadRequest)
	for _, option := range []*core.Record{class, location, schedule} {
		option.Set("is_active", false)
		if err := env.app.Save(option); err != nil {
			t.Fatal(err)
		}
	}

	recurringBody := `{"items": [
		{"kind":"earning","type":"bonus","code":"bonus","name":"Annual bonus","calc_type":"fixed",
		 "amount_cents":50000,"percent_bp":0,"annual_maximum_cents":null,
		 "taxable":null,"pre_tax":null,"taxable_federal":true,"taxable_provincial":true,
		 "pre_tax_federal":false,"pre_tax_provincial":false,"add_to_net_pay_only":false,
		 "add_to_bases_only":false,"subtract_from_salary":false,"expense_account_id":41,"active":true},
		{"kind":"deduction","type":"pension","code":"pension","name":"Pension","calc_type":"percent_of_gross",
		 "amount_cents":0,"percent_bp":250,"annual_maximum_cents":600000,
		 "taxable":null,"pre_tax":null,"taxable_federal":null,"taxable_provincial":null,
		 "pre_tax_federal":true,"pre_tax_provincial":true,"add_to_net_pay_only":null,
		 "add_to_bases_only":false,"subtract_from_salary":false,"liability_account_id":50,"active":true},
		{"kind":"accrual","code":"vacation_accrual","name":"Vacation accrual","calc_type":"fixed",
		 "calc_basis":"percent_of_earnings","amount_cents":0,"percent_bp":400,"annual_maximum_cents":null,
		 "taxable":null,"pre_tax":null,"taxable_federal":null,"taxable_provincial":null,
		 "pre_tax_federal":null,"pre_tax_provincial":null,"add_to_net_pay_only":null,
		 "add_to_bases_only":false,"subtract_from_salary":false,"liability_account_id":50,"active":true}
	]}`
	env.do(http.MethodPut, base+"/payroll/profiles/"+strconv.FormatInt(int64(contact.GetInt("public_id")), 10)+"/recurring-items",
		recurringBody, env.payrollTok, http.StatusNoContent)

	for _, account := range []*core.Record{wages, bonus} {
		account.Set("is_active", false)
		if err := env.app.Save(account); err != nil {
			t.Fatal(err)
		}
	}

	var detail struct {
		ledger.EmployeePayrollProfileResult
		HasTaxID              bool   `json:"has_tax_id"`
		AnnualSalaryCents     int64  `json:"annual_salary_cents"`
		HourlyRateCents       int64  `json:"hourly_rate_cents"`
		DefaultHoursPerPeriod string `json:"default_hours_per_period"`
		HireDate              string `json:"hire_date"`
		DateOfBirth           string `json:"date_of_birth"`
		TimeOffPolicies       []struct {
			OpeningBalance string `json:"opening_balance"`
			EffectiveDate  string `json:"effective_date"`
			RateOverride   string `json:"rate_override"`
		} `json:"time_off_policies"`
		TimeOffBalances []struct {
			Code         string `json:"code"`
			BalanceHours string `json:"balance_hours"`
		} `json:"time_off_balances"`
	}
	env.json(http.MethodGet, base+"/payroll/profiles/"+strconv.FormatInt(int64(contact.GetInt("public_id")), 10), "", env.payrollTok, http.StatusOK, &detail)
	if !detail.HasTaxID || detail.AnnualSalaryCents != 7800000 || detail.HourlyRateCents != 0 ||
		detail.DefaultHoursPerPeriod != "80.01" || detail.HireDate != "2024-01-15" ||
		detail.DateOfBirth != "1990-05-01" || len(detail.TimeOffPolicies) != 1 ||
		detail.TerminationDate != "2026-06-01" || detail.ClassID != 71 || detail.LocationID != 72 ||
		detail.PayrollScheduleID != 73 || detail.WageExpenseAccountID != 40 ||
		detail.TimeOffPolicies[0].EffectiveDate != "2026-01-01" || detail.TimeOffPolicies[0].RateOverride != "3.25" ||
		detail.TimeOffPolicies[0].OpeningBalance != "12.5" || len(detail.TimeOffBalances) != 1 ||
		detail.TimeOffBalances[0].Code != "vacation" || detail.TimeOffBalances[0].BalanceHours != "12.5" {
		t.Fatalf("loaded profile = %+v", detail)
	}
	var recurring struct {
		Items []ledger.PayrollRecurringItem `json:"items"`
	}
	env.json(http.MethodGet, base+"/payroll/profiles/"+strconv.FormatInt(int64(contact.GetInt("public_id")), 10)+"/recurring-items", "", env.payrollTok, http.StatusOK, &recurring)
	if len(recurring.Items) != 3 {
		t.Fatalf("loaded recurring items = %+v", recurring.Items)
	}
	// The loaded rows are exactly what the Vue builder reads back; re-send them.
	loadedRecurring, err := json.Marshal(map[string]any{"items": recurring.Items})
	if err != nil {
		t.Fatal(err)
	}

	profileID := payrollRoundTripRecordID(t, env, ledger.CollectionEmployeePayrollProfiles,
		"company = {:company} && contact = {:contact}", map[string]any{"company": env.company.Id, "contact": contact.Id})
	policyID := payrollRoundTripRecordID(t, env, "employee_time_off_policies",
		"company = {:company} && profile = {:profile}", map[string]any{"company": env.company.Id, "profile": profileID})
	balanceWhere := "company = {:company} AND profile = {:profile}"
	balanceParams := map[string]any{"company": env.company.Id, "profile": profileID}
	profileBefore := snapshotRows(t, env.app, "employee_payroll_profiles", "id = {:id}", map[string]any{"id": profileID})
	policyBefore := snapshotRows(t, env.app, "employee_time_off_policies", "id = {:id}", map[string]any{"id": policyID})
	balanceBefore := snapshotRows(t, env.app, "employee_accrual_balances", balanceWhere, balanceParams)
	recurringBefore := snapshotRows(t, env.app, "employee_recurring_items",
		"company = {:company} AND profile = {:profile} ORDER BY kind, code", balanceParams)

	// Reopen and save: no tax ID is typed, exactly as the Vue form does.
	var resend map[string]any
	if err := json.Unmarshal([]byte(profileBody), &resend); err != nil {
		t.Fatal(err)
	}
	delete(resend, "tax_id")
	resend["class_id"] = detail.ClassID
	resend["location_id"] = detail.LocationID
	resend["payroll_schedule_id"] = detail.PayrollScheduleID
	resend["wage_expense_account_id"] = detail.WageExpenseAccountID
	resend["termination_date"] = detail.TerminationDate
	resend["default_hours_per_period"] = detail.DefaultHoursPerPeriod
	resend["time_off_policies"] = []ledger.TimeOffPolicyAssignmentInput{{
		TimeOffPolicyID: policy.GetInt64("public_id"),
		OpeningBalance:  detail.TimeOffPolicies[0].OpeningBalance,
		RateOverride:    detail.TimeOffPolicies[0].RateOverride,
		EffectiveDate:   detail.TimeOffPolicies[0].EffectiveDate,
	}}
	resendBody := roundTripJSON(t, resend)
	env.do(http.MethodPost, base+"/payroll/profiles", resendBody, env.payrollTok, http.StatusOK)
	env.do(http.MethodPut, base+"/payroll/profiles/"+strconv.FormatInt(int64(contact.GetInt("public_id")), 10)+"/recurring-items",
		string(loadedRecurring), env.payrollTok, http.StatusNoContent)

	profileAfter := snapshotRows(t, env.app, "employee_payroll_profiles", "id = {:id}", map[string]any{"id": profileID})
	assertDocumentUnchanged(t, "employee payroll profile", profileBefore, profileAfter)
	policyAfter := snapshotRows(t, env.app, "employee_time_off_policies", "id = {:id}", map[string]any{"id": policyID})
	assertDocumentUnchanged(t, "employee time-off assignment", policyBefore, policyAfter)
	balanceAfter := snapshotRows(t, env.app, "employee_accrual_balances", balanceWhere, balanceParams)
	assertDocumentUnchanged(t, "employee accrual balance", balanceBefore, balanceAfter)
	recurringAfter := snapshotRows(t, env.app, "employee_recurring_items",
		"company = {:company} AND profile = {:profile} ORDER BY kind, code", balanceParams)
	assertDocumentUnchanged(t, "employee recurring items", recurringBefore, recurringAfter)
}

// TestPayRunRoundTripPreservesEveryColumn creates a calculated run with a bank
// account and one-off earnings, then reopens it and sends the same lines back
// through recalculate. The run and every re-created item must match the stored
// columns before the save.
func TestPayRunRoundTripPreservesEveryColumn(t *testing.T) {
	env := newParityEnv(t)
	env.account(40, "7998", "Wages expense", "expense", "expense", "debit")
	contact := env.contact(7001, "Ada Round Trip", map[string]any{"is_employee": true})
	env.record(ledger.CollectionPayrollSchedules, map[string]any{
		"public_id": 3, "company": env.company.Id, "name": "Biweekly", "frequency": "biweekly",
		"periods_per_year": 26, "anchor_period_end_date": "2026-01-02",
		"default_pay_offset_days": 5, "is_active": true,
	})
	const base = web.APIPrefix + "/companies/parity-co"
	profileBody := fmt.Sprintf(`{
		"contact_id": %d, "pay_frequency": "biweekly", "pay_type": "hourly",
		"rate_cents": 3250, "annual_salary_cents": null, "hourly_rate_cents": 3250,
		"default_hours_per_period": "80", "vacation_rate_bps": 400, "active": true,
		"accrue_vacation": false, "hire_date": "2024-01-15"
	}`, contact.GetInt("public_id"))
	env.do(http.MethodPost, base+"/payroll/profiles", profileBody, env.payrollTok, http.StatusOK)

	createBody := fmt.Sprintf(`{
		"payroll_schedule_id": 3, "bank_account_id": 1000, "pay_frequency": "monthly",
		"period_start": "2026-03-01", "period_end": "2026-03-14", "pay_date": "2026-03-20",
		"items": [{"contact_id": %d, "hours": "80", "manual_earnings": [
			{"code": "overtime", "calc_kind": "hours", "hours": "4"},
			{"code": "bonus", "calc_kind": "amount", "amount_cents": 50000},
			{"code": "commission", "calc_kind": "amount", "amount_cents": 10000, "expense_account_id": 40}
		]}]
	}`, contact.GetInt("public_id"))
	var created ledger.PayRunResult
	env.json(http.MethodPost, base+"/payroll/pay-runs", createBody, env.payrollTok, http.StatusCreated, &created)
	if created.BankAccountID != 1000 || created.PayrollScheduleID != 3 || created.PayFrequency != "biweekly" || len(created.Items) != 1 ||
		created.Items[0].PayBasis != "hourly" || created.Items[0].DefaultHours != "80.00" {
		t.Fatalf("created pay run = %+v", created)
	}
	if len(created.Items[0].ManualEarnings) != 3 {
		t.Fatalf("created manual earnings = %+v", created.Items[0].ManualEarnings)
	}

	var loaded ledger.PayRunResult
	env.json(http.MethodGet, base+"/payroll/pay-runs/"+strconv.FormatInt(created.ID, 10), "", env.payrollTok, http.StatusOK, &loaded)
	input := ledger.PayRunInput{
		PayRunNo:          loaded.PayRunNo,
		PayrollScheduleID: loaded.PayrollScheduleID,
		PayFrequency:      loaded.PayFrequency,
		PeriodStart:       loaded.PeriodStart,
		PeriodEnd:         loaded.PeriodEnd,
		PayDate:           loaded.PayDate,
		BankAccountID:     loaded.BankAccountID,
	}
	for _, item := range loaded.Items {
		line := ledger.PayRunLineInput{ContactID: item.ContactID}
		if item.Hours != "" {
			line.Hours = item.Hours
		}
		if item.RegularPayCents != 0 {
			line.RegularPayCents = item.RegularPayCents
		}
		for _, earning := range item.ManualEarnings {
			if earning.Source == "time_entries" {
				continue
			}
			line.ManualEarnings = append(line.ManualEarnings, ledger.PayrollManualEarningInput{
				Code: earning.Code, Name: earning.Name, CalcKind: earning.CalcKind,
				Hours: earning.Hours, MultiplierBP: earning.MultiplierBP,
				AmountCents: earning.AmountCents, ExpenseAccountID: earning.ExpenseAccountID,
			})
		}
		input.Items = append(input.Items, line)
	}

	runRecordID := payrollRoundTripRecordID(t, env, ledger.CollectionPayRuns,
		"company = {:company} && public_id = {:id}", map[string]any{"company": env.company.Id, "id": created.ID})
	runBefore := snapshotRows(t, env.app, ledger.CollectionPayRuns, "id = {:id}", map[string]any{"id": runRecordID})
	itemsBefore := snapshotRows(t, env.app, ledger.CollectionPayRunItems,
		"pay_run = {:run} ORDER BY public_id", map[string]any{"run": runRecordID})

	env.do(http.MethodPost, base+"/payroll/pay-runs/"+strconv.FormatInt(created.ID, 10)+"/actions/recalculate",
		roundTripJSON(t, input), env.payrollTok, http.StatusOK)

	runAfter := snapshotRows(t, env.app, ledger.CollectionPayRuns, "id = {:id}", map[string]any{"id": runRecordID})
	itemsAfter := snapshotRows(t, env.app, ledger.CollectionPayRunItems,
		"pay_run = {:run} ORDER BY public_id", map[string]any{"run": runRecordID})
	assertDocumentUnchanged(t, "pay run", runBefore, runAfter)
	assertDocumentUnchanged(t, "pay run items", itemsBefore, itemsAfter)
	profile, err := env.app.FindFirstRecordByFilter(ledger.CollectionEmployeePayrollProfiles, "company = {:company} && contact = {:contact}",
		dbx.Params{"company": env.company.Id, "contact": contact.Id})
	if err != nil {
		t.Fatal(err)
	}
	profile.Set("is_active", false)
	if err := env.app.Save(profile); err != nil {
		t.Fatal(err)
	}
	input.BankAccountID = 0
	input.Items[0].ManualEarnings = nil
	env.do(http.MethodPost, base+"/payroll/pay-runs/"+strconv.FormatInt(created.ID, 10)+"/actions/recalculate",
		roundTripJSON(t, input), env.payrollTok, http.StatusOK)
	var reopened ledger.PayRunResult
	env.json(http.MethodGet, base+"/payroll/pay-runs/"+strconv.FormatInt(created.ID, 10), "", env.payrollTok, http.StatusOK, &reopened)
	if reopened.BankAccountID != 0 {
		t.Fatalf("pay run bank account was not cleared: %d", reopened.BankAccountID)
	}
	if len(reopened.Items) != 1 || len(reopened.Items[0].ManualEarnings) != 3 {
		t.Fatalf("omitting manual earnings changed the stored lines: %+v", reopened.Items)
	}
}

// TestPayrollScheduleRoundTripPreservesEveryColumn reopens a stored schedule
// and saves it through the same builder payload the Vue form sends.
func TestPayrollScheduleRoundTripPreservesEveryColumn(t *testing.T) {
	env := newParityEnv(t)
	const base = web.APIPrefix + "/companies/parity-co"
	create := `{"name":"Biweekly","frequency":"biweekly","anchor_period_end_date":"2026-01-02","default_pay_offset_days":5,"is_active":true}`
	var created ledger.PayrollScheduleResult
	env.json(http.MethodPost, base+"/payroll/schedules", create, env.payrollTok, http.StatusCreated, &created)
	var list struct {
		Items []ledger.PayrollScheduleResult `json:"items"`
	}
	env.json(http.MethodGet, base+"/payroll/schedules", "", env.payrollTok, http.StatusOK, &list)
	if len(list.Items) != 1 || list.Items[0].ID != created.ID {
		t.Fatalf("loaded schedules = %+v", list.Items)
	}
	update, err := json.Marshal(map[string]any{
		"id": list.Items[0].ID, "name": list.Items[0].Name, "frequency": list.Items[0].Frequency,
		"anchor_period_end_date":  list.Items[0].AnchorPeriodEndDate,
		"default_pay_offset_days": list.Items[0].DefaultPayOffsetDays, "is_active": list.Items[0].IsActive,
	})
	if err != nil {
		t.Fatal(err)
	}
	before := snapshotRows(t, env.app, ledger.CollectionPayrollSchedules, "public_id = {:id}", map[string]any{"id": created.ID})
	env.do(http.MethodPost, base+"/payroll/schedules", string(update), env.payrollTok, http.StatusOK)
	after := snapshotRows(t, env.app, ledger.CollectionPayrollSchedules, "public_id = {:id}", map[string]any{"id": created.ID})
	assertDocumentUnchanged(t, "payroll schedule", before, after)
}

// TestTimeEntryRoundTripPreservesEveryColumn covers every stored time-entry
// field, including the billable customer/item/rate and class.
func TestTimeEntryRoundTripPreservesEveryColumn(t *testing.T) {
	env := newParityEnv(t)
	contact := env.contact(7001, "Ada Round Trip", map[string]any{"is_employee": true})
	customer := env.contact(7002, "Acme Customer", map[string]any{"is_customer": true})
	item := env.record(ledger.CollectionItems, map[string]any{
		"public_id": 81, "company": env.company.Id, "name": "Consulting", "type": "service", "is_active": true,
	})
	class := env.record("classifications", map[string]any{"public_id": 91, "company": env.company.Id, "name": "Shop", "is_active": true})
	location := env.record("locations", map[string]any{"public_id": 92, "company": env.company.Id, "name": "Plant", "is_active": true})
	const base = web.APIPrefix + "/companies/parity-co"
	create := fmt.Sprintf(`{"contact_id":%d,"date_worked":"2026-03-02","hours":"8.00","pay_code":"regular","description":"Shop floor","billable":true,"customer_id":%d,"item_id":%d,"billable_rate_cents":12500,"class_id":%d,"location_id":%d}`,
		contact.GetInt("public_id"), customer.GetInt("public_id"), item.GetInt("public_id"), class.GetInt("public_id"), location.GetInt("public_id"))
	var created ledger.TimeEntryResult
	env.json(http.MethodPost, base+"/payroll/time-entries", create, env.payrollTok, http.StatusCreated, &created)
	var list struct {
		Items []ledger.TimeEntryResult `json:"items"`
	}
	env.json(http.MethodGet, base+"/payroll/time-entries", "", env.payrollTok, http.StatusOK, &list)
	if len(list.Items) != 1 || list.Items[0].Description != "Shop floor" || list.Items[0].BillableRateCents == nil ||
		*list.Items[0].BillableRateCents != 12500 {
		t.Fatalf("loaded time entry = %+v", list.Items)
	}
	update, err := json.Marshal(map[string]any{
		"id": list.Items[0].ID, "contact_id": list.Items[0].ContactID, "date_worked": list.Items[0].DateWorked,
		"hours": list.Items[0].Hours, "pay_code": list.Items[0].PayCode, "description": list.Items[0].Description,
		"billable": list.Items[0].Billable, "customer_id": list.Items[0].CustomerID, "item_id": list.Items[0].ItemID,
		"billable_rate_cents": list.Items[0].BillableRateCents, "class_id": list.Items[0].ClassID,
		"location_id": list.Items[0].LocationID,
	})
	if err != nil {
		t.Fatal(err)
	}
	before := snapshotRows(t, env.app, ledger.CollectionTimeEntries, "public_id = {:id}", map[string]any{"id": created.ID})
	env.do(http.MethodPost, base+"/payroll/time-entries", string(update), env.payrollTok, http.StatusOK)
	after := snapshotRows(t, env.app, ledger.CollectionTimeEntries, "public_id = {:id}", map[string]any{"id": created.ID})
	assertDocumentUnchanged(t, "time entry", before, after)
}

// TestTimeOffPolicyRoundTripPreservesEveryColumn reopens a stored policy and
// saves every field the Vue policy form sends.
func TestTimeOffPolicyRoundTripPreservesEveryColumn(t *testing.T) {
	env := newParityEnv(t)
	const base = web.APIPrefix + "/companies/parity-co"
	create := `{"name":"Vacation","code":"vacation","category":"vacation","unit":"hours","accrual_method":"per_pay_period","rate_hours":"3.08","rate_bp":0,"annual_cap_hours":"120.00","annual_cap_cents":null,"carryover_max_hours":"40.00","carryover_max_cents":null,"paid":true,"is_default":true,"is_active":true}`
	var created ledger.TimeOffPolicyResult
	env.json(http.MethodPost, base+"/payroll/time-off-policies", create, env.payrollTok, http.StatusCreated, &created)
	var list struct {
		Items []ledger.TimeOffPolicyResult `json:"items"`
	}
	env.json(http.MethodGet, base+"/payroll/time-off-policies", "", env.payrollTok, http.StatusOK, &list)
	if len(list.Items) != 1 {
		t.Fatalf("loaded policies = %+v", list.Items)
	}
	update, err := json.Marshal(map[string]any{
		"id": list.Items[0].ID, "name": list.Items[0].Name, "code": list.Items[0].Code,
		"category": list.Items[0].Category, "unit": list.Items[0].Unit,
		"accrual_method": list.Items[0].AccrualMethod, "rate_hours": list.Items[0].RateHours,
		"rate_bp": list.Items[0].RateBp, "annual_cap_hours": list.Items[0].AnnualCapHours,
		"annual_cap_cents": list.Items[0].AnnualCapCents, "carryover_max_hours": list.Items[0].CarryoverMaxHours,
		"carryover_max_cents": list.Items[0].CarryoverMaxCents, "paid": list.Items[0].Paid,
		"is_default": list.Items[0].IsDefault, "is_active": list.Items[0].IsActive,
	})
	if err != nil {
		t.Fatal(err)
	}
	before := snapshotRows(t, env.app, "time_off_policies", "public_id = {:id}", map[string]any{"id": created.ID})
	env.do(http.MethodPost, base+"/payroll/time-off-policies", string(update), env.payrollTok, http.StatusOK)
	after := snapshotRows(t, env.app, "time_off_policies", "public_id = {:id}", map[string]any{"id": created.ID})
	assertDocumentUnchanged(t, "time-off policy", before, after)
}

// TestTimeOffRequestRoundTripPreservesEveryColumn reopens a pending request and
// saves the same dates, hours and note.
func TestTimeOffRequestRoundTripPreservesEveryColumn(t *testing.T) {
	env := newParityEnv(t)
	contact := env.contact(7001, "Ada Round Trip", map[string]any{"is_employee": true})
	policy := env.record("time_off_policies", map[string]any{
		"public_id": 5, "company": env.company.Id, "name": "Vacation", "code": "vacation",
		"category": "vacation", "unit": "hours", "accrual_method": "manual",
		"rate_hundredths": 0, "is_active": true, "is_default": false, "paid": true,
	})
	const base = web.APIPrefix + "/companies/parity-co"
	create := fmt.Sprintf(`{"contact_id":%d,"time_off_policy_id":%d,"start_date":"2026-04-01","end_date":"2026-04-03","hours_per_day":"8","note":"Family trip"}`,
		contact.GetInt("public_id"), policy.GetInt("public_id"))
	var created ledger.TimeOffRequestResult
	env.json(http.MethodPost, base+"/payroll/time-off-requests", create, env.payrollTok, http.StatusCreated, &created)
	var list struct {
		Items []ledger.TimeOffRequestResult `json:"items"`
	}
	env.json(http.MethodGet, base+"/payroll/time-off-requests", "", env.payrollTok, http.StatusOK, &list)
	if len(list.Items) != 1 || list.Items[0].EmployeeNote != "Family trip" || list.Items[0].TotalHours != "24.00" {
		t.Fatalf("loaded request = %+v", list.Items)
	}
	update, err := json.Marshal(map[string]any{
		"id": list.Items[0].ID, "contact_id": list.Items[0].ContactID,
		"time_off_policy_id": list.Items[0].TimeOffPolicyID, "start_date": list.Items[0].StartDate,
		"end_date": list.Items[0].EndDate, "hours_per_day": list.Items[0].HoursPerDay,
		"note": list.Items[0].EmployeeNote,
	})
	if err != nil {
		t.Fatal(err)
	}
	before := snapshotRows(t, env.app, ledger.CollectionTimeOffRequests, "public_id = {:id}", map[string]any{"id": created.ID})
	env.do(http.MethodPost, base+"/payroll/time-off-requests", string(update), env.payrollTok, http.StatusOK)
	after := snapshotRows(t, env.app, ledger.CollectionTimeOffRequests, "public_id = {:id}", map[string]any{"id": created.ID})
	assertDocumentUnchanged(t, "time-off request", before, after)
}

// TestPayrollSettingsRoundTripPreservesEveryColumn saves the settings screen
// unchanged and compares every company column except the autodate stamp.
func TestPayrollSettingsRoundTripPreservesEveryColumn(t *testing.T) {
	env := newParityEnv(t)
	const path = web.APIPrefix + "/companies/parity-co/payroll-settings"
	var loaded struct {
		StandardAnnualHours          int    `json:"standard_annual_hours"`
		OvertimeWeeklyThresholdHours string `json:"overtime_weekly_threshold_hours"`
		BankedOvertimeLiability      bool   `json:"banked_overtime_liability"`
		PortalTeamCalendar           bool   `json:"portal_team_calendar"`
		PayrollContactName           string `json:"payroll_contact_name"`
		PayrollContactEmail          string `json:"payroll_contact_email"`
		PayrollContactPhone          string `json:"payroll_contact_phone"`
		PayrollWorkLocation          string `json:"payroll_work_location"`
	}
	env.json(http.MethodGet, path, "", env.ownerTok, http.StatusOK, &loaded)
	body := fmt.Sprintf(`{
		"standard_annual_hours": %d,
		"overtime_weekly_threshold_hours": %q,
		"banked_overtime_liability": %t,
		"portal_team_calendar": %t,
		"payroll_contact_name": %q,
		"payroll_contact_email": %q,
		"payroll_contact_phone": %q,
		"payroll_work_location": %q
	}`, 2080, "44.00", true, false, "Pat Payroll", "payroll@example.test", "613-555-0101 ext. 22", "Main plant")
	env.do(http.MethodPut, path, body, env.ownerTok, http.StatusOK)

	// The saved settings are what the Vue form reopens and sends back.
	env.json(http.MethodGet, path, "", env.ownerTok, http.StatusOK, &loaded)
	if loaded.PayrollContactPhone != "613-555-0101 ext. 22" || loaded.OvertimeWeeklyThresholdHours != "44.00" {
		t.Fatalf("loaded settings = %+v", loaded)
	}
	roundTrip := fmt.Sprintf(`{
		"standard_annual_hours": %d,
		"overtime_weekly_threshold_hours": %q,
		"banked_overtime_liability": %t,
		"portal_team_calendar": %t,
		"payroll_contact_name": %q,
		"payroll_contact_email": %q,
		"payroll_contact_phone": %q,
		"payroll_work_location": %q
	}`, loaded.StandardAnnualHours, loaded.OvertimeWeeklyThresholdHours, loaded.BankedOvertimeLiability,
		loaded.PortalTeamCalendar, loaded.PayrollContactName, loaded.PayrollContactEmail,
		loaded.PayrollContactPhone, loaded.PayrollWorkLocation)
	before := snapshotRows(t, env.app, "companies", "id = {:id}", map[string]any{"id": env.company.Id})
	env.do(http.MethodPut, path, roundTrip, env.ownerTok, http.StatusOK)
	after := snapshotRows(t, env.app, "companies", "id = {:id}", map[string]any{"id": env.company.Id})
	assertDocumentUnchanged(t, "payroll settings", before, after)
}
