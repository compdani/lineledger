package pbproof

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
)

func TestTransactionRollbackJournalAndOutbox(t *testing.T) {
	env := newProofEnv(t)
	company := env.createCompany("Transaction Co")

	newJournal := func(key string) *core.Record {
		rec := core.NewRecord(env.journalsCol)
		rec.Set("company", company.Id)
		rec.Set("memo", "synthetic journal "+key)
		rec.Set("idempotency_key", key)
		rec.Set("amount_cents", 12345)
		return rec
	}
	newOutbox := func(dedupe string) *core.Record {
		rec := core.NewRecord(env.outboxCol)
		rec.Set("company", company.Id)
		rec.Set("event_type", "journal.posted")
		rec.Set("dedupe_key", dedupe)
		rec.Set("payload", `{"journal":"synthetic"}`)
		return rec
	}

	count := func(collection string) int64 {
		t.Helper()
		n, err := env.app.CountRecords(collection)
		if err != nil {
			t.Fatalf("count %s: %v", collection, err)
		}
		return n
	}

	t.Run("explicit failure after both writes", func(t *testing.T) {
		err := env.app.RunInTransaction(func(txApp core.App) error {
			if err := txApp.Save(newJournal("tx-explicit")); err != nil {
				return err
			}
			if err := txApp.Save(newOutbox("tx-explicit")); err != nil {
				return err
			}
			return errors.New("simulated failure after journal and outbox writes")
		})
		if err == nil {
			t.Fatal("expected the transaction to fail")
		}
		if got := count(journalsCollection); got != 0 {
			t.Fatalf("journal rows after rollback = %d, want 0", got)
		}
		if got := count(outboxCollection); got != 0 {
			t.Fatalf("outbox rows after rollback = %d, want 0", got)
		}
	})

	t.Run("outbox validation failure rolls back journal", func(t *testing.T) {
		err := env.app.RunInTransaction(func(txApp core.App) error {
			if err := txApp.Save(newJournal("tx-bad-outbox")); err != nil {
				return err
			}
			badOutbox := core.NewRecord(env.outboxCol)
			badOutbox.Set("company", company.Id)
			badOutbox.Set("dedupe_key", "tx-bad-outbox")
			// event_type is required and intentionally missing.
			return txApp.Save(badOutbox)
		})
		if err == nil {
			t.Fatal("expected the outbox validation to fail")
		}
		if !strings.Contains(strings.ToLower(err.Error()), "event_type") {
			t.Fatalf("unexpected error: %v", err)
		}
		if got := count(journalsCollection); got != 0 {
			t.Fatalf("journal rows after outbox validation failure = %d, want 0", got)
		}
		if got := count(outboxCollection); got != 0 {
			t.Fatalf("outbox rows after validation failure = %d, want 0", got)
		}
	})

	t.Run("outbox unique constraint failure rolls back journal", func(t *testing.T) {
		existing := newOutbox("tx-duplicate")
		if err := env.app.Save(existing); err != nil {
			t.Fatalf("seed existing outbox: %v", err)
		}

		err := env.app.RunInTransaction(func(txApp core.App) error {
			if err := txApp.Save(newJournal("tx-duplicate")); err != nil {
				return err
			}
			// Different journal, same outbox dedupe key.
			return txApp.Save(newOutbox("tx-duplicate"))
		})
		if err == nil {
			t.Fatal("expected the outbox unique constraint to fail")
		}
		if got := count(journalsCollection); got != 0 {
			t.Fatalf("journal rows after duplicate outbox failure = %d, want 0", got)
		}
		if got := count(outboxCollection); got != 1 {
			t.Fatalf("outbox rows after duplicate failure = %d, want 1", got)
		}
	})

	t.Run("successful commit writes both", func(t *testing.T) {
		journal := newJournal("tx-commit")
		outbox := newOutbox("tx-commit")
		err := env.app.RunInTransaction(func(txApp core.App) error {
			if err := txApp.Save(journal); err != nil {
				return err
			}
			return txApp.Save(outbox)
		})
		if err != nil {
			t.Fatalf("commit transaction: %v", err)
		}
		journalCount, err := env.app.CountRecords(journalsCollection, dbx.HashExp{"idempotency_key": "tx-commit"})
		if err != nil {
			t.Fatal(err)
		}
		if journalCount != 1 {
			t.Fatalf("committed journal rows = %d, want 1", journalCount)
		}
		outboxCount, err := env.app.CountRecords(outboxCollection, dbx.HashExp{"dedupe_key": "tx-commit"})
		if err != nil {
			t.Fatal(err)
		}
		if outboxCount != 1 {
			t.Fatalf("committed outbox rows = %d, want 1", outboxCount)
		}
		loaded, err := env.app.FindRecordById(journalsCollection, journal.Id)
		if err != nil || loaded.GetString("idempotency_key") != "tx-commit" {
			t.Fatalf("committed journal not found: %v", err)
		}
	})

}

func TestConcurrentWriterSerialization(t *testing.T) {
	env := newProofEnv(t)

	counter := core.NewRecord(env.mustCollection(countersCollection))
	counter.Set("key", "writers")
	counter.Set("value", 0)
	if err := env.app.Save(counter); err != nil {
		t.Fatalf("seed counter: %v", err)
	}

	currentValue := func() int {
		rec, err := env.app.FindRecordById(countersCollection, counter.Id)
		if err != nil {
			t.Fatalf("load counter: %v", err)
		}
		return rec.GetInt("value")
	}

	increment := func() error {
		return env.app.RunInTransaction(func(txApp core.App) error {
			rec, err := txApp.FindRecordById(countersCollection, counter.Id)
			if err != nil {
				return err
			}
			rec.Set("value", rec.GetInt("value")+1)
			return txApp.Save(rec)
		})
	}

	const workers = 12

	t.Run("unretried concurrent writers do not lose updates", func(t *testing.T) {
		errs := runConcurrent(workers, increment)
		successes := 0
		var failures []error
		for _, err := range errs {
			if err == nil {
				successes++
			} else {
				failures = append(failures, err)
			}
		}
		if successes == 0 {
			t.Fatalf("no writer committed: %v", failures)
		}
		if got := currentValue(); got != successes {
			t.Fatalf("counter = %d, successful commits = %d; lost update detected", got, successes)
		}
		t.Logf("unretried writers: successes=%d failures=%d counter=%d", successes, len(failures), currentValue())
		for _, err := range failures {
			if !isBusyError(err) {
				t.Fatalf("unexpected concurrent writer failure: %v", err)
			}
		}
	})

	t.Run("bounded retry lets every writer commit", func(t *testing.T) {
		before := currentValue()

		retryingIncrement := func() error {
			var lastErr error
			for attempt := 0; attempt < 500; attempt++ {
				if err := increment(); err != nil {
					lastErr = err
					if !isBusyError(err) {
						return err
					}
					time.Sleep(time.Duration(attempt%5+1) * time.Millisecond)
					continue
				}
				return nil
			}
			return fmt.Errorf("writer exhausted retries: %w", lastErr)
		}

		errs := runConcurrent(workers, retryingIncrement)
		for i, err := range errs {
			if err != nil {
				t.Fatalf("retried writer %d failed: %v", i, err)
			}
		}
		if got, want := currentValue(), before+workers; got != want {
			t.Fatalf("counter after retried writes = %d, want %d", got, want)
		}
		t.Logf("retried writers: all %d committed, counter=%d", workers, currentValue())
	})
}

func runConcurrent(n int, fn func() error) []error {
	errs := make([]error, n)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			errs[i] = fn()
		}(i)
	}
	close(start)
	wg.Wait()
	return errs
}

func isBusyError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "database is locked") ||
		strings.Contains(msg, "database table is locked") ||
		strings.Contains(msg, "sqlite_busy") ||
		strings.Contains(msg, "sqlite_locked")
}

func TestConcurrentDuplicatePostingKeys(t *testing.T) {
	env := newProofEnv(t)
	company := env.createCompany("Idempotency Co")

	const workers = 8
	errs := runConcurrent(workers, func() error {
		return env.app.RunInTransaction(func(txApp core.App) error {
			journal := core.NewRecord(env.journalsCol)
			journal.Set("company", company.Id)
			journal.Set("memo", "same command")
			journal.Set("idempotency_key", "same-command-key")
			journal.Set("amount_cents", 999)
			if err := txApp.Save(journal); err != nil {
				return err
			}

			outbox := core.NewRecord(env.outboxCol)
			outbox.Set("company", company.Id)
			outbox.Set("event_type", "journal.posted")
			outbox.Set("dedupe_key", "same-command-key")
			return txApp.Save(outbox)
		})
	})

	successes := 0
	for _, err := range errs {
		if err == nil {
			successes++
			continue
		}
		if isBusyError(err) || !strings.Contains(strings.ToLower(err.Error()), "unique") {
			t.Fatalf("unexpected duplicate-posting error: %v", err)
		}
	}
	if successes != 1 {
		t.Fatalf("concurrent duplicate postings succeeded %d times, want 1", successes)
	}

	journalCount, err := env.app.CountRecords(journalsCollection, dbx.HashExp{"idempotency_key": "same-command-key"})
	if err != nil {
		t.Fatal(err)
	}
	outboxCount, err := env.app.CountRecords(outboxCollection, dbx.HashExp{"dedupe_key": "same-command-key"})
	if err != nil {
		t.Fatal(err)
	}
	if journalCount != 1 || outboxCount != 1 {
		t.Fatalf("journal/outbox rows after concurrent duplicate = %d/%d, want 1/1", journalCount, outboxCount)
	}
	t.Logf("concurrent duplicate postings: successes=1 rejected=%d", workers-1)
}
