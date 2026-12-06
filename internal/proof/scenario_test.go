package proof

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/pocketbase/apis"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/pbtest"
	_ "github.com/compdani/lineledger/migrations"
)

func TestMain(m *testing.M) {
	code := m.Run()
	pbtest.Cleanup()
	os.Exit(code)
}

func proofApp(t *testing.T) *core.BaseApp {
	t.Helper()
	dir := t.TempDir()
	t.Setenv(proofDirectoryEnv, filepath.Join(dir, "proof"))
	app := core.NewBaseApp(core.BaseAppConfig{DataDir: pbtest.Dir(t)})
	if err := app.Bootstrap(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = app.ClearBootstrap() })
	app.Settings().Logs.MaxDays = 0
	if err := app.RunAppMigrations(); err != nil {
		t.Fatal(err)
	}
	return app
}

func TestGenerateThreeYearBundle(t *testing.T) {
	app := proofApp(t)
	manifest, err := Generate(t.Context(), app, TestOne, 3, time.Date(2026, 5, 30, 12, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	if !manifest.Passed {
		t.Fatalf("manifest failed: %+v", manifest.Checkpoints)
	}
	if len(manifest.Checkpoints) != 3 || manifest.Audit.Rows == 0 || !manifest.Audit.Passed {
		t.Fatalf("manifest = %+v", manifest)
	}
	if manifest.Company["name"] != "Proof Test Co." {
		t.Fatalf("company = %v", manifest.Company)
	}
	archive, err := zip.OpenReader(ZipPath(app, TestOne))
	if err != nil {
		t.Fatal(err)
	}
	defer archive.Close()
	names := map[string]bool{}
	for _, file := range archive.File {
		names[file.Name] = true
		if file.Name == "reports/trial-balance-2025-12-31.csv" {
			content, err := archive.Open(file.Name)
			if err != nil {
				t.Fatal(err)
			}
			raw, err := io.ReadAll(content)
			if err != nil {
				t.Fatal(err)
			}
			if err := content.Close(); err != nil {
				t.Fatal(err)
			}
			if !bytes.Contains(raw, []byte(",0.00\n")) {
				t.Fatal("a zero debit or credit must be printed as 0.00 in the CSV")
			}
		}
	}
	for _, want := range []string{
		"manifest.json",
		"source/journal-entries.csv",
		"source/invoices.csv",
		"reports/trial-balance-2025-12-31.pdf",
		"reports/trial-balance-2025-12-31.csv",
		"reports/balance-sheet-2025-12-31.csv",
		"reports/income-statement-2025-12-31.csv",
		"reports/ar-aging-2025-12-31.pdf",
		"reports/ap-aging-2025-12-31.pdf",
		"reports/open-invoices-2025-12-31.pdf",
		"reports/open-bills-2025-12-31.pdf",
		"reports/general-ledger-2023-01-01_to_2025-12-31.csv",
		"reports/general-ledger-2025-01-01_to_2025-12-31.pdf",
	} {
		if !names[want] {
			t.Fatalf("bundle is missing %q; got %v", want, names)
		}
	}
	if len(manifest.SourceFiles) == 0 || manifest.SourceFiles[0].SHA256 == "" {
		t.Fatalf("source hashes = %+v", manifest.SourceFiles)
	}
	// The fixture must never survive the run.
	var companies int
	if err := app.DB().NewQuery("SELECT COUNT(*) FROM companies WHERE slug LIKE 'proof-test%'").Row(&companies); err != nil {
		t.Fatal(err)
	}
	if companies != 0 {
		t.Fatalf("proof company survived: %d", companies)
	}
}

func TestGenerateImportedTrialBalanceAndQuickBooksScenarios(t *testing.T) {
	app := proofApp(t)
	imported, err := Generate(t.Context(), app, TestTwo, 0, time.Date(2026, 5, 30, 12, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	if !imported.Passed || len(imported.Checkpoints) != 1 || imported.Company["name"] != "Proof Import Co." {
		t.Fatalf("imported = %+v", imported)
	}
	for _, check := range imported.Checkpoints[0].Checks {
		if !check.Passed {
			t.Fatalf("imported check failed: %+v", check)
		}
	}
	sources := map[string]bool{}
	for _, source := range imported.SourceFiles {
		sources[source.Name] = true
	}
	if !sources["source/opening-trial-balance.csv"] {
		t.Fatalf("imported sources = %+v", sources)
	}

	replay, err := Generate(t.Context(), app, TestThree, 2, time.Date(2026, 5, 30, 12, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	if !replay.Passed || len(replay.Checkpoints) != 4 || replay.Company["name"] != "Proof QuickBooks Co." {
		t.Fatalf("replay = %+v", replay)
	}
	for _, check := range replay.Checkpoints[3].Checks {
		if !check.Passed {
			t.Fatalf("tie-out failed: %+v", check)
		}
	}
	extra := map[string]bool{}
	for _, source := range replay.SourceFiles {
		extra[source.Name] = true
	}
	if !extra["source/quickbooks-journal-2023.csv"] || !extra["source/quickbooks-chart-of-accounts.csv"] {
		t.Fatalf("replay sources = %+v", extra)
	}
}

func TestSourceAndReportBytesAreDeterministicAcrossRuns(t *testing.T) {
	app := proofApp(t)
	firstDir := filepath.Join(t.TempDir(), "proof-one")
	secondDir := filepath.Join(t.TempDir(), "proof-two")
	t.Setenv(proofDirectoryEnv, firstDir)
	first, err := Generate(t.Context(), app, TestOne, 2, time.Date(2026, 5, 30, 12, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	firstZip := readZip(t, ZipPath(app, TestOne))
	t.Setenv(proofDirectoryEnv, secondDir)
	second, err := Generate(t.Context(), app, TestOne, 2, time.Date(2026, 5, 31, 9, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	secondZip := readZip(t, ZipPath(app, TestOne))
	if len(first.SourceFiles) != len(second.SourceFiles) {
		t.Fatalf("source count changed: %d vs %d", len(first.SourceFiles), len(second.SourceFiles))
	}
	for index := range first.SourceFiles {
		if first.SourceFiles[index] != second.SourceFiles[index] {
			t.Fatalf("source %d is not deterministic: %+v vs %+v", index, first.SourceFiles[index], second.SourceFiles[index])
		}
	}
	if first.GeneratedAt == second.GeneratedAt {
		t.Fatal("generated_at did not change")
	}
	for name, contents := range firstZip {
		if name == "manifest.json" || strings.HasSuffix(name, ".pdf") {
			// fpdf enumerates internal font/image maps when writing object IDs;
			// its PDF bytes can vary with Go map order. The figures and rows are
			// deterministic (CSVs and source files are compared below).
			continue
		}
		if !bytes.Equal(contents, secondZip[name]) {
			t.Fatalf("%s is not byte-for-byte deterministic", name)
		}
	}
	if len(firstZip) != len(secondZip) {
		t.Fatalf("bundle file count changed: %d vs %d", len(firstZip), len(secondZip))
	}
}

func readZip(t *testing.T, path string) map[string][]byte {
	t.Helper()
	archive, err := zip.OpenReader(path)
	if err != nil {
		t.Fatal(err)
	}
	defer archive.Close()
	out := map[string][]byte{}
	for _, file := range archive.File {
		reader, err := file.Open()
		if err != nil {
			t.Fatal(err)
		}
		contents, err := io.ReadAll(reader)
		_ = reader.Close()
		if err != nil {
			t.Fatal(err)
		}
		out[file.Name] = contents
	}
	return out
}

func TestVerificationPageDataAndDownloadArePublicAndAllowlisted(t *testing.T) {
	app := proofApp(t)
	if _, err := Generate(t.Context(), app, TestOne, 1, time.Date(2026, 5, 30, 12, 0, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
	policy := access.New()
	router, err := apis.NewRouter(app)
	if err != nil {
		t.Fatal(err)
	}
	RegisterRoutes(router, policy)
	mux, err := router.BuildMux()
	if err != nil {
		t.Fatal(err)
	}
	do := func(path string) *httptest.ResponseRecorder {
		t.Helper()
		request := httptest.NewRequest(http.MethodGet, path, nil)
		response := httptest.NewRecorder()
		mux.ServeHTTP(response, request)
		return response
	}
	pageData := do("/api/lineledger/verification")
	if pageData.Code != http.StatusOK {
		t.Fatalf("verification data status = %d %s", pageData.Code, pageData.Body)
	}
	var payload struct {
		Manifests []Manifest `json:"manifests"`
	}
	if err := json.Unmarshal(pageData.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if len(payload.Manifests) != 1 || payload.Manifests[0].Key != TestOne {
		t.Fatalf("manifests = %+v", payload.Manifests)
	}
	if bytes.Contains(pageData.Body.Bytes(), []byte("proof+test-1@lineledger.test")) {
		t.Fatal("verification data leaked the proof runner email")
	}

	download := do("/verification/download/test-1")
	if download.Code != http.StatusOK || download.Header().Get("Content-Type") != "application/zip" {
		t.Fatalf("download = %d %q", download.Code, download.Header().Get("Content-Type"))
	}
	if got := download.Header().Get("Content-Disposition"); got != `attachment; filename="lineledger-proof-test-1.zip"` {
		t.Fatalf("disposition = %q", got)
	}
	body, err := io.ReadAll(download.Body)
	if err != nil || len(body) == 0 {
		t.Fatalf("download body: %d %v", len(body), err)
	}
	archive, err := zip.NewReader(bytes.NewReader(body), int64(len(body)))
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, file := range archive.File {
		if file.Name == "manifest.json" {
			found = true
		}
	}
	if !found {
		t.Fatal("downloaded zip has no manifest.json")
	}
	for _, path := range []string{"/verification/download/evil", "/verification/download/..%2f..%2fetc%2fpasswd", "/verification/download/test-9"} {
		if res := do(path); res.Code != http.StatusNotFound {
			t.Fatalf("%s status = %d, want 404", path, res.Code)
		}
	}
}
