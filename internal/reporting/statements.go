package reporting

import (
	"context"
	"fmt"
	"math/big"
	"net/url"
	"strconv"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/ledger"
)

type statementAccount struct {
	RecordID string       `db:"record_id"`
	ID       int64        `db:"account_id"`
	Code     string       `db:"code"`
	Name     string       `db:"name"`
	Type     string       `db:"type"`
	Subtype  string       `db:"subtype"`
	Normal   string       `db:"normal_balance"`
	Activity string       `db:"cash_flow_activity"`
	Active   bool         `db:"is_active"`
	Currency string       `db:"currency_code"`
	Raw      ledger.Cents `db:"raw"`
}

func (a statementAccount) natural() ledger.Cents {
	if a.Normal == "credit" {
		return -a.Raw
	}
	return a.Raw
}

func accountActivity(ctx context.Context, app core.App, company string, p Parameters, cash bool) ([]statementAccount, error) {
	params := dbx.Params{"company": company, "start": p.Start, "end": p.End, "exclude_deleted": p.ExcludeDeletedAccounts}
	dimensions, err := lineDimensions(app, ledger.CollectionJournalLines, company, p, params)
	if err != nil {
		return nil, err
	}
	addJoins, filter := "", ""
	if cash {
		addJoins = ` LEFT JOIN journal_entries original ON original.id = j.reverses_entry AND original.company = j.company
			JOIN accounts activity_account ON activity_account.id = l.account AND activity_account.company = l.company`
		filter = `
			AND activity_account.type IN ('income', 'expense')
			AND NOT (activity_account.type = 'income' AND COALESCE(NULLIF(j.source_kind, ''), original.source_kind, '') = 'invoice')
			AND NOT (activity_account.type = 'expense' AND COALESCE(NULLIF(j.source_kind, ''), original.source_kind, '') = 'bill')`
	}
	var accounts []statementAccount
	err = app.DB().NewQuery(`
		SELECT a.id AS record_id, a.public_id AS account_id, a.code, a.name, a.type, a.subtype, a.normal_balance, a.is_active, a.cash_flow_activity, a.currency_code,
		       COALESCE(activity.raw, 0) AS raw
		FROM accounts a
		LEFT JOIN (
			SELECT l.account, SUM(CAST(l.debit_cents AS INTEGER) - CAST(l.credit_cents AS INTEGER)) AS raw
			FROM journal_lines l
			JOIN journal_entries j ON j.id = l.journal_entry AND j.company = l.company
			` + addJoins + `
			WHERE l.company = {:company} AND l.is_posted = TRUE AND j.is_posted = TRUE
				AND l.entry_date BETWEEN {:start} AND {:end}` + dimensions + filter + `
			GROUP BY l.account
		) activity ON activity.account = a.id
		WHERE a.company = {:company} AND (NOT {:exclude_deleted} OR a.deleted_at = '')
		ORDER BY a.code, a.public_id`).Bind(params).WithContext(ctx).All(&accounts)
	return accounts, err
}

type paidRecognition struct {
	Account  int64        `db:"account_id"`
	Paid     int64        `db:"applied"`
	Total    int64        `db:"total"`
	Amount   ledger.Cents `db:"amount"`
	FXRate   string       `db:"fx_rate"`
	Currency string       `db:"currency_code"`
}

func cashBasisChanges(ctx context.Context, app core.App, company *core.Record, p Parameters, accounts []statementAccount) (map[int64]ledger.Cents, error) {
	result := make(map[int64]ledger.Cents, len(accounts))
	normals := make(map[int64]string, len(accounts))
	for _, a := range accounts {
		if a.Type == "income" || a.Type == "expense" {
			normals[a.ID] = a.Normal
			result[a.ID] = a.natural()
		}
	}
	for _, source := range []struct {
		doc          documentSource
		payment      documentSource
		applications string
		debit        bool
	}{
		{invoices, documentSource{table: "customer_receipts", foreignKey: "customer_receipt", date: "receipt_date", statuses: "'posted'"}, "receipt_applications", false},
		{bills, documentSource{table: "bill_payments", foreignKey: "bill_payment", date: "payment_date", statuses: "'posted'"}, "bill_payment_applications", true},
	} {
		docFilter, err := postedDocumentPredicate(app, source.doc, "d")
		if err != nil {
			return nil, err
		}
		payFilter, err := postedDocumentPredicate(app, source.payment, "payment")
		if err != nil {
			return nil, err
		}
		params := dbx.Params{"company": company.Id, "start": p.Start, "end": p.End}
		dimensions, err := lineDimensions(app, source.doc.lines, company.Id, p, params)
		if err != nil {
			return nil, err
		}
		var rows []paidRecognition
		err = app.DB().NewQuery(`
			SELECT a.public_id AS account_id, CAST(ap.amount_cents AS INTEGER) AS applied,
				CAST(d.total_cents AS INTEGER) AS total, CAST(l.line_subtotal_cents AS INTEGER) AS amount,
				d.fx_rate, d.currency_code
			FROM ` + source.applications + ` ap
			JOIN ` + source.payment.table + ` payment ON payment.id = ap.` + source.payment.foreignKey + ` AND payment.company = ap.company
			JOIN ` + source.doc.table + ` d ON d.id = ap.` + source.doc.foreignKey + ` AND d.company = ap.company
			JOIN ` + source.doc.lines + ` l ON l.` + source.doc.foreignKey + ` = d.id AND l.company = d.company
			JOIN accounts a ON a.id = l.account AND a.company = d.company
			WHERE ap.company = {:company} AND d.total_cents > 0
				AND payment.` + source.payment.date + ` BETWEEN {:start} AND {:end}
				AND ` + docFilter + ` AND ` + payFilter + dimensions).Bind(params).WithContext(ctx).All(&rows)
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			normal, ok := normals[row.Account]
			if !ok {
				continue
			}
			amount, err := prorateCents(row.Amount, min(row.Paid, row.Total), row.Total)
			if err != nil {
				return nil, err
			}
			if row.Currency != "" && !strings.EqualFold(row.Currency, company.GetString("currency_code")) {
				rate, ok := ledger.NormalizeFXRate(row.FXRate)
				if !ok {
					return nil, ledger.ErrInvalidExchangeRate
				}
				amount, err = amount.MultiplyDecimal(rate, ledger.RoundHalfAwayFromZero)
				if err != nil {
					return nil, err
				}
			}
			if source.debit != (normal == "debit") {
				amount = -amount
			}
			result[row.Account], err = result[row.Account].Add(amount)
			if err != nil {
				return nil, err
			}
		}
	}
	return result, nil
}

func prorateCents(amount ledger.Cents, numerator, denominator int64) (ledger.Cents, error) {
	product := new(big.Int).Mul(big.NewInt(int64(amount)), big.NewInt(numerator))
	divisor := big.NewInt(denominator)
	quotient, remainder := new(big.Int), new(big.Int)
	quotient.QuoRem(product, divisor, remainder)
	remainder.Abs(remainder).Lsh(remainder, 1)
	if remainder.Cmp(divisor) >= 0 {
		quotient.Add(quotient, big.NewInt(int64(product.Sign())))
	}
	if !quotient.IsInt64() {
		return 0, ledger.ErrAmountRange
	}
	return ledger.NewCents(quotient.Int64())
}

func accountAmounts(ctx context.Context, app core.App, tenant *access.AuthorizedTenant, p Parameters) ([]statementAccount, map[int64]ledger.Cents, error) {
	cash := p.Basis == "cash"
	accounts, err := accountActivity(ctx, app, tenant.Company.Id, p, cash)
	if err != nil {
		return nil, nil, err
	}
	if cash {
		result, err := cashBasisChanges(ctx, app, tenant.Company, p, accounts)
		return accounts, result, err
	}
	result := make(map[int64]ledger.Cents, len(accounts))
	for _, account := range accounts {
		result[account.ID] = account.natural()
	}
	return accounts, result, nil
}

const nonprofitNetIncomeLabel = "Excess (deficiency) of revenue over expenses"

func IncomeStatement(ctx context.Context, app core.App, tenant *access.AuthorizedTenant, p Parameters) ([]Table, error) {
	return incomeStatement(ctx, app, tenant, p, false)
}

func StatementOfOperations(ctx context.Context, app core.App, tenant *access.AuthorizedTenant, p Parameters) ([]Table, error) {
	return incomeStatement(ctx, app, tenant, p, true)
}

func incomeStatement(ctx context.Context, app core.App, tenant *access.AuthorizedTenant, p Parameters, operations bool) ([]Table, error) {
	accounts, current, err := accountAmounts(ctx, app, tenant, p)
	if err != nil {
		return nil, err
	}
	var prior map[int64]ledger.Cents
	if p.Prior != nil {
		previous := p
		previous.Period = *p.Prior
		_, prior, err = accountAmounts(ctx, app, tenant, previous)
		if err != nil {
			return nil, err
		}
	}
	tables := []Table{statementTable("income", "Income", p), statementTable("cogs", "Cost of Goods Sold", p),
		statementTable("expense", "Expenses", p)}
	totals, priorTotals := make([]ledger.Cents, len(tables)), make([]ledger.Cents, len(tables))
	for _, a := range accounts {
		var index int
		switch a.Type {
		case "income":
			index = 0
		case "expense":
			index = 2
			if a.Subtype == "cost_of_goods_sold" || a.Subtype == "cogs" {
				index = 1
			}
		default:
			continue
		}
		cur, prev := current[a.ID], prior[a.ID]
		if cur == 0 && prev == 0 {
			continue
		}
		row, err := statementRow(tenant.Company.GetString("slug"), a, cur, prev, p)
		if err != nil {
			return nil, err
		}
		tables[index].Rows = append(tables[index].Rows, row)
		totals[index], err = totals[index].Add(cur)
		if err != nil {
			return nil, err
		}
		priorTotals[index], err = priorTotals[index].Add(prev)
		if err != nil {
			return nil, err
		}
	}
	summary := newTable("summary", Column{"label", "Account", Text}, Column{"current", "Current", Cents})
	if p.Prior != nil {
		summary.Columns = append(summary.Columns, Column{"prior", "Prior", Cents})
	}
	for _, metric := range []struct {
		key            string
		current, prior ledger.Cents
	}{
		{"total_income", totals[0], priorTotals[0]}, {"total_cogs", totals[1], priorTotals[1]},
		{"total_expense", totals[2], priorTotals[2]},
		{"gross_profit", totals[0] - totals[1], priorTotals[0] - priorTotals[1]},
		{"net_income", totals[0] - totals[1] - totals[2], priorTotals[0] - priorTotals[1] - priorTotals[2]},
	} {
		if err := appendMetric(&summary, metric.key, metric.current, metric.prior, p.Prior != nil); err != nil {
			return nil, err
		}
	}
	if isNonprofit(tenant.Company) {
		labels := []string{"Total Income", "Total Cost of Goods Sold", "Total Expenses", "Gross surplus", nonprofitNetIncomeLabel}
		if operations {
			tables[0].Label = "Revenue"
			labels[0], labels[3] = "Total Revenue", "Gross Profit"
		}
		for i, row := range summary.Rows {
			row.Values["label"] = labels[i]
		}
	}
	for i := range tables {
		tables[i].Totals = map[string]any{"current": totals[i]}
		if p.Prior != nil {
			tables[i].Totals["prior"] = priorTotals[i]
		}
	}
	return append(tables, summary), nil
}

func statementTable(key, label string, p Parameters) Table {
	t := newTable(key, Column{"code", "Code", Text}, Column{"name", "Account", Text}, Column{"current", "Current", Cents})
	t.Label = label
	if p.Prior != nil {
		t.Columns = append(t.Columns, Column{"prior", "Prior", Cents}, Column{"change", "Change", Cents})
	}
	return t
}

func statementRow(slug string, account statementAccount, current, prior ledger.Cents, p Parameters) (Row, error) {
	if _, err := ledger.NewCents(int64(current)); err != nil {
		return Row{}, err
	}
	query := url.Values{"start": {p.Start}, "end": {p.End}, "account": {strconv.FormatInt(account.ID, 10)}}
	for name, id := range map[string]int64{"class": p.Class, "location": p.Location, "fund": p.Fund} {
		if id != 0 {
			query.Set(name, strconv.FormatInt(id, 10))
		}
	}
	values := map[string]any{"code": account.Code, "name": account.Name, "current": current}
	drills := make(map[string]Drill)
	if p.Basis != "cash" {
		drills["current"] = companyDrill(slug, "/reports/transactions", query)
	}
	if p.Prior != nil {
		change, err := current.Sub(prior)
		if err != nil {
			return Row{}, err
		}
		values["prior"], values["change"] = prior, change
		if p.Basis != "cash" {
			oldQuery := url.Values{}
			for k, value := range query {
				oldQuery[k] = value
			}
			oldQuery.Set("start", p.Prior.Start)
			oldQuery.Set("end", p.Prior.End)
			drills["prior"] = companyDrill(slug, "/reports/transactions", oldQuery)
		}
	}
	return Row{Values: values, Drills: drills}, nil
}

func appendMetric(summary *Table, key string, current, prior ledger.Cents, comparing bool) error {
	if _, err := ledger.NewCents(int64(current)); err != nil {
		return err
	}
	values := map[string]any{"metric": key, "label": metricLabel(key), "current": current}
	if comparing {
		if _, err := ledger.NewCents(int64(prior)); err != nil {
			return err
		}
		values["prior"] = prior
	}
	summary.Rows = append(summary.Rows, Row{Values: values})
	return nil
}

type cashFlowTotals struct {
	operating, investing, financing, beginning, ending, netIncome ledger.Cents
}

func CashFlow(ctx context.Context, app core.App, tenant *access.AuthorizedTenant, p Parameters) ([]Table, error) {
	accounts, err := accountActivity(ctx, app, tenant.Company.Id, p, false)
	if err != nil {
		return nil, err
	}
	current, totals, err := cashFlowPeriod(ctx, app, tenant.Company.Id, p, accounts)
	if err != nil {
		return nil, err
	}
	var prior map[int64]ledger.Cents
	var old cashFlowTotals
	if p.Prior != nil {
		previous := p
		previous.Period = *p.Prior
		oldAccounts, err := accountActivity(ctx, app, tenant.Company.Id, previous, false)
		if err != nil {
			return nil, err
		}
		prior, old, err = cashFlowPeriod(ctx, app, tenant.Company.Id, previous, oldAccounts)
		if err != nil {
			return nil, err
		}
	}
	tables := []Table{statementTable("operating", "Operating Activities", p), statementTable("investing", "Investing Activities", p),
		statementTable("financing", "Financing Activities", p)}
	for _, a := range accounts {
		cur, prev := current[a.ID], prior[a.ID]
		if cur == 0 && prev == 0 {
			continue
		}
		index := cashFlowBucket(a)
		if index < 0 {
			return nil, fmt.Errorf("unexpected cash flow account %d", a.ID)
		}
		row, err := statementRow(tenant.Company.GetString("slug"), a, cur, prev, p)
		if err != nil {
			return nil, err
		}
		tables[index].Rows = append(tables[index].Rows, row)
	}
	summary := newTable("summary", Column{"label", "Account", Text}, Column{"current", "Current", Cents})
	if p.Prior != nil {
		summary.Columns = append(summary.Columns, Column{"prior", "Prior", Cents})
	}
	netChange := totals.operating + totals.investing + totals.financing
	priorChange := old.operating + old.investing + old.financing
	for _, metric := range []struct {
		key            string
		current, prior ledger.Cents
	}{
		{"net_income", totals.netIncome, old.netIncome}, {"total_operating", totals.operating, old.operating},
		{"total_investing", totals.investing, old.investing}, {"total_financing", totals.financing, old.financing},
		{"net_change", netChange, priorChange}, {"cash_beginning", totals.beginning, old.beginning}, {"cash_ending", totals.ending, old.ending},
	} {
		if err := appendMetric(&summary, metric.key, metric.current, metric.prior, p.Prior != nil); err != nil {
			return nil, err
		}
	}
	summary.Totals = map[string]any{"reconciles": totals.beginning+netChange == totals.ending}
	return append(tables, summary), nil
}

func cashFlowPeriod(ctx context.Context, app core.App, company string, p Parameters, accounts []statementAccount) (map[int64]ledger.Cents, cashFlowTotals, error) {
	first, _ := time.Parse(time.DateOnly, p.Start)
	opening, err := accountActivity(ctx, app, company, Parameters{Period: Period{Start: "0001-01-01", End: first.AddDate(0, 0, -1).Format(time.DateOnly)}, ExcludeDeletedAccounts: p.ExcludeDeletedAccounts}, false)
	if err != nil {
		return nil, cashFlowTotals{}, err
	}
	var totals cashFlowTotals
	for _, account := range opening {
		if account.Subtype == "bank" {
			totals.beginning, err = totals.beginning.Add(account.natural())
			if err != nil {
				return nil, cashFlowTotals{}, err
			}
		}
	}
	totals.ending = totals.beginning
	amounts := make(map[int64]ledger.Cents)
	for _, account := range accounts {
		var target *ledger.Cents
		value := account.natural()
		switch {
		case account.Subtype == "bank":
			target = &totals.ending
		case account.Type == "income":
			target = &totals.netIncome
		case account.Type == "expense":
			target = &totals.netIncome
			value = -value
		default:
			value = -account.Raw
			switch cashFlowBucket(account) {
			case 0:
				target = &totals.operating
			case 1:
				target = &totals.investing
			case 2:
				target = &totals.financing
			default:
				continue
			}
			amounts[account.ID] = value
		}
		*target, err = target.Add(value)
		if err != nil {
			return nil, cashFlowTotals{}, err
		}
	}
	totals.operating, err = totals.operating.Add(totals.netIncome)
	return amounts, totals, err
}

func cashFlowBucket(account statementAccount) int {
	if account.Subtype == "bank" || account.Type == "income" || account.Type == "expense" {
		return -1
	}
	switch account.Activity {
	case "operating":
		return 0
	case "investing":
		return 1
	case "financing":
		return 2
	}
	switch account.Subtype {
	case "fixed_asset", "other_asset":
		return 1
	case "long_term_liability", "other_liability", "equity", "retained_earnings",
		"unrestricted_net_assets", "restricted_net_assets", "endowment_net_assets":
		return 2
	}
	if account.Type == "equity" {
		return 2
	}
	return 0
}

func CashOnHand(ctx context.Context, app core.App, tenant *access.AuthorizedTenant, p Parameters) ([]Table, error) {
	accounts, err := accountActivity(ctx, app, tenant.Company.Id, Parameters{Period: Period{Start: "0001-01-01", End: p.AsOf}, ExcludeDeletedAccounts: p.ExcludeDeletedAccounts}, false)
	if err != nil {
		return nil, err
	}
	table := newTable("accounts", Column{"code", "Code", Text}, Column{"name", "Account", Text},
		Column{"subtype", "Subtype", Text}, Column{"active", "Active", Boolean}, Column{"balance", "Balance", Cents})
	var total ledger.Cents
	for _, a := range accounts {
		var label string
		switch a.Subtype {
		case "bank":
			label = "Bank"
		case "undeposited_funds":
			if p.Kind == "bank" {
				continue
			}
			label = "Undeposited Funds"
		default:
			continue
		}
		balance := a.natural()
		total, err = total.Add(balance)
		if err != nil {
			return nil, err
		}
		asOf, _ := time.Parse(time.DateOnly, p.AsOf)
		month := tenant.Company.GetInt("fiscal_year_start_month")
		if month == 0 {
			month = 1
		}
		query := url.Values{"account": {strconv.FormatInt(a.ID, 10)}, "start": {fiscalStart(asOf, month).Format(time.DateOnly)}, "end": {p.AsOf}}
		table.Rows = append(table.Rows, Row{Values: map[string]any{
			"code": a.Code, "name": a.Name, "subtype": label, "active": a.Active, "balance": balance,
		}, Drills: map[string]Drill{"name": companyDrill(tenant.Company.GetString("slug"), "/reports/general-ledger", query)}})
	}
	table.Totals = map[string]any{"balance": total}
	return []Table{table}, nil
}
