package ledger

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"

	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
)

const (
	CollectionTaxAgencies = access.CollectionTaxAgencies
	CollectionTaxCodes    = access.CollectionTaxCodes
	CollectionTaxReturns  = access.CollectionTaxReturns

	taxAgencySeqScope = "tax_agencies.public_id"
	taxCodeSeqScope   = "tax_codes.public_id"
	taxReturnSeqScope = "tax_returns.public_id"

	taxReturnPrepared = "prepared"
	taxReturnFiled    = "filed"
	taxReturnVoided   = "voided"

	auditActionTaxAgencyCreated = "tax_agency.created"
	auditActionTaxCodeCreated   = "tax_code.created"
	auditActionTaxReturnFiled   = "tax_return.filed"
	auditActionTaxReturnVoided  = "tax_return.voided"

	auditResourceTaxAgency = "tax_agency"
	auditResourceTaxCode   = "tax_code"
	auditResourceTaxReturn = "tax_return"

	taxSourceKind = "tax_return"

	// chequeTaxSourceKind is the journal_entries.source_kind written by the
	// native cheque poster in v1_banking.go.
	chequeTaxSourceKind = "cheque"
)

// ErrTaxPeriodFiled means a filed tax return already covers the date or period.
var ErrTaxPeriodFiled = errors.New("tax period is already filed")

var taxRatePattern = regexp.MustCompile(`^(?:0|[1-9][0-9]{0,11})(?:\.[0-9]{1,4})?$`)

// taxCodeAppliesToBoth is the Laravel default for a code created by the staff
// portal or a QuickBooks import, which have no applies_to input.
const taxCodeAppliesToBoth = "both"

var taxWriteAuthOptions = access.CompanyAuthOptions{
	AllowedAudiences: []access.ActorKind{
		access.ActorStaff,
		access.ActorAPIKey,
		access.ActorIntegration,
		access.ActorWorker,
	},
	AllSections: []auth.Section{auth.SectionReports},
}

// taxListWriteAuthOptions gates the settings-list screens that own tax
// agencies and tax codes, matching Laravel's Section::forRouteName('lists.*').
var taxListWriteAuthOptions = access.CompanyAuthOptions{
	AllowedAudiences: []access.ActorKind{
		access.ActorStaff,
		access.ActorAPIKey,
		access.ActorIntegration,
		access.ActorWorker,
	},
	AllSections: []auth.Section{auth.SectionLists},
}

// TaxAgencyInput creates one company tax agency.
type TaxAgencyInput struct {
	Name               string `json:"name"`
	RegistrationNumber string `json:"registration_number"`
	LiabilityAccountID int64  `json:"liability_account_id"`
	IsActive           bool   `json:"is_active"`
}

// TaxAgencyResult is the agency projection returned after a save.
type TaxAgencyResult struct {
	ID                 int64  `json:"id"`
	Name               string `json:"name"`
	RegistrationNumber string `json:"registration_number"`
	LiabilityAccountID int64  `json:"liability_account_id"`
	IsActive           bool   `json:"is_active"`
	Created            string `json:"created"`
	Updated            string `json:"updated"`
}

// TaxCodeInput creates one company tax code.
type TaxCodeInput struct {
	TaxAgencyID   int64  `json:"tax_agency_id"`
	Code          string `json:"code"`
	Name          string `json:"name"`
	Rate          string `json:"rate"`
	IsRecoverable bool   `json:"is_recoverable"`
	IsActive      bool   `json:"is_active"`
}

// TaxCodeResult is the tax code projection returned after a save.
type TaxCodeResult struct {
	ID            int64  `json:"id"`
	TaxAgencyID   int64  `json:"tax_agency_id"`
	Code          string `json:"code"`
	Name          string `json:"name"`
	Rate          string `json:"rate"`
	IsRecoverable bool   `json:"is_recoverable"`
	IsActive      bool   `json:"is_active"`
	Created       string `json:"created"`
	Updated       string `json:"updated"`
}

// TaxReturnInput prepares one agency return for an inclusive date range.
// AdjustmentsCents is added to sales tax minus input tax.
type TaxReturnInput struct {
	TaxAgencyID      int64  `json:"tax_agency_id"`
	PeriodStart      string `json:"period_start"`
	PeriodEnd        string `json:"period_end"`
	AdjustmentsCents int64  `json:"adjustments_cents"`
	Notes            string `json:"notes"`
}

// TaxReturnResult is a prepared, filed, or voided tax return.
type TaxReturnResult struct {
	ID               int64  `json:"id"`
	TaxReturnNo      string `json:"tax_return_no,omitempty"`
	TaxAgencyID      int64  `json:"tax_agency_id"`
	PeriodStart      string `json:"period_start"`
	PeriodEnd        string `json:"period_end"`
	Status           string `json:"status"`
	SalesTaxCents    int64  `json:"sales_tax_cents"`
	InputTaxCents    int64  `json:"input_tax_cents"`
	AdjustmentsCents int64  `json:"adjustments_cents"`
	NetTaxCents      int64  `json:"net_tax_cents"`
	Notes            string `json:"notes"`
	JournalEntryID   int64  `json:"journal_entry_id"`
	FiledAt          string `json:"filed_at"`
	Created          string `json:"created"`
	Updated          string `json:"updated"`
}

// SaveTaxAgency allocates a tax agency public id and records an audit row.
func (s *Service) SaveTaxAgency(ctx context.Context, actor *access.Principal, companyID string, input TaxAgencyInput) (TaxAgencyResult, error) {
	var result TaxAgencyResult
	err := s.runTaxTx(ctx, "tax agency save", func(txApp core.App) error {
		var err error
		result, err = s.saveTaxAgencyInTx(txApp, actor, companyID, input)
		return err
	})
	return result, err
}

// SaveTaxCode allocates a tax code public id and records an audit row.
func (s *Service) SaveTaxCode(ctx context.Context, actor *access.Principal, companyID string, input TaxCodeInput) (TaxCodeResult, error) {
	var result TaxCodeResult
	err := s.runTaxTx(ctx, "tax code save", func(txApp core.App) error {
		var err error
		result, err = s.saveTaxCodeInTx(txApp, actor, companyID, input)
		return err
	})
	return result, err
}

// PrepareTaxReturn snapshots sales and input tax for one agency period.
func (s *Service) PrepareTaxReturn(ctx context.Context, actor *access.Principal, companyID string, input TaxReturnInput) (TaxReturnResult, error) {
	var result TaxReturnResult
	err := s.runTaxTx(ctx, "tax return prepare", func(txApp core.App) error {
		var err error
		result, err = s.prepareTaxReturnInTx(txApp, actor, companyID, input)
		return err
	})
	return result, err
}

// FileTaxReturn posts the settlement entry and locks the agency period.
func (s *Service) FileTaxReturn(ctx context.Context, actor *access.Principal, companyID string, returnPublicID int64, settlementAccountPublicID int64) (TaxReturnResult, error) {
	var result TaxReturnResult
	err := s.runTaxTx(ctx, "tax return file", func(txApp core.App) error {
		var err error
		result, err = s.fileTaxReturnInTx(txApp, actor, companyID, returnPublicID, settlementAccountPublicID)
		return err
	})
	return result, err
}

// VoidTaxReturn reverses a filed return and reopens its period.
func (s *Service) VoidTaxReturn(ctx context.Context, actor *access.Principal, companyID string, returnPublicID int64) (TaxReturnResult, error) {
	var result TaxReturnResult
	err := s.runTaxTx(ctx, "tax return void", func(txApp core.App) error {
		var err error
		result, err = s.voidTaxReturnInTx(txApp, actor, companyID, returnPublicID)
		return err
	})
	return result, err
}

// EnsureTaxPeriodNotFiled rejects an entry date covered by a filed return for
// any agency that owns one of the supplied tax codes.
func (s *Service) EnsureTaxPeriodNotFiled(ctx context.Context, actor *access.Principal, companyID string, taxCodePublicIDs []int64, entryDate string) error {
	return s.runTaxTx(ctx, "tax period lock", func(txApp core.App) error {
		return s.ensureTaxPeriodNotFiledInTx(txApp, actor, companyID, taxCodePublicIDs, entryDate)
	})
}

func (s *Service) runTaxTx(ctx context.Context, label string, fn func(txApp core.App) error) error {
	if s == nil || s.app == nil || s.authorizer == nil {
		return access.ErrInvalidActor
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return err
		}
	}
	var lastErr error
	for attempt := 0; attempt < maxTxRetryAttempts; attempt++ {
		if ctx != nil {
			if err := ctx.Err(); err != nil {
				return err
			}
		}
		txErr := s.app.RunInTransaction(func(txApp core.App) error {
			return fn(txApp)
		})
		if txErr == nil {
			return nil
		}
		if isBusyError(txErr) || errors.Is(txErr, errRetryableTxRace) {
			lastErr = txErr
			backoff := time.Duration(attempt%5+1) * time.Millisecond
			if ctx != nil {
				timer := time.NewTimer(backoff)
				select {
				case <-ctx.Done():
					timer.Stop()
					return ctx.Err()
				case <-timer.C:
				}
			} else {
				time.Sleep(backoff)
			}
			continue
		}
		return txErr
	}
	return fmt.Errorf("%s exhausted retries: %w", label, lastErr)
}

func (s *Service) saveTaxAgencyInTx(txApp core.App, actor *access.Principal, companyID string, input TaxAgencyInput) (TaxAgencyResult, error) {
	tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, taxListWriteAuthOptions)
	if err != nil {
		return TaxAgencyResult{}, err
	}
	name, err := cleanTaxText(input.Name, 255, "name")
	if err != nil {
		return TaxAgencyResult{}, err
	}
	registration, err := cleanOptionalTaxText(input.RegistrationNumber, 120, "registration_number")
	if err != nil {
		return TaxAgencyResult{}, err
	}
	account, err := requireCompanyLiabilityAccount(txApp, tenant.Company.Id, input.LiabilityAccountID)
	if err != nil {
		return TaxAgencyResult{}, err
	}
	taken, err := taxNameTaken(txApp, CollectionTaxAgencies, tenant.Company.Id, "name", name)
	if err != nil {
		return TaxAgencyResult{}, err
	}
	if taken {
		return TaxAgencyResult{}, fmt.Errorf("%w: tax agency name already exists", ErrDocumentConflict)
	}
	publicID, err := NextSequence(txApp, taxAgencySeqScope)
	if err != nil {
		return TaxAgencyResult{}, err
	}
	col, err := txApp.FindCollectionByNameOrId(CollectionTaxAgencies)
	if err != nil {
		return TaxAgencyResult{}, err
	}
	rec := core.NewRecord(col)
	rec.Set("public_id", publicID)
	rec.Set("company", tenant.Company.Id)
	rec.Set("name", name)
	rec.Set("registration_number", registration)
	rec.Set("liability_account", account.Id)
	rec.Set("is_active", input.IsActive)
	if err := txApp.Save(rec); err != nil {
		if isUniqueConstraintError(err) {
			if strings.Contains(strings.ToLower(err.Error()), "public_id") {
				return TaxAgencyResult{}, fmt.Errorf("%w: tax agency id insert race: %w", errRetryableTxRace, err)
			}
			return TaxAgencyResult{}, fmt.Errorf("%w: tax agency name already exists", ErrDocumentConflict)
		}
		return TaxAgencyResult{}, fmt.Errorf("save tax agency: %w", err)
	}
	nowUTC := time.Now().UTC()
	if err := writeDocumentAuditRow(txApp, tenant, nowUTC, auditActionTaxAgencyCreated, auditResourceTaxAgency, rec.Id, map[string]any{
		"id":                   publicID,
		"name":                 name,
		"liability_account_id": input.LiabilityAccountID,
	}); err != nil {
		return TaxAgencyResult{}, err
	}
	return taxAgencyResult(txApp, rec), nil
}

func (s *Service) saveTaxCodeInTx(txApp core.App, actor *access.Principal, companyID string, input TaxCodeInput) (TaxCodeResult, error) {
	tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, taxListWriteAuthOptions)
	if err != nil {
		return TaxCodeResult{}, err
	}
	code, err := cleanTaxText(input.Code, 40, "code")
	if err != nil {
		return TaxCodeResult{}, err
	}
	name, err := cleanTaxText(input.Name, 255, "name")
	if err != nil {
		return TaxCodeResult{}, err
	}
	rate := strings.TrimSpace(input.Rate)
	if !taxRatePattern.MatchString(rate) {
		return TaxCodeResult{}, fmt.Errorf("%w: rate must be a non-negative fixed-point decimal", ErrInvalidDecimal)
	}
	agency, err := findCompanyRecordByPublicID(txApp, CollectionTaxAgencies, tenant.Company.Id, input.TaxAgencyID)
	if err != nil {
		if errors.Is(err, ErrDocumentNotFound) {
			return TaxCodeResult{}, fmt.Errorf("%w: tax agency %d was not found", ErrInvalidDocument, input.TaxAgencyID)
		}
		return TaxCodeResult{}, err
	}
	taken, err := taxNameTaken(txApp, CollectionTaxCodes, tenant.Company.Id, "code", code)
	if err != nil {
		return TaxCodeResult{}, err
	}
	if taken {
		return TaxCodeResult{}, fmt.Errorf("%w: tax code already exists", ErrDocumentConflict)
	}
	publicID, err := NextSequence(txApp, taxCodeSeqScope)
	if err != nil {
		return TaxCodeResult{}, err
	}
	col, err := txApp.FindCollectionByNameOrId(CollectionTaxCodes)
	if err != nil {
		return TaxCodeResult{}, err
	}
	rec := core.NewRecord(col)
	rec.Set("public_id", publicID)
	rec.Set("company", tenant.Company.Id)
	rec.Set("tax_agency", agency.Id)
	rec.Set("code", code)
	rec.Set("name", name)
	rec.Set("rate", rate)
	rec.Set("is_recoverable", input.IsRecoverable)
	rec.Set("is_active", input.IsActive)
	// Staff and QuickBooks creates do not send a direction. Laravel's column
	// default is both, and the select is required after the phase-4 widening.
	rec.Set("applies_to", taxCodeAppliesToBoth)
	if err := txApp.Save(rec); err != nil {
		if isUniqueConstraintError(err) {
			if strings.Contains(strings.ToLower(err.Error()), "public_id") {
				return TaxCodeResult{}, fmt.Errorf("%w: tax code id insert race: %w", errRetryableTxRace, err)
			}
			return TaxCodeResult{}, fmt.Errorf("%w: tax code already exists", ErrDocumentConflict)
		}
		return TaxCodeResult{}, fmt.Errorf("save tax code: %w", err)
	}
	nowUTC := time.Now().UTC()
	if err := writeDocumentAuditRow(txApp, tenant, nowUTC, auditActionTaxCodeCreated, auditResourceTaxCode, rec.Id, map[string]any{
		"id":            publicID,
		"code":          code,
		"tax_agency_id": input.TaxAgencyID,
		"rate":          rate,
	}); err != nil {
		return TaxCodeResult{}, err
	}
	return taxCodeResult(txApp, rec), nil
}

func (s *Service) prepareTaxReturnInTx(txApp core.App, actor *access.Principal, companyID string, input TaxReturnInput) (TaxReturnResult, error) {
	tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, taxWriteAuthOptions)
	if err != nil {
		return TaxReturnResult{}, err
	}
	start, end, err := parseTaxPeriod(input.PeriodStart, input.PeriodEnd)
	if err != nil {
		return TaxReturnResult{}, err
	}
	notes, err := cleanOptionalTaxText(input.Notes, maxLongTextBytes, "notes")
	if err != nil {
		return TaxReturnResult{}, err
	}
	if _, err := NewCents(input.AdjustmentsCents); err != nil {
		return TaxReturnResult{}, err
	}
	agency, err := findCompanyRecordByPublicID(txApp, CollectionTaxAgencies, tenant.Company.Id, input.TaxAgencyID)
	if err != nil {
		if errors.Is(err, ErrDocumentNotFound) {
			return TaxReturnResult{}, fmt.Errorf("%w: tax agency %d was not found", ErrInvalidDocument, input.TaxAgencyID)
		}
		return TaxReturnResult{}, err
	}
	overlaps, err := filedReturnOverlaps(txApp, tenant.Company.Id, agency.Id, string(start), string(end), "")
	if err != nil {
		return TaxReturnResult{}, err
	}
	if overlaps {
		return TaxReturnResult{}, ErrTaxPeriodFiled
	}
	sales, inputTax, net, err := computeTaxFigures(txApp, tenant.Company.Id, agency.Id, string(start), string(end), input.AdjustmentsCents)
	if err != nil {
		return TaxReturnResult{}, err
	}
	publicID, err := NextSequence(txApp, taxReturnSeqScope)
	if err != nil {
		return TaxReturnResult{}, err
	}
	col, err := txApp.FindCollectionByNameOrId(CollectionTaxReturns)
	if err != nil {
		return TaxReturnResult{}, err
	}
	rec := core.NewRecord(col)
	rec.Set("public_id", publicID)
	rec.Set("company", tenant.Company.Id)
	rec.Set("tax_agency", agency.Id)
	rec.Set("period_start", string(start))
	rec.Set("period_end", string(end))
	rec.Set("status", taxReturnPrepared)
	rec.Set("sales_tax_cents", sales)
	rec.Set("input_tax_cents", inputTax)
	rec.Set("adjustments_cents", input.AdjustmentsCents)
	rec.Set("net_tax_cents", net)
	rec.Set("notes", notes)
	if err := saveObservedDraft(txApp, tenant, rec, auditResourceTaxReturn); err != nil {
		if isUniqueConstraintError(err) && strings.Contains(strings.ToLower(err.Error()), "public_id") {
			return TaxReturnResult{}, fmt.Errorf("%w: tax return id insert race: %w", errRetryableTxRace, err)
		}
		return TaxReturnResult{}, fmt.Errorf("save tax return: %w", err)
	}
	return taxReturnResult(txApp, rec), nil
}

func (s *Service) fileTaxReturnInTx(txApp core.App, actor *access.Principal, companyID string, returnPublicID int64, settlementAccountPublicID int64) (TaxReturnResult, error) {
	tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, taxWriteAuthOptions)
	if err != nil {
		return TaxReturnResult{}, err
	}
	rec, err := findCompanyRecordByPublicID(txApp, CollectionTaxReturns, tenant.Company.Id, returnPublicID)
	if err != nil {
		return TaxReturnResult{}, err
	}
	if !rec.GetDateTime("deleted_at").IsZero() {
		return TaxReturnResult{}, ErrDocumentNotFound
	}
	if rec.GetString("status") != taxReturnPrepared {
		return TaxReturnResult{}, fmt.Errorf("%w: only a prepared tax return can be filed", ErrDocumentConflict)
	}
	periodEnd, err := ParseDateOnly(rec.GetString("period_end"))
	if err != nil {
		return TaxReturnResult{}, err
	}
	overlaps, err := filedReturnOverlaps(txApp, tenant.Company.Id, rec.GetString("tax_agency"), rec.GetString("period_start"), string(periodEnd), rec.Id)
	if err != nil {
		return TaxReturnResult{}, err
	}
	if overlaps {
		return TaxReturnResult{}, ErrTaxPeriodFiled
	}
	if err := enforceCompanyLockDate(tenant.Company, periodEnd); err != nil {
		return TaxReturnResult{}, err
	}
	agency, err := txApp.FindRecordById(CollectionTaxAgencies, rec.GetString("tax_agency"))
	if err != nil || agency == nil || agency.GetString("company") != tenant.Company.Id {
		return TaxReturnResult{}, fmt.Errorf("%w: tax agency was not found", ErrInvalidDocument)
	}
	liability, err := txApp.FindRecordById(CollectionAccounts, agency.GetString("liability_account"))
	if err != nil || liability == nil || liability.GetString("company") != tenant.Company.Id || !liability.GetBool("is_active") || accountDeleted(liability) {
		return TaxReturnResult{}, fmt.Errorf("%w: tax agency liability account is not available", ErrInvalidDocument)
	}
	settlement, err := findCompanyAccount(txApp, tenant.Company.Id, settlementAccountPublicID)
	if err != nil {
		return TaxReturnResult{}, err
	}
	if settlement == nil || !settlement.GetBool("is_active") {
		return TaxReturnResult{}, fmt.Errorf("%w: settlement account was not found", ErrInvalidDocument)
	}
	net, err := int64FromRecord(rec, "net_tax_cents")
	if err != nil {
		return TaxReturnResult{}, err
	}
	nowUTC := time.Now().UTC()
	var journalID string
	var journalPublicID int64
	if net != 0 {
		amount := net
		var lines []subledgerJournalLine
		if net > 0 {
			lines = []subledgerJournalLine{
				{account: liability, debit: amount, memo: "Tax remittance"},
				{account: settlement, credit: amount, memo: "Tax remittance"},
			}
		} else {
			amount = -net
			lines = []subledgerJournalLine{
				{account: settlement, debit: amount, memo: "Tax refund"},
				{account: liability, credit: amount, memo: "Tax refund"},
			}
		}
		entry, entryPublicID, err := postSubledgerJournalInTx(
			txApp,
			tenant,
			periodEnd,
			fmt.Sprintf("File tax return %d", returnPublicID),
			taxSourceKind,
			rec.Id,
			lines,
			nowUTC,
		)
		if err != nil {
			return TaxReturnResult{}, err
		}
		entry.Set("source_public_id", returnPublicID)
		entry.Set("has_source_public_id", true)
		if err := txApp.Save(entry); err != nil {
			return TaxReturnResult{}, fmt.Errorf("link tax return journal: %w", err)
		}
		journalID = entry.Id
		journalPublicID = entryPublicID
		rec.Set("journal_entry", entry.Id)
	}
	rec.Set("status", taxReturnFiled)
	rec.Set("filed_at", nowUTC)
	if tenant.Principal.Kind == access.ActorStaff {
		rec.Set("filed_by_user", tenant.Principal.ActorID)
	}
	if err := txApp.Save(rec); err != nil {
		return TaxReturnResult{}, fmt.Errorf("file tax return: %w", err)
	}
	if err := writeDocumentAuditRow(txApp, tenant, nowUTC, auditActionTaxReturnFiled, auditResourceTaxReturn, rec.Id, map[string]any{
		"id":                 returnPublicID,
		"status":             taxReturnFiled,
		"net_tax_cents":      net,
		"journal_entry_id":   journalPublicID,
		"journal_entry":      journalID,
		"settlement_account": settlementAccountPublicID,
	}); err != nil {
		return TaxReturnResult{}, err
	}
	return taxReturnResult(txApp, rec), nil
}

func (s *Service) voidTaxReturnInTx(txApp core.App, actor *access.Principal, companyID string, returnPublicID int64) (TaxReturnResult, error) {
	tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, taxWriteAuthOptions)
	if err != nil {
		return TaxReturnResult{}, err
	}
	rec, err := findCompanyRecordByPublicID(txApp, CollectionTaxReturns, tenant.Company.Id, returnPublicID)
	if err != nil {
		return TaxReturnResult{}, err
	}
	if !rec.GetDateTime("deleted_at").IsZero() {
		return TaxReturnResult{}, ErrDocumentNotFound
	}
	if rec.GetString("status") != taxReturnFiled {
		return TaxReturnResult{}, fmt.Errorf("%w: only a filed tax return can be voided", ErrDocumentConflict)
	}
	nowUTC := time.Now().UTC()
	if journalID := rec.GetString("journal_entry"); journalID != "" {
		if _, err := voidSubledgerJournalInTx(txApp, tenant, journalID, fmt.Sprintf("Void tax return %d", returnPublicID), nowUTC); err != nil {
			return TaxReturnResult{}, err
		}
	}
	rec.Set("status", taxReturnVoided)
	stampDocumentVoid(rec, tenant, nowUTC)
	if err := txApp.Save(rec); err != nil {
		return TaxReturnResult{}, fmt.Errorf("void tax return: %w", err)
	}
	if err := writeDocumentAuditRow(txApp, tenant, nowUTC, auditActionTaxReturnVoided, auditResourceTaxReturn, rec.Id, map[string]any{
		"id":     returnPublicID,
		"status": taxReturnVoided,
	}); err != nil {
		return TaxReturnResult{}, err
	}
	return taxReturnResult(txApp, rec), nil
}

func (s *Service) ensureTaxPeriodNotFiledInTx(txApp core.App, actor *access.Principal, companyID string, taxCodePublicIDs []int64, entryDate string) error {
	tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, taxWriteAuthOptions)
	if err != nil {
		return err
	}
	parsed, err := ParseDateOnly(strings.TrimSpace(entryDate))
	if err != nil {
		return err
	}
	seen := make(map[int64]struct{}, len(taxCodePublicIDs))
	for _, publicID := range taxCodePublicIDs {
		if publicID < 1 {
			continue
		}
		if _, ok := seen[publicID]; ok {
			continue
		}
		seen[publicID] = struct{}{}
		code, err := findCompanyRecordByPublicID(txApp, CollectionTaxCodes, tenant.Company.Id, publicID)
		if err != nil {
			if errors.Is(err, ErrDocumentNotFound) {
				continue
			}
			return err
		}
		covered, err := filedReturnCoversDate(txApp, tenant.Company.Id, code.GetString("tax_agency"), string(parsed))
		if err != nil {
			return err
		}
		if covered {
			return ErrTaxPeriodFiled
		}
	}
	return nil
}

func computeTaxFigures(txApp core.App, companyID, agencyID, start, end string, adjustments int64) (sales, inputTax, net int64, err error) {
	invoiceTax, err := sumTaxCents(txApp, `
		SELECT tax_cents AS cents
		FROM `+CollectionInvoices+`
		WHERE company = {:company}
		  AND status = 'posted'
		  AND deleted_at = ''
		  AND invoice_date >= {:start}
		  AND invoice_date <= {:end}
	`, dbx.Params{"company": companyID, "start": start, "end": end})
	if err != nil {
		return 0, 0, 0, err
	}
	creditTax, err := sumTaxCents(txApp, `
		SELECT tax_cents AS cents
		FROM `+CollectionCreditMemos+`
		WHERE company = {:company}
		  AND status = 'posted'
		  AND deleted_at = ''
		  AND credit_memo_date >= {:start}
		  AND credit_memo_date <= {:end}
	`, dbx.Params{"company": companyID, "start": start, "end": end})
	if err != nil {
		return 0, 0, 0, err
	}
	// The legacy bill writer has no agency tax code. Preserve its existing
	// home-currency behavior without treating an uncoded foreign tax amount
	// as home currency on the return.
	billTax, err := sumTaxCents(txApp, `
		SELECT CASE WHEN EXISTS (SELECT 1 FROM bill_lines entry WHERE entry.bill = bill.id AND entry.company = bill.company)
			THEN COALESCE((
				SELECT SUM(entry.line_tax_cents) FROM bill_lines entry
				WHERE entry.bill = bill.id AND entry.company = bill.company AND entry.tax_code = ''
			), 0) ELSE bill.tax_cents END AS cents
		FROM `+CollectionBills+` AS bill
		JOIN companies AS company ON company.id = bill.company
		WHERE bill.company = {:company}
		  AND bill.status = 'posted'
		  AND bill.deleted_at = ''
		  AND bill.bill_date BETWEEN {:start} AND {:end}
		  AND (bill.currency_code = '' OR bill.currency_code = COALESCE(NULLIF(company.currency_code, ''), 'USD'))
	`, dbx.Params{"company": companyID, "start": start, "end": end})
	if err != nil {
		return 0, 0, 0, err
	}
	attributedBillTax, err := sumTaxCents(txApp, `
		SELECT line.debit_cents - line.credit_cents AS cents
		FROM journal_lines line
		JOIN journal_entries entry ON entry.id = line.journal_entry AND entry.company = line.company
		JOIN bills bill ON bill.public_id = entry.source_public_id AND bill.company = entry.company
		  AND entry.has_source_public_id = 1
		WHERE line.company = {:company} AND line.tax_agency = {:agency}
		  AND entry.source_kind = 'bill' AND entry.is_posted = 1 AND line.is_posted = 1
		  AND bill.status IN ('posted', 'partial', 'paid', 'voided') AND bill.deleted_at = ''
		  AND entry.entry_date BETWEEN {:start} AND {:end}
	`, dbx.Params{"company": companyID, "agency": agencyID, "start": start, "end": end})
	if err != nil {
		return 0, 0, 0, err
	}
	billCents, err := Cents(billTax).Add(Cents(attributedBillTax))
	if err != nil {
		return 0, 0, 0, err
	}
	billTax = int64(billCents)

	// Cheque ITCs and expense ITCs follow the agency's posted home-currency
	// journal amounts, not a line's foreign tax_cents. Both original and
	// reversal postings are selected on their own entry dates, so a reversal
	// affects the period when it posts. Because each query is scoped to the
	// agency's payable account, two agencies stay distinct and non-recoverable
	// tax (which the books gross up into the expense leg) never leaks in.
	// The older SaveCheque writer carries no tax code and posts its tax to the
	// system tax payable account, so this agency-scoped selector leaves it out.
	chequeTax, err := sumAgencyPostingTax(txApp, companyID, agencyID, start, end, agencyPostingSource{
		kind:         chequeTaxSourceKind,
		table:        CollectionCheques,
		postedStatus: "posted",
		voidStatus:   "voided",
	})
	if err != nil {
		return 0, 0, 0, err
	}
	expenseTax, err := sumAgencyPostingTax(txApp, companyID, agencyID, start, end, agencyPostingSource{
		kind:         ExpenseSourceKind,
		table:        CollectionExpenses,
		postedStatus: "posted",
		voidStatus:   "void",
	})
	if err != nil {
		return 0, 0, 0, err
	}
	salesCents, err := Cents(invoiceTax).Add(Cents(-creditTax))
	if err != nil {
		return 0, 0, 0, err
	}
	inputCents, err := Cents(billTax).Add(Cents(chequeTax))
	if err != nil {
		return 0, 0, 0, err
	}
	inputCents, err = inputCents.Add(Cents(expenseTax))
	if err != nil {
		return 0, 0, 0, err
	}
	adj, err := NewCents(adjustments)
	if err != nil {
		return 0, 0, 0, err
	}
	netCents, err := salesCents.Add(adj)
	if err != nil {
		return 0, 0, 0, err
	}
	netCents, err = netCents.Add(Cents(-inputCents))
	if err != nil {
		return 0, 0, 0, err
	}
	return int64(salesCents), int64(inputCents), int64(netCents), nil
}

func sumTaxCents(txApp core.App, query string, params dbx.Params) (int64, error) {
	var rows []struct {
		Cents float64 `db:"cents"`
	}
	if err := txApp.DB().NewQuery(query).Bind(params).All(&rows); err != nil {
		return 0, err
	}
	var total Cents
	for _, row := range rows {
		cents, err := CentsFromRecord(row.Cents)
		if err != nil {
			return 0, err
		}
		total, err = total.Add(cents)
		if err != nil {
			return 0, err
		}
	}
	return int64(total), nil
}

// agencyPostingSource describes one native document table whose posted journal
// entries put input tax on a tax agency's payable account. Statuses differ
// between the native writers (expenses use "void", cheques "voided").
type agencyPostingSource struct {
	kind         string
	table        string
	postedStatus string
	voidStatus   string
}

// sumAgencyPostingTax sums the posted home-currency journal amounts on one
// agency's payable account for one native document source, mirroring Laravel
// ReportCalculator::salesTaxLines/classifySalesTaxLine for a "paid" source.
//
// The original and its reversal are each selected by their own entry_date, so a
// reversal counts in the period when it posts, not the original's. Debit −
// credit is positive for an input tax credit. Scoping to the selected agency's
// liability_account keeps agencies distinct, and because the books post only
// recoverable tax there, non-recoverable tax (grossed into the expense leg)
// cannot be counted.
func sumAgencyPostingTax(txApp core.App, companyID, agencyID, start, end string, source agencyPostingSource) (int64, error) {
	// A cheque or expense that only moves money to or from a tax payable is
	// a remittance. Classify reversals using the original journal's shape.
	return sumTaxCents(txApp, `
		WITH source_postings AS (
			SELECT original.id AS entry, original.id AS origin
			FROM `+source.table+` AS doc
			JOIN `+CollectionJournalEntries+` AS original
			  ON original.id = doc.journal_entry AND original.company = doc.company
			WHERE doc.company = {:company} AND doc.deleted_at = ''
			  AND doc.status IN ({:posted}, {:void}) AND original.source_kind = {:source}
			UNION ALL
			SELECT reversal.id, original.id
			FROM `+source.table+` AS doc
			JOIN `+CollectionJournalEntries+` AS original
			  ON original.id = doc.journal_entry AND original.company = doc.company
			JOIN `+CollectionJournalEntries+` AS reversal
			  ON reversal.id = original.reversed_by_entry AND reversal.reverses_entry = original.id
			  AND reversal.company = original.company
			WHERE doc.company = {:company} AND doc.deleted_at = ''
			  AND doc.status = {:void} AND original.source_kind = {:source}
		)
		SELECT line.debit_cents - line.credit_cents AS cents
		FROM source_postings AS posting
		JOIN `+CollectionJournalEntries+` AS entry ON entry.id = posting.entry AND entry.company = {:company}
		JOIN `+CollectionJournalLines+` AS line ON line.journal_entry = entry.id AND line.company = entry.company
		JOIN `+CollectionTaxAgencies+` AS agency
		  ON agency.id = {:agency} AND agency.company = entry.company AND agency.liability_account = line.account
		WHERE entry.is_posted = 1 AND line.is_posted = 1
		  AND entry.entry_date BETWEEN {:start} AND {:end}
		  AND NOT (
			EXISTS (
				SELECT 1
				FROM `+CollectionJournalLines+` AS money_line
				JOIN `+CollectionAccounts+` AS money_account
				  ON money_account.id = money_line.account AND money_account.company = entry.company
				WHERE money_line.journal_entry = posting.origin AND money_line.company = entry.company
				  AND money_line.account != agency.liability_account
				  AND money_account.subtype IN ('bank', 'credit_card', 'undeposited_funds')
			)
			AND NOT EXISTS (
				SELECT 1
				FROM `+CollectionJournalLines+` AS other_line
				JOIN `+CollectionAccounts+` AS other_account
				  ON other_account.id = other_line.account AND other_account.company = entry.company
				WHERE other_line.journal_entry = posting.origin AND other_line.company = entry.company
				  AND other_line.account != agency.liability_account
				  AND other_account.subtype NOT IN ('bank', 'credit_card', 'undeposited_funds', 'tax_payable')
			)
		  )
	`, dbx.Params{
		"company": companyID,
		"agency":  agencyID,
		"start":   start,
		"end":     end,
		"source":  source.kind,
		"posted":  source.postedStatus,
		"void":    source.voidStatus,
	})
}

func filedReturnOverlaps(txApp core.App, companyID, agencyID, start, end, exceptID string) (bool, error) {
	var id string
	err := txApp.DB().NewQuery(`
		SELECT id
		FROM ` + CollectionTaxReturns + `
		WHERE company = {:company}
		  AND tax_agency = {:agency}
		  AND status = {:status}
		  AND deleted_at = ''
		  AND period_start <= {:end}
		  AND period_end >= {:start}
		  AND id != {:except}
		LIMIT 1
	`).Bind(dbx.Params{
		"company": companyID,
		"agency":  agencyID,
		"status":  taxReturnFiled,
		"start":   start,
		"end":     end,
		"except":  exceptID,
	}).Row(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return id != "", nil
}

func filedReturnCoversDate(txApp core.App, companyID, agencyID, entryDate string) (bool, error) {
	return filedReturnOverlaps(txApp, companyID, agencyID, entryDate, entryDate, "")
}

func requireCompanyLiabilityAccount(txApp core.App, companyID string, publicID int64) (*core.Record, error) {
	account, err := findCompanyAccount(txApp, companyID, publicID)
	if err != nil {
		return nil, err
	}
	if account == nil || !account.GetBool("is_active") || account.GetString("type") != "liability" {
		return nil, fmt.Errorf("%w: liability_account_id must be an active company liability account", ErrInvalidDocument)
	}
	return account, nil
}

func taxNameTaken(txApp core.App, collection, companyID, column, value string) (bool, error) {
	if column != "name" && column != "code" {
		return false, fmt.Errorf("%w: unsupported uniqueness column", ErrInvalidDocument)
	}
	var id string
	err := txApp.DB().NewQuery(`
		SELECT id
		FROM ` + collection + `
		WHERE company = {:company} AND LOWER(` + column + `) = LOWER({:value})
		LIMIT 1
	`).Bind(dbx.Params{"company": companyID, "value": value}).Row(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return id != "", nil
}

func parseTaxPeriod(startRaw, endRaw string) (DateOnly, DateOnly, error) {
	start, err := ParseDateOnly(strings.TrimSpace(startRaw))
	if err != nil {
		return "", "", fmt.Errorf("%w: period_start", ErrInvalidDate)
	}
	end, err := ParseDateOnly(strings.TrimSpace(endRaw))
	if err != nil {
		return "", "", fmt.Errorf("%w: period_end", ErrInvalidDate)
	}
	if string(start) > string(end) {
		return "", "", fmt.Errorf("%w: period_start is after period_end", ErrInvalidDocument)
	}
	return start, end, nil
}

func cleanTaxText(value string, maxRunes int, label string) (string, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return "", fmt.Errorf("%w: %s is required", ErrInvalidDocument, label)
	}
	return cleanOptionalTaxText(value, maxRunes, label)
}

func cleanOptionalTaxText(value string, maxRunes int, label string) (string, error) {
	value = strings.TrimSpace(value)
	if utf8.RuneCountInString(value) > maxRunes {
		return "", fmt.Errorf("%w: %s is too long", ErrInvalidDocument, label)
	}
	if strings.ContainsAny(value, "\r\n\x00") {
		return "", fmt.Errorf("%w: %s contains control characters", ErrInvalidDocument, label)
	}
	return value, nil
}

func taxAgencyResult(txApp core.App, rec *core.Record) TaxAgencyResult {
	return TaxAgencyResult{
		ID:                 int64(rec.GetFloat("public_id")),
		Name:               rec.GetString("name"),
		RegistrationNumber: rec.GetString("registration_number"),
		LiabilityAccountID: lookupRecordPublicID(txApp, CollectionAccounts, rec.GetString("liability_account")),
		IsActive:           rec.GetBool("is_active"),
		Created:            rec.GetDateTime("created").String(),
		Updated:            rec.GetDateTime("updated").String(),
	}
}

func taxCodeResult(txApp core.App, rec *core.Record) TaxCodeResult {
	return TaxCodeResult{
		ID:            int64(rec.GetFloat("public_id")),
		TaxAgencyID:   lookupRecordPublicID(txApp, CollectionTaxAgencies, rec.GetString("tax_agency")),
		Code:          rec.GetString("code"),
		Name:          rec.GetString("name"),
		Rate:          rec.GetString("rate"),
		IsRecoverable: rec.GetBool("is_recoverable"),
		IsActive:      rec.GetBool("is_active"),
		Created:       rec.GetDateTime("created").String(),
		Updated:       rec.GetDateTime("updated").String(),
	}
}

func taxReturnResult(txApp core.App, rec *core.Record) TaxReturnResult {
	filedAt := ""
	if !rec.GetDateTime("filed_at").IsZero() {
		filedAt = rec.GetDateTime("filed_at").String()
	}
	return TaxReturnResult{
		ID:               int64(rec.GetFloat("public_id")),
		TaxAgencyID:      lookupRecordPublicID(txApp, CollectionTaxAgencies, rec.GetString("tax_agency")),
		PeriodStart:      rec.GetString("period_start"),
		PeriodEnd:        rec.GetString("period_end"),
		Status:           rec.GetString("status"),
		SalesTaxCents:    int64(rec.GetFloat("sales_tax_cents")),
		InputTaxCents:    int64(rec.GetFloat("input_tax_cents")),
		AdjustmentsCents: int64(rec.GetFloat("adjustments_cents")),
		NetTaxCents:      int64(rec.GetFloat("net_tax_cents")),
		Notes:            rec.GetString("notes"),
		JournalEntryID:   lookupRecordPublicID(txApp, CollectionJournalEntries, rec.GetString("journal_entry")),
		FiledAt:          filedAt,
		Created:          rec.GetDateTime("created").String(),
		Updated:          rec.GetDateTime("updated").String(),
	}
}
