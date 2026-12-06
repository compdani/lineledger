package web

import "testing"

func TestBudgetDefaultFiscalYear(t *testing.T) {
	for _, tc := range []struct {
		today string
		start int
		want  int
	}{
		{"2026-02-15", 7, 2025},
		{"2026-07-01", 7, 2026},
		{"2026-11-29", 12, 2025},
		{"2026-12-01", 12, 2026},
		{"2026-01-01", 1, 2026},
		{"2026-01-01", 0, 2026},
	} {
		if got := budgetDefaultFiscalYear(tc.today, tc.start); got != tc.want {
			t.Fatalf("budgetDefaultFiscalYear(%q, %d) = %d, want %d", tc.today, tc.start, got, tc.want)
		}
	}
}
