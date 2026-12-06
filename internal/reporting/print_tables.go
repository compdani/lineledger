package reporting

import (
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/compdani/lineledger/internal/ledger"
	"golang.org/x/text/cases"
	"golang.org/x/text/language"
)

func reportPrintTables(report Result) []Table {
	switch report.Key {
	case "reports.income-statement", "reports.statement-of-operations", "reports.cash-flow":
		if len(report.Tables) > 0 && report.Tables[len(report.Tables)-1].Key == "summary" {
			return []Table{printStatementTable(report)}
		}
	case "reports.balance-sheet", "reports.statement-of-financial-position":
		if len(report.Tables) > 0 {
			return printBalanceTables(report)
		}
	case "reports.contact-statement":
		if len(report.Tables) > 0 {
			return []Table{printContactStatement(report.Tables[0])}
		}
	case "report-groups.trial-balance":
		if len(report.Tables) > 1 {
			return []Table{printCombinedTrial(report.Tables)}
		}
	case "report-groups.income-statement", "report-groups.cash-flow", "report-groups.balance-sheet":
		if len(report.Tables) > 0 && report.Tables[len(report.Tables)-1].Key == "summary" {
			return printCombinedStatements(report)
		}
	case "reports.transactions":
		if len(report.Tables) > 0 {
			t := report.Tables[0]
			t.Columns = withoutColumns(t.Columns, "group")
			return []Table{t}
		}
	case "reports.open-invoices", "reports.open-bills":
		if len(report.Tables) > 0 {
			return []Table{printOpenDocuments(report, report.Tables[0])}
		}
	case "reports.form-1099":
		if len(report.Tables) > 0 {
			t := report.Tables[0]
			t.Columns = withoutColumns(t.Columns, "meets_threshold")
			t.Rows = slices.Clone(t.Rows)
			t.Totals = maps.Clone(t.Totals)
			for i, row := range t.Rows {
				row.Values = maps.Clone(row.Values)
				if row.Values["meets_threshold"] == false {
					threshold := DocumentMoney(int64(reportAmount(t.Totals["threshold_cents"])))
					row.Values["name"] = fmt.Sprintf("%s (below $%s)", row.Values["name"], threshold)
				}
				if row.Values["tax_number"] == nil {
					row.Values["tax_number"] = "—"
				}
				t.Rows[i] = row
			}
			if len(t.Rows) == 0 {
				t.Totals = nil
			} else {
				t.Totals["name"] = fmt.Sprintf("Total (%d)", len(t.Rows))
			}
			return []Table{t}
		}
	case "reports.ar-aging", "reports.ap-aging":
		if len(report.Tables) > 0 {
			return []Table{printAging(report)}
		}
	}
	return report.Tables
}

func withoutColumns(columns []Column, keys ...string) []Column {
	return slices.DeleteFunc(slices.Clone(columns), func(col Column) bool { return slices.Contains(keys, col.Key) })
}

func printStatementTable(report Result) Table {
	table := newTable("statement", Column{"label", "Account", Text}, Column{"current", "Current", Cents})
	if report.Parameters.Prior != nil {
		table.Columns = append(table.Columns, Column{"prior", "Prior", Cents})
	}
	summary := report.Tables[len(report.Tables)-1]
	metrics := make(map[string]Row, len(summary.Rows))
	for _, row := range summary.Rows {
		key, _ := row.Values["metric"].(string)
		metrics[key] = row
	}
	cashFlow := report.Key == "reports.cash-flow"
	sections := []string{"income", "cogs", "expense"}
	if cashFlow {
		sections = []string{"operating", "investing", "financing"}
	}
	appendMetric := func(key, style string) {
		if row, exists := metrics[key]; exists {
			row.pdfStyle = style
			table.Rows = append(table.Rows, row)
		}
	}
	for _, section := range sections {
		main := Table{}
		for _, source := range report.Tables {
			if source.Key == section {
				main = source
				break
			}
		}
		var details []Table
		for _, source := range report.Tables {
			if len(source.Rows) > 0 && (source.Key == section || strings.HasPrefix(source.Key, section+"_section_")) {
				details = append(details, source)
			}
		}
		if len(details) == 0 && !cashFlow {
			continue
		}
		table.Rows = append(table.Rows, printLabel(main.Label, "section"))
		if cashFlow && section == "operating" {
			appendMetric("net_income", "detail")
		}
		for _, detail := range details {
			nested := detail.Key != section
			style := "detail"
			if nested {
				table.Rows = append(table.Rows, printLabel(detail.Label, "subsection"))
				style = "nested"
			}
			for _, row := range detail.Rows {
				table.Rows = append(table.Rows, printAccount(row, style))
			}
			if nested {
				table.Rows = append(table.Rows, printTotal(detail.Label, detail.Totals, "subtotal"))
			}
		}
		appendMetric("total_"+section, "subtotal")
		if section == "cogs" {
			appendMetric("gross_profit", "subtotal")
		}
	}
	if cashFlow {
		appendMetric("net_change", "subtotal")
		appendMetric("cash_beginning", "")
		appendMetric("cash_ending", "total")
	} else {
		appendMetric("net_income", "total")
	}
	return table
}

func printBalanceTables(report Result) []Table {
	type balanceSection struct {
		label          string
		current, prior []Table
	}
	sections := map[string]*balanceSection{
		"assets": {label: "Assets"}, "liabilities": {label: "Liabilities"}, "equity": {label: "Equity"},
	}
	var income, priorIncome Row
	for _, source := range report.Tables {
		base, prior := strings.CutPrefix(source.Key, "prior_")
		sectionKey, _, _ := strings.Cut(base, "_section_")
		section, ok := sections[sectionKey]
		if !ok {
			if base == "summary" && len(source.Rows) > 0 {
				if prior {
					priorIncome = source.Rows[0]
				} else {
					income = source.Rows[0]
				}
			}
			continue
		}
		if prior {
			section.prior = append(section.prior, source)
		} else {
			section.current = append(section.current, source)
			if base == sectionKey {
				section.label = source.Label
			}
		}
	}
	var tables []Table
	var liabilitiesAndEquity, priorLiabilitiesAndEquity ledger.Cents
	for _, key := range []string{"assets", "liabilities", "equity"} {
		section := sections[key]
		table := newTable(key, Column{"label", section.label, Text}, Column{"current", "", Cents})
		if report.Parameters.Prior != nil {
			table.Columns[1].Label = "Current"
			table.Columns = append(table.Columns, Column{"prior", "Prior", Cents})
		}
		groups := map[string]Table{}
		var order []string
		add := func(sources []Table, amount string) {
			for _, source := range sources {
				groupKey := strings.TrimPrefix(source.Key, "prior_")
				group, exists := groups[groupKey]
				if !exists {
					group = newTable(groupKey)
					group.Label = strings.TrimPrefix(source.Label, "Prior ")
					order = append(order, groupKey)
				}
				index := make(map[any]int, len(group.Rows))
				for i, row := range group.Rows {
					index[row.Values["label"]] = i
				}
				for _, row := range source.Rows {
					projected := printAccount(row, "detail")
					projected.Values[amount] = row.Values["balance_cents"]
					label := projected.Values["label"]
					if i, ok := index[label]; ok {
						group.Rows[i].Values[amount] = projected.Values[amount]
					} else {
						index[label] = len(group.Rows)
						group.Rows = append(group.Rows, projected)
					}
				}
				if group.Totals == nil {
					group.Totals = map[string]any{}
				}
				group.Totals[amount] = source.Totals["balance_cents"]
				groups[groupKey] = group
			}
		}
		add(section.current, "current")
		add(section.prior, "prior")
		var total, priorTotal ledger.Cents
		var nestedCurrent, nestedPrior bool
		for _, groupKey := range order {
			group := groups[groupKey]
			nested := groupKey != key
			if nested {
				table.Rows = append(table.Rows, printLabel(group.Label, "subsection"))
				nestedCurrent = nestedCurrent || group.Totals["current"] != nil
				nestedPrior = nestedPrior || group.Totals["prior"] != nil
			}
			for _, row := range group.Rows {
				row.Values["current"] = reportAmount(row.Values["current"])
				row.Values["prior"] = reportAmount(row.Values["prior"])
				if nested {
					row.pdfStyle = "nested"
				}
				table.Rows = append(table.Rows, row)
			}
			value, prior := reportAmount(group.Totals["current"]), reportAmount(group.Totals["prior"])
			if nested {
				table.Rows = append(table.Rows, printTotal(group.Label, map[string]any{"current": value, "prior": prior}, "subtotal"))
			}
			total, priorTotal = total+value, priorTotal+prior
		}
		if len(table.Rows) == 0 {
			table.Rows = append(table.Rows, printLabel("No accounts.", "empty"))
		}
		if key == "equity" {
			current, prior := reportAmount(income.Values["value_cents"]), reportAmount(priorIncome.Values["value_cents"])
			if current != 0 || prior != 0 {
				label := metricLabel("net_income_ytd")
				if section.label == "Net Assets" {
					label = nonprofitNetIncomeLabel
				}
				// Unsplit for-profit equity totals already include net income.
				if section.label == "Net Assets" || nestedCurrent {
					total += current
				}
				if section.label == "Net Assets" || nestedPrior {
					priorTotal += prior
				}
				table.Rows = append(table.Rows, Row{pdfStyle: "detail", Values: map[string]any{"label": label, "current": current, "prior": prior}})
			}
		}
		table.Rows = append(table.Rows, printTotal(section.label, map[string]any{"current": total, "prior": priorTotal}, "total"))
		tables = append(tables, table)
		if key != "assets" {
			liabilitiesAndEquity += total
			priorLiabilitiesAndEquity += priorTotal
		}
	}
	last := newTable("liabilities_and_equity", tables[0].Columns...)
	last.Columns = slices.Clone(last.Columns)
	for i := range last.Columns {
		last.Columns[i].Label = ""
	}
	label := "Liabilities & Equity"
	if sections["equity"].label == "Net Assets" {
		label = "Liabilities & Net Assets"
	}
	last.Rows = append(last.Rows, printTotal(label, map[string]any{"current": liabilitiesAndEquity, "prior": priorLiabilitiesAndEquity}, "total"))
	return append(tables, last)
}

func printLabel(label, style string) Row {
	return Row{pdfStyle: style, Values: map[string]any{"label": label}}
}

func printAccount(row Row, style string) Row {
	row.Values = maps.Clone(row.Values)
	name, _ := row.Values["name"].(string)
	if code, _ := row.Values["code"].(string); code != "" {
		name = code + " — " + name
	}
	row.Values["label"] = name
	row.pdfStyle = style
	return row
}

func printTotal(label string, totals map[string]any, style string) Row {
	values := map[string]any{"label": "Total " + label}
	maps.Copy(values, totals)
	return Row{pdfStyle: style, Values: values}
}

func printCombinedStatements(report Result) []Table {
	summary := report.Tables[len(report.Tables)-1]
	columns := slices.Clone(summary.Columns)
	metrics := make(map[string]Row, len(summary.Rows))
	for _, row := range summary.Rows {
		key, _ := row.Values["name"].(string)
		metrics[key] = row
	}
	sources := report.Tables[:len(report.Tables)-1]
	if report.Key == "report-groups.balance-sheet" {
		return printCombinedBalance(sources, columns, metrics)
	}
	cashFlow := report.Key == "report-groups.cash-flow"
	sections := []string{"income", "cogs", "expense"}
	if cashFlow {
		sections = []string{"operating", "investing", "financing"}
	}
	table := newTable("statement", columns...)
	for _, section := range sections {
		var details []Table
		for _, source := range sources {
			if len(source.Rows) > 0 && (source.Key == section || combinedPrintAnchor(source.Key) == section) {
				details = append(details, source)
			}
		}
		if !cashFlow && len(details) == 0 {
			continue
		}
		heading := strings.TrimPrefix(metricLabel("total_"+section), "Total ")
		if cashFlow {
			heading = cases.Title(language.English).String(section) + " Activities"
		}
		table.Rows = append(table.Rows, printLabel(heading, "section"))
		if section == "operating" {
			row := combinedPrintMetric(metrics["net_income"], "detail", "Net income")
			table.Rows = append(table.Rows, row)
		}
		for _, source := range details {
			appendCombinedPrintBlock(&table, source, source.Key != section)
		}
		label := ""
		if cashFlow {
			label = "Net cash from " + heading
		}
		table.Rows = append(table.Rows, combinedPrintMetric(metrics["total_"+section], "subtotal", label))
		if section == "cogs" {
			table.Rows = append(table.Rows, combinedPrintMetric(metrics["gross_profit"], "subtotal", ""))
		}
	}
	if cashFlow {
		table.Rows = append(table.Rows,
			combinedPrintMetric(metrics["net_change"], "total", ""),
			combinedPrintMetric(metrics["cash_beginning"], "footer", ""),
			combinedPrintMetric(metrics["cash_ending"], "footer", ""))
	} else {
		table.Rows = append(table.Rows, combinedPrintMetric(metrics["net_income"], "total", ""))
	}
	tables := []Table{table}
	if report.Parameters.Prior != nil && !cashFlow {
		prior := newTable("prior", columns...)
		prior.Label = "Prior period"
		for _, key := range []string{"prior_total_income", "prior_total_cogs", "prior_gross_profit", "prior_total_expense", "prior_net_income"} {
			if row, ok := metrics[key]; ok {
				style := "subtotal"
				if key == "prior_net_income" {
					style = "total"
				}
				prior.Rows = append(prior.Rows, combinedPrintMetric(row, style, ""))
			}
		}
		if len(prior.Rows) > 0 {
			tables = append(tables, prior)
		}
	}
	return tables
}

// A configured section key is the anchor followed by a numeric section index.
func combinedPrintAnchor(key string) string {
	if i := strings.LastIndexByte(key, '_'); i >= 0 {
		if _, err := strconv.Atoi(key[i+1:]); err == nil {
			return key[:i]
		}
	}
	return key
}

func appendCombinedPrintBlock(table *Table, source Table, nested bool) {
	style := "detail"
	if nested {
		table.Rows = append(table.Rows, printLabel(source.Label, "subsection"))
		style = "nested"
	}
	for _, row := range source.Rows {
		table.Rows = append(table.Rows, printAccount(row, style))
	}
	if nested {
		table.Rows = append(table.Rows, printTotal(source.Label, source.Totals, "subtotal"))
	}
}

func combinedPrintMetric(row Row, style, label string) Row {
	row.pdfStyle = style
	if label != "" {
		values := map[string]any{}
		maps.Copy(values, row.Values)
		row.Values = values
		row.Values["label"] = label
	}
	return row
}

func printCombinedBalance(sources []Table, columns []Column, metrics map[string]Row) []Table {
	assets := metrics["total_assets"]
	equity := metrics["total_equity"]
	priorEarnings := metrics["retained_earnings_prior"]
	ytdIncome := metrics["net_income_ytd"]
	liabilitiesAndEquity := metrics["total_le"]
	var tables []Table
	for _, section := range []struct{ key, title string }{
		{"assets", "Assets"},
		{"liabilities", "Liabilities"},
		{"equity", strings.TrimPrefix(fmt.Sprint(equity.Values["label"]), "Total ")},
	} {
		table := newTable(section.key, columns...)
		table.Columns = slices.Clone(table.Columns)
		table.Columns[0].Label = section.title
		for _, parent := range sources {
			if parent.pdfGroup != section.key || combinedPrintAnchor(parent.Key) != parent.Key {
				continue
			}
			var blocks []Table
			for _, source := range sources {
				if source.pdfGroup == section.key && combinedPrintAnchor(source.Key) == parent.Key && len(source.Rows) > 0 {
					blocks = append(blocks, source)
				}
			}
			if len(blocks) == 0 {
				continue
			}
			label := cases.Title(language.English).String(parent.Label)
			table.Rows = append(table.Rows, printLabel(label, "group"))
			totals := map[string]any{}
			hasSection := false
			for _, block := range blocks {
				nested := block.Key != parent.Key
				hasSection = hasSection || nested
				appendCombinedPrintBlock(&table, block, nested)
				for _, column := range columns[1:] {
					totals[column.Key] = reportAmount(totals[column.Key]) + reportAmount(block.Totals[column.Key])
				}
			}
			if hasSection {
				table.Rows = append(table.Rows, printTotal(label, totals, "subtotal"))
			}
		}
		if len(table.Rows) == 0 {
			table.Rows = append(table.Rows, printLabel("No accounts.", "empty"))
		}
		total := combinedPrintMetric(metrics["total_"+section.key], "total", "")
		if section.key == "equity" {
			total = combinedPrintMetric(total, "total", "Total "+section.title)
			for _, row := range []Row{priorEarnings, ytdIncome} {
				nonzero := false
				for _, column := range columns[1:] {
					amount := reportAmount(row.Values[column.Key])
					nonzero = nonzero || amount != 0
					total.Values[column.Key] = reportAmount(total.Values[column.Key]) + amount
				}
				if nonzero {
					table.Rows = append(table.Rows, combinedPrintMetric(row, "italic", ""))
				}
			}
		}
		table.Rows = append(table.Rows, total)
		tables = append(tables, table)
	}
	footer := newTable("liabilities_and_equity", slices.Clone(columns)...)
	for i := range footer.Columns {
		footer.Columns[i].Label = ""
	}
	footer.Rows = append(footer.Rows, combinedPrintMetric(liabilitiesAndEquity, "total", ""))
	difference := reportAmount(assets.Values["total"]) - reportAmount(liabilitiesAndEquity.Values["total"])
	if difference != 0 {
		footer.Rows = append(footer.Rows, printLabel("Out of balance — difference "+DocumentMoney(int64(max(difference, -difference)))+".", "warning"))
	}
	return append(tables, footer)
}

func printOpenDocuments(report Result, table Table) Table {
	table.Columns = withoutColumns(table.Columns, "type", "days_overdue")
	for i, col := range table.Columns {
		switch col.Key {
		case "invoice_no":
			table.Columns[i].Label = "Invoice"
		case "bill_no":
			table.Columns[i].Label = "Bill"
		case "name":
			table.Columns[i].Label = "Customer"
			if report.Key == "reports.open-bills" {
				table.Columns[i].Label = "Vendor"
			}
		case "due_date":
			table.Columns[i].Label = "Due"
		}
	}
	table.Rows = slices.Clone(table.Rows)
	for i, row := range table.Rows {
		row.Values = maps.Clone(row.Values)
		due, _ := row.Values["due_date"].(string)
		if due == "" {
			due = "—"
		}
		if days, ok := row.Values["days_overdue"].(int); ok && days > 0 {
			due += fmt.Sprintf(" (%dd)", days)
		}
		row.Values["due_date"] = due
		table.Rows[i] = row
	}
	if len(table.Rows) == 0 {
		table.Totals = nil
	} else {
		table.Totals = maps.Clone(table.Totals)
		label := "invoices"
		if report.Key == "reports.open-bills" {
			label = "bills"
		}
		table.Totals[table.Columns[0].Key] = fmt.Sprintf("%d open %s", len(table.Rows), label)
	}
	return table
}

func printAging(report Result) Table {
	entity, document := "Customer", "Invoice #"
	if report.Key == "reports.ap-aging" {
		entity, document = "Vendor", "Bill #"
	}
	table := report.Tables[0]
	table.Columns = slices.Clone(table.Columns)
	for i, column := range table.Columns {
		switch column.Key {
		case "name":
			table.Columns[i].Label = entity
		case "doc_no":
			table.Columns[i].Label = document
		}
	}
	if report.Parameters.View != "detail" {
		return table
	}
	table.Label, table.Rows, table.Totals = "", nil, nil
	for _, bucket := range report.Tables {
		if len(bucket.Rows) == 0 {
			continue
		}
		title := bucket.Label
		if bucket.Key == "adjustments" {
			title = "Adjustments (credits, unapplied payments & ledger entries)"
		}
		table.Rows = append(table.Rows, Row{pdfStyle: "section", Values: map[string]any{"doc_no": title}})
		for _, row := range bucket.Rows {
			if bucket.Key == "adjustments" {
				row = Row{Values: map[string]any{"doc_no": "—", "name": row.Values["name"], "balance": row.Values["amount"]}}
			}
			table.Rows = append(table.Rows, row)
		}
		if bucket.Key == "adjustments" {
			title = "adjustments"
		}
		table.Rows = append(table.Rows, Row{pdfStyle: "subtotal", Values: map[string]any{
			"doc_no": "Total " + title, "balance": bucket.Totals["subtotal"],
		}})
	}
	if len(table.Rows) > 0 {
		table.Totals = map[string]any{"doc_no": "Grand total", "balance": report.Tables[len(report.Tables)-1].Totals["grand_total"]}
	}
	return table
}

func printContactStatement(table Table) Table {
	table.Columns = withoutColumns(table.Columns, "customer_po")
	if table.Totals["kind"] == "ar" {
		showRep := slices.ContainsFunc(table.Rows, func(row Row) bool {
			rep, _ := row.Values["sales_rep"].(string)
			return rep != ""
		})
		if !showRep {
			table.Columns = withoutColumns(table.Columns, "sales_rep")
		}
	}
	for i, column := range table.Columns {
		switch column.Key {
		case "doc_no":
			table.Columns[i].Label = "Doc #"
		case "running":
			table.Columns[i].Label = "Running"
		}
	}
	rows := []Row{{Values: map[string]any{"date": "Opening balance", "running": table.Totals["opening"]}}}
	rows = append(rows, table.Rows...)
	if len(table.Rows) == 0 {
		rows = append(rows, Row{pdfStyle: "empty", Values: map[string]any{"date": "No transactions in this range."}})
	} else {
		rows = append(rows, Row{pdfStyle: "subtotal", Values: map[string]any{
			"date": "Period totals", "debit": table.Totals["period_debit"], "credit": table.Totals["period_credit"],
		}})
	}
	table.Label = ""
	table.Rows = rows
	table.Totals = map[string]any{"date": "Closing balance", "running": table.Totals["closing"]}
	return table
}

func printCombinedTrial(tables []Table) Table {
	table := newTable("trial_balance", Column{"label", "Account", Text}, Column{"debit", "Debit", Cents}, Column{"credit", "Credit", Cents})
	for _, company := range tables[:len(tables)-1] {
		table.Rows = append(table.Rows, printLabel(company.Label, "section"))
		for _, row := range company.Rows {
			table.Rows = append(table.Rows, printAccount(row, "detail"))
		}
		total := maps.Clone(company.Totals)
		total["label"] = "Subtotal"
		table.Rows = append(table.Rows, Row{pdfStyle: "subtotal", Values: total})
	}
	table.Totals = maps.Clone(tables[len(tables)-1].Totals)
	table.Totals["label"] = "Total"
	return table
}
