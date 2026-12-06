package web

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"mime/multipart"
	"net/http"
	"strings"

	"ganigeorgiev.com/pocketbase/pocketbase/apis"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/filesystem"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/router"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/ledger"
	"github.com/compdani/lineledger/internal/quickbooks"
)

const (
	quickBooksReplayMaxTotalBytes  = 200 << 20
	quickBooksAccountTypesMaxBytes = 10 << 20
	quickBooksReplayBodyLimit      = quickBooksReplayMaxTotalBytes + quickBooksAccountTypesMaxBytes + (1 << 16)
	quickBooksReplayPath           = APIPrefix + "/companies/{slug}/import-from-quickbooks/general-ledger/{mode}"
)

// RegisterQuickBooksReplay mounts the full-history General Ledger replay preview
// and commit routes accepting one or more QuickBooks Journal CSV or native IIF
// files plus an optional Account Listing CSV for type hints.
//
// A commit stages the source files and enqueues the one durable replay handler;
// it never parses or posts the ledger in the request cycle. Preview stays
// synchronous because it writes nothing.
func RegisterQuickBooksReplay(r *router.Router[*core.RequestEvent], policy *access.Access, service *ledger.Service) {
	r.POST(quickBooksReplayPath, func(e *core.RequestEvent) error {
		mode := e.Request.PathValue("mode")
		if mode != "preview" && mode != "commit" {
			return e.NotFoundError("The requested import action wasn't found.", nil)
		}
		e.Response.Header().Set("Cache-Control", "no-store")
		tenant, err := authorizeQuickBooksRoute(e, policy)
		if err != nil {
			return err
		}

		if err := e.Request.ParseMultipartForm(8 << 20); err != nil {
			return e.BadRequestError("Upload one or more QuickBooks Journal CSV or IIF files up to 200 MiB total.", nil)
		}

		defer e.Request.MultipartForm.RemoveAll()

		format := strings.ToLower(strings.TrimSpace(e.Request.FormValue("source_format")))
		if format == "" {
			format = "csv"
		}
		if format != "csv" && format != "iif" {
			return e.BadRequestError("Unsupported source_format; use 'csv' or 'iif'.", nil)
		}

		autoCreate := parseFormBoolDefault(e.Request.FormValue("auto_create_accounts"), false)
		linkContacts := parseFormBoolDefault(e.Request.FormValue("link_contact_names"), true)
		reconstructDocs := parseFormBoolDefault(e.Request.FormValue("reconstruct_documents"), false)

		fileHeaders := e.Request.MultipartForm.File["files"]
		if len(fileHeaders) == 0 {
			fileHeaders = e.Request.MultipartForm.File["file"]
		}
		if len(fileHeaders) == 0 {
			return e.BadRequestError("Upload at least one QuickBooks export file in 'files' or 'file'.", nil)
		}

		var totalBytes int64
		for _, header := range fileHeaders {
			if header.Size == 0 || header.Size > quickBooksMaxStageBytes {
				return e.BadRequestError("Each QuickBooks export must be nonempty and at most 100 MiB.", nil)
			}
			if err := rejectQuickBooksBackupUpload(e, header); err != nil {
				return err
			}
			totalBytes += header.Size
		}
		if totalBytes > quickBooksReplayMaxTotalBytes {
			return e.BadRequestError("QuickBooks exports exceed the 200 MiB combined limit.", nil)
		}
		var accountTypesHeader *multipart.FileHeader
		if headers := e.Request.MultipartForm.File["account_types_file"]; len(headers) > 0 && autoCreate && format == "csv" {
			if len(headers) != 1 || headers[0].Size > quickBooksAccountTypesMaxBytes {
				return e.BadRequestError("Upload one account listing file of up to 10 MiB.", nil)
			}
			if err := rejectQuickBooksBackupUpload(e, headers[0]); err != nil {
				return err
			}
			accountTypesHeader = headers[0]
		}

		if mode == "commit" {
			run, err := service.StartOrResumeQuickBooksMigration(e.Request.Context(), tenant.Principal, tenant.Company.Id, "", "")
			if err != nil {
				return quickBooksWizardError(e, err)
			}
			payload := ledger.QuickBooksReplayJobPayload{
				SourceFormat: format, AutoCreateAccounts: autoCreate,
				LinkContactNames: linkContacts, ReconstructDocuments: reconstructDocs,
			}
			staged := make([]*core.Record, 0, len(fileHeaders)+1)
			queued := false
			defer func() {
				if !queued {
					for _, rec := range staged {
						if err := e.App.Delete(rec); err != nil {
							e.App.Logger().Error("Could not remove unused QuickBooks upload", "id", rec.Id, "error", err)
						}
					}
				}
			}()
			for _, header := range fileHeaders {
				rec, err := stageQuickBooksFile(e.App, tenant, run.ID, "general_ledger", header)
				if err != nil {
					return e.InternalServerError("Failed to persist staged upload.", err)
				}
				staged = append(staged, rec)
				payload.UploadIDs = append(payload.UploadIDs, rec.Id)
			}
			if accountTypesHeader != nil && accountTypesHeader.Size > 0 {
				rec, err := stageQuickBooksFile(e.App, tenant, run.ID, "chart_of_accounts", accountTypesHeader)
				if err != nil {
					return e.InternalServerError("Failed to persist staged account listing.", err)
				}
				staged = append(staged, rec)
				payload.AccountTypesUploadID = rec.Id
			}
			job, err := service.EnqueueQuickBooksReplayJob(e.Request.Context(), tenant.Principal, tenant.Company.Id, payload)
			if err != nil {
				return quickBooksJobError(e, err)
			}
			queued = true
			return e.JSON(http.StatusAccepted, job)
		}

		// Laravel previews the first export and queues all exports at commit.
		file, err := fileHeaders[0].Open()
		if err != nil {
			return e.BadRequestError("Could not open uploaded file.", nil)
		}
		defer file.Close()
		first, err := io.ReadAll(file)
		if err != nil {
			return e.BadRequestError("Could not read uploaded file.", nil)
		}
		hints := quickbooks.TypeHints{
			ByCode: make(map[string]quickbooks.Subtype),
			ByName: make(map[string]quickbooks.Subtype),
		}
		if autoCreate && format == "iif" {
			if iifTypes, err := quickbooks.ParseIIFAccountTypes(bytes.NewReader(first)); err == nil {
				hints.ByName = iifTypes
			}
		} else if accountTypesHeader != nil && accountTypesHeader.Size > 0 {
			accountTypes, err := accountTypesHeader.Open()
			if err != nil {
				return e.BadRequestError("Could not open uploaded account listing.", nil)
			}
			defer accountTypes.Close()
			if parsedHints, err := quickbooks.ParseTypeHints(accountTypes); err == nil {
				hints = parsedHints
			}
		}

		var source ledger.QuickBooksReplaySource = func() (ledger.QuickBooksTransactionStream, error) {
			if format == "iif" {
				return quickbooks.NewIIFReader(bytes.NewReader(first))
			}
			return quickbooks.NewJournalCSVReader(bytes.NewReader(first))
		}

		result, err := service.PreviewQuickBooksReplay(e.Request.Context(), tenant.Principal, tenant.Company.Id, []ledger.QuickBooksReplaySource{source}, ledger.QuickBooksReplayOptions{
			AutoCreateAccounts:   autoCreate,
			LinkContactNames:     linkContacts,
			ReconstructDocuments: reconstructDocs,
			TypeHints:            hints,
		})
		if err != nil {
			return access.ToAPIError(e, err)
		}
		return e.JSON(http.StatusOK, result)
	}).Bind(apis.BodyLimit(quickBooksReplayBodyLimit))
}

func stageQuickBooksFile(app core.App, tenant *access.AuthorizedTenant, runID, step string, header *multipart.FileHeader) (*core.Record, error) {
	rec, err := prepareQuickBooksFile(app, tenant, runID, step, header)
	if err != nil {
		return nil, err
	}
	if err := app.Save(rec); err != nil {
		return nil, err
	}
	return rec, nil
}

func prepareQuickBooksFile(app core.App, tenant *access.AuthorizedTenant, runID, step string, header *multipart.FileHeader) (*core.Record, error) {
	file, err := header.Open()
	if err != nil {
		return nil, err
	}
	defer file.Close()
	hash := sha256.New()
	size, err := io.Copy(hash, file)
	if err != nil {
		return nil, err
	}
	pbFile, err := filesystem.NewFileFromMultipart(header)
	if err != nil {
		return nil, err
	}
	col, err := app.FindCollectionByNameOrId(ledger.CollectionQuickBooksUploads)
	if err != nil {
		return nil, err
	}
	rec := core.NewRecord(col)
	rec.Set("company", tenant.Company.Id)
	rec.Set("run", runID)
	rec.Set("step", step)
	rec.Set("filename", header.Filename)
	rec.Set("sha256", hex.EncodeToString(hash.Sum(nil)))
	rec.Set("size_bytes", size)
	rec.Set("file", pbFile)
	if tenant.Principal.Kind == access.ActorStaff {
		rec.Set("uploaded_by", tenant.Principal.ActorID)
	}
	return rec, nil
}

func parseFormBoolDefault(raw string, fallback bool) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "":
		return fallback
	case "1", "true", "yes", "on":
		return true
	case "0", "false", "no", "off":
		return false
	default:
		return fallback
	}
}
