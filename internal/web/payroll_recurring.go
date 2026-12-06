package web

import (
	"net/http"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/router"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/ledger"
)

func registerPayrollRecurringRoutes(r *router.Router[*core.RequestEvent], policy *access.Access, service *ledger.Service, base string) {
	path := base + "/profiles/{id}/recurring-items"
	r.GET(path, func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionPayroll)
		if err != nil {
			return err
		}
		id, err := positivePublicID(e.Request.PathValue("id"))
		if err != nil {
			return e.NotFoundError("The requested employee wasn't found.", nil)
		}
		items, err := service.PayrollRecurringItems(e.Request.Context(), tenant.Principal, tenant.Company.Id, id)
		if err != nil {
			return documentAPIError(e, err)
		}
		return e.JSON(http.StatusOK, map[string]any{"items": items})
	})
	r.PUT(path, func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionPayroll)
		if err != nil {
			return err
		}
		id, err := positivePublicID(e.Request.PathValue("id"))
		if err != nil {
			return e.NotFoundError("The requested employee wasn't found.", nil)
		}
		var input struct {
			Items []ledger.PayrollRecurringItem `json:"items"`
		}
		if err := decodeStrictJSON(e, &input); err != nil {
			return err
		}
		if input.Items == nil {
			return e.BadRequestError("Supply the employee's recurring payroll items.", nil)
		}
		if err := service.SetPayrollRecurringItems(e.Request.Context(), tenant.Principal, tenant.Company.Id, id, input.Items); err != nil {
			return documentAPIError(e, err)
		}
		return e.NoContent(http.StatusNoContent)
	})
}
