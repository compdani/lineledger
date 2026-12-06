package ledger

import (
	"database/sql"
	"errors"
	"fmt"
	"math"
	"strings"
	"unicode/utf8"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
)

// Well-known sequence scopes in ll_sequences.
const (
	SequenceScopePublicAccounts       = "public:accounts"
	SequenceScopePublicJournalEntries = "public:journal_entries"
	SequenceScopePublicJournalLines   = "public:journal_lines"

	maxSequenceScopeRunes = 120
)

// JournalNumberScope returns the per-company sequence scope for sequential
// manual journal entry numbers (JE-000001, JE-000002, ...).
func JournalNumberScope(companyID string) string {
	return "journal:" + strings.TrimSpace(companyID)
}

var errRetryableTxRace = errors.New("retryable concurrent transaction race")

// NextSequence atomically allocates and persists the next positive integer
// value for scope inside txApp's active database transaction.
//
// Because all reads and writes run strictly through txApp, rolling back the
// enclosing transaction rolls back the sequence increment as well. This helper
// is shared by journal entries, journal lines, per-company entry numbers, and
// future resources such as accounts.
func NextSequence(txApp core.App, scope string) (int64, error) {
	if txApp == nil {
		return 0, fmt.Errorf("%w: transaction app is required", ErrInvalidCommand)
	}
	scope = strings.TrimSpace(scope)
	if scope == "" || utf8.RuneCountInString(scope) > maxSequenceScopeRunes {
		return 0, fmt.Errorf("%w: invalid sequence scope %q", ErrInvalidCommand, scope)
	}

	rec, err := txApp.FindFirstRecordByFilter(
		CollectionSequences,
		"scope = {:scope}",
		dbx.Params{"scope": scope},
	)
	if err != nil {
		if !errors.Is(err, sql.ErrNoRows) {
			return 0, fmt.Errorf("lookup sequence %q: %w", scope, err)
		}

		col, colErr := txApp.FindCollectionByNameOrId(CollectionSequences)
		if colErr != nil {
			return 0, fmt.Errorf("load %s collection: %w", CollectionSequences, colErr)
		}
		newRec := core.NewRecord(col)
		newRec.Set("scope", scope)
		newRec.Set("value", int64(1))
		if saveErr := txApp.Save(newRec); saveErr != nil {
			if isUniqueConstraintError(saveErr) {
				return 0, fmt.Errorf("%w: sequence %q init race: %w", errRetryableTxRace, scope, saveErr)
			}
			return 0, fmt.Errorf("create sequence %q: %w", scope, saveErr)
		}
		return 1, nil
	}

	current, err := int64FromRecord(rec, "value")
	if err != nil {
		return 0, fmt.Errorf("read sequence %q value: %w", scope, err)
	}
	if current < 0 || current >= MaxSafeCents {
		return 0, fmt.Errorf("sequence %q exhausted: %w", scope, ErrAmountRange)
	}

	next := current + 1
	rec.Set("value", next)
	if err := txApp.Save(rec); err != nil {
		return 0, fmt.Errorf("advance sequence %q: %w", scope, err)
	}
	return next, nil
}

// NextSequenceAtLeast allocates the next value for scope, never returning a
// value lower than minimum+1. It seeds a missing scope at minimum so a document
// series that predates the allocator (or continues a custom number format)
// keeps climbing from the highest number already in use.
func NextSequenceAtLeast(txApp core.App, scope string, minimum int64) (int64, error) {
	if minimum < 0 {
		minimum = 0
	}
	if txApp == nil {
		return 0, fmt.Errorf("%w: transaction app is required", ErrInvalidCommand)
	}
	scope = strings.TrimSpace(scope)
	if scope == "" || utf8.RuneCountInString(scope) > maxSequenceScopeRunes {
		return 0, fmt.Errorf("%w: invalid sequence scope %q", ErrInvalidCommand, scope)
	}

	rec, err := txApp.FindFirstRecordByFilter(
		CollectionSequences,
		"scope = {:scope}",
		dbx.Params{"scope": scope},
	)
	if errors.Is(err, sql.ErrNoRows) {
		col, colErr := txApp.FindCollectionByNameOrId(CollectionSequences)
		if colErr != nil {
			return 0, fmt.Errorf("load %s collection: %w", CollectionSequences, colErr)
		}
		value := max(minimum, 0) + 1
		newRec := core.NewRecord(col)
		newRec.Set("scope", scope)
		newRec.Set("value", value)
		if saveErr := txApp.Save(newRec); saveErr != nil {
			if isUniqueConstraintError(saveErr) {
				return 0, fmt.Errorf("%w: sequence %q init race: %w", errRetryableTxRace, scope, saveErr)
			}
			return 0, fmt.Errorf("create sequence %q: %w", scope, saveErr)
		}
		return value, nil
	}
	if err != nil {
		return 0, fmt.Errorf("lookup sequence %q: %w", scope, err)
	}

	current, err := int64FromRecord(rec, "value")
	if err != nil {
		return 0, fmt.Errorf("read sequence %q value: %w", scope, err)
	}
	if current < minimum {
		current = minimum
	}
	if current < 0 || current >= MaxSafeCents {
		return 0, fmt.Errorf("sequence %q exhausted: %w", scope, ErrAmountRange)
	}
	next := current + 1
	rec.Set("value", next)
	if err := txApp.Save(rec); err != nil {
		return 0, fmt.Errorf("advance sequence %q: %w", scope, err)
	}
	return next, nil
}

// PeekSequence returns the value NextSequence would allocate without advancing
// it. Staff forms use it to prefill the next document number; the save still
// allocates the authoritative value inside its transaction.
func PeekSequence(txApp core.App, scope string) (int64, error) {
	if txApp == nil {
		return 0, fmt.Errorf("%w: transaction app is required", ErrInvalidCommand)
	}
	scope = strings.TrimSpace(scope)
	if scope == "" || utf8.RuneCountInString(scope) > maxSequenceScopeRunes {
		return 0, fmt.Errorf("%w: invalid sequence scope %q", ErrInvalidCommand, scope)
	}
	rec, err := txApp.FindFirstRecordByFilter(CollectionSequences, "scope = {:scope}", dbx.Params{"scope": scope})
	if errors.Is(err, sql.ErrNoRows) {
		return 1, nil
	}
	if err != nil {
		return 0, fmt.Errorf("lookup sequence %q: %w", scope, err)
	}
	current, err := int64FromRecord(rec, "value")
	if err != nil {
		return 0, fmt.Errorf("read sequence %q value: %w", scope, err)
	}
	if current < 0 || current >= MaxSafeCents {
		return 0, fmt.Errorf("sequence %q exhausted: %w", scope, ErrAmountRange)
	}
	return current + 1, nil
}

// nextJournalEntryNo allocates the next available sequential JE-xxxxxx entry
// number for companyID inside txApp, stepping past any manually typed entry_no
// already present for that company (matching Laravel EntryNumberGenerator).
func nextJournalEntryNo(txApp core.App, companyID string) (string, error) {
	scope := JournalNumberScope(companyID)
	for {
		seq, err := NextSequence(txApp, scope)
		if err != nil {
			return "", err
		}
		candidate := fmt.Sprintf("JE-%06d", seq)
		if utf8.RuneCountInString(candidate) > maxEntryNoRunes {
			return "", fmt.Errorf("generated entry number exceeds length limit: %w", ErrAmountRange)
		}
		taken, err := isEntryNoTaken(txApp, companyID, candidate, "")
		if err != nil {
			return "", err
		}
		if !taken {
			return candidate, nil
		}
	}
}

func isEntryNoTaken(txApp core.App, companyID, entryNo, excludeRecordID string) (bool, error) {
	var exists int
	query := `
		SELECT 1
		FROM ` + CollectionJournalEntries + `
		WHERE company = {:company}
		  AND entry_no = {:entry_no}
	`
	params := dbx.Params{
		"company":  companyID,
		"entry_no": entryNo,
	}
	if excludeRecordID != "" {
		query += " AND id != {:exclude_id}"
		params["exclude_id"] = excludeRecordID
	}
	query += " LIMIT 1"

	err := txApp.DB().NewQuery(query).Bind(params).Row(&exists)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("check entry_no uniqueness: %w", err)
	}
	return exists > 0, nil
}

func int64FromRecord(rec *core.Record, field string) (int64, error) {
	v := rec.GetFloat(field)
	if math.IsNaN(v) || math.Trunc(v) != v {
		return 0, fmt.Errorf("field %s: %w", field, ErrInvalidAmount)
	}
	if math.Abs(v) > float64(MaxSafeCents) {
		return 0, fmt.Errorf("field %s: %w", field, ErrAmountRange)
	}
	return int64(v), nil
}

func isBusyError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "database is locked") ||
		strings.Contains(msg, "database table is locked") ||
		strings.Contains(msg, "sqlite_busy") ||
		strings.Contains(msg, "sqlite_locked")
}

func isUniqueConstraintError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "unique constraint failed") ||
		strings.Contains(msg, "validation_not_unique") ||
		strings.Contains(msg, "must be unique")
}
