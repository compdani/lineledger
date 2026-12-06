package ledger

import (
	"errors"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
)

// closedDateAllowed asks the request, if it is an interactive form that
// confirmed the override, whether it may write a date in the closed period.
// The answer is recorded in the audit chain of the same transaction.
func closedDateAllowed(company *core.Record, date DateOnly) (bool, error) {
	decide, ok := company.GetRaw(access.PeriodLockKey).(func(string) error)
	if !ok {
		return false, nil
	}
	err := decide(string(date))
	if errors.Is(err, access.ErrAccessDenied) {
		return false, nil
	}
	return err == nil, err
}
