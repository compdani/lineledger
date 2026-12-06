package auth

import (
	"fmt"
	"sync"
	"time"
)

// portalOTPRequestLimit mirrors Laravel's portal magic-link throttle: five
// requests per email and client address in a fifteen-minute window. PocketBase's
// native auth rate limit remains the outer per-IP guard; this adds the per-email
// budget Laravel had. The limiter is keyed by app instance as well, so tests and
// multiple apps in one process do not share buckets.
const (
	portalOTPRequestLimit  = 5
	portalOTPRequestWindow = 15 * time.Minute
)

type portalOTPRateLimiter struct {
	mu      sync.Mutex
	buckets map[string]portalOTPBucket
	lastGC  time.Time
}

type portalOTPBucket struct {
	resetAt time.Time
	count   int
}

var portalOTPRequests = &portalOTPRateLimiter{buckets: make(map[string]portalOTPBucket)}

// allow reports whether the request may proceed and, when refused, how long the
// caller should wait before retrying.
func (l *portalOTPRateLimiter) allow(key string, now time.Time) (bool, time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if now.Sub(l.lastGC) >= time.Minute || len(l.buckets) > 4096 {
		for bucketKey, bucket := range l.buckets {
			if !now.Before(bucket.resetAt) {
				delete(l.buckets, bucketKey)
			}
		}
		l.lastGC = now
	}

	bucket, exists := l.buckets[key]
	if !exists || !now.Before(bucket.resetAt) {
		bucket = portalOTPBucket{resetAt: now.Add(portalOTPRequestWindow)}
	}
	if bucket.count >= portalOTPRequestLimit {
		return false, bucket.resetAt.Sub(now)
	}
	bucket.count++
	l.buckets[key] = bucket
	return true, 0
}

func portalOTPRateKey(appKey, email, ip string) string {
	return fmt.Sprintf("%s|%s|%s", appKey, NormalizeEmail(email), ip)
}
