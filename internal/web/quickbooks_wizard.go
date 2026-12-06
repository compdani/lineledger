package web

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/apis"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/router"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/ledger"
)

const (
	quickBooksWizardBasePath = APIPrefix + "/companies/{slug}/import-from-quickbooks"
	quickBooksMaxStageBytes  = 100 << 20
	quickBooksStageBodyLimit = quickBooksMaxStageBytes + (1 << 16)
)

// RegisterQuickBooksWizard mounts the QuickBooks onboarding run lifecycle and
// tenant-isolated staged upload endpoints.
//
// Routes:
//   - GET  .../run              (start or resume the company's migration run)
//   - PATCH .../run/setup       (update mode/dates/options)
//   - POST .../run/step         (jump to step number)
//   - POST .../run/skip         (skip optional step)
//   - POST .../run/finalize     (complete run and apply book lock rule)
//   - POST .../run/abandon      (abandon run; rolls back full-history journals)
//   - POST .../run/rollback     (roll back full-history journals while in progress)
//   - POST .../uploads          (stage a protected tenant-scoped source file)
//   - GET  .../uploads          (list staged files for the current company's run)
//   - GET  .../uploads/{id}     (read staged export metadata for the owning company)
func RegisterQuickBooksWizard(r *router.Router[*core.RequestEvent], policy *access.Access, service *ledger.Service) {
	registerQuickBooksBackup(r, policy, service)

	r.GET(quickBooksWizardBasePath+"/run", func(e *core.RequestEvent) error {
		e.Response.Header().Set("Cache-Control", "no-store")
		tenant, err := authorizeQuickBooksRoute(e, policy)
		if err != nil {
			return err
		}
		mode := ledger.QuickBooksMigrationMode(strings.TrimSpace(e.Request.URL.Query().Get("mode")))
		convDate := strings.TrimSpace(e.Request.URL.Query().Get("conversion_date"))
		run, err := service.StartOrResumeQuickBooksMigration(e.Request.Context(), tenant.Principal, tenant.Company.Id, mode, convDate)
		if err != nil {
			return quickBooksWizardError(e, err)
		}
		return e.JSON(http.StatusOK, run)
	})

	r.PATCH(quickBooksWizardBasePath+"/run/setup", func(e *core.RequestEvent) error {
		e.Response.Header().Set("Cache-Control", "no-store")
		tenant, err := authorizeQuickBooksRoute(e, policy)
		if err != nil {
			return err
		}
		var input ledger.QuickBooksMigrationSetupInput
		if err := decodeStrictJSON(e, &input); err != nil {
			return err
		}
		run, err := service.UpdateQuickBooksMigrationSetup(e.Request.Context(), tenant.Principal, tenant.Company.Id, input)
		if err != nil {
			return quickBooksWizardError(e, err)
		}
		return e.JSON(http.StatusOK, run)
	})

	r.POST(quickBooksWizardBasePath+"/run/step", func(e *core.RequestEvent) error {
		e.Response.Header().Set("Cache-Control", "no-store")
		tenant, err := authorizeQuickBooksRoute(e, policy)
		if err != nil {
			return err
		}
		var body struct {
			Step int `json:"step"`
		}
		if err := decodeStrictJSON(e, &body); err != nil {
			return err
		}
		run, err := service.JumpToQuickBooksMigrationStep(e.Request.Context(), tenant.Principal, tenant.Company.Id, body.Step)
		if err != nil {
			return quickBooksWizardError(e, err)
		}
		return e.JSON(http.StatusOK, run)
	})

	r.POST(quickBooksWizardBasePath+"/run/skip", func(e *core.RequestEvent) error {
		e.Response.Header().Set("Cache-Control", "no-store")
		tenant, err := authorizeQuickBooksRoute(e, policy)
		if err != nil {
			return err
		}
		var body struct {
			Step string `json:"step"`
		}
		if err := decodeStrictJSON(e, &body); err != nil {
			return err
		}
		run, err := service.SkipQuickBooksMigrationStep(e.Request.Context(), tenant.Principal, tenant.Company.Id, strings.TrimSpace(body.Step))
		if err != nil {
			return quickBooksWizardError(e, err)
		}
		return e.JSON(http.StatusOK, run)
	})

	r.POST(quickBooksWizardBasePath+"/run/finalize", func(e *core.RequestEvent) error {
		e.Response.Header().Set("Cache-Control", "no-store")
		tenant, err := authorizeQuickBooksRoute(e, policy)
		if err != nil {
			return err
		}
		var body struct {
			LockBooks bool `json:"lock_books"`
		}
		if e.Request.ContentLength != 0 {
			if err := decodeStrictJSON(e, &body); err != nil {
				return err
			}
		}
		run, err := service.FinalizeQuickBooksMigration(e.Request.Context(), tenant.Principal, tenant.Company.Id, body.LockBooks)
		if err != nil {
			return quickBooksWizardError(e, err)
		}
		return e.JSON(http.StatusOK, run)
	})

	r.POST(quickBooksWizardBasePath+"/run/abandon", func(e *core.RequestEvent) error {
		e.Response.Header().Set("Cache-Control", "no-store")
		tenant, err := authorizeQuickBooksRoute(e, policy)
		if err != nil {
			return err
		}
		run, removed, err := service.AbandonQuickBooksMigration(e.Request.Context(), tenant.Principal, tenant.Company.Id)
		if err != nil {
			return quickBooksWizardError(e, err)
		}
		return e.JSON(http.StatusOK, map[string]any{
			"run":                     run,
			"removed_journal_entries": removed,
		})
	})

	r.POST(quickBooksWizardBasePath+"/run/rollback", func(e *core.RequestEvent) error {
		e.Response.Header().Set("Cache-Control", "no-store")
		tenant, err := authorizeQuickBooksRoute(e, policy)
		if err != nil {
			return err
		}
		removed, err := service.RollbackQuickBooksFullHistory(e.Request.Context(), tenant.Principal, tenant.Company.Id)
		if err != nil {
			return quickBooksWizardError(e, err)
		}
		return e.JSON(http.StatusOK, map[string]any{
			"removed_journal_entries": removed,
		})
	})

	r.POST(quickBooksWizardBasePath+"/uploads", func(e *core.RequestEvent) error {
		e.Response.Header().Set("Cache-Control", "no-store")
		tenant, err := authorizeQuickBooksRoute(e, policy)
		if err != nil {
			return err
		}
		return handleQuickBooksStageUpload(e, tenant, service)
	}).Bind(apis.BodyLimit(quickBooksStageBodyLimit))

	r.GET(quickBooksWizardBasePath+"/uploads", func(e *core.RequestEvent) error {
		e.Response.Header().Set("Cache-Control", "no-store")
		tenant, err := authorizeQuickBooksRoute(e, policy)
		if err != nil {
			return err
		}
		records, err := e.App.FindRecordsByFilter(
			ledger.CollectionQuickBooksUploads,
			"company = {:company} && step != {:backup}",
			"-created",
			100,
			0,
			dbx.Params{"company": tenant.Company.Id, "backup": ledger.QuickBooksBackupStep},
		)
		if err != nil {
			return e.InternalServerError("Failed to list staged uploads.", err)
		}
		items := make([]map[string]any, 0, len(records))
		for _, rec := range records {
			items = append(items, quickBooksUploadProjection(rec))
		}
		return e.JSON(http.StatusOK, map[string]any{"items": items})
	})

	r.GET(quickBooksWizardBasePath+"/uploads/{id}", func(e *core.RequestEvent) error {
		e.Response.Header().Set("Cache-Control", "no-store")
		tenant, err := authorizeQuickBooksRoute(e, policy)
		if err != nil {
			return err
		}
		id := strings.TrimSpace(e.Request.PathValue("id"))
		rec, err := e.App.FindFirstRecordByFilter(
			ledger.CollectionQuickBooksUploads,
			"id = {:id} && company = {:company} && step != {:backup}",
			dbx.Params{"id": id, "company": tenant.Company.Id, "backup": ledger.QuickBooksBackupStep},
		)
		if err != nil || rec == nil {
			return e.NotFoundError("The requested staged upload was not found.", nil)
		}
		return e.JSON(http.StatusOK, quickBooksUploadProjection(rec))
	})
}

func handleQuickBooksStageUpload(e *core.RequestEvent, tenant *access.AuthorizedTenant, service *ledger.Service) error {
	if err := e.Request.ParseMultipartForm(8 << 20); err != nil {
		return e.BadRequestError("Upload a QuickBooks file of up to 100 MiB.", nil)
	}
	defer e.Request.MultipartForm.RemoveAll()
	step := strings.TrimSpace(e.Request.FormValue("step"))
	if step == "" || len(step) > 64 || step == ledger.QuickBooksBackupStep {
		return e.BadRequestError("Specify a valid migration step for the upload.", nil)
	}
	headers := e.Request.MultipartForm.File["file"]
	if len(headers) != 1 || headers[0].Size == 0 || headers[0].Size > quickBooksMaxStageBytes {
		return e.BadRequestError("Upload one nonempty QuickBooks file of up to 100 MiB in the 'file' field.", nil)
	}

	if err := rejectQuickBooksBackupUpload(e, headers[0]); err != nil {
		return err
	}
	run, err := service.StartOrResumeQuickBooksMigration(e.Request.Context(), tenant.Principal, tenant.Company.Id, "", "")
	if err != nil {
		return quickBooksWizardError(e, err)
	}
	rec, err := stageQuickBooksFile(e.App, tenant, run.ID, step, headers[0])
	if err != nil {
		return e.InternalServerError("Failed to persist staged upload.", err)
	}
	return e.JSON(http.StatusCreated, quickBooksUploadProjection(rec))
}

func quickBooksUploadProjection(rec *core.Record) map[string]any {
	return map[string]any{
		"id":         rec.Id,
		"run_id":     rec.GetString("run"),
		"step":       rec.GetString("step"),
		"filename":   rec.GetString("filename"),
		"sha256":     rec.GetString("sha256"),
		"size_bytes": int64(rec.GetFloat("size_bytes")),
		"created":    rec.GetString("created"),
	}
}

func decodeStrictJSON(e *core.RequestEvent, dst any) error {
	e.Request.Body = http.MaxBytesReader(e.Response, e.Request.Body, 1<<20)
	dec := json.NewDecoder(e.Request.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil || dec.Decode(new(json.RawMessage)) != io.EOF {
		return e.BadRequestError("Submit one valid JSON payload.", nil)
	}
	return nil
}

// decodeStrictJSONWithFields is decodeStrictJSON plus a one-shot view of the
// raw field names, so a handler can tell "field omitted" from "field sent as
// null" without weakening the unknown-field check.
func decodeStrictJSONWithFields(e *core.RequestEvent, dst any, inspect func(map[string]json.RawMessage)) error {
	e.Request.Body = http.MaxBytesReader(e.Response, e.Request.Body, 1<<20)
	raw, err := io.ReadAll(e.Request.Body)
	if err != nil || len(raw) == 0 {
		return e.BadRequestError("Submit one valid JSON payload.", nil)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil || dec.Decode(new(json.RawMessage)) != io.EOF {
		return e.BadRequestError("Submit one valid JSON payload.", nil)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return e.BadRequestError("Submit one valid JSON payload.", nil)
	}
	inspect(fields)
	return nil
}

func quickBooksWizardError(e *core.RequestEvent, err error) error {
	switch {
	case errors.Is(err, ledger.ErrInvalidCommand):
		return e.BadRequestError(err.Error(), nil)
	case errors.Is(err, ledger.ErrJournalNotFound):
		return e.NotFoundError("No active QuickBooks migration run was found.", nil)
	case errors.Is(err, ledger.ErrJournalConflict):
		return e.Error(http.StatusConflict, err.Error(), nil)
	case errors.Is(err, ledger.ErrPeriodLocked):
		return e.Error(http.StatusLocked, err.Error(), nil)
	default:
		return access.ToAPIError(e, err)
	}
}
