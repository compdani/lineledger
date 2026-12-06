package auth

import (
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// The password limiter must admit exactly five guesses even when requests race.
// The HTTP tests cover the route; this proves the counter itself is atomic and
// is run under -race.
func TestPortalPasswordAttemptLimiterIsAtomic(t *testing.T) {
	appKey := fmt.Sprintf("test-app-%d", time.Now().UnixNano())
	company := "company"
	email := "racer@example.test"
	ip := "203.0.113.9"
	now := time.Now().UTC()
	t.Cleanup(func() { ClearPortalPasswordSignInAttempts(appKey, company, email, ip) })

	const attempts = 100
	var (
		wg      sync.WaitGroup
		allowed atomic.Int64
	)
	for i := 0; i < attempts; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ok, _ := TakePortalPasswordSignInAttempt(appKey, company, email, ip, now)
			if ok {
				allowed.Add(1)
			}
		}()
	}
	wg.Wait()

	if got := allowed.Load(); got != PortalPasswordAttemptLimit {
		t.Fatalf("admitted %d attempts, want %d", got, PortalPasswordAttemptLimit)
	}
	if ok, _ := TakePortalPasswordSignInAttempt(appKey, company, email, ip, now); ok {
		t.Fatal("limiter admitted a sixth attempt")
	}

	ClearPortalPasswordSignInAttempts(appKey, company, email, ip)
	if ok, _ := TakePortalPasswordSignInAttempt(appKey, company, email, ip, now); !ok {
		t.Fatal("successful sign-in did not clear the attempt budget")
	}
}
