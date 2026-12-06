package reporting

import (
	"cmp"
	"context"
	"slices"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/ledger"
)

func ProfitInsights(ctx context.Context, app core.App, tenant *access.AuthorizedTenant, p Parameters) ([]Table, error) {
	accounts, current, err := accountAmounts(ctx, app, tenant, p)
	if err != nil {
		return nil, err
	}
	prior := p
	prior.Period = *p.Prior
	_, previous, err := accountAmounts(ctx, app, tenant, prior)
	if err != nil {
		return nil, err
	}
	movers := func(key string) Table {
		return newTable(key, Column{"label", "Name", Text}, Column{"current", "Current", Cents},
			Column{"prior", "Prior", Cents}, Column{"change", "Change", Cents})
	}
	expenses := movers("expense_movers")
	var incomeCurrent, incomePrior, expenseCurrent, expensePrior ledger.Cents
	for _, account := range accounts {
		cur, prev := current[account.ID], previous[account.ID]
		if cur == 0 && prev == 0 {
			continue
		}
		switch account.Type {
		case "income":
			incomeCurrent, err = incomeCurrent.Add(cur)
			if err == nil {
				incomePrior, err = incomePrior.Add(prev)
			}
		case "expense":
			expenseCurrent, err = expenseCurrent.Add(cur)
			if err == nil {
				expensePrior, err = expensePrior.Add(prev)
			}
			change := cur - prev
			expenses.Rows = append(expenses.Rows, Row{Values: map[string]any{
				"label": account.Name, "current": cur, "prior": prev, "change": change,
			}})
		}
		if err != nil {
			return nil, err
		}
	}
	sortMovers := func(table Table) Table {
		slices.SortStableFunc(table.Rows, func(a, b Row) int {
			left, right := a.Values["change"].(ledger.Cents), b.Values["change"].(ledger.Cents)
			return cmp.Compare(max(right, -right), max(left, -left))
		})
		table.Rows = table.Rows[:min(5, len(table.Rows))]
		return table
	}
	summary := newTable("summary", Column{"label", "Metric", Text}, Column{"current", "Current", Cents},
		Column{"prior", "Prior", Cents})
	for _, point := range []struct {
		key       string
		cur, prev ledger.Cents
	}{
		{"income", incomeCurrent, incomePrior}, {"expense", expenseCurrent, expensePrior},
		{"profit", incomeCurrent - expenseCurrent, incomePrior - expensePrior},
	} {
		if err := appendMetric(&summary, point.key, point.cur, point.prev, true); err != nil {
			return nil, err
		}
	}
	tables := []Table{summary, sortMovers(expenses)}
	for _, dimension := range []struct {
		key   string
		build Builder
	}{
		{"customer_movers", SalesSummary("contact")}, {"vendor_movers", PurchaseSummary("contact")},
	} {
		report, err := dimension.build(ctx, app, tenant, p)
		if err != nil {
			return nil, err
		}
		table := movers(dimension.key)
		for _, row := range report[0].Rows {
			table.Rows = append(table.Rows, Row{Values: map[string]any{
				"label": row.Values["label"], "current": row.Values["amount_cents"],
				"prior": row.Values["prior_amount_cents"], "change": row.Values["change_cents"],
			}})
		}
		tables = append(tables, sortMovers(table))
	}
	return tables, nil
}
