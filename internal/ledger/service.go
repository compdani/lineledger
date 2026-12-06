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
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/audit"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/payroll"
)

const (
	maxEntryNoRunes        = 40
	maxLongTextBytes       = 65535
	maxIdempotencyKeyRunes = 128
	maxJournalLines        = 65536
	maxAuditPayloadBytes   = 120000
	maxTxRetryAttempts     = 200

	normalBalanceDebit  = "debit"
	normalBalanceCredit = "credit"

	outboxStatePending = "pending"

	auditActionCreated  = "journal_entry.created"
	auditActionUpdated  = "journal_entry.updated"
	auditActionPosted   = "journal_entry.posted"
	auditActionVoided   = "journal_entry.voided"
	auditActionReversed = "journal_entry.reversed"

	auditResourceJournalEntry = "journal_entry"
)

var postingAuthOptions = access.CompanyAuthOptions{
	AllowedAudiences: []access.ActorKind{
		access.ActorStaff,
		access.ActorAPIKey,
		access.ActorIntegration,
		access.ActorWorker,
	},
	AllSections:    []auth.Section{auth.SectionAccounting},
	RequiredScopes: []string{"journal-entries:write"},
}

// Service implements LineLedger's transactional manual journal posting kernel
// (migration plan Phase 2 items 21–23). Every command reauthorizes live inside
// a single PocketBase write transaction and uses only txApp for all reads and
// writes so failures roll back sequences, journal headers/lines, account
// balances, audit rows, outbox intents, and idempotency records atomically.
type Service struct {
	taxCalculator payroll.TaxCalculator
	app           core.App
	authorizer    *access.Access
}

// NewService constructs a posting Service bound to app and authorizer.
// If authorizer is nil, a fail-closed default access.Access instance is used.
func NewService(app core.App, authorizer *access.Access) *Service {
	return NewServiceWithTaxCalculator(app, authorizer, payroll.NoWithholding{})
}

// NewServiceWithTaxCalculator supplies the payroll tax strategy for this service.
func NewServiceWithTaxCalculator(app core.App, authorizer *access.Access, calculator payroll.TaxCalculator) *Service {
	if calculator == nil {
		calculator = payroll.NoWithholding{}
	}
	if authorizer == nil {
		authorizer = access.New()
	}
	return &Service{
		taxCalculator: calculator,
		app:           app,
		authorizer:    authorizer,
	}
}

// WithApp runs this service inside the caller's transaction, so its writes
// commit or roll back with the caller's.
func (s *Service) WithApp(tx core.App) *Service {
	return &Service{taxCalculator: s.taxCalculator, app: tx, authorizer: s.authorizer}
}

// Execute runs one manual journal lifecycle command atomically inside a single
// database transaction with live SectionAccounting authorization, revision and
// idempotency enforcement, period lock/warning and clearing guards, account
// balance cache preflight and updates, audit recording, and outbox emission.
func (s *Service) Execute(ctx context.Context, actor *access.Principal, companyID string, command Command) (Result, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return Result{}, access.ErrInvalidActor
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return Result{}, err
		}
	}

	var lastErr error
	for attempt := 0; attempt < maxTxRetryAttempts; attempt++ {
		if ctx != nil {
			if err := ctx.Err(); err != nil {
				return Result{}, err
			}
		}

		var result Result
		txErr := s.app.RunInTransaction(func(txApp core.App) error {
			var err error
			result, err = s.executeInTx(txApp, actor, companyID, command)
			return err
		})
		if txErr == nil {
			return result, nil
		}

		if isBusyError(txErr) || errors.Is(txErr, errRetryableTxRace) {
			lastErr = txErr
			backoff := time.Duration(attempt%5+1) * time.Millisecond
			if ctx != nil {
				timer := time.NewTimer(backoff)
				select {
				case <-ctx.Done():
					timer.Stop()
					return Result{}, ctx.Err()
				case <-timer.C:
				}
			} else {
				time.Sleep(backoff)
			}
			continue
		}

		return Result{}, txErr
	}

	return Result{}, fmt.Errorf("posting transaction exhausted retries: %w", lastErr)
}

func (s *Service) executeInTx(txApp core.App, actor *access.Principal, companyID string, cmd Command) (Result, error) {
	// Live fail-closed tenant and SectionAccounting authorization runs first
	// inside the mutating transaction before any business or idempotency lookup.
	tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, postingAuthOptions)
	if err != nil {
		return Result{}, err
	}

	if !cmd.Action.IsValid() {
		return Result{}, fmt.Errorf("%w: unsupported action %q", ErrInvalidCommand, cmd.Action)
	}

	idemKey := strings.TrimSpace(cmd.IdempotencyKey)
	if utf8.RuneCountInString(idemKey) > maxIdempotencyKeyRunes {
		return Result{}, fmt.Errorf("%w: idempotency key exceeds %d characters", ErrInvalidCommand, maxIdempotencyKeyRunes)
	}
	if strings.ContainsAny(idemKey, "\r\n\x00") {
		return Result{}, fmt.Errorf("%w: idempotency key contains control characters", ErrInvalidCommand)
	}

	var requestHash string
	if idemKey != "" {
		requestHash, err = hashCanonicalCommand(cmd)
		if err != nil {
			return Result{}, fmt.Errorf("hash command payload: %w", err)
		}
		replayed, found, err := lookupCommandResult(txApp, tenant.Company.Id, tenant.Principal.ActorID, cmd.Action.operationName(), idemKey, requestHash)
		if err != nil {
			return Result{}, err
		}
		if found {
			return replayed, nil
		}
	}

	nowUTC := time.Now().UTC()

	var res Result
	switch cmd.Action {
	case ActionCreateDraft:
		res, err = s.handleCreateDraft(txApp, tenant, cmd, nowUTC)
	case ActionUpdate:
		res, err = s.handleUpdate(txApp, tenant, cmd, nowUTC)
	case ActionPost:
		res, err = s.handlePost(txApp, tenant, cmd, nowUTC)
	case ActionVoid:
		res, err = s.handleVoid(txApp, tenant, cmd, nowUTC)
	case ActionReverse:
		res, err = s.handleReverse(txApp, tenant, cmd, nowUTC)
	default:
		return Result{}, fmt.Errorf("%w: unsupported action %q", ErrInvalidCommand, cmd.Action)
	}
	if err != nil {
		return Result{}, err
	}

	if idemKey != "" {
		if err := saveCommandResult(txApp, tenant.Company.Id, tenant.Principal.ActorID, cmd.Action.operationName(), idemKey, requestHash, res); err != nil {
			return Result{}, err
		}
	}

	return res, nil
}

// ---------------------------------------------------------------------------
// Action handlers
// ---------------------------------------------------------------------------

func (s *Service) handleCreateDraft(txApp core.App, tenant *access.AuthorizedTenant, cmd Command, nowUTC time.Time) (Result, error) {
	if cmd.EntryID != 0 {
		return Result{}, fmt.Errorf("%w: entry_id must not be set for %s", ErrInvalidCommand, ActionCreateDraft)
	}
	if cmd.Revision != 0 {
		return Result{}, fmt.Errorf("%w: revision must not be set for %s", ErrInvalidCommand, ActionCreateDraft)
	}

	entryDate, err := parseRequiredDate(cmd.Date)
	if err != nil {
		return Result{}, err
	}
	if err := validateMemo(cmd.Memo); err != nil {
		return Result{}, err
	}
	entryNo, err := validateOptionalEntryNo(cmd.EntryNo)
	if err != nil {
		return Result{}, err
	}

	validatedLines, err := validateLineInputs(cmd.Lines)
	if err != nil {
		return Result{}, err
	}

	accountsByPublicID, err := loadEligibleAccountsByPublicID(txApp, tenant.Company.Id, validatedLines)
	if err != nil {
		return Result{}, err
	}
	cmd, err = resolveCommandJournalNewContacts(txApp, tenant, tenant.Principal, cmd)
	if err != nil {
		return Result{}, err
	}

	if err := resolveManualJournalCurrencies(txApp, tenant.Company, entryDate, cmd.Lines, validatedLines, accountsByPublicID); err != nil {
		return Result{}, err
	}
	if err := resolveManualJournalContacts(txApp, tenant.Company.Id, cmd.Lines, validatedLines, accountsByPublicID); err != nil {
		return Result{}, err
	}

	if entryNo != "" {
		taken, err := isEntryNoTaken(txApp, tenant.Company.Id, entryNo, "")
		if err != nil {
			return Result{}, err
		}
		if taken {
			return Result{}, fmt.Errorf("%w: entry number %q already exists", ErrJournalConflict, entryNo)
		}
	} else {
		entryNo, err = nextJournalEntryNo(txApp, tenant.Company.Id)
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
	entry := core.NewRecord(entriesCol)
	entry.Set("public_id", entryPublicID)
	entry.Set("company", tenant.Company.Id)
	entry.Set("entry_no", entryNo)
	entry.Set("entry_date", string(entryDate))
	entry.Set("memo", cmd.Memo)
	entry.Set("is_posted", false)
	entry.Set("revision", int64(1))
	if err := txApp.Save(entry); err != nil {
		if isUniqueConstraintError(err) {
			return Result{}, fmt.Errorf("%w: %v", ErrJournalConflict, err)
		}
		return Result{}, fmt.Errorf("save draft journal entry: %w", err)
	}

	createdLines, err := createJournalLinesFromInput(txApp, tenant.Company.Id, entry, entryDate, false, validatedLines, accountsByPublicID)
	if err != nil {
		return Result{}, err
	}

	snap := snapshotJournalEntry(entry, createdLines, accountsByRecordID(accountsByPublicID))
	snap["attributes"] = AuditModelAttributes(entry)
	if err := writeAuditRow(txApp, tenant, nowUTC, auditActionCreated, entry.Id, snap); err != nil {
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
	dedupeKey := fmt.Sprintf("%s:%s:%d:r%d", auditActionCreated, tenant.Company.Id, entryPublicID, 1)
	if err := writeOutboxRow(txApp, tenant, nowUTC, auditActionCreated, dedupeKey, entry, res, entryDate); err != nil {
		return Result{}, err
	}

	return res, nil
}

func (s *Service) handleUpdate(txApp core.App, tenant *access.AuthorizedTenant, cmd Command, nowUTC time.Time) (Result, error) {
	if cmd.EntryID <= 0 {
		return Result{}, fmt.Errorf("%w: entry_id is required for %s", ErrInvalidCommand, ActionUpdate)
	}
	if cmd.Revision <= 0 {
		return Result{}, fmt.Errorf("%w: revision is required for %s", ErrInvalidCommand, ActionUpdate)
	}

	newDate, err := parseRequiredDate(cmd.Date)
	if err != nil {
		return Result{}, err
	}
	if err := validateMemo(cmd.Memo); err != nil {
		return Result{}, err
	}
	requestedEntryNo, err := validateOptionalEntryNo(cmd.EntryNo)
	if err != nil {
		return Result{}, err
	}

	// A source-linked reconciliation adjustment is header-only; check that
	// before the manual-line validator so a header edit need not resend lines.
	if preEntry, preErr := findJournalEntryByPublicID(txApp, tenant.Company.Id, cmd.EntryID); preErr == nil && isSourceLinked(preEntry) {
		preRevision, revErr := checkRevision(preEntry, cmd.Revision)
		if revErr == nil {
			if preEntry.GetString("source_kind") != BankReconciliationSourceKind {
				return Result{}, fmt.Errorf("%w: source-linked journal entry cannot be edited manually", ErrJournalConflict)
			}
			return s.handleLinkedJournalHeaderUpdate(txApp, tenant, cmd, preEntry, preRevision, newDate, requestedEntryNo, nowUTC)
		}
	}

	validatedLines, err := validateLineInputs(cmd.Lines)
	if err != nil {
		return Result{}, err
	}

	entry, err := findJournalEntryByPublicID(txApp, tenant.Company.Id, cmd.EntryID)
	if err != nil {
		return Result{}, err
	}
	currentRevision, err := checkRevision(entry, cmd.Revision)
	if err != nil {
		return Result{}, err
	}
	if isSourceLinked(entry) {
		return Result{}, fmt.Errorf("%w: source-linked journal entry cannot be edited manually", ErrJournalConflict)
	}
	if isVoided(entry) {
		return Result{}, fmt.Errorf("%w: voided journal entry cannot be edited", ErrJournalConflict)
	}

	existingLines, err := loadJournalLines(txApp, tenant.Company.Id, entry.Id)
	if err != nil {
		return Result{}, err
	}

	newAccountsByPublicID, err := loadEligibleAccountsByPublicID(txApp, tenant.Company.Id, validatedLines)
	if err != nil {
		return Result{}, err
	}
	cmd, err = resolveCommandJournalNewContacts(txApp, tenant, tenant.Principal, cmd)
	if err != nil {
		return Result{}, err
	}

	if err := resolveManualJournalCurrencies(txApp, tenant.Company, newDate, cmd.Lines, validatedLines, newAccountsByPublicID); err != nil {
		return Result{}, err
	}
	if err := resolveManualJournalContacts(txApp, tenant.Company.Id, cmd.Lines, validatedLines, newAccountsByPublicID); err != nil {
		return Result{}, err
	}

	wasPosted := entry.GetBool("is_posted")
	var oldAccountsByID map[string]*core.Record
	var balancePlan []accountBalanceUpdate
	var warnCheck warningCheckResult

	if wasPosted {
		if err := ensureBalanced(validatedLines); err != nil {
			return Result{}, err
		}
		oldDate, err := ParseDateOnly(strings.TrimSpace(entry.GetString("entry_date")))
		if err != nil {
			return Result{}, fmt.Errorf("existing entry_date invalid: %w", err)
		}
		warnCheck, err = checkPeriodDates(tenant.Company, []DateOnly{oldDate, newDate}, cmd.ConfirmWarnings)
		if err != nil {
			return Result{}, err
		}

		if err := ensureLinesNotClearedOrReconciled(txApp, tenant.Company.Id, existingLines); err != nil {
			return Result{}, err
		}

		oldAccountsByID, err = loadExistingLineAccountsByRecordID(txApp, tenant.Company.Id, existingLines, false)
		if err != nil {
			return Result{}, err
		}

		// Preflight every affected account's balance cache (removing old lines
		// and adding new lines) before modifying any row.
		allAccounts := mergeAccountMaps(oldAccountsByID, accountsByRecordID(newAccountsByPublicID))
		deltas, err := computeDeltaFromExistingAndNew(existingLines, validatedLines, newAccountsByPublicID)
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

	entryNo := entry.GetString("entry_no")
	if requestedEntryNo != "" && requestedEntryNo != entryNo {
		taken, err := isEntryNoTaken(txApp, tenant.Company.Id, requestedEntryNo, entry.Id)
		if err != nil {
			return Result{}, err
		}
		if taken {
			return Result{}, fmt.Errorf("%w: entry number %q already exists", ErrJournalConflict, requestedEntryNo)
		}
		entryNo = requestedEntryNo
	}

	beforeSnap := snapshotJournalEntry(entry, existingLines, oldAccountsByID)

	original := entry.Original()
	newRevision := currentRevision + 1
	entry.Set("entry_no", entryNo)
	entry.Set("entry_date", string(newDate))
	entry.Set("memo", cmd.Memo)
	entry.Set("revision", newRevision)
	if err := txApp.Save(entry); err != nil {
		if isUniqueConstraintError(err) {
			return Result{}, fmt.Errorf("%w: %v", ErrJournalConflict, err)
		}
		return Result{}, fmt.Errorf("update journal entry: %w", err)
	}

	for _, oldLine := range existingLines {
		if err := txApp.Delete(oldLine); err != nil {
			return Result{}, fmt.Errorf("delete replaced journal line: %w", err)
		}
	}

	newLines, err := createJournalLinesFromInput(txApp, tenant.Company.Id, entry, newDate, wasPosted, validatedLines, newAccountsByPublicID)
	if err != nil {
		return Result{}, err
	}

	if wasPosted {
		if err := applyAccountBalances(txApp, balancePlan); err != nil {
			return Result{}, err
		}
	}

	afterSnap := snapshotJournalEntry(entry, newLines, accountsByRecordID(newAccountsByPublicID))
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
		EntryID:  cmd.EntryID,
		EntryNo:  entryNo,
		Revision: newRevision,
		Posted:   wasPosted,
	}
	dedupeKey := fmt.Sprintf("%s:%s:%d:r%d", auditActionUpdated, tenant.Company.Id, cmd.EntryID, newRevision)
	if err := writeOutboxRow(txApp, tenant, nowUTC, auditActionUpdated, dedupeKey, entry, res, newDate); err != nil {
		return Result{}, err
	}

	return res, nil
}

// handleLinkedJournalHeaderUpdate mirrors Laravel's UpdateJournalEntryHeader
// for the one source-linked kind the general journal may edit: the bank
// reconciliation service-charge and interest adjustments. Date, number and memo
// may change; the amounts and accounts belong to the reconciliation and are
// kept exactly as posted. A date move is refused by the period lock, must not
// touch a completed reconciliation, and is mirrored onto the reconciliation's
// adjustment date.
func (s *Service) handleLinkedJournalHeaderUpdate(
	txApp core.App,
	tenant *access.AuthorizedTenant,
	cmd Command,
	entry *core.Record,
	currentRevision int64,
	newDate DateOnly,
	requestedEntryNo string,
	nowUTC time.Time,
) (Result, error) {
	if isVoided(entry) {
		return Result{}, fmt.Errorf("%w: voided journal entry cannot be edited", ErrJournalConflict)
	}
	existingLines, err := loadJournalLines(txApp, tenant.Company.Id, entry.Id)
	if err != nil {
		return Result{}, err
	}
	if cmd.Date == "" {
		return Result{}, fmt.Errorf("%w: date is required", ErrInvalidCommand)
	}
	wasPosted := entry.GetBool("is_posted")
	var warnCheck warningCheckResult
	if wasPosted {
		oldDate, err := ParseDateOnly(strings.TrimSpace(entry.GetString("entry_date")))
		if err != nil {
			return Result{}, fmt.Errorf("existing entry_date invalid: %w", err)
		}
		warnCheck, err = checkPeriodDates(tenant.Company, []DateOnly{oldDate, newDate}, cmd.ConfirmWarnings)
		if err != nil {
			return Result{}, err
		}
		if oldDate != newDate {
			// Laravel refuses only lines a completed reconciliation has ticked;
			// the adjustment's own cleared bank line stays with its reconciliation.
			if err := ensureLinesNotReconciled(txApp, tenant.Company.Id, existingLines); err != nil {
				return Result{}, err
			}
		}
	}

	entryNo := entry.GetString("entry_no")
	if requestedEntryNo != "" && requestedEntryNo != entryNo {
		taken, err := isEntryNoTaken(txApp, tenant.Company.Id, requestedEntryNo, entry.Id)
		if err != nil {
			return Result{}, err
		}
		if taken {
			return Result{}, fmt.Errorf("%w: entry number %q already exists", ErrJournalConflict, requestedEntryNo)
		}
		entryNo = requestedEntryNo
	}

	oldAccounts := loadAccountsForSnapshotBestEffort(txApp, tenant.Company.Id, existingLines)
	beforeSnap := snapshotJournalEntry(entry, existingLines, oldAccounts)

	newRevision := currentRevision + 1
	entry.Set("entry_no", entryNo)
	entry.Set("entry_date", string(newDate))
	entry.Set("memo", cmd.Memo)
	entry.Set("revision", newRevision)
	if err := txApp.Save(entry); err != nil {
		if isUniqueConstraintError(err) {
			return Result{}, fmt.Errorf("%w: %v", ErrJournalConflict, err)
		}
		return Result{}, fmt.Errorf("update journal entry: %w", err)
	}
	// Laravel's JournalEntry saved hook copies the new header date to its lines.
	if _, err := txApp.DB().NewQuery(
		"UPDATE journal_lines SET entry_date = {:date} WHERE journal_entry = {:entry}",
	).Bind(dbx.Params{"date": string(newDate), "entry": entry.Id}).Execute(); err != nil {
		return Result{}, fmt.Errorf("sync linked journal line dates: %w", err)
	}
	if entry.GetString("source_kind") == BankReconciliationSourceKind {
		if err := syncBankReconciliationAdjustmentDate(txApp, tenant.Company.Id, entry, newDate); err != nil {
			return Result{}, err
		}
	}

	afterSnap := snapshotJournalEntry(entry, existingLines, oldAccounts)
	auditPayload := map[string]any{"before": beforeSnap, "after": afterSnap}
	attachWarningAudit(auditPayload, warnCheck)
	if err := writeAuditRow(txApp, tenant, nowUTC, auditActionUpdated, entry.Id, auditPayload); err != nil {
		return Result{}, err
	}

	res := Result{EntryID: cmd.EntryID, EntryNo: entryNo, Revision: newRevision, Posted: wasPosted}
	dedupeKey := fmt.Sprintf("%s:%s:%d:r%d", auditActionUpdated, tenant.Company.Id, cmd.EntryID, newRevision)
	if err := writeOutboxRow(txApp, tenant, nowUTC, auditActionUpdated, dedupeKey, entry, res, newDate); err != nil {
		return Result{}, err
	}
	return res, nil
}

// syncBankReconciliationAdjustmentDate moves the reconciliation's stored
// service-charge or interest date with its journal entry, as Laravel's
// BankReconciliationService::syncAdjustmentEntry does.
func syncBankReconciliationAdjustmentDate(txApp core.App, companyID string, entry *core.Record, date DateOnly) error {
	sourcePublicID := entry.GetInt64("source_public_id")
	if sourcePublicID <= 0 {
		return nil
	}
	rec, err := txApp.FindFirstRecordByFilter("bank_reconciliations",
		"company = {:company} && public_id = {:id}",
		dbx.Params{"company": companyID, "id": sourcePublicID})
	if err != nil || rec == nil {
		return nil
	}
	changed := false
	if rec.GetString("service_charge_entry") == entry.Id {
		rec.Set("service_charge_date", string(date))
		changed = true
	}
	if rec.GetString("interest_earned_entry") == entry.Id {
		rec.Set("interest_earned_date", string(date))
		changed = true
	}
	if changed {
		return txApp.Save(rec)
	}
	return nil
}

func (s *Service) handlePost(txApp core.App, tenant *access.AuthorizedTenant, cmd Command, nowUTC time.Time) (Result, error) {
	if cmd.EntryID <= 0 {
		return Result{}, fmt.Errorf("%w: entry_id is required for %s", ErrInvalidCommand, ActionPost)
	}
	if cmd.Revision <= 0 {
		return Result{}, fmt.Errorf("%w: revision is required for %s", ErrInvalidCommand, ActionPost)
	}
	if len(cmd.Lines) > 0 {
		return Result{}, fmt.Errorf("%w: lines must not be provided for %s", ErrInvalidCommand, ActionPost)
	}

	entry, err := findJournalEntryByPublicID(txApp, tenant.Company.Id, cmd.EntryID)
	if err != nil {
		return Result{}, err
	}
	currentRevision, err := checkRevision(entry, cmd.Revision)
	if err != nil {
		return Result{}, err
	}
	if isSourceLinked(entry) {
		return Result{}, fmt.Errorf("%w: source-linked journal entry cannot be posted manually", ErrJournalConflict)
	}
	if isVoided(entry) {
		return Result{}, fmt.Errorf("%w: voided journal entry cannot be posted", ErrJournalConflict)
	}
	if entry.GetBool("is_posted") {
		return Result{}, fmt.Errorf("%w: journal entry is already posted", ErrJournalConflict)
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

	warnCheck, err := checkPeriodDates(tenant.Company, []DateOnly{entryDate}, cmd.ConfirmWarnings)
	if err != nil {
		return Result{}, err
	}

	// Re-verify live tenant ownership and account eligibility inside txApp.
	requireActive := strings.TrimSpace(entry.GetString("reverses_entry")) == ""
	accountsByID, err := loadExistingLineAccountsByRecordID(txApp, tenant.Company.Id, lines, requireActive)
	if err != nil {
		return Result{}, err
	}

	if requireActive {
		for _, line := range lines {
			if err := validateManualJournalContact(txApp, tenant.Company.Id, accountsByID[line.GetString("account")], line.GetString("contact")); err != nil {
				return Result{}, err
			}
		}
	}

	// If this draft reverses an earlier posted entry, verify the target entry
	// still belongs to this company, is posted, is not voided, and has not
	// already been reversed.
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

	// Preflight account balance caches before writing.
	deltas, err := computeDeltaFromStoredLines(lines, false)
	if err != nil {
		return Result{}, err
	}
	balancePlan, err := preflightAccountBalances(accountsByID, deltas)
	if err != nil {
		return Result{}, err
	}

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

	snap := snapshotJournalEntry(entry, lines, accountsByID)
	attachWarningAudit(snap, warnCheck)
	if err := writeAuditRow(txApp, tenant, nowUTC, auditActionPosted, entry.Id, snap); err != nil {
		return Result{}, err
	}

	res := Result{
		EntryID:  cmd.EntryID,
		EntryNo:  entry.GetString("entry_no"),
		Revision: newRevision,
		Posted:   true,
	}
	dedupeKey := fmt.Sprintf("%s:%s:%d:r%d", auditActionPosted, tenant.Company.Id, cmd.EntryID, newRevision)
	if err := writeOutboxRow(txApp, tenant, nowUTC, auditActionPosted, dedupeKey, entry, res, entryDate); err != nil {
		return Result{}, err
	}

	return res, nil
}

func (s *Service) handleVoid(txApp core.App, tenant *access.AuthorizedTenant, cmd Command, nowUTC time.Time) (Result, error) {
	if cmd.EntryID <= 0 {
		return Result{}, fmt.Errorf("%w: entry_id is required for %s", ErrInvalidCommand, ActionVoid)
	}
	if cmd.Revision <= 0 {
		return Result{}, fmt.Errorf("%w: revision is required for %s", ErrInvalidCommand, ActionVoid)
	}
	if len(cmd.Lines) > 0 {
		return Result{}, fmt.Errorf("%w: lines must not be provided for %s", ErrInvalidCommand, ActionVoid)
	}
	if err := validateMemo(cmd.Memo); err != nil {
		return Result{}, err
	}
	requestedEntryNo, err := validateOptionalEntryNo(cmd.EntryNo)
	if err != nil {
		return Result{}, err
	}

	var voidDate DateOnly
	if cmd.Date == "" {
		voidDate = companyToday(tenant.Company, nowUTC)
	} else {
		voidDate, err = parseRequiredDate(cmd.Date)
		if err != nil {
			return Result{}, err
		}
	}

	original, err := findJournalEntryByPublicID(txApp, tenant.Company.Id, cmd.EntryID)
	if err != nil {
		return Result{}, err
	}
	origRevision, err := checkRevision(original, cmd.Revision)
	if err != nil {
		return Result{}, err
	}
	if isSourceLinked(original) {
		return Result{}, fmt.Errorf("%w: source-linked journal entry cannot be voided manually", ErrJournalConflict)
	}
	if !original.GetBool("is_posted") {
		return Result{}, fmt.Errorf("%w: cannot void a draft journal entry", ErrJournalConflict)
	}
	if isVoided(original) {
		return Result{}, fmt.Errorf("%w: journal entry is already voided", ErrJournalConflict)
	}
	if strings.TrimSpace(original.GetString("reversed_by_entry")) != "" {
		return Result{}, fmt.Errorf("%w: journal entry is already reversed", ErrJournalConflict)
	}

	origLines, err := loadJournalLines(txApp, tenant.Company.Id, original.Id)
	if err != nil {
		return Result{}, err
	}
	if err := validateStoredLinesForPost(origLines); err != nil {
		return Result{}, err
	}

	// Clearing/reconciliation check blocks voiding reconciled entries.
	if err := ensureLinesNotClearedOrReconciled(txApp, tenant.Company.Id, origLines); err != nil {
		return Result{}, err
	}

	// Per Laravel JournalPoster::void, only the reversal's void date is checked
	// against the company period lock/warn dates (original stays untouched).
	warnCheck, err := checkPeriodDates(tenant.Company, []DateOnly{voidDate}, cmd.ConfirmWarnings)
	if err != nil {
		return Result{}, err
	}

	accountsByID, err := loadExistingLineAccountsByRecordID(txApp, tenant.Company.Id, origLines, false)
	if err != nil {
		return Result{}, err
	}

	// Preflight cache overflow for the reversing lines before mutating.
	deltas, err := computeDeltaFromStoredLines(origLines, true)
	if err != nil {
		return Result{}, err
	}
	balancePlan, err := preflightAccountBalances(accountsByID, deltas)
	if err != nil {
		return Result{}, err
	}

	reversalEntryNo := requestedEntryNo
	if reversalEntryNo != "" {
		taken, err := isEntryNoTaken(txApp, tenant.Company.Id, reversalEntryNo, "")
		if err != nil {
			return Result{}, err
		}
		if taken {
			return Result{}, fmt.Errorf("%w: entry number %q already exists", ErrJournalConflict, reversalEntryNo)
		}
	} else {
		reversalEntryNo, err = nextReversalEntryNo(txApp, original, nowUTC)
		if err != nil {
			return Result{}, err
		}
	}

	reversalMemo := cmd.Memo
	if strings.TrimSpace(reversalMemo) == "" {
		reversalMemo = "Reversal of " + original.GetString("entry_no")
	}

	reversalPublicID, err := NextSequence(txApp, SequenceScopePublicJournalEntries)
	if err != nil {
		return Result{}, err
	}

	entriesCol, err := txApp.FindCollectionByNameOrId(CollectionJournalEntries)
	if err != nil {
		return Result{}, fmt.Errorf("load %s collection: %w", CollectionJournalEntries, err)
	}
	reversal := core.NewRecord(entriesCol)
	reversal.Set("public_id", reversalPublicID)
	reversal.Set("company", tenant.Company.Id)
	reversal.Set("entry_no", reversalEntryNo)
	reversal.Set("entry_date", string(voidDate))
	reversal.Set("memo", reversalMemo)
	reversal.Set("is_posted", true)
	reversal.Set("posted_at", nowUTC)
	if staffID := staffUserID(tenant.Principal); staffID != "" {
		reversal.Set("posted_by_user", staffID)
	}
	reversal.Set("reverses_entry", original.Id)
	reversal.Set("revision", int64(1))
	if err := txApp.Save(reversal); err != nil {
		if isUniqueConstraintError(err) {
			return Result{}, fmt.Errorf("%w: %v", ErrJournalConflict, err)
		}
		return Result{}, fmt.Errorf("create void reversal entry: %w", err)
	}

	reversalLines, err := createReversingLines(txApp, tenant.Company.Id, reversal, voidDate, true, origLines)
	if err != nil {
		return Result{}, err
	}

	newOrigRevision := origRevision + 1
	original.Set("voided_at", nowUTC)
	if staffID := staffUserID(tenant.Principal); staffID != "" {
		original.Set("voided_by_user", staffID)
	}
	original.Set("reversed_by_entry", reversal.Id)
	original.Set("revision", newOrigRevision)
	if err := txApp.Save(original); err != nil {
		return Result{}, fmt.Errorf("mark original entry voided: %w", err)
	}

	if err := applyAccountBalances(txApp, balancePlan); err != nil {
		return Result{}, err
	}

	reversalSnap := snapshotJournalEntry(reversal, reversalLines, accountsByID)
	attachWarningAudit(reversalSnap, warnCheck)
	if err := writeAuditRow(txApp, tenant, nowUTC, auditActionPosted, reversal.Id, reversalSnap); err != nil {
		return Result{}, err
	}

	voidAuditPayload := map[string]any{
		"original":           snapshotJournalEntry(original, origLines, accountsByID),
		"reversal_entry_id":  reversalPublicID,
		"reversal_record_id": reversal.Id,
		"reversal_entry_no":  reversalEntryNo,
	}
	attachWarningAudit(voidAuditPayload, warnCheck)
	if err := releaseJournalReconciliation(context.Background(), txApp, tenant, reversal.Id, nowUTC); err != nil {
		return Result{}, err
	}
	if err := writeAuditRow(txApp, tenant, nowUTC, auditActionVoided, original.Id, voidAuditPayload); err != nil {
		return Result{}, err
	}

	res := Result{
		EntryID:    cmd.EntryID,
		EntryNo:    original.GetString("entry_no"),
		Revision:   newOrigRevision,
		Posted:     true,
		ReversalID: reversalPublicID,
	}
	dedupeKey := fmt.Sprintf("%s:%s:%d:r%d:rev%d", auditActionVoided, tenant.Company.Id, cmd.EntryID, newOrigRevision, reversalPublicID)
	if err := writeOutboxRow(txApp, tenant, nowUTC, auditActionVoided, dedupeKey, original, res, voidDate); err != nil {
		return Result{}, err
	}

	return res, nil
}

func (s *Service) handleReverse(txApp core.App, tenant *access.AuthorizedTenant, cmd Command, nowUTC time.Time) (Result, error) {
	if cmd.EntryID <= 0 {
		return Result{}, fmt.Errorf("%w: entry_id is required for %s", ErrInvalidCommand, ActionReverse)
	}
	if cmd.Revision <= 0 {
		return Result{}, fmt.Errorf("%w: revision is required for %s", ErrInvalidCommand, ActionReverse)
	}
	if len(cmd.Lines) > 0 {
		return Result{}, fmt.Errorf("%w: lines must not be provided for %s", ErrInvalidCommand, ActionReverse)
	}
	if err := validateMemo(cmd.Memo); err != nil {
		return Result{}, err
	}
	requestedEntryNo, err := validateOptionalEntryNo(cmd.EntryNo)
	if err != nil {
		return Result{}, err
	}

	original, err := findJournalEntryByPublicID(txApp, tenant.Company.Id, cmd.EntryID)
	if err != nil {
		return Result{}, err
	}
	if _, err := checkRevision(original, cmd.Revision); err != nil {
		return Result{}, err
	}
	if isSourceLinked(original) {
		return Result{}, fmt.Errorf("%w: source-linked journal entry cannot be reversed manually", ErrJournalConflict)
	}
	if !original.GetBool("is_posted") {
		return Result{}, fmt.Errorf("%w: cannot reverse a draft journal entry", ErrJournalConflict)
	}
	if isVoided(original) {
		return Result{}, fmt.Errorf("%w: cannot reverse a voided journal entry", ErrJournalConflict)
	}
	if strings.TrimSpace(original.GetString("reversed_by_entry")) != "" {
		return Result{}, fmt.Errorf("%w: journal entry is already reversed", ErrJournalConflict)
	}

	var reverseDate DateOnly
	if cmd.Date == "" {
		origDate, err := ParseDateOnly(strings.TrimSpace(original.GetString("entry_date")))
		if err != nil {
			return Result{}, fmt.Errorf("existing entry_date invalid: %w", err)
		}
		reverseDate, err = defaultReverseDate(origDate)
		if err != nil {
			return Result{}, err
		}
	} else {
		reverseDate, err = parseRequiredDate(cmd.Date)
		if err != nil {
			return Result{}, err
		}
	}

	origLines, err := loadJournalLines(txApp, tenant.Company.Id, original.Id)
	if err != nil {
		return Result{}, err
	}
	if err := validateStoredLinesForPost(origLines); err != nil {
		return Result{}, err
	}

	accountsByID, err := loadExistingLineAccountsByRecordID(txApp, tenant.Company.Id, origLines, false)
	if err != nil {
		return Result{}, err
	}

	// Preflight cache overflow early so we don't produce an unpostable reversal draft.
	deltas, err := computeDeltaFromStoredLines(origLines, true)
	if err != nil {
		return Result{}, err
	}
	if _, err := preflightAccountBalances(accountsByID, deltas); err != nil {
		return Result{}, err
	}

	reversalEntryNo := requestedEntryNo
	if reversalEntryNo != "" {
		taken, err := isEntryNoTaken(txApp, tenant.Company.Id, reversalEntryNo, "")
		if err != nil {
			return Result{}, err
		}
		if taken {
			return Result{}, fmt.Errorf("%w: entry number %q already exists", ErrJournalConflict, reversalEntryNo)
		}
	} else {
		reversalEntryNo, err = nextReversalEntryNo(txApp, original, nowUTC)
		if err != nil {
			return Result{}, err
		}
	}

	reversalMemo := cmd.Memo
	if strings.TrimSpace(reversalMemo) == "" {
		reversalMemo = "Reversal of " + original.GetString("entry_no")
	}

	reversalPublicID, err := NextSequence(txApp, SequenceScopePublicJournalEntries)
	if err != nil {
		return Result{}, err
	}

	entriesCol, err := txApp.FindCollectionByNameOrId(CollectionJournalEntries)
	if err != nil {
		return Result{}, fmt.Errorf("load %s collection: %w", CollectionJournalEntries, err)
	}
	// Per Laravel ReverseJournalEntry, accrual reversal produces a DRAFT
	// entry linked via reverses_entry and leaves original posted/untouched
	// until the draft reversal is posted (which stamps original.reversed_by_entry).
	reversal := core.NewRecord(entriesCol)
	reversal.Set("public_id", reversalPublicID)
	reversal.Set("company", tenant.Company.Id)
	reversal.Set("entry_no", reversalEntryNo)
	reversal.Set("entry_date", string(reverseDate))
	reversal.Set("memo", reversalMemo)
	reversal.Set("is_posted", false)
	reversal.Set("reverses_entry", original.Id)
	reversal.Set("revision", int64(1))
	if err := txApp.Save(reversal); err != nil {
		if isUniqueConstraintError(err) {
			return Result{}, fmt.Errorf("%w: %v", ErrJournalConflict, err)
		}
		return Result{}, fmt.Errorf("create draft reversal entry: %w", err)
	}

	reversalLines, err := createReversingLines(txApp, tenant.Company.Id, reversal, reverseDate, false, origLines)
	if err != nil {
		return Result{}, err
	}

	auditPayload := map[string]any{
		"original_entry_id":  cmd.EntryID,
		"original_record_id": original.Id,
		"original_entry_no":  original.GetString("entry_no"),
		"reversal":           snapshotJournalEntry(reversal, reversalLines, accountsByID),
	}
	if err := writeAuditRow(txApp, tenant, nowUTC, auditActionReversed, original.Id, auditPayload); err != nil {
		return Result{}, err
	}

	res := Result{
		EntryID:    reversalPublicID,
		EntryNo:    reversalEntryNo,
		Revision:   1,
		Posted:     false,
		ReversalID: reversalPublicID,
	}
	dedupeKey := fmt.Sprintf("%s:%s:%d:rev%d", auditActionReversed, tenant.Company.Id, cmd.EntryID, reversalPublicID)
	if err := writeOutboxRow(txApp, tenant, nowUTC, auditActionReversed, dedupeKey, reversal, res, reverseDate); err != nil {
		return Result{}, err
	}

	return res, nil
}

// ---------------------------------------------------------------------------
// Validation, period lock/warning, clearing, and account helpers
// ---------------------------------------------------------------------------

type validatedLine struct {
	accountPublicID    int64
	debit              Cents
	credit             Cents
	memo               string
	contactRecordID    string
	taxCodeRecordID    string
	classRecordID      string
	locationRecordID   string
	fundRecordID       string
	currencyCode       string
	fxRate             string
	foreignDebitCents  Cents
	foreignCreditCents Cents
}

func parseRequiredDate(raw string) (DateOnly, error) {
	d, err := ParseDateOnly(raw)
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrInvalidCommand, err)
	}
	return d, nil
}

func validateMemo(memo string) error {
	if len(memo) > maxLongTextBytes {
		return fmt.Errorf("%w: memo exceeds %d UTF-8 bytes", ErrInvalidCommand, maxLongTextBytes)
	}
	return nil
}

func validateOptionalEntryNo(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	if utf8.RuneCountInString(trimmed) > maxEntryNoRunes {
		return "", fmt.Errorf("%w: entry_no exceeds %d characters", ErrInvalidCommand, maxEntryNoRunes)
	}
	if strings.ContainsAny(trimmed, "\r\n\x00") {
		return "", fmt.Errorf("%w: entry_no contains control characters", ErrInvalidCommand)
	}
	return trimmed, nil
}

func validateLineInputs(inputs []LineInput) ([]validatedLine, error) {
	if len(inputs) < 2 {
		return nil, fmt.Errorf("%w: at least 2 journal lines are required", ErrInvalidCommand)
	}
	if len(inputs) > maxJournalLines {
		return nil, fmt.Errorf("%w: journal line count exceeds %d", ErrInvalidCommand, maxJournalLines)
	}

	out := make([]validatedLine, 0, len(inputs))
	var totalDebits, totalCredits Cents
	for i, line := range inputs {
		if line.AccountID <= 0 || line.AccountID > MaxSafeCents {
			return nil, fmt.Errorf("%w: line %d has invalid account_id", ErrInvalidCommand, i)
		}
		if len(line.Memo) > maxLongTextBytes {
			return nil, fmt.Errorf("%w: line %d memo exceeds %d UTF-8 bytes", ErrInvalidCommand, i, maxLongTextBytes)
		}
		debit, err := validateNonNegativeCents(line.DebitCents)
		if err != nil {
			return nil, fmt.Errorf("%w: line %d debit_cents: %w", ErrInvalidCommand, i, err)
		}
		credit, err := validateNonNegativeCents(line.CreditCents)
		if err != nil {
			return nil, fmt.Errorf("%w: line %d credit_cents: %w", ErrInvalidCommand, i, err)
		}
		if (debit > 0 && credit > 0) || (debit == 0 && credit == 0) {
			return nil, fmt.Errorf("%w: line %d must have a positive amount on exactly one side", ErrInvalidCommand, i)
		}
		totalDebits, err = totalDebits.Add(debit)
		if err != nil {
			return nil, fmt.Errorf("%w: total debits: %w", ErrInvalidCommand, err)
		}
		totalCredits, err = totalCredits.Add(credit)
		if err != nil {
			return nil, fmt.Errorf("%w: total credits: %w", ErrInvalidCommand, err)
		}
		foreignDebit, err := validateNonNegativeCents(line.ForeignDebitCents)
		if err != nil {
			return nil, fmt.Errorf("%w: line %d foreign_debit_cents: %w", ErrInvalidCommand, i, err)
		}
		foreignCredit, err := validateNonNegativeCents(line.ForeignCreditCents)
		if err != nil {
			return nil, fmt.Errorf("%w: line %d foreign_credit_cents: %w", ErrInvalidCommand, i, err)
		}
		out = append(out, validatedLine{
			accountPublicID:    line.AccountID,
			debit:              debit,
			credit:             credit,
			memo:               line.Memo,
			foreignDebitCents:  foreignDebit,
			foreignCreditCents: foreignCredit,
		})
	}
	return out, nil
}

func validateNonNegativeCents(v Cents) (Cents, error) {
	checked, err := NewCents(int64(v))
	if err != nil {
		return 0, err
	}
	if checked < 0 {
		return 0, fmt.Errorf("amount must not be negative")
	}
	return checked, nil
}

func ensureBalanced(lines []validatedLine) error {
	var debits, credits Cents
	var err error
	for _, line := range lines {
		debits, err = debits.Add(line.debit)
		if err != nil {
			return fmt.Errorf("%w: %w", ErrInvalidCommand, err)
		}
		credits, err = credits.Add(line.credit)
		if err != nil {
			return fmt.Errorf("%w: %w", ErrInvalidCommand, err)
		}
	}
	if debits == 0 || debits != credits {
		return fmt.Errorf("%w: debits=%d credits=%d", ErrUnbalanced, debits, credits)
	}
	return nil
}

func validateStoredLinesForPost(lines []*core.Record) error {
	if len(lines) < 2 {
		return fmt.Errorf("%w: at least 2 journal lines are required", ErrUnbalanced)
	}
	var totalDebits, totalCredits Cents
	for i, line := range lines {
		debit, err := CentsFromRecord(line.GetFloat("debit_cents"))
		if err != nil || debit < 0 {
			return fmt.Errorf("%w: stored line %d has invalid debit_cents", ErrInvalidCommand, i)
		}
		credit, err := CentsFromRecord(line.GetFloat("credit_cents"))
		if err != nil || credit < 0 {
			return fmt.Errorf("%w: stored line %d has invalid credit_cents", ErrInvalidCommand, i)
		}
		if (debit > 0 && credit > 0) || (debit == 0 && credit == 0) {
			return fmt.Errorf("%w: stored line %d must have a positive amount on exactly one side", ErrInvalidCommand, i)
		}
		totalDebits, err = totalDebits.Add(debit)
		if err != nil {
			return fmt.Errorf("%w: total debits: %w", ErrInvalidCommand, err)
		}
		totalCredits, err = totalCredits.Add(credit)
		if err != nil {
			return fmt.Errorf("%w: total credits: %w", ErrInvalidCommand, err)
		}
	}
	if totalDebits == 0 || totalDebits != totalCredits {
		return fmt.Errorf("%w: debits=%d credits=%d", ErrUnbalanced, totalDebits, totalCredits)
	}
	return nil
}

type warningCheckResult struct {
	confirmed    bool
	warnDate     DateOnly
	crossedDates []string
}

func checkPeriodDates(company *core.Record, dates []DateOnly, confirmWarnings bool) (warningCheckResult, error) {
	if company == nil {
		return warningCheckResult{}, access.ErrAccessDenied
	}

	rawLock := strings.TrimSpace(company.GetString("lock_date"))
	if rawLock != "" {
		lockDate, err := ParseDateOnly(rawLock)
		if err != nil {
			return warningCheckResult{}, fmt.Errorf("%w: invalid company lock_date", ErrPeriodLocked)
		}
		for _, d := range dates {
			if string(d) <= string(lockDate) {
				if allowed, err := closedDateAllowed(company, d); err != nil {
					return warningCheckResult{}, err
				} else if allowed {
					continue
				}
				return warningCheckResult{}, fmt.Errorf("%w: %s is on or before lock date %s", ErrPeriodLocked, d, lockDate)
			}
		}
	}

	rawWarn := strings.TrimSpace(company.GetString("warn_date"))
	if rawWarn != "" {
		warnDate, err := ParseDateOnly(rawWarn)
		if err != nil {
			return warningCheckResult{}, fmt.Errorf("%w: invalid company warn_date", ErrWarningConfirmation)
		}
		seen := make(map[string]struct{}, len(dates))
		var crossed []string
		for _, d := range dates {
			if string(d) <= string(warnDate) {
				if _, ok := seen[string(d)]; !ok {
					seen[string(d)] = struct{}{}
					crossed = append(crossed, string(d))
				}
			}
		}
		if len(crossed) > 0 {
			sort.Strings(crossed)
			if !confirmWarnings {
				return warningCheckResult{}, fmt.Errorf("%w: %s is on or before warn date %s", ErrWarningConfirmation, crossed[0], warnDate)
			}
			return warningCheckResult{
				confirmed:    true,
				warnDate:     warnDate,
				crossedDates: crossed,
			}, nil
		}
	}

	return warningCheckResult{}, nil
}

func attachWarningAudit(payload map[string]any, warn warningCheckResult) {
	if !warn.confirmed {
		return
	}
	payload["warnings_confirmed"] = true
	payload["warn_date"] = string(warn.warnDate)
	payload["crossed_dates"] = warn.crossedDates
}

func ensureLinesNotClearedOrReconciled(txApp core.App, companyID string, lines []*core.Record) error {
	for _, line := range lines {
		if !line.GetDateTime("cleared_at").IsZero() || strings.TrimSpace(line.GetString("cleared_at")) != "" {
			return fmt.Errorf("%w: journal entry contains a cleared line", ErrJournalConflict)
		}
	}
	return ensureLinesNotReconciled(txApp, companyID, lines)
}

func ensureLinesNotReconciled(txApp core.App, companyID string, lines []*core.Record) error {
	for _, line := range lines {
		if recID := strings.TrimSpace(line.GetString("bank_reconciliation")); recID != "" {
			reconciled, err := isBankReconciliationLocked(txApp, companyID, recID)
			if err != nil {
				return err
			}
			if reconciled {
				return fmt.Errorf("%w: journal entry contains a reconciled line", ErrJournalConflict)
			}
		}
	}
	return nil
}

func isBankReconciliationLocked(txApp core.App, companyID, reconciliationID string) (bool, error) {
	col, err := txApp.FindCollectionByNameOrId("bank_reconciliations")
	if err != nil || col == nil {
		// Fail closed if a line references a bank reconciliation before that collection exists.
		return true, nil
	}
	rec, err := txApp.FindRecordById("bank_reconciliations", reconciliationID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return true, nil
		}
		return true, fmt.Errorf("check bank reconciliation lock: %w", err)
	}
	if rec.GetString("company") != companyID {
		return true, nil
	}
	return strings.EqualFold(strings.TrimSpace(rec.GetString("status")), "completed"), nil
}

func findJournalEntryByPublicID(txApp core.App, companyID string, publicID int64) (*core.Record, error) {
	entry, err := txApp.FindFirstRecordByFilter(
		CollectionJournalEntries,
		"company = {:company} && public_id = {:public_id}",
		dbx.Params{
			"company":   companyID,
			"public_id": publicID,
		},
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrJournalNotFound
		}
		return nil, fmt.Errorf("lookup journal entry %d: %w", publicID, err)
	}
	return entry, nil
}

func checkRevision(entry *core.Record, expected int64) (int64, error) {
	current, err := int64FromRecord(entry, "revision")
	if err != nil {
		return 0, fmt.Errorf("read journal entry revision: %w", err)
	}
	if current != expected {
		return 0, fmt.Errorf("%w: revision mismatch (got %d, current %d)", ErrJournalConflict, expected, current)
	}
	if current >= MaxSafeCents {
		return 0, fmt.Errorf("journal entry revision overflow: %w", ErrAmountRange)
	}
	return current, nil
}

func isSourceLinked(entry *core.Record) bool {
	return strings.TrimSpace(entry.GetString("source_kind")) != "" || entry.GetBool("has_source_public_id")
}

func isVoided(entry *core.Record) bool {
	return !entry.GetDateTime("voided_at").IsZero() || strings.TrimSpace(entry.GetString("voided_at")) != ""
}

func loadJournalLines(txApp core.App, companyID, entryRecordID string) ([]*core.Record, error) {
	lines, err := txApp.FindRecordsByFilter(
		CollectionJournalLines,
		"journal_entry = {:entry}",
		"+line_order,+public_id,+id",
		0,
		0,
		dbx.Params{"entry": entryRecordID},
	)
	if err != nil {
		return nil, fmt.Errorf("load journal lines: %w", err)
	}
	for _, line := range lines {
		if c := line.GetString("company"); c != "" && c != companyID {
			return nil, fmt.Errorf("%w: journal line belongs to another company", ErrJournalConflict)
		}
	}
	return lines, nil
}

func loadEligibleAccountsByPublicID(txApp core.App, companyID string, lines []validatedLine) (map[int64]*core.Record, error) {
	out := make(map[int64]*core.Record, len(lines))
	for _, line := range lines {
		if _, ok := out[line.accountPublicID]; ok {
			continue
		}
		acc, err := txApp.FindFirstRecordByFilter(
			CollectionAccounts,
			"company = {:company} && public_id = {:public_id}",
			dbx.Params{
				"company":   companyID,
				"public_id": line.accountPublicID,
			},
		)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return nil, fmt.Errorf("%w: account %d not found in company", ErrInvalidCommand, line.accountPublicID)
			}
			return nil, fmt.Errorf("lookup account %d: %w", line.accountPublicID, err)
		}
		if err := validateAccountEligibility(acc, companyID, true); err != nil {
			return nil, err
		}
		out[line.accountPublicID] = acc
	}
	return out, nil
}

func loadExistingLineAccountsByRecordID(txApp core.App, companyID string, lines []*core.Record, requireActive bool) (map[string]*core.Record, error) {
	out := make(map[string]*core.Record, len(lines))
	for _, line := range lines {
		accID := strings.TrimSpace(line.GetString("account"))
		if accID == "" {
			return nil, fmt.Errorf("%w: journal line missing account reference", ErrInvalidCommand)
		}
		if _, ok := out[accID]; ok {
			continue
		}
		acc, err := txApp.FindRecordById(CollectionAccounts, accID)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return nil, fmt.Errorf("%w: referenced account not found", ErrInvalidCommand)
			}
			return nil, fmt.Errorf("load account %s: %w", accID, err)
		}
		if err := validateAccountEligibility(acc, companyID, requireActive); err != nil {
			return nil, err
		}
		out[accID] = acc
	}
	return out, nil
}

func loadAccountsForSnapshotBestEffort(txApp core.App, companyID string, lines []*core.Record) map[string]*core.Record {
	out := make(map[string]*core.Record, len(lines))
	for _, line := range lines {
		accID := strings.TrimSpace(line.GetString("account"))
		if accID == "" {
			continue
		}
		if _, ok := out[accID]; ok {
			continue
		}
		acc, err := txApp.FindRecordById(CollectionAccounts, accID)
		if err == nil && acc != nil && acc.GetString("company") == companyID {
			out[accID] = acc
		}
	}
	return out
}

func validateAccountEligibility(acc *core.Record, companyID string, requireActive bool) error {
	if acc == nil || acc.GetString("company") != companyID {
		return fmt.Errorf("%w: account does not belong to company", ErrInvalidCommand)
	}
	if !acc.GetDateTime("deleted_at").IsZero() || strings.TrimSpace(acc.GetString("deleted_at")) != "" {
		return fmt.Errorf("%w: account is deleted", ErrInvalidCommand)
	}
	if requireActive && !acc.GetBool("is_active") {
		return fmt.Errorf("%w: account is inactive", ErrInvalidCommand)
	}
	nb := strings.TrimSpace(acc.GetString("normal_balance"))
	if nb != normalBalanceDebit && nb != normalBalanceCredit {
		return fmt.Errorf("%w: account has unsupported normal_balance %q", ErrInvalidCommand, nb)
	}
	return nil
}

func accountsByRecordID(byPublicID map[int64]*core.Record) map[string]*core.Record {
	out := make(map[string]*core.Record, len(byPublicID))
	for _, acc := range byPublicID {
		out[acc.Id] = acc
	}
	return out
}

func mergeAccountMaps(a, b map[string]*core.Record) map[string]*core.Record {
	out := make(map[string]*core.Record, len(a)+len(b))
	for k, v := range a {
		out[k] = v
	}
	for k, v := range b {
		out[k] = v
	}
	return out
}

// ---------------------------------------------------------------------------
// Account balance delta computation, overflow preflight, and application
// ---------------------------------------------------------------------------

// rawAccountDelta tracks debit-minus-credit change in cents before applying the
// account's normal_balance sign.
type rawAccountDelta struct {
	debitsMinusCredits *big.Int
}

func addDelta(m map[string]*rawAccountDelta, accountRecordID string, debit, credit Cents) {
	entry, ok := m[accountRecordID]
	if !ok {
		entry = &rawAccountDelta{debitsMinusCredits: new(big.Int)}
		m[accountRecordID] = entry
	}
	entry.debitsMinusCredits.Add(entry.debitsMinusCredits, big.NewInt(int64(debit)))
	entry.debitsMinusCredits.Sub(entry.debitsMinusCredits, big.NewInt(int64(credit)))
}

func computeDeltaFromStoredLines(lines []*core.Record, invert bool) (map[string]*rawAccountDelta, error) {
	deltas := make(map[string]*rawAccountDelta, len(lines))
	for _, line := range lines {
		debit, err := CentsFromRecord(line.GetFloat("debit_cents"))
		if err != nil {
			return nil, err
		}
		credit, err := CentsFromRecord(line.GetFloat("credit_cents"))
		if err != nil {
			return nil, err
		}
		if invert {
			debit, credit = credit, debit
		}
		addDelta(deltas, line.GetString("account"), debit, credit)
	}
	return deltas, nil
}

func computeDeltaFromExistingAndNew(
	existingLines []*core.Record,
	newLines []validatedLine,
	newAccountsByPublicID map[int64]*core.Record,
) (map[string]*rawAccountDelta, error) {
	deltas, err := computeDeltaFromStoredLines(existingLines, true)
	if err != nil {
		return nil, err
	}
	for _, line := range newLines {
		acc := newAccountsByPublicID[line.accountPublicID]
		addDelta(deltas, acc.Id, line.debit, line.credit)
	}
	return deltas, nil
}

type accountBalanceUpdate struct {
	account    *core.Record
	newBalance Cents
	changed    bool
}

func preflightAccountBalances(
	accounts map[string]*core.Record,
	deltas map[string]*rawAccountDelta,
) ([]accountBalanceUpdate, error) {
	ids := make([]string, 0, len(deltas))
	for id := range deltas {
		ids = append(ids, id)
	}
	sort.Strings(ids)

	plan := make([]accountBalanceUpdate, 0, len(ids))
	for _, id := range ids {
		acc, ok := accounts[id]
		if !ok || acc == nil {
			return nil, fmt.Errorf("%w: missing account %s for balance update", ErrInvalidCommand, id)
		}
		current, err := CentsFromRecord(acc.GetFloat("balance_cents"))
		if err != nil {
			return nil, fmt.Errorf("read account balance_cents: %w", err)
		}

		signedDelta := new(big.Int).Set(deltas[id].debitsMinusCredits)
		switch strings.TrimSpace(acc.GetString("normal_balance")) {
		case normalBalanceDebit:
			// Natural balance = debits - credits.
		case normalBalanceCredit:
			// Natural balance = credits - debits.
			signedDelta.Neg(signedDelta)
		default:
			return nil, fmt.Errorf("%w: unsupported normal_balance on account %s", ErrInvalidCommand, id)
		}

		nextBig := new(big.Int).Add(big.NewInt(int64(current)), signedDelta)
		if !nextBig.IsInt64() {
			return nil, fmt.Errorf("account balance cache overflow: %w", ErrAmountRange)
		}
		nextCents, err := NewCents(nextBig.Int64())
		if err != nil {
			return nil, fmt.Errorf("account balance cache overflow: %w", err)
		}

		plan = append(plan, accountBalanceUpdate{
			account:    acc,
			newBalance: nextCents,
			changed:    signedDelta.Sign() != 0,
		})
	}
	return plan, nil
}

func applyAccountBalances(txApp core.App, plan []accountBalanceUpdate) error {
	for _, upd := range plan {
		if !upd.changed {
			continue
		}
		upd.account.Set("balance_cents", int64(upd.newBalance))
		advanceAccountUpdated(upd.account)
		if err := txApp.Save(upd.account); err != nil {
			return fmt.Errorf("update account balance cache: %w", err)
		}
	}
	return nil
}

// ---------------------------------------------------------------------------
// Journal line creation
// ---------------------------------------------------------------------------

func createJournalLinesFromInput(
	txApp core.App,
	companyID string,
	entry *core.Record,
	entryDate DateOnly,
	posted bool,
	lines []validatedLine,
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
		if line.contactRecordID != "" {
			rec.Set("contact", line.contactRecordID)
		}
		if line.taxCodeRecordID != "" {
			rec.Set("tax_code", line.taxCodeRecordID)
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
		if line.currencyCode != "" {
			rec.Set("currency_code", line.currencyCode)
			rec.Set("fx_rate", line.fxRate)
			rec.Set("foreign_debit_cents", int64(line.foreignDebitCents))
			rec.Set("foreign_credit_cents", int64(line.foreignCreditCents))
		}
		if err := txApp.Save(rec); err != nil {
			return nil, fmt.Errorf("save journal line %d: %w", i, err)
		}
		created = append(created, rec)
	}
	return created, nil
}

func createReversingLines(
	txApp core.App,
	companyID string,
	reversalEntry *core.Record,
	entryDate DateOnly,
	posted bool,
	originalLines []*core.Record,
) ([]*core.Record, error) {
	linesCol, err := txApp.FindCollectionByNameOrId(CollectionJournalLines)
	if err != nil {
		return nil, fmt.Errorf("load %s collection: %w", CollectionJournalLines, err)
	}

	created := make([]*core.Record, 0, len(originalLines))
	for i, orig := range originalLines {
		linePublicID, err := NextSequence(txApp, SequenceScopePublicJournalLines)
		if err != nil {
			return nil, err
		}
		origDebit, err := CentsFromRecord(orig.GetFloat("debit_cents"))
		if err != nil {
			return nil, err
		}
		origCredit, err := CentsFromRecord(orig.GetFloat("credit_cents"))
		if err != nil {
			return nil, err
		}

		rec := core.NewRecord(linesCol)
		rec.Set("public_id", linePublicID)
		rec.Set("company", companyID)
		rec.Set("journal_entry", reversalEntry.Id)
		rec.Set("account", orig.GetString("account"))
		// Reversal swaps debit and credit (matching JournalLine::reversingAttributes).
		rec.Set("debit_cents", int64(origCredit))
		rec.Set("credit_cents", int64(origDebit))
		rec.Set("memo", orig.GetString("memo"))
		rec.Set("line_order", i)
		rec.Set("is_posted", posted)
		rec.Set("entry_date", string(entryDate))

		// Preserve foreign-currency memo (swapped) and optional deferred
		// dimension/contact/tax relations whenever those fields exist on the collection.
		setIfFieldExists(linesCol, rec, "currency_code", orig.GetString("currency_code"))
		setIfFieldExists(linesCol, rec, "fx_rate", orig.GetString("fx_rate"))
		if linesCol.Fields.GetByName("foreign_debit_cents") != nil && linesCol.Fields.GetByName("foreign_credit_cents") != nil {
			fDebit, err := CentsFromRecord(orig.GetFloat("foreign_debit_cents"))
			if err != nil {
				return nil, err
			}
			fCredit, err := CentsFromRecord(orig.GetFloat("foreign_credit_cents"))
			if err != nil {
				return nil, err
			}
			rec.Set("foreign_debit_cents", int64(fCredit))
			rec.Set("foreign_credit_cents", int64(fDebit))
		}
		for _, optField := range []string{"contact", "tax_code", "tax_agency", "class", "location", "fund"} {
			if linesCol.Fields.GetByName(optField) != nil {
				rec.Set(optField, orig.GetString(optField))
			}
		}

		if err := txApp.Save(rec); err != nil {
			return nil, fmt.Errorf("save reversing journal line %d: %w", i, err)
		}
		created = append(created, rec)
	}
	return created, nil
}

func setIfFieldExists(col *core.Collection, rec *core.Record, field string, value any) {
	if col.Fields.GetByName(field) != nil {
		rec.Set(field, value)
	}
}

// ---------------------------------------------------------------------------
// Idempotency (ll_command_results)
// ---------------------------------------------------------------------------

type canonicalCommand struct {
	Action          Action               `json:"action"`
	EntryID         int64                `json:"entry_id"`
	Revision        int64                `json:"revision"`
	Date            string               `json:"date"`
	Memo            string               `json:"memo"`
	EntryNo         string               `json:"entry_no"`
	ConfirmWarnings bool                 `json:"confirm_warnings"`
	Lines           []canonicalLineInput `json:"lines"`
}

type canonicalLineInput struct {
	AccountID          int64  `json:"account_id"`
	DebitCents         Cents  `json:"debit_cents"`
	CreditCents        Cents  `json:"credit_cents"`
	Memo               string `json:"memo"`
	ContactID          int64  `json:"contact_id,omitempty"`
	NewContactName     string `json:"new_contact_name,omitempty"`
	TaxCodeID          int64  `json:"tax_code_id,omitempty"`
	ClassID            int64  `json:"class_id,omitempty"`
	LocationID         int64  `json:"location_id,omitempty"`
	FundID             int64  `json:"fund_id,omitempty"`
	CurrencyCode       string `json:"currency_code,omitempty"`
	FXRate             string `json:"fx_rate,omitempty"`
	ForeignDebitCents  Cents  `json:"foreign_debit_cents,omitempty"`
	ForeignCreditCents Cents  `json:"foreign_credit_cents,omitempty"`
}

func hashCanonicalCommand(cmd Command) (string, error) {
	lines := make([]canonicalLineInput, len(cmd.Lines))
	for i, l := range cmd.Lines {
		lines[i] = canonicalLineInput{
			AccountID:          l.AccountID,
			DebitCents:         l.DebitCents,
			CreditCents:        l.CreditCents,
			Memo:               l.Memo,
			ContactID:          l.ContactID,
			NewContactName:     l.NewContactName,
			TaxCodeID:          l.TaxCodeID,
			ClassID:            l.ClassID,
			LocationID:         l.LocationID,
			FundID:             l.FundID,
			CurrencyCode:       strings.ToUpper(strings.TrimSpace(l.CurrencyCode)),
			FXRate:             strings.TrimSpace(l.FXRate),
			ForeignDebitCents:  l.ForeignDebitCents,
			ForeignCreditCents: l.ForeignCreditCents,
		}
	}
	payload := canonicalCommand{
		Action:          cmd.Action,
		EntryID:         cmd.EntryID,
		Revision:        cmd.Revision,
		Date:            cmd.Date,
		Memo:            cmd.Memo,
		EntryNo:         strings.TrimSpace(cmd.EntryNo),
		ConfirmWarnings: cmd.ConfirmWarnings,
		Lines:           lines,
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

func lookupCommandResult(
	txApp core.App,
	companyID, actorID, operation, key, requestHash string,
) (Result, bool, error) {
	rec, err := txApp.FindFirstRecordByFilter(
		CollectionCommandResults,
		"company = {:company} && actor_id = {:actor_id} && operation = {:operation} && key = {:key}",
		dbx.Params{
			"company":   companyID,
			"actor_id":  actorID,
			"operation": operation,
			"key":       key,
		},
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Result{}, false, nil
		}
		return Result{}, false, fmt.Errorf("lookup idempotency record: %w", err)
	}

	storedHash := rec.GetString("request_hash")
	if subtle.ConstantTimeCompare([]byte(storedHash), []byte(requestHash)) != 1 {
		return Result{}, false, fmt.Errorf("%w: idempotency key reused with a different payload", ErrJournalConflict)
	}

	var stored Result
	if err := rec.UnmarshalJSONField("result", &stored); err != nil {
		return Result{}, false, fmt.Errorf("decode stored idempotency result: %w", err)
	}
	stored.Replayed = true
	return stored, true, nil
}

func saveCommandResult(
	txApp core.App,
	companyID, actorID, operation, key, requestHash string,
	result Result,
) error {
	col, err := txApp.FindCollectionByNameOrId(CollectionCommandResults)
	if err != nil {
		return fmt.Errorf("load %s collection: %w", CollectionCommandResults, err)
	}

	stored := result
	stored.Replayed = false

	rec := core.NewRecord(col)
	rec.Set("company", companyID)
	rec.Set("actor_id", actorID)
	rec.Set("operation", operation)
	rec.Set("key", key)
	rec.Set("request_hash", requestHash)
	rec.Set("result", stored)
	if err := txApp.Save(rec); err != nil {
		if isUniqueConstraintError(err) {
			return fmt.Errorf("%w: concurrent idempotency key insert: %w", errRetryableTxRace, err)
		}
		return fmt.Errorf("save idempotency result: %w", err)
	}
	return nil
}

// ---------------------------------------------------------------------------
// Audit (ll_audit_rows) and Outbox (ll_outbox)
// ---------------------------------------------------------------------------

func writeAuditRow(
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

	encodedPayload := boundAuditPayload(payload)

	if err := audit.Append(txApp, audit.Event{
		RequestDetails:  tenant.Principal.AuditRequest,
		CompanyID:       tenant.Company.Id,
		ActorCollection: actorCollection,
		ActorID:         tenant.Principal.ActorID,
		Action:          action,
		ResourceType:    auditResourceJournalEntry,
		ResourceID:      resourceID,
		OccurredAt:      nowUTC,
		Payload:         encodedPayload,
	}); err != nil {
		return fmt.Errorf("save audit row %q: %w", action, err)
	}
	return nil
}

func boundAuditPayload(payload map[string]any) map[string]any {
	raw, err := json.Marshal(payload)
	if err == nil && len(raw) <= maxAuditPayloadBytes {
		return payload
	}
	sum := sha256.Sum256(raw)
	return map[string]any{
		"truncated":    true,
		"payload_hash": hex.EncodeToString(sum[:]),
		"byte_length":  len(raw),
	}
}

func writeOutboxRow(
	txApp core.App,
	tenant *access.AuthorizedTenant,
	nowUTC time.Time,
	kind string,
	dedupeKey string,
	entry *core.Record,
	res Result,
	entryDate DateOnly,
) error {
	col, err := txApp.FindCollectionByNameOrId(CollectionOutbox)
	if err != nil {
		return fmt.Errorf("load %s collection: %w", CollectionOutbox, err)
	}

	payload := map[string]any{
		"company_id":  tenant.Company.Id,
		"kind":        kind,
		"entry_id":    res.EntryID,
		"record_id":   entry.Id,
		"entry_no":    res.EntryNo,
		"entry_date":  string(entryDate),
		"revision":    res.Revision,
		"posted":      res.Posted,
		"reversal_id": res.ReversalID,
		"actor_id":    tenant.Principal.ActorID,
		"occurred_at": nowUTC.Format(time.RFC3339Nano),
	}

	rec := core.NewRecord(col)
	rec.Set("company", tenant.Company.Id)
	rec.Set("kind", kind)
	rec.Set("dedupe_key", dedupeKey)
	rec.Set("payload", payload)
	rec.Set("state", outboxStatePending)
	if err := txApp.Save(rec); err != nil {
		return fmt.Errorf("save outbox row %q: %w", kind, err)
	}
	return nil
}

func snapshotJournalEntry(entry *core.Record, lines []*core.Record, accountsByID map[string]*core.Record) map[string]any {
	entryPublicID, _ := int64FromRecord(entry, "public_id")
	revision, _ := int64FromRecord(entry, "revision")

	lineSnaps := make([]map[string]any, 0, len(lines))
	for _, line := range lines {
		linePublicID, _ := int64FromRecord(line, "public_id")
		debit, _ := int64FromRecord(line, "debit_cents")
		credit, _ := int64FromRecord(line, "credit_cents")
		order, _ := int64FromRecord(line, "line_order")
		accRecordID := line.GetString("account")
		var accPublicID int64
		if acc := accountsByID[accRecordID]; acc != nil {
			accPublicID, _ = int64FromRecord(acc, "public_id")
		}
		lineSnaps = append(lineSnaps, map[string]any{
			"id":                linePublicID,
			"record_id":         line.Id,
			"account_id":        accPublicID,
			"account_record_id": accRecordID,
			"debit_cents":       debit,
			"credit_cents":      credit,
			"memo":              line.GetString("memo"),
			"line_order":        order,
			"is_posted":         line.GetBool("is_posted"),
			"entry_date":        line.GetString("entry_date"),
		})
	}

	return map[string]any{
		"entry": map[string]any{
			"id":                entryPublicID,
			"record_id":         entry.Id,
			"entry_no":          entry.GetString("entry_no"),
			"entry_date":        entry.GetString("entry_date"),
			"memo":              entry.GetString("memo"),
			"is_posted":         entry.GetBool("is_posted"),
			"posted_at":         entry.GetString("posted_at"),
			"posted_by_user":    entry.GetString("posted_by_user"),
			"voided_at":         entry.GetString("voided_at"),
			"voided_by_user":    entry.GetString("voided_by_user"),
			"reversed_by_entry": entry.GetString("reversed_by_entry"),
			"reverses_entry":    entry.GetString("reverses_entry"),
			"revision":          revision,
		},
		"lines": lineSnaps,
	}
}

// ---------------------------------------------------------------------------
// Date and actor helpers
// ---------------------------------------------------------------------------

func staffUserID(p *access.Principal) string {
	if p != nil && p.Kind == access.ActorStaff {
		return p.ActorID
	}
	return ""
}

func companyToday(company *core.Record, now time.Time) DateOnly {
	loc := time.UTC
	if company != nil {
		if tz := strings.TrimSpace(company.GetString("timezone")); tz != "" {
			if loaded, err := time.LoadLocation(tz); err == nil {
				loc = loaded
			}
		}
	}
	return DateOnly(now.In(loc).Format(time.DateOnly))
}

func defaultReverseDate(originalDate DateOnly) (DateOnly, error) {
	parsed, err := time.Parse(time.DateOnly, string(originalDate))
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrInvalidCommand, ErrInvalidDate)
	}
	nextMonthFirst := time.Date(parsed.Year(), parsed.Month()+1, 1, 0, 0, 0, 0, time.UTC)
	return ParseDateOnly(nextMonthFirst.Format(time.DateOnly))
}
