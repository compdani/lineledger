package auth

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	_ "github.com/compdani/lineledger/migrations"
)

func TestStaffLimitConcurrentAttemptsPersistenceAndCleanup(t *testing.T) {
	dir := t.TempDir()
	open := func() *core.BaseApp {
		t.Helper()
		app := core.NewBaseApp(core.BaseAppConfig{DataDir: dir})
		if err := app.Bootstrap(); err != nil {
			t.Fatal(err)
		}
		return app
	}
	app := open()
	if err := app.RunAppMigrations(); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Millisecond)
	bucket := staffLimit{key: "test-staff-limit", max: 5, window: time.Minute}
	var allowed atomic.Int32
	var requests sync.WaitGroup
	for range 20 {
		requests.Go(func() {
			retry, err := takeStaffLimits(app, now, bucket)
			if err != nil {
				t.Error(err)
			}
			if retry == 0 {
				allowed.Add(1)
			}
		})
	}
	requests.Wait()
	if got := allowed.Load(); got != 5 {
		t.Fatalf("allowed %d concurrent attempts, want 5", got)
	}
	if err := app.ClearBootstrap(); err != nil {
		t.Fatal(err)
	}
	app = open()
	t.Cleanup(func() { _ = app.ClearBootstrap() })
	if retry, err := takeStaffLimits(app, now.Add(15*time.Second), bucket); err != nil || retry != 45*time.Second {
		t.Fatalf("reopened budget = %s, %v, want 45 seconds", retry, err)
	}
	// The window ends by itself; the cleanup job is not needed for it.
	if retry, err := takeStaffLimits(app, now.Add(61*time.Second), bucket); err != nil || retry != 0 {
		t.Fatalf("budget after the window = %s, %v, want available", retry, err)
	}
	if _, err := app.NonconcurrentDB().NewQuery("UPDATE ll_staff_auth_limits SET expires_at = '2020-01-01 00:00:00.000Z'").Execute(); err != nil {
		t.Fatal(err)
	}
	if err := pruneStaffAuthLimits(app, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if n, err := app.CountRecords(CollectionStaffAuthLimits); err != nil || n != 0 {
		t.Fatalf("expired buckets remaining = %d, %v", n, err)
	}
	if retry, err := takeStaffLimits(app, now.Add(time.Minute), bucket); err != nil || retry != 0 {
		t.Fatalf("expired budget = %s, %v, want available", retry, err)
	}
}
