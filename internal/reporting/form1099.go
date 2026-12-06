package reporting

import (
	"context"
	"fmt"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/ledger"
)

const firstRaised1099Year = 2026

// Append published totals by payment year. Unknown years use the most recent
// published threshold and are marked provisional on the report.
var published1099Thresholds = map[int]ledger.Cents{2026: 200000}

func Form1099Threshold(year int) (cents ledger.Cents, published bool) {
	if year < firstRaised1099Year {
		return 60000, true
	}
	if amount, ok := published1099Thresholds[year]; ok {
		return amount, true
	}
	latest := firstRaised1099Year
	for publishedYear := range published1099Thresholds {
		latest = max(latest, publishedYear)
	}
	return published1099Thresholds[latest], false
}

type Form1099Row struct {
	ID        int64        `db:"contact_id"`
	Name      string       `db:"name"`
	TaxNumber string       `db:"tax_number"`
	Total     ledger.Cents `db:"total_cents"`
	Meets     bool
}

func Form1099Calculator(ctx context.Context, app core.App, company string, start, end time.Time) ([]Form1099Row, error) {
	if start.Year() != end.Year() || end.Before(start) {
		return nil, fmt.Errorf("%w: a 1099 period must be within one calendar year", ledger.ErrInvalidDate)
	}
	bind := dbx.Params{"company": company, "start": start.Format(time.DateOnly), "end": end.Format(time.DateOnly)}
	var rows []Form1099Row
	err := app.DB().NewQuery(`
		WITH vendors AS (
			SELECT id, public_id, display_name, tax_number
			FROM contacts
			WHERE company = {:company} AND is_vendor = TRUE AND track_1099 = TRUE AND deleted_at = ''
		), disbursements AS (
			SELECT b.contact AS contact, CAST(CASE WHEN b.has_home_amount_cents THEN b.home_amount_cents ELSE b.amount_cents END AS INTEGER) AS cents
			FROM bill_payments b
			JOIN vendors v ON v.id = b.contact
			LEFT JOIN accounts a ON a.id = b.paid_from_account AND a.company = b.company
			LEFT JOIN payment_methods m ON m.id = b.payment_method AND m.company = b.company
			WHERE b.company = {:company} AND b.status = 'posted' AND b.deleted_at = ''
				AND b.payment_date BETWEEN {:start} AND {:end}
				AND COALESCE(a.subtype, '') != 'credit_card' AND COALESCE(m.is_card, FALSE) = FALSE
			UNION ALL
			SELECT c.payee_contact, CAST(c.amount_cents AS INTEGER)
			FROM cheques c
			JOIN vendors v ON v.id = c.payee_contact
			WHERE c.company = {:company} AND c.status = 'posted' AND c.deleted_at = ''
				AND c.cheque_date BETWEEN {:start} AND {:end} AND c.credit_memo = '' AND c.refunded_receipt = ''
			UNION ALL
			SELECT e.payee_contact, CAST(CASE WHEN e.has_home_amount_cents THEN e.home_amount_cents ELSE e.amount_cents END AS INTEGER)
			FROM expenses e
			JOIN vendors v ON v.id = e.payee_contact
			LEFT JOIN accounts a ON a.id = e.payment_account AND a.company = e.company
			LEFT JOIN payment_methods m ON m.id = e.payment_method AND m.company = e.company
			WHERE e.company = {:company} AND e.status = 'posted' AND e.deleted_at = ''
				AND e.expense_date BETWEEN {:start} AND {:end}
				AND COALESCE(a.subtype, '') != 'credit_card' AND COALESCE(m.is_card, FALSE) = FALSE
		)
		SELECT v.public_id AS contact_id, v.display_name AS name, v.tax_number, COALESCE(SUM(d.cents), 0) AS total_cents
		FROM vendors v LEFT JOIN disbursements d ON d.contact = v.id
		GROUP BY v.id ORDER BY v.display_name, v.public_id`).Bind(bind).WithContext(ctx).All(&rows)
	if err != nil {
		return nil, err
	}
	threshold, _ := Form1099Threshold(start.Year())
	for i := range rows {
		if _, err := ledger.NewCents(int64(rows[i].Total)); err != nil {
			return nil, err
		}
		rows[i].Meets = rows[i].Total >= threshold
	}
	return rows, nil
}

func Form1099(ctx context.Context, app core.App, tenant *access.AuthorizedTenant, p Parameters) ([]Table, error) {
	start := time.Date(p.Year, time.January, 1, 0, 0, 0, 0, time.UTC)
	end := time.Date(p.Year, time.December, 31, 0, 0, 0, 0, time.UTC)
	rows, err := Form1099Calculator(ctx, app, tenant.Company.Id, start, end)
	if err != nil {
		return nil, err
	}
	table := newTable("vendors", Column{"name", "Vendor", Text}, Column{"tax_number", "Tax ID", Text},
		Column{"total_cents", "Total Paid", Cents}, Column{"meets_threshold", "Meets Threshold", Boolean})
	var total ledger.Cents
	for _, row := range rows {
		if !p.ShowAll && !row.Meets {
			continue
		}
		total, err = total.Add(row.Total)
		if err != nil {
			return nil, err
		}
		table.Rows = append(table.Rows, Row{Values: map[string]any{
			"contact_id": row.ID, "name": row.Name, "tax_number": nullableText(row.TaxNumber),
			"total_cents": row.Total, "meets_threshold": row.Meets,
		}})
	}
	threshold, published := Form1099Threshold(p.Year)
	table.Totals = map[string]any{"total_cents": total, "count": len(table.Rows), "threshold_cents": threshold, "threshold_published": published}
	return []Table{table}, nil
}
