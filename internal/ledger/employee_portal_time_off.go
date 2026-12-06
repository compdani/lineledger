package ledger

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"

	"github.com/compdani/lineledger/internal/access"
)

// EmployeeTimeOffPolicy is one time-off type on the portal form with the
// employee's running balance.
type EmployeeTimeOffPolicy struct {
	ID           int64   `json:"id"`
	Name         string  `json:"name"`
	Code         string  `json:"code"`
	Unit         string  `json:"unit"`
	IsDefault    bool    `json:"is_default"`
	Balance      float64 `json:"balance"`
	BalanceCents int64   `json:"balance_cents"`
	BalanceHours float64 `json:"balance_hours"`
}

// EmployeeTeamAbsence is an approved absence shown on the team calendar. It
// carries only the employee's display name, the policy name and the dates.
type EmployeeTeamAbsence struct {
	ID           int64  `json:"id"`
	EmployeeName string `json:"employee_name"`
	PolicyName   string `json:"policy_name"`
	StartDate    string `json:"start_date"`
	EndDate      string `json:"end_date"`
}

// EmployeeTimeOffPage is the employee's own balances, requests, projections and
// the approved-absence team calendar.
type EmployeeTimeOffPage struct {
	Policies             []EmployeeTimeOffPolicy                  `json:"policies"`
	Requests             []TimeOffRequestResult                   `json:"requests"`
	Projections          map[int64]TimeOffBalanceProjectionResult `json:"projections"`
	TeamCalendar         bool                                     `json:"team_calendar"`
	TeamAbsences         []EmployeeTeamAbsence                    `json:"team_absences"`
	Today                string                                   `json:"today"`
	Month                string                                   `json:"month"`
	SuggestedHoursPerDay string                                   `json:"suggested_hours_per_day"`
}

// OwnTimeOffInput is the portal submission payload. The contact and status are
// forced by the service, never taken from the caller.
type OwnTimeOffInput struct {
	TimeOffPolicyID int64  `json:"time_off_policy_id"`
	StartDate       string `json:"start_date"`
	EndDate         string `json:"end_date"`
	HoursPerDay     string `json:"hours_per_day"`
	Note            string `json:"note"`
}

// EmployeeTimeOffPage returns the employee's own time-off view. The team
// calendar appears only when the company enabled it and lists approved
// absences for the visible month.
func (s *Service) EmployeeTimeOffPage(ctx context.Context, actor *access.Principal, companyID, from, to string) (EmployeeTimeOffPage, error) {
	var out EmployeeTimeOffPage
	err := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, contact, profile, err := s.authorizeEmployeePortal(txApp, actor, companyID)
		if err != nil {
			return err
		}
		policies, err := employeeAvailablePolicies(txApp, tenant.Company.Id, profile)
		if err != nil {
			return err
		}
		balanceByCode := map[string]*core.Record{}
		balances, err := txApp.FindRecordsByFilter(
			"employee_accrual_balances",
			"company = {:company} && profile = {:profile}",
			"", 0, 0,
			dbx.Params{"company": tenant.Company.Id, "profile": profile.Id},
		)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		for _, balance := range balances {
			balanceByCode[balance.GetString("code")] = balance
		}
		out.Policies = make([]EmployeeTimeOffPolicy, 0, len(policies))
		out.Projections = map[int64]TimeOffBalanceProjectionResult{}
		for _, policy := range policies {
			item := EmployeeTimeOffPolicy{
				ID:        policy.GetInt64("public_id"),
				Name:      policy.GetString("name"),
				Code:      policy.GetString("code"),
				Unit:      policy.GetString("unit"),
				IsDefault: policy.GetBool("is_default"),
			}
			if balance := balanceByCode[item.Code]; balance != nil {
				item.BalanceHours = float64(balance.GetInt64("balance_hundredths")) / 100
				item.BalanceCents = balance.GetInt64("balance_cents")
				item.Balance = item.BalanceHours
				if item.Unit == "dollars" {
					item.Balance = float64(item.BalanceCents) / 100
				}
			}
			out.Policies = append(out.Policies, item)
			projection, err := employeeTimeOffProjection(txApp, tenant.Company.Id, contact, policy)
			if err != nil {
				return err
			}
			out.Projections[item.ID] = projection
		}

		requests, err := txApp.FindRecordsByFilter(
			CollectionTimeOffRequests,
			"company = {:company} && contact = {:contact}",
			"-start_date,-public_id", 50, 0,
			dbx.Params{"company": tenant.Company.Id, "contact": contact.Id},
		)
		if err != nil {
			return err
		}
		out.Requests = make([]TimeOffRequestResult, 0, len(requests))
		for _, request := range requests {
			result, err := timeOffRequestResult(txApp, tenant.Company.Id, request)
			if err != nil {
				return err
			}
			out.Requests = append(out.Requests, result)
		}

		out.SuggestedHoursPerDay = "8"
		hours, _ := strconv.ParseFloat(profile.GetString("default_hours_per_period"), 64)
		if scheduleID := profile.GetString("payroll_schedule"); scheduleID != "" && hours > 0 {
			schedule, err := txApp.FindFirstRecordByFilter(CollectionPayrollSchedules,
				"company = {:company} && id = {:id}", dbx.Params{"company": tenant.Company.Id, "id": scheduleID})
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			if schedule != nil && schedule.GetInt("periods_per_year") > 0 {
				perDay := hours * float64(schedule.GetInt("periods_per_year")) / 260
				out.SuggestedHoursPerDay = strconv.FormatFloat(min(24, max(1, math.Round(perDay*100)/100)), 'f', -1, 64)
			}
		}
		out.TeamCalendar = tenant.Company.GetBool("portal_team_calendar")
		out.Today = string(CompanyToday(tenant.Company))
		out.Month = out.Today[:7]
		if out.TeamCalendar {
			start, end := strings.TrimSpace(from), strings.TrimSpace(to)
			if start == "" || end == "" {
				start, end = monthRange(out.Today)
			}
			if _, parseErr := ParseDateOnly(start); parseErr != nil {
				return fmt.Errorf("%w: invalid team calendar start", ErrInvalidDate)
			}
			if _, parseErr := ParseDateOnly(end); parseErr != nil {
				return fmt.Errorf("%w: invalid team calendar end", ErrInvalidDate)
			}
			if end < start {
				return fmt.Errorf("%w: team calendar end must be on or after the start", ErrInvalidDate)
			}
			// One calendar page (six weeks), not the whole absence history.
			if first, _ := time.Parse(time.DateOnly, start); first.AddDate(0, 0, 42).Format(time.DateOnly) < end {
				return fmt.Errorf("%w: the team calendar shows one month at a time", ErrInvalidDate)
			}
			approved, err := txApp.FindRecordsByFilter(
				CollectionTimeOffRequests,
				"company = {:company} && status = 'approved' && start_date <= {:end} && end_date >= {:start}",
				"start_date,id", 0, 0,
				dbx.Params{"company": tenant.Company.Id, "start": start, "end": end},
			)
			if err != nil {
				return err
			}
			out.TeamAbsences = make([]EmployeeTeamAbsence, 0, len(approved))
			for _, request := range approved {
				employee, _ := txApp.FindRecordById(access.CollectionContacts, request.GetString("contact"))
				policy, _ := txApp.FindRecordById(timeOffPoliciesCollection, request.GetString("policy"))
				name := "Team member"
				if employee != nil && strings.TrimSpace(employee.GetString("display_name")) != "" {
					name = employee.GetString("display_name")
				}
				policyName := ""
				if policy != nil {
					policyName = policy.GetString("name")
				}
				out.TeamAbsences = append(out.TeamAbsences, EmployeeTeamAbsence{
					ID:           request.GetInt64("public_id"),
					EmployeeName: name,
					PolicyName:   policyName,
					StartDate:    request.GetString("start_date"),
					EndDate:      request.GetString("end_date"),
				})
			}
		}
		return nil
	})
	return out, err
}

func monthRange(today string) (string, string) {
	parsed, err := time.Parse(time.DateOnly, today)
	if err != nil {
		return today, today
	}
	start := time.Date(parsed.Year(), parsed.Month(), 1, 0, 0, 0, 0, time.UTC)
	end := start.AddDate(0, 1, -1)
	return start.Format(time.DateOnly), end.Format(time.DateOnly)
}

// SubmitOwnTimeOffRequest creates a Pending request for the signed-in employee
// only, materializes a company-default assignment, and queues the designated
// approver notice through the durable outbox in the same transaction.
func (s *Service) SubmitOwnTimeOffRequest(ctx context.Context, actor *access.Principal, companyID string, input OwnTimeOffInput) (TimeOffRequestResult, error) {
	var out TimeOffRequestResult
	txErr := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, contact, profile, err := s.authorizeEmployeePortal(txApp, actor, companyID)
		if err != nil {
			return err
		}
		policy, err := findCompanyRecordByPublicID(txApp, timeOffPoliciesCollection, tenant.Company.Id, input.TimeOffPolicyID)
		if err != nil {
			return err
		}
		available, err := employeeAvailablePolicies(txApp, tenant.Company.Id, profile)
		if err != nil {
			return err
		}
		allowed := false
		for _, candidate := range available {
			if candidate.Id == policy.Id {
				allowed = true
				break
			}
		}
		if !allowed || !policy.GetBool("is_active") {
			return fmt.Errorf("%w: pick one of your available time-off types", ErrInvalidDocument)
		}
		if err := ensureTimeOffPolicyAssigned(txApp, tenant.Company.Id, profile, policy); err != nil {
			return err
		}

		start, err := ParseDateOnly(strings.TrimSpace(input.StartDate))
		if err != nil {
			return fmt.Errorf("%w: invalid start_date", ErrInvalidDocument)
		}
		end, err := ParseDateOnly(strings.TrimSpace(input.EndDate))
		if err != nil {
			return fmt.Errorf("%w: invalid end_date", ErrInvalidDocument)
		}
		hours, err := parsePortalHoursPerDay(input.HoursPerDay)
		if err != nil {
			return err
		}
		days, err := businessDays(string(start), string(end))
		if err != nil {
			return err
		}
		if len(days) == 0 {
			return fmt.Errorf("%w: the selected range has no working days (Mon–Fri)", ErrInvalidDocument)
		}
		if utf8.RuneCountInString(input.Note) > 1000 {
			return fmt.Errorf("%w: note must be at most 1000 characters", ErrInvalidDocument)
		}

		col, err := txApp.FindCollectionByNameOrId(CollectionTimeOffRequests)
		if err != nil {
			return err
		}
		publicID, err := NextSequence(txApp, "time_off_requests.public_id")
		if err != nil {
			return err
		}
		request := core.NewRecord(col)
		request.Set("public_id", publicID)
		request.Set("company", tenant.Company.Id)
		request.Set("contact", contact.Id)
		request.Set("policy", policy.Id)
		request.Set("start_date", string(start))
		request.Set("end_date", string(end))
		request.Set("hours_per_day", hours)
		request.Set("total_hours", strconv.FormatFloat(float64(len(days))*mustParseDecimal(hours), 'f', 2, 64))
		request.Set("employee_note", strings.TrimSpace(input.Note))
		request.Set("status", timeOffRequestStatusPending)
		if err := txApp.Save(request); err != nil {
			return err
		}
		if err := writeDocumentAuditRow(txApp, tenant, time.Now().UTC(), auditActionTimeOffRequestSubmitted, auditResourceTimeOffRequest, request.Id, map[string]any{
			"attributes": timeOffRequestAuditSnapshot(txApp, tenant.Company.Id, request),
			"actor": map[string]any{
				"contact_id": int64(contact.GetFloat("public_id")),
				"name":       contact.GetString("display_name"),
			},
		}); err != nil {
			return err
		}
		if err := enqueueTimeOffSubmitted(txApp, tenant, request, profile); err != nil {
			return err
		}
		out, err = timeOffRequestResult(txApp, tenant.Company.Id, request)
		return err
	})
	if txErr != nil {
		return TimeOffRequestResult{}, txErr
	}
	return out, nil
}

// CancelOwnTimeOffRequest withdraws the signed-in employee's own request while
// it is still Pending or ManagerApproved.
func (s *Service) CancelOwnTimeOffRequest(ctx context.Context, actor *access.Principal, companyID string, requestPublicID int64) (TimeOffRequestResult, error) {
	var out TimeOffRequestResult
	txErr := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, contact, _, err := s.authorizeEmployeePortal(txApp, actor, companyID)
		if err != nil {
			return err
		}
		request, err := findCompanyRecordByPublicID(txApp, CollectionTimeOffRequests, tenant.Company.Id, requestPublicID)
		if err != nil {
			return err
		}
		if request.GetString("contact") != contact.Id {
			return ErrDocumentNotFound
		}
		status := request.GetString("status")
		if status != timeOffRequestStatusPending && status != timeOffRequestStatusManagerApproved {
			return fmt.Errorf("%w: this request can no longer be withdrawn", ErrDocumentConflict)
		}
		request.Set("status", timeOffRequestStatusCancelled)
		if err := txApp.Save(request); err != nil {
			return err
		}
		if err := writeDocumentAuditRow(txApp, tenant, time.Now().UTC(), auditActionTimeOffRequestCancelled, auditResourceTimeOffRequest, request.Id, map[string]any{
			"attributes": timeOffRequestAuditSnapshot(txApp, tenant.Company.Id, request),
			"actor": map[string]any{
				"contact_id": int64(contact.GetFloat("public_id")),
				"name":       contact.GetString("display_name"),
			},
		}); err != nil {
			return err
		}
		out, err = timeOffRequestResult(txApp, tenant.Company.Id, request)
		return err
	})
	if txErr != nil {
		return TimeOffRequestResult{}, txErr
	}
	return out, nil
}

func parsePortalHoursPerDay(raw string) (string, error) {
	value, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
	if err != nil || math.IsNaN(value) || math.IsInf(value, 0) || value < 0.25 || value > 24 {
		return "", fmt.Errorf("%w: hours per day must be between 0.25 and 24", ErrInvalidDocument)
	}
	return strconv.FormatFloat(value, 'f', 2, 64), nil
}

func employeeTimeOffProjection(txApp core.App, companyID string, contact, policy *core.Record) (TimeOffBalanceProjectionResult, error) {
	profile, err := txApp.FindFirstRecordByFilter(
		access.CollectionEmployeePayrollProfiles,
		"company = {:company} && contact = {:contact}",
		dbx.Params{"company": companyID, "contact": contact.Id},
	)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return TimeOffBalanceProjectionResult{}, err
	}
	var current int64
	if profile != nil {
		balance, err := txApp.FindFirstRecordByFilter("employee_accrual_balances",
			"company = {:company} && profile = {:profile} && code = {:code}",
			dbx.Params{"company": companyID, "profile": profile.Id, "code": policy.GetString("code")})
		if err == nil && balance != nil {
			current = balance.GetInt64("balance_hundredths")
		} else if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return TimeOffBalanceProjectionResult{}, err
		}
	}
	var pending int64
	open, err := txApp.FindRecordsByFilter(CollectionTimeOffRequests,
		"company = {:company} && contact = {:contact} && policy = {:policy} && (status = 'pending' || status = 'manager_approved')",
		"", 0, 0,
		dbx.Params{"company": companyID, "contact": contact.Id, "policy": policy.Id})
	if err != nil {
		return TimeOffBalanceProjectionResult{}, err
	}
	for _, request := range open {
		pending += hundredthsFromDecimal(request.GetString("total_hours"))
	}
	approved, err := txApp.FindRecordsByFilter(CollectionTimeOffRequests,
		"company = {:company} && contact = {:contact} && policy = {:policy} && status = 'approved'",
		"", 0, 0,
		dbx.Params{"company": companyID, "contact": contact.Id, "policy": policy.Id})
	if err != nil {
		return TimeOffBalanceProjectionResult{}, err
	}
	for _, request := range approved {
		entries, err := txApp.FindRecordsByFilter(CollectionTimeEntries,
			"company = {:company} && time_off_request = {:request}",
			"", 0, 0, dbx.Params{"company": companyID, "request": request.Id})
		if err != nil {
			return TimeOffBalanceProjectionResult{}, err
		}
		for _, entry := range entries {
			unconsumed := entry.GetString("pay_run") == ""
			if !unconsumed {
				run, err := txApp.FindRecordById(CollectionPayRuns, entry.GetString("pay_run"))
				if err != nil && !errors.Is(err, sql.ErrNoRows) {
					return TimeOffBalanceProjectionResult{}, err
				}
				if run != nil {
					status := run.GetString("status")
					unconsumed = status == "draft" || status == "calculated"
				}
			}
			if unconsumed {
				pending += hundredthsFromDecimal(entry.GetString("hours"))
			}
		}
	}
	return TimeOffBalanceProjectionResult{
		Current:   float64(current) / 100,
		Pending:   float64(pending) / 100,
		Projected: math.Round(float64(current-pending)) / 100,
	}, nil
}
