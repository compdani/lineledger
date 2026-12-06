package oauth

import (
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
)

const (
	expiredGrantSchedule = "ll_prune_mcp_oauth"
	unusedClientAge      = 7 * 24 * time.Hour
)

func RegisterPrune(app core.App) error {
	return app.Cron().Add(expiredGrantSchedule, "17 0 * * *", func() {
		if err := pruneExpired(app, time.Now().UTC()); err != nil {
			app.Logger().Error("MCP OAuth cleanup failed", "job", expiredGrantSchedule)
		}
	})
}

func pruneExpired(app core.App, cutoff time.Time) error {
	return app.RunInTransaction(func(tx core.App) error {
		for _, table := range []string{codes, accesses, refreshes, challenges, consents} {
			if _, err := tx.DB().NewQuery("DELETE FROM " + table + " WHERE expires_at <= {:now}").
				Bind(dbx.Params{"now": cutoff}).Execute(); err != nil {
				return err
			}
		}
		// Registration needs no sign-in. Drop clients nobody has an open grant or
		// pending authorization for; a connector registers again when needed.
		_, err := tx.DB().NewQuery("DELETE FROM " + clients + " WHERE created <= {:old}" +
			" AND id NOT IN (SELECT client FROM " + codes + " UNION SELECT client FROM " + accesses +
			" UNION SELECT client FROM " + refreshes + " UNION SELECT client FROM " + challenges + ")").
			Bind(dbx.Params{"old": cutoff.Add(-unusedClientAge).Format("2006-01-02 15:04:05.000Z")}).Execute()
		return err
	})
}
