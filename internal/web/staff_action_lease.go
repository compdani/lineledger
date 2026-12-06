package web

import (
	"database/sql"
	"errors"
	"net/http"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/editlock"
	"github.com/compdani/lineledger/internal/ledger"
)

func beginStaffActionLease(e *core.RequestEvent, tx core.App, tenant *access.AuthorizedTenant, resource, id string) (func(core.App) error, error) {
	return editlock.New(nil, nil).BeginStaffWrite(tx, tenant.Principal.ActorID, tenant.Company.Id, resource, id,
		e.Request.Header.Get(headerEditLockToken), e.Request.Header.Get(headerEditLockVersion))
}

func staffActionLeaseError(e *core.RequestEvent, err error) error {
	var locked *editlock.Locked
	var lost *editlock.Lost
	switch {
	case errors.As(err, &locked):
		return writeStaffLocked(e, locked)
	case errors.As(err, &lost):
		return e.JSON(http.StatusConflict, map[string]any{"message": lost.Error(), "state": lost.State})
	case errors.Is(err, sql.ErrNoRows):
		return e.NotFoundError("The requested record wasn't found.", nil)
	default:
		return documentAPIError(e, err)
	}
}

func runStaffLedgerAction[T any](e *core.RequestEvent, policy *access.Access, tenant *access.AuthorizedTenant,
	resource string, id int64, apply func(*ledger.Service) (T, error)) error {
	var result T
	err := e.App.RunInTransaction(func(tx core.App) error {
		record, err := tx.FindFirstRecordByFilter(resource, "company = {:company} && public_id = {:id} && deleted_at = ''",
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
		return staffActionLeaseError(e, err)
	}
	return e.JSON(http.StatusOK, result)
}
