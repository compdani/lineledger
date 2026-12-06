package web

import (
	"database/sql"
	"errors"
	"net/http"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/router"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/audit"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/ledger"
	"github.com/compdani/lineledger/internal/reporting"
)

// registerCashFlowActivityRoute re-routes one balance-sheet account to another
// cash-flow activity, removing it from any custom cash-flow section it was in
// (the section belonged to the old activity). Laravel performs the same write
// from the Cash Flow sections page.
func registerCashFlowActivityRoute(r *router.Router[*core.RequestEvent], policy *access.Access, base string) {
	r.PUT(base+"/cash-flow/activity", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionReports)
		if err != nil {
			return err
		}
		var input struct {
			Account  int64  `json:"account"`
			Activity string `json:"activity"`
		}
		if err := decodeStrictJSON(e, &input); err != nil || input.Account < 1 {
			return e.BadRequestError("Choose an account and a cash flow activity.", nil)
		}
		activity := strings.TrimSpace(input.Activity)
		if activity != "operating" && activity != "investing" && activity != "financing" {
			return e.BadRequestError("Choose operating, investing or financing.", nil)
		}
		err = e.App.RunInTransaction(func(tx core.App) error {
			if _, err := policy.AuthorizeInTx(tx, tenant.Principal, tenant.Company.Id, access.CompanyAuthOptions{
				AllowedAudiences: []access.ActorKind{access.ActorStaff}, AllSections: []auth.Section{auth.SectionReports},
			}); err != nil {
				return err
			}
			account, err := tx.FindFirstRecordByFilter(ledger.CollectionAccounts,
				"company = {:company} && public_id = {:id} && deleted_at = ''",
				dbx.Params{"company": tenant.Company.Id, "id": input.Account})
			if errors.Is(err, sql.ErrNoRows) {
				return ledger.ErrDocumentNotFound
			}
			if err != nil {
				return err
			}
			accountType, subtype := account.GetString("type"), account.GetString("subtype")
			if reporting.DefaultCashFlowActivity(accountType, subtype) == "" {
				return ledger.ErrInvalidDocument
			}
			previous := account.GetString("cash_flow_activity")
			if previous != activity {
				account.Set("cash_flow_activity", activity)
				if err := tx.Save(account); err != nil {
					return err
				}
				if err := audit.Append(tx, audit.Event{
					RequestDetails: tenant.Principal.AuditRequest,
					CompanyID:      tenant.Company.Id, ActorCollection: "users", ActorID: tenant.Principal.ActorID,
					Action: "account.cash_flow_activity_updated", ResourceType: "account", ResourceID: account.Id,
					OccurredAt: time.Now().UTC(),
					Payload:    map[string]any{"before": previous, "after": activity},
				}); err != nil {
					return err
				}
			}

			return nil
		})
		if err != nil {
			return documentAPIError(e, err)
		}
		return e.JSON(http.StatusOK, map[string]any{"account": input.Account, "activity": activity})
	})
}
