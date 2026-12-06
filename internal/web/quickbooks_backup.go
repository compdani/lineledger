package web

import (
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"strconv"
	"strings"

	"ganigeorgiev.com/pocketbase/pocketbase/apis"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/router"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/ledger"
	"github.com/compdani/lineledger/internal/quickbooks/backup"
)

func registerQuickBooksBackup(r *router.Router[*core.RequestEvent], policy *access.Access, service *ledger.Service) {
	path := quickBooksWizardBasePath + "/run/{runId}/backup"
	authorize := func(e *core.RequestEvent) (*access.AuthorizedTenant, error) {
		e.Response.Header().Set("Cache-Control", "no-store")
		return authorizeQuickBooksRoute(e, policy)
	}
	r.GET(path, func(e *core.RequestEvent) error {
		tenant, err := authorize(e)
		if err != nil {
			return err
		}
		job, err := service.QuickBooksBackup(tenant.Principal, tenant.Company.Id, e.Request.PathValue("runId"))
		if err != nil {
			return quickBooksJobError(e, err)
		}
		return e.JSON(http.StatusOK, map[string]any{"inspection": job})
	})
	r.POST(path, func(e *core.RequestEvent) error {
		tenant, err := authorize(e)
		if err != nil {
			return err
		}
		if err := e.Request.ParseMultipartForm(8 << 20); err != nil {
			return e.BadRequestError("Upload a QuickBooks backup of up to 100 MiB.", nil)
		}
		defer e.Request.MultipartForm.RemoveAll()
		files := e.Request.MultipartForm.File["file"]
		if len(e.Request.MultipartForm.File) != 1 || len(files) != 1 || files[0].Size < 1 || files[0].Size > ledger.QuickBooksBackupMaxBytes {
			return e.BadRequestError("Upload one nonempty QuickBooks backup of up to 100 MiB.", nil)
		}
		fence, err := strconv.Atoi(e.Request.FormValue("fencing_token"))
		if err != nil || fence < 0 {
			return e.BadRequestError("Specify the current migration run token.", nil)
		}
		runID := e.Request.PathValue("runId")
		header := *files[0]
		header.Filename = "backup.qbb"
		// Store the file before the enqueue transaction so a large upload does
		// not hold the write lock, and remove it again if the enqueue fails.
		rec, err := stageQuickBooksFile(e.App, tenant, runID, ledger.QuickBooksBackupStep, &header)
		if err != nil {
			return e.InternalServerError("Failed to prepare backup inspection.", err)
		}
		job, err := service.EnqueueQuickBooksBackup(tenant.Principal, tenant.Company.Id, runID, fence, rec)
		if err != nil {
			if delErr := e.App.Delete(rec); delErr != nil {
				e.App.Logger().Error("Could not remove unused QuickBooks backup upload", "id", rec.Id, "error", delErr)
			}
			return quickBooksJobError(e, err)
		}
		return e.JSON(http.StatusAccepted, job)
	}).Bind(apis.BodyLimit(ledger.QuickBooksBackupMaxBytes + (1 << 16)))
	r.DELETE(path+"/{id}", func(e *core.RequestEvent) error {
		tenant, err := authorize(e)
		if err != nil {
			return err
		}
		if err := service.DismissQuickBooksBackup(tenant.Principal, tenant.Company.Id, e.Request.PathValue("runId"), e.Request.PathValue("id")); err != nil {
			return quickBooksJobError(e, err)
		}
		return e.NoContent(http.StatusNoContent)
	})
	r.POST(path+"/{id}/retry", func(e *core.RequestEvent) error {
		tenant, err := authorize(e)
		if err != nil {
			return err
		}
		if err := service.RetryQuickBooksBackup(tenant.Principal, tenant.Company.Id, e.Request.PathValue("runId"), e.Request.PathValue("id")); err != nil {
			return quickBooksJobError(e, err)
		}
		return e.NoContent(http.StatusNoContent)
	})
	registerQuickBooksBackupDirectory(r, path+"/{id}/directory", authorize, service)
	chartPath := path + "/{id}/chart"
	r.GET(chartPath, func(e *core.RequestEvent) error {
		tenant, err := authorize(e)
		if err != nil {
			return err
		}
		review, err := service.ReviewQuickBooksBackupChart(tenant.Principal, tenant.Company.Id,
			e.Request.PathValue("runId"), e.Request.PathValue("id"))
		if err != nil {
			return quickBooksJobError(e, err)
		}
		return e.JSON(http.StatusOK, review)
	})
	r.POST(chartPath+"/{mode}", func(e *core.RequestEvent) error {
		tenant, err := authorize(e)
		if err != nil {
			return err
		}
		mode := e.Request.PathValue("mode")
		if mode != "preview" && mode != "commit" {
			return e.NotFoundError("The requested restore action was not found.", nil)
		}
		var req ledger.QuickBooksBackupChartRequest
		if err := decodeStrictJSON(e, &req); err != nil {
			return err
		}
		result, err := service.RestoreQuickBooksBackupChart(e.Request.Context(), tenant.Principal, tenant.Company.Id,
			e.Request.PathValue("runId"), e.Request.PathValue("id"), req, mode == "commit")
		if err != nil {
			return quickBooksJobError(e, err)
		}
		if mode == "commit" {
			return e.JSON(http.StatusOK, result.Result.Summary)
		}
		return e.JSON(http.StatusOK, result)
	}).Bind(apis.BodyLimit(1 << 20))
	r.POST(path+"/{id}/history/{mode}", func(e *core.RequestEvent) error {
		tenant, err := authorize(e)
		if err != nil {
			return err
		}
		mode := e.Request.PathValue("mode")
		if mode != "preview" && mode != "commit" {
			return e.NotFoundError("The requested import action was not found.", nil)
		}
		var req ledger.QuickBooksBackupHistoryRequest
		if err := decodeStrictJSON(e, &req); err != nil {
			return err
		}
		runID, jobID := e.Request.PathValue("runId"), e.Request.PathValue("id")
		if mode == "commit" {
			job, err := service.ImportQuickBooksBackupHistory(e.Request.Context(), tenant.Principal, tenant.Company.Id, runID, jobID, req)
			if err != nil {
				return quickBooksJobError(e, err)
			}
			return e.JSON(http.StatusAccepted, job)
		}
		plan, err := service.PreviewQuickBooksBackupHistory(e.Request.Context(), tenant.Principal, tenant.Company.Id, runID, jobID, req)
		if err != nil {
			return quickBooksJobError(e, err)
		}
		return e.JSON(http.StatusOK, plan)
	}).Bind(apis.BodyLimit(16 << 10))
	r.POST(path+"/{id}/open/{side}/{mode}", func(e *core.RequestEvent) error {
		tenant, err := authorize(e)
		if err != nil {
			return err
		}
		mode, side := e.Request.PathValue("mode"), e.Request.PathValue("side")
		if (mode != "preview" && mode != "commit") || (side != ledger.QuickBooksBackupOpenReceivables && side != ledger.QuickBooksBackupOpenPayables) {
			return e.NotFoundError("The requested import action was not found.", nil)
		}
		var req ledger.QuickBooksBackupOpenItemsRequest
		if err := decodeStrictJSON(e, &req); err != nil {
			return err
		}
		plan, err := service.RestoreQuickBooksBackupOpenItems(e.Request.Context(), tenant.Principal, tenant.Company.Id,
			e.Request.PathValue("runId"), e.Request.PathValue("id"), side, req, mode == "commit")
		if err != nil {
			return quickBooksJobError(e, err)
		}
		return e.JSON(http.StatusOK, plan)
	}).Bind(apis.BodyLimit(16 << 10))
	r.POST(path+"/{id}/configuration/{mode}", func(e *core.RequestEvent) error {
		tenant, err := authorize(e)
		if err != nil {
			return err
		}
		mode := e.Request.PathValue("mode")
		if mode != "preview" && mode != "commit" {
			return e.NotFoundError("The requested restore action was not found.", nil)
		}
		var req ledger.QuickBooksBackupConfigurationRequest
		if err := decodeStrictJSON(e, &req); err != nil {
			return err
		}
		result, err := service.RestoreQuickBooksBackupConfiguration(e.Request.Context(), tenant.Principal, tenant.Company.Id,
			e.Request.PathValue("runId"), e.Request.PathValue("id"), req, mode == "commit")
		if err != nil {
			return quickBooksJobError(e, err)
		}
		return e.JSON(http.StatusOK, result)
	}).Bind(apis.BodyLimit(16 << 10))
}

func rejectQuickBooksBackupUpload(e *core.RequestEvent, header *multipart.FileHeader) error {
	file, err := header.Open()
	if err != nil {
		return e.BadRequestError("Could not open uploaded file.", nil)
	}
	defer file.Close()
	var prefix [8]byte
	n, err := io.ReadFull(file, prefix[:])
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return e.BadRequestError("Could not read uploaded file.", nil)
	}
	if strings.HasSuffix(strings.ToLower(header.Filename), ".qbb") || backup.DetectFormat(prefix[:n]) != backup.FormatUnknown {
		return e.BadRequestError("Use Setup to inspect a QuickBooks Desktop backup. Upload an accounting export for this step.", nil)
	}
	return nil
}
