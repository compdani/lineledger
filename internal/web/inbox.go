package web

import (
	"bytes"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"strconv"
	"strings"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/router"

	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/documents"
)

const (
	inboxBase        = APIPrefix + "/companies/{slug}/inbox"
	inboxMaxFiles    = 25
	inboxUploadBytes = 64 * 1024 * 1024
)

// RegisterInboxRoutes mounts the document inbox.
//
//	GET  /api/lineledger/companies/{slug}/inbox
//	POST /api/lineledger/companies/{slug}/inbox
//	GET  /api/lineledger/companies/{slug}/inbox/{id}
//	POST /api/lineledger/companies/{slug}/inbox/{id}/dismiss
//	POST /api/lineledger/companies/{slug}/inbox/{id}/promote
func RegisterInboxRoutes(r *router.Router[*core.RequestEvent], policy *access.Access, service *documents.Service) {
	r.GET(inboxBase, func(e *core.RequestEvent) error {
		return listInboxItems(e, policy, service)
	})
	r.POST(inboxBase, func(e *core.RequestEvent) error {
		return stageInboxItems(e, policy, service)
	})
	r.GET(inboxBase+"/{id}", func(e *core.RequestEvent) error {
		return inboxItemDetail(e, policy, service)
	})
	r.POST(inboxBase+"/{id}/dismiss", func(e *core.RequestEvent) error {
		return dismissInboxItem(e, policy, service)
	})
	r.POST(inboxBase+"/{id}/promote", func(e *core.RequestEvent) error {
		return promoteInboxItem(e, policy, service)
	})
}

func listInboxItems(e *core.RequestEvent, policy *access.Access, service *documents.Service) error {
	e.Response.Header().Set("Cache-Control", "no-store")
	tenant, err := authorizeStaffSection(e, policy, auth.SectionInbox)
	if err != nil {
		return err
	}
	items, err := service.ListInboxItems(tenant)
	if err != nil {
		return documentError(e, err)
	}
	return e.JSON(http.StatusOK, map[string]any{"items": items})
}

func stageInboxItems(e *core.RequestEvent, policy *access.Access, service *documents.Service) error {
	e.Response.Header().Set("Cache-Control", "no-store")
	tenant, err := authorizeStaffSection(e, policy, auth.SectionInbox)
	if err != nil {
		return err
	}
	uploads, err := readInboxUpload(e, service)
	if err != nil {
		return documentError(e, err)
	}
	items := make([]documents.InboxItem, 0, len(uploads))
	for _, upload := range uploads {
		upload.ActorUserID = tenant.Principal.ActorID
		staged, err := service.Stage(tenant.Company.Id, upload)
		if err != nil {
			return documentError(e, err)
		}
		items = append(items, *staged.Item)
	}
	return e.JSON(http.StatusCreated, map[string]any{"items": items})
}

func inboxItemDetail(e *core.RequestEvent, policy *access.Access, service *documents.Service) error {
	e.Response.Header().Set("Cache-Control", "no-store")
	tenant, err := authorizeStaffSection(e, policy, auth.SectionInbox)
	if err != nil {
		return err
	}
	publicID, err := pathPublicID(e, "id")
	if err != nil {
		return documentError(e, documents.ErrInboxNotFound)
	}
	detail, err := service.InboxDetail(tenant, publicID)
	if err != nil {
		return documentError(e, err)
	}
	return e.JSON(http.StatusOK, detail)
}

func dismissInboxItem(e *core.RequestEvent, policy *access.Access, service *documents.Service) error {
	e.Response.Header().Set("Cache-Control", "no-store")
	tenant, err := authorizeStaffSection(e, policy, auth.SectionInbox)
	if err != nil {
		return err
	}
	publicID, err := pathPublicID(e, "id")
	if err != nil {
		return documentError(e, documents.ErrInboxNotFound)
	}
	item, err := service.DismissInboxItem(tenant, publicID)
	if err != nil {
		return documentError(e, err)
	}
	return e.JSON(http.StatusOK, item)
}

func promoteInboxItem(e *core.RequestEvent, policy *access.Access, service *documents.Service) error {
	e.Response.Header().Set("Cache-Control", "no-store")
	tenant, err := authorizeStaffSection(e, policy, auth.SectionInbox)
	if err != nil {
		return err
	}
	publicID, err := pathPublicID(e, "id")
	if err != nil {
		return documentError(e, documents.ErrInboxNotFound)
	}
	input, err := decodePromotionInput(e)
	if err != nil {
		return err
	}
	result, err := service.Promote(e.Request.Context(), tenant, publicID, input)
	if err != nil {
		return documentError(e, err)
	}
	return e.JSON(http.StatusCreated, result)
}

func decodePromotionInput(e *core.RequestEvent) (documents.PromotionInput, error) {
	var input documents.PromotionInput
	raw, err := io.ReadAll(io.LimitReader(e.Request.Body, 1<<20))
	if err != nil {
		return input, e.BadRequestError("Submit one valid JSON payload.", nil)
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&input); err != nil || decoder.Decode(new(json.RawMessage)) != io.EOF {
		return input, e.BadRequestError("Submit one valid JSON payload.", nil)
	}
	fields := map[string]json.RawMessage{}
	if err := json.Unmarshal(raw, &fields); err == nil {
		_, input.ContactIDSet = fields["contact_id"]
	}
	return input, nil
}

func readInboxUpload(e *core.RequestEvent, service *documents.Service) ([]documents.StageInput, error) {
	config := service.Config()
	limit := int64(config.MaxBytes)*inboxMaxFiles + (1 << 20)
	if limit > inboxUploadBytes {
		limit = inboxUploadBytes
	}
	e.Request.Body = http.MaxBytesReader(e.Response, e.Request.Body, limit)
	if err := e.Request.ParseMultipartForm(16 << 20); err != nil {
		return nil, &documents.ValidationError{Field: "uploads", Message: "Choose a supported file up to " + kilobytes(config.MaxBytes) + "."}
	}
	headers := []*multipart.FileHeader{}
	form := e.Request.MultipartForm
	for _, field := range []string{"uploads", "uploads[]", "files", "files[]", "file"} {
		if len(form.File[field]) == 0 {
			continue
		}
		headers = append(headers, form.File[field]...)
	}
	if len(headers) == 0 {
		return nil, &documents.ValidationError{Field: "uploads", Message: "Choose at least one file to add to the inbox."}
	}
	if len(headers) > inboxMaxFiles {
		return nil, &documents.ValidationError{Field: "uploads", Message: "Add at most 25 files at a time."}
	}
	inputs := make([]documents.StageInput, 0, len(headers))
	for _, header := range headers {
		filename := documents.SanitizeFilename(header.Filename, "attachment")
		extension := ""
		if index := strings.LastIndex(filename, "."); index >= 0 {
			extension = strings.ToLower(filename[index+1:])
		}
		allowed := false
		for _, candidate := range config.AllowedExtensions {
			if strings.EqualFold(candidate, extension) {
				allowed = true
				break
			}
		}
		if !allowed {
			return nil, &documents.ValidationError{Field: "uploads", Message: "The file must be a file of type: " + strings.Join(config.AllowedExtensions, ", ") + "."}
		}
		file, err := header.Open()
		if err != nil {
			return nil, &documents.ValidationError{Field: "uploads", Message: "The file could not be read."}
		}
		data, readErr := io.ReadAll(io.LimitReader(file, config.MaxBytes+1))
		closeErr := file.Close()
		if readErr != nil || closeErr != nil {
			return nil, &documents.ValidationError{Field: "uploads", Message: "The file could not be read."}
		}
		if int64(len(data)) > config.MaxBytes {
			return nil, &documents.ValidationError{Field: "uploads", Message: "The file may not be greater than " + kilobytes(config.MaxBytes) + "."}
		}
		if _, err := documents.SniffMIME(extension, data); err != nil {
			return nil, &documents.ValidationError{Field: "uploads", Message: "The file's contents do not match its type. Upload a PDF, PNG, JPG, WEBP or GIF file."}
		}
		inputs = append(inputs, documents.StageInput{
			Source: "upload", Filename: filename, Data: data, AuditRequest: access.AuditRequestDetails(e),
		})
	}
	return inputs, nil
}

func kilobytes(bytes int64) string {
	return strconv.FormatInt(bytes/1024, 10) + " kilobytes"
}
