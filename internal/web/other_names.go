package web

import (
	"errors"
	"net/http"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/router"

	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/editlock"
	"github.com/compdani/lineledger/internal/ledger"
)

const otherNamesPath = APIPrefix + "/companies/{slug}/other-names"

// RegisterOtherNameRoutes exposes Settings -> Lists -> Other names. Laravel's
// route name is lists.other-names, so Section::forRouteName maps it to Lists
// only; the Settings section that hosts the navigation item grants nothing.
// Converting to a directory role additionally requires the destination section.
func RegisterOtherNameRoutes(r *router.Router[*core.RequestEvent], policy *access.Access, service *ledger.Service) {
	r.GET(otherNamesPath, func(e *core.RequestEvent) error {
		return listOtherNames(e, policy, service)
	})
	r.POST(otherNamesPath, func(e *core.RequestEvent) error {
		return saveOtherName(e, policy, service, true)
	})
	r.PUT(otherNamesPath+"/{id}", func(e *core.RequestEvent) error {
		return saveOtherName(e, policy, service, false)
	})
	r.POST(otherNamesPath+"/{id}/actions/convert", func(e *core.RequestEvent) error {
		return convertOtherName(e, policy, service)
	})
}

func otherNameTenant(e *core.RequestEvent, policy *access.Access) (*access.AuthorizedTenant, error) {
	e.Response.Header().Set("Cache-Control", "no-store")
	if policy == nil {
		return nil, e.InternalServerError("Other-name routes are not configured.", nil)
	}
	actor, err := policy.AuthenticateRequest(e.App, e)
	if err != nil {
		return nil, access.ToAPIError(e, err)
	}
	tenant, err := policy.AuthorizeSection(e.App, actor, e.Request.PathValue("slug"), auth.SectionLists)
	if err != nil {
		return nil, access.ToAPIError(e, err)
	}
	return tenant, nil
}

func listOtherNames(e *core.RequestEvent, policy *access.Access, service *ledger.Service) error {
	tenant, err := otherNameTenant(e, policy)
	if err != nil {
		return err
	}
	rows, err := service.ListOtherNames(e.Request.Context(), tenant.Principal, tenant.Company.Id)
	if err != nil {
		return otherNameError(e, err)
	}
	return e.JSON(http.StatusOK, map[string]any{"items": rows})
}

func saveOtherName(e *core.RequestEvent, policy *access.Access, service *ledger.Service, create bool) error {
	tenant, err := otherNameTenant(e, policy)
	if err != nil {
		return err
	}
	var input ledger.OtherNameInput
	if err := decodeStrictJSON(e, &input); err != nil {
		return err
	}
	if input.ID != 0 {
		return e.BadRequestError("Submit one valid other name without a body ID.", nil)
	}
	status := http.StatusCreated
	if !create {
		input.ID, err = positivePublicID(e.Request.PathValue("id"))
		if err != nil {
			return e.NotFoundError("The requested other name wasn't found.", nil)
		}
		status = http.StatusOK
	}
	var result ledger.OtherNameResult
	if create {
		result, err = service.SaveOtherName(e.Request.Context(), tenant.Principal, tenant.Company.Id, input)
	} else {
		err = e.App.RunInTransaction(func(tx core.App) error {
			rec, findErr := tx.FindFirstRecordByFilter("contacts",
				"company = {:company} && public_id = {:id} && deleted_at = ''",
				map[string]any{"company": tenant.Company.Id, "id": input.ID})
			if findErr != nil {
				return ledger.ErrContactNotFound
			}
			finish, lockErr := beginStaffActionLease(e, tx, tenant, editlock.ResourceContacts, rec.Id)
			if lockErr != nil {
				return lockErr
			}
			result, err = ledger.NewService(tx, policy).SaveOtherName(e.Request.Context(), tenant.Principal, tenant.Company.Id, input)
			if err != nil {
				return err
			}
			if finish != nil {
				return finish(tx)
			}
			return nil
		})
	}
	if err != nil {
		var locked *editlock.Locked
		var lost *editlock.Lost
		if errors.As(err, &locked) || errors.As(err, &lost) {
			return staffActionLeaseError(e, err)
		}
		return otherNameError(e, err)
	}
	return e.JSON(status, result)
}

func convertOtherName(e *core.RequestEvent, policy *access.Access, service *ledger.Service) error {
	tenant, err := otherNameTenant(e, policy)
	if err != nil {
		return err
	}
	id, err := positivePublicID(e.Request.PathValue("id"))
	if err != nil {
		return e.NotFoundError("The requested other name wasn't found.", nil)
	}
	var body struct {
		Role string `json:"role"`
	}
	if err := decodeStrictJSON(e, &body); err != nil {
		return err
	}
	var result ledger.OtherNameResult
	err = e.App.RunInTransaction(func(tx core.App) error {
		rec, findErr := tx.FindFirstRecordByFilter("contacts",
			"company = {:company} && public_id = {:id} && deleted_at = ''",
			map[string]any{"company": tenant.Company.Id, "id": id})
		if findErr != nil {
			return ledger.ErrContactNotFound
		}
		finish, lockErr := beginStaffActionLease(e, tx, tenant, editlock.ResourceContacts, rec.Id)
		if lockErr != nil {
			return lockErr
		}
		result, err = ledger.NewService(tx, policy).ConvertOtherName(e.Request.Context(), tenant.Principal, tenant.Company.Id, id, body.Role)
		if err != nil {
			return err
		}
		if finish != nil {
			return finish(tx)
		}
		return nil
	})
	if err != nil {
		var locked *editlock.Locked
		var lost *editlock.Lost
		if errors.As(err, &locked) || errors.As(err, &lost) {
			return staffActionLeaseError(e, err)
		}
		return otherNameError(e, err)
	}
	return e.JSON(http.StatusOK, result)
}

func otherNameError(e *core.RequestEvent, err error) error {
	switch {
	case errors.Is(err, ledger.ErrContactNotFound):
		return e.NotFoundError("The requested other name wasn't found.", nil)
	case errors.Is(err, ledger.ErrInvalidContact):
		return e.BadRequestError("The other name contains invalid fields.", nil)
	case errors.Is(err, ledger.ErrContactConflict):
		return e.Error(http.StatusConflict, "The other name changed. Reload it and try again.", nil)
	default:
		return access.ToAPIError(e, err)
	}
}
