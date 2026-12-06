package postingtest

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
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

func TestQuickBooksChartRoutesPreviewCommitAndAuthorize(t *testing.T) {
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
	web.RegisterQuickBooksChart(router, policy, service)
	web.RegisterAccountRoutes(router, policy, service)
	mux, err := router.BuildMux()
	if err != nil {
		t.Fatal(err)
	}

	company := saveJournalRouteRecord(t, app, "companies", map[string]any{
		"name": "Chart import fixture", "slug": "chart-import", "active": true,
		"currency_code": "CAD", "timezone": "UTC", "fiscal_year_start_month": 1,
		"setup_completed_at": time.Now().UTC(),
	})
	staff := saveJournalRouteRecord(t, app, "users", map[string]any{
		"name": "Chart Owner", "email": "chart-owner@example.test", "password": "Example!12345",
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
		"name": "Other chart company", "slug": "other-chart", "active": true,
		"fiscal_year_start_month": 1, "setup_completed_at": time.Now().UTC(),
	})
	token, err := staff.NewAuthToken()
	if err != nil {
		t.Fatal(err)
	}

	upload := func(path, filename, content, authToken string, wantStatus int) *httptest.ResponseRecorder {
		t.Helper()
		var body bytes.Buffer
		form := multipart.NewWriter(&body)
		if filename != "" {
			part, err := form.CreateFormFile("file", filename)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := part.Write([]byte(content)); err != nil {
				t.Fatal(err)
			}
		}
		if err := form.Close(); err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(http.MethodPost, path, &body)
		req.Header.Set("Content-Type", form.FormDataContentType())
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
	decode := func(res *httptest.ResponseRecorder) ledger.QuickBooksChartResult {
		t.Helper()
		var result ledger.QuickBooksChartResult
		if err := json.Unmarshal(res.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		return result
	}
	countAccounts := func() int {
		t.Helper()
		var n int
		if err := app.DB().NewQuery("SELECT COUNT(*) FROM accounts WHERE company = {:company}").
			Bind(map[string]any{"company": company.Id}).Row(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	const base = web.APIPrefix + "/companies/chart-import/import-from-quickbooks/chart/"
	const template = "code,name,subtype,parent_code,description\n" +
		"1000,Operating Bank,bank,,Main bank\n" +
		"1010,Savings,bank,1000,\n" +
		"4000,Sales,income,,\n"

	upload(base+"preview", "chart.csv", template, "", http.StatusUnauthorized)
	upload(web.APIPrefix+"/companies/other-chart/import-from-quickbooks/chart/preview", "chart.csv", template, token, http.StatusNotFound)
	upload(base+"apply", "chart.csv", template, token, http.StatusNotFound)
	upload(base+"preview", "", "", token, http.StatusBadRequest)

	noHeader := decode(upload(base+"preview", "chart.csv", "foo,bar\n1,2\n", token, http.StatusOK))
	if !noHeader.DryRun || len(noHeader.Errors) != 1 || noHeader.Errors[0].Row != 0 || noHeader.Summary.Errors != 1 {
		t.Fatalf("a headerless file must produce one file-level diagnostic: %+v", noHeader)
	}

	preview := decode(upload(base+"preview", "chart.csv", template, token, http.StatusOK))
	if !preview.DryRun || preview.Summary.Rows != 3 || preview.Summary.WouldCreate != 3 || len(preview.CreatedIDs) != 0 {
		t.Fatalf("unexpected preview: %+v", preview)
	}
	if got := countAccounts(); got != 0 {
		t.Fatalf("preview wrote %d accounts", got)
	}

	committed := decode(upload(base+"commit", "chart.csv", template, token, http.StatusOK))
	if committed.DryRun || committed.Summary.Created != 3 || len(committed.CreatedIDs) != 3 || committed.HasErrors() {
		t.Fatalf("unexpected commit: %+v", committed)
	}
	if got := countAccounts(); got != 3 {
		t.Fatalf("commit wrote %d accounts, want 3", got)
	}

	again := decode(upload(base+"commit", "chart.csv", template, token, http.StatusOK))
	if again.Summary.Created != 0 || again.Summary.SkippedExisting != 3 || countAccounts() != 3 {
		t.Fatalf("repeat commit must skip existing codes: %+v", again)
	}

	member.Set("active", false)
	if err := app.Save(member); err != nil {
		t.Fatal(err)
	}
	upload(base+"preview", "chart.csv", template, token, http.StatusNotFound)
	upload(base+"commit", "chart.csv", template, token, http.StatusNotFound)
}
