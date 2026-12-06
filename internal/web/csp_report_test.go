package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/pocketbase/apis"
	"ganigeorgiev.com/pocketbase/pocketbase/tests"
)

func TestCSPReportRouteAlwaysAnswers204(t *testing.T) {
	app, err := tests.NewTestApp()
	if err != nil {
		t.Fatalf("create disposable PocketBase app: %v", err)
	}
	t.Cleanup(app.Cleanup)

	router, err := apis.NewRouter(app)
	if err != nil {
		t.Fatalf("build router: %v", err)
	}
	RegisterCSPReportRoutes(router)
	mux, err := router.BuildMux()
	if err != nil {
		t.Fatalf("build mux: %v", err)
	}

	cases := []struct {
		name string
		body string
	}{
		{name: "empty", body: ""},
		{name: "malformed", body: `{not json`},
		{name: "legacy", body: `{"csp-report":{"document-uri":"https://example.test/docs","violated-directive":"script-src"}}`},
		{name: "reporting api array", body: `[{"type":"csp-violation","body":{"documentURL":"https://example.test/","effectiveDirective":"script-src"}}]`},
		{name: "unknown fields ignored", body: `{"csp-report":{"msg":"<script>alert(1)</script>","document-uri":"x"}}`},
		{name: "oversized", body: `{"csp-report":{"document-uri":"` + strings.Repeat("a", cspReportMaxBytes+1024) + `"}}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, CSPReportPath, strings.NewReader(tc.body))
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)
			if rec.Code != http.StatusNoContent {
				t.Fatalf("status = %d, want %d; body=%s", rec.Code, http.StatusNoContent, rec.Body)
			}
			if rec.Body.Len() != 0 {
				t.Fatalf("body = %q, want empty", rec.Body)
			}
		})
	}
}

func TestCSPReportLimiterIsPerIPAndPerMinute(t *testing.T) {
	limiter := newCSPReportLimiter()
	now := time.Date(2026, 11, 27, 12, 0, 0, 0, time.UTC)
	for i := 0; i < cspReportsPerMinute; i++ {
		if !limiter.allow("203.0.113.10", now) {
			t.Fatalf("request %d of %d was refused", i+1, cspReportsPerMinute)
		}
	}
	if limiter.allow("203.0.113.10", now.Add(30*time.Second)) {
		t.Fatal("request over the per-minute limit was allowed")
	}
	if !limiter.allow("203.0.113.11", now.Add(30*time.Second)) {
		t.Fatal("another IP should have its own bucket")
	}
	if !limiter.allow("203.0.113.10", now.Add(time.Minute+time.Second)) {
		t.Fatal("a new minute should reset the bucket")
	}
}

func TestCSPReportLimiterFailsClosedWhenFull(t *testing.T) {
	limiter := newCSPReportLimiter()
	now := time.Date(2026, 11, 27, 12, 0, 0, 0, time.UTC)
	for i := 0; i < cspMaxBuckets; i++ {
		limiter.buckets[string(rune(i))] = cspBucket{resetAt: now.Add(time.Minute)}
	}
	if limiter.allow("203.0.113.99", now) {
		t.Fatal("a full bucket table must refuse a new IP")
	}
}

func TestTruncateCSPValue(t *testing.T) {
	long := strings.Repeat("x", cspFieldMax+50)
	if got := truncateCSPValue(long); len(got) != cspFieldMax {
		t.Fatalf("length = %d, want %d", len(got), cspFieldMax)
	}
	if got := truncateCSPValue(1.5); got != "1.5" {
		t.Fatalf("float = %q", got)
	}
	if got := truncateCSPValue(true); got != "true" {
		t.Fatalf("bool = %q", got)
	}
	if got := truncateCSPValue(map[string]any{"a": "b"}); got != `{"a":"b"}` {
		t.Fatalf("object = %q", got)
	}
}
