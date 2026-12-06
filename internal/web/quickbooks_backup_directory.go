package web

import (
	"net/http"

	"ganigeorgiev.com/pocketbase/pocketbase/apis"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/router"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/ledger"
)

func registerQuickBooksBackupDirectory(r *router.Router[*core.RequestEvent], path string,
	authorize func(*core.RequestEvent) (*access.AuthorizedTenant, error), service *ledger.Service) {
	r.GET(path, func(e *core.RequestEvent) error {
		tenant, err := authorize(e)
		if err != nil {
			return err
		}
		review, err := service.ReviewQuickBooksBackupDirectory(tenant.Principal, tenant.Company.Id,
			e.Request.PathValue("runId"), e.Request.PathValue("id"))
		if err != nil {
			return quickBooksJobError(e, err)
		}
		return e.JSON(http.StatusOK, review)
	})
	r.POST(path+"/{mode}", func(e *core.RequestEvent) error {
		tenant, err := authorize(e)
		if err != nil {
			return err
		}
		mode := e.Request.PathValue("mode")
		if mode != "preview" && mode != "commit" {
			return e.NotFoundError("The requested restore action was not found.", nil)
		}
		var req ledger.QuickBooksBackupDirectoryRequest
		if err := decodeStrictJSON(e, &req); err != nil {
			return err
		}
		result, err := service.RestoreQuickBooksBackupDirectory(e.Request.Context(), tenant.Principal, tenant.Company.Id,
			e.Request.PathValue("runId"), e.Request.PathValue("id"), req, mode == "commit")
		if err != nil {
			return quickBooksJobError(e, err)
		}
		return e.JSON(http.StatusOK, result)
	}).Bind(apis.BodyLimit(128 << 10)) // Room for a full selection of the largest keys.
}
