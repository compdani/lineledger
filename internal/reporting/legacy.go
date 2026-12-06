package reporting

import (
	"context"
	"net/url"
	"strconv"
	"time"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/ledger"
)

// LegacyBuilders exposes the existing staff report calculators to saved reports
// and exports while the original JSON endpoints continue to serve their DTOs.
func LegacyBuilders(policy *access.Access) map[string]Builder {
	return map[string]Builder{
		"reports.balance-sheet": func(ctx context.Context, app core.App, tenant *access.AuthorizedTenant, p Parameters) ([]Table, error) {
			service := ledger.NewService(app, policy)
			current, err := service.BalanceSheet(ctx, tenant.Principal, tenant.Company.Id, p.AsOf)
			if err != nil {
				return nil, err
			}
			nonprofit := isNonprofit(tenant.Company)
			tables := balanceSheetTables(current, nonprofit)
			if p.Prior != nil {
				prior, err := service.BalanceSheet(ctx, tenant.Principal, tenant.Company.Id, p.Prior.AsOf)
				if err != nil {
					return nil, err
				}
				for _, table := range balanceSheetTables(prior, nonprofit) {
					table.Key = "prior_" + table.Key
					table.Label = "Prior " + table.Label
					tables = append(tables, table)
				}
			}
			return tables, nil
		},
		"reports.trial-balance": func(ctx context.Context, app core.App, tenant *access.AuthorizedTenant, p Parameters) ([]Table, error) {
			service := ledger.NewService(app, policy)
			run := service.FiscalTrialBalance
			if p.View == "cumulative" {
				run = service.TrialBalance
			}
			value, err := run(ctx, tenant.Principal, tenant.Company.Id, p.AsOf)
			if err != nil {
				return nil, err
			}
			table := newTable("trial_balance", Column{"code", "Code", Text}, Column{"name", "Account", Text},
				Column{"type", "Type", Text}, Column{"debit_cents", "Debit", Cents}, Column{"credit_cents", "Credit", Cents})
			asOf, _ := time.Parse(time.DateOnly, p.AsOf)
			month := max(1, tenant.Company.GetInt("fiscal_year_start_month"))
			start := fiscalStart(asOf, month).Format(time.DateOnly)
			slug := tenant.Company.GetString("slug")
			var debit, credit ledger.Cents
			for _, account := range value.Accounts {
				if p.AccountType != "" && p.AccountType != account.Type {
					continue
				}
				debit += account.DebitCents
				credit += account.CreditCents
				query := url.Values{"account": {strconv.FormatInt(account.ID, 10)}, "start": {start}, "end": {p.AsOf}}
				drill := companyDrill(slug, "/reports/general-ledger", query)
				table.Rows = append(table.Rows, Row{Values: map[string]any{
					"code": account.Code, "name": account.Name, "type": account.Type, "debit_cents": account.DebitCents, "credit_cents": account.CreditCents,
				}, Drills: map[string]Drill{"code": drill, "name": drill}})
			}
			table.Totals = map[string]any{"debit_cents": debit, "credit_cents": credit}
			return []Table{table}, nil
		},
		"reports.inventory-valuation": func(ctx context.Context, app core.App, tenant *access.AuthorizedTenant, p Parameters) ([]Table, error) {
			service := ledger.NewService(app, policy)
			value, err := service.InventoryValuation(ctx, tenant.Principal, tenant.Company.Id, p.AsOf)
			if err != nil {
				return nil, err
			}
			table := newTable("valuation", Column{"sku", "SKU", Text}, Column{"name", "Item", Text},
				Column{"qty", "Quantity", Decimal}, Column{"avg_cost_cents", "Average Cost", Cents}, Column{"value_cents", "Value", Cents})
			for _, item := range value.Items {
				table.Rows = append(table.Rows, Row{Values: map[string]any{
					"sku": item.SKU, "name": item.Name, "qty": item.QtyOnHand, "avg_cost_cents": item.AvgCostCents, "value_cents": item.TotalValueCents,
				}})
			}
			table.Totals = map[string]any{"value_cents": value.TotalValuationCents, "ledger_inventory_balance_cents": value.LedgerInventoryBalanceCents,
				"difference_cents": value.DifferenceCents, "costing_method": value.CostingMethod}
			return []Table{table}, nil
		},
		"reports.inventory-movement": func(ctx context.Context, app core.App, tenant *access.AuthorizedTenant, p Parameters) ([]Table, error) {
			service := ledger.NewService(app, policy)
			movements, err := service.StockHistory(ctx, tenant.Principal, tenant.Company.Id, p.Item, p.Start, p.End)
			if err != nil {
				return nil, err
			}
			table := newTable("movements", Column{"date", "Date", Date}, Column{"kind", "Type", Text},
				Column{"qty", "Quantity Change", Decimal}, Column{"qty_after", "Quantity After", Decimal},
				Column{"unit_cost", "Unit Cost", Cents}, Column{"value", "Value", Cents}, Column{"value_after", "Value After", Cents}, Column{"notes", "Notes", Text})
			for _, movement := range movements {
				table.Rows = append(table.Rows, Row{Values: map[string]any{
					"date": movement.Date, "kind": movement.Kind, "qty": movement.Quantity, "qty_after": movement.QuantityAfter,
					"unit_cost": movement.UnitCost, "value": movement.Value, "value_after": movement.ValueAfter, "notes": movement.Notes,
				}})
			}
			return []Table{table}, nil
		},
	}
}

func balanceSheetTables(value ledger.BalanceSheetReport, nonprofit bool) []Table {
	var tables []Table
	for _, section := range []struct {
		key, label string
		rows       []ledger.StatementLine
		total      ledger.Cents
	}{
		{"assets", "Assets", value.Assets, value.TotalAssetsCents},
		{"liabilities", "Liabilities", value.Liabilities, value.TotalLiabilitiesCents},
		{"equity", "Equity", value.Equity, value.TotalEquityCents},
	} {
		table := newTable(section.key, Column{"code", "Code", Text}, Column{"name", "Account", Text}, Column{"balance_cents", "Balance", Cents})
		table.Label = section.label
		if nonprofit && section.key == "equity" {
			table.Label = "Net Assets"
			section.total -= value.CurrentNetIncomeCents
		}
		for _, row := range section.rows {
			if nonprofit && row.ID == 0 && row.Subtype == "retained_earnings" {
				row.Code, row.Name = "", "Net assets (prior years)"
			}
			table.Rows = append(table.Rows, Row{Values: map[string]any{"code": row.Code, "name": row.Name, "balance_cents": row.BalanceCents}})
		}
		table.Totals = map[string]any{"balance_cents": section.total}
		tables = append(tables, table)
	}
	summary := newTable("summary", Column{"metric", "Metric", Text}, Column{"value_cents", "Balance", Cents})
	incomeLabel := "Current Net Income"
	if nonprofit {
		incomeLabel = nonprofitNetIncomeLabel
	}
	summary.Rows = append(summary.Rows, Row{Values: map[string]any{"metric": incomeLabel, "value_cents": value.CurrentNetIncomeCents}})
	if nonprofit {
		summary.Rows = append(summary.Rows, Row{Values: map[string]any{
			"metric": "Total Liabilities & Net Assets", "value_cents": value.TotalLiabilitiesCents + value.TotalEquityCents,
		}})
	}
	summary.Totals = map[string]any{"balanced": value.Balanced}
	return append(tables, summary)
}
