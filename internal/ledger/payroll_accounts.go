package ledger

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
)

var payrollAccountDefaults = []struct {
	code, name string
}{
	{"6200", "Wages & Salaries Expense"},
	{"6210", "Employer Payroll Tax Expense"},
	{"6230", "Vacation Pay Expense"},
	{"6260", "Employer Benefit Contributions Expense"},
	{"2420", "Payroll Tax Payable"},
	{"2430", "Vacation Payable"},
	{"2435", "Banked Time Payable"},
	{"2440", "Net Pay Clearing"},
	{"2460", "Garnishments Payable"},
	{"2470", "Employee Benefits Payable"},
}

// BackfillPayrollAccounts implements the operator-only payroll account backfill.
func BackfillPayrollAccounts(ctx context.Context, app core.App, companyID string) (int, error) {
	var created int
	err := app.RunInTransaction(func(tx core.App) error {
		_, err := tx.FindRecordById("companies", companyID)
		if err != nil {
			return err
		}
		col, err := tx.FindCollectionByNameOrId(CollectionAccounts)
		if err != nil {
			return err
		}
		for _, spec := range payrollAccountDefaults {
			if err := ctx.Err(); err != nil {
				return err
			}
			_, err := tx.FindFirstRecordByFilter(col.Name, "company = {:company} && code = {:code}", dbx.Params{"company": companyID, "code": spec.code})
			if err == nil {
				continue
			}
			if !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			id, err := NextSequence(tx, SequenceScopePublicAccounts)
			if err != nil {
				return err
			}
			subtype := "current_liability"
			if spec.code[0] == '6' {
				subtype = "expense"
			}
			accountType, normal, _ := accountClassForSubtype(subtype)
			rec := core.NewRecord(col)
			rec.Set("public_id", id)
			rec.Set("company", companyID)
			rec.Set("code", spec.code)
			rec.Set("name", spec.name)
			rec.Set("subtype", subtype)
			rec.Set("type", accountType)
			rec.Set("normal_balance", normal)
			rec.Set("is_active", true)
			rec.Set("is_system", spec.code < "2450" || subtype == "expense")
			if err := tx.Save(rec); err != nil {
				return err
			}
			created++
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return created, nil
}

func payrollBankAccount(app core.App, company string, id int64) (*core.Record, error) {
	bank, err := findCompanyAccount(app, company, id)
	if err != nil || bank == nil || bank.GetString("subtype") != "bank" || !bank.GetBool("is_active") {
		return nil, fmt.Errorf("%w: an active company bank account is required", ErrInvalidDocument)
	}
	return bank, nil
}
