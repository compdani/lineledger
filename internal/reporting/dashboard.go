package reporting

import (
	"context"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
)

type DashboardCashMonth struct {
	Label        string `json:"label"`
	InflowCents  int64  `json:"inflow_cents"`
	OutflowCents int64  `json:"outflow_cents"`
}

// DashboardCashMovement nets cash lines per posted entry before summing them.
// Transfers between bank and undeposited accounts therefore move neither bar.
func DashboardCashMovement(ctx context.Context, app core.App, company string, today time.Time) ([]DashboardCashMonth, error) {
	month := time.Date(today.Year(), today.Month(), 1, 0, 0, 0, 0, today.Location())
	start := month.AddDate(0, -5, 0)
	rows := make([]struct {
		Month   string `db:"month"`
		Inflow  int64  `db:"inflow"`
		Outflow int64  `db:"outflow"`
	}, 0, 6)
	err := app.DB().NewQuery(`
		SELECT month,
			SUM(CASE WHEN net > 0 THEN net ELSE 0 END) AS inflow,
			SUM(CASE WHEN net < 0 THEN -net ELSE 0 END) AS outflow
		FROM (
			SELECT substr(j.entry_date, 1, 7) AS month,
				SUM(CAST(l.debit_cents AS INTEGER) - CAST(l.credit_cents AS INTEGER)) AS net
			FROM journal_entries j
			JOIN journal_lines l ON l.journal_entry = j.id AND l.company = j.company
			JOIN accounts a ON a.id = l.account AND a.company = j.company
			WHERE j.company = {:company} AND j.is_posted = TRUE AND l.is_posted = TRUE
				AND a.subtype IN ('bank', 'undeposited_funds') AND a.deleted_at = ''
				AND j.entry_date >= {:start} AND j.entry_date < {:end}
			GROUP BY j.id, month
		) GROUP BY month
	`).Bind(dbx.Params{
		"company": company, "start": start.Format(time.DateOnly), "end": month.AddDate(0, 1, 0).Format(time.DateOnly),
	}).WithContext(ctx).All(&rows)
	if err != nil {
		return nil, err
	}
	result := make([]DashboardCashMonth, 6)
	byMonth := make(map[string]int, len(result))
	for index := range result {
		date := start.AddDate(0, index, 0)
		result[index].Label = date.Format("Jan")
		byMonth[date.Format("2006-01")] = index
	}
	for _, row := range rows {
		if index, ok := byMonth[row.Month]; ok {
			result[index].InflowCents = row.Inflow
			result[index].OutflowCents = row.Outflow
		}
	}
	return result, nil
}

// DashboardIncomeExpense uses the natural balances of all income and expense
// accounts, including COGS, with the same posted-line basis as ReportCalculator.
func DashboardIncomeExpense(ctx context.Context, app core.App, company string, period Period) (income, expense int64, err error) {
	accounts, err := accountActivity(ctx, app, company, Parameters{Period: period, ExcludeDeletedAccounts: true}, false)
	if err != nil {
		return 0, 0, err
	}
	for _, account := range accounts {
		switch account.Type {
		case "income":
			income += int64(account.natural())
		case "expense":
			expense += int64(account.natural())
		}
	}
	return income, expense, nil
}
