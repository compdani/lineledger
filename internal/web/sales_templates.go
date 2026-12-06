package web

import (
	"database/sql"
	"errors"
	"net/http"
	"strings"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/router"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/editlock"
	"github.com/compdani/lineledger/internal/ledger"
)

// RegisterSalesTemplateRoutes mounts the settings form-style CRUD and the
// invoice-template CRUD. Laravel gates the settings list by Lists and the
// template pages by Customers.
func RegisterSalesTemplateRoutes(r *router.Router[*core.RequestEvent], policy *access.Access, service *ledger.Service) {
	base := APIPrefix + "/companies/{slug}"

	r.GET(base+"/form-styles", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionLists)
		if err != nil {
			return err
		}
		styles, err := service.ListFormStyles(e.Request.Context(), tenant.Principal, tenant.Company.Id)
		if err != nil {
			return salesTemplateError(e, err)
		}
		return e.JSON(http.StatusOK, map[string]any{"items": styles})
	})
	r.POST(base+"/form-styles", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionLists)
		if err != nil {
			return err
		}
		var input ledger.FormStyleInput
		if err := decodeStrictJSON(e, &input); err != nil || input.ID != 0 {
			if err != nil {
				return err
			}
			return e.BadRequestError("Submit one form style without a body ID.", nil)
		}
		result, err := service.SaveFormStyle(e.Request.Context(), tenant.Principal, tenant.Company.Id, input)
		if err != nil {
			return salesTemplateError(e, err)
		}
		return e.JSON(http.StatusCreated, result)
	})
	r.PUT(base+"/form-styles/{id}", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionLists)
		if err != nil {
			return err
		}
		id, err := positivePublicID(e.Request.PathValue("id"))
		if err != nil {
			return e.NotFoundError("The requested form style wasn't found.", nil)
		}
		var input ledger.FormStyleInput
		if err := decodeStrictJSON(e, &input); err != nil || input.ID != 0 {
			if err != nil {
				return err
			}
			return e.BadRequestError("Submit one form style without a body ID.", nil)
		}
		input.ID = id
		return runSalesTemplateWrite(e, policy, tenant, editlock.ResourceFormStyles, id, func(s *ledger.Service) (any, error) {
			return s.SaveFormStyle(e.Request.Context(), tenant.Principal, tenant.Company.Id, input)
		})
	})

	r.GET(base+"/invoice-templates", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionCustomers)
		if err != nil {
			return err
		}
		templates, err := service.ListInvoiceTemplates(e.Request.Context(), tenant.Principal, tenant.Company.Id)
		if err != nil {
			return salesTemplateError(e, err)
		}
		return e.JSON(http.StatusOK, map[string]any{"items": templates})
	})
	r.GET(base+"/invoice-templates/{id}", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionCustomers)
		if err != nil {
			return err
		}
		id, err := positivePublicID(e.Request.PathValue("id"))
		if err != nil {
			return e.NotFoundError("The requested invoice template wasn't found.", nil)
		}
		result, err := service.ReadInvoiceTemplate(e.Request.Context(), tenant.Principal, tenant.Company.Id, id)
		if err != nil {
			return salesTemplateError(e, err)
		}
		return e.JSON(http.StatusOK, result)
	})
	r.POST(base+"/invoice-templates", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionCustomers)
		if err != nil {
			return err
		}
		var input ledger.InvoiceTemplateInput
		if err := decodeStrictJSON(e, &input); err != nil || input.ID != 0 {
			if err != nil {
				return err
			}
			return e.BadRequestError("Submit one invoice template without a body ID.", nil)
		}
		result, err := service.SaveInvoiceTemplate(e.Request.Context(), tenant.Principal, tenant.Company.Id, input)
		if err != nil {
			return salesTemplateError(e, err)
		}
		return e.JSON(http.StatusCreated, result)
	})
	r.PUT(base+"/invoice-templates/{id}", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionCustomers)
		if err != nil {
			return err
		}
		id, err := positivePublicID(e.Request.PathValue("id"))
		if err != nil {
			return e.NotFoundError("The requested invoice template wasn't found.", nil)
		}
		var input ledger.InvoiceTemplateInput
		if err := decodeStrictJSON(e, &input); err != nil || input.ID != 0 {
			if err != nil {
				return err
			}
			return e.BadRequestError("Submit one invoice template without a body ID.", nil)
		}
		input.ID = id
		return runSalesTemplateWrite(e, policy, tenant, editlock.ResourceInvoiceTemplates, id, func(s *ledger.Service) (any, error) {
			return s.SaveInvoiceTemplate(e.Request.Context(), tenant.Principal, tenant.Company.Id, input)
		})
	})
	r.DELETE(base+"/invoice-templates/{id}", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionCustomers)
		if err != nil {
			return err
		}
		id, err := positivePublicID(e.Request.PathValue("id"))
		if err != nil {
			return e.NotFoundError("The requested invoice template wasn't found.", nil)
		}
		err = e.App.RunInTransaction(func(tx core.App) error {
			record, err := tx.FindFirstRecordByFilter(ledger.CollectionInvoiceTemplates,
				"company = {:company} && public_id = {:id} && deleted_at = ''",
				dbx.Params{"company": tenant.Company.Id, "id": id})
			if err != nil {
				return err
			}
			finish, err := beginStaffActionLease(e, tx, tenant, ledger.CollectionInvoiceTemplates, record.Id)
			if err != nil {
				return err
			}
			// Finish the lease before the soft delete: Touch re-reads the record
			// and a tombstone would look cross-tenant.
			if finish != nil {
				if err := finish(tx); err != nil {
					return err
				}
			}
			return ledger.NewService(tx, policy).DeleteInvoiceTemplate(e.Request.Context(), tenant.Principal, tenant.Company.Id, id)
		})
		if err != nil {
			return salesTemplateError(e, err)
		}
		return e.NoContent(http.StatusNoContent)
	})
}

// runSalesTemplateWrite takes the editor lease by record id, runs the service
// write in the same transaction, and releases the lease on success.
func runSalesTemplateWrite(e *core.RequestEvent, policy *access.Access, tenant *access.AuthorizedTenant,
	resource string, id int64, apply func(*ledger.Service) (any, error)) error {
	var result any
	err := e.App.RunInTransaction(func(tx core.App) error {
		record, err := tx.FindFirstRecordByFilter(resource,
			"company = {:company} && public_id = {:id}",
			dbx.Params{"company": tenant.Company.Id, "id": id})
		if err != nil {
			return err
		}
		finish, err := beginStaffActionLease(e, tx, tenant, resource, record.Id)
		if err != nil {
			return err
		}
		result, err = apply(ledger.NewService(tx, policy))
		if err != nil {
			return err
		}
		if finish != nil {
			return finish(tx)
		}
		return nil
	})
	if err != nil {
		return salesTemplateError(e, err)
	}
	return e.JSON(http.StatusOK, result)
}

func salesTemplateError(e *core.RequestEvent, err error) error {
	var fields *ledger.V1FieldErrors
	var lost *editlock.Lost
	var locked *editlock.Locked
	switch {
	case errors.As(err, &fields):
		return e.JSON(http.StatusUnprocessableEntity, map[string]any{
			"message": "The given data was invalid.",
			"errors":  fields.Fields,
		})
	case errors.As(err, &lost):
		return e.JSON(http.StatusConflict, map[string]any{"message": lost.Error(), "state": lost.State})
	case errors.As(err, &locked):
		return writeStaffLocked(e, locked)
	case errors.Is(err, sql.ErrNoRows):
		return e.NotFoundError("The requested record wasn't found.", nil)
	case errors.Is(err, ledger.ErrInvalidDocument):
		return e.JSON(http.StatusUnprocessableEntity, map[string]any{
			"message": strings.TrimSpace(err.Error()),
			"errors":  map[string][]string{"name": {"The given data was invalid."}},
		})
	default:
		return documentAPIError(e, err)
	}
}
