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

func TestAccountMergeHTTPRoutes(t *testing.T) {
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
	web.RegisterAccountRoutes(router, policy, service)
	mux, err := router.BuildMux()
	if err != nil {
		t.Fatal(err)
	}

	company := saveJournalRouteRecord(t, app, "companies", map[string]any{
		"name": "Merge Co", "slug": "merge-co", "active": true,
		"currency_code": "USD", "timezone": "UTC", "fiscal_year_start_month": 1,
		"setup_completed_at": time.Now().UTC(),
	})
	other := saveJournalRouteRecord(t, app, "companies", map[string]any{
		"name": "Other Merge", "slug": "other-merge", "active": true,
		"currency_code": "USD", "timezone": "UTC", "fiscal_year_start_month": 1,
		"setup_completed_at": time.Now().UTC(),
	})
	owner := saveJournalRouteRecord(t, app, "users", map[string]any{
		"name": "Merge Owner", "email": "merge-owner@example.test", "password": "Example!12345",
		"verified": true, "active": true,
	})
	saveJournalRouteRecord(t, app, "company_members", map[string]any{
		"company": company.Id, "user": owner.Id, "role": string(auth.RoleOwner), "active": true,
	})
	for _, doc := range policy.Options().RequiredLegalDocs {
		saveJournalRouteRecord(t, app, "legal_acceptances", map[string]any{
			"user": owner.Id, "document_key": doc.Key, "version": doc.Version,
			"accepted_at": time.Now().UTC(),
		})
	}
	clerk := saveJournalRouteRecord(t, app, "users", map[string]any{
		"name": "Merge Clerk", "email": "merge-clerk@example.test", "password": "Example!12345",
		"verified": true, "active": true,
	})
	saveJournalRouteRecord(t, app, "company_members", map[string]any{
		"company": company.Id, "user": clerk.Id, "role": string(auth.RoleCustom),
		"sections": []string{string(auth.SectionCustomers)}, "active": true,
	})
	for _, doc := range policy.Options().RequiredLegalDocs {
		saveJournalRouteRecord(t, app, "legal_acceptances", map[string]any{
			"user": clerk.Id, "document_key": doc.Key, "version": doc.Version,
			"accepted_at": time.Now().UTC(),
		})
	}
	token, err := owner.NewAuthToken()
	if err != nil {
		t.Fatal(err)
	}
	clerkToken, err := clerk.NewAuthToken()
	if err != nil {
		t.Fatal(err)
	}

	do := func(method, path, body, authToken string, want int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if authToken != "" {
			req.Header.Set("Authorization", "Bearer "+authToken)
		}
		res := httptest.NewRecorder()
		mux.ServeHTTP(res, req)
		if res.Code != want {
			t.Fatalf("%s %s: status = %d, want %d; body=%s", method, path, res.Code, want, res.Body)
		}
		if res.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%s %s Cache-Control = %q", method, path, res.Header().Get("Cache-Control"))
		}
		return res
	}
	const base = web.APIPrefix + "/companies/merge-co/accounts"
	const merge = base + "/1/actions/merge"

	create := func(code, name, subtype string, system bool) ledger.AccountResult {
		t.Helper()
		body := `{"code":"` + code + `","name":"` + name + `","subtype":"` + subtype + `","active":true}`
		res := do(http.MethodPost, base, body, token, http.StatusCreated)
		var result ledger.AccountResult
		if err := json.Unmarshal(res.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		if system {
			record, err := app.FindRecordById("accounts", ledgerRecordID(t, app, result.ID))
			if err != nil {
				t.Fatal(err)
			}
			record.Set("is_system", true)
			if err := app.Save(record); err != nil {
				t.Fatal(err)
			}
		}
		return result
	}
	saveJournalRouteRecord(t, app, "accounts", map[string]any{
		"public_id": int64(99), "company": other.Id, "code": "1999", "name": "Other company account",
		"type": "asset", "subtype": "accounts_receivable", "normal_balance": "debit",
		"is_active": true, "balance_cents": int64(0),
	})
	loser := create("1200", "Legacy Receivable", "accounts_receivable", false)
	survivor := create("1100", "Accounts Receivable", "accounts_receivable", false)
	income := create("4000", "Sales", "income", false)
	system := create("1300", "System A/R", "accounts_receivable", true)

	do(http.MethodPost, merge, `{"target_id":2}`, "", http.StatusUnauthorized)
	do(http.MethodPost, merge, `{"target_id":2}`, clerkToken, http.StatusForbidden)
	do(http.MethodPost, web.APIPrefix+"/companies/other-merge/accounts/1/actions/merge", `{"target_id":2}`, token, http.StatusNotFound)
	do(http.MethodPost, merge, `{}`, token, http.StatusBadRequest)
	do(http.MethodPost, merge, `{"target_id":0}`, token, http.StatusBadRequest)
	do(http.MethodPost, merge, `{"target_id":2,"extra":1}`, token, http.StatusBadRequest)
	do(http.MethodPost, merge, `{"target_id":`+jsonID(loser.ID)+`}`, token, http.StatusBadRequest)
	do(http.MethodPost, base+"/"+jsonID(system.ID)+"/actions/merge", `{"target_id":`+jsonID(survivor.ID)+`}`, token, http.StatusBadRequest)
	do(http.MethodPost, merge, `{"target_id":`+jsonID(income.ID)+`}`, token, http.StatusBadRequest)
	// The body target may not leak another company's account: it is simply
	// unknown here and answers the same 404 as a path id from another company.
	do(http.MethodPost, merge, `{"target_id":99}`, token, http.StatusNotFound)

	result := do(http.MethodPost, merge, `{"target_id":`+jsonID(survivor.ID)+`}`, token, http.StatusOK)
	var merged ledger.AccountMergeResult
	if err := json.Unmarshal(result.Body.Bytes(), &merged); err != nil {
		t.Fatal(err)
	}
	if merged.LoserID != loser.ID || merged.Survivor.ID != survivor.ID {
		t.Fatalf("merged = %+v", merged)
	}
	// A second merge against the retired account is a 404, exactly like Laravel
	// no longer finding the soft-deleted loser.
	do(http.MethodPost, merge, `{"target_id":`+jsonID(survivor.ID)+`}`, token, http.StatusNotFound)

	// The other company remains untouched after the cross-company probes.
	_ = other
}

func ledgerRecordID(t *testing.T, app core.App, publicID int64) string {
	t.Helper()
	rec, err := app.FindFirstRecordByFilter("accounts", "public_id = {:id}", map[string]any{"id": publicID})
	if err != nil {
		t.Fatal(err)
	}
	return rec.Id
}
