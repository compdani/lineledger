package postingtest

import (
	"bytes"
	"context"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/pocketbase/apis"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/jobs"
	"github.com/compdani/lineledger/internal/ledger"
	"github.com/compdani/lineledger/internal/web"
	_ "github.com/compdani/lineledger/migrations"
)

func TestQuickBooksReplayAndTrialBalanceRoutes(t *testing.T) {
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
	web.RegisterQuickBooksWizard(router, policy, service)
	web.RegisterQuickBooksReplay(router, policy, service)
	web.RegisterQuickBooksJobs(router, policy, service)
	web.RegisterQuickBooksTrialBalance(router, policy, service)
	mux, err := router.BuildMux()
	if err != nil {
		t.Fatal(err)
	}

	company := saveJournalRouteRecord(t, app, "companies", map[string]any{
		"name": "QB Replay HTTP Co", "slug": "qb-replay-http", "active": true,
		"currency_code": "CAD", "timezone": "UTC", "fiscal_year_start_month": 1,
		"setup_completed_at": time.Now().UTC(),
	})
	staff := saveJournalRouteRecord(t, app, "users", map[string]any{
		"name": "Replay Owner", "email": "replay-owner@example.test", "password": "Example!12345",
		"verified": true, "active": true,
	})
	member := saveJournalRouteRecord(t, app, "company_members", map[string]any{
		"company": company.Id, "user": staff.Id, "role": string(auth.RoleCustom), "active": true,
		"sections": []string{string(auth.SectionSettings), string(auth.SectionAccounting)},
	})
	for _, doc := range policy.Options().RequiredLegalDocs {
		saveJournalRouteRecord(t, app, "legal_acceptances", map[string]any{
			"user": staff.Id, "document_key": doc.Key, "version": doc.Version,
			"accepted_at": time.Now().UTC(),
		})
	}
	saveJournalRouteRecord(t, app, "accounts", map[string]any{
		"company": company.Id, "public_id": 9001, "code": "8801", "name": "Operating Account",
		"type": "asset", "subtype": "bank", "normal_balance": "debit", "is_active": true,
	})
	saveJournalRouteRecord(t, app, "accounts", map[string]any{
		"company": company.Id, "public_id": 9002, "code": "1300", "name": "Prepaid Expenses",
		"type": "asset", "subtype": "current_asset", "normal_balance": "debit", "is_active": true,
	})
	saveJournalRouteRecord(t, app, "accounts", map[string]any{
		"company": company.Id, "public_id": 9003, "code": "8810", "name": "Merchant Fees",
		"type": "expense", "subtype": "expense", "normal_balance": "debit", "is_active": true,
	})
	saveJournalRouteRecord(t, app, "accounts", map[string]any{
		"company": company.Id, "public_id": 9004, "code": "6040", "name": "Office Supplies",
		"type": "expense", "subtype": "expense", "normal_balance": "debit", "is_active": true,
	})
	saveJournalRouteRecord(t, app, "accounts", map[string]any{
		"company": company.Id, "public_id": 9005, "code": "2100", "name": "Credit Card",
		"type": "liability", "subtype": "credit_card", "normal_balance": "credit", "is_active": true,
	})
	saveJournalRouteRecord(t, app, "accounts", map[string]any{
		"company": company.Id, "public_id": 9006, "code": "4000", "name": "Sales",
		"type": "income", "subtype": "income", "normal_balance": "credit", "is_active": true,
	})
	saveJournalRouteRecord(t, app, "accounts", map[string]any{
		"company": company.Id, "public_id": 9007, "code": "4900", "name": "Other Income",
		"type": "income", "subtype": "other_income", "normal_balance": "credit", "is_active": true,
	})
	saveJournalRouteRecord(t, app, "accounts", map[string]any{
		"company": company.Id, "public_id": 9008, "code": "3000", "name": "Opening Balance Equity",
		"type": "equity", "subtype": "equity", "normal_balance": "credit", "is_active": true,
	})

	token, err := staff.NewAuthToken()
	if err != nil {
		t.Fatal(err)
	}

	fixture := func(parts ...string) []byte {
		t.Helper()
		all := append([]string{"..", "..", "..", "migration", "oracles", "fixtures", "quickbooks"}, parts...)
		b, err := os.ReadFile(filepath.Join(all...))
		if err != nil {
			t.Fatal(err)
		}
		return b
	}

	postMultipart := func(path, authToken string, fields map[string]string, files []struct {
		field, name string
		data        []byte
	}, wantStatus int) *httptest.ResponseRecorder {
		t.Helper()
		var body bytes.Buffer
		w := multipart.NewWriter(&body)
		for k, v := range fields {
			if err := w.WriteField(k, v); err != nil {
				t.Fatal(err)
			}
		}
		for _, f := range files {
			part, err := w.CreateFormFile(f.field, f.name)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := part.Write(f.data); err != nil {
				t.Fatal(err)
			}
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(http.MethodPost, path, &body)
		req.Header.Set("Content-Type", w.FormDataContentType())
		if authToken != "" {
			req.Header.Set("Authorization", "Bearer "+authToken)
		}
		res := httptest.NewRecorder()
		mux.ServeHTTP(res, req)
		if res.Code != wantStatus {
			t.Fatalf("%s: status=%d want=%d body=%s", path, res.Code, wantStatus, res.Body)
		}
		return res
	}

	const tbBase = web.APIPrefix + "/companies/qb-replay-http/import-from-quickbooks/trial-balance/"
	tbCSV := fixture("opening-balance", "trial-balance.csv")

	postMultipart(tbBase+"preview", "", map[string]string{"conversion_date": "2026-07-31"}, []struct {
		field, name string
		data        []byte
	}{{"file", "tb.csv", tbCSV}}, http.StatusUnauthorized)

	res := postMultipart(tbBase+"preview", token, map[string]string{"conversion_date": "2026-07-31"}, []struct {
		field, name string
		data        []byte
	}{{"file", "tb.csv", tbCSV}}, http.StatusOK)
	var tbRes ledger.QuickBooksTrialBalanceResult
	if err := json.Unmarshal(res.Body.Bytes(), &tbRes); err != nil {
		t.Fatal(err)
	}
	if !tbRes.DryRun || !tbRes.OK() || tbRes.Summary.Accepted != 6 || tbRes.Summary.PlugCents != 300000 {
		t.Fatalf("tb preview = %+v", tbRes)
	}

	res = postMultipart(tbBase+"commit", token, map[string]string{"conversion_date": "2026-07-31"}, []struct {
		field, name string
		data        []byte
	}{{"file", "tb.csv", tbCSV}}, http.StatusOK)
	if err := json.Unmarshal(res.Body.Bytes(), &tbRes); err != nil {
		t.Fatal(err)
	}
	if tbRes.DryRun || !tbRes.OK() || len(tbRes.CreatedIDs) != 1 {
		t.Fatalf("tb commit = %+v", tbRes)
	}

	const glBase = web.APIPrefix + "/companies/qb-replay-http/import-from-quickbooks/general-ledger/"
	req := httptest.NewRequest(http.MethodGet, web.APIPrefix+"/companies/qb-replay-http/import-from-quickbooks/run?mode=full_history", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	res = httptest.NewRecorder()
	mux.ServeHTTP(res, req)
	if res.Code != http.StatusOK {
		t.Fatalf("start full-history run: %d %s", res.Code, res.Body)
	}
	iifAcc := fixture("full-history-iif", "accounts.iif")
	iif2024 := fixture("full-history-iif", "transactions-2024.iif")
	iif2025 := fixture("full-history-iif", "transactions-2025.iif")

	preview := postMultipart(glBase+"preview", token, map[string]string{
		"source_format": "iif", "auto_create_accounts": "true",
	}, []struct {
		field, name string
		data        []byte
	}{
		{"files", "transactions-2024.iif", iif2024},
		{"files", "transactions-2025.iif", iif2025},
	}, http.StatusOK)
	var firstOnly ledger.QuickBooksReplayResult
	if err := json.Unmarshal(preview.Body.Bytes(), &firstOnly); err != nil {
		t.Fatal(err)
	}
	if !firstOnly.DryRun || firstOnly.Summary.Transactions != 7 {
		t.Fatalf("preview must parse only the first export: %+v", firstOnly.Summary)
	}

	res = postMultipart(glBase+"commit", token, map[string]string{
		"source_format":        "iif",
		"auto_create_accounts": "true",
	}, []struct {
		field, name string
		data        []byte
	}{
		{"files", "accounts.iif", iifAcc},
		{"files", "transactions-2024.iif", iif2024},
		{"files", "transactions-2025.iif", iif2025},
	}, http.StatusAccepted)
	var queued ledger.QuickBooksJobView
	if err := json.Unmarshal(res.Body.Bytes(), &queued); err != nil || queued.Status != ledger.JobStatusQueued {
		t.Fatalf("IIF HTTP enqueue = %+v, err=%v", queued, err)
	}
	found, err := jobs.RunOne(context.Background(), app, service.QuickBooksHandlers()[0])
	if err != nil || !found {
		t.Fatalf("IIF durable replay: found=%v err=%v", found, err)
	}
	var glRes ledger.QuickBooksReplayResult
	getReq := httptest.NewRequest(http.MethodGet, glBase+"jobs/"+queued.ID, nil)
	getReq.Header.Set("Authorization", "Bearer "+token)
	getRes := httptest.NewRecorder()
	mux.ServeHTTP(getRes, getReq)
	if getRes.Code != http.StatusOK {
		t.Fatalf("poll IIF replay: %d %s", getRes.Code, getRes.Body)
	}
	var finished ledger.QuickBooksJobView
	if err := json.Unmarshal(getRes.Body.Bytes(), &finished); err != nil {
		t.Fatal(err)
	}
	if finished.Status != ledger.JobStatusCompleted {
		t.Fatalf("IIF replay job = %+v", finished)
	}
	if err := json.Unmarshal(finished.Result, &glRes); err != nil {
		t.Fatal(err)
	}
	if glRes.DryRun || !glRes.OK() || glRes.Summary.Committed != 10 {
		t.Fatalf("IIF HTTP replay = %+v", glRes)
	}

	member.Set("sections", []string{string(auth.SectionAccounting)})
	if err := app.Save(member); err != nil {
		t.Fatal(err)
	}
	postMultipart(tbBase+"preview", token, map[string]string{"conversion_date": "2026-07-31"}, []struct {
		field, name string
		data        []byte
	}{{"file", "tb.csv", tbCSV}}, http.StatusForbidden)

	member.Set("active", false)
	if err := app.Save(member); err != nil {
		t.Fatal(err)
	}
	postMultipart(glBase+"preview", token, map[string]string{"source_format": "iif"}, []struct {
		field, name string
		data        []byte
	}{{"files", "transactions-2024.iif", iif2024}}, http.StatusNotFound)
	postMultipart(tbBase+"preview", token, map[string]string{"conversion_date": "2026-07-31"}, []struct {
		field, name string
		data        []byte
	}{{"file", "tb.csv", tbCSV}}, http.StatusNotFound)
}
