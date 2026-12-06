package documents

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/filesystem"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/audit"
	"github.com/compdani/lineledger/internal/ledger"
)

// Extraction is the structured receipt/bill data read off the source file.
type Extraction struct {
	Vendor                 string           `json:"vendor,omitempty"`
	SubtotalCents          *int64           `json:"subtotal_cents,omitempty"`
	AmountCents            *int64           `json:"amount_cents,omitempty"`
	Currency               string           `json:"currency,omitempty"`
	Date                   string           `json:"date,omitempty"`
	Taxes                  []ExtractionTax  `json:"taxes,omitempty"`
	LineItems              []ExtractionLine `json:"line_items,omitempty"`
	SuggestedAccountID     *int64           `json:"suggested_account_id,omitempty"`
	SuggestedAccountReason string           `json:"suggested_account_reason,omitempty"`
}

// ExtractionTax is one tax line the OCR read off the document.
type ExtractionTax struct {
	Label       string `json:"label,omitempty"`
	RateBP      *int64 `json:"rate_bp,omitempty"`
	AmountCents *int64 `json:"amount_cents,omitempty"`
	TaxCodeID   *int64 `json:"tax_code_id,omitempty"`
}

// ExtractionLine is one purchased line the OCR read off the document.
type ExtractionLine struct {
	Description string `json:"description,omitempty"`
	AmountCents *int64 `json:"amount_cents,omitempty"`
}

// InboxItem is the transport projection of one staged document.
type InboxItem struct {
	ID                    int64       `json:"id"`
	RecordID              string      `json:"-"`
	CompanyID             string      `json:"-"`
	Source                string      `json:"source"`
	Status                string      `json:"status"`
	AttachmentID          string      `json:"-"`
	OriginalFilename      string      `json:"original_filename"`
	Mime                  string      `json:"mime"`
	SenderEmail           string      `json:"sender_email,omitempty"`
	Extracted             Extraction  `json:"extracted"`
	SuggestedContactID    *int64      `json:"suggested_contact_id,omitempty"`
	SuggestedContactName  string      `json:"suggested_contact_name,omitempty"`
	SuggestedDocumentType string      `json:"suggested_document_type,omitempty"`
	PromotedDocumentType  string      `json:"promoted_document_type,omitempty"`
	PromotedDocumentID    *int64      `json:"promoted_document_id,omitempty"`
	OCRError              string      `json:"ocr_error,omitempty"`
	CreatedByUser         string      `json:"-"`
	Created               string      `json:"created"`
	Updated               string      `json:"updated"`
	Attachment            *Attachment `json:"attachment,omitempty"`
}

// StageInput is one file staged from a manual upload or an inbound email.
type StageInput struct {
	AuditRequest audit.RequestDetails
	Source       string
	Filename     string
	Mime         string
	Data         []byte
	SenderEmail  string
	ActorUserID  string
}

// StagedItem is the persisted item with its attachment.
type StagedItem struct {
	Item       *InboxItem
	Attachment *Attachment
}

// Stage stores the file, creates the inbox item and attachment, and enqueues the
// durable OCR job in the same transaction.
func (s *Service) Stage(companyID string, input StageInput) (*StagedItem, error) {
	if strings.TrimSpace(companyID) == "" {
		return nil, access.ErrAccessDenied
	}

	var staged *StagedItem
	err := s.app.RunInTransaction(func(tx core.App) error {
		staged = nil
		var err error
		staged, err = s.StageInTx(tx, companyID, input)
		return err
	})
	if err != nil {
		return nil, err
	}
	return staged, nil
}

// StageInTx stages one file inside the caller's transaction, so inbound-mail
// replay receipts and every staged attachment commit together.
func (s *Service) StageInTx(tx core.App, companyID string, input StageInput) (*StagedItem, error) {
	if strings.TrimSpace(companyID) == "" {
		return nil, access.ErrAccessDenied
	}
	if input.Source != "upload" && input.Source != "email" {
		return nil, s.validation("source", "Choose a supported inbox source.")
	}
	filename := SanitizeFilename(input.Filename, "attachment")
	extension := strings.ToLower(extensionOf(filename))
	if !s.extensionAllowed(extension) {
		return nil, s.validation("uploads", "The file must be a file of type: "+
			strings.Join(s.config.AllowedExtensions, ", ")+".")
	}
	if len(input.Data) == 0 {
		return nil, s.validation("uploads", "The file could not be read.")
	}
	if int64(len(input.Data)) > s.config.MaxBytes {
		return nil, s.validation("uploads", fmt.Sprintf("The file may not be greater than %d kilobytes.", s.config.MaxBytes/1024))
	}
	mime, err := SniffMIME(extension, input.Data)
	if err != nil {
		return nil, s.validation("uploads", "The file's contents do not match its type. Upload a PDF, PNG, JPG, WEBP or GIF file.")
	}

	col, err := tx.FindCollectionByNameOrId(CollectionInboxItems)
	if err != nil {
		return nil, err
	}
	publicID, err := ledger.NextSequence(tx, InboxPublicIDScope)
	if err != nil {
		return nil, err
	}
	itemRec := core.NewRecord(col)
	itemRec.Set("company", companyID)
	itemRec.Set("public_id", publicID)
	itemRec.Set("source", input.Source)
	itemRec.Set("status", "pending")
	itemRec.Set("original_filename", filename)
	itemRec.Set("mime", mime)
	itemRec.Set("sender_email", strings.ToLower(strings.TrimSpace(input.SenderEmail)))
	itemRec.Set("created_by_user", input.ActorUserID)
	if err := tx.Save(itemRec); err != nil {
		return nil, err
	}

	attachmentRec, err := s.saveInboxAttachment(tx, companyID, publicID, filename, mime, input.Data, input.ActorUserID)
	if err != nil {
		return nil, err
	}
	itemRec.Set("attachment", attachmentRec.Id)
	if err := tx.Save(itemRec); err != nil {
		return nil, err
	}
	if err := EnqueueProcess(tx, companyID, itemRec.Id); err != nil {
		return nil, err
	}

	attachment := attachmentFromRecord(attachmentRec)
	staged := &StagedItem{Item: inboxItemFromRecord(tx, itemRec), Attachment: &attachment}
	if err := audit.Append(tx, audit.Event{
		CompanyID:       companyID,
		ActorCollection: "users",
		ActorID:         input.ActorUserID,
		RequestDetails:  input.AuditRequest,
		Action:          "inbox_item.staged",
		ResourceType:    "inbox_item",
		ResourceID:      itemRec.Id,
		OccurredAt:      s.now(),
		Payload: map[string]any{
			"public_id":         publicID,
			"source":            input.Source,
			"original_filename": filename,
			"mime_type":         mime,
			"size_bytes":        len(input.Data),
		},
	}); err != nil {
		return nil, err
	}
	return staged, nil
}

func (s *Service) saveInboxAttachment(tx core.App, companyID string, publicID int64, filename, mime string, data []byte, actorUserID string) (*core.Record, error) {
	col, err := tx.FindCollectionByNameOrId(CollectionAttachments)
	if err != nil {
		return nil, err
	}
	stored, err := filesystem.NewFileFromBytes(data, filename)
	if err != nil {
		return nil, err
	}
	rec := core.NewRecord(col)
	rec.Set("company", companyID)
	rec.Set("attachable_type", InboxMorph)
	rec.Set("attachable_id", publicID)
	rec.Set("disk", "local")
	rec.Set("file", stored)
	rec.Set("original_filename", filename)
	rec.Set("mime_type", mime)
	rec.Set("size_bytes", len(data))
	rec.Set("uploaded_by", actorUserID)
	if err := tx.Save(rec); err != nil {
		return nil, err
	}
	return rec, nil
}

func (s *Service) extensionAllowed(extension string) bool {
	for _, allowed := range s.config.AllowedExtensions {
		if strings.EqualFold(strings.TrimSpace(allowed), extension) {
			return true
		}
	}
	return false
}

// SanitizeFilename strips path components and control characters and caps the
// name at 255 runes, matching the Laravel attachment/inbound controllers.
func SanitizeFilename(name, fallback string) string {
	name = strings.ReplaceAll(name, "\\", "/")
	if index := strings.LastIndex(name, "/"); index >= 0 {
		name = name[index+1:]
	}
	name = strings.Map(func(r rune) rune {
		if r < 32 || r == 0x7F || unicode.IsControl(r) {
			return -1
		}
		return r
	}, name)
	name = strings.TrimSpace(name)
	if name == "" || name == "." || name == ".." {
		return fallback
	}
	runes := []rune(name)
	if len(runes) > 255 {
		name = string(runes[:255])
	}
	return name
}

func extensionOf(name string) string {
	if index := strings.LastIndex(name, "."); index >= 0 && index < len(name)-1 {
		return name[index+1:]
	}
	return ""
}

// SniffMIME rejects renamed markup/executables and returns the canonical type.
func SniffMIME(extension string, data []byte) (string, error) {
	trimmed := data
	if len(trimmed) >= 3 && trimmed[0] == 0xEF && trimmed[1] == 0xBB && trimmed[2] == 0xBF {
		trimmed = trimmed[3:]
	}
	for len(trimmed) > 0 && (trimmed[0] == ' ' || trimmed[0] == '\n' || trimmed[0] == '\r' || trimmed[0] == '\t') {
		trimmed = trimmed[1:]
	}
	if len(trimmed) == 0 {
		return "", errors.New("empty file")
	}
	// HTML/SVG/XML can execute script in the application origin.
	if trimmed[0] == '<' {
		return "", errors.New("markup file")
	}
	switch strings.ToLower(extension) {
	case "pdf":
		if !hasPrefix(data, []byte("%PDF-")) {
			return "", errors.New("not a PDF")
		}
		return "application/pdf", nil
	case "png":
		if !hasPrefix(data, []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1A, '\n'}) {
			return "", errors.New("not a PNG")
		}
		return "image/png", nil
	case "jpg", "jpeg":
		if len(data) < 3 || data[0] != 0xFF || data[1] != 0xD8 || data[2] != 0xFF {
			return "", errors.New("not a JPEG")
		}
		return "image/jpeg", nil
	case "gif":
		if !hasPrefix(data, []byte("GIF87a")) && !hasPrefix(data, []byte("GIF89a")) {
			return "", errors.New("not a GIF")
		}
		return "image/gif", nil
	case "webp":
		if len(data) < 12 || string(data[0:4]) != "RIFF" || string(data[8:12]) != "WEBP" {
			return "", errors.New("not a WebP")
		}
		return "image/webp", nil
	default:
		return "", errors.New("unsupported extension")
	}
}

func hasPrefix(data, prefix []byte) bool {
	if len(data) < len(prefix) {
		return false
	}
	for i := range prefix {
		if data[i] != prefix[i] {
			return false
		}
	}
	return true
}

func inboxItemFromRecord(app core.App, rec *core.Record) *InboxItem {
	if rec == nil {
		return nil
	}
	item := &InboxItem{
		ID:                    int64(rec.GetFloat("public_id")),
		RecordID:              rec.Id,
		CompanyID:             rec.GetString("company"),
		Source:                rec.GetString("source"),
		Status:                rec.GetString("status"),
		AttachmentID:          rec.GetString("attachment"),
		OriginalFilename:      rec.GetString("original_filename"),
		Mime:                  rec.GetString("mime"),
		SenderEmail:           rec.GetString("sender_email"),
		SuggestedDocumentType: rec.GetString("suggested_document_type"),
		PromotedDocumentType:  rec.GetString("promoted_document_type"),
		OCRError:              rec.GetString("ocr_error"),
		CreatedByUser:         rec.GetString("created_by_user"),
		Created:               rec.GetDateTime("created").String(),
		Updated:               rec.GetDateTime("updated").String(),
	}
	var extracted Extraction
	if err := rec.UnmarshalJSONField("extracted", &extracted); err == nil {
		item.Extracted = extracted
	}
	if contactID := rec.GetString("suggested_contact"); contactID != "" {
		if contact, err := app.FindRecordById("contacts", contactID); err == nil {
			publicID := int64(contact.GetFloat("public_id"))
			item.SuggestedContactID = &publicID
			item.SuggestedContactName = contact.GetString("display_name")
		}
	}
	if promotedID := rec.GetInt64("promoted_document_id"); promotedID > 0 {
		item.PromotedDocumentID = &promotedID
	}
	if attachmentID := rec.GetString("attachment"); attachmentID != "" {
		if attachment, err := app.FindRecordById(CollectionAttachments, attachmentID); err == nil {
			projection := attachmentFromRecord(attachment)
			item.Attachment = &projection
		}
	}
	return item
}

func attachmentFromRecord(rec *core.Record) Attachment {
	mime := strings.ToLower(strings.TrimSpace(rec.GetString("mime_type")))
	return Attachment{
		ID:               rec.Id,
		RecordID:         rec.Id,
		DocumentType:     rec.GetString("attachable_type"),
		DocumentID:       int64(rec.GetFloat("attachable_id")),
		OriginalFilename: rec.GetString("original_filename"),
		Description:      rec.GetString("description"),
		MimeType:         mime,
		SizeBytes:        rec.GetInt64("size_bytes"),
		UploadedBy:       rec.GetString("uploaded_by"),
		Created:          rec.GetDateTime("created").String(),
		IsImage:          strings.HasPrefix(mime, "image/") && inlineMIME(mime),
		InlineViewable:   inlineMIME(mime),
	}
}

// FindInboxItem loads one company-scoped, non-deleted item.
func (s *Service) FindInboxItem(companyID string, publicID int64) (*InboxItem, error) {
	rec, err := s.app.FindFirstRecordByFilter(
		CollectionInboxItems,
		"company = {:company} && public_id = {:id} && deleted_at = ''",
		dbx.Params{"company": companyID, "id": publicID},
	)
	if errors.Is(err, sql.ErrNoRows) || rec == nil {
		return nil, ErrInboxNotFound
	}
	if err != nil {
		return nil, err
	}
	return inboxItemFromRecord(s.app, rec), nil
}

// ListInboxItems mirrors the inbox index: every item except dismissed ones,
// newest first.
func (s *Service) ListInboxItems(tenant *access.AuthorizedTenant) ([]InboxItem, error) {
	records, err := s.app.FindRecordsByFilter(
		CollectionInboxItems,
		"company = {:company} && status != 'dismissed' && deleted_at = ''",
		"-created", 500, 0,
		dbx.Params{"company": tenant.Company.Id},
	)
	if err != nil {
		return nil, err
	}
	items := make([]InboxItem, 0, len(records))
	for _, rec := range records {
		items = append(items, *inboxItemFromRecord(s.app, rec))
	}
	return items, nil
}

// DismissInboxItem advances an item to dismissed.
func (s *Service) DismissInboxItem(tenant *access.AuthorizedTenant, publicID int64) (*InboxItem, error) {
	var updated *InboxItem
	err := s.app.RunInTransaction(func(tx core.App) error {
		rec, err := tx.FindFirstRecordByFilter(
			CollectionInboxItems,
			"company = {:company} && public_id = {:id} && deleted_at = ''",
			dbx.Params{"company": tenant.Company.Id, "id": publicID},
		)
		if errors.Is(err, sql.ErrNoRows) || rec == nil {
			return ErrInboxNotFound
		}
		if err != nil {
			return err
		}
		if rec.GetString("status") == "promoted" {
			return ErrAlreadyPromoted
		}
		rec.Set("status", "dismissed")
		if err := tx.Save(rec); err != nil {
			return err
		}
		updated = inboxItemFromRecord(tx, rec)
		return audit.Append(tx, audit.Event{
			RequestDetails:  tenant.Principal.AuditRequest,
			CompanyID:       tenant.Company.Id,
			ActorCollection: tenant.Principal.Collection,
			ActorID:         tenant.Principal.ActorID,
			Action:          "inbox_item.dismissed",
			ResourceType:    "inbox_item",
			ResourceID:      rec.Id,
			OccurredAt:      s.now(),
			Payload:         map[string]any{"public_id": publicID},
		})
	})
	if err != nil {
		return nil, err
	}
	return updated, nil
}

// PromotionResult reports the draft created (or the posted bank-matched expense).
type PromotionResult struct {
	DocumentType string                       `json:"document_type"`
	DocumentID   int64                        `json:"document_id"`
	Bill         *ledger.BillResult           `json:"bill,omitempty"`
	Expense      *ledger.ExpenseResult        `json:"expense,omitempty"`
	BankMatch    *ledger.InboxBankMatchResult `json:"bank_match,omitempty"`
	Replayed     bool                         `json:"replayed,omitempty"`
}

// PromotionLine is one reviewed line.
type PromotionLine struct {
	AccountID                 int64         `json:"account_id"`
	Description               string        `json:"description"`
	AmountCents               ledger.Cents  `json:"amount_cents"`
	TaxCodeID                 *int64        `json:"tax_code_id,omitempty"`
	SecondaryTaxCodeID        *int64        `json:"secondary_tax_code_id,omitempty"`
	TaxOverrideCents          *ledger.Cents `json:"tax_override_cents,omitempty"`
	SecondaryTaxOverrideCents *ledger.Cents `json:"secondary_tax_override_cents,omitempty"`
}

// PromotionInput is the review screen's submission.
type PromotionInput struct {
	DocumentType     string          `json:"document_type"`
	Vendor           string          `json:"vendor"`
	Date             string          `json:"date"`
	ContactID        *int64          `json:"contact_id"`
	ContactIDSet     bool            `json:"-"`
	PaymentAccountID *int64          `json:"payment_account_id"`
	BankLineID       *int64          `json:"bank_line_id"`
	Lines            []PromotionLine `json:"lines"`
}

// Promote creates the draft document(s) for a reviewed item. The item is claimed
// atomically first, the ledger write carries a stable idempotency key, and the
// source attachment is re-pointed at the created document in the same final
// transaction.
func (s *Service) Promote(ctx context.Context, tenant *access.AuthorizedTenant, publicID int64, input PromotionInput) (*PromotionResult, error) {
	if s.ledger == nil {
		return nil, errors.New("document promotion is unavailable")
	}
	item, err := s.FindInboxItem(tenant.Company.Id, publicID)
	if err != nil {
		return nil, err
	}
	documentType := strings.TrimSpace(input.DocumentType)
	if documentType == "" {
		documentType = strings.TrimSpace(item.SuggestedDocumentType)
	}
	if documentType == "" {
		documentType = DocumentTypeBill
	}
	if documentType != DocumentTypeBill && documentType != DocumentTypeExpense &&
		documentType != DocumentTypeReimbursement && documentType != DocumentTypeBank {
		return nil, s.validation("document_type", "Choose a supported document type.")
	}
	prepared, err := s.preparePromotion(tenant, item, documentType, input)
	if err != nil {
		return nil, err
	}

	// The claim, the ledger write, the attachment and the item commit together.
	// The write lock is held from the claim on, so a second reviewer waits and is
	// then refused, whichever document type each of them chose.
	var result *PromotionResult
	err = s.app.RunInTransaction(func(tx core.App) error {
		if err := claimInboxItem(tx, tenant.Company.Id, publicID); err != nil {
			return err
		}
		var err error
		if result, err = createPromotedDocument(ctx, s.ledger.WithApp(tx), tenant, documentType, prepared); err != nil {
			return err
		}
		return s.finalizePromotion(tx, tenant, item, documentType, result.DocumentID)
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

func createPromotedDocument(ctx context.Context, service *ledger.Service, tenant *access.AuthorizedTenant, documentType string, prepared *preparedPromotion) (*PromotionResult, error) {
	result := &PromotionResult{DocumentType: documentType}
	switch documentType {
	case DocumentTypeReimbursement:
		input := prepared.billInput
		input.BillType = "employee_reimbursement"
		bill, err := service.SaveInboxReimbursement(ctx, tenant.Principal, tenant.Company.Id, input)
		if err != nil {
			return nil, err
		}
		result.Bill, result.DocumentID = &bill, bill.ID
	case DocumentTypeExpense:
		expense, err := service.SaveInboxExpense(ctx, tenant.Principal, tenant.Company.Id, prepared.expenseInput)
		if err != nil {
			return nil, err
		}
		result.Expense, result.DocumentID = &expense, expense.ID
	case DocumentTypeBank:
		match, err := service.MatchInboxBankLine(ctx, tenant.Principal, tenant.Company.Id, prepared.bankInput)
		if err != nil {
			return nil, err
		}
		result.BankMatch, result.Expense, result.DocumentID = &match, &match.Expense, match.Expense.ID
	default:
		input := prepared.billInput
		input.BillType = "vendor"
		bill, err := service.SaveInboxBill(ctx, tenant.Principal, tenant.Company.Id, input)
		if err != nil {
			return nil, err
		}
		result.Bill, result.DocumentID = &bill, bill.ID
	}
	return result, nil
}

type preparedPromotion struct {
	billInput    ledger.BillInput
	expenseInput ledger.ExpenseInput
	bankInput    ledger.InboxBankMatchInput
}

func (s *Service) preparePromotion(tenant *access.AuthorizedTenant, item *InboxItem, documentType string, input PromotionInput) (*preparedPromotion, error) {
	companyID := tenant.Company.Id
	date := strings.TrimSpace(input.Date)
	if _, err := ledger.ParseDateOnly(item.Extracted.Date); date == "" && err == nil {
		date = item.Extracted.Date
	}
	if documentType != DocumentTypeBank && date == "" {
		date = string(ledger.CompanyToday(tenant.Company))
	}
	if date != "" {
		if _, err := ledger.ParseDateOnly(date); err != nil {
			return nil, s.validation("date", "The date is not a valid date.")
		}
	}

	defaultAccount := s.defaultExpenseAccount(tenant, item)
	lines := make([]PromotionLine, 0, max(1, len(input.Lines)))
	if len(input.Lines) == 0 {
		for _, extractedLine := range item.Extracted.LineItems {
			if extractedLine.AmountCents == nil || *extractedLine.AmountCents == 0 {
				continue
			}
			description := strings.TrimSpace(extractedLine.Description)
			if description == "" {
				description = item.Extracted.Vendor
			}
			lines = append(lines, PromotionLine{
				AccountID: int64Value(defaultAccount), Description: description,
				AmountCents: ledger.Cents(*extractedLine.AmountCents),
			})
		}
	}
	if len(lines) == 0 && len(input.Lines) == 0 {
		amount := int64(0)
		if item.Extracted.AmountCents != nil {
			amount = *item.Extracted.AmountCents
		}
		lines = append(lines, PromotionLine{
			AccountID: int64Value(defaultAccount), Description: item.Extracted.Vendor,
			AmountCents: ledger.Cents(amount),
		})
	}
	for index, line := range input.Lines {
		if line.AmountCents == 0 {
			continue
		}
		if line.AccountID <= 0 {
			line.AccountID = int64Value(defaultAccount)
		}
		if line.AccountID <= 0 {
			return nil, s.validation(fmt.Sprintf("lines.%d.account_id", index), "Choose an account for each line.")
		}
		line.Description = strings.TrimSpace(line.Description)
		if line.Description == "" && index == 0 {
			line.Description = item.Extracted.Vendor
		}
		lines = append(lines, line)
	}

	prepared := &preparedPromotion{}
	currency := strings.ToUpper(strings.TrimSpace(item.Extracted.Currency))

	switch documentType {
	case DocumentTypeBank:
		if input.BankLineID == nil || *input.BankLineID <= 0 {
			return nil, s.validation("bank_line_id", "Choose a bank transaction.")
		}
		lineRecord, err := s.app.FindFirstRecordByFilter("bank_statement_lines",
			"company = {:company} && public_id = {:id}",
			dbx.Params{"company": companyID, "id": *input.BankLineID})
		if errors.Is(err, sql.ErrNoRows) || lineRecord == nil {
			return nil, s.validation("bank_line_id", "Choose a valid bank transaction.")
		}
		if err != nil {
			return nil, err
		}
		if strings.TrimSpace(lineRecord.GetString("created_journal_entry")) != "" {
			return nil, fmt.Errorf("%w: that bank transaction has already been recorded", ledger.ErrDocumentConflict)
		}
		total := int64(0)
		for _, line := range lines {
			lineTotal, calcErr := s.promotionLineTotal(companyID, line)
			if calcErr != nil {
				return nil, calcErr
			}
			total += lineTotal
		}
		bankAmount := lineRecord.GetInt64("amount_cents")
		if bankAmount >= 0 {
			return nil, s.validation("bank_line_id", "Choose a payment, not a deposit.")
		}
		if total != absInt64(bankAmount) {
			return nil, s.validation("lines", fmt.Sprintf("The line total must equal the bank transaction amount (%s).", formatCents(absInt64(bankAmount))))
		}
		input.Date = strings.TrimSpace(lineRecord.GetString("txn_date"))
		payee := payeeName(input.Vendor, item)
		if payee == "" && input.ContactID == nil {
			payee = "Expense"
		}
		prepared.bankInput = ledger.InboxBankMatchInput{
			StatementLineID: *input.BankLineID,
			PayeeName:       payee,
			PayeeContactID:  input.ContactID,
			Lines:           expenseLines(lines),
		}
		return prepared, nil
	}

	contactID := input.ContactID
	if contactID == nil && !input.ContactIDSet {
		contactID = item.SuggestedContactID
	}
	if documentType == DocumentTypeBill || documentType == DocumentTypeReimbursement {
		if contactID == nil || *contactID <= 0 {
			message := "A vendor is required to create a bill from this document."
			if documentType == DocumentTypeReimbursement {
				message = "An employee is required to create a reimbursement from this document."
			}
			return nil, s.validation("contact_id", message)
		}
		contact, err := s.app.FindFirstRecordByFilter("contacts",
			"company = {:company} && public_id = {:id} && deleted_at = ''",
			dbx.Params{"company": companyID, "id": *contactID})
		if errors.Is(err, sql.ErrNoRows) || contact == nil {
			return nil, s.validation("contact_id", "Choose a valid contact.")
		}
		if err != nil {
			return nil, err
		}
		if documentType == DocumentTypeBill && !contact.GetBool("is_vendor") {
			return nil, s.validation("contact_id", "Choose a vendor contact.")
		}
		if documentType == DocumentTypeReimbursement && !contact.GetBool("is_employee") {
			return nil, s.validation("contact_id", "Choose an employee contact.")
		}
	}
	if documentType == DocumentTypeExpense {
		paymentID := int64Value(input.PaymentAccountID)
		if paymentID <= 0 {
			defaultPayment := s.defaultExpensePaymentAccount(companyID)
			if defaultPayment == nil {
				return nil, s.validation("payment_account_id", "A payment account is required to create an expense from this document.")
			}
			paymentID = *defaultPayment
		}
		account, err := s.app.FindFirstRecordByFilter("accounts",
			"company = {:company} && public_id = {:id} && deleted_at = ''",
			dbx.Params{"company": companyID, "id": paymentID})
		if errors.Is(err, sql.ErrNoRows) || account == nil {
			return nil, s.validation("payment_account_id", "Choose a valid account.")
		}
		if err != nil {
			return nil, err
		}
		if !account.GetBool("is_active") || !isExpensePaymentAccount(account) {
			return nil, s.validation("payment_account_id", "Choose a bank or credit-card account, or one switched on with Use to pay expenses.")
		}
		input.PaymentAccountID = &paymentID
	}

	billLines := make([]ledger.DocumentLineInput, 0, len(lines))
	for _, line := range lines {
		billLines = append(billLines, ledger.DocumentLineInput{
			AccountID:                 line.AccountID,
			Description:               line.Description,
			Quantity:                  "1",
			UnitPriceCents:            line.AmountCents,
			TaxCodeID:                 int64Value(line.TaxCodeID),
			SecondaryTaxCodeID:        int64Value(line.SecondaryTaxCodeID),
			TaxOverrideCents:          line.TaxOverrideCents,
			SecondaryTaxOverrideCents: line.SecondaryTaxOverrideCents,
		})
	}
	prepared.billInput = ledger.BillInput{
		ContactID:    int64Value(contactID),
		BillDate:     date,
		CurrencyCode: currency,
		Lines:        billLines,
	}
	expensePayee := payeeName(input.Vendor, item)
	if expensePayee == "" && contactID == nil {
		expensePayee = "Expense"
	}
	prepared.expenseInput = ledger.ExpenseInput{
		PaymentAccountID: int64Value(input.PaymentAccountID),
		ExpenseDate:      date,
		PayeeContactID:   contactID,
		PayeeName:        expensePayee,
		CurrencyCode:     currency,
		Lines:            expenseLines(lines),
	}
	return prepared, nil
}

func (s *Service) defaultExpenseAccount(tenant *access.AuthorizedTenant, item *InboxItem) *int64 {
	if item.Extracted.SuggestedAccountID != nil {
		if account, err := s.app.FindRecordById("accounts", s.accountRecordID(*item.Extracted.SuggestedAccountID)); err == nil &&
			account.GetString("company") == tenant.Company.Id && selectableItemAccount(account) {
			value := *item.Extracted.SuggestedAccountID
			return &value
		}
	}
	if suggestion := s.suggestAccount(tenant.Company.Id, item.SuggestedContactID, item.Extracted.Vendor); suggestion != nil && suggestion.accountID != nil {
		return suggestion.accountID
	}
	accounts, err := s.app.FindRecordsByFilter("accounts",
		"company = {:company} && is_active = true && type = 'expense' && deleted_at = ''",
		"code", 100, 0, dbx.Params{"company": tenant.Company.Id})
	if err != nil {
		return nil
	}
	for _, account := range accounts {
		if selectableItemAccount(account) {
			value := int64(account.GetFloat("public_id"))
			return &value
		}
	}
	return nil
}

func (s *Service) accountRecordID(publicID int64) string {
	rec, err := s.app.FindFirstRecordByFilter("accounts", "public_id = {:id}", dbx.Params{"id": publicID})
	if err != nil {
		return ""
	}
	return rec.Id
}

func (s *Service) defaultExpensePaymentAccount(companyID string) *int64 {
	accounts, err := s.app.FindRecordsByFilter("accounts",
		"company = {:company} && is_active = true && deleted_at = ''",
		"code", 200, 0, dbx.Params{"company": companyID})
	if err != nil {
		return nil
	}
	for _, account := range accounts {
		if isExpensePaymentAccount(account) {
			value := int64(account.GetFloat("public_id"))
			return &value
		}
	}
	return nil
}

func payeeName(vendor string, item *InboxItem) string {
	vendor = strings.TrimSpace(vendor)
	if vendor == "" {
		vendor = strings.TrimSpace(item.Extracted.Vendor)
	}
	return vendor
}

func expenseLines(lines []PromotionLine) []ledger.ExpenseLineInput {
	out := make([]ledger.ExpenseLineInput, 0, len(lines))
	for _, line := range lines {
		out = append(out, ledger.ExpenseLineInput{
			AccountID:                 line.AccountID,
			Description:               line.Description,
			AmountCents:               line.AmountCents,
			TaxCodeID:                 line.TaxCodeID,
			SecondaryTaxCodeID:        line.SecondaryTaxCodeID,
			TaxOverrideCents:          line.TaxOverrideCents,
			SecondaryTaxOverrideCents: line.SecondaryTaxOverrideCents,
		})
	}
	return out
}

func int64Value(value *int64) int64 {
	if value == nil {
		return 0
	}
	return *value
}

func (s *Service) promotionLineTotal(companyID string, line PromotionLine) (int64, error) {
	total := int64(line.AmountCents)
	for _, tax := range []struct {
		codeID   *int64
		override *ledger.Cents
	}{
		{line.TaxCodeID, line.TaxOverrideCents},
		{line.SecondaryTaxCodeID, line.SecondaryTaxOverrideCents},
	} {
		if tax.codeID == nil {
			continue
		}
		if tax.override != nil {
			total += int64(*tax.override)
			continue
		}
		code, err := s.app.FindFirstRecordByFilter("tax_codes",
			"company = {:company} && public_id = {:id}",
			dbx.Params{"company": companyID, "id": *tax.codeID})
		if err != nil {
			return 0, s.validation("lines", "Choose a valid tax code.")
		}
		amount, err := ledger.TaxForRatePercent(line.AmountCents, code.GetString("rate"))
		if err != nil {
			return 0, s.validation("lines", "The tax code rate is invalid.")
		}
		total += int64(amount)
	}
	return total, nil
}

func absInt64(value int64) int64 {
	if value < 0 {
		return -value
	}
	return value
}

func formatCents(cents int64) string {
	sign := ""
	if cents < 0 {
		sign = "-"
		cents = -cents
	}
	return fmt.Sprintf("%s%d.%02d", sign, cents/100, cents%100)
}

func isExpensePaymentAccount(account *core.Record) bool {
	if account == nil {
		return false
	}
	subtype := strings.TrimSpace(account.GetString("subtype"))
	if subtype == "bank" || subtype == "credit_card" {
		return true
	}
	if !account.GetBool("use_for_expenses") || account.GetBool("is_system") {
		return false
	}
	switch subtype {
	case "current_asset", "current_liability", "long_term_liability", "other_liability":
		return true
	default:
		return false
	}
}

// claimInboxItem takes the write lock and refuses an item already promoted.
func claimInboxItem(tx core.App, companyID string, publicID int64) error {
	result, err := tx.NonconcurrentDB().NewQuery(
		"UPDATE `inbox_items` SET `status` = 'processing' " +
			"WHERE `public_id` = {:id} AND `company` = {:company} AND `status` != 'promoted' AND `deleted_at` = ''").
		Bind(dbx.Params{"id": publicID, "company": companyID}).Execute()
	if err != nil {
		return err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return ErrAlreadyPromoted
	}
	return nil
}

func (s *Service) finalizePromotion(tx core.App, tenant *access.AuthorizedTenant, item *InboxItem, documentType string, documentID int64) error {
	rec, err := tx.FindRecordById(CollectionInboxItems, item.RecordID)
	if err != nil {
		return err
	}
	rec.Set("status", "promoted")
	rec.Set("promoted_document_type", documentType)
	rec.Set("promoted_document_id", documentID)
	if rec.GetString("suggested_document_type") == "" {
		rec.Set("suggested_document_type", documentType)
	}
	if err := tx.Save(rec); err != nil {
		return err
	}
	if attachmentID := rec.GetString("attachment"); attachmentID != "" {
		attachment, err := tx.FindRecordById(CollectionAttachments, attachmentID)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if attachment != nil {
			// Laravel's morph class is the model, not the review label: a
			// reimbursement is still a Bill and a bank match is an Expense.
			attachmentType := documentType
			switch documentType {
			case DocumentTypeReimbursement:
				attachmentType = "bill"
			case DocumentTypeBank:
				attachmentType = "expense"
			}
			attachment.Set("attachable_type", attachmentType)
			attachment.Set("attachable_id", documentID)
			if err := tx.Save(attachment); err != nil {
				return err
			}
		}
	}
	return audit.Append(tx, audit.Event{
		RequestDetails:  tenant.Principal.AuditRequest,
		CompanyID:       tenant.Company.Id,
		ActorCollection: tenant.Principal.Collection,
		ActorID:         tenant.Principal.ActorID,
		Action:          "inbox_item.promoted",
		ResourceType:    "inbox_item",
		ResourceID:      rec.Id,
		OccurredAt:      s.now(),
		Payload: map[string]any{
			"public_id":            item.ID,
			"promoted_type":        documentType,
			"promoted_document_id": documentID,
		},
	})
}

func jsonUnmarshal(data []byte, target any) error {
	return json.Unmarshal(data, target)
}
