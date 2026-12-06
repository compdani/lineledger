package scheduler

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	_ "ganigeorgiev.com/pocketbase/pocketbase/migrations"

	"github.com/compdani/lineledger/internal/pbtest"
	_ "github.com/compdani/lineledger/migrations"
)

func TestPriorAndFutureWindows(t *testing.T) {
	app := newSchedApp(t)
	company := newCompany(t, app, "Window Books", "window-books", true)
	idle := newCompany(t, app, "Idle Books", "idle-books", false)

	before := time.Date(2026, 11, 26, 3, 0, 0, 0, time.UTC)
	current, ok := MostRecentWindow(before)
	if !ok || current.On != "2026-11-25" || current.Start.Hour() != 4 {
		t.Fatalf("most recent window before 04:00 = %+v", current)
	}
	future := Window{On: "2026-11-26", Start: time.Date(2026, 11, 26, 4, 0, 0, 0, time.UTC)}
	older := Window{On: "2026-11-24", Start: time.Date(2026, 11, 24, 4, 0, 0, 0, time.UTC)}

	if err := EnqueueWindow(context.Background(), app, company.Id, future, before, Options{}); !errors.Is(err, ErrWindowNotDue) {
		t.Fatalf("future window error = %v", err)
	}
	if err := EnqueueWindow(context.Background(), app, company.Id, older, before, Options{}); !errors.Is(err, ErrWindowNotCurrent) {
		t.Fatalf("older window error = %v", err)
	}
	if err := EnqueueWindow(context.Background(), app, company.Id, current, before, Options{}); err != nil {
		t.Fatalf("enqueue prior window: %v", err)
	}
	if err := EnqueueWindow(context.Background(), app, company.Id, current, before, Options{}); err != nil {
		t.Fatalf("repeat enqueue prior window: %v", err)
	}
	if got := countRuns(t, app); got != 1 {
		t.Fatalf("runs after prior enqueue = %d, want 1", got)
	}
	prior := mustRun(t, app, company.Id, "2026-11-25")
	if prior.GetString("status") != StatusQueued {
		t.Fatalf("prior status = %s", prior.GetString("status"))
	}

	laterAt := time.Date(2026, 11, 26, 10, 0, 0, 0, time.UTC)
	after, err := Tick(context.Background(), app, laterAt, withNow(Options{}, laterAt))
	if err != nil {
		t.Fatalf("later tick: %v", err)
	}
	if after.Enqueued != 1 || after.Completed != 1 {
		t.Fatalf("later tick = %+v", after)
	}
	if got := countRuns(t, app); got != 2 {
		t.Fatalf("runs after later tick = %d, want the prior window and the current window", got)
	}
	superseded := mustRun(t, app, company.Id, "2026-11-25")
	if superseded.GetString("status") != StatusFailed || superseded.GetString("last_error") != supersededMessage {
		t.Fatalf("superseded prior run = status %s error %q", superseded.GetString("status"), superseded.GetString("last_error"))
	}
	currentRun := mustRun(t, app, company.Id, "2026-11-26")
	if currentRun.GetString("status") != StatusCompleted {
		t.Fatalf("current window status = %s", currentRun.GetString("status"))
	}
	if _, err := app.FindFirstRecordByFilter(CollectionScheduleRuns, "company = {:company}", dbx.Params{"company": idle.Id}); err == nil {
		t.Fatal("inactive company was scheduled")
	}
	if jobs := countCollection(t, app, "ll_jobs"); jobs != 0 {
		t.Fatalf("ll_jobs rows = %d", jobs)
	}
}

func TestRepeatedEnqueue(t *testing.T) {
	app := newSchedApp(t)
	company := newCompany(t, app, "Repeat Books", "repeat-books", true)
	now := time.Date(2026, 11, 26, 12, 0, 0, 0, time.UTC)
	window, _ := MostRecentWindow(now)

	var first, second TickResult
	var err error
	first, err = Tick(context.Background(), app, now, withNow(Options{}, now))
	if err != nil {
		t.Fatalf("first tick: %v", err)
	}
	second, err = Tick(context.Background(), app, now, withNow(Options{}, now))
	if err != nil {
		t.Fatalf("second tick: %v", err)
	}
	if first.Enqueued != 1 || first.Completed != 1 || second.Enqueued != 0 || second.Existing != 1 || second.Completed != 0 {
		t.Fatalf("first %+v second %+v", first, second)
	}
	if err := EnqueueWindow(context.Background(), app, company.Id, window, now, Options{}); err != nil {
		t.Fatalf("enqueue existing window: %v", err)
	}
	if got := countRuns(t, app); got != 1 {
		t.Fatalf("runs = %d, want 1", got)
	}
	run := mustRun(t, app, company.Id, window.On)
	if run.GetInt("attempt") != 1 || run.GetString("status") != StatusCompleted {
		t.Fatalf("run after repeat = status %s attempt %d", run.GetString("status"), run.GetInt("attempt"))
	}
}

func TestTwoClaimsAndExpiryFence(t *testing.T) {
	app := newSchedApp(t)
	company := newCompany(t, app, "Fence Books", "fence-books", true)
	now := time.Date(2026, 11, 26, 12, 0, 0, 0, time.UTC)
	window, _ := MostRecentWindow(now)
	opts := Options{Lease: time.Hour, WorkerID: "worker-a"}
	if err := EnqueueWindow(context.Background(), app, company.Id, window, now, opts); err != nil {
		t.Fatalf("enqueue: %v", err)
	}

	var wins atomic.Int32
	var first lease
	var mu sync.Mutex
	var wg sync.WaitGroup
	wg.Add(2)
	for i := 0; i < 2; i++ {
		go func() {
			defer wg.Done()
			held, claimed, err := claimNext(context.Background(), app, now, opts, window.On, nil)
			if err != nil {
				t.Errorf("parallel claim: %v", err)
				return
			}
			if !claimed {
				return
			}
			wins.Add(1)
			mu.Lock()
			first = held
			mu.Unlock()
		}()
	}
	wg.Wait()
	if wins.Load() != 1 || first.Token == "" || first.Attempt != 1 {
		t.Fatalf("parallel wins = %d lease = %+v", wins.Load(), first)
	}

	heldAgain, claimed, err := claimNext(context.Background(), app, now.Add(time.Minute), opts, window.On, nil)
	if err != nil || claimed || heldAgain.Token != "" {
		t.Fatalf("claim during live lease = claimed %v lease %+v err %v", claimed, heldAgain, err)
	}

	expiredAt := now.Add(opts.Lease + time.Second)
	second, claimed, err := claimNext(context.Background(), app, expiredAt, Options{Lease: time.Hour, WorkerID: "worker-b"}, window.On, nil)
	if err != nil || !claimed {
		t.Fatalf("claim after expiry = claimed %v err %v", claimed, err)
	}
	if second.Token == first.Token || second.Attempt != 2 || second.WorkerID != "worker-b" {
		t.Fatalf("replacement lease = %+v first token %s", second, first.Token)
	}

	err = complete(context.Background(), app, first, expiredAt, StatusFailed, failureMessage, `{"outcome":"failed"}`)
	if !errors.Is(err, ErrLeaseLost) {
		t.Fatalf("stale complete = %v", err)
	}
	still := mustRun(t, app, company.Id, window.On)
	if still.GetString("lease_token") != second.Token || still.GetString("status") != StatusRunning {
		t.Fatalf("row after stale complete = status %s token %s", still.GetString("status"), still.GetString("lease_token"))
	}

	status, lastError, body, _, runErr := runHeld(context.Background(), app, second, opts)
	if runErr != nil {
		t.Fatalf("run held lease: %v", runErr)
	}
	if err := complete(context.Background(), app, second, expiredAt.Add(time.Second), status, lastError, body); err != nil {
		t.Fatalf("owner complete: %v", err)
	}
	done := mustRun(t, app, company.Id, window.On)
	if done.GetString("status") != StatusCompleted || done.GetString("lease_token") != "" || done.GetInt("attempt") != 2 {
		t.Fatalf("finished run = status %s attempt %d token %q", done.GetString("status"), done.GetInt("attempt"), done.GetString("lease_token"))
	}
}

func TestDetectedDiscrepancy(t *testing.T) {
	app := newSchedApp(t)
	company := newCompany(t, app, "Mismatch Books", "mismatch-books", true)
	account := newAccount(t, app, company, 50)
	now := time.Date(2026, 11, 26, 12, 0, 0, 0, time.UTC)

	first, err := Tick(context.Background(), app, now, withNow(Options{}, now))
	if err != nil {
		t.Fatalf("tick: %v", err)
	}
	if first.Anomalies != 1 || first.Completed != 0 || first.Failed != 0 {
		t.Fatalf("tick = %+v", first)
	}
	run := mustRun(t, app, company.Id, "2026-11-26")
	if run.GetString("status") != StatusAnomaly || run.GetString("last_error") != "" || run.GetString("finished_at") == "" {
		t.Fatalf("anomaly run = status %s error %q finished %q", run.GetString("status"), run.GetString("last_error"), run.GetString("finished_at"))
	}
	var body map[string]any
	if err := json.Unmarshal([]byte(run.GetString("result")), &body); err != nil {
		t.Fatalf("result %q: %v", run.GetString("result"), err)
	}
	if body["outcome"] != StatusAnomaly || body["ledger_ok"] != false || body["audit_ok"] != true {
		t.Fatalf("result = %#v", body)
	}
	codes, _ := body["ledger_issue_codes"].([]any)
	if !containsCode(codes, "balance_cache_mismatch") {
		t.Fatalf("ledger codes = %#v", body["ledger_issue_codes"])
	}
	if got := reloadAccountBalance(t, app, account.Id); got != 50 {
		t.Fatalf("balance after check = %d, want 50", got)
	}

	secondAt := now.Add(time.Minute)
	second, err := Tick(context.Background(), app, secondAt, withNow(Options{}, secondAt))
	if err != nil {
		t.Fatalf("second tick: %v", err)
	}
	if second.Anomalies != 0 || second.Enqueued != 0 {
		t.Fatalf("second tick = %+v", second)
	}
	again := mustRun(t, app, company.Id, "2026-11-26")
	if again.GetInt("attempt") != run.GetInt("attempt") || again.GetString("status") != StatusAnomaly {
		t.Fatalf("repeat changed anomaly run to status %s attempt %d", again.GetString("status"), again.GetInt("attempt"))
	}
}

func TestRestartKeepsLeaseUntilExpiry(t *testing.T) {
	app := newSchedApp(t)
	company := newCompany(t, app, "Restart Books", "restart-books", true)
	now := time.Date(2026, 11, 26, 12, 0, 0, 0, time.UTC)
	window, _ := MostRecentWindow(now)
	opts := Options{Lease: 30 * time.Minute, WorkerID: "worker-before-restart"}
	if err := EnqueueWindow(context.Background(), app, company.Id, window, now, opts); err != nil {
		t.Fatalf("enqueue: %v", err)
	}
	held, claimed, err := claimNext(context.Background(), app, now, opts, window.On, nil)
	if err != nil || !claimed {
		t.Fatalf("claim before restart = claimed %v err %v", claimed, err)
	}

	earlyAt := now.Add(time.Minute)
	early, err := Tick(context.Background(), app, earlyAt, withNow(Options{WorkerID: "worker-after-restart", Lease: opts.Lease}, earlyAt))
	if err != nil {
		t.Fatalf("tick during lease: %v", err)
	}
	if early.Completed != 0 || early.Reclaimed != 0 || early.Failed != 0 || early.Anomalies != 0 {
		t.Fatalf("tick during live lease = %+v", early)
	}
	mid := mustRun(t, app, company.Id, window.On)
	if mid.GetString("status") != StatusRunning || mid.GetString("lease_token") != held.Token || mid.GetInt("attempt") != 1 || mid.GetString("worker_id") != "worker-before-restart" {
		t.Fatalf("run during lease = status %s attempt %d worker %s token changed %v", mid.GetString("status"), mid.GetInt("attempt"), mid.GetString("worker_id"), mid.GetString("lease_token") != held.Token)
	}

	laterAt := now.Add(opts.Lease + time.Second)
	later, err := Tick(context.Background(), app, laterAt, withNow(Options{WorkerID: "worker-after-expiry", Lease: opts.Lease}, laterAt))
	if err != nil {
		t.Fatalf("tick after expiry: %v", err)
	}
	if later.Completed != 1 || later.Reclaimed != 1 || later.Enqueued != 0 {
		t.Fatalf("tick after expiry = %+v", later)
	}
	done := mustRun(t, app, company.Id, window.On)
	if done.GetString("status") != StatusCompleted || done.GetInt("attempt") != 2 || countRuns(t, app) != 1 {
		t.Fatalf("restarted run = status %s attempt %d rows %d", done.GetString("status"), done.GetInt("attempt"), countRuns(t, app))
	}

	againAt := now.Add(2 * opts.Lease)
	again, err := Tick(context.Background(), app, againAt, withNow(Options{Lease: opts.Lease}, againAt))
	if err != nil {
		t.Fatalf("tick after completion: %v", err)
	}
	if again.Completed != 0 || again.Enqueued != 0 {
		t.Fatalf("tick after completion = %+v", again)
	}
	final := mustRun(t, app, company.Id, window.On)
	if final.GetInt("attempt") != 2 || final.GetString("status") != StatusCompleted {
		t.Fatalf("final run = status %s attempt %d", final.GetString("status"), final.GetInt("attempt"))
	}
}

func TestSanitizedFailureAndUnimplementedKind(t *testing.T) {
	app := newSchedApp(t)
	company := newCompany(t, app, "Failure Books", "failure-books", true)
	insertOtherKind(t, app, company.Id)
	now := time.Date(2026, 11, 26, 12, 0, 0, 0, time.UTC)
	opts := Options{
		MaxAttempts: 1,
		checker: func(context.Context, core.App, string) (checkResult, error) {
			return checkResult{}, errors.New("SELECT password FROM users WHERE token = 'secret'")
		},
	}
	result, err := Tick(context.Background(), app, now, withNow(opts, now))
	if err != nil {
		t.Fatalf("tick: %v", err)
	}
	if result.Failed != 1 || result.Completed != 0 {
		t.Fatalf("tick = %+v", result)
	}
	run := mustRun(t, app, company.Id, "2026-11-26")
	if run.GetString("status") != StatusFailed || run.GetString("last_error") != failureMessage || run.GetString("finished_at") == "" {
		t.Fatalf("failed run = status %s error %q finished %q", run.GetString("status"), run.GetString("last_error"), run.GetString("finished_at"))
	}
	if blob := run.GetString("result") + run.GetString("last_error"); strings.Contains(blob, "SELECT") || strings.Contains(blob, "password") || strings.Contains(blob, "secret") {
		t.Fatalf("stored outcome leaked checker error: %s", blob)
	}

	other := mustKind(t, app, "time_off_accrual")
	if other.GetString("status") != StatusQueued || other.GetInt("attempt") != 0 {
		t.Fatalf("unimplemented kind = status %s attempt %d", other.GetString("status"), other.GetInt("attempt"))
	}

	againAt := now.Add(time.Minute)
	again, err := Tick(context.Background(), app, againAt, withNow(opts, againAt))
	if err != nil {
		t.Fatalf("retry tick: %v", err)
	}
	if again.Failed != 0 || again.Completed != 0 {
		t.Fatalf("retry tick = %+v", again)
	}
	final := mustRun(t, app, company.Id, "2026-11-26")
	if final.GetInt("attempt") != 1 || final.GetString("status") != StatusFailed {
		t.Fatalf("exhausted run = status %s attempt %d", final.GetString("status"), final.GetInt("attempt"))
	}
}

func TestRegisterStartupCatchUp(t *testing.T) {
	app := newSchedApp(t)
	company := newCompany(t, app, "Startup Books", "startup-books", true)
	when := time.Date(2026, 11, 26, 15, 4, 0, 0, time.UTC)
	err := RegisterWith(app, Options{Now: func() time.Time { return when }})
	if err != nil {
		t.Fatalf("register: %v", err)
	}
	var found bool
	for _, job := range app.Cron().Jobs() {
		if job.Id() == CronJobID && job.Expression() == CronExpr {
			found = true
		}
	}
	if !found {
		t.Fatalf("cron jobs = %#v", app.Cron().Jobs())
	}
	col, err := app.FindCollectionByNameOrId(CollectionScheduleRuns)
	if err != nil {
		t.Fatal(err)
	}
	if col.ListRule != nil || col.ViewRule != nil || col.CreateRule != nil || col.UpdateRule != nil || col.DeleteRule != nil {
		t.Fatal("ll_schedule_runs API rules must stay locked")
	}
	statusField, ok := col.Fields.GetByName("status").(*core.SelectField)
	if !ok || !slices.Equal(statusField.Values, []string{StatusQueued, StatusRunning, StatusCompleted, StatusAnomaly, StatusFailed}) {
		t.Fatalf("status values = %#v", col.Fields.GetByName("status"))
	}
	run := mustRun(t, app, company.Id, "2026-11-26")
	if run.GetString("status") != StatusCompleted {
		t.Fatalf("startup run status = %s", run.GetString("status"))
	}
	if got := countRuns(t, app); got != 1 {
		t.Fatalf("startup runs = %d, want only the most recent window", got)
	}
}

func withNow(opts Options, now time.Time) Options {
	opts.Now = func() time.Time { return now.UTC() }
	return opts
}

func newSchedApp(t *testing.T) *core.BaseApp {
	t.Helper()
	app := core.NewBaseApp(core.BaseAppConfig{DataDir: pbtest.Dir(t)})
	if err := app.Bootstrap(); err != nil {
		t.Fatalf("bootstrap: %v", err)
	}
	t.Cleanup(func() { _ = app.ClearBootstrap() })
	if err := app.RunAppMigrations(); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if err := app.ReloadCachedCollections(); err != nil {
		t.Fatalf("reload collections: %v", err)
	}
	app.Settings().Logs.MaxDays = 0
	return app
}

func newCompany(t *testing.T, app core.App, name, slug string, active bool) *core.Record {
	t.Helper()
	col, err := app.FindCollectionByNameOrId("companies")
	if err != nil {
		t.Fatal(err)
	}
	rec := core.NewRecord(col)
	rec.Set("name", name)
	rec.Set("slug", slug)
	rec.Set("active", active)
	rec.Set("currency_code", "CAD")
	rec.Set("locale", "en")
	rec.Set("organization_type", "for_profit")
	rec.Set("fiscal_year_start_month", 1)
	rec.Set("timezone", "America/Toronto")
	rec.Set("setup_completed_at", time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	if err := app.Save(rec); err != nil {
		t.Fatalf("save company: %v", err)
	}
	return rec
}

func newAccount(t *testing.T, app core.App, company *core.Record, balance int) *core.Record {
	t.Helper()
	col, err := app.FindCollectionByNameOrId("accounts")
	if err != nil {
		t.Fatal(err)
	}
	rec := core.NewRecord(col)
	rec.Set("public_id", 910001)
	rec.Set("company", company.Id)
	rec.Set("code", "1000")
	rec.Set("name", "Operating Bank")
	rec.Set("type", "asset")
	rec.Set("subtype", "bank")
	rec.Set("normal_balance", "debit")
	rec.Set("is_active", true)
	rec.Set("balance_cents", balance)
	if err := app.Save(rec); err != nil {
		t.Fatalf("save account: %v", err)
	}
	return rec
}

func insertOtherKind(t *testing.T, app core.App, companyID string) {
	t.Helper()
	col, err := app.FindCollectionByNameOrId(CollectionScheduleRuns)
	if err != nil {
		t.Fatal(err)
	}
	rec := core.NewRecord(col)
	rec.Set("company", companyID)
	rec.Set("kind", "time_off_accrual")
	rec.Set("window_on", "2026-11-26")
	rec.Set("dedupe_key", "time_off_accrual:"+companyID+":2026-11-26")
	rec.Set("status", StatusQueued)
	rec.Set("attempt", 0)
	rec.Set("max_attempts", 3)
	rec.Set("available_at", "2026-11-26 04:00:00.000Z")
	rec.Set("result", map[string]any{})
	if err := app.Save(rec); err != nil {
		t.Fatalf("save unimplemented schedule row: %v", err)
	}
}

func mustRun(t *testing.T, app core.App, companyID, windowOn string) *core.Record {
	t.Helper()
	rec, err := app.FindFirstRecordByFilter(
		CollectionScheduleRuns,
		"company = {:company} && kind = {:kind} && window_on = {:window}",
		dbx.Params{"company": companyID, "kind": KindCompanyIntegrity, "window": windowOn},
	)
	if err != nil {
		t.Fatalf("find %s %s: %v", companyID, windowOn, err)
	}
	return rec
}

func mustKind(t *testing.T, app core.App, kind string) *core.Record {
	t.Helper()
	rec, err := app.FindFirstRecordByFilter(CollectionScheduleRuns, "kind = {:kind}", dbx.Params{"kind": kind})
	if err != nil {
		t.Fatalf("find kind %s: %v", kind, err)
	}
	return rec
}

func countRuns(t *testing.T, app core.App) int {
	t.Helper()
	return countCollection(t, app, CollectionScheduleRuns)
}

func countCollection(t *testing.T, app core.App, name string) int {
	t.Helper()
	records, err := app.FindRecordsByFilter(name, "", "", 0, 0)
	if err != nil {
		t.Fatalf("list %s: %v", name, err)
	}
	return len(records)
}

func reloadAccountBalance(t *testing.T, app core.App, id string) int {
	t.Helper()
	rec, err := app.FindRecordById("accounts", id)
	if err != nil {
		t.Fatal(err)
	}
	return rec.GetInt("balance_cents")
}

func containsCode(codes []any, want string) bool {
	for _, code := range codes {
		if code == want {
			return true
		}
	}
	return false
}
