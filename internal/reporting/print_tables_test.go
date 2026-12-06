package reporting

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"

	"github.com/compdani/lineledger/internal/ledger"
)

func printedLines(table Table) []string {
	lines := make([]string, 0, len(table.Rows))
	for _, row := range table.Rows {
		parts := []string{row.pdfStyle}
		for _, column := range table.Columns {
			if value, ok := row.Values[column.Key]; ok && value != nil {
				if cents, ok := value.(ledger.Cents); ok {
					value = DocumentMoney(int64(cents))
				}
				parts = append(parts, fmt.Sprint(value))
			}
		}
		lines = append(lines, strings.Join(parts, "|"))
	}
	return lines
}

func assertPrintedLines(t *testing.T, table Table, want ...string) {
	t.Helper()
	if got := printedLines(table); !slices.Equal(got, want) {
		t.Errorf("printed rows:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func accountRow(code, name, key string, cents ledger.Cents) Row {
	return Row{Values: map[string]any{"code": code, "name": name, key: cents}}
}

func metricRow(key string, current, prior ledger.Cents) Row {
	return Row{Values: map[string]any{"metric": key, "label": metricLabel(key), "current": current, "prior": prior}}
}

func onlyTable(t *testing.T, tables []Table) Table {
	t.Helper()
	if len(tables) != 1 {
		t.Fatalf("printed %d tables, want 1", len(tables))
	}
	return tables[0]
}

func sampleIncomeStatement(prior bool) Result {
	report := Result{Key: "reports.income-statement", Tables: []Table{
		{Key: "income", Label: "Income", Rows: []Row{accountRow("4000", "Sales", "current", 10000)}},
		{Key: "cogs", Label: "Cost of Goods Sold", Rows: []Row{accountRow("5000", "Cost", "current", 4000)}},
		{Key: "expense", Label: "Expenses"},
		{Key: "expense_section_0", Label: "Overhead", Rows: []Row{accountRow("", "Rent", "current", 1000)}, Totals: map[string]any{"current": ledger.Cents(1000)}},
		{Key: "summary", Rows: []Row{
			metricRow("total_income", 10000, 8000), metricRow("total_cogs", 4000, 3000), metricRow("gross_profit", 6000, 5000),
			metricRow("total_expense", 1000, 1000), metricRow("net_income", 5000, 4000),
		}},
	}}
	if prior {
		report.Parameters.Prior = &Period{}
	}
	return report
}

func TestPrintedIncomeStatementFollowsTheBladeLayout(t *testing.T) {
	assertPrintedLines(t, onlyTable(t, reportPrintTables(sampleIncomeStatement(false))),
		"section|Income", "detail|4000 — Sales|100.00", "subtotal|Total Income|100.00",
		"section|Cost of Goods Sold", "detail|5000 — Cost|40.00", "subtotal|Total Cost of Goods Sold|40.00", "subtotal|Gross Profit|60.00",
		"section|Expenses", "subsection|Overhead", "nested|Rent|10.00", "subtotal|Total Overhead|10.00", "subtotal|Total Expenses|10.00",
		"total|Net Income|50.00")

	// A section without accounts is left out, as in the Blade.
	report := sampleIncomeStatement(false)
	report.Tables[1].Rows = nil
	if got := strings.Join(printedLines(onlyTable(t, reportPrintTables(report))), "\n"); strings.Contains(got, "Cost of Goods Sold") {
		t.Errorf("empty section printed:\n%s", got)
	}
}

func TestStatementExportComparesPeriods(t *testing.T) {
	table := onlyTable(t, reportExportTables(sampleIncomeStatement(true)))
	last := table.Rows[len(table.Rows)-1].Values
	if last["name"] != "Net Income" || last["change"] != ledger.Cents(1000) || last["change_pct"] != "25.0%" {
		t.Fatalf("net income export = %v", last)
	}
	if got := reportPercent(500, -1000); got != "150.0%" {
		t.Errorf("percent from a loss = %s", got)
	}
	if got := reportPercent(500, 0); got != "" {
		t.Errorf("percent from nothing = %s", got)
	}
}

func TestPrintedCashFlowFollowsTheBladeLayout(t *testing.T) {
	report := Result{Key: "reports.cash-flow", Tables: []Table{
		{Key: "operating", Label: "Operating activities", Rows: []Row{accountRow("1100", "Receivable", "current", -300)}},
		{Key: "investing", Label: "Investing activities"},
		{Key: "financing", Label: "Financing activities"},
		{Key: "summary", Rows: []Row{
			metricRow("net_income", 1000, 0), metricRow("total_operating", 700, 0), metricRow("total_investing", 0, 0),
			metricRow("total_financing", 0, 0), metricRow("net_change", 700, 0), metricRow("cash_beginning", 100, 0), metricRow("cash_ending", 800, 0),
		}},
	}}
	assertPrintedLines(t, onlyTable(t, reportPrintTables(report)),
		"section|Operating activities", "detail|Net Income|10.00", "detail|1100 — Receivable|-3.00", "subtotal|Net cash from operating activities|7.00",
		"section|Investing activities", "subtotal|Net cash from investing activities|0.00",
		"section|Financing activities", "subtotal|Net cash from financing activities|0.00",
		"subtotal|Net change in cash|7.00", "|Cash at beginning of period|1.00", "total|Cash at end of period|8.00")
}

func balanceSheet(equity ledger.Cents, sectioned bool) Result {
	total := func(cents ledger.Cents) map[string]any { return map[string]any{"balance_cents": cents} }
	equityTable := Table{Key: "equity", Label: "Equity", Rows: []Row{accountRow("3000", "Capital", "balance_cents", 1000)}, Totals: total(equity)}
	if sectioned {
		equityTable.Key, equityTable.Label = "equity_section_0", "Owners"
	}
	return Result{Key: "reports.balance-sheet", Tables: []Table{
		{Key: "assets", Label: "Assets", Rows: []Row{accountRow("1000", "Bank", "balance_cents", 5000)}, Totals: total(5000)},
		{Key: "liabilities", Label: "Liabilities", Totals: total(0)},
		equityTable,
		{Key: "summary", Rows: []Row{{Values: map[string]any{"value_cents": ledger.Cents(4000)}}}},
	}}
}

func TestPrintedBalanceSheetFollowsTheBladeLayout(t *testing.T) {
	check := func(name string, report Result, equity ...string) {
		t.Run(name, func(t *testing.T) {
			tables := reportPrintTables(report)
			if len(tables) != 4 {
				t.Fatalf("printed %d tables, want 4", len(tables))
			}
			assertPrintedLines(t, tables[0], "detail|1000 — Bank|50.00", "total|Total Assets|50.00")
			assertPrintedLines(t, tables[1], "empty|No accounts.", "total|Total Liabilities|0.00")
			assertPrintedLines(t, tables[2], equity...)
		})
	}
	// The unsplit equity total already carries net income; a section total does not.
	plain := balanceSheet(5000, false)
	check("plain", plain, "detail|3000 — Capital|10.00", "detail|Net income (YTD)|40.00", "total|Total Equity|50.00")
	sectioned := balanceSheet(1000, true)
	check("sectioned", sectioned, "subsection|Owners", "nested|3000 — Capital|10.00", "subtotal|Total Owners|10.00",
		"detail|Net income (YTD)|40.00", "total|Total Equity|50.00")
	for _, report := range []Result{plain, sectioned} {
		assertPrintedLines(t, reportPrintTables(report)[3], "total|Total Liabilities & Equity|50.00")
	}

	prior := balanceSheet(5000, false)
	prior.Parameters.Prior = &Period{}
	prior.Tables = append(prior.Tables, Table{Key: "prior_assets", Label: "Prior Assets", Rows: []Row{
		accountRow("1000", "Bank", "balance_cents", 700), accountRow("1010", "Closed bank", "balance_cents", 200),
	}, Totals: map[string]any{"balance_cents": ledger.Cents(900)}})
	assertPrintedLines(t, reportPrintTables(prior)[0],
		"detail|1000 — Bank|50.00|7.00", "detail|1010 — Closed bank|0.00|2.00", "total|Total Assets|50.00|9.00")
}

func TestPrintedListsFollowTheBladeLayouts(t *testing.T) {
	labels := func(table Table) string {
		var out []string
		for _, column := range table.Columns {
			out = append(out, column.Label)
		}
		return strings.Join(out, "|")
	}
	open := onlyTable(t, reportPrintTables(Result{Key: "reports.open-bills", Tables: []Table{{
		Columns: []Column{{"type", "Type", Text}, {"bill_no", "Number", Text}, {"name", "Name", Text}, {"due_date", "Due date", Date}, {"days_overdue", "Days", Text}},
		Rows:    []Row{{Values: map[string]any{"type": "bill", "bill_no": "B1", "name": "Acme", "due_date": "2026-05-01", "days_overdue": 3}}},
		Totals:  map[string]any{"balance": ledger.Cents(500)},
	}}}))
	if labels(open) != "Bill|Vendor|Due" || open.Totals["bill_no"] != "1 open bills" {
		t.Errorf("open bills: %s %v", labels(open), open.Totals)
	}
	assertPrintedLines(t, open, "|B1|Acme|2026-05-01 (3d)")

	aging := Result{Key: "reports.ap-aging", Parameters: Parameters{View: "detail"}, Tables: []Table{
		{Key: "current", Label: "Current", Columns: []Column{{"doc_no", "Number", Text}, {"name", "Name", Text}, {"balance", "Balance", Cents}},
			Rows: []Row{{Values: map[string]any{"doc_no": "B1", "name": "Acme", "balance": ledger.Cents(500)}}}, Totals: map[string]any{"subtotal": ledger.Cents(500)}},
		{Key: "adjustments", Label: "Adjustments", Rows: []Row{{Values: map[string]any{"name": "Acme", "amount": ledger.Cents(-200)}}},
			Totals: map[string]any{"subtotal": ledger.Cents(-200), "grand_total": ledger.Cents(300)}},
	}}
	detail := onlyTable(t, reportPrintTables(aging))
	assertPrintedLines(t, detail, "section|Current", "|B1|Acme|5.00", "subtotal|Total Current|5.00",
		"section|Adjustments (credits, unapplied payments & ledger entries)", "|—|Acme|-2.00", "subtotal|Total adjustments|-2.00")
	if labels(detail) != "Bill #|Vendor|Balance" || detail.Totals["balance"] != ledger.Cents(300) {
		t.Errorf("aging: %s %v", labels(detail), detail.Totals)
	}

	statement := onlyTable(t, reportPrintTables(Result{Key: "reports.contact-statement", Tables: []Table{{
		Columns: []Column{{"date", "Date", Date}, {"running", "Balance", Cents}},
		Totals:  map[string]any{"opening": ledger.Cents(100), "closing": ledger.Cents(100)},
	}}}))
	assertPrintedLines(t, statement, "|Opening balance|1.00", "empty|No transactions in this range.")
	if statement.Totals["date"] != "Closing balance" || statement.Totals["running"] != ledger.Cents(100) {
		t.Errorf("statement closing = %v", statement.Totals)
	}

	form := onlyTable(t, reportPrintTables(Result{Key: "reports.form-1099", Tables: []Table{{
		Columns: []Column{{"name", "Vendor", Text}, {"tax_number", "Tax ID", Text}, {"meets_threshold", "Meets", Text}},
		Rows:    []Row{{Values: map[string]any{"name": "Small", "meets_threshold": false}}, {Values: map[string]any{"name": "Big", "tax_number": "12-3", "meets_threshold": true}}},
		Totals:  map[string]any{"threshold_cents": ledger.Cents(60000)},
	}}}))
	assertPrintedLines(t, form, "|Small (below $600.00)|—", "|Big|12-3")

	trial := onlyTable(t, reportPrintTables(Result{Key: "report-groups.trial-balance", Tables: []Table{
		{Label: "One Co", Rows: []Row{accountRow("1000", "Bank", "debit", 500)}, Totals: map[string]any{"debit": ledger.Cents(500)}},
		{Totals: map[string]any{"debit": ledger.Cents(500)}},
	}}))
	assertPrintedLines(t, trial, "section|One Co", "detail|1000 — Bank|5.00", "subtotal|Subtotal|5.00")
	if trial.Totals["label"] != "Total" {
		t.Errorf("trial total = %v", trial.Totals)
	}
}

func TestPrintedStatementMoney(t *testing.T) {
	for _, test := range []struct {
		cents              int64
		units, style, want string
	}{
		{123456, "", "", "$1,234.56"}, {-123456, "", "", "-$1,234.56"}, {-123456, "", "paren", "($1,234.56)"},
		{150, "whole", "", "$2"}, {149, "whole", "", "$1"}, {-150, "whole", "", "-$2"}, {-149, "whole", "", "-$1"}, {-30, "whole", "paren", "$0"},
		{123456789, "thousands", "", "$1,235"}, {-123456789, "thousands", "paren", "($1,235)"},
	} {
		if got := pdfReportMoney(exportAmount(test.cents), Parameters{NumberUnits: test.units, NegativeStyle: test.style}, "$"); got != test.want {
			t.Errorf("%d %s %s = %s, want %s", test.cents, test.units, test.style, got, test.want)
		}
	}
	if got := metricLabel("prior_net_income"); got != "Prior Net Income" {
		t.Errorf("prior metric label = %s", got)
	}
}

func TestPrintedCombinedIncomeStatementFollowsBlade(t *testing.T) {
	columns := combinedPrintTestColumns()
	report := Result{Key: "report-groups.income-statement", Tables: []Table{
		{Key: "income", Rows: []Row{combinedPrintTestRow("", "Sales", 10000, 6000)}},
		{Key: "cogs", Rows: []Row{combinedPrintTestRow("", "Materials", 4000, 2500)}},
		{Key: "expense_1", Label: "Overhead", Rows: []Row{combinedPrintTestRow("", "Rent", 1000, 500)},
			Totals: combinedPrintTestRow("", "", 1000, 500).Values},
		{Key: "summary", Columns: columns, Rows: []Row{
			combinedPrintTestRow("net_income", "Net Income", 5000, 3000),
			combinedPrintTestRow("gross_profit", "Gross Profit", 6000, 3500),
			combinedPrintTestRow("total_expense", "Total Expenses", 1000, 500),
			combinedPrintTestRow("total_income", "Total Income", 10000, 6000),
			combinedPrintTestRow("total_cogs", "Total Cost of Goods Sold", 4000, 2500),
		}},
	}}
	table := onlyTable(t, reportPrintTables(report))
	if !slices.Equal(table.Columns, columns) {
		t.Fatalf("columns = %v, want Line, East Co, West Co, Total", table.Columns)
	}
	assertPrintedLines(t, table,
		"section|Income", "detail|Sales|100.00|60.00|160.00", "subtotal|Total Income|100.00|60.00|160.00",
		"section|Cost of Goods Sold", "detail|Materials|40.00|25.00|65.00", "subtotal|Total Cost of Goods Sold|40.00|25.00|65.00", "subtotal|Gross Profit|60.00|35.00|95.00",
		"section|Expenses", "subsection|Overhead", "nested|Rent|10.00|5.00|15.00", "subtotal|Total Overhead|10.00|5.00|15.00", "subtotal|Total Expenses|10.00|5.00|15.00",
		"total|Net Income|50.00|30.00|80.00")
	report.Tables[1].Rows = nil
	if got := strings.Join(printedLines(onlyTable(t, reportPrintTables(report))), "\n"); strings.Contains(got, "Gross Profit") || strings.Contains(got, "Cost of Goods Sold") {
		t.Errorf("empty COGS section printed:\n%s", got)
	}
}

func TestPrintedCombinedBalanceSheetFollowsBlade(t *testing.T) {
	report := Result{Key: "report-groups.balance-sheet", Tables: []Table{
		{Key: "current_asset_1", pdfGroup: "assets", Label: "Deposits", Rows: []Row{combinedPrintTestRow("", "Receipts", 5000, 2000)},
			Totals: combinedPrintTestRow("", "", 5000, 2000).Values},
		{Key: "current_asset", pdfGroup: "assets", Label: "current asset", Rows: []Row{combinedPrintTestRow("", "Prepaid", 2000, 1000)},
			Totals: combinedPrintTestRow("", "", 2000, 1000).Values},
		{Key: "liability", pdfGroup: "liabilities", Label: "liability"},
		{Key: "equity", pdfGroup: "equity", Label: "equity", Rows: []Row{combinedPrintTestRow("", "Capital", 4200, 1750)},
			Totals: combinedPrintTestRow("", "", 4200, 1750).Values},
		{Key: "summary", Columns: combinedPrintTestColumns(), Rows: []Row{
			combinedPrintTestRow("total_assets", "Total Assets", 7000, 3000),
			combinedPrintTestRow("total_liabilities", "Total Liabilities", 0, 0),
			combinedPrintTestRow("total_equity", "Total Equity", 4200, 1750),
			combinedPrintTestRow("retained_earnings_prior", "Retained earnings (prior years)", 2000, 1000),
			combinedPrintTestRow("net_income_ytd", "Net income (YTD)", 300, 250),
			combinedPrintTestRow("total_le", "Total Liabilities & Equity", 6500, 3000),
		}},
	}}
	tables := reportPrintTables(report)
	if len(tables) != 4 {
		t.Fatalf("printed %d tables, want assets, liabilities, equity, and footer", len(tables))
	}
	assertPrintedLines(t, tables[0], "group|Current Asset", "subsection|Deposits", "nested|Receipts|50.00|20.00|70.00",
		"subtotal|Total Deposits|50.00|20.00|70.00", "detail|Prepaid|20.00|10.00|30.00",
		"subtotal|Total Current Asset|70.00|30.00|100.00", "total|Total Assets|70.00|30.00|100.00")
	assertPrintedLines(t, tables[1], "empty|No accounts.", "total|Total Liabilities|0.00|0.00|0.00")
	assertPrintedLines(t, tables[2], "group|Equity", "detail|Capital|42.00|17.50|59.50",
		"italic|Retained earnings (prior years)|20.00|10.00|30.00", "italic|Net income (YTD)|3.00|2.50|5.50",
		"total|Total Equity|65.00|30.00|95.00")
	assertPrintedLines(t, tables[3], "total|Total Liabilities & Equity|65.00|30.00|95.00", "warning|Out of balance — difference 5.00.")
	if tables[2].Columns[0].Label != "Equity" || tables[3].Columns[1].Label != "" {
		t.Fatalf("equity and footer headers = %v and %v", tables[2].Columns, tables[3].Columns)
	}
}

func TestPrintedCombinedCashFlowFollowsBlade(t *testing.T) {
	report := Result{Key: "report-groups.cash-flow", Tables: []Table{
		{Key: "investing_2", Label: "Capital projects", Rows: []Row{combinedPrintTestRow("", "Equipment", -1500, -500)},
			Totals: combinedPrintTestRow("", "", -1500, -500).Values},
		{Key: "summary", Columns: combinedPrintTestColumns(), Rows: []Row{
			combinedPrintTestRow("net_income", "Net Income", 1000, 2000),
			combinedPrintTestRow("total_operating", "Net cash from operating activities", 1000, 2000),
			combinedPrintTestRow("total_investing", "Net cash from investing activities", -1500, -500),
			combinedPrintTestRow("total_financing", "Net cash from financing activities", 0, 0),
			combinedPrintTestRow("net_change", "Net change in cash", -500, 1500),
			combinedPrintTestRow("cash_beginning", "Cash at beginning of period", 6000, 2000),
			combinedPrintTestRow("cash_ending", "Cash at end of period", 5500, 3500),
		}},
	}}
	assertPrintedLines(t, onlyTable(t, reportPrintTables(report)),
		"section|Operating Activities", "detail|Net income|10.00|20.00|30.00", "subtotal|Net cash from Operating Activities|10.00|20.00|30.00",
		"section|Investing Activities", "subsection|Capital projects", "nested|Equipment|-15.00|-5.00|-20.00",
		"subtotal|Total Capital projects|-15.00|-5.00|-20.00", "subtotal|Net cash from Investing Activities|-15.00|-5.00|-20.00",
		"section|Financing Activities", "subtotal|Net cash from Financing Activities|0.00|0.00|0.00",
		"total|Net change in cash|-5.00|15.00|10.00", "footer|Cash at beginning of period|60.00|20.00|80.00", "footer|Cash at end of period|55.00|35.00|90.00")
}

func combinedPrintTestColumns() []Column {
	return []Column{{"label", "Line", Text}, {"company_east", "East Co", Cents}, {"company_west", "West Co", Cents}, {"total", "Total", Cents}}
}

func combinedPrintTestRow(key, label string, east, west ledger.Cents) Row {
	row := Row{Values: map[string]any{"label": label, "company_east": east, "company_west": west, "total": east + west}}
	if key == "" {
		row.Values["name"] = label
		delete(row.Values, "label")
	} else {
		row.Values["name"] = key
	}
	return row
}

func TestPrintedAgingLeavesRoomForWholeWords(t *testing.T) {
	pdf, width := newReportPDF()
	pdf.SetFont("Go", "", 9.5)
	summary := []Column{{"name", "Contact", Text}, {"current", "Current", Cents}, {"b1_30", "1–30", Cents}, {"b31_60", "31–60", Cents}, {"b61_90", "61–90", Cents}, {"b90_plus", "90+", Cents}, {"total", "Total", Cents}}
	detail := []Column{{"doc_no", "Document", Text}, {"name", "Contact", Text}, {"doc_date", "Date", Date}, {"due_date", "Due", Date}, {"days_overdue", "Days overdue", Integer}, {"balance", "Balance", Cents}}
	for _, key := range []string{"reports.ar-aging", "reports.ap-aging"} {
		for _, view := range []struct {
			name      string
			columns   []Column
			nameIndex int
		}{{"summary", summary, 0}, {"detail", detail, 1}} {
			t.Run(key+"/"+view.name, func(t *testing.T) {
				const longWord = "Featherstonehaugh-Worthington"
				widths := reportColumnWidths(width, key, view.columns)
				got := pdf.SplitText(longWord+" Featherstonehaugh Consulting", widths[view.nameIndex])
				want := []string{longWord, "Featherstonehaugh Consulting"}
				if !slices.Equal(got, want) {
					t.Errorf("wrapped contact = %q, want %q", got, want)
				}
				for i, col := range view.columns {
					if col.Type == Date && len(pdf.SplitText("2026-11-30", widths[i])) != 1 {
						t.Errorf("%s column wraps a date", col.Key)
					}
				}
			})
		}
	}
}

func TestPrintedGeneratedTimeMatchesLaravel(t *testing.T) {
	local := time.FixedZone("server", 3*3600)
	now := time.Date(2026, 11, 30, 5, 34, 0, 0, local)
	company := core.NewRecord(core.NewBaseCollection("companies"))
	company.Set("timezone", "America/Los_Angeles")
	engine := NewEngine(nil, map[string]Builder{
		"reports.ap-aging": func(context.Context, core.App, *access.AuthorizedTenant, Parameters) ([]Table, error) {
			return nil, nil
		},
	})
	report, err := engine.RunAuthorized(context.Background(), nil, &access.AuthorizedTenant{Company: company}, "reports.ap-aging", nil, now, true)
	if err != nil {
		t.Fatal(err)
	}
	if got := reportGeneratedLabel(report, now); got != "2026-11-29 18:34" {
		t.Errorf("Pacific company stamp = %q, want 2026-11-29 18:34", got)
	}
	if got := reportGeneratedLabel(Result{Key: "report-groups.income-statement"}, now); got != "2026-11-30 02:34" {
		t.Errorf("unbound group stamp = %q, want 2026-11-30 02:34", got)
	}
}

func TestPrintedCombinedStatementsKeepPriorPeriodAndSignsApart(t *testing.T) {
	income := Result{Key: "report-groups.income-statement", Parameters: Parameters{Prior: &Period{}}, Tables: []Table{
		{Key: "income", Rows: []Row{combinedPrintTestRow("", "Sales", 100, 200)}},
		{Key: "summary", Columns: combinedPrintTestColumns(), Rows: []Row{
			combinedPrintTestRow("total_income", "Total Income", 100, 200), combinedPrintTestRow("net_income", "Net Income", 100, 200),
			combinedPrintTestRow("prior_total_income", "Prior Total Income", 50, 60), combinedPrintTestRow("prior_net_income", "Prior Net Income", 50, 60),
		}},
	}}
	tables := reportPrintTables(income)
	if len(tables) != 2 || tables[1].Label != "Prior period" {
		t.Fatalf("income statement with a prior period printed %d tables", len(tables))
	}
	assertPrintedLines(t, tables[1], "subtotal|Prior Total Income|0.50|0.60|1.10", "total|Prior Net Income|0.50|0.60|1.10")

	block := func(key, group, label string, east ledger.Cents) Table {
		return Table{Key: key, pdfGroup: group, Label: label, Rows: []Row{combinedPrintTestRow("", label+" account", east, 0)},
			Totals: combinedPrintTestRow("", "", east, 0).Values}
	}
	balance := Result{Key: "report-groups.balance-sheet", Tables: []Table{
		block("bank", "assets", "bank", 300), block("fixed_asset", "assets", "fixed asset", 200), block("liability", "liabilities", "liability", 600),
		{Key: "summary", Columns: combinedPrintTestColumns(), Rows: []Row{
			combinedPrintTestRow("total_assets", "Total Assets", 500, 0), combinedPrintTestRow("total_liabilities", "Total Liabilities", 600, 0),
			combinedPrintTestRow("total_equity", "Total Equity", 0, 0), combinedPrintTestRow("retained_earnings_prior", "Retained earnings (prior years)", 0, 0),
			combinedPrintTestRow("net_income_ytd", "Net income (YTD)", 40, 0), combinedPrintTestRow("total_le", "Total Liabilities & Equity", 640, 0),
		}},
	}}
	// Printing twice gives the same figures: the report itself is not changed.
	for range 2 {
		tables = reportPrintTables(balance)
		assertPrintedLines(t, tables[0], "group|Bank", "detail|bank account|3.00|0.00|3.00", "group|Fixed Asset", "detail|fixed asset account|2.00|0.00|2.00",
			"total|Total Assets|5.00|0.00|5.00")
		assertPrintedLines(t, tables[2], "empty|No accounts.", "italic|Net income (YTD)|0.40|0.00|0.40", "total|Total Equity|0.40|0.00|0.40")
		assertPrintedLines(t, tables[3], "total|Total Liabilities & Equity|6.40|0.00|6.40", "warning|Out of balance — difference 1.40.")
	}
}
