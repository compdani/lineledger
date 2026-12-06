package ledger

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"slices"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/audit"
	"github.com/compdani/lineledger/internal/auth"
)

const (
	// CollectionBankReconciliations is the locked PocketBase collection storing
	// bank and credit-card reconciliation sessions.
	CollectionBankReconciliations = "bank_reconciliations"

	// SequenceScopePublicBankReconciliations allocates global public IDs for
	// bank_reconciliations records.
	SequenceScopePublicBankReconciliations = "bank_reconciliations.public_id"

	// BankReconciliation status values mirroring App\Enums\BankReconciliationStatus.
	BankReconciliationStatusInProgress = "in_progress"
	BankReconciliationStatusCompleted  = "completed"

	// BankReconciliationSourceKind is the journal_entries.source_kind written on
	// service-charge and interest-earned entries posted during reconciliation.
	BankReconciliationSourceKind = "bank_reconciliation"

	// BankReconciliationMaxMarkedLines matches UpdateBankReconciliationRequest's max:100000.
	BankReconciliationMaxMarkedLines = 100000

	// BankReconciliationMaxCents matches StoreBankReconciliationRequest's min/max bounds.
	BankReconciliationMaxCents = int64(999_999_999_999)

	bankReconciliationQueryChunkSize = 400

	auditResourceBankReconciliation             = "bank_reconciliation"
	auditActionBankReconciliationStarted        = "bank_reconciliation.started"
	auditActionBankReconciliationUpdated        = "bank_reconciliation.updated"
	auditActionBankReconciliationDetailsUpdated = "bank_reconciliation.details_updated"
	auditActionBankReconciliationCompleted      = "bank_reconciliation.completed"
	auditActionBankReconciliationCancelled      = "bank_reconciliation.cancelled"
	auditActionBankReconciliationUndone         = "bank_reconciliation.undone"
)

var (
	// ErrBankReconciliationNotFound is returned when a reconciliation does not
	// exist in the caller's company.
	ErrBankReconciliationNotFound = errors.New("bank reconciliation not found")

	// ErrBankReconciliationConflict is returned when an operation is disallowed
	// in the reconciliation's current lifecycle status.
	ErrBankReconciliationConflict = errors.New("bank reconciliation conflict")

	// ErrBankReconciliationAlreadyInProgress is returned when starting a second
	// in-progress reconciliation on the same bank or credit-card account.
	ErrBankReconciliationAlreadyInProgress = errors.New("account already has an in-progress reconciliation")

	// ErrBankReconciliationNotLatest is returned when attempting to undo a
	// completed reconciliation that is not the latest completed one for its account.
	ErrBankReconciliationNotLatest = errors.New("only the most recent reconciliation for this account can be undone")

	// ErrBankReconciliationOutOfBalance is returned when attempting to complete
	// a reconciliation whose cleared balance does not match ending_balance_cents.
	ErrBankReconciliationOutOfBalance = errors.New("bank reconciliation is out of balance")

	// ErrInvalidBankReconciliation is returned when reconciliation inputs fail
	// domain validation.
	ErrInvalidBankReconciliation = errors.New("invalid bank reconciliation")

	bankReconciliationReadAuthOptions = access.CompanyAuthOptions{
		AllowedAudiences: []access.ActorKind{
			access.ActorStaff,
			access.ActorAPIKey,
			access.ActorIntegration,
			access.ActorWorker,
		},
		AllSections:    []auth.Section{auth.SectionBanking},
		RequiredScopes: []string{"bank-reconciliations:read"},
	}

	bankReconciliationWriteAuthOptions = access.CompanyAuthOptions{
		AllowedAudiences: []access.ActorKind{
			access.ActorStaff,
			access.ActorAPIKey,
			access.ActorIntegration,
			access.ActorWorker,
		},
		AllSections:    []auth.Section{auth.SectionBanking},
		RequiredScopes: []string{"bank-reconciliations:write"},
	}
)

// BankReconciliationOutOfBalanceError reports the exact cent variance preventing
// completion. Callers mapping to external APIs must not expose DifferenceCents.
type BankReconciliationOutOfBalanceError struct {
	DifferenceCents Cents
}

func (e *BankReconciliationOutOfBalanceError) Error() string {
	return fmt.Sprintf("reconciliation is out of balance by %d cents", e.DifferenceCents)
}

func (e *BankReconciliationOutOfBalanceError) Unwrap() error {
	return ErrBankReconciliationOutOfBalance
}

// BankReconciliationAdjustmentInput describes an optional service-charge or
// interest-earned adjustment entry posted when beginning or editing a session.
// Cents is expressed in the bank account's own currency.
type BankReconciliationAdjustmentInput struct {
	Cents     Cents  `json:"cents"`
	Date      string `json:"date,omitempty"`
	AccountID int64  `json:"account_id"`
}

// BankReconciliationBeginInput opens an in-progress bank reconciliation session.
type BankReconciliationBeginInput struct {
	AccountID          int64                              `json:"account_id"`
	StatementDate      string                             `json:"statement_date"`
	EndingBalanceCents Cents                              `json:"ending_balance_cents"`
	ServiceCharge      *BankReconciliationAdjustmentInput `json:"service_charge,omitempty"`
	InterestEarned     *BankReconciliationAdjustmentInput `json:"interest_earned,omitempty"`
}

// BankReconciliationUpdateDetailsInput updates statement figures and optional
// adjustment entries on an in-progress reconciliation while preserving marked lines.
type BankReconciliationUpdateDetailsInput struct {
	ReconciliationID      int64                              `json:"reconciliation_id"`
	StatementDate         string                             `json:"statement_date"`
	BeginningBalanceCents Cents                              `json:"beginning_balance_cents"`
	EndingBalanceCents    Cents                              `json:"ending_balance_cents"`
	ServiceCharge         *BankReconciliationAdjustmentInput `json:"service_charge,omitempty"`
	InterestEarned        *BankReconciliationAdjustmentInput `json:"interest_earned,omitempty"`
}

// BankReconciliationResult is the transport-agnostic projection of one bank
// reconciliation session including exact cleared-balance and difference figures.
type BankReconciliationResult struct {
	ID                      int64   `json:"id"`
	RecordID                string  `json:"-"`
	AccountID               int64   `json:"account_id"`
	StatementDate           string  `json:"statement_date"`
	BeginningBalanceCents   Cents   `json:"beginning_balance_cents"`
	EndingBalanceCents      Cents   `json:"ending_balance_cents"`
	ClearedBalanceCents     Cents   `json:"cleared_balance_cents"`
	DifferenceCents         Cents   `json:"difference_cents"`
	ServiceChargeCents      Cents   `json:"service_charge_cents"`
	ServiceChargeDate       string  `json:"service_charge_date,omitempty"`
	ServiceChargeAccountID  *int64  `json:"service_charge_account_id"`
	ServiceChargeEntryID    *int64  `json:"service_charge_entry_id"`
	InterestEarnedCents     Cents   `json:"interest_earned_cents"`
	InterestEarnedDate      string  `json:"interest_earned_date,omitempty"`
	InterestEarnedAccountID *int64  `json:"interest_earned_account_id"`
	InterestEarnedEntryID   *int64  `json:"interest_earned_entry_id"`
	Status                  string  `json:"status"`
	MarkedLineIDs           []int64 `json:"marked_line_ids"`
	CompletedAt             string  `json:"completed_at,omitempty"`
	CompletedByUser         string  `json:"completed_by_user,omitempty"`
}

// BankReconciliationDeleteResult reports the outcome of cancelling an
// in-progress reconciliation or undoing the latest completed reconciliation.
type BankReconciliationDeleteResult struct {
	ID                       int64 `json:"id"`
	WasCompleted             bool  `json:"was_completed"`
	ServiceChargeReversalID  int64 `json:"service_charge_reversal_id,omitempty"`
	InterestEarnedReversalID int64 `json:"interest_earned_reversal_id,omitempty"`
}

// BeginBankReconciliation atomically opens a new in-progress bank reconciliation
// for a bank or credit-card account, seeds beginning_balance_cents from the last
// completed reconciliation, posts optional service-charge and interest-earned
// journal entries, auto-marks those entries plus legacy-cleared uncleared lines,
// and appends an audit row.
func (s *Service) BeginBankReconciliation(
	ctx context.Context,
	actor *access.Principal,
	companyID string,
	input BankReconciliationBeginInput,
) (BankReconciliationResult, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return BankReconciliationResult{}, access.ErrInvalidActor
	}
	var out BankReconciliationResult
	err := s.runV1Tx(ctx, func(txApp core.App) error {
		var txErr error
		out, txErr = s.beginBankReconciliationInTx(txApp, actor, companyID, input)
		return txErr
	})
	return out, err
}

// GetBankReconciliation loads one tenant-scoped reconciliation and computes its
// exact cleared balance and difference in the bank account's currency.
func (s *Service) GetBankReconciliation(
	ctx context.Context,
	actor *access.Principal,
	companyID string,
	publicID int64,
) (BankReconciliationResult, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return BankReconciliationResult{}, access.ErrInvalidActor
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return BankReconciliationResult{}, err
		}
	}
	if publicID <= 0 || publicID > MaxSafeCents {
		return BankReconciliationResult{}, ErrBankReconciliationNotFound
	}
	tenant, err := s.authorizer.AuthorizeCompanyByID(s.app, actor, companyID, bankReconciliationReadAuthOptions)
	if err != nil {
		return BankReconciliationResult{}, err
	}
	rec, err := findBankReconciliationByPublicID(s.app, tenant.Company.Id, publicID)
	if err != nil {
		return BankReconciliationResult{}, err
	}
	return buildBankReconciliationResult(s.app, tenant.Company, rec)
}

// ReplaceBankReconciliationMarkedLines atomically replaces marked_line_ids on an
// in-progress reconciliation after verifying every line belongs to the same
// company and reconciled account and is not already claimed by another session.
func (s *Service) ReplaceBankReconciliationMarkedLines(
	ctx context.Context,
	actor *access.Principal,
	companyID string,
	publicID int64,
	markedLineIDs []int64,
) (BankReconciliationResult, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return BankReconciliationResult{}, access.ErrInvalidActor
	}
	var out BankReconciliationResult
	err := s.runV1Tx(ctx, func(txApp core.App) error {
		var txErr error
		out, txErr = s.replaceMarkedLinesInTx(txApp, actor, companyID, publicID, markedLineIDs)
		return txErr
	})
	return out, err
}

// ToggleBankReconciliationMark adds or removes one journal line from an
// in-progress reconciliation's marked_line_ids set.
func (s *Service) ToggleBankReconciliationMark(
	ctx context.Context,
	actor *access.Principal,
	companyID string,
	publicID int64,
	linePublicID int64,
) (BankReconciliationResult, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return BankReconciliationResult{}, access.ErrInvalidActor
	}
	var out BankReconciliationResult
	err := s.runV1Tx(ctx, func(txApp core.App) error {
		tenant, authErr := s.authorizer.AuthorizeInTx(txApp, actor, companyID, bankReconciliationWriteAuthOptions)
		if authErr != nil {
			return authErr
		}
		rec, findErr := findBankReconciliationByPublicID(txApp, tenant.Company.Id, publicID)
		if findErr != nil {
			return findErr
		}
		if rec.GetString("status") != BankReconciliationStatusInProgress {
			return fmt.Errorf("%w: only an in-progress reconciliation can be updated", ErrBankReconciliationConflict)
		}
		if linePublicID <= 0 || linePublicID > MaxSafeCents {
			return fmt.Errorf("%w: journal line %d not found on account", ErrInvalidBankReconciliation, linePublicID)
		}
		lineRec, lineErr := findAccountJournalLineByPublicID(txApp, tenant.Company.Id, rec.GetString("account"), linePublicID)
		if lineErr != nil {
			return lineErr
		}
		if claimed := strings.TrimSpace(lineRec.GetString("bank_reconciliation")); claimed != "" && claimed != rec.Id {
			return fmt.Errorf("%w: journal line %d is already claimed by another reconciliation", ErrInvalidBankReconciliation, linePublicID)
		}

		current := decodeMarkedLineIDs(rec)
		before := slices.Clone(current)
		if idx := slices.Index(current, linePublicID); idx >= 0 {
			current = append(current[:idx], current[idx+1:]...)
		} else {
			if len(current) >= BankReconciliationMaxMarkedLines {
				return fmt.Errorf("%w: marked_line_ids exceeds maximum size", ErrInvalidBankReconciliation)
			}
			current = append(current, linePublicID)
		}

		rec.Set("marked_line_ids", nonNilInt64Slice(current))
		if err := txApp.Save(rec); err != nil {
			return fmt.Errorf("save bank reconciliation marked lines: %w", err)
		}

		nowUTC := time.Now().UTC()
		if err := writeBankReconciliationAudit(txApp, tenant, nowUTC, auditActionBankReconciliationUpdated, rec.Id, map[string]any{
			"public_id":    publicID,
			"before_count": len(before),
			"after_count":  len(current),
			"before_ids":   before,
			"after_ids":    current,
		}); err != nil {
			return err
		}

		var buildErr error
		out, buildErr = buildBankReconciliationResult(txApp, tenant.Company, rec)
		return buildErr
	})
	return out, err
}

// MarkBankReconciliationLines merges valid account journal-line public IDs into
// an in-progress reconciliation's marked_line_ids set, ignoring IDs that do not
// belong to this company and account (mirroring BankReconciliationService::markLines).
func (s *Service) MarkBankReconciliationLines(
	ctx context.Context,
	actor *access.Principal,
	companyID string,
	publicID int64,
	linePublicIDs []int64,
) (BankReconciliationResult, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return BankReconciliationResult{}, access.ErrInvalidActor
	}
	var out BankReconciliationResult
	err := s.runV1Tx(ctx, func(txApp core.App) error {
		tenant, authErr := s.authorizer.AuthorizeInTx(txApp, actor, companyID, bankReconciliationWriteAuthOptions)
		if authErr != nil {
			return authErr
		}
		rec, findErr := findBankReconciliationByPublicID(txApp, tenant.Company.Id, publicID)
		if findErr != nil {
			return findErr
		}
		if rec.GetString("status") != BankReconciliationStatusInProgress {
			return fmt.Errorf("%w: only an in-progress reconciliation can be updated", ErrBankReconciliationConflict)
		}

		candidateIDs := uniquePositiveInt64s(linePublicIDs)
		if len(candidateIDs) == 0 {
			var buildErr error
			out, buildErr = buildBankReconciliationResult(txApp, tenant.Company, rec)
			return buildErr
		}

		validLines, err := loadAccountJournalLinesByPublicIDs(txApp, tenant.Company.Id, rec.GetString("account"), candidateIDs)
		if err != nil {
			return err
		}

		current := decodeMarkedLineIDs(rec)
		before := slices.Clone(current)
		seen := make(map[int64]struct{}, len(current)+len(candidateIDs))
		for _, id := range current {
			seen[id] = struct{}{}
		}
		for _, id := range candidateIDs {
			lineRec, ok := validLines[id]
			if !ok {
				continue
			}
			if claimed := strings.TrimSpace(lineRec.GetString("bank_reconciliation")); claimed != "" && claimed != rec.Id {
				continue
			}
			if _, exists := seen[id]; exists {
				continue
			}
			if len(current) >= BankReconciliationMaxMarkedLines {
				return fmt.Errorf("%w: marked_line_ids exceeds maximum size", ErrInvalidBankReconciliation)
			}
			seen[id] = struct{}{}
			current = append(current, id)
		}

		rec.Set("marked_line_ids", nonNilInt64Slice(current))
		if err := txApp.Save(rec); err != nil {
			return fmt.Errorf("save bank reconciliation marked lines: %w", err)
		}

		nowUTC := time.Now().UTC()
		if err := writeBankReconciliationAudit(txApp, tenant, nowUTC, auditActionBankReconciliationUpdated, rec.Id, map[string]any{
			"public_id":    publicID,
			"before_count": len(before),
			"after_count":  len(current),
			"before_ids":   before,
			"after_ids":    current,
		}); err != nil {
			return err
		}

		var buildErr error
		out, buildErr = buildBankReconciliationResult(txApp, tenant.Company, rec)
		return buildErr
	})
	return out, err
}

// UpdateBankReconciliationDetails edits statement date, beginning/ending
// balances, and service-charge/interest adjustments on an in-progress
// reconciliation in place while preserving user-marked lines. Unchanged
// adjustments leave the GL untouched; changed adjustments reverse the previous
// entry and post a fresh one atomically.
func (s *Service) UpdateBankReconciliationDetails(
	ctx context.Context,
	actor *access.Principal,
	companyID string,
	input BankReconciliationUpdateDetailsInput,
) (BankReconciliationResult, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return BankReconciliationResult{}, access.ErrInvalidActor
	}
	var out BankReconciliationResult
	err := s.runV1Tx(ctx, func(txApp core.App) error {
		var txErr error
		out, txErr = s.updateBankReconciliationDetailsInTx(txApp, actor, companyID, input)
		return txErr
	})
	return out, err
}

// CompleteBankReconciliation atomically validates that difference_cents == 0,
// stamps cleared_at and bank_reconciliation on all marked lines (unstamping any
// previously stamped line that was unticked), marks the session completed, and
// writes an audit row.
func (s *Service) CompleteBankReconciliation(
	ctx context.Context,
	actor *access.Principal,
	companyID string,
	publicID int64,
) (BankReconciliationResult, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return BankReconciliationResult{}, access.ErrInvalidActor
	}
	var out BankReconciliationResult
	err := s.runV1Tx(ctx, func(txApp core.App) error {
		var txErr error
		out, txErr = s.completeBankReconciliationInTx(txApp, actor, companyID, publicID)
		return txErr
	})
	return out, err
}

// CancelBankReconciliation atomically cancels an in-progress reconciliation,
// reversing any posted service-charge or interest-earned journal entries,
// clearing any bank_reconciliation / cleared_at stamps on its lines, deleting
// the session record, and writing an audit row.
func (s *Service) CancelBankReconciliation(
	ctx context.Context,
	actor *access.Principal,
	companyID string,
	publicID int64,
) (BankReconciliationDeleteResult, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return BankReconciliationDeleteResult{}, access.ErrInvalidActor
	}
	var out BankReconciliationDeleteResult
	err := s.runV1Tx(ctx, func(txApp core.App) error {
		var txErr error
		out, txErr = s.deleteBankReconciliationInTx(txApp, actor, companyID, publicID, BankReconciliationStatusInProgress)
		return txErr
	})
	return out, err
}

// UndoBankReconciliation atomically undoes the latest completed reconciliation
// for its account, reversing its service-charge and interest-earned entries,
// un-clearing and un-stamping its journal lines, deleting the session record,
// and writing an audit row.
func (s *Service) UndoBankReconciliation(
	ctx context.Context,
	actor *access.Principal,
	companyID string,
	publicID int64,
) (BankReconciliationDeleteResult, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return BankReconciliationDeleteResult{}, access.ErrInvalidActor
	}
	var out BankReconciliationDeleteResult
	err := s.runV1Tx(ctx, func(txApp core.App) error {
		var txErr error
		out, txErr = s.deleteBankReconciliationInTx(txApp, actor, companyID, publicID, BankReconciliationStatusCompleted)
		return txErr
	})
	return out, err
}

// CancelOrUndoBankReconciliation cancels an in-progress reconciliation or undoes
// the latest completed one in a single transaction (matching DELETE /bank-reconciliations/{id}).
func (s *Service) CancelOrUndoBankReconciliation(
	ctx context.Context,
	actor *access.Principal,
	companyID string,
	publicID int64,
) (BankReconciliationDeleteResult, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return BankReconciliationDeleteResult{}, access.ErrInvalidActor
	}
	var out BankReconciliationDeleteResult
	err := s.runV1Tx(ctx, func(txApp core.App) error {
		var txErr error
		out, txErr = s.deleteBankReconciliationInTx(txApp, actor, companyID, publicID, "")
		return txErr
	})
	return out, err
}

// ---------------------------------------------------------------------------
// Transactional implementations
// ---------------------------------------------------------------------------

type resolvedAdjustment struct {
	cents   Cents
	date    DateOnly
	account *core.Record
}

// BeginBankReconciliationInTx opens the reconciliation in the caller's
// transaction so the staff handler can attach the dropped statement in the
// same commit. The caller must have authorized the tenant first; the service
// re-authorizes against txApp anyway.
func (s *Service) BeginBankReconciliationInTx(
	txApp core.App,
	actor *access.Principal,
	companyID string,
	input BankReconciliationBeginInput,
) (BankReconciliationResult, error) {
	if s == nil || txApp == nil || s.authorizer == nil {
		return BankReconciliationResult{}, access.ErrInvalidActor
	}
	return s.beginBankReconciliationInTx(txApp, actor, companyID, input)
}

func (s *Service) beginBankReconciliationInTx(
	txApp core.App,
	actor *access.Principal,
	companyID string,
	input BankReconciliationBeginInput,
) (BankReconciliationResult, error) {
	tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, bankReconciliationWriteAuthOptions)
	if err != nil {
		return BankReconciliationResult{}, err
	}

	fields := make(map[string][]string)
	addErr := func(key, msg string) {
		if _, exists := fields[key]; !exists {
			fields[key] = []string{msg}
		}
	}

	stmtDate, dateErr := ParseDateOnly(strings.TrimSpace(input.StatementDate))
	if dateErr != nil {
		addErr("statement_date", "The statement date field must be a valid date.")
	}
	if int64(input.EndingBalanceCents) < -BankReconciliationMaxCents || int64(input.EndingBalanceCents) > BankReconciliationMaxCents {
		addErr("ending_balance_cents", "The ending balance cents field must be between -999999999999 and 999999999999.")
	}

	var bankAcc *core.Record
	if input.AccountID <= 0 || input.AccountID > MaxSafeCents {
		addErr("account_id", "The selected account id is invalid.")
	} else {
		acc, lookupErr := findReconcilableAccount(txApp, tenant.Company.Id, input.AccountID)
		if lookupErr != nil {
			if errors.Is(lookupErr, ErrAccountNotFound) || errors.Is(lookupErr, ErrInvalidBankReconciliation) {
				addErr("account_id", "The selected account id is invalid.")
			} else {
				return BankReconciliationResult{}, lookupErr
			}
		} else {
			bankAcc = acc
		}
	}

	scResolved, err := resolveAdjustmentInput(txApp, tenant.Company.Id, "service_charge", input.ServiceCharge, stmtDate, addErr)
	if err != nil {
		return BankReconciliationResult{}, err
	}
	intResolved, err := resolveAdjustmentInput(txApp, tenant.Company.Id, "interest_earned", input.InterestEarned, stmtDate, addErr)
	if err != nil {
		return BankReconciliationResult{}, err
	}

	if len(fields) > 0 {
		return BankReconciliationResult{}, &V1FieldErrors{Fields: fields}
	}

	// Only one in-progress reconciliation may exist per account.
	hasExisting, err := hasInProgressReconciliation(txApp, tenant.Company.Id, bankAcc.Id)
	if err != nil {
		return BankReconciliationResult{}, err
	}
	if hasExisting {
		return BankReconciliationResult{}, ErrBankReconciliationAlreadyInProgress
	}

	beginningBalanceCents, err := lastCompletedEndingBalanceCents(txApp, tenant.Company.Id, bankAcc.Id)
	if err != nil {
		return BankReconciliationResult{}, err
	}

	pubID, err := NextSequence(txApp, SequenceScopePublicBankReconciliations)
	if err != nil {
		return BankReconciliationResult{}, err
	}
	col, err := txApp.FindCollectionByNameOrId(CollectionBankReconciliations)
	if err != nil {
		return BankReconciliationResult{}, fmt.Errorf("load %s collection: %w", CollectionBankReconciliations, err)
	}

	nowUTC := time.Now().UTC()
	rec := core.NewRecord(col)
	rec.Set("public_id", pubID)
	rec.Set("company", tenant.Company.Id)
	rec.Set("account", bankAcc.Id)
	rec.Set("statement_date", string(stmtDate))
	rec.Set("beginning_balance_cents", int64(beginningBalanceCents))
	rec.Set("ending_balance_cents", int64(input.EndingBalanceCents))
	rec.Set("service_charge_cents", int64(0))
	rec.Set("interest_earned_cents", int64(0))
	rec.Set("status", BankReconciliationStatusInProgress)
	rec.Set("marked_line_ids", []int64{})
	if err := txApp.Save(rec); err != nil {
		if isUniqueConstraintError(err) {
			return BankReconciliationResult{}, ErrBankReconciliationAlreadyInProgress
		}
		return BankReconciliationResult{}, fmt.Errorf("create bank reconciliation: %w", err)
	}

	var autoMarked []int64
	if scResolved != nil {
		entry, bankLinePubID, postErr := postReconciliationAdjustmentInTx(txApp, tenant, rec, pubID, bankAcc, scResolved, true, nowUTC)
		if postErr != nil {
			return BankReconciliationResult{}, postErr
		}
		rec.Set("service_charge_cents", int64(scResolved.cents))
		rec.Set("service_charge_date", string(scResolved.date))
		rec.Set("service_charge_account", scResolved.account.Id)
		rec.Set("service_charge_entry", entry.Id)
		if err := txApp.Save(rec); err != nil {
			return BankReconciliationResult{}, fmt.Errorf("link service charge entry: %w", err)
		}
		autoMarked = append(autoMarked, bankLinePubID)
	}

	if intResolved != nil {
		entry, bankLinePubID, postErr := postReconciliationAdjustmentInTx(txApp, tenant, rec, pubID, bankAcc, intResolved, false, nowUTC)
		if postErr != nil {
			return BankReconciliationResult{}, postErr
		}
		rec.Set("interest_earned_cents", int64(intResolved.cents))
		rec.Set("interest_earned_date", string(intResolved.date))
		rec.Set("interest_earned_account", intResolved.account.Id)
		rec.Set("interest_earned_entry", entry.Id)
		if err := txApp.Save(rec); err != nil {
			return BankReconciliationResult{}, fmt.Errorf("link interest earned entry: %w", err)
		}
		autoMarked = append(autoMarked, bankLinePubID)
	}

	legacyCleared, err := findLegacyClearedLinePublicIDs(txApp, tenant.Company.Id, bankAcc.Id)
	if err != nil {
		return BankReconciliationResult{}, err
	}
	marked := uniquePositiveInt64s(append(autoMarked, legacyCleared...))
	rec.Set("marked_line_ids", nonNilInt64Slice(marked))
	if err := txApp.Save(rec); err != nil {
		return BankReconciliationResult{}, fmt.Errorf("save initial marked_line_ids: %w", err)
	}

	res, err := buildBankReconciliationResult(txApp, tenant.Company, rec)
	if err != nil {
		return BankReconciliationResult{}, err
	}
	if err := writeBankReconciliationAudit(txApp, tenant, nowUTC, auditActionBankReconciliationStarted, rec.Id, map[string]any{
		"public_id": res.ID,
		"after":     snapshotBankReconciliation(res),
	}); err != nil {
		return BankReconciliationResult{}, err
	}
	return res, nil
}

func (s *Service) replaceMarkedLinesInTx(
	txApp core.App,
	actor *access.Principal,
	companyID string,
	publicID int64,
	markedLineIDs []int64,
) (BankReconciliationResult, error) {
	tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, bankReconciliationWriteAuthOptions)
	if err != nil {
		return BankReconciliationResult{}, err
	}
	rec, err := findBankReconciliationByPublicID(txApp, tenant.Company.Id, publicID)
	if err != nil {
		return BankReconciliationResult{}, err
	}
	if rec.GetString("status") != BankReconciliationStatusInProgress {
		return BankReconciliationResult{}, fmt.Errorf("%w: only an in-progress reconciliation can be updated", ErrBankReconciliationConflict)
	}
	if len(markedLineIDs) > BankReconciliationMaxMarkedLines {
		return BankReconciliationResult{}, &V1FieldErrors{Fields: map[string][]string{
			"marked_line_ids": {fmt.Sprintf("The marked line ids field must not have more than %d items.", BankReconciliationMaxMarkedLines)},
		}}
	}

	fields := make(map[string][]string)
	uniqueIDs := make([]int64, 0, len(markedLineIDs))
	seen := make(map[int64]struct{}, len(markedLineIDs))
	for i, id := range markedLineIDs {
		if id <= 0 || id > MaxSafeCents {
			fields[fmt.Sprintf("marked_line_ids.%d", i)] = []string{"The selected line id is invalid."}
			continue
		}
		if _, dup := seen[id]; !dup {
			seen[id] = struct{}{}
			uniqueIDs = append(uniqueIDs, id)
		}
	}
	if len(fields) > 0 {
		return BankReconciliationResult{}, &V1FieldErrors{Fields: fields}
	}

	validLines, err := loadAccountJournalLinesByPublicIDs(txApp, tenant.Company.Id, rec.GetString("account"), uniqueIDs)
	if err != nil {
		return BankReconciliationResult{}, err
	}
	for i, id := range markedLineIDs {
		lineRec, exists := validLines[id]
		if !exists {
			fields[fmt.Sprintf("marked_line_ids.%d", i)] = []string{"The selected line id is invalid."}
			continue
		}
		if claimed := strings.TrimSpace(lineRec.GetString("bank_reconciliation")); claimed != "" && claimed != rec.Id {
			fields[fmt.Sprintf("marked_line_ids.%d", i)] = []string{"The selected line is already reconciled."}
		}
	}
	if len(fields) > 0 {
		return BankReconciliationResult{}, &V1FieldErrors{Fields: fields}
	}

	before := decodeMarkedLineIDs(rec)
	rec.Set("marked_line_ids", nonNilInt64Slice(uniqueIDs))
	if err := txApp.Save(rec); err != nil {
		return BankReconciliationResult{}, fmt.Errorf("update bank reconciliation marked_line_ids: %w", err)
	}

	res, err := buildBankReconciliationResult(txApp, tenant.Company, rec)
	if err != nil {
		return BankReconciliationResult{}, err
	}
	nowUTC := time.Now().UTC()
	if err := writeBankReconciliationAudit(txApp, tenant, nowUTC, auditActionBankReconciliationUpdated, rec.Id, map[string]any{
		"public_id":    res.ID,
		"before_count": len(before),
		"after_count":  len(uniqueIDs),
		"before_ids":   before,
		"after_ids":    uniqueIDs,
	}); err != nil {
		return BankReconciliationResult{}, err
	}
	return res, nil
}

func (s *Service) updateBankReconciliationDetailsInTx(
	txApp core.App,
	actor *access.Principal,
	companyID string,
	input BankReconciliationUpdateDetailsInput,
) (BankReconciliationResult, error) {
	tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, bankReconciliationWriteAuthOptions)
	if err != nil {
		return BankReconciliationResult{}, err
	}
	rec, err := findBankReconciliationByPublicID(txApp, tenant.Company.Id, input.ReconciliationID)
	if err != nil {
		return BankReconciliationResult{}, err
	}
	if rec.GetString("status") != BankReconciliationStatusInProgress {
		return BankReconciliationResult{}, fmt.Errorf("%w: only an in-progress reconciliation can be updated", ErrBankReconciliationConflict)
	}

	fields := make(map[string][]string)
	addErr := func(key, msg string) {
		if _, exists := fields[key]; !exists {
			fields[key] = []string{msg}
		}
	}
	stmtDate, dateErr := ParseDateOnly(strings.TrimSpace(input.StatementDate))
	if dateErr != nil {
		addErr("statement_date", "The statement date field must be a valid date.")
	}
	if int64(input.BeginningBalanceCents) < -BankReconciliationMaxCents || int64(input.BeginningBalanceCents) > BankReconciliationMaxCents {
		addErr("beginning_balance_cents", "The beginning balance cents field must be between -999999999999 and 999999999999.")
	}
	if int64(input.EndingBalanceCents) < -BankReconciliationMaxCents || int64(input.EndingBalanceCents) > BankReconciliationMaxCents {
		addErr("ending_balance_cents", "The ending balance cents field must be between -999999999999 and 999999999999.")
	}
	scResolved, err := resolveAdjustmentInput(txApp, tenant.Company.Id, "service_charge", input.ServiceCharge, stmtDate, addErr)
	if err != nil {
		return BankReconciliationResult{}, err
	}
	intResolved, err := resolveAdjustmentInput(txApp, tenant.Company.Id, "interest_earned", input.InterestEarned, stmtDate, addErr)
	if err != nil {
		return BankReconciliationResult{}, err
	}
	if len(fields) > 0 {
		return BankReconciliationResult{}, &V1FieldErrors{Fields: fields}
	}

	bankAcc, err := txApp.FindRecordById(CollectionAccounts, rec.GetString("account"))
	if err != nil {
		return BankReconciliationResult{}, fmt.Errorf("load reconciled account: %w", err)
	}
	if bankAcc.GetString("company") != tenant.Company.Id {
		return BankReconciliationResult{}, ErrBankReconciliationNotFound
	}

	beforeRes, err := buildBankReconciliationResult(txApp, tenant.Company, rec)
	if err != nil {
		return BankReconciliationResult{}, err
	}
	recPublicID, err := int64FromRecord(rec, "public_id")
	if err != nil {
		return BankReconciliationResult{}, err
	}

	nowUTC := time.Now().UTC()
	rec.Set("statement_date", string(stmtDate))
	rec.Set("beginning_balance_cents", int64(input.BeginningBalanceCents))
	rec.Set("ending_balance_cents", int64(input.EndingBalanceCents))
	if err := txApp.Save(rec); err != nil {
		return BankReconciliationResult{}, fmt.Errorf("update bank reconciliation figures: %w", err)
	}

	marked := decodeMarkedLineIDs(rec)
	marked, err = resetReconciliationAdjustmentInTx(txApp, tenant, rec, recPublicID, bankAcc, scResolved, true, marked, nowUTC)
	if err != nil {
		return BankReconciliationResult{}, err
	}
	marked, err = resetReconciliationAdjustmentInTx(txApp, tenant, rec, recPublicID, bankAcc, intResolved, false, marked, nowUTC)
	if err != nil {
		return BankReconciliationResult{}, err
	}

	rec.Set("marked_line_ids", nonNilInt64Slice(uniquePositiveInt64s(marked)))
	if err := txApp.Save(rec); err != nil {
		return BankReconciliationResult{}, fmt.Errorf("save updated bank reconciliation: %w", err)
	}

	afterRes, err := buildBankReconciliationResult(txApp, tenant.Company, rec)
	if err != nil {
		return BankReconciliationResult{}, err
	}
	if err := writeBankReconciliationAudit(txApp, tenant, nowUTC, auditActionBankReconciliationDetailsUpdated, rec.Id, map[string]any{
		"public_id": afterRes.ID,
		"before":    snapshotBankReconciliation(beforeRes),
		"after":     snapshotBankReconciliation(afterRes),
	}); err != nil {
		return BankReconciliationResult{}, err
	}
	return afterRes, nil
}

func (s *Service) completeBankReconciliationInTx(
	txApp core.App,
	actor *access.Principal,
	companyID string,
	publicID int64,
) (BankReconciliationResult, error) {
	tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, bankReconciliationWriteAuthOptions)
	if err != nil {
		return BankReconciliationResult{}, err
	}
	rec, err := findBankReconciliationByPublicID(txApp, tenant.Company.Id, publicID)
	if err != nil {
		return BankReconciliationResult{}, err
	}
	if rec.GetString("status") != BankReconciliationStatusInProgress {
		return BankReconciliationResult{}, fmt.Errorf("%w: only an in-progress reconciliation can be completed", ErrBankReconciliationConflict)
	}

	bankAcc, err := txApp.FindRecordById(CollectionAccounts, rec.GetString("account"))
	if err != nil {
		return BankReconciliationResult{}, fmt.Errorf("load reconciled account: %w", err)
	}
	if bankAcc.GetString("company") != tenant.Company.Id {
		return BankReconciliationResult{}, ErrBankReconciliationNotFound
	}

	markedIDs := decodeMarkedLineIDs(rec)
	_, diffCents, err := computeReconciliationBalances(txApp, tenant.Company, bankAcc, rec, markedIDs)
	if err != nil {
		return BankReconciliationResult{}, err
	}
	if diffCents != 0 {
		return BankReconciliationResult{}, &BankReconciliationOutOfBalanceError{DifferenceCents: diffCents}
	}

	nowUTC := time.Now().UTC()
	markedSet := make(map[int64]struct{}, len(markedIDs))
	for _, id := range markedIDs {
		markedSet[id] = struct{}{}
	}

	if len(markedIDs) > 0 {
		linesByPubID, loadErr := loadAccountJournalLinesByPublicIDs(txApp, tenant.Company.Id, bankAcc.Id, markedIDs)
		if loadErr != nil {
			return BankReconciliationResult{}, loadErr
		}
		for _, id := range markedIDs {
			line, ok := linesByPubID[id]
			if !ok {
				continue
			}
			if claimed := strings.TrimSpace(line.GetString("bank_reconciliation")); claimed != "" && claimed != rec.Id {
				return BankReconciliationResult{}, fmt.Errorf("%w: journal line %d is already claimed by another reconciliation", ErrBankReconciliationConflict, id)
			}
			changed := false
			if line.GetDateTime("cleared_at").IsZero() && strings.TrimSpace(line.GetString("cleared_at")) == "" {
				line.Set("cleared_at", nowUTC)
				changed = true
			}
			if line.GetString("bank_reconciliation") != rec.Id {
				line.Set("bank_reconciliation", rec.Id)
				changed = true
			}
			if changed {
				if err := txApp.Save(line); err != nil {
					return BankReconciliationResult{}, fmt.Errorf("stamp reconciled journal line %d: %w", id, err)
				}
			}
		}
	}

	// Unstamp any line previously stamped by this session (e.g. an auto-marked
	// service charge or interest line) that ended up unticked before completion.
	stampedLines, err := txApp.FindRecordsByFilter(
		CollectionJournalLines,
		"company = {:company} && bank_reconciliation = {:rec}",
		"",
		0,
		0,
		dbx.Params{"company": tenant.Company.Id, "rec": rec.Id},
	)
	if err != nil {
		return BankReconciliationResult{}, fmt.Errorf("load stamped journal lines: %w", err)
	}
	for _, line := range stampedLines {
		linePubID, pubErr := int64FromRecord(line, "public_id")
		if pubErr != nil {
			return BankReconciliationResult{}, pubErr
		}
		if _, kept := markedSet[linePubID]; kept {
			continue
		}
		line.Set("cleared_at", "")
		line.Set("bank_reconciliation", "")
		if err := txApp.Save(line); err != nil {
			return BankReconciliationResult{}, fmt.Errorf("unstamp unticked journal line %d: %w", linePubID, err)
		}
	}

	rec.Set("status", BankReconciliationStatusCompleted)
	rec.Set("completed_at", nowUTC)
	if staffID := staffUserID(tenant.Principal); staffID != "" {
		rec.Set("completed_by_user", staffID)
	}
	if err := txApp.Save(rec); err != nil {
		return BankReconciliationResult{}, fmt.Errorf("mark bank reconciliation completed: %w", err)
	}

	res, err := buildBankReconciliationResult(txApp, tenant.Company, rec)
	if err != nil {
		return BankReconciliationResult{}, err
	}
	if err := writeBankReconciliationAudit(txApp, tenant, nowUTC, auditActionBankReconciliationCompleted, rec.Id, map[string]any{
		"public_id": res.ID,
		"after":     snapshotBankReconciliation(res),
	}); err != nil {
		return BankReconciliationResult{}, err
	}
	return res, nil
}

func (s *Service) deleteBankReconciliationInTx(
	txApp core.App,
	actor *access.Principal,
	companyID string,
	publicID int64,
	requiredStatus string,
) (BankReconciliationDeleteResult, error) {
	tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, bankReconciliationWriteAuthOptions)
	if err != nil {
		return BankReconciliationDeleteResult{}, err
	}
	rec, err := findBankReconciliationByPublicID(txApp, tenant.Company.Id, publicID)
	if err != nil {
		return BankReconciliationDeleteResult{}, err
	}

	status := rec.GetString("status")
	if requiredStatus != "" && status != requiredStatus {
		return BankReconciliationDeleteResult{}, fmt.Errorf("%w: reconciliation %d is %s", ErrBankReconciliationConflict, publicID, status)
	}

	wasCompleted := status == BankReconciliationStatusCompleted
	if wasCompleted {
		latestID, latestErr := latestCompletedReconciliationRecordID(txApp, tenant.Company.Id, rec.GetString("account"))
		if latestErr != nil {
			return BankReconciliationDeleteResult{}, latestErr
		}
		if latestID != rec.Id {
			return BankReconciliationDeleteResult{}, ErrBankReconciliationNotLatest
		}
	}

	beforeRes, err := buildBankReconciliationResult(txApp, tenant.Company, rec)
	if err != nil {
		return BankReconciliationDeleteResult{}, err
	}

	nowUTC := time.Now().UTC()
	actionLabel := "Cancel"
	auditAction := auditActionBankReconciliationCancelled
	if wasCompleted {
		actionLabel = "Undo"
		auditAction = auditActionBankReconciliationUndone
	}

	var scReversalID, intReversalID int64
	if scEntryID := strings.TrimSpace(rec.GetString("service_charge_entry")); scEntryID != "" {
		revID, revErr := voidReconciliationAdjustmentEntryInTx(
			txApp,
			tenant,
			scEntryID,
			fmt.Sprintf("%s reconciliation #%d — service charge reversal", actionLabel, publicID),
			nowUTC,
		)
		if revErr != nil {
			return BankReconciliationDeleteResult{}, revErr
		}
		scReversalID = revID
	}

	if intEntryID := strings.TrimSpace(rec.GetString("interest_earned_entry")); intEntryID != "" {
		revID, revErr := voidReconciliationAdjustmentEntryInTx(
			txApp,
			tenant,
			intEntryID,
			fmt.Sprintf("%s reconciliation #%d — interest earned reversal", actionLabel, publicID),
			nowUTC,
		)
		if revErr != nil {
			return BankReconciliationDeleteResult{}, revErr
		}
		intReversalID = revID
	}

	// Un-clear and un-stamp every journal line claimed by this reconciliation
	// within this tenant before deleting the session record.
	stampedLines, err := txApp.FindRecordsByFilter(
		CollectionJournalLines,
		"company = {:company} && bank_reconciliation = {:rec}",
		"",
		0,
		0,
		dbx.Params{"company": tenant.Company.Id, "rec": rec.Id},
	)
	if err != nil {
		return BankReconciliationDeleteResult{}, fmt.Errorf("load lines to un-clear: %w", err)
	}
	for _, line := range stampedLines {
		line.Set("cleared_at", "")
		line.Set("bank_reconciliation", "")
		if err := txApp.Save(line); err != nil {
			return BankReconciliationDeleteResult{}, fmt.Errorf("clear bank_reconciliation stamp on journal line %s: %w", line.Id, err)
		}
	}

	attachments, err := txApp.FindRecordsByFilter(access.CollectionAttachments,
		"company = {:company} && attachable_type = {:kind} && attachable_id = {:id}", "", 0, 0,
		dbx.Params{"company": tenant.Company.Id, "kind": BankReconciliationSourceKind, "id": publicID})
	if err != nil {
		return BankReconciliationDeleteResult{}, fmt.Errorf("load bank reconciliation attachments: %w", err)
	}
	for _, attachment := range attachments {
		// PocketBase cleans up replaced file fields on commit. Clearing it in
		// the deletion transaction schedules cleanup and leaves the blob intact on rollback.
		attachment.Set("file", "")
		if err := txApp.SaveNoValidate(attachment); err != nil {
			return BankReconciliationDeleteResult{}, fmt.Errorf("unlink bank reconciliation attachment file: %w", err)
		}
		if err := txApp.Delete(attachment); err != nil {
			return BankReconciliationDeleteResult{}, fmt.Errorf("delete bank reconciliation attachment: %w", err)
		}
	}

	recID := rec.Id
	if err := txApp.Delete(rec); err != nil {
		return BankReconciliationDeleteResult{}, fmt.Errorf("delete bank reconciliation: %w", err)
	}

	payload := map[string]any{
		"public_id": publicID,
		"before":    snapshotBankReconciliation(beforeRes),
	}
	if scReversalID > 0 {
		payload["service_charge_reversal_id"] = scReversalID
	}
	if intReversalID > 0 {
		payload["interest_earned_reversal_id"] = intReversalID
	}
	if err := writeBankReconciliationAudit(txApp, tenant, nowUTC, auditAction, recID, payload); err != nil {
		return BankReconciliationDeleteResult{}, err
	}

	return BankReconciliationDeleteResult{
		ID:                       publicID,
		WasCompleted:             wasCompleted,
		ServiceChargeReversalID:  scReversalID,
		InterestEarnedReversalID: intReversalID,
	}, nil
}

// ---------------------------------------------------------------------------
// Adjustment posting, replacement, and lock-bypass reversal helpers
// ---------------------------------------------------------------------------

func resolveAdjustmentInput(
	txApp core.App,
	companyID string,
	prefix string,
	in *BankReconciliationAdjustmentInput,
	defaultDate DateOnly,
	addErr func(key, msg string),
) (*resolvedAdjustment, error) {
	if in == nil {
		return nil, nil
	}
	valid := true
	if int64(in.Cents) < 1 || int64(in.Cents) > BankReconciliationMaxCents {
		addErr(prefix+".cents", "The cents field must be between 1 and 999999999999.")
		valid = false
	}

	adjDate := defaultDate
	if raw := strings.TrimSpace(in.Date); raw != "" {
		parsed, err := ParseDateOnly(raw)
		if err != nil {
			addErr(prefix+".date", "The date field must be a valid date.")
			valid = false
		} else {
			adjDate = parsed
		}
	}

	var acc *core.Record
	if in.AccountID <= 0 || in.AccountID > MaxSafeCents {
		addErr(prefix+".account_id", "The selected account id is invalid.")
		valid = false
	} else {
		found, err := txApp.FindFirstRecordByFilter(
			CollectionAccounts,
			"company = {:company} && public_id = {:public_id} && deleted_at = ''",
			dbx.Params{"company": companyID, "public_id": in.AccountID},
		)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				addErr(prefix+".account_id", "The selected account id is invalid.")
				valid = false
			} else {
				return nil, fmt.Errorf("lookup %s account %d: %w", prefix, in.AccountID, err)
			}
		} else {
			acc = found
		}
	}

	if !valid || adjDate == "" {
		return nil, nil
	}
	return &resolvedAdjustment{
		cents:   in.Cents,
		date:    adjDate,
		account: acc,
	}, nil
}

func postReconciliationAdjustmentInTx(
	txApp core.App,
	tenant *access.AuthorizedTenant,
	rec *core.Record,
	recPublicID int64,
	bankAcc *core.Record,
	adj *resolvedAdjustment,
	isServiceCharge bool,
	nowUTC time.Time,
) (*core.Record, int64, error) {
	if err := validateAccountEligibility(bankAcc, tenant.Company.Id, true); err != nil {
		return nil, 0, fmt.Errorf("%w: %v", ErrInvalidBankReconciliation, err)
	}
	if err := validateAccountEligibility(adj.account, tenant.Company.Id, true); err != nil {
		return nil, 0, fmt.Errorf("%w: %v", ErrInvalidBankReconciliation, err)
	}

	warnCheck, err := checkPeriodDates(tenant.Company, []DateOnly{adj.date}, true)
	if err != nil {
		return nil, 0, err
	}

	homeCurrency := strings.ToUpper(strings.TrimSpace(tenant.Company.GetString("currency_code")))
	accCurrency := strings.ToUpper(strings.TrimSpace(bankAcc.GetString("currency_code")))
	isForeign := accCurrency != "" && accCurrency != homeCurrency

	homeCents := adj.cents
	var fxCurrency, fxRate string
	var foreignCents Cents
	if isForeign {
		rate, rateErr := LookupExchangeRate(txApp, tenant.Company.Id, accCurrency, homeCurrency, adj.date)
		if rateErr != nil {
			return nil, 0, rateErr
		}
		converted, mulErr := adj.cents.MultiplyDecimal(rate, RoundHalfAwayFromZero)
		if mulErr != nil {
			return nil, 0, fmt.Errorf("%w: %v", ErrAmountRange, mulErr)
		}
		if converted <= 0 {
			return nil, 0, fmt.Errorf("%w: converted home amount must be positive", ErrInvalidBankReconciliation)
		}
		homeCents = converted
		fxCurrency = accCurrency
		fxRate = rate
		foreignCents = adj.cents
	}

	type lineSpec struct {
		acc           *core.Record
		debit         Cents
		credit        Cents
		foreignDebit  Cents
		foreignCredit Cents
		memo          string
		isBankLine    bool
	}

	var entryMemo string
	var specs [2]lineSpec
	if isServiceCharge {
		// Service charge: DR expense account, CR bank account.
		entryMemo = fmt.Sprintf("Bank service charge — reconciliation #%d", recPublicID)
		specs = [2]lineSpec{
			{
				acc:          adj.account,
				debit:        homeCents,
				foreignDebit: foreignCents,
				memo:         "Bank service charge",
			},
			{
				acc:           bankAcc,
				credit:        homeCents,
				foreignCredit: foreignCents,
				memo:          "Bank service charge",
				isBankLine:    true,
			},
		}
	} else {
		// Interest earned: DR bank account, CR income account.
		entryMemo = fmt.Sprintf("Interest earned — reconciliation #%d", recPublicID)
		specs = [2]lineSpec{
			{
				acc:          bankAcc,
				debit:        homeCents,
				foreignDebit: foreignCents,
				memo:         "Interest earned",
				isBankLine:   true,
			},
			{
				acc:           adj.account,
				credit:        homeCents,
				foreignCredit: foreignCents,
				memo:          "Interest earned",
			},
		}
	}

	deltas := make(map[string]*rawAccountDelta, 2)
	accountsByID := make(map[string]*core.Record, 2)
	for _, sp := range specs {
		freshAcc, accErr := txApp.FindRecordById(CollectionAccounts, sp.acc.Id)
		if accErr != nil {
			return nil, 0, fmt.Errorf("reload account %s: %w", sp.acc.Id, accErr)
		}
		accountsByID[freshAcc.Id] = freshAcc
		addDelta(deltas, freshAcc.Id, sp.debit, sp.credit)
	}
	balancePlan, err := preflightAccountBalances(accountsByID, deltas)
	if err != nil {
		return nil, 0, err
	}

	entryNo, err := nextJournalEntryNo(txApp, tenant.Company.Id)
	if err != nil {
		return nil, 0, err
	}
	entryPubID, err := NextSequence(txApp, SequenceScopePublicJournalEntries)
	if err != nil {
		return nil, 0, err
	}
	entriesCol, err := txApp.FindCollectionByNameOrId(CollectionJournalEntries)
	if err != nil {
		return nil, 0, fmt.Errorf("load %s collection: %w", CollectionJournalEntries, err)
	}
	linesCol, err := txApp.FindCollectionByNameOrId(CollectionJournalLines)
	if err != nil {
		return nil, 0, fmt.Errorf("load %s collection: %w", CollectionJournalLines, err)
	}

	entry := core.NewRecord(entriesCol)
	entry.Set("public_id", entryPubID)
	entry.Set("company", tenant.Company.Id)
	entry.Set("entry_no", entryNo)
	entry.Set("entry_date", string(adj.date))
	entry.Set("memo", entryMemo)
	entry.Set("source_kind", BankReconciliationSourceKind)
	entry.Set("source_public_id", recPublicID)
	entry.Set("has_source_public_id", true)
	entry.Set("is_posted", true)
	entry.Set("posted_at", nowUTC)
	if staffID := staffUserID(tenant.Principal); staffID != "" {
		entry.Set("posted_by_user", staffID)
	}
	entry.Set("revision", int64(1))
	if err := txApp.Save(entry); err != nil {
		return nil, 0, fmt.Errorf("save reconciliation adjustment journal entry: %w", err)
	}

	createdLines := make([]*core.Record, 0, 2)
	var bankLinePubID int64
	for i, sp := range specs {
		linePubID, seqErr := NextSequence(txApp, SequenceScopePublicJournalLines)
		if seqErr != nil {
			return nil, 0, seqErr
		}
		line := core.NewRecord(linesCol)
		line.Set("public_id", linePubID)
		line.Set("company", tenant.Company.Id)
		line.Set("journal_entry", entry.Id)
		line.Set("account", sp.acc.Id)
		line.Set("debit_cents", int64(sp.debit))
		line.Set("credit_cents", int64(sp.credit))
		line.Set("memo", sp.memo)
		line.Set("line_order", i)
		line.Set("is_posted", true)
		line.Set("entry_date", string(adj.date))
		if fxCurrency != "" {
			line.Set("currency_code", fxCurrency)
			line.Set("fx_rate", fxRate)
			line.Set("foreign_debit_cents", int64(sp.foreignDebit))
			line.Set("foreign_credit_cents", int64(sp.foreignCredit))
		}
		if sp.isBankLine {
			line.Set("cleared_at", nowUTC)
			line.Set("bank_reconciliation", rec.Id)
			bankLinePubID = linePubID
		}
		if err := txApp.Save(line); err != nil {
			return nil, 0, fmt.Errorf("save reconciliation adjustment line %d: %w", i, err)
		}
		createdLines = append(createdLines, line)
	}

	if err := applyAccountBalances(txApp, balancePlan); err != nil {
		return nil, 0, err
	}

	postSnap := snapshotV1JournalEntry(entry, createdLines, accountsByID)
	attachWarningAudit(postSnap, warnCheck)
	if err := writeAuditRow(txApp, tenant, nowUTC, auditActionPosted, entry.Id, postSnap); err != nil {
		return nil, 0, err
	}

	outboxRes := Result{
		EntryID:  entryPubID,
		EntryNo:  entryNo,
		Revision: 1,
		Posted:   true,
	}
	dedupeKey := fmt.Sprintf("%s:%s:%d:r1", auditActionPosted, tenant.Company.Id, entryPubID)
	if err := writeOutboxRow(txApp, tenant, nowUTC, auditActionPosted, dedupeKey, entry, outboxRes, adj.date); err != nil {
		return nil, 0, err
	}

	return entry, bankLinePubID, nil
}

// voidReconciliationAdjustmentEntryInTx reverses a posted service-charge or
// interest-earned journal entry owned by a reconciliation, intentionally
// bypassing the reconciliation lock guard (mirroring ReconciliationLockBypass)
// while still enforcing the company's period lock_date and exact GL/FX reversal.
func voidReconciliationAdjustmentEntryInTx(
	txApp core.App,
	tenant *access.AuthorizedTenant,
	entryRecordID string,
	memo string,
	nowUTC time.Time,
) (int64, error) {
	orig, err := txApp.FindRecordById(CollectionJournalEntries, entryRecordID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return 0, nil
		}
		return 0, fmt.Errorf("load reconciliation adjustment entry %s: %w", entryRecordID, err)
	}
	if orig.GetString("company") != tenant.Company.Id {
		return 0, ErrJournalNotFound
	}
	if isVoided(orig) || !orig.GetBool("is_posted") {
		return 0, nil
	}

	origRevision, err := int64FromRecord(orig, "revision")
	if err != nil {
		return 0, fmt.Errorf("read adjustment entry revision: %w", err)
	}
	if origRevision >= MaxSafeCents {
		return 0, fmt.Errorf("adjustment entry revision overflow: %w", ErrAmountRange)
	}
	origPubID, err := int64FromRecord(orig, "public_id")
	if err != nil {
		return 0, err
	}

	origLines, err := loadJournalLines(txApp, tenant.Company.Id, orig.Id)
	if err != nil {
		return 0, err
	}
	if err := validateStoredLinesForPost(origLines); err != nil {
		return 0, err
	}

	voidDate := companyToday(tenant.Company, nowUTC)
	warnCheck, err := checkPeriodDates(tenant.Company, []DateOnly{voidDate}, true)
	if err != nil {
		return 0, err
	}

	accountsByID, err := loadExistingLineAccountsByRecordID(txApp, tenant.Company.Id, origLines, false)
	if err != nil {
		return 0, err
	}
	deltas, err := computeDeltaFromStoredLines(origLines, true)
	if err != nil {
		return 0, err
	}
	balancePlan, err := preflightAccountBalances(accountsByID, deltas)
	if err != nil {
		return 0, err
	}

	reversalEntryNo, err := nextReversalEntryNo(txApp, orig, nowUTC)
	if err != nil {
		return 0, err
	}
	reversalPublicID, err := NextSequence(txApp, SequenceScopePublicJournalEntries)
	if err != nil {
		return 0, err
	}
	entriesCol, err := txApp.FindCollectionByNameOrId(CollectionJournalEntries)
	if err != nil {
		return 0, fmt.Errorf("load %s collection: %w", CollectionJournalEntries, err)
	}

	reversal := core.NewRecord(entriesCol)
	reversal.Set("public_id", reversalPublicID)
	reversal.Set("company", tenant.Company.Id)
	reversal.Set("entry_no", reversalEntryNo)
	reversal.Set("entry_date", string(voidDate))
	reversal.Set("memo", memo)
	reversal.Set("is_posted", true)
	reversal.Set("posted_at", nowUTC)
	if staffID := staffUserID(tenant.Principal); staffID != "" {
		reversal.Set("posted_by_user", staffID)
	}
	reversal.Set("reverses_entry", orig.Id)
	reversal.Set("revision", int64(1))
	if err := txApp.Save(reversal); err != nil {
		return 0, fmt.Errorf("create reconciliation adjustment reversal: %w", err)
	}

	reversalLines, err := createReversingLines(txApp, tenant.Company.Id, reversal, voidDate, true, origLines)
	if err != nil {
		return 0, err
	}

	newOrigRevision := origRevision + 1
	orig.Set("voided_at", nowUTC)
	if staffID := staffUserID(tenant.Principal); staffID != "" {
		orig.Set("voided_by_user", staffID)
	}
	orig.Set("reversed_by_entry", reversal.Id)
	orig.Set("revision", newOrigRevision)
	if err := txApp.Save(orig); err != nil {
		return 0, fmt.Errorf("mark reconciliation adjustment entry voided: %w", err)
	}

	if err := applyAccountBalances(txApp, balancePlan); err != nil {
		return 0, err
	}

	reversalSnap := snapshotV1JournalEntry(reversal, reversalLines, accountsByID)
	attachWarningAudit(reversalSnap, warnCheck)
	if err := writeAuditRow(txApp, tenant, nowUTC, auditActionPosted, reversal.Id, reversalSnap); err != nil {
		return 0, err
	}

	voidAuditPayload := map[string]any{
		"original":           snapshotV1JournalEntry(orig, origLines, accountsByID),
		"reversal_entry_id":  reversalPublicID,
		"reversal_record_id": reversal.Id,
		"reversal_entry_no":  reversalEntryNo,
	}
	attachWarningAudit(voidAuditPayload, warnCheck)
	if err := writeAuditRow(txApp, tenant, nowUTC, auditActionVoided, orig.Id, voidAuditPayload); err != nil {
		return 0, err
	}

	outboxRes := Result{
		EntryID:    origPubID,
		EntryNo:    orig.GetString("entry_no"),
		Revision:   newOrigRevision,
		Posted:     true,
		ReversalID: reversalPublicID,
	}
	dedupeKey := fmt.Sprintf("%s:%s:%d:r%d:rev%d", auditActionVoided, tenant.Company.Id, origPubID, newOrigRevision, reversalPublicID)
	if err := writeOutboxRow(txApp, tenant, nowUTC, auditActionVoided, dedupeKey, orig, outboxRes, voidDate); err != nil {
		return 0, err
	}

	return reversalPublicID, nil
}

func resetReconciliationAdjustmentInTx(
	txApp core.App,
	tenant *access.AuthorizedTenant,
	rec *core.Record,
	recPublicID int64,
	bankAcc *core.Record,
	incoming *resolvedAdjustment,
	isServiceCharge bool,
	marked []int64,
	nowUTC time.Time,
) ([]int64, error) {
	centsField := "service_charge_cents"
	dateField := "service_charge_date"
	accountField := "service_charge_account"
	entryField := "service_charge_entry"
	reasonLabel := "service charge"
	if !isServiceCharge {
		centsField = "interest_earned_cents"
		dateField = "interest_earned_date"
		accountField = "interest_earned_account"
		entryField = "interest_earned_entry"
		reasonLabel = "interest"
	}

	existingEntryID := strings.TrimSpace(rec.GetString(entryField))
	var existingEntry *core.Record
	if existingEntryID != "" {
		found, err := txApp.FindRecordById(CollectionJournalEntries, existingEntryID)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, fmt.Errorf("load existing %s entry: %w", reasonLabel, err)
		}
		if found != nil && found.GetString("company") == tenant.Company.Id {
			existingEntry = found
		}
	}

	recordedCents, err := CentsFromRecord(rec.GetFloat(centsField))
	if err != nil {
		return nil, err
	}
	recordedDate := strings.TrimSpace(rec.GetString(dateField))
	recordedAccID := strings.TrimSpace(rec.GetString(accountField))

	// Leave an unchanged live adjustment completely untouched.
	if adjustmentIsUnchanged(existingEntry, incoming, recordedCents, recordedDate, recordedAccID) {
		return marked, nil
	}

	if existingEntryID != "" {
		if existingEntry != nil {
			bankLines, lineErr := txApp.FindRecordsByFilter(
				CollectionJournalLines,
				"company = {:company} && journal_entry = {:entry} && account = {:account}",
				"",
				0,
				0,
				dbx.Params{"company": tenant.Company.Id, "entry": existingEntry.Id, "account": bankAcc.Id},
			)
			if lineErr != nil {
				return nil, fmt.Errorf("load replaced %s bank lines: %w", reasonLabel, lineErr)
			}
			removed := make(map[int64]struct{}, len(bankLines))
			for _, bl := range bankLines {
				pubID, _ := int64FromRecord(bl, "public_id")
				if pubID > 0 {
					removed[pubID] = struct{}{}
				}
				if bl.GetString("bank_reconciliation") == rec.Id {
					bl.Set("cleared_at", "")
					bl.Set("bank_reconciliation", "")
					if err := txApp.Save(bl); err != nil {
						return nil, fmt.Errorf("unstamp replaced %s bank line: %w", reasonLabel, err)
					}
				}
			}
			filtered := make([]int64, 0, len(marked))
			for _, id := range marked {
				if _, drop := removed[id]; !drop {
					filtered = append(filtered, id)
				}
			}
			marked = filtered

			if !isVoided(existingEntry) {
				if _, voidErr := voidReconciliationAdjustmentEntryInTx(
					txApp,
					tenant,
					existingEntry.Id,
					fmt.Sprintf("Edit reconciliation #%d — %s replaced", recPublicID, reasonLabel),
					nowUTC,
				); voidErr != nil {
					return nil, voidErr
				}
			}
		}

		rec.Set(centsField, int64(0))
		rec.Set(dateField, "")
		rec.Set(accountField, "")
		rec.Set(entryField, "")
		if err := txApp.Save(rec); err != nil {
			return nil, fmt.Errorf("clear replaced %s fields: %w", reasonLabel, err)
		}
	}

	if incoming != nil && incoming.cents > 0 {
		entry, bankLinePubID, postErr := postReconciliationAdjustmentInTx(txApp, tenant, rec, recPublicID, bankAcc, incoming, isServiceCharge, nowUTC)
		if postErr != nil {
			return nil, postErr
		}
		rec.Set(centsField, int64(incoming.cents))
		rec.Set(dateField, string(incoming.date))
		rec.Set(accountField, incoming.account.Id)
		rec.Set(entryField, entry.Id)
		if err := txApp.Save(rec); err != nil {
			return nil, fmt.Errorf("save replaced %s fields: %w", reasonLabel, err)
		}
		marked = append(marked, bankLinePubID)
	}

	return marked, nil
}

func adjustmentIsUnchanged(
	existingEntry *core.Record,
	incoming *resolvedAdjustment,
	recordedCents Cents,
	recordedDate string,
	recordedAccountRecordID string,
) bool {
	if existingEntry == nil {
		return incoming == nil || incoming.cents <= 0
	}
	if isVoided(existingEntry) || incoming == nil || incoming.cents <= 0 {
		return false
	}
	return incoming.cents == recordedCents &&
		incoming.account != nil &&
		incoming.account.Id == recordedAccountRecordID &&
		recordedDate != "" &&
		string(incoming.date) == recordedDate
}

// ---------------------------------------------------------------------------
// Queries, exact account-currency math, and projections
// ---------------------------------------------------------------------------

func findBankReconciliationByPublicID(app core.App, companyID string, publicID int64) (*core.Record, error) {
	if publicID <= 0 || publicID > MaxSafeCents {
		return nil, ErrBankReconciliationNotFound
	}
	rec, err := app.FindFirstRecordByFilter(
		CollectionBankReconciliations,
		"company = {:company} && public_id = {:id}",
		dbx.Params{"company": companyID, "id": publicID},
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrBankReconciliationNotFound
		}
		return nil, fmt.Errorf("lookup bank reconciliation %d: %w", publicID, err)
	}
	return rec, nil
}

func findReconcilableAccount(app core.App, companyID string, accountPublicID int64) (*core.Record, error) {
	acc, err := app.FindFirstRecordByFilter(
		CollectionAccounts,
		"company = {:company} && public_id = {:id} && deleted_at = ''",
		dbx.Params{"company": companyID, "id": accountPublicID},
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrAccountNotFound
		}
		return nil, fmt.Errorf("lookup account %d: %w", accountPublicID, err)
	}
	subtype := strings.TrimSpace(acc.GetString("subtype"))
	if subtype != "bank" && subtype != "credit_card" {
		return nil, fmt.Errorf("%w: account %d has subtype %q; expected bank or credit_card", ErrInvalidBankReconciliation, accountPublicID, subtype)
	}
	return acc, nil
}

func hasInProgressReconciliation(app core.App, companyID, accountRecordID string) (bool, error) {
	var exists int
	err := app.DB().NewQuery(`
		SELECT 1
		FROM ` + CollectionBankReconciliations + `
		WHERE company = {:company}
		  AND account = {:account}
		  AND status = {:status}
		LIMIT 1
	`).Bind(dbx.Params{
		"company": companyID,
		"account": accountRecordID,
		"status":  BankReconciliationStatusInProgress,
	}).Row(&exists)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("check in-progress bank reconciliation: %w", err)
	}
	return exists > 0, nil
}

func lastCompletedEndingBalanceCents(app core.App, companyID, accountRecordID string) (Cents, error) {
	var ending int64
	err := app.DB().NewQuery(`
		SELECT ending_balance_cents
		FROM ` + CollectionBankReconciliations + `
		WHERE company = {:company}
		  AND account = {:account}
		  AND status = {:status}
		ORDER BY completed_at DESC, public_id DESC
		LIMIT 1
	`).Bind(dbx.Params{
		"company": companyID,
		"account": accountRecordID,
		"status":  BankReconciliationStatusCompleted,
	}).Row(&ending)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("lookup last completed ending balance: %w", err)
	}
	return NewCents(ending)
}

func latestCompletedReconciliationRecordID(app core.App, companyID, accountRecordID string) (string, error) {
	var id string
	err := app.DB().NewQuery(`
		SELECT id
		FROM ` + CollectionBankReconciliations + `
		WHERE company = {:company}
		  AND account = {:account}
		  AND status = {:status}
		ORDER BY completed_at DESC, public_id DESC
		LIMIT 1
	`).Bind(dbx.Params{
		"company": companyID,
		"account": accountRecordID,
		"status":  BankReconciliationStatusCompleted,
	}).Row(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("lookup latest completed reconciliation: %w", err)
	}
	return id, nil
}

func findLegacyClearedLinePublicIDs(app core.App, companyID, accountRecordID string) ([]int64, error) {
	var ids []int64
	err := app.DB().NewQuery(`
		SELECT jl.public_id
		FROM ` + CollectionJournalLines + ` AS jl
		INNER JOIN ` + CollectionJournalEntries + ` AS je
		        ON je.id = jl.journal_entry AND je.company = jl.company
		WHERE jl.company = {:company}
		  AND jl.account = {:account}
		  AND jl.cleared_at != ''
		  AND jl.bank_reconciliation = ''
		  AND je.is_posted = 1
		  AND je.voided_at = ''
		ORDER BY jl.public_id ASC
	`).Bind(dbx.Params{
		"company": companyID,
		"account": accountRecordID,
	}).Column(&ids)
	if err != nil {
		return nil, fmt.Errorf("query legacy cleared journal lines: %w", err)
	}
	return ids, nil
}

func findAccountJournalLineByPublicID(app core.App, companyID, accountRecordID string, linePublicID int64) (*core.Record, error) {
	line, err := app.FindFirstRecordByFilter(
		CollectionJournalLines,
		"company = {:company} && account = {:account} && public_id = {:id}",
		dbx.Params{"company": companyID, "account": accountRecordID, "id": linePublicID},
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, fmt.Errorf("%w: journal line %d not found on account", ErrInvalidBankReconciliation, linePublicID)
		}
		return nil, fmt.Errorf("lookup journal line %d: %w", linePublicID, err)
	}
	return line, nil
}

func loadAccountJournalLinesByPublicIDs(
	app core.App,
	companyID, accountRecordID string,
	publicIDs []int64,
) (map[int64]*core.Record, error) {
	out := make(map[int64]*core.Record, len(publicIDs))
	if len(publicIDs) == 0 {
		return out, nil
	}
	for start := 0; start < len(publicIDs); start += bankReconciliationQueryChunkSize {
		end := min(start+bankReconciliationQueryChunkSize, len(publicIDs))
		chunk := publicIDs[start:end]

		params := dbx.Params{"company": companyID, "account": accountRecordID}
		placeholders := make([]string, len(chunk))
		for i, id := range chunk {
			key := fmt.Sprintf("p%d", i)
			placeholders[i] = "{:" + key + "}"
			params[key] = id
		}

		var recordIDs []string
		if err := app.DB().NewQuery(`
			SELECT id
			FROM ` + CollectionJournalLines + `
			WHERE company = {:company}
			  AND account = {:account}
			  AND public_id IN (` + strings.Join(placeholders, ", ") + `)
		`).Bind(params).Column(&recordIDs); err != nil {
			return nil, fmt.Errorf("lookup account journal lines: %w", err)
		}
		for _, recID := range recordIDs {
			rec, err := app.FindRecordById(CollectionJournalLines, recID)
			if err != nil {
				return nil, fmt.Errorf("load journal line %s: %w", recID, err)
			}
			pubID, err := int64FromRecord(rec, "public_id")
			if err != nil {
				return nil, err
			}
			out[pubID] = rec
		}
	}
	return out, nil
}

// computeReconciliationBalances computes cleared_balance_cents and
// difference_cents = ending_balance_cents - cleared_balance_cents in the bank
// account's own currency (mirroring AccountCurrencyAmounts::signedSql).
func computeReconciliationBalances(
	app core.App,
	company *core.Record,
	bankAcc *core.Record,
	rec *core.Record,
	markedIDs []int64,
) (Cents, Cents, error) {
	beginning, err := CentsFromRecord(rec.GetFloat("beginning_balance_cents"))
	if err != nil {
		return 0, 0, err
	}
	ending, err := CentsFromRecord(rec.GetFloat("ending_balance_cents"))
	if err != nil {
		return 0, 0, err
	}
	if len(markedIDs) == 0 {
		diff, diffErr := ending.Add(-beginning)
		if diffErr != nil {
			return 0, 0, diffErr
		}
		return beginning, diff, nil
	}

	homeCurrency := strings.ToUpper(strings.TrimSpace(company.GetString("currency_code")))
	accCurrency := strings.ToUpper(strings.TrimSpace(bankAcc.GetString("currency_code")))
	isForeign := accCurrency != "" && accCurrency != homeCurrency

	sumBig := big.NewInt(int64(beginning))

	type lineRow struct {
		DebitCents         int64  `db:"debit_cents"`
		CreditCents        int64  `db:"credit_cents"`
		CurrencyCode       string `db:"currency_code"`
		ForeignDebitCents  int64  `db:"foreign_debit_cents"`
		ForeignCreditCents int64  `db:"foreign_credit_cents"`
		StatementFigure    int    `db:"statement_figure"`
	}

	for start := 0; start < len(markedIDs); start += bankReconciliationQueryChunkSize {
		end := min(start+bankReconciliationQueryChunkSize, len(markedIDs))
		chunk := markedIDs[start:end]

		params := dbx.Params{
			"company": company.Id,
			"account": bankAcc.Id,
		}
		placeholders := make([]string, len(chunk))
		for i, id := range chunk {
			key := fmt.Sprintf("m%d", i)
			placeholders[i] = "{:" + key + "}"
			params[key] = id
		}

		var query string
		if !isForeign {
			query = `
				SELECT jl.debit_cents,
				       jl.credit_cents,
				       '' AS currency_code,
				       0 AS foreign_debit_cents,
				       0 AS foreign_credit_cents,
				       0 AS statement_figure
				FROM ` + CollectionJournalLines + ` AS jl
				WHERE jl.company = {:company}
				  AND jl.account = {:account}
				  AND jl.public_id IN (` + strings.Join(placeholders, ", ") + `)
			`
		} else {
			query = `
				SELECT jl.debit_cents,
				       jl.credit_cents,
				       jl.currency_code,
				       jl.foreign_debit_cents,
				       jl.foreign_credit_cents,
				       CASE WHEN EXISTS (
				           SELECT 1
				           FROM ` + CollectionJournalEntries + ` AS je
				           WHERE je.id = jl.journal_entry
				             AND je.company = jl.company
				             AND (
				                 je.source_kind IN ('bank_statement_import', 'bank_reconciliation')
				                 OR EXISTS (
				                     SELECT 1
				                     FROM ` + CollectionJournalEntries + ` AS orig
				                     WHERE orig.id = je.reverses_entry
				                       AND orig.company = je.company
				                       AND orig.source_kind IN ('bank_statement_import', 'bank_reconciliation')
				                       AND NOT EXISTS (
				                           SELECT 1
				                           FROM ` + CollectionJournalLines + ` AS orig_line
				                           WHERE orig_line.journal_entry = orig.id
				                             AND orig_line.company = orig.company
				                             AND orig_line.account = jl.account
				                             AND orig_line.currency_code != ''
				                       )
				                 )
				             )
				       ) THEN 1 ELSE 0 END AS statement_figure
				FROM ` + CollectionJournalLines + ` AS jl
				WHERE jl.company = {:company}
				  AND jl.account = {:account}
				  AND jl.public_id IN (` + strings.Join(placeholders, ", ") + `)
			`
		}

		var rows []lineRow
		if err := app.DB().NewQuery(query).Bind(params).All(&rows); err != nil {
			return 0, 0, fmt.Errorf("sum reconciliation marked lines: %w", err)
		}
		for _, r := range rows {
			var signed int64
			if !isForeign {
				signed = r.DebitCents - r.CreditCents
			} else {
				lineCurrency := strings.ToUpper(strings.TrimSpace(r.CurrencyCode))
				switch {
				case lineCurrency == accCurrency:
					signed = r.ForeignDebitCents - r.ForeignCreditCents
				case lineCurrency == "" && r.StatementFigure == 1:
					signed = r.DebitCents - r.CreditCents
				default:
					signed = 0
				}
			}
			sumBig.Add(sumBig, big.NewInt(signed))
		}
	}

	if !sumBig.IsInt64() {
		return 0, 0, ErrAmountRange
	}
	cleared, err := NewCents(sumBig.Int64())
	if err != nil {
		return 0, 0, err
	}

	diffBig := new(big.Int).Sub(big.NewInt(int64(ending)), big.NewInt(int64(cleared)))
	if !diffBig.IsInt64() {
		return 0, 0, ErrAmountRange
	}
	diff, err := NewCents(diffBig.Int64())
	if err != nil {
		return 0, 0, err
	}
	return cleared, diff, nil
}

func buildBankReconciliationResult(app core.App, company *core.Record, rec *core.Record) (BankReconciliationResult, error) {
	pubID, err := int64FromRecord(rec, "public_id")
	if err != nil {
		return BankReconciliationResult{}, err
	}
	beg, err := CentsFromRecord(rec.GetFloat("beginning_balance_cents"))
	if err != nil {
		return BankReconciliationResult{}, err
	}
	end, err := CentsFromRecord(rec.GetFloat("ending_balance_cents"))
	if err != nil {
		return BankReconciliationResult{}, err
	}
	scCents, err := CentsFromRecord(rec.GetFloat("service_charge_cents"))
	if err != nil {
		return BankReconciliationResult{}, err
	}
	intCents, err := CentsFromRecord(rec.GetFloat("interest_earned_cents"))
	if err != nil {
		return BankReconciliationResult{}, err
	}

	bankAcc, err := app.FindRecordById(CollectionAccounts, rec.GetString("account"))
	if err != nil {
		return BankReconciliationResult{}, fmt.Errorf("load reconciled account: %w", err)
	}
	accountPubID, err := int64FromRecord(bankAcc, "public_id")
	if err != nil {
		return BankReconciliationResult{}, err
	}

	marked := decodeMarkedLineIDs(rec)
	cleared, diff, err := computeReconciliationBalances(app, company, bankAcc, rec, marked)
	if err != nil {
		return BankReconciliationResult{}, err
	}

	return BankReconciliationResult{
		ID:                      pubID,
		RecordID:                rec.Id,
		AccountID:               accountPubID,
		StatementDate:           rec.GetString("statement_date"),
		BeginningBalanceCents:   beg,
		EndingBalanceCents:      end,
		ClearedBalanceCents:     cleared,
		DifferenceCents:         diff,
		ServiceChargeCents:      scCents,
		ServiceChargeDate:       rec.GetString("service_charge_date"),
		ServiceChargeAccountID:  optionalRecordPublicID(app, CollectionAccounts, company.Id, rec.GetString("service_charge_account")),
		ServiceChargeEntryID:    optionalRecordPublicID(app, CollectionJournalEntries, company.Id, rec.GetString("service_charge_entry")),
		InterestEarnedCents:     intCents,
		InterestEarnedDate:      rec.GetString("interest_earned_date"),
		InterestEarnedAccountID: optionalRecordPublicID(app, CollectionAccounts, company.Id, rec.GetString("interest_earned_account")),
		InterestEarnedEntryID:   optionalRecordPublicID(app, CollectionJournalEntries, company.Id, rec.GetString("interest_earned_entry")),
		Status:                  rec.GetString("status"),
		MarkedLineIDs:           nonNilInt64Slice(marked),
		CompletedAt:             rec.GetString("completed_at"),
		CompletedByUser:         rec.GetString("completed_by_user"),
	}, nil
}

func optionalRecordPublicID(app core.App, collection, companyID, recordID string) *int64 {
	recordID = strings.TrimSpace(recordID)
	if recordID == "" {
		return nil
	}
	rec, err := app.FindRecordById(collection, recordID)
	if err != nil || rec == nil || rec.GetString("company") != companyID || isRecordSoftDeleted(rec) {
		return nil
	}
	pubID, err := int64FromRecord(rec, "public_id")
	if err != nil || pubID <= 0 {
		return nil
	}
	return &pubID
}

func decodeMarkedLineIDs(rec *core.Record) []int64 {
	raw := strings.TrimSpace(rec.GetString("marked_line_ids"))
	if raw == "" || raw == "null" {
		return []int64{}
	}
	var ids []int64
	if err := json.Unmarshal([]byte(raw), &ids); err != nil {
		return []int64{}
	}
	return uniquePositiveInt64s(ids)
}

func uniquePositiveInt64s(in []int64) []int64 {
	out := make([]int64, 0, len(in))
	seen := make(map[int64]struct{}, len(in))
	for _, id := range in {
		if id <= 0 || id > MaxSafeCents {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out
}

func nonNilInt64Slice(in []int64) []int64 {
	if in == nil {
		return []int64{}
	}
	return in
}

func snapshotBankReconciliation(res BankReconciliationResult) map[string]any {
	return map[string]any{
		"id":                         res.ID,
		"account_id":                 res.AccountID,
		"statement_date":             res.StatementDate,
		"beginning_balance_cents":    int64(res.BeginningBalanceCents),
		"ending_balance_cents":       int64(res.EndingBalanceCents),
		"cleared_balance_cents":      int64(res.ClearedBalanceCents),
		"difference_cents":           int64(res.DifferenceCents),
		"service_charge_cents":       int64(res.ServiceChargeCents),
		"service_charge_date":        res.ServiceChargeDate,
		"service_charge_account_id":  res.ServiceChargeAccountID,
		"service_charge_entry_id":    res.ServiceChargeEntryID,
		"interest_earned_cents":      int64(res.InterestEarnedCents),
		"interest_earned_date":       res.InterestEarnedDate,
		"interest_earned_account_id": res.InterestEarnedAccountID,
		"interest_earned_entry_id":   res.InterestEarnedEntryID,
		"status":                     res.Status,
		"marked_line_count":          len(res.MarkedLineIDs),
		"completed_at":               res.CompletedAt,
		"completed_by_user":          res.CompletedByUser,
	}
}

func writeBankReconciliationAudit(
	txApp core.App,
	tenant *access.AuthorizedTenant,
	nowUTC time.Time,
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
		ResourceType:    auditResourceBankReconciliation,
		ResourceID:      resourceID,
		OccurredAt:      nowUTC,
		Payload:         boundAuditPayload(payload),
	}); err != nil {
		return fmt.Errorf("save bank reconciliation audit row %q: %w", action, err)
	}
	return nil
}
