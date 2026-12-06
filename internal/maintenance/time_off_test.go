package maintenance

import (
	"context"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/payroll"
)

func TestTimeOffEnrollmentRolloverAndAnniversary(t *testing.T) {
	app := maintenanceApp(t)
	makeForeignCompany(t, app, "time-off")
	company, err := app.FindFirstRecordByData("companies", "slug", "time-off")
	if err != nil {
		t.Fatal(err)
	}
	insert := func(collection string, fields map[string]any) *core.Record {
		t.Helper()
		col, err := app.FindCollectionByNameOrId(collection)
		if err != nil {
			t.Fatal(err)
		}
		rec := core.NewRecord(col)
		rec.Set("company", company.Id)
		for key, value := range fields {
			rec.Set(key, value)
		}
		if err := app.Save(rec); err != nil {
			t.Fatalf("create %s: %v", collection, err)
		}
		return rec
	}
	contact := insert("contacts", map[string]any{
		"public_id": 3, "display_name": "Example employee", "is_employee": true, "is_active": true,
	})
	profile := insert("employee_payroll_profiles", map[string]any{
		"public_id": 3, "contact": contact.Id, "province": "ON", "pay_frequency": "biweekly",
		"pay_type": "hourly", "hire_date": "2024-02-29", "is_active": true,
	})
	type scenario struct {
		code, method, unit                   string
		last, override, cap                  string
		carryHours, carryCents               string
		opening, rate, amount, accrued, used int
	}
	for index, c := range []scenario{
		{code: "sick", method: "beginning_of_year", unit: "hours", last: "2025-01-01",
			override: "150", cap: "100", carryHours: "50", rate: 200, amount: 350, accrued: 150, used: 30},
		{code: "personal", method: "beginning_of_year", unit: "hours",
			carryHours: "0", opening: 75, rate: 200, amount: 75, accrued: 3, used: 1},
		{code: "vacation", method: "per_pay_period", unit: "dollars", last: "2025-01-01",
			carryCents: "0", amount: 1100, accrued: 100, used: 50},
		{code: "anniversary", method: "anniversary", unit: "hours", rate: 830},
		{code: "manual", method: "manual", unit: "hours", rate: 900},
	} {
		policy := insert("time_off_policies", map[string]any{
			"public_id": index + 1, "code": c.code, "name": c.code, "unit": c.unit, "accrual_method": c.method, "is_active": true,
			"rate_hundredths": c.rate, "annual_cap_hundredths": c.cap,
			"carryover_max_hundredths": c.carryHours, "carryover_max_cents": c.carryCents,
		})
		insert("employee_time_off_policies", map[string]any{
			"profile": profile.Id, "policy": policy.Id, "is_active": true, "last_accrued_on": c.last,
			"opening_balance_hundredths": c.opening, "rate_override_hundredths": c.override,
		})
		unit := "hundredths"
		if c.unit == "dollars" {
			unit = "cents"
		}
		insert("employee_accrual_balances", map[string]any{
			"profile": profile.Id, "code": c.code, "name": c.code, "balance_" + unit: c.amount,
			"accrued_ytd_" + unit: c.accrued, "used_ytd_" + unit: c.used,
		})
	}
	run := func(at time.Time, want int) {
		t.Helper()
		got, err := payroll.AdvanceTimeOff(context.Background(), app, company, at)
		if err != nil || got != want {
			t.Fatalf("advance at %s = %d, %v; want %d", at, got, err, want)
		}
	}
	check := func(code, unit string, balance, accrued, used int) {
		t.Helper()
		record, err := app.FindFirstRecordByData("employee_accrual_balances", "code", code)
		if err != nil {
			t.Fatal(err)
		}
		if record.GetInt("balance_"+unit) != balance || record.GetInt("accrued_ytd_"+unit) != accrued || record.GetInt("used_ytd_"+unit) != used {
			t.Fatalf("%s amounts = %d, %d, %d, want %d, %d, %d", code, record.GetInt("balance_"+unit),
				record.GetInt("accrued_ytd_"+unit), record.GetInt("used_ytd_"+unit), balance, accrued, used)
		}
	}
	boundary := time.Date(2026, 1, 1, 5, 1, 0, 0, time.UTC)
	run(boundary, 3)
	run(boundary, 0)
	check("sick", "hundredths", 150, 100, 0)
	check("personal", "hundredths", 75, 3, 1)
	check("vacation", "cents", 0, 0, 0)
	anniversary := time.Date(2026, 3, 1, 5, 1, 0, 0, time.UTC)
	run(anniversary.Add(-time.Hour), 0)
	run(anniversary, 1)
	check("anniversary", "hundredths", 830, 830, 0)
	check("manual", "hundredths", 0, 0, 0)
}
