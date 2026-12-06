package reporting

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/ledger"
)

type CombinedAccount struct {
	Company string `json:"company"`
	Account int64  `json:"account"`
}

type CombinedLine struct {
	Name     string            `json:"name"`
	Type     string            `json:"type"`
	Subtype  string            `json:"subtype,omitempty"`
	Activity string            `json:"cash_flow_activity,omitempty"`
	Accounts []CombinedAccount `json:"accounts"`
}

type CombinedSection struct {
	Name   string `json:"name"`
	Bucket string `json:"bucket"`
	Lines  []int  `json:"lines"`
}

type CombinedSettings struct {
	Lines    []CombinedLine               `json:"lines"`
	Sections map[string][]CombinedSection `json:"sections,omitempty"`
}

func CompanyChart(ctx context.Context, app core.App, companies []*access.AuthorizedTenant) (map[string][]statementAccount, error) {
	charts := make(map[string][]statementAccount, len(companies))
	for _, company := range companies {
		chart, err := accountActivity(ctx, app, company.Company.Id, Parameters{}, false)
		if err != nil {
			return nil, err
		}
		charts[company.Company.Id] = chart
	}
	return charts, nil
}

func CompanyAccountLabels(ctx context.Context, app core.App, companies []*access.AuthorizedTenant) (map[string]map[int64]string, error) {
	charts, err := CompanyChart(ctx, app, companies)
	if err != nil {
		return nil, err
	}
	labels := make(map[string]map[int64]string, len(charts))
	for companyID, chart := range charts {
		companyLabels := make(map[int64]string, len(chart))
		for _, account := range chart {
			if account.Code != "" {
				companyLabels[account.ID] = account.Code + " — " + account.Name
			} else {
				companyLabels[account.ID] = account.Name
			}
		}
		labels[companyID] = companyLabels
	}
	return labels, nil
}

func DefaultCombinedLines(ctx context.Context, app core.App, companies []*access.AuthorizedTenant) ([]CombinedLine, error) {
	charts, err := CompanyChart(ctx, app, companies)
	if err != nil {
		return nil, err
	}
	byCode := map[string][]CombinedLine{}
	for _, company := range companies {
		for _, account := range charts[company.Company.Id] {
			lines := byCode[account.Code]
			i := slices.IndexFunc(lines, func(line CombinedLine) bool { return line.Type == account.Type && line.Subtype == account.Subtype })
			if i < 0 {
				i = len(lines)
				lines = append(lines, CombinedLine{Name: account.Name, Type: account.Type, Subtype: account.Subtype, Activity: account.Activity})
			}
			lines[i].Accounts = append(lines[i].Accounts, CombinedAccount{Company: company.Company.Id, Account: account.ID})
			byCode[account.Code] = lines
		}
	}
	codes := make([]string, 0, len(byCode))
	for code := range byCode {
		codes = append(codes, code)
	}
	slices.Sort(codes)
	lines := make([]CombinedLine, 0, len(codes))
	for _, code := range codes {
		lines = append(lines, byCode[code]...)
	}
	return lines, nil
}

func ValidateCombinedSettings(ctx context.Context, app core.App, companies []*access.AuthorizedTenant, settings CombinedSettings) error {
	charts, err := CompanyChart(ctx, app, companies)
	if err != nil {
		return err
	}
	ids := map[CombinedAccount]bool{}
	for company, chart := range charts {
		for _, account := range chart {
			ids[CombinedAccount{Company: company, Account: account.ID}] = true
		}
	}
	for _, line := range settings.Lines {
		if line.Name == "" || len(line.Name) > 255 ||
			!slices.Contains([]string{"asset", "liability", "equity", "income", "expense"}, line.Type) ||
			!slices.Contains([]string{"", "operating", "investing", "financing"}, line.Activity) {
			return ledger.ErrInvalidDocument
		}
		for _, account := range line.Accounts {
			if !ids[account] {
				return ledger.ErrInvalidDocument
			}
			delete(ids, account)
		}
	}
	for report, sections := range settings.Sections {
		if !slices.Contains([]string{"income-statement", "balance-sheet", "cash-flow"}, report) {
			return ledger.ErrInvalidDocument
		}
		seen := map[int]bool{}
		for _, section := range sections {
			if section.Name == "" || len(section.Name) > 255 || len(section.Bucket) > 100 {
				return ledger.ErrInvalidDocument
			}
			for _, i := range section.Lines {
				if i < 0 || i >= len(settings.Lines) || seen[i] || combinedSectionAnchor(report, settings.Lines[i]) != section.Bucket {
					return ledger.ErrInvalidDocument
				}
				seen[i] = true
			}
		}
	}
	return nil
}

// PruneRetypedCombinedLines removes memberships that became invalid when
// an existing combined line was reclassified.
func PruneRetypedCombinedLines(previous, next CombinedSettings) {
	for report, sections := range next.Sections {
		for index := range sections {
			section := &sections[index]
			section.Lines = slices.DeleteFunc(section.Lines, func(i int) bool {
				if i < 0 || i >= len(previous.Lines) || i >= len(next.Lines) {
					return false
				}
				before, after := previous.Lines[i], next.Lines[i]
				// Lines have no id, so a moved or replaced row is not a retyped one.
				if before.Name != after.Name {
					return false
				}
				if before.Type == after.Type && before.Subtype == after.Subtype && before.Activity == after.Activity {
					return false
				}
				return combinedSectionAnchor(report, before) == section.Bucket &&
					combinedSectionAnchor(report, after) != section.Bucket
			})
		}
	}
}

func combinedSectionAnchor(report string, line CombinedLine) string {
	bucket := combinedBucket(report, line)
	if report != "balance-sheet" || bucket == "" {
		return bucket
	}
	if line.Subtype != "" {
		return line.Subtype
	}
	return line.Type
}

func combinedBucket(report string, line CombinedLine) string {
	switch report {
	case "income-statement":
		if i := budgetGroup(statementAccount{Type: line.Type, Subtype: line.Subtype}); i >= 0 {
			return budgetGroups[i].key
		}
	case "balance-sheet":
		switch line.Type {
		case "asset":
			return "assets"
		case "liability":
			return "liabilities"
		case "equity":
			return "equity"
		}
	case "cash-flow":
		i := cashFlowBucket(statementAccount{Type: line.Type, Subtype: line.Subtype, Activity: line.Activity})
		if line.Subtype != "bank" && i >= 0 {
			return []string{"operating", "investing", "financing"}[i]
		}
	}
	return ""
}

type combinedColumns []ledger.Cents

func (values combinedColumns) add(i int, amount ledger.Cents) error {
	next, err := values[i].Add(amount)
	if err == nil {
		values[i] = next
	}
	return err
}

func combinedValues(columns []Column, amounts combinedColumns) (map[string]any, error) {
	values := make(map[string]any, len(amounts))
	var sum ledger.Cents
	for i, amount := range amounts {
		var err error
		if sum, err = sum.Add(amount); err != nil {
			return nil, err
		}
		values[columns[i+1].Key] = amount
	}
	values["total"] = sum
	return values, nil
}

func RunCombinedReport(ctx context.Context, app core.App, companies []*access.AuthorizedTenant, key string, p Parameters, settings CombinedSettings, currency string) (Result, error) {
	companies = slices.Clone(companies)
	slices.SortStableFunc(companies, func(a, b *access.AuthorizedTenant) int {
		return cmp.Compare(a.Company.GetString("name"), b.Company.GetString("name"))
	})
	result := Result{Key: "report-groups." + key, Parameters: p, Currency: currency}
	if key == "trial-balance" {
		tables, err := combinedTrialBalance(ctx, app, companies, p.AsOf)
		result.Tables = tables
		return result, err
	}
	columns := []Column{{"name", "Line", Text}}
	index := map[string]int{}
	current, opening, prior := map[CombinedAccount]ledger.Cents{}, map[CombinedAccount]ledger.Cents{}, map[CombinedAccount]ledger.Cents{}
	metrics := map[string]combinedColumns{}
	metric := func(name string) combinedColumns {
		if metrics[name] == nil {
			metrics[name] = make(combinedColumns, len(companies))
		}
		return metrics[name]
	}
	for i, company := range companies {
		id := company.Company.Id
		index[id] = i
		columns = append(columns, Column{"company_" + id, company.Company.GetString("name"), Cents})
		start, end := p.Start, p.End
		if key == "balance-sheet" {
			start, end = "0001-01-01", p.AsOf
		}
		load := func(start, end string, target map[CombinedAccount]ledger.Cents) ([]statementAccount, error) {
			accounts, err := accountActivity(ctx, app, id, Parameters{Period: Period{Start: start, End: end}}, false)
			for _, account := range accounts {
				target[CombinedAccount{Company: id, Account: account.ID}] = account.Raw
			}
			return accounts, err
		}
		accounts, err := load(start, end, current)
		if err != nil {
			return Result{}, err
		}
		if p.Prior != nil && key == "income-statement" {
			if _, err := load(p.Prior.Start, p.Prior.End, prior); err != nil {
				return Result{}, err
			}
		}
		switch key {
		case "cash-flow":
			first, _ := time.Parse(time.DateOnly, start)
			if _, err := load("0001-01-01", first.AddDate(0, 0, -1).Format(time.DateOnly), opening); err != nil {
				return Result{}, err
			}
		case "balance-sheet":
			asOf, _ := time.Parse(time.DateOnly, end)
			month := min(12, max(1, company.Company.GetInt("fiscal_year_start_month")))
			ytd, err := accountActivity(ctx, app, id, Parameters{Period: Period{Start: fiscalStart(asOf, month).Format(time.DateOnly), End: end}}, false)
			if err != nil {
				return Result{}, err
			}
			for j, account := range accounts {
				if account.Type != "income" && account.Type != "expense" {
					continue
				}
				if err := metric("net_income_ytd").add(i, -ytd[j].Raw); err != nil {
					return Result{}, err
				}
				if err := metric("retained_earnings_prior").add(i, ytd[j].Raw-account.Raw); err != nil {
					return Result{}, err
				}
			}
		}
	}
	columns = append(columns, Column{"total", "Total", Cents})
	labels := map[string][]string{"income-statement": {"income", "cogs", "expense"}, "balance-sheet": {"assets", "liabilities", "equity"}, "cash-flow": {"operating", "investing", "financing"}}
	tableByKey := map[string]*Table{}
	buckets := labels[key]
	for _, bucket := range buckets {
		table := newTable(bucket, columns...)
		tableByKey[bucket] = &table
	}
	balanceAnchors := map[string][]string{}
	if key == "balance-sheet" {
		for _, line := range settings.Lines {
			bucket := combinedBucket(key, line)
			anchor := combinedSectionAnchor(key, line)
			if anchor == "" || slices.Contains(balanceAnchors[bucket], anchor) {
				continue
			}
			balanceAnchors[bucket] = append(balanceAnchors[bucket], anchor)
			table := newTable(anchor, columns...)
			table.Label = strings.ReplaceAll(anchor, "_", " ")
			table.pdfGroup = bucket
			tableByKey[anchor] = &table
		}
	}
	lineSections := map[int]string{}
	for i, section := range settings.Sections[key] {
		tableKey := fmt.Sprintf("%s_%d", section.Bucket, i+1)
		table := newTable(tableKey, columns...)
		table.Label = section.Name
		tableByKey[tableKey] = &table
		for _, line := range section.Lines {
			lineSections[line] = tableKey
		}
	}
	for i, line := range settings.Lines {
		bucket := combinedBucket(key, line)
		sign := ledger.Cents(1)
		if line.Type != "asset" && line.Type != "expense" {
			sign = -1
		}
		amounts := make(combinedColumns, len(companies))
		priorAmounts := make(combinedColumns, len(companies))
		if key == "cash-flow" {
			sign = -1
		}
		for _, account := range line.Accounts {
			j, present := index[account.Company]
			if !present {
				continue
			}
			if key == "cash-flow" && line.Subtype == "bank" {
				if err := metric("cash_beginning").add(j, opening[account]); err != nil {
					return Result{}, err
				}
				if err := metric("cash_ending").add(j, opening[account]+current[account]); err != nil {
					return Result{}, err
				}
				continue
			}
			if key == "cash-flow" && (line.Type == "income" || line.Type == "expense") {
				if err := metric("net_income").add(j, -current[account]); err != nil {
					return Result{}, err
				}
				continue
			}
			if err := amounts.add(j, sign*current[account]); err != nil {
				return Result{}, err
			}
			if err := priorAmounts.add(j, sign*prior[account]); err != nil {
				return Result{}, err
			}
		}
		if bucket == "" {
			continue
		}
		if !slices.ContainsFunc(amounts, func(value ledger.Cents) bool { return value != 0 }) &&
			!slices.ContainsFunc(priorAmounts, func(value ledger.Cents) bool { return value != 0 }) {
			continue
		}
		cells, err := combinedValues(columns, amounts)
		if err != nil {
			return Result{}, err
		}
		cells["name"] = line.Name
		if p.Prior != nil && key == "income-statement" {
			priorCells, err := combinedValues(columns, priorAmounts)
			if err != nil {
				return Result{}, err
			}
			cells["prior"] = priorCells["total"]
			cells["change"] = cells["total"].(ledger.Cents) - priorCells["total"].(ledger.Cents)
			cells["prior_by_company"] = priorCells
		}
		table := tableByKey[combinedSectionAnchor(key, line)]
		if section := lineSections[i]; section != "" {
			table = tableByKey[section]
		}
		table.Rows = append(table.Rows, Row{Values: cells})
		for j, amount := range amounts {
			if err := metric("total_"+bucket).add(j, amount); err != nil {
				return Result{}, err
			}
			if p.Prior != nil && key == "income-statement" {
				if err := metric("prior_total_"+bucket).add(j, priorAmounts[j]); err != nil {
					return Result{}, err
				}
			}
		}
	}
	for _, bucket := range buckets {
		anchors := []string{bucket}
		if key == "balance-sheet" {
			anchors = balanceAnchors[bucket]
		}
		for _, anchor := range anchors {
			for i, section := range settings.Sections[key] {
				if section.Bucket != anchor {
					continue
				}
				table := *tableByKey[fmt.Sprintf("%s_%d", anchor, i+1)]
				if key == "balance-sheet" {
					table.pdfGroup = bucket
				}
				if err := combinedTableTotals(&table); err != nil {
					return Result{}, err
				}
				result.Tables = append(result.Tables, table)
			}
			table := *tableByKey[anchor]
			if err := combinedTableTotals(&table); err != nil {
				return Result{}, err
			}
			result.Tables = append(result.Tables, table)
		}
	}
	nonprofit := len(companies) > 0
	for _, company := range companies {
		nonprofit = nonprofit && isNonprofit(company.Company)
	}
	if nonprofit && key == "balance-sheet" {
		for i := range result.Tables {
			if result.Tables[i].Key == "equity" {
				result.Tables[i].Label = "Net Assets"
			}
		}
	}
	summary, err := combinedSummary(key, columns, buckets, metric, p.Prior != nil, nonprofit)
	result.Tables = append(result.Tables, summary)
	return result, err
}

// combinedTableTotals sums each money column of one combined table so section
// subtotals and bucket totals match Laravel's presentation.
func combinedTableTotals(table *Table) error {
	totals := make(map[string]any, len(table.Columns))
	for _, column := range table.Columns[1:] {
		var amount ledger.Cents
		for _, row := range table.Rows {
			value, _ := row.Values[column.Key].(ledger.Cents)
			var err error
			if amount, err = amount.Add(value); err != nil {
				return err
			}
		}
		totals[column.Key] = amount
	}
	if len(table.Rows) > 0 && table.Totals == nil {
		table.Totals = totals
	}
	return nil
}

func combinedSummary(key string, columns []Column, buckets []string, metric func(string) combinedColumns, compare, nonprofit bool) (Table, error) {
	summary := newTable("summary", columns...)
	summary.Columns = slices.Clone(summary.Columns)
	summary.Columns[0].Key = "label"
	var order []string
	for _, bucket := range buckets {
		order = append(order, "total_"+bucket)
	}
	switch key {
	case "income-statement":
		for _, prefix := range []string{"", "prior_"} {
			if prefix != "" && !compare {
				break
			}
			keys := []string{"gross_profit", "net_income"}
			if prefix != "" {
				order = append(order, "prior_total_income", "prior_total_cogs", "prior_total_expense")
			}
			for _, metricKey := range keys {
				order = append(order, prefix+metricKey)
			}
			for i, income := range metric(prefix + "total_income") {
				gross := income - metric(prefix + "total_cogs")[i]
				metric(prefix + "gross_profit")[i] = gross
				metric(prefix + "net_income")[i] = gross - metric(prefix + "total_expense")[i]
			}
		}
	case "balance-sheet":
		order = append(order, "net_income_ytd", "retained_earnings_prior", "total_le")
		for i, liabilities := range metric("total_liabilities") {
			metric("total_le")[i] = liabilities + metric("total_equity")[i] + metric("net_income_ytd")[i] + metric("retained_earnings_prior")[i]
		}
	case "cash-flow":
		order = append([]string{"net_income"}, order...)
		order = append(order, "net_change", "cash_beginning", "cash_ending")
		reconciles := true
		byCompany := map[string]bool{}
		for i := range metric("cash_ending") {
			metric("total_operating")[i] += metric("net_income")[i]
			change := metric("total_operating")[i] + metric("total_investing")[i] + metric("total_financing")[i]
			metric("net_change")[i] = change
			byCompany[columns[i+1].Key] = metric("cash_ending")[i] == metric("cash_beginning")[i]+change
		}
		var difference ledger.Cents
		for i, closing := range metric("cash_ending") {
			difference += closing - metric("cash_beginning")[i] - metric("net_change")[i]
		}
		reconciles = difference == 0
		summary.Totals = map[string]any{"reconciles": reconciles, "reconciles_by_company": byCompany}
	}
	for _, name := range order {
		cells, err := combinedValues(columns, metric(name))
		if err != nil {
			return Table{}, err
		}
		cells["name"] = name
		label := metricLabel(name)
		if nonprofit && key != "cash-flow" {
			base, prior := strings.CutPrefix(name, "prior_")
			switch base {
			case "equity", "total_equity":
				label = "Total Net Assets"
			case "gross_profit":
				label = "Gross surplus"
			case "net_income", "net_income_ytd":
				label = nonprofitNetIncomeLabel
			case "retained_earnings_prior":
				label = "Net assets (prior years)"
			case "total_le":
				label = "Total Liabilities & Net Assets"
			}
			if prior && !strings.HasPrefix(label, "Prior ") {
				label = "Prior " + label
			}
		}
		cells["label"] = label
		summary.Rows = append(summary.Rows, Row{Values: cells})
	}
	return summary, nil
}

func combinedTrialBalance(ctx context.Context, app core.App, companies []*access.AuthorizedTenant, asOf string) ([]Table, error) {
	tables := make([]Table, 0, len(companies)+1)
	var grandDebit, grandCredit ledger.Cents
	for _, tenant := range companies {
		company := tenant.Company
		accounts, err := accountActivity(ctx, app, company.Id, Parameters{Period: Period{Start: "0001-01-01", End: asOf}}, false)
		if err != nil {
			return nil, err
		}
		table := newTable("company_"+company.Id, Column{"code", "Code", Text}, Column{"name", "Account", Text},
			Column{"type", "Type", Text}, Column{"debit", "Debit", Cents}, Column{"credit", "Credit", Cents})
		table.Label = company.GetString("name")
		var debit, credit ledger.Cents
		for _, account := range accounts {
			if account.Raw == 0 {
				continue
			}
			d, c := max(0, account.Raw), max(0, -account.Raw)
			debit, err = debit.Add(d)
			if err != nil {
				return nil, err
			}
			credit, err = credit.Add(c)
			if err != nil {
				return nil, err
			}
			table.Rows = append(table.Rows, Row{Values: map[string]any{
				"code": account.Code, "name": account.Name, "type": account.Type, "debit": d, "credit": c,
			}})
		}
		table.Totals = map[string]any{"debit": debit, "credit": credit}
		tables = append(tables, table)
		grandDebit, err = grandDebit.Add(debit)
		if err != nil {
			return nil, err
		}
		grandCredit, err = grandCredit.Add(credit)
		if err != nil {
			return nil, err
		}
	}
	summary := newTable("summary", Column{"debit", "Debit", Cents}, Column{"credit", "Credit", Cents})
	summary.Totals = map[string]any{"debit": grandDebit, "credit": grandCredit}
	return append(tables, summary), nil
}
