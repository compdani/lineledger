package web

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/router"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/ledger"
)

const quickBooksControlAccountsPath = APIPrefix + "/companies/{slug}/import-from-quickbooks/control-accounts"

// RegisterQuickBooksControlAccounts mounts the control-account confirmation and
// remapping step shared by both QuickBooks import modes.
//
// GET returns the nine control roles, current assignments, and active company
// candidate accounts. PUT atomically applies the chosen role -> account public
// ID mapping. Both require Settings authorization on the route, and the ledger
// service rechecks Settings authorization inside its transaction.
func RegisterQuickBooksControlAccounts(r *router.Router[*core.RequestEvent], policy *access.Access, service *ledger.Service) {
	r.GET(quickBooksControlAccountsPath, func(e *core.RequestEvent) error {
		e.Response.Header().Set("Cache-Control", "no-store")
		tenant, err := authorizeQuickBooksRoute(e, policy)
		if err != nil {
			return err
		}
		state, err := service.GetQuickBooksControlAccounts(e.Request.Context(), tenant.Principal, tenant.Company.Id)
		if err != nil {
			return access.ToAPIError(e, err)
		}
		return e.JSON(http.StatusOK, state)
	})

	r.PUT(quickBooksControlAccountsPath, func(e *core.RequestEvent) error {
		e.Response.Header().Set("Cache-Control", "no-store")
		tenant, err := authorizeQuickBooksRoute(e, policy)
		if err != nil {
			return err
		}

		var body struct {
			Mapping map[string]int64 `json:"mapping"`
		}
		e.Request.Body = http.MaxBytesReader(e.Response, e.Request.Body, 1<<20)
		dec := json.NewDecoder(e.Request.Body)
		dec.DisallowUnknownFields()
		if err := dec.Decode(&body); err != nil || dec.Decode(new(json.RawMessage)) != io.EOF || body.Mapping == nil {
			return e.BadRequestError("Submit a JSON object containing a mapping of control roles to account IDs.", nil)
		}

		state, err := service.CommitQuickBooksControlAccounts(e.Request.Context(), tenant.Principal, tenant.Company.Id, body.Mapping)
		if err != nil {
			switch {
			case errors.Is(err, ledger.ErrInvalidAccount):
				return e.BadRequestError(err.Error(), nil)
			case errors.Is(err, ledger.ErrAccountNotFound):
				return e.NotFoundError("One or more chosen accounts were not found.", nil)
			default:
				return access.ToAPIError(e, err)
			}
		}
		return e.JSON(http.StatusOK, state)
	})
}

func authorizeQuickBooksRoute(e *core.RequestEvent, policy *access.Access) (*access.AuthorizedTenant, error) {
	actor, err := policy.AuthenticateRequest(e.App, e)
	if err != nil {
		return nil, access.ToAPIError(e, err)
	}
	tenant, err := policy.AuthorizeCompanyBySlug(e.App, actor, e.Request.PathValue("slug"), access.CompanyAuthOptions{
		AllSections:          ledger.QuickBooksImportSections,
		AllowIncompleteSetup: true,
	})
	if err != nil {
		return nil, access.ToAPIError(e, err)
	}
	return tenant, nil
}
