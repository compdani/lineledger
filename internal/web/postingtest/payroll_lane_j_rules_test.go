package postingtest

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/compdani/lineledger/internal/ledger"
	"github.com/compdani/lineledger/internal/web"
)

func TestPayrollProfileAcceptsCommissionAndFullVacationRate(t *testing.T) {
	env := newParityEnv(t)
	contact := env.contact(7001, "Commission Only", map[string]any{"is_employee": true})
	const path = web.APIPrefix + "/companies/parity-co/payroll/profiles"
	body := fmt.Sprintf(`{"contact_id":%d,"pay_frequency":"biweekly","pay_type":"commission","rate_cents":0,
		"annual_salary_cents":null,"hourly_rate_cents":null,"vacation_rate_bps":10000,"active":true,"accrue_vacation":false}`,
		contact.GetInt("public_id"))
	env.do(http.MethodPost, path, body, env.payrollTok, http.StatusOK)

	tooHigh := strings.Replace(body, `"vacation_rate_bps":10000`, `"vacation_rate_bps":10001`, 1)
	env.do(http.MethodPost, path, tooHigh, env.payrollTok, http.StatusBadRequest)

	var detail struct {
		PayType         string `json:"pay_type"`
		VacationRateBps int    `json:"vacation_rate_bps"`
		AnnualSalary    int64  `json:"annual_salary_cents"`
		HourlyRate      int64  `json:"hourly_rate_cents"`
	}
	env.json(http.MethodGet, fmt.Sprintf("%s/%d", path, contact.GetInt("public_id")), "", env.payrollTok, http.StatusOK, &detail)
	if detail.PayType != "commission" || detail.VacationRateBps != 10000 || detail.AnnualSalary != 0 || detail.HourlyRate != 0 {
		t.Fatalf("stored commission profile = %+v", detail)
	}
}

func TestTimeOffRequestHoursMustBeBetweenQuarterAndTwentyFour(t *testing.T) {
	env := newParityEnv(t)
	contact := env.contact(7001, "Leave Taker", map[string]any{"is_employee": true})
	policy := env.record("time_off_policies", map[string]any{
		"public_id": 5, "company": env.company.Id, "name": "Vacation", "code": "vacation",
		"category": "vacation", "unit": "hours", "accrual_method": "manual",
		"rate_hundredths": 0, "is_active": true, "is_default": false, "paid": true,
	})
	const path = web.APIPrefix + "/companies/parity-co/payroll/time-off-requests"
	makeBody := func(hours string) string {
		return fmt.Sprintf(`{"contact_id":%d,"time_off_policy_id":%d,"start_date":"2026-04-01","end_date":"2026-04-01","hours_per_day":%q,"note":""}`,
			contact.GetInt("public_id"), policy.GetInt("public_id"), hours)
	}
	env.do(http.MethodPost, path, makeBody("0.24"), env.payrollTok, http.StatusBadRequest)
	count, err := env.app.CountRecords(ledger.CollectionTimeOffRequests, dbx.HashExp{"company": env.company.Id})
	if err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("rejected request left %d rows", count)
	}
	env.do(http.MethodPost, path, makeBody("0.25"), env.payrollTok, http.StatusCreated)
	env.do(http.MethodPost, path, makeBody("24"), env.payrollTok, http.StatusCreated)
}

func TestPayrollContactPhoneUsesTheLaravelTenDigitRule(t *testing.T) {
	env := newParityEnv(t)
	const path = web.APIPrefix + "/companies/parity-co/payroll-settings"
	body := `{"standard_annual_hours":2080,"overtime_weekly_threshold_hours":"","banked_overtime_liability":false,
		"portal_team_calendar":true,"payroll_contact_name":"","payroll_contact_email":"","payroll_contact_phone":%q,"payroll_work_location":""}`
	env.do(http.MethodPut, path, fmt.Sprintf(body, "12345"), env.ownerTok, http.StatusUnprocessableEntity)
	env.do(http.MethodPut, path, fmt.Sprintf(body, "613-555-0101 ext. 22"), env.ownerTok, http.StatusOK)
	env.do(http.MethodPut, path, fmt.Sprintf(body, "+1 (613) 555-0101"), env.ownerTok, http.StatusOK)
}

func TestPayrollPickerCreatesDuplicateDocumentContactsAndRecurringTemplateDropsTheName(t *testing.T) {
	env := newParityEnv(t)
	const base = web.APIPrefix + "/companies/parity-co"
	body := fmt.Sprintf(`{"contact_id":0,"new_contact_name":"Repeat Vendor","bill_date":"2026-05-01","due_date":"2026-05-01","lines":[{"account_id":%d,"description":"Supply","quantity":"1","unit_price_cents":1000}]}`,
		env.expense.GetInt("public_id"))
	env.do(http.MethodPost, base+"/bills", body, env.vendorsTok, http.StatusCreated)
	env.do(http.MethodPost, base+"/bills", body, env.vendorsTok, http.StatusCreated)
	count, err := env.app.CountRecords(ledger.CollectionContacts, dbx.HashExp{"company": env.company.Id, "display_name": "Repeat Vendor"})
	if err != nil {
		t.Fatal(err)
	}
	if count != 2 {
		t.Fatalf("same typed vendor name created %d contacts", count)
	}

	rows := observedRouteAudits(t, env.app, env.company.Id, "contact.created")
	if len(rows) != 2 {
		t.Fatalf("document contact creations = %d", len(rows))
	}
	for _, row := range rows {
		attributes := row.payload(t).Attributes
		if attributes["display_name"] != "Repeat Vendor" || attributes["is_vendor"] != true || attributes["company_id"] != env.company.Id {
			t.Fatalf("document contact attributes = %+v", attributes)
		}
	}

	recurring := fmt.Sprintf(`{"contact_id":0,"new_contact_name":"Recurring Customer","name":"Monthly","memo":"","automation_mode":"draft","frequency":"monthly","day_anchor":"day_of_month","day_of_month":1,"start_date":"2026-05-01","end_type":"never","end_date":"","max_occurrences":0,"lines":[{"account_id":%d,"description":"Work","quantity":"1","unit_price_cents":1000}]}`,
		env.income.GetInt("public_id"))
	env.do(http.MethodPost, base+"/recurring-documents/invoice", recurring, env.customersTok, http.StatusCreated)
	row, err := env.app.FindFirstRecordByFilter("recurring_documents", "company = {:company}",
		dbx.Params{"company": env.company.Id})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(row.GetString("template"), "new_contact_name") || strings.Contains(row.GetString("template"), "Recurring Customer") {
		t.Fatalf("recurring template kept the typed name: %s", row.GetString("template"))
	}
}

func TestPayrollPickerRejectsAnOverlongTypedName(t *testing.T) {
	env := newParityEnv(t)
	const path = web.APIPrefix + "/companies/parity-co/bills"
	name := strings.Repeat("x", 256)
	body := fmt.Sprintf(`{"contact_id":0,"new_contact_name":%q,"bill_date":"2026-05-01","due_date":"2026-05-01","lines":[{"account_id":%d,"description":"Supply","quantity":"1","unit_price_cents":1000}]}`,
		name, env.expense.GetInt("public_id"))
	env.do(http.MethodPost, path, body, env.vendorsTok, http.StatusBadRequest)
	count, err := env.app.CountRecords(ledger.CollectionContacts, dbx.HashExp{"company": env.company.Id, "display_name": name})
	if err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("overlong name left %d contacts", count)
	}
}

func TestPayrollLaneRoutesRespectTheModuleSwitch(t *testing.T) {
	env := newParityEnv(t)
	env.company.Set("features_payroll", false)
	if err := env.app.Save(env.company); err != nil {
		t.Fatal(err)
	}
	const base = web.APIPrefix + "/companies/parity-co/payroll"
	for _, path := range []string{"/profile-options", "/pay-run-earning-types", "/profiles"} {
		env.do(http.MethodGet, base+path, "", env.payrollTok, http.StatusNotFound)
	}
	env.do(http.MethodGet, base+"/time-off-policies", "", env.payrollTok, http.StatusNotFound)
}
