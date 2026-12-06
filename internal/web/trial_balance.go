package web

import (
	"context"
	"errors"
	"net/http"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/router"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/ledger"
)

// RegisterTrialBalanceRoute exposes the cumulative ledger check and fiscal
// report to staff with reporting access.
func RegisterTrialBalanceRoute(r *router.Router[*core.RequestEvent], policy *access.Access, service *ledger.Service) {
	register := func(path string, calculate func(context.Context, *access.Principal, string, string) (ledger.TrialBalance, error)) {
		r.GET(APIPrefix+"/companies/{slug}"+path, func(e *core.RequestEvent) error {
			e.Response.Header().Set("Cache-Control", "no-store")
			actor, err := policy.AuthenticateRequest(e.App, e)
			if err != nil {
				return access.ToAPIError(e, err)
			}
			tenant, err := policy.AuthorizeSection(e.App, actor, e.Request.PathValue("slug"), auth.SectionReports)
			if err != nil {
				return access.ToAPIError(e, err)
			}
			report, err := calculate(e.Request.Context(), tenant.Principal, tenant.Company.Id, e.Request.URL.Query().Get("as_of"))
			switch {
			case err == nil:
				return e.JSON(http.StatusOK, report)
			case errors.Is(err, ledger.ErrInvalidDate):
				return e.BadRequestError("Specify as_of as a valid YYYY-MM-DD date.", nil)
			case errors.Is(err, ledger.ErrAmountRange):
				return e.Error(http.StatusUnprocessableEntity, "The trial balance exceeds the supported cent range.", nil)
			default:
				return access.ToAPIError(e, err)
			}
		})
	}
	register("/ledger/trial-balance", service.TrialBalance)
	register("/reports/trial-balance", service.FiscalTrialBalance)
}
