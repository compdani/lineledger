package jobs

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
)

// Schedule enqueues UTC daily or hourly work, including the most recent due
// window on startup. A lookback greater than one fills the gap after the latest
// recorded window, up to that limit. On a new installation only the most
// recent due interval is enqueued.
type Schedule struct {
	Kind     string
	Hour     int
	Minute   int
	Hourly   bool
	Lookback int
}

type Window struct {
	Start time.Time `json:"start"`
}

func (w Work) Window() (Window, error) {
	var window Window
	err := json.Unmarshal(w.Payload, &window)
	if err == nil && window.Start.IsZero() {
		err = errors.New("scheduled work has no window")
	}
	return window, err
}

func (s Schedule) EnqueueDue(app core.App, at time.Time) error {
	if s.Kind == "" || s.Hour < 0 || s.Hour > 23 || s.Minute < 0 || s.Minute > 59 ||
		s.Lookback < 0 || s.Lookback > 32 {
		return errors.New("invalid durable schedule")
	}
	now := at.UTC()
	hour := s.Hour
	interval := 24 * time.Hour
	if s.Hourly {
		hour = now.Hour()
		interval = time.Hour
	}
	start := time.Date(now.Year(), now.Month(), now.Day(), hour, s.Minute, 0, 0, time.UTC)
	if start.After(now) {
		start = start.Add(-interval)
	}
	return app.RunInTransaction(func(tx core.App) error {
		prefix := "cron:" + s.Kind + ":"
		var key string
		err := tx.DB().NewQuery(`
			SELECT dedupe_key FROM ll_jobs WHERE kind = {:kind} AND dedupe_hash != ''
			  AND substr(dedupe_key, 1, length({:prefix})) = {:prefix}
			  AND dedupe_key <= {:last}
			ORDER BY dedupe_key DESC LIMIT 1
		`).Bind(dbx.Params{"kind": s.Kind, "prefix": prefix, "last": prefix + start.Format(time.RFC3339)}).Row(&key)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		earliest := start
		if key != "" {
			last, err := time.Parse(time.RFC3339, strings.TrimPrefix(key, prefix))
			if err != nil {
				return err
			}
			actualGap := max(0, int(start.Sub(last)/interval))
			earliest = start.Add(-time.Duration(max(0, min(actualGap, s.Lookback)-1)) * interval)
		}
		for window := earliest; !window.After(start); window = window.Add(interval) {
			if _, err := Enqueue(tx, Job, Intent{
				Kind: s.Kind, DedupeKey: prefix + window.Format(time.RFC3339),
				AvailableAt: window, Payload: Window{Start: window},
			}); err != nil {
				return err
			}
		}
		return nil
	})
}

// Register adds the schedule and runs immediate catch-up after migrations.
// Durable dedupe rows act as per-window completion markers.
func (s Schedule) Register(app core.App) error {
	if err := s.EnqueueDue(app, time.Now()); err != nil {
		return err
	}
	expr := fmt.Sprintf("%d %d * * *", s.Minute, s.Hour)
	if s.Hourly {
		expr = fmt.Sprintf("%d * * * *", s.Minute)
	}
	return app.Cron().Add("ll_durable_"+s.Kind, expr, func() {
		if err := s.EnqueueDue(app, time.Now()); err != nil {
			app.Logger().Error("durable schedule enqueue failed", "kind", s.Kind)
		}
	})
}
