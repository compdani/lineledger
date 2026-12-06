package web

import (
	"errors"
	"io/fs"
	"net/http"
	"net/url"
	"strings"

	"ganigeorgiev.com/pocketbase/pocketbase/apis"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/router"
)

const (
	// APIPrefix is the application API namespace. It is deliberately disjoint
	// from PocketBase's reserved /api/collections, /api/files, /api/health, and
	// operator /_/ routes.
	APIPrefix = "/api/lineledger"

	// LivenessPath is the dependency-free process liveness check.
	LivenessPath = APIPrefix + "/health/live"

	// ReadinessPath is the fail-closed traffic-readiness check.
	ReadinessPath = APIPrefix + "/health/ready"
)

// RegisterHealthRoutes mounts liveness and readiness under the application API
// prefix. The handlers stay anonymous because infrastructure probes do not
// authenticate; future auth middleware must not be bound globally at the router
// root.
func RegisterHealthRoutes(r *router.Router[*core.RequestEvent], liveness, readiness http.Handler) {
	// Laravel's framework health route (bootstrap/app.php health: '/up') answers
	// 200 with no dependencies. Keep it beside the richer probes so existing
	// load balancers and deploy scripts keep working.
	r.GET("/up", func(e *core.RequestEvent) error {
		e.Response.Header().Set("Content-Type", "text/plain; charset=utf-8")
		e.Response.Header().Set("Cache-Control", "no-store")
		e.Response.WriteHeader(http.StatusOK)
		_, err := e.Response.Write([]byte("OK"))
		return err
	}).Bind(apis.SkipSuccessActivityLog())
	r.GET(LivenessPath, apis.WrapStdHandler(liveness)).
		Bind(apis.SkipSuccessActivityLog())
	r.GET(ReadinessPath, apis.WrapStdHandler(readiness)).
		Bind(apis.SkipSuccessActivityLog())
}

// RegisterLegacyRedirects preserves Laravel's framework redirects that the
// Vue router also performs client-side. Serving them from the Go router keeps
// bookmarked /docs and /settings URLs working before the SPA loads.
func RegisterLegacyRedirects(r *router.Router[*core.RequestEvent]) {
	r.GET("/docs", legacyRedirect("/docs/getting-started")).
		Bind(apis.SkipSuccessActivityLog())
	r.GET("/settings", legacyRedirect("/settings/profile")).
		Bind(apis.SkipSuccessActivityLog())
}

func legacyRedirect(target string) func(*core.RequestEvent) error {
	return func(e *core.RequestEvent) error {
		e.Response.Header().Set("Cache-Control", "no-store")
		http.Redirect(e.Response, e.Request, target, http.StatusPermanentRedirect)
		return nil
	}
}

// RegisterSPA mounts the strict SPA handler as the router's GET catch-all. It
// must be called after the application has confirmed that built assets exist.
// Native PocketBase routes remain more specific and therefore still win.
func RegisterSPA(r *router.Router[*core.RequestEvent], fsys fs.FS, companyActions ...func(*core.RequestEvent) error) error {
	return RegisterSPAWithCSP(r, fsys, "", companyActions...)
}

// RegisterSPAWithCSP mounts the SPA with the given Content-Security-Policy on
// the application shell.
func RegisterSPAWithCSP(r *router.Router[*core.RequestEvent], fsys fs.FS, csp string, companyActions ...func(*core.RequestEvent) error) error {
	handler, err := NewSPAHandlerWithCSP(fsys, csp)
	if err != nil {
		return err
	}

	if r.HasRoute(http.MethodGet, "/{path...}") || r.HasRoute(http.MethodGet, "/") {
		return errors.New("web: an SPA catch-all route is already registered")
	}

	// Move the OAuth response into a navigation fragment before loading
	// assets, so the code and state cannot appear in subsequent referrers.
	r.GET(stripeCallbackPath, apis.WrapStdHandler(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.RawQuery != "" {
			query := req.URL.Query()
			fragment := url.Values{"state": {query.Get("state")}}
			if query.Get("error") != "" {
				fragment.Set("error", "cancelled")
			} else {
				fragment.Set("code", query.Get("code"))
			}
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("Referrer-Policy", "no-referrer")
			http.Redirect(w, req, stripeCallbackPath+"#"+fragment.Encode(), http.StatusSeeOther)
			return
		}
		handler.ServeHTTP(w, req)
	}))).Unbind(apis.DefaultActivityLoggerMiddlewareId)
	r.GET("/{path...}", func(e *core.RequestEvent) error {
		// A top-level wildcard slug pattern conflicts with PocketBase's
		// /_/ asset route in ServeMux. Dispatch this legacy URL inside the
		// existing fallback, after native routes have already matched.
		slug, rest, _ := strings.Cut(strings.TrimPrefix(e.Request.URL.Path, "/"), "/")
		if slug != "" && !isAPIPath(slug) && !isOperatorPath(slug) {
			e.Request.SetPathValue("slug", slug)
			if len(companyActions) > 0 && companyActions[0] != nil && rest == "settings/stripe/connect" {
				return companyActions[0](e)
			}
			if len(companyActions) > 1 && companyActions[1] != nil {
				afterPrefix, found := strings.CutPrefix(rest, "settings/backup-and-export/")
				id, trailing, slash := strings.Cut(afterPrefix, "/")
				if found && slash && id != "" && trailing == "download" {
					e.Request.SetPathValue("id", id)
					return companyActions[1](e)
				}
			}
		}
		handler.ServeHTTP(e.Response, e.Request)
		return nil
	}).
		Bind(apis.SkipSuccessActivityLog())

	return nil
}
