package reporting

import (
	"context"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/ledger"
)

func PayrollRegister(ctx context.Context, app core.App, tenant *access.AuthorizedTenant, p Parameters) ([]Table, error) {
	var items []struct {
		Name       string       `db:"name"`
		Run        string       `db:"run_no"`
		Date       string       `db:"pay_date"`
		Gross      ledger.Cents `db:"gross"`
		Tax        ledger.Cents `db:"tax"`
		Deductions ledger.Cents `db:"deductions"`
		Employer   ledger.Cents `db:"employer"`
		Net        ledger.Cents `db:"net"`
		JournalID  int64        `db:"journal_id"`
	}
	err := app.DB().NewQuery(`
		SELECT c.display_name AS name, r.pay_run_no AS run_no, r.pay_date,
			CAST(i.gross_cents AS INTEGER) AS gross, CAST(i.net_pay_cents AS INTEGER) AS net,
			i.tax_withheld_cents AS tax,
			i.employee_deductions_cents AS deductions,
			i.employer_contributions_cents AS employer,
			COALESCE(j.public_id, 0) AS journal_id
		FROM pay_run_items i
		JOIN pay_runs r ON r.id = i.pay_run AND r.company = i.company
		JOIN contacts c ON c.id = i.contact AND c.company = i.company
		LEFT JOIN journal_entries j ON j.id = r.journal_entry AND j.company = r.company AND j.is_posted = TRUE
		WHERE i.company = {:company} AND r.status IN ('posted', 'paid') AND r.pay_date BETWEEN {:start} AND {:end}
		ORDER BY r.pay_date, c.display_name, i.public_id`).Bind(dbx.Params{
		"company": tenant.Company.Id, "start": p.Start, "end": p.End,
	}).WithContext(ctx).All(&items)
	if err != nil {
		return nil, err
	}
	table := newTable("register", Column{"name", "Employee", Text}, Column{"run_no", "Pay Run", Text}, Column{"pay_date", "Pay Date", Date},
		Column{"gross_cents", "Gross", Cents},
		Column{"tax_cents", "Tax Withheld", Cents}, Column{"deductions_cents", "Total Deductions", Cents},
		Column{"employer_cents", "Employer Contributions", Cents}, Column{"net_cents", "Net", Cents})
	totals := make(map[string]ledger.Cents)
	for _, item := range items {
		row := Row{Values: map[string]any{"name": item.Name, "run_no": item.Run, "pay_date": item.Date},
			Drills: renameDrill(documentDrill(tenant.Company.GetString("slug"), item.JournalID), "run_no")}
		for name, amount := range map[string]ledger.Cents{
			"gross_cents": item.Gross, "tax_cents": item.Tax,
			"deductions_cents": item.Deductions, "employer_cents": item.Employer, "net_cents": item.Net,
		} {
			totals[name], err = totals[name].Add(amount)
			if err != nil {
				return nil, err
			}
			row.Values[name] = amount
		}
		table.Rows = append(table.Rows, row)
	}
	table.Totals = map[string]any{"line_count": len(items)}
	for _, col := range table.Columns[3:] {
		table.Totals[col.Key] = totals[col.Key]
	}
	return []Table{table}, nil
}
