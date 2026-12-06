package ledger

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/audit"
)

const (
	v1MaxJournalLines = 1000
	v1MaxLineMemo     = 1000

	auditActionJournalDeleted     = "journal_entry.deleted"
	auditActionJournalLineDeleted = "journal_line.deleted"
	auditResourceJournalLine      = "journal_line"

	v1OpJournalCreate = "v1.journal.create"
	v1OpJournalUpdate = "v1.journal.update"
	v1OpJournalPost   = "v1.journal.post"
	v1OpJournalDelete = "v1.journal.delete"
)

var (
	// Sentinel errors for REST API v1 manual journal lifecycle operations.
	ErrV1EntryNoTaken     = errors.New("journal entry number already taken")
	ErrV1SourceLinked     = errors.New("journal entry is source-linked")
	ErrV1AlreadyVoided    = errors.New("journal entry is already voided")
	ErrV1AlreadyPosted    = errors.New("journal entry is already posted")
	ErrV1AlreadyReversed  = errors.New("journal entry is already reversed")
	ErrV1ReconciledLocked = errors.New("journal entry contains a reconciled or cleared line")
	ErrV1IdempotencyClash = errors.New("idempotency key reused with a different payload")

	fxRatePattern = regexp.MustCompile(`^([0-9]{0,10})(?:\.([0-9]{0,8}))?$`)
)

// V1FieldErrors carries Laravel-compatible field-keyed validation failures.
type V1FieldErrors struct {
	Fields map[string][]string
}

func (e *V1FieldErrors) Error() string {
	return "The given data was invalid."
}

// V1SourceLinkedError reports that a journal entry is owned by another source
// document and cannot be mutated directly from the general journal.
type V1SourceLinkedError struct {
	SourceKind string
	Draft      bool
}

func (e *V1SourceLinkedError) Error() string {
	source := formatSourceKindName(e.SourceKind)
	return fmt.Sprintf("This entry is managed by %s and can't be edited from the general journal; edit it from that record instead.", source)
}

func (e *V1SourceLinkedError) Unwrap() error {
	return ErrV1SourceLinked
}

func formatSourceKindName(kind string) string {
	kind = strings.TrimSpace(kind)
	if kind == "" {
		return "another record"
	}
	parts := strings.Split(kind, "_")
	var b strings.Builder
	for _, part := range parts {
		if part == "" {
			continue
		}
		b.WriteString(strings.ToUpper(part[:1]))
		b.WriteString(part[1:])
	}
	if b.Len() == 0 {
		return "another record"
	}
	return b.String()
}

// V1JournalLineInput is one journal line accepted by the REST v1 journal API.
type V1JournalLineInput struct {
	AccountID          int64  `json:"account_id"`
	DebitCents         Cents  `json:"debit_cents"`
	CreditCents        Cents  `json:"credit_cents"`
	Memo               string `json:"memo"`
	ContactID          int64  `json:"contact_id"`
	NewContactName     string `json:"new_contact_name,omitempty"`
	TaxCodeID          int64  `json:"tax_code_id"`
	ClassID            int64  `json:"class_id,omitempty"`
	LocationID         int64  `json:"location_id,omitempty"`
	FundID             int64  `json:"fund_id,omitempty"`
	CurrencyCode       string `json:"currency_code"`
	FXRate             string `json:"fx_rate"`
	ForeignDebitCents  Cents  `json:"foreign_debit_cents"`
	ForeignCreditCents Cents  `json:"foreign_credit_cents"`
}

// V1JournalSaveInput creates or updates a manual journal entry via REST v1.
type V1JournalSaveInput struct {
	EntryID        int64                `json:"entry_id"`
	Post           bool                 `json:"post"`
	EntryNo        string               `json:"entry_no"`
	EntryDate      string               `json:"entry_date"`
	Memo           string               `json:"memo"`
	Lines          []V1JournalLineInput `json:"lines"`
	IdempotencyKey string               `json:"idempotency_key"`
}

// V1JournalActionInput targets an existing journal entry by scoped public ID.
type V1JournalActionInput struct {
	EntryID        int64  `json:"entry_id"`
	IdempotencyKey string `json:"idempotency_key"`
}

// V1JournalDeleteResult reports whether DELETE voided a posted entry or
// permanently deleted a draft.
type V1JournalDeleteResult struct {
	Voided     bool   `json:"voided"`
	EntryID    int64  `json:"entry_id"`
	EntryNo    string `json:"entry_no"`
	Revision   int64  `json:"revision"`
	ReversalID int64  `json:"reversal_id"`
	Replayed   bool   `json:"replayed"`
}

// V1CreateJournalEntry atomically creates a manual journal entry and, when
// input.Post is true, posts it within the same database transaction.
func (s *Service) V1CreateJournalEntry(ctx context.Context, actor *access.Principal, companyID string, input V1JournalSaveInput) (Result, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return Result{}, access.ErrInvalidActor
	}
	var res Result
	err := s.runV1Tx(ctx, func(txApp core.App) error {
		var txErr error
		res, txErr = s.v1CreateInTx(txApp, actor, companyID, input)
		return txErr
	})
	return res, err
}

// V1UpdateJournalEntry atomically replaces a manual draft or posted journal
// entry's header and lines in place.
func (s *Service) V1UpdateJournalEntry(ctx context.Context, actor *access.Principal, companyID string, input V1JournalSaveInput) (Result, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return Result{}, access.ErrInvalidActor
	}
	var res Result
	err := s.runV1Tx(ctx, func(txApp core.App) error {
		var txErr error
		res, txErr = s.v1UpdateInTx(txApp, actor, companyID, input)
		return txErr
	})
	return res, err
}

// V1PostJournalEntry atomically posts an existing manual draft journal entry.
func (s *Service) V1PostJournalEntry(ctx context.Context, actor *access.Principal, companyID string, input V1JournalActionInput) (Result, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return Result{}, access.ErrInvalidActor
	}
	var res Result
	err := s.runV1Tx(ctx, func(txApp core.App) error {
		var txErr error
		res, txErr = s.v1PostInTx(txApp, actor, companyID, input)
		return txErr
	})
	return res, err
}

// V1DeleteOrVoidJournalEntry atomically voids a posted entry (writing a posted
// reversing entry) or permanently deletes a draft entry and its lines.
func (s *Service) V1DeleteOrVoidJournalEntry(ctx context.Context, actor *access.Principal, companyID string, input V1JournalActionInput) (V1JournalDeleteResult, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return V1JournalDeleteResult{}, access.ErrInvalidActor
	}
	var res V1JournalDeleteResult
	err := s.runV1Tx(ctx, func(txApp core.App) error {
		var txErr error
		res, txErr = s.v1DeleteOrVoidInTx(txApp, actor, companyID, input)
		return txErr
	})
	return res, err
}

func (s *Service) runV1Tx(ctx context.Context, fn func(txApp core.App) error) error {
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
		txErr := s.app.RunInTransaction(fn)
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
	return fmt.Errorf("v1 journal transaction exhausted retries: %w", lastErr)
}

func (s *Service) v1CreateInTx(txApp core.App, actor *access.Principal, companyID string, input V1JournalSaveInput) (Result, error) {
	tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, postingAuthOptions)
	if err != nil {
		return Result{}, err
	}

	idemKey, requestHash, replayed, found, err := checkV1Idempotency[Result](txApp, tenant, v1OpJournalCreate, input.IdempotencyKey, input)
	if err != nil {
		return Result{}, err
	}
	if found {
		replayed.Replayed = true
		return replayed, nil
	}

	input, err = resolveJournalNewContacts(txApp, tenant, actor, input)
	if err != nil {
		return Result{}, err
	}

	entryDate, entryNo, resolvedLines, accountsByPublicID, err := validateAndResolveV1Save(txApp, tenant, input)
	if err != nil {
		return Result{}, err
	}

	if entryNo != "" {
		taken, err := isEntryNoTaken(txApp, tenant.Company.Id, entryNo, "")
		if err != nil {
			return Result{}, err
		}
		if taken {
			return Result{}, ErrV1EntryNoTaken
		}
	} else {
		entryNo, err = nextJournalEntryNo(txApp, tenant.Company.Id)
		if err != nil {
			return Result{}, err
		}
	}

	var balancePlan []accountBalanceUpdate
	var warnCheck warningCheckResult
	if input.Post {
		if err := ensureV1Balanced(resolvedLines); err != nil {
			return Result{}, err
		}
		warnCheck, err = checkPeriodDates(tenant.Company, []DateOnly{entryDate}, true)
		if err != nil {
			return Result{}, err
		}
		deltas := computeV1NewLineDeltas(resolvedLines, accountsByPublicID)
		balancePlan, err = preflightAccountBalances(accountsByRecordID(accountsByPublicID), deltas)
		if err != nil {
			return Result{}, err
		}
	}

	entryPublicID, err := NextSequence(txApp, SequenceScopePublicJournalEntries)
	if err != nil {
		return Result{}, err
	}

	entriesCol, err := txApp.FindCollectionByNameOrId(CollectionJournalEntries)
	if err != nil {
		return Result{}, fmt.Errorf("load %s collection: %w", CollectionJournalEntries, err)
	}

	nowUTC := time.Now().UTC()
	entry := core.NewRecord(entriesCol)
	entry.Set("public_id", entryPublicID)
	entry.Set("company", tenant.Company.Id)
	entry.Set("entry_no", entryNo)
	entry.Set("entry_date", string(entryDate))
	entry.Set("memo", input.Memo)
	entry.Set("is_posted", false)
	entry.Set("revision", int64(1))
	if err := txApp.Save(entry); err != nil {
		if isUniqueConstraintError(err) {
			return Result{}, ErrV1EntryNoTaken
		}
		return Result{}, fmt.Errorf("save journal entry: %w", err)
	}

	createdLines, err := createV1JournalLines(txApp, tenant.Company.Id, entry, entryDate, false, resolvedLines, accountsByPublicID)
	if err != nil {
		return Result{}, err
	}

	acctByID := accountsByRecordID(accountsByPublicID)
	createSnap := snapshotV1JournalEntry(entry, createdLines, acctByID)
	createSnap["attributes"] = AuditModelAttributes(entry)
	if err := writeAuditRow(txApp, tenant, nowUTC, auditActionCreated, entry.Id, createSnap); err != nil {
		return Result{}, err
	}
	for _, line := range createdLines {
		if err := writeObservedSave(txApp, tenant, line, nil, "journal_line", true); err != nil {
			return Result{}, err
		}
	}

	res := Result{
		EntryID:  entryPublicID,
		EntryNo:  entryNo,
		Revision: 1,
		Posted:   false,
	}
	createDedupe := fmt.Sprintf("%s:%s:%d:r%d", auditActionCreated, tenant.Company.Id, entryPublicID, 1)
	if err := writeOutboxRow(txApp, tenant, nowUTC, auditActionCreated, createDedupe, entry, res, entryDate); err != nil {
		return Result{}, err
	}

	if input.Post {
		entry.Set("is_posted", true)
		entry.Set("posted_at", nowUTC)
		if staffID := staffUserID(tenant.Principal); staffID != "" {
			entry.Set("posted_by_user", staffID)
		}
		entry.Set("revision", int64(2))
		if err := txApp.Save(entry); err != nil {
			return Result{}, fmt.Errorf("post journal entry: %w", err)
		}
		for _, line := range createdLines {
			line.Set("is_posted", true)
			line.Set("entry_date", string(entryDate))
			if err := txApp.Save(line); err != nil {
				return Result{}, fmt.Errorf("mark journal line posted: %w", err)
			}
		}
		if err := applyAccountBalances(txApp, balancePlan); err != nil {
			return Result{}, err
		}

		postSnap := snapshotV1JournalEntry(entry, createdLines, acctByID)
		attachWarningAudit(postSnap, warnCheck)
		if err := writeAuditRow(txApp, tenant, nowUTC, auditActionPosted, entry.Id, postSnap); err != nil {
			return Result{}, err
		}

		res.Revision = 2
		res.Posted = true
		postDedupe := fmt.Sprintf("%s:%s:%d:r%d", auditActionPosted, tenant.Company.Id, entryPublicID, 2)
		if err := writeOutboxRow(txApp, tenant, nowUTC, auditActionPosted, postDedupe, entry, res, entryDate); err != nil {
			return Result{}, err
		}
	}

	if idemKey != "" {
		if err := saveV1Idempotency(txApp, tenant, v1OpJournalCreate, idemKey, requestHash, res); err != nil {
			return Result{}, err
		}
	}

	return res, nil
}

func (s *Service) v1UpdateInTx(txApp core.App, actor *access.Principal, companyID string, input V1JournalSaveInput) (Result, error) {
	tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, postingAuthOptions)
	if err != nil {
		return Result{}, err
	}

	idemKey, requestHash, replayed, found, err := checkV1Idempotency[Result](txApp, tenant, v1OpJournalUpdate, input.IdempotencyKey, input)
	if err != nil {
		return Result{}, err
	}
	if found {
		replayed.Replayed = true
		return replayed, nil
	}

	entry, err := findJournalEntryByPublicID(txApp, tenant.Company.Id, input.EntryID)
	if err != nil {
		return Result{}, err
	}
	if isVoided(entry) {
		return Result{}, ErrV1AlreadyVoided
	}
	if isSourceLinked(entry) {
		return Result{}, &V1SourceLinkedError{SourceKind: entry.GetString("source_kind")}
	}

	currentRevision, err := int64FromRecord(entry, "revision")
	if err != nil {
		return Result{}, fmt.Errorf("read journal entry revision: %w", err)
	}
	if currentRevision >= MaxSafeCents {
		return Result{}, fmt.Errorf("journal entry revision overflow: %w", ErrAmountRange)
	}

	input, err = resolveJournalNewContacts(txApp, tenant, actor, input)
	if err != nil {
		return Result{}, err
	}

	newDate, requestedEntryNo, resolvedLines, newAccountsByPublicID, err := validateAndResolveV1Save(txApp, tenant, input)
	if err != nil {
		return Result{}, err
	}

	existingLines, err := loadJournalLines(txApp, tenant.Company.Id, entry.Id)
	if err != nil {
		return Result{}, err
	}

	entryNo := entry.GetString("entry_no")
	if requestedEntryNo != "" && requestedEntryNo != entryNo {
		taken, err := isEntryNoTaken(txApp, tenant.Company.Id, requestedEntryNo, entry.Id)
		if err != nil {
			return Result{}, err
		}
		if taken {
			return Result{}, ErrV1EntryNoTaken
		}
		entryNo = requestedEntryNo
	}

	wasPosted := entry.GetBool("is_posted")
	var oldAccountsByID map[string]*core.Record
	var balancePlan []accountBalanceUpdate
	var warnCheck warningCheckResult

	if wasPosted {
		if err := ensureV1Balanced(resolvedLines); err != nil {
			return Result{}, err
		}
		oldDate, err := ParseDateOnly(strings.TrimSpace(entry.GetString("entry_date")))
		if err != nil {
			return Result{}, fmt.Errorf("existing entry_date invalid: %w", err)
		}
		warnCheck, err = checkPeriodDates(tenant.Company, []DateOnly{oldDate, newDate}, true)
		if err != nil {
			return Result{}, err
		}
		if err := ensureLinesNotClearedOrReconciled(txApp, tenant.Company.Id, existingLines); err != nil {
			if errors.Is(err, ErrJournalConflict) {
				return Result{}, ErrV1ReconciledLocked
			}
			return Result{}, err
		}
		oldAccountsByID, err = loadExistingLineAccountsByRecordID(txApp, tenant.Company.Id, existingLines, false)
		if err != nil {
			return Result{}, err
		}
		allAccounts := mergeAccountMaps(oldAccountsByID, accountsByRecordID(newAccountsByPublicID))
		deltas, err := computeV1DeltaFromExistingAndNew(existingLines, resolvedLines, newAccountsByPublicID)
		if err != nil {
			return Result{}, err
		}
		balancePlan, err = preflightAccountBalances(allAccounts, deltas)
		if err != nil {
			return Result{}, err
		}
	} else {
		oldAccountsByID = loadAccountsForSnapshotBestEffort(txApp, tenant.Company.Id, existingLines)
	}

	beforeSnap := snapshotV1JournalEntry(entry, existingLines, oldAccountsByID)
	nowUTC := time.Now().UTC()
	original := entry.Original()
	newRevision := currentRevision + 1

	entry.Set("entry_no", entryNo)
	entry.Set("entry_date", string(newDate))
	entry.Set("memo", input.Memo)
	entry.Set("revision", newRevision)
	if err := txApp.Save(entry); err != nil {
		if isUniqueConstraintError(err) {
			return Result{}, ErrV1EntryNoTaken
		}
		return Result{}, fmt.Errorf("update journal entry: %w", err)
	}

	for _, oldLine := range existingLines {
		if err := txApp.Delete(oldLine); err != nil {
			return Result{}, fmt.Errorf("delete replaced journal line: %w", err)
		}
	}

	newLines, err := createV1JournalLines(txApp, tenant.Company.Id, entry, newDate, wasPosted, resolvedLines, newAccountsByPublicID)
	if err != nil {
		return Result{}, err
	}

	if wasPosted {
		if err := applyAccountBalances(txApp, balancePlan); err != nil {
			return Result{}, err
		}
	}

	afterSnap := snapshotV1JournalEntry(entry, newLines, accountsByRecordID(newAccountsByPublicID))
	auditPayload := map[string]any{
		"before": beforeSnap,
		"after":  afterSnap,
	}
	changes := AuditModelChanges(AuditModelAttributes(original), AuditModelAttributes(entry))
	if len(changes) > 0 {
		auditPayload["changes"] = changes
	}
	attachWarningAudit(auditPayload, warnCheck)
	if wasPosted || len(changes) > 0 {
		if err := writeAuditRow(txApp, tenant, nowUTC, auditActionUpdated, entry.Id, auditPayload); err != nil {
			return Result{}, err
		}
	}
	if !wasPosted {
		for _, line := range newLines {
			if err := writeObservedSave(txApp, tenant, line, nil, "journal_line", true); err != nil {
				return Result{}, err
			}
		}
	}

	res := Result{
		EntryID:  input.EntryID,
		EntryNo:  entryNo,
		Revision: newRevision,
		Posted:   wasPosted,
	}
	dedupeKey := fmt.Sprintf("%s:%s:%d:r%d", auditActionUpdated, tenant.Company.Id, input.EntryID, newRevision)
	if err := writeOutboxRow(txApp, tenant, nowUTC, auditActionUpdated, dedupeKey, entry, res, newDate); err != nil {
		return Result{}, err
	}

	if idemKey != "" {
		if err := saveV1Idempotency(txApp, tenant, v1OpJournalUpdate, idemKey, requestHash, res); err != nil {
			return Result{}, err
		}
	}

	return res, nil
}

func (s *Service) v1PostInTx(txApp core.App, actor *access.Principal, companyID string, input V1JournalActionInput) (Result, error) {
	tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, postingAuthOptions)
	if err != nil {
		return Result{}, err
	}

	idemKey, requestHash, replayed, found, err := checkV1Idempotency[Result](txApp, tenant, v1OpJournalPost, input.IdempotencyKey, input)
	if err != nil {
		return Result{}, err
	}
	if found {
		replayed.Replayed = true
		return replayed, nil
	}

	entry, err := findJournalEntryByPublicID(txApp, tenant.Company.Id, input.EntryID)
	if err != nil {
		return Result{}, err
	}
	if isVoided(entry) {
		return Result{}, ErrV1AlreadyVoided
	}
	if entry.GetBool("is_posted") {
		return Result{}, ErrV1AlreadyPosted
	}
	if isSourceLinked(entry) {
		return Result{}, &V1SourceLinkedError{SourceKind: entry.GetString("source_kind")}
	}

	currentRevision, err := int64FromRecord(entry, "revision")
	if err != nil {
		return Result{}, fmt.Errorf("read journal entry revision: %w", err)
	}
	if currentRevision >= MaxSafeCents {
		return Result{}, fmt.Errorf("journal entry revision overflow: %w", ErrAmountRange)
	}

	entryDate, err := ParseDateOnly(strings.TrimSpace(entry.GetString("entry_date")))
	if err != nil {
		return Result{}, fmt.Errorf("%w: %w", ErrInvalidCommand, err)
	}

	lines, err := loadJournalLines(txApp, tenant.Company.Id, entry.Id)
	if err != nil {
		return Result{}, err
	}
	if err := validateStoredLinesForPost(lines); err != nil {
		return Result{}, err
	}

	warnCheck, err := checkPeriodDates(tenant.Company, []DateOnly{entryDate}, true)
	if err != nil {
		return Result{}, err
	}

	requireActive := strings.TrimSpace(entry.GetString("reverses_entry")) == ""
	accountsByID, err := loadExistingLineAccountsByRecordID(txApp, tenant.Company.Id, lines, requireActive)
	if err != nil {
		return Result{}, err
	}

	var reversedOriginal *core.Record
	if origID := strings.TrimSpace(entry.GetString("reverses_entry")); origID != "" {
		orig, err := txApp.FindRecordById(CollectionJournalEntries, origID)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return Result{}, fmt.Errorf("%w: reversed target entry no longer exists", ErrJournalConflict)
			}
			return Result{}, fmt.Errorf("load reversed target entry: %w", err)
		}
		if orig.GetString("company") != tenant.Company.Id {
			return Result{}, fmt.Errorf("%w: reversed target entry belongs to another company", ErrJournalConflict)
		}
		if !orig.GetBool("is_posted") || isVoided(orig) || strings.TrimSpace(orig.GetString("reversed_by_entry")) != "" {
			return Result{}, fmt.Errorf("%w: target entry cannot be linked as reversed", ErrJournalConflict)
		}
		reversedOriginal = orig
	}

	deltas, err := computeDeltaFromStoredLines(lines, false)
	if err != nil {
		return Result{}, err
	}
	balancePlan, err := preflightAccountBalances(accountsByID, deltas)
	if err != nil {
		return Result{}, err
	}

	nowUTC := time.Now().UTC()
	newRevision := currentRevision + 1
	entry.Set("is_posted", true)
	entry.Set("posted_at", nowUTC)
	if staffID := staffUserID(tenant.Principal); staffID != "" {
		entry.Set("posted_by_user", staffID)
	}
	entry.Set("revision", newRevision)
	if err := txApp.Save(entry); err != nil {
		return Result{}, fmt.Errorf("post journal entry: %w", err)
	}

	for _, line := range lines {
		line.Set("is_posted", true)
		line.Set("entry_date", string(entryDate))
		if err := txApp.Save(line); err != nil {
			return Result{}, fmt.Errorf("mark journal line posted: %w", err)
		}
	}

	if reversedOriginal != nil {
		origRev, err := int64FromRecord(reversedOriginal, "revision")
		if err != nil {
			return Result{}, fmt.Errorf("read reversed original revision: %w", err)
		}
		if origRev >= MaxSafeCents {
			return Result{}, fmt.Errorf("original entry revision overflow: %w", ErrAmountRange)
		}
		reversedOriginal.Set("reversed_by_entry", entry.Id)
		reversedOriginal.Set("revision", origRev+1)
		if err := txApp.Save(reversedOriginal); err != nil {
			return Result{}, fmt.Errorf("link reversed original entry: %w", err)
		}
	}

	if err := applyAccountBalances(txApp, balancePlan); err != nil {
		return Result{}, err
	}

	snap := snapshotV1JournalEntry(entry, lines, accountsByID)
	attachWarningAudit(snap, warnCheck)
	if err := writeAuditRow(txApp, tenant, nowUTC, auditActionPosted, entry.Id, snap); err != nil {
		return Result{}, err
	}

	res := Result{
		EntryID:  input.EntryID,
		EntryNo:  entry.GetString("entry_no"),
		Revision: newRevision,
		Posted:   true,
	}
	dedupeKey := fmt.Sprintf("%s:%s:%d:r%d", auditActionPosted, tenant.Company.Id, input.EntryID, newRevision)
	if err := writeOutboxRow(txApp, tenant, nowUTC, auditActionPosted, dedupeKey, entry, res, entryDate); err != nil {
		return Result{}, err
	}

	if idemKey != "" {
		if err := saveV1Idempotency(txApp, tenant, v1OpJournalPost, idemKey, requestHash, res); err != nil {
			return Result{}, err
		}
	}

	return res, nil
}

func (s *Service) v1DeleteOrVoidInTx(txApp core.App, actor *access.Principal, companyID string, input V1JournalActionInput) (V1JournalDeleteResult, error) {
	tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, postingAuthOptions)
	if err != nil {
		return V1JournalDeleteResult{}, err
	}

	idemKey, requestHash, replayed, found, err := checkV1Idempotency[V1JournalDeleteResult](txApp, tenant, v1OpJournalDelete, input.IdempotencyKey, input)
	if err != nil {
		return V1JournalDeleteResult{}, err
	}
	if found {
		replayed.Replayed = true
		return replayed, nil
	}

	entry, err := findJournalEntryByPublicID(txApp, tenant.Company.Id, input.EntryID)
	if err != nil {
		return V1JournalDeleteResult{}, err
	}
	if isVoided(entry) {
		return V1JournalDeleteResult{}, ErrV1AlreadyVoided
	}

	nowUTC := time.Now().UTC()

	if entry.GetBool("is_posted") {
		if isSourceLinked(entry) {
			return V1JournalDeleteResult{}, &V1SourceLinkedError{SourceKind: entry.GetString("source_kind"), Draft: false}
		}
		if strings.TrimSpace(entry.GetString("reversed_by_entry")) != "" {
			return V1JournalDeleteResult{}, ErrV1AlreadyReversed
		}

		origRevision, err := int64FromRecord(entry, "revision")
		if err != nil {
			return V1JournalDeleteResult{}, fmt.Errorf("read journal entry revision: %w", err)
		}
		if origRevision >= MaxSafeCents {
			return V1JournalDeleteResult{}, fmt.Errorf("journal entry revision overflow: %w", ErrAmountRange)
		}

		origLines, err := loadJournalLines(txApp, tenant.Company.Id, entry.Id)
		if err != nil {
			return V1JournalDeleteResult{}, err
		}
		if err := validateStoredLinesForPost(origLines); err != nil {
			return V1JournalDeleteResult{}, err
		}
		if err := ensureLinesNotClearedOrReconciled(txApp, tenant.Company.Id, origLines); err != nil {
			if errors.Is(err, ErrJournalConflict) {
				return V1JournalDeleteResult{}, ErrV1ReconciledLocked
			}
			return V1JournalDeleteResult{}, err
		}

		voidDate := companyToday(tenant.Company, nowUTC)
		warnCheck, err := checkPeriodDates(tenant.Company, []DateOnly{voidDate}, true)
		if err != nil {
			return V1JournalDeleteResult{}, err
		}

		accountsByID, err := loadExistingLineAccountsByRecordID(txApp, tenant.Company.Id, origLines, false)
		if err != nil {
			return V1JournalDeleteResult{}, err
		}

		deltas, err := computeDeltaFromStoredLines(origLines, true)
		if err != nil {
			return V1JournalDeleteResult{}, err
		}
		balancePlan, err := preflightAccountBalances(accountsByID, deltas)
		if err != nil {
			return V1JournalDeleteResult{}, err
		}

		reversalEntryNo, err := nextReversalEntryNo(txApp, entry, nowUTC)
		if err != nil {
			return V1JournalDeleteResult{}, err
		}
		reversalPublicID, err := NextSequence(txApp, SequenceScopePublicJournalEntries)
		if err != nil {
			return V1JournalDeleteResult{}, err
		}

		entriesCol, err := txApp.FindCollectionByNameOrId(CollectionJournalEntries)
		if err != nil {
			return V1JournalDeleteResult{}, fmt.Errorf("load %s collection: %w", CollectionJournalEntries, err)
		}

		reversal := core.NewRecord(entriesCol)
		reversal.Set("public_id", reversalPublicID)
		reversal.Set("company", tenant.Company.Id)
		reversal.Set("entry_no", reversalEntryNo)
		reversal.Set("entry_date", string(voidDate))
		reversal.Set("memo", "Reversal of "+entry.GetString("entry_no"))
		reversal.Set("is_posted", true)
		reversal.Set("posted_at", nowUTC)
		if staffID := staffUserID(tenant.Principal); staffID != "" {
			reversal.Set("posted_by_user", staffID)
		}
		reversal.Set("reverses_entry", entry.Id)
		reversal.Set("revision", int64(1))
		if err := txApp.Save(reversal); err != nil {
			return V1JournalDeleteResult{}, fmt.Errorf("create void reversal entry: %w", err)
		}

		reversalLines, err := createReversingLines(txApp, tenant.Company.Id, reversal, voidDate, true, origLines)
		if err != nil {
			return V1JournalDeleteResult{}, err
		}

		newOrigRevision := origRevision + 1
		entry.Set("voided_at", nowUTC)
		if staffID := staffUserID(tenant.Principal); staffID != "" {
			entry.Set("voided_by_user", staffID)
		}
		entry.Set("reversed_by_entry", reversal.Id)
		entry.Set("revision", newOrigRevision)
		if err := txApp.Save(entry); err != nil {
			return V1JournalDeleteResult{}, fmt.Errorf("mark original entry voided: %w", err)
		}

		if err := applyAccountBalances(txApp, balancePlan); err != nil {
			return V1JournalDeleteResult{}, err
		}

		reversalSnap := snapshotV1JournalEntry(reversal, reversalLines, accountsByID)
		attachWarningAudit(reversalSnap, warnCheck)
		if err := writeAuditRow(txApp, tenant, nowUTC, auditActionPosted, reversal.Id, reversalSnap); err != nil {
			return V1JournalDeleteResult{}, err
		}

		voidAuditPayload := map[string]any{
			"original":           snapshotV1JournalEntry(entry, origLines, accountsByID),
			"reversal_entry_id":  reversalPublicID,
			"reversal_record_id": reversal.Id,
			"reversal_entry_no":  reversalEntryNo,
		}
		attachWarningAudit(voidAuditPayload, warnCheck)
		if err := releaseJournalReconciliation(context.Background(), txApp, tenant, reversal.Id, nowUTC); err != nil {
			return V1JournalDeleteResult{}, err
		}
		if err := writeAuditRow(txApp, tenant, nowUTC, auditActionVoided, entry.Id, voidAuditPayload); err != nil {
			return V1JournalDeleteResult{}, err
		}

		outboxRes := Result{
			EntryID:    input.EntryID,
			EntryNo:    entry.GetString("entry_no"),
			Revision:   newOrigRevision,
			Posted:     true,
			ReversalID: reversalPublicID,
		}
		dedupeKey := fmt.Sprintf("%s:%s:%d:r%d:rev%d", auditActionVoided, tenant.Company.Id, input.EntryID, newOrigRevision, reversalPublicID)
		if err := writeOutboxRow(txApp, tenant, nowUTC, auditActionVoided, dedupeKey, entry, outboxRes, voidDate); err != nil {
			return V1JournalDeleteResult{}, err
		}

		res := V1JournalDeleteResult{
			Voided:     true,
			EntryID:    input.EntryID,
			EntryNo:    entry.GetString("entry_no"),
			Revision:   newOrigRevision,
			ReversalID: reversalPublicID,
		}
		if idemKey != "" {
			if err := saveV1Idempotency(txApp, tenant, v1OpJournalDelete, idemKey, requestHash, res); err != nil {
				return V1JournalDeleteResult{}, err
			}
		}
		return res, nil
	}

	// Draft entry: permanently delete lines and entry, recording audit rows for
	// each line and the header (matching DeleteDraftJournalEntry.php).
	if isSourceLinked(entry) {
		return V1JournalDeleteResult{}, &V1SourceLinkedError{SourceKind: entry.GetString("source_kind"), Draft: true}
	}

	lines, err := loadJournalLines(txApp, tenant.Company.Id, entry.Id)
	if err != nil {
		return V1JournalDeleteResult{}, err
	}
	accountsByID := loadAccountsForSnapshotBestEffort(txApp, tenant.Company.Id, lines)
	entrySnap := snapshotV1JournalEntry(entry, lines, accountsByID)

	actorCollection := strings.TrimSpace(tenant.Principal.Collection)
	if actorCollection == "" {
		actorCollection = string(tenant.Principal.Kind)
	}

	for _, line := range lines {
		lineID := line.Id
		linePublicID, _ := int64FromRecord(line, "public_id")
		debit, _ := int64FromRecord(line, "debit_cents")
		credit, _ := int64FromRecord(line, "credit_cents")
		if err := txApp.Delete(line); err != nil {
			return V1JournalDeleteResult{}, fmt.Errorf("delete draft journal line: %w", err)
		}
		if err := audit.Append(txApp, audit.Event{
			RequestDetails:  tenant.Principal.AuditRequest,
			CompanyID:       tenant.Company.Id,
			ActorCollection: actorCollection,
			ActorID:         tenant.Principal.ActorID,
			Action:          auditActionJournalLineDeleted,
			ResourceType:    auditResourceJournalLine,
			ResourceID:      lineID,
			OccurredAt:      nowUTC,
			Payload: map[string]any{
				"attributes":   AuditModelAttributes(line),
				"id":           linePublicID,
				"record_id":    lineID,
				"entry_id":     input.EntryID,
				"debit_cents":  debit,
				"credit_cents": credit,
			},
		}); err != nil {
			return V1JournalDeleteResult{}, fmt.Errorf("save draft line delete audit: %w", err)
		}
	}

	entryRecordID := entry.Id
	entryNo := entry.GetString("entry_no")
	entryDate, _ := ParseDateOnly(strings.TrimSpace(entry.GetString("entry_date")))
	if err := txApp.Delete(entry); err != nil {
		return V1JournalDeleteResult{}, fmt.Errorf("delete draft journal entry: %w", err)
	}

	entrySnap["attributes"] = AuditModelAttributes(entry)
	if err := writeAuditRow(txApp, tenant, nowUTC, auditActionJournalDeleted, entryRecordID, entrySnap); err != nil {
		return V1JournalDeleteResult{}, err
	}

	outboxRes := Result{
		EntryID: input.EntryID,
		EntryNo: entryNo,
		Posted:  false,
	}
	dedupeKey := fmt.Sprintf("%s:%s:%d:%s", auditActionJournalDeleted, tenant.Company.Id, input.EntryID, entryRecordID)
	if err := writeOutboxRow(txApp, tenant, nowUTC, auditActionJournalDeleted, dedupeKey, entry, outboxRes, entryDate); err != nil {
		return V1JournalDeleteResult{}, err
	}

	res := V1JournalDeleteResult{
		Voided:  false,
		EntryID: input.EntryID,
		EntryNo: entryNo,
	}
	if idemKey != "" {
		if err := saveV1Idempotency(txApp, tenant, v1OpJournalDelete, idemKey, requestHash, res); err != nil {
			return V1JournalDeleteResult{}, err
		}
	}
	return res, nil
}

// ---------------------------------------------------------------------------
// Validation, control-account contact rules, and foreign-currency resolution
// ---------------------------------------------------------------------------

type v1ResolvedLine struct {
	accountPublicID    int64
	debit              Cents
	credit             Cents
	memo               string
	contactRecordID    string
	taxCodeRecordID    string
	currencyCode       string
	fxRate             string
	foreignDebitCents  Cents
	foreignCreditCents Cents
	classRecordID      string
	locationRecordID   string
	fundRecordID       string
	derived            bool
	origIndex          int
}

// resolveJournalNewContacts mints any contact typed into a journal line's
// AR/AP picker before validation, inside the entry's transaction. Lines with
// no amount or a non-control account are left for the normal validator to
// reject, so a failed save never leaves a contact behind.
func resolveJournalNewContacts(txApp core.App, tenant *access.AuthorizedTenant, actor *access.Principal, input V1JournalSaveInput) (V1JournalSaveInput, error) {
	input.Lines = slices.Clone(input.Lines)
	for i := range input.Lines {
		line := &input.Lines[i]
		role, err := newDocumentLineContactRole(txApp, tenant, line.AccountID, line.ContactID, line.NewContactName)
		if err != nil {
			return input, err
		}
		if role == nil || (line.DebitCents == 0 && line.CreditCents == 0 && line.ForeignDebitCents == 0 && line.ForeignCreditCents == 0) {
			continue
		}
		contact, err := createDocumentContactInTx(txApp, tenant, actor, line.NewContactName, line.ContactID, *role)
		if err != nil {
			return input, err
		}
		line.ContactID = contact.GetInt64("public_id")
	}
	return input, nil
}

func validateAndResolveV1Save(
	txApp core.App,
	tenant *access.AuthorizedTenant,
	input V1JournalSaveInput,
) (DateOnly, string, []v1ResolvedLine, map[int64]*core.Record, error) {
	fields := make(map[string][]string)
	addErr := func(key, msg string) {
		if _, exists := fields[key]; !exists {
			fields[key] = []string{msg}
		}
	}

	entryDate, err := ParseDateOnly(strings.TrimSpace(input.EntryDate))
	if err != nil {
		addErr("entry_date", "The entry date field must be a valid date.")
	}
	if err := validateMemo(input.Memo); err != nil || strings.ContainsRune(input.Memo, 0) {
		addErr("memo", "The memo field is invalid.")
	}
	entryNo, err := validateOptionalEntryNo(input.EntryNo)
	if err != nil {
		addErr("entry_no", "The entry no field must not be greater than 40 characters.")
	}

	if len(input.Lines) < 2 {
		addErr("lines", "The lines field must have at least 2 items.")
	} else if len(input.Lines) > v1MaxJournalLines {
		addErr("lines", fmt.Sprintf("The lines field must not have more than %d items.", v1MaxJournalLines))
	}

	if len(fields) > 0 {
		return "", "", nil, nil, &V1FieldErrors{Fields: fields}
	}

	accountsByPublicID := make(map[int64]*core.Record, len(input.Lines))
	contactsByPublicID := make(map[int64]*core.Record)
	taxCodesByPublicID := make(map[int64]*core.Record)
	dimensionRecords := make(map[string]*core.Record)

	for i, line := range input.Lines {
		prefix := fmt.Sprintf("lines.%d.", i)
		if line.AccountID <= 0 || line.AccountID > MaxSafeCents {
			addErr(prefix+"account_id", "The selected account id is invalid.")
		} else if _, loaded := accountsByPublicID[line.AccountID]; !loaded {
			acc, lookupErr := txApp.FindFirstRecordByFilter(
				CollectionAccounts,
				"company = {:company} && public_id = {:public_id}",
				dbx.Params{"company": tenant.Company.Id, "public_id": line.AccountID},
			)
			if lookupErr != nil {
				if errors.Is(lookupErr, sql.ErrNoRows) {
					addErr(prefix+"account_id", "The selected account id is invalid.")
				} else {
					return "", "", nil, nil, fmt.Errorf("lookup account %d: %w", line.AccountID, lookupErr)
				}
			} else if err := validateAccountEligibility(acc, tenant.Company.Id, true); err != nil {
				addErr(prefix+"account_id", "The selected account id is invalid.")
			} else {
				accountsByPublicID[line.AccountID] = acc
			}
		}

		if utf8.RuneCountInString(line.Memo) > v1MaxLineMemo || strings.ContainsRune(line.Memo, 0) {
			addErr(prefix+"memo", "The memo field must not be greater than 1000 characters.")
		}
		if _, err := validateNonNegativeCents(line.DebitCents); err != nil {
			addErr(prefix+"debit_cents", "The debit cents field must be a non-negative integer.")
		}
		if _, err := validateNonNegativeCents(line.CreditCents); err != nil {
			addErr(prefix+"credit_cents", "The credit cents field must be a non-negative integer.")
		}
		if _, err := validateNonNegativeCents(line.ForeignDebitCents); err != nil {
			addErr(prefix+"foreign_debit_cents", "The foreign debit cents field must be a non-negative integer.")
		}
		if _, err := validateNonNegativeCents(line.ForeignCreditCents); err != nil {
			addErr(prefix+"foreign_credit_cents", "The foreign credit cents field must be a non-negative integer.")
		}

		if line.ContactID != 0 {
			if line.ContactID < 0 || line.ContactID > MaxSafeCents {
				addErr(prefix+"contact_id", "The selected contact id is invalid.")
			} else if _, loaded := contactsByPublicID[line.ContactID]; !loaded {
				contact, lookupErr := txApp.FindFirstRecordByFilter(
					CollectionContacts,
					"company = {:company} && public_id = {:public_id} && deleted_at = ''",
					dbx.Params{"company": tenant.Company.Id, "public_id": line.ContactID},
				)
				if lookupErr != nil {
					if errors.Is(lookupErr, sql.ErrNoRows) {
						addErr(prefix+"contact_id", "The selected contact id is invalid.")
					} else {
						return "", "", nil, nil, fmt.Errorf("lookup contact %d: %w", line.ContactID, lookupErr)
					}
				} else {
					contactsByPublicID[line.ContactID] = contact
				}
			}
		}

		if line.TaxCodeID != 0 {
			if line.TaxCodeID < 0 || line.TaxCodeID > MaxSafeCents {
				addErr(prefix+"tax_code_id", "The selected tax code id is invalid.")
			} else if _, loaded := taxCodesByPublicID[line.TaxCodeID]; !loaded {
				taxCode, lookupErr := txApp.FindFirstRecordByFilter(
					CollectionTaxCodes,
					"company = {:company} && public_id = {:public_id}",
					dbx.Params{"company": tenant.Company.Id, "public_id": line.TaxCodeID},
				)
				if lookupErr != nil {
					if errors.Is(lookupErr, sql.ErrNoRows) {
						addErr(prefix+"tax_code_id", "The selected tax code id is invalid.")
					} else {
						return "", "", nil, nil, fmt.Errorf("lookup tax code %d: %w", line.TaxCodeID, lookupErr)
					}
				} else {
					taxCodesByPublicID[line.TaxCodeID] = taxCode
				}
			}
		}

		for _, dimension := range []struct {
			name       string
			input      int64
			collection string
			mapKey     string
		}{
			{"class_id", line.ClassID, CollectionClassifications, "class"},
			{"location_id", line.LocationID, CollectionLocations, "location"},
			{"fund_id", line.FundID, CollectionFunds, "fund"},
		} {
			if dimension.input == 0 {
				continue
			}
			key := dimension.mapKey + ":" + strconv.FormatInt(dimension.input, 10)
			if dimension.input < 0 || dimension.input > MaxSafeCents {
				addErr(prefix+dimension.name, "The selected id is invalid.")
				continue
			}
			if _, loaded := dimensionRecords[key]; loaded {
				continue
			}
			record, lookupErr := txApp.FindFirstRecordByFilter(
				dimension.collection,
				"company = {:company} && public_id = {:public_id}",
				dbx.Params{"company": tenant.Company.Id, "public_id": dimension.input},
			)
			if lookupErr != nil {
				if errors.Is(lookupErr, sql.ErrNoRows) {
					addErr(prefix+dimension.name, "The selected id is invalid.")
				} else {
					return "", "", nil, nil, fmt.Errorf("lookup %s %d: %w", dimension.name, dimension.input, lookupErr)
				}
			} else {
				dimensionRecords[key] = record
			}
		}
	}

	if len(fields) > 0 {
		return "", "", nil, nil, &V1FieldErrors{Fields: fields}
	}

	homeCurrency := strings.ToUpper(strings.TrimSpace(tenant.Company.GetString("currency_code")))

	type cachedFXRate struct {
		rate  string
		found bool
	}
	rateCache := make(map[string]cachedFXRate)
	lookupRate := func(currency string) (string, bool, error) {
		if entry, ok := rateCache[currency]; ok {
			return entry.rate, entry.found, nil
		}
		rate, lookupErr := LookupExchangeRate(txApp, tenant.Company.Id, currency, homeCurrency, entryDate)
		if lookupErr != nil {
			if errors.Is(lookupErr, ErrMissingExchangeRate) {
				rateCache[currency] = cachedFXRate{}
				return "", false, nil
			}
			return "", false, lookupErr
		}
		rateCache[currency] = cachedFXRate{rate: rate, found: true}
		return rate, true, nil
	}

	// Resolve foreign currency amounts and verify control-account contact rules.
	resolved := make([]v1ResolvedLine, 0, len(input.Lines))
	for i, line := range input.Lines {
		prefix := fmt.Sprintf("lines.%d.", i)
		acc := accountsByPublicID[line.AccountID]
		accCurrency := strings.ToUpper(strings.TrimSpace(acc.GetString("currency_code")))
		if accCurrency == homeCurrency {
			accCurrency = ""
		}

		// ControlAccountLineRules: AR lines require a customer; AP lines require a vendor.
		if line.DebitCents != 0 || line.CreditCents != 0 || line.ForeignDebitCents != 0 || line.ForeignCreditCents != 0 {
			subtype := acc.GetString("subtype")
			contact := contactsByPublicID[line.ContactID]
			switch subtype {
			case "accounts_receivable":
				if contact == nil || !contact.GetBool("is_customer") {
					addErr(prefix+"contact_id", "Select a valid customer for the Accounts Receivable line.")
				}
			case "accounts_payable":
				if contact == nil || !contact.GetBool("is_vendor") {
					addErr(prefix+"contact_id", "Select a valid vendor for the Accounts Payable line.")
				}
			}
		}

		resLine, fieldName, errMsg, fxErr := resolveV1FXLine(line, accCurrency, homeCurrency, i, lookupRate)
		if fxErr != nil {
			return "", "", nil, nil, fxErr
		}
		if errMsg != "" {
			addErr(prefix+fieldName, errMsg)
			continue
		}
		if resLine.debit > 0 && resLine.credit > 0 {
			addErr(prefix+"credit_cents", "A journal line cannot carry both debit and credit amounts.")
			continue
		}
		if resLine.foreignDebitCents > 0 && resLine.foreignCreditCents > 0 {
			addErr(prefix+"foreign_credit_cents", "A journal line cannot carry both foreign debit and foreign credit amounts.")
			continue
		}
		if contact := contactsByPublicID[line.ContactID]; contact != nil {
			resLine.contactRecordID = contact.Id
		}
		if taxCode := taxCodesByPublicID[line.TaxCodeID]; taxCode != nil {
			resLine.taxCodeRecordID = taxCode.Id
		}
		resLine.classRecordID = dimensionRecordID(dimensionRecords, "class", line.ClassID)
		resLine.locationRecordID = dimensionRecordID(dimensionRecords, "location", line.LocationID)
		resLine.fundRecordID = dimensionRecordID(dimensionRecords, "fund", line.FundID)
		resolved = append(resolved, resLine)
	}

	if len(fields) > 0 {
		return "", "", nil, nil, &V1FieldErrors{Fields: fields}
	}

	plugV1Rounding(resolved)

	// Drop all-zero lines (matching SaveJournalEntry.php lines 105-108) and check
	// total debits/credits stay within safe cent bounds.
	kept := make([]v1ResolvedLine, 0, len(resolved))
	var totalDebits, totalCredits Cents
	for _, rl := range resolved {
		if rl.debit == 0 && rl.credit == 0 && rl.foreignDebitCents == 0 && rl.foreignCreditCents == 0 {
			continue
		}
		var addErrCents error
		totalDebits, addErrCents = totalDebits.Add(rl.debit)
		if addErrCents != nil {
			return "", "", nil, nil, fmt.Errorf("%w: total debits: %w", ErrInvalidCommand, addErrCents)
		}
		totalCredits, addErrCents = totalCredits.Add(rl.credit)
		if addErrCents != nil {
			return "", "", nil, nil, fmt.Errorf("%w: total credits: %w", ErrInvalidCommand, addErrCents)
		}
		kept = append(kept, rl)
	}

	return entryDate, entryNo, kept, accountsByPublicID, nil
}

// NormalizeFXRate formats a positive decimal exchange rate with up to 10 whole
// digits and 8 decimal places without trailing zeros (matching Currency::normalizeRate).
func NormalizeFXRate(raw string) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", false
	}
	trimmed = strings.TrimPrefix(trimmed, "+")
	parts := fxRatePattern.FindStringSubmatch(trimmed)
	if parts == nil {
		return "", false
	}
	whole := strings.TrimLeft(parts[1], "0")
	frac := strings.TrimRight(parts[2], "0")
	if whole == "" && frac == "" {
		return "", false
	}
	if whole == "" {
		whole = "0"
	}
	if frac == "" {
		return whole, true
	}
	return whole + "." + frac, true
}

func resolveV1FXLine(
	line V1JournalLineInput,
	accountForeignCurrency, homeCurrency string,
	idx int,
	rateFor func(currency string) (string, bool, error),
) (v1ResolvedLine, string, string, error) {
	base := v1ResolvedLine{
		accountPublicID: line.AccountID,
		debit:           line.DebitCents,
		credit:          line.CreditCents,
		memo:            line.Memo,
		origIndex:       idx,
	}

	lineCurrency := strings.ToUpper(strings.TrimSpace(line.CurrencyCode))
	if lineCurrency == homeCurrency {
		lineCurrency = ""
	}
	rateRaw := strings.TrimSpace(line.FXRate)
	rateGiven := rateRaw != ""

	// Home-currency account: keep only a complete foreign memo (matching ForeignJournalLines::resolveHomeLine).
	if accountForeignCurrency == "" {
		if lineCurrency == "" && !rateGiven && line.ForeignDebitCents == 0 && line.ForeignCreditCents == 0 {
			return base, "", "", nil
		}
		rate, rateOK := NormalizeFXRate(rateRaw)
		complete := lineCurrency != "" && rateOK &&
			(line.ForeignDebitCents != 0 || line.ForeignCreditCents != 0) &&
			(line.DebitCents != 0) == (line.ForeignDebitCents != 0) &&
			(line.CreditCents != 0) == (line.ForeignCreditCents != 0)
		if !complete {
			field := "currency_code"
			switch {
			case line.ForeignDebitCents != 0:
				field = "foreign_debit_cents"
			case line.ForeignCreditCents != 0:
				field = "foreign_credit_cents"
			case rateGiven:
				field = "fx_rate"
			}
			return base, field, "This account is in the home currency, so the line takes no foreign amount or exchange rate.", nil
		}
		base.currencyCode = lineCurrency
		base.fxRate = rate
		base.foreignDebitCents = line.ForeignDebitCents
		base.foreignCreditCents = line.ForeignCreditCents
		return base, "", "", nil
	}

	// Foreign-currency account.
	if lineCurrency != "" && lineCurrency != accountForeignCurrency {
		return base, "currency_code", fmt.Sprintf("This account is in %s.", accountForeignCurrency), nil
	}

	var rate string
	if rateGiven {
		normalized, ok := NormalizeFXRate(rateRaw)
		if !ok {
			return base, "fx_rate", "Enter an exchange rate above zero, with at most 8 decimal places.", nil
		}
		rate = normalized
	}

	homeGiven := line.DebitCents != 0 || line.CreditCents != 0
	foreignGiven := line.ForeignDebitCents != 0 || line.ForeignCreditCents != 0

	if !homeGiven && !foreignGiven {
		base.currencyCode = accountForeignCurrency
		base.fxRate = rate
		return base, "", "", nil
	}

	if homeGiven && foreignGiven {
		if (line.DebitCents != 0) != (line.ForeignDebitCents != 0) || (line.CreditCents != 0) != (line.ForeignCreditCents != 0) {
			field := "foreign_credit_cents"
			if (line.DebitCents != 0) != (line.ForeignDebitCents != 0) {
				field = "foreign_debit_cents"
			}
			return base, field, "Put the home and foreign amounts on the same side of the line.", nil
		}
		if rate == "" {
			implied, ok := impliedFXRate(int64(line.DebitCents+line.CreditCents), int64(line.ForeignDebitCents+line.ForeignCreditCents))
			if !ok {
				return base, "fx_rate", "The home and foreign amounts don’t give a usable exchange rate.", nil
			}
			rate = implied
		}
		tol, ok := fxToleranceCents(rate)
		if !ok {
			return base, "fx_rate", "Enter an exchange rate above zero, with at most 8 decimal places.", nil
		}
		checks := []struct {
			home    Cents
			foreign Cents
			field   string
		}{
			{line.DebitCents, line.ForeignDebitCents, "foreign_debit_cents"},
			{line.CreditCents, line.ForeignCreditCents, "foreign_credit_cents"},
		}
		for _, chk := range checks {
			converted, err := chk.foreign.MultiplyDecimal(rate, RoundHalfAwayFromZero)
			if err != nil {
				return base, chk.field, "The home amount doesn’t match the foreign amount at this exchange rate.", nil
			}
			diff := int64(chk.home) - int64(converted)
			if diff < 0 {
				diff = -diff
			}
			if diff > tol {
				return base, chk.field, "The home amount doesn’t match the foreign amount at this exchange rate.", nil
			}
		}
		base.currencyCode = accountForeignCurrency
		base.fxRate = rate
		base.foreignDebitCents = line.ForeignDebitCents
		base.foreignCreditCents = line.ForeignCreditCents
		return base, "", "", nil
	}

	// Only home or only foreign was given: fall back to the stored exchange
	// rate on or before entry_date (company override first, then shared rate).
	// External provider HTTP calls are never performed inside the journal tx.
	if rate == "" && rateFor != nil {
		storedRate, found, err := rateFor(accountForeignCurrency)
		if err != nil {
			return base, "", "", err
		}
		if found {
			if normalized, ok := NormalizeFXRate(storedRate); ok {
				rate = normalized
			}
		}
	}
	if rate == "" {
		return base, "fx_rate", fmt.Sprintf("No %s exchange rate is on file for this date. Enter the rate on the line.", accountForeignCurrency), nil
	}

	if homeGiven {
		fDebit, err := line.DebitCents.DivideDecimal(rate, RoundHalfAwayFromZero)
		if err != nil {
			return base, "fx_rate", "Enter an exchange rate above zero, with at most 8 decimal places.", nil
		}
		fCredit, err := line.CreditCents.DivideDecimal(rate, RoundHalfAwayFromZero)
		if err != nil {
			return base, "fx_rate", "Enter an exchange rate above zero, with at most 8 decimal places.", nil
		}
		base.currencyCode = accountForeignCurrency
		base.fxRate = rate
		base.foreignDebitCents = fDebit
		base.foreignCreditCents = fCredit
		return base, "", "", nil
	}

	hDebit, err := line.ForeignDebitCents.MultiplyDecimal(rate, RoundHalfAwayFromZero)
	if err != nil {
		return base, "foreign_debit_cents", "The foreign debit amount overflows the supported cent range.", nil
	}
	hCredit, err := line.ForeignCreditCents.MultiplyDecimal(rate, RoundHalfAwayFromZero)
	if err != nil {
		return base, "foreign_credit_cents", "The foreign credit amount overflows the supported cent range.", nil
	}
	base.debit = hDebit
	base.credit = hCredit
	base.currencyCode = accountForeignCurrency
	base.fxRate = rate
	base.foreignDebitCents = line.ForeignDebitCents
	base.foreignCreditCents = line.ForeignCreditCents
	base.derived = true
	return base, "", "", nil
}

func impliedFXRate(homeCents, foreignCents int64) (string, bool) {
	if foreignCents <= 0 || homeCents <= 0 {
		return "", false
	}
	// Round (home / foreign) to 8 decimal places, half-up.
	scale := big.NewInt(100_000_000)
	num := new(big.Int).Mul(big.NewInt(homeCents), scale)
	den := big.NewInt(foreignCents)
	q, r := new(big.Int).QuoRem(num, den, new(big.Int))
	if new(big.Int).Lsh(r, 1).Cmp(den) >= 0 {
		q.Add(q, big.NewInt(1))
	}
	if q.Sign() <= 0 {
		return "", false
	}
	whole, frac := new(big.Int).QuoRem(q, scale, new(big.Int))
	formatted := fmt.Sprintf("%s.%08d", whole.String(), frac.Int64())
	return NormalizeFXRate(formatted)
}

func fxToleranceCents(rate string) (int64, bool) {
	r, err := parseFixedDecimal(rate)
	if err != nil || r.Sign() <= 0 {
		return 0, false
	}
	// max(1, roundHalfUp(rate / 2))
	half := new(big.Rat).Quo(r, big.NewRat(2, 1))
	q, rem := new(big.Int).QuoRem(half.Num(), half.Denom(), new(big.Int))
	if new(big.Int).Lsh(rem, 1).Cmp(half.Denom()) >= 0 {
		q.Add(q, big.NewInt(1))
	}
	if !q.IsInt64() {
		return 0, false
	}
	tol := q.Int64()
	if tol < 1 {
		tol = 1
	}
	return tol, true
}

// plugV1Rounding mirrors ForeignJournalLines::plugRounding: when derived
// foreign-to-home lines balance exactly before per-line rounding, spread the
// rounding residual 1 cent at a time across the largest derived lines.
func plugV1Rounding(lines []v1ResolvedLine) {
	var derived []int
	for i := range lines {
		if lines[i].derived {
			derived = append(derived, i)
		}
	}
	if len(derived) == 0 {
		return
	}

	var rounded int64
	exact := new(big.Rat)
	for _, l := range lines {
		signed := int64(l.debit) - int64(l.credit)
		rounded += signed
		if l.derived {
			rate, err := parseFixedDecimal(l.fxRate)
			if err != nil {
				return
			}
			fSigned := int64(l.foreignDebitCents) - int64(l.foreignCreditCents)
			exact.Add(exact, new(big.Rat).Mul(big.NewRat(fSigned, 1), rate))
		} else {
			exact.Add(exact, big.NewRat(signed, 1))
		}
	}

	if rounded == 0 || exact.Sign() != 0 {
		return
	}

	sizeOf := func(l v1ResolvedLine) int64 {
		v := int64(l.debit) - int64(l.credit)
		if v < 0 {
			return -v
		}
		return v
	}
	sort.Slice(derived, func(a, b int) bool {
		sa, sb := sizeOf(lines[derived[a]]), sizeOf(lines[derived[b]])
		if sa != sb {
			return sa > sb
		}
		return derived[a] < derived[b]
	})

	step := int64(1)
	if rounded > 0 {
		step = -1
	}
	remaining := rounded
	if remaining < 0 {
		remaining = -remaining
	}

	for _, i := range derived {
		if remaining == 0 {
			break
		}
		l := lines[i]
		if l.debit >= l.credit {
			before := int64(l.debit)
			after := before + step
			if after <= 0 {
				continue
			}
			l.debit = Cents(after)
		} else {
			before := int64(l.credit)
			after := before - step
			if after <= 0 {
				continue
			}
			l.credit = Cents(after)
		}
		lines[i] = l
		remaining--
	}
}

func ensureV1Balanced(lines []v1ResolvedLine) error {
	var debits, credits Cents
	var err error
	for _, l := range lines {
		debits, err = debits.Add(l.debit)
		if err != nil {
			return fmt.Errorf("%w: %w", ErrInvalidCommand, err)
		}
		credits, err = credits.Add(l.credit)
		if err != nil {
			return fmt.Errorf("%w: %w", ErrInvalidCommand, err)
		}
	}
	if debits == 0 || debits != credits {
		return fmt.Errorf("%w: debits=%d credits=%d", ErrUnbalanced, debits, credits)
	}
	return nil
}

func computeV1NewLineDeltas(lines []v1ResolvedLine, accountsByPublicID map[int64]*core.Record) map[string]*rawAccountDelta {
	deltas := make(map[string]*rawAccountDelta, len(lines))
	for _, l := range lines {
		acc := accountsByPublicID[l.accountPublicID]
		addDelta(deltas, acc.Id, l.debit, l.credit)
	}
	return deltas
}

func computeV1DeltaFromExistingAndNew(
	existingLines []*core.Record,
	newLines []v1ResolvedLine,
	newAccountsByPublicID map[int64]*core.Record,
) (map[string]*rawAccountDelta, error) {
	deltas, err := computeDeltaFromStoredLines(existingLines, true)
	if err != nil {
		return nil, err
	}
	for _, l := range newLines {
		acc := newAccountsByPublicID[l.accountPublicID]
		addDelta(deltas, acc.Id, l.debit, l.credit)
	}
	return deltas, nil
}

func dimensionRecordID(records map[string]*core.Record, kind string, publicID int64) string {
	if publicID == 0 {
		return ""
	}
	if record := records[kind+":"+strconv.FormatInt(publicID, 10)]; record != nil {
		return record.Id
	}
	return ""
}

func createV1JournalLines(
	txApp core.App,
	companyID string,
	entry *core.Record,
	entryDate DateOnly,
	posted bool,
	lines []v1ResolvedLine,
	accountsByPublicID map[int64]*core.Record,
) ([]*core.Record, error) {
	linesCol, err := txApp.FindCollectionByNameOrId(CollectionJournalLines)
	if err != nil {
		return nil, fmt.Errorf("load %s collection: %w", CollectionJournalLines, err)
	}

	created := make([]*core.Record, 0, len(lines))
	for i, line := range lines {
		linePublicID, err := NextSequence(txApp, SequenceScopePublicJournalLines)
		if err != nil {
			return nil, err
		}
		acc := accountsByPublicID[line.accountPublicID]
		rec := core.NewRecord(linesCol)
		rec.Set("public_id", linePublicID)
		rec.Set("company", companyID)
		rec.Set("journal_entry", entry.Id)
		rec.Set("account", acc.Id)
		rec.Set("debit_cents", int64(line.debit))
		rec.Set("credit_cents", int64(line.credit))
		rec.Set("memo", line.memo)
		if line.contactRecordID != "" && linesCol.Fields.GetByName("contact") != nil {
			rec.Set("contact", line.contactRecordID)
		}
		if line.taxCodeRecordID != "" {
			if linesCol.Fields.GetByName("tax_code") == nil {
				return nil, fmt.Errorf("%w: journal_lines.tax_code schema field is missing", ErrInvalidCommand)
			}
			rec.Set("tax_code", line.taxCodeRecordID)
		}
		if line.currencyCode != "" {
			rec.Set("currency_code", line.currencyCode)
			rec.Set("fx_rate", line.fxRate)
			rec.Set("foreign_debit_cents", int64(line.foreignDebitCents))
			rec.Set("foreign_credit_cents", int64(line.foreignCreditCents))
		}
		for _, dimension := range []struct {
			field string
			value string
		}{
			{"class", line.classRecordID},
			{"location", line.locationRecordID},
			{"fund", line.fundRecordID},
		} {
			if dimension.value != "" && linesCol.Fields.GetByName(dimension.field) != nil {
				rec.Set(dimension.field, dimension.value)
			}
		}
		rec.Set("line_order", i)
		rec.Set("is_posted", posted)
		rec.Set("entry_date", string(entryDate))
		if err := txApp.Save(rec); err != nil {
			return nil, fmt.Errorf("save journal line %d: %w", i, err)
		}
		created = append(created, rec)
	}
	return created, nil
}

func snapshotV1JournalEntry(entry *core.Record, lines []*core.Record, accountsByID map[string]*core.Record) map[string]any {
	snap := snapshotJournalEntry(entry, lines, accountsByID)
	lineSnaps, ok := snap["lines"].([]map[string]any)
	if !ok || len(lineSnaps) != len(lines) {
		return snap
	}
	for i, line := range lines {
		if contactID := strings.TrimSpace(line.GetString("contact")); contactID != "" {
			lineSnaps[i]["contact_record_id"] = contactID
		}
		if taxCodeID := strings.TrimSpace(line.GetString("tax_code")); taxCodeID != "" {
			lineSnaps[i]["tax_code_record_id"] = taxCodeID
		}
		if cc := strings.TrimSpace(line.GetString("currency_code")); cc != "" {
			lineSnaps[i]["currency_code"] = cc
			lineSnaps[i]["fx_rate"] = line.GetString("fx_rate")
			fDebit, _ := int64FromRecord(line, "foreign_debit_cents")
			fCredit, _ := int64FromRecord(line, "foreign_credit_cents")
			lineSnaps[i]["foreign_debit_cents"] = fDebit
			lineSnaps[i]["foreign_credit_cents"] = fCredit
		}
	}
	return snap
}

// ---------------------------------------------------------------------------
// Generic v1 idempotency helpers backed by ll_command_results
// ---------------------------------------------------------------------------

func checkV1Idempotency[T any](
	txApp core.App,
	tenant *access.AuthorizedTenant,
	operation string,
	rawKey string,
	payload any,
) (string, string, T, bool, error) {
	var zero T
	key := strings.TrimSpace(rawKey)
	if key == "" {
		return "", "", zero, false, nil
	}
	if utf8.RuneCountInString(key) > maxIdempotencyKeyRunes || strings.ContainsAny(key, "\r\n\x00,") {
		return "", "", zero, false, fmt.Errorf("%w: invalid idempotency key", ErrInvalidCommand)
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return "", "", zero, false, fmt.Errorf("hash v1 command payload: %w", err)
	}
	sum := sha256.Sum256(raw)
	requestHash := hex.EncodeToString(sum[:])

	rec, err := txApp.FindFirstRecordByFilter(
		CollectionCommandResults,
		"company = {:company} && actor_id = {:actor_id} && operation = {:operation} && key = {:key}",
		dbx.Params{
			"company":   tenant.Company.Id,
			"actor_id":  tenant.Principal.ActorID,
			"operation": operation,
			"key":       key,
		},
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return key, requestHash, zero, false, nil
		}
		return "", "", zero, false, fmt.Errorf("lookup v1 idempotency record: %w", err)
	}

	if subtle.ConstantTimeCompare([]byte(rec.GetString("request_hash")), []byte(requestHash)) != 1 {
		return "", "", zero, false, ErrV1IdempotencyClash
	}

	var stored T
	if err := rec.UnmarshalJSONField("result", &stored); err != nil {
		return "", "", zero, false, fmt.Errorf("decode stored v1 idempotency result: %w", err)
	}
	return key, requestHash, stored, true, nil
}

func saveV1Idempotency(
	txApp core.App,
	tenant *access.AuthorizedTenant,
	operation, key, requestHash string,
	result any,
) error {
	col, err := txApp.FindCollectionByNameOrId(CollectionCommandResults)
	if err != nil {
		return fmt.Errorf("load %s collection: %w", CollectionCommandResults, err)
	}
	rec := core.NewRecord(col)
	rec.Set("company", tenant.Company.Id)
	rec.Set("actor_id", tenant.Principal.ActorID)
	rec.Set("operation", operation)
	rec.Set("key", key)
	rec.Set("request_hash", requestHash)
	rec.Set("result", result)
	if err := txApp.Save(rec); err != nil {
		if isUniqueConstraintError(err) {
			return fmt.Errorf("%w: concurrent v1 idempotency key insert: %w", errRetryableTxRace, err)
		}
		return fmt.Errorf("save v1 idempotency result: %w", err)
	}
	return nil
}
