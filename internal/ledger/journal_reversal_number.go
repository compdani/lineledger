package ledger

import (
	"fmt"
	"time"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
)

func nextReversalEntryNo(tx core.App, original *core.Record, at time.Time) (string, error) {
	const prefix = "REV-"
	name := []rune(original.GetString("entry_no"))
	timestamp := "-" + at.UTC().Format("20060102150405")
	for attempt := 1; attempt <= maxTxRetryAttempts; attempt++ {
		suffix := timestamp
		if attempt > 1 {
			suffix = fmt.Sprintf("%s-%d", timestamp, attempt)
		}
		limit := maxEntryNoRunes - len(prefix) - len(suffix)
		number := prefix + string(name[:min(len(name), limit)]) + suffix
		taken, err := isEntryNoTaken(tx, original.GetString("company"), number, "")
		if err != nil {
			return "", err
		}
		if !taken {
			return number, nil
		}
	}
	return "", fmt.Errorf("%w: could not allocate a reversal entry number", ErrJournalConflict)
}
