package web

import (
	"database/sql"
	"encoding/json"
	"errors"
	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/compdani/lineledger/internal/editlock"
	"io"
	"net/http"
	"strings"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/router"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/ledger"
)

const journalsPath = APIPrefix + "/companies/{slug}/journal-entries"

// RegisterJournalRoutes exposes staff commands over the native PocketBase
// authenticated router. Execute repeats company authorization in its transaction.
func RegisterJournalRoutes(r *router.Router[*core.RequestEvent], policy *access.Access, service *ledger.Service) {
	r.GET(journalsPath, func(e *core.RequestEvent) error {
		return listJournals(e, policy)
	})
	r.GET(journalsPath+"/{id}", func(e *core.RequestEvent) error {
		return viewJournal(e, policy)
	})
	r.POST(journalsPath, func(e *core.RequestEvent) error {
		return runJournalCommand(e, policy, service, ledger.ActionCreateDraft)
	})
	r.PATCH(journalsPath+"/{id}", func(e *core.RequestEvent) error {
		return runJournalCommand(e, policy, service, ledger.ActionUpdate)
	})

	r.DELETE(journalsPath+"/{id}", func(e *core.RequestEvent) error {
		tenant, err := authorizeAccountingRoute(e, policy)
		if err != nil {
			return err
		}
		id, err := positivePublicID(e.Request.PathValue("id"))
		if err != nil {
			return e.NotFoundError("The requested journal wasn't found.", nil)
		}
		var revision int64
		if raw := e.Request.URL.Query().Get("revision"); raw != "" {
			revision, err = positivePublicID(raw)
			if err != nil {
				return e.BadRequestError("Enter a valid journal revision.", nil)
			}
		}
		err = e.App.RunInTransaction(func(tx core.App) error {
			record, err := tx.FindFirstRecordByFilter(ledger.CollectionJournalEntries,
				"company = {:company} && public_id = {:id}", dbx.Params{"company": tenant.Company.Id, "id": id})
			if errors.Is(err, sql.ErrNoRows) {
				return ledger.ErrJournalNotFound
			}
			if err != nil {
				return err
			}
			finish, err := beginStaffActionLease(e, tx, tenant, editlock.ResourceJournalEntries, record.Id)
			if err != nil {
				return err
			}
			if finish != nil {
				if err := finish(tx); err != nil {
					return err
				}
			}
			return ledger.NewService(tx, policy).DeleteDraftJournal(e.Request.Context(), tenant.Principal, tenant.Company.Id, id, revision)
		})
		if err != nil {
			return staffActionLeaseError(e, err)
		}
		return e.NoContent(http.StatusNoContent)
	})
	r.POST(journalsPath+"/{id}/actions/{action}", func(e *core.RequestEvent) error {
		action := ledger.Action(e.Request.PathValue("action"))
		switch action {
		case ledger.ActionPost, ledger.ActionVoid, ledger.ActionReverse:
			return runJournalCommand(e, policy, service, action)
		default:
			return e.NotFoundError("The requested journal action wasn't found.", nil)
		}
	})
}

func runJournalCommand(e *core.RequestEvent, policy *access.Access, service *ledger.Service, action ledger.Action) error {
	tenant, err := authorizeAccountingRoute(e, policy)
	if err != nil {
		return err
	}
	command, err := parseJournalCommand(e, action)
	if err != nil {
		return err
	}
	result, err := service.Execute(e.Request.Context(), tenant.Principal, tenant.Company.Id, command)
	if err != nil {
		return journalAPIError(e, err)
	}
	status := http.StatusOK
	if action == ledger.ActionCreateDraft {
		status = http.StatusCreated
	}
	return e.JSON(status, result)
}

func parseJournalCommand(e *core.RequestEvent, action ledger.Action) (ledger.Command, error) {
	form := struct {
		Revision        int64              `json:"revision"`
		Date            string             `json:"date"`
		Memo            string             `json:"memo"`
		EntryNo         string             `json:"entry_no"`
		Lines           []ledger.LineInput `json:"lines"`
		ConfirmWarnings bool               `json:"confirm_warnings"`
	}{}
	badBody := e.BadRequestError("Submit one valid JSON journal command.", nil)
	e.Request.Body = http.MaxBytesReader(e.Response, e.Request.Body, 1<<20)
	decoder := json.NewDecoder(e.Request.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&form); err != nil {
		return ledger.Command{}, badBody
	}
	if err := decoder.Decode(new(json.RawMessage)); err != io.EOF {
		return ledger.Command{}, badBody
	}

	var id int64
	if action != ledger.ActionCreateDraft {
		var err error
		id, err = positivePublicID(e.Request.PathValue("id"))
		if err != nil {
			return ledger.Command{}, e.NotFoundError("The requested journal wasn't found.", nil)
		}
		if form.Revision < 1 || form.Revision > ledger.MaxSafeCents {
			return ledger.Command{}, e.BadRequestError("Submit the current journal revision.", nil)
		}
	}
	keys := e.Request.Header.Values("Idempotency-Key")
	if len(keys) != 1 || strings.TrimSpace(keys[0]) == "" || len(keys[0]) > 128 || strings.Contains(keys[0], ",") {
		return ledger.Command{}, e.BadRequestError("Supply one Idempotency-Key header of up to 128 bytes.", nil)
	}
	return ledger.Command{
		Action:          action,
		EntryID:         id,
		Revision:        form.Revision,
		IdempotencyKey:  strings.TrimSpace(keys[0]),
		Date:            form.Date,
		Memo:            form.Memo,
		EntryNo:         form.EntryNo,
		Lines:           form.Lines,
		ConfirmWarnings: form.ConfirmWarnings,
	}, nil
}

func journalAPIError(e *core.RequestEvent, err error) error {
	switch {
	case errors.Is(err, ledger.ErrInvalidCommand), errors.Is(err, ledger.ErrAmountRange):
		return e.BadRequestError("The journal command contains invalid values.", nil)
	case errors.Is(err, ledger.ErrUnbalanced):
		return e.BadRequestError("Journal debits and credits must balance.", nil)
	case errors.Is(err, ledger.ErrJournalNotFound):
		return e.NotFoundError("The requested journal wasn't found.", nil)
	case errors.Is(err, ledger.ErrJournalConflict):
		return e.Error(http.StatusConflict, "The journal state, revision, or idempotency key conflicts with this command.", nil)
	case errors.Is(err, ledger.ErrPeriodLocked):
		return e.Error(http.StatusLocked, "The selected posting period is locked.", nil)
	case errors.Is(err, ledger.ErrWarningConfirmation):
		return e.Error(http.StatusConflict, "Confirm the backdated journal warning before continuing.", nil)
	default:
		return access.ToAPIError(e, err)
	}
}
