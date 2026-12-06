package web

import (
	"errors"
	"net/http"
	"strings"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/router"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/ledger"
)

// RegisterCompanyCurrencySettingsRoutes mounts the staff currency settings
// snapshot and manual-rate write.
//
// GET  /api/lineledger/companies/{slug}/currencies
//
//	Settings section, Cache-Control: no-store. Returns home currency, currencies
//	still available to enable, enabled foreign currencies with active mapped
//	accounts, and stored rates whose quote is the home currency. Rates are exact
//	decimal text for this tenant plus explicitly shared rows (empty company).
//
// POST /api/lineledger/companies/{slug}/currencies/rates
//
//	Settings section, no-store. Body is
//	{"currency_code","rate","rate_date"}. Reuses Service.SetManualExchangeRate
//	with base = foreign currency and quote = company home currency.
//
// POST /api/lineledger/companies/{slug}/currencies/revaluations posts and
// reverses a period-end adjustment using stored rates and optional overrides.
func RegisterCompanyCurrencySettingsRoutes(r *router.Router[*core.RequestEvent], policy *access.Access, service *ledger.Service) {
	base := APIPrefix + "/companies/{slug}/currencies"
	r.GET(base, func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionSettings)
		if err != nil {
			return err
		}
		settings, err := service.GetCompanyCurrencySettings(e.Request.Context(), tenant.Principal, tenant.Company.Id)
		if err != nil {
			return companyCurrencyReadError(e, err)
		}
		return e.JSON(http.StatusOK, settings)
	})
	r.POST(base+"/rates", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionSettings)
		if err != nil {
			return err
		}
		var body struct {
			CurrencyCode string `json:"currency_code"`
			Rate         string `json:"rate"`
			RateDate     string `json:"rate_date"`
		}
		if err := decodeStrictJSON(e, &body); err != nil {
			return err
		}
		rateDate, err := ledger.ParseDateOnly(strings.TrimSpace(body.RateDate))
		if err != nil {
			return e.BadRequestError("Enter an enabled foreign currency, a positive exchange rate, and a valid date.", nil)
		}
		saved, err := service.SetCompanyManualExchangeRate(e.Request.Context(), tenant.Principal, tenant.Company.Id, ledger.ManualExchangeRateInput{
			ForeignCurrency: body.CurrencyCode,
			Rate:            body.Rate,
			RateDate:        rateDate,
		})
		if err != nil {
			return companyCurrencyWriteError(e, err)
		}
		return e.JSON(http.StatusOK, saved)
	})
	r.POST(base+"/{id}/deactivate", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionSettings)
		if err != nil {
			return err
		}
		code, err := service.DeactivateCompanyCurrency(e.Request.Context(), tenant.Principal, tenant.Company.Id, e.Request.PathValue("id"))
		if err != nil {
			return companyCurrencyWriteError(e, err)
		}
		return e.JSON(http.StatusOK, map[string]any{"currency_code": code, "is_active": false})
	})
	r.POST(base+"/revaluations", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionSettings)
		if err != nil {
			return err
		}
		var body struct {
			AsOf          ledger.DateOnly   `json:"as_of_date"`
			RateOverrides map[string]string `json:"rate_overrides"`
		}
		if err := decodeStrictJSON(e, &body); err != nil {
			return err
		}
		result, err := service.RevalueCurrency(e.Request.Context(), tenant.Principal, tenant.Company.Id, body.AsOf, body.RateOverrides)
		switch {
		case err == nil && result == nil:
			return e.NoContent(http.StatusNoContent)
		case err == nil:
			return e.JSON(http.StatusCreated, result)
		case errors.Is(err, ledger.ErrDocumentConflict):
			return e.Error(http.StatusConflict, err.Error(), nil)
		case errors.Is(err, ledger.ErrInvalidExchangeRate):
			return e.BadRequestError("Enter a valid closing exchange rate.", nil)
		case isCompanyCurrencyAccessError(err):
			return access.ToAPIError(e, err)
		default:
			return documentAPIError(e, err)
		}
	})
}

func companyCurrencyReadError(e *core.RequestEvent, err error) error {
	if isCompanyCurrencyAccessError(err) {
		return access.ToAPIError(e, err)
	}
	return e.InternalServerError("Couldn't load currency settings.", err)
}

func companyCurrencyWriteError(e *core.RequestEvent, err error) error {
	if errors.Is(err, ledger.ErrInvalidExchangeRate) || errors.Is(err, ledger.ErrInvalidDate) {
		return e.BadRequestError("Enter an enabled foreign currency, a positive exchange rate, and a valid date.", nil)
	}
	if isCompanyCurrencyAccessError(err) {
		return access.ToAPIError(e, err)
	}
	return e.InternalServerError("Couldn't save the exchange rate.", err)
}

func isCompanyCurrencyAccessError(err error) bool {
	return errors.Is(err, access.ErrUnauthenticated) ||
		errors.Is(err, access.ErrMaintenanceMode) ||
		errors.Is(err, access.ErrAccessDenied) ||
		errors.Is(err, access.ErrCrossTenantRecord) ||
		errors.Is(err, access.ErrSectionDisabled) ||
		errors.Is(err, access.ErrFieldNotAllowed) ||
		errors.Is(err, access.ErrInvalidPreferenceKey) ||
		errors.Is(err, access.ErrLegalAcceptanceRequired) ||
		errors.Is(err, access.ErrCompanySetupIncomplete) ||
		errors.Is(err, access.ErrAudienceForbidden) ||
		errors.Is(err, access.ErrAccountIneligible) ||
		errors.Is(err, access.ErrSectionForbidden) ||
		errors.Is(err, access.ErrPermissionDenied) ||
		errors.Is(err, access.ErrInvalidActor)
}
