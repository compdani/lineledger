package payroll

import (
	"fmt"
	"time"
)

// NextPeriodEnd returns the period-end date immediately following periodEnd,
// matching App\Enums\PayFrequency::nextPeriodEnd(). Semi-monthly periods run
// 1st–15th and 16th–end of month; monthly periods run the full calendar month.
// The arithmetic intentionally keeps Laravel/Carbon's overflow behaviour, e.g.
// adding a month to 31 January lands on 3 March before the day is set to 15.
func NextPeriodEnd(frequency, periodEnd string) (string, error) {
	date, err := parseScheduleDate(periodEnd)
	if err != nil {
		return "", err
	}

	switch frequency {
	case "weekly":
		return date.AddDate(0, 0, 7).Format(time.DateOnly), nil
	case "biweekly":
		return date.AddDate(0, 0, 14).Format(time.DateOnly), nil
	case "semi_monthly":
		if date.Day() <= 15 {
			return lastDayOfMonth(date.Year(), date.Month()).Format(time.DateOnly), nil
		}
		// Carbon: $date->addMonth()->setDay(15). AddDate normalizes an
		// overflowing day exactly like PHP's DateTime::modify("+1 month").
		next := date.AddDate(0, 1, 0)
		return time.Date(next.Year(), next.Month(), 15, 0, 0, 0, 0, time.UTC).Format(time.DateOnly), nil
	case "monthly":
		return lastDayOfMonth(date.Year(), date.Month()+1).Format(time.DateOnly), nil
	default:
		return "", fmt.Errorf("unsupported pay frequency %q", frequency)
	}
}

// PeriodStartFor returns the first date of the period ending on periodEnd,
// matching App\Enums\PayFrequency::periodStartFor().
func PeriodStartFor(frequency, periodEnd string) (string, error) {
	date, err := parseScheduleDate(periodEnd)
	if err != nil {
		return "", err
	}

	switch frequency {
	case "weekly":
		return date.AddDate(0, 0, -6).Format(time.DateOnly), nil
	case "biweekly":
		return date.AddDate(0, 0, -13).Format(time.DateOnly), nil
	case "semi_monthly":
		if date.Day() <= 15 {
			return time.Date(date.Year(), date.Month(), 1, 0, 0, 0, 0, time.UTC).Format(time.DateOnly), nil
		}
		return time.Date(date.Year(), date.Month(), 16, 0, 0, 0, 0, time.UTC).Format(time.DateOnly), nil
	case "monthly":
		return time.Date(date.Year(), date.Month(), 1, 0, 0, 0, 0, time.UTC).Format(time.DateOnly), nil
	default:
		return "", fmt.Errorf("unsupported pay frequency %q", frequency)
	}
}

// NextOpenPeriod mirrors the pay-run form's computePeriod(): the next period is
// the one after the last non-void run on a schedule, or the first period from
// the schedule's anchor whose end is on or after today. Pay date is the period
// end plus the schedule's offset days.
func NextOpenPeriod(frequency, anchorPeriodEnd, lastRunPeriodEnd, today string, defaultPayOffsetDays int) (periodStart, periodEnd, payDate string, err error) {
	if defaultPayOffsetDays < 0 || defaultPayOffsetDays > 60 {
		return "", "", "", fmt.Errorf("default pay offset days must be between 0 and 60")
	}
	todayDate, err := parseScheduleDate(today)
	if err != nil {
		return "", "", "", err
	}

	periodEnd = lastRunPeriodEnd
	if periodEnd == "" {
		periodEnd = anchorPeriodEnd
		if _, err := parseScheduleDate(periodEnd); err != nil {
			return "", "", "", err
		}
		endDate, _ := parseScheduleDate(periodEnd)
		// Roll a stale anchor forward to the first period ending on/after today.
		for guard := 0; endDate.Before(todayDate) && guard < 600; guard++ {
			periodEnd, err = NextPeriodEnd(frequency, periodEnd)
			if err != nil {
				return "", "", "", err
			}
			endDate, _ = parseScheduleDate(periodEnd)
		}
		return finishOpenPeriod(frequency, periodEnd, defaultPayOffsetDays)
	}

	periodEnd, err = NextPeriodEnd(frequency, periodEnd)
	if err != nil {
		return "", "", "", err
	}
	return finishOpenPeriod(frequency, periodEnd, defaultPayOffsetDays)
}

func finishOpenPeriod(frequency, periodEnd string, offset int) (string, string, string, error) {
	periodStart, err := PeriodStartFor(frequency, periodEnd)
	if err != nil {
		return "", "", "", err
	}
	endDate, err := parseScheduleDate(periodEnd)
	if err != nil {
		return "", "", "", err
	}
	payDate := endDate.AddDate(0, 0, offset).Format(time.DateOnly)
	return periodStart, periodEnd, payDate, nil
}

func parseScheduleDate(value string) (time.Time, error) {
	date, err := time.Parse(time.DateOnly, value)
	if err != nil || date.Year() == 0 || date.Format(time.DateOnly) != value {
		return time.Time{}, fmt.Errorf("expected a calendar date in YYYY-MM-DD format")
	}
	return date, nil
}

func lastDayOfMonth(year int, month time.Month) time.Time {
	// time.Date normalizes month 13 to January of the following year.
	return time.Date(year, month+1, 0, 0, 0, 0, 0, time.UTC)
}
