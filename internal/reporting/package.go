package reporting

import (
	"net/url"
	"slices"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
)

// packagePresets are the presets a management package may carry. A package is
// built for a completed period or a to-date period, never one ending in the
// future, matching Laravel's ReportDatePresets::packageOptions.
var packagePresets = []string{
	"last_month", "last_fiscal_quarter", "last_fiscal_year", "last_fiscal_year_to_date",
	"this_month_to_date", "this_fiscal_quarter_to_date", "this_fiscal_year_to_date",
}

// PackagePreset normalizes a saved package preset. A package saved before the
// picker was trimmed may carry a full-period preset that ends in the future; it
// keeps working as its to-date twin. Unknown keys are returned unchanged and
// PackagePeriod falls back to last month, as Laravel does.
func PackagePreset(key string) string {
	switch key {
	case "this_month":
		return "this_month_to_date"
	case "this_fiscal_quarter":
		return "this_fiscal_quarter_to_date"
	case "this_fiscal_year":
		return "this_fiscal_year_to_date"
	default:
		return key
	}
}

// ValidPackagePreset reports whether a saved preset may be stored. The
// full-period legacy keys are accepted because PackagePreset normalizes them.
func ValidPackagePreset(key string) bool {
	normalized := PackagePreset(strings.TrimSpace(key))
	if slices.Contains(packagePresets, normalized) {
		return true
	}
	switch key {
	case "this_month", "this_fiscal_quarter", "this_fiscal_year":
		return true
	default:
		return false
	}
}

// PackagePeriod resolves a package preset against the company's calendar.
func PackagePeriod(company *core.Record, preset string, now time.Time) (Period, error) {
	preset = PackagePreset(strings.TrimSpace(preset))
	if !slices.Contains(packagePresets, preset) {
		preset = "last_month"
	}
	params, err := ParseParameters("reports.income-statement", url.Values{"range": {preset}}, company, now)
	return params.Period, err
}

// ComparisonLabel is Laravel's ComparisonPeriod::label value for the package
// cover. Unknown bases read as off.
func ComparisonLabel(basis string) string {
	switch basis {
	case "prior_period":
		return "Prior period"
	case "prior_year":
		return "Prior year"
	default:
		return ""
	}
}
