package web

import (
	"errors"
	"io"
	"net/http"
	"time"

	"ganigeorgiev.com/pocketbase/pocketbase/apis"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/router"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/stripe"
)

const stripeWebhookPath = "/stripe/webhook"
const stripeCallbackPath = "/stripe/connect/callback"
const stripeSettingsPath = "/{slug}/settings/stripe"
const portalPayPath = "/pay/{slug}/pay"

func RegisterStripeRoutes(r *router.Router[*core.RequestEvent], policy *access.Access, service *stripe.Service) func(*core.RequestEvent) error {
	owner := func(e *core.RequestEvent) (*access.AuthorizedTenant, error) {
		e.Response.Header().Set("Cache-Control", "no-store")
		actor, err := policy.AuthenticateRequest(e.App, e)
		if err != nil {
			return nil, access.ToAPIError(e, err)
		}
		tenant, err := policy.AuthorizeCompanyBySlug(e.App, actor, e.Request.PathValue("slug"), stripe.OwnerOptions)
		return tenant, access.ToAPIError(e, err)
	}
	r.GET(APIPrefix+"/companies/{slug}/stripe", func(e *core.RequestEvent) error {
		tenant, err := owner(e)
		if err != nil {
			return err
		}
		account := tenant.Company.GetString("stripe_account_id")
		return e.JSON(http.StatusOK, map[string]any{
			"configured": service.Configured(), "account_id": account,
			"needs_attention": account != "" && !tenant.Company.GetDateTime("stripe_disconnected_at").IsZero(),
		})
	})
	connect := func(e *core.RequestEvent) error {
		tenant, err := owner(e)
		if err != nil {
			return err
		}
		// ServeMux also dispatches HEAD to GET patterns. Prefetchers must
		// not create OAuth states.
		if e.Request.Method == http.MethodHead {
			return e.NoContent(http.StatusOK)
		}
		location, err := service.BeginConnect(e.App, tenant)
		if err != nil {
			return stripeRouteError(e, err, "Couldn't start the Stripe connection.")
		}
		return e.JSON(http.StatusOK, map[string]string{"url": location})
	}
	r.DELETE(stripeSettingsPath+"/disconnect", func(e *core.RequestEvent) error {
		tenant, err := owner(e)
		if err != nil {
			return err
		}
		if err := service.Disconnect(e.App, tenant); err != nil {
			return stripeRouteError(e, err, "Couldn't disconnect Stripe.")
		}
		return e.NoContent(http.StatusNoContent)
	})
	// The GET callback loads the SPA. It immediately removes the OAuth values
	// from the URL and submits them here with the staff session's bearer token.
	r.POST(stripeCallbackPath, func(e *core.RequestEvent) error {
		e.Response.Header().Set("Cache-Control", "no-store")
		actor, err := policy.AuthenticateRequest(e.App, e)
		if err != nil {
			return access.ToAPIError(e, err)
		}
		var input struct {
			State     string `json:"state"`
			Code      string `json:"code"`
			Cancelled bool   `json:"cancelled"`
		}
		if err := decodeStrictJSON(e, &input); err != nil {
			return err
		}
		slug, err := service.FinishConnect(e.Request.Context(), e.App, actor, input.State, input.Code, input.Cancelled)
		if err != nil {
			return stripeRouteError(e, err, "Couldn't connect Stripe. Start the connection again from company settings.")
		}
		return e.JSON(http.StatusOK, map[string]string{"company": slug})
	}).Bind(apis.SkipSuccessActivityLog())
	r.POST(stripeWebhookPath, func(e *core.RequestEvent) error {
		e.Request.Body = http.MaxBytesReader(e.Response, e.Request.Body, 1<<20)
		body, err := io.ReadAll(e.Request.Body)
		var limitErr *http.MaxBytesError
		switch {
		case errors.As(err, &limitErr):
			return e.Error(http.StatusRequestEntityTooLarge, "Stripe event exceeds the request limit.", nil)
		case err != nil:
			return e.BadRequestError("Couldn't read Stripe event.", nil)
		}
		err = service.Receive(e.App, body, e.Request.Header.Get("Stripe-Signature"), time.Now())
		switch {
		case errors.Is(err, stripe.ErrUnsigned):
			return e.BadRequestError("Invalid Stripe signature or event.", nil)
		case err != nil:
			return e.InternalServerError("Couldn't receive Stripe event.", nil)
		}
		return e.JSON(http.StatusOK, map[string]bool{"received": true})
	}).Bind(apis.SkipSuccessActivityLog())
	r.POST(portalPayPath, func(e *core.RequestEvent) error {
		tenant, _, err := portalCustomerContext(e, policy)
		if err != nil {
			return err
		}
		if err := decodeStrictJSON(e, &struct{}{}); err != nil {
			return err
		}
		location, err := service.Checkout(e.Request.Context(), e.App, tenant, portalLinkedContact)
		if err != nil {
			return stripeRouteError(e, err, "Couldn't start the payment. Please try again later.")
		}
		return e.JSON(http.StatusOK, map[string]string{"url": location})
	}).Bind(apis.SkipSuccessActivityLog())
	return connect
}

func stripeRouteError(e *core.RequestEvent, err error, fallback string) error {
	switch {
	case errors.Is(err, stripe.ErrState):
		return e.ForbiddenError("Invalid or expired Stripe connection state.", nil)
	case errors.Is(err, stripe.ErrUnavailable):
		return e.Error(http.StatusServiceUnavailable, "Online card payments are unavailable.", nil)
	case errors.Is(err, stripe.ErrNoBalance):
		return e.Error(http.StatusConflict, "There is no eligible invoice balance to pay.", nil)
	case errors.Is(err, access.ErrAccessDenied), errors.Is(err, access.ErrAudienceForbidden),
		errors.Is(err, access.ErrAccountIneligible), errors.Is(err, access.ErrPermissionDenied),
		errors.Is(err, access.ErrSectionForbidden), errors.Is(err, access.ErrUnauthenticated),
		errors.Is(err, access.ErrCompanySetupIncomplete), errors.Is(err, access.ErrLegalAcceptanceRequired),
		errors.Is(err, access.ErrMaintenanceMode):
		return access.ToAPIError(e, err)
	default:
		return e.Error(http.StatusBadGateway, fallback, nil)
	}
}
