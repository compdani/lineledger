package payroll_test

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/compdani/lineledger/internal/payroll"
)

type payrollDateGolden struct {
	NextPeriodEnd []struct {
		Frequency     string `json:"frequency"`
		PeriodEnd     string `json:"period_end"`
		NextPeriodEnd string `json:"next_period_end"`
	} `json:"next_period_end"`
	PeriodStart []struct {
		Frequency   string `json:"frequency"`
		PeriodEnd   string `json:"period_end"`
		PeriodStart string `json:"period_start"`
	} `json:"period_start"`
	NextOpenPeriod []struct {
		Frequency            string `json:"frequency"`
		AnchorPeriodEndDate  string `json:"anchor_period_end_date"`
		LastRunPeriodEnd     string `json:"last_run_period_end"`
		Today                string `json:"today"`
		DefaultPayOffsetDays int    `json:"default_pay_offset_days"`
		PeriodStart          string `json:"period_start"`
		PeriodEnd            string `json:"period_end"`
		PayDate              string `json:"pay_date"`
	} `json:"next_open_period"`
}

// TestPayFrequencyDatesMatchLaravelOracle compares the port's schedule
// arithmetic with values produced by Laravel's PayFrequency enum and the
// pay-run form's computePeriod() (migration/oracles/bin/payroll-dates.php).
func TestPayFrequencyDatesMatchLaravelOracle(t *testing.T) {
	content, err := os.ReadFile("../../migration/oracles/golden/payroll-time.json")
	if err != nil {
		t.Fatal(err)
	}
	var golden payrollDateGolden
	if err := json.Unmarshal(content, &golden); err != nil {
		t.Fatal(err)
	}
	if len(golden.NextPeriodEnd) == 0 || len(golden.PeriodStart) == 0 || len(golden.NextOpenPeriod) == 0 {
		t.Fatal("payroll date golden is empty")
	}
	for _, tc := range golden.NextPeriodEnd {
		got, err := payroll.NextPeriodEnd(tc.Frequency, tc.PeriodEnd)
		if err != nil || got != tc.NextPeriodEnd {
			t.Errorf("NextPeriodEnd(%s, %s) = %q, %v; want %q", tc.Frequency, tc.PeriodEnd, got, err, tc.NextPeriodEnd)
		}
	}
	for _, tc := range golden.PeriodStart {
		got, err := payroll.PeriodStartFor(tc.Frequency, tc.PeriodEnd)
		if err != nil || got != tc.PeriodStart {
			t.Errorf("PeriodStartFor(%s, %s) = %q, %v; want %q", tc.Frequency, tc.PeriodEnd, got, err, tc.PeriodStart)
		}
	}
	for _, tc := range golden.NextOpenPeriod {
		start, end, payDate, err := payroll.NextOpenPeriod(tc.Frequency, tc.AnchorPeriodEndDate,
			tc.LastRunPeriodEnd, tc.Today, tc.DefaultPayOffsetDays)
		if err != nil || start != tc.PeriodStart || end != tc.PeriodEnd || payDate != tc.PayDate {
			t.Errorf("NextOpenPeriod(%s, anchor %s, last %q, today %s, offset %d) = %q/%q/%q, %v; want %q/%q/%q",
				tc.Frequency, tc.AnchorPeriodEndDate, tc.LastRunPeriodEnd, tc.Today, tc.DefaultPayOffsetDays,
				start, end, payDate, err, tc.PeriodStart, tc.PeriodEnd, tc.PayDate)
		}
	}
}

func TestPayFrequencyDatesRejectUnknownFrequency(t *testing.T) {
	if _, err := payroll.NextPeriodEnd("quarterly", "2025-01-01"); err == nil {
		t.Fatal("expected an error")
	}
	if _, err := payroll.PeriodStartFor("quarterly", "2025-01-01"); err == nil {
		t.Fatal("expected an error")
	}
}
