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

type payrollAccrualTake struct {
	Code            string `json:"code"`
	Name            string `json:"name"`
	ReliefCents     int64  `json:"relief_cents"`
	HoursHundredths int64  `json:"hours_hundredths"`
}

type payrollAccrualRoom struct {
	available        int64
	tracksDollars    bool
	liabilityAccount string
}

func findPayrollTimeOffPolicy(app core.App, companyID, code string) (*core.Record, error) {
	policy, err := app.FindFirstRecordByFilter("time_off_policies", "company = {:company} && code = {:code}", dbx.Params{"company": companyID, "code": code})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return policy, err
}

// Freeze accrual payroll settles so a later void restores the same amount
// even after balances or company settings have changed.
func payrollAccrualTakeLines(app core.App, company, item *core.Record, earnings []PayrollManualEarning, accounts PayRunPostingAccounts) ([]subledgerJournalLine, error) {
	if len(earnings) == 0 {
		return nil, nil
	}
	profile, err := payrollProfileForItem(app, item)
	if err != nil {
		return nil, err
	}
	room := make(map[string]payrollAccrualRoom)
	balances, err := app.FindRecordsByFilter("employee_accrual_balances", "company = {:company} && profile = {:profile}", "", 0, 0,
		dbx.Params{"company": company.Id, "profile": profile.Id})
	if err != nil {
		return nil, err
	}
	for _, balance := range balances {
		cents := balance.GetInt64("balance_cents")
		room[balance.GetString("code")] = payrollAccrualRoom{
			available: cents, tracksDollars: cents != 0 || balance.GetInt64("accrued_ytd_cents") != 0 || balance.GetInt64("used_ytd_cents") != 0,
		}
	}
	accruals, err := payrollAccrualRows(app, item)
	if err != nil {
		return nil, err
	}
	for _, accrual := range accruals {
		code := accrual.GetString("code")
		current := room[code]
		current.available += accrual.GetInt64("amount_cents")
		current.liabilityAccount = accrual.GetString("liability_account")
		room[code] = current
	}
	if accrued := item.GetInt64("vacation_accrued_cents"); accrued > 0 {
		current := room["vacation"]
		current.available += accrued
		room["vacation"] = current
	}
	var snapshots []payrollAccrualTake
	var lines []subledgerJournalLine
	for _, earning := range earnings {
		code := earning.Code
		entry, exists := room[code]
		if !exists || earning.BasesOnly || earning.NetPayOnly {
			continue
		}
		policy, err := findPayrollTimeOffPolicy(app, company.Id, code)
		if err != nil {
			return nil, err
		}
		take := payrollAccrualTake{Code: code, Name: earning.Name}
		hours, _ := strconv.ParseFloat(earning.Hours, 64)
		amount := int64(earning.AmountCents)
		if policy == nil || policy.GetString("unit") != "dollars" {
			take.HoursHundredths = int64(math.Round(hours * 100))
		}
		if amount == 0 && hours > 0 && policy != nil && policy.GetBool("paid") {
			amount = int64(math.Round(hours * float64(item.GetInt64("effective_hourly_rate_cents"))))
		}
		take.ReliefCents = min(max(0, entry.available), max(0, amount))
		if code == "banked" {
			take.ReliefCents = 0
			if entry.tracksDollars && hours > 0 {
				take.ReliefCents = int64(math.Round(hours * float64(item.GetInt64("effective_hourly_rate_cents"))))
			}
		}
		if take.ReliefCents != 0 {
			entry.available -= take.ReliefCents
			room[code] = entry
			liability, err := payrollAccrualLiability(app, company.Id, profile, policy, entry, code, accounts.VacationPayableAccountID)
			if err != nil {
				return nil, err
			}
			wageID := earning.ExpenseAccountID
			if wageID == 0 {
				wageID, err = payrollSnapshotWageAccountID(app, item, accounts.WagesExpenseAccountID)
				if err != nil {
					return nil, err
				}
			}
			wages, err := payrollAccountInTx(app, company.Id, wageID, "6200")
			if err != nil {
				return nil, err
			}
			lines = append(lines, subledgerJournalLine{account: liability, debit: take.ReliefCents, memo: "Accrued pay taken"},
				subledgerJournalLine{account: wages, credit: take.ReliefCents, memo: "Accrued pay taken", contact: item.GetString("contact"), class: item.GetString("class"), location: item.GetString("location")})
		}
		if take.ReliefCents != 0 || take.HoursHundredths != 0 {
			snapshots = append(snapshots, take)
		}
	}
	if len(snapshots) > 0 {
		item.Set("accrual_takes", snapshots)
		if err := app.Save(item); err != nil {
			return nil, err
		}
	}
	return lines, nil
}

func payrollAccrualLiability(app core.App, companyID string, profile, policy *core.Record, entry payrollAccrualRoom, code string, vacationID int64) (*core.Record, error) {
	if code == "banked" {
		return payrollAccountInTx(app, companyID, 0, "2435")
	}
	id := entry.liabilityAccount
	if policy != nil && policy.GetString("unit") == "dollars" {
		id = policy.GetString("liability_account")
	}
	if id != "" {
		account, err := app.FindRecordById(CollectionAccounts, id)
		if err != nil || accountDeleted(account) || account.GetString("company") != companyID || !account.GetBool("is_active") {
			return nil, fmt.Errorf("%w: invalid accrued pay liability account", ErrInvalidDocument)
		}
		return account, nil
	}
	if policy == nil || policy.GetString("unit") != "dollars" {
		recurring, err := payrollRecurringItemsForProfile(app, profile, false)
		if err != nil {
			return nil, err
		}
		for _, row := range recurring {
			if row.Kind == "accrual" && row.Code == code && row.LiabilityAccountID != 0 {
				return payrollAccountInTx(app, companyID, row.LiabilityAccountID, "2430")
			}
		}
	}
	return payrollAccountInTx(app, companyID, vacationID, "2430")
}

func applyPayrollAccrualTakes(app core.App, profile *core.Record, takes []payrollAccrualTake, sign int64) error {
	for _, take := range takes {
		balance, err := app.FindFirstRecordByFilter("employee_accrual_balances", "company = {:company} && profile = {:profile} && code = {:code}",
			dbx.Params{"company": profile.GetString("company"), "profile": profile.Id, "code": take.Code})
		if err != nil {
			return err
		}
		balance.Set("balance_cents", balance.GetInt64("balance_cents")-sign*take.ReliefCents)
		balance.Set("used_ytd_cents", balance.GetInt64("used_ytd_cents")+sign*take.ReliefCents)
		balance.Set("balance_hundredths", balance.GetInt64("balance_hundredths")-sign*take.HoursHundredths)
		balance.Set("used_ytd_hundredths", balance.GetInt64("used_ytd_hundredths")+sign*take.HoursHundredths)
		if err := app.Save(balance); err != nil {
			return err
		}
	}
	return nil
}
