// Package insights ports Laravel's daily "Did you know?" insight pipeline:
// deterministic detectors, the anti-repeat selector, a template narrator, and
// the optional Anthropic narration layer. Only display-ready aggregate values
// are ever sent to a narrator; facts never carry contact names, memos, or raw
// transaction descriptions.
package insights

import (
	"fmt"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/ledger"
)

// Category mirrors App\Enums\InsightCategory.
type Category string

const (
	CategoryDeadline Category = "deadline"
	CategoryHygiene  Category = "hygiene"
	CategoryFact     Category = "fact"
)

func (c Category) AntiRepeatDays() int {
	switch c {
	case CategoryDeadline:
		return 4
	case CategoryHygiene:
		return 10
	case CategoryFact:
		return 21
	default:
		return 21
	}
}

func (c Category) Priority() int {
	switch c {
	case CategoryDeadline:
		return 3
	case CategoryHygiene:
		return 2
	case CategoryFact:
		return 1
	default:
		return 0
	}
}

func (c Category) Label() string {
	switch c {
	case CategoryDeadline:
		return "Deadline"
	case CategoryHygiene:
		return "Heads-up"
	case CategoryFact:
		return "Did you know"
	default:
		return string(c)
	}
}

// Candidate mirrors App\Services\Insights\InsightCandidate. Facts hold integer
// *_cents plus pre-formatted *_display strings; headline/body are the detector's
// deterministic template copy.
type Candidate struct {
	Key      string         `json:"key"`
	Category Category       `json:"category"`
	Score    int            `json:"score"`
	Facts    map[string]any `json:"facts"`
	Headline string         `json:"headline"`
	Body     string         `json:"body"`
	Urgent   bool           `json:"urgent,omitempty"`
}

// Narrated mirrors App\Services\Insights\NarratedInsight.
type Narrated struct {
	Key      string
	Headline string
	Body     string
	Source   string // "ai" | "template"
}

// Context mirrors NarrationContext.
type Context struct {
	Today          string           `json:"today"`
	Company        map[string]any   `json:"company"`
	RecentInsights []map[string]any `json:"recent_insights"`
}

// detector is one catalogue entry. key is stable because it is stored on
// daily_insights.type.
type detector interface {
	Key() string
	Category() Category
	Detect(app core.App, company *core.Record, today time.Time) ([]Candidate, error)
	CTA(company *core.Record) *CTA
}

// CTA is the history-row action button.
type CTA struct {
	Route string `json:"route"`
	Label string `json:"label"`
}

// detectors is the ordered catalogue, mirroring InsightDetectorRegistry.
func detectors() []detector {
	return []detector{
		overdueReceivables{},
		billsDueSoon{},
		unmatchedBankLines{},
		salesTaxSetAside{},
		recurringTemplatePaused{},
		staleDraftInvoices{},
		recordRevenueMonth{},
		revenuePaceFiscalYTD{},
		averageDaysToPaid{},
		receivablesConcentration{},
		expenseCategoryShift{},
		cashTrend{},
		sameMonthLastYear{},
		donationsYTD{},
		cashflowRunway{},
		cashflowShortfall{},
	}
}

func detectorByKey(key string) detector {
	for _, d := range detectors() {
		if d.Key() == key {
			return d
		}
	}
	return nil
}

// companyToday resolves the company-local calendar date for an instant,
// falling back to UTC when the stored timezone is unusable.
func companyToday(company *core.Record, now time.Time) time.Time {
	loc := time.UTC
	if zone := strings.TrimSpace(company.GetString("timezone")); zone != "" {
		if loaded, err := time.LoadLocation(zone); err == nil {
			loc = loaded
		}
	}
	local := now.In(loc)
	return time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, loc)
}

func companyTodayFromRecord(company *core.Record) time.Time {
	today := ledger.CompanyToday(company)
	parsed, err := time.Parse(time.DateOnly, string(today))
	if err != nil {
		return companyToday(company, time.Now())
	}
	return parsed
}

func companyFiscalYearStart(company *core.Record, today time.Time) time.Time {
	month := company.GetInt("fiscal_year_start_month")
	if month < 1 || month > 12 {
		month = 1
	}
	start := time.Date(today.Year(), time.Month(month), 1, 0, 0, 0, 0, today.Location())
	if today.Before(start) {
		start = start.AddDate(-1, 0, 0)
	}
	return start
}

func isNonProfit(company *core.Record) bool {
	switch company.GetString("organization_type") {
	case "non_profit", "charity", "club":
		return true
	default:
		return false
	}
}

func tracksMembership(company *core.Record) bool {
	return company.GetBool("features_membership")
}

func tracksFundraising(company *core.Record) bool {
	return company.GetBool("features_fundraising")
}

func homeCurrency(company *core.Record) string {
	code := strings.ToUpper(strings.TrimSpace(company.GetString("currency_code")))
	if code == "" {
		return "USD"
	}
	return code
}

func currencySymbol(company *core.Record) string {
	switch homeCurrency(company) {
	case "USD":
		return "$"
	case "CAD":
		return "$"
	case "GBP":
		return "£"
	case "EUR":
		return "€"
	case "AUD":
		return "$"
	case "NZD":
		return "$"
	default:
		return "$"
	}
}

func formatWhole(company *core.Record, cents int64) string {
	units := (abs64(cents) + 50) / 100
	sign := ""
	if cents < 0 {
		sign = "-"
	}
	return sign + currencySymbol(company) + formatThousands(units)
}

func formatThousands(value int64) string {
	raw := fmt.Sprintf("%d", value)
	var out strings.Builder
	for index, runeValue := range raw {
		if index > 0 && (len(raw)-index)%3 == 0 {
			out.WriteByte(',')
		}
		out.WriteRune(runeValue)
	}
	return out.String()
}

func formatDay(date time.Time) string {
	return date.Format("January 2")
}

func abs64(value int64) int64 {
	if value < 0 {
		return -value
	}
	return value
}

func plural(count int, one, many string) string {
	if count == 1 {
		return one
	}
	return many
}
