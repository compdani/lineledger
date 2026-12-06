package postingtest

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/pocketbase/apis"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/ledger"
	"github.com/compdani/lineledger/internal/web"
	_ "github.com/compdani/lineledger/migrations"
)

func TestQuickBooksControlAccountsRoutes(t *testing.T) {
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
	web.RegisterQuickBooksControlAccounts(router, policy, service)
	mux, err := router.BuildMux()
	if err != nil {
		t.Fatal(err)
	}

	company := saveJournalRouteRecord(t, app, "companies", map[string]any{
		"name": "Control map fixture", "slug": "control-map", "active": true,
		"currency_code": "CAD", "timezone": "UTC", "fiscal_year_start_month": 1,
		"setup_completed_at": time.Now().UTC(),
	})
	staff := saveJournalRouteRecord(t, app, "users", map[string]any{
		"name": "Control Owner", "email": "control-owner@example.test", "password": "Example!12345",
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
	saveJournalRouteRecord(t, app, "companies", map[string]any{
		"name": "Other company", "slug": "other-control", "active": true,
		"fiscal_year_start_month": 1, "setup_completed_at": time.Now().UTC(),
	})
	saveJournalRouteRecord(t, app, "accounts", map[string]any{
		"company": company.Id, "public_id": 1, "code": "1100", "name": "Accounts Receivable",
		"type": "asset", "subtype": "accounts_receivable", "normal_balance": "debit", "is_system": true, "is_active": true,
	})
	saveJournalRouteRecord(t, app, "accounts", map[string]any{
		"company": company.Id, "public_id": 2, "code": "8802", "name": "Trade Receivables",
		"type": "asset", "subtype": "accounts_receivable", "normal_balance": "debit", "is_system": false, "is_active": true,
	})
	token, err := staff.NewAuthToken()
	if err != nil {
		t.Fatal(err)
	}

	do := func(method, path, body, authToken string, wantStatus int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if authToken != "" {
			req.Header.Set("Authorization", "Bearer "+authToken)
		}
		res := httptest.NewRecorder()
		mux.ServeHTTP(res, req)
		if res.Code != wantStatus {
			t.Fatalf("%s %s: status = %d, want %d; body=%s", method, path, res.Code, wantStatus, res.Body)
		}
		return res
	}

	const endpoint = web.APIPrefix + "/companies/control-map/import-from-quickbooks/control-accounts"
	do(http.MethodGet, endpoint, "", "", http.StatusUnauthorized)
	do(http.MethodGet, web.APIPrefix+"/companies/other-control/import-from-quickbooks/control-accounts", "", token, http.StatusNotFound)

	res := do(http.MethodGet, endpoint, "", token, http.StatusOK)
	var state ledger.ControlAccountsState
	if err := json.Unmarshal(res.Body.Bytes(), &state); err != nil {
		t.Fatal(err)
	}
	if len(state.Roles) != 9 || state.Mapping["accounts_receivable"] == nil || state.Mapping["accounts_receivable"].ID != 1 {
		t.Fatalf("unexpected initial state: %+v", state)
	}

	do(http.MethodPut, endpoint, `{"mapping":{"accounts_receivable":2,"accounts_payable":2}}`, token, http.StatusBadRequest)
	do(http.MethodPut, endpoint, `{"mapping":{"accounts_receivable":999}}`, token, http.StatusNotFound)

	res = do(http.MethodPut, endpoint, `{"mapping":{"accounts_receivable":2}}`, token, http.StatusOK)
	if err := json.Unmarshal(res.Body.Bytes(), &state); err != nil {
		t.Fatal(err)
	}
	if state.Mapping["accounts_receivable"] == nil || state.Mapping["accounts_receivable"].ID != 2 || !state.Mapping["accounts_receivable"].System {
		t.Fatalf("unexpected updated state: %+v", state)
	}

	member.Set("active", false)
	if err := app.Save(member); err != nil {
		t.Fatal(err)
	}
	do(http.MethodGet, endpoint, "", token, http.StatusNotFound)
	do(http.MethodPut, endpoint, `{"mapping":{"accounts_receivable":2}}`, token, http.StatusNotFound)
}
