package postingtest

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/apis"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/logger"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/audit"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/ledger"
	"github.com/compdani/lineledger/internal/payroll"
	"github.com/compdani/lineledger/internal/web"
	_ "github.com/compdani/lineledger/migrations"
)

func TestPayrollRoutesCalculatePostVoidAndAuthorize(t *testing.T) {
	t.Setenv("LINELEDGER_PAYROLL_TAX_ID_KEY", "0123456789abcdef0123456789abcdef")
	app := core.NewBaseApp(core.BaseAppConfig{DataDir: migratedTemplate(t)})
	if err := app.Bootstrap(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = app.ClearBootstrap() })
	app.Settings().Logs.MaxDays = 7
	if err := app.RunAppMigrations(); err != nil {
		t.Fatal(err)
	}

	policy := access.New()
	router, err := apis.NewRouter(app)
	if err != nil {
		t.Fatal(err)
	}
	service := ledger.NewService(app, policy)
	web.RegisterContactRoutes(router, policy, service)
	web.RegisterPayrollRoutes(router, policy, service)
	mux, err := router.BuildMux()
	if err != nil {
		t.Fatal(err)
	}

	company := saveJournalRouteRecord(t, app, "companies", map[string]any{
		"name": "Payroll Co", "slug": "pay-co", "active": true,
		"currency_code": "USD", "timezone": "UTC", "fiscal_year_start_month": 1,
		"setup_completed_at": time.Now().UTC(),
	})
	staff := saveJournalRouteRecord(t, app, "users", map[string]any{
		"name": "Pay Owner", "email": "pay@example.test", "password": "Example!12345",
		"verified": true, "active": true,
	})
	saveJournalRouteRecord(t, app, "company_members", map[string]any{
		"company": company.Id, "user": staff.Id, "role": string(auth.RoleOwner), "active": true,
	})
	for _, doc := range policy.Options().RequiredLegalDocs {
		saveJournalRouteRecord(t, app, "legal_acceptances", map[string]any{
			"user": staff.Id, "document_key": doc.Key, "version": doc.Version,
			"accepted_at": time.Now().UTC(),
		})
	}
	token, err := staff.NewAuthToken()
	if err != nil {
		t.Fatal(err)
	}

	for _, a := range []struct {
		pubID                            int64
		code, name, typ, subtype, normal string
		sys                              bool
	}{
		{9953, "2420", "Income Tax Payable", "liability", "current_liability", "credit", true},
		{9954, "2440", "Net Pay Clearing", "liability", "current_liability", "credit", true},
		{9955, "6200", "Wages Expense", "expense", "expense", "debit", false},
		{9956, "6210", "Employer Payroll Taxes", "expense", "expense", "debit", false},
		{9957, "1000", "Payroll bank", "asset", "bank", "debit", false},
	} {
		saveJournalRouteRecord(t, app, ledger.CollectionAccounts, map[string]any{
			"public_id": a.pubID, "company": company.Id, "code": a.code, "name": a.name,
			"type": a.typ, "subtype": a.subtype, "normal_balance": a.normal,
			"is_active": true, "is_system": a.sys, "balance_cents": 0,
		})
	}

	doJSON := func(method, path, body, authToken string, want int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if authToken != "" {
			req.Header.Set("Authorization", "Bearer "+authToken)
		}
		res := httptest.NewRecorder()
		mux.ServeHTTP(res, req)
		if res.Code != want {
			t.Fatalf("%s %s: status=%d want %d; body=%s", method, path, res.Code, want, res.Body)
		}
		return res
	}

	const base = web.APIPrefix + "/companies/pay-co"
	doJSON(http.MethodGet, base+"/payroll/pay-runs", "", "", http.StatusUnauthorized)

	empRes := doJSON(http.MethodPost, base+"/contacts", `{"display_name":"Clara","is_employee":true,"active":true}`, token, http.StatusCreated)
	var emp ledger.ContactResult
	if err := json.Unmarshal(empRes.Body.Bytes(), &emp); err != nil {
		t.Fatal(err)
	}

	doJSON(http.MethodPost, base+"/payroll/profiles",
		`{"contact_id":`+strconv.FormatInt(emp.ID, 10)+`,"pay_frequency":"biweekly","pay_type":"salary","rate_cents":7800000,"vacation_rate_bps":400,"tax_id":"TEST-ID-042","active":true,"hire_date":"2026-01-01"}`,
		token, http.StatusOK)

	stored, err := app.FindFirstRecordByFilter(ledger.CollectionEmployeePayrollProfiles, "company = {:company}", map[string]any{"company": company.Id})
	if err != nil {
		t.Fatal(err)
	}
	sealed := stored.GetString("tax_id_encrypted")
	decoded, err := payroll.DecryptTaxID("", company.Id, stored.GetString("contact"), sealed)
	if err != nil || decoded != "TEST-ID-042" || strings.Contains(sealed, decoded) {
		t.Fatal("employee tax ID storage failed encryption round-trip")
	}

	profileList := doJSON(http.MethodGet, base+"/payroll/profiles", "", token, http.StatusOK)
	if body := profileList.Body.String(); !strings.Contains(body, `"contact_id":`+strconv.FormatInt(emp.ID, 10)) ||
		!strings.Contains(body, `"has_tax_id":true`) || strings.Contains(body, "TEST-ID-042") || strings.Contains(body, "tax_id_encrypted") {
		t.Fatalf("profile list projection = %s", body)
	}
	profile := doJSON(http.MethodGet, base+"/payroll/profiles/"+strconv.FormatInt(emp.ID, 10), "", token, http.StatusOK)
	if body := profile.Body.String(); !strings.Contains(body, `"hire_date":"2026-01-01"`) ||
		strings.Contains(body, "TEST-ID-042") {
		t.Fatalf("profile projection = %s", body)
	}
	doJSON(http.MethodGet, base+"/payroll/profiles/999999", "", token, http.StatusNotFound)

	runRes := doJSON(http.MethodPost, base+"/payroll/pay-runs",
		`{"pay_frequency":"biweekly","period_start":"2026-03-01","period_end":"2026-03-14","pay_date":"2026-03-15","items":[{"contact_id":`+strconv.FormatInt(emp.ID, 10)+`}]}`,
		token, http.StatusCreated)
	var run ledger.PayRunResult
	if err := json.Unmarshal(runRes.Body.Bytes(), &run); err != nil || run.Status != "calculated" || run.GrossCents != run.NetCents || run.EmployeeDeductionsCents != 0 {
		t.Fatalf("pay run = %+v, err=%v", run, err)
	}
	runURL := base + "/payroll/pay-runs/" + strconv.FormatInt(run.ID, 10)
	doJSON(http.MethodGet, base+"/payroll/pay-runs", "", token, http.StatusOK)

	doJSON(http.MethodPost, base+"/payroll/pay-runs/"+strconv.FormatInt(run.ID, 10)+"/actions/post",
		`{"wages_expense_account_id":9955,"employer_tax_expense_account_id":9956,"income_tax_payable_account_id":9953,"net_pay_clearing_account_id":9954}`,
		token, http.StatusOK)

	issued := doJSON(http.MethodPost, runURL+"/actions/issue-cheques", `{"starting_cheque_number":100,"bank_account_id":9957}`, token, http.StatusCreated)
	var paid struct {
		Items []ledger.PayrollChequeResult `json:"items"`
	}
	if err := json.Unmarshal(issued.Body.Bytes(), &paid); err != nil || len(paid.Items) != 1 || paid.Items[0].AmountCents != run.NetCents {
		t.Fatalf("issued payroll cheque = %+v, err=%v", paid, err)
	}
	payrollEntry := ledgerRecord(t, app, ledger.CollectionJournalEntries, paid.Items[0].JournalEntryID)
	payrollBank := ledgerRecord(t, app, ledger.CollectionAccounts, 9957)
	payrollBankLines, err := app.FindRecordsByFilter(ledger.CollectionJournalLines,
		"company = {:company} && journal_entry = {:entry} && account = {:account}",
		"line_order,public_id", 0, 0,
		dbx.Params{"company": company.Id, "entry": payrollEntry.Id, "account": payrollBank.Id})
	if err != nil || len(payrollBankLines) != 1 ||
		payrollBankLines[0].GetString("memo") != "Payroll cheque "+strconv.FormatInt(100, 10) {
		t.Fatalf("payroll cheque bank memo = %+v, err=%v", payrollBankLines, err)
	}
	detail := doJSON(http.MethodGet, runURL, "", token, http.StatusOK)
	if err := json.Unmarshal(detail.Body.Bytes(), &run); err != nil || run.Status != "paid" {
		t.Fatalf("paid run = %+v, err=%v", run, err)
	}
	doJSON(http.MethodPost, runURL+"/actions/void", "", token, http.StatusConflict)
	doJSON(http.MethodPost, base+"/payroll/cheques/"+strconv.FormatInt(paid.Items[0].ID, 10)+"/actions/void", "", token, http.StatusNoContent)
	doJSON(http.MethodPost, runURL+"/actions/void", "", token, http.StatusOK)
	assertPayrollTaxIDAbsentFromLogs(t, app, company.Id)

	integrity, err := ledger.CheckIntegrity(context.Background(), app, company.Id)
	if err != nil || !integrity.OK {
		t.Fatalf("integrity = %+v, err=%v", integrity, err)
	}
	auditRep, err := audit.Verify(app, company.Id)
	if err != nil || !auditRep.OK {
		t.Fatalf("audit = %+v, err=%v", auditRep, err)
	}
}

func assertPayrollTaxIDAbsentFromLogs(t *testing.T, app *core.BaseApp, companyID string) {
	t.Helper()
	handler, ok := app.Logger().Handler().(*logger.BatchHandler)
	if !ok {
		t.Fatalf("unexpected PocketBase log handler %T", app.Logger().Handler())
	}
	if err := handler.WriteAll(context.WithValue(context.Background(), logger.BlockKey, true)); err != nil {
		t.Fatal(err)
	}
	var logs []core.Log
	if err := app.LogQuery().All(&logs); err != nil {
		t.Fatal(err)
	}
	audits, err := app.FindRecordsByFilter(audit.CollectionAuditRows, "company = {:company}", "", 0, 0, map[string]any{"company": companyID})
	if err != nil {
		t.Fatal(err)
	}
	foundActivity, foundPayrollAudit := false, false
	for _, log := range logs {
		encoded, err := json.Marshal(log)
		if err != nil {
			t.Fatal(err)
		}
		foundActivity = foundActivity || strings.Contains(string(encoded), "/payroll/profiles")
		assertNoTaxID(t, string(encoded))
	}
	for _, record := range audits {
		foundPayrollAudit = foundPayrollAudit || record.GetString("action") == "payroll_profile.saved"
		assertNoTaxID(t, record.GetString("payload"))
	}
	if !foundActivity || !foundPayrollAudit {
		t.Fatalf("missing payroll activity logs or audit rows (activity=%v, audit=%v)", foundActivity, foundPayrollAudit)
	}
}

func assertNoTaxID(t *testing.T, payload string) {
	t.Helper()
	for _, value := range []string{"TEST-ID-042", "tax_id_encrypted"} {
		if strings.Contains(payload, value) {
			t.Fatal("an employee tax ID appeared in logs or audit storage")
		}
	}
}
