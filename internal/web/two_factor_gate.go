package web

import (
	"errors"
	"net/http"
	"time"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
)

// requireCompanyTwoFactor applies Laravel's 2fa.confirm step-up to the company
// settings page's routes. Callers must authenticate and authorize membership
// and role first, so a non-member still receives the uniform not-found
// response and the step-up does not reveal that the company exists. A caller
// that receives an error must finish the request with companyStepUpError.
func requireCompanyTwoFactor(e *core.RequestEvent) error {
	_, err := auth.RequireTwoFactorConfirmed(e.App, bearerToken(e), time.Now().UTC())
	if errors.Is(err, auth.ErrTwoFactorRequired) || errors.Is(err, auth.ErrRecentAuthRequired) {
		return auth.ErrTwoFactorRequired
	}
	return err
}

// companyStepUpError writes the step-up refusal, or maps any other
// authorization failure. It is always a handler's final return.
func companyStepUpError(e *core.RequestEvent, err error) error {
	if errors.Is(err, auth.ErrTwoFactorRequired) {
		return e.JSON(http.StatusForbidden, map[string]any{
			"message": "Confirm your identity to continue.",
			"code":    "recent_auth_required",
		})
	}
	return access.ToAPIError(e, err)
}
