package reporting

import (
	"context"
	"time"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/ledger"
)

func NetAssetRollForward(ctx context.Context, app core.App, tenant *access.AuthorizedTenant, p Parameters) ([]Table, error) {
	start, _ := time.Parse(time.DateOnly, p.Start)
	before := start.AddDate(0, 0, -1).Format(time.DateOnly)
	company := tenant.Company.Id
	beginning, err := netAssetBalances(ctx, app, company, before)
	if err != nil {
		return nil, err
	}
	ending, err := netAssetBalances(ctx, app, company, p.End)
	if err != nil {
		return nil, err
	}
	table := newTable("net_assets", Column{"label", "Class", Text}, Column{"opening", "Opening", Cents},
		Column{"excess", "Excess of Revenue Over Expenses", Cents}, Column{"other", "Other Changes", Cents}, Column{"closing", "Closing", Cents})
	labels := []string{"Unrestricted net assets", "Restricted net assets", "Endowment net assets"}
	keys := []string{"unrestricted", "restricted", "endowment"}
	var totals [4]ledger.Cents
	for i, label := range labels {
		if i == 2 && !ending.endowment {
			continue
		}
		var excess ledger.Cents
		if i == 0 {
			excess = ending.surplus - beginning.surplus
		}
		opening, closing := beginning.classes[i], ending.classes[i]
		other := closing - opening - excess
		for j, amount := range []ledger.Cents{opening, excess, other, closing} {
			totals[j], err = totals[j].Add(amount)
			if err != nil {
				return nil, err
			}
		}
		table.Rows = append(table.Rows, Row{Values: map[string]any{
			"class": keys[i], "label": label, "opening": opening, "excess": excess, "other": other, "closing": closing,
		}})
	}
	table.Totals = map[string]any{"opening": totals[0], "excess": totals[1], "other": totals[2], "closing": totals[3],
		"reconciles": totals[0]+totals[1]+totals[2] == totals[3]}
	return []Table{table}, nil
}

type netAssetBalance struct {
	classes   [3]ledger.Cents
	surplus   ledger.Cents
	endowment bool
}

func netAssetBalances(ctx context.Context, app core.App, company, asOf string) (netAssetBalance, error) {
	var balances netAssetBalance
	accounts, err := accountActivity(ctx, app, company, Parameters{Period: Period{Start: "0001-01-01", End: asOf}}, false)
	if err != nil {
		return balances, err
	}
	for _, account := range accounts {
		switch account.Type {
		case "income":
			balances.surplus, err = balances.surplus.Add(account.natural())
		case "expense":
			balances.surplus, err = balances.surplus.Sub(account.natural())
		case "equity":
			i := 0
			switch account.Subtype {
			case "restricted_net_assets":
				i = 1
			case "endowment_net_assets":
				i, balances.endowment = 2, true
			}
			balances.classes[i], err = balances.classes[i].Add(account.natural())
		}
		if err != nil {
			return balances, err
		}
	}
	balances.classes[0], err = balances.classes[0].Add(balances.surplus)
	return balances, err
}
