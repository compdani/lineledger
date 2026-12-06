package maintenance

import (
	"net/http"
	"sync"
	"time"
)

// minuteLimiter mirrors Laravel's `throttle:60,1` on /health/fx: at most 60
// requests per client IP in a rolling minute. The probe is anonymous and reads
// the database, so an unthrottled endpoint is an easy amplification target.
type minuteLimiter struct {
	mu       sync.Mutex
	limit    int
	window   time.Duration
	attempts map[string][]time.Time
}

func newMinuteLimiter(limit int) *minuteLimiter {
	return &minuteLimiter{limit: limit, window: time.Minute, attempts: map[string][]time.Time{}}
}

// allow records an attempt and reports whether it is within the window.
func (l *minuteLimiter) allow(key string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	cutoff := now.Add(-l.window)
	existing := l.attempts[key]
	kept := existing[:0]
	for _, at := range existing {
		if at.After(cutoff) {
			kept = append(kept, at)
		}
	}
	if len(kept) >= l.limit {
		l.attempts[key] = kept
		return false
	}
	l.attempts[key] = append(kept, now)
	return true
}

func throttleResponse(w http.ResponseWriter) {
	w.Header().Set("Retry-After", "60")
	http.Error(w, "Too Many Requests", http.StatusTooManyRequests)
}
