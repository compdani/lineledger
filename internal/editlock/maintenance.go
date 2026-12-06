package editlock

import (
	"time"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
)

const (
	PruneJobID      = "ll_prune_edit_locks"
	PruneExpression = "0 0 * * *"
)

// PruneExpired uses the operator retention setting for a manual or scheduled sweep.
func PruneExpired(app core.App) (int, error) {
	manager := New(nil, nil)
	return manager.Prune(app, int(manager.cfg.PruneAfter/(24*time.Hour)))
}

// RegisterPrune registers the midnight UTC sweep after migrations have run.
// The same idempotent sweep runs on startup to catch up missed windows.
func RegisterPrune(app core.App) error {
	if app == nil || app.Cron() == nil {
		return ErrInvalidApp
	}
	if _, err := PruneExpired(app); err != nil {
		return err
	}
	return app.Cron().Add(PruneJobID, PruneExpression, func() {
		if _, err := PruneExpired(app); err != nil {
			app.Logger().Error("Edit lease cleanup failed", "job", PruneJobID)
		}
	})
}
