package insights

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"math/big"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/reporting"
)

// --- shared query helpers -------------------------------------------------

func bind(company *core.Record) dbx.Params {
	return dbx.Params{"company": company.Id}
}

func toHomeCents(company *core.Record, cents int64, currency, rate string) int64 {
	currency = strings.ToUpper(strings.TrimSpace(currency))
	if currency == "" || currency == homeCurrency(company) || strings.TrimSpace(rate) == "" {
		return cents
	}
	rat, ok := new(big.Rat).SetString(strings.TrimSpace(rate))
	if !ok || rat.Sign() <= 0 {
		return cents
	}
	value := new(big.Rat).Mul(new(big.Rat).SetInt64(cents), rat)
	// Round half away from zero to an integer cent.
	num := value.Num()
	den := value.Denom()
	quotient := new(big.Int).Quo(num, den)
	remainder := new(big.Int).Rem(num, den)
	absRemainder := new(big.Int).Abs(remainder)
	absDen := new(big.Int).Abs(den)
	if absRemainder.Cmp(new(big.Int).Mul(absDen, big.NewInt(2))) >= 0 {
		if value.Sign() >= 0 {
			quotient.Add(quotient, big.NewInt(1))
		} else {
			quotient.Sub(quotient, big.NewInt(1))
		}
	}
	return quotient.Int64()
}

func incomeTotal(app core.App, company *core.Record, start, end time.Time) (int64, error) {
	return accountTypeTotal(app, company, "income", start, end)
}

func moneyCTA(company *core.Record) *CTA {
	if isNonProfit(company) {
		return &CTA{Route: "/" + company.GetString("slug") + "/reports/statement-of-operations", Label: "View statement of operations"}
	}
	return &CTA{Route: "/" + company.GetString("slug") + "/reports/income-statement", Label: "View income statement"}
}

func arAgingCTA(company *core.Record) *CTA {
	return &CTA{Route: "/" + company.GetString("slug") + "/reports/ar-aging", Label: "View AR aging"}
}

// --- 1. overdue receivables ----------------------------------------------

type overdueReceivables struct{}

func (overdueReceivables) Key() string               { return "overdue-receivables" }
func (overdueReceivables) Category() Category        { return CategoryHygiene }
func (d overdueReceivables) CTA(c *core.Record) *CTA { return arAgingCTA(c) }

func (overdueReceivables) Detect(app core.App, company *core.Record, today time.Time) ([]Candidate, error) {
	params := dbx.Params{"company": company.Id, "today": today.Format(time.DateOnly)}
	var row struct {
		Count   int64 `db:"count"`
		Overdue int64 `db:"overdue"`
		Oldest  string
	}
	err := app.DB().NewQuery(`
		SELECT COUNT(*) AS count,
		       COALESCE(SUM(total_cents - amount_paid_cents - COALESCE(reconciled_cents, 0)), 0) AS overdue,
		       COALESCE(MIN(due_date), '') AS oldest
		FROM invoices
		WHERE company = {:company} AND deleted_at = '' AND status IN ('posted', 'partial')
		  AND due_date < {:today}
		  AND total_cents - amount_paid_cents - COALESCE(reconciled_cents, 0) > 0
	`).Bind(params).One(&row)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if row.Count < 1 || row.Oldest == "" {
		return nil, nil
	}
	// Laravel's detector takes overdue, 90+ and total AR from the aging
	// summary, not a direct invoice sum: that folds each contact's GL
	// reconciling amount into Current and keeps the total tied to the AR
	// control account.
	totals, err := reporting.OpenDocumentAgingTotals(context.Background(), app, company.Id, today.Format(time.DateOnly), true, true)
	if err != nil {
		return nil, err
	}
	overdue := int64(totals.B1To30 + totals.B31To60 + totals.B61To90 + totals.B90Plus)
	if overdue < 10_000 {
		return nil, nil
	}
	over90 := int64(totals.B90Plus)
	totalAR := int64(totals.Total)
	oldest, _ := time.Parse(time.DateOnly, row.Oldest)
	oldestDays := int(today.Sub(oldest).Hours() / 24)
	score := 70
	if over90 > 0 {
		score += 10
	}
	if overdue*100 > totalAR*25 {
		score += 10
	}
	memberDues := false
	if tracksMembership(company) {
		var dues int64
		_ = app.DB().NewQuery(`
			SELECT COUNT(*) FROM invoices
			WHERE company = {:company} AND deleted_at = '' AND status IN ('posted', 'partial')
			  AND due_date < {:today} AND member != ''
			  AND total_cents - amount_paid_cents - COALESCE(reconciled_cents, 0) > 0
		`).Bind(params).Row(&dues)
		memberDues = dues*2 >= row.Count
	}
	headline := fmt.Sprintf("%d invoice is overdue — %s outstanding", row.Count, formatWhole(company, overdue))
	if row.Count != 1 {
		headline = fmt.Sprintf("%d invoices are overdue — %s outstanding", row.Count, formatWhole(company, overdue))
	}
	body := fmt.Sprintf("The oldest is %d days past due. A friendly payment reminder usually does the trick.", oldestDays)
	if memberDues {
		body = fmt.Sprintf("The oldest is %d days past due. Most are member dues — a gentle reminder usually does it.", oldestDays)
	}
	return []Candidate{{
		Key: "overdue-receivables", Category: CategoryHygiene, Score: minInt(score, 90),
		Facts: map[string]any{
			"overdue_cents": overdue, "overdue_display": formatWhole(company, overdue),
			"invoice_count": row.Count, "oldest_days_overdue": oldestDays,
			"over90_cents": over90, "over90_display": formatWhole(company, over90),
			"total_ar_cents": totalAR, "total_ar_display": formatWhole(company, totalAR),
		},
		Headline: headline, Body: body,
	}}, nil
}

// --- 2. bills due soon ----------------------------------------------------

type billsDueSoon struct{}

func (billsDueSoon) Key() string        { return "bills-due-soon" }
func (billsDueSoon) Category() Category { return CategoryDeadline }
func (billsDueSoon) CTA(c *core.Record) *CTA {
	return &CTA{Route: "/" + c.GetString("slug") + "/reports/ap-aging", Label: "View AP aging"}
}

func (billsDueSoon) Detect(app core.App, company *core.Record, today time.Time) ([]Candidate, error) {
	var rows []struct {
		Total      int64  `db:"total"`
		Paid       int64  `db:"paid"`
		Reconciled int64  `db:"reconciled"`
		Due        string `db:"due_date"`
		Currency   string `db:"currency_code"`
		Rate       string `db:"fx_rate"`
	}
	err := app.DB().NewQuery(`
		SELECT total_cents AS total, amount_paid_cents AS paid,
		       COALESCE(reconciled_cents, 0) AS reconciled, due_date,
		       COALESCE(currency_code, '') AS currency_code, COALESCE(fx_rate, '') AS fx_rate
		FROM bills
		WHERE company = {:company} AND deleted_at = '' AND bill_type = 'vendor'
		  AND status IN ('posted', 'partial') AND bill_date <= {:today}
		  AND due_date >= {:today} AND due_date <= {:end}
		  AND total_cents - amount_paid_cents > 0
		ORDER BY due_date
	`).Bind(dbx.Params{"company": company.Id, "today": today.Format(time.DateOnly), "end": today.AddDate(0, 0, 7).Format(time.DateOnly)}).All(&rows)
	if err != nil {
		return nil, err
	}
	count := 0
	var totalCents int64
	var soonest, latest string
	for _, row := range rows {
		balance := row.Total - row.Paid - row.Reconciled
		if balance <= 0 {
			continue
		}
		balance = toHomeCents(company, balance, row.Currency, row.Rate)
		count++
		totalCents += balance
		if soonest == "" || row.Due < soonest {
			soonest = row.Due
		}
		if latest == "" || row.Due > latest {
			latest = row.Due
		}
	}
	if count < 1 {
		return nil, nil
	}
	score := 75
	if count >= 3 {
		score += 5
	}
	soonestDate, _ := time.Parse(time.DateOnly, soonest)
	if soonest <= today.AddDate(0, 0, 2).Format(time.DateOnly) {
		score += 5
	}
	latestDate, _ := time.Parse(time.DateOnly, latest)
	headline := fmt.Sprintf("%d bill comes due this week (%s)", count, formatWhole(company, totalCents))
	if count != 1 {
		headline = fmt.Sprintf("%d bills come due this week (%s)", count, formatWhole(company, totalCents))
	}
	body := fmt.Sprintf("They're due %s. Lining up payment now avoids late fees.", formatDay(soonestDate))
	if soonest != latest {
		body = fmt.Sprintf("They're due between %s and %s. Lining up payments now avoids late fees.", formatDay(soonestDate), formatDay(latestDate))
	}
	return []Candidate{{
		Key: "bills-due-soon", Category: CategoryDeadline, Score: minInt(score, 85),
		Facts: map[string]any{
			"bill_count": count, "total_cents": totalCents, "total_display": formatWhole(company, totalCents),
			"soonest_due_date": soonest, "soonest_due_display": formatDay(soonestDate),
			"latest_due_date": latest, "latest_due_display": formatDay(latestDate),
		},
		Headline: headline, Body: body,
	}}, nil
}

// --- 3. unmatched bank lines ---------------------------------------------

type unmatchedBankLines struct{}

func (unmatchedBankLines) Key() string        { return "unmatched-bank-lines" }
func (unmatchedBankLines) Category() Category { return CategoryHygiene }
func (unmatchedBankLines) CTA(c *core.Record) *CTA {
	return &CTA{Route: "/" + c.GetString("slug") + "/banking/reconcile", Label: "Open reconcile"}
}

func (unmatchedBankLines) Detect(app core.App, company *core.Record, today time.Time) ([]Candidate, error) {
	var row struct {
		Unmatched int64 `db:"unmatched"`
		Suggested int64 `db:"suggested"`
		Oldest    string
	}
	err := app.DB().NewQuery(`
		SELECT
			COALESCE(SUM(CASE WHEN match_status = 'unmatched' THEN 1 ELSE 0 END), 0) AS unmatched,
			COALESCE(SUM(CASE WHEN match_status = 'suggested' THEN 1 ELSE 0 END), 0) AS suggested,
			COALESCE(MIN(txn_date), '') AS oldest
		FROM bank_statement_lines
		WHERE company = {:company} AND match_status IN ('unmatched', 'suggested')
	`).Bind(bind(company)).One(&row)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	total := row.Unmatched + row.Suggested
	if total < 10 {
		return nil, nil
	}
	oldest, _ := time.Parse(time.DateOnly, row.Oldest)
	body := fmt.Sprintf("The oldest dates back to %s. A few minutes on the reconcile screen keeps your books current.", formatDay(oldest))
	if row.Suggested > 0 {
		body = fmt.Sprintf("%d already have suggested matches ready to confirm. A few minutes on the reconcile screen keeps your books current.", row.Suggested)
	}
	return []Candidate{{
		Key: "unmatched-bank-lines", Category: CategoryHygiene, Score: 60 + minInt(20, int(total/10)),
		Facts: map[string]any{
			"unmatched_count": row.Unmatched, "suggested_count": row.Suggested, "total_count": total,
			"oldest_txn_date": row.Oldest, "oldest_txn_date_display": formatDay(oldest),
		},
		Headline: fmt.Sprintf("%d bank lines are waiting to be matched", total), Body: body,
	}}, nil
}

// --- 4. sales tax set aside ----------------------------------------------

type salesTaxSetAside struct{}

func (salesTaxSetAside) Key() string        { return "sales-tax-set-aside" }
func (salesTaxSetAside) Category() Category { return CategoryHygiene }
func (salesTaxSetAside) CTA(c *core.Record) *CTA {
	return &CTA{Route: "/" + c.GetString("slug") + "/reports/sales-tax", Label: "View sales tax report"}
}

func (salesTaxSetAside) Detect(app core.App, company *core.Record, today time.Time) ([]Candidate, error) {
	var agencies []struct {
		ID   string `db:"id"`
		Name string `db:"name"`
	}
	if err := app.DB().NewQuery("SELECT id, name FROM tax_agencies WHERE company = {:company} ORDER BY id").
		Bind(bind(company)).All(&agencies); err != nil {
		return nil, err
	}
	var bestNet int64
	var bestName, bestSince string
	for _, agency := range agencies {
		var lastFiled string
		_ = app.DB().NewQuery(`
			SELECT COALESCE(MAX(period_end), '') FROM tax_returns
			WHERE company = {:company} AND tax_agency = {:agency} AND status = 'filed' AND deleted_at = ''
		`).Bind(dbx.Params{"company": company.Id, "agency": agency.ID}).Row(&lastFiled)
		since := companyFiscalYearStart(company, today)
		if lastFiled != "" {
			parsed, err := time.Parse(time.DateOnly, lastFiled)
			if err == nil {
				since = parsed.AddDate(0, 0, 1)
			}
		}
		if since.After(today) {
			continue
		}
		var net int64
		err := app.DB().NewQuery(`
			SELECT COALESCE(SUM(journal_lines.credit_cents - journal_lines.debit_cents), 0)
			FROM journal_lines
			JOIN journal_entries ON journal_entries.id = journal_lines.journal_entry
			WHERE journal_lines.company = {:company} AND journal_lines.tax_agency = {:agency}
			  AND journal_lines.is_posted = 1 AND journal_entries.is_posted = 1
			  AND journal_lines.entry_date >= {:since} AND journal_lines.entry_date <= {:today}
		`).Bind(dbx.Params{
			"company": company.Id, "agency": agency.ID,
			"since": since.Format(time.DateOnly), "today": today.Format(time.DateOnly),
		}).Row(&net)
		if err != nil {
			return nil, err
		}
		if net > 0 && net > bestNet {
			bestNet, bestName, bestSince = net, agency.Name, since.Format(time.DateOnly)
		}
	}
	if bestNet < 50_000 {
		return nil, nil
	}
	since, _ := time.Parse(time.DateOnly, bestSince)
	score := 65
	if bestNet > 500_000 {
		score = 75
	}
	return []Candidate{{
		Key: "sales-tax-set-aside", Category: CategoryHygiene, Score: score,
		Facts: map[string]any{
			"net_cents": bestNet, "net_display": formatWhole(company, bestNet), "agency_name": bestName,
			"since_date": bestSince, "since_date_display": formatDay(since),
		},
		Headline: fmt.Sprintf("You're holding %s in sales tax", formatWhole(company, bestNet)),
		Body:     fmt.Sprintf("Since %s, tax collected has exceeded input credits by %s. Setting it aside now makes filing painless.", formatDay(since), formatWhole(company, bestNet)),
	}}, nil
}

// --- 5. recurring template paused ----------------------------------------

type recurringTemplatePaused struct{}

func (recurringTemplatePaused) Key() string        { return "recurring-template-paused" }
func (recurringTemplatePaused) Category() Category { return CategoryHygiene }
func (recurringTemplatePaused) CTA(c *core.Record) *CTA {
	return &CTA{Route: "/" + c.GetString("slug") + "/recurring", Label: "Review recurring"}
}

func (recurringTemplatePaused) Detect(app core.App, company *core.Record, today time.Time) ([]Candidate, error) {
	var paused int64
	err := app.DB().NewQuery(`
		SELECT
			(SELECT COUNT(*) FROM recurring_documents WHERE company = {:company} AND deleted_at = '' AND is_active = 0 AND paused_reason != '') +
			(SELECT COUNT(*) FROM recurring_journal_entries WHERE company = {:company} AND deleted_at = '' AND is_active = 0 AND paused_reason != '')
	`).Bind(bind(company)).Row(&paused)
	if err != nil {
		return nil, err
	}
	if paused < 1 {
		return nil, nil
	}
	headline := "A recurring template is paused"
	body := "Something stopped it from generating on schedule. Review it so invoices and bills keep flowing automatically."
	if paused != 1 {
		headline = fmt.Sprintf("%d recurring templates are paused", paused)
		body = "Something stopped them from generating on schedule. Review them so invoices and bills keep flowing automatically."
	}
	return []Candidate{{
		Key: "recurring-template-paused", Category: CategoryHygiene, Score: 80,
		Facts:    map[string]any{"paused_count": paused},
		Headline: headline, Body: body,
	}}, nil
}

// --- 6. stale draft invoices ---------------------------------------------

type staleDraftInvoices struct{}

func (staleDraftInvoices) Key() string        { return "stale-draft-invoices" }
func (staleDraftInvoices) Category() Category { return CategoryHygiene }
func (staleDraftInvoices) CTA(c *core.Record) *CTA {
	return &CTA{Route: "/" + c.GetString("slug") + "/invoices", Label: "Open invoices"}
}

func (staleDraftInvoices) Detect(app core.App, company *core.Record, today time.Time) ([]Candidate, error) {
	var rows []struct {
		Total    int64  `db:"total"`
		Date     string `db:"invoice_date"`
		Currency string `db:"currency_code"`
		Rate     string `db:"fx_rate"`
	}
	err := app.DB().NewQuery(`
		SELECT total_cents AS total, invoice_date,
		       COALESCE(currency_code, '') AS currency_code, COALESCE(fx_rate, '') AS fx_rate
		FROM invoices
		WHERE company = {:company} AND deleted_at = '' AND status = 'draft'
		  AND invoice_date < {:cutoff}
		ORDER BY invoice_date
	`).Bind(dbx.Params{"company": company.Id, "cutoff": today.AddDate(0, 0, -14).Format(time.DateOnly)}).All(&rows)
	if err != nil {
		return nil, err
	}
	if len(rows) < 2 {
		return nil, nil
	}
	var totalCents int64
	var oldest time.Time
	for _, row := range rows {
		totalCents += toHomeCents(company, row.Total, row.Currency, row.Rate)
		date, err := time.Parse(time.DateOnly, row.Date)
		if err == nil && (oldest.IsZero() || date.Before(oldest)) {
			oldest = date
		}
	}
	score := 55
	if totalCents >= 100_000 {
		score += 5
	}
	body := fmt.Sprintf("They total %s and the oldest dates from %s. Posting them starts the clock on getting paid.", formatWhole(company, totalCents), formatDay(oldest))
	if tracksMembership(company) {
		body = fmt.Sprintf("They total %s. Posting them gets dues notices out to your members.", formatWhole(company, totalCents))
	}
	return []Candidate{{
		Key: "stale-draft-invoices", Category: CategoryHygiene, Score: minInt(score, 60),
		Facts: map[string]any{
			"draft_count": len(rows), "total_cents": totalCents, "total_display": formatWhole(company, totalCents),
			"oldest_invoice_date": oldest.Format(time.DateOnly), "oldest_invoice_display": formatDay(oldest),
		},
		Headline: fmt.Sprintf("%d draft invoices haven't been sent", len(rows)), Body: body,
	}}, nil
}

// --- 7. record revenue month ---------------------------------------------

type recordRevenueMonth struct{}

func (recordRevenueMonth) Key() string             { return "record-revenue-month" }
func (recordRevenueMonth) Category() Category      { return CategoryFact }
func (recordRevenueMonth) CTA(c *core.Record) *CTA { return moneyCTA(c) }

func (recordRevenueMonth) Detect(app core.App, company *core.Record, today time.Time) ([]Candidate, error) {
	if today.Day() > 3 {
		return nil, nil
	}
	completedStart := time.Date(today.Year(), today.Month(), 1, 0, 0, 0, 0, today.Location()).AddDate(0, -1, 0)
	var firstDay string
	err := app.DB().NewQuery(`
		SELECT COALESCE(MIN(journal_lines.entry_date), '') FROM journal_lines
		JOIN accounts ON accounts.id = journal_lines.account
		WHERE accounts.company = {:company} AND journal_lines.is_posted = 1
	`).Bind(bind(company)).Row(&firstDay)
	if err != nil {
		return nil, err
	}
	if firstDay == "" {
		return nil, nil
	}
	first, _ := time.Parse(time.DateOnly, firstDay)
	firstMonth := time.Date(first.Year(), first.Month(), 1, 0, 0, 0, 0, today.Location())
	earliest := completedStart.AddDate(0, -23, 0)
	windowStart := firstMonth
	if earliest.After(firstMonth) {
		windowStart = earliest
	}
	windowMonths := monthDiff(windowStart, completedStart) + 1
	if windowMonths < 7 {
		return nil, nil
	}
	cumulative := make([]int64, windowMonths+1)
	for i := 0; i < windowMonths; i++ {
		end := completedStart.AddDate(0, -i, 0)
		end = time.Date(end.Year(), end.Month()+1, 0, 0, 0, 0, 0, today.Location())
		value, err := incomeTotal(app, company, time.Time{}, end)
		if err != nil {
			return nil, err
		}
		cumulative[i] = value
	}
	preStart, err := incomeTotal(app, company, time.Time{}, windowStart.AddDate(0, 0, -1))
	if err != nil {
		return nil, err
	}
	cumulative[windowMonths] = preStart
	totals := make([]int64, windowMonths)
	for i := 0; i < windowMonths; i++ {
		totals[i] = cumulative[i] - cumulative[i+1]
	}
	completed := totals[0]
	previousBest := totals[1]
	positive := 0
	for i := 1; i < windowMonths; i++ {
		if totals[i] > previousBest {
			previousBest = totals[i]
		}
		if totals[i] > 0 {
			positive++
		}
	}
	if completed <= 0 || completed <= previousBest || positive < 6 {
		return nil, nil
	}
	score := 50
	if (completed-previousBest)*100 >= previousBest*20 {
		score += 10
	}
	score = minInt(score, 60)
	monthLabel := completedStart.Format("January")
	windowLabel := fmt.Sprintf("%d months", windowMonths)
	if windowMonths == 24 {
		windowLabel = "2 years"
	}
	return []Candidate{{
		Key: "record-revenue-month", Category: CategoryFact, Score: score,
		Facts: map[string]any{
			"month_label": monthLabel, "amount_cents": completed, "amount_display": formatWhole(company, completed),
			"window_months": windowMonths, "window_label": windowLabel,
			"previous_best_cents": previousBest, "previous_best_display": formatWhole(company, previousBest),
		},
		Headline: fmt.Sprintf("%s was your best revenue month in %s", monthLabel, windowLabel),
		Body:     fmt.Sprintf("You recorded %s in revenue — ahead of the previous best of %s. Nice momentum.", formatWhole(company, completed), formatWhole(company, previousBest)),
	}}, nil
}

func monthDiff(from, to time.Time) int {
	return (to.Year()-from.Year())*12 + int(to.Month()) - int(from.Month())
}

// --- 8. revenue pace fiscal YTD ------------------------------------------

type revenuePaceFiscalYTD struct{}

func (revenuePaceFiscalYTD) Key() string             { return "revenue-pace-fiscal-ytd" }
func (revenuePaceFiscalYTD) Category() Category      { return CategoryFact }
func (revenuePaceFiscalYTD) CTA(c *core.Record) *CTA { return moneyCTA(c) }

func (revenuePaceFiscalYTD) Detect(app core.App, company *core.Record, today time.Time) ([]Candidate, error) {
	fyStart := companyFiscalYearStart(company, today)
	if int(today.Sub(fyStart).Hours()/24) < 60 {
		return nil, nil
	}
	ytd, err := incomeTotal(app, company, fyStart, today)
	if err != nil {
		return nil, err
	}
	priorYTD, err := incomeTotal(app, company, fyStart.AddDate(-1, 0, 0), today.AddDate(-1, 0, 0))
	if err != nil {
		return nil, err
	}
	if priorYTD <= 0 {
		return nil, nil
	}
	diff := ytd - priorYTD
	if abs64(diff)*100 < priorYTD*10 {
		return nil, nil
	}
	pct := int(math.Round(float64(diff) * 100 / float64(priorYTD)))
	direction := "ahead"
	if diff < 0 {
		direction = "behind"
	}
	score := 45
	if abs64(diff)*100 >= priorYTD*25 {
		score += 10
	}
	headline := fmt.Sprintf("Revenue is running %d%% ahead of last year", int(math.Abs(float64(pct))))
	body := fmt.Sprintf("Fiscal year to date you've recorded %s, versus %s by this point last year.", formatWhole(company, ytd), formatWhole(company, priorYTD))
	if direction == "behind" {
		headline = fmt.Sprintf("Revenue is tracking %d%% behind last year", int(math.Abs(float64(pct))))
	}
	return []Candidate{{
		Key: "revenue-pace-fiscal-ytd", Category: CategoryFact, Score: minInt(score, 55),
		Facts: map[string]any{
			"ytd_cents": ytd, "ytd_display": formatWhole(company, ytd),
			"prior_ytd_cents": priorYTD, "prior_ytd_display": formatWhole(company, priorYTD),
			"pct_change": pct, "direction": direction,
		},
		Headline: headline, Body: body,
	}}, nil
}

// --- 9. average days to paid ---------------------------------------------

type averageDaysToPaid struct{}

func (averageDaysToPaid) Key() string             { return "average-days-to-paid" }
func (averageDaysToPaid) Category() Category      { return CategoryFact }
func (averageDaysToPaid) CTA(c *core.Record) *CTA { return arAgingCTA(c) }

func (averageDaysToPaid) Detect(app core.App, company *core.Record, today time.Time) ([]Candidate, error) {
	var rows []struct {
		InvoiceID string `db:"settled_invoice_id"`
		Invoice   string `db:"settled_invoice_date"`
		Receipt   string `db:"settled_receipt_date"`
	}
	err := app.DB().NewQuery(`
		SELECT receipt_applications.invoice AS settled_invoice_id,
		       invoices.invoice_date AS settled_invoice_date,
		       customer_receipts.receipt_date AS settled_receipt_date
		FROM receipt_applications
		JOIN customer_receipts ON customer_receipts.id = receipt_applications.customer_receipt
		JOIN invoices ON invoices.id = receipt_applications.invoice
		WHERE customer_receipts.company = {:company} AND customer_receipts.status = 'posted'
		  AND customer_receipts.deleted_at = ''
		  AND invoices.company = {:company} AND invoices.deleted_at = ''
		  AND invoices.total_cents - invoices.amount_paid_cents - COALESCE(invoices.reconciled_cents, 0) = 0
		  AND customer_receipts.receipt_date > {:prior} AND customer_receipts.receipt_date <= {:today}
	`).Bind(dbx.Params{
		"company": company.Id,
		"prior":   today.AddDate(0, 0, -180).Format(time.DateOnly),
		"today":   today.Format(time.DateOnly),
	}).All(&rows)
	if err != nil {
		return nil, err
	}
	type settled struct {
		invoice string
		last    string
	}
	byInvoice := map[string]settled{}
	for _, row := range rows {
		current, ok := byInvoice[row.InvoiceID]
		if !ok {
			current = settled{invoice: row.Invoice}
		}
		if row.Receipt > current.last {
			current.last = row.Receipt
		}
		byInvoice[row.InvoiceID] = current
	}
	currentFloor := today.AddDate(0, 0, -90)
	priorFloor := today.AddDate(0, 0, -180)
	currentDays := []int{}
	priorDays := []int{}
	for _, item := range byInvoice {
		invoiceDate, err := time.Parse(time.DateOnly, item.invoice)
		if err != nil {
			continue
		}
		receiptDate, err := time.Parse(time.DateOnly, item.last)
		if err != nil {
			continue
		}
		days := int(receiptDate.Sub(invoiceDate).Hours() / 24)
		if days < 0 {
			days = 0
		}
		if receiptDate.After(currentFloor) {
			currentDays = append(currentDays, days)
		} else if receiptDate.After(priorFloor) {
			priorDays = append(priorDays, days)
		}
	}
	if len(currentDays) < 5 {
		return nil, nil
	}
	avgDays := int(math.Round(float64(sumInts(currentDays)) / float64(len(currentDays))))
	var priorAvg *int
	if len(priorDays) >= 5 {
		value := int(math.Round(float64(sumInts(priorDays)) / float64(len(priorDays))))
		priorAvg = &value
	}
	var deltaDays *int
	if priorAvg != nil {
		value := avgDays - *priorAvg
		deltaDays = &value
	}
	score := 40
	if deltaDays != nil && *deltaDays <= -5 {
		score += 10
	}
	comparison := ""
	if deltaDays != nil && *deltaDays <= -5 {
		comparison = fmt.Sprintf(" — %d days faster than the quarter before", int(math.Abs(float64(*deltaDays))))
	} else if deltaDays != nil && int(math.Abs(float64(*deltaDays))) <= 2 {
		comparison = " — about the same as the quarter before"
	}
	body := fmt.Sprintf("Across %d invoices settled in the last 90 days%s.", len(currentDays), comparison)
	if tracksMembership(company) {
		body = fmt.Sprintf("Across %d dues invoices settled in the last 90 days%s.", len(currentDays), comparison)
	}
	facts := map[string]any{
		"avg_days": avgDays, "invoice_count": len(currentDays),
		"prior_avg_days": nil, "delta_days": nil,
	}
	if priorAvg != nil {
		facts["prior_avg_days"] = *priorAvg
	}
	if deltaDays != nil {
		facts["delta_days"] = *deltaDays
	}
	return []Candidate{{
		Key: "average-days-to-paid", Category: CategoryFact, Score: minInt(score, 50),
		Facts: facts, Headline: fmt.Sprintf("You get paid in %d days on average", avgDays), Body: body,
	}}, nil
}

func sumInts(values []int) int {
	total := 0
	for _, value := range values {
		total += value
	}
	return total
}

// --- 10. receivables concentration ---------------------------------------

type receivablesConcentration struct{}

func (receivablesConcentration) Key() string             { return "receivables-concentration" }
func (receivablesConcentration) Category() Category      { return CategoryFact }
func (receivablesConcentration) CTA(c *core.Record) *CTA { return arAgingCTA(c) }

func (receivablesConcentration) Detect(app core.App, company *core.Record, today time.Time) ([]Candidate, error) {
	var row struct {
		Debtors int64 `db:"debtors"`
		Total   int64 `db:"total"`
		Top     int64 `db:"top"`
	}
	err := app.DB().NewQuery(`
		SELECT COUNT(*) AS debtors, COALESCE(SUM(balance), 0) AS total, COALESCE(MAX(balance), 0) AS top
		FROM (
			SELECT contact, SUM(total_cents - amount_paid_cents - COALESCE(reconciled_cents, 0)) AS balance
			FROM invoices
			WHERE company = {:company} AND deleted_at = '' AND status IN ('posted', 'partial')
			GROUP BY contact
			HAVING SUM(total_cents - amount_paid_cents - COALESCE(reconciled_cents, 0)) > 0
		)
	`).Bind(bind(company)).One(&row)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if row.Total < 100_000 || row.Debtors < 3 {
		return nil, nil
	}
	share := int((row.Top*200 + row.Total) / (row.Total * 2))
	if share < 40 {
		return nil, nil
	}
	score := 45
	if share >= 60 {
		score += 10
	}
	member := tracksMembership(company)
	headline := fmt.Sprintf("One customer holds %d%% of your receivables", share)
	body := fmt.Sprintf("Of %s outstanding, %s is owed by a single customer. The AR Aging report shows who.", formatWhole(company, row.Total), formatWhole(company, row.Top))
	if member {
		headline = fmt.Sprintf("One member holds %d%% of your receivables", share)
		body = fmt.Sprintf("Of %s outstanding, %s is owed by a single member. The AR Aging report shows who.", formatWhole(company, row.Total), formatWhole(company, row.Top))
	}
	return []Candidate{{
		Key: "receivables-concentration", Category: CategoryFact, Score: minInt(score, 55),
		Facts: map[string]any{
			"top_share_pct": share, "top_cents": row.Top, "top_display": formatWhole(company, row.Top),
			"total_cents": row.Total, "total_display": formatWhole(company, row.Total), "debtor_count": row.Debtors,
		},
		Headline: headline, Body: body,
	}}, nil
}

// --- 11. expense category shift ------------------------------------------

type expenseCategoryShift struct{}

func (expenseCategoryShift) Key() string             { return "expense-category-shift" }
func (expenseCategoryShift) Category() Category      { return CategoryFact }
func (expenseCategoryShift) CTA(c *core.Record) *CTA { return moneyCTA(c) }

func (expenseCategoryShift) Detect(app core.App, company *core.Record, today time.Time) ([]Candidate, error) {
	if today.Day() > 7 {
		return nil, nil
	}
	monthStart := time.Date(today.Year(), today.Month(), 1, 0, 0, 0, 0, today.Location())
	lastStart := monthStart.AddDate(0, -1, 0)
	lastEnd := monthStart.AddDate(0, 0, -1)
	priorStart := lastStart.AddDate(0, -1, 0)
	priorEnd := lastStart.AddDate(0, 0, -1)
	var rows []struct {
		AccountID int64  `db:"account_id"`
		Name      string `db:"account_name"`
		Normal    string `db:"normal_balance"`
		Last      int64  `db:"last_signed"`
		Prior     int64  `db:"prior_signed"`
	}
	err := app.DB().NewQuery(`
		SELECT accounts.public_id AS account_id, accounts.name AS account_name,
		       accounts.normal_balance AS normal_balance,
		       COALESCE(SUM(CASE WHEN journal_lines.entry_date BETWEEN {:last_start} AND {:last_end}
		           THEN journal_lines.debit_cents - journal_lines.credit_cents ELSE 0 END), 0) AS last_signed,
		       COALESCE(SUM(CASE WHEN journal_lines.entry_date BETWEEN {:prior_start} AND {:prior_end}
		           THEN journal_lines.debit_cents - journal_lines.credit_cents ELSE 0 END), 0) AS prior_signed
		FROM journal_lines
		JOIN accounts ON accounts.id = journal_lines.account
		WHERE accounts.company = {:company} AND accounts.type = 'expense' AND journal_lines.is_posted = 1
		  AND journal_lines.entry_date BETWEEN {:prior_start} AND {:last_end}
		GROUP BY journal_lines.account, accounts.name, accounts.normal_balance
	`).Bind(dbx.Params{
		"company":    company.Id,
		"last_start": lastStart.Format(time.DateOnly), "last_end": lastEnd.Format(time.DateOnly),
		"prior_start": priorStart.Format(time.DateOnly), "prior_end": priorEnd.Format(time.DateOnly),
	}).All(&rows)
	if err != nil {
		return nil, err
	}
	var winner struct {
		ID       int64
		Label    string
		Last     int64
		Prior    int64
		Increase int64
	}
	found := false
	for _, row := range rows {
		sign := int64(1)
		if row.Normal != "debit" {
			sign = -1
		}
		lastSpend := sign * row.Last
		priorSpend := sign * row.Prior
		increase := lastSpend - priorSpend
		if lastSpend < 20_000 || priorSpend <= 0 || increase < 10_000 || increase*100 < priorSpend*30 {
			continue
		}
		if !found || increase > winner.Increase || (increase == winner.Increase && row.AccountID < winner.ID) {
			winner = struct {
				ID       int64
				Label    string
				Last     int64
				Prior    int64
				Increase int64
			}{row.AccountID, row.Name, lastSpend, priorSpend, increase}
			found = true
		}
	}
	if !found {
		return nil, nil
	}
	pct := int(math.Round(float64(winner.Increase) * 100 / float64(winner.Prior)))
	score := 40
	if winner.Increase >= winner.Prior {
		score += 10
	}
	monthLabel := lastStart.Format("January")
	priorMonthLabel := priorStart.Format("January")
	headline := fmt.Sprintf("%s spending jumped %d%% last month", winner.Label, pct)
	if len(winner.Label) > 24 {
		headline = fmt.Sprintf("One expense category jumped %d%% last month", pct)
	}
	body := fmt.Sprintf("You recorded %s of %s in %s, up from %s in %s.",
		formatWhole(company, winner.Last), winner.Label, monthLabel, formatWhole(company, winner.Prior), priorMonthLabel)
	return []Candidate{{
		Key: "expense-category-shift", Category: CategoryFact, Score: minInt(score, 50),
		Facts: map[string]any{
			"account_label": winner.Label, "month_label": monthLabel, "prior_month_label": priorMonthLabel,
			"amount_cents": winner.Last, "amount_display": formatWhole(company, winner.Last),
			"prior_cents": winner.Prior, "prior_display": formatWhole(company, winner.Prior), "pct_increase": pct,
		},
		Headline: headline, Body: body,
	}}, nil
}

// --- 12. cash trend ------------------------------------------------------

var cashAccountSubtypes = []string{"bank", "undeposited_funds"}

type cashTrend struct{}

func (cashTrend) Key() string        { return "cash-trend-30d" }
func (cashTrend) Category() Category { return CategoryFact }
func (cashTrend) CTA(c *core.Record) *CTA {
	return &CTA{Route: "/" + c.GetString("slug") + "/reports/cash-flow", Label: "View cash flow"}
}

func (cashTrend) Detect(app core.App, company *core.Record, today time.Time) ([]Candidate, error) {
	current, err := accountSubtypeCumulative(app, company, cashAccountSubtypes, today)
	if err != nil {
		return nil, err
	}
	prior, err := accountSubtypeCumulative(app, company, cashAccountSubtypes, today.AddDate(0, 0, -30))
	if err != nil {
		return nil, err
	}
	if prior <= 0 {
		return nil, nil
	}
	delta := current - prior
	if abs64(delta) < 50_000 || abs64(delta)*100 < prior*10 {
		return nil, nil
	}
	pct := int(math.Round(float64(delta) * 100 / float64(prior)))
	direction := "up"
	if delta < 0 {
		direction = "down"
	}
	score := 35
	if direction == "down" {
		score = 55
	}
	if abs64(delta)*100 >= prior*25 {
		score += 5
	}
	headline := fmt.Sprintf("Cash is up %d%% over the last 30 days", int(math.Abs(float64(pct))))
	body := fmt.Sprintf("Your bank balances total %s, %s more than a month ago.", formatWhole(company, current), formatWhole(company, abs64(delta)))
	if direction == "down" {
		headline = fmt.Sprintf("Cash is down %d%% from a month ago", int(math.Abs(float64(pct))))
		body = fmt.Sprintf("Bank balances now total %s, %s lower than 30 days ago. The cash-flow report shows where it went.", formatWhole(company, current), formatWhole(company, abs64(delta)))
	}
	return []Candidate{{
		Key: "cash-trend-30d", Category: CategoryFact, Score: minInt(score, 60),
		Facts: map[string]any{
			"current_cents": current, "current_display": formatWhole(company, current),
			"prior_cents": prior, "prior_display": formatWhole(company, prior),
			"delta_cents": abs64(delta), "delta_display": formatWhole(company, abs64(delta)),
			"pct_change": pct, "direction": direction,
		},
		Headline: headline, Body: body,
	}}, nil
}

// --- 13. same month last year --------------------------------------------

type sameMonthLastYear struct{}

func (sameMonthLastYear) Key() string             { return "same-month-last-year" }
func (sameMonthLastYear) Category() Category      { return CategoryFact }
func (sameMonthLastYear) CTA(c *core.Record) *CTA { return moneyCTA(c) }

func (sameMonthLastYear) Detect(app core.App, company *core.Record, today time.Time) ([]Candidate, error) {
	if today.Day() < 10 {
		return nil, nil
	}
	monthStart := time.Date(today.Year(), today.Month(), 1, 0, 0, 0, 0, today.Location())
	mtd, err := incomeTotal(app, company, monthStart, today)
	if err != nil {
		return nil, err
	}
	daysElapsed := int(today.Sub(monthStart).Hours() / 24)
	priorStart := monthStart.AddDate(-1, 0, 0)
	priorEnd := priorStart.AddDate(0, 0, daysElapsed)
	prior, err := incomeTotal(app, company, priorStart, priorEnd)
	if err != nil {
		return nil, err
	}
	if prior <= 0 {
		return nil, nil
	}
	diff := mtd - prior
	if abs64(diff)*100 < prior*15 {
		return nil, nil
	}
	pct := int(math.Round(float64(diff) * 100 / float64(prior)))
	direction := "ahead"
	if diff < 0 {
		direction = "behind"
	}
	score := 40
	if abs64(diff)*100 >= prior*30 {
		score += 5
	}
	monthLabel := today.Format("January")
	headline := fmt.Sprintf("This %s is %d%% ahead of last %s", monthLabel, int(math.Abs(float64(pct))), monthLabel)
	if direction == "behind" {
		headline = fmt.Sprintf("This %s is %d%% behind last %s", monthLabel, int(math.Abs(float64(pct))), monthLabel)
	}
	body := fmt.Sprintf("Month to date you've recorded %s in revenue; by this point last %s it was %s.", formatWhole(company, mtd), monthLabel, formatWhole(company, prior))
	return []Candidate{{
		Key: "same-month-last-year", Category: CategoryFact, Score: minInt(score, 45),
		Facts: map[string]any{
			"month_label": monthLabel, "mtd_cents": mtd, "mtd_display": formatWhole(company, mtd),
			"prior_cents": prior, "prior_display": formatWhole(company, prior),
			"pct_change": pct, "direction": direction,
		},
		Headline: headline, Body: body,
	}}, nil
}

// --- 14. donations YTD ---------------------------------------------------

type donationsYTD struct{}

func (donationsYTD) Key() string        { return "donations-ytd" }
func (donationsYTD) Category() Category { return CategoryFact }
func (donationsYTD) CTA(c *core.Record) *CTA {
	return &CTA{Route: "/" + c.GetString("slug") + "/reports/donations-by-donor", Label: "View donations report"}
}

func (donationsYTD) Detect(app core.App, company *core.Record, today time.Time) ([]Candidate, error) {
	if !tracksFundraising(company) {
		return nil, nil
	}
	fyStart := companyFiscalYearStart(company, today)
	count, total, donors, recent, err := donationTotals(app, company, fyStart, today)
	if err != nil {
		return nil, err
	}
	if count < 3 || !recent {
		return nil, nil
	}
	priorCount, priorTotal, _, _, err := donationTotals(app, company, fyStart.AddDate(-1, 0, 0), today.AddDate(-1, 0, 0))
	if err != nil {
		return nil, err
	}
	_ = priorCount
	var prior *int64
	if priorTotal > 0 {
		prior = &priorTotal
	}
	var pctChange *int
	if prior != nil {
		value := int(math.Round(float64(total-*prior) / float64(*prior) * 100))
		pctChange = &value
	}
	comparison := ""
	if pctChange != nil && *pctChange >= 1 {
		comparison = fmt.Sprintf(", %d%% ahead of last year at this point", *pctChange)
	}
	score := 45
	if prior != nil && total*10 >= *prior*12 {
		score = 55
	}
	return []Candidate{{
		Key: "donations-ytd", Category: CategoryFact, Score: score,
		Facts: map[string]any{
			"total_cents": total, "total_display": formatWhole(company, total),
			"gift_count": count, "donor_count": donors,
			"prior_cents": prior, "prior_display": optionalWhole(company, prior), "pct_change": pctChange,
		},
		Headline: fmt.Sprintf("Donations have reached %s this year", formatWhole(company, total)),
		Body:     fmt.Sprintf("%d gifts from %d donors so far this fiscal year%s.", count, donors, comparison),
	}}, nil
}

func donationTotals(app core.App, company *core.Record, start, end time.Time) (int64, int64, int64, bool, error) {
	var row struct {
		Count  int64 `db:"count"`
		Total  int64 `db:"total"`
		Donors int64 `db:"donors"`
	}
	err := app.DB().NewQuery(`
		SELECT COUNT(*) AS count, COALESCE(SUM(amount_cents), 0) AS total,
		       COUNT(DISTINCT contact) AS donors
		FROM donations
		WHERE company = {:company} AND deleted_at = '' AND status = 'posted'
		  AND donation_date BETWEEN {:start} AND {:end}
	`).Bind(dbx.Params{"company": company.Id, "start": start.Format(time.DateOnly), "end": end.Format(time.DateOnly)}).One(&row)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return 0, 0, 0, false, err
	}
	var recent int64
	err = app.DB().NewQuery(`
		SELECT COUNT(*) FROM donations
		WHERE company = {:company} AND deleted_at = '' AND status = 'posted'
		  AND donation_date >= {:recent} AND donation_date <= {:end}
	`).Bind(dbx.Params{"company": company.Id, "recent": end.AddDate(0, 0, -14).Format(time.DateOnly), "end": end.Format(time.DateOnly)}).Row(&recent)
	return row.Count, row.Total, row.Donors, recent > 0, err
}

func optionalWhole(company *core.Record, cents *int64) any {
	if cents == nil {
		return nil
	}
	return formatWhole(company, *cents)
}

// --- 15/16. cashflow forecast --------------------------------------------

type cashflowForecast struct {
	opening  int64
	lowest   int64
	breach   string
	breached bool
}

func forecastCash(app core.App, company *core.Record, today time.Time) (cashflowForecast, error) {
	summary, err := reporting.ForecastSummaryFor(context.Background(), app, company, today)
	if err != nil {
		return cashflowForecast{}, err
	}
	return cashflowForecast{
		opening:  int64(summary.OpeningCents),
		lowest:   int64(summary.LowestCents),
		breach:   summary.FirstBreachDate,
		breached: summary.BreachesFloor,
	}, nil
}

type cashflowRunway struct{}

func (cashflowRunway) Key() string        { return "cashflow-runway" }
func (cashflowRunway) Category() Category { return CategoryDeadline }
func (cashflowRunway) CTA(c *core.Record) *CTA {
	return &CTA{Route: "/" + c.GetString("slug") + "/reports/cash-flow-forecast", Label: "View forecast"}
}

func (cashflowRunway) Detect(app core.App, company *core.Record, today time.Time) ([]Candidate, error) {
	forecast, err := forecastCash(app, company, today)
	if err != nil {
		return nil, err
	}
	if !forecast.breached || forecast.opening <= 0 || forecast.breach == "" {
		return nil, nil
	}
	date, _ := time.Parse(time.DateOnly, forecast.breach)
	return []Candidate{{
		Key: "cashflow-runway", Category: CategoryDeadline, Score: 92, Urgent: true,
		Facts: map[string]any{
			"opening_cents": forecast.opening, "opening_display": formatWhole(company, forecast.opening),
			"lowest_cents": forecast.lowest, "lowest_display": formatWhole(company, forecast.lowest),
			"breach_date": forecast.breach, "breach_day": formatDay(date),
		},
		Headline: fmt.Sprintf("Cash may run short around %s", formatDay(date)),
		Body: fmt.Sprintf("Open invoices and bills project your cash falling from %s to about %s by then. Collecting an overdue invoice or deferring a bill would close the gap.",
			formatWhole(company, forecast.opening), formatWhole(company, forecast.lowest)),
	}}, nil
}

type cashflowShortfall struct{}

func (cashflowShortfall) Key() string        { return "cashflow-shortfall" }
func (cashflowShortfall) Category() Category { return CategoryFact }
func (cashflowShortfall) CTA(c *core.Record) *CTA {
	return &CTA{Route: "/" + c.GetString("slug") + "/reports/cash-flow-forecast", Label: "View forecast"}
}

func (cashflowShortfall) Detect(app core.App, company *core.Record, today time.Time) ([]Candidate, error) {
	forecast, err := forecastCash(app, company, today)
	if err != nil {
		return nil, err
	}
	if forecast.breached {
		return nil, nil
	}
	drop := forecast.opening - forecast.lowest
	if forecast.opening <= 0 || drop < 100_000 || drop*100 < forecast.opening*40 {
		return nil, nil
	}
	pct := int(math.Round(float64(drop) * 100 / float64(forecast.opening)))
	score := 48
	if drop*100 >= forecast.opening*60 {
		score += 6
	}
	return []Candidate{{
		Key: "cashflow-shortfall", Category: CategoryFact, Score: minInt(score, 58),
		Facts: map[string]any{
			"opening_cents": forecast.opening, "opening_display": formatWhole(company, forecast.opening),
			"lowest_cents": forecast.lowest, "lowest_display": formatWhole(company, forecast.lowest),
			"drop_cents": drop, "drop_display": formatWhole(company, drop), "pct_drop": pct,
		},
		Headline: fmt.Sprintf("Cash is set to dip about %d%% this quarter", pct),
		Body: fmt.Sprintf("Bills coming due outpace expected collections — your committed balance bottoms out near %s, about %s below today's %s.",
			formatWhole(company, forecast.lowest), formatWhole(company, drop), formatWhole(company, forecast.opening)),
	}}, nil
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
