package documents

import (
	"database/sql"
	"errors"
	"strconv"
	"strings"
	"unicode/utf8"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/audit"
	"github.com/compdani/lineledger/internal/ledger"
)

// Folder is the transport projection of one document-repository folder.
type Folder struct {
	ID              int64    `json:"id"`
	RecordID        string   `json:"-"`
	CompanyID       string   `json:"-"`
	Name            string   `json:"name"`
	ParentID        *int64   `json:"parent_id"`
	ViewerMembers   []string `json:"viewer_members,omitempty"`
	CreatedByUser   string   `json:"-"`
	CreatedByMember string   `json:"-"`
	Shared          bool     `json:"shared"`
	ChildCount      int      `json:"child_count"`
	FileCount       int      `json:"file_count"`
	Created         string   `json:"created"`
	Updated         string   `json:"updated"`
}

// Attachment is the file projection shared by folder detail and the attachment
// index. The blob is never exposed here.
type Attachment struct {
	ID               string `json:"id"`
	RecordID         string `json:"record_id"`
	DocumentType     string `json:"document_type"`
	DocumentID       int64  `json:"document_id"`
	DocumentLabel    string `json:"document_label,omitempty"`
	OriginalFilename string `json:"original_filename"`
	Description      string `json:"description"`
	MimeType         string `json:"mime_type"`
	SizeBytes        int64  `json:"size_bytes"`
	UploadedBy       string `json:"uploaded_by,omitempty"`
	UploadedByName   string `json:"uploaded_by_name,omitempty"`
	Created          string `json:"created"`
	IsImage          bool   `json:"is_image"`
	InlineViewable   bool   `json:"inline_viewable"`
}

// MemberOption is one membership that can be granted view access.
type MemberOption struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// Breadcrumb is one ancestor of the open folder. An invisible ancestor keeps
// its id but its name is replaced so a restricted folder is not leaked.
type Breadcrumb struct {
	ID      int64  `json:"id"`
	Name    string `json:"name"`
	Visible bool   `json:"visible"`
}

// FolderView is the folder page payload.
type FolderView struct {
	Folder        Folder         `json:"folder"`
	CanManage     bool           `json:"can_manage"`
	Breadcrumb    []Breadcrumb   `json:"breadcrumb"`
	Subfolders    []Folder       `json:"subfolders"`
	Files         []Attachment   `json:"files"`
	MemberOptions []MemberOption `json:"member_options"`
}

// SaveFolderInput mirrors SaveDocumentFolder's data shape. SetParent and
// SetViewers distinguish an omitted field from an explicit null/empty list.
type SaveFolderInput struct {
	Name          string
	ParentID      *int64
	SetParent     bool
	ViewerMembers []string
	SetViewers    bool
}

func (s *Service) findFolder(app core.App, companyID string, publicID int64) (*Folder, error) {
	rec, err := app.FindFirstRecordByFilter(
		CollectionFolders,
		"company = {:company} && public_id = {:id} && deleted_at = ''",
		dbx.Params{"company": companyID, "id": publicID},
	)
	if errors.Is(err, sql.ErrNoRows) || rec == nil {
		return nil, ErrFolderNotFound
	}
	if err != nil {
		return nil, err
	}
	return folderFromRecord(app, rec), nil
}

func folderFromRecord(app core.App, rec *core.Record) *Folder {
	if rec == nil {
		return nil
	}
	folder := &Folder{
		ID:              int64(rec.GetFloat("public_id")),
		RecordID:        rec.Id,
		CompanyID:       rec.GetString("company"),
		Name:            rec.GetString("name"),
		CreatedByUser:   rec.GetString("created_by_user"),
		CreatedByMember: rec.GetString("created_by_member"),
		Created:         rec.GetDateTime("created").String(),
		Updated:         rec.GetDateTime("updated").String(),
	}
	var viewers []string
	if err := rec.UnmarshalJSONField("viewer_members", &viewers); err == nil {
		folder.ViewerMembers = cleanStringIDs(viewers)
	}
	folder.Shared = len(folder.ViewerMembers) > 0
	if parent := rec.GetString("parent_folder"); parent != "" {
		parentRec, err := app.FindRecordById(CollectionFolders, parent)
		if err == nil && parentRec.GetString("deleted_at") == "" {
			id := int64(parentRec.GetFloat("public_id"))
			folder.ParentID = &id
		}
	}
	return folder
}

func cleanStringIDs(ids []string) []string {
	out := make([]string, 0, len(ids))
	seen := map[string]bool{}
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, id)
	}
	return out
}

// ListRootFolders returns visible root folders ordered by name.
func (s *Service) ListRootFolders(tenant *access.AuthorizedTenant) ([]Folder, error) {
	records, err := s.app.FindRecordsByFilter(
		CollectionFolders,
		"company = {:company} && parent_folder = '' && deleted_at = ''",
		"name",
		500,
		0,
		dbx.Params{"company": tenant.Company.Id},
	)
	if err != nil {
		return nil, err
	}
	out := make([]Folder, 0, len(records))
	for _, rec := range records {
		folder := folderFromRecord(s.app, rec)
		if !folderVisible(tenant, folder) {
			continue
		}
		if err := s.folderCounts(s.app, folder); err != nil {
			return nil, err
		}
		out = append(out, *folder)
	}
	return out, nil
}

func (s *Service) folderCounts(app core.App, folder *Folder) error {
	children, err := app.CountRecords(CollectionFolders,
		dbx.HashExp{"company": folder.CompanyID, "parent_folder": folder.RecordID, "deleted_at": ""})
	if err != nil {
		return err
	}
	files, err := app.CountRecords(CollectionAttachments,
		dbx.HashExp{"company": folder.CompanyID, "attachable_type": FolderMorph, "attachable_id": folder.ID})
	if err != nil {
		return err
	}
	folder.ChildCount = int(children)
	folder.FileCount = int(files)
	return nil
}

// SaveFolder creates, renames, moves or re-shares a folder.
func (s *Service) SaveFolder(tenant *access.AuthorizedTenant, existing *Folder, input SaveFolderInput) (*Folder, error) {
	if tenant == nil || tenant.Principal == nil || tenant.Membership == nil || tenant.Company == nil {
		return nil, access.ErrAccessDenied
	}
	name := strings.TrimSpace(input.Name)
	if name == "" {
		return nil, s.validation("name", "A folder name is required.")
	}
	if utf8.RuneCountInString(name) > 255 {
		return nil, s.validation("name", "The folder name may not be greater than 255 characters.")
	}

	var saved *Folder
	err := s.app.RunInTransaction(func(tx core.App) error {
		saved = nil
		var rec *core.Record
		var err error
		if existing != nil {
			rec, err = tx.FindFirstRecordByFilter(
				CollectionFolders,
				"company = {:company} && public_id = {:id} && deleted_at = ''",
				dbx.Params{"company": tenant.Company.Id, "id": existing.ID},
			)
			if errors.Is(err, sql.ErrNoRows) || rec == nil {
				return ErrFolderNotFound
			}
			if err != nil {
				return err
			}
			loaded := folderFromRecord(tx, rec)
			if !folderManageable(tenant, loaded) {
				return ErrFolderForbidden
			}
		}

		parentID := ""
		if rec != nil {
			parentID = rec.GetString("parent_folder")
		}
		if input.SetParent {
			parentID, err = resolveFolderParent(tx, tenant.Company.Id, rec, input.ParentID)
			if err != nil {
				return err
			}
		}

		viewerIDs := cleanStringIDs(nil)
		if rec != nil {
			var current []string
			_ = rec.UnmarshalJSONField("viewer_members", &current)
			viewerIDs = cleanStringIDs(current)
		}
		if input.SetViewers {
			viewerIDs, err = s.sanitizeViewerIDs(tx, tenant.Company.Id, input.ViewerMembers)
			if err != nil {
				return err
			}
		}

		if rec == nil {
			col, err := tx.FindCollectionByNameOrId(CollectionFolders)
			if err != nil {
				return err
			}
			rec = core.NewRecord(col)
			rec.Set("company", tenant.Company.Id)
			publicID, err := ledger.NextSequence(tx, FolderPublicIDScope)
			if err != nil {
				return err
			}
			rec.Set("public_id", publicID)
			rec.Set("created_by_user", tenant.Principal.ActorID)
			rec.Set("created_by_member", tenant.Membership.Id)
		}
		rec.Set("name", name)
		rec.Set("parent_folder", parentID)
		rec.Set("viewer_members", viewerIDs)
		if err := tx.Save(rec); err != nil {
			return err
		}
		saved = folderFromRecord(tx, rec)
		return audit.Append(tx, audit.Event{
			RequestDetails:  tenant.Principal.AuditRequest,
			CompanyID:       tenant.Company.Id,
			ActorCollection: tenant.Principal.Collection,
			ActorID:         tenant.Principal.ActorID,
			Action:          "document_folder.saved",
			ResourceType:    "document_folder",
			ResourceID:      rec.Id,
			OccurredAt:      s.now(),
			Payload: map[string]any{
				"public_id":    saved.ID,
				"name":         saved.Name,
				"parent_id":    saved.ParentID,
				"viewer_count": len(saved.ViewerMembers),
			},
		})
	})
	if err != nil {
		return nil, err
	}
	return saved, nil
}

func resolveFolderParent(tx core.App, companyID string, rec *core.Record, requested *int64) (string, error) {
	if requested == nil || *requested <= 0 {
		return "", nil
	}
	parent, err := tx.FindFirstRecordByFilter(
		CollectionFolders,
		"company = {:company} && public_id = {:id} && deleted_at = ''",
		dbx.Params{"company": companyID, "id": *requested},
	)
	if errors.Is(err, sql.ErrNoRows) || parent == nil {
		// Laravel resolves an out-of-tenant parent to null rather than failing.
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if rec != nil && rec.Id != "" {
		cursor := parent
		for cursor != nil {
			if cursor.Id == rec.Id {
				return "", ErrFolderCycle
			}
			next := cursor.GetString("parent_folder")
			if next == "" {
				break
			}
			cursor, err = tx.FindRecordById(CollectionFolders, next)
			if err != nil {
				break
			}
		}
	}
	return parent.Id, nil
}

func (s *Service) sanitizeViewerIDs(tx core.App, companyID string, requested []string) ([]string, error) {
	ids := cleanStringIDs(requested)
	if len(ids) == 0 {
		return []string{}, nil
	}
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		member, err := tx.FindRecordById("company_members", id)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if member.GetString("company") == companyID && member.GetBool("active") && member.GetString("revoked_at") == "" {
			out = append(out, id)
		}
	}
	return out, nil
}

// FolderView loads the detail page, enforcing the folder view policy.
func (s *Service) FolderView(tenant *access.AuthorizedTenant, publicID int64) (*FolderView, error) {
	folder, err := s.findFolder(s.app, tenant.Company.Id, publicID)
	if err != nil {
		return nil, err
	}
	if !folderVisible(tenant, folder) {
		return nil, ErrFolderForbidden
	}
	if err := s.folderCounts(s.app, folder); err != nil {
		return nil, err
	}
	view := &FolderView{
		Folder:        *folder,
		CanManage:     folderManageable(tenant, folder),
		Breadcrumb:    []Breadcrumb{},
		Subfolders:    []Folder{},
		Files:         []Attachment{},
		MemberOptions: []MemberOption{},
	}
	view.Breadcrumb, err = s.breadcrumb(tenant, folder)
	if err != nil {
		return nil, err
	}

	children, err := s.app.FindRecordsByFilter(
		CollectionFolders,
		"company = {:company} && parent_folder = {:parent} && deleted_at = ''",
		"name", 500, 0,
		dbx.Params{"company": tenant.Company.Id, "parent": folder.RecordID},
	)
	if err != nil {
		return nil, err
	}
	for _, child := range children {
		childFolder := folderFromRecord(s.app, child)
		if !folderVisible(tenant, childFolder) {
			continue
		}
		if err := s.folderCounts(s.app, childFolder); err != nil {
			return nil, err
		}
		view.Subfolders = append(view.Subfolders, *childFolder)
	}

	files, err := s.app.FindRecordsByFilter(
		CollectionAttachments,
		"company = {:company} && attachable_type = {:type} && attachable_id = {:id}",
		"-created", 500, 0,
		dbx.Params{"company": tenant.Company.Id, "type": FolderMorph, "id": folder.ID},
	)
	if err != nil {
		return nil, err
	}
	view.Files, err = s.attachmentProjections(tenant.Company.Id, files)
	if err != nil {
		return nil, err
	}

	options, err := s.memberOptions(tenant.Company.Id, folder.CreatedByMember)
	if err != nil {
		return nil, err
	}
	view.MemberOptions = options
	return view, nil
}

func (s *Service) breadcrumb(tenant *access.AuthorizedTenant, folder *Folder) ([]Breadcrumb, error) {
	chain := []Breadcrumb{}
	rec, err := s.app.FindRecordById(CollectionFolders, folder.RecordID)
	if err != nil {
		return chain, nil
	}
	next := rec.GetString("parent_folder")
	for next != "" {
		parent, err := s.app.FindRecordById(CollectionFolders, next)
		if errors.Is(err, sql.ErrNoRows) || parent == nil || parent.GetString("deleted_at") != "" {
			break
		}
		if err != nil {
			return nil, err
		}
		parentFolder := folderFromRecord(s.app, parent)
		visible := folderVisible(tenant, parentFolder)
		crumb := Breadcrumb{ID: parentFolder.ID, Name: parentFolder.Name, Visible: visible}
		if !visible {
			crumb.Name = "Restricted"
		}
		chain = append([]Breadcrumb{crumb}, chain...)
		next = parent.GetString("parent_folder")
	}
	return chain, nil
}

func (s *Service) memberOptions(companyID, excludeMemberID string) ([]MemberOption, error) {
	records, err := s.app.FindRecordsByFilter(
		"company_members",
		"company = {:company} && active = true && revoked_at = ''",
		"", 500, 0,
		dbx.Params{"company": companyID},
	)
	if err != nil {
		return nil, err
	}
	out := make([]MemberOption, 0, len(records))
	for _, member := range records {
		if member.Id == excludeMemberID {
			continue
		}
		name := "Unknown member"
		if user, err := s.app.FindRecordById("users", member.GetString("user")); err == nil {
			if candidate := strings.TrimSpace(user.GetString("name")); candidate != "" {
				name = candidate
			} else if email := strings.TrimSpace(user.Email()); email != "" {
				name = email
			}
		}
		out = append(out, MemberOption{ID: member.Id, Name: name})
	}
	sortMemberOptions(out)
	return out, nil
}

func sortMemberOptions(options []MemberOption) {
	for i := 1; i < len(options); i++ {
		for j := i; j > 0 && strings.ToLower(options[j].Name) < strings.ToLower(options[j-1].Name); j-- {
			options[j], options[j-1] = options[j-1], options[j]
		}
	}
}

// DeleteFolder removes a folder and everything beneath it, purging every file.
func (s *Service) DeleteFolder(tenant *access.AuthorizedTenant, publicID int64) error {
	folder, err := s.AuthorizeFolderManage(tenant, publicID)
	if err != nil {
		return err
	}
	return s.app.RunInTransaction(func(tx core.App) error {
		return s.deleteFolderRecursive(tx, tenant, folder.RecordID, folder.ID)
	})
}

func (s *Service) deleteFolderRecursive(tx core.App, tenant *access.AuthorizedTenant, recordID string, publicID int64) error {
	children, err := tx.FindRecordsByFilter(
		CollectionFolders,
		"company = {:company} && parent_folder = {:parent} && deleted_at = ''",
		"", 500, 0,
		dbx.Params{"company": tenant.Company.Id, "parent": recordID},
	)
	if err != nil {
		return err
	}
	for _, child := range children {
		if err := s.deleteFolderRecursive(tx, tenant, child.Id, int64(child.GetFloat("public_id"))); err != nil {
			return err
		}
	}

	files, err := tx.FindRecordsByFilter(
		CollectionAttachments,
		"company = {:company} && attachable_type = {:type} && attachable_id = {:id}",
		"", 500, 0,
		dbx.Params{"company": tenant.Company.Id, "type": FolderMorph, "id": publicID},
	)
	if err != nil {
		return err
	}
	for _, file := range files {
		if err := tx.Delete(file); err != nil {
			return err
		}
	}

	rec, err := tx.FindRecordById(CollectionFolders, recordID)
	if err != nil {
		return err
	}
	rec.Set("deleted_at", s.now())
	if err := tx.Save(rec); err != nil {
		return err
	}
	return audit.Append(tx, audit.Event{
		RequestDetails:  tenant.Principal.AuditRequest,
		CompanyID:       tenant.Company.Id,
		ActorCollection: tenant.Principal.Collection,
		ActorID:         tenant.Principal.ActorID,
		Action:          "document_folder.deleted",
		ResourceType:    "document_folder",
		ResourceID:      recordID,
		OccurredAt:      s.now(),
		Payload:         map[string]any{"public_id": publicID, "file_count": len(files)},
	})
}

// AttachmentIndex lists non-folder attachments for the company, optionally
// filtered by filename. It mirrors Laravel's attachment index: every record's
// files plus staged inbox files, ordered newest first.
func (s *Service) AttachmentIndex(tenant *access.AuthorizedTenant, search string, limit, offset int) ([]Attachment, int64, error) {
	if limit <= 0 || limit > 100 {
		limit = 25
	}
	if offset < 0 {
		offset = 0
	}
	filter := "company = {:company} && attachable_type != {:folder}"
	countFilter := "company = {:company} AND attachable_type != {:folder}"
	params := dbx.Params{"company": tenant.Company.Id, "folder": FolderMorph}
	if term := strings.TrimSpace(search); term != "" {
		filter += " && original_filename ~ {:search}"
		countFilter += " AND original_filename LIKE {:search}"
		params["search"] = "%" + term + "%"
	}
	total, err := s.app.CountRecords(CollectionAttachments, dbx.NewExp(countFilter, params))
	if err != nil {
		return nil, 0, err
	}
	records, err := s.app.FindRecordsByFilter(CollectionAttachments, filter, "-created", limit, offset, params)
	if err != nil {
		return nil, 0, err
	}
	items, err := s.attachmentProjections(tenant.Company.Id, records)
	return items, total, err
}

// UpdateFolderFile renames a folder file and/or sets its description. The blob
// path never changes; only display metadata.
func (s *Service) UpdateFolderFile(tenant *access.AuthorizedTenant, folderPublicID int64, attachmentID, filename, description string) (*Attachment, error) {
	if _, authErr := s.AuthorizeFolderManage(tenant, folderPublicID); authErr != nil {
		return nil, authErr
	}
	name := SanitizeFilename(strings.TrimSpace(filename), "")
	if name == "" {
		return nil, s.validation("original_filename", "A file name is required.")
	}
	attachmentID = strings.TrimSpace(attachmentID)
	var updated *core.Record
	err := s.app.RunInTransaction(func(tx core.App) error {
		rec, err := tx.FindFirstRecordByFilter(CollectionAttachments,
			"company = {:company} && id = {:id} && attachable_type = {:type} && attachable_id = {:folder}",
			dbx.Params{"company": tenant.Company.Id, "id": attachmentID, "type": FolderMorph, "folder": folderPublicID})
		if errors.Is(err, sql.ErrNoRows) || rec == nil {
			return ErrAttachmentNotFound
		}
		if err != nil {
			return err
		}
		rec.Set("original_filename", name)
		rec.Set("description", normalizeDescription(description))
		if err := tx.Save(rec); err != nil {
			return err
		}
		updated = rec
		return nil
	})
	if err != nil {
		return nil, err
	}
	items, err := s.attachmentProjections(tenant.Company.Id, []*core.Record{updated})
	if err != nil || len(items) == 0 {
		return nil, err
	}
	return &items[0], nil
}

// UpdateAttachmentDescription mirrors AttachmentService::setDescription on the
// cross-transaction index. Company scope is enforced by the caller's tenant.
func (s *Service) UpdateAttachmentDescription(tenant *access.AuthorizedTenant, attachmentID, description string) (*Attachment, error) {
	attachmentID = strings.TrimSpace(attachmentID)
	if attachmentID == "" {
		return nil, ErrAttachmentNotFound
	}
	var updated *core.Record
	err := s.app.RunInTransaction(func(tx core.App) error {
		rec, err := tx.FindFirstRecordByFilter(CollectionAttachments,
			"company = {:company} && id = {:id}",
			dbx.Params{"company": tenant.Company.Id, "id": attachmentID})
		if errors.Is(err, sql.ErrNoRows) || rec == nil {
			return ErrAttachmentNotFound
		}
		if err != nil {
			return err
		}
		rec.Set("description", normalizeDescription(description))
		if err := tx.Save(rec); err != nil {
			return err
		}
		updated = rec
		return nil
	})
	if err != nil {
		return nil, err
	}
	items, err := s.attachmentProjections(tenant.Company.Id, []*core.Record{updated})
	if err != nil || len(items) == 0 {
		return nil, err
	}
	return &items[0], nil
}

// ErrAttachmentNotFound hides another company's attachment.
var ErrAttachmentNotFound = errors.New("attachment not found")

func normalizeDescription(description string) string {
	description = strings.TrimSpace(description)
	if description == "" {
		return ""
	}
	if utf8.RuneCountInString(description) > 500 {
		runes := []rune(description)
		description = string(runes[:500])
	}
	return description
}

func (s *Service) attachmentProjections(companyID string, records []*core.Record) ([]Attachment, error) {
	items := make([]Attachment, 0, len(records))
	for _, rec := range records {
		mime := strings.ToLower(strings.TrimSpace(rec.GetString("mime_type")))
		documentType := rec.GetString("attachable_type")
		documentID := int64(rec.GetFloat("attachable_id"))
		item := Attachment{
			ID:               rec.Id,
			RecordID:         rec.Id,
			DocumentType:     documentType,
			DocumentID:       documentID,
			DocumentLabel:    attachmentDocumentLabel(s.app, companyID, documentType, documentID),
			OriginalFilename: rec.GetString("original_filename"),
			Description:      rec.GetString("description"),
			MimeType:         mime,
			SizeBytes:        rec.GetInt64("size_bytes"),
			Created:          rec.GetDateTime("created").String(),
			IsImage:          strings.HasPrefix(mime, "image/") && inlineMIME(mime),
			InlineViewable:   inlineMIME(mime),
		}
		if uploader := rec.GetString("uploaded_by"); uploader != "" {
			item.UploadedBy = uploader
			if user, err := s.app.FindRecordById("users", uploader); err == nil {
				item.UploadedByName = user.GetString("name")
			}
		}
		items = append(items, item)
	}
	return items, nil
}

// attachmentDocumentLabel mirrors Laravel's attached-index source() labels:
// the invoice/bill/credit-memo/vendor-credit number or fixed-asset name, and
// the record's display name for other sources. A missing or deleted source
// falls back to the caller's "#public-id".
func attachmentDocumentLabel(app core.App, companyID, documentType string, documentID int64) string {
	collection, field := "", ""
	switch documentType {
	case "invoice":
		collection, field = "invoices", "invoice_no"
	case "bill":
		collection, field = "bills", "bill_no"
	case "credit_memo":
		collection, field = "credit_memos", "credit_memo_no"
	case "vendor_credit":
		collection, field = "vendor_credits", "vendor_credit_no"
	case "asset":
		collection, field = "assets", "name"
	case "contact":
		collection, field = "contacts", "display_name"
	default:
		return ""
	}
	record, err := app.FindFirstRecordByFilter(collection,
		"company = {:company} && public_id = {:id} && deleted_at = ''",
		dbx.Params{"company": companyID, "id": documentID})
	if err != nil || record == nil {
		return ""
	}
	label := strings.TrimSpace(record.GetString(field))
	if label == "" && documentType == "bill" {
		label = strings.TrimSpace(record.GetString("vendor_reference"))
	}
	return label
}

func inlineMIME(mime string) bool {
	switch mime {
	case "application/pdf", "image/png", "image/jpeg", "image/gif", "image/webp":
		return true
	default:
		return false
	}
}

// HumanSize matches Attachment::humanSize().
func HumanSize(bytes int64) string {
	switch {
	case bytes >= 1_048_576:
		return strconv.FormatFloat(float64(bytes)/1_048_576, 'f', 1, 64) + " MB"
	case bytes >= 1024:
		return strconv.FormatInt(bytes/1024, 10) + " KB"
	default:
		return strconv.FormatInt(bytes, 10) + " B"
	}
}
