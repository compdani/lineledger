package apiv1

import (
	"errors"
	"net/http"
	"strings"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/editlock"
)

// Staff reference-list writes reuse the validation and persistence helpers that
// the REST v1 adapters call. The only additions here are the staff edit lease
// and a transaction around the existing write. Keeping the business rules in
// one place means the Vue settings lists cannot drift from v1.
const (
	staffEditLockTokenHeader   = "X-Edit-Lock-Token"
	staffEditLockVersionHeader = "X-Edit-Lock-Version"
)

// StaffSaveReferenceList creates or updates one settings-list record from an
// authorized staff session. POST creates; PUT/PATCH updates the path id.
func StaffSaveReferenceList(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, kind string) error {
	if e.Request.Method == http.MethodPost {
		var status int
		var data any
		var writeErr error
		err := app.RunInTransaction(func(tx core.App) error {
			status, data, writeErr = persistStaffReferenceList(e, tx, tenant, kind, nil)
			return writeErr
		})
		if err != nil {
			return staffReferenceError(e, err)
		}
		return e.JSON(status, data)
	}

	id, err := staffReferenceListID(kind, e.Request.PathValue("id"))
	if err != nil {
		return staffReferenceError(e, access.ErrCrossTenantRecord)
	}
	existing, resource, err := findStaffReferenceList(app, tenant.Company.Id, kind, id)
	if err != nil {
		return staffReferenceError(e, err)
	}
	token := strings.TrimSpace(e.Request.Header.Get(staffEditLockTokenHeader))
	version := strings.TrimSpace(e.Request.Header.Get(staffEditLockVersionHeader))

	var status int
	var data any
	err = app.RunInTransaction(func(tx core.App) error {
		finish, lockErr := editlock.New(nil, nil).BeginStaffWrite(
			tx, tenant.Principal.ActorID, tenant.Company.Id, resource, existing.Id, token, version)
		if lockErr != nil {
			return lockErr
		}
		var writeErr error
		status, data, writeErr = persistStaffReferenceList(e, tx, tenant, kind, existing)
		if writeErr != nil {
			return writeErr
		}
		if finish != nil {
			return finish(tx)
		}
		return nil
	})
	if err != nil {
		return staffReferenceError(e, err)
	}
	return e.JSON(status, data)
}

// StaffDeleteReferenceList deletes one settings-list record under the staff
// edit lease and the v1 adapter's own reference checks.
//
// The adapter's delete helper already calls GuardMachineWrite: it refuses while
// anyone holds a live lease and touches the conflict version on success. Taking
// a lease here as well would make the caller's own lease refuse its own delete,
// so a supplied token is verified and released first, then the adapter's guard
// is the single writer check.
func StaffDeleteReferenceList(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, kind string) error {
	id, err := staffReferenceListID(kind, e.Request.PathValue("id"))
	if err != nil {
		return staffReferenceError(e, access.ErrCrossTenantRecord)
	}
	existing, resource, err := findStaffReferenceList(app, tenant.Company.Id, kind, id)
	if err != nil {
		return staffReferenceError(e, err)
	}
	token := strings.TrimSpace(e.Request.Header.Get(staffEditLockTokenHeader))
	version := strings.TrimSpace(e.Request.Header.Get(staffEditLockVersionHeader))
	if token != "" || version != "" {
		mgr := editlock.New(nil, nil)
		if err := mgr.Verify(app, tenant.Principal.ActorID, tenant.Company.Id, resource, existing.Id, token, version, true); err != nil {
			return staffReferenceError(e, err)
		}
		if err := mgr.Release(app, tenant.Principal.ActorID, token); err != nil {
			return staffReferenceError(e, err)
		}
	}

	err = app.RunInTransaction(func(tx core.App) error {
		if _, _, err := deleteStaffReferenceList(e, tx, tenant, kind); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return staffReferenceError(e, err)
	}
	return e.NoContent(http.StatusNoContent)
}

// staffReferenceError maps the staff lease results that the v1 routeError does
// not cover. A stale or replaced tab is a conflict the UI can reload from, not
// an internal error.
func staffReferenceError(e *core.RequestEvent, err error) error {
	var lost *editlock.Lost
	if errors.As(err, &lost) {
		return e.JSON(http.StatusConflict, map[string]any{
			"message": lost.Error(),
			"state":   lost.State,
		})
	}
	return routeError(e, err, "Unauthenticated")
}

func persistStaffReferenceList(
	e *core.RequestEvent,
	app core.App,
	tenant *access.AuthorizedTenant,
	kind string,
	existing *core.Record,
) (int, any, error) {
	switch kind {
	case "payment-terms":
		return persistPaymentTerm(e, app, tenant, existing)
	case "payment-methods":
		return persistPaymentMethod(e, app, tenant, existing)
	case "tax-agencies":
		return persistTaxAgency(e, app, tenant, existing, true)
	case "tax-codes":
		return persistTaxCode(e, app, tenant, existing)
	case "asset-categories":
		return persistAssetCategory(e, app, tenant, existing)
	case "classifications":
		return persistClassification(e, app, tenant, existing)
	case "locations":
		return persistLocation(e, app, tenant, existing)
	case "funds":
		return persistFund(e, app, tenant, existing)
	case "item-categories":
		return persistItemCategory(e, app, tenant, existing)
	default:
		return 0, nil, &clientError{status: http.StatusNotFound, text: "The requested reference list wasn't found."}
	}
}

func deleteStaffReferenceList(
	e *core.RequestEvent,
	app core.App,
	tenant *access.AuthorizedTenant,
	kind string,
) (int, any, error) {
	switch kind {
	case "payment-terms":
		return deletePaymentTerm(e, app, tenant, nil)
	case "payment-methods":
		return deletePaymentMethod(e, app, tenant, nil)
	case "tax-agencies":
		return deleteTaxAgency(e, app, tenant, nil)
	case "tax-codes":
		return deleteTaxCode(e, app, tenant, nil)
	case "asset-categories":
		return deleteAssetCategory(e, app, tenant, nil)
	case "classifications":
		return deleteDimensionReference(e, app, tenant, nil, dimensionSpec{
			collection: collectionClassifications, resourceType: resourceTypeClassification,
		})
	case "locations":
		return deleteDimensionReference(e, app, tenant, nil, dimensionSpec{
			collection: collectionLocations, resourceType: resourceTypeLocation,
		})
	case "funds":
		return deleteDimensionReference(e, app, tenant, nil, dimensionSpec{
			collection: collectionFunds, resourceType: resourceTypeFund, fund: true,
		})
	case "item-categories":
		return deleteStaffItemCategory(e, app, tenant)
	default:
		return 0, nil, &clientError{status: http.StatusNotFound, text: "The requested reference list wasn't found."}
	}
}

// findStaffReferenceList resolves the tenant-scoped record and the edit-lock
// resource that owns it. The v1 lookup helpers already hide cross-tenant ids.
func findStaffReferenceList(app core.App, companyID, kind string, id int64) (*core.Record, string, error) {
	switch kind {
	case "payment-terms":
		rec, err := paymentTermRecord(app, companyID, id)
		return rec, editlock.ResourcePaymentTerms, err
	case "payment-methods":
		rec, err := paymentMethodRecord(app, companyID, id)
		return rec, editlock.ResourcePaymentMethods, err
	case "tax-agencies":
		rec, err := taxAgencyRecord(app, companyID, id)
		return rec, editlock.ResourceTaxAgencies, err
	case "tax-codes":
		rec, err := taxCodeRecord(app, companyID, id)
		return rec, editlock.ResourceTaxCodes, err
	case "asset-categories":
		rec, err := assetCategoryRecord(app, companyID, id)
		return rec, editlock.ResourceAssetCategories, err
	case "classifications":
		rec, err := classificationRecord(app, companyID, id)
		return rec, editlock.ResourceClassifications, err
	case "locations":
		rec, err := locationRecord(app, companyID, id)
		return rec, editlock.ResourceLocations, err
	case "funds":
		rec, err := fundRecord(app, companyID, id)
		return rec, editlock.ResourceFunds, err
	case "item-categories":
		rec, err := itemCategoryRecord(app, companyID, id)
		return rec, editlock.ResourceItemCategories, err
	default:
		return nil, "", access.ErrCrossTenantRecord
	}
}

func staffReferenceListID(kind, raw string) (int64, error) {
	switch kind {
	case "payment-terms":
		return paymentTermID(raw)
	case "payment-methods":
		return paymentMethodID(raw)
	case "tax-agencies":
		return taxAgencyID(raw)
	case "tax-codes":
		return taxCodeID(raw)
	case "asset-categories":
		return assetCategoryID(raw)
	case "classifications", "locations", "funds":
		return dimensionReferenceID(raw)
	case "item-categories":
		return itemCategoryID(raw)
	default:
		return 0, access.ErrCrossTenantRecord
	}
}
