package payroll

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
)

const balancesCollection = "employee_accrual_balances"

type accrualAssignment struct {
	ID            string `db:"id"`
	Profile       string `db:"profile"`
	Code          string `db:"code"`
	Name          string `db:"name"`
	Unit          string `db:"unit"`
	Method        string `db:"method"`
	HireDate      string `db:"hire_date"`
	LastAccrued   string `db:"last_accrued"`
	Opening       int64  `db:"opening"`
	Rate          int64  `db:"rate"`
	RateOverride  string `db:"rate_override"`
	AnnualCap     string `db:"annual_cap"`
	Carryover     string `db:"carryover"`
	CarryoverCent string `db:"carryover_cents"`
}

// AdvanceTimeOff applies annual or anniversary time-off balances through asOf
// in the company's timezone. The caller should pass the tenant worker's tx app.
func AdvanceTimeOff(ctx context.Context, app core.App, company *core.Record, at time.Time) (int, error) {
	loc := time.UTC
	if zone := company.GetString("timezone"); zone != "" {
		var err error
		loc, err = time.LoadLocation(zone)
		if err != nil {
			return 0, err
		}
	}
	asOf := at.In(loc)
	count := 0
	err := app.RunInTransaction(func(tx core.App) error {
		var assignments []accrualAssignment
		err := tx.DB().NewQuery(`
			SELECT a.id, a.profile, p.code, p.name, p.unit, p.accrual_method AS method,
				e.hire_date, a.last_accrued_on AS last_accrued, a.opening_balance_hundredths AS opening,
				p.rate_hundredths AS rate, a.rate_override_hundredths AS rate_override,
				p.annual_cap_hundredths AS annual_cap, p.carryover_max_hundredths AS carryover,
				p.carryover_max_cents AS carryover_cents
			FROM employee_time_off_policies a
			JOIN time_off_policies p ON p.id = a.policy AND p.company = a.company
			JOIN employee_payroll_profiles e ON e.id = a.profile AND e.company = a.company
			WHERE a.company = {:company} AND a.is_active = 1 AND p.is_active = 1
			ORDER BY a.id
		`).WithContext(ctx).Bind(dbx.Params{"company": company.Id}).All(&assignments)
		if err != nil {
			return err
		}
		col, err := tx.FindCollectionByNameOrId(balancesCollection)
		if err != nil {
			return err
		}
		for _, a := range assignments {
			if err := ctx.Err(); err != nil {
				return err
			}
			boundary, err := a.boundary(asOf)
			if err != nil {
				return err
			}
			if boundary == "" || boundary <= a.LastAccrued {
				continue
			}
			if err := advanceBalance(tx, col, company.Id, a, boundary); err != nil {
				return err
			}
			count++
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return count, nil
}

func (a accrualAssignment) boundary(asOf time.Time) (string, error) {
	month, day := time.January, 1
	switch a.Method {
	case "manual":
		return "", nil
	case "anniversary":
		if a.HireDate == "" {
			return "", nil
		}
		hired, err := time.Parse(time.DateOnly, a.HireDate)
		if err != nil {
			return "", err
		}
		month, day = hired.Month(), hired.Day()
	}
	// Like Carbon::setYear, February 29 rolls over to March 1 in a common year.
	boundary := time.Date(asOf.Year(), month, day, 0, 0, 0, 0, asOf.Location())
	if asOf.Before(boundary) {
		return "", nil
	}
	return boundary.Format(time.DateOnly), nil
}

func advanceBalance(tx core.App, col *core.Collection, companyID string, a accrualAssignment, boundary string) error {
	balance, err := tx.FindFirstRecordByFilter(balancesCollection,
		"company = {:company} && profile = {:profile} && code = {:code}",
		dbx.Params{"company": companyID, "profile": a.Profile, "code": a.Code})
	if errors.Is(err, sql.ErrNoRows) {
		balance = core.NewRecord(col)
		balance.Set("company", companyID)
		balance.Set("profile", a.Profile)
		balance.Set("code", a.Code)
	} else if err != nil {
		return err
	}
	balance.Set("name", a.Name)
	enrollment := a.LastAccrued == ""
	unit, carryover := "hundredths", a.Carryover
	if a.Unit == "dollars" {
		unit, carryover = "cents", a.CarryoverCent
	}
	amountField, accruedField, usedField := "balance_"+unit, "accrued_ytd_"+unit, "used_ytd_"+unit
	if !enrollment {
		amount := int64(balance.GetFloat(amountField))
		limit, err := optionalAmount(carryover, amount)
		if err != nil {
			return err
		}
		balance.Set(amountField, min(amount, limit))
		balance.Set(accruedField, 0)
		balance.Set(usedField, 0)
	}
	lump := a.Method == "beginning_of_year" || a.Method == "anniversary"
	if a.Unit == "hours" && lump && !(enrollment && a.Opening > 0) {
		grant, err := optionalAmount(a.RateOverride, a.Rate)
		if err != nil {
			return err
		}
		cap, err := optionalAmount(a.AnnualCap, grant)
		if err != nil {
			return err
		}
		grant = min(grant, cap)
		balance.Set(amountField, int64(balance.GetFloat(amountField))+grant)
		balance.Set(accruedField, int64(balance.GetFloat(accruedField))+grant)
	}
	if err := tx.Save(balance); err != nil {
		return err
	}
	row, err := tx.FindRecordById("employee_time_off_policies", a.ID)
	if err != nil {
		return err
	}
	row.Set("last_accrued_on", boundary)
	return tx.Save(row)
}

func optionalAmount(raw string, fallback int64) (int64, error) {
	if raw == "" {
		return fallback, nil
	}
	return strconv.ParseInt(raw, 10, 64)
}
