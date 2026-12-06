package admin_test

import (
	"net/http"
	"testing"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/audit"
)

// Every API key change reaches the site security log; other audit rows do not.
func TestAdminSecurityListsEveryAPIKeyChange(t *testing.T) {
	env := newEnv(t)
	if err := env.app.RunInTransaction(func(tx core.App) error {
		for _, action := range []string{"api_key.created", "api_key.updated", "api_key.rotated", "api_key.revoked", "fund.created"} {
			if err := audit.Append(tx, audit.Event{
				CompanyID: env.company.Id, ActorCollection: "users", ActorID: env.owner.Id,
				Action: action, ResourceType: "api_key", ResourceID: "key1", OccurredAt: nowUTC(),
			}); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for event, want := range map[string]int{
		"api_key_created": 1, "api_key_updated": 1, "api_key_rotated": 1, "api_key_revoked": 1, "fund_created": 0,
	} {
		data := decode[adminSecurityJSON](t, env.expect(http.MethodGet, "/api/lineledger/admin/security?event="+event, "", env.adminTk, http.StatusOK))
		if len(data.Logs) != want {
			t.Errorf("%s rows = %d, want %d", event, len(data.Logs), want)
		}
	}
}
