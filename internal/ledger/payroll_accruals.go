package ledger

import (
	"database/sql"
	"errors"
	"fmt"
	"math"
	"strconv"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
)

const payrollPolicyAccruals = "pay_run_line_accruals"

type payrollPolicyAssignment struct {
	Code             string `db:"code"`
	Name             string `db:"name"`
	Unit             string `db:"unit"`
	Method           string `db:"accrual_method"`
	Rate             int64  `db:"rate_hundredths"`
	Override         string `db:"rate_override_hundredths"`
	CapHours         string `db:"annual_cap_hundredths"`
	CapCents         string `db:"annual_cap_cents"`
	ExpenseAccount   string `db:"expense_account"`
	LiabilityAccount string `db:"liability_account"`
}

func snapshotPayrollPolicyAccruals(app core.App, run, item, profile *core.Record, hoursWorked float64, gross int64) error {
	params := dbx.Params{"company": item.GetString("company"), "profile": profile.Id}
	var policies []payrollPolicyAssignment
	err := app.DB().NewQuery(`
		SELECT p.code, p.name, p.unit, p.accrual_method, p.rate_hundredths, a.rate_override_hundredths,
			p.annual_cap_hundredths, p.annual_cap_cents, p.expense_account, p.liability_account
		FROM employee_time_off_policies a
		JOIN time_off_policies p ON p.id = a.policy AND p.company = a.company
		WHERE a.company = {:company} AND a.profile = {:profile} AND a.is_active AND p.is_active
			AND p.accrual_method IN ('per_pay_period', 'per_hour_worked')
		ORDER BY p.code
	`).Bind(params).All(&policies)
	if err != nil || len(policies) == 0 {
		return err
	}
	col, err := app.FindCollectionByNameOrId(payrollPolicyAccruals)
	if err != nil {
		return err
	}
	date := run.GetString("pay_date")
	for _, policy := range policies {
		rate := policy.Rate
		if policy.Override != "" {
			rate, err = strconv.ParseInt(policy.Override, 10, 64)
			if err != nil {
				return err
			}
		}
		var amount, hours int64
		cap := policy.CapHours
		column := "a.hours_hundredths"
		if policy.Unit == "dollars" {
			amount = (gross*rate + 5000) / 10000
			cap, column = policy.CapCents, "a.amount_cents"
		} else if policy.Method == "per_hour_worked" {
			hours = int64(math.Round(hoursWorked * float64(rate) / 100))
		} else {
			hours = rate
		}
		if cap != "" {
			limit, err := strconv.ParseInt(cap, 10, 64)
			if err != nil {
				return err
			}
			var prior int64
			err = app.DB().NewQuery(`
				SELECT COALESCE(SUM(` + column + `),0) FROM pay_run_line_accruals a
				JOIN pay_run_items i ON i.id = a.pay_run_item AND i.company = a.company
				JOIN pay_runs r ON r.id = i.pay_run AND r.company = i.company
				WHERE a.company = {:company} AND i.contact = {:contact} AND a.code = {:code}
					AND r.status IN ('posted', 'paid') AND r.pay_date >= {:start} AND r.pay_date < {:date}
			`).Bind(dbx.Params{"company": item.GetString("company"), "contact": item.GetString("contact"), "code": policy.Code,
				"start": date[:4] + "-01-01", "date": date}).Row(&prior)
			if err != nil {
				return err
			}
			room := max(0, limit-prior)
			amount, hours = min(amount, room), min(hours, room)
		}
		if amount == 0 && hours == 0 {
			continue
		}
		accrual := core.NewRecord(col)
		accrual.Set("company", item.GetString("company"))
		accrual.Set("pay_run_item", item.Id)
		accrual.Set("code", policy.Code)
		accrual.Set("name", policy.Name)
		accrual.Set("amount_cents", amount)
		accrual.Set("hours_hundredths", hours)
		accrual.Set("expense_account", policy.ExpenseAccount)
		accrual.Set("liability_account", policy.LiabilityAccount)
		if err := app.Save(accrual); err != nil {
			return err
		}
	}
	return nil
}

func payrollAccrualRows(app core.App, item *core.Record) ([]*core.Record, error) {
	return app.FindRecordsByFilter(payrollPolicyAccruals, "company = {:company} && pay_run_item = {:item}", "code", 0, 0,
		dbx.Params{"company": item.GetString("company"), "item": item.Id})
}

func payrollAccrualJournalLines(app core.App, items []*core.Record, accounts PayRunPostingAccounts) ([]subledgerJournalLine, error) {
	var lines []subledgerJournalLine
	for _, item := range items {
		rows, err := payrollAccrualRows(app, item)
		if err != nil {
			return nil, err
		}
		company := item.GetString("company")
		for _, accrual := range rows {
			cents := accrual.GetInt64("amount_cents")
			if cents == 0 {
				continue
			}
			resolve := func(field, code string) (*core.Record, error) {
				id := accrual.GetString(field)
				if id == "" {
					return payrollAccountInTx(app, company, 0, code)
				}
				record, err := app.FindRecordById(CollectionAccounts, id)
				if err != nil || record.GetString("company") != company || accountDeleted(record) || !record.GetBool("is_active") {
					return nil, fmt.Errorf("%w: invalid payroll accrual account", ErrInvalidDocument)
				}
				return record, nil
			}
			expenseCode, liabilityCode := "6230", "2430"
			if accrual.GetString("code") == "banked" {
				expenseCode, liabilityCode = "6200", "2435"
			}
			expense, err := resolve("expense_account", expenseCode)
			if expenseCode == "6200" && accrual.GetString("expense_account") == "" && accounts.WagesExpenseAccountID != 0 {
				expense, err = payrollAccountInTx(app, company, accounts.WagesExpenseAccountID, expenseCode)
			}
			if err != nil {
				return nil, err
			}
			liability, err := resolve("liability_account", liabilityCode)
			if err != nil {
				return nil, err
			}
			lines = append(lines, subledgerJournalLine{account: expense, debit: cents, memo: accrual.GetString("name")}, subledgerJournalLine{account: liability, credit: cents, memo: accrual.GetString("name")})
		}
	}
	return lines, nil
}

func applyPayrollAccruals(app core.App, items []*core.Record, sign int64) error {
	for _, item := range items {
		rows, err := payrollAccrualRows(app, item)
		if err != nil {
			return err
		}
		builtIn := item.GetInt64("vacation_accrued_cents")
		var takes []payrollAccrualTake
		if err := item.UnmarshalJSONField("accrual_takes", &takes); err != nil {
			return err
		}
		if builtIn == 0 && len(rows) == 0 && len(takes) == 0 {
			continue
		}
		profile, err := payrollProfileForItem(app, item)
		if err != nil {
			return err
		}
		if builtIn != 0 {
			if err := changePayrollAccrualBalance(app, profile, "vacation", "Vacation", sign, builtIn, 0); err != nil {
				return err
			}
		}
		for _, row := range rows {
			if err := changePayrollAccrualBalance(app, profile, row.GetString("code"), row.GetString("name"), sign, row.GetInt64("amount_cents"), row.GetInt64("hours_hundredths")); err != nil {
				return err
			}
		}
		if err := applyPayrollAccrualTakes(app, profile, takes, sign); err != nil {
			return err
		}
	}
	return nil
}

func changePayrollAccrualBalance(app core.App, profile *core.Record, code, name string, sign, cents, hours int64) error {
	company := profile.GetString("company")
	balance, err := app.FindFirstRecordByFilter("employee_accrual_balances", "company = {:company} && profile = {:profile} && code = {:code}",
		dbx.Params{"company": company, "profile": profile.Id, "code": code})
	if errors.Is(err, sql.ErrNoRows) && sign > 0 {
		col, err := app.FindCollectionByNameOrId("employee_accrual_balances")
		if err != nil {
			return err
		}
		balance = core.NewRecord(col)
		balance.Set("company", company)
		balance.Set("profile", profile.Id)
		balance.Set("code", code)
		balance.Set("name", name)
	} else if err != nil {
		return err
	}
	for field, delta := range map[string]int64{
		"balance_cents": cents, "accrued_ytd_cents": cents, "balance_hundredths": hours, "accrued_ytd_hundredths": hours,
	} {
		balance.Set(field, balance.GetInt64(field)+sign*delta)
	}
	return app.Save(balance)
}
