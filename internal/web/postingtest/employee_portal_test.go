package postingtest

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"

	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/editlock"
	"github.com/compdani/lineledger/internal/jobs"
	"github.com/compdani/lineledger/internal/ledger"
	"github.com/compdani/lineledger/internal/web"
)

type employeePortalEnv struct {
	*portalTestEnv
	company      *core.Record
	otherCompany *core.Record
	alice        *core.Record
	bob          *core.Record
	carol        *core.Record
	aliceProfile *core.Record
	aliceToken   string
	bobToken     string
	carolToken   string
}

func newEmployeePortalEnv(t *testing.T) *employeePortalEnv {
	t.Helper()
	env := newPortalTestEnv(t)
	company := saveJournalRouteRecord(t, env.app, "companies", map[string]any{
		"name": "Portal Co", "slug": "portal-co", "active": true,
		"currency_code": "USD", "timezone": "UTC", "fiscal_year_start_month": 1,
		"setup_completed_at": time.Now().UTC(), "portal_team_calendar": true,
		"lock_date": "2026-01-31",
	})
	saveJournalRouteRecord(t, env.app, "company_members", map[string]any{
		"company": company.Id, "user": env.staff.Id, "role": string(auth.RoleOwner), "active": true,
	})
	otherCompany := saveJournalRouteRecord(t, env.app, "companies", map[string]any{
		"name": "Other Co", "slug": "other-co", "active": true,
		"currency_code": "USD", "timezone": "UTC", "fiscal_year_start_month": 1,
		"setup_completed_at": time.Now().UTC(),
	})
	saveJournalRouteRecord(t, env.app, "company_members", map[string]any{
		"company": otherCompany.Id, "user": env.staff.Id, "role": string(auth.RoleOwner), "active": true,
	})

	alice := saveJournalRouteRecord(t, env.app, "contacts", map[string]any{
		"company": company.Id, "public_id": 601, "display_name": "Alice Employee",
		"email": "alice@emp.test", "is_employee": true, "is_active": true,
		"billing_line1": "1 Old Street", "billing_city": "Austin", "billing_region": "TX",
	})
	bob := saveJournalRouteRecord(t, env.app, "contacts", map[string]any{
		"company": company.Id, "public_id": 602, "display_name": "Bob Employee",
		"email": "bob@emp.test", "is_employee": true, "is_active": true,
	})
	saveJournalRouteRecord(t, env.app, "contacts", map[string]any{
		"company": company.Id, "public_id": 620, "display_name": "Acme Customer",
		"email": "customer@acme.test", "is_customer": true, "is_active": true,
	})
	carol := saveJournalRouteRecord(t, env.app, "contacts", map[string]any{
		"company": otherCompany.Id, "public_id": 603, "display_name": "Carol Other",
		"email": "carol@other.test", "is_employee": true, "is_active": true,
	})
	aliceProfile := saveJournalRouteRecord(t, env.app, "employee_payroll_profiles", map[string]any{
		"company": company.Id, "contact": alice.Id, "public_id": 7601,
		"pay_frequency": "biweekly", "pay_type": "salary", "rate_cents": 300000,
		"vacation_rate_bps": 400, "employee_id": "E-601", "job_title": "Machinist",
		"tax_id_encrypted": "TAX-ID-SECRET-DO-NOT-LEAK", "is_active": true,
	})
	saveJournalRouteRecord(t, env.app, "employee_payroll_profiles", map[string]any{
		"company": company.Id, "contact": bob.Id, "public_id": 7602,
		"pay_frequency": "biweekly", "pay_type": "salary", "rate_cents": 300000,
		"vacation_rate_bps": 400, "employee_id": "E-602", "is_active": true,
	})
	saveJournalRouteRecord(t, env.app, "employee_payroll_profiles", map[string]any{
		"company": otherCompany.Id, "contact": carol.Id, "public_id": 7603,
		"pay_frequency": "biweekly", "pay_type": "salary", "rate_cents": 300000,
		"vacation_rate_bps": 400, "is_active": true,
	})

	previous := saveJournalRouteRecord(t, env.app, "pay_runs", map[string]any{
		"company": company.Id, "public_id": 7701, "pay_run_no": "PR-ALICE-OLD",
		"pay_frequency": "biweekly", "period_start": "2026-03-01", "period_end": "2026-03-14",
		"pay_date": "2026-03-20", "status": "posted",
	})
	current := saveJournalRouteRecord(t, env.app, "pay_runs", map[string]any{
		"company": company.Id, "public_id": 7702, "pay_run_no": "PR-ALICE",
		"pay_frequency": "biweekly", "period_start": "2026-06-01", "period_end": "2026-06-14",
		"pay_date": "2026-06-20", "status": "posted",
	})
	bobRun := saveJournalRouteRecord(t, env.app, "pay_runs", map[string]any{
		"company": company.Id, "public_id": 7703, "pay_run_no": "PR-BOB",
		"pay_frequency": "biweekly", "period_start": "2026-06-15", "period_end": "2026-06-28",
		"pay_date": "2026-07-04", "status": "posted",
	})
	draft := saveJournalRouteRecord(t, env.app, "pay_runs", map[string]any{
		"company": company.Id, "public_id": 7704, "pay_run_no": "PR-DRAFT",
		"pay_frequency": "biweekly", "period_start": "2026-08-01", "period_end": "2026-08-14",
		"pay_date": "2026-08-20", "status": "draft",
	})
	voided := saveJournalRouteRecord(t, env.app, "pay_runs", map[string]any{
		"company": company.Id, "public_id": 7705, "pay_run_no": "PR-VOID",
		"pay_frequency": "biweekly", "period_start": "2026-09-01", "period_end": "2026-09-14",
		"pay_date": "2026-09-20", "status": "voided",
	})
	saveJournalRouteRecord(t, env.app, "pay_run_items", map[string]any{
		"company": company.Id, "pay_run": previous.Id, "contact": alice.Id, "public_id": 7801,
		"hours": "80", "regular_pay_cents": 90000, "vacation_pay_cents": 10000,
		"gross_cents": 100000, "tax_withheld_cents": 15000, "employee_deductions_cents": 20000,
		"net_pay_cents": 80000,
	})
	saveJournalRouteRecord(t, env.app, "pay_run_items", map[string]any{
		"company": company.Id, "pay_run": current.Id, "contact": alice.Id, "public_id": 7802,
		"hours": "80", "regular_pay_cents": 380000, "vacation_pay_cents": 20000,
		"vacation_accrued_cents": 10000, "gross_cents": 400000, "tax_withheld_cents": 50000,
		"employee_deductions_cents": 80000, "employer_contributions_cents": 12000, "net_pay_cents": 320000,
	})
	saveJournalRouteRecord(t, env.app, "pay_run_items", map[string]any{
		"company": company.Id, "pay_run": bobRun.Id, "contact": bob.Id, "public_id": 7803,
		"hours": "80", "regular_pay_cents": 500000, "gross_cents": 500000,
		"employee_deductions_cents": 100000, "net_pay_cents": 400000,
	})
	saveJournalRouteRecord(t, env.app, "pay_run_items", map[string]any{
		"company": company.Id, "pay_run": draft.Id, "contact": alice.Id, "public_id": 7804,
		"hours": "80", "regular_pay_cents": 400000, "gross_cents": 400000,
		"employee_deductions_cents": 80000, "net_pay_cents": 320000,
	})
	saveJournalRouteRecord(t, env.app, "pay_run_items", map[string]any{
		"company": company.Id, "pay_run": voided.Id, "contact": alice.Id, "public_id": 7805,
		"hours": "80", "regular_pay_cents": 400000, "gross_cents": 400000,
		"employee_deductions_cents": 80000, "net_pay_cents": 320000,
	})

	aliceToken := enrollPortalToken(t, env.app, auth.AudienceEmployee, company.Id, "601", "alice@emp.test", "Alice Employee", env.staff.Id)
	bobToken := enrollPortalToken(t, env.app, auth.AudienceEmployee, company.Id, "602", "bob@emp.test", "Bob Employee", env.staff.Id)
	carolToken := enrollPortalToken(t, env.app, auth.AudienceEmployee, otherCompany.Id, "603", "carol@other.test", "Carol Other", env.staff.Id)

	return &employeePortalEnv{
		portalTestEnv: env, company: company, otherCompany: otherCompany,
		alice: alice, bob: bob, carol: carol, aliceProfile: aliceProfile,
		aliceToken: aliceToken, bobToken: bobToken, carolToken: carolToken,
	}
}

func (env *employeePortalEnv) call(t *testing.T, method, path, body, token string, want int) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	res := httptest.NewRecorder()
	env.mux.ServeHTTP(res, req)
	if res.Code != want {
		t.Fatalf("%s %s: status = %d, want %d; body=%s", method, path, res.Code, want, res.Body)
	}
	if want < 400 && res.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("%s %s: Cache-Control = %q", method, path, res.Header().Get("Cache-Control"))
	}
	return res
}

func (env *employeePortalEnv) jsonCall(t *testing.T, method, path, body, token string, want int) map[string]any {
	t.Helper()
	res := env.call(t, method, path, body, token, want)
	if res.Body.Len() == 0 {
		return map[string]any{}
	}
	var payload map[string]any
	if err := json.Unmarshal(res.Body.Bytes(), &payload); err != nil {
		t.Fatalf("%s %s: invalid JSON: %v: %s", method, path, err, res.Body)
	}
	return payload
}

func TestEmployeePortalAuthIsolationAndPayStatements(t *testing.T) {
	env := newEmployeePortalEnv(t)
	const base = web.APIPrefix + "/portal/employee/portal-co"
	const otherBase = web.APIPrefix + "/portal/employee/other-co"

	// Only an employee-portal token for this company reaches the portal.
	env.call(t, http.MethodGet, base, "", "", http.StatusUnauthorized)
	env.call(t, http.MethodGet, base, "", env.token, http.StatusForbidden)
	env.call(t, http.MethodGet, base, "", env.aliceToken, http.StatusOK)
	env.call(t, http.MethodGet, otherBase, "", env.aliceToken, http.StatusNotFound)
	env.call(t, http.MethodGet, base, "", env.carolToken, http.StatusNotFound)

	// Every collection route resolves the employee from the token, never from
	// the URL: the same-company colleague gets their own data and an employee
	// of another company is refused.
	for _, path := range []string{"", "/info", "/time", "/time-off", "/pay-stubs"} {
		env.call(t, http.MethodGet, base+path, "", env.bobToken, http.StatusOK)
		env.call(t, http.MethodGet, base+path, "", env.carolToken, http.StatusNotFound)
		env.call(t, http.MethodGet, otherBase+path, "", env.aliceToken, http.StatusNotFound)
	}

	// A staff API and the customer portal refuse the employee token.
	env.call(t, http.MethodGet, web.APIPrefix+"/companies/portal-co/payroll/profiles", "", env.aliceToken, http.StatusForbidden)
	env.call(t, http.MethodGet, web.APIPrefix+"/portal/customer/portal-co/invoices", "", env.aliceToken, http.StatusForbidden)

	// A customer session does not become an employee session.
	customerToken := enrollPortalToken(t, env.app, auth.AudienceCustomer, env.company.Id, "601", "alice.customer@example.test", "Alice Customer", env.staff.Id)
	env.call(t, http.MethodGet, base, "", customerToken, http.StatusForbidden)

	dashboard := env.jsonCall(t, http.MethodGet, base, "", env.aliceToken, http.StatusOK)
	if dashboard["employee_name"] != "Alice Employee" || dashboard["email"] != "alice@emp.test" {
		t.Fatalf("dashboard = %#v", dashboard)
	}
	if dashboard["team_calendar"] != true {
		t.Fatalf("team_calendar = %v", dashboard["team_calendar"])
	}
	ytd := dashboard["ytd"].(map[string]any)
	if int64(ytd["ytd_gross_cents"].(float64)) != 500000 ||
		int64(ytd["ytd_deductions_cents"].(float64)) != 100000 ||
		int64(ytd["ytd_net_cents"].(float64)) != 400000 {
		t.Fatalf("ytd = %#v", ytd)
	}
	stubs := dashboard["pay_stubs"].([]any)
	if len(stubs) != 2 {
		t.Fatalf("pay stubs = %#v, want the two posted runs", stubs)
	}
	raw, _ := json.Marshal(dashboard)
	for _, forbidden := range []string{"TAX-ID-SECRET-DO-NOT-LEAK", "tax_id_encrypted", "PR-DRAFT", "PR-VOID", "PR-BOB", "44444"} {
		if strings.Contains(string(raw), forbidden) {
			t.Fatalf("dashboard leaked %q: %s", forbidden, raw)
		}
	}

	// The pay-stub list keeps the same ownership and status boundary.
	list := env.jsonCall(t, http.MethodGet, base+"/pay-stubs", "", env.aliceToken, http.StatusOK)
	if len(list["items"].([]any)) != 2 {
		t.Fatalf("pay stubs list = %#v", list)
	}
	bobList := env.jsonCall(t, http.MethodGet, base+"/pay-stubs", "", env.bobToken, http.StatusOK)
	if len(bobList["items"].([]any)) != 1 {
		t.Fatalf("bob pay stubs = %#v", bobList)
	}

	// PDFs: own posted statement only; draft, voided and another employee 404.
	own := env.call(t, http.MethodGet, base+"/pay-stubs/7802/pdf", "", env.aliceToken, http.StatusOK)
	assertPrintedText(t, own.Body.Bytes(), "PR-ALICE", "Alice Employee", "4,000.00", "5,000.00", "1,000.00")
	env.call(t, http.MethodGet, base+"/pay-stubs/7803/pdf", "", env.aliceToken, http.StatusNotFound)
	env.call(t, http.MethodGet, base+"/pay-stubs/7804/pdf", "", env.aliceToken, http.StatusNotFound)
	env.call(t, http.MethodGet, base+"/pay-stubs/7805/pdf", "", env.aliceToken, http.StatusNotFound)
	env.call(t, http.MethodGet, otherBase+"/pay-stubs/7801/pdf", "", env.aliceToken, http.StatusNotFound)
	env.call(t, http.MethodGet, base+"/pay-stubs/7802/pdf", "", env.carolToken, http.StatusNotFound)
	env.call(t, http.MethodGet, base+"/pay-stubs/7802/pdf", "", env.token, http.StatusForbidden)
}

func TestEmployeePortalInfoWhitelistAndSensitiveValues(t *testing.T) {
	env := newEmployeePortalEnv(t)
	const base = web.APIPrefix + "/portal/employee/portal-co"

	info := env.jsonCall(t, http.MethodGet, base+"/info", "", env.aliceToken, http.StatusOK)
	if info["billing_line1"] != "1 Old Street" || info["name"] != "Alice Employee" {
		t.Fatalf("info = %#v", info)
	}
	raw, _ := json.Marshal(info)
	for _, forbidden := range []string{"TAX-ID-SECRET-DO-NOT-LEAK", "tax_id", "rate_cents", "salary", "bank", "sin"} {
		if strings.Contains(strings.ToLower(string(raw)), strings.ToLower(forbidden)) {
			t.Fatalf("info leaked %q: %s", forbidden, raw)
		}
	}

	updated := env.jsonCall(t, http.MethodPut, base+"/info",
		`{"billing_line1":"123 New Street","billing_city":"Calgary","billing_postal_code":"T2P 0A1","billing_country":"US"}`,
		env.aliceToken, http.StatusOK)
	if updated["billing_line1"] != "123 New Street" || updated["billing_city"] != "Calgary" {
		t.Fatalf("updated info = %#v", updated)
	}
	reloaded, err := env.app.FindRecordById(ledger.CollectionContacts, env.alice.Id)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.GetString("billing_line1") != "123 New Street" || reloaded.GetString("billing_city") != "Calgary" {
		t.Fatalf("stored contact = %#v", reloaded)
	}

	rows := observedRouteAudits(t, env.app, env.company.Id, "contact.updated")
	if len(rows) != 1 {
		t.Fatalf("portal address observer rows = %d", len(rows))
	}
	changes := rows[0].payload(t).Changes
	if diff := changes["billing_line1"]; diff.From != "1 Old Street" || diff.To != "123 New Street" {
		t.Fatalf("portal address observer changes = %+v", changes)
	}
	if foreign := observedRouteAudits(t, env.app, env.otherCompany.Id, "contact.updated"); len(foreign) != 0 {
		t.Fatalf("portal update crossed company boundary: %+v", foreign)
	}

	// Every non-whitelisted field is refused, so pay, tax, role, approver and
	// status cannot be changed through the portal.
	for _, body := range []string{
		`{"annual_salary_cents":1}`,
		`{"rate_cents":1}`,
		`{"tax_id":"999-99-9999"}`,
		`{"is_employee":false}`,
		`{"approver_user_id":"x"}`,
		`{"status":"approved"}`,
		`{"contact_id":999}`,
	} {
		env.call(t, http.MethodPut, base+"/info", body, env.aliceToken, http.StatusBadRequest)
	}
	profile, err := env.app.FindRecordById(ledger.CollectionEmployeePayrollProfiles, env.aliceProfile.Id)
	if err != nil {
		t.Fatal(err)
	}
	if profile.GetInt64("rate_cents") != 300000 || profile.GetString("tax_id_encrypted") != "TAX-ID-SECRET-DO-NOT-LEAK" {
		t.Fatalf("profile changed through the portal: %#v", profile)
	}

	// The security event names the changed fields but never their values.
	event, err := env.app.FindFirstRecordByFilter("security_events",
		"company = {:company} && event = {:event}",
		dbx.Params{"company": env.company.Id, "event": auth.EventEmployeePortalInfoUpdated})
	if err != nil {
		t.Fatal(err)
	}
	var metadata map[string]any
	if err := event.UnmarshalJSONField("metadata", &metadata); err != nil {
		t.Fatal(err)
	}
	rawMetadata, _ := json.Marshal(metadata)
	if !strings.Contains(string(rawMetadata), "billing_line1") || strings.Contains(string(rawMetadata), "123 New Street") {
		t.Fatalf("security metadata = %s", rawMetadata)
	}
}

// Staff price billable time. Laravel's portal never shows the rate.
func TestEmployeePortalTimeListHidesBillingRate(t *testing.T) {
	env := newEmployeePortalEnv(t)
	saveJournalRouteRecord(t, env.app, "time_entries", map[string]any{
		"company": env.company.Id, "public_id": 9901, "contact": env.alice.Id, "date_worked": "2026-06-10",
		"hours": "8", "pay_code": "regular", "status": "pending", "billable": true, "billable_rate_cents": "98765",
	})
	raw := env.call(t, http.MethodGet, web.APIPrefix+"/portal/employee/portal-co/time", "", env.aliceToken, http.StatusOK).Body.String()
	if !strings.Contains(raw, "9901") || strings.Contains(raw, "98765") {
		t.Fatalf("time page = %s", raw)
	}
}

func TestEmployeePortalTimeListIncludesOlderMonths(t *testing.T) {
	env := newEmployeePortalEnv(t)
	for i := range 501 {
		date := "2026-06-10"
		if i == 0 {
			date = "2026-05-10"
		}
		saveJournalRouteRecord(t, env.app, ledger.CollectionTimeEntries, map[string]any{
			"company": env.company.Id, "public_id": 10000 + i, "contact": env.alice.Id, "date_worked": date,
			"hours": "8", "pay_code": "regular", "status": "pending",
		})
	}
	saveJournalRouteRecord(t, env.app, ledger.CollectionTimeEntries, map[string]any{
		"company": env.company.Id, "public_id": 11000, "contact": env.bob.Id, "date_worked": "2026-05-10",
		"hours": "7", "pay_code": "regular", "status": "pending",
	})

	res := env.call(t, http.MethodGet, web.APIPrefix+"/portal/employee/portal-co/time", "", env.aliceToken, http.StatusOK)
	var page struct {
		Entries []ledger.TimeEntryResult `json:"entries"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	if len(page.Entries) != 501 {
		t.Fatalf("employee time page has %d entries, want 501", len(page.Entries))
	}
	last := page.Entries[500]
	if last.ID != 10000 || last.DateWorked != "2026-05-10" || last.Hours != "8" {
		t.Fatalf("older month time entry = %+v", last)
	}
}

// A save sends back the version it read. Staff editing the contact, or having
// changed it since, refuses the portal save and leaves the address alone.
func TestEmployeePortalInfoYieldsToStaffEdits(t *testing.T) {
	env := newEmployeePortalEnv(t)
	const path = web.APIPrefix + "/portal/employee/portal-co/info"
	read := func() string {
		t.Helper()
		return env.jsonCall(t, http.MethodGet, path, "", env.aliceToken, http.StatusOK)["version"].(string)
	}
	save := func(line, version string, want int) {
		t.Helper()
		body, _ := json.Marshal(map[string]string{"billing_line1": line, "version": version})
		env.call(t, http.MethodPut, path, string(body), env.aliceToken, want)
	}
	stored := func(want string) {
		t.Helper()
		rec, err := env.app.FindRecordById(ledger.CollectionContacts, env.alice.Id)
		if err != nil || rec.GetString("billing_line1") != want {
			t.Fatalf("stored line = %q, %v", rec.GetString("billing_line1"), err)
		}
	}
	save("2 First Save", read(), http.StatusOK)
	old := read()
	save("3 Second Save", old, http.StatusOK)
	save("4 Stale Save", old, http.StatusConflict)
	stored("3 Second Save")

	locks := editlock.New(access.New(access.Options{}), nil)
	lease, err := locks.Acquire(env.app, env.staff.Id, env.company.Id, editlock.ResourceContacts, env.alice.Id, false)
	if err != nil || lease.Token == "" {
		t.Fatalf("lease = %+v, %v", lease, err)
	}
	save("5 While Staff Edit", read(), http.StatusLocked)
	stored("3 Second Save")
	if err := locks.Release(env.app, env.staff.Id, lease.Token); err != nil {
		t.Fatal(err)
	}
	save("6 After Release", read(), http.StatusOK)
	stored("6 After Release")
}

// Every earning, deduction, benefit and accrual of the run is itemised with the
// year's posted total for its code. Codes, years and employees do not mix.
func TestEmployeePayStubItemisesEveryCode(t *testing.T) {
	env := newEmployeePortalEnv(t)
	set := func(id int64, values map[string]any) *core.Record {
		t.Helper()
		rec, err := env.app.FindFirstRecordByFilter("pay_run_items", "public_id = {:id}", dbx.Params{"id": id})
		if err != nil {
			t.Fatal(err)
		}
		for k, v := range values {
			rec.Set(k, v)
		}
		if err := env.app.Save(rec); err != nil {
			t.Fatal(err)
		}
		return rec
	}
	prior := set(7801, map[string]any{
		"manual_earnings":         []map[string]any{{"code": "bonus", "name": "Bonus", "amount_cents": 1111}, {"code": "only_before", "name": "Only before", "amount_cents": 9191}},
		"recurring_deductions":    []map[string]any{{"code": "union", "name": "Union dues", "amount_cents": 2020}},
		"recurring_contributions": []map[string]any{{"code": "health", "name": "Health plan", "amount_cents": 3030}},
	})
	current := set(7802, map[string]any{
		"manual_earnings": []map[string]any{{"code": "bonus", "name": "Bonus", "amount_cents": 2222}},
		"recurring_earnings": []map[string]any{
			{"code": "car", "name": "Company car", "amount_cents": 4040, "bases_only": true},
			{"code": "health", "name": "Health twin", "amount_cents": 5151, "bases_only": true},
		},
		"recurring_deductions":    []map[string]any{{"code": "union", "name": "Union dues", "amount_cents": 4321}},
		"recurring_contributions": []map[string]any{{"code": "health", "name": "Health plan", "amount_cents": 6060}},
		"employer_tax_cents":      7070,
	})
	// Another employee, another year and a draft never reach Alice's totals.
	set(7803, map[string]any{"manual_earnings": []map[string]any{{"code": "bonus", "name": "Bonus", "amount_cents": 500000}}})
	set(7804, map[string]any{"manual_earnings": []map[string]any{{"code": "bonus", "name": "Bonus", "amount_cents": 600000}}})
	lastYear := saveJournalRouteRecord(t, env.app, "pay_runs", map[string]any{
		"company": env.company.Id, "public_id": 7790, "pay_run_no": "PR-2025", "pay_frequency": "biweekly",
		"period_start": "2025-12-01", "period_end": "2025-12-14", "pay_date": "2025-12-20", "status": "posted",
	})
	saveJournalRouteRecord(t, env.app, "pay_run_items", map[string]any{
		"company": env.company.Id, "pay_run": lastYear.Id, "contact": env.alice.Id, "public_id": 7890,
		"manual_earnings": []map[string]any{{"code": "bonus", "name": "Bonus", "amount_cents": 700000}},
	})
	for item, hours := range map[*core.Record]int64{prior: 250, current: 475} {
		saveJournalRouteRecord(t, env.app, "pay_run_line_accruals", map[string]any{
			"company": env.company.Id, "pay_run_item": item.Id, "code": "sick", "name": "Sick bank", "hours_hundredths": hours,
		})
	}

	svc := ledger.NewService(env.app, access.New(access.Options{}))
	staff, err := access.New(access.Options{}).ResolvePrincipal(env.app, env.staff)
	if err != nil {
		t.Fatal(err)
	}
	stub, err := svc.StaffPayStub(t.Context(), staff, env.company.Id, 7802)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string][2]int64{}
	for section, rows := range map[string][]ledger.EmployeePayStubLine{
		"earning": stub.Lines.Earnings, "deduction": stub.Lines.Deductions, "benefit": stub.Lines.Benefits,
	} {
		for _, row := range rows {
			got[section+" "+row.Name] = [2]int64{row.CurrentCents, row.YTDCents}
		}
	}
	want := map[string][2]int64{
		"earning Regular pay": {380000, 470000}, "earning Vacation pay": {20000, 30000}, "earning Bonus": {2222, 3333},
		"deduction Income tax": {50000, 65000}, "deduction Union dues": {4321, 6341},
		"benefit Health plan": {6060, 9090}, "benefit Company car": {4040, 4040}, "benefit Employer taxes": {7070, 7070},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("lines = %v\nwant %v", got, want)
	}
	if a := stub.Lines.Accruals; len(a) != 1 || a[0].CurrentHundredths != 475 || a[0].YTDHundredths != 725 {
		t.Fatalf("accruals = %+v", a)
	}
	pdf := env.call(t, http.MethodGet, web.APIPrefix+"/portal/employee/portal-co/pay-stubs/7802/pdf", "", env.aliceToken, http.StatusOK)
	assertPrintedText(t, pdf.Body.Bytes(), "Bonus", "22.22", "33.33", "Union dues", "43.21", "63.41",
		"Health plan", "60.60", "90.90", "Company car", "40.40", "Employer taxes", "70.70", "Sick bank", "4.75 hrs", "7.25 hrs")
}

func TestEmployeePortalTimeOwnershipAndEditableStates(t *testing.T) {
	env := newEmployeePortalEnv(t)
	const base = web.APIPrefix + "/portal/employee/portal-co"

	page := env.jsonCall(t, http.MethodGet, base+"/time", "", env.aliceToken, http.StatusOK)
	if page["today"] == "" || page["lock_date"] != "2026-01-31" {
		t.Fatalf("time page = %#v", page)
	}

	// The client cannot choose the employee, approval state or billing rate.
	env.call(t, http.MethodPost, base+"/time",
		`{"date_worked":"2026-06-09","hours":"8","contact_id":602}`, env.aliceToken, http.StatusBadRequest)
	env.call(t, http.MethodPost, base+"/time",
		`{"date_worked":"2026-06-09","hours":"8","status":"approved"}`, env.aliceToken, http.StatusBadRequest)
	env.call(t, http.MethodPost, base+"/time",
		`{"date_worked":"2026-06-09","hours":"8","billable_rate_cents":9900}`, env.aliceToken, http.StatusBadRequest)

	// A day on or before the company lock date is refused.
	env.call(t, http.MethodPost, base+"/time",
		`{"date_worked":"2026-01-31","hours":"8"}`, env.aliceToken, http.StatusLocked)

	created := env.jsonCall(t, http.MethodPost, base+"/time",
		`{"date_worked":"2026-06-09","hours":"7.5","pay_code":"regular","description":"Install","billable":true,"customer_id":620,"item_id":0,"class_id":0}`,
		env.aliceToken, http.StatusCreated)
	if int64(created["id"].(float64)) == 0 || created["status"] != "pending" || created["billable"] != true ||
		created["billable_rate_cents"] != nil || int64(created["contact_id"].(float64)) != 601 {
		t.Fatalf("created entry = %#v", created)
	}
	entryID := int64(created["id"].(float64))

	// Another employee cannot edit, delete or read the history of this entry.
	env.call(t, http.MethodPut, base+"/time/"+strconv.FormatInt(entryID, 10),
		`{"date_worked":"2026-06-10","hours":"4"}`, env.bobToken, http.StatusNotFound)
	env.call(t, http.MethodDelete, base+"/time/"+strconv.FormatInt(entryID, 10), "", env.bobToken, http.StatusNotFound)
	env.call(t, http.MethodGet, base+"/time/"+strconv.FormatInt(entryID, 10)+"/history", "", env.bobToken, http.StatusNotFound)

	edited := env.jsonCall(t, http.MethodPut, base+"/time/"+strconv.FormatInt(entryID, 10),
		`{"date_worked":"2026-06-10","hours":"8","pay_code":"overtime","description":"Rework"}`,
		env.aliceToken, http.StatusOK)
	if edited["date_worked"] != "2026-06-10" || edited["pay_code"] != "overtime" || edited["billable"] != false {
		t.Fatalf("edited entry = %#v", edited)
	}

	history := env.jsonCall(t, http.MethodGet, base+"/time/"+strconv.FormatInt(entryID, 10)+"/history", "", env.aliceToken, http.StatusOK)
	items := history["items"].([]any)
	if len(items) < 2 {
		t.Fatalf("history = %#v", items)
	}
	foundActor := false
	for _, item := range items {
		if item.(map[string]any)["actor"] == "Alice Employee" {
			foundActor = true
		}
	}
	if !foundActor {
		t.Fatalf("history does not name the employee actor: %#v", items)
	}

	// Once approved, the employee can no longer change or remove the entry.
	entry, err := env.app.FindRecordById(ledger.CollectionTimeEntries, env.findTimeEntryRecordID(t, entryID))
	if err != nil {
		t.Fatal(err)
	}
	entry.Set("status", "approved")
	if err := env.app.Save(entry); err != nil {
		t.Fatal(err)
	}
	env.call(t, http.MethodPut, base+"/time/"+strconv.FormatInt(entryID, 10),
		`{"date_worked":"2026-06-11","hours":"8"}`, env.aliceToken, http.StatusForbidden)
	env.call(t, http.MethodDelete, base+"/time/"+strconv.FormatInt(entryID, 10), "", env.aliceToken, http.StatusForbidden)

	// A pending entry consumed by a pay run is locked the same way.
	second := env.jsonCall(t, http.MethodPost, base+"/time",
		`{"date_worked":"2026-06-12","hours":"4"}`, env.aliceToken, http.StatusCreated)
	secondID := int64(second["id"].(float64))
	secondRecord, err := env.app.FindRecordById(ledger.CollectionTimeEntries, env.findTimeEntryRecordID(t, secondID))
	if err != nil {
		t.Fatal(err)
	}
	run, err := env.app.FindFirstRecordByFilter(ledger.CollectionPayRuns, "company = {:company} && pay_run_no = 'PR-ALICE'", dbx.Params{"company": env.company.Id})
	if err != nil {
		t.Fatal(err)
	}
	secondRecord.Set("pay_run", run.Id)
	if err := env.app.Save(secondRecord); err != nil {
		t.Fatal(err)
	}
	env.call(t, http.MethodPut, base+"/time/"+strconv.FormatInt(secondID, 10),
		`{"date_worked":"2026-06-12","hours":"5"}`, env.aliceToken, http.StatusForbidden)

	// Bob's own time page never lists Alice's entries.
	bobPage := env.jsonCall(t, http.MethodGet, base+"/time", "", env.bobToken, http.StatusOK)
	if len(bobPage["entries"].([]any)) != 0 {
		t.Fatalf("bob's time page = %#v", bobPage)
	}
}

func (env *employeePortalEnv) findTimeEntryRecordID(t *testing.T, publicID int64) string {
	t.Helper()
	rec, err := env.app.FindFirstRecordByFilter(ledger.CollectionTimeEntries,
		"company = {:company} && public_id = {:id}",
		dbx.Params{"company": env.company.Id, "id": publicID})
	if err != nil {
		t.Fatal(err)
	}
	return rec.Id
}

func TestEmployeePortalTimeOffBalancesSubmissionAndNotice(t *testing.T) {
	env := newEmployeePortalEnv(t)
	const base = web.APIPrefix + "/portal/employee/portal-co"

	vacation := saveJournalRouteRecord(t, env.app, "time_off_policies", map[string]any{
		"company": env.company.Id, "public_id": 7501, "name": "Vacation", "code": "vacation",
		"unit": "hours", "accrual_method": "manual", "is_default": true, "is_active": true,
	})
	sick := saveJournalRouteRecord(t, env.app, "time_off_policies", map[string]any{
		"company": env.company.Id, "public_id": 7502, "name": "Sick", "code": "sick",
		"unit": "hours", "accrual_method": "manual", "is_active": true,
	})
	saveJournalRouteRecord(t, env.app, "employee_time_off_policies", map[string]any{
		"company": env.company.Id, "profile": env.aliceProfile.Id, "policy": sick.Id, "is_active": true,
	})
	saveJournalRouteRecord(t, env.app, "employee_accrual_balances", map[string]any{
		"company": env.company.Id, "profile": env.aliceProfile.Id, "code": "vacation",
		"name": "Vacation", "balance_hundredths": 4000,
	})
	saveJournalRouteRecord(t, env.app, "employee_accrual_balances", map[string]any{
		"company": env.company.Id, "profile": env.aliceProfile.Id, "code": "sick",
		"name": "Sick", "balance_hundredths": 2000,
	})

	// The designated approver receives the submission notice.
	schedule := saveJournalRouteRecord(t, env.app, ledger.CollectionPayrollSchedules, map[string]any{
		"company": env.company.Id, "public_id": 7503, "name": "Biweekly", "frequency": "biweekly",
		"periods_per_year": 26, "anchor_period_end_date": "2026-06-12", "is_active": true,
	})
	env.aliceProfile.Set("default_hours_per_period", "75.25")
	env.aliceProfile.Set("payroll_schedule", schedule.Id)
	env.aliceProfile.Set("approver", env.staff.Id)
	if err := env.app.Save(env.aliceProfile); err != nil {
		t.Fatal(err)
	}

	page := env.jsonCall(t, http.MethodGet, base+"/time-off", "", env.aliceToken, http.StatusOK)
	if page["suggested_hours_per_day"] != "7.53" {
		t.Fatalf("suggested hours per day = %v, want 7.53", page["suggested_hours_per_day"])
	}
	policies := page["policies"].([]any)
	if len(policies) != 2 {
		t.Fatalf("policies = %#v, want vacation and sick only", policies)
	}
	if page["team_calendar"] != true {
		t.Fatalf("team calendar = %v", page["team_calendar"])
	}
	projection := page["projections"].(map[string]any)
	for _, policy := range policies {
		row := policy.(map[string]any)
		if int64(row["id"].(float64)) == vacation.GetInt64("public_id") {
			if row["balance_hours"].(float64) != 40 {
				t.Fatalf("vacation balance = %#v", row)
			}
			p := projection[strconv.FormatInt(vacation.GetInt64("public_id"), 10)].(map[string]any)
			if p["current"].(float64) != 40 {
				t.Fatalf("projection = %#v", p)
			}
		}
	}

	// Extra fields, a foreign contact and an unavailable policy are refused.
	env.call(t, http.MethodPost, base+"/time-off",
		`{"time_off_policy_id":`+strconv.FormatInt(vacation.GetInt64("public_id"), 10)+`,"start_date":"2026-06-08","end_date":"2026-06-12","hours_per_day":"8","contact_id":602}`,
		env.aliceToken, http.StatusBadRequest)
	env.call(t, http.MethodPost, base+"/time-off",
		`{"time_off_policy_id":`+strconv.FormatInt(vacation.GetInt64("public_id"), 10)+`,"start_date":"2026-06-08","end_date":"2026-06-12","hours_per_day":"8","status":"approved"}`,
		env.aliceToken, http.StatusBadRequest)
	unassigned := saveJournalRouteRecord(t, env.app, "time_off_policies", map[string]any{
		"company": env.company.Id, "public_id": 7503, "name": "Bereavement", "code": "bereavement",
		"unit": "hours", "accrual_method": "manual", "is_active": true,
	})
	env.call(t, http.MethodPost, base+"/time-off",
		`{"time_off_policy_id":`+strconv.FormatInt(unassigned.GetInt64("public_id"), 10)+`,"start_date":"2026-06-08","end_date":"2026-06-12","hours_per_day":"8"}`,
		env.aliceToken, http.StatusUnprocessableEntity)

	created := env.jsonCall(t, http.MethodPost, base+"/time-off",
		`{"time_off_policy_id":`+strconv.FormatInt(vacation.GetInt64("public_id"), 10)+`,"start_date":"2026-06-08","end_date":"2026-06-12","hours_per_day":"8","note":"Family trip"}`,
		env.aliceToken, http.StatusCreated)
	if created["status"] != "pending" || created["total_hours"] != "40.00" || int64(created["contact_id"].(float64)) != 601 {
		t.Fatalf("created request = %#v", created)
	}

	rows, err := env.app.FindRecordsByFilter(string(jobs.Outbox),
		"company = {:company} && kind = {:kind}",
		"", 0, 0,
		dbx.Params{"company": env.company.Id, "kind": ledger.TimeOffSubmittedOutboxKind})
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 {
		t.Fatalf("submitted notices = %d, want one designated approver", len(rows))
	}
	var payload ledger.TimeOffNoticePayload
	if err := rows[0].UnmarshalJSONField("payload", &payload); err != nil {
		t.Fatal(err)
	}
	if payload.RequestID == "" || payload.UserID != env.staff.Id || !payload.Designated {
		t.Fatalf("submitted payload = %#v", payload)
	}

	// Another employee cannot withdraw Alice's request.
	env.call(t, http.MethodPost, base+"/time-off/"+strconv.FormatInt(int64(created["id"].(float64)), 10)+"/cancel", "", env.bobToken, http.StatusNotFound)
	cancelled := env.jsonCall(t, http.MethodPost, base+"/time-off/"+strconv.FormatInt(int64(created["id"].(float64)), 10)+"/cancel", "", env.aliceToken, http.StatusOK)
	if cancelled["status"] != "cancelled" {
		t.Fatalf("cancelled request = %#v", cancelled)
	}

	// An approved request cannot be withdrawn.
	approved := saveJournalRouteRecord(t, env.app, "time_off_requests", map[string]any{
		"company": env.company.Id, "public_id": 7901, "contact": env.alice.Id, "policy": sick.Id,
		"start_date": "2026-06-15", "end_date": "2026-06-15", "hours_per_day": "8",
		"total_hours": "8.00", "status": "approved",
	})
	env.call(t, http.MethodPost, base+"/time-off/"+strconv.FormatInt(approved.GetInt64("public_id"), 10)+"/cancel", "", env.aliceToken, http.StatusForbidden)

	// The approved absence appears on the team calendar; the other company's
	// approved absence does not.
	otherPolicy := saveJournalRouteRecord(t, env.app, "time_off_policies", map[string]any{
		"company": env.otherCompany.Id, "public_id": 7504, "name": "Vacation", "code": "vacation",
		"unit": "hours", "accrual_method": "manual", "is_active": true,
	})
	saveJournalRouteRecord(t, env.app, "time_off_requests", map[string]any{
		"company": env.otherCompany.Id, "public_id": 7902, "contact": env.carol.Id, "policy": otherPolicy.Id,
		"start_date": "2026-06-15", "end_date": "2026-06-15", "hours_per_day": "8",
		"total_hours": "8.00", "status": "approved",
	})
	// A calendar page, not the company's whole absence history.
	env.call(t, http.MethodGet, base+"/time-off?from=2020-01-01&to=2030-12-31", "", env.aliceToken, http.StatusUnprocessableEntity)
	calendar := env.jsonCall(t, http.MethodGet, base+"/time-off?from=2026-06-01&to=2026-06-30", "", env.aliceToken, http.StatusOK)
	absences := calendar["team_absences"].([]any)
	if len(absences) != 1 || absences[0].(map[string]any)["employee_name"] != "Alice Employee" {
		t.Fatalf("team absences = %#v", absences)
	}
}

func TestEmployeePortalLogoutRevokesServerSession(t *testing.T) {
	env := newEmployeePortalEnv(t)
	const base = web.APIPrefix + "/portal/employee/portal-co"

	env.call(t, http.MethodPost, base+"/logout", "", env.aliceToken, http.StatusNoContent)
	env.call(t, http.MethodGet, base, "", env.aliceToken, http.StatusUnauthorized)
	env.call(t, http.MethodGet, base, "", env.bobToken, http.StatusOK)
}

func TestEmployeePortalStaffInviteAndPayStubPreview(t *testing.T) {
	env := newEmployeePortalEnv(t)
	const base = web.APIPrefix + "/companies/portal-co"
	const otherBase = web.APIPrefix + "/companies/other-co"

	// Staff with the Payroll section can invite an eligible employee. The email
	// points at the portal sign-in page; no magic-link token is stored.
	env.mailer.Reset()
	invite := env.jsonCall(t, http.MethodPost, base+"/payroll/employees/601/portal-invite", "", env.token, http.StatusOK)
	if invite["status"] != auth.PortalLinkActive || invite["sent"] != true || invite["email"] != "alice@emp.test" {
		t.Fatalf("invite = %#v", invite)
	}
	if env.mailer.TotalSend() != 1 {
		t.Fatalf("invite mail count = %d", env.mailer.TotalSend())
	}
	message := env.mailer.LastMessage()
	if !strings.Contains(message.Text, "/my-pay/portal-co/login") ||
		strings.Contains(message.Text, "/login/") {
		t.Fatalf("invite mail text = %s", message.Text)
	}

	// Ineligible, cross-company and customer-only contacts are refused.
	noEmail := saveJournalRouteRecord(t, env.app, "contacts", map[string]any{
		"company": env.company.Id, "public_id": 611, "display_name": "No Email",
		"is_employee": true, "is_active": true,
	})
	saveJournalRouteRecord(t, env.app, "employee_payroll_profiles", map[string]any{
		"company": env.company.Id, "contact": noEmail.Id, "public_id": 7611,
		"pay_frequency": "biweekly", "pay_type": "salary", "is_active": true,
	})
	env.call(t, http.MethodPost, base+"/payroll/employees/611/portal-invite", "", env.token, http.StatusBadRequest)
	env.call(t, http.MethodPost, base+"/payroll/employees/603/portal-invite", "", env.token, http.StatusNotFound)
	customerOnly := saveJournalRouteRecord(t, env.app, "contacts", map[string]any{
		"company": env.company.Id, "public_id": 612, "display_name": "Customer Only",
		"email": "customer.only@example.test", "is_customer": true, "is_active": true,
	})
	saveJournalRouteRecord(t, env.app, "employee_payroll_profiles", map[string]any{
		"company": env.company.Id, "contact": customerOnly.Id, "public_id": 7612,
		"pay_frequency": "biweekly", "pay_type": "salary", "is_active": true,
	})
	env.call(t, http.MethodPost, base+"/payroll/employees/612/portal-invite", "", env.token, http.StatusBadRequest)
	env.call(t, http.MethodPost, otherBase+"/payroll/employees/601/portal-invite", "", env.token, http.StatusNotFound)

	// A member without Payroll cannot invite or preview.
	limited := saveJournalRouteRecord(t, env.app, "users", map[string]any{
		"name": "Limited", "email": "limited@example.test", "password": "Example!12345",
		"verified": true, "active": true,
	})
	saveJournalRouteRecord(t, env.app, "company_members", map[string]any{
		"company": env.company.Id, "user": limited.Id, "role": "custom", "sections": []string{"customers"}, "active": true,
	})
	for _, doc := range []struct{ key, version string }{
		{"terms", access.DefaultLegalTermsVersion},
		{"privacy", access.DefaultLegalPrivacyVersion},
	} {
		saveJournalRouteRecord(t, env.app, "legal_acceptances", map[string]any{
			"user": limited.Id, "document_key": doc.key, "version": doc.version, "accepted_at": time.Now().UTC(),
		})
	}
	limitedToken, err := limited.NewAuthToken()
	if err != nil {
		t.Fatal(err)
	}
	env.call(t, http.MethodPost, base+"/payroll/employees/601/portal-invite", "", limitedToken, http.StatusForbidden)
	env.call(t, http.MethodGet, base+"/pay-runs/lines/7802/stub", "", limitedToken, http.StatusForbidden)

	// The staff preview and the portal PDF are the same document.
	staffPDF := env.call(t, http.MethodGet, base+"/pay-runs/lines/7802/stub", "", env.token, http.StatusOK)
	portalPDF := env.call(t, http.MethodGet, web.APIPrefix+"/portal/employee/portal-co/pay-stubs/7802/pdf", "", env.aliceToken, http.StatusOK)
	if !slices.Equal(pdfStreams(staffPDF.Body.Bytes()), pdfStreams(portalPDF.Body.Bytes())) {
		t.Fatal("staff preview and portal PDF render different numbers")
	}
	assertPrintedText(t, staffPDF.Body.Bytes(), "PR-ALICE", "Alice Employee", "E-601", "Machinist", "4,000.00", "5,000.00", "3,200.00", "4,000.00")
	env.call(t, http.MethodGet, base+"/pay-runs/lines/7803/stub", "", env.token, http.StatusOK)
	env.call(t, http.MethodGet, base+"/pay-runs/lines/7804/stub", "", env.token, http.StatusNotFound)
	env.call(t, http.MethodGet, base+"/pay-runs/lines/7805/stub", "", env.token, http.StatusNotFound)
	env.call(t, http.MethodGet, base+"/pay-runs/lines/7801/stub", "", env.aliceToken, http.StatusForbidden)
	env.call(t, http.MethodGet, otherBase+"/pay-runs/lines/7802/stub", "", env.token, http.StatusNotFound)
}

func TestEmployeePortalLifecycleAndNoApproverFallback(t *testing.T) {
	env := newEmployeePortalEnv(t)
	const base = web.APIPrefix + "/portal/employee/portal-co"

	// A second active Payroll member receives the submission when no approver
	// is designated.
	second := saveJournalRouteRecord(t, env.app, "users", map[string]any{
		"name": "Payroll Two", "email": "payroll.two@example.test", "password": "Example!12345",
		"verified": true, "active": true,
	})
	saveJournalRouteRecord(t, env.app, "company_members", map[string]any{
		"company": env.company.Id, "user": second.Id, "role": string(auth.RoleOwner), "active": true,
	})
	vacation := saveJournalRouteRecord(t, env.app, "time_off_policies", map[string]any{
		"company": env.company.Id, "public_id": 7510, "name": "Vacation", "code": "vacation",
		"unit": "hours", "accrual_method": "manual", "is_default": true, "is_active": true,
	})
	env.aliceProfile.Set("approver", "")
	if err := env.app.Save(env.aliceProfile); err != nil {
		t.Fatal(err)
	}
	env.jsonCall(t, http.MethodPost, base+"/time-off",
		`{"time_off_policy_id":`+strconv.FormatInt(vacation.GetInt64("public_id"), 10)+`,"start_date":"2026-06-08","end_date":"2026-06-09","hours_per_day":"8"}`,
		env.aliceToken, http.StatusCreated)
	rows, err := env.app.FindRecordsByFilter(string(jobs.Outbox),
		"company = {:company} && kind = {:kind}",
		"", 0, 0,
		dbx.Params{"company": env.company.Id, "kind": ledger.TimeOffSubmittedOutboxKind})
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 {
		t.Fatalf("fallback notices = %d, want one per Payroll member", len(rows))
	}
	for _, row := range rows {
		var payload ledger.TimeOffNoticePayload
		if err := row.UnmarshalJSONField("payload", &payload); err != nil {
			t.Fatal(err)
		}
		if payload.Designated {
			t.Fatalf("fallback notice marked designated: %#v", payload)
		}
	}

	// A contact flagged only as a customer can never hold an employee portal
	// session, even if an employee-audience link was created by mistake.
	customerOnlyContact := saveJournalRouteRecord(t, env.app, "contacts", map[string]any{
		"company": env.company.Id, "public_id": 613, "display_name": "Customer Only",
		"email": "customer.only@emp.test", "is_customer": true, "is_active": true,
	})
	saveJournalRouteRecord(t, env.app, "employee_payroll_profiles", map[string]any{
		"company": env.company.Id, "contact": customerOnlyContact.Id, "public_id": 7613,
		"pay_frequency": "biweekly", "pay_type": "salary", "is_active": true,
	})
	customerOnlyToken := enrollPortalToken(t, env.app, auth.AudienceEmployee, env.company.Id, "613", "customer.only@emp.test", "Customer Only", env.staff.Id)
	env.call(t, http.MethodGet, base, "", customerOnlyToken, http.StatusNotFound)

	// Deactivated, archived (soft-deleted) and re-emailed contacts stop at the
	// next request despite a still-valid portal token.
	env.alice.Set("is_active", false)
	if err := env.app.Save(env.alice); err != nil {
		t.Fatal(err)
	}
	env.call(t, http.MethodGet, base, "", env.aliceToken, http.StatusNotFound)
	env.alice.Set("is_active", true)
	if err := env.app.Save(env.alice); err != nil {
		t.Fatal(err)
	}
	env.call(t, http.MethodGet, base, "", env.aliceToken, http.StatusOK)

	env.alice.Set("deleted_at", time.Now().UTC())
	if err := env.app.Save(env.alice); err != nil {
		t.Fatal(err)
	}
	env.call(t, http.MethodGet, base, "", env.aliceToken, http.StatusNotFound)
	env.alice.Set("deleted_at", "")
	if err := env.app.Save(env.alice); err != nil {
		t.Fatal(err)
	}
	env.call(t, http.MethodGet, base, "", env.aliceToken, http.StatusOK)

	env.alice.Set("email", "alice.new@emp.test")
	if err := env.app.Save(env.alice); err != nil {
		t.Fatal(err)
	}
	env.call(t, http.MethodGet, base, "", env.aliceToken, http.StatusNotFound)

	// An inactive payroll profile also closes the portal.
	env.alice.Set("email", "alice@emp.test")
	if err := env.app.Save(env.alice); err != nil {
		t.Fatal(err)
	}
	env.aliceProfile.Set("is_active", false)
	if err := env.app.Save(env.aliceProfile); err != nil {
		t.Fatal(err)
	}
	env.call(t, http.MethodGet, base, "", env.aliceToken, http.StatusNotFound)
}
