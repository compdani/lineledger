package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"ganigeorgiev.com/pocketbase/pocketbase/apis"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/auth"
)

func TestPublicConfigOnlyPublishesConfiguredTurnstileSiteKey(t *testing.T) {
	for _, tc := range []struct {
		name      string
		policy    *auth.TurnstilePolicy
		enabled   bool
		siteKeyOK bool
	}{
		{"unconfigured", &auth.TurnstilePolicy{}, false, false},
		{"kill switch", &auth.TurnstilePolicy{Enabled: false, SiteKey: "site", SecretKey: "secret"}, false, false},
		{"configured", &auth.TurnstilePolicy{Enabled: true, SiteKey: "site-key", SecretKey: "secret"}, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			view := publicConfigView(tc.policy)
			body, err := json.Marshal(view)
			if err != nil {
				t.Fatal(err)
			}
			var decoded struct {
				Turnstile struct {
					Enabled bool   `json:"enabled"`
					SiteKey string `json:"site_key"`
				} `json:"turnstile"`
			}
			if err := json.Unmarshal(body, &decoded); err != nil {
				t.Fatal(err)
			}
			if decoded.Turnstile.Enabled != tc.enabled {
				t.Fatalf("enabled = %v, want %v", decoded.Turnstile.Enabled, tc.enabled)
			}
			if tc.siteKeyOK && decoded.Turnstile.SiteKey != "site-key" {
				t.Fatalf("site key = %q", decoded.Turnstile.SiteKey)
			}
			if !tc.siteKeyOK && decoded.Turnstile.SiteKey != "" {
				t.Fatalf("site key leaked while inactive: %q", decoded.Turnstile.SiteKey)
			}
		})
	}
}

func TestContentSecurityPolicyAddsTurnstileOnlyWhenConfigured(t *testing.T) {
	off := ContentSecurityPolicy(&auth.TurnstilePolicy{})
	if strings.Contains(off, "challenges.cloudflare.com") || strings.Contains(off, "frame-src") {
		t.Fatalf("unconfigured CSP allows the challenge: %q", off)
	}
	on := ContentSecurityPolicy(&auth.TurnstilePolicy{Enabled: true, SiteKey: "site", SecretKey: "secret"})
	script := directiveValue(on, "script-src")
	frame := directiveValue(on, "frame-src")
	connect := directiveValue(on, "connect-src")
	for name, value := range map[string]string{"script-src": script, "frame-src": frame, "connect-src": connect} {
		if !strings.Contains(value, "https://challenges.cloudflare.com") {
			t.Fatalf("%s does not allow Turnstile: %q", name, on)
		}
	}
	if strings.Contains(directiveValue(on, "img-src"), "challenges.cloudflare.com") {
		t.Fatalf("unrelated directive widened: %q", on)
	}
}

func directiveValue(policy, name string) string {
	for _, directive := range strings.Split(policy, ";") {
		directive = strings.TrimSpace(directive)
		if strings.HasPrefix(directive, name+" ") {
			return strings.TrimPrefix(directive, name+" ")
		}
	}
	return ""
}

func TestSPAShellCarriesTheConfiguredCSP(t *testing.T) {
	fsys := fstest.MapFS{
		"index.html":    {Data: []byte("<html>app</html>")},
		"assets/app.js": {Data: []byte("console.log('app')")},
	}
	handler, err := NewSPAHandlerWithCSP(fsys, ContentSecurityPolicy(&auth.TurnstilePolicy{Enabled: true, SiteKey: "site", SecretKey: "secret"}))
	if err != nil {
		t.Fatal(err)
	}
	index := httptest.NewRecorder()
	handler.ServeHTTP(index, httptest.NewRequest(http.MethodGet, "/", nil))
	if !strings.Contains(index.Header().Get("Content-Security-Policy"), "challenges.cloudflare.com") {
		t.Fatalf("SPA shell CSP = %q", index.Header().Get("Content-Security-Policy"))
	}
	asset := httptest.NewRecorder()
	handler.ServeHTTP(asset, httptest.NewRequest(http.MethodGet, "/assets/app.js", nil))
	if asset.Header().Get("Content-Security-Policy") != "" {
		t.Fatalf("static asset carries a CSP header: %q", asset.Header().Get("Content-Security-Policy"))
	}
}

func TestPublicConfigRouteIsAnonymousAndNoStore(t *testing.T) {
	app := core.NewBaseApp(core.BaseAppConfig{DataDir: t.TempDir()})
	if err := app.Bootstrap(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = app.ClearBootstrap() })
	router, err := apis.NewRouter(app)
	if err != nil {
		t.Fatal(err)
	}
	RegisterPublicConfigRoutes(router, &auth.TurnstilePolicy{Enabled: true, SiteKey: "site", SecretKey: "secret"})
	mux, err := router.BuildMux()
	if err != nil {
		t.Fatal(err)
	}
	recorder := httptest.NewRecorder()
	mux.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, PublicConfigPath, nil))
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", recorder.Code, recorder.Body)
	}
	if recorder.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("cache header = %q", recorder.Header().Get("Cache-Control"))
	}
	if !strings.Contains(recorder.Body.String(), `"site_key":"site"`) {
		t.Fatalf("body = %s", recorder.Body)
	}
}
