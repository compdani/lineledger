package ledger

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"math/big"
	"regexp"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
)

const payrollRecurringCollection = "employee_recurring_items"

type PayrollRecurringItem struct {
	Kind               string `json:"kind"`
	Code               string `json:"code"`
	Name               string `json:"name"`
	Type               string `json:"type,omitempty"`
	CalcType           string `json:"calc_type,omitempty"`
	CalcBasis          string `json:"calc_basis,omitempty"`
	AmountCents        Cents  `json:"amount_cents"`
	PercentBP          int64  `json:"percent_bp"`
	AnnualMaximumCents *Cents `json:"annual_maximum_cents"`
	// Taxable/PreTax are the pre-US-split flags kept for stored rows and older
	// callers. The form writes the federal/state pair below; either true means
	// the generic calculator treats the line as taxable / pre-tax.
	Taxable            *bool `json:"taxable"`
	PreTax             *bool `json:"pre_tax"`
	TaxableFederal     *bool `json:"taxable_federal,omitempty"`
	TaxableProvincial  *bool `json:"taxable_provincial,omitempty"`
	PreTaxFederal      *bool `json:"pre_tax_federal,omitempty"`
	PreTaxProvincial   *bool `json:"pre_tax_provincial,omitempty"`
	NetPayOnly         *bool `json:"add_to_net_pay_only"`
	BasesOnly          bool  `json:"add_to_bases_only"`
	SubtractFromSalary bool  `json:"subtract_from_salary"`
	ExpenseAccountID   int64 `json:"expense_account_id,omitempty"`
	LiabilityAccountID int64 `json:"liability_account_id,omitempty"`
	Active             bool  `json:"active"`
}

// effectiveTaxable and effectivePreTax fold Laravel's federal/state checkbox
// pair into the one generic withholding treatment this port calculates.
func (i PayrollRecurringItem) effectiveTaxable(fallback bool) bool {
	if i.TaxableFederal != nil || i.TaxableProvincial != nil {
		return recurringFlag(i.TaxableFederal, false) || recurringFlag(i.TaxableProvincial, false)
	}
	return recurringFlag(i.Taxable, fallback)
}

func (i PayrollRecurringItem) effectivePreTax() bool {
	if i.PreTaxFederal != nil || i.PreTaxProvincial != nil {
		return recurringFlag(i.PreTaxFederal, false) || recurringFlag(i.PreTaxProvincial, false)
	}
	return recurringFlag(i.PreTax, false)
}

type PayrollRecurringAmount struct {
	Code               string `json:"code"`
	Name               string `json:"name"`
	AmountCents        Cents  `json:"amount_cents"`
	ExpenseAccountID   int64  `json:"expense_account_id,omitempty"`
	LiabilityAccountID int64  `json:"liability_account_id,omitempty"`
	ReducesTaxable     bool   `json:"reduces_taxable,omitempty"`
}

type payrollRecurringCalculation struct {
	Earnings      []PayrollManualEarning
	Deductions    []PayrollRecurringAmount
	Contributions []PayrollRecurringAmount
	PreTax        int64
	Voluntary     int64
	EmployerCost  int64
}

var payrollRecurringCode = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,39}$`)

func normalizePayrollRecurringItem(item *PayrollRecurringItem) error {
	item.Code = strings.ToLower(strings.TrimSpace(item.Code))
	item.Name = strings.TrimSpace(item.Name)
	if !payrollRecurringCode.MatchString(item.Code) || item.Name == "" || len([]rune(item.Name)) > 255 ||
		item.AmountCents < 0 || item.PercentBP < 0 || item.PercentBP > 100000 ||
		(item.AnnualMaximumCents != nil && *item.AnnualMaximumCents < 0) ||
		item.ExpenseAccountID < 0 || item.LiabilityAccountID < 0 {
		return fmt.Errorf("%w: invalid payroll recurring item", ErrInvalidDocument)
	}
	switch item.Kind {
	case "earning", "deduction", "contribution":
		if item.CalcType == "" {
			item.CalcType = "fixed"
		}
		if item.CalcType != "fixed" && item.CalcType != "percent_of_gross" {
			return fmt.Errorf("%w: invalid payroll recurring calculation type", ErrInvalidDocument)
		}
	case "accrual":
		switch item.CalcBasis {
		case "hours", "dollars", "units", "miles", "percent_of_earnings", "cents_per_hour", "percent_of_hours":
		default:
			return fmt.Errorf("%w: invalid payroll accrual basis", ErrInvalidDocument)
		}
	default:
		return fmt.Errorf("%w: invalid payroll recurring item category", ErrInvalidDocument)
	}
	return nil
}

func (s *Service) PayrollRecurringItems(ctx context.Context, actor *access.Principal, companyID string, contactID int64) ([]PayrollRecurringItem, error) {
	var items []PayrollRecurringItem
	err := s.app.RunInTransaction(func(app core.App) error {
		if _, err := s.authorizer.AuthorizeInTx(app, actor, companyID, payrollReadOptions); err != nil {
			return err
		}
		profile, err := payrollRecurringProfile(app, companyID, contactID)
		if err != nil {
			return err
		}
		items, err = payrollRecurringItemsForProfile(app, profile, false)
		return err
	})
	return items, err
}

func (s *Service) SetPayrollRecurringItems(ctx context.Context, actor *access.Principal, companyID string, contactID int64, items []PayrollRecurringItem) error {
	seen := make(map[string]bool, len(items))
	for i := range items {
		if err := normalizePayrollRecurringItem(&items[i]); err != nil {
			return err
		}
		key := items[i].Kind + "/" + items[i].Code
		if seen[key] {
			return fmt.Errorf("%w: duplicate payroll recurring item code", ErrInvalidDocument)
		}
		seen[key] = true
	}
	return s.app.RunInTransaction(func(app core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(app, actor, companyID, payrollAuthOptions)
		if err != nil {
			return err
		}
		profile, err := payrollRecurringProfile(app, companyID, contactID)
		if err != nil {
			return err
		}
		existing, err := app.FindRecordsByFilter(payrollRecurringCollection, "company = {:company} && profile = {:profile}", "", 0, 0,
			dbx.Params{"company": companyID, "profile": profile.Id})
		if err != nil {
			return err
		}
		stored := make(map[string]PayrollRecurringItem, len(existing))
		for _, record := range existing {
			var prior PayrollRecurringItem
			if err := record.UnmarshalJSONField("data", &prior); err != nil {
				return err
			}
			stored[record.GetString("kind")+"/"+record.GetString("code")] = prior
			if err := app.Delete(record); err != nil {
				return err
			}
		}
		col, err := app.FindCollectionByNameOrId(payrollRecurringCollection)
		if err != nil {
			return err
		}
		for _, item := range items {
			prior := stored[item.Kind+"/"+item.Code]
			for _, relation := range []struct{ id, priorID int64 }{
				{item.ExpenseAccountID, prior.ExpenseAccountID},
				{item.LiabilityAccountID, prior.LiabilityAccountID},
			} {
				if relation.id == 0 {
					continue
				}
				account, err := findCompanyAccount(app, tenant.Company.Id, relation.id)
				if err != nil || account == nil || (!account.GetBool("is_active") && relation.id != relation.priorID) {
					return fmt.Errorf("%w: select an active company account for the recurring payroll item", ErrInvalidDocument)
				}
			}
			rec := core.NewRecord(col)
			rec.Set("company", companyID)
			rec.Set("profile", profile.Id)
			rec.Set("kind", item.Kind)
			rec.Set("code", item.Code)
			rec.Set("is_active", item.Active)
			rec.Set("data", item)
			if err := app.Save(rec); err != nil {
				return err
			}
		}
		return writeDocumentAuditRow(app, tenant, time.Now().UTC(), "payroll_recurring_items.saved", "employee_payroll_profile", profile.Id,
			map[string]any{"contact_id": contactID, "item_count": len(items)})
	})
}

func payrollRecurringProfile(app core.App, companyID string, contactID int64) (*core.Record, error) {
	contact, err := findCompanyContactByPublicID(app, companyID, contactID)
	if err != nil {
		return nil, err
	}
	profile, err := app.FindFirstRecordByFilter(CollectionEmployeePayrollProfiles, "company = {:company} && contact = {:contact}",
		dbx.Params{"company": companyID, "contact": contact.Id})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrDocumentNotFound
	}
	return profile, err
}

func payrollRecurringItemsForProfile(app core.App, profile *core.Record, activeOnly bool) ([]PayrollRecurringItem, error) {
	filter := "company = {:company} && profile = {:profile}"
	if activeOnly {
		filter += " && is_active = true"
	}
	records, err := app.FindRecordsByFilter(payrollRecurringCollection, filter, "kind,code", 0, 0,
		dbx.Params{"company": profile.GetString("company"), "profile": profile.Id})
	if err != nil {
		return nil, err
	}
	out := make([]PayrollRecurringItem, 0, len(records))
	for _, record := range records {
		var i PayrollRecurringItem
		if err := record.UnmarshalJSONField("data", &i); err != nil {
			return nil, err
		}
		out = append(out, i)
	}
	return out, nil
}

func recurringFlag(value *bool, fallback bool) bool {
	if value == nil {
		return fallback
	}
	return *value
}

func recurringPayrollAmount(item PayrollRecurringItem, base int64) (Cents, error) {
	if item.CalcType == "percent_of_gross" {
		return Cents(base).scale(big.NewRat(item.PercentBP, 10000), RoundHalfAwayFromZero)
	}
	return item.AmountCents, nil
}

func recurringPayrollEarnings(items []PayrollRecurringItem, regular int64) ([]PayrollManualEarning, error) {
	var lines []PayrollManualEarning
	for _, item := range items {
		if item.Kind != "earning" {
			continue
		}
		amount, err := recurringPayrollAmount(item, regular)
		if err != nil {
			return nil, err
		}
		if item.SubtractFromSalary {
			amount = -amount
		}
		expenseAdvance := item.Type == "expense_advance"
		net := recurringFlag(item.NetPayOnly, expenseAdvance || item.Code == "reimbursement")
		taxable := item.effectiveTaxable(!expenseAdvance)
		lines = append(lines, PayrollManualEarning{
			PayrollManualEarningInput: PayrollManualEarningInput{Code: item.Code, Name: item.Name, AmountCents: amount, ExpenseAccountID: item.ExpenseAccountID},
			Taxable:                   !net && taxable, BasesOnly: item.BasesOnly, NetPayOnly: net,
		})
	}
	return lines, nil
}

func calculatePayrollRecurringAmounts(app core.App, run, profile *core.Record, items []PayrollRecurringItem, base int64) (payrollRecurringCalculation, error) {
	var result payrollRecurringCalculation
	for _, item := range items {
		if item.Kind != "deduction" && item.Kind != "contribution" {
			continue
		}
		amount, err := recurringPayrollAmount(item, base)
		if err != nil {
			return result, err
		}
		if item.AnnualMaximumCents != nil {
			paid, err := payrollRecurringYTDAmount(app, run, profile, item)
			if err != nil {
				return result, err
			}
			amount = min(amount, max(0, *item.AnnualMaximumCents-paid))
		}
		if amount <= 0 {
			continue
		}
		snapshot := PayrollRecurringAmount{Code: item.Code, Name: item.Name, AmountCents: amount, ExpenseAccountID: item.ExpenseAccountID,
			LiabilityAccountID: item.LiabilityAccountID}
		if item.Kind == "deduction" {
			snapshot.ReducesTaxable = item.effectivePreTax()
			result.Voluntary += int64(amount)
			if snapshot.ReducesTaxable {
				result.PreTax += int64(amount)
			}
			result.Deductions = append(result.Deductions, snapshot)
			continue
		}
		result.EmployerCost += int64(amount)
		result.Contributions = append(result.Contributions, snapshot)
		if item.effectiveTaxable(false) {
			result.Earnings = append(result.Earnings, PayrollManualEarning{
				PayrollManualEarningInput: PayrollManualEarningInput{Code: item.Code, Name: item.Name, AmountCents: amount},
				Taxable:                   true, BasesOnly: true,
			})
		}
	}
	return result, nil
}

func payrollRecurringYTDAmount(app core.App, run, profile *core.Record, item PayrollRecurringItem) (Cents, error) {
	column := "i.recurring_deductions"
	if item.Kind == "contribution" {
		column = "i.recurring_contributions"
	}
	params := payrollYTDParams(run, profile)
	params["code"] = item.Code
	var amount Cents
	err := app.DB().NewQuery(`
		SELECT COALESCE(SUM(json_extract(j.value, '$.amount_cents')),0)
		FROM pay_run_items i JOIN pay_runs r ON r.id = i.pay_run AND r.company = i.company
		JOIN json_each(` + column + `) j
		WHERE json_extract(j.value, '$.code') = {:code} AND ` + payrollYTDRunFilter).Bind(params).Row(&amount)
	return amount, err
}

func saveRecurringPayrollAccruals(app core.App, runItem *core.Record, items []PayrollRecurringItem, gross int64, hoursWorked float64) error {
	col, err := app.FindCollectionByNameOrId(payrollPolicyAccruals)
	if err != nil {
		return err
	}
	for _, item := range items {
		if item.Kind != "accrual" {
			continue
		}
		var cents, hours int64
		switch item.CalcBasis {
		case "percent_of_earnings":
			amount, err := Cents(gross).scale(big.NewRat(item.PercentBP, 10000), RoundHalfAwayFromZero)
			if err != nil {
				return err
			}
			cents = int64(amount)
		case "dollars":
			cents = int64(item.AmountCents)
		case "cents_per_hour":
			cents = int64(math.Round(hoursWorked * float64(item.AmountCents)))
		case "percent_of_hours":
			hours = int64(math.Round(hoursWorked * float64(item.PercentBP) / 100))
		default:
			hours = int64(item.AmountCents)
		}
		if cents == 0 && hours == 0 {
			continue
		}
		rec := core.NewRecord(col)
		rec.Set("company", runItem.GetString("company"))
		rec.Set("pay_run_item", runItem.Id)
		rec.Set("code", item.Code)
		rec.Set("name", item.Name)
		rec.Set("amount_cents", cents)
		rec.Set("hours_hundredths", hours)
		for field, id := range map[string]int64{"expense_account": item.ExpenseAccountID, "liability_account": item.LiabilityAccountID} {
			if id > 0 {
				acc, err := payrollAccountInTx(app, runItem.GetString("company"), id, "")
				if err != nil {
					return err
				}
				rec.Set(field, acc.Id)
			}
		}
		if err := app.Save(rec); err != nil {
			return err
		}
	}
	return nil
}

func payrollCompensationBase(regular int64, earnings []PayrollManualEarning) int64 {
	base := regular
	for _, line := range earnings {
		if !line.NetPayOnly && !line.BasesOnly {
			base += int64(line.AmountCents)
		}
	}
	return base
}

func payrollRecurringJournalLines(app core.App, item *core.Record) ([]subledgerJournalLine, error) {
	var deductions, contributions []PayrollRecurringAmount
	if err := item.UnmarshalJSONField("recurring_deductions", &deductions); err != nil {
		return nil, err
	}
	if err := item.UnmarshalJSONField("recurring_contributions", &contributions); err != nil {
		return nil, err
	}
	company := item.GetString("company")
	var lines []subledgerJournalLine
	for _, row := range deductions {
		liability, err := payrollAccountInTx(app, company, row.LiabilityAccountID, "2470")
		if err != nil {
			return nil, err
		}
		lines = append(lines, subledgerJournalLine{account: liability, credit: int64(row.AmountCents), memo: row.Name})
	}
	for _, row := range contributions {
		liability, err := payrollAccountInTx(app, company, row.LiabilityAccountID, "2470")
		if err != nil {
			return nil, err
		}
		expense, err := payrollAccountInTx(app, company, row.ExpenseAccountID, "6260")
		if err != nil {
			return nil, err
		}
		lines = append(lines, subledgerJournalLine{account: expense, debit: int64(row.AmountCents), memo: row.Name},
			subledgerJournalLine{account: liability, credit: int64(row.AmountCents), memo: row.Name})
	}
	return lines, nil
}
