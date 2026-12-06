package postingtest

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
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

func TestQuickBooksWizardAndIsolatedUploadsRoutes(t *testing.T) {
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
	if err := access.ValidateSchema(app); err != nil {
		t.Fatalf("ValidateSchema: %v", err)
	}

	router, err := apis.NewRouter(app)
	if err != nil {
		t.Fatal(err)
	}
	service := ledger.NewService(app, policy)
	web.RegisterQuickBooksWizard(router, policy, service)
	web.RegisterProtectedFileRoutes(router, policy)
	mux, err := router.BuildMux()
	if err != nil {
		t.Fatal(err)
	}

	companyA := saveJournalRouteRecord(t, app, "companies", map[string]any{
		"name": "Wizard Co A", "slug": "wizard-a", "active": true,
		"currency_code": "CAD", "timezone": "UTC", "fiscal_year_start_month": 1,
		"setup_completed_at": time.Now().UTC(),
	})
	companyB := saveJournalRouteRecord(t, app, "companies", map[string]any{
		"name": "Wizard Co B", "slug": "wizard-b", "active": true,
		"currency_code": "CAD", "timezone": "UTC", "fiscal_year_start_month": 1,
		"setup_completed_at": time.Now().UTC(),
	})
	staffA := saveJournalRouteRecord(t, app, "users", map[string]any{
		"name": "Wizard Owner A", "email": "wizard-a@example.test", "password": "Example!12345",
		"verified": true, "active": true,
	})
	staffB := saveJournalRouteRecord(t, app, "users", map[string]any{
		"name": "Wizard Owner B", "email": "wizard-b@example.test", "password": "Example!12345",
		"verified": true, "active": true,
	})
	memberA := saveJournalRouteRecord(t, app, "company_members", map[string]any{
		"company": companyA.Id, "user": staffA.Id, "role": string(auth.RoleOwner), "active": true,
	})
	saveJournalRouteRecord(t, app, "company_members", map[string]any{
		"company": companyB.Id, "user": staffB.Id, "role": string(auth.RoleOwner), "active": true,
	})
	for _, staff := range []*core.Record{staffA, staffB} {
		for _, doc := range policy.Options().RequiredLegalDocs {
			saveJournalRouteRecord(t, app, "legal_acceptances", map[string]any{
				"user": staff.Id, "document_key": doc.Key, "version": doc.Version,
				"accepted_at": time.Now().UTC(),
			})
		}
	}

	tokenA, err := staffA.NewAuthToken()
	if err != nil {
		t.Fatal(err)
	}
	tokenB, err := staffB.NewAuthToken()
	if err != nil {
		t.Fatal(err)
	}

	doJSON := func(method, path, body, authToken string, wantStatus int) *httptest.ResponseRecorder {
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

	const baseA = web.APIPrefix + "/companies/wizard-a/import-from-quickbooks"
	const baseB = web.APIPrefix + "/companies/wizard-b/import-from-quickbooks"

	// Anonymous and cross-tenant run access rejected.
	doJSON(http.MethodGet, baseA+"/run", "", "", http.StatusUnauthorized)
	doJSON(http.MethodGet, baseB+"/run", "", tokenA, http.StatusNotFound)

	// Start run on company A.
	res := doJSON(http.MethodGet, baseA+"/run?mode=full_history", "", tokenA, http.StatusOK)
	var run ledger.QuickBooksMigrationRun
	if err := json.Unmarshal(res.Body.Bytes(), &run); err != nil {
		t.Fatal(err)
	}
	if run.Mode != ledger.QuickBooksModeFullHistory || run.CurrentStep != 1 {
		t.Fatalf("unexpected run: %+v", run)
	}

	// Update setup and jump/skip.
	res = doJSON(http.MethodPatch, baseA+"/run/setup", `{"history_start_date":"2024-01-01","auto_create_accounts":true}`, tokenA, http.StatusOK)
	var saved ledger.QuickBooksMigrationRun
	if err := json.Unmarshal(res.Body.Bytes(), &saved); err != nil {
		t.Fatal(err)
	}
	// Saving Setup marks it done on the Review step.
	if setup, _ := saved.StepResults["setup"].(map[string]any); setup == nil || setup["committed_at"] == nil {
		t.Fatalf("setup not marked done: %+v", saved.StepResults)
	}
	doJSON(http.MethodPost, baseA+"/run/skip", `{"step":"customers"}`, tokenA, http.StatusOK)
	doJSON(http.MethodPost, baseA+"/run/step", `{"step":6}`, tokenA, http.StatusOK)

	// Stage a protected upload under company A.
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	if err := form.WriteField("step", "general_ledger"); err != nil {
		t.Fatal(err)
	}
	part, err := form.CreateFormFile("file", "journal-2024.csv")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = part.Write([]byte("Trans #,Type,Date,Account,Debit,Credit\n1,Deposit,2024-01-01,Cash,10.00,\n"))
	_ = form.Close()

	req := httptest.NewRequest(http.MethodPost, baseA+"/uploads", &body)
	req.Header.Set("Content-Type", form.FormDataContentType())
	req.Header.Set("Authorization", "Bearer "+tokenA)
	uploadRes := httptest.NewRecorder()
	mux.ServeHTTP(uploadRes, req)
	if uploadRes.Code != http.StatusCreated {
		t.Fatalf("stage upload: status=%d body=%s", uploadRes.Code, uploadRes.Body)
	}
	var staged struct {
		ID        string `json:"id"`
		SHA256    string `json:"sha256"`
		SizeBytes int64  `json:"size_bytes"`
	}
	if err := json.Unmarshal(uploadRes.Body.Bytes(), &staged); err != nil {
		t.Fatal(err)
	}
	if staged.ID == "" || len(staged.SHA256) != 64 || staged.SizeBytes == 0 {
		t.Fatalf("unexpected staged upload: %+v", staged)
	}

	// Company A can read its staged upload; company B cannot read company A's upload!
	doJSON(http.MethodGet, baseA+"/uploads/"+staged.ID, "", tokenA, http.StatusOK)
	doJSON(http.MethodGet, baseB+"/uploads/"+staged.ID, "", tokenB, http.StatusNotFound)
	doJSON(http.MethodGet, baseA+"/uploads/"+staged.ID, "", tokenB, http.StatusNotFound)

	filePath := web.APIPrefix + "/companies/wizard-a/protected-files/ll_quickbooks_uploads/" + staged.ID
	content := doJSON(http.MethodGet, filePath, "", tokenA, http.StatusOK).Body.Bytes()
	if !bytes.Contains(content, []byte("1,Deposit,2024-01-01,Cash,10.00,")) {
		t.Fatalf("expected staged journal bytes, got %q", content)
	}
	doJSON(http.MethodGet, filePath, "", "", http.StatusUnauthorized)
	doJSON(http.MethodGet, filePath, "", tokenB, http.StatusNotFound)
	stored, err := app.FindRecordById(ledger.CollectionQuickBooksUploads, staged.ID)
	if err != nil {
		t.Fatal(err)
	}
	doJSON(http.MethodGet, "/api/files/ll_quickbooks_uploads/"+staged.ID+"/"+stored.GetString("file"), "", "", http.StatusNotFound)

	// Native PocketBase collection endpoints stay strictly locked (forbidden).
	doJSON(http.MethodGet, "/api/collections/ll_quickbooks_uploads/records", "", tokenA, http.StatusForbidden)
	doJSON(http.MethodGet, "/api/collections/data_migration_runs/records", "", tokenA, http.StatusForbidden)

	// Finalize with explicit book lock at history_start_date.
	doJSON(http.MethodPost, baseA+"/run/finalize", `{"lock_books":true}`, tokenA, http.StatusOK)
	compA, _ := app.FindRecordById("companies", companyA.Id)
	if compA.GetString("lock_date") != "2024-01-01" {
		t.Fatalf("company A lock_date = %q, want 2024-01-01", compA.GetString("lock_date"))
	}

	// Revoked membership loses access immediately.
	memberA.Set("active", false)
	if err := app.Save(memberA); err != nil {
		t.Fatal(err)
	}
	doJSON(http.MethodGet, baseA+"/run", "", tokenA, http.StatusNotFound)
	doJSON(http.MethodGet, baseA+"/uploads", "", tokenA, http.StatusNotFound)
}
