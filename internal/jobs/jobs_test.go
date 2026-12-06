package jobs

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	_ "ganigeorgiev.com/pocketbase/pocketbase/migrations"
	"github.com/compdani/lineledger/internal/pbtest"
	_ "github.com/compdani/lineledger/migrations"
)

func testApp(t *testing.T) *core.BaseApp {
	t.Helper()
	app := core.NewBaseApp(core.BaseAppConfig{DataDir: pbtest.Dir(t)})
	if err := app.Bootstrap(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = app.ClearBootstrap() })
	if _, err := core.NewMigrationsRunner(app, core.AppMigrations).Up(); err != nil {
		t.Fatal(err)
	}
	return app
}

func TestIntentReceiptIsAtomicAndDeduplicates(t *testing.T) {
	app := testApp(t)
	intent := Intent{Kind: "provider.event", DedupeKey: "provider:one", Payload: map[string]int{"number": 2}}
	rollback := errors.New("force rollback")
	err := app.RunInTransaction(func(tx core.App) error {
		receipt, err := Receive(tx, intent)
		if err != nil || !receipt.Created {
			t.Fatalf("initial receive = %#v, %v", receipt, err)
		}
		if _, err := Enqueue(tx, Job, intent); err != nil {
			return err
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatal(err)
	}
	receipt, err := Receive(app, intent)
	if err != nil || !receipt.Created {
		t.Fatalf("receive after rollback = %#v, %v", receipt, err)
	}
	repeated, err := Receive(app, intent)
	if err != nil || repeated.Created || repeated.ID != receipt.ID {
		t.Fatalf("duplicate = %#v, %v", repeated, err)
	}
	queued, err := Enqueue(app, Job, intent)
	if err != nil || !queued.Created {
		t.Fatalf("enqueue after rollback = %#v, %v", queued, err)
	}
	intent.Payload = map[string]int{"number": 3}
	if _, err := Receive(app, intent); !errors.Is(err, ErrDedupeConflict) {
		t.Fatalf("changed ingress payload = %v", err)
	}
	if _, err := Enqueue(app, Job, intent); !errors.Is(err, ErrDedupeConflict) {
		t.Fatalf("changed job payload = %v", err)
	}
}

func TestConcurrentClaimsLeaseFencingAndRetryLimit(t *testing.T) {
	app := testApp(t)
	now := time.Now().UTC().Truncate(time.Second)
	clock := func() time.Time { return now }
	intent, err := Enqueue(app, Job, Intent{Kind: "calculate", DedupeKey: "calculate:one", AvailableAt: now, MaxAttempts: 2})
	if err != nil {
		t.Fatal(err)
	}
	claims := make(chan *Lease, 8)
	var workers sync.WaitGroup
	for range cap(claims) {
		workers.Go(func() {
			lease, err := claim(app, Job, "calculate", clock, time.Minute, false)
			if err != nil {
				t.Error(err)
			}
			if lease != nil {
				claims <- lease
			}
		})
	}
	workers.Wait()
	close(claims)
	if len(claims) != 1 {
		t.Fatalf("claims = %d, want 1", len(claims))
	}
	first := <-claims
	now = now.Add(30 * time.Second)
	if err := first.renew(time.Minute); err != nil {
		t.Fatal(err)
	}
	now = now.Add(30 * time.Second)
	if held, err := claim(app, Job, "calculate", clock, time.Minute, false); err != nil || held != nil {
		t.Fatalf("claim during renewed lease = %#v, %v", held, err)
	}
	now = now.Add(time.Minute)
	replacement, err := claim(app, Job, "calculate", clock, time.Minute, false)
	if err != nil || replacement == nil || replacement.Work().Attempt != 2 {
		t.Fatalf("replacement = %#v, %v", replacement, err)
	}
	if err := first.finish(nil); !errors.Is(err, ErrLeaseLost) {
		t.Fatalf("old lease completion = %v", err)
	}
	if err := replacement.finish(errors.New("secret provider error")); err != nil {
		t.Fatal(err)
	}
	rec, err := app.FindRecordById(string(Job), intent.ID)
	if err != nil {
		t.Fatal(err)
	}
	if rec.GetString("status") != "failed" || rec.GetString("last_error") != "work failed" {
		t.Fatalf("terminal status = %s, %s", rec.GetString("status"), rec.GetString("last_error"))
	}
	rejected := errors.New("unsafe")
	if err := Replay(app, Job, intent.ID, func(core.App, Work) error { return rejected }); !errors.Is(err, rejected) {
		t.Fatalf("replay safety check = %v", err)
	}
	if err := Replay(app, Job, intent.ID, func(core.App, Work) error { return nil }); err != nil {
		t.Fatal(err)
	}
	rec, err = app.FindRecordById(string(Job), intent.ID)
	if err != nil || rec.GetInt("attempts") != 0 || rec.GetString("status") != "queued" {
		t.Fatalf("replayed record = %#v, %v", rec, err)
	}
}

func TestOutboxExpiryPreservesDeliveryReceiptsAndQuarantinesAmbiguity(t *testing.T) {
	app := testApp(t)
	for _, tc := range []struct{ key, receipt, state, history string }{
		{"unknown", "", "failed", "ambiguous"},
		{"accepted", "provider-accepted", "delivered", "succeeded"},
	} {
		now := time.Now().UTC().Truncate(time.Second)
		clock := func() time.Time { return now }
		record, err := Enqueue(app, Outbox, Intent{Kind: "send", DedupeKey: tc.key, AvailableAt: now})
		if err != nil {
			t.Fatal(err)
		}
		lease, err := claim(app, Outbox, "send", clock, time.Minute, false)
		if err != nil || lease == nil {
			t.Fatalf("claim = %#v, %v", lease, err)
		}
		if err := lease.BeginDelivery(); err != nil {
			t.Fatal(err)
		}
		if tc.receipt != "" {
			if err := lease.RecordDelivery(tc.receipt); err != nil {
				t.Fatal(err)
			}
		}
		now = now.Add(2 * time.Minute)
		if lease, err := claim(app, Outbox, "send", clock, time.Minute, false); err != nil || lease != nil {
			t.Fatalf("expired delivery reclaimed = %#v, %v", lease, err)
		}
		rec, err := app.FindRecordById(string(Outbox), record.ID)
		if err != nil || rec.GetString("state") != tc.state {
			t.Fatalf("recovered outbox = %#v, %v", rec, err)
		}
		run, err := app.FindFirstRecordByData(runs, "lease_token", lease.token)
		if err != nil || run.GetString("state") != tc.history {
			t.Fatalf("recovered history = %#v, %v", run, err)
		}
	}
}

func TestDueWindowsAndBoundWorker(t *testing.T) {
	app := testApp(t)
	app.OnServe().Unbind("__pbCronStart__")
	at := time.Date(2026, 11, 27, 0, 30, 0, 0, time.UTC)
	schedule := Schedule{Kind: "daily", Hour: 2, Minute: 30}
	for range 2 {
		if err := schedule.EnqueueDue(app, at); err != nil {
			t.Fatal(err)
		}
	}
	want := time.Date(2026, 11, 26, 2, 30, 0, 0, time.UTC)
	done := make(chan Window, 2)
	var calls atomic.Int64
	err := Bind(app, 2, Handler{Queue: Job, Kind: schedule.Kind, Run: func(ctx context.Context, lease *Lease) error {
		window, err := lease.Work().Window()
		calls.Add(1)
		done <- window
		return err
	}})
	if err != nil {
		t.Fatal(err)
	}
	if err := app.OnServe().Trigger(&core.ServeEvent{App: app}); err != nil {
		t.Fatal(err)
	}
	select {
	case window := <-done:
		if !window.Start.Equal(want) {
			t.Fatalf("scheduled window = %s, want %s", window.Start, want)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("durable worker did not consume startup catch-up window")
	}
	if err := app.OnBootstrapClear().Trigger(&core.BootstrapEvent{App: app}); err != nil {
		t.Fatal(err)
	}
	rec, err := app.FindFirstRecordByData(string(Job), "kind", schedule.Kind)
	if err != nil || rec.GetString("status") != "completed" || calls.Load() != 1 {
		t.Fatalf("finished job = %#v, calls = %d, error = %v", rec, calls.Load(), err)
	}
}

// The start hook has one id, so a second pool would replace the first and
// everything it runs would stop.
func TestOnlyOneWorkerPoolPerApp(t *testing.T) {
	app := core.NewBaseApp(core.BaseAppConfig{DataDir: t.TempDir()})
	run := func(context.Context, *Lease) error { return nil }
	if err := Bind(app, 1, Handler{Queue: Job, Kind: "first", Run: run}); err != nil {
		t.Fatal(err)
	}
	if err := Bind(app, 1, Handler{Queue: Job, Kind: "second", Run: run}); err == nil {
		t.Fatal("a second worker pool was bound")
	}
}

// Provider events may arrive twice, out of order, or while a worker is killed
// after claiming but before writing. The receipt is the replay point: the same
// event id returns the original receipt, a later event is independently
// acceptable, and a killed claim can be reclaimed without the dead worker
// committing.
func TestProviderEventDrillsDuplicateOutOfOrderAndKilledWorker(t *testing.T) {
	app := testApp(t)
	now := time.Now().UTC().Truncate(time.Second)
	clock := func() time.Time { return now }

	first := Intent{Kind: "stripe.event", DedupeKey: "stripe:evt_1", Payload: map[string]string{"id": "evt_1"}}
	one, err := Receive(app, first)
	if err != nil || !one.Created {
		t.Fatalf("first receive = %#v, %v", one, err)
	}
	duplicate, err := Receive(app, first)
	if err != nil || duplicate.Created || duplicate.ID != one.ID {
		t.Fatalf("duplicate receive = %#v, %v", duplicate, err)
	}
	// A later event arriving first is not rejected because another id was seen.
	second := Intent{Kind: "stripe.event", DedupeKey: "stripe:evt_2", Payload: map[string]string{"id": "evt_2"}}
	two, err := Receive(app, second)
	if err != nil || !two.Created || two.ID == one.ID {
		t.Fatalf("out-of-order receive = %#v, %v", two, err)
	}

	// The first claim is the worker that gets killed. Its lease expires; a new
	// worker claims the same intent and the old lease cannot finish afterwards.
	queued, err := Enqueue(app, Job, Intent{Kind: "stripe.apply", DedupeKey: "stripe:apply:evt_1", AvailableAt: now})
	if err != nil {
		t.Fatal(err)
	}
	killed, err := claim(app, Job, "stripe.apply", clock, time.Minute, false)
	if err != nil || killed == nil {
		t.Fatalf("first claim = %#v, %v", killed, err)
	}
	now = now.Add(2 * time.Minute)
	replacement, err := claim(app, Job, "stripe.apply", clock, time.Minute, false)
	if err != nil || replacement == nil || replacement.Work().ID != queued.ID {
		t.Fatalf("replacement claim = %#v, %v", replacement, err)
	}
	if err := killed.finish(nil); !errors.Is(err, ErrLeaseLost) {
		t.Fatalf("dead worker completion = %v, want ErrLeaseLost", err)
	}
	if err := replacement.Transaction(func(core.App) error { return nil }); err != nil {
		t.Fatalf("replacement transaction = %v", err)
	}
	if err := replacement.finish(nil); err != nil {
		t.Fatal(err)
	}
	rec, err := app.FindRecordById(string(Job), queued.ID)
	if err != nil || rec.GetString("status") != "completed" || rec.GetInt("attempts") != 2 {
		t.Fatalf("completed work = %#v, %v", rec, err)
	}
}
