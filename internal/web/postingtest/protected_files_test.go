package postingtest

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/pocketbase/apis"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/filesystem"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/ledger"
	"github.com/compdani/lineledger/internal/web"
	_ "github.com/compdani/lineledger/migrations"
)

func TestProtectedQuickBooksFileRequiresCompanyAccess(t *testing.T) {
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
	policy.Register(app)
	router, err := apis.NewRouter(app)
	if err != nil {
		t.Fatal(err)
	}
	web.RegisterProtectedFileRoutes(router, policy)
	mux, err := router.BuildMux()
	if err != nil {
		t.Fatal(err)
	}

	save := func(collection string, fields map[string]any) *core.Record {
		t.Helper()
		col, err := app.FindCollectionByNameOrId(collection)
		if err != nil {
			t.Fatal(err)
		}
		rec := core.NewRecord(col)
		for name, value := range fields {
			rec.Set(name, value)
		}
		if err := app.Save(rec); err != nil {
			t.Fatalf("save %s: %v", collection, err)
		}
		return rec
	}
	company := save(auth.CollectionCompanies, map[string]any{
		"name": "Files", "slug": "files", "active": true, "currency_code": "CAD",
		"timezone": "UTC", "fiscal_year_start_month": 1, "setup_completed_at": time.Now().UTC(),
	})
	other := save(auth.CollectionCompanies, map[string]any{
		"name": "Other", "slug": "other", "active": true, "currency_code": "CAD",
		"timezone": "UTC", "fiscal_year_start_month": 1, "setup_completed_at": time.Now().UTC(),
	})
	staff := save(auth.CollectionUsers, map[string]any{
		"name": "Owner", "email": "files-owner@example.test", "password": "CorrectHorse9!",
		"verified": true, "active": true,
	})
	outsider := save(auth.CollectionUsers, map[string]any{
		"name": "Outsider", "email": "files-out@example.test", "password": "CorrectHorse9!",
		"verified": true, "active": true,
	})
	save(auth.CollectionCompanyMembers, map[string]any{
		"company": company.Id, "user": staff.Id, "role": string(auth.RoleOwner), "active": true,
	})
	save(auth.CollectionCompanyMembers, map[string]any{
		"company": other.Id, "user": outsider.Id, "role": string(auth.RoleOwner), "active": true,
	})
	for _, user := range []*core.Record{staff, outsider} {
		for _, doc := range policy.Options().RequiredLegalDocs {
			save(auth.CollectionLegalAcceptances, map[string]any{
				"user": user.Id, "document_key": doc.Key, "version": doc.Version, "accepted_at": time.Now().UTC(),
			})
		}
	}
	run := save("data_migration_runs", map[string]any{
		"company": company.Id, "mode": "opening_balance", "status": "in_progress",
		"current_step": 1, "revision": 1,
	})
	payload := []byte("account,balance\n1000,10\n")
	sum := sha256.Sum256(payload)
	file, err := filesystem.NewFileFromBytes(payload, "chart.csv")
	if err != nil {
		t.Fatal(err)
	}
	upload := save(ledger.CollectionQuickBooksUploads, map[string]any{
		"company": company.Id, "run": run.Id, "step": "chart_of_accounts",
		"filename": "chart.csv", "sha256": hex.EncodeToString(sum[:]), "size_bytes": len(payload),
		"file": file, "uploaded_by": staff.Id,
	})
	ownerToken, err := staff.NewAuthToken()
	if err != nil {
		t.Fatal(err)
	}
	otherToken, err := outsider.NewAuthToken()
	if err != nil {
		t.Fatal(err)
	}

	path := web.APIPrefix + "/companies/files/protected-files/" + ledger.CollectionQuickBooksUploads + "/" + upload.Id
	do := func(url, token string, want int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, url, nil)
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		res := httptest.NewRecorder()
		mux.ServeHTTP(res, req)
		if res.Code != want {
			t.Fatalf("%s status = %d, want %d; body=%s", url, res.Code, want, res.Body)
		}
		return res
	}
	do(path, "", http.StatusUnauthorized)
	do(web.APIPrefix+"/companies/other/protected-files/"+ledger.CollectionQuickBooksUploads+"/"+upload.Id, otherToken, http.StatusNotFound)
	do(web.APIPrefix+"/companies/files/protected-files/invoices/"+upload.Id, ownerToken, http.StatusNotFound)
	got := do(path, ownerToken, http.StatusOK)
	if !bytes.Equal(got.Body.Bytes(), payload) {
		t.Fatalf("file body = %q", got.Body.Bytes())
	}
	if got.Header().Get("Cache-Control") != "no-store" || !bytes.Contains([]byte(got.Header().Get("Content-Disposition")), []byte("chart.csv")) {
		t.Fatalf("headers = %v", got.Header())
	}

	native := "/api/files/" + ledger.CollectionQuickBooksUploads + "/" + upload.Id + "/" + upload.GetString("file")
	do(native, ownerToken, http.StatusNotFound)
}
