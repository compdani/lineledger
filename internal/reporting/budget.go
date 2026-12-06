package reporting

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/ledger"
)

type budgetData struct {
	months   [12]time.Time
	lines    []*core.Record
	class    int64
	location int64
}

func loadBudget(app core.App, company *core.Record, id int64) (*budgetData, error) {
	filter := "company = {:company} && deleted_at = ''"
	bind := dbx.Params{"company": company.Id}
	if id != 0 {
		filter += " && public_id = {:id}"
		bind["id"] = id
	}
	budgets, err := app.FindRecordsByFilter("budgets", filter, "-fiscal_year,name,public_id", 1, 0, bind)
	if err != nil || len(budgets) == 0 {
		return nil, err
	}
	record := budgets[0]
	lines, err := app.FindRecordsByFilter("budget_lines", "budget = {:budget}", "line_order,id", 0, 0, dbx.Params{"budget": record.Id})
	if err != nil {
		return nil, err
	}
	data := &budgetData{lines: lines}
	if record.GetString("class") != "" {
		if scope, err := app.FindRecordById("classifications", record.GetString("class")); err == nil {
			data.class = scope.GetInt64("public_id")
		}
	}
	if record.GetString("location") != "" {
		if scope, err := app.FindRecordById("locations", record.GetString("location")); err == nil {
			data.location = scope.GetInt64("public_id")
		}
	}
	month := company.GetInt("fiscal_year_start_month")
	if month < 1 || month > 12 {
		month = 1
	}
	for i := range data.months {
		data.months[i] = time.Date(record.GetInt("fiscal_year"), time.Month(month+i), 1, 0, 0, 0, 0, time.UTC)
	}
	return data, nil
}

var budgetGroups = [...]struct{ key, label string }{
	{"income", "Income"}, {"cogs", "Cost of Goods Sold"}, {"expense", "Expenses"},
}

func budgetGroup(a statementAccount) int {
	switch {
	case a.Subtype == "cost_of_goods_sold" || a.Subtype == "cogs":
		return 1
	case a.Type == "income":
		return 0
	case a.Type == "expense":
		return 2
	default:
		return -1
	}
}

func budgetMonth(line *core.Record, i int) ledger.Cents {
	return ledger.Cents(line.GetInt64(fmt.Sprintf("month_%d_cents", i+1)))
}

func budgetVariance(actual, budget ledger.Cents, income bool) map[string]any {
	variance := actual - budget
	var percent any
	if budget != 0 {
		percent = math.Round(float64(variance)*1000/math.Abs(float64(budget))) / 10
	}
	return map[string]any{"actual": actual, "budget": budget, "variance": variance, "variance_pct": percent,
		"favorable": variance == 0 || (variance > 0) == income}
}

// applyBudgetScope narrows the actuals query to the selected budget's class or
// location, matching Laravel: an explicit report filter wins, otherwise the
// budget's own scope is the baseline.
func applyBudgetScope(p *Parameters, data *budgetData) {
	if data == nil {
		return
	}
	if p.Class == 0 {
		p.Class = data.class
	}
	if p.Location == 0 {
		p.Location = data.location
	}
}

func BudgetVsActual(ctx context.Context, app core.App, tenant *access.AuthorizedTenant, p Parameters) ([]Table, error) {
	data, err := loadBudget(app, tenant.Company, p.Budget)
	if err != nil {
		return nil, err
	}
	applyBudgetScope(&p, data)
	budgeted := make(map[string]ledger.Cents)
	if data != nil {
		for i, month := range data.months {
			date := month.Format(time.DateOnly)
			if date < p.Start || date > p.End {
				continue
			}
			for _, line := range data.lines {
				id := line.GetString("account")
				budgeted[id], err = budgeted[id].Add(budgetMonth(line, i))
				if err != nil {
					return nil, err
				}
			}
		}
	}
	accounts, actual, err := accountAmounts(ctx, app, tenant, p)
	if err != nil {
		return nil, err
	}
	columns := []Column{
		{"actual", "Actual", Cents}, {"budget", "Budget", Cents}, {"variance", "Variance", Cents},
		{"variance_pct", "Variance %", Decimal}, {"favorable", "Favorable", Boolean},
	}
	tables := make([]Table, len(budgetGroups))
	var subtotalActual, subtotalBudget [3]ledger.Cents
	for i, group := range budgetGroups {
		tables[i] = newTable(group.key, append([]Column{{"code", "Code", Text}, {"name", "Account", Text}}, columns...)...)
		tables[i].Label = group.label
	}
	for _, account := range accounts {
		i := budgetGroup(account)
		amount, target := actual[account.ID], budgeted[account.RecordID]
		if i < 0 || amount == 0 && target == 0 {
			continue
		}
		values := budgetVariance(amount, target, i == 0)
		values["code"], values["name"] = account.Code, account.Name
		tables[i].Rows = append(tables[i].Rows, Row{Values: values})
		subtotalActual[i], err = subtotalActual[i].Add(amount)
		if err != nil {
			return nil, err
		}
		subtotalBudget[i], err = subtotalBudget[i].Add(target)
		if err != nil {
			return nil, err
		}
	}
	for i := range tables {
		tables[i].Totals = map[string]any{"actual": subtotalActual[i], "budget": subtotalBudget[i]}
	}
	summary := newTable("summary", append([]Column{{"metric", "Metric", Text}}, columns...)...)
	summary.Totals = map[string]any{"has_budget": data != nil}
	gross := budgetVariance(subtotalActual[0]-subtotalActual[1], subtotalBudget[0]-subtotalBudget[1], true)
	gross["metric"] = "gross_profit"
	net := budgetVariance(subtotalActual[0]-subtotalActual[1]-subtotalActual[2], subtotalBudget[0]-subtotalBudget[1]-subtotalBudget[2], true)
	net["metric"] = "net_income"
	summary.Rows = append(summary.Rows, Row{Values: gross}, Row{Values: net})
	return append(tables, summary), nil
}

func budgetMonthColumn(i int) string {
	return fmt.Sprintf("month_%d", i+1)
}

func budgetMonthTable(key string, data *budgetData) Table {
	table := newTable(key, Column{"code", "Code", Text}, Column{"name", "Account", Text})
	if data != nil {
		for i, month := range data.months {
			table.Columns = append(table.Columns, Column{budgetMonthColumn(i), month.Format("Jan"), Cents})
		}
	}
	table.Columns = append(table.Columns, Column{"total", "Total", Cents})
	return table
}

func BudgetOverview(_ context.Context, app core.App, tenant *access.AuthorizedTenant, p Parameters) ([]Table, error) {
	data, err := loadBudget(app, tenant.Company, p.Budget)
	if err != nil {
		return nil, err
	}
	table := budgetMonthTable("budget", data)
	table.Totals = map[string]any{"total": ledger.Cents(0)}
	if data == nil {
		return []Table{table}, nil
	}
	var totals [12]ledger.Cents
	var grand ledger.Cents
	for _, line := range data.lines {
		account, err := app.FindFirstRecordByFilter("accounts", "id = {:id} && company = {:company}",
			dbx.Params{"id": line.GetString("account"), "company": tenant.Company.Id})
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return nil, err
		}
		row := map[string]any{"code": account.GetString("code"), "name": account.GetString("name")}
		var total ledger.Cents
		for i := range data.months {
			value := budgetMonth(line, i)
			totals[i], err = totals[i].Add(value)
			if err != nil {
				return nil, err
			}
			total, err = total.Add(value)
			if err != nil {
				return nil, err
			}
			row[budgetMonthColumn(i)] = value
		}
		row["total"] = total
		table.Rows = append(table.Rows, Row{Values: row})
		grand, err = grand.Add(total)
		if err != nil {
			return nil, err
		}
	}
	for i, total := range totals {
		table.Totals[budgetMonthColumn(i)] = total
	}
	table.Totals["total"] = grand
	return []Table{table}, nil
}

func BudgetVsActualByMonth(ctx context.Context, app core.App, tenant *access.AuthorizedTenant, p Parameters) ([]Table, error) {
	data, err := loadBudget(app, tenant.Company, p.Budget)
	if err != nil {
		return nil, err
	}
	tables := make([]Table, len(budgetGroups))
	for i, group := range budgetGroups {
		tables[i] = budgetMonthTable(group.key, data)
		tables[i].Label = group.label
	}
	if data == nil {
		return tables, nil
	}
	applyBudgetScope(&p, data)
	lines := make(map[string]*core.Record, len(data.lines))
	for _, line := range data.lines {
		lines[line.GetString("account")] = line
	}
	var accounts []statementAccount
	var actual [12]map[int64]ledger.Cents
	for i, month := range data.months {
		p.Start, p.End = month.Format(time.DateOnly), month.AddDate(0, 1, -1).Format(time.DateOnly)
		accounts, actual[i], err = accountAmounts(ctx, app, tenant, p)
		if err != nil {
			return nil, err
		}
	}
	for _, account := range accounts {
		group := budgetGroup(account)
		if group < 0 {
			continue
		}
		row := map[string]any{"code": account.Code, "name": account.Name}
		var total ledger.Cents
		hasValue := false
		for i := range data.months {
			amount, target := actual[i][account.ID], ledger.Cents(0)
			if line := lines[account.RecordID]; line != nil {
				target = budgetMonth(line, i)
			}
			hasValue = hasValue || amount != 0 || target != 0
			value := amount - target
			switch p.Metric {
			case "actual":
				value = amount
			case "budget":
				value = target
			}
			row[budgetMonthColumn(i)] = value
			total, err = total.Add(value)
			if err != nil {
				return nil, err
			}
		}
		if hasValue {
			row["total"] = total
			tables[group].Rows = append(tables[group].Rows, Row{Values: row})
		}
	}
	return tables, nil
}

// BudgetSeedLine is one account's prior-year actuals, one entry per fiscal
// month. The budget form uses it for Laravel's "start from prior-year
// actuals" seed.
type BudgetSeedLine struct {
	Account int64          `json:"account"`
	Months  []ledger.Cents `json:"months"`
}

// BudgetSeed returns the prior fiscal year's income and expense activity,
// split into the twelve fiscal months the form edits. Income is credit-natural
// and expenses debit-natural, matching the budget-vs-actual report.
func BudgetSeed(ctx context.Context, app core.App, tenant *access.AuthorizedTenant, fiscalYear int, classID, locationID int64) ([]BudgetSeedLine, error) {
	startMonth := tenant.Company.GetInt("fiscal_year_start_month")
	if startMonth < 1 || startMonth > 12 {
		startMonth = 1
	}
	months := make([]time.Time, 12)
	for i := range months {
		months[i] = time.Date(fiscalYear-1, time.Month(startMonth+i), 1, 0, 0, 0, 0, time.UTC)
	}
	order := make([]int64, 0)
	totals := make(map[int64][]ledger.Cents)
	for i, month := range months {
		p := Parameters{Period: Period{
			Start: month.Format(time.DateOnly),
			End:   month.AddDate(0, 1, -1).Format(time.DateOnly),
		}, Class: classID, Location: locationID}
		accounts, actual, err := accountAmounts(ctx, app, tenant, p)
		if err != nil {
			return nil, err
		}
		for _, account := range accounts {
			if account.Type != "income" && account.Type != "expense" {
				continue
			}
			if totals[account.ID] == nil {
				totals[account.ID] = make([]ledger.Cents, 12)
				order = append(order, account.ID)
			}
			totals[account.ID][i] = actual[account.ID]
		}
	}
	lines := make([]BudgetSeedLine, 0, len(order))
	for _, account := range order {
		lines = append(lines, BudgetSeedLine{Account: account, Months: totals[account]})
	}
	return lines, nil
}
