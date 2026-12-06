package jobs

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/types"
	"github.com/compdani/lineledger/internal/access"
)

// Work is the immutable-intent projection passed to a handler.
type Work struct {
	ID        string
	CompanyID string
	Kind      string
	DedupeKey string
	Payload   json.RawMessage
	Attempt   int
}

type Lease struct {
	app   core.App
	queue Queue
	id    string
	token string
	work  Work
	now   func() time.Time
}

const failureObserverKey = "llTerminalFailureObserver"

// TerminalFailure is called inside the same transaction that moves a durable
// job to its terminal failed state. It is for operator alerting; a failure to
// record the alert must not change the work outcome.
type TerminalFailure func(tx core.App, work Work) error

// ObserveTerminalFailures registers one process-wide observer for terminal job
// failures. It is separate from Bind because an application has one worker pool
// and one failure-alert path.
func ObserveTerminalFailures(app core.App, observer TerminalFailure) error {
	if app == nil || observer == nil {
		return errors.New("durable failure observer requires an app and a callback")
	}
	if app.Store().Has(failureObserverKey) {
		return errors.New("a durable failure observer is already registered")
	}
	app.Store().Set(failureObserverKey, observer)
	return nil
}

func (l *Lease) Work() Work {
	w := l.work
	w.Payload = append(json.RawMessage(nil), w.Payload...)
	return w
}

func claim(app core.App, queue Queue, kind string, clock func() time.Time, duration time.Duration, serial bool) (*Lease, error) {
	var lease *Lease
	err := app.RunInTransaction(func(tx core.App) error {
		now := clock().UTC()
		field := queue.stateField()
		query := "SELECT candidate.id FROM " + string(queue) + " candidate" +
			" WHERE candidate.dedupe_hash != '' AND candidate.kind = {:kind}" +
			" AND ((candidate." + field + " = {:pending} AND candidate.available_at <= {:now})" +
			" OR (candidate." + field + " = {:active} AND candidate.lease_deadline <= {:now}))"
		if serial {
			query += " AND NOT EXISTS (SELECT 1 FROM " + string(queue) + " held" +
				" WHERE held.dedupe_hash != '' AND held.kind = candidate.kind AND held.company = candidate.company" +
				" AND held." + field + " = {:active} AND held.lease_deadline > {:now})"
		}
		query += " ORDER BY candidate.available_at, candidate.id LIMIT 1"
		params := dbx.Params{"kind": kind, "pending": queue.pending(), "active": queue.active(), "now": stamp(now)}
		var id string
		err := tx.DB().NewQuery(query).Bind(params).Row(&id)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		rec, err := tx.FindRecordById(string(queue), id)
		if err != nil {
			return err
		}
		attempt := rec.GetInt("attempts")
		if rec.GetString(field) == queue.active() {
			runState, terminal, reason := "expired", "", "lease expired"
			switch {
			case rec.GetString("delivery_receipt") != "":
				runState, terminal, reason = "succeeded", queue.success(), ""
			case rec.GetBool("delivery_started"):
				runState, terminal, reason = "ambiguous", "failed", "delivery outcome unknown"
			case attempt >= rec.GetInt("max_attempts"):
				runState, terminal = "failed", "failed"
			}
			if err := closeRun(tx, rec.GetString("lease_token"), now, runState, reason); err != nil {
				return err
			}
			if terminal != "" {
				return saveState(tx, rec, queue, terminal, reason, now)
			}
		}
		token := hex.EncodeToString(randBytes())
		rec.Set(field, queue.active())
		rec.Set("attempts", attempt+1)
		rec.Set("lease_token", token)
		rec.Set("lease_deadline", now.Add(duration))
		if err := tx.Save(rec); err != nil {
			return err
		}
		col, err := tx.FindCollectionByNameOrId(runs)
		if err != nil {
			return err
		}
		run := core.NewRecord(col)
		run.Set("queue", string(queue))
		run.Set("work_id", rec.Id)
		run.Set("kind", kind)
		run.Set("lease_token", token)
		run.Set("state", "running")
		run.Set("attempt", attempt+1)
		run.Set("started_at", now)
		if err := tx.Save(run); err != nil {
			return err
		}
		lease = &Lease{app: app, queue: queue, id: rec.Id, token: token, now: clock, work: Work{
			ID: rec.Id, CompanyID: rec.GetString("company"), Kind: kind,
			DedupeKey: rec.GetString("dedupe_key"), Payload: json.RawMessage(rec.GetString("payload")), Attempt: attempt + 1,
		}}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return lease, nil
}

func randBytes() []byte {
	token := make([]byte, 32)
	rand.Read(token) // Go 1.27 guarantees success or fatal termination.
	return token
}

func stamp(t time.Time) string {
	return t.UTC().Format(types.DefaultDateLayout)
}

func closeRun(tx core.App, token string, now time.Time, state, reason string) error {
	run, err := tx.FindFirstRecordByFilter(runs, "lease_token = {:token}", dbx.Params{"token": token})
	if err != nil {
		return fmt.Errorf("find attempt history: %w", err)
	}
	run.Set("state", state)
	run.Set("last_error", reason)
	run.Set("finished_at", now)
	return tx.Save(run)
}

func saveState(tx core.App, rec *core.Record, queue Queue, state, reason string, now time.Time) error {
	rec.Set(queue.stateField(), state)
	rec.Set("lease_token", "")
	rec.Set("lease_deadline", "")
	rec.Set("last_error", reason)
	if state != queue.pending() {
		rec.Set("terminal_at", now)
	} else {
		rec.Set("terminal_at", "")
	}
	return tx.Save(rec)
}

func (l *Lease) withRecord(fn func(core.App, *core.Record, time.Time) error) error {
	return l.app.RunInTransaction(func(tx core.App) error {
		rec, err := tx.FindRecordById(string(l.queue), l.id)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrLeaseLost
		}
		if err != nil {
			return err
		}
		now := l.now().UTC()
		if rec.GetString(l.queue.stateField()) != l.queue.active() ||
			rec.GetString("lease_token") != l.token ||
			!rec.GetDateTime("lease_deadline").Time().After(now) {
			return ErrLeaseLost
		}
		return fn(tx, rec, now)
	})
}

// Check verifies inside the caller's write transaction that this lease still
// owns the work row. Long handlers use it before each commit so a worker whose
// lease expired or was replaced cannot keep writing.
func (l *Lease) Check(tx core.App) error {
	if tx == nil {
		return ErrLeaseLost
	}
	rec, err := tx.FindRecordById(string(l.queue), l.id)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrLeaseLost
	}
	if err != nil {
		return err
	}
	now := l.now().UTC()
	if rec.GetString(l.queue.stateField()) != l.queue.active() ||
		rec.GetString("lease_token") != l.token ||
		!rec.GetDateTime("lease_deadline").Time().After(now) {
		return ErrLeaseLost
	}
	return nil
}

// Transaction runs an idempotent business mutation while this lease owns the
// write transaction. Keep provider calls outside the callback.
func (l *Lease) Transaction(fn func(core.App) error) error {
	return l.withRecord(func(tx core.App, _ *core.Record, _ time.Time) error {
		return fn(tx)
	})
}

// TransactionAsWorker gives a tenant job a stable audit actor inside its
// fenced write transaction. The transient lease token stays out of audit IDs.
func (l *Lease) TransactionAsWorker(fn func(core.App, *access.Principal) error) error {
	if l.work.CompanyID == "" {
		return access.ErrAccessDenied
	}
	return l.Transaction(func(tx core.App) error {
		actor, err := access.NewWorkerPrincipal(tx, l.work.Kind, l.token, l.work.CompanyID)
		if err != nil {
			return err
		}
		actor.ActorID = l.work.Kind + ":" + l.id
		return fn(tx, actor)
	})
}

func (l *Lease) renew(duration time.Duration) error {
	return l.withRecord(func(tx core.App, rec *core.Record, now time.Time) error {
		rec.Set("lease_deadline", now.Add(duration))
		return tx.Save(rec)
	})
}

// BeginDelivery durably reserves a single non-idempotent provider attempt.
func (l *Lease) BeginDelivery() error {
	return l.BeginDeliveryIf(nil)
}

// BeginDeliveryIf rechecks a business precondition in the transaction that
// reserves the provider attempt. A declined guard may persist its reason.
func (l *Lease) BeginDeliveryIf(guard func(core.App) (bool, error)) error {
	allowed := true
	err := l.withRecord(func(tx core.App, rec *core.Record, _ time.Time) error {
		if rec.GetBool("delivery_started") || rec.GetString("delivery_receipt") != "" {
			return ErrAmbiguous
		}
		if guard != nil {
			var err error
			allowed, err = guard(tx)
			if err != nil || !allowed {
				return err
			}
		}
		rec.Set("delivery_started", true)
		return tx.Save(rec)
	})
	if err == nil && !allowed {
		return ErrCancelled
	}
	return err
}

// RecordDelivery stores a safe provider receipt before acknowledging the work.
func (l *Lease) RecordDelivery(receipt string) error {
	if receipt == "" {
		return errors.New("delivery receipt is empty")
	}
	return l.withRecord(func(tx core.App, rec *core.Record, _ time.Time) error {
		if stored := rec.GetString("delivery_receipt"); stored != "" && stored != receipt {
			return ErrDedupeConflict
		}
		rec.Set("delivery_receipt", receipt)
		return tx.Save(rec)
	})
}

func (l *Lease) finish(workErr error) error {
	return l.withRecord(func(tx core.App, rec *core.Record, now time.Time) error {
		state, runState, reason := l.queue.success(), "succeeded", ""
		switch {
		case rec.GetString("delivery_receipt") != "":
		case rec.GetBool("delivery_started") || errors.Is(workErr, ErrAmbiguous):
			state, runState, reason = "failed", "ambiguous", "delivery outcome unknown"
		case workErr == nil:
		case l.queue == Outbox && errors.Is(workErr, ErrCancelled):
			state, reason = "cancelled", "delivery cancelled before sending"
		case l.queue == Job && errors.Is(workErr, ErrJobCanceled):
			state, reason = "canceled", "work canceled"
		case rec.GetInt("attempts") >= rec.GetInt("max_attempts") || errors.Is(workErr, ErrPermanent):
			state, runState, reason = "failed", "failed", "work failed"
		default:
			state, runState, reason = l.queue.pending(), "retried", "work failed"
			delay := time.Minute << min(l.work.Attempt-1, 5)
			rec.Set("available_at", now.Add(delay))
		}
		if err := closeRun(tx, l.token, now, runState, reason); err != nil {
			return err
		}
		if err := saveState(tx, rec, l.queue, state, reason, now); err != nil {
			return err
		}
		if state == "failed" && l.queue == Job {
			if observer, ok := l.app.Store().Get(failureObserverKey).(TerminalFailure); ok {
				if err := observer(tx, l.work); err != nil {
					l.app.Logger().Error("durable failure observer failed", "kind", l.work.Kind, "error", err)
				}
			}
		}
		return nil
	})
}

// Replay authorizes a new attempt budget after a domain-specific safety check.
// The check must resolve an ambiguous provider effect before returning nil.
func Replay(app core.App, queue Queue, id string, check func(core.App, Work) error) error {
	if (queue != Job && queue != Outbox) || check == nil {
		return errors.New("replay requires a durable queue and a safety check")
	}
	return app.RunInTransaction(func(tx core.App) error {
		rec, err := tx.FindRecordById(string(queue), id)
		if err != nil {
			return err
		}
		if rec.GetString("dedupe_hash") == "" || rec.GetString(queue.stateField()) != "failed" {
			return errors.New("only failed durable work may be replayed")
		}
		work := Work{ID: id, CompanyID: rec.GetString("company"), Kind: rec.GetString("kind"),
			DedupeKey: rec.GetString("dedupe_key"), Payload: json.RawMessage(rec.GetString("payload")), Attempt: rec.GetInt("attempts")}
		if err := check(tx, work); err != nil {
			return err
		}
		now := time.Now().UTC()
		rec.Set("delivery_started", false)
		rec.Set("delivery_receipt", "")
		rec.Set("attempts", 0)
		rec.Set("available_at", now)
		return saveState(tx, rec, queue, queue.pending(), "", now)
	})
}
