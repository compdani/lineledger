package ledger

import (
	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
)

// EmployeePayStubLine is one itemised row of a statement: this run's amount and
// the calendar year's, for one earning, deduction, benefit or accrual code.
type EmployeePayStubLine struct {
	Code                 string `json:"code"`
	Name                 string `json:"name"`
	CurrentCents         int64  `json:"current_cents"`
	YTDCents             int64  `json:"ytd_cents"`
	CurrentHundredths    int64  `json:"current_hours_hundredths,omitempty"`
	YTDHundredths        int64  `json:"ytd_hours_hundredths,omitempty"`
	TaxableBenefit       bool   `json:"taxable_benefit,omitempty"`
	addToBasesOnlyColumn bool
}

// EmployeePayStubLines itemises a statement as Laravel's
// PayStatementYtdCalculator does: codes on this run, each with the posted
// amounts of the rest of the pay date's calendar year added.
type EmployeePayStubLines struct {
	Earnings   []EmployeePayStubLine `json:"earnings"`
	Deductions []EmployeePayStubLine `json:"deductions"`
	Benefits   []EmployeePayStubLine `json:"benefits"`
	Accruals   []EmployeePayStubLine `json:"accruals"`
}

type payStubBook struct {
	order []string
	lines map[string]*EmployeePayStubLine
}

// add books an amount. A prior run only adds to a code this run already has.
func (b *payStubBook) add(prior bool, code, name string, cents, hundredths int64) *EmployeePayStubLine {
	line := b.lines[code]
	if line == nil {
		if prior {
			return nil
		}
		line = &EmployeePayStubLine{Code: code, Name: name}
		b.lines[code] = line
		b.order = append(b.order, code)
	}
	if !prior {
		line.CurrentCents += cents
		line.CurrentHundredths += hundredths
	}
	line.YTDCents += cents
	line.YTDHundredths += hundredths
	return line
}

func (b *payStubBook) list() []EmployeePayStubLine {
	out := make([]EmployeePayStubLine, 0, len(b.order))
	for _, code := range b.order {
		out = append(out, *b.lines[code])
	}
	return out
}

func employeePayStubLines(txApp core.App, companyID string, item, run *core.Record) (EmployeePayStubLines, error) {
	book := func() *payStubBook { return &payStubBook{lines: map[string]*EmployeePayStubLine{}} }
	earnings, deductions, benefits, accruals := book(), book(), book(), book()

	prior := []*core.Record{}
	if date := run.GetString("pay_date"); len(date) >= 4 {
		var ids []string
		if err := txApp.DB().NewQuery(`SELECT i.id FROM pay_run_items i
			JOIN pay_runs r ON r.id = i.pay_run AND r.company = i.company
			WHERE i.company = {:company} AND i.contact = {:contact} AND r.status IN ('posted', 'paid')
			  AND substr(r.pay_date, 1, 4) = {:year} AND r.id != {:run}`).
			Bind(dbx.Params{"company": companyID, "contact": item.GetString("contact"), "year": date[:4], "run": run.Id}).
			Column(&ids); err != nil {
			return EmployeePayStubLines{}, err
		}
		var err error
		if prior, err = txApp.FindRecordsByIds(CollectionPayRunItems, ids); err != nil {
			return EmployeePayStubLines{}, err
		}
	}

	for i, record := range append([]*core.Record{item}, prior...) {
		isPrior := i > 0
		// A zero regular or vacation amount on this run still carries its
		// year-to-date total when an earlier run paid one.
		earnings.add(isPrior, "regular", "Regular pay", record.GetInt64("regular_pay_cents"), 0)
		earnings.add(isPrior, "vacation", "Vacation pay", record.GetInt64("vacation_pay_cents"), 0)
		for _, field := range []string{"manual_earnings", "recurring_earnings"} {
			var rows []PayrollManualEarning
			if err := record.UnmarshalJSONField(field, &rows); err != nil {
				return EmployeePayStubLines{}, err
			}
			for _, row := range rows {
				if line := earnings.add(isPrior, "earning:"+row.Code, row.Name, int64(row.AmountCents), 0); line != nil && !isPrior {
					line.addToBasesOnlyColumn = row.BasesOnly
				}
			}
		}
		deductions.add(isPrior, "tax", "Income tax", record.GetInt64("tax_withheld_cents"), 0)
		benefits.add(isPrior, "employer_tax", "Employer taxes", record.GetInt64("employer_tax_cents"), 0)
		for field, target := range map[string]*payStubBook{"recurring_deductions": deductions, "recurring_contributions": benefits} {
			var rows []PayrollRecurringAmount
			if err := record.UnmarshalJSONField(field, &rows); err != nil {
				return EmployeePayStubLines{}, err
			}
			for _, row := range rows {
				target.add(isPrior, "item:"+row.Code, row.Name, int64(row.AmountCents), 0)
			}
		}
		rows, err := txApp.FindRecordsByFilter(payrollPolicyAccruals,
			"company = {:company} && pay_run_item = {:item}", "name,code", 0, 0,
			dbx.Params{"company": companyID, "item": record.Id})
		if err != nil {
			return EmployeePayStubLines{}, err
		}
		for _, row := range rows {
			accruals.add(isPrior, row.GetString("code"), row.GetString("name"), row.GetInt64("amount_cents"), row.GetInt64("hours_hundredths"))
		}
	}

	out := EmployeePayStubLines{Benefits: []EmployeePayStubLine{}, Earnings: []EmployeePayStubLine{}, Deductions: []EmployeePayStubLine{}, Accruals: accruals.list()}
	nonzero := func(line EmployeePayStubLine) bool { return line.CurrentCents != 0 || line.YTDCents != 0 }
	for _, line := range benefits.list() {
		if nonzero(line) {
			out.Benefits = append(out.Benefits, line)
		}
	}
	for _, line := range earnings.list() {
		switch {
		case !nonzero(line):
		case !line.addToBasesOnlyColumn:
			out.Earnings = append(out.Earnings, line)
		case benefits.lines["item:"+line.Code[len("earning:"):]] == nil:
			// A non-cash benefit that is also a contribution is listed once.
			line.TaxableBenefit = true
			out.Benefits = append(out.Benefits, line)
		}
	}
	for _, line := range deductions.list() {
		if nonzero(line) {
			out.Deductions = append(out.Deductions, line)
		}
	}
	return out, nil
}
