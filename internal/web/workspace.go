package web

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/router"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/companies"
	"github.com/compdani/lineledger/internal/ledger"
	"github.com/compdani/lineledger/internal/reporting"
)

const (
	dashboardPath  = APIPrefix + "/companies/{slug}/dashboard"
	dismissPath    = dashboardPath + "/actions/dismiss-import-banner"
	navigationPath = APIPrefix + "/companies/{slug}/navigation"
)

// RegisterWorkspaceRoutes mounts the ungated staff dashboard, the
// section-aware navigation directory, and the dashboard banner dismissal.
// Each widget is filtered by the caller's live section access, so a member
// without Banking never receives bank balances even though the page itself is
// not section-gated (matching Laravel's dashboard route).
func RegisterWorkspaceRoutes(r *router.Router[*core.RequestEvent], policy *access.Access, support ...func(string) (bool, int)) {
	builders := reporting.StaffBuilders(policy)
	available := func(key string) bool { return builders[key] != nil }
	r.GET(dashboardPath, func(e *core.RequestEvent) error {
		return serveDashboard(e, policy)
	})
	r.PUT(dashboardPath+"/actions/onboarding", func(e *core.RequestEvent) error {
		return updateDashboardOnboarding(e, policy)
	})
	r.POST(dismissPath, func(e *core.RequestEvent) error {
		return dismissDashboardImportBanner(e, policy)
	})
	r.GET(navigationPath, func(e *core.RequestEvent) error {
		return serveNavigation(e, policy, available, support)
	})
}

type workspaceAccess struct {
	app     core.App
	tenant  *access.AuthorizedTenant
	enabled map[auth.Section]bool
}

func newWorkspaceAccess(e *core.RequestEvent, policy *access.Access) (*workspaceAccess, error) {
	return workspaceAccessForApp(e, e.App, policy)
}

func workspaceAccessForApp(e *core.RequestEvent, app core.App, policy *access.Access) (*workspaceAccess, error) {
	if policy == nil {
		return nil, e.InternalServerError("Workspace routes are not configured.", nil)
	}
	actor, err := policy.AuthenticateRequest(app, e)
	if err != nil {
		return nil, access.ToAPIError(e, err)
	}
	tenant, err := policy.AuthorizeCompanyBySlug(app, actor, e.Request.PathValue("slug"), access.CompanyAuthOptions{
		AllowedAudiences: []access.ActorKind{access.ActorStaff},
	})
	if err != nil {
		return nil, access.ToAPIError(e, err)
	}
	return &workspaceAccess{app: app, tenant: tenant, enabled: map[auth.Section]bool{}}, nil
}

// can mirrors the pair EnsureSectionEnabled and EnsureSectionAccess check:
// the section is enabled platform-wide and the live member holds it.
func (w *workspaceAccess) can(section auth.Section) bool {
	if !w.tenant.Principal.CanAccessSection(section) {
		return false
	}
	if value, ok := w.enabled[section]; ok {
		return value
	}
	enabled, err := access.SectionEnabled(w.app, w.tenant.Company, section)
	if err != nil {
		enabled = false
	}
	w.enabled[section] = enabled
	return enabled
}

func (w *workspaceAccess) canAny(sections ...auth.Section) bool {
	for _, section := range sections {
		if w.can(section) {
			return true
		}
	}
	return false
}

// feature reads one of the company's module toggles (features_fundraising,
// features_membership, features_funds). Laravel's pages self-gate on these in
// addition to the section check.
func (w *workspaceAccess) feature(name string) bool {
	return w.tenant != nil && w.tenant.Company != nil && w.tenant.Company.GetBool(name)
}

func workspaceToday(company *core.Record) time.Time {
	loc := time.UTC
	if zone := strings.TrimSpace(company.GetString("timezone")); zone != "" {
		if loaded, err := time.LoadLocation(zone); err == nil {
			loc = loaded
		}
	}
	return time.Now().In(loc)
}

func fiscalYearStart(today time.Time, month int) time.Time {
	if month < 1 || month > 12 {
		month = 1
	}
	start := time.Date(today.Year(), time.Month(month), 1, 0, 0, 0, 0, today.Location())
	if start.After(today) {
		start = start.AddDate(-1, 0, 0)
	}
	return start
}

type dashboardCash struct {
	Cents     int64              `json:"cents"`
	ChangePct *float64           `json:"change_pct"`
	Accounts  []dashboardAccount `json:"accounts"`
}

type dashboardAccount struct {
	ID       int64  `json:"id"`
	Code     string `json:"code"`
	Name     string `json:"name"`
	Subtype  string `json:"subtype"`
	Balance  int64  `json:"balance_cents"`
	Active   bool   `json:"active"`
	Currency string `json:"currency,omitempty"`
}

type dashboardBalance struct {
	Cents        int64 `json:"cents"`
	Count        int   `json:"count,omitempty"`
	OverdueCents int64 `json:"overdue_cents"`
	DueThisWeek  int   `json:"due_this_week,omitempty"`
}

type dashboardProfit struct {
	MtdIncomeCents  int64    `json:"mtd_income_cents"`
	MtdExpenseCents int64    `json:"mtd_expense_cents"`
	MtdNetCents     int64    `json:"mtd_net_cents"`
	MtdChangePct    *float64 `json:"mtd_change_pct"`
	YtdIncomeCents  int64    `json:"ytd_income_cents"`
	YtdExpenseCents int64    `json:"ytd_expense_cents"`
	YtdNetCents     int64    `json:"ytd_net_cents"`
	YtdStart        string   `json:"ytd_start"`
}

type dashboardActivity struct {
	Kind      string `json:"kind"`
	ID        int64  `json:"id"`
	Label     string `json:"label"`
	Date      string `json:"date"`
	Cents     int64  `json:"cents"`
	Direction string `json:"direction"`
	URL       string `json:"url"`
}

type dashboardShortcut struct {
	Key   string `json:"key"`
	Label string `json:"label"`
	Path  string `json:"path"`
}

type dashboardImport struct {
	ID          string `json:"id"`
	CurrentStep int    `json:"current_step"`
	Status      string `json:"status"`
}

type dashboardResponse struct {
	AsOf             string                         `json:"as_of"`
	CurrencyCode     string                         `json:"currency_code"`
	Sections         map[string]bool                `json:"sections"`
	QuickBooksImport *dashboardImport               `json:"quickbooks_import,omitempty"`
	Cash             *dashboardCash                 `json:"cash,omitempty"`
	Receivable       *dashboardBalance              `json:"accounts_receivable,omitempty"`
	Payable          *dashboardBalance              `json:"accounts_payable,omitempty"`
	Profit           *dashboardProfit               `json:"profit,omitempty"`
	Recent           []dashboardActivity            `json:"recent"`
	Shortcuts        []dashboardShortcut            `json:"shortcuts"`
	Onboarding       onboardingView                 `json:"onboarding"`
	CashFlow         []reporting.DashboardCashMonth `json:"cash_flow,omitempty"`
	Nonprofit        bool                           `json:"nonprofit,omitempty"`
}

func serveDashboard(e *core.RequestEvent, policy *access.Access) error {
	e.Response.Header().Set("Cache-Control", "no-store")
	workspace, err := newWorkspaceAccess(e, policy)
	if err != nil {
		return err
	}
	company := workspace.tenant.Company
	today := workspaceToday(company)
	asOf := today.Format(time.DateOnly)
	slug := company.GetString("slug")

	response := dashboardResponse{
		AsOf:         asOf,
		CurrencyCode: company.GetString("currency_code"),
		Sections:     map[string]bool{},
		Recent:       []dashboardActivity{},
		Shortcuts:    []dashboardShortcut{},
		Onboarding:   workspaceOnboarding(workspace),
		Nonprofit:    workspaceNonprofit(company),
	}
	for _, section := range auth.AllSections() {
		response.Sections[string(section)] = workspace.can(section)
	}

	if workspace.can(auth.SectionSettings) && workspace.can(auth.SectionAccounting) {
		if run, runErr := e.App.FindFirstRecordByFilter("data_migration_runs",
			"company = {:company} && status = 'in_progress'", dbx.Params{"company": company.Id}); runErr == nil {
			response.QuickBooksImport = &dashboardImport{
				ID:          run.Id,
				CurrentStep: run.GetInt("current_step"),
				Status:      run.GetString("status"),
			}
		}
		if settings := companySettings(company); settings != nil {
			if setup, ok := settings["setup"].(map[string]any); ok {
				if dismissed, ok := setup["migration_banner_dismissed"].(bool); ok && dismissed {
					response.QuickBooksImport = nil
				}
			}
		}
	}

	if workspace.can(auth.SectionBanking) {
		flow, flowErr := reporting.DashboardCashMovement(e.Request.Context(), e.App, company.Id, today)
		if flowErr != nil {
			return e.InternalServerError("Couldn't load cash movement.", flowErr)
		}
		response.CashFlow = flow
		response.Cash = dashboardCashWidget(e.Request.Context(), e.App, workspace.tenant, asOf, today.AddDate(0, 0, -30).Format(time.DateOnly))
		response.Shortcuts = append(response.Shortcuts, dashboardShortcut{Key: "banking", Label: "Bank register", Path: "/" + slug + "/banking/register"})
	}
	if workspace.can(auth.SectionCustomers) {
		response.Receivable = dashboardReceivableWidget(e.Request.Context(), e.App, workspace.tenant, asOf)
		response.Shortcuts = append(response.Shortcuts,
			dashboardShortcut{Key: "invoice", Label: "New invoice", Path: "/" + slug + "/sales/invoices"},
			dashboardShortcut{Key: "contact", Label: "New customer", Path: "/" + slug + "/contacts"},
		)
	}
	if workspace.can(auth.SectionVendors) {
		response.Payable = dashboardPayableWidget(e.Request.Context(), e.App, workspace.tenant, asOf)
		response.Shortcuts = append(response.Shortcuts,
			dashboardShortcut{Key: "bill", Label: "New bill", Path: "/" + slug + "/purchases/bills"},
			dashboardShortcut{Key: "expense", Label: "New expense", Path: "/" + slug + "/expenses"},
		)
	}
	if workspace.can(auth.SectionReports) {
		response.Profit = dashboardProfitWidget(e.Request.Context(), e.App, workspace.tenant, today)
		response.Shortcuts = append(response.Shortcuts,
			dashboardShortcut{Key: "reports", Label: "All reports", Path: "/" + slug + "/reports"},
			dashboardShortcut{Key: "statements", Label: "Financial statements", Path: "/" + slug + "/reports/financial-statements"},
		)
	}
	response.Recent = dashboardRecentActivity(e.Request.Context(), e.App, workspace, slug)
	return e.JSON(http.StatusOK, response)
}

func dashboardCashWidget(ctx context.Context, app core.App, tenant *access.AuthorizedTenant, asOf, prior string) *dashboardCash {
	tables, err := reporting.CashOnHand(ctx, app, tenant, reporting.Parameters{Period: reporting.Period{AsOf: asOf}, ExcludeDeletedAccounts: true})
	if err != nil || len(tables) == 0 {
		return nil
	}
	priorTables, priorErr := reporting.CashOnHand(ctx, app, tenant, reporting.Parameters{Period: reporting.Period{AsOf: prior}, ExcludeDeletedAccounts: true})
	widget := &dashboardCash{Accounts: []dashboardAccount{}}
	for _, row := range tables[0].Rows {
		widget.Accounts = append(widget.Accounts, dashboardAccount{
			Code:    valueString(row.Values["code"]),
			Name:    valueString(row.Values["name"]),
			Subtype: valueString(row.Values["subtype"]),
			Balance: valueCents(row.Values["balance"]),
			Active:  valueBool(row.Values["active"]),
		})
	}
	widget.Cents = valueCents(tables[0].Totals["balance"])
	if priorErr == nil && len(priorTables) > 0 {
		previous := valueCents(priorTables[0].Totals["balance"])
		widget.ChangePct = percentChange(previous, widget.Cents)
	}
	return widget
}

func dashboardReceivableWidget(ctx context.Context, app core.App, tenant *access.AuthorizedTenant, asOf string) *dashboardBalance {
	tables, err := reporting.Aging(true)(ctx, app, tenant, reporting.Parameters{Period: reporting.Period{AsOf: asOf}})
	if err != nil || len(tables) == 0 {
		return nil
	}
	widget := &dashboardBalance{Cents: valueCents(tables[0].Totals["total"])}
	widget.OverdueCents = widget.Cents - valueCents(tables[0].Totals["current"])
	var count int
	_ = app.DB().NewQuery(`
		SELECT COUNT(*) FROM invoices
		WHERE company = {:company} AND deleted_at = '' AND status IN ('posted', 'partial')
		  AND invoice_date <= {:today}
		  AND CAST(total_cents AS INTEGER) - CAST(amount_paid_cents AS INTEGER) - COALESCE(CAST(reconciled_cents AS INTEGER), 0) > 0
	`).Bind(dbx.Params{"company": tenant.Company.Id, "today": asOf}).Row(&count)
	widget.Count = count
	return widget
}

func dashboardPayableWidget(ctx context.Context, app core.App, tenant *access.AuthorizedTenant, asOf string) *dashboardBalance {
	tables, err := reporting.Aging(false)(ctx, app, tenant, reporting.Parameters{Period: reporting.Period{AsOf: asOf}})
	if err != nil || len(tables) == 0 {
		return nil
	}
	widget := &dashboardBalance{Cents: valueCents(tables[0].Totals["total"])}
	widget.OverdueCents = widget.Cents - valueCents(tables[0].Totals["current"])
	today, _ := time.Parse(time.DateOnly, asOf)
	var due int
	_ = app.DB().NewQuery(`
		SELECT COUNT(*) FROM bills
		WHERE company = {:company} AND deleted_at = '' AND status IN ('posted', 'partial')
		  AND bill_type = 'vendor' AND bill_date <= {:today}
		  AND CAST(total_cents AS INTEGER) - CAST(amount_paid_cents AS INTEGER) - COALESCE(CAST(reconciled_cents AS INTEGER), 0) > 0
		  AND due_date BETWEEN {:today} AND {:week}
	`).Bind(dbx.Params{
		"company": tenant.Company.Id, "today": asOf, "week": today.AddDate(0, 0, 7).Format(time.DateOnly),
	}).Row(&due)
	widget.DueThisWeek = due
	return widget
}

func dashboardProfitWidget(ctx context.Context, app core.App, tenant *access.AuthorizedTenant, today time.Time) *dashboardProfit {
	monthStart := time.Date(today.Year(), today.Month(), 1, 0, 0, 0, 0, today.Location())
	daysElapsed := today.YearDay() - monthStart.YearDay()
	priorStart := monthStart.AddDate(0, -1, 0)
	priorEnd := priorStart.AddDate(0, 0, daysElapsed)
	getTotals := func(start, end time.Time) (int64, int64, error) {
		return reporting.DashboardIncomeExpense(ctx, app, tenant.Company.Id, reporting.Period{
			Start: start.Format(time.DateOnly), End: end.Format(time.DateOnly),
		})
	}
	mtdIncome, mtdExpense, err := getTotals(monthStart, today)
	if err != nil {
		return nil
	}
	priorIncome, priorExpense, err := getTotals(priorStart, priorEnd)
	if err != nil {
		return nil
	}
	fiscal := fiscalYearStart(today, tenant.Company.GetInt("fiscal_year_start_month"))
	ytdIncome, ytdExpense, err := getTotals(fiscal, today)
	if err != nil {
		return nil
	}
	widget := &dashboardProfit{
		YtdStart:       fiscal.Format(time.DateOnly),
		MtdIncomeCents: mtdIncome, MtdExpenseCents: mtdExpense, MtdNetCents: mtdIncome - mtdExpense,
		YtdIncomeCents: ytdIncome, YtdExpenseCents: ytdExpense, YtdNetCents: ytdIncome - ytdExpense,
		MtdChangePct: percentChange(priorIncome-priorExpense, mtdIncome-mtdExpense),
	}
	return widget
}

func dashboardRecentActivity(ctx context.Context, app core.App, workspace *workspaceAccess, slug string) []dashboardActivity {
	rows := make([]dashboardActivity, 0, 8)
	add := func(row dashboardActivity) { rows = append(rows, row) }

	if workspace.can(auth.SectionCustomers) {
		var invoices []struct {
			ID    int64  `db:"id"`
			No    string `db:"no"`
			Name  string `db:"name"`
			Date  string `db:"date"`
			Cents int64  `db:"cents"`
		}
		_ = app.DB().NewQuery(`
			SELECT d.public_id AS id, d.invoice_no AS no, COALESCE(c.display_name, '') AS name,
				d.invoice_date AS date, CAST(d.total_cents AS INTEGER) AS cents
			FROM invoices d LEFT JOIN contacts c ON c.id = d.contact AND c.company = d.company
			WHERE d.company = {:company} AND d.deleted_at = '' AND d.status NOT IN ('draft', 'voided')
			ORDER BY d.invoice_date DESC, d.public_id DESC LIMIT 8
		`).Bind(dbx.Params{"company": workspace.tenant.Company.Id}).WithContext(ctx).All(&invoices)
		for _, row := range invoices {
			add(dashboardActivity{Kind: "invoice", ID: row.ID, Label: strings.TrimSpace("Invoice " + row.No + " — " + row.Name),
				Date: row.Date, Cents: row.Cents, Direction: "in", URL: "/" + slug + "/sales/invoices/" + strconv.FormatInt(row.ID, 10)})
		}
		var receipts []struct {
			ID    int64  `db:"id"`
			No    string `db:"no"`
			Name  string `db:"name"`
			Date  string `db:"date"`
			Cents int64  `db:"cents"`
		}
		_ = app.DB().NewQuery(`
			SELECT d.public_id AS id, d.receipt_no AS no, COALESCE(c.display_name, '') AS name,
				d.receipt_date AS date, CAST(d.amount_cents AS INTEGER) AS cents
			FROM customer_receipts d LEFT JOIN contacts c ON c.id = d.contact AND c.company = d.company
			WHERE d.company = {:company} AND d.deleted_at = '' AND d.status = 'posted'
			ORDER BY d.receipt_date DESC, d.public_id DESC LIMIT 8
		`).Bind(dbx.Params{"company": workspace.tenant.Company.Id}).WithContext(ctx).All(&receipts)
		for _, row := range receipts {
			add(dashboardActivity{Kind: "receipt", ID: row.ID, Label: strings.TrimSpace("Receipt " + row.No + " — " + row.Name),
				Date: row.Date, Cents: row.Cents, Direction: "in", URL: "/" + slug + "/receipts/" + strconv.FormatInt(row.ID, 10)})
		}
	}
	if vendors, employees := workspace.can(auth.SectionVendors), workspace.can(auth.SectionEmployees); vendors || employees {
		var bills []struct {
			ID    int64  `db:"id"`
			No    string `db:"no"`
			Name  string `db:"name"`
			Type  string `db:"type"`
			Date  string `db:"date"`
			Cents int64  `db:"cents"`
		}
		_ = app.DB().NewQuery(`
			SELECT d.public_id AS id, d.bill_no AS no, COALESCE(c.display_name, '') AS name,
				d.bill_date AS date, d.bill_type AS type, CAST(d.total_cents AS INTEGER) AS cents
			FROM bills d LEFT JOIN contacts c ON c.id = d.contact AND c.company = d.company
			WHERE d.company = {:company} AND d.deleted_at = '' AND d.status NOT IN ('draft', 'voided')
			  AND (({:vendors} AND d.bill_type = 'vendor') OR ({:employees} AND d.bill_type = 'employee_reimbursement'))
			ORDER BY d.bill_date DESC, d.public_id DESC LIMIT 8
		`).Bind(dbx.Params{"company": workspace.tenant.Company.Id, "vendors": vendors, "employees": employees}).WithContext(ctx).All(&bills)
		for _, row := range bills {
			path := "/purchases/bills/"
			if row.Type == "employee_reimbursement" {
				path = "/reimbursements/"
			}
			add(dashboardActivity{Kind: "bill", ID: row.ID, Label: strings.TrimSpace("Bill " + row.No + " — " + row.Name),
				Date: row.Date, Cents: row.Cents, Direction: "out", URL: "/" + slug + path + strconv.FormatInt(row.ID, 10)})
		}
	}
	if workspace.can(auth.SectionVendors) {
		var payments []struct {
			ID    int64  `db:"id"`
			No    string `db:"no"`
			Name  string `db:"name"`
			Date  string `db:"date"`
			Cents int64  `db:"cents"`
		}
		_ = app.DB().NewQuery(`
			SELECT d.public_id AS id, d.payment_no AS no, COALESCE(c.display_name, '') AS name,
				d.payment_date AS date, CAST(d.amount_cents AS INTEGER) AS cents
			FROM bill_payments d LEFT JOIN contacts c ON c.id = d.contact AND c.company = d.company
			WHERE d.company = {:company} AND d.deleted_at = '' AND d.status = 'posted'
			ORDER BY d.payment_date DESC, d.public_id DESC LIMIT 8
		`).Bind(dbx.Params{"company": workspace.tenant.Company.Id}).WithContext(ctx).All(&payments)
		for _, row := range payments {
			add(dashboardActivity{Kind: "bill_payment", ID: row.ID, Label: strings.TrimSpace("Payment " + row.No + " — " + row.Name),
				Date: row.Date, Cents: row.Cents, Direction: "out", URL: "/" + slug + "/purchases/bill-payments/" + strconv.FormatInt(row.ID, 10)})
		}
	}
	if workspace.can(auth.SectionBanking) {
		var cheques []struct {
			ID    int64  `db:"id"`
			No    string `db:"no"`
			Name  string `db:"name"`
			Date  string `db:"date"`
			Cents int64  `db:"cents"`
		}
		_ = app.DB().NewQuery(`
			SELECT d.public_id AS id, d.cheque_no AS no, COALESCE(NULLIF(d.payee_name, ''), c.display_name, '') AS name,
				d.cheque_date AS date, CAST(d.amount_cents AS INTEGER) AS cents
			FROM cheques d LEFT JOIN contacts c ON c.id = d.payee_contact AND c.company = d.company
			WHERE d.company = {:company} AND d.deleted_at = '' AND d.status = 'posted'
			ORDER BY d.cheque_date DESC, d.public_id DESC LIMIT 8
		`).Bind(dbx.Params{"company": workspace.tenant.Company.Id}).WithContext(ctx).All(&cheques)
		for _, row := range cheques {
			add(dashboardActivity{Kind: "cheque", ID: row.ID, Label: strings.TrimSpace("Check " + row.No + " — " + row.Name),
				Date: row.Date, Cents: row.Cents, Direction: "out", URL: "/" + slug + "/cheques/" + strconv.FormatInt(row.ID, 10)})
		}
		var deposits []struct {
			ID    int64  `db:"id"`
			No    string `db:"no"`
			Memo  string `db:"memo"`
			Date  string `db:"date"`
			Cents int64  `db:"cents"`
		}
		_ = app.DB().NewQuery(`
			SELECT d.public_id AS id, d.deposit_no AS no, COALESCE(d.memo, '') AS memo,
				d.deposit_date AS date, CAST(d.amount_cents AS INTEGER) AS cents
			FROM deposits d
			WHERE d.company = {:company} AND d.deleted_at = '' AND d.status = 'posted'
			ORDER BY d.deposit_date DESC, d.public_id DESC LIMIT 8
		`).Bind(dbx.Params{"company": workspace.tenant.Company.Id}).WithContext(ctx).All(&deposits)
		for _, row := range deposits {
			label := "Deposit " + row.No
			if row.Memo != "" {
				label += " — " + row.Memo
			}
			add(dashboardActivity{Kind: "deposit", ID: row.ID, Label: label, Date: row.Date,
				Cents: row.Cents, Direction: "in", URL: "/" + slug + "/deposits/" + strconv.FormatInt(row.ID, 10)})
		}
	}
	sortDashboardActivity(rows)
	if len(rows) > 8 {
		rows = rows[:8]
	}
	return rows
}

func sortDashboardActivity(rows []dashboardActivity) {
	for i := 1; i < len(rows); i++ {
		for j := i; j > 0; j-- {
			if rows[j].Date > rows[j-1].Date || (rows[j].Date == rows[j-1].Date && rows[j].ID > rows[j-1].ID) {
				rows[j], rows[j-1] = rows[j-1], rows[j]
				continue
			}
			break
		}
	}
}

func dismissDashboardImportBanner(e *core.RequestEvent, policy *access.Access) error {
	e.Response.Header().Set("Cache-Control", "no-store")
	err := e.App.RunInTransaction(func(tx core.App) error {
		workspace, err := workspaceAccessForApp(e, tx, policy)
		if err != nil {
			return err
		}
		if !workspace.can(auth.SectionSettings) || !workspace.can(auth.SectionAccounting) {
			return e.NotFoundError("The requested resource wasn't found.", nil)
		}
		company := workspace.tenant.Company
		settings := companySettings(company)
		if settings == nil {
			settings = map[string]any{}
		}
		setup, _ := settings["setup"].(map[string]any)
		if setup == nil {
			setup = map[string]any{}
		}
		setup["migration_banner_dismissed"] = true
		settings["setup"] = setup
		encoded, err := json.Marshal(settings)
		if err != nil {
			return e.InternalServerError("Couldn't dismiss the import banner.", err)
		}
		company.Set("settings", json.RawMessage(encoded))
		if err := tx.Save(company); err != nil {
			return e.InternalServerError("Couldn't dismiss the import banner.", err)
		}
		return nil
	})
	if err != nil {
		return err
	}
	return e.NoContent(http.StatusNoContent)
}

type navigationItem struct {
	Icon  string `json:"icon,omitempty"`
	Key   string `json:"key"`
	Label string `json:"label"`
	Path  string `json:"path"`
}

type navigationGroup struct {
	Key   string           `json:"key"`
	Label string           `json:"label"`
	Items []navigationItem `json:"items"`
}

type navigationResponse struct {
	Groups             []navigationGroup `json:"groups"`
	CompanyDisplayName string            `json:"company_display_name"`
	CompanyInitials    string            `json:"company_initials,omitempty"`
	CompanyTextColor   string            `json:"company_text_color,omitempty"`
	CompanyBackground  string            `json:"company_background_color,omitempty"`
	CompanyLogoURL     string            `json:"company_logo_url,omitempty"`
	HasHidden          bool              `json:"has_hidden,omitempty"`
	SupportEnabled     *bool             `json:"support_enabled,omitempty"`
	SupportUnread      int               `json:"support_unread,omitempty"`
}

func serveNavigation(e *core.RequestEvent, policy *access.Access, available func(string) bool, support []func(string) (bool, int)) error {
	e.Response.Header().Set("Cache-Control", "no-store")
	workspace, err := newWorkspaceAccess(e, policy)
	if err != nil {
		return err
	}
	groups := buildNavigation(workspace)
	hidden, err := companies.HiddenNavigation(e.App, workspace.tenant.Principal.ActorID, workspace.tenant.Company.Id)
	if err != nil {
		return e.InternalServerError("Couldn't load the sidebar preferences.", err)
	}
	// "Show all sections" reveals hidden links for this visit; it changes no preference.
	if e.Request.URL.Query().Get("all") != "1" {
		groups = filterNavigation(groups, hidden)
	}
	response := workspaceNavigation(workspace, groups, available)
	response.HasHidden = len(hidden) > 0
	if len(support) > 0 {
		enabled, unread := support[0](workspace.tenant.Principal.ActorID)
		response.SupportEnabled, response.SupportUnread = &enabled, unread
	}
	return e.JSON(http.StatusOK, response)
}

// buildNavigation is the catalog shared by the shell and the Sidebar settings
// screen, so a hidden key always names a link that exists.
func buildNavigation(workspace *workspaceAccess) []navigationGroup {
	slug := workspace.tenant.Company.GetString("slug")
	groups := []navigationGroup{}

	if workspace.can(auth.SectionBanking) {
		groups = append(groups, navigationGroup{Key: "banking", Label: "Banking", Items: []navigationItem{
			{Key: "banking.register", Label: "Bank register", Path: "/" + slug + "/banking/register"},
			{Key: "banking.cheques", Label: "Checks", Path: "/" + slug + "/cheques"},
			{Key: "banking.deposits", Label: "Deposits", Path: "/" + slug + "/deposits"},
			{Key: "banking.transfers", Label: "Transfers", Path: "/" + slug + "/transfers"},
		}})
	}
	if workspace.feature(companies.FeatureFundraising) && workspace.can(auth.SectionFundraising) {
		groups = append(groups, navigationGroup{Key: "fundraising", Label: "Fundraising", Items: []navigationItem{
			{Key: "fundraising.donations", Label: "Donations", Path: "/" + slug + "/donations"},
			{Key: "fundraising.grants", Label: "Grants", Path: "/" + slug + "/grants"},
		}})
	}
	if workspace.can(auth.SectionCustomers) {
		salesItems := []navigationItem{
			{Key: "sales.customers", Label: "Customers", Path: "/" + slug + "/customers"},
		}
		if workspace.feature(companies.FeatureMembership) {
			salesItems = append(salesItems, navigationItem{Key: "sales.members", Label: "Members", Path: "/" + slug + "/members"})
		}
		if workspace.feature(companies.FeatureEstimates) {
			salesItems = append(salesItems, navigationItem{Key: "sales.estimates", Label: "Estimates", Path: "/" + slug + "/estimates"})
		}
		if workspace.feature(companies.FeatureSalesOrders) {
			salesItems = append(salesItems, navigationItem{Key: "sales.sales_orders", Label: "Sales orders", Path: "/" + slug + "/sales-orders"})
		}
		salesItems = append(salesItems,
			navigationItem{Key: "sales.invoices", Label: "Invoices", Path: "/" + slug + "/sales/invoices"},
			navigationItem{Key: "sales.invoice_templates", Label: "Invoice templates", Path: "/" + slug + "/invoice-templates"},
			navigationItem{Key: "sales.sales_receipts", Label: "Sales receipts", Path: "/" + slug + "/sales-receipts"},
			navigationItem{Key: "sales.credit_memos", Label: "Credit memos", Path: "/" + slug + "/sales/credit-memos"},
		)
		if workspace.feature(companies.FeatureRecurringInvoices) {
			salesItems = append(salesItems, navigationItem{Key: "sales.recurring_invoices", Label: "Recurring", Path: "/" + slug + "/recurring?type=invoice"})
		}
		salesItems = append(salesItems, navigationItem{Key: "sales.receipts", Label: "Receipts", Path: "/" + slug + "/receipts"})
		salesLabel := "Sales"
		if workspaceNonprofit(workspace.tenant.Company) {
			salesLabel = "Revenues"
		}
		groups = append(groups, navigationGroup{Key: "customers", Label: salesLabel, Items: salesItems})
	}
	if workspace.can(auth.SectionVendors) {
		purchaseItems := []navigationItem{
			{Key: "purchases.vendors", Label: "Vendors", Path: "/" + slug + "/vendors"},
		}
		if workspace.feature(companies.FeaturePurchaseOrders) {
			purchaseItems = append(purchaseItems, navigationItem{Key: "purchases.purchase_orders", Label: "Purchase orders", Path: "/" + slug + "/purchase-orders"})
		}
		purchaseItems = append(purchaseItems,
			navigationItem{Key: "purchases.bills", Label: "Bills", Path: "/" + slug + "/purchases/bills"},
			navigationItem{Key: "purchases.vendor_credits", Label: "Vendor credits", Path: "/" + slug + "/vendor-credits"},
			navigationItem{Key: "purchases.bill_payments", Label: "Bill payments", Path: "/" + slug + "/purchases/bill-payments"},
			navigationItem{Key: "purchases.expenses", Label: "Expenses", Path: "/" + slug + "/expenses"},
		)
		if workspace.feature(companies.FeatureRecurringBills) {
			purchaseItems = append(purchaseItems, navigationItem{Key: "purchases.recurring_bills", Label: "Recurring", Path: "/" + slug + "/recurring?type=bill"})
		}
		groups = append(groups, navigationGroup{Key: "vendors", Label: "Purchases", Items: purchaseItems})
	}
	if workspace.feature(companies.FeatureInventory) && workspace.can(auth.SectionInventory) {
		groups = append(groups, navigationGroup{Key: "inventory", Label: "Inventory", Items: []navigationItem{
			{Key: "inventory.stock_on_hand", Label: "Stock on hand", Path: "/" + slug + "/inventory"},
			{Key: "inventory.adjustments", Label: "Adjustments", Path: "/" + slug + "/inventory/adjustments"},
		}})
	}
	if workspace.feature(companies.FeatureEmployees) && workspace.can(auth.SectionEmployees) {
		groups = append(groups, navigationGroup{Key: "employees", Label: "Employees", Items: []navigationItem{
			{Key: "employees.employees", Label: "Employees", Path: "/" + slug + "/employees"},
			{Key: "employees.reimbursements", Label: "Reimbursements", Path: "/" + slug + "/reimbursements"},
		}})
	}
	if workspace.can(auth.SectionPayroll) {
		groups = append(groups, navigationGroup{Key: "payroll", Label: "Payroll", Items: []navigationItem{
			{Key: "payroll.overview", Label: "Overview", Path: "/" + slug + "/payroll"},
			{Key: "payroll.employee_setup", Label: "Employee setup", Path: "/" + slug + "/payroll/employees"},
			{Key: "payroll.staff_calendar", Label: "Staff calendar", Path: "/" + slug + "/payroll/staff-calendar"},
			{Key: "payroll.pay_runs", Label: "Pay runs", Path: "/" + slug + "/pay-runs"},
			{Key: "payroll.register", Label: "Payroll register", Path: "/" + slug + "/payroll/reports/register"},
		}})
	}
	if workspace.can(auth.SectionAccounting) {
		accountingItems := []navigationItem{
			{Key: "accounting.chart_of_accounts", Label: "Chart of Accounts", Path: "/" + slug + "/accounting/accounts"},
			{Key: "accounting.journal", Label: "Journal", Path: "/" + slug + "/accounting/journal-entries"},
			{Key: "accounting.journal_templates", Label: "Journal templates", Path: "/" + slug + "/journal-entry-templates"},
			{Key: "accounting.recurring_entries", Label: "Recurring entries", Path: "/" + slug + "/recurring-journal"},
		}
		if workspace.feature(companies.FeatureFixedAssets) {
			accountingItems = append(accountingItems, navigationItem{Key: "accounting.fixed_assets", Label: "Fixed assets", Path: "/" + slug + "/accounting/assets"})
		}
		if workspace.tenant.Principal.Role == auth.RoleOwner {
			accountingItems = append(accountingItems, navigationItem{Key: "accounting.opening_balances", Label: "Opening balances", Path: "/" + slug + "/opening-balances"})
		}
		groups = append(groups, navigationGroup{Key: "accounting", Label: "Accounting", Items: accountingItems})
	}
	if workspace.can(auth.SectionReports) {
		reportItems := []navigationItem{
			{Key: "reports.all_reports", Label: "All Reports", Path: "/" + slug + "/reports"},
		}
		if workspace.feature(companies.FeatureBudgets) {
			reportItems = append(reportItems, navigationItem{Key: "reports.budgets", Label: "Budgets", Path: "/" + slug + "/budgets"})
		}
		groups = append(groups, navigationGroup{Key: "reports", Label: "Reports", Items: reportItems})
	}
	if workspace.can(auth.SectionDocuments) {
		groups = append(groups, navigationGroup{Key: "documents", Label: "Documents", Items: []navigationItem{
			{Key: "documents.repository", Label: "Repository", Path: "/" + slug + "/documents"},
			{Key: "documents.attachments", Label: "Attachment index", Path: "/" + slug + "/documents/attached"},
		}})
	}
	if workspace.can(auth.SectionInbox) {
		groups = append(groups, navigationGroup{Key: "inbox", Label: "Inbox", Items: []navigationItem{
			{Key: "documents.inbox", Label: "Review queue", Path: "/" + slug + "/inbox"},
		}})
	}
	return groups
}

// filterNavigation applies Laravel's per-user hide preferences: a hidden group
// removes the whole section, and a group left with no visible links is dropped.
func filterNavigation(groups []navigationGroup, hidden map[string]bool) []navigationGroup {
	out := make([]navigationGroup, 0, len(groups))
	for _, group := range groups {
		if hidden[group.Key] || (group.Key == "inbox" && hidden["documents"]) {
			continue
		}
		items := make([]navigationItem, 0, len(group.Items))
		for _, item := range group.Items {
			if !hidden[item.Key] {
				items = append(items, item)
			}
		}
		if len(items) == 0 {
			continue
		}
		group.Items = items
		out = append(out, group)
	}
	return out
}

func workspaceNonprofit(company *core.Record) bool {
	return slices.Contains([]string{"non_profit", "charity", "club"}, company.GetString("organization_type"))
}

func companySettings(company *core.Record) map[string]any {
	if company == nil || company.Collection() == nil || company.Collection().Fields.GetByName("settings") == nil {
		return nil
	}
	settings := map[string]any{}
	if err := company.UnmarshalJSONField("settings", &settings); err != nil {
		return nil
	}
	return settings
}

func valueString(value any) string {
	if text, ok := value.(string); ok {
		return text
	}
	return ""
}

func valueBool(value any) bool {
	flag, _ := value.(bool)
	return flag
}

func valueCents(value any) int64 {
	switch amount := value.(type) {
	case ledger.Cents:
		return int64(amount)
	case int64:
		return amount
	case int:
		return int64(amount)
	case float64:
		return int64(amount)
	default:
		return 0
	}
}

func percentChange(previous, current int64) *float64 {
	if previous == 0 {
		return nil
	}
	change := float64(current-previous) / float64(absInt64(previous)) * 100
	rounded := math.Round(change*10) / 10
	return &rounded
}

func absInt64(value int64) int64 {
	if value < 0 {
		return -value
	}
	return value
}
