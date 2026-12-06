// Package scheduler is the first durable operator schedule: a restart-safe
// UTC 04:00 company integrity check.
//
// It stores one locked ll_schedule_runs row per company and window. The row is
// the dedupe key, the lease, and the visible outcome. An anomalous check queues
// the LedgerIntegrityAlert email on the durable outbox (never inline), so the
// 04:00 run reaches ops exactly like Laravel's scheduled command. Other Phase 4
// schedules are not registered and are never marked successful.
//
// Startup: call Register from OnServe, after PocketBase has applied migrations
// and before the serve hook returns. PocketBase starts app.Cron() later in
// that same hook. Register adds the cron job and immediately runs Tick so a
// process that was down at 04:00 UTC still covers the most recent window.
// Cron itself does not replay missed ticks.
//
//	app.OnServe().BindFunc(func(se *core.ServeEvent) error {
//		if err := scheduler.Register(se.App); err != nil {
//			return err
//		}
//		return se.Next()
//	})
package scheduler

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/types"
	"github.com/compdani/lineledger/internal/audit"
	"github.com/compdani/lineledger/internal/ledger"
	"github.com/compdani/lineledger/internal/maintenance"
)

const (
	// CollectionScheduleRuns is the locked collection of durable schedule runs.
	CollectionScheduleRuns = "ll_schedule_runs"

	// CronJobID is the PocketBase cron job id for the company integrity schedule.
	CronJobID = "ll_schedule_company_integrity"

	// CronExpr is 04:00 UTC every day. PocketBase cron defaults to UTC.
	CronExpr = "0 4 * * *"

	// KindCompanyIntegrity is the only kind this worker executes.
	KindCompanyIntegrity = "company_integrity"

	StatusQueued    = "queued"
	StatusRunning   = "running"
	StatusCompleted = "completed"
	StatusAnomaly   = "anomaly"
	StatusFailed    = "failed"

	defaultLease       = 2 * time.Minute
	defaultMaxAttempts = 3
	defaultWorkerID    = "ll-schedule-integrity"
	tickTimeout        = 2 * time.Minute

	failureMessage        = "company integrity check failed"
	companyMissingMessage = "company integrity check company was not found"
	supersededMessage     = "integrity window superseded before execution"
)

// Errors returned to callers. Check failures are stored on the run; they are
// not returned as these sentinels.
var (
	ErrInvalidApp       = errors.New("scheduler requires a PocketBase app")
	ErrWindowNotDue     = errors.New("integrity window is not due")
	ErrWindowNotCurrent = errors.New("integrity catch-up only keeps the most recent window")
	ErrLeaseLost        = errors.New("integrity lease is no longer owned")
)

// Window is one UTC 04:00 company integrity slot. On is the UTC calendar date
// of that instant and is the per-company dedupe day.
type Window struct {
	On    string
	Start time.Time
}

// Options configures one worker. Zero values select the production defaults.
// Now, when set, is the clock Register uses for its startup catch-up and for
// later cron firings, and the clock Tick uses when it finishes a lease.
// When Now is nil, Tick selects the window from its now argument and checks
// the lease deadline against the wall clock at finish. A worker that outlives
// its lease cannot complete, and a replacement's token cannot be overwritten.
type Options struct {
	WorkerID    string
	Lease       time.Duration
	MaxAttempts int
	Now         func() time.Time

	// checker replaces the ledger and audit reads. Production leaves it nil.
	// Tests use it to force a sanitized failure. It cannot mark an arbitrary
	// kind successful; claim still accepts only company_integrity.
	checker checker
}

type checker func(context.Context, core.App, string) (checkResult, error)

type checkResult struct {
	Ledger      *ledger.IntegrityReport
	Audit       *audit.Report
	Anomaly     bool
	LedgerCodes []string
	AuditCodes  []string
}

// TickResult counts what one catch-up pass did. A company whose most recent
// window is already queued, running, or terminal increments Existing.
type TickResult struct {
	Enqueued  int
	Existing  int
	Completed int
	Anomalies int
	Failed    int
	Reclaimed int
}

type lease struct {
	ID          string
	CompanyID   string
	WindowOn    string
	Token       string
	Attempt     int
	MaxAttempts int
	WorkerID    string
}

// MostRecentWindow returns the latest 04:00 UTC instant that is due at now.
// A clock before today's 04:00 UTC resolves to the previous day's window.
// Later missed days are not returned; catch-up runs only this window.
func MostRecentWindow(now time.Time) (Window, bool) {
	if now.IsZero() {
		return Window{}, false
	}
	now = now.UTC()
	start := time.Date(now.Year(), now.Month(), now.Day(), 4, 0, 0, 0, time.UTC)
	if now.Before(start) {
		start = start.AddDate(0, 0, -1)
	}
	return Window{On: start.Format("2006-01-02"), Start: start}, true
}

// DedupeKey is the unique per-company, per-window operation key.
func DedupeKey(companyID, windowOn string) string {
	return KindCompanyIntegrity + ":" + strings.TrimSpace(companyID) + ":" + strings.TrimSpace(windowOn)
}

// Register adds the UTC 04:00 cron job and runs one catch-up tick.
// Call it once from OnServe after migrations. A second call replaces the
// same cron id and runs Tick again; completed windows stay completed.
func Register(app core.App) error {
	return RegisterWith(app, Options{})
}

// RegisterWith is Register with an explicit worker clock and lease.
func RegisterWith(app core.App, opts Options) error {
	if app == nil || app.Cron() == nil {
		return ErrInvalidApp
	}
	opts = opts.normalized()
	if err := app.Cron().Add(CronJobID, CronExpr, func() {
		ctx, cancel := context.WithTimeout(context.Background(), tickTimeout)
		defer cancel()
		if _, err := Tick(ctx, app, opts.clock(), opts); err != nil && !interrupted(err) {
			logAt(app, slog.LevelError, "company integrity schedule tick failed", "error_class", "tick")
		}
	}); err != nil {
		return fmt.Errorf("register company integrity schedule: %w", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), tickTimeout)
	defer cancel()
	if _, err := Tick(ctx, app, opts.clock(), opts); err != nil {
		return fmt.Errorf("company integrity startup catch-up: %w", err)
	}
	return nil
}

// Tick enqueues the most recent due window for each active company, then
// claims and runs company-integrity work whose lease is free or expired.
// Older missed windows are not created. An unexpired running lease is left
// untouched. A timed-out worker cannot finish a replacement's run.
func Tick(ctx context.Context, app core.App, now time.Time, opts Options) (TickResult, error) {
	if app == nil || app.DB() == nil {
		return TickResult{}, ErrInvalidApp
	}
	if err := ctx.Err(); err != nil {
		return TickResult{}, err
	}
	opts = opts.normalized()
	now = now.UTC()
	window, ok := MostRecentWindow(now)
	if !ok {
		return TickResult{}, ErrWindowNotDue
	}

	var result TickResult
	companies, err := activeCompanyIDs(app)
	if err != nil {
		return TickResult{}, err
	}
	for _, companyID := range companies {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		created, err := enqueueWindow(ctx, app, companyID, window, now, opts)
		if err != nil {
			return result, err
		}
		if created {
			result.Enqueued++
		} else {
			result.Existing++
		}
	}

	if err := supersedeOlderWindows(app, window, now); err != nil {
		return result, err
	}

	seen := make([]string, 0)
	for {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		held, claimed, err := claimNext(ctx, app, now, opts, window.On, seen)
		if err != nil {
			return result, err
		}
		if !claimed {
			return result, nil
		}
		seen = append(seen, held.ID)
		if held.Attempt > 1 {
			result.Reclaimed++
		}
		finishAt := now
		if opts.Now == nil {
			finishAt = time.Now().UTC()
		}
		status, lastError, body, alertLines, runErr := runHeld(ctx, app, held, opts)
		if interrupted(runErr) {
			return result, runErr
		}
		if err := complete(ctx, app, held, finishAt, status, lastError, body); err != nil {
			if errors.Is(err, ErrLeaseLost) {
				logAt(app, slog.LevelError, "company integrity lease lost", "company", held.CompanyID, "window_on", held.WindowOn)
				continue
			}
			return result, err
		}
		if status == StatusAnomaly {
			recipients, alertErr := maintenance.QueueIntegrityAlert(ctx, app, held.CompanyID, window.On, alertLines, finishAt)
			switch {
			case alertErr != nil:
				logAt(app, slog.LevelError, "company integrity alert not queued", "company", held.CompanyID, "window_on", held.WindowOn, "error_class", "alert")
			case len(recipients) == 0:
				logAt(app, slog.LevelWarn, "company integrity alert has no recipients", "company", held.CompanyID, "window_on", held.WindowOn)
			default:
				logAt(app, slog.LevelInfo, "company integrity alert queued", "company", held.CompanyID, "window_on", held.WindowOn)
			}
		}
		switch status {
		case StatusCompleted:
			result.Completed++
			logAt(app, slog.LevelInfo, "company integrity schedule finished", "company", held.CompanyID, "window_on", held.WindowOn, "status", status)
		case StatusAnomaly:
			result.Anomalies++
			logAt(app, slog.LevelError, "company integrity discrepancy", "company", held.CompanyID, "window_on", held.WindowOn, "status", status)
		default:
			result.Failed++
			logAt(app, slog.LevelError, "company integrity schedule failed", "company", held.CompanyID, "window_on", held.WindowOn, "status", status, "attempt", held.Attempt)
		}
	}
}

// EnqueueWindow inserts the durable run for one company and window when that
// window is the most recent due slot. Repeating it leaves the existing row
// unchanged. A future window and any older missed window are refused.
func EnqueueWindow(ctx context.Context, app core.App, companyID string, window Window, now time.Time, opts Options) error {
	if app == nil || app.DB() == nil {
		return ErrInvalidApp
	}
	_, err := enqueueWindow(ctx, app, companyID, window, now.UTC(), opts.normalized())
	return err
}

func enqueueWindow(ctx context.Context, app core.App, companyID string, window Window, now time.Time, opts Options) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	companyID = strings.TrimSpace(companyID)
	if companyID == "" {
		return false, fmt.Errorf("enqueue integrity window: company id is empty")
	}
	current, ok := MostRecentWindow(now)
	if !ok || window.Start.IsZero() || window.On != window.Start.UTC().Format("2006-01-02") || !window.Start.Equal(time.Date(window.Start.Year(), window.Start.Month(), window.Start.Day(), 4, 0, 0, 0, time.UTC)) {
		return false, fmt.Errorf("enqueue integrity window: window is not a UTC 04:00 slot")
	}
	if window.Start.After(now) {
		return false, ErrWindowNotDue
	}
	if window.On != current.On {
		return false, ErrWindowNotCurrent
	}

	key := DedupeKey(companyID, window.On)
	if _, err := findByDedupe(app, key); err == nil {
		return false, nil
	} else if !errors.Is(err, errNotFound) {
		return false, err
	}

	col, err := app.FindCollectionByNameOrId(CollectionScheduleRuns)
	if err != nil {
		return false, fmt.Errorf("find %s: %w", CollectionScheduleRuns, err)
	}
	rec := core.NewRecord(col)
	rec.Set("company", companyID)
	rec.Set("kind", KindCompanyIntegrity)
	rec.Set("window_on", window.On)
	rec.Set("dedupe_key", key)
	rec.Set("status", StatusQueued)
	rec.Set("attempt", 0)
	rec.Set("max_attempts", opts.MaxAttempts)
	rec.Set("lease_token", "")
	rec.Set("lease_deadline", "")
	rec.Set("worker_id", "")
	rec.Set("last_error", "")
	rec.Set("result", map[string]any{})
	rec.Set("available_at", formatStamp(window.Start))
	rec.Set("started_at", "")
	rec.Set("finished_at", "")
	if err := app.Save(rec); err != nil {
		if isUniqueConflict(err) {
			if _, findErr := findByDedupe(app, key); findErr == nil {
				return false, nil
			}
		}
		return false, fmt.Errorf("enqueue integrity window: %w", err)
	}
	return true, nil
}

func supersedeOlderWindows(app core.App, current Window, now time.Time) error {
	stamp := formatStamp(now.UTC())
	_, err := app.NonconcurrentDB().NewQuery(`
		UPDATE ` + "`" + CollectionScheduleRuns + "`" + `
		SET ` + "`status`" + ` = 'failed',
		    ` + "`last_error`" + ` = {:last_error},
		    ` + "`lease_token`" + ` = '',
		    ` + "`lease_deadline`" + ` = '',
		    ` + "`finished_at`" + ` = {:now},
		    ` + "`result`" + ` = '{"outcome":"failed"}',
		    ` + "`updated`" + ` = {:now}
		WHERE ` + "`kind`" + ` = {:kind}
		  AND ` + "`window_on`" + ` != {:window_on}
		  AND (
		    ` + "`status`" + ` = 'queued'
		    OR (` + "`status`" + ` = 'failed' AND IFNULL(` + "`lease_token`" + `, '') = '' AND ` + "`attempt`" + ` < ` + "`max_attempts`" + ` AND IFNULL(` + "`finished_at`" + `, '') = '')
		    OR (` + "`status`" + ` = 'running' AND IFNULL(` + "`lease_deadline`" + `, '') != '' AND ` + "`lease_deadline`" + ` <= {:now})
		  )
	`).Bind(dbx.Params{
		"last_error": supersededMessage,
		"now":        stamp,
		"kind":       KindCompanyIntegrity,
		"window_on":  current.On,
	}).Execute()
	if err != nil {
		return fmt.Errorf("supersede older integrity windows: %w", err)
	}
	return nil
}

func claimNext(ctx context.Context, app core.App, now time.Time, opts Options, windowOn string, skip []string) (lease, bool, error) {
	if err := ctx.Err(); err != nil {
		return lease{}, false, err
	}
	token, err := newToken()
	if err != nil {
		return lease{}, false, err
	}
	stamp := formatStamp(now.UTC())
	deadline := formatStamp(now.UTC().Add(opts.Lease))
	params := dbx.Params{
		"kind":      KindCompanyIntegrity,
		"window_on": windowOn,
		"token":     token,
		"deadline":  deadline,
		"worker":    opts.WorkerID,
		"now":       stamp,
	}
	skipSQL := ""
	if len(skip) > 0 {
		holders := make([]string, 0, len(skip))
		for i, id := range skip {
			if !safeID(id) {
				return lease{}, false, fmt.Errorf("claim integrity run: invalid id")
			}
			name := fmt.Sprintf("skip%d", i)
			holders = append(holders, "{:"+name+"}")
			params[name] = id
		}
		skipSQL = " AND `id` NOT IN (" + strings.Join(holders, ", ") + ")"
	}

	var held lease
	var claimed bool
	err = app.RunInTransaction(func(txApp core.App) error {
		var candidate struct {
			ID string `db:"id"`
		}
		q := `
			SELECT ` + "`id`" + `
			FROM ` + "`" + CollectionScheduleRuns + "`" + `
			WHERE ` + "`kind`" + ` = {:kind}
			  AND ` + "`window_on`" + ` = {:window_on}
			  AND ` + "`attempt`" + ` < ` + "`max_attempts`" + `
			  AND ` + "`available_at`" + ` != ''
			  AND ` + "`available_at`" + ` <= {:now}
			  AND (
			    ` + "`status`" + ` = 'queued'
			    OR (` + "`status`" + ` = 'failed' AND IFNULL(` + "`lease_token`" + `, '') = '')
			    OR (` + "`status`" + ` = 'running' AND IFNULL(` + "`lease_deadline`" + `, '') != '' AND ` + "`lease_deadline`" + ` <= {:now})
			  )` + skipSQL + `
			ORDER BY ` + "`available_at`" + `, ` + "`id`" + `
			LIMIT 1`
		findErr := txApp.DB().NewQuery(q).Bind(params).One(&candidate)
		if findErr != nil {
			if errors.Is(findErr, sql.ErrNoRows) {
				return nil
			}
			return fmt.Errorf("select integrity lease: %w", findErr)
		}
		if candidate.ID == "" {
			return nil
		}
		res, execErr := txApp.DB().NewQuery(`
			UPDATE ` + "`" + CollectionScheduleRuns + "`" + `
			SET ` + "`status`" + ` = 'running',
			    ` + "`attempt`" + ` = ` + "`attempt`" + ` + 1,
			    ` + "`lease_token`" + ` = {:token},
			    ` + "`lease_deadline`" + ` = {:deadline},
			    ` + "`worker_id`" + ` = {:worker},
			    ` + "`started_at`" + ` = {:now},
			    ` + "`result`" + ` = '{}',
			    ` + "`updated`" + ` = {:now}
			WHERE ` + "`id`" + ` = {:id}
			  AND ` + "`kind`" + ` = {:kind}
			  AND ` + "`window_on`" + ` = {:window_on}
			  AND ` + "`attempt`" + ` < ` + "`max_attempts`" + `
			  AND ` + "`available_at`" + ` <= {:now}
			  AND (
			    ` + "`status`" + ` = 'queued'
			    OR (` + "`status`" + ` = 'failed' AND IFNULL(` + "`lease_token`" + `, '') = '')
			    OR (` + "`status`" + ` = 'running' AND IFNULL(` + "`lease_deadline`" + `, '') != '' AND ` + "`lease_deadline`" + ` <= {:now})
			  )
		`).Bind(dbx.Params{
			"id":        candidate.ID,
			"kind":      KindCompanyIntegrity,
			"window_on": windowOn,
			"token":     token,
			"deadline":  deadline,
			"worker":    opts.WorkerID,
			"now":       stamp,
		}).Execute()
		if execErr != nil {
			return fmt.Errorf("claim integrity lease: %w", execErr)
		}
		n, execErr := res.RowsAffected()
		if execErr != nil {
			return fmt.Errorf("claim integrity lease rows: %w", execErr)
		}
		if n != 1 {
			return nil
		}
		rec, execErr := txApp.FindRecordById(CollectionScheduleRuns, candidate.ID)
		if execErr != nil {
			return fmt.Errorf("reload claimed integrity lease: %w", execErr)
		}
		if rec.GetString("lease_token") != token {
			return nil
		}
		held = lease{
			ID:          rec.Id,
			CompanyID:   rec.GetString("company"),
			WindowOn:    rec.GetString("window_on"),
			Token:       token,
			Attempt:     rec.GetInt("attempt"),
			MaxAttempts: rec.GetInt("max_attempts"),
			WorkerID:    rec.GetString("worker_id"),
		}
		claimed = true
		return nil
	})
	if err != nil {
		return lease{}, false, err
	}
	return held, claimed, nil
}

func runHeld(ctx context.Context, app core.App, held lease, opts Options) (status, lastError, body string, alertLines []string, err error) {
	if err := ctx.Err(); err != nil {
		return "", "", "", nil, err
	}
	check := opts.checker
	if check == nil {
		check = defaultCheck
	}
	result, err := check(ctx, app, held.CompanyID)
	if err != nil {
		if interrupted(err) {
			return "", "", "", nil, err
		}
		payload, marshalErr := json.Marshal(map[string]any{"outcome": StatusFailed})
		if marshalErr != nil {
			return "", "", "", nil, marshalErr
		}
		return StatusFailed, publicFailure(err), string(payload), nil, nil
	}
	payload, err := json.Marshal(result.public())
	if err != nil {
		return "", "", "", nil, err
	}
	if result.Anomaly {
		return StatusAnomaly, "", string(payload), alertIssueLines(result), nil
	}
	return StatusCompleted, "", string(payload), nil, nil
}

// alertIssueLines renders the same "code: message" lines the operator
// integrity:check command prints, so the nightly email names the concrete
// discrepancy rather than only an issue count.
func alertIssueLines(result checkResult) []string {
	lines := make([]string, 0)
	if result.Ledger != nil {
		for _, issue := range result.Ledger.Issues {
			lines = append(lines, fmt.Sprintf("%s: %s", issue.Code, issue.Message))
		}
	}
	if result.Audit != nil {
		for _, issue := range result.Audit.Issues {
			lines = append(lines, fmt.Sprintf("%s: %s", issue.Code, issue.Message))
		}
	}
	return lines
}

func complete(ctx context.Context, app core.App, held lease, now time.Time, status, lastError, body string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	switch status {
	case StatusCompleted, StatusAnomaly, StatusFailed:
	default:
		return fmt.Errorf("finish integrity lease: unsupported status %q", status)
	}
	terminal := status == StatusCompleted || status == StatusAnomaly || (status == StatusFailed && held.Attempt >= held.MaxAttempts)
	finished := ""
	if terminal {
		finished = formatStamp(now.UTC())
	}
	if lastError != "" {
		lastError = sanitizeStored(lastError)
	}
	res, err := app.NonconcurrentDB().NewQuery(`
		UPDATE ` + "`" + CollectionScheduleRuns + "`" + `
		SET ` + "`status`" + ` = {:status},
		    ` + "`result`" + ` = {:result},
		    ` + "`last_error`" + ` = {:last_error},
		    ` + "`lease_token`" + ` = '',
		    ` + "`lease_deadline`" + ` = '',
		    ` + "`finished_at`" + ` = {:finished},
		    ` + "`updated`" + ` = {:now}
		WHERE ` + "`id`" + ` = {:id}
		  AND ` + "`status`" + ` = 'running'
		  AND ` + "`lease_token`" + ` = {:token}
		  AND ` + "`lease_deadline`" + ` > {:now}
	`).Bind(dbx.Params{
		"status":     status,
		"result":     body,
		"last_error": lastError,
		"finished":   finished,
		"now":        formatStamp(now.UTC()),
		"id":         held.ID,
		"token":      held.Token,
	}).Execute()
	if err != nil {
		return fmt.Errorf("finish integrity lease: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("finish integrity lease rows: %w", err)
	}
	if n != 1 {
		return ErrLeaseLost
	}
	return nil
}

func defaultCheck(ctx context.Context, app core.App, companyID string) (checkResult, error) {
	ledgerReport, err := ledger.CheckIntegrity(ctx, app, companyID)
	if err != nil {
		return checkResult{}, err
	}
	if err := ctx.Err(); err != nil {
		return checkResult{}, err
	}
	auditReport, err := audit.Verify(app, companyID)
	if err != nil {
		return checkResult{}, err
	}
	ledgerCodes := uniqueCodes(ledgerIssueCodes(ledgerReport))
	auditCodes := uniqueCodes(auditIssueCodes(auditReport))
	return checkResult{
		Ledger:      &ledgerReport,
		Audit:       &auditReport,
		Anomaly:     !ledgerReport.OK || !auditReport.OK,
		LedgerCodes: ledgerCodes,
		AuditCodes:  auditCodes,
	}, nil
}

func (r checkResult) public() map[string]any {
	out := map[string]any{
		"outcome":            StatusCompleted,
		"ledger_ok":          false,
		"ledger_issue_count": 0,
		"ledger_issue_codes": []string{},
		"audit_ok":           false,
		"audit_issue_count":  0,
		"audit_issue_codes":  []string{},
	}
	if r.Anomaly {
		out["outcome"] = StatusAnomaly
	}
	if r.Ledger != nil {
		out["ledger_ok"] = r.Ledger.OK
		out["ledger_issue_count"] = len(r.Ledger.Issues)
		out["ledger_issue_codes"] = nonNil(r.LedgerCodes)
	}
	if r.Audit != nil {
		out["audit_ok"] = r.Audit.OK
		out["audit_issue_count"] = len(r.Audit.Issues)
		out["audit_issue_codes"] = nonNil(r.AuditCodes)
	}
	return out
}

func ledgerIssueCodes(report ledger.IntegrityReport) []string {
	codes := make([]string, 0, len(report.Issues))
	for _, issue := range report.Issues {
		codes = append(codes, string(issue.Code))
	}
	return codes
}

func auditIssueCodes(report audit.Report) []string {
	codes := make([]string, 0, len(report.Issues))
	for _, issue := range report.Issues {
		codes = append(codes, string(issue.Code))
	}
	return codes
}

func activeCompanyIDs(app core.App) ([]string, error) {
	records, err := app.FindRecordsByFilter("companies", "active = true && deleted_at = ''", "+id", 0, 0)
	if err != nil {
		return nil, fmt.Errorf("list active companies: %w", err)
	}
	ids := make([]string, 0, len(records))
	for _, rec := range records {
		if rec == nil {
			continue
		}
		ids = append(ids, rec.Id)
	}
	return ids, nil
}

func findByDedupe(app core.App, key string) (*core.Record, error) {
	records, err := app.FindRecordsByFilter(
		CollectionScheduleRuns,
		"dedupe_key = {:key}",
		"",
		1,
		0,
		dbx.Params{"key": key},
	)
	if err != nil {
		return nil, err
	}
	if len(records) == 0 {
		return nil, errNotFound
	}
	return records[0], nil
}

var errNotFound = errors.New("schedule run not found")

func (o Options) normalized() Options {
	if o.Lease <= 0 {
		o.Lease = defaultLease
	}
	if o.MaxAttempts <= 0 {
		o.MaxAttempts = defaultMaxAttempts
	}
	o.WorkerID = sanitizeWorkerID(o.WorkerID)
	if o.WorkerID == "" {
		o.WorkerID = defaultWorkerID
	}
	return o
}

func (o Options) clock() time.Time {
	if o.Now != nil {
		return o.Now().UTC()
	}
	return time.Now().UTC()
}

func formatStamp(t time.Time) string {
	return t.UTC().Format(types.DefaultDateLayout)
}

func newToken() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("integrity lease token: %w", err)
	}
	return hex.EncodeToString(buf), nil
}

func publicFailure(err error) string {
	if errors.Is(err, ledger.ErrCompanyNotFound) {
		return companyMissingMessage
	}
	return failureMessage
}

func sanitizeStored(message string) string {
	message = strings.Join(strings.Fields(message), " ")
	if message == companyMissingMessage || message == failureMessage || message == supersededMessage {
		return message
	}
	return failureMessage
}

func sanitizeWorkerID(id string) string {
	id = strings.Join(strings.Fields(id), " ")
	if len(id) > 120 {
		id = id[:120]
	}
	return id
}

func interrupted(err error) bool {
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}

func isUniqueConflict(err error) bool {
	if err == nil {
		return false
	}
	text := strings.ToLower(err.Error())
	return strings.Contains(text, "unique") || strings.Contains(text, "dedupe_key")
}

func safeID(id string) bool {
	if id == "" || len(id) > 32 {
		return false
	}
	for _, r := range id {
		if (r < 'a' || r > 'z') && (r < '0' || r > '9') {
			return false
		}
	}
	return true
}

func uniqueCodes(codes []string) []string {
	if len(codes) == 0 {
		return []string{}
	}
	seen := make(map[string]struct{}, len(codes))
	out := make([]string, 0, len(codes))
	for _, code := range codes {
		code = strings.TrimSpace(code)
		if code == "" {
			continue
		}
		if _, ok := seen[code]; ok {
			continue
		}
		seen[code] = struct{}{}
		out = append(out, code)
	}
	for i := 1; i < len(out); i++ {
		j := i
		for j > 0 && out[j] < out[j-1] {
			out[j], out[j-1] = out[j-1], out[j]
			j--
		}
	}
	return out
}

func nonNil(codes []string) []string {
	if codes == nil {
		return []string{}
	}
	return codes
}

func logAt(app core.App, level slog.Level, message string, args ...any) {
	if app == nil || app.Logger() == nil {
		return
	}
	app.Logger().Log(context.Background(), level, message, args...)
}
