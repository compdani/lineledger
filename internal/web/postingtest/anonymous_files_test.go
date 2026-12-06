package postingtest

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/pocketbase/apis"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/filesystem"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	_ "github.com/compdani/lineledger/migrations"
)

// TestAnonymousNativeFileReadsAreRefused stores a real file in every
// file-bearing collection and requests it through PocketBase's native
// /api/files route with no session. Protected fields must 404 and the
// company logos and bank statement originals must not return bytes.
// The public verification evidence bundles are intentionally public and
// are not stored files in these collections, so they are out of scope.
func TestAnonymousNativeFileReadsAreRefused(t *testing.T) {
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
	mustFile := func(payload []byte, name string) *filesystem.File {
		t.Helper()
		file, err := filesystem.NewFileFromBytes(payload, name)
		if err != nil {
			t.Fatal(err)
		}
		return file
	}

	secret := []byte("ANON-PROBE-SECRET-BYTES")
	png := append([]byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}, secret...)
	company := save(auth.CollectionCompanies, map[string]any{
		"name": "Anon Probe Co", "slug": "anon-probe", "active": true, "currency_code": "USD",
		"timezone": "UTC", "fiscal_year_start_month": 1, "setup_completed_at": time.Now().UTC(),
		"logo": mustFile(png, "logo.png"),
	})
	// The staff collection deliberately has no avatar file field
	// (migrations_test.go), so there is no stored avatar to probe.
	_ = save(auth.CollectionUsers, map[string]any{
		"name": "Anon Owner", "email": "anon-owner@example.test", "password": "Example!12345",
		"verified": true, "active": true,
	})
	account := save("accounts", map[string]any{
		"company": company.Id, "public_id": 9101, "code": "1000", "name": "Cash",
		"type": "asset", "subtype": "bank", "normal_balance": "debit", "is_active": true,
	})
	bankImport := save("bank_statement_imports", map[string]any{
		"company": company.Id, "account": account.Id, "public_id": 9102,
		"source_format": "csv", "original_filename": "stmt.csv", "source_sha256": "a",
		"status": "uploaded", "file": mustFile(secret, "stmt.csv"),
	})
	attachment := save(access.CollectionAttachments, map[string]any{
		"company": company.Id, "attachable_type": "invoice", "attachable_id": 1,
		"file": mustFile(secret, "invoice.pdf"), "original_filename": "invoice.pdf",
		"mime_type": "application/pdf", "size_bytes": len(secret),
	})

	cases := []struct {
		collection string
		record     *core.Record
		field      string
	}{
		{auth.CollectionCompanies, company, "logo"},
		{"bank_statement_imports", bankImport, "file"},
		{access.CollectionAttachments, attachment, "file"},
	}
	for _, tc := range cases {
		stored := tc.record.GetString(tc.field)
		if stored == "" {
			t.Fatalf("%s.%s was not stored", tc.collection, tc.field)
		}
		path := "/api/files/" + tc.collection + "/" + tc.record.Id + "/" + stored
		req := httptest.NewRequest(http.MethodGet, path, nil)
		res := httptest.NewRecorder()
		mux.ServeHTTP(res, req)
		if res.Code == http.StatusOK || bytes.Contains(res.Body.Bytes(), secret) {
			t.Fatalf("anonymous native read %s = %d with secret bytes leaked", path, res.Code)
		}
	}
}
