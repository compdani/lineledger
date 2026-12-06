package mcp

import (
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/oauth"
)

const expiredProposalSchedule = "ll_prune_mcp_proposals"

// RegisterPrune removes expired proposals after their retry window. OAuth
// rotation tombstones remain available through the original refresh expiry.
func RegisterPrune(app core.App) error {
	if err := oauth.RegisterPrune(app); err != nil {
		return err
	}
	return app.Cron().Add(expiredProposalSchedule, "17 0 * * *", func() {
		cutoff := time.Now().UTC().Add(-24 * time.Hour)
		if _, err := app.DB().NewQuery("DELETE FROM " + proposalsCollection + " WHERE expires_at <= {:cutoff}").
			Bind(dbx.Params{"cutoff": cutoff}).Execute(); err != nil {
			app.Logger().Error("MCP proposal cleanup failed", "job", expiredProposalSchedule)
		}
	})
}
