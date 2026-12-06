package ledger

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
)

const (
	// Idempotency operation names scoped in ll_command_results.
	opBankStatementImportConfirmMatches = "bank_statement_import.confirm_matches"
	opBankStatementImportCommit         = "bank_statement_import.commit"

	// Audit actions under auditResourceBankStatementImport.
	auditActionBankStatementMatchesConfirmed = "bank_statement_import.matches_confirmed"
	auditActionBankStatementCommitted        = "bank_statement_import.committed"

	// Match reason recorded when an operator explicitly confirms a match to an
	// existing posted journal line.
	bankStatementReasonConfirmedMatch = "Confirmed match."
)

var (
	// ErrBankStatementLineNotFound is returned when a referenced staged bank
	// statement line does not exist on the target import in the caller's company.
	ErrBankStatementLineNotFound = errors.New("bank statement line not found")

	// ErrBankStatementUnconfirmedSuggestions is returned when CommitBankStatementImport
	// is called with LeaveUnconfirmed=false while unmatched lines still carry
	// pre-filled category or bill suggestions.
	ErrBankStatementUnconfirmedSuggestions = errors.New("bank statement import has unconfirmed suggestions")
)

// BankStatementUnconfirmedSuggestionsError reports how many unmatched statement
// lines still carry pre-filled category or bill suggestions that have not been
// confirmed or cleared. It unwraps to both ErrBankStatementUnconfirmedSuggestions
// and ErrBankStatementImportConflict.
type BankStatementUnconfirmedSuggestionsError struct {
	Count int
}

func (e *BankStatementUnconfirmedSuggestionsError) Error() string {
	if e.Count == 1 {
		return "1 suggested statement line has not been confirmed — confirm or clear it, or commit with leave_unconfirmed"
	}
	return fmt.Sprintf("%d suggested statement lines have not been confirmed — confirm or clear them, or commit with leave_unconfirmed", e.Count)
}

func (e *BankStatementUnconfirmedSuggestionsError) Unwrap() []error {
	return []error{ErrBankStatementUnconfirmedSuggestions, ErrBankStatementImportConflict}
}

// BankStatementMatchSelection identifies one staged bank statement line whose
// match to an existing posted journal line is being confirmed.
//
// When JournalLineID is nil, the line's currently linked matched_journal_line
// (typically proposed by MatchBankStatementImport as status "suggested" or
// "matched") is confirmed. When JournalLineID is non-nil, that specific
// existing posted journal line on the import's bank/credit-card account is
// validated and bound as the confirmed match.
type BankStatementMatchSelection struct {
	StatementLineID int64  `json:"statement_line_id"`
	JournalLineID   *int64 `json:"journal_line_id,omitempty"`
}

// BankStatementConfirmMatchesInput confirms one or more selected existing
// journal-line matches on a staged "ready" bank statement import without
// creating any new journal entries or modifying any reconciliation.
type BankStatementConfirmMatchesInput struct {
	ImportID       int64                         `json:"import_id"`
	Selections     []BankStatementMatchSelection `json:"selections"`
	IdempotencyKey string                        `json:"idempotency_key,omitempty"`
}

// BankStatementConfirmMatchesResult reports the updated staged import after
// confirming selected existing journal-line matches.
type BankStatementConfirmMatchesResult struct {
	Import           BankStatementImportResult `json:"import"`
	ConfirmedCount   int                       `json:"confirmed_count"`
	ConfirmedLineIDs []int64                   `json:"confirmed_line_ids"`
	Replayed         bool                      `json:"replayed,omitempty"`
}

// BankStatementCommitInput commits a staged "ready" bank statement import into
// an open (reused or newly opened) in-progress bank reconciliation by marking
// confirmed existing journal-line matches without creating any new postings.
//
// ConfirmMatches optionally confirms selected existing journal-line matches
// atomically inside the same commit transaction before committing.
//
// LeaveUnconfirmed mirrors Laravel StatementImportCommitter::commit()'s
// $leaveUnconfirmed flag: when false (default), commit refuses if any
// unmatched line carries a pre-filled category or bill suggestion; when true,
// those lines remain untouched as "unmatched" for later review.
//
// ConfirmWarnings mirrors ledger period warning confirmation when the
// statement/reconciliation date is on or before company.warn_date.
type BankStatementCommitInput struct {
	ImportID         int64                         `json:"import_id"`
	ConfirmMatches   []BankStatementMatchSelection `json:"confirm_matches,omitempty"`
	LeaveUnconfirmed bool                          `json:"leave_unconfirmed,omitempty"`
	ConfirmWarnings  bool                          `json:"confirm_warnings,omitempty"`
	IdempotencyKey   string                        `json:"idempotency_key,omitempty"`
}

// BankStatementCommitResult summarizes an atomic bank statement commit and the
// in-progress bank reconciliation it opened or reused and pre-ticked.
type BankStatementCommitResult struct {
	Import                     BankStatementImportResult `json:"import"`
	Reconciliation             BankReconciliationResult  `json:"reconciliation"`
	ReconciliationReused       bool                      `json:"reconciliation_reused"`
	ConfirmedLineIDs           []int64                   `json:"confirmed_line_ids"`
	MarkedJournalLineIDs       []int64                   `json:"marked_journal_line_ids"`
	MatchedCount               int                       `json:"matched_count"`
	CreatedCount               int                       `json:"created_count"`
	DuplicateCount             int                       `json:"duplicate_count"`
	IgnoredCount               int                       `json:"ignored_count"`
	PreservedUnmatchedCount    int                       `json:"preserved_unmatched_count"`
	PreservedSuggestedCount    int                       `json:"preserved_suggested_count"`
	PreservedForReviewCount    int                       `json:"preserved_for_review_count"`
	UnconfirmedSuggestionCount int                       `json:"unconfirmed_suggestion_count"`
	Replayed                   bool                      `json:"replayed,omitempty"`
}

type bankStatementConfirmMatchesReceipt struct {
	ImportPublicID   int64   `json:"import_public_id"`
	ConfirmedCount   int     `json:"confirmed_count"`
	ConfirmedLineIDs []int64 `json:"confirmed_line_ids"`
}

type bankStatementCommitReceipt struct {
	ImportPublicID             int64                    `json:"import_public_id"`
	ReconciliationPublicID     int64                    `json:"reconciliation_public_id"`
	ReconciliationSnapshot     BankReconciliationResult `json:"reconciliation_snapshot"`
	ReconciliationReused       bool                     `json:"reconciliation_reused"`
	ConfirmedLineIDs           []int64                  `json:"confirmed_line_ids"`
	MarkedJournalLineIDs       []int64                  `json:"marked_journal_line_ids"`
	MatchedCount               int                      `json:"matched_count"`
	CreatedCount               int                      `json:"created_count"`
	DuplicateCount             int                      `json:"duplicate_count"`
	IgnoredCount               int                      `json:"ignored_count"`
	PreservedUnmatchedCount    int                      `json:"preserved_unmatched_count"`
	PreservedSuggestedCount    int                      `json:"preserved_suggested_count"`
	PreservedForReviewCount    int                      `json:"preserved_for_review_count"`
	UnconfirmedSuggestionCount int                      `json:"unconfirmed_suggestion_count"`
}

// CountBankStatementUnconfirmedSuggestions returns the count of unmatched
// statement lines on a tenant-scoped import carrying a pre-filled category or
// bill suggestion that has not been confirmed (mirroring Laravel
// StatementImportCommitter::unconfirmedSuggestionCount).
func (s *Service) CountBankStatementUnconfirmedSuggestions(
	ctx context.Context,
	actor *access.Principal,
	companyID string,
	importPublicID int64,
) (int, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return 0, access.ErrInvalidActor
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
	}
	if importPublicID <= 0 || importPublicID > MaxSafeCents {
		return 0, ErrBankStatementImportNotFound
	}
	tenant, err := s.authorizer.AuthorizeCompanyByID(s.app, actor, companyID, bankStatementImportReadAuthOptions)
	if err != nil {
		return 0, err
	}
	impRec, err := findBankStatementImportByPublicID(s.app, tenant.Company.Id, importPublicID)
	if err != nil {
		return 0, err
	}
	lineRecs, err := loadImportLinesInTx(s.app, tenant.Company.Id, impRec.Id)
	if err != nil {
		return 0, err
	}
	count := 0
	for _, lr := range lineRecs {
		if statementLineHasUnconfirmedSuggestion(lr) {
			count++
		}
	}
	return count, nil
}

// ConfirmBankStatementMatches atomically validates and confirms one or more
// selected existing journal-line matches on a staged "ready" bank statement
// import.
//
// Enforces live tenant and Banking write authorization, import status "ready",
// reconcilable account ownership, statement and account currency parity,
// posted/non-voided/non-unsettled-void/uncleared/unreconciled journal-line
// eligibility, exact signed amount parity in the account's currency, duplicate
// fingerprint protection across committed imports, one-to-one contention
// protection within the import and across committed imports and open
// reconciliations, plus all-or-nothing audit and idempotency.
//
// Never creates new postings and never opens or modifies a bank reconciliation.
func (s *Service) ConfirmBankStatementMatches(
	ctx context.Context,
	actor *access.Principal,
	companyID string,
	input BankStatementConfirmMatchesInput,
) (BankStatementConfirmMatchesResult, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return BankStatementConfirmMatchesResult{}, access.ErrInvalidActor
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return BankStatementConfirmMatchesResult{}, err
		}
	}
	if input.ImportID <= 0 || input.ImportID > MaxSafeCents {
		return BankStatementConfirmMatchesResult{}, ErrBankStatementImportNotFound
	}
	if err := validateOptionalIdempotencyKey(input.IdempotencyKey); err != nil {
		return BankStatementConfirmMatchesResult{}, err
	}
	if err := validateMatchSelectionsInput(input.Selections, true); err != nil {
		return BankStatementConfirmMatchesResult{}, err
	}

	canonicalPayload := struct {
		ImportID   int64                         `json:"import_id"`
		Selections []BankStatementMatchSelection `json:"selections"`
	}{
		ImportID:   input.ImportID,
		Selections: input.Selections,
	}

	var out BankStatementConfirmMatchesResult
	err := s.runV1Tx(ctx, func(txApp core.App) error {
		tenant, authErr := s.authorizer.AuthorizeInTx(txApp, actor, companyID, bankStatementImportWriteAuthOptions)
		if authErr != nil {
			return authErr
		}

		idemKey, reqHash, receipt, found, idemErr := checkV1Idempotency[bankStatementConfirmMatchesReceipt](
			txApp, tenant, opBankStatementImportConfirmMatches, input.IdempotencyKey, canonicalPayload,
		)
		if idemErr != nil {
			return idemErr
		}
		if found {
			impRec, loadErr := findBankStatementImportByPublicID(txApp, tenant.Company.Id, receipt.ImportPublicID)
			if loadErr != nil {
				return loadErr
			}
			impRes, buildErr := buildBankStatementImportResult(txApp, tenant.Company.Id, impRec)
			if buildErr != nil {
				return buildErr
			}
			out = BankStatementConfirmMatchesResult{
				Import:           impRes,
				ConfirmedCount:   receipt.ConfirmedCount,
				ConfirmedLineIDs: nonNilInt64Slice(receipt.ConfirmedLineIDs),
				Replayed:         true,
			}
			return nil
		}

		sc, loadErr := loadReadyImportCommitContextInTx(txApp, tenant.Company, input.ImportID, "confirm matches")
		if loadErr != nil {
			return loadErr
		}

		confirmedLineIDs, confirmedPairs, confirmErr := applyConfirmMatchesInTx(txApp, sc, input.Selections)
		if confirmErr != nil {
			return confirmErr
		}

		matchedCount := countLinesWithStatus(sc.lines, StatementLineMatchStatusMatched)
		sc.importRec.Set("matched_count", matchedCount)
		if err := txApp.Save(sc.importRec); err != nil {
			return fmt.Errorf("update bank statement import matched_count: %w", err)
		}

		impRes, buildErr := buildBankStatementImportResult(txApp, tenant.Company.Id, sc.importRec)
		if buildErr != nil {
			return buildErr
		}

		nowUTC := time.Now().UTC()
		if err := writeBankStatementAudit(txApp, tenant, nowUTC, auditResourceBankStatementImport, auditActionBankStatementMatchesConfirmed, sc.importRec.Id, map[string]any{
			"public_id":          impRes.ID,
			"account_id":         impRes.AccountID,
			"confirmed_count":    len(confirmedLineIDs),
			"confirmed_line_ids": confirmedLineIDs,
			"matched_count":      matchedCount,
			"pairs":              confirmedPairs,
		}); err != nil {
			return err
		}

		if idemKey != "" {
			if err := saveV1Idempotency(txApp, tenant, opBankStatementImportConfirmMatches, idemKey, reqHash, bankStatementConfirmMatchesReceipt{
				ImportPublicID:   impRes.ID,
				ConfirmedCount:   len(confirmedLineIDs),
				ConfirmedLineIDs: nonNilInt64Slice(confirmedLineIDs),
			}); err != nil {
				return err
			}
		}

		out = BankStatementConfirmMatchesResult{
			Import:           impRes,
			ConfirmedCount:   len(confirmedLineIDs),
			ConfirmedLineIDs: nonNilInt64Slice(confirmedLineIDs),
		}
		return nil
	})
	return out, err
}

// CommitBankStatementImport atomically commits a staged "ready" bank statement
// import without creating any new journal entries:
//
//   - Optionally confirms input.ConfirmMatches first inside the same tx.
//   - Live-validates every confirmed ("matched") statement line against the
//     ledger (tenant, account, posted, non-voided, settled-void, valid date,
//     account currency, exact signed amount, uncleared/unreconciled, unmarked
//     on open reconciliations, unclaimed by other committed imports, one-to-one
//     within the import).
//   - Rejects lines with status "created" (or linked created_journal_entry)
//     because creating new postings is outside this milestone's scope.
//   - Protects against duplicate active fingerprints across committed imports
//     and within the same import.
//   - Preserves unmatched and unconfirmed suggested lines untouched without
//     silently committing or marking them; refuses when unmatched lines carry
//     pre-filled category/bill suggestions unless LeaveUnconfirmed is true.
//   - Enforces company period lock_date / warn_date (with ConfirmWarnings) and
//     chronological completed-reconciliation safeguards.
//   - Reuses an existing in-progress bank reconciliation for the account, or
//     opens a fresh in-progress reconciliation seeded from the last completed
//     ending balance, statement end date/balance, and legacy cleared lines.
//   - Merges the confirmed matched journal line IDs into marked_line_ids while
//     leaving the reconciliation in_progress so CompleteBankReconciliation owns
//     final balance verification and clearing stamps.
//   - Transitions the import to "committed", links bank_reconciliation, and
//     writes audit rows and idempotency receipt all-or-nothing.
func (s *Service) CommitBankStatementImport(
	ctx context.Context,
	actor *access.Principal,
	companyID string,
	input BankStatementCommitInput,
) (BankStatementCommitResult, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return BankStatementCommitResult{}, access.ErrInvalidActor
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return BankStatementCommitResult{}, err
		}
	}
	if input.ImportID <= 0 || input.ImportID > MaxSafeCents {
		return BankStatementCommitResult{}, ErrBankStatementImportNotFound
	}
	if err := validateOptionalIdempotencyKey(input.IdempotencyKey); err != nil {
		return BankStatementCommitResult{}, err
	}
	if err := validateMatchSelectionsInput(input.ConfirmMatches, false); err != nil {
		return BankStatementCommitResult{}, err
	}

	canonicalPayload := struct {
		ImportID         int64                         `json:"import_id"`
		ConfirmMatches   []BankStatementMatchSelection `json:"confirm_matches,omitempty"`
		LeaveUnconfirmed bool                          `json:"leave_unconfirmed,omitempty"`
		ConfirmWarnings  bool                          `json:"confirm_warnings,omitempty"`
	}{
		ImportID:         input.ImportID,
		ConfirmMatches:   input.ConfirmMatches,
		LeaveUnconfirmed: input.LeaveUnconfirmed,
		ConfirmWarnings:  input.ConfirmWarnings,
	}

	var out BankStatementCommitResult
	err := s.runV1Tx(ctx, func(txApp core.App) error {
		tenant, authErr := s.authorizer.AuthorizeInTx(txApp, actor, companyID, bankStatementImportWriteAuthOptions)
		if authErr != nil {
			return authErr
		}

		idemKey, reqHash, receipt, found, idemErr := checkV1Idempotency[bankStatementCommitReceipt](
			txApp, tenant, opBankStatementImportCommit, input.IdempotencyKey, canonicalPayload,
		)
		if idemErr != nil {
			return idemErr
		}
		if found {
			replayedRes, replayErr := replayBankStatementCommitInTx(txApp, tenant.Company, receipt)
			if replayErr != nil {
				return replayErr
			}
			out = replayedRes
			return nil
		}

		sc, loadErr := loadReadyImportCommitContextInTx(txApp, tenant.Company, input.ImportID, "commit")
		if loadErr != nil {
			return loadErr
		}
		if strings.TrimSpace(sc.importRec.GetString("bank_reconciliation")) != "" {
			return fmt.Errorf("%w: statement import %d is already linked to a bank reconciliation", ErrBankStatementImportConflict, input.ImportID)
		}

		confirmedLineIDs := []int64{}
		if len(input.ConfirmMatches) > 0 {
			var confirmErr error
			confirmedLineIDs, _, confirmErr = applyConfirmMatchesInTx(txApp, sc, input.ConfirmMatches)
			if confirmErr != nil {
				return confirmErr
			}
		}

		// Evaluate every line in deterministic Laravel StatementImportCommitter
		// order: (txn_date ASC, public_id ASC).
		evalOrder := slices.Clone(sc.lines)
		sort.Slice(evalOrder, func(i, j int) bool {
			if evalOrder[i].txnDate != evalOrder[j].txnDate {
				return evalOrder[i].txnDate < evalOrder[j].txnDate
			}
			return evalOrder[i].publicID < evalOrder[j].publicID
		})

		seenActiveFingerprints := make(map[string]int64, len(evalOrder))
		claimedJournalLines := make(map[string]int64, len(evalOrder))
		markedJournalLinePubIDs := []int64{}

		var (
			matchedCount               int
			duplicateCount             int
			ignoredCount               int
			preservedUnmatchedCount    int
			preservedSuggestedCount    int
			unconfirmedSuggestionCount int
		)

		checkActiveFingerprint := func(lw *commitLineWork) error {
			if lw.fingerprint == "" {
				return nil
			}
			if _, dup := sc.committedFingerprints[lw.fingerprint]; dup {
				return fmt.Errorf("%w: statement line %d duplicates an already committed statement line; re-run matching before committing", ErrBankStatementImportConflict, lw.publicID)
			}
			if prevID, dup := seenActiveFingerprints[lw.fingerprint]; dup {
				return fmt.Errorf("%w: statement line %d duplicates statement line %d within the same import; re-run matching before committing", ErrBankStatementImportConflict, lw.publicID, prevID)
			}
			seenActiveFingerprints[lw.fingerprint] = lw.publicID
			return nil
		}

		for _, lw := range evalOrder {
			if strings.TrimSpace(lw.rec.GetString("created_journal_entry")) != "" {
				return fmt.Errorf("%w: statement line %d is already linked to a created journal entry", ErrBankStatementImportConflict, lw.publicID)
			}

			status := strings.TrimSpace(lw.rec.GetString("match_status"))
			switch status {
			case StatementLineMatchStatusCreated:
				return fmt.Errorf("%w: statement line %d has status %q which requires creating a new posting; existing-match commit does not create journal entries", ErrBankStatementImportConflict, lw.publicID, status)

			case StatementLineMatchStatusDuplicate:
				duplicateCount++

			case StatementLineMatchStatusIgnored:
				ignoredCount++

			case StatementLineMatchStatusMatched:
				if err := checkActiveFingerprint(lw); err != nil {
					return err
				}
				jlRecID := strings.TrimSpace(lw.rec.GetString("matched_journal_line"))
				if jlRecID == "" {
					return fmt.Errorf("%w: matched statement line %d has no linked journal line", ErrBankStatementImportConflict, lw.publicID)
				}
				if prevStmtLineID, dup := claimedJournalLines[jlRecID]; dup {
					return fmt.Errorf("%w: journal line is matched by multiple statement lines (%d and %d)", ErrBankStatementImportConflict, prevStmtLineID, lw.publicID)
				}
				cand, candErr := validateCandidateJournalLineByRecordIDInTx(txApp, sc, jlRecID, lw.publicID, lw.amount)
				if candErr != nil {
					return candErr
				}
				claimedJournalLines[cand.RecordID] = lw.publicID
				markedJournalLinePubIDs = append(markedJournalLinePubIDs, cand.PublicID)
				matchedCount++

			case StatementLineMatchStatusUnmatched:
				if err := checkActiveFingerprint(lw); err != nil {
					return err
				}
				preservedUnmatchedCount++
				if statementLineHasUnconfirmedSuggestion(lw.rec) {
					unconfirmedSuggestionCount++
				}

			case StatementLineMatchStatusSuggested:
				if err := checkActiveFingerprint(lw); err != nil {
					return err
				}
				preservedSuggestedCount++

			default:
				return fmt.Errorf("%w: statement line %d has unsupported match_status %q", ErrInvalidBankStatementImport, lw.publicID, status)
			}
		}

		if !input.LeaveUnconfirmed && unconfirmedSuggestionCount > 0 {
			return &BankStatementUnconfirmedSuggestionsError{Count: unconfirmedSuggestionCount}
		}

		nowUTC := time.Now().UTC()

		// Open or reuse the account's in-progress bank reconciliation with period
		// and completed-reconciliation safeguards.
		existingRec, err := findInProgressReconciliationRecord(txApp, tenant.Company.Id, sc.accountRec.Id)
		if err != nil {
			return err
		}

		var (
			recRec       *core.Record
			reused       bool
			beforeMarked []int64
			afterMarked  []int64
			periodDates  []DateOnly
		)

		if existingRec != nil {
			reused = true
			recRec = existingRec
			existingStmtDate, dateErr := ParseDateOnly(strings.TrimSpace(existingRec.GetString("statement_date")))
			if dateErr != nil {
				return fmt.Errorf("%w: existing in-progress reconciliation has invalid statement_date", ErrInvalidBankReconciliation)
			}
			periodDates = append(periodDates, existingStmtDate)
			if sc.statementEndDate != "" {
				periodDates = append(periodDates, sc.statementEndDate)
			}
		} else {
			newStmtDate := sc.statementEndDate
			if newStmtDate == "" {
				newStmtDate = companyToday(tenant.Company, nowUTC)
			}
			periodDates = append(periodDates, newStmtDate)

			// Chronological completed-reconciliation safeguard: do not open a new
			// reconciliation dated on or before an already-completed reconciliation
			// for this account.
			latestCompletedStmtDate, completedErr := latestCompletedReconciliationStatementDate(txApp, tenant.Company.Id, sc.accountRec.Id)
			if completedErr != nil {
				return completedErr
			}
			if latestCompletedStmtDate != "" && string(newStmtDate) <= string(latestCompletedStmtDate) {
				return fmt.Errorf("%w: cannot open reconciliation dated %s on or before completed reconciliation dated %s", ErrBankReconciliationConflict, newStmtDate, latestCompletedStmtDate)
			}
		}

		warnCheck, periodErr := checkPeriodDates(tenant.Company, periodDates, input.ConfirmWarnings)
		if periodErr != nil {
			return periodErr
		}

		if reused {
			beforeMarked = decodeMarkedLineIDs(recRec)
			merged := uniquePositiveInt64s(append(slices.Clone(beforeMarked), markedJournalLinePubIDs...))
			if len(merged) > BankReconciliationMaxMarkedLines {
				return fmt.Errorf("%w: marked_line_ids exceeds maximum size", ErrInvalidBankReconciliation)
			}
			afterMarked = nonNilInt64Slice(merged)
			if !slices.Equal(beforeMarked, afterMarked) {
				recRec.Set("marked_line_ids", afterMarked)
				if err := txApp.Save(recRec); err != nil {
					return fmt.Errorf("update reused bank reconciliation marked_line_ids: %w", err)
				}
			}
		} else {
			newStmtDate := periodDates[0]
			beginningBalanceCents, begErr := lastCompletedEndingBalanceCents(txApp, tenant.Company.Id, sc.accountRec.Id)
			if begErr != nil {
				return begErr
			}
			endingBalanceCents := Cents(0)
			if sc.hasStatementEndBalance {
				endingBalanceCents = sc.statementEndBalanceCents
			}
			legacyCleared, legErr := findLegacyClearedLinePublicIDs(txApp, tenant.Company.Id, sc.accountRec.Id)
			if legErr != nil {
				return legErr
			}
			merged := uniquePositiveInt64s(append(legacyCleared, markedJournalLinePubIDs...))
			if len(merged) > BankReconciliationMaxMarkedLines {
				return fmt.Errorf("%w: marked_line_ids exceeds maximum size", ErrInvalidBankReconciliation)
			}
			afterMarked = nonNilInt64Slice(merged)

			recPubID, seqErr := NextSequence(txApp, SequenceScopePublicBankReconciliations)
			if seqErr != nil {
				return seqErr
			}
			recCol, colErr := txApp.FindCollectionByNameOrId(CollectionBankReconciliations)
			if colErr != nil {
				return fmt.Errorf("load %s collection: %w", CollectionBankReconciliations, colErr)
			}

			recRec = core.NewRecord(recCol)
			recRec.Set("public_id", recPubID)
			recRec.Set("company", tenant.Company.Id)
			recRec.Set("account", sc.accountRec.Id)
			recRec.Set("statement_date", string(newStmtDate))
			recRec.Set("beginning_balance_cents", int64(beginningBalanceCents))
			recRec.Set("ending_balance_cents", int64(endingBalanceCents))
			recRec.Set("service_charge_cents", int64(0))
			recRec.Set("interest_earned_cents", int64(0))
			recRec.Set("status", BankReconciliationStatusInProgress)
			recRec.Set("marked_line_ids", afterMarked)
			if err := txApp.Save(recRec); err != nil {
				if isUniqueConstraintError(err) {
					return fmt.Errorf("%w: concurrent in-progress bank reconciliation creation: %w", errRetryableTxRace, err)
				}
				return fmt.Errorf("create bank reconciliation on statement commit: %w", err)
			}
		}

		// Transition staged import to committed and link to reconciliation.
		sc.importRec.Set("bank_reconciliation", recRec.Id)
		sc.importRec.Set("matched_count", matchedCount)
		sc.importRec.Set("created_count", 0)
		sc.importRec.Set("duplicate_count", duplicateCount)
		sc.importRec.Set("status", BankStatementImportStatusCommitted)
		if err := txApp.Save(sc.importRec); err != nil {
			return fmt.Errorf("mark bank statement import committed: %w", err)
		}

		impRes, buildImpErr := buildBankStatementImportResult(txApp, tenant.Company.Id, sc.importRec)
		if buildImpErr != nil {
			return buildImpErr
		}
		recRes, buildRecErr := buildBankReconciliationResult(txApp, tenant.Company, recRec)
		if buildRecErr != nil {
			return buildRecErr
		}

		// Write reconciliation and statement commit audit rows atomically.
		if !reused {
			recStartPayload := map[string]any{
				"public_id":        recRes.ID,
				"source_import_id": impRes.ID,
				"after":            snapshotBankReconciliation(recRes),
			}
			attachWarningAudit(recStartPayload, warnCheck)
			if err := writeBankReconciliationAudit(txApp, tenant, nowUTC, auditActionBankReconciliationStarted, recRec.Id, recStartPayload); err != nil {
				return err
			}
		} else if !slices.Equal(beforeMarked, afterMarked) {
			recUpdatePayload := map[string]any{
				"public_id":        recRes.ID,
				"source_import_id": impRes.ID,
				"before_count":     len(beforeMarked),
				"after_count":      len(afterMarked),
				"before_ids":       beforeMarked,
				"after_ids":        afterMarked,
			}
			attachWarningAudit(recUpdatePayload, warnCheck)
			if err := writeBankReconciliationAudit(txApp, tenant, nowUTC, auditActionBankReconciliationUpdated, recRec.Id, recUpdatePayload); err != nil {
				return err
			}
		}

		preservedForReviewCount := preservedUnmatchedCount + preservedSuggestedCount
		commitAuditPayload := map[string]any{
			"public_id":                    impRes.ID,
			"account_id":                   impRes.AccountID,
			"bank_reconciliation_id":       recRes.ID,
			"reconciliation_reused":        reused,
			"confirmed_line_ids":           confirmedLineIDs,
			"marked_journal_line_ids":      markedJournalLinePubIDs,
			"matched_count":                matchedCount,
			"created_count":                0,
			"duplicate_count":              duplicateCount,
			"ignored_count":                ignoredCount,
			"preserved_unmatched_count":    preservedUnmatchedCount,
			"preserved_suggested_count":    preservedSuggestedCount,
			"preserved_for_review_count":   preservedForReviewCount,
			"unconfirmed_suggestion_count": unconfirmedSuggestionCount,
			"leave_unconfirmed":            input.LeaveUnconfirmed,
		}
		attachWarningAudit(commitAuditPayload, warnCheck)
		if err := writeBankStatementAudit(txApp, tenant, nowUTC, auditResourceBankStatementImport, auditActionBankStatementCommitted, sc.importRec.Id, commitAuditPayload); err != nil {
			return err
		}

		res := BankStatementCommitResult{
			Import:                     impRes,
			Reconciliation:             recRes,
			ReconciliationReused:       reused,
			ConfirmedLineIDs:           nonNilInt64Slice(confirmedLineIDs),
			MarkedJournalLineIDs:       nonNilInt64Slice(markedJournalLinePubIDs),
			MatchedCount:               matchedCount,
			CreatedCount:               0,
			DuplicateCount:             duplicateCount,
			IgnoredCount:               ignoredCount,
			PreservedUnmatchedCount:    preservedUnmatchedCount,
			PreservedSuggestedCount:    preservedSuggestedCount,
			PreservedForReviewCount:    preservedForReviewCount,
			UnconfirmedSuggestionCount: unconfirmedSuggestionCount,
		}

		if idemKey != "" {
			if err := saveV1Idempotency(txApp, tenant, opBankStatementImportCommit, idemKey, reqHash, bankStatementCommitReceipt{
				ImportPublicID:             impRes.ID,
				ReconciliationPublicID:     recRes.ID,
				ReconciliationSnapshot:     recRes,
				ReconciliationReused:       reused,
				ConfirmedLineIDs:           res.ConfirmedLineIDs,
				MarkedJournalLineIDs:       res.MarkedJournalLineIDs,
				MatchedCount:               matchedCount,
				CreatedCount:               0,
				DuplicateCount:             duplicateCount,
				IgnoredCount:               ignoredCount,
				PreservedUnmatchedCount:    preservedUnmatchedCount,
				PreservedSuggestedCount:    preservedSuggestedCount,
				PreservedForReviewCount:    preservedForReviewCount,
				UnconfirmedSuggestionCount: unconfirmedSuggestionCount,
			}); err != nil {
				return err
			}
		}

		out = res
		return nil
	})
	return out, err
}

// ---------------------------------------------------------------------------
// Internal commit & match-confirmation context and validation helpers
// ---------------------------------------------------------------------------

type commitLineWork struct {
	rec         *core.Record
	publicID    int64
	txnDate     DateOnly
	amount      Cents
	fingerprint string
}

type readyImportCommitContext struct {
	company                  *core.Record
	importRec                *core.Record
	importPublicID           int64
	accountRec               *core.Record
	accountPublicID          int64
	accountCurrency          string
	isForeign                bool
	statementEndDate         DateOnly
	hasStatementEndBalance   bool
	statementEndBalanceCents Cents
	lines                    []*commitLineWork
	linesByPublicID          map[int64]*commitLineWork
	committedFingerprints    map[string]struct{}
	inProgressMarked         map[int64]struct{}
	committedMatchedLines    map[string]struct{}
}

type validatedJournalLineCandidate struct {
	RecordID    string
	PublicID    int64
	EntryDate   DateOnly
	SignedCents Cents
}

func validateMatchSelectionsInput(selections []BankStatementMatchSelection, requireNonEmpty bool) error {
	if len(selections) == 0 {
		if requireNonEmpty {
			return fmt.Errorf("%w: at least one match selection is required", ErrInvalidBankStatementImport)
		}
		return nil
	}
	if len(selections) > BankReconciliationMaxMarkedLines {
		return fmt.Errorf("%w: selections exceeds maximum size of %d", ErrInvalidBankStatementImport, BankReconciliationMaxMarkedLines)
	}
	seen := make(map[int64]struct{}, len(selections))
	for i, sel := range selections {
		if sel.StatementLineID <= 0 || sel.StatementLineID > MaxSafeCents {
			return fmt.Errorf("%w: selections[%d].statement_line_id is invalid", ErrInvalidBankStatementImport, i)
		}
		if _, dup := seen[sel.StatementLineID]; dup {
			return fmt.Errorf("%w: duplicate statement_line_id %d in selections", ErrInvalidBankStatementImport, sel.StatementLineID)
		}
		seen[sel.StatementLineID] = struct{}{}
		if sel.JournalLineID != nil {
			if *sel.JournalLineID <= 0 || *sel.JournalLineID > MaxSafeCents {
				return fmt.Errorf("%w: selections[%d].journal_line_id is invalid", ErrInvalidBankStatementImport, i)
			}
		}
	}
	return nil
}

func loadReadyImportCommitContextInTx(
	txApp core.App,
	company *core.Record,
	importPublicID int64,
	actionLabel string,
) (*readyImportCommitContext, error) {
	impRec, err := findBankStatementImportByPublicID(txApp, company.Id, importPublicID)
	if err != nil {
		return nil, err
	}

	status := strings.TrimSpace(impRec.GetString("status"))
	switch status {
	case BankStatementImportStatusReady:
		// Eligible.
	case BankStatementImportStatusCommitted:
		return nil, fmt.Errorf("%w: statement import %d has already been committed", ErrBankStatementImportConflict, importPublicID)
	default:
		return nil, fmt.Errorf("%w: statement import %d in status %q must be ready before %s", ErrBankStatementImportConflict, importPublicID, status, actionLabel)
	}

	bankAcc, err := txApp.FindRecordById(CollectionAccounts, impRec.GetString("account"))
	if err != nil || bankAcc == nil || bankAcc.GetString("company") != company.Id || !bankAcc.GetDateTime("deleted_at").IsZero() || strings.TrimSpace(bankAcc.GetString("deleted_at")) != "" {
		return nil, fmt.Errorf("%w: staged import account is no longer available", ErrBankStatementImportConflict)
	}
	subtype := strings.TrimSpace(bankAcc.GetString("subtype"))
	if subtype != "bank" && subtype != "credit_card" {
		return nil, fmt.Errorf("%w: account subtype %q is not bank or credit_card", ErrInvalidBankStatementImport, subtype)
	}
	accountPubID, err := int64FromRecord(bankAcc, "public_id")
	if err != nil {
		return nil, err
	}

	homeCurrency := strings.ToUpper(strings.TrimSpace(company.GetString("currency_code")))
	if homeCurrency == "" {
		homeCurrency = "USD"
	}
	accRawCurrency := strings.ToUpper(strings.TrimSpace(bankAcc.GetString("currency_code")))
	isForeign := accRawCurrency != "" && accRawCurrency != homeCurrency
	accountCurrency := homeCurrency
	if isForeign {
		accountCurrency = accRawCurrency
	}

	var meta BankStatementImportParseMeta
	if rawMeta := strings.TrimSpace(impRec.GetString("parse_meta")); rawMeta != "" && rawMeta != "null" {
		_ = json.Unmarshal([]byte(rawMeta), &meta)
	}
	statementCurrency := strings.ToUpper(strings.TrimSpace(meta.Currency))
	if statementCurrency != "" && statementCurrency != accountCurrency {
		return nil, fmt.Errorf("%w: statement currency %s does not match account currency %s", ErrInvalidBankStatementImport, statementCurrency, accountCurrency)
	}

	var beginDate, endDate DateOnly
	if rawBegin := strings.TrimSpace(impRec.GetString("statement_begin_date")); rawBegin != "" {
		parsed, dateErr := ParseDateOnly(rawBegin)
		if dateErr != nil {
			return nil, fmt.Errorf("%w: invalid statement_begin_date %q", ErrInvalidBankStatementImport, rawBegin)
		}
		beginDate = parsed
	}
	if rawEnd := strings.TrimSpace(impRec.GetString("statement_end_date")); rawEnd != "" {
		parsed, dateErr := ParseDateOnly(rawEnd)
		if dateErr != nil {
			return nil, fmt.Errorf("%w: invalid statement_end_date %q", ErrInvalidBankStatementImport, rawEnd)
		}
		endDate = parsed
	}
	if beginDate != "" && endDate != "" && string(beginDate) > string(endDate) {
		return nil, fmt.Errorf("%w: statement_begin_date %s is after statement_end_date %s", ErrInvalidBankStatementImport, beginDate, endDate)
	}

	hasEndBal := impRec.GetBool("has_statement_end_balance")
	var endBal Cents
	if hasEndBal {
		bal, balErr := CentsFromRecord(impRec.GetFloat("statement_end_balance_cents"))
		if balErr != nil {
			return nil, balErr
		}
		if int64(bal) < -BankReconciliationMaxCents || int64(bal) > BankReconciliationMaxCents {
			return nil, fmt.Errorf("%w: statement_end_balance_cents out of reconciliation bounds", ErrInvalidBankReconciliation)
		}
		endBal = bal
	}

	lineRecs, err := loadImportLinesInTx(txApp, company.Id, impRec.Id)
	if err != nil {
		return nil, err
	}

	lines := make([]*commitLineWork, 0, len(lineRecs))
	linesByPub := make(map[int64]*commitLineWork, len(lineRecs))
	for _, lr := range lineRecs {
		if lr.GetString("account") != bankAcc.Id {
			return nil, fmt.Errorf("%w: statement line does not belong to import bank account", ErrBankStatementImportConflict)
		}
		pubID, idErr := int64FromRecord(lr, "public_id")
		if idErr != nil {
			return nil, idErr
		}
		txnDate, dateErr := ParseDateOnly(strings.TrimSpace(lr.GetString("txn_date")))
		if dateErr != nil {
			return nil, fmt.Errorf("%w: invalid statement line %d txn_date %q", ErrInvalidBankStatementImport, pubID, lr.GetString("txn_date"))
		}
		amt, amtErr := CentsFromRecord(lr.GetFloat("amount_cents"))
		if amtErr != nil {
			return nil, amtErr
		}
		lw := &commitLineWork{
			rec:         lr,
			publicID:    pubID,
			txnDate:     txnDate,
			amount:      amt,
			fingerprint: strings.TrimSpace(lr.GetString("fingerprint")),
		}
		lines = append(lines, lw)
		linesByPub[pubID] = lw
	}

	committedFingerprints, err := loadCommittedFingerprintsInTx(txApp, company.Id, bankAcc.Id, impRec.Id)
	if err != nil {
		return nil, err
	}
	inProgressMarked, err := loadInProgressMarkedLinePublicIDs(txApp, company.Id, bankAcc.Id)
	if err != nil {
		return nil, err
	}
	committedMatchedLines, err := loadCommittedMatchedJournalLineRecordIDs(txApp, company.Id, bankAcc.Id, impRec.Id)
	if err != nil {
		return nil, err
	}

	return &readyImportCommitContext{
		company:                  company,
		importRec:                impRec,
		importPublicID:           importPublicID,
		accountRec:               bankAcc,
		accountPublicID:          accountPubID,
		accountCurrency:          accountCurrency,
		isForeign:                isForeign,
		statementEndDate:         endDate,
		hasStatementEndBalance:   hasEndBal,
		statementEndBalanceCents: endBal,
		lines:                    lines,
		linesByPublicID:          linesByPub,
		committedFingerprints:    committedFingerprints,
		inProgressMarked:         inProgressMarked,
		committedMatchedLines:    committedMatchedLines,
	}, nil
}

func loadImportLinesInTx(app core.App, companyID, importRecordID string) ([]*core.Record, error) {
	lineRecs, err := app.FindRecordsByFilter(
		CollectionBankStatementLines,
		"company = {:company} && bank_statement_import = {:imp}",
		"line_order,public_id",
		0,
		0,
		dbx.Params{"company": companyID, "imp": importRecordID},
	)
	if err != nil {
		return nil, fmt.Errorf("load bank statement lines: %w", err)
	}
	return lineRecs, nil
}

type confirmedMatchPairAudit struct {
	StatementLineID int64 `json:"statement_line_id"`
	JournalLineID   int64 `json:"journal_line_id"`
}

// applyConfirmMatchesInTx validates and persists every selection atomically
// inside the active transaction, enforcing one-to-one contention against both
// untouched matched lines on this import and other selections in the batch.
func applyConfirmMatchesInTx(
	txApp core.App,
	sc *readyImportCommitContext,
	selections []BankStatementMatchSelection,
) ([]int64, []confirmedMatchPairAudit, error) {
	selectedSet := make(map[int64]struct{}, len(selections))
	for _, sel := range selections {
		selectedSet[sel.StatementLineID] = struct{}{}
	}

	// Track journal lines held by untouched already-matched lines on this import
	// so new selections cannot collide with them, while still permitting atomic
	// swaps between lines within the same selections batch.
	claimedJournalLines := make(map[string]int64, len(sc.lines))
	activeFingerprintOwners := make(map[string]int64, len(sc.lines))

	// Determine canonical first-occurrence fingerprint ownership in (txn_date ASC,
	// public_id ASC) order across non-duplicate, non-ignored lines so duplicate
	// active lines within the same import cannot be confirmed.
	ordered := slices.Clone(sc.lines)
	sort.Slice(ordered, func(i, j int) bool {
		if ordered[i].txnDate != ordered[j].txnDate {
			return ordered[i].txnDate < ordered[j].txnDate
		}
		return ordered[i].publicID < ordered[j].publicID
	})
	for _, lw := range ordered {
		st := strings.TrimSpace(lw.rec.GetString("match_status"))
		if st != StatementLineMatchStatusDuplicate && st != StatementLineMatchStatusIgnored && lw.fingerprint != "" {
			if _, exists := activeFingerprintOwners[lw.fingerprint]; !exists {
				activeFingerprintOwners[lw.fingerprint] = lw.publicID
			}
		}
		if _, inBatch := selectedSet[lw.publicID]; inBatch {
			continue
		}
		if st == StatementLineMatchStatusMatched {
			if jlID := strings.TrimSpace(lw.rec.GetString("matched_journal_line")); jlID != "" {
				claimedJournalLines[jlID] = lw.publicID
			}
		}
	}

	type resolvedConfirm struct {
		lw   *commitLineWork
		cand validatedJournalLineCandidate
	}
	planned := make([]resolvedConfirm, 0, len(selections))

	for _, sel := range selections {
		lw, ok := sc.linesByPublicID[sel.StatementLineID]
		if !ok {
			return nil, nil, fmt.Errorf("%w: statement line %d not found on import %d", ErrBankStatementLineNotFound, sel.StatementLineID, sc.importPublicID)
		}
		if strings.TrimSpace(lw.rec.GetString("created_journal_entry")) != "" {
			return nil, nil, fmt.Errorf("%w: statement line %d is already linked to a created journal entry", ErrBankStatementImportConflict, lw.publicID)
		}

		status := strings.TrimSpace(lw.rec.GetString("match_status"))
		switch status {
		case StatementLineMatchStatusSuggested, StatementLineMatchStatusUnmatched, StatementLineMatchStatusMatched:
			// Eligible for existing-line confirmation.
		case StatementLineMatchStatusDuplicate, StatementLineMatchStatusIgnored, StatementLineMatchStatusCreated:
			return nil, nil, fmt.Errorf("%w: statement line %d in status %q cannot be confirmed as an existing journal-line match", ErrBankStatementImportConflict, lw.publicID, status)
		default:
			return nil, nil, fmt.Errorf("%w: statement line %d has unsupported status %q", ErrInvalidBankStatementImport, lw.publicID, status)
		}

		// Duplicate fingerprint protection across committed imports and within import.
		if lw.fingerprint != "" {
			if _, dup := sc.committedFingerprints[lw.fingerprint]; dup {
				return nil, nil, fmt.Errorf("%w: statement line %d duplicates an already committed statement line", ErrBankStatementImportConflict, lw.publicID)
			}
			if ownerID, ok := activeFingerprintOwners[lw.fingerprint]; ok && ownerID != lw.publicID {
				return nil, nil, fmt.Errorf("%w: statement line %d duplicates statement line %d within the same import", ErrBankStatementImportConflict, lw.publicID, ownerID)
			}
		}

		var (
			cand    validatedJournalLineCandidate
			candErr error
		)
		if sel.JournalLineID != nil {
			cand, candErr = validateCandidateJournalLineByPublicIDInTx(txApp, sc, *sel.JournalLineID, lw.publicID, lw.amount)
		} else {
			existingJLRecID := strings.TrimSpace(lw.rec.GetString("matched_journal_line"))
			if existingJLRecID == "" {
				return nil, nil, fmt.Errorf("%w: statement line %d has no suggested journal line to confirm", ErrInvalidBankStatementImport, lw.publicID)
			}
			cand, candErr = validateCandidateJournalLineByRecordIDInTx(txApp, sc, existingJLRecID, lw.publicID, lw.amount)
		}
		if candErr != nil {
			return nil, nil, candErr
		}

		if prevStmtLineID, dup := claimedJournalLines[cand.RecordID]; dup {
			return nil, nil, fmt.Errorf("%w: journal line %d is already matched to statement line %d", ErrBankStatementImportConflict, cand.PublicID, prevStmtLineID)
		}
		claimedJournalLines[cand.RecordID] = lw.publicID

		planned = append(planned, resolvedConfirm{lw: lw, cand: cand})
	}

	confirmedLineIDs := make([]int64, 0, len(planned))
	confirmedPairs := make([]confirmedMatchPairAudit, 0, len(planned))

	for _, item := range planned {
		lr := item.lw.rec
		prevStatus := strings.TrimSpace(lr.GetString("match_status"))
		prevMatchedJL := strings.TrimSpace(lr.GetString("matched_journal_line"))

		lr.Set("match_status", StatementLineMatchStatusMatched)
		lr.Set("matched_journal_line", item.cand.RecordID)
		if prevStatus != StatementLineMatchStatusMatched || prevMatchedJL != item.cand.RecordID {
			lr.Set("has_match_confidence", true)
			lr.Set("match_confidence", BankStatementMatchConfidenceExact)
			lr.Set("match_reason", bankStatementReasonConfirmedMatch)
		}
		// Clear any stale category/bill suggestions once confirmed as an existing
		// ledger match (consistent with persistBankStatementMatchPlanInTx).
		lr.Set("suggested_account", "")
		lr.Set("suggested_contact", "")
		lr.Set("suggested_bill", "")
		lr.Set("suggested_bill_allocations", nil)
		lr.Set("suggested_tax_code", "")
		lr.Set("suggested_secondary_tax_code", "")
		lr.Set("suggestion_source", "")

		if err := txApp.Save(lr); err != nil {
			return nil, nil, fmt.Errorf("save confirmed statement line %d: %w", item.lw.publicID, err)
		}
		confirmedLineIDs = append(confirmedLineIDs, item.lw.publicID)
		confirmedPairs = append(confirmedPairs, confirmedMatchPairAudit{
			StatementLineID: item.lw.publicID,
			JournalLineID:   item.cand.PublicID,
		})
	}

	return confirmedLineIDs, confirmedPairs, nil
}

type journalLineValidationRow struct {
	RecordID           string `db:"id"`
	PublicID           int64  `db:"public_id"`
	Account            string `db:"account"`
	JournalEntryRecID  string `db:"journal_entry"`
	LineIsPosted       bool   `db:"line_is_posted"`
	ClearedAt          string `db:"cleared_at"`
	BankReconciliation string `db:"bank_reconciliation"`
	EntryDate          string `db:"entry_date"`
	DebitCents         int64  `db:"debit_cents"`
	CreditCents        int64  `db:"credit_cents"`
	CurrencyCode       string `db:"currency_code"`
	ForeignDebitCents  int64  `db:"foreign_debit_cents"`
	ForeignCreditCents int64  `db:"foreign_credit_cents"`
	EntryIsPosted      bool   `db:"entry_is_posted"`
	VoidedAt           string `db:"voided_at"`
	StatementFigure    int    `db:"statement_figure"`
	VoidOrigEntryRecID string `db:"void_orig_entry_id"`
}

func validateCandidateJournalLineByPublicIDInTx(
	txApp core.App,
	sc *readyImportCommitContext,
	journalLinePublicID int64,
	stmtLinePublicID int64,
	expectedAmount Cents,
) (validatedJournalLineCandidate, error) {
	return validateCandidateJournalLineQueryInTx(
		txApp,
		sc,
		"jl.public_id = {:lookup}",
		journalLinePublicID,
		fmt.Sprintf("%d", journalLinePublicID),
		stmtLinePublicID,
		expectedAmount,
	)
}

func validateCandidateJournalLineByRecordIDInTx(
	txApp core.App,
	sc *readyImportCommitContext,
	journalLineRecordID string,
	stmtLinePublicID int64,
	expectedAmount Cents,
) (validatedJournalLineCandidate, error) {
	return validateCandidateJournalLineQueryInTx(
		txApp,
		sc,
		"jl.id = {:lookup}",
		journalLineRecordID,
		journalLineRecordID,
		stmtLinePublicID,
		expectedAmount,
	)
}

func validateCandidateJournalLineQueryInTx(
	txApp core.App,
	sc *readyImportCommitContext,
	lookupClause string,
	lookupVal any,
	lookupLabel string,
	stmtLinePublicID int64,
	expectedAmount Cents,
) (validatedJournalLineCandidate, error) {
	statementFigureExpr := "0"
	if sc.isForeign {
		statementFigureExpr = `
			CASE WHEN (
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
			) THEN 1 ELSE 0 END`
	}

	var row journalLineValidationRow
	query := `
		SELECT jl.id,
		       jl.public_id,
		       jl.account,
		       jl.journal_entry,
		       jl.is_posted AS line_is_posted,
		       jl.cleared_at,
		       jl.bank_reconciliation,
		       CASE WHEN jl.entry_date != '' THEN jl.entry_date ELSE je.entry_date END AS entry_date,
		       jl.debit_cents,
		       jl.credit_cents,
		       jl.currency_code,
		       jl.foreign_debit_cents,
		       jl.foreign_credit_cents,
		       je.is_posted AS entry_is_posted,
		       je.voided_at,
		       ` + statementFigureExpr + ` AS statement_figure,
		       COALESCE((
		           SELECT v.id
		           FROM ` + CollectionJournalEntries + ` AS v
		           WHERE v.company = jl.company
		             AND v.reversed_by_entry = jl.journal_entry
		             AND v.voided_at != ''
		           LIMIT 1
		       ), '') AS void_orig_entry_id
		FROM ` + CollectionJournalLines + ` AS jl
		INNER JOIN ` + CollectionJournalEntries + ` AS je
		        ON je.id = jl.journal_entry
		       AND je.company = jl.company
		WHERE jl.company = {:company}
		  AND ` + lookupClause + `
		LIMIT 1
	`
	if err := txApp.DB().NewQuery(query).Bind(dbx.Params{
		"company": sc.company.Id,
		"lookup":  lookupVal,
	}).One(&row); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return validatedJournalLineCandidate{}, fmt.Errorf("%w: journal line %s not found in company", ErrInvalidBankStatementImport, lookupLabel)
		}
		return validatedJournalLineCandidate{}, fmt.Errorf("validate candidate journal line %s: %w", lookupLabel, err)
	}

	if row.Account != sc.accountRec.Id {
		return validatedJournalLineCandidate{}, fmt.Errorf("%w: journal line %d does not belong to statement bank account %d", ErrInvalidBankStatementImport, row.PublicID, sc.accountPublicID)
	}
	if !row.LineIsPosted || !row.EntryIsPosted {
		return validatedJournalLineCandidate{}, fmt.Errorf("%w: journal line %d is not posted", ErrInvalidBankStatementImport, row.PublicID)
	}
	if strings.TrimSpace(row.VoidedAt) != "" {
		return validatedJournalLineCandidate{}, fmt.Errorf("%w: journal line %d belongs to a voided journal entry", ErrBankStatementImportConflict, row.PublicID)
	}
	if row.VoidOrigEntryRecID != "" {
		settled, err := isVoidPairSettledOnAccount(txApp, sc.company.Id, sc.accountRec.Id, row.VoidOrigEntryRecID, row.JournalEntryRecID, sc.inProgressMarked)
		if err != nil {
			return validatedJournalLineCandidate{}, err
		}
		if !settled {
			return validatedJournalLineCandidate{}, fmt.Errorf("%w: journal line %d belongs to an unsettled void reversal", ErrBankStatementImportConflict, row.PublicID)
		}
	}

	entryDate, dateErr := ParseDateOnly(strings.TrimSpace(row.EntryDate))
	if dateErr != nil {
		return validatedJournalLineCandidate{}, fmt.Errorf("%w: journal line %d has invalid entry_date %q", ErrInvalidBankStatementImport, row.PublicID, row.EntryDate)
	}

	if strings.TrimSpace(row.BankReconciliation) != "" {
		return validatedJournalLineCandidate{}, fmt.Errorf("%w: journal line %d is already reconciled", ErrBankStatementImportConflict, row.PublicID)
	}
	if strings.TrimSpace(row.ClearedAt) != "" {
		return validatedJournalLineCandidate{}, fmt.Errorf("%w: journal line %d is already cleared", ErrBankStatementImportConflict, row.PublicID)
	}
	if _, marked := sc.inProgressMarked[row.PublicID]; marked {
		return validatedJournalLineCandidate{}, fmt.Errorf("%w: journal line %d is already marked in an in-progress bank reconciliation", ErrBankStatementImportConflict, row.PublicID)
	}
	if _, committed := sc.committedMatchedLines[row.RecordID]; committed {
		return validatedJournalLineCandidate{}, fmt.Errorf("%w: journal line %d is already matched in another committed bank statement import", ErrBankStatementImportConflict, row.PublicID)
	}

	// Compute signed book-delta in the bank account's own currency, matching
	// AccountCurrencyAmounts / loadCandidateBookLines / computeReconciliationBalances.
	var signedRaw int64
	if !sc.isForeign {
		signedRaw = row.DebitCents - row.CreditCents
	} else {
		lineCurrency := strings.ToUpper(strings.TrimSpace(row.CurrencyCode))
		switch {
		case lineCurrency == sc.accountCurrency:
			signedRaw = row.ForeignDebitCents - row.ForeignCreditCents
		case lineCurrency == "" && row.StatementFigure == 1:
			signedRaw = row.DebitCents - row.CreditCents
		default:
			return validatedJournalLineCandidate{}, fmt.Errorf("%w: journal line %d currency %q is incompatible with %s bank account", ErrInvalidBankStatementImport, row.PublicID, lineCurrency, sc.accountCurrency)
		}
		if signedRaw == 0 {
			return validatedJournalLineCandidate{}, fmt.Errorf("%w: journal line %d has zero amount in account currency %s", ErrInvalidBankStatementImport, row.PublicID, sc.accountCurrency)
		}
	}

	signed, err := NewCents(signedRaw)
	if err != nil {
		return validatedJournalLineCandidate{}, err
	}
	if signed != expectedAmount {
		return validatedJournalLineCandidate{}, fmt.Errorf("%w: journal line %d amount %d does not match statement line %d amount %d", ErrInvalidBankStatementImport, row.PublicID, signed, stmtLinePublicID, expectedAmount)
	}

	return validatedJournalLineCandidate{
		RecordID:    row.RecordID,
		PublicID:    row.PublicID,
		EntryDate:   entryDate,
		SignedCents: signed,
	}, nil
}

// statementLineHasUnconfirmedSuggestion mirrors Laravel
// BankStatementLine::hasUnconfirmedSuggestion() and scopeUnconfirmedSuggestions():
// an unmatched line carrying a pre-filled category, bill, or bill allocation
// set that the user has not confirmed.
func statementLineHasUnconfirmedSuggestion(lr *core.Record) bool {
	if strings.TrimSpace(lr.GetString("match_status")) != StatementLineMatchStatusUnmatched {
		return false
	}
	if strings.TrimSpace(lr.GetString("suggested_account")) != "" {
		return true
	}
	if strings.TrimSpace(lr.GetString("suggested_bill")) != "" {
		return true
	}
	return len(decodeBillAllocations(lr.GetString("suggested_bill_allocations"))) > 0
}

func countLinesWithStatus(lines []*commitLineWork, status string) int {
	n := 0
	for _, lw := range lines {
		if strings.TrimSpace(lw.rec.GetString("match_status")) == status {
			n++
		}
	}
	return n
}

func findInProgressReconciliationRecord(app core.App, companyID, accountRecordID string) (*core.Record, error) {
	rec, err := app.FindFirstRecordByFilter(
		CollectionBankReconciliations,
		"company = {:company} && account = {:account} && status = {:status}",
		dbx.Params{
			"company": companyID,
			"account": accountRecordID,
			"status":  BankReconciliationStatusInProgress,
		},
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("lookup in-progress bank reconciliation: %w", err)
	}
	return rec, nil
}

func latestCompletedReconciliationStatementDate(app core.App, companyID, accountRecordID string) (DateOnly, error) {
	var raw string
	err := app.DB().NewQuery(`
		SELECT statement_date
		FROM ` + CollectionBankReconciliations + `
		WHERE company = {:company}
		  AND account = {:account}
		  AND status = {:status}
		ORDER BY statement_date DESC, completed_at DESC, public_id DESC
		LIMIT 1
	`).Bind(dbx.Params{
		"company": companyID,
		"account": accountRecordID,
		"status":  BankReconciliationStatusCompleted,
	}).Row(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("lookup latest completed reconciliation statement_date: %w", err)
	}
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	return ParseDateOnly(raw)
}

func replayBankStatementCommitInTx(
	txApp core.App,
	company *core.Record,
	receipt bankStatementCommitReceipt,
) (BankStatementCommitResult, error) {
	impRec, err := findBankStatementImportByPublicID(txApp, company.Id, receipt.ImportPublicID)
	if err != nil {
		return BankStatementCommitResult{}, err
	}
	impRes, err := buildBankStatementImportResult(txApp, company.Id, impRec)
	if err != nil {
		return BankStatementCommitResult{}, err
	}

	recRes := receipt.ReconciliationSnapshot
	if receipt.ReconciliationPublicID > 0 {
		liveRec, recErr := findBankReconciliationByPublicID(txApp, company.Id, receipt.ReconciliationPublicID)
		if recErr == nil {
			built, buildErr := buildBankReconciliationResult(txApp, company, liveRec)
			if buildErr != nil {
				return BankStatementCommitResult{}, buildErr
			}
			recRes = built
		} else if !errors.Is(recErr, ErrBankReconciliationNotFound) {
			return BankStatementCommitResult{}, recErr
		}
	}

	return BankStatementCommitResult{
		Import:                     impRes,
		Reconciliation:             recRes,
		ReconciliationReused:       receipt.ReconciliationReused,
		ConfirmedLineIDs:           nonNilInt64Slice(receipt.ConfirmedLineIDs),
		MarkedJournalLineIDs:       nonNilInt64Slice(receipt.MarkedJournalLineIDs),
		MatchedCount:               receipt.MatchedCount,
		CreatedCount:               receipt.CreatedCount,
		DuplicateCount:             receipt.DuplicateCount,
		IgnoredCount:               receipt.IgnoredCount,
		PreservedUnmatchedCount:    receipt.PreservedUnmatchedCount,
		PreservedSuggestedCount:    receipt.PreservedSuggestedCount,
		PreservedForReviewCount:    receipt.PreservedForReviewCount,
		UnconfirmedSuggestionCount: receipt.UnconfirmedSuggestionCount,
		Replayed:                   true,
	}, nil
}
