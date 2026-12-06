package web

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/filesystem"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/router"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/audit"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/bankstatement"
	"github.com/compdani/lineledger/internal/ledger"
)

// Reconciliation statement parsing is deliberately narrower than the import
// wizard: only self-describing formats that carry a closing balance and date.
const (
	bankRecStatementMaxBytes   = bankstatement.DefaultMaxBytes
	bankRecStatementTimeout    = 20 * time.Second
	bankRecStatementMaxPayload = 64 << 10
)

var bankRecStatementExtensions = map[string]string{
	"pdf": "application/pdf",
	"ofx": "application/x-ofx",
	"qfx": "application/x-ofx",
	"qbo": "application/x-ofx",
}

type bankRecStatementFile struct {
	filename string
	mimeType string
	size     int
	data     []byte
}

// RegisterBankReconciliationStatementRoutes is folded into
// RegisterBankReconciliationRoutes so the statement routes share the Banking
// section and the same live tenant transaction semantics.
func registerBankReconciliationStatementRoutes(r *router.Router[*core.RequestEvent], policy *access.Access) {
	r.POST(bankReconciliationsPath+"/statement-metadata", func(e *core.RequestEvent) error {
		return bankReconciliationStatementMetadata(e, policy)
	})
}

func bankReconciliationStatementMetadata(e *core.RequestEvent, policy *access.Access) error {
	tenant, err := authorizeSectionRoute(e, policy, auth.SectionBanking)
	if err != nil {
		return err
	}
	_ = tenant
	file, err := readBankRecStatementUpload(e, "file", "statement")
	if err != nil {
		var validation *attachmentValidationError
		if errors.As(err, &validation) {
			return e.Error(http.StatusUnprocessableEntity, validation.Message, nil)
		}
		return err
	}
	format, ok := bankstatement.FormatFromExtension(filepath.Ext(file.filename))
	if !ok || !format.IsSelfDescribing() {
		return e.Error(http.StatusUnprocessableEntity,
			"Drop a PDF or OFX/QFX statement to auto-fill.", nil)
	}

	ctx, cancel := context.WithTimeout(e.Request.Context(), bankRecStatementTimeout)
	defer cancel()
	metadata := bankstatement.StatementMetadata{}
	parsed, parseErr := bankstatement.NewDefaultManager().Parse(
		bytes.NewReader(file.data),
		format,
		bankstatement.ParseOptions{Context: ctx},
	)
	if parseErr == nil {
		metadata = bankstatement.StatementMetadata{
			BeginDate:         parsed.BeginDate,
			EndDate:           parsed.EndDate,
			BeginBalanceCents: parsed.BeginBalanceCents,
			EndBalanceCents:   parsed.EndBalanceCents,
			Currency:          parsed.Currency,
		}
	}

	// Laravel's extractor is best effort: an unreadable statement answers a
	// warning toast and the operator types the values. Keep the file's
	// original name so the client can carry it into Begin unchanged.
	e.Response.Header().Set("Cache-Control", "no-store")
	return e.JSON(http.StatusOK, map[string]any{
		"filename":             file.filename,
		"read":                 parseErr == nil,
		"ending_balance_cents": metadata.EndBalanceCents,
		"statement_date":       metadata.EndDate,
		"begin_date":           metadata.BeginDate,
		"currency":             metadata.Currency,
	})
}

func readBankRecStatementUpload(e *core.RequestEvent, fields ...string) (*bankRecStatementFile, error) {
	e.Request.Body = http.MaxBytesReader(e.Response, e.Request.Body, bankRecStatementMaxBytes+(1<<20))
	if err := e.Request.ParseMultipartForm(1 << 20); err != nil {
		return nil, e.BadRequestError("Upload one PDF or OFX/QFX statement.", nil)
	}
	if e.Request.MultipartForm != nil {
		defer func() { _ = e.Request.MultipartForm.RemoveAll() }()
	}
	var header *multipart.FileHeader
	for _, field := range fields {
		if rows := e.Request.MultipartForm.File[field]; len(rows) == 1 {
			header = rows[0]
			break
		}
	}
	if header == nil {
		return nil, e.BadRequestError("Upload one PDF or OFX/QFX statement.", nil)
	}
	return readBankRecStatementHeader(header)
}

func readBankRecStatementHeader(header *multipart.FileHeader) (*bankRecStatementFile, error) {
	filename := sanitizeAttachmentFilename(header.Filename)
	extension := strings.ToLower(strings.TrimPrefix(filepath.Ext(filename), "."))
	mimeType, ok := bankRecStatementExtensions[extension]
	if !ok {
		return nil, &attachmentValidationError{Field: "file", Message: "Drop a PDF or OFX/QFX statement to auto-fill."}
	}
	if header.Size > bankRecStatementMaxBytes {
		return nil, &attachmentValidationError{Field: "file", Message: "The statement may not be greater than 20480 kilobytes."}
	}
	reader, err := header.Open()
	if err != nil {
		return nil, &attachmentValidationError{Field: "file", Message: "The statement could not be read."}
	}
	data, readErr := io.ReadAll(io.LimitReader(reader, bankRecStatementMaxBytes+1))
	closeErr := reader.Close()
	if readErr != nil || closeErr != nil {
		return nil, &attachmentValidationError{Field: "file", Message: "The statement could not be read."}
	}
	if int64(len(data)) > bankRecStatementMaxBytes {
		return nil, &attachmentValidationError{Field: "file", Message: "The statement may not be greater than 20480 kilobytes."}
	}
	if err := validateBankRecStatementBytes(extension, data); err != nil {
		return nil, &attachmentValidationError{Field: "file", Message: "The file's contents do not match its type."}
	}
	return &bankRecStatementFile{filename: filename, mimeType: mimeType, size: len(data), data: data}, nil
}

// validateBankRecStatementBytes keeps a renamed executable or HTML page out of
// attachment storage. OFX 1.x starts with OFXHEADER, OFX 2.x with an XML
// declaration and <OFX>; PDF must carry its magic bytes.
func validateBankRecStatementBytes(extension string, data []byte) error {
	if len(data) == 0 {
		return errors.New("empty file")
	}
	switch extension {
	case "pdf":
		// PDF streams routinely contain NUL bytes; only the magic header is
		// meaningful here, and the parser does the deeper validation.
		if !bytes.HasPrefix(bytes.TrimSpace(data), []byte("%PDF-")) {
			return errors.New("not a PDF")
		}
	case "ofx", "qfx", "qbo":
		head := data
		if len(head) > 8192 {
			head = head[:8192]
		}
		// OFX/QFX may be UTF-16 (a BOM and interleaved NULs). Drop the NULs
		// for the container check so a legitimate bank export is not refused.
		head = bytes.ReplaceAll(head, []byte{0}, nil)
		head = bytes.ToUpper(bytes.TrimSpace(head))
		if !bytes.Contains(head, []byte("<OFX")) && !bytes.HasPrefix(head, []byte("OFXHEADER")) {
			return errors.New("not an OFX family statement")
		}
	}
	return nil
}

// beginBankReconciliationMultipart decodes the Begin form's JSON payload plus
// an optional dropped statement. The file is stored in the same transaction as
// the reconciliation (see storeBankRecStatementInTx).
func beginBankReconciliationMultipart(e *core.RequestEvent) (ledger.BankReconciliationBeginInput, *bankRecStatementFile, error) {
	var input ledger.BankReconciliationBeginInput
	e.Request.Body = http.MaxBytesReader(e.Response, e.Request.Body, bankRecStatementMaxBytes+(2<<20))
	if err := e.Request.ParseMultipartForm(1 << 20); err != nil {
		return input, nil, e.BadRequestError("Submit one valid reconciliation and an optional statement.", nil)
	}
	if e.Request.MultipartForm != nil {
		defer func() { _ = e.Request.MultipartForm.RemoveAll() }()
	}
	payload := ""
	if rows := e.Request.MultipartForm.Value["payload"]; len(rows) == 1 {
		payload = rows[0]
	}
	if payload == "" || len(payload) > bankRecStatementMaxPayload {
		return input, nil, e.BadRequestError("Submit one valid reconciliation payload.", nil)
	}
	decoder := json.NewDecoder(strings.NewReader(payload))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&input); err != nil || decoder.Decode(new(json.RawMessage)) != io.EOF {
		return input, nil, e.BadRequestError("Submit one valid reconciliation payload.", nil)
	}
	var header *multipart.FileHeader
	for _, field := range []string{"file", "statement"} {
		if rows := e.Request.MultipartForm.File[field]; len(rows) == 1 {
			header = rows[0]
			break
		}
	}
	if header == nil {
		return input, nil, nil
	}
	file, err := readBankRecStatementHeader(header)
	if err != nil {
		var validation *attachmentValidationError
		if errors.As(err, &validation) {
			return input, nil, e.BadRequestError(validation.Message, nil)
		}
		return input, nil, err
	}
	return input, file, nil
}

// storeBankRecStatementInTx writes the dropped statement's attachment row in
// the caller's transaction and returns a cleanup that removes the stored file
// if the transaction (or a later step) fails. PocketBase writes the blob before
// the database commit, so a rollback alone would leave an orphan.
func storeBankRecStatementInTx(
	txApp core.App,
	tenant *access.AuthorizedTenant,
	reconciliationID int64,
	file *bankRecStatementFile,
) (func(), error) {
	collection, err := txApp.FindCollectionByNameOrId(access.CollectionAttachments)
	if err != nil {
		return nil, err
	}
	stored, err := filesystem.NewFileFromBytes(file.data, file.filename)
	if err != nil {
		return nil, err
	}
	record := core.NewRecord(collection)
	record.Set("company", tenant.Company.Id)
	record.Set("attachable_type", "bank_reconciliation")
	record.Set("attachable_id", reconciliationID)
	record.Set("disk", "local")
	record.Set("file", stored)
	record.Set("original_filename", file.filename)
	record.Set("mime_type", file.mimeType)
	record.Set("size_bytes", file.size)
	record.Set("uploaded_by", tenant.Principal.ActorID)
	if err := txApp.Save(record); err != nil {
		return nil, err
	}
	cleanup := func() {
		fsys, fsErr := txApp.NewFilesystem()
		if fsErr != nil {
			return
		}
		defer fsys.Close()
		_ = fsys.Delete(record.BaseFilesPath() + "/" + record.GetString("file"))
	}
	if err := audit.Append(txApp, audit.Event{
		RequestDetails:  tenant.Principal.AuditRequest,
		CompanyID:       tenant.Company.Id,
		ActorCollection: tenant.Principal.Collection,
		ActorID:         tenant.Principal.ActorID,
		Action:          "attachment.uploaded",
		ResourceType:    "attachment",
		ResourceID:      record.Id,
		OccurredAt:      time.Now().UTC(),
		Payload: map[string]any{
			"document_type":     "bank_reconciliation",
			"document_id":       reconciliationID,
			"original_filename": file.filename,
			"mime_type":         file.mimeType,
			"size_bytes":        file.size,
		},
	}); err != nil {
		cleanup()
		return nil, err
	}
	return cleanup, nil
}
