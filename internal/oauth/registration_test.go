package oauth

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestRegistrationLimitsAndRedirectOrigins(t *testing.T) {
	t.Setenv("MCP_REDIRECT_DOMAINS", "https://connector.example,https://books.example,*")
	allowed := redirectOrigins("https://books.example")
	for _, raw := range []string{
		"https://connector.example.evil.test/callback", "https://connector.example@evil.test/callback",
		"https://connector.example/callback#hash", "https://connector.example/callback?code=chosen",
		"https://books.example/login", "HTTPS://connector.example/callback",
	} {
		if validRedirect(raw, allowed) {
			t.Fatalf("Unexpected allowed callback: %s", raw)
		}
	}
	if !validRedirect("https://connector.example/callback?client=one", allowed) {
		t.Fatal("A registered callback with an ordinary query was rejected")
	}

	var limiter addressLimiter
	var accepted atomic.Int32
	var wg sync.WaitGroup
	now := time.Date(2026, time.November, 28, 0, 0, 0, 0, time.UTC)
	for range 80 {
		wg.Go(func() {
			if limiter.allow("192.0.2.10", now) {
				accepted.Add(1)
			}
		})
	}
	wg.Wait()
	if got := accepted.Load(); got != 20 {
		t.Fatalf("concurrent registration count = %d, want 20", got)
	}
	if !limiter.allow("192.0.2.11", now) || !limiter.allow("192.0.2.10", now.Add(time.Minute)) {
		t.Fatal("rate limiter did not scope and expire a window")
	}
}
