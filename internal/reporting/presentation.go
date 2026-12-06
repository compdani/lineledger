package reporting

import (
	"fmt"
	"maps"
	"strings"
	"unicode"

	"github.com/compdani/lineledger/internal/ledger"
)

func metricLabel(key string) string {
	base, prior := strings.CutPrefix(key, "prior_")
	label := ""
	switch base {
	case "total_income":
		label = "Total Income"
	case "total_assets":
		label = "Total Assets"
	case "total_liabilities":
		label = "Total Liabilities"
	case "total_equity":
		label = "Total Equity"
	case "total_cogs":
		label = "Total Cost of Goods Sold"
	case "total_expense":
		label = "Total Expenses"
	case "gross_profit":
		label = "Gross Profit"
	case "net_income":
		label = "Net Income"
	case "net_income_ytd":
		label = "Net income (YTD)"
	case "total_operating", "total_investing", "total_financing":
		label = "Net cash from " + strings.TrimPrefix(base, "total_") + " activities"
	case "net_change":
		label = "Net change in cash"
	case "cash_beginning":
		label = "Cash at beginning of period"
	case "cash_ending":
		label = "Cash at end of period"
	case "total_le":
		label = "Total Liabilities & Equity"
	default:
		words := strings.NewReplacer("_cents", "", "_", " ").Replace(base)
		if words != "" {
			runes := []rune(words)
			runes[0] = unicode.ToUpper(runes[0])
			label = string(runes)
		}
	}
	if prior {
		return "Prior " + label
	}
	return label
}

func usesStatementNumberFormat(key string) bool {
	switch key {
	case "reports.income-statement", "reports.statement-of-operations", "reports.balance-sheet",
		"reports.statement-of-financial-position", "reports.cash-flow", "reports.trial-balance":
		return true
	}
	return false
}

func pdfReportMoney(amount exportAmount, p Parameters, symbol string) string {
	cents := int64(amount)
	value := DocumentMoney(cents)
	divisor := int64(0)
	switch p.NumberUnits {
	case "whole":
		divisor = 100
	case "thousands":
		divisor = 100_000
	}
	if divisor != 0 {
		whole, remainder := cents/divisor, cents%divisor
		if remainder >= divisor/2 {
			whole++
		} else if remainder <= -divisor/2 {
			whole--
		}
		value = strings.TrimSuffix(DocumentMoney(whole*100), ".00")
	}
	digits := strings.TrimPrefix(value, "-")
	if digits == value {
		return symbol + value
	}
	if p.NegativeStyle == "paren" {
		return "(" + symbol + digits + ")"
	}
	return "-" + symbol + digits
}

func reportAmount(value any) ledger.Cents {
	switch value := value.(type) {
	case ledger.Cents:
		return value
	case int64:
		return ledger.Cents(value)
	default:
		return 0
	}
}

func reportPercent(value, prior ledger.Cents) string {
	if prior == 0 {
		return ""
	}
	return fmt.Sprintf("%.1f%%", float64(value-prior)/float64(max(prior, -prior))*100)
}

func reportExportTables(report Result) []Table {
	switch report.Key {
	case "reports.income-statement", "reports.statement-of-operations", "reports.cash-flow":
		if len(report.Tables) > 0 && report.Tables[len(report.Tables)-1].Key == "summary" {
			table := printStatementTable(report)
			table.Label = reportTitle(report)
			table.Columns = []Column{{"section", "Section", Text}, {"code", "Code", Text}, {"name", "Account", Text}, {"current", "Amount", Cents}}
			if report.Parameters.Prior != nil {
				table.Columns[3].Label = "Current"
				table.Columns = append(table.Columns, Column{"prior", "Prior", Cents}, Column{"change", "Change", Cents}, Column{"change_pct", "% Change", Text})
			}
			for i, row := range table.Rows {
				values := maps.Clone(row.Values)
				switch row.pdfStyle {
				case "section":
					values["section"] = strings.ToUpper(fmt.Sprint(values["label"]))
				case "detail", "nested":
					if values["name"] == nil {
						values["name"] = values["label"]
					}
				default:
					values["name"] = values["label"]
				}
				if current, ok := values["current"].(ledger.Cents); ok && report.Parameters.Prior != nil {
					prior := reportAmount(values["prior"])
					values["change"] = current - prior
					values["change_pct"] = reportPercent(current, prior)
				}
				table.Rows[i].Values = values
			}
			return []Table{table}
		}
	}
	return report.Tables
}
