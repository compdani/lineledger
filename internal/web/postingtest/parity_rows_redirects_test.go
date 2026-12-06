package postingtest

import (
	"net/http"
	"testing"
)

// TestParityRowsLegacyRedirects proves the two Laravel convenience redirects
// are permanent 308s on the Go router and land on the Vue destination paths.
func TestParityRowsLegacyRedirects(t *testing.T) {
	e := newParityEnv(t)
	cases := []struct {
		row    string
		from   string
		target string
	}{
		{"redirect.docs-to-getting-started", "/docs", "/docs/getting-started"},
		{"redirect.settings-to-profile", "/settings", "/settings/profile"},
	}
	for _, tc := range cases {
		t.Run(tc.row, func(t *testing.T) {
			e.t = t
			req := newJSONRequest(http.MethodGet, tc.from, "")
			res := e.doRaw(req)
			if res.Code != http.StatusPermanentRedirect {
				t.Fatalf("GET %s status = %d, want 308; body=%s", tc.from, res.Code, res.Body.String())
			}
			if location := res.Header().Get("Location"); location != tc.target {
				t.Fatalf("GET %s Location = %q, want %q", tc.from, location, tc.target)
			}
			if cache := res.Header().Get("Cache-Control"); cache != "no-store" {
				t.Fatalf("GET %s Cache-Control = %q", tc.from, cache)
			}
		})
	}
}
