package web

import (
	"net/http"

	"ganigeorgiev.com/pocketbase/pocketbase/apis"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/router"
	"github.com/compdani/lineledger/internal/auth"
)

const PublicConfigPath = APIPrefix + "/public-config"

// RegisterPublicConfigRoutes exposes the browser-safe half of optional public
// configuration. The Turnstile site key is public by design; the secret key
// never leaves the server. The endpoint is inert when Turnstile is off.
func RegisterPublicConfigRoutes(r *router.Router[*core.RequestEvent], turnstile *auth.TurnstilePolicy) {
	r.GET(PublicConfigPath, func(e *core.RequestEvent) error {
		e.Response.Header().Set("Cache-Control", "no-store")
		return e.JSON(http.StatusOK, publicConfigView(turnstile))
	}).Bind(apis.SkipSuccessActivityLog())
}

func publicConfigView(turnstile *auth.TurnstilePolicy) map[string]any {
	enabled := turnstile.Active()
	siteKey := ""
	if enabled {
		siteKey = turnstile.PublicSiteKey()
	}
	return map[string]any{
		"turnstile": map[string]any{
			"enabled":  enabled,
			"site_key": siteKey,
		},
	}
}

// ContentSecurityPolicy builds the SPA policy. The Cloudflare challenge origin
// appears in script, frame and connect sources only while Turnstile is active,
// so an install that never configures it keeps the stricter policy.
func ContentSecurityPolicy(turnstile *auth.TurnstilePolicy) string {
	script := "script-src 'self'"
	connect := "connect-src 'self'"
	directives := []string{
		"default-src 'self'",
		"base-uri 'self'",
		"object-src 'none'",
		"frame-ancestors 'none'",
		"form-action 'self'",
		"img-src 'self' data:",
		"font-src 'self'",
		"style-src 'self' 'unsafe-inline'",
		script,
		connect,
	}
	if turnstile.Active() {
		const challenge = " https://challenges.cloudflare.com"
		directives[8] = script + challenge
		directives[9] = connect + challenge
		directives = append(directives, "frame-src 'self'"+challenge)
	}
	return joinCSP(directives)
}

func joinCSP(directives []string) string {
	out := ""
	for i, directive := range directives {
		if i > 0 {
			out += "; "
		}
		out += directive
	}
	return out
}
