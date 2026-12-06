package reporting

import (
	"context"
	"fmt"
	"math"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/ledger"
)

type Period struct {
	Start string `json:"start,omitempty"`
	End   string `json:"end,omitempty"`
	AsOf  string `json:"as_of,omitempty"`
}

type Parameters struct {
	Period
	NegativeStyle          string       `json:"neg,omitempty"`
	NumberUnits            string       `json:"units,omitempty"`
	Prior                  *Period      `json:"prior,omitempty"`
	Preset                 string       `json:"preset,omitempty"`
	Compare                string       `json:"compare,omitempty"`
	Basis                  string       `json:"basis,omitempty"`
	Account                int64        `json:"account,omitempty"`
	Contact                int64        `json:"contact,omitempty"`
	Item                   int64        `json:"item,omitempty"`
	Class                  int64        `json:"class,omitempty"`
	Location               int64        `json:"location,omitempty"`
	Fund                   int64        `json:"fund,omitempty"`
	Rep                    int64        `json:"rep,omitempty"`
	AccountType            string       `json:"account_type,omitempty"`
	View                   string       `json:"view,omitempty"`
	OpenOnly               bool         `json:"open_only,omitempty"`
	Sort                   string       `json:"sort,omitempty"`
	Direction              string       `json:"dir,omitempty"`
	Agency                 int64        `json:"agency,omitempty"`
	Bucket                 string       `json:"bucket,omitempty"`
	Inactive               bool         `json:"inactive,omitempty"`
	Search                 string       `json:"q,omitempty"`
	Source                 string       `json:"source,omitempty"`
	Group                  string       `json:"group,omitempty"`
	Budget                 int64        `json:"budget,omitempty"`
	Metric                 string       `json:"metric,omitempty"`
	Kind                   string       `json:"kind,omitempty"`
	Year                   int          `json:"year,omitempty"`
	ShowAll                bool         `json:"show_all,omitempty"`
	ActiveOnly             bool         `json:"active_only,omitempty"`
	FloorCents             ledger.Cents `json:"floor_cents,omitempty"`
	DoubtfulDays           int          `json:"doubtful_days,omitempty"`
	Page                   int          `json:"page,omitempty"`
	PerPage                int          `json:"per_page,omitempty"`
	ExcludeDeletedAccounts bool         `json:"-"`
}

type CellType string

const (
	Text    CellType = "text"
	Date    CellType = "date"
	Cents   CellType = "cents"
	Integer CellType = "integer"
	Decimal CellType = "decimal"
	Boolean CellType = "boolean"
	List    CellType = "list"
)

type Column struct {
	Key   string   `json:"key"`
	Label string   `json:"label"`
	Type  CellType `json:"type"`
}

type Drill struct {
	Path  string     `json:"path"`
	Query url.Values `json:"query,omitempty"`
}

type Row struct {
	pdfStyle string
	Values   map[string]any   `json:"values"`
	Drills   map[string]Drill `json:"drills,omitempty"`
}

type Table struct {
	pdfGroup string
	Key      string         `json:"key"`
	Label    string         `json:"label,omitempty"`
	Columns  []Column       `json:"columns"`
	Rows     []Row          `json:"rows"`
	Totals   map[string]any `json:"totals,omitempty"`
}

type Result struct {
	generated  time.Time
	PrintMeta  []string   `json:"-"`
	Key        string     `json:"key"`
	Parameters Parameters `json:"parameters"`
	Currency   string     `json:"currency"`
	Tables     []Table    `json:"tables"`
}

type Builder func(context.Context, core.App, *access.AuthorizedTenant, Parameters) ([]Table, error)

type Engine struct {
	policy   *access.Access
	builders map[string]Builder
}

func NewEngine(policy *access.Access, builders map[string]Builder) *Engine {
	return &Engine{policy: policy, builders: builders}
}

func (engine *Engine) Available(key string) bool {
	return engine.builders[key] != nil
}

func (engine *Engine) Run(ctx context.Context, app core.App, actor *access.Principal, companyID, key string, query url.Values, now time.Time) (Result, error) {
	var result Result
	err := app.RunInTransaction(func(tx core.App) error {
		var err error
		result, err = engine.RunInTx(ctx, tx, actor, companyID, key, query, now, false)
		return err
	})
	return result, err
}

func (engine *Engine) RunInTx(ctx context.Context, tx core.App, actor *access.Principal, companyID, key string, query url.Values, now time.Time, allRows bool) (Result, error) {
	tenant, err := engine.Authorize(tx, actor, companyID, key)
	if err != nil {
		return Result{}, err
	}
	return engine.RunAuthorized(ctx, tx, tenant, key, query, now, allRows)
}

// RunAuthorized runs one report for a tenant the caller already authorized.
// The customer statement page lives under Customers, not Reports, so it
// authorizes its own section and then uses the same builder as the report.
func (engine *Engine) RunAuthorized(ctx context.Context, tx core.App, tenant *access.AuthorizedTenant, key string, query url.Values, now time.Time, allRows bool) (Result, error) {
	if !engine.Available(key) {
		return Result{}, fmt.Errorf("%w: unknown report", ledger.ErrInvalidCommand)
	}
	params, err := ParseParameters(key, query, tenant.Company, now)
	if err != nil {
		return Result{}, err
	}
	if allRows {
		params.Page, params.PerPage = 0, 0
	}
	tables, err := engine.builders[key](ctx, tx, tenant, params)
	if err != nil {
		return Result{}, err
	}
	switch key {
	case "reports.income-statement", "reports.statement-of-operations":
		tables, err = applyStatementSections(ctx, tx, tenant.Company.Id, "income-statement", tables)
	case "reports.balance-sheet", "reports.statement-of-financial-position":
		tables, err = applyStatementSections(ctx, tx, tenant.Company.Id, "balance-sheet", tables)
	case "reports.cash-flow":
		tables, err = applyStatementSections(ctx, tx, tenant.Company.Id, "cash-flow", tables)
	}
	if err != nil {
		return Result{}, err
	}
	generated := now.UTC()
	if zone, loadErr := time.LoadLocation(tenant.Company.GetString("timezone")); loadErr == nil {
		generated = now.In(zone)
	}
	return Result{Key: key, Parameters: params, Currency: tenant.Company.GetString("currency_code"), Tables: tables, generated: generated}, nil
}

func (engine *Engine) Prepare(tx core.App, actor *access.Principal, companyID, key string, query url.Values, now time.Time) (*access.AuthorizedTenant, Parameters, error) {
	tenant, err := engine.Authorize(tx, actor, companyID, key)
	if err != nil {
		return nil, Parameters{}, err
	}
	params, err := ParseParameters(key, query, tenant.Company, now)
	return tenant, params, err
}

func SectionFor(key string) auth.Section {
	if strings.HasPrefix(key, "payroll.reports.") {
		return auth.SectionPayroll
	}
	if key == "reports.inventory-movement" {
		return auth.SectionInventory
	}
	return auth.SectionReports
}

func (engine *Engine) Authorize(tx core.App, actor *access.Principal, companyID, key string) (*access.AuthorizedTenant, error) {
	if !engine.Available(key) {
		return nil, fmt.Errorf("%w: unknown report", ledger.ErrInvalidCommand)
	}
	tenant, err := engine.policy.AuthorizeInTx(tx, actor, companyID, access.CompanyAuthOptions{
		AllowedAudiences: []access.ActorKind{access.ActorStaff},
		AllSections:      []auth.Section{SectionFor(key)},
	})
	if err != nil {
		return nil, err
	}
	if !visibleReport(tenant, key, true) {
		return nil, access.ErrSectionForbidden
	}
	return tenant, nil
}

func ParseParameters(key string, query url.Values, company *core.Record, now time.Time) (Parameters, error) {
	allowed := reportParameters(key)
	location := time.UTC
	if loaded, err := time.LoadLocation(company.GetString("timezone")); err == nil {
		location = loaded
	}
	var err error
	local := now.In(location)
	today := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, time.UTC)
	fiscalMonth := company.GetInt("fiscal_year_start_month")
	if fiscalMonth < 1 || fiscalMonth > 12 {
		fiscalMonth = 1
	}
	get := func(name string) string { return strings.TrimSpace(query.Get(name)) }
	var p Parameters
	if usesStatementNumberFormat(key) {
		if style := get("neg"); style == "paren" || style == "red" {
			p.NegativeStyle = style
		}
		if units := get("units"); units == "whole" || units == "thousands" {
			p.NumberUnits = units
		}
	}
	if slices.Contains(allowed, "start") {
		p.Preset = get("range")
		if key == "reports.contact-statement" && (get("type") == "open-invoices" || get("type") == "activity") {
			p.Start, p.End, err = CustomerStatementPeriod(company, query, now, get("type") == "activity")
			if err != nil {
				return Parameters{}, err
			}
		} else {
			preset, startMonth := p.Preset, fiscalMonth
			if key == "reports.sales-tax" {
				preset, startMonth = "this_fiscal_quarter_to_date", 1
			}
			if key == "reports.contact-statement" {
				startMonth = 1
			}
			start := get("start")
			if key == "reports.audit-log" && start == "" {
				start = today.AddDate(0, 0, -30).Format(time.DateOnly)
			}
			from, to, err := rangeDates(preset, start, get("end"), today, startMonth)
			if err != nil {
				return Parameters{}, err
			}
			p.Start, p.End = from.Format(time.DateOnly), to.Format(time.DateOnly)
			// Laravel's membership and fundraising pages default to the company's
			// current calendar year rather than the fiscal year.
			switch key {
			case "reports.donations-by-donor", "reports.donations-by-fund", "reports.membership-revenue-by-level":
				if get("range") == "" && get("start") == "" && get("end") == "" {
					p.Start = time.Date(today.Year(), time.January, 1, 0, 0, 0, 0, time.UTC).Format(time.DateOnly)
					p.End = time.Date(today.Year(), time.December, 31, 0, 0, 0, 0, time.UTC).Format(time.DateOnly)
				}
			}
		}
	}

	if key == "payroll.reports.register" {
		from, to, err := rangeDates("this_month", get("from"), get("to"), today, fiscalMonth)
		if err != nil {
			return Parameters{}, err
		}
		p.Start, p.End = from.Format(time.DateOnly), to.Format(time.DateOnly)
	}
	var periodStart time.Time
	if slices.Contains(allowed, "as_of") {
		p.Preset = get("period")
		asOf := today
		switch {
		case get("as_of") != "":
			asOf, err = parseDate(get("as_of"))
		case p.Preset != "" && p.Preset != "custom":
			periodStart, asOf, err = rangeDates(p.Preset, "", "", today, fiscalMonth)
		}
		if err != nil {
			return Parameters{}, err
		}
		if p.Preset != "" && p.Preset != "custom" && p.Preset != "all" && periodStart.IsZero() {
			periodStart, _, err = rangeDates(p.Preset, "", "", today, fiscalMonth)
			if err != nil || periodStart.After(asOf) {
				return Parameters{}, ledger.ErrInvalidDate
			}
		}
		p.AsOf = asOf.Format(time.DateOnly)
	}
	if slices.Contains(allowed, "compare") {
		p.Compare = get("compare")
		if key == "reports.profit-insights" && (p.Compare == "" || p.Compare == "off") {
			p.Compare = "prior_period"
		}
		p.Prior, err = comparison(p.Period, p.Compare, p.Preset, periodStart)
		if err != nil {
			return Parameters{}, err
		}
	} else if get("compare") != "" && get("compare") != "off" {
		return Parameters{}, fmt.Errorf("%w: comparison is unavailable for this report", ledger.ErrInvalidCommand)
	}
	if slices.Contains(allowed, "basis") {
		p.Basis = get("basis")
		if p.Basis == "" {
			p.Basis = "accrual"
		}
		if p.Basis != "cash" && p.Basis != "accrual" {
			return Parameters{}, fmt.Errorf("%w: invalid reporting basis", ledger.ErrInvalidCommand)
		}
	}
	for _, filter := range []struct {
		name    string
		target  *int64
		enabled bool
	}{
		{"account", &p.Account, true},
		{"contact", &p.Contact, true},
		{"item", &p.Item, true},
		{"budget", &p.Budget, true},
		{"class", &p.Class, company.GetBool("features_classes")},
		{"location", &p.Location, company.GetBool("features_locations")},
		{"fund", &p.Fund, tracksFunds(company)},
	} {
		value := get(filter.name)
		if filter.name == "budget" && value == "" {
			value = get("budgetId")
		}
		if !filter.enabled || !slices.Contains(allowed, filter.name) || value == "" ||
			(filter.name == "account" && value == "all" && key == "reports.general-ledger") {
			continue
		}
		id, err := strconv.ParseInt(value, 10, 64)
		if err != nil || id < 1 {
			return Parameters{}, fmt.Errorf("%w: invalid %s", ledger.ErrInvalidCommand, filter.name)
		}
		*filter.target = id
	}
	if slices.Contains(allowed, "page") {
		page, err := positiveInt(get("page"), 1)
		if err != nil {
			return Parameters{}, err
		}
		p.Page, p.PerPage = page, 50
	}
	if slices.Contains(allowed, "per") {
		per, err := positiveInt(get("per"), 25)
		if err != nil || !slices.Contains([]int{25, 50, 100, 250}, per) {
			return Parameters{}, fmt.Errorf("%w: invalid page size", ledger.ErrInvalidCommand)
		}
		p.PerPage = per
	}
	if slices.Contains(allowed, "source") {
		p.Source = get("source")
	}
	if key == "reports.sales-by-rep-detail" {
		p.Rep, err = strconv.ParseInt(get("rep"), 10, 64)
		if err != nil || p.Rep <= 0 {
			return Parameters{}, ledger.ErrDocumentNotFound
		}
		p.View = get("view")
		switch p.View {
		case "", "documents":
			p.View = "documents"
			p.Compare, p.Prior = "", nil
		case "accounts":
		default:
			return Parameters{}, fmt.Errorf("%w: invalid report view", ledger.ErrInvalidCommand)
		}
	}
	switch key {
	case "reports.audit-log":
		p.View, p.Source = "accounting", get("action")
		if get("view") == "security" {
			p.View, p.Source = "security", get("event")
		}
		p.Search = get("q")
	case "reports.cash-flow-forecast":
		p.Kind = "week"
		if get("granularity") == "month" {
			p.Kind = "month"
		}
		p.FloorCents, _ = ledger.Cents(100).MultiplyDecimal(strings.ReplaceAll(get("floor"), ",", ""), ledger.RoundHalfAwayFromZero)
		p.DoubtfulDays = 90
		if days, err := strconv.ParseFloat(get("doubtfulDays"), 64); err == nil && !math.IsNaN(days) && !math.IsInf(days, 0) {
			p.DoubtfulDays = int(min(3650, max(0, days)))
		}
	case "reports.trial-balance":
		p.View = get("balance_type")
		switch get("type") {
		case "", "all":
		case "asset", "liability", "equity", "income", "expense":
			p.AccountType = get("type")
		case "fiscal", "cumulative":
			// Older bookmarks stored the balance calculation mode in type.
			if p.View == "" {
				p.View = get("type")
			}
		default:
			return Parameters{}, fmt.Errorf("%w: invalid account type", ledger.ErrInvalidCommand)
		}
		if p.View != "" && p.View != "fiscal" && p.View != "cumulative" {
			return Parameters{}, fmt.Errorf("%w: invalid balance type", ledger.ErrInvalidCommand)
		}
	case "reports.inventory-movement":
		p.Start, p.End = get("from"), get("through")
		if p.End == "" {
			p.End = "9999-12-31"
		}
	case "reports.form-1099":
		p.Year, err = positiveInt(get("year"), local.Year()-1)
		if err != nil || p.Year > 9999 {
			return Parameters{}, fmt.Errorf("%w: invalid reporting year", ledger.ErrInvalidDate)
		}
		p.ShowAll = get("all") == "1" || get("all") == "true"
	case "reports.budget-vs-actual-by-month":
		p.Metric = get("metric")
		switch p.Metric {
		case "":
			p.Metric = "variance"
		case "actual", "budget", "variance":
		default:
			return Parameters{}, fmt.Errorf("%w: invalid budget metric", ledger.ErrInvalidCommand)
		}
	case "reports.contact-statement":
		p.Kind = get("kind")
		p.View = get("type")
	case "reports.membership-roster":
		p.ActiveOnly = get("active") != "0" && get("active") != "false"
	case "reports.ar-aging", "reports.ap-aging":
		p.OpenOnly = get("open_only") == "" || get("open_only") == "1" || get("open_only") == "true"
		p.View = get("view")
		if p.View == "detail" {
			p.Sort, p.Direction = reportSort(get("sort"), get("dir"), "name", "asc", "doc_no", "name", "doc_date", "due_date", "days_overdue", "balance")
		} else {
			p.View = "summary"
			p.Sort, p.Direction = reportSort(get("sort"), get("dir"), "name", "asc", "name", "current", "b1_30", "b31_60", "b61_90", "b90_plus", "total")
		}
	case "reports.open-invoices":
		p.Sort, p.Direction = reportSort(get("sort"), get("dir"), "invoice_date", "desc", "invoice_no", "name", "invoice_date", "due_date", "total", "paid", "balance")
	case "reports.open-bills":
		p.Sort, p.Direction = reportSort(get("sort"), get("dir"), "bill_date", "desc", "bill_no", "name", "bill_date", "due_date", "total", "paid", "balance")
	case "reports.account-list":
		p.Inactive = get("inactive") == "true" || get("inactive") == "1"
		p.Sort, p.Direction = reportSort(get("sort"), get("dir"), "code", "asc", "code", "name", "type", "balance")
	case "reports.customer-contact-list", "reports.vendor-contact-list":
		p.Inactive = get("inactive") == "true" || get("inactive") == "1"
		p.Search = get("q")
		p.Sort, p.Direction = reportSort(get("sort"), get("dir"), "name", "asc", "name", "open_balance")
		if p.Sort == "open_balance" {
			p.Sort = "balance"
		}
	case "reports.unattributed-ar":
		p.Search = get("q")
	case "reports.sales-tax":
		p.Bucket = get("bucket")
		if get("agency") != "" {
			p.Agency, err = strconv.ParseInt(get("agency"), 10, 64)
			if err != nil || p.Agency < 1 {
				return Parameters{}, fmt.Errorf("%w: invalid tax agency", ledger.ErrInvalidCommand)
			}
		}
		if p.Bucket != "" && (p.Agency == 0 || (p.Bucket != "collected" && p.Bucket != "paid")) {
			return Parameters{}, fmt.Errorf("%w: invalid sales tax drill-through", ledger.ErrInvalidCommand)
		}
	}
	if slices.Contains(allowed, "group") {
		p.Group = get("group")
		switch p.Group {
		case "", "none", "account", "contact", "month", "source":
		default:
			return Parameters{}, fmt.Errorf("%w: invalid group", ledger.ErrInvalidCommand)
		}
	}
	return p, nil
}

func reportSort(field, direction, defaultField, defaultDirection string, fields ...string) (string, string) {
	if !slices.Contains(fields, field) {
		field = defaultField
	}
	if direction != "asc" && direction != "desc" {
		direction = defaultDirection
	}
	return field, direction
}

func positiveInt(value string, fallback int) (int, error) {
	if value == "" {
		return fallback, nil
	}
	n, err := strconv.ParseInt(value, 10, 32)
	if err != nil || n <= 0 {
		return 0, fmt.Errorf("%w: invalid positive integer", ledger.ErrInvalidCommand)
	}
	return int(n), nil
}

func parseDate(value string) (time.Time, error) {
	if _, err := ledger.ParseDateOnly(value); err != nil {
		return time.Time{}, err
	}
	return time.Parse(time.DateOnly, value)
}

func fiscalStart(date time.Time, month int) time.Time {
	start := time.Date(date.Year(), time.Month(month), 1, 0, 0, 0, 0, time.UTC)
	if start.After(date) {
		return start.AddDate(-1, 0, 0)
	}
	return start
}

func rangeDates(preset, from, to string, today time.Time, fiscalMonth int) (time.Time, time.Time, error) {
	month := time.Date(today.Year(), today.Month(), 1, 0, 0, 0, 0, time.UTC)
	year := fiscalStart(today, fiscalMonth)
	monthsIn := (int(today.Month()) - fiscalMonth + 12) % 12
	quarter := year.AddDate(0, monthsIn/3*3, 0)
	start, end := year, today
	switch preset {
	case "", "custom", "this_fiscal_year_to_date":
	case "this_month":
		start, end = month, month.AddDate(0, 1, -1)
	case "this_month_to_date":
		start = month
	case "this_fiscal_quarter":
		start, end = quarter, quarter.AddDate(0, 3, -1)
	case "this_fiscal_quarter_to_date":
		start = quarter
	case "this_fiscal_year":
		end = year.AddDate(1, 0, -1)
	case "last_month":
		start, end = month.AddDate(0, -1, 0), month.AddDate(0, 0, -1)
	case "last_fiscal_quarter":
		start, end = quarter.AddDate(0, -3, 0), quarter.AddDate(0, 0, -1)
	case "last_fiscal_year":
		start, end = year.AddDate(-1, 0, 0), year.AddDate(0, 0, -1)
	case "last_fiscal_year_to_date":
		start, end = year.AddDate(-1, 0, 0), today.AddDate(-1, 0, 0)
	case "all":
		start = time.Date(1970, 1, 1, 0, 0, 0, 0, time.UTC)
	default:
		return time.Time{}, time.Time{}, fmt.Errorf("%w: invalid date preset", ledger.ErrInvalidCommand)
	}
	var err error
	if from != "" {
		start, err = parseDate(from)
		if err != nil {
			return time.Time{}, time.Time{}, err
		}
	}
	if to != "" {
		end, err = parseDate(to)
		if err != nil {
			return time.Time{}, time.Time{}, err
		}
	}
	if start.After(end) {
		return time.Time{}, time.Time{}, ledger.ErrInvalidDate
	}
	return start, end, nil
}

func comparison(period Period, basis, preset string, periodStart time.Time) (*Period, error) {
	switch basis {
	case "", "off":
		return nil, nil
	case "prior_year", "prior_period":
	default:
		return nil, fmt.Errorf("%w: invalid comparison", ledger.ErrInvalidCommand)
	}
	if period.AsOf != "" {
		asOf, _ := time.Parse(time.DateOnly, period.AsOf)
		prior := asOf.AddDate(-1, 0, 0)
		if basis == "prior_period" {
			first := time.Date(asOf.Year(), asOf.Month()-1, 1, 0, 0, 0, 0, time.UTC)
			prior = first.AddDate(0, 0, min(asOf.Day(), first.AddDate(0, 1, -1).Day())-1)
			if !periodStart.IsZero() && preset != "all" {
				prior = periodStart.AddDate(0, 0, -1)
			}
		}
		return &Period{AsOf: prior.Format(time.DateOnly)}, nil
	}
	start, _ := time.Parse(time.DateOnly, period.Start)
	end, _ := time.Parse(time.DateOnly, period.End)
	priorStart, priorEnd := start.AddDate(-1, 0, 0), end.AddDate(-1, 0, 0)
	if basis == "prior_period" {
		priorEnd = start.AddDate(0, 0, -1)
		months := 0
		switch {
		case strings.Contains(preset, "quarter"):
			months = 3
		case strings.Contains(preset, "month"):
			months = 1
		case strings.Contains(preset, "year"):
			months = 12
		}
		if months == 0 {
			priorStart = priorEnd.AddDate(0, 0, -int(end.Unix()/86400-start.Unix()/86400))
		} else {
			first := time.Date(start.Year(), start.Month()-time.Month(months), 1, 0, 0, 0, 0, time.UTC)
			priorStart = first.AddDate(0, 0, min(start.Day(), first.AddDate(0, 1, -1).Day())-1)
		}
	}
	return &Period{Start: priorStart.Format(time.DateOnly), End: priorEnd.Format(time.DateOnly)}, nil
}
