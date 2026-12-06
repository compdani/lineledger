// Package access implements LineLedger's fail-closed authorization layer,
// typed principal model, explicit collection access manifest, native rule
// enforcement hooks, and the /api/lineledger/me identity endpoint for Phase 1
// (migration plan item 13).
package access

import (
	"errors"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
)

// Sentinel errors returned by the access service.
var (
	// ErrUnauthenticated indicates missing, invalid, expired, or rotated auth credentials.
	ErrUnauthenticated = errors.New("authentication required")

	// ErrAudienceForbidden indicates a valid PocketBase auth record whose collection
	// or actor kind is not permitted on this surface (for example, PocketBase
	// _superusers or a portal token accessing a staff-only route).
	ErrAudienceForbidden = errors.New("actor audience is not permitted")

	// ErrAccountIneligible indicates an interactive account that is unverified,
	// inactive, administratively disabled, or has no remaining live portal links.
	ErrAccountIneligible = errors.New("account is not eligible")

	// ErrMaintenanceMode indicates operator maintenance mode is active and the
	// caller is not an application site administrator.
	ErrMaintenanceMode = errors.New("application is currently in maintenance mode")

	// ErrLegalAcceptanceRequired indicates a staff user has not accepted the
	// current required version of every legal document.
	ErrLegalAcceptanceRequired = errors.New("legal acceptance is required")

	// ErrCompanySetupIncomplete indicates an authorized staff member's company has
	// not yet completed onboarding setup (setup_completed_at is empty).
	ErrCompanySetupIncomplete = errors.New("company setup is incomplete")

	// ErrAccessDenied indicates the requested tenant or resource is unavailable
	// to this principal. It is deliberately uniform across nonexistent IDs,
	// soft-deleted tenants, and unauthorized memberships to prevent existence leaks.
	ErrAccessDenied = errors.New("resource not accessible")

	// ErrCrossTenantRecord indicates a record lookup either did not exist or did
	// not belong to the authorized company. Both cases map to the exact same 404.
	ErrCrossTenantRecord = errors.New("resource not found")

	// ErrSectionDisabled indicates the requested application section is switched
	// off by the platform-wide kill switch (or feature gate).
	ErrSectionDisabled = errors.New("section is not available")

	// ErrSectionForbidden indicates the authenticated tenant member does not have
	// access to the requested application section.
	ErrSectionForbidden = errors.New("section access denied")

	// ErrPermissionDenied indicates the principal lacks the required company role,
	// company permission, site-admin flag, or API scope.
	ErrPermissionDenied = errors.New("insufficient permissions")

	// ErrTwoFactorEnrollmentRequired indicates a company requires two-factor
	// authentication and this owners/admins session did not pass both factors.
	ErrTwoFactorEnrollmentRequired = errors.New("two-factor authentication is required")

	// ErrInvalidActor indicates a nil, zero-value, unverified, or unsupported Principal.
	ErrInvalidActor = errors.New("unverified or invalid principal")

	// ErrFieldNotAllowed indicates a client supplied a disallowed or server-managed
	// field in a native self-write request body.
	ErrFieldNotAllowed = errors.New("field is not allowed")

	// ErrInvalidPreferenceKey indicates a malformed preference key.
	ErrInvalidPreferenceKey = errors.New("invalid preference key")
)

// ToAPIError maps an access error to a safe, consistent PocketBase API error
// without leaking cross-tenant or nonexistent resource existence.
func ToAPIError(e *core.RequestEvent, err error) error {
	if err == nil {
		return nil
	}

	switch {
	case errors.Is(err, ErrUnauthenticated):
		return e.UnauthorizedError("Authentication is required.", nil)
	case errors.Is(err, ErrMaintenanceMode):
		return e.Error(503, "Service temporarily unavailable for maintenance.", nil)
	case errors.Is(err, ErrAccessDenied),
		errors.Is(err, ErrCrossTenantRecord),
		errors.Is(err, ErrSectionDisabled):
		// Uniform 404 prevents distinguishing nonexistent, deleted, disabled, or
		// cross-tenant identifiers.
		return e.NotFoundError("The requested resource wasn't found.", nil)
	case errors.Is(err, ErrFieldNotAllowed),
		errors.Is(err, ErrInvalidPreferenceKey):
		return e.BadRequestError(err.Error(), nil)
	case errors.Is(err, ErrLegalAcceptanceRequired):
		return e.ForbiddenError("You must accept the current legal agreements before continuing.", nil)
	case errors.Is(err, ErrCompanySetupIncomplete):
		return e.ForbiddenError("Complete company setup before accessing this resource.", nil)
	case errors.Is(err, ErrTwoFactorEnrollmentRequired):
		return e.ForbiddenError("This company requires two-factor authentication for owners and admins. Sign in again with the emailed code to continue.", nil)
	case errors.Is(err, ErrAudienceForbidden),
		errors.Is(err, ErrAccountIneligible),
		errors.Is(err, ErrSectionForbidden),
		errors.Is(err, ErrPermissionDenied),
		errors.Is(err, ErrInvalidActor):
		return e.ForbiddenError("You are not authorized to perform this action.", nil)
	default:
		return e.InternalServerError("Authorization check failed.", err)
	}
}
