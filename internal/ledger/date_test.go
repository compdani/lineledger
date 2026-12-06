package ledger

import (
	"errors"
	"testing"
)

func TestParseDateOnly(t *testing.T) {
	for _, input := range []string{"2024-02-29", "2026-12-31"} {
		got, err := ParseDateOnly(input)
		if err != nil || string(got) != input {
			t.Errorf("ParseDateOnly(%q) = %q, %v", input, got, err)
		}
	}
	for _, input := range []string{"", "0000-01-01", "2025-02-29", "2026-04-31", "2026-01-3", "2026-01-03T00:00:00Z"} {
		got, err := ParseDateOnly(input)
		if got != "" || !errors.Is(err, ErrInvalidDate) {
			t.Errorf("ParseDateOnly(%q) = %q, %v, want ErrInvalidDate", input, got, err)
		}
	}
}
