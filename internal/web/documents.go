package web

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/router"

	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/documents"
	"github.com/compdani/lineledger/internal/ledger"
)

const documentsBase = APIPrefix + "/companies/{slug}/documents"

// RegisterDocumentRoutes mounts the document repository. Folders are private by
// default; owners/admins see every folder, and other members need the Documents
// section plus the creator or an explicit viewer grant.
//
//	GET    /api/lineledger/companies/{slug}/documents
//	POST   /api/lineledger/companies/{slug}/documents/folders
//	GET    /api/lineledger/companies/{slug}/documents/folders/{id}
//	PUT    /api/lineledger/companies/{slug}/documents/folders/{id}
//	DELETE /api/lineledger/companies/{slug}/documents/folders/{id}
//	GET    /api/lineledger/companies/{slug}/documents/attached
//	PUT    /api/lineledger/companies/{slug}/documents/attachments/{id}
func RegisterDocumentRoutes(r *router.Router[*core.RequestEvent], policy *access.Access, service *documents.Service) {
	r.GET(documentsBase, func(e *core.RequestEvent) error {
		return listDocumentFolders(e, policy, service)
	})
	r.POST(documentsBase+"/folders", func(e *core.RequestEvent) error {
		return createDocumentFolder(e, policy, service)
	})
	r.GET(documentsBase+"/folders/{id}", func(e *core.RequestEvent) error {
		return documentFolderDetail(e, policy, service)
	})
	r.PUT(documentsBase+"/folders/{id}", func(e *core.RequestEvent) error {
		return updateDocumentFolder(e, policy, service)
	})
	r.DELETE(documentsBase+"/folders/{id}", func(e *core.RequestEvent) error {
		return deleteDocumentFolder(e, policy, service)
	})
	r.GET(documentsBase+"/attached", func(e *core.RequestEvent) error {
		return attachedDocumentIndex(e, policy, service)
	})
	r.PUT(documentsBase+"/attachments/{id}", func(e *core.RequestEvent) error {
		return updateAttachmentDescription(e, policy, service)
	})
	r.PUT(documentsBase+"/folders/{id}/files/{attachmentId}", func(e *core.RequestEvent) error {
		return updateFolderFile(e, policy, service)
	})
}

type folderRequestBody struct {
	Name          string          `json:"name"`
	ParentID      json.RawMessage `json:"parent_id"`
	ViewerMembers json.RawMessage `json:"viewer_members"`
}

func listDocumentFolders(e *core.RequestEvent, policy *access.Access, service *documents.Service) error {
	e.Response.Header().Set("Cache-Control", "no-store")
	tenant, err := authorizeStaffSection(e, policy, auth.SectionDocuments)
	if err != nil {
		return err
	}
	folders, err := service.ListRootFolders(tenant)
	if err != nil {
		return documentError(e, err)
	}
	return e.JSON(http.StatusOK, map[string]any{"items": folders})
}

func createDocumentFolder(e *core.RequestEvent, policy *access.Access, service *documents.Service) error {
	e.Response.Header().Set("Cache-Control", "no-store")
	tenant, err := authorizeStaffSection(e, policy, auth.SectionDocuments)
	if err != nil {
		return err
	}
	input, err := folderSaveInput(e)
	if err != nil {
		return err
	}
	folder, err := service.SaveFolder(tenant, nil, input)
	if err != nil {
		return documentError(e, err)
	}
	return e.JSON(http.StatusCreated, folder)
}

func updateDocumentFolder(e *core.RequestEvent, policy *access.Access, service *documents.Service) error {
	e.Response.Header().Set("Cache-Control", "no-store")
	tenant, err := authorizeStaffSection(e, policy, auth.SectionDocuments)
	if err != nil {
		return err
	}
	publicID, err := pathPublicID(e, "id")
	if err != nil {
		return documentError(e, documents.ErrFolderNotFound)
	}
	existing, err := service.AuthorizeFolderRead(tenant, publicID)
	if err != nil {
		return documentError(e, err)
	}
	if _, err := service.AuthorizeFolderManage(tenant, publicID); err != nil {
		return documentError(e, err)
	}
	input, err := folderSaveInput(e)
	if err != nil {
		return err
	}
	folder, err := service.SaveFolder(tenant, existing, input)
	if err != nil {
		return documentError(e, err)
	}
	return e.JSON(http.StatusOK, folder)
}

func documentFolderDetail(e *core.RequestEvent, policy *access.Access, service *documents.Service) error {
	e.Response.Header().Set("Cache-Control", "no-store")
	tenant, err := authorizeStaffSection(e, policy, auth.SectionDocuments)
	if err != nil {
		return err
	}
	publicID, err := pathPublicID(e, "id")
	if err != nil {
		return documentError(e, documents.ErrFolderNotFound)
	}
	view, err := service.FolderView(tenant, publicID)
	if err != nil {
		return documentError(e, err)
	}
	return e.JSON(http.StatusOK, view)
}

func deleteDocumentFolder(e *core.RequestEvent, policy *access.Access, service *documents.Service) error {
	e.Response.Header().Set("Cache-Control", "no-store")
	tenant, err := authorizeStaffSection(e, policy, auth.SectionDocuments)
	if err != nil {
		return err
	}
	publicID, err := pathPublicID(e, "id")
	if err != nil {
		return documentError(e, documents.ErrFolderNotFound)
	}
	if err := service.DeleteFolder(tenant, publicID); err != nil {
		return documentError(e, err)
	}
	return e.NoContent(http.StatusNoContent)
}

func attachedDocumentIndex(e *core.RequestEvent, policy *access.Access, service *documents.Service) error {
	e.Response.Header().Set("Cache-Control", "no-store")
	tenant, err := authorizeStaffSection(e, policy, auth.SectionDocuments)
	if err != nil {
		return err
	}
	query := e.Request.URL.Query()
	search := strings.TrimSpace(query.Get("q"))
	page := intQuery(query.Get("page"), 1)
	perPage := intQuery(query.Get("per_page"), 25)
	if perPage <= 0 || perPage > 100 {
		perPage = 25
	}
	items, total, err := service.AttachmentIndex(tenant, search, perPage, (page-1)*perPage)
	if err != nil {
		return documentError(e, err)
	}
	return e.JSON(http.StatusOK, map[string]any{
		"items": items, "total": total, "page": page, "per_page": perPage,
	})
}

func updateAttachmentDescription(e *core.RequestEvent, policy *access.Access, service *documents.Service) error {
	e.Response.Header().Set("Cache-Control", "no-store")
	tenant, err := authorizeStaffSection(e, policy, auth.SectionDocuments)
	if err != nil {
		return err
	}
	var body struct {
		Description string `json:"description"`
	}
	if err := decodeStrictJSON(e, &body); err != nil {
		return err
	}
	item, err := service.UpdateAttachmentDescription(tenant, e.Request.PathValue("id"), body.Description)
	if err != nil {
		return documentError(e, err)
	}
	return e.JSON(http.StatusOK, item)
}

func updateFolderFile(e *core.RequestEvent, policy *access.Access, service *documents.Service) error {
	e.Response.Header().Set("Cache-Control", "no-store")
	tenant, err := authorizeStaffSection(e, policy, auth.SectionDocuments)
	if err != nil {
		return err
	}
	folderID, err := pathPublicID(e, "id")
	if err != nil {
		return documentError(e, documents.ErrFolderNotFound)
	}
	var body struct {
		Filename    string `json:"original_filename"`
		Description string `json:"description"`
	}
	if err := decodeStrictJSON(e, &body); err != nil {
		return err
	}
	item, err := service.UpdateFolderFile(tenant, folderID, e.Request.PathValue("attachmentId"), body.Filename, body.Description)
	if err != nil {
		return documentError(e, err)
	}
	return e.JSON(http.StatusOK, item)
}

func folderSaveInput(e *core.RequestEvent) (documents.SaveFolderInput, error) {
	var body folderRequestBody
	if err := decodeStrictJSON(e, &body); err != nil {
		return documents.SaveFolderInput{}, err
	}
	input := documents.SaveFolderInput{Name: body.Name}
	if len(body.ParentID) > 0 {
		input.SetParent = true
		if string(body.ParentID) != "null" {
			var value int64
			if err := json.Unmarshal(body.ParentID, &value); err != nil {
				return input, &documents.ValidationError{Field: "parent_id", Message: "Choose a valid parent folder."}
			}
			input.ParentID = &value
		}
	}
	if len(body.ViewerMembers) > 0 {
		input.SetViewers = true
		if string(body.ViewerMembers) != "null" {
			if err := json.Unmarshal(body.ViewerMembers, &input.ViewerMembers); err != nil {
				return input, &documents.ValidationError{Field: "viewer_members", Message: "Choose valid members."}
			}
		}
	}
	return input, nil
}

func authorizeStaffSection(e *core.RequestEvent, policy *access.Access, section auth.Section) (*access.AuthorizedTenant, error) {
	actor, err := policy.AuthenticateRequest(e.App, e)
	if err != nil {
		return nil, access.ToAPIError(e, err)
	}
	tenant, err := policy.AuthorizeCompanyBySlug(e.App, actor, e.Request.PathValue("slug"), access.CompanyAuthOptions{
		AllowedAudiences: []access.ActorKind{access.ActorStaff},
		AllSections:      []auth.Section{section},
	})
	if err != nil {
		return nil, access.ToAPIError(e, err)
	}
	return tenant, nil
}

func pathPublicID(e *core.RequestEvent, name string) (int64, error) {
	value, err := strconv.ParseInt(strings.TrimSpace(e.Request.PathValue(name)), 10, 64)
	if err != nil || value <= 0 {
		return 0, errors.New("invalid public id")
	}
	return value, nil
}

func intQuery(raw string, fallback int) int {
	value, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil {
		return fallback
	}
	return value
}

func documentError(e *core.RequestEvent, err error) error {
	var validation *documents.ValidationError
	if errors.As(err, &validation) {
		return e.JSON(http.StatusUnprocessableEntity, map[string]any{
			"message": "The given data was invalid.",
			"errors":  map[string][]string{validation.Field: {validation.Message}},
		})
	}
	switch {
	case errors.Is(err, documents.ErrFolderNotFound), errors.Is(err, documents.ErrInboxNotFound),
		errors.Is(err, documents.ErrAttachmentNotFound):
		return e.NotFoundError("The requested document wasn't found.", nil)
	case errors.Is(err, documents.ErrFolderForbidden):
		return e.ForbiddenError("You do not have access to this folder.", nil)
	case errors.Is(err, documents.ErrFolderCycle):
		return e.JSON(http.StatusUnprocessableEntity, map[string]any{
			"message": "A folder cannot be moved into itself.",
			"errors":  map[string][]string{"parent_id": {"A folder cannot be moved into itself."}},
		})
	case errors.Is(err, documents.ErrAlreadyPromoted):
		return e.JSON(http.StatusUnprocessableEntity, map[string]any{
			"message": "This inbox item has already been promoted.",
			"errors":  map[string][]string{"item": {"This inbox item has already been promoted."}},
		})
	case errors.Is(err, ledger.ErrV1IdempotencyClash):
		return e.JSON(http.StatusConflict, map[string]any{"message": "This inbox item was already promoted with different details."})
	case errors.Is(err, ledger.ErrDocumentConflict), errors.Is(err, ledger.ErrInvalidDocument),
		errors.Is(err, ledger.ErrPeriodLocked), errors.Is(err, ledger.ErrTaxPeriodFiled):
		return e.JSON(http.StatusUnprocessableEntity, map[string]any{
			"message": err.Error(),
			"errors":  map[string][]string{"document": {err.Error()}},
		})
	default:
		return access.ToAPIError(e, err)
	}
}
