package mcp

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/ledger"
	"github.com/compdani/lineledger/internal/reporting"
)

func financialSummary(policy *access.Access) toolHandler {
	return func(ctx context.Context, app core.App, tenant *access.AuthorizedTenant, args arguments) (string, error) {
		c := tenant.Company
		period, label, err := reportPeriod(c, args)
		if err != nil {
			return "", err
		}
		svc := ledger.NewService(app, policy)
		profit, err := svc.MCPProfitAndLoss(ctx, tenant.Principal, c.Id, period.Start, period.End)
		if err != nil {
			return "", err
		}
		sheet, err := svc.MCPBalanceSheet(ctx, tenant.Principal, c.Id, period.End)
		if err != nil {
			return "", err
		}
		cash, err := reporting.CashOnHand(ctx, app, tenant, reporting.Parameters{Period: reporting.Period{AsOf: period.End}, Kind: "bank", ExcludeDeletedAccounts: true})
		if err != nil {
			return "", err
		}
		ar, err := agingTotals(ctx, app, tenant, true, false)
		if err != nil {
			return "", err
		}
		ap, err := agingTotals(ctx, app, tenant, false, false)
		if err != nil {
			return "", err
		}
		netLabel, net := profitLabel(profit.NetIncomeCents)
		return lines([]string{
			fmt.Sprintf("Financial summary for %s (%s):", c.GetString("name"), label), "",
			"• Income: " + money(c, profit.TotalIncomeCents),
			"• Expenses: " + money(c, profit.TotalExpensesCents+profit.TotalCOGSCents),
			"• " + netLabel + " for the period: " + money(c, net),
			"• Net income, fiscal year to date: " + money(c, sheet.CurrentNetIncomeCents),
			"• Cash in the bank: " + money(c, amount(cash[0].Totals, "balance")),
			"• Owed to you (accounts receivable): " + money(c, amount(ar.Totals, "total")),
			"• You owe (accounts payable): " + money(c, amount(ap.Totals, "total")),
		})
	}
}

func profitLabel(amount ledger.Cents) (string, ledger.Cents) {
	if amount < 0 {
		return "Loss", -amount
	}
	return "Profit", amount
}

func profitAndLoss(policy *access.Access) toolHandler {
	return func(ctx context.Context, app core.App, tenant *access.AuthorizedTenant, args arguments) (string, error) {
		c := tenant.Company
		period, label, err := reportPeriod(c, args)
		if err != nil {
			return "", err
		}
		profit, err := ledger.NewService(app, policy).MCPProfitAndLoss(ctx, tenant.Principal, c.Id, period.Start, period.End)
		if err != nil {
			return "", err
		}
		expenses := append(profit.Expenses, profit.CostOfGoodsSold...)
		slices.SortStableFunc(expenses, func(a, b ledger.StatementLine) int { return strings.Compare(a.Code, b.Code) })
		out := []string{fmt.Sprintf("Profit & loss for %s (%s):", c.GetString("name"), label), "", "Income"}
		out = appendStatement(out, c, profit.Income)
		out = append(out, "  Total income: "+money(c, profit.TotalIncomeCents), "", "Expenses")
		out = appendStatement(out, c, expenses)
		kind, net := profitLabel(profit.NetIncomeCents)
		return lines(append(out, "  Total expenses: "+money(c, profit.TotalExpensesCents+profit.TotalCOGSCents), "",
			"Net "+strings.ToLower(kind)+": "+money(c, net)))
	}
}

func appendStatement(out []string, company *core.Record, accounts []ledger.StatementLine) []string {
	if len(accounts) == 0 {
		return append(out, "  (no activity)")
	}
	for _, line := range accounts {
		out = append(out, "  "+line.Name+": "+money(company, line.BalanceCents))
	}
	return out
}

func balanceSheet(policy *access.Access) toolHandler {
	return func(ctx context.Context, app core.App, tenant *access.AuthorizedTenant, args arguments) (string, error) {
		c := tenant.Company
		date, err := asOf(c, args)
		if err != nil {
			return "", err
		}
		sheet, err := ledger.NewService(app, policy).MCPBalanceSheet(ctx, tenant.Principal, c.Id, date)
		if err != nil {
			return "", err
		}
		return lines([]string{
			"Balance sheet as of " + date + ":", "",
			"Total Assets: " + money(c, sheet.TotalAssetsCents), "",
			"Total Liabilities: " + money(c, sheet.TotalLiabilitiesCents), "",
			"Equity:",
			"  Equity accounts: " + money(c, sheet.PostedEquityCents),
			"  Retained earnings (prior years): " + money(c, sheet.PriorRetainedEarningsCents),
			"  Net income (current year): " + money(c, sheet.CurrentNetIncomeCents),
			"  Total Equity: " + money(c, sheet.TotalEquityCents), "",
			"Liabilities + Equity: " + money(c, sheet.TotalLiabilitiesCents+sheet.TotalEquityCents), "",
			"Accounting equation: Assets = Liabilities + Equity",
			money(c, sheet.TotalAssetsCents) + " = " + money(c, sheet.TotalLiabilitiesCents) + " + " + money(c, sheet.TotalEquityCents),
		})
	}
}

func trialBalance(policy *access.Access) toolHandler {
	return func(ctx context.Context, app core.App, tenant *access.AuthorizedTenant, args arguments) (string, error) {
		c := tenant.Company
		asOf, err := asOf(c, args)
		if err != nil {
			return "", err
		}
		trial, err := ledger.NewService(app, policy).MCPTrialBalance(ctx, tenant.Principal, c.Id, asOf)
		if err != nil {
			return "", err
		}
		date, _ := time.Parse(time.DateOnly, asOf)
		out := []string{fmt.Sprintf("Trial balance for %s as of %s:", c.GetString("name"), formattedDate(date)), ""}
		if len(trial.Accounts) == 0 {
			out = append(out, "(No accounts have a non-zero balance.)")
		}
		for _, row := range trial.Accounts {
			debit, credit := "—", "—"
			if row.DebitCents != 0 {
				debit = money(c, row.DebitCents)
			}
			if row.CreditCents != 0 {
				credit = money(c, row.CreditCents)
			}
			out = append(out, fmt.Sprintf("• %s — Debit: %s, Credit: %s", strings.TrimSpace(row.Code+" "+row.Name), debit, credit))
		}
		status := "The trial balance is in balance (total debits equal total credits)."
		if trial.TotalDebitCents != trial.TotalCreditCents {
			status = "Warning: total debits do not equal total credits."
		}
		return lines(append(out, "", "Total debits: "+money(c, trial.TotalDebitCents),
			"Total credits: "+money(c, trial.TotalCreditCents), status))
	}
}

func cashFlow(ctx context.Context, app core.App, tenant *access.AuthorizedTenant, args arguments) (string, error) {
	c := tenant.Company
	period, label, err := reportPeriod(c, args)
	if err != nil {
		return "", err
	}
	tables, err := reporting.CashFlow(ctx, app, tenant, reporting.Parameters{Period: period, ExcludeDeletedAccounts: true})
	if err != nil {
		return "", err
	}
	summary := make(map[string]ledger.Cents)
	for _, row := range tables[3].Rows {
		summary[fmt.Sprint(row.Values["metric"])] = amount(row.Values, "current")
	}
	out := []string{fmt.Sprintf("Statement of Cash Flows for %s (%s)", c.GetString("name"), label)}
	for _, table := range tables[:3] {
		out = append(out, "", title(table.Key)+" activities:")
		if table.Key == "operating" {
			out = append(out, "  Net income: "+money(c, summary["net_income"]))
		}
		for _, row := range table.Rows {
			out = append(out, fmt.Sprintf("  %s: %s", row.Values["name"], money(c, amount(row.Values, "current"))))
		}
		out = append(out, "  Net cash from "+table.Key+" activities: "+money(c, summary["total_"+table.Key]))
	}
	return lines(append(out, "", "Net change in cash: "+money(c, summary["net_change"]),
		"Cash at beginning of period: "+money(c, summary["cash_beginning"]), "Cash at end of period: "+money(c, summary["cash_ending"])))
}

func agingTotals(ctx context.Context, app core.App, tenant *access.AuthorizedTenant, receivable, onlyPositive bool) (reporting.Table, error) {
	tables, err := reporting.Aging(receivable)(ctx, app, tenant, reporting.Parameters{
		Period:   reporting.Period{AsOf: companyToday(tenant.Company).Format(time.DateOnly)},
		OpenOnly: onlyPositive, Kind: "named_contacts",
	})
	if err != nil {
		return reporting.Table{}, err
	}
	return tables[0], nil
}

func receivablesPayables(receivable bool) toolHandler {
	return func(ctx context.Context, app core.App, tenant *access.AuthorizedTenant, args arguments) (string, error) {
		table, err := agingTotals(ctx, app, tenant, receivable, true)
		if err != nil {
			return "", err
		}
		c := tenant.Company
		name := c.GetString("name")
		total := money(c, amount(table.Totals, "total"))
		singular := "vendor"
		heading := fmt.Sprintf("Vendors %s owes money (total %s):", name, total)
		empty := fmt.Sprintf("%s doesn't owe any vendors right now — accounts payable is %s.", name, money(c, 0))
		if receivable {
			singular = "customer"
			heading = fmt.Sprintf("Customers who owe %s money (total %s):", name, total)
			empty = fmt.Sprintf("No customers currently owe %s any money — accounts receivable is %s.", name, money(c, 0))
		}
		if len(table.Rows) == 0 {
			return empty, nil
		}
		limit := min(len(table.Rows), min(100, max(1, args.number("limit", 25))))
		out := []string{heading, ""}
		for _, row := range sortedRows(table.Rows, "total")[:limit] {
			out = append(out, fmt.Sprintf("• %s: %s", row.Values["name"], money(c, amount(row.Values, "total"))))
		}
		if len(table.Rows) > limit {
			out = append(out, "", fmt.Sprintf("…and %d more %s(s) with smaller balances.", len(table.Rows)-limit, singular))
		}
		return lines(out)
	}
}

func accountBalance(ctx context.Context, app core.App, tenant *access.AuthorizedTenant, args arguments) (string, error) {
	query := args.text("account")
	if query == "" {
		return `Please provide an "account" name or code to look up.`, nil
	}
	matches, err := records(app, tenant, "accounts", "code = {:query} || name ~ {:query}", "code,public_id", 0, dbx.Params{"query": query})
	if err != nil {
		return "", err
	}
	switch len(matches) {
	case 0:
		return fmt.Sprintf("No account matched %q. Try a different name or the account code.", query), nil
	case 1:
	default:
		out := []string{fmt.Sprintf("Several accounts match %q. Please specify the exact account code:", query), ""}
		for _, a := range matches {
			out = append(out, "- "+accountLabel(a))
		}
		return lines(out)
	}
	c := tenant.Company
	period, label, err := reportPeriod(c, args)
	if err != nil {
		return "", err
	}
	a := matches[0]
	tables, err := reporting.GeneralLedger(ctx, app, tenant, reporting.Parameters{Period: period, Account: int64(a.GetInt("public_id"))})
	if err != nil {
		return "", err
	}
	table := tables[0]
	balances, err := reporting.AccountList(ctx, app, tenant, reporting.Parameters{Period: reporting.Period{AsOf: period.End}, Inactive: true})
	if err != nil {
		return "", err
	}
	var balance ledger.Cents
	for _, row := range balances[0].Rows {
		if row.Values["id"] == int64(a.GetInt("public_id")) {
			balance = amount(row.Values, "balance")
			break
		}
	}
	out := []string{"Account: " + accountLabel(a), "Balance as of " + period.End + ": " + money(c, balance),
		fmt.Sprintf("Activity window: %s (%s to %s)", label, period.Start, period.End), "Opening balance: " + money(c, amount(table.Totals, "opening")),
		"Closing balance: " + money(c, amount(table.Totals, "closing")), ""}
	if len(table.Rows) == 0 {
		return lines(append(out, "No ledger activity in this period."))
	}
	out = append(out, "Recent ledger lines (most recent first):")
	for i := len(table.Rows) - 1; i >= max(0, len(table.Rows)-10); i-- {
		row := table.Rows[i].Values
		memo := ""
		if value, ok := row["memo"].(string); ok && value != "" {
			memo = " — " + value
		}
		out = append(out, fmt.Sprintf("- %s %s: debit %s, credit %s, running %s%s", row["date"], row["entry_no"],
			money(c, amount(row, "debit")), money(c, amount(row, "credit")), money(c, amount(row, "running")), memo))
	}
	return lines(out)
}

func accountLabel(a *core.Record) string {
	return fmt.Sprintf("%s — %s (%s)", a.GetString("code"), a.GetString("name"), title(a.GetString("type")))
}
