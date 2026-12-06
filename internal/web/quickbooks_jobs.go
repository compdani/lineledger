package web

import (
	"errors"
	"net/http"
	"strings"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/router"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/ledger"
)

const quickBooksJobsBasePath = APIPrefix + "/companies/{slug}/import-from-quickbooks/general-ledger/jobs"

// RegisterQuickBooksJobs mounts the durable background QuickBooks replay job
// routes for large exports.
//
// Routes:
//   - POST .../general-ledger/jobs           (enqueue fenced replay job from staged uploads)
//   - GET  .../general-ledger/jobs/{id}      (poll status, progress, and final result)
//   - POST .../general-ledger/jobs/{id}/cancel (stop a queued/running replay)
//
// The replay itself runs only in the application's single internal/jobs pool;
// there is deliberately no HTTP route that executes it.
func RegisterQuickBooksJobs(r *router.Router[*core.RequestEvent], policy *access.Access, service *ledger.Service) {
	r.POST(quickBooksJobsBasePath, func(e *core.RequestEvent) error {
		e.Response.Header().Set("Cache-Control", "no-store")
		tenant, err := authorizeQuickBooksRoute(e, policy)
		if err != nil {
			return err
		}
		var payload ledger.QuickBooksReplayJobPayload
		if err := decodeStrictJSON(e, &payload); err != nil {
			return err
		}
		if payload.BackupJobID != "" {
			// A backup import starts only from an approved preview.
			return e.BadRequestError("Preview and approve the backup's transactions in the General ledger step.", nil)
		}
		job, err := service.EnqueueQuickBooksReplayJob(e.Request.Context(), tenant.Principal, tenant.Company.Id, payload)
		if err != nil {
			return quickBooksJobError(e, err)
		}
		return e.JSON(http.StatusCreated, job)
	})

	r.GET(quickBooksJobsBasePath+"/{id}", func(e *core.RequestEvent) error {
		e.Response.Header().Set("Cache-Control", "no-store")
		tenant, err := authorizeQuickBooksRoute(e, policy)
		if err != nil {
			return err
		}
		job, err := service.GetQuickBooksJob(e.Request.Context(), tenant.Principal, tenant.Company.Id, strings.TrimSpace(e.Request.PathValue("id")))
		if err != nil {
			return quickBooksJobError(e, err)
		}
		return e.JSON(http.StatusOK, job)
	})

	r.POST(quickBooksJobsBasePath+"/{id}/cancel", func(e *core.RequestEvent) error {
		e.Response.Header().Set("Cache-Control", "no-store")
		tenant, err := authorizeQuickBooksRoute(e, policy)
		if err != nil {
			return err
		}
		job, err := service.CancelQuickBooksReplayJob(e.Request.Context(), tenant.Principal, tenant.Company.Id, strings.TrimSpace(e.Request.PathValue("id")))
		if err != nil {
			return quickBooksJobError(e, err)
		}
		return e.JSON(http.StatusOK, job)
	})
}

func quickBooksJobError(e *core.RequestEvent, err error) error {
	switch {
	case errors.Is(err, ledger.ErrJobNotFound), errors.Is(err, ledger.ErrJournalNotFound):
		return e.NotFoundError("The requested QuickBooks import job was not found.", nil)
	case errors.Is(err, ledger.ErrInvalidCommand):
		return e.BadRequestError(err.Error(), nil)
	case errors.Is(err, ledger.ErrPeriodLocked):
		return e.Error(http.StatusLocked, "Company books are locked.", nil)
	case errors.Is(err, ledger.ErrJournalConflict), errors.Is(err, ledger.ErrJobFenced):
		return e.Error(http.StatusConflict, err.Error(), nil)
	default:
		return access.ToAPIError(e, err)
	}
}
