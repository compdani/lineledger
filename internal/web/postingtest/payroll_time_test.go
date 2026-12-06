package postingtest

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"ganigeorgiev.com/pocketbase/pocketbase/apis"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/editlock"
	"github.com/compdani/lineledger/internal/ledger"
	"github.com/compdani/lineledger/internal/web"
)

func newPayrollTimeRouteEnv(t *testing.T) (*bankRecTestEnv, http.Handler) {
	t.Helper()
	env := newBankRecTestEnv(t)
	router, err := apis.NewRouter(env.app)
	if err != nil {
		t.Fatal(err)
	}
	service := ledger.NewService(env.app, env.policy)
	web.RegisterPayrollRoutes(router, env.policy, service)
	editlock.Mount(router, editlock.New(env.policy, nil))
	mux, err := router.BuildMux()
	if err != nil {
		t.Fatal(err)
	}
	return env, mux
}

func payrollDo(t *testing.T, mux http.Handler, method, path, body, token string, want int, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for key, value := range headers {
		req.Header.Set(key, value)
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != want {
		t.Fatalf("%s %s: status=%d want %d; body=%s", method, path, rec.Code, want, rec.Body.String())
	}
	return rec
}

func payrollJSON(t *testing.T, rec *httptest.ResponseRecorder, target any) {
	t.Helper()
	if err := json.Unmarshal(rec.Body.Bytes(), target); err != nil {
		t.Fatalf("decode %s: %v", rec.Body.String(), err)
	}
}

func TestPayrollTimeRoutesSectionsCrossCompanyAndLifecycle(t *testing.T) {
	env, mux := newPayrollTimeRouteEnv(t)
	ctx := context.Background()
	employee, err := env.service.SaveContact(ctx, env.actor, env.company.Id,
		ledger.ContactInput{DisplayName: "Route Rita", IsEmployee: true, Active: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := env.service.SaveEmployeePayrollProfile(ctx, env.actor, env.company.Id, ledger.EmployeePayrollProfileInput{
		ContactID: employee.ID, PayFrequency: "biweekly", PayType: "hourly", RateCents: 3000, Active: true,
	}); err != nil {
		t.Fatal(err)
	}
	_, payrollToken := env.createStaffMember(env.company, "Payroll Pat", "pat@example.test", auth.RoleCustom, []string{"payroll"})
	_, salesToken := env.createStaffMember(env.company, "Sales Sal", "sal@example.test", auth.RoleCustom, []string{"customers"})

	// Unauthenticated and wrong-section requests never reach the ledger.
	payrollDo(t, mux, http.MethodGet, "/api/lineledger/companies/juniper-co/payroll/schedules", "", "", http.StatusUnauthorized, nil)
	payrollDo(t, mux, http.MethodGet, "/api/lineledger/companies/juniper-co/payroll/schedules", "", salesToken, http.StatusForbidden, nil)
	payrollDo(t, mux, http.MethodGet, "/api/lineledger/companies/juniper-co/payroll/schedules", "", payrollToken, http.StatusOK, nil)

	// Pay schedule create/reload/update.
	scheduleBody := `{"name":"Biweekly","frequency":"biweekly","anchor_period_end_date":"2025-01-10","default_pay_offset_days":5,"is_active":true}`
	created := payrollDo(t, mux, http.MethodPost, "/api/lineledger/companies/juniper-co/payroll/schedules", scheduleBody, payrollToken, http.StatusCreated, nil)
	var schedule map[string]any
	payrollJSON(t, created, &schedule)
	scheduleID := int64(schedule["id"].(float64))
	if scheduleID == 0 || schedule["periods_per_year"].(float64) != 26 {
		t.Fatalf("created schedule = %+v", schedule)
	}
	payrollDo(t, mux, http.MethodGet, "/api/lineledger/companies/juniper-co/payroll/schedules/999999/next-period", "", payrollToken, http.StatusNotFound, nil)
	nextPeriod := payrollDo(t, mux, http.MethodGet, "/api/lineledger/companies/juniper-co/payroll/schedules/"+itoa(scheduleID)+"/next-period", "", payrollToken, http.StatusOK, nil)
	var period map[string]string
	payrollJSON(t, nextPeriod, &period)
	if period["period_end"] == "" || period["pay_date"] == "" {
		t.Fatalf("next period = %+v", period)
	}

	// A foreign public id is a 404, not a cross-tenant write.
	payrollDo(t, mux, http.MethodPost, "/api/lineledger/companies/juniper-co/payroll/schedules",
		`{"id":999999,"name":"Hijack","frequency":"weekly","anchor_period_end_date":"2025-01-01","default_pay_offset_days":0,"is_active":true}`,
		payrollToken, http.StatusNotFound, nil)

	// A second payroll member holds the schedule lease; an untokened update is
	// 423 and the token holder can still save.
	lease := payrollDo(t, mux, http.MethodPost, "/api/lineledger/companies/juniper-co/edit-locks",
		`{"resource":"payroll_schedules","record_id":"`+payrollScheduleRecordID(t, env, scheduleID)+`"}`,
		payrollToken, http.StatusOK, nil)
	var leaseBody map[string]any
	payrollJSON(t, lease, &leaseBody)
	token, _ := leaseBody["token"].(string)
	version, _ := leaseBody["version"].(string)
	if token == "" {
		t.Fatalf("lease = %+v", leaseBody)
	}
	updateBody := `{"id":` + itoa(scheduleID) + `,"name":"Biweekly 2","frequency":"biweekly","anchor_period_end_date":"2025-01-10","default_pay_offset_days":5,"is_active":true}`
	payrollDo(t, mux, http.MethodPost, "/api/lineledger/companies/juniper-co/payroll/schedules", updateBody, env.ownerTok, http.StatusLocked, nil)
	payrollDo(t, mux, http.MethodPost, "/api/lineledger/companies/juniper-co/payroll/schedules", updateBody, env.ownerTok, http.StatusOK,
		map[string]string{"X-Edit-Lock-Token": token, "X-Edit-Lock-Version": version})

	// Time entry create/reload/approve.
	entryBody := `{"contact_id":` + itoa(employee.ID) + `,"date_worked":"2025-06-02","hours":"8","pay_code":"regular","description":"Route work","billable":true,"customer_id":0,"billable_rate_cents":12500}`
	entryRec := payrollDo(t, mux, http.MethodPost, "/api/lineledger/companies/juniper-co/payroll/time-entries", entryBody, payrollToken, http.StatusCreated, nil)
	var entry map[string]any
	payrollJSON(t, entryRec, &entry)
	if entry["hours"] != "8.00" || entry["billable_rate_cents"].(float64) != 12500 {
		t.Fatalf("created entry = %+v", entry)
	}
	payrollDo(t, mux, http.MethodGet, "/api/lineledger/companies/juniper-co/payroll/time-entry-pay-codes", "", payrollToken, http.StatusOK, nil)
	payrollDo(t, mux, http.MethodGet, "/api/lineledger/companies/juniper-co/payroll/time-entry-options", "", payrollToken, http.StatusOK, nil)
	payrollDo(t, mux, http.MethodPost, "/api/lineledger/companies/juniper-co/payroll/time-entries/status",
		`{"ids":[`+itoa(int64(entry["id"].(float64)))+`],"status":"approved"}`, payrollToken, http.StatusOK, nil)

	// Policy and request lifecycle.
	policyRec := payrollDo(t, mux, http.MethodPost, "/api/lineledger/companies/juniper-co/payroll/time-off-policies",
		`{"name":"Vacation","code":"vacation_hours","category":"vacation","unit":"hours","accrual_method":"manual","rate_hours":"0","rate_bp":0,"annual_cap_hours":null,"annual_cap_cents":null,"carryover_max_hours":null,"carryover_max_cents":null,"paid":true,"is_default":false,"is_active":true}`,
		payrollToken, http.StatusCreated, nil)
	var policy map[string]any
	payrollJSON(t, policyRec, &policy)
	requestRec := payrollDo(t, mux, http.MethodPost, "/api/lineledger/companies/juniper-co/payroll/time-off-requests",
		`{"contact_id":`+itoa(employee.ID)+`,"time_off_policy_id":`+itoa(int64(policy["id"].(float64)))+`,"start_date":"2025-06-09","end_date":"2025-06-10","hours_per_day":"8","note":"Routes"}`,
		payrollToken, http.StatusCreated, nil)
	var request map[string]any
	payrollJSON(t, requestRec, &request)
	requestID := int64(request["id"].(float64))
	if request["total_hours"] != "16.00" {
		t.Fatalf("request = %+v", request)
	}
	payrollDo(t, mux, http.MethodGet, "/api/lineledger/companies/juniper-co/payroll/time-off-requests/projection?contact="+itoa(employee.ID)+"&policy="+itoa(int64(policy["id"].(float64))), "", payrollToken, http.StatusOK, nil)
	payrollDo(t, mux, http.MethodPost, "/api/lineledger/companies/juniper-co/payroll/time-off-requests/"+itoa(requestID)+"/actions/approve",
		`{"note":"OK","generate_entries":true}`, payrollToken, http.StatusOK, nil)
	listed := payrollDo(t, mux, http.MethodGet, "/api/lineledger/companies/juniper-co/payroll/time-off-requests?status=approved", "", payrollToken, http.StatusOK, nil)
	var listedBody struct {
		Items []map[string]any `json:"items"`
	}
	payrollJSON(t, listed, &listedBody)
	if len(listedBody.Items) != 1 || listedBody.Items[0]["status"] != "approved" {
		t.Fatalf("listed requests = %+v", listedBody)
	}
	payrollDo(t, mux, http.MethodPost, "/api/lineledger/companies/juniper-co/payroll/time-off-requests/"+itoa(requestID)+"/actions/cancel",
		`{"note":"changed"}`, payrollToken, http.StatusOK, nil)

	// Pulling the stand-alone entry into a run is mounted on the existing run
	// action route.
	run, err := env.service.CreateAndCalculatePayRun(ctx, env.actor, env.company.Id, ledger.PayRunInput{
		PayrollScheduleID: scheduleID, PayFrequency: "biweekly",
		PeriodStart: "2025-06-01", PeriodEnd: "2025-06-14", PayDate: "2025-06-20",
		Items: []ledger.PayRunLineInput{{ContactID: employee.ID}},
	})
	if err != nil {
		t.Fatal(err)
	}
	pull := payrollDo(t, mux, http.MethodPost, "/api/lineledger/companies/juniper-co/payroll/pay-runs/"+itoa(run.ID)+"/actions/pull-time-entries",
		"", payrollToken, http.StatusOK, nil)
	var pullBody map[string]any
	payrollJSON(t, pull, &pullBody)
	if pullBody["entries"].(float64) != 1 {
		t.Fatalf("pull summary = %+v", pullBody)
	}
}

func payrollScheduleRecordID(t *testing.T, env *bankRecTestEnv, publicID int64) string {
	t.Helper()
	rec, err := env.app.FindFirstRecordByFilter(ledger.CollectionPayrollSchedules,
		"company = {:company} && public_id = {:id}", mapParams(env.company.Id, publicID))
	if err != nil {
		t.Fatal(err)
	}
	return rec.Id
}

func mapParams(companyID string, publicID int64) map[string]any {
	return map[string]any{"company": companyID, "id": publicID}
}

func itoa(value int64) string {
	return strconv.FormatInt(value, 10)
}
