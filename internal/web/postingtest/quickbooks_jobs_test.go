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

	"context"
	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/apis"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/jobs"
	"github.com/compdani/lineledger/internal/ledger"
	"github.com/compdani/lineledger/internal/web"
	_ "github.com/compdani/lineledger/migrations"
)

func TestQuickBooksReplayJobsRoutesEnqueueRunFenceAndAuthorize(t *testing.T) {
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
	web.RegisterQuickBooksJobs(router, policy, service)
	mux, err := router.BuildMux()
	if err != nil {
		t.Fatal(err)
	}

	companyA := saveJournalRouteRecord(t, app, "companies", map[string]any{
		"name": "Jobs Co A", "slug": "jobs-a", "active": true,
		"currency_code": "CAD", "timezone": "UTC", "fiscal_year_start_month": 1,
		"setup_completed_at": time.Now().UTC(),
	})
	companyB := saveJournalRouteRecord(t, app, "companies", map[string]any{
		"name": "Jobs Co B", "slug": "jobs-b", "active": true,
		"currency_code": "CAD", "timezone": "UTC", "fiscal_year_start_month": 1,
		"setup_completed_at": time.Now().UTC(),
	})
	staffA := saveJournalRouteRecord(t, app, "users", map[string]any{
		"name": "Jobs Owner A", "email": "jobs-a@example.test", "password": "Example!12345",
		"verified": true, "active": true,
	})
	saveJournalRouteRecord(t, app, "company_members", map[string]any{
		"company": companyA.Id, "user": staffA.Id, "role": string(auth.RoleOwner), "active": true,
	})
	for _, doc := range policy.Options().RequiredLegalDocs {
		saveJournalRouteRecord(t, app, "legal_acceptances", map[string]any{
			"user": staffA.Id, "document_key": doc.Key, "version": doc.Version,
			"accepted_at": time.Now().UTC(),
		})
	}
	_ = companyB
	tokenA, err := staffA.NewAuthToken()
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
			t.Fatalf("%s %s: status=%d want %d; body=%s", method, path, res.Code, wantStatus, res.Body)
		}
		return res
	}

	const baseA = web.APIPrefix + "/companies/jobs-a/import-from-quickbooks"
	const baseB = web.APIPrefix + "/companies/jobs-b/import-from-quickbooks"

	// Start full_history run and stage a protected journal CSV.
	doJSON(http.MethodGet, baseA+"/run?mode=full_history", "", tokenA, http.StatusOK)

	stageUpload := func() string {
		t.Helper()
		var body bytes.Buffer
		form := multipart.NewWriter(&body)
		_ = form.WriteField("step", "general_ledger")
		part, err := form.CreateFormFile("file", "journal.csv")
		if err != nil {
			t.Fatal(err)
		}
		_, _ = part.Write([]byte("Trans #,Type,Date,Num,Name,Memo,Account,Debit,Credit\n1,Deposit,2024-01-05,DEP-1,Ada,,1000 · Chequing,125.00,\n,,,,,,4000 · Sales,,125.00\n"))
		_ = form.Close()

		upReq := httptest.NewRequest(http.MethodPost, baseA+"/uploads", &body)
		upReq.Header.Set("Content-Type", form.FormDataContentType())
		upReq.Header.Set("Authorization", "Bearer "+tokenA)
		upRes := httptest.NewRecorder()
		mux.ServeHTTP(upRes, upReq)
		if upRes.Code != http.StatusCreated {
			t.Fatalf("stage upload: %d %s", upRes.Code, upRes.Body)
		}
		var staged struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(upRes.Body.Bytes(), &staged); err != nil {
			t.Fatal(err)
		}
		return staged.ID
	}
	stagedID := stageUpload()

	// Anonymous & cross-tenant enqueue rejected.
	payloadJSON := `{"upload_ids":["` + stagedID + `"],"source_format":"csv","auto_create_accounts":true}`
	doJSON(http.MethodPost, baseA+"/general-ledger/jobs", payloadJSON, "", http.StatusUnauthorized)
	doJSON(http.MethodPost, baseB+"/general-ledger/jobs", payloadJSON, tokenA, http.StatusNotFound)

	// Enqueue, poll, and run job.
	enqRes := doJSON(http.MethodPost, baseA+"/general-ledger/jobs", payloadJSON, tokenA, http.StatusCreated)
	var job ledger.QuickBooksJobView
	if err := json.Unmarshal(enqRes.Body.Bytes(), &job); err != nil || job.Status != ledger.JobStatusQueued {
		t.Fatalf("enqueued job = %+v, err=%v", job, err)
	}

	// Cross-tenant GET rejected.
	doJSON(http.MethodGet, baseB+"/general-ledger/jobs/"+job.ID, "", tokenA, http.StatusNotFound)

	found, err := jobs.RunOne(context.Background(), app, service.QuickBooksHandlers()[0])
	if err != nil || !found {
		t.Fatalf("durable replay worker: found=%v err=%v", found, err)
	}
	getRes := doJSON(http.MethodGet, baseA+"/general-ledger/jobs/"+job.ID, "", tokenA, http.StatusOK)
	var done ledger.QuickBooksJobView
	if err := json.Unmarshal(getRes.Body.Bytes(), &done); err != nil || done.Status != ledger.JobStatusCompleted || done.ProgressDone != 1 {
		t.Fatalf("completed job = %+v, err=%v", done, err)
	}

	// A cancelled job never runs. The completed replay removed its staged source,
	// so a new attempt starts from a fresh protected upload.
	payloadJSON = `{"upload_ids":["` + stageUpload() + `"],"source_format":"csv","auto_create_accounts":true}`
	second := doJSON(http.MethodPost, baseA+"/general-ledger/jobs", payloadJSON, tokenA, http.StatusCreated)
	var queued ledger.QuickBooksJobView
	if err := json.Unmarshal(second.Body.Bytes(), &queued); err != nil {
		t.Fatal(err)
	}
	doJSON(http.MethodPost, baseA+"/general-ledger/jobs/"+queued.ID+"/cancel", "", "", http.StatusUnauthorized)
	doJSON(http.MethodPost, baseB+"/general-ledger/jobs/"+queued.ID+"/cancel", "", tokenA, http.StatusNotFound)
	completedCancel := doJSON(http.MethodPost, baseA+"/general-ledger/jobs/"+job.ID+"/cancel", "", tokenA, http.StatusOK)
	if !strings.Contains(completedCancel.Body.String(), `"status":"completed"`) {
		t.Fatalf("completed job cancel changed it: %s", completedCancel.Body.String())
	}
	cancel := doJSON(http.MethodPost, baseA+"/general-ledger/jobs/"+queued.ID+"/cancel", "", tokenA, http.StatusOK)
	var canceled ledger.QuickBooksJobView
	if err := json.Unmarshal(cancel.Body.Bytes(), &canceled); err != nil || canceled.Status != ledger.JobStatusCanceled {
		t.Fatalf("canceled job = %+v, err=%v", canceled, err)
	}
	// The durable worker consumes the canceled intent without replaying it.
	found, err = jobs.RunOne(context.Background(), app, service.QuickBooksHandlers()[0])
	if err != nil || !found {
		t.Fatalf("consume canceled replay: found=%v err=%v", found, err)
	}
	getRes = doJSON(http.MethodGet, baseA+"/general-ledger/jobs/"+queued.ID, "", tokenA, http.StatusOK)
	var still ledger.QuickBooksJobView
	if err := json.Unmarshal(getRes.Body.Bytes(), &still); err != nil || still.Status != ledger.JobStatusCanceled {
		t.Fatalf("cancelled job ran = %+v, err=%v", still, err)
	}
	if n := countJournalRows(t, app, "journal_entries", companyA.Id); n != 1 {
		t.Fatalf("canceled replay wrote journals: got %d entries, want 1", n)
	}
}

func countJournalRows(t *testing.T, app core.App, table, companyID string) int {
	t.Helper()
	var count int
	if err := app.DB().NewQuery("SELECT COUNT(*) FROM " + table + " WHERE company = {:company}").
		Bind(dbx.Params{"company": companyID}).Row(&count); err != nil {
		t.Fatal(err)
	}
	return count
}
