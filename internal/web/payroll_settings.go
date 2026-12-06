package web

import (
	"errors"
	"net/http"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/router"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/companies"
)

// RegisterPayrollSettingsRoutes mounts Laravel's settings/payroll screen's
// generic fields:
//
//	GET /api/lineledger/companies/{slug}/payroll-settings
//	PUT /api/lineledger/companies/{slug}/payroll-settings
//
// Both match the page gate: any staff member with the Settings section.
func RegisterPayrollSettingsRoutes(r *router.Router[*core.RequestEvent], policy *access.Access, service *companies.Service) {
	base := companyCollectionPath + "/{slug}/payroll-settings"
	r.GET(base, func(e *core.RequestEvent) error {
		e.Response.Header().Set("Cache-Control", "no-store")
		actor, err := policy.AuthenticateRequest(e.App, e)
		if err != nil {
			return access.ToAPIError(e, err)
		}
		settings, err := service.GetPayrollSettings(e.Request.Context(), actor, e.Request.PathValue("slug"))
		if err != nil {
			return payrollSettingsError(e, err)
		}
		return e.JSON(http.StatusOK, settings)
	})
	r.PUT(base, func(e *core.RequestEvent) error {
		e.Response.Header().Set("Cache-Control", "no-store")
		actor, err := policy.AuthenticateRequest(e.App, e)
		if err != nil {
			return access.ToAPIError(e, err)
		}
		var input companies.UpdatePayrollSettingsInput
		if err := decodeStrictJSON(e, &input); err != nil {
			return err
		}
		settings, err := service.UpdatePayrollSettings(e.Request.Context(), actor, e.Request.PathValue("slug"), input)
		if err != nil {
			return payrollSettingsError(e, err)
		}
		return e.JSON(http.StatusOK, settings)
	})
}

func payrollSettingsError(e *core.RequestEvent, err error) error {
	var validation *companies.ValidationError
	if errors.As(err, &validation) {
		return e.JSON(http.StatusUnprocessableEntity, map[string]any{
			"message": "The given data was invalid.",
			"errors":  validation.Fields,
		})
	}
	return access.ToAPIError(e, err)
}
