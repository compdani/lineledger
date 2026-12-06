package web

import (
	"encoding/json"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
)

const testIndexHTML = "<!doctype html><html><body>LineLedger SPA shell</body></html>"

func testWebFS() fstest.MapFS {
	return fstest.MapFS{
		"index.html": &fstest.MapFile{Data: []byte(testIndexHTML)},
		"assets/app-abc123.js": &fstest.MapFile{
			Data: []byte("console.log('LineLedger');"),
		},
		"assets/app-abc123.css": &fstest.MapFile{
			Data: []byte("body{color:#111}"),
		},
		"favicon.ico": &fstest.MapFile{Data: []byte("icon")},
		"robots.txt":  &fstest.MapFile{Data: []byte("User-agent: *\n")},
	}
}

func newTestSPA(t *testing.T) http.Handler {
	t.Helper()

	handler, err := NewSPAHandler(testWebFS())
	if err != nil {
		t.Fatalf("NewSPAHandler: %v", err)
	}

	return handler
}

func serveSPA(t *testing.T, handler http.Handler, method, target string) *httptest.ResponseRecorder {
	t.Helper()

	req := httptest.NewRequest(method, target, nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	return rec
}

func TestSPAServesShellForClientRoutes(t *testing.T) {
	handler := newTestSPA(t)

	for _, target := range []string{"/", "/invoices/42", "/invoices/42/", "/companies/acme/settings",
		"/acme/reports/reports.income-statement",
		"/acme/reports/reports.transactions?start=2026-01-01",
		"/acme/reports/print/reports.trial-balance",
		"/acme/reports/print/payroll.reports.register",
		"/invitations/abc.xyz/accept", "/auth/confirm-password-reset?token=abc.xyz",
		"/acme/report-groups/group.name/balance-sheet",
	} {
		t.Run(target, func(t *testing.T) {
			rec := serveSPA(t, handler, http.MethodGet, target)

			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want %d; body=%s", rec.Code, http.StatusOK, rec.Body.String())
			}
			if got := rec.Body.String(); got != testIndexHTML {
				t.Fatalf("body = %q, want SPA index", got)
			}
			if got := rec.Header().Get("Content-Type"); !strings.HasPrefix(got, "text/html") {
				t.Fatalf("Content-Type = %q, want text/html", got)
			}
			if got := rec.Header().Get("Cache-Control"); got != "no-cache" {
				t.Fatalf("Cache-Control = %q, want no-cache", got)
			}
		})
	}
}

func TestSPAServesHashedAssetsWithImmutableCaching(t *testing.T) {
	handler := newTestSPA(t)

	rec := serveSPA(t, handler, http.MethodGet, "/assets/app-abc123.js")

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
	}
	if got := rec.Body.String(); got != "console.log('LineLedger');" {
		t.Fatalf("body = %q", got)
	}
	if got := rec.Header().Get("Cache-Control"); got != "public, max-age=31536000, immutable" {
		t.Fatalf("Cache-Control = %q, want immutable asset cache", got)
	}
	if got := rec.Header().Get("Content-Type"); !strings.Contains(got, "javascript") {
		t.Fatalf("Content-Type = %q, want javascript", got)
	}
}

func TestSPAServesRootStaticFiles(t *testing.T) {
	handler := newTestSPA(t)

	for _, target := range []string{"/favicon.ico", "/robots.txt"} {
		t.Run(target, func(t *testing.T) {
			rec := serveSPA(t, handler, http.MethodGet, target)

			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
			}
			if got := rec.Body.String(); strings.Contains(got, testIndexHTML) {
				t.Fatalf("static file %s received the SPA index", target)
			}
		})
	}
}

func TestSPADoesNotFallbackForMissingStaticAssets(t *testing.T) {
	handler := newTestSPA(t)

	for _, target := range []string{
		"/assets/missing-abc.js",
		"/assets/missing.css",
		"/missing.png",
		"/manifest.webmanifest",
		"/acme/reports/reports.unknown",
		"/acme/reports/print/reports.audit-log",
		"/acme/reports/print/missing.js",
		"/acme/reports/missing.css",
		"/acme/reports/print/missing.png",
		"/acme/reports/.env",
		"/assets/reports/reports.income-statement",
		"/Acme/reports/reports.income-statement",
		"/not-reports/reports.income-statement",
		"/assets",
		"/assets/",
		"/.well-known/security.txt",
		"/.well-known/acme-challenge/token",
	} {
		t.Run(target, func(t *testing.T) {
			rec := serveSPA(t, handler, http.MethodGet, target)

			if rec.Code != http.StatusNotFound {
				t.Fatalf("status = %d, want %d; body=%s", rec.Code, http.StatusNotFound, rec.Body.String())
			}
			if strings.Contains(rec.Body.String(), testIndexHTML) {
				t.Fatalf("missing static asset %s received the SPA index", target)
			}
		})
	}
}

func TestSPAExcludesAPIRoutes(t *testing.T) {
	handler := newTestSPA(t)

	for _, target := range []string{
		"/api",
		"/api/",
		"/api/collections/users/records",
		"/api/lineledger/health/live",
		"/api/lineledger/unknown",
		"/api/files/token",
		"/api/health",
	} {
		t.Run(target, func(t *testing.T) {
			rec := serveSPA(t, handler, http.MethodGet, target)

			if rec.Code != http.StatusNotFound {
				t.Fatalf("status = %d, want %d; body=%s", rec.Code, http.StatusNotFound, rec.Body.String())
			}
			if strings.Contains(rec.Body.String(), testIndexHTML) {
				t.Fatalf("API path %s received the SPA index", target)
			}
			if got := rec.Header().Get("Content-Type"); !strings.HasPrefix(got, "application/json") {
				t.Fatalf("Content-Type = %q, want application/json", got)
			}

			var body map[string]any
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
				t.Fatalf("decode API error: %v", err)
			}
			if body["status"] != float64(http.StatusNotFound) {
				t.Fatalf("API error status = %v, want %d", body["status"], http.StatusNotFound)
			}
			if body["message"] == "" {
				t.Fatal("API error has no message")
			}
		})
	}
}

func TestSPAExcludesOperatorRoutes(t *testing.T) {
	handler := newTestSPA(t)

	for _, target := range []string{"/_", "/_/", "/_/collections", "/_/auth"} {
		t.Run(target, func(t *testing.T) {
			rec := serveSPA(t, handler, http.MethodGet, target)

			if rec.Code != http.StatusNotFound {
				t.Fatalf("status = %d, want %d; body=%s", rec.Code, http.StatusNotFound, rec.Body.String())
			}
			if strings.Contains(rec.Body.String(), testIndexHTML) {
				t.Fatalf("operator path %s received the SPA index", target)
			}
		})
	}
}

func TestSPARejectsTraversalPaths(t *testing.T) {
	handler := newTestSPA(t)

	for _, target := range []string{
		"/../secret.txt",
		"/assets/../../index.html",
		"/companies/../../secret.txt",
	} {
		t.Run(target, func(t *testing.T) {
			rec := serveSPA(t, handler, http.MethodGet, target)

			if rec.Code != http.StatusNotFound {
				t.Fatalf("status = %d, want %d; body=%s", rec.Code, http.StatusNotFound, rec.Body.String())
			}
			if strings.Contains(rec.Body.String(), testIndexHTML) {
				t.Fatalf("traversal path %s received the SPA index", target)
			}
		})
	}
}

func TestSPARedirectsExplicitIndexHTML(t *testing.T) {
	handler := newTestSPA(t)

	rec := serveSPA(t, handler, http.MethodGet, "/index.html?tenant=acme")

	if rec.Code != http.StatusMovedPermanently {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusMovedPermanently)
	}
	if got := rec.Header().Get("Location"); got != "/?tenant=acme" {
		t.Fatalf("Location = %q, want /?tenant=acme", got)
	}
}

func TestSPAHEADReturnsHeadersWithoutBody(t *testing.T) {
	handler := newTestSPA(t)

	rec := serveSPA(t, handler, http.MethodHead, "/assets/app-abc123.js")

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
	}
	if rec.Body.Len() != 0 {
		t.Fatalf("HEAD body = %q, want empty", rec.Body.String())
	}
	if got := rec.Header().Get("Cache-Control"); got != "public, max-age=31536000, immutable" {
		t.Fatalf("Cache-Control = %q, want immutable asset cache", got)
	}
}

func TestSPARejectsUnsupportedMethods(t *testing.T) {
	handler := newTestSPA(t)

	rec := serveSPA(t, handler, http.MethodPost, "/invoices/42")

	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusMethodNotAllowed)
	}
	if got := rec.Header().Get("Allow"); got != "GET, HEAD" {
		t.Fatalf("Allow = %q, want GET, HEAD", got)
	}
}

func TestNewSPAHandlerValidation(t *testing.T) {
	if _, err := NewSPAHandler(nil); err == nil {
		t.Fatal("NewSPAHandler(nil) succeeded, want error")
	}

	if _, err := NewSPAHandler(fstest.MapFS{}); err == nil {
		t.Fatal("NewSPAHandler without index succeeded, want error")
	}

	if _, err := NewSPAHandler(fstest.MapFS{
		"index.html": &fstest.MapFile{Mode: fs.ModeDir},
	}); err == nil {
		t.Fatal("NewSPAHandler with directory index succeeded, want error")
	}
}

func TestCleanRequestPath(t *testing.T) {
	tests := []struct {
		raw      string
		wantName string
		wantOK   bool
	}{
		{raw: "/", wantName: "", wantOK: true},
		{raw: "/invoices/42", wantName: "invoices/42", wantOK: true},
		{raw: "/invoices//42/", wantName: "invoices/42", wantOK: true},
		{raw: "/assets/../index.html", wantOK: false},
		{raw: "", wantName: "", wantOK: true},
		{raw: "relative/path", wantOK: false},
		{raw: "/../outside", wantOK: false},
		{raw: "/invoices/../../outside", wantOK: false},
		{raw: `/assets\..\index.html`, wantOK: false},
	}

	for _, tt := range tests {
		t.Run(tt.raw, func(t *testing.T) {
			name, ok := cleanRequestPath(tt.raw)
			if ok != tt.wantOK {
				t.Fatalf("cleanRequestPath(%q) ok = %v, want %v", tt.raw, ok, tt.wantOK)
			}
			if name != tt.wantName {
				t.Fatalf("cleanRequestPath(%q) = %q, want %q", tt.raw, name, tt.wantName)
			}
		})
	}
}
