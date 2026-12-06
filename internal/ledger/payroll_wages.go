package ledger

import (
	"fmt"
	"slices"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
)

// Each item snapshots one employee and one class/location pair shared by all
// its earnings. Grouping by account within that item keeps those dimensions
// and that employee distinct in the posted journal.
func payrollWageJournalLines(app core.App, item *core.Record, earnings []PayrollManualEarning, defaultAccount int64) ([]subledgerJournalLine, error) {
	company := item.GetString("company")
	accountID, err := payrollSnapshotWageAccountID(app, item, defaultAccount)
	if err != nil {
		return nil, err
	}
	class, location := item.GetString("class"), item.GetString("location")
	for _, dimension := range []struct{ collection, id string }{
		{access.CollectionClassifications, class},
		{access.CollectionLocations, location},
	} {
		if dimension.id == "" {
			continue
		}
		if _, err := app.FindFirstRecordByFilter(dimension.collection, "company = {:company} && id = {:id}",
			dbx.Params{"company": company, "id": dimension.id}); err != nil {
			return nil, fmt.Errorf("%w: invalid payroll dimension: %w", ErrInvalidDocument, err)
		}
	}

	order := []int64{accountID}
	// The stored cash and deductions reconstruct journal wages for both
	// historical calculations and runs with reportable gross.
	cash, err := Cents(item.GetInt64("net_pay_cents")).Add(Cents(item.GetInt64("employee_deductions_cents")))
	if err != nil {
		return nil, err
	}
	byAccount := map[int64]Cents{accountID: cash}
	for _, earning := range earnings {
		if earning.BasesOnly || earning.ExpenseAccountID == 0 || earning.ExpenseAccountID == accountID || earning.AmountCents == 0 {
			continue
		}
		if _, seen := byAccount[earning.ExpenseAccountID]; !seen {
			order = append(order, earning.ExpenseAccountID)
		}
		var err error
		byAccount[earning.ExpenseAccountID], err = byAccount[earning.ExpenseAccountID].Add(earning.AmountCents)
		if err != nil {
			return nil, err
		}
		byAccount[accountID], err = byAccount[accountID].Sub(earning.AmountCents)
		if err != nil {
			return nil, err
		}
	}

	lines := make([]subledgerJournalLine, 0, len(order))
	byRecordID := make(map[string]int, len(order))
	for _, id := range order {
		amount := int64(byAccount[id])
		if amount == 0 {
			continue
		}
		account, err := payrollAccountInTx(app, company, id, "6200")
		if err != nil {
			return nil, err
		}
		// A legacy run's implicit 6200 default may resolve to the same
		// account as an earning with that account explicitly specified.
		if index, exists := byRecordID[account.Id]; exists {
			line := &lines[index]
			total, err := Cents(line.debit - line.credit).Add(Cents(amount))
			if err != nil {
				return nil, err
			}
			line.debit, line.credit = max(0, int64(total)), max(0, -int64(total))
			continue
		}
		byRecordID[account.Id] = len(lines)
		lines = append(lines, subledgerJournalLine{
			account: account, debit: max(0, amount), credit: max(0, -amount),
			memo: "Gross wages", contact: item.GetString("contact"), class: class, location: location,
		})
	}
	return slices.DeleteFunc(lines, func(line subledgerJournalLine) bool {
		return line.debit == 0 && line.credit == 0
	}), nil
}

func payrollSnapshotWageAccountID(app core.App, item *core.Record, fallback int64) (int64, error) {
	id := item.GetString("wage_expense_account")
	if id == "" {
		return fallback, nil
	}
	account, err := app.FindFirstRecordByFilter(CollectionAccounts, "company = {:company} && id = {:id}",
		dbx.Params{"company": item.GetString("company"), "id": id})
	if err != nil {
		return 0, err
	}
	return account.GetInt64("public_id"), nil
}
