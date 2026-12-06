// Package documents ports the Laravel document repository and document inbox:
// private folders and their attachments, staged receipt/bill items, OCR, review
// and promotion into draft bills, expenses, reimbursements or an expense matched
// to an imported bank line.
package documents

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/jobs"
	"github.com/compdani/lineledger/internal/ledger"
)

const (
	// CollectionFolders is the locked document-repository folder collection.
	CollectionFolders = "document_folders"
	// CollectionInboxItems is the locked staged-document inbox collection.
	CollectionInboxItems = "inbox_items"
	// CollectionInboundReceipts stores one replay-protection receipt per signed
	// inbound webhook.
	CollectionInboundReceipts = "ll_inbound_email_receipts"

	// CollectionAttachments is the shared polymorphic attachment table.
	CollectionAttachments = "attachments"

	// ProcessInboxKind is the durable job kind for Laravel's ProcessInboxItem.
	ProcessInboxKind = "inbox.process_item"

	// Public-id sequence scopes.
	FolderPublicIDScope = "document_folders.public_id"
	InboxPublicIDScope  = "inbox_items.public_id"

	// FolderMorph and InboxMorph are the attachable_type values used in the
	// shared attachments table.
	FolderMorph = "document_folder"
	InboxMorph  = "inbox_item"

	// Document types a reviewed inbox item can become.
	DocumentTypeBill          = "bill"
	DocumentTypeExpense       = "expense"
	DocumentTypeReimbursement = "reimbursement"
	DocumentTypeBank          = "bank"

	defaultInboxMaxBytes   = 10 * 1024 * 1024
	defaultInboundMaxBytes = 64 * 1024 * 1024
	defaultMaxAttachments  = 25
)

var (
	// ErrFolderNotFound hides another company's or a deleted folder.
	ErrFolderNotFound = errors.New("document folder not found")
	// ErrFolderForbidden means the member may not manage the folder.
	ErrFolderForbidden = errors.New("document folder is not manageable")
	// ErrFolderCycle refuses moving a folder into itself or a descendant.
	ErrFolderCycle = errors.New("a folder cannot be moved into itself")
	// ErrInboxNotFound hides another company's or a deleted inbox item.
	ErrInboxNotFound = errors.New("inbox item not found")
	// ErrAlreadyPromoted is Laravel's duplicate-promotion refusal.
	ErrAlreadyPromoted = errors.New("this inbox item has already been promoted")
	// ErrValidation carries a field-level 422.
	ErrValidation = errors.New("validation failed")
)

// ValidationError is a Laravel-style field error.
type ValidationError struct {
	Field   string
	Message string
}

func (e *ValidationError) Error() string { return e.Message }
func (e *ValidationError) Unwrap() error { return ErrValidation }

// Config holds the inbox/OCR/inbound-mail settings read from the environment
// with Laravel's defaults.
type Config struct {
	AllowedExtensions  []string
	MaxBytes           int64
	InboundEnabled     bool
	InboundDomain      string
	InboundSecret      string
	InboundMaxBytes    int64
	InboundAttachments int
	InboundPerMinute   int
	OCR                OCRConfig
}

// OCRConfig is the doubly opt-in receipt reader. It is off unless the operator
// switch, a non-null driver and an API key are all present.
type OCRConfig struct {
	Enabled bool
	Driver  string
	APIKey  string
	BaseURL string
	Model   string
	Timeout time.Duration
}

// Available reports whether the operator half of the OCR gate is open.
func (c OCRConfig) Available() bool {
	return c.Enabled && c.Driver != "null" && strings.TrimSpace(c.APIKey) != ""
}

// ConfigFromEnv reads Laravel's INBOX_* / INBOUND_* / ANTHROPIC_* variables.
func ConfigFromEnv() Config {
	maxKB := envInt("INBOX_MAX_KILOBYTES", 10*1024)
	timeout := envInt("INBOX_OCR_TIMEOUT", 60)
	return Config{
		AllowedExtensions:  []string{"pdf", "png", "jpg", "jpeg", "webp", "gif"},
		MaxBytes:           int64(maxKB) * 1024,
		InboundEnabled:     envBool("INBOUND_EMAIL_ENABLED"),
		InboundDomain:      strings.TrimSpace(os.Getenv("INBOUND_DOMAIN")),
		InboundSecret:      strings.TrimSpace(os.Getenv("INBOUND_EMAIL_SIGNING_SECRET")),
		InboundMaxBytes:    defaultInboundMaxBytes,
		InboundAttachments: defaultMaxAttachments,
		InboundPerMinute:   60,
		OCR: OCRConfig{
			Enabled: envBool("INBOX_OCR_ENABLED"),
			Driver:  envString("INBOX_OCR_DRIVER", "http"),
			APIKey:  strings.TrimSpace(os.Getenv("ANTHROPIC_API_KEY")),
			BaseURL: strings.TrimRight(envString("ANTHROPIC_BASE_URL", "https://api.anthropic.com"), "/"),
			Model:   envString("INBOX_OCR_MODEL", "claude-sonnet-4-6"),
			Timeout: time.Duration(timeout) * time.Second,
		},
	}
}

func envString(name, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(name)); value != "" {
		return value
	}
	return fallback
}

func envInt(name string, fallback int) int {
	if value, err := strconv.Atoi(strings.TrimSpace(os.Getenv(name))); err == nil && value > 0 {
		return value
	}
	return fallback
}

func envBool(name string) bool {
	value := strings.ToLower(strings.TrimSpace(os.Getenv(name)))
	return value == "1" || value == "true" || value == "yes" || value == "on"
}

// Service implements the document repository and inbox. It never trusts a
// browser-supplied path or MIME: files are sniffed, stored through PocketBase's
// protected file field, and served only from the authorized download routes.
type Service struct {
	app      core.App
	policy   *access.Access
	ledger   *ledger.Service
	config   Config
	ocr      receiptClient
	classify transactionClassifier
	http     *http.Client
	now      func() time.Time
}

// New builds the documents service. A nil ledger service is allowed for folder
// only callers, but every promotion path then fails closed.
func New(app core.App, policy *access.Access, ledgerService *ledger.Service, config Config) *Service {
	if config.MaxBytes <= 0 {
		config.MaxBytes = defaultInboxMaxBytes
	}
	if len(config.AllowedExtensions) == 0 {
		config.AllowedExtensions = []string{"pdf", "png", "jpg", "jpeg", "webp", "gif"}
	}
	if config.InboundMaxBytes <= 0 {
		config.InboundMaxBytes = defaultInboundMaxBytes
	}
	if config.InboundAttachments <= 0 {
		config.InboundAttachments = defaultMaxAttachments
	}
	if config.InboundPerMinute <= 0 {
		config.InboundPerMinute = 60
	}
	if config.OCR.Timeout <= 0 {
		config.OCR.Timeout = 60 * time.Second
	}
	service := &Service{
		app: app, policy: policy, ledger: ledgerService, config: config,
		http: &http.Client{Timeout: config.OCR.Timeout},
		now:  func() time.Time { return time.Now().UTC() },
	}
	if config.OCR.Available() {
		service.ocr = &claudeReceiptClient{
			apiKey: config.OCR.APIKey, baseURL: config.OCR.BaseURL,
			model: config.OCR.Model, http: service.http,
		}
		service.classify = &claudeClassifier{
			apiKey: config.OCR.APIKey, baseURL: config.OCR.BaseURL,
			model: config.OCR.Model, http: service.http,
		}
	}
	return service
}

// Config returns the active configuration.
func (s *Service) Config() Config { return s.config }

// OperatorOCRAvailable reports whether the server half of the OCR gate is open.
func (s *Service) OperatorOCRAvailable() bool { return s.ocr != nil }

// OCRTimeout exposes the configured extraction bound.
func (s *Service) OCRTimeout() time.Duration { return s.config.OCR.Timeout }

// InboundEnabled reports whether the operator allows inbound-mail ingest at all.
func (s *Service) InboundEnabled() bool { return s.config.InboundEnabled }

// InboundDomain returns the parent domain minted into forwarding addresses.
func (s *Service) InboundDomain() string { return s.config.InboundDomain }

// InboundSecret returns the webhook signing secret (never sent to a browser).
func (s *Service) InboundSecret() string { return s.config.InboundSecret }

// AuthorizeFolderRead rechecks the live membership and returns the folder when
// the member may view it and download its files.
func (s *Service) AuthorizeFolderRead(tenant *access.AuthorizedTenant, publicID int64) (*Folder, error) {
	folder, err := s.findFolder(s.app, tenant.Company.Id, publicID)
	if err != nil {
		return nil, err
	}
	if !folderVisible(tenant, folder) {
		return nil, ErrFolderNotFound
	}
	return folder, nil
}

// AuthorizeFolderManage is the mutation gate (owner/admin or creator).
func (s *Service) AuthorizeFolderManage(tenant *access.AuthorizedTenant, publicID int64) (*Folder, error) {
	folder, err := s.findFolder(s.app, tenant.Company.Id, publicID)
	if err != nil {
		return nil, err
	}
	if !folderManageable(tenant, folder) {
		return nil, ErrFolderForbidden
	}
	return folder, nil
}

func folderVisible(tenant *access.AuthorizedTenant, folder *Folder) bool {
	if tenant == nil || tenant.Membership == nil || folder == nil {
		return false
	}
	role := auth.CompanyRole(tenant.Membership.GetString("role"))
	if role == auth.RoleOwner || role == auth.RoleAdmin {
		return true
	}
	if !membershipHasSection(tenant.Membership, auth.SectionDocuments) {
		return false
	}
	if folder.CreatedByMember != "" && folder.CreatedByMember == tenant.Membership.Id {
		return true
	}
	for _, id := range folder.ViewerMembers {
		if id == tenant.Membership.Id {
			return true
		}
	}
	return false
}

func folderManageable(tenant *access.AuthorizedTenant, folder *Folder) bool {
	if tenant == nil || tenant.Membership == nil || folder == nil {
		return false
	}
	role := auth.CompanyRole(tenant.Membership.GetString("role"))
	if role == auth.RoleOwner || role == auth.RoleAdmin {
		return true
	}
	return folder.CreatedByMember != "" && folder.CreatedByMember == tenant.Membership.Id
}

func membershipHasSection(membership *core.Record, section auth.Section) bool {
	if membership == nil {
		return false
	}
	role := auth.CompanyRole(membership.GetString("role"))
	effective := auth.EffectiveSections(role, membership.GetStringSlice("sections"))
	for _, granted := range effective {
		if granted == section {
			return true
		}
	}
	return false
}

// EnqueueProcess stores one durable OCR intent for an inbox item. Call within the
// item's transaction so a crash cannot leave an item without its reader.
func EnqueueProcess(app core.App, companyID, itemRecordID string) error {
	_, err := jobs.Enqueue(app, jobs.Job, jobs.Intent{
		CompanyID:   companyID,
		Kind:        ProcessInboxKind,
		DedupeKey:   ProcessInboxKind + ":" + itemRecordID,
		Payload:     map[string]string{"item": itemRecordID},
		MaxAttempts: 1,
	})
	return err
}

// ProcessPayload runs the job payload for one inbox item. It is exported so the
// durable worker and tests share the exact production path.
func (s *Service) ProcessPayload(ctx context.Context, payload []byte) error {
	var body struct {
		Item string `json:"item"`
	}
	if err := jsonUnmarshal(payload, &body); err != nil || strings.TrimSpace(body.Item) == "" {
		return fmt.Errorf("inbox process payload is invalid")
	}
	itemID := strings.TrimSpace(body.Item)
	if err := s.RunProcessInboxItem(ctx, itemID); err != nil {
		// Laravel's failed() callback leaves the item visible as Failed. The
		// durable job still records its own failure.
		_ = s.markInboxFailed(itemID, err.Error())
		return err
	}
	return nil
}

func (s *Service) processHandler(ctx context.Context, lease *jobs.Lease) error {
	return s.ProcessPayload(ctx, lease.Work().Payload)
}

// RegisterJob returns the durable worker descriptor for the inbox processor.
func (s *Service) RegisterJob() jobs.Handler {
	return jobs.Handler{Queue: jobs.Job, Kind: ProcessInboxKind, Run: s.processHandler}
}

// CompanyOcrEnabled mirrors Company::inboxOcrEnabled().
func CompanyOcrEnabled(company *core.Record) bool {
	if company == nil || company.Collection() == nil || company.Collection().Fields.GetByName("settings") == nil {
		return false
	}
	settings := map[string]any{}
	if err := company.UnmarshalJSONField("settings", &settings); err != nil {
		return false
	}
	inbox, ok := settings["inbox"].(map[string]any)
	if !ok {
		return false
	}
	enabled, _ := inbox["ocr_enabled"].(bool)
	return enabled
}

func (s *Service) validation(field, message string) error {
	return &ValidationError{Field: field, Message: message}
}
