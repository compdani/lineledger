package web

import (
	"net/http"
	"strings"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/router"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/ledger"
)

// RegisterExpenseOptionRoutes mounts the read-only pay-now expense option
// snapshot used to populate the expense form. It is separate from the expense
// command routes so wiring can opt in explicitly.
func RegisterExpenseOptionRoutes(r *router.Router[*core.RequestEvent], policy *access.Access, service *ledger.Service) {
	base := APIPrefix + "/companies/{slug}/expenses"
	r.GET(base+"/options", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionVendors)
		if err != nil {
			return err
		}
		if kind := e.Request.URL.Query().Get("picker"); kind != "" {
			return respondFormOptions(e, tenant, "expenses", kind)
		}
		var expenseID int64
		if raw := strings.TrimSpace(e.Request.URL.Query().Get("expense_id")); raw != "" {
			expenseID, err = positivePublicID(raw)
			if err != nil {
				// A malformed, missing, or foreign record is rejected the same
				// way so callers cannot probe another tenant's expense ids.
				return expenseAPIError(e, ledger.ErrExpenseNotFound)
			}
		}
		options, err := service.GetExpenseOptions(e.Request.Context(), tenant.Principal, tenant.Company.Id, expenseID)
		if err != nil {
			return expenseAPIError(e, err)
		}
		return e.JSON(http.StatusOK, options)
	})
}
