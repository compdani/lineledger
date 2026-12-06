package payroll

// TaxInput describes the current pay period and the employee's prior calendar-year totals.
type TaxInput struct {
	PayDate           string
	PayPeriodsPerYear int
	GrossCents        int64
	TaxableCents      int64
	YTD               YearToDate
}

// YearToDate holds amounts recorded before calculating the current pay run.
type YearToDate struct {
	GrossCents                 int64 `db:"gross_cents" json:"gross_cents"`
	TaxWithheldCents           int64 `db:"tax_withheld_cents" json:"tax_withheld_cents"`
	EmployeeDeductionsCents    int64 `db:"employee_deductions_cents" json:"employee_deductions_cents"`
	NetPayCents                int64 `db:"net_pay_cents" json:"net_pay_cents"`
	EmployerContributionsCents int64 `db:"employer_contributions_cents" json:"employer_contributions_cents"`
}

type TaxAmounts struct {
	WithheldCents int64
	EmployerCents int64
}

type TaxCalculator interface {
	Calculate(TaxInput) (TaxAmounts, error)
}

// NoWithholding leaves statutory withholding and employer taxes at zero.
type NoWithholding struct{}

func (NoWithholding) Calculate(TaxInput) (TaxAmounts, error) {
	return TaxAmounts{}, nil
}

// PayPeriodsForFrequency maps LineLedger pay frequencies to annual periods.
func PayPeriodsForFrequency(freq string) int {
	switch freq {
	case "weekly":
		return 52
	case "biweekly":
		return 26
	case "semi_monthly":
		return 24
	case "monthly":
		return 12
	default:
		return 0
	}
}
