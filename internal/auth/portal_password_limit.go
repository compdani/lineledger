package auth

import (
	"fmt"
	"sync"
	"time"
)

// Laravel throttles employee-portal password sign-in to five attempts per
// company, mailbox and client address in fifteen minutes. The same budget
// guards a signed-in password change, so a stolen session cannot brute-force
// the current password. The submitted address is counted even when no account
// has it. The attempt is recorded before any bcrypt comparison, so parallel
// guesses can never exceed the limit.
const (
	PortalPasswordAttemptLimit  = 5
	PortalPasswordAttemptWindow = 15 * time.Minute
)

type portalPasswordAttemptLimiter struct {
	mu      sync.Mutex
	buckets map[string]portalPasswordAttemptBucket
	lastGC  time.Time
}

type portalPasswordAttemptBucket struct {
	resetAt time.Time
	count   int
}

var portalPasswordAttempts = &portalPasswordAttemptLimiter{buckets: make(map[string]portalPasswordAttemptBucket)}

func (l *portalPasswordAttemptLimiter) take(key string, now time.Time) (bool, time.Duration) {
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
		bucket = portalPasswordAttemptBucket{resetAt: now.Add(PortalPasswordAttemptWindow)}
	}
	if bucket.count >= PortalPasswordAttemptLimit {
		return false, bucket.resetAt.Sub(now)
	}
	bucket.count++
	l.buckets[key] = bucket
	return true, 0
}

func (l *portalPasswordAttemptLimiter) clear(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.buckets, key)
}

func portalPasswordAttemptKey(appKey, scope, companyKey, email, ip string) string {
	return fmt.Sprintf("%s|%s|%s|%s|%s", appKey, scope, companyKey, NormalizeEmail(email), ip)
}

// TakePortalPasswordSignInAttempt records one sign-in guess and reports whether
// it may proceed. A refused call returns the remaining window.
func TakePortalPasswordSignInAttempt(appKey, companyKey, email, ip string, now time.Time) (bool, time.Duration) {
	return portalPasswordAttempts.take(
		portalPasswordAttemptKey(appKey, "signin", companyKey, email, ip), now)
}

// ClearPortalPasswordSignInAttempts forgets a successful sign-in's budget.
func ClearPortalPasswordSignInAttempts(appKey, companyKey, email, ip string) {
	portalPasswordAttempts.clear(
		portalPasswordAttemptKey(appKey, "signin", companyKey, email, ip))
}

// TakePortalPasswordChangeAttempt records one current-password check.
func TakePortalPasswordChangeAttempt(appKey, companyKey, email, ip string, now time.Time) (bool, time.Duration) {
	return portalPasswordAttempts.take(
		portalPasswordAttemptKey(appKey, "change", companyKey, email, ip), now)
}

// ClearPortalPasswordChangeAttempts forgets a successful password change.
func ClearPortalPasswordChangeAttempts(appKey, companyKey, email, ip string) {
	portalPasswordAttempts.clear(
		portalPasswordAttemptKey(appKey, "change", companyKey, email, ip))
}
