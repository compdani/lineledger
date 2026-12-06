package web

import (
	"net/http"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/router"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/ledger"
)

// RegisterEstimateRoutes mounts the staff estimate (quote) workflows. Estimates
// are non-posting: they never create a journal entry. Conversion uses the
// existing invoice and sales-order services, so the resulting document is a
// draft that still needs its own post action.
func RegisterEstimateRoutes(r *router.Router[*core.RequestEvent], policy *access.Access, service *ledger.Service) {
	base := APIPrefix + "/companies/{slug}/estimates"

	route := func(handler func(*core.RequestEvent, *access.AuthorizedTenant, int64) error) func(*core.RequestEvent) error {
		return func(e *core.RequestEvent) error {
			tenant, err := authorizeSectionRoute(e, policy, auth.SectionCustomers)
			if err != nil {
				return err
			}
			var id int64
			if raw := e.Request.PathValue("id"); raw != "" {
				id, err = positivePublicID(raw)
				if err != nil {
					return documentAPIError(e, ledger.ErrDocumentNotFound)
				}
			}
			return handler(e, tenant, id)
		}
	}

	r.GET(base, route(func(e *core.RequestEvent, tenant *access.AuthorizedTenant, _ int64) error {
		query := e.Request.URL.Query()
		items, err := service.ListEstimates(e.Request.Context(), tenant.Principal, tenant.Company.Id, ledger.EstimateListFilter{
			Search: query.Get("q"),
			Status: query.Get("status"),
			Limit:  -1,
		})
		if err != nil {
			return documentAPIError(e, err)
		}
		page := parseListPage(query)
		total := int64(len(items))
		start := page.Offset
		if start > len(items) {
			start = len(items)
		}
		end := start + page.Limit
		if end > len(items) {
			end = len(items)
		}
		return e.JSON(http.StatusOK, map[string]any{"items": items[start:end], "meta": paginationMeta(page, total)})
	}))

	r.GET(base+"/{id}", route(func(e *core.RequestEvent, tenant *access.AuthorizedTenant, id int64) error {
		result, err := service.GetEstimate(e.Request.Context(), tenant.Principal, tenant.Company.Id, id)
		if err != nil {
			return documentAPIError(e, err)
		}
		return e.JSON(http.StatusOK, result)
	}))

	r.POST(base, route(func(e *core.RequestEvent, tenant *access.AuthorizedTenant, _ int64) error {
		var input ledger.EstimateInput
		if err := decodeStrictJSON(e, &input); err != nil {
			return err
		}
		if input.ID != 0 {
			return e.BadRequestError("Submit one valid estimate without a body ID.", nil)
		}
		result, err := service.SaveEstimate(e.Request.Context(), tenant.Principal, tenant.Company.Id, input)
		if err != nil {
			return documentAPIError(e, err)
		}
		return e.JSON(http.StatusCreated, result)
	}))

	r.PUT(base+"/{id}", route(func(e *core.RequestEvent, tenant *access.AuthorizedTenant, id int64) error {
		var input ledger.EstimateInput
		if err := decodeStrictJSON(e, &input); err != nil {
			return err
		}
		if input.ID != 0 {
			return e.BadRequestError("Submit one valid estimate without a body ID.", nil)
		}
		input.ID = id
		// GuardsEditLockedForm: a staff save honours the editor's lease and
		// refuses while someone else holds it.
		return runStaffLedgerAction(e, policy, tenant, ledger.CollectionEstimates, id, func(s *ledger.Service) (ledger.EstimateResult, error) {
			return s.SaveEstimate(e.Request.Context(), tenant.Principal, tenant.Company.Id, input)
		})
	}))

	r.DELETE(base+"/{id}", route(func(e *core.RequestEvent, tenant *access.AuthorizedTenant, id int64) error {
		err := e.App.RunInTransaction(func(tx core.App) error {
			record, err := tx.FindFirstRecordByFilter(
				ledger.CollectionEstimates,
				"company = {:company} && public_id = {:id} && deleted_at = ''",
				dbx.Params{"company": tenant.Company.Id, "id": id},
			)
			if err != nil {
				return err
			}
			finish, err := beginStaffActionLease(e, tx, tenant, ledger.CollectionEstimates, record.Id)
			if err != nil {
				return err
			}
			// Finish the lease before the soft delete: the lease guard refuses a
			// record whose deleted_at is already set.
			if finish != nil {
				if err := finish(tx); err != nil {
					return err
				}
			}
			return ledger.NewService(tx, policy).DeleteEstimate(e.Request.Context(), tenant.Principal, tenant.Company.Id, id)
		})
		if err != nil {
			return staffActionLeaseError(e, err)
		}
		return e.NoContent(http.StatusNoContent)
	}))

	r.POST(base+"/{id}/actions/{action}", route(func(e *core.RequestEvent, tenant *access.AuthorizedTenant, id int64) error {
		switch e.Request.PathValue("action") {
		case "accept":
			return runStaffLedgerAction(e, policy, tenant, ledger.CollectionEstimates, id, func(s *ledger.Service) (ledger.EstimateResult, error) {
				return s.AcceptEstimate(e.Request.Context(), tenant.Principal, tenant.Company.Id, id)
			})
		case "reject":
			return runStaffLedgerAction(e, policy, tenant, ledger.CollectionEstimates, id, func(s *ledger.Service) (ledger.EstimateResult, error) {
				return s.RejectEstimate(e.Request.Context(), tenant.Principal, tenant.Company.Id, id)
			})
		case "convert":
			return runStaffLedgerAction(e, policy, tenant, ledger.CollectionEstimates, id, func(s *ledger.Service) (ledger.InvoiceResult, error) {
				return s.ConvertEstimateToInvoice(e.Request.Context(), tenant.Principal, tenant.Company.Id, id)
			})
		case "convert-to-sales-order":
			return runStaffLedgerAction(e, policy, tenant, ledger.CollectionEstimates, id, func(s *ledger.Service) (ledger.SalesOrderResult, error) {
				return s.ConvertEstimateToSalesOrder(e.Request.Context(), tenant.Principal, tenant.Company.Id, id)
			})
		default:
			return e.NotFoundError("The requested estimate action wasn't found.", nil)
		}
	}))
}
