package ledger

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/filesystem"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/audit"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/bankstatement"
)

const (
	// Locked PocketBase collections for staged bank statement imports and reusable
	// CSV column mapping profiles. The original upload is retained in the
	// protected bank_statement_imports.file field so remapping and audits use
	// the exact bytes; PocketBase never serves that field publicly.
	CollectionBankImportProfiles   = "bank_import_profiles"
	CollectionBankStatementImports = "bank_statement_imports"
	CollectionBankStatementLines   = "bank_statement_lines"

	// Global public ID sequence scopes for bank statement import collections.
	SequenceScopePublicBankImportProfiles   = "bank_import_profiles.public_id"
	SequenceScopePublicBankStatementImports = "bank_statement_imports.public_id"
	SequenceScopePublicBankStatementLines   = "bank_statement_lines.public_id"

	// BankStatementImportStatus values mirroring App\Enums\BankStatementImportStatus.
	BankStatementImportStatusUploaded     = "uploaded"
	BankStatementImportStatusParsing      = "parsing"
	BankStatementImportStatusNeedsMapping = "needs_mapping"
	BankStatementImportStatusParsed       = "parsed"
	BankStatementImportStatusMatching     = "matching"
	BankStatementImportStatusReady        = "ready"
	BankStatementImportStatusCommitted    = "committed"
	BankStatementImportStatusFailed       = "failed"

	// StatementLineMatchStatus values mirroring App\Enums\StatementLineMatchStatus.
	StatementLineMatchStatusUnmatched = "unmatched"
	StatementLineMatchStatusSuggested = "suggested"
	StatementLineMatchStatusMatched   = "matched"
	StatementLineMatchStatusCreated   = "created"
	StatementLineMatchStatusIgnored   = "ignored"
	StatementLineMatchStatusDuplicate = "duplicate"

	// StatementSuggestionSource values mirroring App\Enums\StatementSuggestionSource.
	StatementSuggestionSourceRule           = "rule"
	StatementSuggestionSourceHistory        = "history"
	StatementSuggestionSourceOpenBill       = "open_bill"
	StatementSuggestionSourceContactDefault = "contact_default"
	StatementSuggestionSourceAI             = "ai"
	StatementSuggestionSourceUser           = "user"

	// Mapping resolution sources recorded in parse_meta and preview results.
	BankStatementMappingSourceNone     = "none"
	BankStatementMappingSourceExplicit = "explicit"
	BankStatementMappingSourceProfile  = "profile"
	BankStatementMappingSourceDetected = "detected"
	BankStatementMappingSourceMissing  = "missing"

	// Duplicate match reason matching Laravel StatementMatcher::match().
	bankStatementDuplicateReason = "Already imported in a previous statement."

	// Idempotency operation names scoped in ll_command_results.
	opBankImportProfileCreate         = "bank_import_profile.create"
	opBankStatementImportPreview      = "bank_statement_import.preview"
	opBankStatementImportApplyMapping = "bank_statement_import.apply_mapping"

	// Audit resource types and actions.
	auditResourceBankImportProfile     = "bank_import_profile"
	auditResourceBankStatementImport   = "bank_statement_import"
	auditActionBankImportProfileCreate = "bank_import_profile.created"
	auditActionBankImportProfileDelete = "bank_import_profile.deleted"
	auditActionBankStatementStaged     = "bank_statement_import.staged"
	auditActionBankStatementRemapped   = "bank_statement_import.remapped"

	// Bounds for persisted text and diagnostic slices.
	bankStatementMaxNameRunes         = 255
	bankStatementMaxHeaderSigRunes    = 64
	bankStatementMaxShortFieldRunes   = 255
	bankStatementMaxDiagnosticsStored = 200
	bankStatementMaxLineRawBytes      = 240 << 10
)

var (
	// ErrBankStatementImportNotFound is returned when a staged bank statement
	// import does not exist in the caller's company.
	ErrBankStatementImportNotFound = errors.New("bank statement import not found")

	// ErrBankImportProfileNotFound is returned when a bank import profile does
	// not exist in the caller's company.
	ErrBankImportProfileNotFound = errors.New("bank import profile not found")

	// ErrBankStatementImportConflict is returned when an operation conflicts with
	// an import's current lifecycle state, source digest, or concurrent profile state.
	ErrBankStatementImportConflict = errors.New("bank statement import conflict")

	// ErrInvalidBankStatementImport is returned when bank statement import or
	// profile inputs fail domain validation.
	ErrInvalidBankStatementImport = errors.New("invalid bank statement import")

	bankStatementImportReadAuthOptions = access.CompanyAuthOptions{
		AllowedAudiences: []access.ActorKind{
			access.ActorStaff,
			access.ActorAPIKey,
			access.ActorIntegration,
			access.ActorWorker,
		},
		AllSections:    []auth.Section{auth.SectionBanking},
		RequiredScopes: []string{"banking:read"},
	}

	bankStatementImportWriteAuthOptions = access.CompanyAuthOptions{
		AllowedAudiences: []access.ActorKind{
			access.ActorStaff,
			access.ActorAPIKey,
			access.ActorIntegration,
			access.ActorWorker,
		},
		AllSections:    []auth.Section{auth.SectionBanking},
		RequiredScopes: []string{"banking:write"},
	}
)

// BankImportProfileInput creates a reusable column mapping profile for a
// tabular bank statement format (CSV/XLSX). AccountID == 0 creates a
// company-wide profile reusable across any bank/credit-card account in the
// tenant; AccountID > 0 scopes the profile to that single bank/credit-card account.
type BankImportProfileInput struct {
	AccountID       int64                       `json:"account_id,omitempty"`
	Name            string                      `json:"name"`
	SourceFormat    bankstatement.Format        `json:"source_format"`
	Mapping         bankstatement.ColumnMapping `json:"mapping"`
	HeaderSignature string                      `json:"header_signature,omitempty"`
	Headers         []string                    `json:"headers,omitempty"`
	IdempotencyKey  string                      `json:"idempotency_key,omitempty"`
}

// BankImportProfileResult is the transport-agnostic projection of one saved
// bank_import_profiles record.
type BankImportProfileResult struct {
	ID              int64                       `json:"id"`
	RecordID        string                      `json:"-"`
	AccountID       *int64                      `json:"account_id"`
	Name            string                      `json:"name"`
	SourceFormat    bankstatement.Format        `json:"source_format"`
	Mapping         bankstatement.ColumnMapping `json:"mapping"`
	HeaderSignature string                      `json:"header_signature,omitempty"`
	UsageCount      int64                       `json:"usage_count"`
	LastUsedAt      string                      `json:"last_used_at,omitempty"`
	CreatedByUser   string                      `json:"created_by_user,omitempty"`
	Replayed        bool                        `json:"replayed,omitempty"`
}

// BankStatementImportPreviewInput stages one bank statement file for preview
// without posting any journal entries or changing account balances.
//
// Callers supply bounded statement bytes via Content or Data. The original
// bytes are stored on the staged import's protected file field.
type BankStatementImportPreviewInput struct {
	AccountID          int64                        `json:"account_id"`
	OriginalFilename   string                       `json:"original_filename"`
	SourceFormat       bankstatement.Format         `json:"source_format,omitempty"`
	Content            io.Reader                    `json:"-"`
	Data               []byte                       `json:"-"`
	Mapping            *bankstatement.ColumnMapping `json:"mapping,omitempty"`
	ProfileID          int64                        `json:"profile_id,omitempty"`
	SaveProfile        bool                         `json:"save_profile,omitempty"`
	ProfileName        string                       `json:"profile_name,omitempty"`
	ProfileCompanyWide bool                         `json:"profile_company_wide,omitempty"`
	Limits             bankstatement.Limits         `json:"-"`
	IdempotencyKey     string                       `json:"idempotency_key,omitempty"`
}

// BankStatementImportApplyMappingInput re-parses an existing non-committed
// tabular import (typically in status needs_mapping) with an explicit column
// mapping, verifying that the supplied bounded bytes match the staged import's
// recorded source_sha256 digest.
type BankStatementImportApplyMappingInput struct {
	ImportID           int64                       `json:"import_id"`
	Content            io.Reader                   `json:"-"`
	Data               []byte                      `json:"-"`
	Mapping            bankstatement.ColumnMapping `json:"mapping"`
	SaveProfile        bool                        `json:"save_profile,omitempty"`
	ProfileName        string                      `json:"profile_name,omitempty"`
	ProfileCompanyWide bool                        `json:"profile_company_wide,omitempty"`
	Limits             bankstatement.Limits        `json:"-"`
	IdempotencyKey     string                      `json:"idempotency_key,omitempty"`
}

// BankStatementImportParseMeta is persisted in bank_statement_imports.parse_meta
// and returned on preview/read responses, preserving Laravel's parse_meta keys
// for both parsed statements and needs_mapping probes.
type BankStatementImportParseMeta struct {
	Parser                string                     `json:"parser,omitempty"`
	Format                bankstatement.Format       `json:"format,omitempty"`
	MappingSource         string                     `json:"mapping_source,omitempty"`
	Encoding              string                     `json:"encoding,omitempty"`
	Delimiter             string                     `json:"delimiter,omitempty"`
	DateFormat            string                     `json:"date_format,omitempty"`
	DateFormatAmbiguous   bool                       `json:"date_format_ambiguous,omitempty"`
	DecimalSeparator      string                     `json:"decimal_separator,omitempty"`
	AmountMode            string                     `json:"amount_mode,omitempty"`
	FlipSign              bool                       `json:"flip_sign,omitempty"`
	HeaderSignature       string                     `json:"header_signature,omitempty"`
	Headers               []string                   `json:"headers,omitempty"`
	SampleRows            []map[string]string        `json:"sample_rows,omitempty"`
	SampledRows           int                        `json:"sampled_rows,omitempty"`
	HasMoreRows           bool                       `json:"has_more_rows,omitempty"`
	TotalRowsRead         int                        `json:"total_rows_read,omitempty"`
	RowsSkipped           int                        `json:"rows_skipped"`
	AIUsed                bool                       `json:"ai_used"`
	AIUnavailable         bool                       `json:"ai_unavailable,omitempty"`
	Currency              string                     `json:"currency,omitempty"`
	OFXDialect            string                     `json:"ofx_dialect,omitempty"`
	OFXVersion            string                     `json:"ofx_version,omitempty"`
	BankID                string                     `json:"bank_id,omitempty"`
	AccountType           string                     `json:"account_type,omitempty"`
	AccountIDLast4        string                     `json:"account_id_last4,omitempty"`
	IntuitBID             string                     `json:"intuit_bid,omitempty"`
	LedgerBalanceAsOf     string                     `json:"ledger_balance_as_of,omitempty"`
	AvailableBalanceCents *int64                     `json:"available_balance_cents,omitempty"`
	AvailableBalanceAsOf  string                     `json:"available_balance_as_of,omitempty"`
	TransactionMinDate    string                     `json:"transaction_min_date,omitempty"`
	TransactionMaxDate    string                     `json:"transaction_max_date,omitempty"`
	Diagnostics           []bankstatement.Diagnostic `json:"diagnostics,omitempty"`
	DiagnosticsTotal      int                        `json:"diagnostics_total,omitempty"`
	DiagnosticsTruncated  bool                       `json:"diagnostics_truncated,omitempty"`
}

// BankStatementLineResult is the projection of one staged bank_statement_lines
// record. AmountCents is a signed book-delta matching debit_cents - credit_cents.
type BankStatementLineResult struct {
	ID                          int64                         `json:"id"`
	RecordID                    string                        `json:"-"`
	ImportID                    int64                         `json:"bank_statement_import_id"`
	AccountID                   int64                         `json:"account_id"`
	LineOrder                   int                           `json:"line_order"`
	TxnDate                     string                        `json:"txn_date"`
	AmountCents                 Cents                         `json:"amount_cents"`
	Description                 string                        `json:"description"`
	CheckNumber                 string                        `json:"check_number,omitempty"`
	Reference                   string                        `json:"reference,omitempty"`
	ExternalID                  string                        `json:"external_id,omitempty"`
	Fingerprint                 string                        `json:"fingerprint"`
	BalanceCents                *Cents                        `json:"balance_cents"`
	Raw                         map[string]string             `json:"raw,omitempty"`
	MatchStatus                 string                        `json:"match_status"`
	MatchConfidence             *int                          `json:"match_confidence"`
	MatchReason                 string                        `json:"match_reason,omitempty"`
	MatchedJournalLineID        *int64                        `json:"matched_journal_line_id"`
	CreatedJournalEntryID       *int64                        `json:"created_journal_entry_id"`
	SuggestedAccountID          *int64                        `json:"suggested_account_id"`
	SuggestedContactID          *int64                        `json:"suggested_contact_id"`
	SuggestedBillID             *int64                        `json:"suggested_bill_id"`
	SuggestedBillAllocations    []BankStatementBillAllocation `json:"suggested_bill_allocations,omitempty"`
	SuggestedTaxCodeID          *int64                        `json:"suggested_tax_code_id"`
	SuggestedSecondaryTaxCodeID *int64                        `json:"suggested_secondary_tax_code_id"`
	SuggestionSource            string                        `json:"suggestion_source,omitempty"`
}

// BankStatementImportResult is the full projection of a staged bank statement
// import header and its ordered parsed lines.
type BankStatementImportResult struct {
	ID                         int64                        `json:"id"`
	RecordID                   string                       `json:"-"`
	AccountID                  int64                        `json:"account_id"`
	BankReconciliationID       *int64                       `json:"bank_reconciliation_id"`
	BankImportProfileID        *int64                       `json:"bank_import_profile_id"`
	SourceFormat               bankstatement.Format         `json:"source_format"`
	OriginalFilename           string                       `json:"original_filename,omitempty"`
	SourceSHA256               string                       `json:"source_sha256,omitempty"`
	SizeBytes                  int64                        `json:"size_bytes"`
	OriginalFile               bool                         `json:"original_file"`
	Status                     string                       `json:"status"`
	MappingSource              string                       `json:"mapping_source,omitempty"`
	StatementBeginDate         string                       `json:"statement_begin_date,omitempty"`
	StatementEndDate           string                       `json:"statement_end_date,omitempty"`
	StatementBeginBalanceCents *Cents                       `json:"statement_begin_balance_cents"`
	StatementEndBalanceCents   *Cents                       `json:"statement_end_balance_cents"`
	Mapping                    *bankstatement.ColumnMapping `json:"mapping"`
	ParseMeta                  BankStatementImportParseMeta `json:"parse_meta"`
	LineCount                  int                          `json:"line_count"`
	MatchedCount               int                          `json:"matched_count"`
	CreatedCount               int                          `json:"created_count"`
	DuplicateCount             int                          `json:"duplicate_count"`
	ErrorMessage               string                       `json:"error_message,omitempty"`
	CreatedByUser              string                       `json:"created_by_user,omitempty"`
	Lines                      []BankStatementLineResult    `json:"lines"`
	Replayed                   bool                         `json:"replayed,omitempty"`
}

// BankStatementImportSummary is the header-only projection returned by
// ListBankStatementImports.
type BankStatementImportSummary struct {
	ID                         int64                `json:"id"`
	AccountID                  int64                `json:"account_id"`
	BankReconciliationID       *int64               `json:"bank_reconciliation_id"`
	BankImportProfileID        *int64               `json:"bank_import_profile_id"`
	SourceFormat               bankstatement.Format `json:"source_format"`
	OriginalFilename           string               `json:"original_filename,omitempty"`
	OriginalFile               bool                 `json:"original_file"`
	Status                     string               `json:"status"`
	StatementBeginDate         string               `json:"statement_begin_date,omitempty"`
	StatementEndDate           string               `json:"statement_end_date,omitempty"`
	StatementBeginBalanceCents *Cents               `json:"statement_begin_balance_cents"`
	StatementEndBalanceCents   *Cents               `json:"statement_end_balance_cents"`
	LineCount                  int                  `json:"line_count"`
	MatchedCount               int                  `json:"matched_count"`
	CreatedCount               int                  `json:"created_count"`
	DuplicateCount             int                  `json:"duplicate_count"`
	ErrorMessage               string               `json:"error_message,omitempty"`
	Created                    string               `json:"created,omitempty"`
}

// ---------------------------------------------------------------------------
// Bank import profile operations
// ---------------------------------------------------------------------------

// CreateBankImportProfile saves a reusable tabular column mapping profile for
// a company (optionally scoped to one bank or credit-card account).
func (s *Service) CreateBankImportProfile(
	ctx context.Context,
	actor *access.Principal,
	companyID string,
	input BankImportProfileInput,
) (BankImportProfileResult, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return BankImportProfileResult{}, access.ErrInvalidActor
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return BankImportProfileResult{}, err
		}
	}

	name := strings.TrimSpace(input.Name)
	format := input.SourceFormat
	mapping := input.Mapping.Normalized()
	headerSig := strings.TrimSpace(input.HeaderSignature)
	if headerSig == "" && len(input.Headers) > 0 {
		headerSig = bankstatement.HeaderSignature(input.Headers)
	}

	fields := make(map[string][]string)
	addErr := func(key, msg string) {
		if _, exists := fields[key]; !exists {
			fields[key] = []string{msg}
		}
	}
	if name == "" {
		addErr("name", "The name field is required.")
	} else if utf8.RuneCountInString(name) > bankStatementMaxNameRunes {
		addErr("name", "The name field must not exceed 255 characters.")
	} else if strings.ContainsAny(name, "\r\n\x00") {
		addErr("name", "The name field contains invalid control characters.")
	}
	if !format.Valid() || !format.NeedsColumnMapping() {
		addErr("source_format", "The source format must be a tabular statement format (csv or xlsx).")
	}
	if !mapping.IsComplete() {
		addErr("mapping", "The column mapping must include a date column and amount or debit/credit columns.")
	}
	if utf8.RuneCountInString(headerSig) > bankStatementMaxHeaderSigRunes || strings.ContainsAny(headerSig, "\r\n\x00") {
		addErr("header_signature", "The header signature is invalid.")
	}
	if input.AccountID < 0 || input.AccountID > MaxSafeCents {
		addErr("account_id", "The selected account id is invalid.")
	}
	if len(fields) > 0 {
		return BankImportProfileResult{}, &V1FieldErrors{Fields: fields}
	}

	canonicalPayload := struct {
		AccountID       int64                       `json:"account_id"`
		Name            string                      `json:"name"`
		SourceFormat    bankstatement.Format        `json:"source_format"`
		Mapping         bankstatement.ColumnMapping `json:"mapping"`
		HeaderSignature string                      `json:"header_signature"`
	}{
		AccountID:       input.AccountID,
		Name:            name,
		SourceFormat:    format,
		Mapping:         mapping,
		HeaderSignature: headerSig,
	}

	var out BankImportProfileResult
	err := s.runV1Tx(ctx, func(txApp core.App) error {
		tenant, authErr := s.authorizer.AuthorizeInTx(txApp, actor, companyID, bankStatementImportWriteAuthOptions)
		if authErr != nil {
			return authErr
		}

		idemKey, reqHash, receipt, found, idemErr := checkV1Idempotency[bankImportProfileIdempotencyReceipt](
			txApp, tenant, opBankImportProfileCreate, input.IdempotencyKey, canonicalPayload,
		)
		if idemErr != nil {
			return idemErr
		}
		if found {
			rec, loadErr := findBankImportProfileByPublicID(txApp, tenant.Company.Id, receipt.ProfilePublicID)
			if loadErr != nil {
				return loadErr
			}
			res, buildErr := buildBankImportProfileResult(txApp, tenant.Company.Id, rec)
			if buildErr != nil {
				return buildErr
			}
			res.Replayed = true
			out = res
			return nil
		}

		var accountRecordID string
		if input.AccountID > 0 {
			bankAcc, accErr := findReconcilableAccount(txApp, tenant.Company.Id, input.AccountID)
			if accErr != nil {
				if errors.Is(accErr, ErrAccountNotFound) || errors.Is(accErr, ErrInvalidBankReconciliation) {
					return &V1FieldErrors{Fields: map[string][]string{
						"account_id": {"The selected account id is invalid."},
					}}
				}
				return accErr
			}
			accountRecordID = bankAcc.Id
		}

		nowUTC := time.Now().UTC()
		rec, createErr := createBankImportProfileRecordInTx(
			txApp, tenant, accountRecordID, name, format, mapping, headerSig, 0, nil, nowUTC,
		)
		if createErr != nil {
			return createErr
		}

		res, buildErr := buildBankImportProfileResult(txApp, tenant.Company.Id, rec)
		if buildErr != nil {
			return buildErr
		}
		if idemKey != "" {
			if err := saveV1Idempotency(txApp, tenant, opBankImportProfileCreate, idemKey, reqHash, bankImportProfileIdempotencyReceipt{
				ProfilePublicID: res.ID,
			}); err != nil {
				return err
			}
		}
		out = res
		return nil
	})
	return out, err
}

// GetBankImportProfile loads one tenant-scoped bank import profile.
func (s *Service) GetBankImportProfile(
	ctx context.Context,
	actor *access.Principal,
	companyID string,
	profilePublicID int64,
) (BankImportProfileResult, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return BankImportProfileResult{}, access.ErrInvalidActor
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return BankImportProfileResult{}, err
		}
	}
	if profilePublicID <= 0 || profilePublicID > MaxSafeCents {
		return BankImportProfileResult{}, ErrBankImportProfileNotFound
	}
	tenant, err := s.authorizer.AuthorizeCompanyByID(s.app, actor, companyID, bankStatementImportReadAuthOptions)
	if err != nil {
		return BankImportProfileResult{}, err
	}
	rec, err := findBankImportProfileByPublicID(s.app, tenant.Company.Id, profilePublicID)
	if err != nil {
		return BankImportProfileResult{}, err
	}
	return buildBankImportProfileResult(s.app, tenant.Company.Id, rec)
}

// ListBankImportProfiles returns saved bank import profiles for a company,
// optionally narrowed to profiles applicable to accountPublicID (account-scoped
// plus company-wide), ordered by most recently used then newest public_id.
func (s *Service) ListBankImportProfiles(
	ctx context.Context,
	actor *access.Principal,
	companyID string,
	accountPublicID int64,
) ([]BankImportProfileResult, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return nil, access.ErrInvalidActor
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
	tenant, err := s.authorizer.AuthorizeCompanyByID(s.app, actor, companyID, bankStatementImportReadAuthOptions)
	if err != nil {
		return nil, err
	}

	filter := "company = {:company}"
	params := dbx.Params{"company": tenant.Company.Id}
	if accountPublicID > 0 {
		bankAcc, accErr := findReconcilableAccount(s.app, tenant.Company.Id, accountPublicID)
		if accErr != nil {
			if errors.Is(accErr, ErrAccountNotFound) || errors.Is(accErr, ErrInvalidBankReconciliation) {
				return nil, fmt.Errorf("%w: account %d is not a bank or credit-card account", ErrInvalidBankStatementImport, accountPublicID)
			}
			return nil, accErr
		}
		filter = "company = {:company} && (account = '' || account = {:account})"
		params["account"] = bankAcc.Id
	}

	recs, err := s.app.FindRecordsByFilter(
		CollectionBankImportProfiles,
		filter,
		"-last_used_at,-public_id",
		0,
		0,
		params,
	)
	if err != nil {
		return nil, fmt.Errorf("list bank import profiles: %w", err)
	}

	out := make([]BankImportProfileResult, 0, len(recs))
	for _, rec := range recs {
		res, buildErr := buildBankImportProfileResult(s.app, tenant.Company.Id, rec)
		if buildErr != nil {
			return nil, buildErr
		}
		out = append(out, res)
	}
	return out, nil
}

// DeleteBankImportProfile deletes one tenant-scoped bank import profile and
// appends an audit row atomically.
func (s *Service) DeleteBankImportProfile(
	ctx context.Context,
	actor *access.Principal,
	companyID string,
	profilePublicID int64,
) error {
	if s == nil || s.app == nil || s.authorizer == nil {
		return access.ErrInvalidActor
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return err
		}
	}
	if profilePublicID <= 0 || profilePublicID > MaxSafeCents {
		return ErrBankImportProfileNotFound
	}
	return s.runV1Tx(ctx, func(txApp core.App) error {
		tenant, authErr := s.authorizer.AuthorizeInTx(txApp, actor, companyID, bankStatementImportWriteAuthOptions)
		if authErr != nil {
			return authErr
		}
		rec, findErr := findBankImportProfileByPublicID(txApp, tenant.Company.Id, profilePublicID)
		if findErr != nil {
			return findErr
		}
		recID := rec.Id
		name := rec.GetString("name")
		if err := txApp.Delete(rec); err != nil {
			return fmt.Errorf("delete bank import profile %d: %w", profilePublicID, err)
		}
		return writeBankStatementAudit(txApp, tenant, time.Now().UTC(), auditResourceBankImportProfile, auditActionBankImportProfileDelete, recID, map[string]any{
			"public_id": profilePublicID,
			"name":      name,
		})
	})
}

// ---------------------------------------------------------------------------
// Staged bank statement import preview & remapping
// ---------------------------------------------------------------------------

type bankImportProfileIdempotencyReceipt struct {
	ProfilePublicID int64 `json:"profile_public_id"`
}

type bankStatementImportIdempotencyReceipt struct {
	ImportPublicID int64 `json:"import_public_id"`
}

type stagedParsePlan struct {
	format                 bankstatement.Format
	filename               string
	sourceSHA256           string
	sizeBytes              int64
	rawBytes               []byte
	status                 string
	mappingSource          string
	resolvedMapping        *bankstatement.ColumnMapping
	matchedProfileRecordID string
	matchedProfileMapping  string // canonical JSON to detect concurrent edits
	matchedHeaderSignature string
	statement              bankstatement.ParsedStatement
	parseMeta              BankStatementImportParseMeta
}

// PreviewBankStatementImport parses a bounded CSV, OFX, QFX, or QBO bank
// statement outside the database write transaction, then reauthorizes inside a
// single atomic transaction to stage the import header, parsed lines, same-bank
// dedupe classifications, optional import profile creation/usage update, audit
// row, and idempotency receipt.
//
// Preview never posts journal entries, never alters account balances, and never
// creates or modifies bank reconciliations.
func (s *Service) PreviewBankStatementImport(
	ctx context.Context,
	actor *access.Principal,
	companyID string,
	input BankStatementImportPreviewInput,
) (BankStatementImportResult, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return BankStatementImportResult{}, access.ErrInvalidActor
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return BankStatementImportResult{}, err
		}
	}

	// Step 1: Pre-parse live tenant & Banking authorization so unauthorized
	// callers never trigger file reads, parsing, or tenant metadata probes.
	preTenant, err := s.authorizer.AuthorizeCompanyByID(s.app, actor, companyID, bankStatementImportWriteAuthOptions)
	if err != nil {
		return BankStatementImportResult{}, err
	}

	// Validate inputs before reading stream bytes.
	if err := validateOptionalIdempotencyKey(input.IdempotencyKey); err != nil {
		return BankStatementImportResult{}, err
	}
	filename, err := sanitizeStatementFilename(input.OriginalFilename)
	if err != nil {
		return BankStatementImportResult{}, err
	}
	format, err := resolveStatementFormat(input.SourceFormat, filename)
	if err != nil {
		return BankStatementImportResult{}, err
	}
	mgr := bankstatement.NewManager(input.Limits)
	if _, err := mgr.For(format); err != nil {
		return BankStatementImportResult{}, err
	}

	if input.AccountID <= 0 || input.AccountID > MaxSafeCents {
		return BankStatementImportResult{}, &V1FieldErrors{Fields: map[string][]string{
			"account_id": {"The selected account id is invalid."},
		}}
	}
	preBankAcc, err := findReconcilableAccount(s.app, preTenant.Company.Id, input.AccountID)
	if err != nil {
		if errors.Is(err, ErrAccountNotFound) || errors.Is(err, ErrInvalidBankReconciliation) {
			return BankStatementImportResult{}, &V1FieldErrors{Fields: map[string][]string{
				"account_id": {"The selected account id is invalid."},
			}}
		}
		return BankStatementImportResult{}, err
	}

	var explicitMapping *bankstatement.ColumnMapping
	if input.Mapping != nil {
		if !format.NeedsColumnMapping() {
			return BankStatementImportResult{}, fmt.Errorf("%w: column mapping only applies to tabular formats", ErrInvalidBankStatementImport)
		}
		m := input.Mapping.Normalized()
		if !m.IsComplete() {
			return BankStatementImportResult{}, bankstatement.ErrMappingRequired
		}
		explicitMapping = &m
	}

	profileName := strings.TrimSpace(input.ProfileName)
	if input.SaveProfile {
		if !format.NeedsColumnMapping() {
			return BankStatementImportResult{}, fmt.Errorf("%w: import profiles only apply to tabular formats", ErrInvalidBankStatementImport)
		}
		if profileName == "" || utf8.RuneCountInString(profileName) > bankStatementMaxNameRunes || strings.ContainsAny(profileName, "\r\n\x00") {
			return BankStatementImportResult{}, &V1FieldErrors{Fields: map[string][]string{
				"profile_name": {"The profile name field is required and must be valid."},
			}}
		}
	}

	var explicitProfileRec *core.Record
	if input.ProfileID > 0 {
		if !format.NeedsColumnMapping() {
			return BankStatementImportResult{}, fmt.Errorf("%w: import profiles only apply to tabular formats", ErrInvalidBankStatementImport)
		}
		pRec, pErr := findApplicableBankImportProfileByPublicID(s.app, preTenant.Company.Id, preBankAcc.Id, format, input.ProfileID)
		if pErr != nil {
			return BankStatementImportResult{}, pErr
		}
		explicitProfileRec = pRec
	} else if input.ProfileID < 0 || input.ProfileID > MaxSafeCents {
		return BankStatementImportResult{}, ErrBankImportProfileNotFound
	}

	// Step 2: Read bounded raw statement bytes outside any DB write transaction.
	effLimits := effectiveBankStatementLimits(input.Limits)
	rawBytes, err := readBoundedStatementInput(input.Content, input.Data, effLimits.MaxBytes)
	if err != nil {
		return BankStatementImportResult{}, err
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return BankStatementImportResult{}, err
		}
	}

	digest := sha256.Sum256(rawBytes)
	sourceSHA256 := hex.EncodeToString(digest[:])
	sizeBytes := int64(len(rawBytes))

	// Step 3: Sniff/resolve mapping priority and parse OUTSIDE the write transaction.
	homeCurrency := strings.ToUpper(strings.TrimSpace(preTenant.Company.GetString("currency_code")))
	if homeCurrency == "" {
		homeCurrency = "USD"
	}

	plan, err := s.parseStatementOutsideTx(
		preTenant.Company.Id,
		preBankAcc.Id,
		homeCurrency,
		mgr,
		effLimits,
		format,
		filename,
		rawBytes,
		sourceSHA256,
		sizeBytes,
		explicitMapping,
		explicitProfileRec,
	)
	if err != nil {
		return BankStatementImportResult{}, err
	}

	canonicalIdemPayload := struct {
		AccountID          int64                        `json:"account_id"`
		OriginalFilename   string                       `json:"original_filename"`
		SourceFormat       bankstatement.Format         `json:"source_format"`
		SourceSHA256       string                       `json:"source_sha256"`
		SizeBytes          int64                        `json:"size_bytes"`
		Mapping            *bankstatement.ColumnMapping `json:"mapping,omitempty"`
		ProfileID          int64                        `json:"profile_id,omitempty"`
		SaveProfile        bool                         `json:"save_profile,omitempty"`
		ProfileName        string                       `json:"profile_name,omitempty"`
		ProfileCompanyWide bool                         `json:"profile_company_wide,omitempty"`
	}{
		AccountID:          input.AccountID,
		OriginalFilename:   filename,
		SourceFormat:       format,
		SourceSHA256:       sourceSHA256,
		SizeBytes:          sizeBytes,
		Mapping:            explicitMapping,
		ProfileID:          input.ProfileID,
		SaveProfile:        input.SaveProfile,
		ProfileName:        profileName,
		ProfileCompanyWide: input.ProfileCompanyWide,
	}

	// Step 4: Reauthorize and persist atomically inside a single DB write tx.
	var out BankStatementImportResult
	err = s.runV1Tx(ctx, func(txApp core.App) error {
		tenant, authErr := s.authorizer.AuthorizeInTx(txApp, actor, companyID, bankStatementImportWriteAuthOptions)
		if authErr != nil {
			return authErr
		}

		idemKey, reqHash, receipt, found, idemErr := checkV1Idempotency[bankStatementImportIdempotencyReceipt](
			txApp, tenant, opBankStatementImportPreview, input.IdempotencyKey, canonicalIdemPayload,
		)
		if idemErr != nil {
			return idemErr
		}
		if found {
			impRec, loadErr := findBankStatementImportByPublicID(txApp, tenant.Company.Id, receipt.ImportPublicID)
			if loadErr != nil {
				return loadErr
			}
			res, buildErr := buildBankStatementImportResult(txApp, tenant.Company.Id, impRec)
			if buildErr != nil {
				return buildErr
			}
			res.Replayed = true
			out = res
			return nil
		}

		bankAcc, accErr := findReconcilableAccount(txApp, tenant.Company.Id, input.AccountID)
		if accErr != nil {
			if errors.Is(accErr, ErrAccountNotFound) || errors.Is(accErr, ErrInvalidBankReconciliation) {
				return &V1FieldErrors{Fields: map[string][]string{
					"account_id": {"The selected account id is invalid."},
				}}
			}
			return accErr
		}
		accountPubID, pubErr := int64FromRecord(bankAcc, "public_id")
		if pubErr != nil {
			return pubErr
		}

		nowUTC := time.Now().UTC()
		linkedProfileID, profileErr := resolveAndTouchProfileInTx(
			txApp,
			tenant,
			bankAcc.Id,
			plan,
			input.SaveProfile,
			profileName,
			input.ProfileCompanyWide,
			nowUTC,
		)
		if profileErr != nil {
			return profileErr
		}

		impRec, persistErr := persistStagedImportInTx(
			txApp,
			tenant,
			bankAcc.Id,
			accountPubID,
			linkedProfileID,
			plan,
			nowUTC,
		)
		if persistErr != nil {
			return persistErr
		}

		res, buildErr := buildBankStatementImportResult(txApp, tenant.Company.Id, impRec)
		if buildErr != nil {
			return buildErr
		}

		if err := writeBankStatementAudit(txApp, tenant, nowUTC, auditResourceBankStatementImport, auditActionBankStatementStaged, impRec.Id, map[string]any{
			"public_id":         res.ID,
			"account_id":        res.AccountID,
			"source_format":     string(res.SourceFormat),
			"status":            res.Status,
			"mapping_source":    res.MappingSource,
			"line_count":        res.LineCount,
			"duplicate_count":   res.DuplicateCount,
			"source_sha256":     res.SourceSHA256,
			"profile_id":        res.BankImportProfileID,
			"original_filename": res.OriginalFilename,
		}); err != nil {
			return err
		}

		if idemKey != "" {
			if err := saveV1Idempotency(txApp, tenant, opBankStatementImportPreview, idemKey, reqHash, bankStatementImportIdempotencyReceipt{
				ImportPublicID: res.ID,
			}); err != nil {
				return err
			}
		}

		out = res
		return nil
	})
	return out, err
}

// ApplyBankStatementImportMapping parses an existing non-committed tabular
// import using an explicit column mapping outside the DB write transaction,
// then reauthorizes inside a transaction to replace any prior lines, apply
// same-bank cross-import dedupe, optionally save a reusable profile, and
// transition the import to status "parsed".
func (s *Service) ApplyBankStatementImportMapping(
	ctx context.Context,
	actor *access.Principal,
	companyID string,
	input BankStatementImportApplyMappingInput,
) (BankStatementImportResult, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return BankStatementImportResult{}, access.ErrInvalidActor
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return BankStatementImportResult{}, err
		}
	}

	preTenant, err := s.authorizer.AuthorizeCompanyByID(s.app, actor, companyID, bankStatementImportWriteAuthOptions)
	if err != nil {
		return BankStatementImportResult{}, err
	}
	if err := validateOptionalIdempotencyKey(input.IdempotencyKey); err != nil {
		return BankStatementImportResult{}, err
	}
	if input.ImportID <= 0 || input.ImportID > MaxSafeCents {
		return BankStatementImportResult{}, ErrBankStatementImportNotFound
	}

	preImport, err := findBankStatementImportByPublicID(s.app, preTenant.Company.Id, input.ImportID)
	if err != nil {
		return BankStatementImportResult{}, err
	}
	if preImport.GetString("status") == BankStatementImportStatusCommitted {
		return BankStatementImportResult{}, fmt.Errorf("%w: committed import %d cannot be remapped", ErrBankStatementImportConflict, input.ImportID)
	}
	format := bankstatement.Format(preImport.GetString("source_format"))
	if !format.NeedsColumnMapping() {
		return BankStatementImportResult{}, fmt.Errorf("%w: import %d format %q does not use column mapping", ErrInvalidBankStatementImport, input.ImportID, format)
	}

	mapping := input.Mapping.Normalized()
	if !mapping.IsComplete() {
		return BankStatementImportResult{}, bankstatement.ErrMappingRequired
	}

	profileName := strings.TrimSpace(input.ProfileName)
	if input.SaveProfile {
		if profileName == "" || utf8.RuneCountInString(profileName) > bankStatementMaxNameRunes || strings.ContainsAny(profileName, "\r\n\x00") {
			return BankStatementImportResult{}, &V1FieldErrors{Fields: map[string][]string{
				"profile_name": {"The profile name field is required and must be valid."},
			}}
		}
	}

	effLimits := effectiveBankStatementLimits(input.Limits)
	rawBytes, err := readBoundedStatementInput(input.Content, input.Data, effLimits.MaxBytes)
	if err != nil {
		return BankStatementImportResult{}, err
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return BankStatementImportResult{}, err
		}
	}

	digest := sha256.Sum256(rawBytes)
	sourceSHA256 := hex.EncodeToString(digest[:])
	sizeBytes := int64(len(rawBytes))

	if expectedHash := strings.TrimSpace(preImport.GetString("source_sha256")); expectedHash != "" && expectedHash != sourceSHA256 {
		return BankStatementImportResult{}, fmt.Errorf("%w: supplied statement content does not match staged import %d", ErrBankStatementImportConflict, input.ImportID)
	}

	mgr := bankstatement.NewManager(input.Limits)
	homeCurrency := strings.ToUpper(strings.TrimSpace(preTenant.Company.GetString("currency_code")))
	if homeCurrency == "" {
		homeCurrency = "USD"
	}

	plan, err := s.parseStatementOutsideTx(
		preTenant.Company.Id,
		preImport.GetString("account"),
		homeCurrency,
		mgr,
		effLimits,
		format,
		preImport.GetString("original_filename"),
		rawBytes,
		sourceSHA256,
		sizeBytes,
		&mapping,
		nil,
	)
	if err != nil {
		return BankStatementImportResult{}, err
	}

	canonicalIdemPayload := struct {
		ImportID           int64                       `json:"import_id"`
		SourceSHA256       string                      `json:"source_sha256"`
		Mapping            bankstatement.ColumnMapping `json:"mapping"`
		SaveProfile        bool                        `json:"save_profile,omitempty"`
		ProfileName        string                      `json:"profile_name,omitempty"`
		ProfileCompanyWide bool                        `json:"profile_company_wide,omitempty"`
	}{
		ImportID:           input.ImportID,
		SourceSHA256:       sourceSHA256,
		Mapping:            mapping,
		SaveProfile:        input.SaveProfile,
		ProfileName:        profileName,
		ProfileCompanyWide: input.ProfileCompanyWide,
	}

	var out BankStatementImportResult
	err = s.runV1Tx(ctx, func(txApp core.App) error {
		tenant, authErr := s.authorizer.AuthorizeInTx(txApp, actor, companyID, bankStatementImportWriteAuthOptions)
		if authErr != nil {
			return authErr
		}

		idemKey, reqHash, receipt, found, idemErr := checkV1Idempotency[bankStatementImportIdempotencyReceipt](
			txApp, tenant, opBankStatementImportApplyMapping, input.IdempotencyKey, canonicalIdemPayload,
		)
		if idemErr != nil {
			return idemErr
		}
		if found {
			impRec, loadErr := findBankStatementImportByPublicID(txApp, tenant.Company.Id, receipt.ImportPublicID)
			if loadErr != nil {
				return loadErr
			}
			res, buildErr := buildBankStatementImportResult(txApp, tenant.Company.Id, impRec)
			if buildErr != nil {
				return buildErr
			}
			res.Replayed = true
			out = res
			return nil
		}

		impRec, findErr := findBankStatementImportByPublicID(txApp, tenant.Company.Id, input.ImportID)
		if findErr != nil {
			return findErr
		}
		if impRec.GetString("status") == BankStatementImportStatusCommitted {
			return fmt.Errorf("%w: committed import %d cannot be remapped", ErrBankStatementImportConflict, input.ImportID)
		}
		if expectedHash := strings.TrimSpace(impRec.GetString("source_sha256")); expectedHash != "" && expectedHash != sourceSHA256 {
			return fmt.Errorf("%w: supplied statement content does not match staged import %d", ErrBankStatementImportConflict, input.ImportID)
		}

		bankAcc, accErr := txApp.FindRecordById(CollectionAccounts, impRec.GetString("account"))
		if accErr != nil || bankAcc == nil || bankAcc.GetString("company") != tenant.Company.Id || bankAcc.GetString("deleted_at") != "" {
			return fmt.Errorf("%w: staged import account is no longer available", ErrBankStatementImportConflict)
		}
		accountPubID, pubErr := int64FromRecord(bankAcc, "public_id")
		if pubErr != nil {
			return pubErr
		}

		nowUTC := time.Now().UTC()
		linkedProfileID, profileErr := resolveAndTouchProfileInTx(
			txApp,
			tenant,
			bankAcc.Id,
			plan,
			input.SaveProfile,
			profileName,
			input.ProfileCompanyWide,
			nowUTC,
		)
		if profileErr != nil {
			return profileErr
		}

		// Replace any previously staged lines on this import atomically.
		if err := deleteImportLinesInTx(txApp, tenant.Company.Id, impRec.Id); err != nil {
			return err
		}

		if err := applyParsedPlanToImportInTx(txApp, tenant.Company.Id, bankAcc.Id, accountPubID, linkedProfileID, impRec, plan); err != nil {
			return err
		}

		res, buildErr := buildBankStatementImportResult(txApp, tenant.Company.Id, impRec)
		if buildErr != nil {
			return buildErr
		}

		if err := writeBankStatementAudit(txApp, tenant, nowUTC, auditResourceBankStatementImport, auditActionBankStatementRemapped, impRec.Id, map[string]any{
			"public_id":       res.ID,
			"account_id":      res.AccountID,
			"status":          res.Status,
			"mapping_source":  res.MappingSource,
			"line_count":      res.LineCount,
			"duplicate_count": res.DuplicateCount,
			"profile_id":      res.BankImportProfileID,
		}); err != nil {
			return err
		}

		if idemKey != "" {
			if err := saveV1Idempotency(txApp, tenant, opBankStatementImportApplyMapping, idemKey, reqHash, bankStatementImportIdempotencyReceipt{
				ImportPublicID: res.ID,
			}); err != nil {
				return err
			}
		}

		out = res
		return nil
	})
	return out, err
}

// GetBankStatementImport loads one tenant-scoped staged bank statement import
// and its ordered parsed lines.
func (s *Service) GetBankStatementImport(
	ctx context.Context,
	actor *access.Principal,
	companyID string,
	importPublicID int64,
) (BankStatementImportResult, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return BankStatementImportResult{}, access.ErrInvalidActor
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return BankStatementImportResult{}, err
		}
	}
	if importPublicID <= 0 || importPublicID > MaxSafeCents {
		return BankStatementImportResult{}, ErrBankStatementImportNotFound
	}
	tenant, err := s.authorizer.AuthorizeCompanyByID(s.app, actor, companyID, bankStatementImportReadAuthOptions)
	if err != nil {
		return BankStatementImportResult{}, err
	}
	impRec, err := findBankStatementImportByPublicID(s.app, tenant.Company.Id, importPublicID)
	if err != nil {
		return BankStatementImportResult{}, err
	}
	return buildBankStatementImportResult(s.app, tenant.Company.Id, impRec)
}

// GetBankStatementImportOriginalFile loads the protected original upload for an
// import so staff can audit or re-remap from the exact bytes the bank supplied.
// The file field is never served by PocketBase's native /api/files route.
func (s *Service) GetBankStatementImportOriginalFile(
	ctx context.Context,
	actor *access.Principal,
	companyID string,
	importPublicID int64,
) (string, []byte, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return "", nil, access.ErrInvalidActor
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return "", nil, err
		}
	}
	if importPublicID <= 0 || importPublicID > MaxSafeCents {
		return "", nil, ErrBankStatementImportNotFound
	}
	tenant, err := s.authorizer.AuthorizeCompanyByID(s.app, actor, companyID, bankStatementImportReadAuthOptions)
	if err != nil {
		return "", nil, err
	}
	impRec, err := findBankStatementImportByPublicID(s.app, tenant.Company.Id, importPublicID)
	if err != nil {
		return "", nil, err
	}
	stored := strings.TrimSpace(impRec.GetString("file"))
	if stored == "" || strings.Contains(stored, "/") || strings.Contains(stored, "\\") {
		return "", nil, ErrBankStatementImportNotFound
	}

	fsys, err := s.app.NewFilesystem()
	if err != nil {
		return "", nil, fmt.Errorf("open statement file storage: %w", err)
	}
	defer fsys.Close()
	reader, err := fsys.GetReader(impRec.BaseFilesPath() + "/" + stored)
	if err != nil {
		return "", nil, ErrBankStatementImportNotFound
	}
	defer reader.Close()

	data, err := io.ReadAll(io.LimitReader(reader, bankstatement.DefaultMaxBytes+1))
	if err != nil {
		return "", nil, fmt.Errorf("read original statement file: %w", err)
	}
	if int64(len(data)) > bankstatement.DefaultMaxBytes {
		return "", nil, fmt.Errorf("%w: stored statement exceeds the upload limit", bankstatement.ErrFileTooLarge)
	}
	name := strings.TrimSpace(impRec.GetString("original_filename"))
	if name == "" {
		name = stored
	}
	return filepath.Base(name), data, nil
}

// ListBankStatementImports lists tenant-scoped bank statement import headers
// newest first, optionally filtered to a single bank/credit-card account.
func (s *Service) ListBankStatementImports(
	ctx context.Context,
	actor *access.Principal,
	companyID string,
	accountPublicID int64,
) ([]BankStatementImportSummary, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return nil, access.ErrInvalidActor
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
	tenant, err := s.authorizer.AuthorizeCompanyByID(s.app, actor, companyID, bankStatementImportReadAuthOptions)
	if err != nil {
		return nil, err
	}

	filter := "company = {:company}"
	params := dbx.Params{"company": tenant.Company.Id}
	if accountPublicID > 0 {
		bankAcc, accErr := findReconcilableAccount(s.app, tenant.Company.Id, accountPublicID)
		if accErr != nil {
			if errors.Is(accErr, ErrAccountNotFound) || errors.Is(accErr, ErrInvalidBankReconciliation) {
				return nil, fmt.Errorf("%w: account %d is not a bank or credit-card account", ErrInvalidBankStatementImport, accountPublicID)
			}
			return nil, accErr
		}
		filter = "company = {:company} && account = {:account}"
		params["account"] = bankAcc.Id
	}

	recs, err := s.app.FindRecordsByFilter(
		CollectionBankStatementImports,
		filter,
		"-public_id",
		0,
		0,
		params,
	)
	if err != nil {
		return nil, fmt.Errorf("list bank statement imports: %w", err)
	}

	out := make([]BankStatementImportSummary, 0, len(recs))
	for _, rec := range recs {
		sum, buildErr := buildBankStatementImportSummary(s.app, tenant.Company.Id, rec)
		if buildErr != nil {
			return nil, buildErr
		}
		out = append(out, sum)
	}
	return out, nil
}

// ---------------------------------------------------------------------------
// Out-of-transaction parsing & mapping priority resolution
// ---------------------------------------------------------------------------

func (s *Service) parseStatementOutsideTx(
	companyID string,
	bankAccountRecordID string,
	homeCurrency string,
	mgr *bankstatement.Manager,
	limits bankstatement.Limits,
	format bankstatement.Format,
	filename string,
	rawBytes []byte,
	sourceSHA256 string,
	sizeBytes int64,
	explicitMapping *bankstatement.ColumnMapping,
	explicitProfileRec *core.Record,
) (stagedParsePlan, error) {
	plan := stagedParsePlan{
		format:       format,
		filename:     filename,
		sourceSHA256: sourceSHA256,
		sizeBytes:    sizeBytes,
		rawBytes:     rawBytes,
	}

	if !format.NeedsColumnMapping() {
		stmt, err := mgr.Parse(bytes.NewReader(rawBytes), format, bankstatement.ParseOptions{
			HomeCurrency: homeCurrency,
			Limits:       limits,
		})
		if err != nil {
			return stagedParsePlan{}, err
		}
		plan.status = BankStatementImportStatusParsed
		plan.mappingSource = BankStatementMappingSourceNone
		plan.statement = stmt
		plan.parseMeta = buildParsedMeta(stmt, BankStatementMappingSourceNone)
		return plan, nil
	}

	// Tabular format (CSV): sniff first so we always capture header_signature,
	// headers, sample rows, and detector fallback before resolving priority:
	//   1. Explicit mapping
	//   2. Saved profile (explicit ProfileID or header_signature lookup)
	//   3. Deterministic detector
	//   4. Otherwise pause at NeedsMapping
	probe, err := mgr.Sniff(bytes.NewReader(rawBytes), format)
	if err != nil {
		return stagedParsePlan{}, err
	}
	plan.matchedHeaderSignature = probe.HeaderSignature

	switch {
	case explicitMapping != nil:
		cp := explicitMapping.Normalized()
		plan.resolvedMapping = &cp
		plan.mappingSource = BankStatementMappingSourceExplicit

	case explicitProfileRec != nil:
		pm, pmCanonical, err := decodeProfileMapping(explicitProfileRec)
		if err != nil {
			return stagedParsePlan{}, err
		}
		plan.resolvedMapping = &pm
		plan.mappingSource = BankStatementMappingSourceProfile
		plan.matchedProfileRecordID = explicitProfileRec.Id
		plan.matchedProfileMapping = pmCanonical

	default:
		if probe.HeaderSignature != "" {
			profRec, profErr := findMatchingBankImportProfile(s.app, companyID, bankAccountRecordID, format, probe.HeaderSignature)
			if profErr != nil {
				return stagedParsePlan{}, profErr
			}
			if profRec != nil {
				pm, pmCanonical, decErr := decodeProfileMapping(profRec)
				if decErr == nil && pm.IsComplete() {
					plan.resolvedMapping = &pm
					plan.mappingSource = BankStatementMappingSourceProfile
					plan.matchedProfileRecordID = profRec.Id
					plan.matchedProfileMapping = pmCanonical
				}
			}
		}
		if plan.resolvedMapping == nil && probe.DetectedMapping != nil {
			dm := probe.DetectedMapping.Normalized()
			if dm.IsComplete() {
				plan.resolvedMapping = &dm
				plan.mappingSource = BankStatementMappingSourceDetected
			}
		}
	}

	if plan.resolvedMapping == nil {
		plan.status = BankStatementImportStatusNeedsMapping
		plan.mappingSource = BankStatementMappingSourceMissing
		plan.parseMeta = buildNeedsMappingMeta(probe)
		return plan, nil
	}

	stmt, err := mgr.Parse(bytes.NewReader(rawBytes), format, bankstatement.ParseOptions{
		Mapping:      plan.resolvedMapping,
		HomeCurrency: homeCurrency,
		Limits:       limits,
	})
	if err != nil {
		return stagedParsePlan{}, err
	}

	plan.status = BankStatementImportStatusParsed
	plan.statement = stmt
	plan.parseMeta = buildParsedMeta(stmt, plan.mappingSource)
	if plan.parseMeta.HeaderSignature == "" {
		plan.parseMeta.HeaderSignature = probe.HeaderSignature
	}
	return plan, nil
}

// ---------------------------------------------------------------------------
// Transactional persistence & same-bank cross-import dedupe
// ---------------------------------------------------------------------------

func resolveAndTouchProfileInTx(
	txApp core.App,
	tenant *access.AuthorizedTenant,
	bankAccountRecordID string,
	plan stagedParsePlan,
	saveProfile bool,
	profileName string,
	profileCompanyWide bool,
	nowUTC time.Time,
) (string, error) {
	if plan.matchedProfileRecordID != "" {
		rec, err := txApp.FindRecordById(CollectionBankImportProfiles, plan.matchedProfileRecordID)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return "", fmt.Errorf("%w: matched bank import profile was removed concurrently", ErrBankStatementImportConflict)
			}
			return "", fmt.Errorf("reload matched bank import profile: %w", err)
		}
		if rec.GetString("company") != tenant.Company.Id {
			return "", ErrBankImportProfileNotFound
		}
		if acc := rec.GetString("account"); acc != "" && acc != bankAccountRecordID {
			return "", fmt.Errorf("%w: matched bank import profile is bound to another account", ErrBankStatementImportConflict)
		}
		_, liveCanonical, err := decodeProfileMapping(rec)
		if err != nil || liveCanonical != plan.matchedProfileMapping {
			return "", fmt.Errorf("%w: matched bank import profile changed concurrently", ErrBankStatementImportConflict)
		}
		usage, err := int64FromRecord(rec, "usage_count")
		if err != nil {
			return "", err
		}
		rec.Set("usage_count", usage+1)
		rec.Set("last_used_at", nowUTC)
		if err := txApp.Save(rec); err != nil {
			return "", fmt.Errorf("mark bank import profile used: %w", err)
		}
		return rec.Id, nil
	}

	if saveProfile && plan.resolvedMapping != nil && plan.status == BankStatementImportStatusParsed {
		targetAccount := bankAccountRecordID
		if profileCompanyWide {
			targetAccount = ""
		}
		headerSig := plan.parseMeta.HeaderSignature
		if headerSig == "" {
			headerSig = plan.matchedHeaderSignature
		}
		rec, err := createBankImportProfileRecordInTx(
			txApp,
			tenant,
			targetAccount,
			profileName,
			plan.format,
			*plan.resolvedMapping,
			headerSig,
			1,
			&nowUTC,
			nowUTC,
		)
		if err != nil {
			return "", err
		}
		return rec.Id, nil
	}

	return "", nil
}

func createBankImportProfileRecordInTx(
	txApp core.App,
	tenant *access.AuthorizedTenant,
	accountRecordID string,
	name string,
	format bankstatement.Format,
	mapping bankstatement.ColumnMapping,
	headerSignature string,
	initialUsage int64,
	lastUsedAt *time.Time,
	nowUTC time.Time,
) (*core.Record, error) {
	col, err := txApp.FindCollectionByNameOrId(CollectionBankImportProfiles)
	if err != nil {
		return nil, fmt.Errorf("load %s collection: %w", CollectionBankImportProfiles, err)
	}
	pubID, err := NextSequence(txApp, SequenceScopePublicBankImportProfiles)
	if err != nil {
		return nil, err
	}

	rec := core.NewRecord(col)
	rec.Set("public_id", pubID)
	rec.Set("company", tenant.Company.Id)
	rec.Set("account", accountRecordID)
	rec.Set("name", name)
	rec.Set("source_format", string(format))
	rec.Set("mapping", mapping.Normalized())
	rec.Set("header_signature", headerSignature)
	rec.Set("usage_count", initialUsage)
	if lastUsedAt != nil {
		rec.Set("last_used_at", *lastUsedAt)
	}
	if tenant.Principal.Kind == access.ActorStaff {
		rec.Set("created_by_user", tenant.Principal.ActorID)
	}
	if err := txApp.Save(rec); err != nil {
		return nil, fmt.Errorf("create bank import profile: %w", err)
	}

	if err := writeBankStatementAudit(txApp, tenant, nowUTC, auditResourceBankImportProfile, auditActionBankImportProfileCreate, rec.Id, map[string]any{
		"public_id":        pubID,
		"name":             name,
		"source_format":    string(format),
		"header_signature": headerSignature,
		"account_scoped":   accountRecordID != "",
	}); err != nil {
		return nil, err
	}
	return rec, nil
}

func persistStagedImportInTx(
	txApp core.App,
	tenant *access.AuthorizedTenant,
	bankAccountRecordID string,
	accountPublicID int64,
	linkedProfileID string,
	plan stagedParsePlan,
	nowUTC time.Time,
) (*core.Record, error) {
	col, err := txApp.FindCollectionByNameOrId(CollectionBankStatementImports)
	if err != nil {
		return nil, fmt.Errorf("load %s collection: %w", CollectionBankStatementImports, err)
	}
	pubID, err := NextSequence(txApp, SequenceScopePublicBankStatementImports)
	if err != nil {
		return nil, err
	}

	impRec := core.NewRecord(col)
	impRec.Set("public_id", pubID)
	impRec.Set("company", tenant.Company.Id)
	impRec.Set("account", bankAccountRecordID)
	impRec.Set("source_format", string(plan.format))
	impRec.Set("original_filename", plan.filename)
	impRec.Set("source_sha256", plan.sourceSHA256)
	impRec.Set("size_bytes", plan.sizeBytes)
	impRec.Set("status", plan.status)
	impRec.Set("matched_count", 0)
	impRec.Set("created_count", 0)
	impRec.Set("line_count", 0)
	impRec.Set("duplicate_count", 0)
	impRec.Set("error_message", "")
	if tenant.Principal.Kind == access.ActorStaff {
		impRec.Set("created_by_user", tenant.Principal.ActorID)
	}
	if len(plan.rawBytes) > 0 && impRec.GetString("file") == "" {
		name := strings.TrimSpace(plan.filename)
		if name == "" {
			name = "statement." + string(plan.format)
		}
		stored, fileErr := filesystem.NewFileFromBytes(plan.rawBytes, filepath.Base(name))
		if fileErr != nil {
			return nil, fmt.Errorf("stage original statement file: %w", fileErr)
		}
		impRec.Set("file", stored)
	}
	if linkedProfileID != "" {
		impRec.Set("bank_import_profile", linkedProfileID)
	}

	if plan.status == BankStatementImportStatusNeedsMapping {
		impRec.Set("mapping", nil)
		impRec.Set("parse_meta", plan.parseMeta)
		if err := txApp.Save(impRec); err != nil {
			return nil, fmt.Errorf("create bank statement import (needs_mapping): %w", err)
		}
		return impRec, nil
	}

	// Save the header first so bank_statement_lines can reference impRec.Id, then
	// persist staged lines and update header counts inside the same transaction.
	if err := txApp.Save(impRec); err != nil {
		return nil, fmt.Errorf("create bank statement import: %w", err)
	}
	if err := applyParsedPlanToImportInTx(txApp, tenant.Company.Id, bankAccountRecordID, accountPublicID, linkedProfileID, impRec, plan); err != nil {
		return nil, err
	}
	return impRec, nil
}

// applyParsedPlanToImportInTx persists parsed lines, classifies duplicates
// identically to Laravel StatementMatcher::committedFingerprints + $seenFingerprints,
// and writes statement header metadata and counts on impRec.
func applyParsedPlanToImportInTx(
	txApp core.App,
	companyID string,
	bankAccountRecordID string,
	accountPublicID int64,
	linkedProfileID string,
	impRec *core.Record,
	plan stagedParsePlan,
) error {
	committedSet, err := loadCommittedFingerprintsInTx(txApp, companyID, bankAccountRecordID, impRec.Id)
	if err != nil {
		return err
	}

	txns := plan.statement.Transactions
	fingerprints := make([]string, len(txns))
	orderIdx := make([]int, len(txns))
	for i, txn := range txns {
		fingerprints[i] = bankstatement.Fingerprint(
			accountPublicID,
			txn.Date,
			txn.AmountCents,
			txn.Description,
			txn.ExternalID,
		)
		orderIdx[i] = i
	}

	// Match Laravel StatementMatcher::match() ordering:
	//   $import->lines()->orderBy('txn_date')->orderBy('id')->get()
	// The first occurrence of a fingerprint in (txn_date ASC, file order ASC)
	// stays active (unmatched) if not already in a committed import for this
	// bank account; any subsequent occurrence of the exact same fingerprint is
	// flagged duplicate.
	sort.Slice(orderIdx, func(a, b int) bool {
		ia, ib := orderIdx[a], orderIdx[b]
		if txns[ia].Date != txns[ib].Date {
			return txns[ia].Date < txns[ib].Date
		}
		return ia < ib
	})

	isDuplicate := make([]bool, len(txns))
	duplicateCount := 0
	for _, idx := range orderIdx {
		fp := fingerprints[idx]
		if _, seen := committedSet[fp]; seen {
			isDuplicate[idx] = true
			duplicateCount++
			continue
		}
		committedSet[fp] = struct{}{}
	}

	linesCol, err := txApp.FindCollectionByNameOrId(CollectionBankStatementLines)
	if err != nil {
		return fmt.Errorf("load %s collection: %w", CollectionBankStatementLines, err)
	}

	for i, txn := range txns {
		linePubID, seqErr := NextSequence(txApp, SequenceScopePublicBankStatementLines)
		if seqErr != nil {
			return seqErr
		}

		lineRec := core.NewRecord(linesCol)
		lineRec.Set("public_id", linePubID)
		lineRec.Set("company", companyID)
		lineRec.Set("bank_statement_import", impRec.Id)
		lineRec.Set("account", bankAccountRecordID)
		lineRec.Set("line_order", i)
		lineRec.Set("txn_date", txn.Date)
		lineRec.Set("amount_cents", txn.AmountCents)
		lineRec.Set("description", truncateRunes(txn.Description, maxLongTextBytes))
		lineRec.Set("check_number", truncateRunes(strings.TrimSpace(txn.CheckNumber), bankStatementMaxShortFieldRunes))
		lineRec.Set("reference", "")
		lineRec.Set("external_id", truncateRunes(strings.TrimSpace(txn.ExternalID), bankStatementMaxShortFieldRunes))
		lineRec.Set("fingerprint", fingerprints[i])
		if txn.BalanceCents != nil {
			lineRec.Set("has_balance", true)
			lineRec.Set("balance_cents", *txn.BalanceCents)
		} else {
			lineRec.Set("has_balance", false)
			lineRec.Set("balance_cents", int64(0))
		}
		if len(txn.Raw) > 0 {
			lineRec.Set("raw", boundRawLineMap(txn.Raw))
		} else {
			lineRec.Set("raw", nil)
		}

		lineRec.Set("has_match_confidence", false)
		lineRec.Set("match_confidence", 0)
		if isDuplicate[i] {
			lineRec.Set("match_status", StatementLineMatchStatusDuplicate)
			lineRec.Set("match_reason", bankStatementDuplicateReason)
		} else {
			lineRec.Set("match_status", StatementLineMatchStatusUnmatched)
			lineRec.Set("match_reason", "")
		}

		if err := txApp.Save(lineRec); err != nil {
			return fmt.Errorf("save bank statement line %d: %w", i, err)
		}
	}

	if linkedProfileID != "" {
		impRec.Set("bank_import_profile", linkedProfileID)
	} else {
		impRec.Set("bank_import_profile", "")
	}
	impRec.Set("status", plan.status)
	impRec.Set("statement_begin_date", plan.statement.BeginDate)
	impRec.Set("statement_end_date", plan.statement.EndDate)
	if plan.statement.BeginBalanceCents != nil {
		impRec.Set("has_statement_begin_balance", true)
		impRec.Set("statement_begin_balance_cents", *plan.statement.BeginBalanceCents)
	} else {
		impRec.Set("has_statement_begin_balance", false)
		impRec.Set("statement_begin_balance_cents", int64(0))
	}
	if plan.statement.EndBalanceCents != nil {
		impRec.Set("has_statement_end_balance", true)
		impRec.Set("statement_end_balance_cents", *plan.statement.EndBalanceCents)
	} else {
		impRec.Set("has_statement_end_balance", false)
		impRec.Set("statement_end_balance_cents", int64(0))
	}
	if plan.resolvedMapping != nil {
		impRec.Set("mapping", *plan.resolvedMapping)
	} else {
		impRec.Set("mapping", nil)
	}
	impRec.Set("parse_meta", plan.parseMeta)
	impRec.Set("line_count", len(txns))
	impRec.Set("matched_count", 0)
	impRec.Set("created_count", 0)
	impRec.Set("duplicate_count", duplicateCount)
	impRec.Set("error_message", "")

	if err := txApp.Save(impRec); err != nil {
		return fmt.Errorf("update staged bank statement import: %w", err)
	}
	return nil
}

func loadCommittedFingerprintsInTx(
	txApp core.App,
	companyID string,
	bankAccountRecordID string,
	excludeImportRecordID string,
) (map[string]struct{}, error) {
	var fps []string
	if err := txApp.DB().NewQuery(`
		SELECT DISTINCT l.fingerprint
		FROM ` + CollectionBankStatementLines + ` AS l
		INNER JOIN ` + CollectionBankStatementImports + ` AS i
		        ON i.id = l.bank_statement_import
		       AND i.company = l.company
		WHERE l.company = {:company}
		  AND l.account = {:account}
		  AND i.status = {:status}
		  AND l.bank_statement_import != {:exclude}
	`).Bind(dbx.Params{
		"company": companyID,
		"account": bankAccountRecordID,
		"status":  BankStatementImportStatusCommitted,
		"exclude": excludeImportRecordID,
	}).Column(&fps); err != nil {
		return nil, fmt.Errorf("query committed bank statement fingerprints: %w", err)
	}

	out := make(map[string]struct{}, len(fps))
	for _, fp := range fps {
		if fp != "" {
			out[fp] = struct{}{}
		}
	}
	return out, nil
}

func deleteImportLinesInTx(txApp core.App, companyID, importRecordID string) error {
	existing, err := txApp.FindRecordsByFilter(
		CollectionBankStatementLines,
		"company = {:company} && bank_statement_import = {:imp}",
		"",
		0,
		0,
		dbx.Params{"company": companyID, "imp": importRecordID},
	)
	if err != nil {
		return fmt.Errorf("load prior bank statement lines: %w", err)
	}
	for _, rec := range existing {
		if err := txApp.Delete(rec); err != nil {
			return fmt.Errorf("delete prior bank statement line %s: %w", rec.Id, err)
		}
	}
	return nil
}

// ---------------------------------------------------------------------------
// Queries & projections
// ---------------------------------------------------------------------------

func findBankImportProfileByPublicID(app core.App, companyID string, publicID int64) (*core.Record, error) {
	if publicID <= 0 || publicID > MaxSafeCents {
		return nil, ErrBankImportProfileNotFound
	}
	rec, err := app.FindFirstRecordByFilter(
		CollectionBankImportProfiles,
		"company = {:company} && public_id = {:id}",
		dbx.Params{"company": companyID, "id": publicID},
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrBankImportProfileNotFound
		}
		return nil, fmt.Errorf("lookup bank import profile %d: %w", publicID, err)
	}
	return rec, nil
}

func findApplicableBankImportProfileByPublicID(
	app core.App,
	companyID string,
	accountRecordID string,
	format bankstatement.Format,
	publicID int64,
) (*core.Record, error) {
	rec, err := findBankImportProfileByPublicID(app, companyID, publicID)
	if err != nil {
		return nil, err
	}
	if acc := rec.GetString("account"); acc != "" && acc != accountRecordID {
		return nil, ErrBankImportProfileNotFound
	}
	if bankstatement.Format(rec.GetString("source_format")) != format {
		return nil, fmt.Errorf("%w: bank import profile %d format %q does not match %q", ErrInvalidBankStatementImport, publicID, rec.GetString("source_format"), format)
	}
	return rec, nil
}

func findMatchingBankImportProfile(
	app core.App,
	companyID string,
	accountRecordID string,
	format bankstatement.Format,
	headerSignature string,
) (*core.Record, error) {
	if headerSignature == "" {
		return nil, nil
	}
	recs, err := app.FindRecordsByFilter(
		CollectionBankImportProfiles,
		"company = {:company} && source_format = {:format} && header_signature = {:sig} && (account = '' || account = {:account})",
		"-last_used_at,-public_id",
		1,
		0,
		dbx.Params{
			"company": companyID,
			"format":  string(format),
			"sig":     headerSignature,
			"account": accountRecordID,
		},
	)
	if err != nil {
		return nil, fmt.Errorf("lookup bank import profile by header signature: %w", err)
	}
	if len(recs) == 0 {
		return nil, nil
	}
	return recs[0], nil
}

func findBankStatementImportByPublicID(app core.App, companyID string, publicID int64) (*core.Record, error) {
	if publicID <= 0 || publicID > MaxSafeCents {
		return nil, ErrBankStatementImportNotFound
	}
	rec, err := app.FindFirstRecordByFilter(
		CollectionBankStatementImports,
		"company = {:company} && public_id = {:id}",
		dbx.Params{"company": companyID, "id": publicID},
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrBankStatementImportNotFound
		}
		return nil, fmt.Errorf("lookup bank statement import %d: %w", publicID, err)
	}
	return rec, nil
}

func decodeProfileMapping(rec *core.Record) (bankstatement.ColumnMapping, string, error) {
	raw := strings.TrimSpace(rec.GetString("mapping"))
	if raw == "" || raw == "null" {
		return bankstatement.ColumnMapping{}, "", fmt.Errorf("%w: profile mapping is empty", ErrInvalidBankStatementImport)
	}
	var m bankstatement.ColumnMapping
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		return bankstatement.ColumnMapping{}, "", fmt.Errorf("decode bank import profile mapping: %w", err)
	}
	norm := m.Normalized()
	canonical, err := json.Marshal(norm)
	if err != nil {
		return bankstatement.ColumnMapping{}, "", fmt.Errorf("marshal canonical profile mapping: %w", err)
	}
	return norm, string(canonical), nil
}

func buildBankImportProfileResult(app core.App, companyID string, rec *core.Record) (BankImportProfileResult, error) {
	pubID, err := int64FromRecord(rec, "public_id")
	if err != nil {
		return BankImportProfileResult{}, err
	}
	usage, err := int64FromRecord(rec, "usage_count")
	if err != nil {
		return BankImportProfileResult{}, err
	}
	mapping, _, err := decodeProfileMapping(rec)
	if err != nil {
		return BankImportProfileResult{}, err
	}
	return BankImportProfileResult{
		ID:              pubID,
		RecordID:        rec.Id,
		AccountID:       optionalRecordPublicID(app, CollectionAccounts, companyID, rec.GetString("account")),
		Name:            rec.GetString("name"),
		SourceFormat:    bankstatement.Format(rec.GetString("source_format")),
		Mapping:         mapping,
		HeaderSignature: rec.GetString("header_signature"),
		UsageCount:      usage,
		LastUsedAt:      rec.GetString("last_used_at"),
		CreatedByUser:   rec.GetString("created_by_user"),
	}, nil
}

func buildBankStatementImportSummary(app core.App, companyID string, rec *core.Record) (BankStatementImportSummary, error) {
	pubID, err := int64FromRecord(rec, "public_id")
	if err != nil {
		return BankStatementImportSummary{}, err
	}
	accPubID := optionalRecordPublicID(app, CollectionAccounts, companyID, rec.GetString("account"))
	var accountID int64
	if accPubID != nil {
		accountID = *accPubID
	}
	begBal, err := optionalCentsFromRecord(rec, "has_statement_begin_balance", "statement_begin_balance_cents")
	if err != nil {
		return BankStatementImportSummary{}, err
	}
	endBal, err := optionalCentsFromRecord(rec, "has_statement_end_balance", "statement_end_balance_cents")
	if err != nil {
		return BankStatementImportSummary{}, err
	}
	lineCount, err := int64FromRecord(rec, "line_count")
	if err != nil {
		return BankStatementImportSummary{}, err
	}
	matchedCount, err := int64FromRecord(rec, "matched_count")
	if err != nil {
		return BankStatementImportSummary{}, err
	}
	createdCount, err := int64FromRecord(rec, "created_count")
	if err != nil {
		return BankStatementImportSummary{}, err
	}
	dupCount, err := int64FromRecord(rec, "duplicate_count")
	if err != nil {
		return BankStatementImportSummary{}, err
	}

	return BankStatementImportSummary{
		ID:                         pubID,
		AccountID:                  accountID,
		BankReconciliationID:       optionalRecordPublicID(app, CollectionBankReconciliations, companyID, rec.GetString("bank_reconciliation")),
		BankImportProfileID:        optionalRecordPublicID(app, CollectionBankImportProfiles, companyID, rec.GetString("bank_import_profile")),
		SourceFormat:               bankstatement.Format(rec.GetString("source_format")),
		OriginalFilename:           rec.GetString("original_filename"),
		OriginalFile:               strings.TrimSpace(rec.GetString("file")) != "",
		Status:                     rec.GetString("status"),
		StatementBeginDate:         rec.GetString("statement_begin_date"),
		StatementEndDate:           rec.GetString("statement_end_date"),
		StatementBeginBalanceCents: begBal,
		StatementEndBalanceCents:   endBal,
		LineCount:                  int(lineCount),
		MatchedCount:               int(matchedCount),
		CreatedCount:               int(createdCount),
		DuplicateCount:             int(dupCount),
		ErrorMessage:               rec.GetString("error_message"),
		Created:                    rec.GetString("created"),
	}, nil
}

func buildBankStatementImportResult(app core.App, companyID string, rec *core.Record) (BankStatementImportResult, error) {
	summary, err := buildBankStatementImportSummary(app, companyID, rec)
	if err != nil {
		return BankStatementImportResult{}, err
	}
	sizeBytes, err := int64FromRecord(rec, "size_bytes")
	if err != nil {
		return BankStatementImportResult{}, err
	}

	var mappingPtr *bankstatement.ColumnMapping
	if rawMapping := strings.TrimSpace(rec.GetString("mapping")); rawMapping != "" && rawMapping != "null" {
		var m bankstatement.ColumnMapping
		if err := json.Unmarshal([]byte(rawMapping), &m); err != nil {
			return BankStatementImportResult{}, fmt.Errorf("decode import mapping: %w", err)
		}
		mappingPtr = &m
	}

	var meta BankStatementImportParseMeta
	if rawMeta := strings.TrimSpace(rec.GetString("parse_meta")); rawMeta != "" && rawMeta != "null" {
		if err := json.Unmarshal([]byte(rawMeta), &meta); err != nil {
			return BankStatementImportResult{}, fmt.Errorf("decode import parse_meta: %w", err)
		}
	}

	lineRecs, err := app.FindRecordsByFilter(
		CollectionBankStatementLines,
		"company = {:company} && bank_statement_import = {:imp}",
		"line_order,public_id",
		0,
		0,
		dbx.Params{"company": companyID, "imp": rec.Id},
	)
	if err != nil {
		return BankStatementImportResult{}, fmt.Errorf("load bank statement lines: %w", err)
	}

	lines := make([]BankStatementLineResult, 0, len(lineRecs))
	for _, lr := range lineRecs {
		lineRes, err := buildBankStatementLineResult(app, companyID, summary.ID, summary.AccountID, lr)
		if err != nil {
			return BankStatementImportResult{}, err
		}
		lines = append(lines, lineRes)
	}

	return BankStatementImportResult{
		ID:                         summary.ID,
		RecordID:                   rec.Id,
		AccountID:                  summary.AccountID,
		BankReconciliationID:       summary.BankReconciliationID,
		BankImportProfileID:        summary.BankImportProfileID,
		SourceFormat:               summary.SourceFormat,
		OriginalFilename:           summary.OriginalFilename,
		SourceSHA256:               rec.GetString("source_sha256"),
		SizeBytes:                  sizeBytes,
		OriginalFile:               summary.OriginalFile,
		Status:                     summary.Status,
		MappingSource:              meta.MappingSource,
		StatementBeginDate:         summary.StatementBeginDate,
		StatementEndDate:           summary.StatementEndDate,
		StatementBeginBalanceCents: summary.StatementBeginBalanceCents,
		StatementEndBalanceCents:   summary.StatementEndBalanceCents,
		Mapping:                    mappingPtr,
		ParseMeta:                  meta,
		LineCount:                  summary.LineCount,
		MatchedCount:               summary.MatchedCount,
		CreatedCount:               summary.CreatedCount,
		DuplicateCount:             summary.DuplicateCount,
		ErrorMessage:               summary.ErrorMessage,
		CreatedByUser:              rec.GetString("created_by_user"),
		Lines:                      lines,
	}, nil
}

// ---------------------------------------------------------------------------
// Input validation, metadata shaping, and audit helpers
// ---------------------------------------------------------------------------

func effectiveBankStatementLimits(in bankstatement.Limits) bankstatement.Limits {
	d := bankstatement.DefaultLimits()
	if in.MaxBytes <= 0 {
		in.MaxBytes = d.MaxBytes
	}
	if in.MaxRows <= 0 {
		in.MaxRows = d.MaxRows
	}
	if in.MaxColumns <= 0 {
		in.MaxColumns = d.MaxColumns
	}
	if in.MaxCellBytes <= 0 {
		in.MaxCellBytes = d.MaxCellBytes
	}
	if in.MaxTransactions <= 0 {
		in.MaxTransactions = d.MaxTransactions
	}
	if in.SniffRows <= 0 {
		in.SniffRows = d.SniffRows
	}
	if in.SampleRows <= 0 {
		in.SampleRows = d.SampleRows
	}
	return in
}

func readBoundedStatementInput(r io.Reader, data []byte, maxBytes int64) ([]byte, error) {
	if r == nil && data == nil {
		return nil, fmt.Errorf("%w: statement content is required", ErrInvalidBankStatementImport)
	}
	if r != nil {
		raw, err := io.ReadAll(io.LimitReader(r, maxBytes+1))
		if err != nil {
			return nil, fmt.Errorf("read bank statement content: %w", err)
		}
		if int64(len(raw)) > maxBytes {
			return nil, fmt.Errorf("%w: limit is %d bytes", bankstatement.ErrFileTooLarge, maxBytes)
		}
		if len(raw) == 0 {
			return nil, fmt.Errorf("%w: statement content is empty", ErrInvalidBankStatementImport)
		}
		return raw, nil
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("%w: limit is %d bytes", bankstatement.ErrFileTooLarge, maxBytes)
	}
	if len(data) == 0 {
		return nil, fmt.Errorf("%w: statement content is empty", ErrInvalidBankStatementImport)
	}
	cp := make([]byte, len(data))
	copy(cp, data)
	return cp, nil
}

func sanitizeStatementFilename(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	if strings.ContainsAny(trimmed, "\r\n\x00") {
		return "", &V1FieldErrors{Fields: map[string][]string{
			"original_filename": {"The filename contains invalid control characters."},
		}}
	}
	base := filepath.Base(trimmed)
	if base == "." || base == "/" || base == `\` {
		base = ""
	}
	if utf8.RuneCountInString(base) > bankStatementMaxNameRunes {
		return "", &V1FieldErrors{Fields: map[string][]string{
			"original_filename": {"The filename must not exceed 255 characters."},
		}}
	}
	return base, nil
}

func resolveStatementFormat(explicit bankstatement.Format, filename string) (bankstatement.Format, error) {
	if explicit != "" {
		if !explicit.Valid() {
			return "", fmt.Errorf("%w: unknown format %q", bankstatement.ErrUnsupportedFormat, explicit)
		}
		if filename != "" {
			if ext := filepath.Ext(filename); ext != "" && !bankstatement.IsAllowedUploadExtension(ext) {
				return "", fmt.Errorf("%w: upload extension %q is not allowed", bankstatement.ErrUnsupportedFormat, ext)
			}
		}
		return explicit, nil
	}
	if filename == "" {
		return "", fmt.Errorf("%w: either source_format or original_filename is required", ErrInvalidBankStatementImport)
	}
	ext := filepath.Ext(filename)
	if ext == "" || !bankstatement.IsAllowedUploadExtension(ext) {
		return "", fmt.Errorf("%w: upload extension %q is not allowed", bankstatement.ErrUnsupportedFormat, ext)
	}
	format, ok := bankstatement.FormatFromFilename(filename)
	if !ok {
		return "", fmt.Errorf("%w: unrecognized filename extension %q", bankstatement.ErrUnsupportedFormat, ext)
	}
	return format, nil
}

func validateOptionalIdempotencyKey(rawKey string) error {
	key := strings.TrimSpace(rawKey)
	if key == "" {
		return nil
	}
	if utf8.RuneCountInString(key) > maxIdempotencyKeyRunes || strings.ContainsAny(key, "\r\n\x00,") {
		return fmt.Errorf("%w: invalid idempotency key", ErrInvalidCommand)
	}
	return nil
}

func buildNeedsMappingMeta(probe bankstatement.StatementProbe) BankStatementImportParseMeta {
	return BankStatementImportParseMeta{
		Parser:              "tabular",
		Format:              probe.Format,
		MappingSource:       BankStatementMappingSourceMissing,
		Encoding:            probe.Encoding,
		Delimiter:           probe.Delimiter,
		DateFormatAmbiguous: probe.DateFormatAmbiguous,
		HeaderSignature:     probe.HeaderSignature,
		Headers:             probe.Headers,
		SampleRows:          probe.SampleRows,
		SampledRows:         probe.SampledRows,
		HasMoreRows:         probe.HasMoreRows,
		AIUsed:              false,
		AIUnavailable:       false,
	}
}

func buildParsedMeta(stmt bankstatement.ParsedStatement, mappingSource string) BankStatementImportParseMeta {
	diags := stmt.Meta.Diagnostics
	diagsTotal := len(diags)
	diagsTruncated := false
	if len(diags) > bankStatementMaxDiagnosticsStored {
		diags = diags[:bankStatementMaxDiagnosticsStored]
		diagsTruncated = true
	}

	return BankStatementImportParseMeta{
		Parser:                stmt.Meta.Parser,
		Format:                stmt.Meta.Format,
		MappingSource:         mappingSource,
		Encoding:              stmt.Meta.Encoding,
		Delimiter:             stmt.Meta.Delimiter,
		DateFormat:            stmt.Meta.DateFormat,
		DateFormatAmbiguous:   stmt.Meta.DateFormatAmbiguous,
		DecimalSeparator:      stmt.Meta.DecimalSeparator,
		AmountMode:            stmt.Meta.AmountMode,
		FlipSign:              stmt.Meta.FlipSign,
		HeaderSignature:       stmt.Meta.HeaderSignature,
		TotalRowsRead:         stmt.Meta.TotalRowsRead,
		RowsSkipped:           stmt.Meta.RowsSkipped,
		AIUsed:                stmt.Meta.AIUsed,
		Currency:              stmt.Currency,
		OFXDialect:            stmt.Meta.OFXDialect,
		OFXVersion:            stmt.Meta.OFXVersion,
		BankID:                stmt.Meta.BankID,
		AccountType:           stmt.Meta.AccountType,
		AccountIDLast4:        stmt.Meta.AccountIDLast4,
		IntuitBID:             stmt.Meta.IntuitBID,
		LedgerBalanceAsOf:     stmt.Meta.LedgerBalanceAsOf,
		AvailableBalanceCents: stmt.Meta.AvailableBalanceCents,
		AvailableBalanceAsOf:  stmt.Meta.AvailableBalanceAsOf,
		TransactionMinDate:    stmt.Meta.TransactionMinDate,
		TransactionMaxDate:    stmt.Meta.TransactionMaxDate,
		Diagnostics:           diags,
		DiagnosticsTotal:      diagsTotal,
		DiagnosticsTruncated:  diagsTruncated,
	}
}

func optionalCentsFromRecord(rec *core.Record, hasField, centsField string) (*Cents, error) {
	if !rec.GetBool(hasField) {
		return nil, nil
	}
	v, err := CentsFromRecord(rec.GetFloat(centsField))
	if err != nil {
		return nil, err
	}
	return &v, nil
}

func truncateRunes(s string, maxRunes int) string {
	if maxRunes <= 0 || utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	var b strings.Builder
	count := 0
	for _, r := range s {
		if count >= maxRunes {
			break
		}
		b.WriteRune(r)
		count++
	}
	return b.String()
}

func boundRawLineMap(raw map[string]string) map[string]string {
	if len(raw) == 0 {
		return nil
	}
	encoded, err := json.Marshal(raw)
	if err == nil && len(encoded) <= bankStatementMaxLineRawBytes {
		return raw
	}
	bounded := make(map[string]string, len(raw))
	perVal := max(64, bankStatementMaxLineRawBytes/max(1, len(raw))/2)
	for k, v := range raw {
		bounded[truncateRunes(k, 128)] = truncateRunes(v, perVal)
	}
	return bounded
}

func writeBankStatementAudit(
	txApp core.App,
	tenant *access.AuthorizedTenant,
	nowUTC time.Time,
	resourceType string,
	action string,
	resourceID string,
	payload map[string]any,
) error {
	actorCollection := strings.TrimSpace(tenant.Principal.Collection)
	if actorCollection == "" {
		actorCollection = string(tenant.Principal.Kind)
	}
	if err := audit.Append(txApp, audit.Event{
		RequestDetails:  tenant.Principal.AuditRequest,
		CompanyID:       tenant.Company.Id,
		ActorCollection: actorCollection,
		ActorID:         tenant.Principal.ActorID,
		Action:          action,
		ResourceType:    resourceType,
		ResourceID:      resourceID,
		OccurredAt:      nowUTC,
		Payload:         boundAuditPayload(payload),
	}); err != nil {
		return fmt.Errorf("save bank statement audit row %q: %w", action, err)
	}
	return nil
}
