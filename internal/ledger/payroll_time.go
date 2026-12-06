package ledger

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/payroll"
)

const (
	CollectionPayrollSchedules = access.CollectionPayrollSchedules
	CollectionTimeEntries      = access.CollectionTimeEntries
	CollectionTimeOffRequests  = access.CollectionTimeOffRequests

	timeOffPoliciesCollection         = "time_off_policies"
	employeeTimeOffPoliciesCollection = "employee_time_off_policies"
	timeEntryPayCodeRegular           = "regular"
	timeEntryPayCodeBankedOvertime    = "overtime_banked"

	auditActionTimeEntryCreated  = "time_entry.created"
	auditActionTimeEntryUpdated  = "time_entry.updated"
	auditActionTimeEntryDeleted  = "time_entry.deleted"
	auditActionTimeEntryApproved = "time_entry.approved"
	auditActionTimeEntryRejected = "time_entry.rejected"
	auditResourceTimeEntry       = "time_entry"
)

// TimeEntryPayCodeLabels mirrors App\Support\Payroll\TimeEntryPayCodeCatalogue's
// fixed wage labels. Time-off policy labels are appended from the company.
var timeEntryWagePayCodeLabels = []struct {
	code  string
	label string
}{
	{timeEntryPayCodeRegular, "Regular pay"},
	{"overtime", "Overtime (1.5×)"},
	{"overtime_double", "Overtime (2×)"},
	{"stat_holiday", "Stat holiday pay"},
}

// reservedTimeOffPolicyCodes is EarningTypeCatalogue::all() minus the two
// leave codes SaveTimeOffPolicy permits (sick and vacation_pay).
var reservedTimeOffPolicyCodes = map[string]bool{
	"regular": true, "overtime": true, "overtime_double": true, "overtime_banked": true,
	"stat_holiday": true, "bonus": true, "retro": true, "commission": true,
	"allowance": true, "other": true, "reimbursement": true,
}

var timeOffPolicyCodePattern = regexp.MustCompile(`^[a-z0-9_]*$`)

// PayrollScheduleInput creates or updates one company pay schedule. Laravel's
// SavePayrollSchedule denormalizes periods_per_year from the frequency.
type PayrollScheduleInput struct {
	ID                   int64  `json:"id"`
	Name                 string `json:"name"`
	Frequency            string `json:"frequency"`
	AnchorPeriodEndDate  string `json:"anchor_period_end_date"`
	DefaultPayOffsetDays int64  `json:"default_pay_offset_days"`
	IsActive             bool   `json:"is_active"`
}

// PayrollScheduleResult is the stored schedule projection.
type PayrollScheduleResult struct {
	ID                   int64  `json:"id"`
	RecordID             string `json:"record_id"`
	Name                 string `json:"name"`
	Frequency            string `json:"frequency"`
	PeriodsPerYear       int    `json:"periods_per_year"`
	AnchorPeriodEndDate  string `json:"anchor_period_end_date"`
	DefaultPayOffsetDays int64  `json:"default_pay_offset_days"`
	IsActive             bool   `json:"is_active"`
	Updated              string `json:"updated"`
}

// NextPayPeriodResult is the next open period for a schedule.
type NextPayPeriodResult struct {
	PeriodStart string `json:"period_start"`
	PeriodEnd   string `json:"period_end"`
	PayDate     string `json:"pay_date"`
}

// SavePayrollSchedule creates or updates a pay schedule in the caller's company.
func (s *Service) SavePayrollSchedule(ctx context.Context, actor *access.Principal, companyID string, input PayrollScheduleInput) (PayrollScheduleResult, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return PayrollScheduleResult{}, access.ErrInvalidActor
	}
	name := strings.TrimSpace(input.Name)
	if name == "" || utf8.RuneCountInString(name) > 255 {
		return PayrollScheduleResult{}, fmt.Errorf("%w: invalid pay schedule name", ErrInvalidDocument)
	}
	if payroll.PayPeriodsForFrequency(input.Frequency) == 0 {
		return PayrollScheduleResult{}, fmt.Errorf("%w: unsupported pay frequency %q", ErrInvalidDocument, input.Frequency)
	}
	if _, err := ParseDateOnly(input.AnchorPeriodEndDate); err != nil {
		return PayrollScheduleResult{}, fmt.Errorf("%w: invalid anchor_period_end_date", ErrInvalidDocument)
	}
	if input.DefaultPayOffsetDays < 0 || input.DefaultPayOffsetDays > 60 {
		return PayrollScheduleResult{}, fmt.Errorf("%w: default_pay_offset_days must be between 0 and 60", ErrInvalidDocument)
	}

	var out PayrollScheduleResult
	txErr := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, payrollAuthOptions)
		if err != nil {
			return err
		}
		var rec *core.Record
		if input.ID > 0 {
			rec, err = findCompanyRecordByPublicID(txApp, CollectionPayrollSchedules, tenant.Company.Id, input.ID)
			if err != nil {
				return err
			}
		} else {
			col, err := txApp.FindCollectionByNameOrId(CollectionPayrollSchedules)
			if err != nil {
				return err
			}
			publicID, err := NextSequence(txApp, "payroll_schedules.public_id")
			if err != nil {
				return err
			}
			rec = core.NewRecord(col)
			rec.Set("public_id", publicID)
			rec.Set("company", tenant.Company.Id)
		}
		rec.Set("name", name)
		rec.Set("frequency", input.Frequency)
		rec.Set("periods_per_year", payroll.PayPeriodsForFrequency(input.Frequency))
		rec.Set("anchor_period_end_date", input.AnchorPeriodEndDate)
		rec.Set("default_pay_offset_days", input.DefaultPayOffsetDays)
		rec.Set("is_active", input.IsActive)
		if err := txApp.Save(rec); err != nil {
			return err
		}
		out = payrollScheduleResult(rec)
		return nil
	})
	if txErr != nil {
		return PayrollScheduleResult{}, txErr
	}
	return out, nil
}

// ListPayrollSchedules returns every schedule in the caller's company.
func (s *Service) ListPayrollSchedules(ctx context.Context, actor *access.Principal, companyID string) ([]PayrollScheduleResult, error) {
	var out []PayrollScheduleResult
	err := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, payrollReadOptions)
		if err != nil {
			return err
		}
		records, err := txApp.FindRecordsByFilter(CollectionPayrollSchedules,
			"company = {:company}", "name", 0, 0, dbx.Params{"company": tenant.Company.Id})
		if err != nil {
			return err
		}
		out = make([]PayrollScheduleResult, 0, len(records))
		for _, rec := range records {
			out = append(out, payrollScheduleResult(rec))
		}
		return nil
	})
	return out, err
}

// PayrollScheduleNextPeriod returns the next open period for a schedule. The
// last non-void run drives advancement, matching the Laravel pay-run form.
func (s *Service) PayrollScheduleNextPeriod(ctx context.Context, actor *access.Principal, companyID string, schedulePublicID int64) (NextPayPeriodResult, error) {
	var out NextPayPeriodResult
	err := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, payrollReadOptions)
		if err != nil {
			return err
		}
		schedule, err := findCompanyRecordByPublicID(txApp, CollectionPayrollSchedules, tenant.Company.Id, schedulePublicID)
		if err != nil {
			return err
		}
		lastEnd := ""
		records, err := txApp.FindRecordsByFilter(CollectionPayRuns,
			"company = {:company} && payroll_schedule = {:schedule} && status != 'voided'",
			"-period_end,-public_id", 1, 0, dbx.Params{"company": tenant.Company.Id, "schedule": schedule.Id})
		if err != nil {
			return err
		}
		if len(records) > 0 {
			lastEnd = records[0].GetString("period_end")
		}
		start, end, payDate, err := payroll.NextOpenPeriod(
			schedule.GetString("frequency"),
			schedule.GetString("anchor_period_end_date"),
			lastEnd,
			string(CompanyToday(tenant.Company)),
			schedule.GetInt("default_pay_offset_days"),
		)
		if err != nil {
			return fmt.Errorf("%w: %v", ErrInvalidDocument, err)
		}
		out = NextPayPeriodResult{PeriodStart: start, PeriodEnd: end, PayDate: payDate}
		return nil
	})
	return out, err
}

func payrollScheduleResult(rec *core.Record) PayrollScheduleResult {
	return PayrollScheduleResult{
		ID:                   rec.GetInt64("public_id"),
		RecordID:             rec.Id,
		Name:                 rec.GetString("name"),
		Frequency:            rec.GetString("frequency"),
		PeriodsPerYear:       rec.GetInt("periods_per_year"),
		AnchorPeriodEndDate:  rec.GetString("anchor_period_end_date"),
		DefaultPayOffsetDays: rec.GetInt64("default_pay_offset_days"),
		IsActive:             rec.GetBool("is_active"),
		Updated:              rec.GetDateTime("updated").String(),
	}
}

// TimeEntryInput creates or updates one time entry. Billable fields are kept
// only when Billable is true, matching SaveTimeEntry.
type TimeEntryInput struct {
	ID                int64   `json:"id"`
	ContactID         int64   `json:"contact_id"`
	DateWorked        string  `json:"date_worked"`
	Hours             string  `json:"hours"`
	PayCode           string  `json:"pay_code"`
	Description       string  `json:"description"`
	Billable          bool    `json:"billable"`
	CustomerID        int64   `json:"customer_id"`
	ItemID            int64   `json:"item_id"`
	BillableRateCents *int64  `json:"billable_rate_cents"`
	ClassID           int64   `json:"class_id"`
	LocationID        int64   `json:"location_id"`
	Status            *string `json:"status,omitempty"`
}

// TimeEntryResult is one stored time entry.
type TimeEntryResult struct {
	ID                int64  `json:"id"`
	ContactID         int64  `json:"contact_id"`
	DateWorked        string `json:"date_worked"`
	Hours             string `json:"hours"`
	PayCode           string `json:"pay_code"`
	PayCodeLabel      string `json:"pay_code_label"`
	Description       string `json:"description"`
	Billable          bool   `json:"billable"`
	CustomerID        *int64 `json:"customer_id"`
	ItemID            *int64 `json:"item_id"`
	BillableRateCents *int64 `json:"billable_rate_cents"`
	ClassID           *int64 `json:"class_id"`
	LocationID        *int64 `json:"location_id"`
	Status            string `json:"status"`
	PayRunID          *int64 `json:"pay_run_id"`
	InvoiceID         *int64 `json:"invoice_id"`
	TimeOffRequestID  *int64 `json:"time_off_request_id"`
}

// TimeEntryFilter narrows the staff time-entry list.
type TimeEntryFilter struct {
	Status     string
	ContactID  int64
	CustomerID int64
	PayCode    string
}

// SaveTimeEntry creates or updates one staff time entry and appends Laravel's
// TimeEntryAuditPayload-shaped audit row.
func (s *Service) SaveTimeEntry(ctx context.Context, actor *access.Principal, companyID string, input TimeEntryInput) (TimeEntryResult, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return TimeEntryResult{}, access.ErrInvalidActor
	}
	dateWorked, err := ParseDateOnly(strings.TrimSpace(input.DateWorked))
	if err != nil {
		return TimeEntryResult{}, fmt.Errorf("%w: invalid date_worked", ErrInvalidDocument)
	}
	hours, err := parseTimeEntryHours(input.Hours)
	if err != nil {
		return TimeEntryResult{}, err
	}
	description := input.Description
	if utf8.RuneCountInString(description) > 1000 {
		return TimeEntryResult{}, fmt.Errorf("%w: description must be at most 1000 characters", ErrInvalidDocument)
	}
	if input.BillableRateCents != nil && (*input.BillableRateCents < 0 || *input.BillableRateCents > MaxSafeCents) {
		return TimeEntryResult{}, fmt.Errorf("%w: invalid billable_rate_cents", ErrInvalidDocument)
	}

	var out TimeEntryResult
	txErr := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, payrollAuthOptions)
		if err != nil {
			return err
		}
		contact, err := findCompanyContactByPublicID(txApp, tenant.Company.Id, input.ContactID)
		if err != nil {
			return err
		}
		payCode, err := normalizeTimeEntryPayCode(txApp, tenant.Company.Id, contact.Id, input.PayCode)
		if err != nil {
			return err
		}

		var customer *core.Record
		if input.Billable && input.CustomerID > 0 {
			customer, err = findCompanyContactByPublicID(txApp, tenant.Company.Id, input.CustomerID)
			if err != nil {
				return err
			}
		}
		var item *core.Record
		if input.Billable && input.ItemID > 0 {
			item, err = findCompanyRecordByPublicID(txApp, access.CollectionItems, tenant.Company.Id, input.ItemID)
			if err != nil {
				return err
			}
		}
		var class *core.Record
		if input.ClassID > 0 {
			class, err = findCompanyRecordByPublicID(txApp, access.CollectionClassifications, tenant.Company.Id, input.ClassID)
			if err != nil {
				return err
			}
		}
		var location *core.Record
		if input.LocationID > 0 {
			location, err = findCompanyRecordByPublicID(txApp, access.CollectionLocations, tenant.Company.Id, input.LocationID)
			if err != nil {
				return err
			}
		}

		var rec *core.Record
		isNew := input.ID == 0
		if isNew {
			col, err := txApp.FindCollectionByNameOrId(CollectionTimeEntries)
			if err != nil {
				return err
			}
			publicID, err := NextSequence(txApp, "time_entries.public_id")
			if err != nil {
				return err
			}
			rec = core.NewRecord(col)
			rec.Set("public_id", publicID)
			rec.Set("company", tenant.Company.Id)
		} else {
			rec, err = findCompanyRecordByPublicID(txApp, CollectionTimeEntries, tenant.Company.Id, input.ID)
			if err != nil {
				return err
			}
			if rec.GetString("pay_run") != "" || rec.GetString("invoice") != "" {
				return fmt.Errorf("%w: this entry has already been paid or billed and can no longer be edited", ErrDocumentConflict)
			}
		}

		before := timeEntryAuditSnapshot(txApp, tenant.Company.Id, rec, isNew)
		rec.Set("contact", contact.Id)
		rec.Set("date_worked", string(dateWorked))
		rec.Set("hours", hours)
		rec.Set("pay_code", payCode)
		rec.Set("description", description)
		rec.Set("billable", input.Billable)
		rec.Set("customer", relationID(customer))
		rec.Set("item", relationID(item))
		if input.Billable && input.BillableRateCents != nil {
			rec.Set("billable_rate_cents", strconv.FormatInt(*input.BillableRateCents, 10))
		} else {
			rec.Set("billable_rate_cents", "")
		}
		rec.Set("class", relationID(class))
		rec.Set("location", relationID(location))
		if isNew {
			status := "approved"
			if input.Status != nil {
				status = strings.TrimSpace(*input.Status)
				if !validTimeEntryStatus(status) {
					return fmt.Errorf("%w: invalid time entry status", ErrInvalidDocument)
				}
			}
			rec.Set("status", status)
		} else if input.Status != nil {
			status := strings.TrimSpace(*input.Status)
			if !validTimeEntryStatus(status) {
				return fmt.Errorf("%w: invalid time entry status", ErrInvalidDocument)
			}
			rec.Set("status", status)
		}
		if err := txApp.Save(rec); err != nil {
			return err
		}
		nowUTC := time.Now().UTC()
		if isNew {
			if err := writeDocumentAuditRow(txApp, tenant, nowUTC, auditActionTimeEntryCreated, auditResourceTimeEntry, rec.Id, map[string]any{
				"attributes": timeEntryAuditSnapshot(txApp, tenant.Company.Id, rec, false),
			}); err != nil {
				return err
			}
		} else {
			after := timeEntryAuditSnapshot(txApp, tenant.Company.Id, rec, false)
			if changes := timeEntryAuditChanges(before, after); len(changes) > 0 {
				if err := writeDocumentAuditRow(txApp, tenant, nowUTC, auditActionTimeEntryUpdated, auditResourceTimeEntry, rec.Id, map[string]any{
					"changes": changes,
				}); err != nil {
					return err
				}
			}
		}
		out, err = timeEntryResult(txApp, tenant.Company.Id, rec)
		return err
	})
	if txErr != nil {
		return TimeEntryResult{}, txErr
	}
	return out, nil
}

// ListTimeEntries returns the company's entries, newest first.
func (s *Service) ListTimeEntries(ctx context.Context, actor *access.Principal, companyID string, filter TimeEntryFilter) ([]TimeEntryResult, error) {
	var out []TimeEntryResult
	err := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, payrollReadOptions)
		if err != nil {
			return err
		}
		params := dbx.Params{"company": tenant.Company.Id}
		conditions := []string{"company = {:company}"}
		if status := strings.TrimSpace(filter.Status); status != "" {
			if !validTimeEntryStatus(status) {
				return fmt.Errorf("%w: invalid time entry status", ErrInvalidDocument)
			}
			conditions = append(conditions, "status = {:status}")
			params["status"] = status
		}
		if filter.ContactID > 0 {
			contact, err := findCompanyContactByPublicID(txApp, tenant.Company.Id, filter.ContactID)
			if err != nil {
				return err
			}
			conditions = append(conditions, "contact = {:contact}")
			params["contact"] = contact.Id
		}
		if filter.CustomerID > 0 {
			customer, err := findCompanyContactByPublicID(txApp, tenant.Company.Id, filter.CustomerID)
			if err != nil {
				return err
			}
			conditions = append(conditions, "customer = {:customer}")
			params["customer"] = customer.Id
		}
		if code := strings.TrimSpace(filter.PayCode); code != "" {
			conditions = append(conditions, "pay_code = {:pay_code}")
			params["pay_code"] = code
		}
		records, err := txApp.FindRecordsByFilter(CollectionTimeEntries, strings.Join(conditions, " && "),
			"-date_worked,-public_id", 0, 0, params)
		if err != nil {
			return err
		}
		out = make([]TimeEntryResult, 0, len(records))
		for _, rec := range records {
			result, err := timeEntryResult(txApp, tenant.Company.Id, rec)
			if err != nil {
				return err
			}
			out = append(out, result)
		}
		return nil
	})
	return out, err
}

// SetTimeEntryStatus approves or rejects a set of entries. Entries already
// consumed by a pay run or invoice stay locked, matching SetTimeEntryStatus.
func (s *Service) SetTimeEntryStatus(ctx context.Context, actor *access.Principal, companyID string, ids []int64, status string) (int, error) {
	status = strings.TrimSpace(status)
	if !validTimeEntryStatus(status) {
		return 0, fmt.Errorf("%w: invalid time entry status", ErrInvalidDocument)
	}
	if len(ids) == 0 {
		return 0, nil
	}
	if len(ids) > 500 {
		return 0, fmt.Errorf("%w: too many time entries", ErrInvalidDocument)
	}
	changed := 0
	err := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, payrollAuthOptions)
		if err != nil {
			return err
		}
		for _, id := range ids {
			if id <= 0 {
				continue
			}
			rec, err := findCompanyRecordByPublicID(txApp, CollectionTimeEntries, tenant.Company.Id, id)
			if errors.Is(err, ErrDocumentNotFound) {
				continue
			}
			if err != nil {
				return err
			}
			if rec.GetString("pay_run") != "" || rec.GetString("invoice") != "" {
				continue
			}
			from := rec.GetString("status")
			if from == status {
				continue
			}
			rec.Set("status", status)
			if err := txApp.Save(rec); err != nil {
				return err
			}
			action := auditActionTimeEntryUpdated
			switch status {
			case "approved":
				action = auditActionTimeEntryApproved
			case "rejected":
				action = auditActionTimeEntryRejected
			}
			if err := writeDocumentAuditRow(txApp, tenant, time.Now().UTC(), action, auditResourceTimeEntry, rec.Id, map[string]any{
				"from": from,
				"to":   status,
			}); err != nil {
				return err
			}
			changed++
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return changed, nil
}

// PayrollOption is one selectable reference value for a payroll form.
type PayrollOption struct {
	ID                int64  `json:"id"`
	Name              string `json:"name"`
	DefaultPriceCents int64  `json:"default_price_cents,omitempty"`
}

// TimeEntryOptions is the payroll-authorized option set behind the staff time
// entry form. It mirrors the Laravel page's employees, customers, items,
// classes and locations without granting the Lists or Customers sections.
type TimeEntryOptions struct {
	Employees []PayrollOption `json:"employees"`
	Customers []PayrollOption `json:"customers"`
	Items     []PayrollOption `json:"items"`
	Classes   []PayrollOption `json:"classes"`
	Locations []PayrollOption `json:"locations"`
}

// TimeEntryOptions returns the staff time-entry form options.
func (s *Service) TimeEntryOptions(ctx context.Context, actor *access.Principal, companyID string) (TimeEntryOptions, error) {
	var out TimeEntryOptions
	err := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, payrollReadOptions)
		if err != nil {
			return err
		}
		employees, err := payrollOptionRecords(txApp, access.CollectionContacts,
			"company = {:company} && is_employee = true && is_active = true && deleted_at = ''", tenant.Company.Id, "display_name", false)
		if err != nil {
			return err
		}
		customers, err := payrollOptionRecords(txApp, access.CollectionContacts,
			"company = {:company} && is_customer = true && is_active = true && deleted_at = ''", tenant.Company.Id, "display_name", false)
		if err != nil {
			return err
		}
		items, err := payrollOptionRecords(txApp, access.CollectionItems,
			"company = {:company} && is_active = true && deleted_at = ''", tenant.Company.Id, "name", true)
		if err != nil {
			return err
		}
		classes, err := payrollOptionRecords(txApp, access.CollectionClassifications,
			"company = {:company} && is_active = true", tenant.Company.Id, "name", false)
		if err != nil {
			return err
		}
		locations, err := payrollOptionRecords(txApp, access.CollectionLocations,
			"company = {:company} && is_active = true", tenant.Company.Id, "name", false)
		if err != nil {
			return err
		}
		out = TimeEntryOptions{Employees: employees, Customers: customers, Items: items, Classes: classes, Locations: locations}
		return nil
	})
	return out, err
}

func payrollOptionRecords(txApp core.App, collection, filter, companyID, sortField string, withPrice bool) ([]PayrollOption, error) {
	records, err := txApp.FindRecordsByFilter(collection, filter, sortField, 0, 0, dbx.Params{"company": companyID})
	if err != nil {
		return nil, err
	}
	out := make([]PayrollOption, 0, len(records))
	for _, rec := range records {
		option := PayrollOption{ID: rec.GetInt64("public_id"), Name: rec.GetString("name")}
		if collection == access.CollectionContacts {
			option.Name = rec.GetString("display_name")
		}
		if withPrice {
			option.DefaultPriceCents = rec.GetInt64("default_price_cents")
		}
		out = append(out, option)
	}
	return out, nil
}

// TimeEntryPayCodes returns the selectable pay codes for the company.
func (s *Service) TimeEntryPayCodes(ctx context.Context, actor *access.Principal, companyID string) (map[string]string, error) {
	out := map[string]string{}
	err := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, payrollReadOptions)
		if err != nil {
			return err
		}
		out, err = timeEntryPayCodeOptions(txApp, tenant.Company.Id)
		return err
	})
	return out, err
}

func timeEntryPayCodeOptions(txApp core.App, companyID string) (map[string]string, error) {
	out := map[string]string{}
	for _, option := range timeEntryWagePayCodeLabels {
		out[option.code] = option.label
	}
	banked, err := txApp.FindFirstRecordByFilter(access.CollectionEmployeePayrollProfiles,
		"company = {:company} && is_active = true && banked_overtime_enabled = true",
		dbx.Params{"company": companyID})
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if banked != nil {
		out[timeEntryPayCodeBankedOvertime] = "Overtime (bank the hours)"
	}
	policies, err := txApp.FindRecordsByFilter(timeOffPoliciesCollection,
		"company = {:company} && is_active = true", "name", 0, 0, dbx.Params{"company": companyID})
	if err != nil {
		return nil, err
	}
	for _, policy := range policies {
		code := policy.GetString("code")
		if _, exists := out[code]; !exists {
			out[code] = policy.GetString("name")
		}
	}
	return out, nil
}

func normalizeTimeEntryPayCode(txApp core.App, companyID, contactRecordID, raw string) (string, error) {
	code := strings.ToLower(strings.TrimSpace(raw))
	if code == "" {
		code = timeEntryPayCodeRegular
	}
	options, err := timeEntryPayCodeOptions(txApp, companyID)
	if err != nil {
		return "", err
	}
	if _, ok := options[code]; !ok {
		return "", fmt.Errorf("%w: unknown pay type", ErrInvalidDocument)
	}
	if code == timeEntryPayCodeBankedOvertime {
		profile, err := txApp.FindFirstRecordByFilter(access.CollectionEmployeePayrollProfiles,
			"company = {:company} && contact = {:contact}",
			dbx.Params{"company": companyID, "contact": contactRecordID})
		if errors.Is(err, sql.ErrNoRows) {
			return "", fmt.Errorf("%w: banked overtime is not enabled for this employee", ErrInvalidDocument)
		}
		if err != nil {
			return "", err
		}
		if profile == nil || !profile.GetBool("banked_overtime_enabled") || profile.GetString("banked_overtime_agreement_date") == "" {
			return "", fmt.Errorf("%w: banked overtime is not enabled for this employee", ErrInvalidDocument)
		}
	}
	if !isTimeEntryWageCode(code) {
		policy, err := txApp.FindFirstRecordByFilter(timeOffPoliciesCollection,
			"company = {:company} && code = {:code} && is_active = true",
			dbx.Params{"company": companyID, "code": code})
		if errors.Is(err, sql.ErrNoRows) {
			return "", fmt.Errorf("%w: unknown pay type", ErrInvalidDocument)
		}
		if err != nil {
			return "", err
		}
		profile, err := txApp.FindFirstRecordByFilter(access.CollectionEmployeePayrollProfiles,
			"company = {:company} && contact = {:contact}",
			dbx.Params{"company": companyID, "contact": contactRecordID})
		if err == nil && profile != nil {
			if err := ensureTimeOffPolicyAssigned(txApp, companyID, profile, policy); err != nil {
				return "", err
			}
		} else if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return "", err
		}
	}
	return code, nil
}

func isTimeEntryWageCode(code string) bool {
	if code == timeEntryPayCodeBankedOvertime {
		return true
	}
	for _, option := range timeEntryWagePayCodeLabels {
		if option.code == code {
			return true
		}
	}
	return false
}

func validTimeEntryStatus(status string) bool {
	return status == "pending" || status == "approved" || status == "rejected"
}

func parseTimeEntryHours(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		raw = "0"
	}
	hours, err := strconv.ParseFloat(raw, 64)
	if err != nil || math.IsNaN(hours) || math.IsInf(hours, 0) || hours < 0 || hours > 24 {
		return "", fmt.Errorf("%w: hours must be between 0 and 24", ErrInvalidDocument)
	}
	return strconv.FormatFloat(hours, 'f', 2, 64), nil
}

func timeEntryResult(txApp core.App, companyID string, rec *core.Record) (TimeEntryResult, error) {
	payRunID, err := optionalRecordPublicIDChecked(txApp, CollectionPayRuns, companyID, rec.GetString("pay_run"))
	if err != nil {
		return TimeEntryResult{}, err
	}
	invoiceID, err := optionalRecordPublicIDChecked(txApp, access.CollectionInvoices, companyID, rec.GetString("invoice"))
	if err != nil {
		return TimeEntryResult{}, err
	}
	requestID, err := optionalRecordPublicIDChecked(txApp, CollectionTimeOffRequests, companyID, rec.GetString("time_off_request"))
	if err != nil {
		return TimeEntryResult{}, err
	}
	contactPublicIDRecord, err := optionalRecordPublicIDChecked(txApp, access.CollectionContacts, companyID, rec.GetString("contact"))
	if err != nil {
		return TimeEntryResult{}, err
	}
	contactPublicID := int64(0)
	if contactPublicIDRecord != nil {
		contactPublicID = *contactPublicIDRecord
	}
	customerID, err := optionalRecordPublicIDChecked(txApp, access.CollectionContacts, companyID, rec.GetString("customer"))
	if err != nil {
		return TimeEntryResult{}, err
	}
	itemID, err := optionalRecordPublicIDChecked(txApp, access.CollectionItems, companyID, rec.GetString("item"))
	if err != nil {
		return TimeEntryResult{}, err
	}
	classID, err := optionalRecordPublicIDChecked(txApp, access.CollectionClassifications, companyID, rec.GetString("class"))
	if err != nil {
		return TimeEntryResult{}, err
	}
	locationID, err := optionalRecordPublicIDChecked(txApp, access.CollectionLocations, companyID, rec.GetString("location"))
	if err != nil {
		return TimeEntryResult{}, err
	}
	var rate *int64
	if raw := strings.TrimSpace(rec.GetString("billable_rate_cents")); raw != "" {
		value, err := strconv.ParseInt(raw, 10, 64)
		if err != nil {
			return TimeEntryResult{}, err
		}
		rate = &value
	}
	return TimeEntryResult{
		ID:                rec.GetInt64("public_id"),
		ContactID:         contactPublicID,
		DateWorked:        rec.GetString("date_worked"),
		Hours:             rec.GetString("hours"),
		PayCode:           rec.GetString("pay_code"),
		PayCodeLabel:      timeEntryPayCodeLabel(txApp, companyID, rec.GetString("pay_code")),
		Description:       rec.GetString("description"),
		Billable:          rec.GetBool("billable"),
		CustomerID:        customerID,
		ItemID:            itemID,
		BillableRateCents: rate,
		ClassID:           classID,
		LocationID:        locationID,
		Status:            rec.GetString("status"),
		PayRunID:          payRunID,
		InvoiceID:         invoiceID,
		TimeOffRequestID:  requestID,
	}, nil
}

func timeEntryPayCodeLabel(txApp core.App, companyID, code string) string {
	for _, option := range timeEntryWagePayCodeLabels {
		if option.code == code {
			return option.label
		}
	}
	if code == timeEntryPayCodeBankedOvertime {
		return "Overtime (bank the hours)"
	}
	policy, err := txApp.FindFirstRecordByFilter(timeOffPoliciesCollection,
		"company = {:company} && code = {:code}", dbx.Params{"company": companyID, "code": code})
	if err == nil && policy != nil {
		return policy.GetString("name")
	}
	return strings.ReplaceAll(code, "_", " ")
}

func optionalRecordPublicIDChecked(txApp core.App, collection, companyID, recordID string) (*int64, error) {
	recordID = strings.TrimSpace(recordID)
	if recordID == "" {
		return nil, nil
	}
	rec, err := txApp.FindRecordById(collection, recordID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	if rec.GetString("company") != companyID {
		return nil, fmt.Errorf("%w: referenced %s is from another company", ErrDocumentConflict, collection)
	}
	value := rec.GetInt64("public_id")
	return &value, nil
}

func relationID(rec *core.Record) any {
	if rec == nil {
		return ""
	}
	return rec.Id
}

func timeEntryAuditSnapshot(txApp core.App, companyID string, rec *core.Record, isNew bool) map[string]any {
	if isNew {
		return map[string]any{}
	}
	hours, _ := strconv.ParseFloat(rec.GetString("hours"), 64)
	var customerID, itemID, rate, classID, locationID any
	if id, err := optionalRecordPublicIDChecked(txApp, access.CollectionContacts, companyID, rec.GetString("customer")); err == nil && id != nil {
		customerID = *id
	}
	if id, err := optionalRecordPublicIDChecked(txApp, access.CollectionItems, companyID, rec.GetString("item")); err == nil && id != nil {
		itemID = *id
	}
	if raw := strings.TrimSpace(rec.GetString("billable_rate_cents")); raw != "" {
		if value, err := strconv.ParseInt(raw, 10, 64); err == nil {
			rate = value
		}
	}
	if id, err := optionalRecordPublicIDChecked(txApp, access.CollectionClassifications, companyID, rec.GetString("class")); err == nil && id != nil {
		classID = *id
	}
	if id, err := optionalRecordPublicIDChecked(txApp, access.CollectionLocations, companyID, rec.GetString("location")); err == nil && id != nil {
		locationID = *id
	}
	return map[string]any{
		"id":                  rec.GetInt64("public_id"),
		"contact_id":          optionalPublicIDValue(txApp, access.CollectionContacts, companyID, rec.GetString("contact")),
		"date_worked":         rec.GetString("date_worked"),
		"hours":               hours,
		"pay_code":            rec.GetString("pay_code"),
		"description":         nullableString(rec.GetString("description")),
		"billable":            rec.GetBool("billable"),
		"customer_id":         customerID,
		"item_id":             itemID,
		"billable_rate_cents": rate,
		"class_id":            classID,
		"location_id":         locationID,
		"status":              rec.GetString("status"),
		"pay_run_id":          optionalPublicIDValue(txApp, CollectionPayRuns, companyID, rec.GetString("pay_run")),
		"invoice_id":          optionalPublicIDValue(txApp, access.CollectionInvoices, companyID, rec.GetString("invoice")),
		"time_off_request_id": optionalPublicIDValue(txApp, CollectionTimeOffRequests, companyID, rec.GetString("time_off_request")),
	}
}

func timeEntryAuditChanges(before, after map[string]any) map[string]any {
	changes := map[string]any{}
	for key, newValue := range after {
		if key == "id" {
			continue
		}
		oldValue := before[key]
		if fmt.Sprint(oldValue) == fmt.Sprint(newValue) && fmt.Sprintf("%T", oldValue) == fmt.Sprintf("%T", newValue) {
			continue
		}
		changes[key] = map[string]any{"from": oldValue, "to": newValue}
	}
	return changes
}

func nullableString(value string) any {
	if value == "" {
		return nil
	}
	return value
}

func optionalPublicIDValue(txApp core.App, collection, companyID, recordID string) any {
	id, err := optionalRecordPublicIDChecked(txApp, collection, companyID, recordID)
	if err != nil || id == nil {
		return nil
	}
	return *id
}

func ensureTimeOffPolicyAssigned(txApp core.App, companyID string, profile, policy *core.Record) error {
	if profile == nil || policy == nil {
		return nil
	}
	existing, err := txApp.FindFirstRecordByFilter(employeeTimeOffPoliciesCollection,
		"company = {:company} && profile = {:profile} && policy = {:policy}",
		dbx.Params{"company": companyID, "profile": profile.Id, "policy": policy.Id})
	if err == nil && existing != nil {
		return nil
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	col, err := txApp.FindCollectionByNameOrId(employeeTimeOffPoliciesCollection)
	if err != nil {
		return err
	}
	rec := core.NewRecord(col)
	rec.Set("company", companyID)
	rec.Set("profile", profile.Id)
	rec.Set("policy", policy.Id)
	rec.Set("opening_balance_hundredths", 0)
	rec.Set("is_active", true)
	return txApp.Save(rec)
}

// TimeOffPolicyInput creates or replaces a company time-off policy. RateHours
// is the Laravel rate_hours value; RateBp is the Laravel rate_bp value. The
// port stores both shapes in the existing rate_hundredths column, exactly as
// the accrual engine already reads them.
type TimeOffPolicyInput struct {
	ID                 int64   `json:"id"`
	Name               string  `json:"name"`
	Code               string  `json:"code"`
	Category           string  `json:"category"`
	Unit               string  `json:"unit"`
	AccrualMethod      string  `json:"accrual_method"`
	RateHours          string  `json:"rate_hours"`
	RateBp             int64   `json:"rate_bp"`
	AnnualCapHours     *string `json:"annual_cap_hours"`
	AnnualCapCents     *int64  `json:"annual_cap_cents"`
	CarryoverMaxHours  *string `json:"carryover_max_hours"`
	CarryoverMaxCents  *int64  `json:"carryover_max_cents"`
	Paid               bool    `json:"paid"`
	ExpenseAccountID   int64   `json:"expense_account_id"`
	LiabilityAccountID int64   `json:"liability_account_id"`
	IsDefault          bool    `json:"is_default"`
	IsActive           bool    `json:"is_active"`
}

// TimeOffPolicyResult is the stored policy with both Laravel rate shapes.
type TimeOffPolicyResult struct {
	ID                int64   `json:"id"`
	RecordID          string  `json:"record_id"`
	Name              string  `json:"name"`
	Code              string  `json:"code"`
	Category          string  `json:"category"`
	Unit              string  `json:"unit"`
	AccrualMethod     string  `json:"accrual_method"`
	RateHours         string  `json:"rate_hours"`
	RateBp            int64   `json:"rate_bp"`
	AnnualCapHours    *string `json:"annual_cap_hours"`
	AnnualCapCents    *int64  `json:"annual_cap_cents"`
	CarryoverMaxHours *string `json:"carryover_max_hours"`
	CarryoverMaxCents *int64  `json:"carryover_max_cents"`
	Paid              bool    `json:"paid"`
	IsDefault         bool    `json:"is_default"`
	IsActive          bool    `json:"is_active"`
}

// SaveTimeOffPolicy creates or updates a time-off policy.
func (s *Service) SaveTimeOffPolicy(ctx context.Context, actor *access.Principal, companyID string, input TimeOffPolicyInput) (TimeOffPolicyResult, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return TimeOffPolicyResult{}, access.ErrInvalidActor
	}
	name := strings.TrimSpace(input.Name)
	if name == "" || utf8.RuneCountInString(name) > 255 {
		return TimeOffPolicyResult{}, fmt.Errorf("%w: invalid policy name", ErrInvalidDocument)
	}
	if input.Category != "vacation" && input.Category != "sick" && input.Category != "personal" &&
		input.Category != "bereavement" && input.Category != "other" && input.Category != "unpaid" {
		return TimeOffPolicyResult{}, fmt.Errorf("%w: invalid policy category", ErrInvalidDocument)
	}
	if input.Unit != "hours" && input.Unit != "dollars" {
		return TimeOffPolicyResult{}, fmt.Errorf("%w: invalid policy unit", ErrInvalidDocument)
	}
	switch input.AccrualMethod {
	case "manual", "beginning_of_year", "anniversary", "per_pay_period", "per_hour_worked":
	default:
		return TimeOffPolicyResult{}, fmt.Errorf("%w: invalid accrual method", ErrInvalidDocument)
	}
	rateHours, err := parseNonNegativeDecimal(input.RateHours)
	if err != nil {
		return TimeOffPolicyResult{}, fmt.Errorf("%w: invalid rate", ErrInvalidDocument)
	}
	if input.RateBp < 0 || input.RateBp > MaxSafeCents {
		return TimeOffPolicyResult{}, fmt.Errorf("%w: invalid rate", ErrInvalidDocument)
	}
	code := strings.TrimSpace(input.Code)
	if code == "" {
		code = timeOffPolicySlug(name)
		if code == "" {
			code = "policy"
		}
	}
	if len(code) > 40 || !timeOffPolicyCodePattern.MatchString(code) {
		return TimeOffPolicyResult{}, fmt.Errorf("%w: invalid policy code", ErrInvalidDocument)
	}
	if reservedTimeOffPolicyCodes[code] && code != "sick" && code != "vacation_pay" {
		return TimeOffPolicyResult{}, fmt.Errorf("%w: the code %q is reserved by the payroll engine", ErrInvalidDocument, code)
	}

	rateHundredths := int64(math.Round(rateHours * 100))
	if input.Unit == "dollars" || input.AccrualMethod == "per_hour_worked" {
		rateHundredths = input.RateBp
	}
	var capHours, capCents, carryHours, carryCents string
	if input.Unit == "dollars" {
		if input.AnnualCapCents != nil {
			capCents = strconv.FormatInt(*input.AnnualCapCents, 10)
		}
		if input.CarryoverMaxCents != nil {
			carryCents = strconv.FormatInt(*input.CarryoverMaxCents, 10)
		}
	} else {
		if input.AnnualCapHours != nil {
			value, err := parseNonNegativeDecimal(*input.AnnualCapHours)
			if err != nil {
				return TimeOffPolicyResult{}, fmt.Errorf("%w: invalid annual cap", ErrInvalidDocument)
			}
			capHours = strconv.FormatInt(int64(math.Round(value*100)), 10)
		}
		if input.CarryoverMaxHours != nil {
			value, err := parseNonNegativeDecimal(*input.CarryoverMaxHours)
			if err != nil {
				return TimeOffPolicyResult{}, fmt.Errorf("%w: invalid carryover", ErrInvalidDocument)
			}
			carryHours = strconv.FormatInt(int64(math.Round(value*100)), 10)
		}
	}

	var out TimeOffPolicyResult
	txErr := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, payrollAuthOptions)
		if err != nil {
			return err
		}
		var expense, liability *core.Record
		if input.ExpenseAccountID > 0 {
			expense, err = payrollAccountInTx(txApp, tenant.Company.Id, input.ExpenseAccountID, "6200")
			if err != nil {
				return err
			}
		}
		if input.LiabilityAccountID > 0 {
			liability, err = payrollAccountInTx(txApp, tenant.Company.Id, input.LiabilityAccountID, "2430")
			if err != nil {
				return err
			}
		}
		var rec *core.Record
		if input.ID > 0 {
			rec, err = findCompanyRecordByPublicID(txApp, timeOffPoliciesCollection, tenant.Company.Id, input.ID)
			if err != nil {
				return err
			}
		} else {
			col, err := txApp.FindCollectionByNameOrId(timeOffPoliciesCollection)
			if err != nil {
				return err
			}
			publicID, err := NextSequence(txApp, "time_off_policies.public_id")
			if err != nil {
				return err
			}
			rec = core.NewRecord(col)
			rec.Set("public_id", publicID)
			rec.Set("company", tenant.Company.Id)
		}
		if duplicate, err := txApp.FindFirstRecordByFilter(timeOffPoliciesCollection,
			"company = {:company} && code = {:code} && id != {:id}",
			dbx.Params{"company": tenant.Company.Id, "code": code, "id": rec.Id}); err == nil && duplicate != nil {
			return fmt.Errorf("%w: code %q already exists", ErrDocumentConflict, code)
		} else if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		rec.Set("name", name)
		rec.Set("code", code)
		rec.Set("category", input.Category)
		rec.Set("unit", input.Unit)
		rec.Set("accrual_method", input.AccrualMethod)
		rec.Set("rate_hundredths", rateHundredths)
		rec.Set("annual_cap_hundredths", capHours)
		rec.Set("annual_cap_cents", capCents)
		rec.Set("carryover_max_hundredths", carryHours)
		rec.Set("carryover_max_cents", carryCents)
		rec.Set("paid", input.Paid)
		// The screen has no account inputs, so a save without them keeps the
		// accounts the policy already posts to.
		if expense != nil || input.ID == 0 {
			rec.Set("expense_account", relationID(expense))
		}
		if liability != nil || input.ID == 0 {
			rec.Set("liability_account", relationID(liability))
		}
		rec.Set("is_default", input.IsDefault)
		rec.Set("is_active", input.IsActive)
		if err := txApp.Save(rec); err != nil {
			if isUniqueConstraintError(err) {
				return fmt.Errorf("%w: code %q already exists", ErrDocumentConflict, code)
			}
			return err
		}
		out = timeOffPolicyResult(txApp, tenant.Company.Id, rec)
		return nil
	})
	if txErr != nil {
		return TimeOffPolicyResult{}, txErr
	}
	return out, nil
}

// ListTimeOffPolicies returns the company's active and inactive policies.
func (s *Service) ListTimeOffPolicies(ctx context.Context, actor *access.Principal, companyID string) ([]TimeOffPolicyResult, error) {
	var out []TimeOffPolicyResult
	err := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, payrollReadOptions)
		if err != nil {
			return err
		}
		records, err := txApp.FindRecordsByFilter(timeOffPoliciesCollection,
			"company = {:company}", "name", 0, 0, dbx.Params{"company": tenant.Company.Id})
		if err != nil {
			return err
		}
		out = make([]TimeOffPolicyResult, 0, len(records))
		for _, rec := range records {
			out = append(out, timeOffPolicyResult(txApp, tenant.Company.Id, rec))
		}
		return nil
	})
	return out, err
}

func timeOffPolicyResult(txApp core.App, companyID string, rec *core.Record) TimeOffPolicyResult {
	rate := rec.GetInt64("rate_hundredths")
	result := TimeOffPolicyResult{
		ID:            rec.GetInt64("public_id"),
		RecordID:      rec.Id,
		Name:          rec.GetString("name"),
		Code:          rec.GetString("code"),
		Category:      rec.GetString("category"),
		Unit:          rec.GetString("unit"),
		AccrualMethod: rec.GetString("accrual_method"),
		RateHours:     "0.00",
		Paid:          rec.GetBool("paid"),
		IsDefault:     rec.GetBool("is_default"),
		IsActive:      rec.GetBool("is_active"),
	}
	if result.Unit == "dollars" || result.AccrualMethod == "per_hour_worked" {
		result.RateBp = rate
	} else {
		result.RateHours = strconv.FormatFloat(float64(rate)/100, 'f', 2, 64)
	}
	if result.Unit == "dollars" {
		if raw := rec.GetString("annual_cap_cents"); raw != "" {
			value, _ := strconv.ParseInt(raw, 10, 64)
			result.AnnualCapCents = &value
		}
		if raw := rec.GetString("carryover_max_cents"); raw != "" {
			value, _ := strconv.ParseInt(raw, 10, 64)
			result.CarryoverMaxCents = &value
		}
	} else {
		if raw := rec.GetString("annual_cap_hundredths"); raw != "" {
			value, _ := strconv.ParseInt(raw, 10, 64)
			formatted := strconv.FormatFloat(float64(value)/100, 'f', 2, 64)
			result.AnnualCapHours = &formatted
		}
		if raw := rec.GetString("carryover_max_hundredths"); raw != "" {
			value, _ := strconv.ParseInt(raw, 10, 64)
			formatted := strconv.FormatFloat(float64(value)/100, 'f', 2, 64)
			result.CarryoverMaxHours = &formatted
		}
	}
	_ = companyID
	return result
}

func timeOffPolicySlug(name string) string {
	var b strings.Builder
	lastUnderscore := false
	for _, r := range strings.ToLower(name) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			lastUnderscore = false
		} else if !lastUnderscore && b.Len() > 0 {
			b.WriteByte('_')
			lastUnderscore = true
		}
	}
	return strings.Trim(b.String(), "_")
}

func parseNonNegativeDecimal(raw string) (float64, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0, nil
	}
	value, err := strconv.ParseFloat(raw, 64)
	if err != nil || math.IsNaN(value) || math.IsInf(value, 0) || value < 0 {
		return 0, ErrInvalidDocument
	}
	return value, nil
}
