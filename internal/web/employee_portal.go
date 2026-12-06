package web

import (
	"database/sql"
	"errors"
	"net/http"
	"net/mail"
	"strconv"
	"strings"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/router"

	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/editlock"
	"github.com/compdani/lineledger/internal/ledger"
	"github.com/compdani/lineledger/internal/reporting"
)

const employeePortalBase = APIPrefix + "/portal/employee/{slug}"

// registerEmployeePortalRoutes mounts the employee self-service API. Every
// handler authorizes the employee audience and company slug first; the ledger
// service then rechecks the live contact, payroll profile and mailbox binding
// inside its transaction.
func registerEmployeePortalRoutes(r *router.Router[*core.RequestEvent], policy *access.Access, service *ledger.Service) {
	r.GET(employeePortalBase, func(e *core.RequestEvent) error {
		return employeePortalDashboard(e, policy, service)
	})
	r.GET(employeePortalBase+"/info", func(e *core.RequestEvent) error {
		return employeePortalInfo(e, policy, service)
	})
	r.PUT(employeePortalBase+"/info", func(e *core.RequestEvent) error {
		return employeePortalSaveInfo(e, policy, service)
	})
	r.GET(employeePortalBase+"/time", func(e *core.RequestEvent) error {
		return employeePortalTime(e, policy, service)
	})
	r.POST(employeePortalBase+"/time", func(e *core.RequestEvent) error {
		return employeePortalSaveTime(e, policy, service, 0)
	})
	r.PUT(employeePortalBase+"/time/{id}", func(e *core.RequestEvent) error {
		id, err := positivePublicID(e.Request.PathValue("id"))
		if err != nil {
			return e.NotFoundError("The requested time entry wasn't found.", nil)
		}
		return employeePortalSaveTime(e, policy, service, id)
	})
	r.DELETE(employeePortalBase+"/time/{id}", func(e *core.RequestEvent) error {
		return employeePortalDeleteTime(e, policy, service)
	})
	r.GET(employeePortalBase+"/time/{id}/history", func(e *core.RequestEvent) error {
		return employeePortalTimeHistory(e, policy, service)
	})
	r.GET(employeePortalBase+"/time-off", func(e *core.RequestEvent) error {
		return employeePortalTimeOff(e, policy, service)
	})
	r.POST(employeePortalBase+"/time-off", func(e *core.RequestEvent) error {
		return employeePortalSubmitTimeOff(e, policy, service)
	})
	r.POST(employeePortalBase+"/time-off/{id}/cancel", func(e *core.RequestEvent) error {
		return employeePortalCancelTimeOff(e, policy, service)
	})
	r.GET(employeePortalBase+"/pay-stubs", func(e *core.RequestEvent) error {
		return employeePortalPayStubs(e, policy, service)
	})
	r.GET(employeePortalBase+"/pay-stubs/{id}/pdf", func(e *core.RequestEvent) error {
		return employeePortalPayStubPDF(e, policy, service)
	})
	r.POST(employeePortalBase+"/logout", func(e *core.RequestEvent) error {
		return employeePortalLogout(e, policy)
	})
	r.POST(employeePortalBase+"/password-sign-in", func(e *core.RequestEvent) error {
		return employeePortalPasswordSignIn(e, service)
	})
	r.PUT(employeePortalBase+"/password", func(e *core.RequestEvent) error {
		return employeePortalSetPassword(e, policy, service)
	})
}

func employeePortalDashboard(e *core.RequestEvent, policy *access.Access, service *ledger.Service) error {
	tenant, err := authorizePortal(e, policy, access.ActorEmployee)
	if err != nil {
		return err
	}
	result, err := service.EmployeeDashboard(e.Request.Context(), tenant.Principal, tenant.Company.Id)
	if err != nil {
		return employeePortalError(e, err)
	}
	return e.JSON(http.StatusOK, result)
}

func employeePortalInfo(e *core.RequestEvent, policy *access.Access, service *ledger.Service) error {
	tenant, err := authorizePortal(e, policy, access.ActorEmployee)
	if err != nil {
		return err
	}
	result, err := service.EmployeeInfo(e.Request.Context(), tenant.Principal, tenant.Company.Id)
	if err != nil {
		return employeePortalError(e, err)
	}
	return e.JSON(http.StatusOK, result)
}

func employeePortalSaveInfo(e *core.RequestEvent, policy *access.Access, service *ledger.Service) error {
	tenant, err := authorizePortal(e, policy, access.ActorEmployee)
	if err != nil {
		return err
	}
	// The strict decoder refuses pay, tax, role, approver and status fields that
	// are not part of Laravel's self-edit whitelist.
	var input ledger.EmployeeInfoInput
	if err := decodeStrictJSON(e, &input); err != nil {
		return err
	}
	result, err := service.UpdateOwnEmployeeInfo(e.Request.Context(), tenant.Principal, tenant.Company.Id, input, e.RealIP(), e.Request.UserAgent())
	if err != nil {
		return employeePortalError(e, err)
	}
	return e.JSON(http.StatusOK, result)
}

func employeePortalTime(e *core.RequestEvent, policy *access.Access, service *ledger.Service) error {
	tenant, err := authorizePortal(e, policy, access.ActorEmployee)
	if err != nil {
		return err
	}
	result, err := service.EmployeeTimePage(e.Request.Context(), tenant.Principal, tenant.Company.Id)
	if err != nil {
		return employeePortalError(e, err)
	}
	return e.JSON(http.StatusOK, result)
}

func employeePortalSaveTime(e *core.RequestEvent, policy *access.Access, service *ledger.Service, publicID int64) error {
	tenant, err := authorizePortal(e, policy, access.ActorEmployee)
	if err != nil {
		return err
	}
	var input ledger.OwnTimeEntryInput
	if err := decodeStrictJSON(e, &input); err != nil {
		return err
	}
	result, err := service.SaveOwnTimeEntry(e.Request.Context(), tenant.Principal, tenant.Company.Id, input, publicID)
	if err != nil {
		return employeePortalError(e, err)
	}
	status := http.StatusOK
	if publicID == 0 {
		status = http.StatusCreated
	}
	return e.JSON(status, result)
}

func employeePortalDeleteTime(e *core.RequestEvent, policy *access.Access, service *ledger.Service) error {
	tenant, err := authorizePortal(e, policy, access.ActorEmployee)
	if err != nil {
		return err
	}
	id, err := positivePublicID(e.Request.PathValue("id"))
	if err != nil {
		return e.NotFoundError("The requested time entry wasn't found.", nil)
	}
	if err := service.DeleteOwnTimeEntry(e.Request.Context(), tenant.Principal, tenant.Company.Id, id); err != nil {
		return employeePortalError(e, err)
	}
	return e.NoContent(http.StatusNoContent)
}

func employeePortalTimeHistory(e *core.RequestEvent, policy *access.Access, service *ledger.Service) error {
	tenant, err := authorizePortal(e, policy, access.ActorEmployee)
	if err != nil {
		return err
	}
	id, err := positivePublicID(e.Request.PathValue("id"))
	if err != nil {
		return e.NotFoundError("The requested time entry wasn't found.", nil)
	}
	items, err := service.OwnTimeEntryHistory(e.Request.Context(), tenant.Principal, tenant.Company.Id, id)
	if err != nil {
		return employeePortalError(e, err)
	}
	return e.JSON(http.StatusOK, map[string]any{"items": items})
}

func employeePortalTimeOff(e *core.RequestEvent, policy *access.Access, service *ledger.Service) error {
	tenant, err := authorizePortal(e, policy, access.ActorEmployee)
	if err != nil {
		return err
	}
	query := e.Request.URL.Query()
	result, err := service.EmployeeTimeOffPage(e.Request.Context(), tenant.Principal, tenant.Company.Id,
		strings.TrimSpace(query.Get("from")), strings.TrimSpace(query.Get("to")))
	if err != nil {
		return employeePortalError(e, err)
	}
	return e.JSON(http.StatusOK, result)
}

func employeePortalSubmitTimeOff(e *core.RequestEvent, policy *access.Access, service *ledger.Service) error {
	tenant, err := authorizePortal(e, policy, access.ActorEmployee)
	if err != nil {
		return err
	}
	var input ledger.OwnTimeOffInput
	if err := decodeStrictJSON(e, &input); err != nil {
		return err
	}
	result, err := service.SubmitOwnTimeOffRequest(e.Request.Context(), tenant.Principal, tenant.Company.Id, input)
	if err != nil {
		return employeePortalError(e, err)
	}
	return e.JSON(http.StatusCreated, result)
}

func employeePortalCancelTimeOff(e *core.RequestEvent, policy *access.Access, service *ledger.Service) error {
	tenant, err := authorizePortal(e, policy, access.ActorEmployee)
	if err != nil {
		return err
	}
	id, err := positivePublicID(e.Request.PathValue("id"))
	if err != nil {
		return e.NotFoundError("The requested time-off request wasn't found.", nil)
	}
	result, err := service.CancelOwnTimeOffRequest(e.Request.Context(), tenant.Principal, tenant.Company.Id, id)
	if err != nil {
		return employeePortalError(e, err)
	}
	return e.JSON(http.StatusOK, result)
}

func employeePortalPayStubs(e *core.RequestEvent, policy *access.Access, service *ledger.Service) error {
	tenant, err := authorizePortal(e, policy, access.ActorEmployee)
	if err != nil {
		return err
	}
	items, err := service.EmployeePayStubs(e.Request.Context(), tenant.Principal, tenant.Company.Id)
	if err != nil {
		return employeePortalError(e, err)
	}
	return e.JSON(http.StatusOK, map[string]any{"items": items})
}

func employeePortalPayStubPDF(e *core.RequestEvent, policy *access.Access, service *ledger.Service) error {
	tenant, err := authorizePortal(e, policy, access.ActorEmployee)
	if err != nil {
		return err
	}
	id, err := positivePublicID(e.Request.PathValue("id"))
	if err != nil {
		return e.NotFoundError("The requested pay statement wasn't found.", nil)
	}
	stub, err := service.EmployeePayStub(e.Request.Context(), tenant.Principal, tenant.Company.Id, id)
	if err != nil {
		return employeePortalError(e, err)
	}
	doc, filename := reporting.EmployeePayStubDocument(e.App, tenant.Company, stub)
	return portalStreamPDF(e, doc, filename, "inline")
}

// employeePortalPasswordSignIn is the employee password form. It is anonymous:
// the company and mailbox are resolved server-side and every credential refusal
// returns the same 401 body after the same bcrypt work.
func employeePortalPasswordSignIn(e *core.RequestEvent, service *ledger.Service) error {
	e.Response.Header().Set("Cache-Control", "no-store")
	var body struct {
		Email    string `json:"email"`
		Password string `json:"password"`
	}
	if err := decodeStrictJSON(e, &body); err != nil {
		return err
	}
	email := strings.TrimSpace(body.Email)
	if email == "" {
		return validationError(e, "email", "The email field is required.")
	}
	parsed, err := mail.ParseAddress(email)
	if err != nil || !strings.EqualFold(parsed.Address, email) {
		return validationError(e, "email", "The email field must be a valid email address.")
	}
	if body.Password == "" {
		return validationError(e, "password", "The password field is required.")
	}

	token, err := service.EmployeePortalPasswordSignIn(
		e.Request.Context(), e.Request.PathValue("slug"), email, body.Password,
		e.RealIP(), e.Request.UserAgent())
	if err != nil {
		return employeePortalPasswordError(e, err)
	}
	return e.JSON(http.StatusOK, map[string]any{"token": token})
}

// employeePortalSetPassword sets the first password or changes an existing one
// for the signed-in employee's company enrollment. A change signs out the
// account's other sessions and returns a fresh session for this company.
func employeePortalSetPassword(e *core.RequestEvent, policy *access.Access, service *ledger.Service) error {
	tenant, err := authorizePortal(e, policy, access.ActorEmployee)
	if err != nil {
		return err
	}
	var input ledger.EmployeePortalPasswordInput
	if err := decodeStrictJSON(e, &input); err != nil {
		return err
	}
	result, err := service.SetOwnPortalPassword(
		e.Request.Context(), tenant.Principal, tenant.Company.Id, input,
		e.RealIP(), e.Request.UserAgent())
	if err != nil {
		return employeePortalPasswordError(e, err)
	}
	return e.JSON(http.StatusOK, result)
}

// employeePortalPasswordError maps the password refusals. A credential failure
// is deliberately identical for every cause; throttling is the only distinct
// outcome and carries Laravel's retry message.
func employeePortalPasswordError(e *core.RequestEvent, err error) error {
	var throttled *ledger.PortalPasswordThrottledError
	if errors.As(err, &throttled) {
		seconds := int(throttled.RetryAfter.Seconds()) + 1
		if seconds < 1 {
			seconds = 1
		}
		e.Response.Header().Set("Retry-After", strconv.Itoa(seconds))
		return e.JSON(http.StatusTooManyRequests, map[string]any{
			"message": "Too many attempts. Please try again in " + strconv.Itoa(seconds) + " seconds.",
		})
	}
	var validation *ledger.PortalPasswordValidationError
	if errors.As(err, &validation) {
		return e.JSON(http.StatusUnprocessableEntity, map[string]any{
			"message": "The given data was invalid.",
			"errors":  validation.Fields,
		})
	}
	if errors.Is(err, ledger.ErrPortalPasswordCredentials) {
		return e.JSON(http.StatusUnauthorized, map[string]any{
			"message": "These credentials do not match our records.",
		})
	}
	return access.ToAPIError(e, err)
}

// employeePortalLogout ends the employee portal session server-side by rotating
// the account's token key. Every token issued to that portal identity stops on
// its next request; the SPA then clears its stored token. This is stronger than
// Laravel's single-session invalidation and is recorded as an auth difference.
func employeePortalLogout(e *core.RequestEvent, policy *access.Access) error {
	tenant, err := authorizePortal(e, policy, access.ActorEmployee)
	if err != nil {
		return err
	}
	account, err := e.App.FindRecordById(auth.CollectionEmployeePortal, tenant.Principal.ActorID)
	if err != nil {
		return access.ToAPIError(e, access.ErrAccessDenied)
	}
	email := account.Email()
	account.RefreshTokenKey()
	if err := e.App.Save(account); err != nil {
		return e.InternalServerError("Couldn't end the portal session.", err)
	}
	if err := auth.RecordEmployeePortalLoggedOut(e.App, tenant.Company.Id, account.Id, email, e.RealIP(), e.Request.UserAgent()); err != nil {
		return e.InternalServerError("Couldn't record the portal logout.", err)
	}
	return e.NoContent(http.StatusNoContent)
}

// employeePortalError maps the self-service refusals. Laravel returns a 422
// validation response for form mistakes, 403 for an entry that is no longer
// editable and 404 for anything not owned by the signed-in employee.
func employeePortalError(e *core.RequestEvent, err error) error {
	switch {
	case editlock.IsLocked(err):
		return e.Error(http.StatusLocked, "Your employer is updating your details right now. Please try again in a few minutes.", nil)
	case errors.Is(err, ledger.ErrEmployeeInfoStale):
		return e.Error(http.StatusConflict, "Your details were opened or updated by your employer while this page was open. Reload to see the latest before saving.", nil)
	case errors.Is(err, ledger.ErrPeriodLocked):
		return e.Error(http.StatusLocked, "That date is in a closed period and can no longer be changed.", nil)
	case errors.Is(err, ledger.ErrDocumentNotFound), errors.Is(err, sql.ErrNoRows):
		return e.NotFoundError("The requested record wasn't found.", nil)
	case errors.Is(err, ledger.ErrDocumentConflict):
		return e.ForbiddenError("This record can no longer be changed.", nil)
	case errors.Is(err, ledger.ErrInvalidDocument), errors.Is(err, ledger.ErrInvalidDate):
		message := strings.TrimPrefix(err.Error(), ledger.ErrInvalidDocument.Error()+": ")
		message = strings.TrimPrefix(message, ledger.ErrInvalidDate.Error()+": ")
		return e.JSON(http.StatusUnprocessableEntity, map[string]any{
			"message": message,
			"errors":  map[string][]string{},
		})
	default:
		return access.ToAPIError(e, err)
	}
}
