package web

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"ganigeorgiev.com/pocketbase/pocketbase/apis"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/router"
)

const (
	// CSPReportPath receives Content-Security-Policy violation reports. Browsers
	// post them without a session, so the route is public and never returns a
	// useful error body.
	CSPReportPath = "/csp-report"

	cspReportMaxBytes = 16 * 1024
	cspFieldMax       = 512
	cspMaxReports     = 20

	// Laravel throttles this unauthenticated route to 10 requests a minute per
	// IP. The limit is applied in-process so a hostile client cannot flood the
	// request log even when a proxy in front of the app is not rate limiting.
	cspReportsPerMinute = 10
	cspMaxBuckets       = 4096
)

// RegisterCSPReportRoutes mounts the unauthenticated CSP report sink. It always
// answers 204 and logs only an allowlisted, truncated subset of each report so
// the endpoint cannot be used as a log-flood or log-injection vector.
func RegisterCSPReportRoutes(r *router.Router[*core.RequestEvent]) {
	limiter := newCSPReportLimiter()
	r.POST(CSPReportPath, func(e *core.RequestEvent) error {
		return handleCSPReport(e, limiter)
	}).Bind(apis.SkipSuccessActivityLog())
}

type cspReportLimiter struct {
	mu        sync.Mutex
	buckets   map[string]cspBucket
	sweptAt   time.Time
	perMinute int
}

type cspBucket struct {
	resetAt time.Time
	count   int
}

func newCSPReportLimiter() *cspReportLimiter {
	return newMinuteLimiter(cspReportsPerMinute)
}

// newMinuteLimiter returns a fixed-window per-key limiter allowing perMinute
// requests per key each minute.
func newMinuteLimiter(perMinute int) *cspReportLimiter {
	return &cspReportLimiter{buckets: make(map[string]cspBucket), perMinute: perMinute}
}

// allow reports whether the caller may log another report this minute. It
// fails closed when the bucket table is full.
func (l *cspReportLimiter) allow(ip string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()

	if now.Sub(l.sweptAt) >= time.Minute {
		for key, bucket := range l.buckets {
			if !now.Before(bucket.resetAt) {
				delete(l.buckets, key)
			}
		}
		l.sweptAt = now
	}

	bucket, exists := l.buckets[ip]
	if !exists {
		if len(l.buckets) >= cspMaxBuckets {
			return false
		}
		bucket = cspBucket{resetAt: now.Add(time.Minute)}
	}
	if !now.Before(bucket.resetAt) {
		bucket = cspBucket{resetAt: now.Add(time.Minute)}
	}
	if bucket.count >= l.perMinute {
		return false
	}
	bucket.count++
	l.buckets[ip] = bucket
	return true
}

func handleCSPReport(e *core.RequestEvent, limiter *cspReportLimiter) error {
	// Never echo input or return a status that a caller can probe.
	e.Response.WriteHeader(http.StatusNoContent)
	if limiter != nil && !limiter.allow(cspReportIP(e), time.Now()) {
		return nil
	}

	body, err := io.ReadAll(http.MaxBytesReader(e.Response, e.Request.Body, cspReportMaxBytes))
	if err != nil || len(body) == 0 {
		return nil
	}
	var decoded any
	if err := json.Unmarshal(body, &decoded); err != nil {
		return nil
	}
	reports, ok := decoded.([]any)
	if !ok {
		reports = []any{decoded}
	}
	for index, item := range reports {
		if index >= cspMaxReports {
			break
		}
		report, ok := item.(map[string]any)
		if !ok {
			continue
		}
		source, ok := report["csp-report"].(map[string]any)
		if !ok {
			source, ok = report["body"].(map[string]any)
		}
		if !ok {
			source = report
		}
		fields := make(map[string]string, 6)
		for key, candidates := range map[string][]string{
			"document_uri":       {"document-uri", "documentURL"},
			"violated_directive": {"violated-directive", "effectiveDirective"},
			"blocked_uri":        {"blocked-uri", "blockedURL"},
			"source_file":        {"source-file", "sourceFile"},
			"line_number":        {"line-number", "lineNumber"},
			"disposition":        {"disposition"},
		} {
			for _, candidate := range candidates {
				value, present := source[candidate]
				if !present || value == nil {
					continue
				}
				fields[key] = truncateCSPValue(value)
				break
			}
		}
		if len(fields) > 0 {
			e.App.Logger().Info("csp-violation", "fields", fields)
		}
	}
	return nil
}

func cspReportIP(e *core.RequestEvent) string {
	if ip := strings.TrimSpace(e.RealIP()); ip != "" {
		return ip
	}
	return strings.TrimSpace(e.Request.RemoteAddr)
}

func truncateCSPValue(value any) string {
	var text string
	switch typed := value.(type) {
	case string:
		text = typed
	case float64, bool:
		text = jsonText(typed)
	default:
		text = jsonText(typed)
	}
	if len(text) > cspFieldMax {
		return text[:cspFieldMax]
	}
	return text
}

func jsonText(value any) string {
	encoded, err := json.Marshal(value)
	if err != nil {
		return ""
	}
	return string(encoded)
}
