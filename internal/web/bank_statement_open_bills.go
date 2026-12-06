package web

import (
	"net/http"
	"strings"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/router"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/ledger"
)

const bankStatementLineOpenBillsPath = APIPrefix + "/companies/{slug}/bank-statement-lines/{id}/open-bills"

// RegisterBankStatementLineOpenBillRoutes mounts the read-only payee bill
// selector for one committed statement line. It is intentionally separate from
// the statement import routes so command wiring can opt in explicitly.
func RegisterBankStatementLineOpenBillRoutes(r *router.Router[*core.RequestEvent], policy *access.Access, service *ledger.Service) {
	r.GET(bankStatementLineOpenBillsPath, bankStatementRoute(policy, func(e *core.RequestEvent, tenant *access.AuthorizedTenant) error {
		lineID, err := positivePublicID(e.Request.PathValue("id"))
		if err != nil {
			return bankStatementResponse(e, 0, nil, ledger.ErrBankStatementLineNotFound)
		}
		rawContactID := strings.TrimSpace(e.Request.URL.Query().Get("contact_id"))
		if rawContactID == "" {
			return e.BadRequestError("Choose the payee before listing open bills.", nil)
		}
		contactID, err := positivePublicID(rawContactID)
		if err != nil {
			return e.BadRequestError("Choose a valid payee before listing open bills.", nil)
		}

		bills, err := service.ListBankStatementLineOpenBills(
			e.Request.Context(),
			tenant.Principal,
			tenant.Company.Id,
			lineID,
			contactID,
		)
		return bankStatementResponse(e, http.StatusOK, bills, err)
	}))
}
