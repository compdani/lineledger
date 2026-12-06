package postingtest

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/pocketbase/apis"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/audit"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/companies"
	"github.com/compdani/lineledger/internal/ledger"
	"github.com/compdani/lineledger/internal/web"
	_ "github.com/compdani/lineledger/migrations"
)

func TestJournalRoutesUseNativeAuthAndCommitPosting(t *testing.T) {
	app := core.NewBaseApp(core.BaseAppConfig{DataDir: migratedTemplate(t)})
	if err := app.Bootstrap(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = app.ClearBootstrap() })
	app.Settings().Logs.MaxDays = 0
	if err := app.RunAppMigrations(); err != nil {
		t.Fatal(err)
	}

	policy := access.New()
	router, err := apis.NewRouter(app)
	if err != nil {
		t.Fatal(err)
	}
	service := ledger.NewService(app, policy)
	web.RegisterJournalRoutes(router, policy, service)
	web.RegisterAccountRoutes(router, policy, service)
	web.RegisterTrialBalanceRoute(router, policy, service)
	web.RegisterQuickBooksTemplates(router, policy)
	mux, err := router.BuildMux()
	if err != nil {
		t.Fatal(err)
	}
	company := saveJournalRouteRecord(t, app, "companies", map[string]any{
		"name": "Journal route fixture", "slug": "journal-fixture", "active": true,
		"currency_code": "CAD", "timezone": "UTC", "fiscal_year_start_month": 1,
		"setup_completed_at": time.Now().UTC(),
	})
	staff := saveJournalRouteRecord(t, app, "users", map[string]any{
		"name": "Journal Clerk", "email": "clerk@example.test", "password": "Example!12345",
		"verified": true, "active": true,
	})
	member := saveJournalRouteRecord(t, app, "company_members", map[string]any{
		"company": company.Id, "user": staff.Id, "role": string(auth.RoleOwner), "active": true,
	})
	for _, doc := range policy.Options().RequiredLegalDocs {
		saveJournalRouteRecord(t, app, "legal_acceptances", map[string]any{
			"user": staff.Id, "document_key": doc.Key, "version": doc.Version,
			"accepted_at": time.Now().UTC(),
		})
	}
	otherCompany := saveJournalRouteRecord(t, app, "companies", map[string]any{
		"name": "Other company", "slug": "other-company", "active": true,
		"fiscal_year_start_month": 1, "setup_completed_at": time.Now().UTC(),
	})
	saveJournalRouteRecord(t, app, "accounts", map[string]any{
		"company": otherCompany.Id, "public_id": 3, "code": "1000", "name": "Other company cash",
		"type": "asset", "subtype": "bank", "normal_balance": "debit", "is_active": true,
	})
	token, err := staff.NewAuthToken()
	if err != nil {
		t.Fatal(err)
	}
	do := func(method, path, requestBody, authToken, key string, wantStatus int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(requestBody))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Idempotency-Key", key)
		if authToken != "" {
			req.Header.Set("Authorization", "Bearer "+authToken)
		}
		res := httptest.NewRecorder()
		mux.ServeHTTP(res, req)
		if res.Code != wantStatus {
			t.Fatalf("%s: status = %d, want %d; body=%s", path, res.Code, wantStatus, res.Body)
		}
		return res
	}
	const accounts = web.APIPrefix + "/companies/journal-fixture/accounts"
	const templates = web.APIPrefix + "/companies/journal-fixture/import-from-quickbooks/templates/"
	do(http.MethodGet, templates+"chart_of_accounts", "", "", "", http.StatusUnauthorized)
	do(http.MethodGet, web.APIPrefix+"/companies/other-company/import-from-quickbooks/templates/chart_of_accounts", "", token, "", http.StatusNotFound)
	do(http.MethodGet, templates+"setup", "", token, "", http.StatusNotFound)
	for _, step := range []string{
		"chart_of_accounts", "customers", "vendors", "items", "open_invoices", "open_bills",
		"general_ledger", "inventory_opening_balance", "fixed_assets", "trial_balance",
	} {
		response := do(http.MethodGet, templates+step, "", token, "", http.StatusOK)
		if response.Header().Get("Content-Disposition") != `attachment; filename="qb-import-`+step+`-template.csv"` ||
			response.Header().Get("Content-Type") != "text/csv; charset=UTF-8" ||
			response.Header().Get("Cache-Control") != "no-store" || response.Body.Len() == 0 {
			t.Fatalf("invalid template response for %s: %v", step, response.Header())
		}
		if step == "chart_of_accounts" && !strings.HasPrefix(response.Body.String(), "code,name,subtype,parent_code,description\n") {
			t.Fatalf("unexpected chart template: %s", response.Body)
		}
	}
	saveAccount := func(method, path, payload string, status int) ledger.AccountResult {
		t.Helper()
		response := do(method, path, payload, token, "", status)
		var result ledger.AccountResult
		if status < 300 {
			if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
				t.Fatal(err)
			}
		}
		return result
	}
	cash := saveAccount(http.MethodPost, accounts, `{"code":"1000","name":"Cash","subtype":"bank","active":true}`, http.StatusCreated)
	sales := saveAccount(http.MethodPost, accounts, `{"code":"4000","name":"Sales","subtype":"income","active":true}`, http.StatusCreated)
	if cash.ID != 1 || cash.Type != "asset" || sales.ID != 2 || sales.NormalBalance != "credit" {
		t.Fatalf("unexpected account results: cash=%+v sales=%+v", cash, sales)
	}
	salesPath := fmt.Sprintf("%s/%d", accounts, sales.ID)
	rename := fmt.Sprintf(`{"code":"4000","name":"Sales revenue","subtype":"income","active":true,"expected_updated":%q}`, sales.Updated)
	updatedSales := saveAccount(http.MethodPut, salesPath, rename, http.StatusOK)
	if updatedSales.Name != "Sales revenue" || updatedSales.Updated == sales.Updated {
		t.Fatalf("account update didn't advance: %+v", updatedSales)
	}
	stale := fmt.Sprintf(`{"code":"4000","name":"Stale rename","subtype":"income","active":true,"expected_updated":%q}`, sales.Updated)
	saveAccount(http.MethodPut, salesPath, stale, http.StatusConflict)

	const path = web.APIPrefix + "/companies/journal-fixture/journal-entries"
	create := fmt.Sprintf(`{"date":%q,"lines":[{"account_id":1,"debit_cents":1050},{"account_id":2,"credit_cents":1050}]}`, time.Now().UTC().Format(time.DateOnly))
	do(http.MethodPost, path, create, "", "create-key", http.StatusUnauthorized)
	response := do(http.MethodPost, path, create, token, "create-key", http.StatusCreated)
	var draft ledger.Result
	if err := json.Unmarshal(response.Body.Bytes(), &draft); err != nil {
		t.Fatal(err)
	}
	if draft.EntryID < 1 || draft.Revision < 1 || draft.Posted {
		t.Fatalf("unexpected draft response: %+v", draft)
	}
	postPath := fmt.Sprintf("%s/%d/actions/post", path, draft.EntryID)
	post := fmt.Sprintf(`{"revision":%d}`, draft.Revision)
	do(http.MethodPost, postPath, post, token, "post-key", http.StatusOK)
	do(http.MethodPost, postPath, post, token, "post-key", http.StatusOK)
	response = do(http.MethodGet, fmt.Sprintf("%s/%d", path, draft.EntryID), "", token, "", http.StatusOK)
	var detail struct {
		ID     int64 `json:"id"`
		Posted bool  `json:"posted"`
		Lines  []struct {
			AccountID   int64        `json:"account_id"`
			DebitCents  ledger.Cents `json:"debit_cents"`
			CreditCents ledger.Cents `json:"credit_cents"`
		} `json:"lines"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &detail); err != nil {
		t.Fatal(err)
	}
	if detail.ID != draft.EntryID || !detail.Posted || len(detail.Lines) != 2 ||
		detail.Lines[0].AccountID != 1 || detail.Lines[0].DebitCents != 1050 ||
		detail.Lines[1].AccountID != 2 || detail.Lines[1].CreditCents != 1050 {
		t.Fatalf("posted projection = %+v", detail)
	}
	response = do(http.MethodGet, path+"?q=JE-000001", "", token, "", http.StatusOK)
	if !strings.Contains(response.Body.String(), `"entry_no":"JE-000001"`) {
		t.Fatalf("journal number search failed: %s", response.Body)
	}
	do(http.MethodGet, accounts, "", "", "", http.StatusUnauthorized)
	var page struct {
		Items []struct {
			ID           int64 `json:"id"`
			BalanceCents int64 `json:"balance_cents"`
		} `json:"items"`
		NextAfter *int64 `json:"next_after"`
	}
	response = do(http.MethodGet, accounts, "", token, "", http.StatusOK)
	if err := json.Unmarshal(response.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 2 || page.Items[0].ID != 1 || page.Items[0].BalanceCents != 1050 ||
		page.Items[1].ID != 2 || page.Items[1].BalanceCents != 1050 || page.NextAfter != nil {
		t.Fatalf("unexpected account list: %s", response.Body)
	}
	const trialBalance = web.APIPrefix + "/companies/journal-fixture/ledger/trial-balance"
	do(http.MethodGet, trialBalance, "", token, "", http.StatusBadRequest)
	reportURL := trialBalance + "?as_of=" + time.Now().UTC().Format(time.DateOnly)
	response = do(http.MethodGet, reportURL, "", token, "", http.StatusOK)
	var report ledger.TrialBalance
	if err := json.Unmarshal(response.Body.Bytes(), &report); err != nil {
		t.Fatal(err)
	}
	if len(report.Accounts) != 2 || report.TotalDebitCents != 1050 || report.TotalCreditCents != 1050 {
		t.Fatalf("unexpected trial balance: %s", response.Body)
	}
	fiscalReportURL := strings.Replace(reportURL, "/ledger/trial-balance", "/reports/trial-balance", 1)
	response = do(http.MethodGet, fiscalReportURL, "", token, "", http.StatusOK)
	if err := json.Unmarshal(response.Body.Bytes(), &report); err != nil {
		t.Fatal(err)
	}
	if len(report.Accounts) != 2 || report.TotalDebitCents != 1050 || report.TotalCreditCents != 1050 {
		t.Fatalf("unexpected fiscal trial balance: %s", response.Body)
	}
	nextYear := time.Now().UTC().AddDate(1, 0, 0).Format(time.DateOnly)
	fiscalNextYear := strings.SplitN(fiscalReportURL, "?", 2)[0] + "?as_of=" + nextYear
	response = do(http.MethodGet, fiscalNextYear, "", token, "", http.StatusOK)
	if err := json.Unmarshal(response.Body.Bytes(), &report); err != nil {
		t.Fatal(err)
	}
	if len(report.Accounts) != 1 || report.Accounts[0].ID != cash.ID || report.TotalDebitCents != 1050 || report.TotalCreditCents != 0 {
		t.Fatalf("fiscal route did not reset income after year end: %s", response.Body)
	}
	chain, err := audit.Verify(app, company.Id)
	if err != nil {
		t.Fatal(err)
	}
	if !chain.OK || chain.CheckedRows != 7 || chain.FirstSequence != 1 || chain.LastSequence != 7 {
		t.Fatalf("chart changes and journal posting did not form one audit chain: %+v", chain)
	}
	member.Set("active", false)
	if err := app.Save(member); err != nil {
		t.Fatal(err)
	}
	do(http.MethodPost, postPath, post, token, "post-key", http.StatusNotFound)
	do(http.MethodGet, path, "", token, "", http.StatusNotFound)
	do(http.MethodGet, accounts, "", token, "", http.StatusNotFound)
	do(http.MethodGet, reportURL, "", token, "", http.StatusNotFound)
	do(http.MethodGet, fiscalReportURL, "", token, "", http.StatusNotFound)
	do(http.MethodGet, templates+"chart_of_accounts", "", token, "", http.StatusNotFound)
}

func saveJournalRouteRecord(t *testing.T, app core.App, collection string, fields map[string]any) *core.Record {
	t.Helper()
	col, err := app.FindCollectionByNameOrId(collection)
	if err != nil {
		t.Fatal(err)
	}
	record := core.NewRecord(col)
	record.Load(fields)
	// Test fixtures bypass companies.Service, which writes the migration
	// defaults. Payroll is on by default in the US port; without this every
	// seeded company would look as if an admin had switched payroll off.
	if collection == "companies" && col.Fields.GetByName(companies.FeaturePayroll) != nil {
		if _, set := fields[companies.FeaturePayroll]; !set {
			record.Set(companies.FeaturePayroll, true)
		}
	}
	if err := app.Save(record); err != nil {
		t.Fatalf("seed %s: %v", collection, err)
	}
	return record
}
