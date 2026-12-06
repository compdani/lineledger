package web

import (
	"database/sql"
	"errors"
	"net/http"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/router"

	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/companies"
	"github.com/compdani/lineledger/internal/editlock"
)

// RegisterInvoiceSettingsRoutes mounts Laravel's settings.invoices screen.
//
//	GET /api/lineledger/companies/{slug}/invoice-settings
//	PUT /api/lineledger/companies/{slug}/invoice-settings
//
// GET matches the page gate: any staff member with the Settings section.
// PUT matches Gate::authorize('update', company): Owner or Admin. The write
// takes the company's staff edit lease in the same transaction as the merge.
func RegisterInvoiceSettingsRoutes(r *router.Router[*core.RequestEvent], policy *access.Access, service *companies.Service) {
	base := companyCollectionPath + "/{slug}/invoice-settings"
	r.GET(base, func(e *core.RequestEvent) error {
		e.Response.Header().Set("Cache-Control", "no-store")
		actor, err := policy.AuthenticateRequest(e.App, e)
		if err != nil {
			return access.ToAPIError(e, err)
		}
		settings, err := service.GetInvoiceSettings(e.Request.Context(), actor, e.Request.PathValue("slug"))
		if err != nil {
			return invoiceSettingsError(e, err)
		}
		return e.JSON(http.StatusOK, settings)
	})
	// Laravel's customer pages read these choices themselves.
	r.GET(companyCollectionPath+"/{slug}/customer-document-settings", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionCustomers)
		if err != nil {
			return err
		}
		settings, err := companies.SalesDocumentSettings(e.App, tenant.Company)
		if err != nil {
			return e.InternalServerError("Couldn't load the document settings.", err)
		}
		return e.JSON(http.StatusOK, settings)
	})
	r.PUT(base, func(e *core.RequestEvent) error {
		e.Response.Header().Set("Cache-Control", "no-store")
		actor, err := policy.AuthenticateRequest(e.App, e)
		if err != nil {
			return access.ToAPIError(e, err)
		}
		var input companies.InvoiceSettingsInput
		if err := decodeStrictJSON(e, &input); err != nil {
			return err
		}
		lease := func(txApp core.App, tenant *access.AuthorizedTenant, company *core.Record) (func(core.App) error, error) {
			return beginStaffActionLease(e, txApp, tenant, editlock.ResourceCompanies, company.Id)
		}
		settings, err := service.UpdateInvoiceSettings(e.Request.Context(), actor, e.Request.PathValue("slug"), input, lease)
		if err != nil {
			return invoiceSettingsError(e, err)
		}
		return e.JSON(http.StatusOK, settings)
	})
}

func invoiceSettingsError(e *core.RequestEvent, err error) error {
	var validation *companies.ValidationError
	var locked *editlock.Locked
	var lost *editlock.Lost
	switch {
	case errors.As(err, &validation):
		return e.JSON(http.StatusUnprocessableEntity, map[string]any{
			"message": "The given data was invalid.",
			"errors":  validation.Fields,
		})
	case errors.Is(err, companies.ErrCompanyChanged):
		return e.Error(http.StatusConflict, "The company changed since you opened it. Reload before saving.", nil)
	case errors.As(err, &locked):
		return writeStaffLocked(e, locked)
	case errors.As(err, &lost):
		return e.JSON(http.StatusConflict, map[string]any{"message": lost.Error(), "state": lost.State})
	case errors.Is(err, sql.ErrNoRows):
		return e.NotFoundError("The requested company wasn't found.", nil)
	default:
		return access.ToAPIError(e, err)
	}
}
