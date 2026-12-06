package reporting

import (
	"context"
	"net/url"
	"strconv"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/ledger"
	"golang.org/x/text/cases"
	"golang.org/x/text/language"
)

func AccountList(ctx context.Context, app core.App, tenant *access.AuthorizedTenant, p Parameters) ([]Table, error) {
	asOf, _ := time.Parse(time.DateOnly, p.AsOf)
	month := tenant.Company.GetInt("fiscal_year_start_month")
	if month < 1 || month > 12 {
		month = 1
	}
	start := fiscalStart(asOf, month).Format(time.DateOnly)
	company := tenant.Company.Id
	current, err := accountActivity(ctx, app, company, Parameters{Period: Period{Start: start, End: p.AsOf}}, false)
	if err != nil {
		return nil, err
	}
	historical, err := accountActivity(ctx, app, company, Parameters{Period: Period{Start: "0001-01-01", End: p.AsOf}}, false)
	if err != nil {
		return nil, err
	}
	periodAmounts := make(map[int64]ledger.Cents, len(current))
	for _, account := range current {
		periodAmounts[account.ID] = account.natural()
	}
	table := newTable("accounts", Column{"code", "Code", Text}, Column{"name", "Name", Text}, Column{"type", "Type", Text},
		Column{"subtype", "Subtype", Text}, Column{"currency", "Currency", Text}, Column{"balance", "Balance", Cents},
		Column{"active", "Active", Boolean})
	title := cases.Title(language.English)
	for _, account := range historical {
		if !p.Inactive && !account.Active {
			continue
		}
		currency := account.Currency
		if currency == "" {
			currency = tenant.Company.GetString("currency_code")
		}
		balance := account.natural()
		if account.Type == "income" || account.Type == "expense" {
			balance = periodAmounts[account.ID]
		}
		if _, err := ledger.NewCents(int64(balance)); err != nil {
			return nil, err
		}
		subtype := title.String(strings.ReplaceAll(account.Subtype, "_", " "))
		switch account.Subtype {
		case "cost_of_goods_sold":
			subtype = "Cost of Goods Sold"
		case "owner_equity":
			subtype = "Equity"
		}
		query := url.Values{"account": {strconv.FormatInt(account.ID, 10)}, "start": {start}, "end": {p.AsOf}}
		table.Rows = append(table.Rows, Row{Values: map[string]any{
			"id": account.ID, "code": account.Code, "name": account.Name, "type": title.String(account.Type),
			"subtype": subtype, "currency": currency, "balance": balance, "active": account.Active,
		}, Drills: map[string]Drill{"name": companyDrill(tenant.Company.GetString("slug"), "/reports/general-ledger", query)}})
	}
	sortReportRows(table.Rows, p.Sort, p.Direction, "code")
	return []Table{table}, nil
}
