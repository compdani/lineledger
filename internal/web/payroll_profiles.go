package web

import (
	"database/sql"
	"errors"
	"net/http"
	"sort"
	"strconv"
	"strings"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/router"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/ledger"
)

// Payroll profile projections are read-only. The ledger service owns profile
// writes and tax ID encryption. These handlers only expose the non-secret fields
// the staff editor needs, with contact public ids instead of PocketBase ids.

type employeePayrollProfileView struct {
	ID                          int64                                  `json:"id"`
	ContactID                   int64                                  `json:"contact_id"`
	PayFrequency                string                                 `json:"pay_frequency"`
	PayType                     string                                 `json:"pay_type"`
	RateCents                   int64                                  `json:"rate_cents"`
	AnnualSalaryCents           int64                                  `json:"annual_salary_cents"`
	HourlyRateCents             int64                                  `json:"hourly_rate_cents"`
	DefaultHoursPerPeriod       string                                 `json:"default_hours_per_period"`
	VacationRateBps             int                                    `json:"vacation_rate_bps"`
	HasTaxID                    bool                                   `json:"has_tax_id"`
	Active                      bool                                   `json:"active"`
	AccrueVacation              bool                                   `json:"accrue_vacation"`
	DateOfBirth                 string                                 `json:"date_of_birth,omitempty"`
	HireDate                    string                                 `json:"hire_date"`
	TerminationDate             string                                 `json:"termination_date,omitempty"`
	OpeningBalancesAsOf         string                                 `json:"opening_balances_as_of"`
	OpeningGrossCents           int64                                  `json:"opening_gross_cents"`
	OpeningTaxWithheldCents     int64                                  `json:"opening_tax_withheld_cents"`
	OpeningEmployeeDeductions   int64                                  `json:"opening_employee_deductions_cents"`
	OpeningNetPayCents          int64                                  `json:"opening_net_pay_cents"`
	OpeningEmployerContribCents int64                                  `json:"opening_employer_contributions_cents"`
	EmployeeID                  string                                 `json:"employee_id"`
	JobTitle                    string                                 `json:"job_title"`
	ClassID                     int64                                  `json:"class_id,omitempty"`
	LocationID                  int64                                  `json:"location_id,omitempty"`
	PayrollScheduleID           int64                                  `json:"payroll_schedule_id,omitempty"`
	WageExpenseAccountID        int64                                  `json:"wage_expense_account_id,omitempty"`
	BankedOvertimeEnabled       bool                                   `json:"banked_overtime_enabled"`
	BankedOvertimeAgreementDate string                                 `json:"banked_overtime_agreement_date"`
	BankedOvertimeMultiplierBP  *int64                                 `json:"banked_overtime_multiplier_bp,omitempty"`
	ApproverUserID              string                                 `json:"approver_user_id,omitempty"`
	TimeOffPolicies             []ledger.TimeOffPolicyAssignmentResult `json:"time_off_policies"`
	TimeOffBalances             []payrollAccrualBalanceView            `json:"time_off_balances"`
}

// payrollAccrualBalanceView is the read-only current-balances table Laravel
// renders on the employee setup page. Hours are in hundredths of an hour and
// dollars in cents; the Vue view applies Laravel's dollar-vs-hours heuristic.
type payrollAccrualBalanceView struct {
	Code            string `json:"code"`
	Name            string `json:"name"`
	BalanceHours    string `json:"balance_hours"`
	AccruedYTDHrs   string `json:"accrued_ytd_hours"`
	UsedYTDHrs      string `json:"used_ytd_hours"`
	BalanceCents    int64  `json:"balance_cents"`
	AccruedYTDCents int64  `json:"accrued_ytd_cents"`
	UsedYTDCents    int64  `json:"used_ytd_cents"`
}

// payrollProfileOption is one company member selectable as the designated
// time-off approver.
type payrollProfileOption struct {
	UserID string `json:"user_id"`
	Name   string `json:"name"`
	Email  string `json:"email"`
}

type payrollProfilePick struct {
	ID       int64  `json:"id"`
	Name     string `json:"name"`
	IsActive bool   `json:"is_active"`
}

type payrollProfileOptions struct {
	Members           []payrollProfileOption       `json:"members"`
	Policies          []ledger.TimeOffPolicyResult `json:"time_off_policies"`
	Classes           []payrollProfilePick         `json:"classes"`
	Locations         []payrollProfilePick         `json:"locations"`
	Schedules         []payrollProfilePick         `json:"payroll_schedules"`
	Accounts          []payrollProfilePick         `json:"wage_expense_accounts"`
	ExpenseAccounts   []payrollAccountOption       `json:"expense_accounts"`
	LiabilityAccounts []payrollAccountOption       `json:"liability_accounts"`
}

// payrollAccountOption is one posting account the employee profile and its
// recurring items may pick, loaded under the Payroll gate the same way the
// Laravel form's expenseAccounts()/liabilityAccounts() queries run.
type payrollAccountOption struct {
	ID       int64  `json:"id"`
	Code     string `json:"code"`
	Name     string `json:"name"`
	IsActive bool   `json:"is_active"`
}

func registerPayrollProfileReadRoutes(r *router.Router[*core.RequestEvent], policy *access.Access, base string) {
	r.GET(base+"/profile-options", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionPayroll)
		if err != nil {
			return err
		}
		members, err := payrollApproverOptions(e.App, tenant.Company.Id)
		if err != nil {
			return e.InternalServerError("Couldn't load company members.", err)
		}
		policies, err := ledger.NewService(e.App, policy).ListTimeOffPolicies(e.Request.Context(), tenant.Principal, tenant.Company.Id)
		if err != nil {
			return documentAPIError(e, err)
		}
		picks := func(collection, filter, order string) ([]payrollProfilePick, error) {
			records, err := e.App.FindRecordsByFilter(collection, "company = {:company}"+filter, order, 0, 0,
				dbx.Params{"company": tenant.Company.Id})
			if err != nil {
				return nil, err
			}
			out := make([]payrollProfilePick, 0, len(records))
			for _, record := range records {
				out = append(out, payrollProfilePick{ID: record.GetInt64("public_id"), Name: record.GetString("name"), IsActive: record.GetBool("is_active")})
			}
			return out, nil
		}
		classes, err := picks(ledger.CollectionClassifications, "", "name")
		if err != nil {
			return e.InternalServerError("Couldn't load classes.", err)
		}
		locations, err := picks(ledger.CollectionLocations, "", "name")
		if err != nil {
			return e.InternalServerError("Couldn't load locations.", err)
		}
		schedules, err := picks(ledger.CollectionPayrollSchedules, "", "name")
		if err != nil {
			return e.InternalServerError("Couldn't load pay schedules.", err)
		}
		accounts, err := picks(ledger.CollectionAccounts, " && type = 'expense' && deleted_at = ''", "code,name")
		if err != nil {
			return e.InternalServerError("Couldn't load expense accounts.", err)
		}
		expense, err := payrollProfileAccounts(e.App, tenant.Company.Id, []string{"expense"})
		if err != nil {
			return e.InternalServerError("Couldn't load expense accounts.", err)
		}
		liability, err := payrollProfileAccounts(e.App, tenant.Company.Id,
			[]string{"current_liability", "other_liability", "long_term_liability"})
		if err != nil {
			return e.InternalServerError("Couldn't load liability accounts.", err)
		}
		return e.JSON(http.StatusOK, payrollProfileOptions{
			Members: members, Policies: policies, Classes: classes, Locations: locations,
			Schedules: schedules, Accounts: accounts, ExpenseAccounts: expense, LiabilityAccounts: liability,
		})
	})

	r.GET(base+"/profiles", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionPayroll)
		if err != nil {
			return err
		}
		records, err := e.App.FindRecordsByFilter(ledger.CollectionEmployeePayrollProfiles,
			"company = {:company}", "public_id", 0, 0, dbx.Params{"company": tenant.Company.Id})
		if err != nil {
			return e.InternalServerError("Couldn't load employee payroll profiles.", err)
		}
		items := make([]employeePayrollProfileView, 0, len(records))
		for _, record := range records {
			items = append(items, payrollProfileView(e.App, tenant.Company.Id, record))
		}
		return e.JSON(http.StatusOK, map[string]any{"items": items})
	})

	r.GET(base+"/profiles/{contact}", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionPayroll)
		if err != nil {
			return err
		}
		contactID, err := positivePublicID(e.Request.PathValue("contact"))
		if err != nil {
			return e.NotFoundError("The requested employee wasn't found.", nil)
		}
		contact, err := e.App.FindFirstRecordByFilter(ledger.CollectionContacts,
			"company = {:company} && public_id = {:id}",
			dbx.Params{"company": tenant.Company.Id, "id": contactID})
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return e.NotFoundError("The requested employee wasn't found.", nil)
			}
			return e.InternalServerError("Couldn't load the employee.", err)
		}
		record, err := e.App.FindFirstRecordByFilter(ledger.CollectionEmployeePayrollProfiles,
			"company = {:company} && contact = {:contact}",
			dbx.Params{"company": tenant.Company.Id, "contact": contact.Id})
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return e.NotFoundError("The employee doesn't have a payroll profile yet.", nil)
			}
			return e.InternalServerError("Couldn't load the payroll profile.", err)
		}
		return e.JSON(http.StatusOK, payrollProfileView(e.App, tenant.Company.Id, record))
	})
}

func payrollProfileView(app core.App, companyID string, record *core.Record) employeePayrollProfileView {
	view := employeePayrollProfileView{
		ID:                          record.GetInt64("public_id"),
		ContactID:                   payrollContactPublicID(app, companyID, record.GetString("contact")),
		PayFrequency:                record.GetString("pay_frequency"),
		PayType:                     record.GetString("pay_type"),
		RateCents:                   record.GetInt64("rate_cents"),
		AnnualSalaryCents:           record.GetInt64("annual_salary_cents"),
		HourlyRateCents:             record.GetInt64("hourly_rate_cents"),
		DefaultHoursPerPeriod:       record.GetString("default_hours_per_period"),
		VacationRateBps:             record.GetInt("vacation_rate_bps"),
		HasTaxID:                    record.GetString("tax_id_encrypted") != "",
		Active:                      record.GetBool("is_active"),
		AccrueVacation:              record.GetBool("accrue_vacation"),
		DateOfBirth:                 record.GetString("date_of_birth"),
		HireDate:                    record.GetString("hire_date"),
		TerminationDate:             record.GetString("termination_date"),
		OpeningBalancesAsOf:         record.GetString("opening_balances_as_of"),
		OpeningGrossCents:           record.GetInt64("opening_gross_cents"),
		OpeningTaxWithheldCents:     record.GetInt64("opening_tax_withheld_cents"),
		OpeningEmployeeDeductions:   record.GetInt64("opening_employee_deductions_cents"),
		OpeningNetPayCents:          record.GetInt64("opening_net_pay_cents"),
		OpeningEmployerContribCents: record.GetInt64("opening_employer_contributions_cents"),
		EmployeeID:                  record.GetString("employee_id"),
		JobTitle:                    record.GetString("job_title"),
		ClassID:                     relationPublicIDForCompany(app, companyID, ledger.CollectionClassifications, record.GetString("class")),
		LocationID:                  relationPublicIDForCompany(app, companyID, ledger.CollectionLocations, record.GetString("location")),
		PayrollScheduleID:           relationPublicIDForCompany(app, companyID, ledger.CollectionPayrollSchedules, record.GetString("payroll_schedule")),
		WageExpenseAccountID:        relationPublicIDForCompany(app, companyID, ledger.CollectionAccounts, record.GetString("wage_expense_account")),
		BankedOvertimeEnabled:       record.GetBool("banked_overtime_enabled"),
		BankedOvertimeAgreementDate: record.GetString("banked_overtime_agreement_date"),
		BankedOvertimeMultiplierBP:  optionalPayrollInt(record, "banked_overtime_multiplier_bp"),
		ApproverUserID:              record.GetString("approver"),
		TimeOffPolicies:             []ledger.TimeOffPolicyAssignmentResult{},
	}
	if assignments, err := ledger.EmployeeTimeOffPolicyAssignments(app, companyID, record.Id); err == nil {
		view.TimeOffPolicies = assignments
	}
	if balances, err := app.FindRecordsByFilter("employee_accrual_balances",
		"company = {:company} && profile = {:profile}", "name", 0, 0,
		dbx.Params{"company": companyID, "profile": record.Id}); err == nil {
		view.TimeOffBalances = make([]payrollAccrualBalanceView, 0, len(balances))
		for _, balance := range balances {
			view.TimeOffBalances = append(view.TimeOffBalances, payrollAccrualBalanceView{
				Code:            balance.GetString("code"),
				Name:            balance.GetString("name"),
				BalanceHours:    payrollHundredthsString(balance.GetInt64("balance_hundredths")),
				AccruedYTDHrs:   payrollHundredthsString(balance.GetInt64("accrued_ytd_hundredths")),
				UsedYTDHrs:      payrollHundredthsString(balance.GetInt64("used_ytd_hundredths")),
				BalanceCents:    balance.GetInt64("balance_cents"),
				AccruedYTDCents: balance.GetInt64("accrued_ytd_cents"),
				UsedYTDCents:    balance.GetInt64("used_ytd_cents"),
			})
		}
	}
	return view
}

func payrollHundredthsString(value int64) string {
	return strconv.FormatFloat(float64(value)/100, 'f', -1, 64)
}

// payrollApproverOptions lists live company members for the approver picker,
// matching Laravel's companyMembers() list.
func payrollApproverOptions(app core.App, companyID string) ([]payrollProfileOption, error) {
	records, err := app.FindRecordsByFilter(auth.CollectionCompanyMembers,
		"company = {:company} && active = true && revoked_at = ''", "", 0, 0,
		dbx.Params{"company": companyID})
	if err != nil {
		return nil, err
	}
	out := make([]payrollProfileOption, 0, len(records))
	for _, membership := range records {
		user, err := app.FindRecordById(auth.CollectionUsers, membership.GetString("user"))
		if err != nil || !auth.IsStaffEligible(user) {
			continue
		}
		out = append(out, payrollProfileOption{UserID: user.Id, Name: user.GetString("name"), Email: user.Email()})
	}
	sort.Slice(out, func(i, j int) bool {
		if strings.EqualFold(out[i].Name, out[j].Name) {
			return out[i].Email < out[j].Email
		}
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	return out, nil
}

func payrollProfileAccounts(app core.App, companyID string, subtypes []string) ([]payrollAccountOption, error) {
	out := make([]payrollAccountOption, 0)
	for _, subtype := range subtypes {
		records, err := app.FindRecordsByFilter(ledger.CollectionAccounts,
			"company = {:company} && subtype = {:subtype} && deleted_at = ''",
			"code", 0, 0, dbx.Params{"company": companyID, "subtype": subtype})
		if err != nil {
			return nil, err
		}
		for _, record := range records {
			out = append(out, payrollAccountOption{
				ID: record.GetInt64("public_id"), Code: record.GetString("code"), Name: record.GetString("name"), IsActive: record.GetBool("is_active"),
			})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Code == out[j].Code {
			return out[i].ID < out[j].ID
		}
		return out[i].Code < out[j].Code
	})
	return out, nil
}

func payrollContactPublicID(app core.App, companyID, recordID string) int64 {
	if recordID == "" {
		return 0
	}
	record, err := app.FindRecordById(ledger.CollectionContacts, recordID)
	if err != nil || record == nil || record.GetString("company") != companyID {
		return 0
	}
	return record.GetInt64("public_id")
}

func optionalPayrollInt(record *core.Record, name string) *int64 {
	if record.Get(name) == nil {
		return nil
	}
	value := record.GetInt64(name)
	return &value
}
