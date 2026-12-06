package web

import (
	"encoding/csv"
	"encoding/json"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"strings"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/router"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/bankstatement"
	"github.com/compdani/lineledger/internal/editlock"
	"github.com/compdani/lineledger/internal/ledger"
)

const bankStatementImportsPath = APIPrefix + "/companies/{slug}/bank-statement-imports"

// RegisterBankStatementImportRoutes mounts the staff staging and matching API.
func RegisterBankStatementImportRoutes(r *router.Router[*core.RequestEvent], policy *access.Access, service *ledger.Service) {
	r.GET(bankStatementImportsPath, bankStatementRoute(policy, func(e *core.RequestEvent, tenant *access.AuthorizedTenant) error {
		var accountID int64
		if raw := e.Request.URL.Query().Get("account_id"); raw != "" {
			var err error
			accountID, err = positivePublicID(raw)
			if err != nil {
				return e.BadRequestError("Select a valid bank account.", nil)
			}
		}
		imports, err := service.ListBankStatementImports(e.Request.Context(), tenant.Principal, tenant.Company.Id, accountID)
		return bankStatementResponse(e, http.StatusOK, imports, err)
	}))
	r.POST(bankStatementImportsPath, bankStatementRoute(policy, func(e *core.RequestEvent, tenant *access.AuthorizedTenant) error {
		defer removeBankStatementUpload(e.Request)
		var input ledger.BankStatementImportPreviewInput
		file, header, err := readBankStatementUpload(e, &input)
		if err != nil {
			return err
		}
		defer file.Close()
		input.OriginalFilename = header.Filename
		input.Content = file
		input.IdempotencyKey = e.Request.Header.Get("Idempotency-Key")
		result, err := service.PreviewBankStatementImport(e.Request.Context(), tenant.Principal, tenant.Company.Id, input)
		status := http.StatusCreated
		if result.Replayed {
			status = http.StatusOK
		}
		return bankStatementResponse(e, status, result, err)
	}))
	r.GET(bankStatementImportsPath+"/{id}", bankStatementImportRoute(policy, func(e *core.RequestEvent, tenant *access.AuthorizedTenant, id int64) error {
		result, err := service.GetBankStatementImport(e.Request.Context(), tenant.Principal, tenant.Company.Id, id)
		return bankStatementResponse(e, http.StatusOK, result, err)
	}))
	r.GET(bankStatementImportsPath+"/{id}/original", bankStatementImportRoute(policy, func(e *core.RequestEvent, tenant *access.AuthorizedTenant, id int64) error {
		name, data, err := service.GetBankStatementImportOriginalFile(e.Request.Context(), tenant.Principal, tenant.Company.Id, id)
		if err != nil {
			return bankStatementResponse(e, 0, nil, err)
		}
		e.Response.Header().Set("Cache-Control", "no-store")
		e.Response.Header().Set("X-Content-Type-Options", "nosniff")
		e.Response.Header().Set("Content-Disposition", `attachment; filename="`+attachmentFilename(name)+`"`)
		e.Response.Header().Set("Content-Type", "application/octet-stream")
		e.Response.WriteHeader(http.StatusOK)
		_, writeErr := e.Response.Write(data)
		return writeErr
	}))
	r.PUT(bankStatementImportsPath+"/{id}/mapping", bankStatementImportRoute(policy, func(e *core.RequestEvent, tenant *access.AuthorizedTenant, id int64) error {
		defer removeBankStatementUpload(e.Request)
		var input ledger.BankStatementImportApplyMappingInput
		file, _, err := readBankStatementUpload(e, &input)
		if err != nil {
			return err
		}
		defer file.Close()
		input.ImportID = id
		input.Content = file
		input.IdempotencyKey = e.Request.Header.Get("Idempotency-Key")
		result, err := service.ApplyBankStatementImportMapping(e.Request.Context(), tenant.Principal, tenant.Company.Id, input)
		return bankStatementResponse(e, http.StatusOK, result, err)
	}))
	r.GET(bankStatementImportsPath+"/{id}/matches", bankStatementImportRoute(policy, func(e *core.RequestEvent, tenant *access.AuthorizedTenant, id int64) error {
		result, err := service.PreviewBankStatementImportMatches(e.Request.Context(), tenant.Principal, tenant.Company.Id, ledger.BankStatementMatchInput{ImportID: id})
		return bankStatementResponse(e, http.StatusOK, result, err)
	}))
	r.POST(bankStatementImportsPath+"/{id}/matches", bankStatementImportRoute(policy, func(e *core.RequestEvent, tenant *access.AuthorizedTenant, id int64) error {
		var input ledger.BankStatementMatchInput
		if err := decodeStrictJSON(e, &input); err != nil {
			return err
		}
		input.ImportID = id
		result, err := service.MatchBankStatementImport(e.Request.Context(), tenant.Principal, tenant.Company.Id, input)
		return bankStatementResponse(e, http.StatusOK, result, err)
	}))
	r.GET(bankStatementImportsPath+"/{id}/unconfirmed-suggestions", bankStatementImportRoute(policy, func(e *core.RequestEvent, tenant *access.AuthorizedTenant, id int64) error {
		count, err := service.CountBankStatementUnconfirmedSuggestions(e.Request.Context(), tenant.Principal, tenant.Company.Id, id)
		return bankStatementResponse(e, http.StatusOK, map[string]int{"unconfirmed_suggestion_count": count}, err)
	}))
	r.POST(bankStatementImportsPath+"/{id}/matches/confirm", bankStatementImportRoute(policy, func(e *core.RequestEvent, tenant *access.AuthorizedTenant, id int64) error {
		var input ledger.BankStatementConfirmMatchesInput
		if err := decodeStrictJSON(e, &input); err != nil {
			return err
		}
		input.ImportID = id
		input.IdempotencyKey = e.Request.Header.Get("Idempotency-Key")
		result, err := service.ConfirmBankStatementMatches(e.Request.Context(), tenant.Principal, tenant.Company.Id, input)
		return bankStatementResponse(e, http.StatusOK, result, err)
	}))
	r.POST(bankStatementImportsPath+"/{id}/commit", bankStatementImportRoute(policy, func(e *core.RequestEvent, tenant *access.AuthorizedTenant, id int64) error {
		var input ledger.BankStatementCommitInput
		if err := decodeStrictJSON(e, &input); err != nil {
			return err
		}
		input.ImportID = id
		input.IdempotencyKey = e.Request.Header.Get("Idempotency-Key")
		result, err := service.CommitBankStatementImport(e.Request.Context(), tenant.Principal, tenant.Company.Id, input)
		return bankStatementResponse(e, http.StatusOK, result, err)
	}))
	r.POST(APIPrefix+"/companies/{slug}/bank-statement-lines/{id}/record", bankStatementRoute(policy, func(e *core.RequestEvent, tenant *access.AuthorizedTenant) error {
		id, err := positivePublicID(e.Request.PathValue("id"))
		if err != nil {
			return bankStatementResponse(e, 0, nil, ledger.ErrBankStatementLineNotFound)
		}
		var input ledger.BankStatementLineRecordInput
		if err := decodeStrictJSON(e, &input); err != nil {
			return err
		}
		input.StatementLineID = id
		input.IdempotencyKey = e.Request.Header.Get("Idempotency-Key")
		var result ledger.BankStatementLineRecordResult
		err = e.App.RunInTransaction(func(tx core.App) error {
			line, loadErr := tx.FindFirstRecordByFilter(ledger.CollectionBankStatementLines,
				"company = {:company} && public_id = {:id}",
				dbxParams("company", tenant.Company.Id, "id", id))
			if loadErr != nil {
				return ledger.ErrBankStatementLineNotFound
			}
			finish, leaseErr := beginStaffActionLease(e, tx, tenant, editlock.ResourceBankStatementImports, line.GetString("bank_statement_import"))
			if leaseErr != nil {
				return leaseErr
			}
			result, leaseErr = ledger.NewService(tx, policy).RecordBankStatementLine(e.Request.Context(), tenant.Principal, tenant.Company.Id, input)
			if leaseErr != nil {
				return leaseErr
			}
			if finish != nil {
				return finish(tx)
			}
			return nil
		})
		if err != nil {
			var locked *editlock.Locked
			var lost *editlock.Lost
			if errors.As(err, &locked) {
				return writeStaffLocked(e, locked)
			}
			if errors.As(err, &lost) {
				return e.JSON(http.StatusConflict, map[string]any{"message": lost.Error(), "state": lost.State})
			}
			return bankStatementResponse(e, http.StatusOK, nil, err)
		}
		return bankStatementResponse(e, http.StatusOK, result, nil)
	}))
}

func bankStatementRoute(policy *access.Access, run func(*core.RequestEvent, *access.AuthorizedTenant) error) func(*core.RequestEvent) error {
	return func(e *core.RequestEvent) error {
		e.Response.Header().Set("Cache-Control", "no-store")
		actor, err := policy.AuthenticateRequest(e.App, e)
		if err != nil {
			return access.ToAPIError(e, err)
		}
		tenant, err := policy.AuthorizeCompanyBySlug(e.App, actor, e.Request.PathValue("slug"), bankRecStaffAuthOptions())
		if err != nil {
			return access.ToAPIError(e, err)
		}
		return run(e, tenant)
	}
}

func bankStatementImportRoute(policy *access.Access, run func(*core.RequestEvent, *access.AuthorizedTenant, int64) error) func(*core.RequestEvent) error {
	return bankStatementRoute(policy, func(e *core.RequestEvent, tenant *access.AuthorizedTenant) error {
		id, err := positivePublicID(e.Request.PathValue("id"))
		if err != nil {
			return bankStatementResponse(e, 0, nil, ledger.ErrBankStatementImportNotFound)
		}
		return run(e, tenant, id)
	})
}

func removeBankStatementUpload(req *http.Request) {
	if req.MultipartForm != nil {
		_ = req.MultipartForm.RemoveAll()
	}
}

func readBankStatementUpload(e *core.RequestEvent, input any) (multipart.File, *multipart.FileHeader, error) {
	const maxMetadata = 64 << 10
	e.Request.Body = http.MaxBytesReader(e.Response, e.Request.Body, bankstatement.DefaultMaxBytes+2*maxMetadata)
	if err := e.Request.ParseMultipartForm(1 << 20); err != nil {
		var sizeErr *http.MaxBytesError
		if errors.As(err, &sizeErr) {
			return nil, nil, bankStatementResponse(e, 0, nil, bankstatement.ErrFileTooLarge)
		}
		return nil, nil, e.BadRequestError("Upload one statement as multipart form data.", nil)
	}
	form := e.Request.MultipartForm
	if len(form.File) != 1 || len(form.File["file"]) != 1 || len(form.Value) != 1 || len(form.Value["options"]) != 1 {
		return nil, nil, e.BadRequestError("Submit one statement file and one JSON options field.", nil)
	}
	options := form.Value["options"][0]
	if len(options) > maxMetadata {
		return nil, nil, e.BadRequestError("The statement options are too large.", nil)
	}
	decoder := json.NewDecoder(strings.NewReader(options))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(input); err != nil || decoder.Decode(new(json.RawMessage)) != io.EOF {
		return nil, nil, e.BadRequestError("Submit one valid JSON statement options object.", nil)
	}
	header := form.File["file"][0]
	if header.Size > bankstatement.DefaultMaxBytes {
		return nil, nil, bankStatementResponse(e, 0, nil, bankstatement.ErrFileTooLarge)
	}
	file, err := header.Open()
	if err != nil {
		return nil, nil, e.InternalServerError("Couldn't read the uploaded statement.", err)
	}
	return file, header, nil
}

func bankStatementResponse(e *core.RequestEvent, status int, data any, err error) error {
	var csvErr *csv.ParseError
	var unconfirmed *ledger.BankStatementUnconfirmedSuggestionsError
	var branch *ledger.BankStatementRecordBranchError
	switch {
	case err == nil:
		return e.JSON(status, data)
	case errors.Is(err, ledger.ErrBankStatementImportNotFound), errors.Is(err, ledger.ErrBankStatementLineNotFound), errors.Is(err, ledger.ErrBankImportProfileNotFound):
		return e.NotFoundError("The requested resource wasn't found.", nil)
	case errors.As(err, &branch):
		return apiErrorWithData(e, http.StatusUnprocessableEntity, "The selected statement recording method is unavailable for this line.", map[string]any{"branch": branch.Branch})
	case errors.As(err, &unconfirmed):
		return apiErrorWithData(e, http.StatusConflict, "Confirm the remaining suggestions or leave them for review before committing.", map[string]any{
			"unconfirmed_suggestion_count": unconfirmed.Count,
		})
	case errors.Is(err, ledger.ErrBankReconciliationConflict):
		return e.Error(http.StatusConflict, "The statement conflicts with the account's reconciliation history.", nil)
	case errors.Is(err, ledger.ErrTaxPeriodFiled):
		return e.Error(http.StatusConflict, "The tax return covering this transaction has already been filed.", nil)
	case errors.Is(err, ledger.ErrPeriodLocked):
		return e.Error(http.StatusLocked, "The accounting period for the statement date is locked.", nil)
	case errors.Is(err, ledger.ErrWarningConfirmation):
		return apiErrorWithData(e, http.StatusConflict, "Confirm the backdated statement warning before continuing.", map[string]any{"confirmation_required": true})
	case errors.Is(err, ledger.ErrBankStatementImportConflict), errors.Is(err, ledger.ErrV1IdempotencyClash):
		return e.Error(http.StatusConflict, "The statement conflicts with the staged import or an earlier request.", nil)
	case errors.Is(err, bankstatement.ErrFileTooLarge):
		return e.Error(http.StatusRequestEntityTooLarge, "The statement exceeds the upload limit.", nil)
	case errors.Is(err, bankstatement.ErrUnsupportedFormat):
		return e.Error(http.StatusUnsupportedMediaType, "This statement format is unsupported.", nil)
	case errors.Is(err, bankstatement.ErrLegacyXLS):
		return e.Error(http.StatusUnsupportedMediaType, "This Excel workbook uses an older binary format. Re-save it as an .xlsx file before uploading it.", nil)
	case errors.Is(err, bankstatement.ErrEncryptedWorkbook):
		return e.Error(http.StatusUnprocessableEntity, "Remove the workbook password before uploading it.", nil)
	case errors.Is(err, bankstatement.ErrMalformedWorkbook):
		return e.Error(http.StatusUnprocessableEntity, "The uploaded file could not be read as an Excel workbook.", nil)
	case errors.Is(err, bankstatement.ErrMalformedPDF):
		return e.Error(http.StatusUnprocessableEntity, "The uploaded file could not be read as a PDF statement.", nil)
	case errors.Is(err, bankstatement.ErrPDFUnreadable), errors.Is(err, bankstatement.ErrPDFNoText),
		errors.Is(err, bankstatement.ErrPDFNoTransactions):
		return e.Error(http.StatusUnprocessableEntity, err.Error(), nil)
	case errors.Is(err, bankstatement.ErrPDFExtractorMissing):
		return e.Error(http.StatusServiceUnavailable, err.Error(), nil)
	case errors.Is(err, bankstatement.ErrPDFTextTooLarge):
		return e.Error(http.StatusUnprocessableEntity, "This PDF contains more text than the statement importer can process.", nil)
	case errors.Is(err, ledger.ErrMissingExchangeRate), errors.Is(err, ledger.ErrInvalidExchangeRate):
		return e.Error(http.StatusUnprocessableEntity, "No usable exchange rate is on file for this currency and date.", nil)
	case errors.Is(err, ledger.ErrInvalidDocument), errors.Is(err, ledger.ErrDocumentConflict):
		return e.BadRequestError(err.Error(), nil)
	case errors.As(err, &csvErr), errors.Is(err, ledger.ErrInvalidBankStatementImport), errors.Is(err, ledger.ErrInvalidCommand),
		errors.Is(err, ledger.ErrInvalidBankReconciliation), errors.Is(err, ledger.ErrAmountRange),
		errors.Is(err, bankstatement.ErrMappingRequired), errors.Is(err, bankstatement.ErrBinaryContent),
		errors.Is(err, bankstatement.ErrTooManyRows), errors.Is(err, bankstatement.ErrTooManyColumns),
		errors.Is(err, bankstatement.ErrTooManyTransactions), errors.Is(err, bankstatement.ErrFieldTooLarge):
		return e.Error(http.StatusUnprocessableEntity, "Check the statement file, account, and mapping options.", nil)
	default:
		return access.ToAPIError(e, err)
	}
}

func apiErrorWithData(e *core.RequestEvent, status int, message string, data map[string]any) error {
	return e.JSON(status, struct {
		Status  int            `json:"status"`
		Message string         `json:"message"`
		Data    map[string]any `json:"data"`
	}{status, message, data})
}
