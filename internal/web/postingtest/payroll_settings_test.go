package postingtest

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"ganigeorgiev.com/pocketbase/pocketbase/apis"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/companies"
	"github.com/compdani/lineledger/internal/ledger"
	"github.com/compdani/lineledger/internal/web"
)

func TestPayrollSettingsGateSaveReloadAndPullEffect(t *testing.T) {
	env := newBankRecTestEnv(t)
	router, err := apis.NewRouter(env.app)
	if err != nil {
		t.Fatal(err)
	}
	web.RegisterCompanyRoutes(router, env.policy, companies.New(env.app, env.policy))
	web.RegisterPayrollRoutes(router, env.policy, env.service)
	mux, err := router.BuildMux()
	if err != nil {
		t.Fatal(err)
	}
	_, adminToken := env.createStaffMember(env.company, "Admin Ann", "ann@example.test", auth.RoleAdmin, nil)
	_, settingsToken := env.createStaffMember(env.company, "Settings Sam", "sam@example.test", auth.RoleCustom, []string{"settings"})
	_, customersToken := env.createStaffMember(env.company, "Customer Cal", "cal@example.test", auth.RoleCustom, []string{"customers"})
	env.company.Set("portal_team_calendar", true)
	if err := env.app.Save(env.company); err != nil {
		t.Fatal(err)
	}

	const path = "/api/lineledger/companies/juniper-co/payroll-settings"
	payrollDo(t, mux, http.MethodGet, path, "", "", http.StatusUnauthorized, nil)
	payrollDo(t, mux, http.MethodGet, path, "", customersToken, http.StatusForbidden, nil)
	payrollDo(t, mux, http.MethodPut, path, `{"standard_annual_hours":2000}`, customersToken, http.StatusForbidden, nil)
	got := payrollDo(t, mux, http.MethodGet, path, "", settingsToken, http.StatusOK, nil)
	var initial map[string]any
	payrollJSON(t, got, &initial)
	if initial["standard_annual_hours"].(float64) != 2080 || initial["portal_team_calendar"] != true ||
		initial["overtime_weekly_threshold_hours"] != "" {
		t.Fatalf("initial payroll settings = %+v", initial)
	}

	// An admin and a custom Settings-only member both hold Laravel's page gate.
	body := `{"standard_annual_hours":2000,"overtime_weekly_threshold_hours":"44","banked_overtime_liability":true,"portal_team_calendar":false,` +
		`"payroll_contact_name":"Pat Payroll","payroll_contact_email":"pay@example.test","payroll_contact_phone":"613-555-0101","payroll_work_location":"Main St"}`
	payrollDo(t, mux, http.MethodPut, path, body, adminToken, http.StatusOK, nil)
	saved := payrollDo(t, mux, http.MethodPut, path, body, settingsToken, http.StatusOK, nil)
	var settings map[string]any
	payrollJSON(t, saved, &settings)
	if settings["standard_annual_hours"].(float64) != 2000 || settings["overtime_weekly_threshold_hours"] != "44.00" ||
		settings["banked_overtime_liability"] != true || settings["portal_team_calendar"] != false ||
		settings["payroll_contact_name"] != "Pat Payroll" || settings["payroll_contact_email"] != "pay@example.test" ||
		settings["payroll_contact_phone"] != "613-555-0101" || settings["payroll_work_location"] != "Main St" {
		t.Fatalf("saved payroll settings = %+v", settings)
	}
	reloaded := payrollDo(t, mux, http.MethodGet, path, "", settingsToken, http.StatusOK, nil)
	var again map[string]any
	payrollJSON(t, reloaded, &again)
	for key, value := range settings {
		if key == "updated" {
			continue
		}
		if again[key] != value {
			t.Fatalf("reloaded %s = %#v, want %#v", key, again[key], value)
		}
	}
	payrollDo(t, mux, http.MethodPut, path, `{"standard_annual_hours":0}`, adminToken, http.StatusUnprocessableEntity, nil)
	payrollDo(t, mux, http.MethodPut, path, `{"overtime_weekly_threshold_hours":"169"}`, adminToken, http.StatusUnprocessableEntity, nil)
	payrollDo(t, mux, http.MethodPut, path, `{"payroll_contact_email":"not-an-address"}`, adminToken, http.StatusUnprocessableEntity, nil)

	// Save -> reload -> the pull uses the saved weekly threshold.
	ctx := context.Background()
	employee, err := env.service.SaveContact(ctx, env.actor, env.company.Id,
		ledger.ContactInput{DisplayName: "Threshold Tess", IsEmployee: true, Active: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := env.service.SaveEmployeePayrollProfile(ctx, env.actor, env.company.Id, ledger.EmployeePayrollProfileInput{
		ContactID: employee.ID, PayFrequency: "biweekly", PayType: "hourly", RateCents: 3000, Active: true,
	}); err != nil {
		t.Fatal(err)
	}
	for _, date := range []string{"2025-06-02", "2025-06-03", "2025-06-04", "2025-06-05", "2025-06-06"} {
		if _, err := env.service.SaveTimeEntry(ctx, env.actor, env.company.Id, ledger.TimeEntryInput{
			ContactID: employee.ID, DateWorked: date, Hours: "10",
		}); err != nil {
			t.Fatal(err)
		}
	}
	run, err := env.service.CreateAndCalculatePayRun(ctx, env.actor, env.company.Id, ledger.PayRunInput{
		PayFrequency: "biweekly", PeriodStart: "2025-06-01", PeriodEnd: "2025-06-14", PayDate: "2025-06-20",
		Items: []ledger.PayRunLineInput{{ContactID: employee.ID}},
	})
	if err != nil {
		t.Fatal(err)
	}
	summary, err := env.service.PullTimeEntriesIntoPayRun(ctx, env.actor, env.company.Id, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if summary.ByCode["regular"] != 44 || summary.ByCode["overtime"] != 6 {
		t.Fatalf("saved threshold not used by pull: %+v", summary)
	}

	// Clearing the threshold disables the automatic split.
	payrollDo(t, mux, http.MethodPut, path, `{"overtime_weekly_threshold_hours":""}`, adminToken, http.StatusOK, nil)
	for _, date := range []string{"2025-06-16", "2025-06-17", "2025-06-18", "2025-06-19", "2025-06-20"} {
		if _, err := env.service.SaveTimeEntry(ctx, env.actor, env.company.Id, ledger.TimeEntryInput{
			ContactID: employee.ID, DateWorked: date, Hours: "10",
		}); err != nil {
			t.Fatal(err)
		}
	}
	run2, err := env.service.CreateAndCalculatePayRun(ctx, env.actor, env.company.Id, ledger.PayRunInput{
		PayFrequency: "biweekly", PeriodStart: "2025-06-15", PeriodEnd: "2025-06-28", PayDate: "2025-07-04",
		Items: []ledger.PayRunLineInput{{ContactID: employee.ID}},
	})
	if err != nil {
		t.Fatal(err)
	}
	cleared, err := env.service.PullTimeEntriesIntoPayRun(ctx, env.actor, env.company.Id, run2.ID)
	if err != nil {
		t.Fatal(err)
	}
	if cleared.Entries != 5 || cleared.ByCode["regular"] != 50 || cleared.ByCode["overtime"] != 0 {
		t.Fatalf("cleared threshold still split hours: %+v", cleared)
	}
}

func TestPayrollSettingsRouteNeverLeaksValidationShape(t *testing.T) {
	env := newBankRecTestEnv(t)
	router, _ := apis.NewRouter(env.app)
	web.RegisterCompanyRoutes(router, env.policy, companies.New(env.app, env.policy))
	mux, _ := router.BuildMux()
	body := `{"standard_annual_hours":1}`
	res := payrollDo(t, mux, http.MethodPut, "/api/lineledger/companies/juniper-co/payroll-settings", body, "", http.StatusUnauthorized, nil)
	var payload map[string]any
	if err := json.Unmarshal(res.Body.Bytes(), &payload); err == nil && payload["errors"] != nil {
		t.Fatalf("unauthenticated response leaked validation shape: %s", res.Body.String())
	}
}
