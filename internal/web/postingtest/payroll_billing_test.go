package postingtest

import (
	"context"
	"net/http"
	"testing"

	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/ledger"
)

func TestTimeEntryBillHistoryAndProfileOptionsRoutes(t *testing.T) {
	env, mux := newPayrollTimeRouteEnv(t)
	ctx := context.Background()
	income := env.insertAccount(env.company, 9974000, "4000", "Time Revenue", "income", "income", "credit", "CAD")
	employee, err := env.service.SaveContact(ctx, env.actor, env.company.Id,
		ledger.ContactInput{DisplayName: "Route Bea", IsEmployee: true, Active: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := env.service.SaveEmployeePayrollProfile(ctx, env.actor, env.company.Id, ledger.EmployeePayrollProfileInput{
		ContactID: employee.ID, PayFrequency: "biweekly", PayType: "hourly", RateCents: 3000, Active: true,
	}); err != nil {
		t.Fatal(err)
	}
	customer, err := env.service.SaveContact(ctx, env.actor, env.company.Id,
		ledger.ContactInput{DisplayName: "Route Customer", IsCustomer: true, Active: true})
	if err != nil {
		t.Fatal(err)
	}
	item := env.saveRecord("items", map[string]any{
		"public_id": int64(9975001), "company": env.company.Id, "name": "Consulting", "type": "service",
		"default_price_cents": int64(12000), "income_account": income.Id, "is_active": true,
	})
	_ = item
	_, payrollToken := env.createStaffMember(env.company, "Payroll Pia", "pia@example.test", auth.RoleCustom, []string{"payroll"})
	_, salesToken := env.createStaffMember(env.company, "Sales Sol", "sol@example.test", auth.RoleCustom, []string{"customers"})

	created := payrollDo(t, mux, http.MethodPost, "/api/lineledger/companies/juniper-co/payroll/time-entries",
		`{"contact_id":`+itoa(employee.ID)+`,"date_worked":"2025-06-02","hours":"2.5","pay_code":"regular","description":"","billable":true,"customer_id":`+itoa(customer.ID)+`,"item_id":9975001,"billable_rate_cents":null}`,
		payrollToken, http.StatusCreated, nil)
	var entry map[string]any
	payrollJSON(t, created, &entry)
	entryID := int64(entry["id"].(float64))

	history := payrollDo(t, mux, http.MethodGet, "/api/lineledger/companies/juniper-co/payroll/time-entries/"+itoa(entryID)+"/history", "", payrollToken, http.StatusOK, nil)
	var historyBody struct {
		Items []map[string]any `json:"items"`
	}
	payrollJSON(t, history, &historyBody)
	if len(historyBody.Items) != 1 || historyBody.Items[0]["label"] != "Created" || historyBody.Items[0]["actor"] != "Payroll Pia" {
		t.Fatalf("history = %+v", historyBody.Items)
	}
	payrollDo(t, mux, http.MethodGet, "/api/lineledger/companies/juniper-co/payroll/time-entries/999999/history", "", payrollToken, http.StatusNotFound, nil)
	payrollDo(t, mux, http.MethodGet, "/api/lineledger/companies/juniper-co/payroll/time-entries/"+itoa(entryID)+"/history", "", salesToken, http.StatusForbidden, nil)

	payrollDo(t, mux, http.MethodPost, "/api/lineledger/companies/juniper-co/payroll/time-entries/bill",
		`{"customer_id":`+itoa(customer.ID)+`}`, salesToken, http.StatusForbidden, nil)
	billed := payrollDo(t, mux, http.MethodPost, "/api/lineledger/companies/juniper-co/payroll/time-entries/bill",
		`{"customer_id":`+itoa(customer.ID)+`}`, payrollToken, http.StatusCreated, nil)
	var invoice map[string]any
	payrollJSON(t, billed, &invoice)
	if invoice["id"].(float64) == 0 || invoice["status"] != "draft" || invoice["contact_id"].(float64) != float64(customer.ID) {
		t.Fatalf("invoice = %+v", invoice)
	}
	lines, _ := invoice["lines"].([]any)
	if len(lines) != 1 {
		t.Fatalf("invoice lines = %+v", invoice["lines"])
	}
	line := lines[0].(map[string]any)
	if line["description"] != "Consulting" || line["quantity"] != "2.5" || line["unit_price_cents"].(float64) != 12000 {
		t.Fatalf("invoice line = %+v", line)
	}
	// Laravel prints the date worked on the invoice line; time billing copies
	// the entry's date_worked into service_date.
	if line["service_date"] != "2025-06-02" {
		t.Fatalf("billed service_date = %v, want 2025-06-02", line["service_date"])
	}
	entries := payrollDo(t, mux, http.MethodGet, "/api/lineledger/companies/juniper-co/payroll/time-entries", "", payrollToken, http.StatusOK, nil)
	var list struct {
		Items []map[string]any `json:"items"`
	}
	payrollJSON(t, entries, &list)
	if len(list.Items) != 1 || list.Items[0]["invoice_id"].(float64) != invoice["id"].(float64) {
		t.Fatalf("entry list = %+v", list.Items)
	}
	payrollDo(t, mux, http.MethodPost, "/api/lineledger/companies/juniper-co/payroll/time-entries/bill",
		`{"customer_id":`+itoa(customer.ID)+`}`, payrollToken, http.StatusBadRequest, nil)

	// The profile editor's approver and policy pickers are payroll-authorized.
	options := payrollDo(t, mux, http.MethodGet, "/api/lineledger/companies/juniper-co/payroll/profile-options", "", payrollToken, http.StatusOK, nil)
	var optionBody struct {
		Members  []map[string]any `json:"members"`
		Policies []map[string]any `json:"time_off_policies"`
	}
	payrollJSON(t, options, &optionBody)
	if len(optionBody.Members) < 2 {
		t.Fatalf("approver options = %+v", optionBody.Members)
	}
	payrollDo(t, mux, http.MethodGet, "/api/lineledger/companies/juniper-co/payroll/profile-options", "", salesToken, http.StatusForbidden, nil)
}
