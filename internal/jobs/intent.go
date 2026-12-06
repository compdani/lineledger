// Package jobs provides transactional intents and a fenced durable worker.
package jobs

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
)

type Queue string

const (
	Job    Queue = "ll_jobs"
	Outbox Queue = "ll_outbox"

	ingress = "ll_ingress_events"
	runs    = "ll_job_runs"
)

var (
	ErrDedupeConflict = errors.New("dedupe key already used for a different intent")
	ErrLeaseLost      = errors.New("durable work lease lost")
	ErrPermanent      = errors.New("permanent work failure")
	ErrJobCanceled    = errors.New("durable job canceled")
	ErrCancelled      = errors.New("delivery cancelled before sending")
	ErrAmbiguous      = errors.New("delivery needs operator review")
)

type Intent struct {
	CompanyID   string
	Kind        string
	DedupeKey   string
	Payload     any
	AvailableAt time.Time
	MaxAttempts int
}

type Receipt struct {
	ID      string
	Created bool
}

// Enqueue can join the caller's business transaction. A key must be stable for
// the lifetime of the operation and globally unique within the selected queue.
func Enqueue(app core.App, queue Queue, in Intent) (Receipt, error) {
	if queue != Job && queue != Outbox {
		return Receipt{}, fmt.Errorf("unknown durable queue %q", queue)
	}
	if in.MaxAttempts == 0 {
		in.MaxAttempts = 3
	}
	if in.MaxAttempts < 1 || in.MaxAttempts > 20 {
		return Receipt{}, errors.New("max attempts must be between 1 and 20")
	}
	return storeIntent(app, string(queue), in)
}

// Receive records a verified event. Wrap it and any processing intent in the
// same transaction so an accepted receipt can always be resumed.
func Receive(app core.App, in Intent) (Receipt, error) {
	return storeIntent(app, ingress, in)
}

func storeIntent(app core.App, collection string, in Intent) (Receipt, error) {
	if strings.TrimSpace(in.Kind) != in.Kind || in.Kind == "" ||
		strings.TrimSpace(in.DedupeKey) != in.DedupeKey || in.DedupeKey == "" {
		return Receipt{}, errors.New("kind and dedupe key must be nonempty and trimmed")
	}
	payload, err := json.Marshal(in.Payload)
	if err != nil {
		return Receipt{}, fmt.Errorf("encode durable payload: %w", err)
	}
	encoded, err := json.Marshal([]any{in.CompanyID, in.Kind, json.RawMessage(payload)})
	if err != nil {
		return Receipt{}, fmt.Errorf("encode durable intent: %w", err)
	}
	sum := sha256.Sum256(encoded)
	hash := hex.EncodeToString(sum[:])
	var result Receipt
	err = app.RunInTransaction(func(tx core.App) error {
		existing, err := tx.FindFirstRecordByFilter(collection, "dedupe_key = {:key}", dbx.Params{"key": in.DedupeKey})
		if err == nil {
			if existing.GetString("dedupe_hash") != hash {
				return ErrDedupeConflict
			}
			result = Receipt{ID: existing.Id}
			return nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		col, err := tx.FindCollectionByNameOrId(collection)
		if err != nil {
			return err
		}
		rec := core.NewRecord(col)
		rec.Set("company", in.CompanyID)
		rec.Set("kind", in.Kind)
		rec.Set("dedupe_key", in.DedupeKey)
		rec.Set("dedupe_hash", hash)
		rec.Set("payload", json.RawMessage(payload))
		if collection != ingress {
			at := in.AvailableAt
			if at.IsZero() {
				at = time.Now()
			}
			q := Queue(collection)
			rec.Set(q.stateField(), q.pending())
			rec.Set("available_at", at.UTC())
			rec.Set("max_attempts", in.MaxAttempts)
		}
		if err := tx.Save(rec); err != nil {
			return err
		}
		result = Receipt{ID: rec.Id, Created: true}
		return nil
	})
	if err != nil {
		return Receipt{}, err
	}
	return result, nil
}

func (q Queue) stateField() string {
	if q == Outbox {
		return "state"
	}
	return "status"
}

func (q Queue) pending() string {
	if q == Outbox {
		return "pending"
	}
	return "queued"
}

func (q Queue) active() string {
	if q == Outbox {
		return "leased"
	}
	return "running"
}

func (q Queue) success() string {
	if q == Outbox {
		return "delivered"
	}
	return "completed"
}
