package web

import (
	"archive/zip"
	"bytes"
	"database/sql"
	"errors"
	"io"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/filesystem"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/router"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/audit"
	"github.com/compdani/lineledger/internal/auth"
)

// Attachment limits mirror Laravel's AttachmentService: ten megabytes per
// file and a fixed extension allowlist. The file is also content-sniffed so a
// renamed executable, HTML page or SVG cannot be stored and later served.
const (
	attachmentMaxBytes          = 10 * 1024 * 1024
	attachmentMaxRequestBytes   = 64 * 1024 * 1024
	attachmentMaxFilesPerUpload = 25
)

var attachmentExtensionMIME = map[string]string{
	"pdf":  "application/pdf",
	"png":  "image/png",
	"jpg":  "image/jpeg",
	"jpeg": "image/jpeg",
	"webp": "image/webp",
	"gif":  "image/gif",
	"doc":  "application/msword",
	"docx": "application/vnd.openxmlformats-officedocument.wordprocessingml.document",
	"xls":  "application/vnd.ms-excel",
	"xlsx": "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet",
	// The document repository accepts Laravel's wider Office/text list.
	"csv":  "text/csv",
	"txt":  "text/plain",
	"ppt":  "application/vnd.ms-powerpoint",
	"pptx": "application/vnd.openxmlformats-officedocument.presentationml.presentation",
	"odt":  "application/vnd.oasis.opendocument.text",
	"ods":  "application/vnd.oasis.opendocument.spreadsheet",
}

// attachmentRepositoryExtensions is AttachmentService::DOCUMENT_EXTENSIONS.
var attachmentRepositoryExtensions = map[string]bool{
	"pdf": true, "png": true, "jpg": true, "jpeg": true, "webp": true, "gif": true,
	"doc": true, "docx": true, "xls": true, "xlsx": true,
	"csv": true, "txt": true, "ppt": true, "pptx": true, "odt": true, "ods": true,
}

var attachmentDefaultExtensions = map[string]bool{
	"pdf": true, "png": true, "jpg": true, "jpeg": true, "webp": true, "gif": true,
	"doc": true, "docx": true, "xls": true, "xlsx": true,
}

type attachmentDocumentSpec struct {
	collection  string
	section     auth.Section
	billVariant bool
	variantCol  string
}

// attachmentDocuments maps the public document-type keys used by the staff
// API and the Vue panel onto the PocketBase collection and section that owns
// the record. Bills and bill payments refine their section by document kind:
// vendor documents live under Vendors, employee reimbursements under
// Employees, matching Laravel's AttachmentAccess.
var attachmentDocuments = map[string]attachmentDocumentSpec{
	"asset":               {collection: "assets", section: auth.SectionAccounting},
	"contact":             {collection: "contacts", section: ""},
	"invoice":             {collection: "invoices", section: auth.SectionCustomers},
	"credit_memo":         {collection: "credit_memos", section: auth.SectionCustomers},
	"estimate":            {collection: "estimates", section: auth.SectionCustomers},
	"sales_order":         {collection: "sales_orders", section: auth.SectionCustomers},
	"sales_receipt":       {collection: "sales_receipts", section: auth.SectionCustomers},
	"customer_receipt":    {collection: "customer_receipts", section: auth.SectionCustomers},
	"bill":                {collection: "bills", section: auth.SectionVendors, billVariant: true, variantCol: "bill_type"},
	"bill_payment":        {collection: "bill_payments", section: auth.SectionVendors},
	"purchase_order":      {collection: "purchase_orders", section: auth.SectionVendors},
	"vendor_credit":       {collection: "vendor_credits", section: auth.SectionVendors},
	"expense":             {collection: "expenses", section: auth.SectionVendors},
	"tax_return":          {collection: "tax_returns", section: auth.SectionReports},
	"cheque":              {collection: "cheques", section: auth.SectionBanking},
	"deposit":             {collection: "deposits", section: auth.SectionBanking},
	"journal_entry":       {collection: "journal_entries", section: auth.SectionAccounting},
	"bank_reconciliation": {collection: "bank_reconciliations", section: auth.SectionBanking},
	"document_folder":     {collection: "document_folders", section: auth.SectionDocuments},
	"inbox_item":          {collection: "inbox_items", section: auth.SectionInbox},
}

type attachmentItem struct {
	ID               string `json:"id"`
	RecordID         string `json:"record_id"`
	DocumentType     string `json:"document_type"`
	DocumentID       int64  `json:"document_id"`
	OriginalFilename string `json:"original_filename"`
	Description      string `json:"description"`
	MimeType         string `json:"mime_type"`
	SizeBytes        int64  `json:"size_bytes"`
	UploadedBy       string `json:"uploaded_by,omitempty"`
	Created          string `json:"created"`
}

type attachmentValidationError struct {
	Field   string
	Message string
}

func (e *attachmentValidationError) Error() string { return e.Message }

type preparedAttachment struct {
	filename string
	mimeType string
	size     int
	data     []byte
}

// RegisterAttachmentRoutes mounts the staff attachment surface. The list and
// upload routes identify the owning document with document_type/document_id
// query parameters; download and delete address one attachment by its record
// id. Every route rechecks the live company membership and the section that
// owns the document.
func RegisterAttachmentRoutes(r *router.Router[*core.RequestEvent], policy *access.Access) {
	base := APIPrefix + "/companies/{slug}/attachments"

	r.GET(base, func(e *core.RequestEvent) error {
		return listAttachmentRecords(e, policy)
	})
	r.POST(base, func(e *core.RequestEvent) error {
		return uploadAttachmentRecords(e, policy)
	})
	r.GET(base+"/{id}/download", func(e *core.RequestEvent) error {
		return downloadAttachmentRecord(e, policy)
	})
	r.DELETE(base+"/{id}", func(e *core.RequestEvent) error {
		return deleteAttachmentRecord(e, policy)
	})
}

func listAttachmentRecords(e *core.RequestEvent, policy *access.Access) error {
	documentKey, document, documentID, err := attachmentDocumentTarget(e)
	if err != nil {
		return attachmentValidationResponse(e, err)
	}
	tenant, err := authorizeAttachmentCompany(e, policy)
	if err != nil {
		return err
	}
	parent, section, err := findAttachmentParent(e.App, tenant.Company.Id, document, documentID)
	if err != nil {
		return attachmentParentError(e, err)
	}
	if err := requireAttachmentParentAccess(e, policy, tenant, documentKey, parent, section, false, false); err != nil {
		return err
	}

	records, err := e.App.FindRecordsByFilter(
		access.CollectionAttachments,
		"company = {:company} && attachable_type = {:type} && attachable_id = {:document}",
		"-created",
		0,
		0,
		dbx.Params{"company": tenant.Company.Id, "type": documentKey, "document": documentID},
	)
	if err != nil {
		return e.InternalServerError("Couldn't load attachments.", err)
	}
	items := make([]attachmentItem, 0, len(records))
	for _, rec := range records {
		items = append(items, attachmentItemFromRecord(rec))
	}
	return e.JSON(http.StatusOK, map[string]any{"items": items})
}

func uploadAttachmentRecords(e *core.RequestEvent, policy *access.Access) error {
	documentKey, document, documentID, err := attachmentDocumentTarget(e)
	if err != nil {
		return attachmentValidationResponse(e, err)
	}
	tenant, err := authorizeAttachmentCompany(e, policy)
	if err != nil {
		return err
	}
	parent, section, err := findAttachmentParent(e.App, tenant.Company.Id, document, documentID)
	if err != nil {
		return attachmentParentError(e, err)
	}
	if err := requireAttachmentParentAccess(e, policy, tenant, documentKey, parent, section, true, false); err != nil {
		return err
	}

	files, err := readAttachmentUpload(e, documentKey == "document_folder")
	if err != nil {
		return attachmentValidationResponse(e, err)
	}
	if len(files) == 0 {
		return attachmentValidationResponse(e, &attachmentValidationError{
			Field:   "files",
			Message: "Choose at least one file to upload.",
		})
	}

	items := make([]attachmentItem, 0, len(files))
	err = e.App.RunInTransaction(func(txApp core.App) error {
		// Recheck the parent while holding the write transaction. A concurrent
		// cancel or undo can remove a reconciliation after the preflight check.
		if _, _, err := findAttachmentParent(txApp, tenant.Company.Id, document, documentID); err != nil {
			return err
		}
		collection, err := txApp.FindCollectionByNameOrId(access.CollectionAttachments)
		if err != nil {
			return err
		}
		for _, file := range files {
			stored, err := filesystem.NewFileFromBytes(file.data, file.filename)
			if err != nil {
				return err
			}
			record := core.NewRecord(collection)
			record.Set("company", tenant.Company.Id)
			record.Set("attachable_type", documentKey)
			record.Set("attachable_id", documentID)
			record.Set("disk", "local")
			record.Set("file", stored)
			record.Set("original_filename", file.filename)
			record.Set("mime_type", file.mimeType)
			record.Set("size_bytes", file.size)
			record.Set("uploaded_by", tenant.Principal.ActorID)
			if err := txApp.Save(record); err != nil {
				return err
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
					"document_type":     documentKey,
					"document_id":       documentID,
					"original_filename": file.filename,
					"mime_type":         file.mimeType,
					"size_bytes":        file.size,
				},
			}); err != nil {
				return err
			}
			items = append(items, attachmentItemFromRecord(record))
		}
		return nil
	})
	if err != nil {
		return attachmentWriteError(e, err)
	}
	return e.JSON(http.StatusCreated, map[string]any{"items": items})
}

func downloadAttachmentRecord(e *core.RequestEvent, policy *access.Access) error {
	tenant, err := authorizeAttachmentCompany(e, policy)
	if err != nil {
		return err
	}
	record, document, err := findAttachmentRecord(e.App, tenant.Company.Id, e.Request.PathValue("id"))
	if err != nil {
		return attachmentParentError(e, err)
	}
	documentID := int64(record.GetFloat("attachable_id"))
	parent, section, err := findAttachmentParent(e.App, tenant.Company.Id, document, documentID)
	if err != nil {
		return attachmentParentError(e, err)
	}
	if err := requireAttachmentParentAccess(e, policy, tenant, record.GetString("attachable_type"), parent, section, false, true); err != nil {
		return err
	}

	name := record.GetString("file")
	if name == "" || strings.Contains(name, "/") || strings.Contains(name, "\\") {
		return e.NotFoundError("The requested file wasn't found.", nil)
	}
	fsys, err := e.App.NewFilesystem()
	if err != nil {
		return e.InternalServerError("Couldn't open file storage.", err)
	}
	defer fsys.Close()
	reader, err := fsys.GetReader(record.BaseFilesPath() + "/" + name)
	if err != nil {
		return e.NotFoundError("The requested file wasn't found.", nil)
	}
	defer reader.Close()

	filename := attachmentFilename(record.GetString("original_filename"))
	mime := attachmentResponseMIME(record.GetString("mime_type"))
	disposition := "attachment"
	if e.Request.URL.Query().Get("inline") == "1" && inlineAttachmentMIME(mime) {
		disposition = "inline"
	}
	e.Response.Header().Set("Cache-Control", "no-store")
	e.Response.Header().Set("X-Content-Type-Options", "nosniff")
	e.Response.Header().Set("Content-Type", mime)
	e.Response.Header().Set("Content-Disposition", disposition+`; filename="`+filename+`"`)
	e.Response.WriteHeader(http.StatusOK)
	_, err = io.Copy(e.Response, reader)
	return err
}

func inlineAttachmentMIME(mime string) bool {
	switch mime {
	case "application/pdf", "image/png", "image/jpeg", "image/gif", "image/webp":
		return true
	default:
		return false
	}
}

func deleteAttachmentRecord(e *core.RequestEvent, policy *access.Access) error {
	tenant, err := authorizeAttachmentCompany(e, policy)
	if err != nil {
		return err
	}
	record, document, err := findAttachmentRecord(e.App, tenant.Company.Id, e.Request.PathValue("id"))
	if err != nil {
		return attachmentParentError(e, err)
	}
	documentID := int64(record.GetFloat("attachable_id"))
	parent, section, err := findAttachmentParent(e.App, tenant.Company.Id, document, documentID)
	if err != nil {
		return attachmentParentError(e, err)
	}
	if err := requireAttachmentParentAccess(e, policy, tenant, record.GetString("attachable_type"), parent, section, true, false); err != nil {
		return err
	}

	err = e.App.RunInTransaction(func(txApp core.App) error {
		live, err := txApp.FindRecordById(access.CollectionAttachments, record.Id)
		if err != nil {
			return err
		}
		if err := txApp.Delete(live); err != nil {
			return err
		}
		return audit.Append(txApp, audit.Event{
			RequestDetails:  tenant.Principal.AuditRequest,
			CompanyID:       tenant.Company.Id,
			ActorCollection: tenant.Principal.Collection,
			ActorID:         tenant.Principal.ActorID,
			Action:          "attachment.deleted",
			ResourceType:    "attachment",
			ResourceID:      record.Id,
			OccurredAt:      time.Now().UTC(),
			Payload: map[string]any{
				"document_type":     record.GetString("attachable_type"),
				"document_id":       documentID,
				"original_filename": record.GetString("original_filename"),
				"mime_type":         record.GetString("mime_type"),
				"size_bytes":        record.GetInt64("size_bytes"),
			},
		})
	})
	if err != nil {
		return attachmentWriteError(e, err)
	}
	return e.NoContent(http.StatusNoContent)
}

func attachmentDocumentTarget(e *core.RequestEvent) (string, attachmentDocumentSpec, int64, error) {
	rawType := strings.TrimSpace(e.Request.URL.Query().Get("document_type"))
	if rawType == "" {
		rawType = strings.TrimSpace(e.Request.URL.Query().Get("type"))
	}
	document, ok := attachmentDocuments[rawType]
	if !ok {
		return "", attachmentDocumentSpec{}, 0, &attachmentValidationError{Field: "document_type", Message: "Choose a supported document type."}
	}
	rawID := strings.TrimSpace(e.Request.URL.Query().Get("document_id"))
	if rawID == "" {
		rawID = strings.TrimSpace(e.Request.URL.Query().Get("id"))
	}
	id, err := strconv.ParseInt(rawID, 10, 64)
	if err != nil || id <= 0 {
		return "", attachmentDocumentSpec{}, 0, &attachmentValidationError{Field: "document_id", Message: "Choose a valid document."}
	}
	return rawType, document, id, nil
}

func authorizeAttachmentCompany(e *core.RequestEvent, policy *access.Access) (*access.AuthorizedTenant, error) {
	e.Response.Header().Set("Cache-Control", "no-store")
	actor, err := policy.AuthenticateRequest(e.App, e)
	if err != nil {
		return nil, access.ToAPIError(e, err)
	}
	tenant, err := policy.AuthorizeCompanyBySlug(e.App, actor, e.Request.PathValue("slug"), access.CompanyAuthOptions{
		AllowedAudiences: []access.ActorKind{access.ActorStaff},
	})
	if err != nil {
		return nil, access.ToAPIError(e, err)
	}
	return tenant, nil
}

func findAttachmentParent(app core.App, companyID string, document attachmentDocumentSpec, publicID int64) (*core.Record, auth.Section, error) {
	if document.collection == "" {
		return nil, "", errAttachmentNotFound
	}
	record, err := app.FindFirstRecordByFilter(
		document.collection,
		"company = {:company} && public_id = {:id}",
		dbx.Params{"company": companyID, "id": publicID},
	)
	if errors.Is(err, sql.ErrNoRows) || record == nil {
		return nil, "", errAttachmentNotFound
	}
	if err != nil {
		return nil, "", err
	}
	if record.Collection().Fields.GetByName("deleted_at") != nil && record.GetString("deleted_at") != "" {
		return nil, "", errAttachmentNotFound
	}
	section := document.section
	if document.billVariant && record.GetString(document.variantCol) == "employee_reimbursement" {
		section = auth.SectionEmployees
	}
	if document.collection == "contacts" {
		switch {
		case record.GetBool("is_customer"):
			section = auth.SectionCustomers
		case record.GetBool("is_vendor"):
			section = auth.SectionVendors
		case record.GetBool("is_employee"):
			section = auth.SectionEmployees
		case record.GetBool("is_other_name"):
			section = auth.SectionLists
		default:
			// Contacts without a role have no attachment surface.
			return nil, "", errAttachmentNotFound
		}
	}
	return record, section, nil
}

func findAttachmentRecord(app core.App, companyID, id string) (*core.Record, attachmentDocumentSpec, error) {
	record, err := app.FindFirstRecordByFilter(
		access.CollectionAttachments,
		"company = {:company} && id = {:id}",
		dbx.Params{"company": companyID, "id": strings.TrimSpace(id)},
	)
	if errors.Is(err, sql.ErrNoRows) || record == nil {
		return nil, attachmentDocumentSpec{}, errAttachmentNotFound
	}
	if err != nil {
		return nil, attachmentDocumentSpec{}, err
	}
	document, ok := attachmentDocuments[record.GetString("attachable_type")]
	if !ok {
		return nil, attachmentDocumentSpec{}, errAttachmentNotFound
	}
	return record, document, nil
}

func requireAttachmentParentAccess(e *core.RequestEvent, policy *access.Access, tenant *access.AuthorizedTenant, documentKey string, parent *core.Record, section auth.Section, write, allowDocuments bool) error {
	if documentKey == "contact" {
		// A contact may be a customer, vendor and employee at once. Any one of
		// those role sections opens its files; the first flag is not the only
		// grant, or a vendor clerk could not open a shared contact's files.
		var lastErr error
		for _, candidate := range []struct {
			flag    bool
			section auth.Section
		}{
			{parent.GetBool("is_customer"), auth.SectionCustomers},
			{parent.GetBool("is_vendor"), auth.SectionVendors},
			{parent.GetBool("is_employee"), auth.SectionEmployees},
			{parent.GetBool("is_other_name"), auth.SectionLists},
		} {
			if !candidate.flag {
				continue
			}
			if err := requireAttachmentSection(e, policy, tenant, candidate.section, false); err == nil {
				return nil
			} else {
				lastErr = err
			}
		}
		if lastErr != nil {
			return lastErr
		}
		return e.NotFoundError("The requested document wasn't found.", nil)
	}
	if documentKey == "document_folder" {
		if tenant.Membership == nil {
			return e.ForbiddenError("You do not have access to this folder.", nil)
		}
		if _, err := policy.AuthorizeSection(e.App, tenant.Principal, tenant.Company.GetString("slug"), auth.SectionDocuments); err != nil {
			return access.ToAPIError(e, err)
		}
		role := auth.CompanyRole(tenant.Membership.GetString("role"))
		creator := tenant.Membership.Id != "" && parent.GetString("created_by_member") == tenant.Membership.Id
		manage := role == auth.RoleOwner || role == auth.RoleAdmin || creator
		if write {
			if !manage {
				return e.ForbiddenError("You do not have access to this folder.", nil)
			}
			return nil
		}
		if role == auth.RoleOwner || role == auth.RoleAdmin || creator {
			return nil
		}
		var viewers []string
		if err := parent.UnmarshalJSONField("viewer_members", &viewers); err == nil {
			for _, id := range viewers {
				if id == tenant.Membership.Id {
					return nil
				}
			}
		}
		return e.ForbiddenError("You do not have access to this folder.", nil)
	}
	return requireAttachmentSection(e, policy, tenant, section, allowDocuments)
}

func requireAttachmentSection(e *core.RequestEvent, policy *access.Access, tenant *access.AuthorizedTenant, section auth.Section, allowDocuments bool) error {
	_, err := policy.AuthorizeSection(e.App, tenant.Principal, tenant.Company.GetString("slug"), section)
	if err == nil {
		return nil
	}
	if allowDocuments {
		if _, documentsErr := policy.AuthorizeSection(e.App, tenant.Principal, tenant.Company.GetString("slug"), auth.SectionDocuments); documentsErr == nil {
			return nil
		}
	}
	return access.ToAPIError(e, err)
}

func readAttachmentUpload(e *core.RequestEvent, repository bool) ([]preparedAttachment, error) {
	e.Request.Body = http.MaxBytesReader(e.Response, e.Request.Body, attachmentMaxRequestBytes)
	if err := e.Request.ParseMultipartForm(16 << 20); err != nil {
		return nil, &attachmentValidationError{Field: "files", Message: "Choose a supported file up to 10 MB."}
	}
	headers := e.Request.MultipartForm.File["files"]
	if len(headers) == 0 {
		headers = e.Request.MultipartForm.File["file"]
	}
	for _, field := range []string{"newAttachments", "newAttachments[]", "attachments"} {
		if len(headers) > 0 {
			break
		}
		headers = e.Request.MultipartForm.File[field]
	}
	if len(headers) == 0 {
		return nil, &attachmentValidationError{Field: "files", Message: "Choose at least one file to upload."}
	}
	if len(headers) > attachmentMaxFilesPerUpload {
		return nil, &attachmentValidationError{Field: "files", Message: "Upload at most 25 files at a time."}
	}

	prepared := make([]preparedAttachment, 0, len(headers))
	for _, header := range headers {
		filename := sanitizeAttachmentFilename(header.Filename)
		extension := strings.ToLower(strings.TrimPrefix(filepath.Ext(filename), "."))
		allowed := attachmentDefaultExtensions
		if repository {
			allowed = attachmentRepositoryExtensions
		}
		canonical, ok := attachmentExtensionMIME[extension]
		if !ok || !allowed[extension] {
			return nil, &attachmentValidationError{
				Field:   "files",
				Message: "The file must be a file of type: " + strings.Join(attachmentExtensionNames(allowed), ", ") + ".",
			}
		}
		file, err := header.Open()
		if err != nil {
			return nil, &attachmentValidationError{Field: "files", Message: "The file could not be read."}
		}
		data, readErr := io.ReadAll(io.LimitReader(file, attachmentMaxBytes+1))
		closeErr := file.Close()
		if readErr != nil || closeErr != nil {
			return nil, &attachmentValidationError{Field: "files", Message: "The file could not be read."}
		}
		if len(data) > attachmentMaxBytes {
			return nil, &attachmentValidationError{Field: "files", Message: "The file may not be greater than 10240 kilobytes."}
		}
		if _, err := attachmentMIMEFor(extension, canonical, data); err != nil {
			return nil, &attachmentValidationError{
				Field:   "files",
				Message: "The file's contents do not match its type. Upload a PDF, image, Word or Excel file.",
			}
		}
		prepared = append(prepared, preparedAttachment{
			filename: filename,
			mimeType: canonical,
			size:     len(data),
			data:     data,
		})
	}
	return prepared, nil
}

func attachmentMIMEFor(extension, canonical string, data []byte) (string, error) {
	trimmed := bytes.TrimSpace(bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF}))
	if len(trimmed) == 0 {
		return "", errors.New("empty file")
	}
	// An HTML or SVG document can execute script in the app origin. None of the
	// allowed types starts with "<", so reject that shape before the magic check.
	if trimmed[0] == '<' {
		return "", errors.New("markup file")
	}
	switch extension {
	case "pdf":
		if !bytes.HasPrefix(data, []byte("%PDF-")) {
			return "", errors.New("not a PDF")
		}
	case "png":
		if !bytes.HasPrefix(data, []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1A, '\n'}) {
			return "", errors.New("not a PNG")
		}
	case "jpg", "jpeg":
		if len(data) < 3 || data[0] != 0xFF || data[1] != 0xD8 || data[2] != 0xFF {
			return "", errors.New("not a JPEG")
		}
	case "gif":
		if !bytes.HasPrefix(data, []byte("GIF87a")) && !bytes.HasPrefix(data, []byte("GIF89a")) {
			return "", errors.New("not a GIF")
		}
	case "webp":
		if len(data) < 12 || string(data[0:4]) != "RIFF" || string(data[8:12]) != "WEBP" {
			return "", errors.New("not a WebP")
		}
	case "doc", "xls":
		if !bytes.HasPrefix(data, []byte{0xD0, 0xCF, 0x11, 0xE0, 0xA1, 0xB1, 0x1A, 0xE1}) {
			return "", errors.New("not an OLE document")
		}
	case "docx", "xlsx", "pptx":
		if err := validateOfficeArchive(extension, data); err != nil {
			return "", err
		}
	case "odt", "ods":
		if err := validateOpenDocument(extension, data); err != nil {
			return "", err
		}
	case "csv", "txt":
		if bytes.IndexByte(data, 0) >= 0 {
			return "", errors.New("not a text document")
		}
	default:
		return "", errors.New("unsupported extension")
	}
	return canonical, nil
}

func validateOfficeArchive(extension string, data []byte) error {
	reader, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return err
	}
	hasContentTypes := false
	hasDocument := false
	for _, file := range reader.File {
		switch file.Name {
		case "[Content_Types].xml":
			hasContentTypes = true
		case "word/document.xml":
			if extension == "docx" {
				hasDocument = true
			}
		case "xl/workbook.xml":
			if extension == "xlsx" {
				hasDocument = true
			}
		case "ppt/presentation.xml":
			if extension == "pptx" {
				hasDocument = true
			}
		}
	}
	if !hasContentTypes || !hasDocument {
		return errors.New("not an Office Open XML document of the requested kind")
	}
	return nil
}

func validateOpenDocument(extension string, data []byte) error {
	reader, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return err
	}
	want := "application/vnd.oasis.opendocument.text"
	if extension == "ods" {
		want = "application/vnd.oasis.opendocument.spreadsheet"
	}
	for _, file := range reader.File {
		if file.Name != "mimetype" {
			continue
		}
		reader, err := file.Open()
		if err != nil {
			return err
		}
		content, readErr := io.ReadAll(io.LimitReader(reader, 256))
		_ = reader.Close()
		if readErr != nil {
			return readErr
		}
		if strings.TrimSpace(string(content)) != want {
			return errors.New("not an OpenDocument file of the requested kind")
		}
		return nil
	}
	return errors.New("not an OpenDocument file")
}

func attachmentExtensionNames(allowed map[string]bool) []string {
	names := make([]string, 0, len(allowed))
	for _, name := range []string{"pdf", "png", "jpg", "jpeg", "webp", "gif", "doc", "docx", "xls", "xlsx", "csv", "txt", "ppt", "pptx", "odt", "ods"} {
		if allowed[name] {
			names = append(names, name)
		}
	}
	return names
}

func sanitizeAttachmentFilename(name string) string {
	name = filepath.Base(strings.ReplaceAll(name, "\\", "/"))
	name = strings.Map(func(r rune) rune {
		if r < 32 || r == 0x7F || unicode.IsControl(r) {
			return -1
		}
		return r
	}, name)
	name = strings.TrimSpace(name)
	if name == "" || name == "." || name == ".." {
		return "file"
	}
	runes := []rune(name)
	if len(runes) > 255 {
		name = string(runes[:255])
	}
	return name
}

func attachmentItemFromRecord(record *core.Record) attachmentItem {
	return attachmentItem{
		ID:               record.Id,
		RecordID:         record.Id,
		DocumentType:     record.GetString("attachable_type"),
		DocumentID:       int64(record.GetFloat("attachable_id")),
		OriginalFilename: record.GetString("original_filename"),
		Description:      record.GetString("description"),
		MimeType:         record.GetString("mime_type"),
		SizeBytes:        record.GetInt64("size_bytes"),
		UploadedBy:       record.GetString("uploaded_by"),
		Created:          record.GetDateTime("created").String(),
	}
}

func attachmentResponseMIME(stored string) string {
	stored = strings.ToLower(strings.TrimSpace(stored))
	for _, allowed := range attachmentExtensionMIME {
		if stored == allowed {
			return stored
		}
	}
	return "application/octet-stream"
}

func attachmentValidationResponse(e *core.RequestEvent, err error) error {
	if validation, ok := err.(*attachmentValidationError); ok {
		return e.JSON(http.StatusUnprocessableEntity, map[string]any{
			"message": "The given data was invalid.",
			"errors":  map[string][]string{validation.Field: {validation.Message}},
		})
	}
	return attachmentParentError(e, err)
}

func attachmentParentError(e *core.RequestEvent, err error) error {
	if errors.Is(err, errAttachmentNotFound) {
		return e.NotFoundError("The requested attachment wasn't found.", nil)
	}
	return e.InternalServerError("Couldn't load attachments.", err)
}

func attachmentWriteError(e *core.RequestEvent, err error) error {
	if errors.Is(err, errAttachmentNotFound) {
		return e.NotFoundError("The requested attachment wasn't found.", nil)
	}
	return e.InternalServerError("Couldn't save the attachment.", err)
}

var errAttachmentNotFound = errors.New("attachment not found")
