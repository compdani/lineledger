package ledger

import (
	"context"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
)

func (s *Service) PayRunDetail(ctx context.Context, actor *access.Principal, companyID string, id int64) (PayRunResult, error) {
	var result PayRunResult
	err := s.app.RunInTransaction(func(app core.App) error {
		if _, err := s.authorizer.AuthorizeInTx(app, actor, companyID, payrollReadOptions); err != nil {
			return err
		}
		run, err := findCompanyRecordByPublicID(app, CollectionPayRuns, companyID, id)
		if err != nil {
			return err
		}
		result, err = payrollRunResult(app, run)
		return err
	})
	return result, err
}

func payrollRunResult(app core.App, run *core.Record) (PayRunResult, error) {
	items, err := payrollRunItems(app, run)
	if err != nil {
		return PayRunResult{}, err
	}
	result := PayRunResult{
		ID: run.GetInt64("public_id"), PayRunNo: run.GetString("pay_run_no"), PayFrequency: run.GetString("pay_frequency"),
		PayrollScheduleID: lookupRecordPublicID(app, CollectionPayrollSchedules, run.GetString("payroll_schedule")),
		PeriodStart:       run.GetString("period_start"), PeriodEnd: run.GetString("period_end"), PayDate: run.GetString("pay_date"),
		Status: run.GetString("status"), GrossCents: Cents(run.GetInt64("gross_cents")),
		EmployeeDeductionsCents: Cents(run.GetInt64("employee_deductions_cents")),
		NetCents:                Cents(run.GetInt64("net_cents")), EmployerContributionsCents: Cents(run.GetInt64("employer_contributions_cents")),
		BankAccountID:  lookupRecordPublicID(app, access.CollectionAccounts, run.GetString("bank_account")),
		JournalEntryID: lookupRecordPublicID(app, CollectionJournalEntries, run.GetString("journal_entry")),
		Items:          make([]PayRunItemResult, 0, len(items)),
	}
	for _, i := range items {
		var earnings []PayrollManualEarning
		if err := i.UnmarshalJSONField("manual_earnings", &earnings); err != nil {
			return PayRunResult{}, err
		}
		var recurring []PayrollManualEarning
		var deductions, contributions []PayrollRecurringAmount
		if err := i.UnmarshalJSONField("recurring_earnings", &recurring); err != nil {
			return PayRunResult{}, err
		}
		if err := i.UnmarshalJSONField("recurring_deductions", &deductions); err != nil {
			return PayRunResult{}, err
		}
		if err := i.UnmarshalJSONField("recurring_contributions", &contributions); err != nil {
			return PayRunResult{}, err
		}
		item := PayRunItemResult{
			PayBasis:                   i.GetString("pay_basis"),
			TaxWithheldCents:           Cents(i.GetInt64("tax_withheld_cents")),
			EmployerTaxCents:           Cents(i.GetInt64("employer_tax_cents")),
			EmployeeDeductionsCents:    Cents(i.GetInt64("employee_deductions_cents")),
			EmployerContributionsCents: Cents(i.GetInt64("employer_contributions_cents")),
			ID:                         i.GetInt64("public_id"), ContactID: lookupRecordPublicID(app, CollectionContacts, i.GetString("contact")),
			Hours:                  i.GetString("hours"),
			RegularPayCents:        Cents(i.GetInt64("regular_pay_cents")),
			VacationPayCents:       Cents(i.GetInt64("vacation_pay_cents")),
			VacationAccruedCents:   Cents(i.GetInt64("vacation_accrued_cents")),
			GrossCents:             Cents(i.GetInt64("gross_cents")),
			NetPayCents:            Cents(i.GetInt64("net_pay_cents")),
			ManualEarnings:         earnings,
			RecurringEarnings:      recurring,
			RecurringDeductions:    deductions,
			RecurringContributions: contributions,
		}
		if profile, err := app.FindFirstRecordByFilter(CollectionEmployeePayrollProfiles,
			"company = {:company} && contact = {:contact}",
			dbx.Params{"company": i.GetString("company"), "contact": i.GetString("contact")}); err == nil {
			if item.PayBasis == "" {
				item.PayBasis = profile.GetString("pay_type")
			}
			item.DefaultHours = profile.GetString("default_hours_per_period")
		}
		result.Items = append(result.Items, item)
	}
	return result, nil
}
