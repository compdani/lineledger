package ledger

import (
	"errors"
	"time"
)

var ErrInvalidDate = errors.New("expected a calendar date in YYYY-MM-DD format")

// DateOnly is a bookkeeping date without a time or timezone.
type DateOnly string

func ParseDateOnly(value string) (DateOnly, error) {
	parsed, err := time.Parse(time.DateOnly, value)
	if err != nil || parsed.Year() == 0 || parsed.Format(time.DateOnly) != value {
		return "", ErrInvalidDate
	}
	return DateOnly(value), nil
}
