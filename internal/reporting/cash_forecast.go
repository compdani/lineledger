package reporting

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/ledger"
)

type forecastItem struct {
	Date   string       `db:"date"`
	Amount ledger.Cents `db:"amount"`
	Label  string       `db:"label"`
	Kind   string
	Detail string
	Source string `db:"source"`
}

type forecastPeriod struct {
	start, end time.Time
	label      string
	in, out    ledger.Cents
}

func CashFlowForecast(ctx context.Context, app core.App, tenant *access.AuthorizedTenant, p Parameters) ([]Table, error) {
	today, _ := time.Parse(time.DateOnly, p.AsOf)
	company := tenant.Company.Id
	periods := forecastPeriods(today, p.Kind)
	horizon := periods[len(periods)-1].end
	opening, err := forecastCash(ctx, app, company, p.AsOf)
	if err != nil {
		return nil, err
	}
	position, err := forecastCashPosition(ctx, app, company, p.AsOf, opening)
	if err != nil {
		return nil, err
	}
	delay, err := forecastCollectionDelay(ctx, app, company, today)
	if err != nil {
		return nil, err
	}
	lookback := Parameters{Period: Period{Start: today.AddDate(0, 0, -90).Format(time.DateOnly), End: today.AddDate(0, 0, -1).Format(time.DateOnly)}}
	accounts, err := accountActivity(ctx, app, company, lookback, false)
	if err != nil {
		return nil, err
	}
	_, cashFlow, err := cashFlowPeriod(ctx, app, company, lookback, accounts)
	if err != nil {
		return nil, err
	}
	daily := cashFlow.operating / 90

	scheduled, err := forecastScheduled(ctx, app, company, p.AsOf, horizon.Format(time.DateOnly))
	if err != nil {
		return nil, err
	}
	table := newTable("forecast", Column{"start", "Start", Date}, Column{"end", "End", Date}, Column{"label", "Period", Text},
		Column{"scheduled_in_cents", "Scheduled In", Cents}, Column{"scheduled_out_cents", "Scheduled Out", Cents},
		Column{"committed_net_cents", "Committed Net", Cents}, Column{"committed_closing_cents", "Committed Closing", Cents},
		Column{"runrate_net_cents", "Run Rate", Cents}, Column{"projected_closing_cents", "Projected Closing", Cents}, Column{"below_floor", "Below Floor", Boolean})
	itemColumns := []Column{{"date", "Expected Date", Date}, {"kind", "Source", Text}, {"label", "Document", Text},
		{"amount_cents", "Amount", Cents}, {"detail", "Details", Text}}
	items := newTable("items", append(itemColumns, Column{"period", "Period", Integer}, Column{"inflow", "Inflow", Boolean})...)
	doubtful := newTable("doubtful_receivables", itemColumns...)
	var doubtfulTotal ledger.Cents
	itemGroups := make([][2][]forecastItem, len(periods))
	add := func(item forecastItem, inflow bool) error {
		date, err := parseDate(item.Date)
		if err != nil {
			return err
		}
		if date.After(horizon) {
			return nil
		}
		i := slices.IndexFunc(periods, func(period forecastPeriod) bool { return !date.After(period.end) })
		amount := &periods[i].out
		direction := 1
		if inflow {
			amount = &periods[i].in
			direction = 0
		}
		*amount, err = amount.Add(item.Amount)
		if err != nil {
			return err
		}
		itemGroups[i][direction] = append(itemGroups[i][direction], item)
		return nil
	}
	for _, source := range []documentSource{invoices, bills} {
		documents, err := forecastOpenDocuments(ctx, app, company, source)
		if err != nil {
			return nil, err
		}
		for _, item := range documents {
			item.Kind = "bill"
			inflow := source.table == invoices.table
			due, err := parseDate(item.Date)
			if err != nil {
				return nil, err
			}
			overdue := max(0, int((today.Unix()-due.Unix())/86400))
			expected := due
			detail := []string{"due " + due.Format("Jan 2")}
			if overdue > 0 {
				detail = append(detail, fmt.Sprintf("%d days overdue", overdue))
			}
			if inflow {
				item.Kind = "invoice"
				if overdue > p.DoubtfulDays {
					item.Detail = strings.Join(detail, ", ") + " — not counted"
					doubtful.Rows = append(doubtful.Rows, Row{Values: forecastItemRow(item)})
					doubtfulTotal, err = doubtfulTotal.Add(item.Amount)
					if err != nil {
						return nil, err
					}
					continue
				}
				expected = due.AddDate(0, 0, delay)
				item.Date = expected.Format(time.DateOnly)
			}
			if expected.Before(today) {
				detail = append(detail, "counted now")
			} else if inflow && delay > 0 {
				detail = append(detail, fmt.Sprintf("expected %s (customers typically pay %d days late)", expected.Format("Jan 2"), delay))
			}
			item.Detail = strings.Join(detail, " · ")
			if err := add(item, inflow); err != nil {
				return nil, err
			}
		}
	}
	for _, item := range scheduled {
		item.Kind = "scheduled"
		date, err := parseDate(item.Date)
		if err != nil {
			return nil, err
		}
		item.Detail = forecastSourceLabel(item.Source) + " dated " + date.Format("Jan 2")
		inflow := item.Amount > 0
		item.Amount = max(item.Amount, -item.Amount)
		if err := add(item, inflow); err != nil {
			return nil, err
		}
	}
	for index, groups := range itemGroups {
		for direction, group := range groups {
			slices.SortStableFunc(group, func(a, b forecastItem) int { return cmp.Compare(b.Amount, a.Amount) })
			const maxItems = 12
			if len(group) > maxItems {
				tail := group[maxItems-1:]
				more := forecastItem{Kind: "more", Date: tail[0].Date, Label: fmt.Sprintf("%d more items", len(tail))}
				for _, item := range tail {
					more.Amount, err = more.Amount.Add(item.Amount)
					if err != nil {
						return nil, err
					}
				}
				group = append(group[:maxItems-1], more)
			}
			for _, item := range group {
				values := forecastItemRow(item)
				values["period"], values["inflow"] = index, direction == 0
				items.Rows = append(items.Rows, Row{Values: values})
			}
		}
	}
	var firstBreach, firstBreachIndex any
	committed, projected, lowest := opening, opening, opening
	lowestIndex := -1
	for i, period := range periods {
		net := period.in - period.out
		committed, err = committed.Add(net)
		if err != nil {
			return nil, err
		}
		days := (period.end.Unix()-period.start.Unix())/86400 + 1
		runrate := daily * ledger.Cents(days)
		projected, err = projected.Add(net + runrate)
		if err != nil {
			return nil, err
		}
		end := period.end.Format(time.DateOnly)
		below := committed < p.FloorCents
		if below && firstBreach == nil {
			firstBreach, firstBreachIndex = end, i
		}
		if committed < lowest {
			lowest, lowestIndex = committed, i
		}
		table.Rows = append(table.Rows, Row{Values: map[string]any{
			"index": i, "start": period.start.Format(time.DateOnly), "end": end, "label": period.label,
			"scheduled_in_cents": period.in, "scheduled_out_cents": period.out, "committed_net_cents": net,
			"committed_closing_cents": committed, "runrate_net_cents": runrate,
			"projected_closing_cents": projected, "below_floor": below,
		}})
	}
	table.Totals = map[string]any{
		"opening_cents": opening, "runrate_daily_cents": daily, "collection_delay_days": delay,
		"doubtful_after_days": p.DoubtfulDays, "doubtful_receivables_cents": doubtfulTotal, "floor_cents": p.FloorCents,
		"lowest_committed_cents": lowest, "lowest_committed_index": lowestIndex, "breaches_floor": firstBreach != nil, "first_breach_date": firstBreach,
		"first_breach_index": firstBreachIndex,
	}
	doubtful.Totals = map[string]any{"amount_cents": doubtfulTotal}
	return []Table{table, items, doubtful, position}, nil
}

// ForecastSummary is the committed-cash view the daily insight detectors use.
// It runs the same forecaster as the staff report, so the runway and shortfall
// figures are identical to reports/cash-flow-forecast.
type ForecastSummary struct {
	OpeningCents     ledger.Cents `json:"opening_cents"`
	LowestCents      ledger.Cents `json:"lowest_committed_cents"`
	BreachesFloor    bool         `json:"breaches_floor"`
	FirstBreachDate  string       `json:"first_breach_date"`
	CollectionDelay  int          `json:"collection_delay_days"`
	DoubtfulCents    ledger.Cents `json:"doubtful_receivables_cents"`
	DoubtfulAfterDay int          `json:"doubtful_after_days"`
}

// ForecastSummaryFor computes the 13-week committed forecast without a tenant
// principal. Callers must already hold the company record through their own
// authorization (the insight generator runs inside the app, not a request).
func ForecastSummaryFor(ctx context.Context, app core.App, company *core.Record, today time.Time) (ForecastSummary, error) {
	if app == nil || company == nil {
		return ForecastSummary{}, fmt.Errorf("forecast summary requires an app and company")
	}
	tables, err := CashFlowForecast(ctx, app, &access.AuthorizedTenant{Company: company}, Parameters{
		Period:       Period{AsOf: today.Format(time.DateOnly)},
		Kind:         "week",
		DoubtfulDays: 90,
	})
	if err != nil {
		return ForecastSummary{}, err
	}
	for _, table := range tables {
		if table.Key != "forecast" {
			continue
		}
		summary := ForecastSummary{
			OpeningCents:     centsValue(table.Totals["opening_cents"]),
			LowestCents:      centsValue(table.Totals["lowest_committed_cents"]),
			BreachesFloor:    boolValue(table.Totals["breaches_floor"]),
			CollectionDelay:  intValue(table.Totals["collection_delay_days"]),
			DoubtfulCents:    centsValue(table.Totals["doubtful_receivables_cents"]),
			DoubtfulAfterDay: intValue(table.Totals["doubtful_after_days"]),
		}
		if value, ok := table.Totals["first_breach_date"].(string); ok {
			summary.FirstBreachDate = value
		}
		return summary, nil
	}
	return ForecastSummary{}, fmt.Errorf("forecast summary table missing")
}

func centsValue(value any) ledger.Cents {
	switch typed := value.(type) {
	case ledger.Cents:
		return typed
	case int64:
		return ledger.Cents(typed)
	case int:
		return ledger.Cents(typed)
	default:
		return 0
	}
}

func intValue(value any) int {
	switch typed := value.(type) {
	case int:
		return typed
	case int64:
		return int(typed)
	default:
		return 0
	}
}

func boolValue(value any) bool {
	flag, _ := value.(bool)
	return flag
}

func forecastPeriods(today time.Time, kind string) []forecastPeriod {
	periods := make([]forecastPeriod, 13)
	for i := range periods {
		start := today.AddDate(0, 0, i*7)
		periods[i] = forecastPeriod{start: start, end: start.AddDate(0, 0, 6), label: "Wk of " + start.Format("Jan 2")}
	}
	if kind == "month" {
		periods = periods[:6]
		month := time.Date(today.Year(), today.Month(), 1, 0, 0, 0, 0, time.UTC)
		for i := range periods {
			start := month.AddDate(0, i, 0)
			periods[i] = forecastPeriod{start: start, end: start.AddDate(0, 1, -1), label: start.Format("Jan 2006")}
		}
		periods[0].start = today
	}
	return periods
}

func forecastItemRow(item forecastItem) map[string]any {
	return map[string]any{"date": item.Date, "kind": item.Kind, "label": item.Label, "amount_cents": item.Amount, "detail": item.Detail}
}

func forecastSourceLabel(kind string) string {
	switch kind {
	case "", "manual":
		return "Journal entry"
	case "opening_balance":
		return "Opening balances"
	case "bank_reconciliation":
		return "Bank reconciliation"
	case "tax_return":
		return "Tax return"
	case "tax_return_payment", "tax_payment":
		return "Tax return payment"
	default:
		return sourceLabel(kind)
	}
}

func forecastCash(ctx context.Context, app core.App, company, cutoff string) (ledger.Cents, error) {
	accounts, err := accountActivity(ctx, app, company, Parameters{Period: Period{Start: "0001-01-01", End: cutoff}}, false)
	if err != nil {
		return 0, err
	}
	var opening ledger.Cents
	for _, account := range accounts {
		if account.Subtype == "bank" || account.Subtype == "undeposited_funds" {
			opening, err = opening.Add(account.natural())
			if err != nil {
				return 0, err
			}
		}
	}
	return opening, nil
}

func forecastOpenDocuments(ctx context.Context, app core.App, company string, source documentSource) ([]forecastItem, error) {
	source.statuses = "'posted', 'partial'"
	filter, err := postedDocumentPredicate(app, source, "d")
	if err != nil {
		return nil, err
	}
	collection, err := app.FindCachedCollectionByNameOrId(source.table)
	if err != nil {
		return nil, err
	}
	balance := "CAST(d.total_cents AS INTEGER) - CAST(d.amount_paid_cents AS INTEGER)"
	if collection.Fields.GetByName("reconciled_cents") != nil {
		balance += " - CAST(d.reconciled_cents AS INTEGER)"
	}
	kind := "Bill"
	if source.table == invoices.table {
		kind = "Invoice"
	}
	var rows []forecastItem
	err = app.DB().NewQuery(`
		SELECT COALESCE(NULLIF(d.due_date, ''), d.` + source.date + `) AS date, ` + balance + ` AS amount,
			{:kind} || ' ' || d.` + source.number + ` || COALESCE(' · ' || NULLIF(c.display_name, ''), '') AS label
		FROM ` + source.table + ` d
		LEFT JOIN contacts c ON c.id = d.contact AND c.company = d.company AND c.deleted_at = ''
		WHERE d.company = {:company} AND ` + filter + ` AND ` + balance + ` > 0
		ORDER BY d.public_id`).Bind(dbx.Params{"company": company, "kind": kind}).WithContext(ctx).All(&rows)
	return rows, err
}

func forecastScheduled(ctx context.Context, app core.App, company, today, horizon string) ([]forecastItem, error) {
	var rows []forecastItem
	err := app.DB().NewQuery(`
		SELECT j.entry_date AS date, COALESCE(NULLIF(j.memo,''),j.entry_no) AS label, j.source_kind AS source,
			SUM(CAST(l.debit_cents AS INTEGER) - CAST(l.credit_cents AS INTEGER)) AS amount
		FROM journal_lines l
		JOIN journal_entries j ON j.id = l.journal_entry AND j.company = l.company
		JOIN accounts a ON a.id = l.account AND a.company = l.company
		WHERE l.company = {:company} AND l.is_posted = TRUE AND j.is_posted = TRUE
			AND a.subtype IN ('bank','undeposited_funds') AND l.entry_date > {:today} AND l.entry_date <= {:horizon}
		GROUP BY j.id HAVING amount != 0 ORDER BY j.entry_date, j.public_id`).
		Bind(dbx.Params{"company": company, "today": today, "horizon": horizon}).WithContext(ctx).All(&rows)
	return rows, err
}

func forecastCollectionDelay(ctx context.Context, app core.App, company string, today time.Time) (int, error) {
	var rows []struct {
		Due  string `db:"due"`
		Paid string `db:"paid"`
	}
	err := app.DB().NewQuery(`
		SELECT i.due_date AS due, MAX(r.receipt_date) AS paid
		FROM invoices i
		JOIN receipt_applications x ON x.invoice = i.id AND x.company = i.company
		JOIN customer_receipts r ON r.id = x.customer_receipt AND r.company = i.company
		WHERE i.company = {:company} AND i.status = 'paid' AND i.deleted_at = '' AND i.due_date >= {:since}
			AND r.status = 'posted' AND r.deleted_at = ''
		GROUP BY i.id`).Bind(dbx.Params{"company": company, "since": today.AddDate(0, 0, -365).Format(time.DateOnly)}).WithContext(ctx).All(&rows)
	if err != nil || len(rows) < 3 {
		return 0, err
	}
	delays := make([]int, len(rows))
	for i, row := range rows {
		due, err := parseDate(row.Due)
		if err != nil {
			return 0, err
		}
		paid, err := parseDate(row.Paid)
		if err != nil {
			return 0, err
		}
		delays[i] = max(0, int((paid.Unix()-due.Unix())/86400))
	}
	slices.SortFunc(delays, cmp.Compare[int])
	return min(90, (delays[(len(delays)-1)/2]+delays[len(delays)/2])/2), nil
}

func forecastCashPosition(ctx context.Context, app core.App, company, today string, opening ledger.Cents) (Table, error) {
	var rows []struct {
		Amount  ledger.Cents `db:"amount"`
		Cleared bool         `db:"cleared"`
	}
	err := app.DB().NewQuery(`
		SELECT CAST(l.debit_cents AS INTEGER) - CAST(l.credit_cents AS INTEGER) AS amount, l.cleared_at != '' AS cleared
		FROM journal_lines l
		JOIN journal_entries j ON j.id = l.journal_entry AND j.company = l.company
		JOIN accounts a ON a.id = l.account AND a.company = l.company AND a.subtype = 'bank'
		WHERE l.company = {:company} AND l.is_posted = TRUE AND j.is_posted = TRUE AND l.entry_date <= {:today}
			AND EXISTS (SELECT 1 FROM journal_lines tracked WHERE tracked.company = l.company AND tracked.account = l.account AND tracked.cleared_at != '')
			AND (l.cleared_at != '' OR j.voided_at = '' AND NOT EXISTS (
				SELECT 1 FROM journal_entries original WHERE original.company = j.company
					AND original.reversed_by_entry = j.id AND original.voided_at != ''))`).
		Bind(dbx.Params{"company": company, "today": today}).WithContext(ctx).All(&rows)
	if err != nil {
		return Table{}, err
	}
	var cleared, payments, deposits ledger.Cents
	var paymentCount, depositCount int
	for _, row := range rows {
		switch {
		case row.Cleared:
			cleared, err = cleared.Add(row.Amount)
		case row.Amount < 0:
			payments, err = payments.Sub(row.Amount)
			paymentCount++
		case row.Amount > 0:
			deposits, err = deposits.Add(row.Amount)
			depositCount++
		}
		if err != nil {
			return Table{}, err
		}
	}
	other, err := ledger.NewCents(int64(opening - cleared - deposits + payments))
	if err != nil {
		return Table{}, fmt.Errorf("cash position: %w", err)
	}
	table := newTable("cash_position", Column{"cleared_cents", "Cleared", Cents}, Column{"outstanding_payments_cents", "Outstanding Payments", Cents},
		Column{"outstanding_payments_count", "Payment Count", Integer}, Column{"deposits_in_transit_cents", "Deposits in Transit", Cents},
		Column{"deposits_in_transit_count", "Deposit Count", Integer}, Column{"other_cash_cents", "Other Cash", Cents})
	table.Rows = append(table.Rows, Row{Values: map[string]any{
		"tracked": len(rows) != 0, "cleared_cents": cleared, "outstanding_payments_cents": payments, "outstanding_payments_count": paymentCount,
		"deposits_in_transit_cents": deposits, "deposits_in_transit_count": depositCount, "other_cash_cents": other,
	}})
	return table, nil
}
