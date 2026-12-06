package ledger

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/types"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/jobs"
)

const (
	// TimeOffAwaitingOutboxKind notifies payroll users that step one accepted
	// an absence and step two is theirs. TimeOffDecidedOutboxKind notifies the
	// employee of the final decision.
	TimeOffAwaitingOutboxKind  = "payroll.time_off_awaiting_confirmation"
	TimeOffDecidedOutboxKind   = "payroll.time_off_decided"
	TimeOffSubmittedOutboxKind = "payroll.time_off_submitted"
)

// TimeOffNoticePayload identifies the request a queued notice was built for.
// UserID is set only for the staff-wide awaiting confirmation notice, so each
// recipient is rechecked independently at send time.
type TimeOffNoticePayload struct {
	RequestID string `json:"request_id"`
	UserID    string `json:"user_id,omitempty"`
	Status    string `json:"status,omitempty"`
	// Designated marks the employee's chosen approver, who receives the
	// submission even without the Payroll section (Laravel sends to the
	// designated approver when they are still a company member).
	Designated bool `json:"designated,omitempty"`
}

const (
	auditActionTimeOffRequestSubmitted       = "time_off_request.submitted"
	auditActionTimeOffRequestUpdated         = "time_off_request.updated"
	auditActionTimeOffRequestManagerApproved = "time_off_request.manager_approved"
	auditActionTimeOffRequestApproved        = "time_off_request.approved"
	auditActionTimeOffRequestDenied          = "time_off_request.denied"
	auditActionTimeOffRequestCancelled       = "time_off_request.cancelled"
	auditResourceTimeOffRequest              = "time_off_request"
	timeOffRequestStatusPending              = "pending"
	timeOffRequestStatusManagerApproved      = "manager_approved"
	timeOffRequestStatusApproved             = "approved"
	timeOffRequestStatusDenied               = "denied"
	timeOffRequestStatusCancelled            = "cancelled"
)

var timeOffRequestOpenStatuses = []string{timeOffRequestStatusPending, timeOffRequestStatusManagerApproved, timeOffRequestStatusApproved}

// TimeOffRequestInput records or edits a request on an employee's behalf.
type TimeOffRequestInput struct {
	ID              int64  `json:"id"`
	ContactID       int64  `json:"contact_id"`
	TimeOffPolicyID int64  `json:"time_off_policy_id"`
	StartDate       string `json:"start_date"`
	EndDate         string `json:"end_date"`
	HoursPerDay     string `json:"hours_per_day"`
	Note            string `json:"note"`
}

// enqueueTimeOffAwaitingConfirmation queues one durable mail per payroll user,
// inside the decision transaction, deduped per request and recipient.
func enqueueTimeOffAwaitingConfirmation(txApp core.App, tenant *access.AuthorizedTenant, request *core.Record) error {
	memberships, err := txApp.FindRecordsByFilter(auth.CollectionCompanyMembers,
		"company = {:company} && active = true && revoked_at = ''", "", 0, 0,
		dbx.Params{"company": tenant.Company.Id})
	if err != nil {
		return err
	}
	for _, membership := range memberships {
		if !auth.CanAccessSection(membership, auth.SectionPayroll) {
			continue
		}
		user, err := txApp.FindRecordById(auth.CollectionUsers, membership.GetString("user"))
		if err != nil || !auth.IsStaffEligible(user) {
			continue
		}
		if _, err := jobs.Enqueue(txApp, jobs.Outbox, jobs.Intent{
			CompanyID: tenant.Company.Id,
			Kind:      TimeOffAwaitingOutboxKind,
			// A request approved again after an edit notifies again.
			DedupeKey: "time-off-awaiting:" + request.Id + ":" + request.GetDateTime("manager_decided_at").String() + ":" + user.Id,
			Payload:   TimeOffNoticePayload{RequestID: request.Id, UserID: user.Id},
		}); err != nil {
			return err
		}
	}
	return nil
}

// enqueueTimeOffDecided queues the employee's final-decision mail inside the
// decision transaction.
func enqueueTimeOffDecided(txApp core.App, tenant *access.AuthorizedTenant, request *core.Record) error {
	_, err := jobs.Enqueue(txApp, jobs.Outbox, jobs.Intent{
		CompanyID: tenant.Company.Id,
		Kind:      TimeOffDecidedOutboxKind,
		// An approval and its later cancellation are separate messages.
		DedupeKey: "time-off-decided:" + request.Id + ":" + request.GetString("status"),
		Payload:   TimeOffNoticePayload{RequestID: request.Id, Status: request.GetString("status")},
	})
	return err
}

// enqueueTimeOffSubmitted queues the employee's submission notice to the
// designated approver, or to every active Payroll-section member when none is
// set. It runs inside the submission transaction and dedupes per request and
// recipient; each recipient is rechecked when the outbox delivers.
func enqueueTimeOffSubmitted(txApp core.App, tenant *access.AuthorizedTenant, request, profile *core.Record) error {
	var recipients []*core.Record
	designated := ""
	if profile != nil {
		designated = strings.TrimSpace(profile.GetString("approver"))
	}
	if designated != "" {
		user, err := txApp.FindRecordById(auth.CollectionUsers, designated)
		if err == nil && auth.IsStaffEligible(user) {
			membership, findErr := auth.FindActiveMembership(txApp, tenant.Company.Id, user.Id)
			if findErr == nil && membership != nil {
				recipients = append(recipients, user)
			}
		}
	}
	if len(recipients) == 0 {
		memberships, err := txApp.FindRecordsByFilter(auth.CollectionCompanyMembers,
			"company = {:company} && active = true && revoked_at = ''", "", 0, 0,
			dbx.Params{"company": tenant.Company.Id})
		if err != nil {
			return err
		}
		for _, membership := range memberships {
			if !auth.CanAccessSection(membership, auth.SectionPayroll) {
				continue
			}
			user, err := txApp.FindRecordById(auth.CollectionUsers, membership.GetString("user"))
			if err != nil || !auth.IsStaffEligible(user) {
				continue
			}
			recipients = append(recipients, user)
		}
	}
	for _, user := range recipients {
		if _, err := jobs.Enqueue(txApp, jobs.Outbox, jobs.Intent{
			CompanyID: tenant.Company.Id,
			Kind:      TimeOffSubmittedOutboxKind,
			DedupeKey: "time-off-submitted:" + request.Id + ":" + user.Id,
			Payload: TimeOffNoticePayload{
				RequestID:  request.Id,
				UserID:     user.Id,
				Designated: designated != "" && user.Id == designated,
			},
		}); err != nil {
			return err
		}
	}
	return nil
}

// TimeOffRequestResult is one stored request with display names.
type TimeOffRequestResult struct {
	ID                   int64  `json:"id"`
	ContactID            int64  `json:"contact_id"`
	EmployeeName         string `json:"employee_name"`
	TimeOffPolicyID      int64  `json:"time_off_policy_id"`
	PolicyName           string `json:"policy_name"`
	StartDate            string `json:"start_date"`
	EndDate              string `json:"end_date"`
	HoursPerDay          string `json:"hours_per_day"`
	TotalHours           string `json:"total_hours"`
	EmployeeNote         string `json:"employee_note"`
	Status               string `json:"status"`
	ManagerDecidedByName string `json:"manager_decided_by_name"`
	ManagerDecidedAt     string `json:"manager_decided_at"`
	ManagerNote          string `json:"manager_note"`
	DecidedByName        string `json:"decided_by_name"`
	DecidedAt            string `json:"decided_at"`
	DecisionNote         string `json:"decision_note"`
}

// TimeOffRequestFilter narrows the staff list and the staff calendar.
type TimeOffRequestFilter struct {
	Statuses  []string
	ContactID int64
	PolicyID  int64
	From      string
	To        string
}

// TimeOffBalanceProjectionResult is the posted balance minus in-flight leave.
type TimeOffBalanceProjectionResult struct {
	Current   float64 `json:"current"`
	Pending   float64 `json:"pending"`
	Projected float64 `json:"projected"`
}

// SaveTimeOffRequest creates or updates a request while it is still awaiting
// approval, matching SaveTimeOffRequest.
func (s *Service) SaveTimeOffRequest(ctx context.Context, actor *access.Principal, companyID string, input TimeOffRequestInput) (TimeOffRequestResult, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return TimeOffRequestResult{}, access.ErrInvalidActor
	}
	var out TimeOffRequestResult
	txErr := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, payrollAuthOptions)
		if err != nil {
			return err
		}
		if !tenant.Principal.IsStaff() {
			return access.ErrAudienceForbidden
		}
		policy, err := findCompanyRecordByPublicID(txApp, timeOffPoliciesCollection, tenant.Company.Id, input.TimeOffPolicyID)
		if err != nil {
			return err
		}
		if !policy.GetBool("is_active") {
			return fmt.Errorf("%w: pick an active time-off policy", ErrInvalidDocument)
		}
		employee, err := findCompanyContactByPublicID(txApp, tenant.Company.Id, input.ContactID)
		if err != nil {
			return err
		}
		if !employee.GetBool("is_employee") {
			return fmt.Errorf("%w: pick one of your employees", ErrInvalidDocument)
		}

		var rec *core.Record
		isNew := input.ID == 0
		if isNew {
			col, err := txApp.FindCollectionByNameOrId(CollectionTimeOffRequests)
			if err != nil {
				return err
			}
			publicID, err := NextSequence(txApp, "time_off_requests.public_id")
			if err != nil {
				return err
			}
			rec = core.NewRecord(col)
			rec.Set("public_id", publicID)
			rec.Set("company", tenant.Company.Id)
		} else {
			rec, err = findCompanyRecordByPublicID(txApp, CollectionTimeOffRequests, tenant.Company.Id, input.ID)
			if err != nil {
				return err
			}
			if status := rec.GetString("status"); status != timeOffRequestStatusPending && status != timeOffRequestStatusManagerApproved {
				return fmt.Errorf("%w: only requests still awaiting approval can be edited", ErrInvalidDocument)
			}
		}

		start, err := ParseDateOnly(strings.TrimSpace(input.StartDate))
		if err != nil {
			return fmt.Errorf("%w: invalid start_date", ErrInvalidDocument)
		}
		end, err := ParseDateOnly(strings.TrimSpace(input.EndDate))
		if err != nil {
			return fmt.Errorf("%w: invalid end_date", ErrInvalidDocument)
		}
		hours, err := parseTimeOffHoursPerDay(input.HoursPerDay)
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

		substantiveChanged := !isNew && (rec.GetString("contact") != employee.Id ||
			rec.GetString("policy") != policy.Id ||
			rec.GetString("start_date") != string(start) ||
			rec.GetString("end_date") != string(end) ||
			rec.GetString("hours_per_day") != hours)

		rec.Set("contact", employee.Id)
		rec.Set("policy", policy.Id)
		rec.Set("start_date", string(start))
		rec.Set("end_date", string(end))
		rec.Set("hours_per_day", hours)
		rec.Set("total_hours", strconv.FormatFloat(float64(len(days))*mustParseDecimal(hours), 'f', 2, 64))
		rec.Set("employee_note", input.Note)
		if isNew {
			rec.Set("status", timeOffRequestStatusPending)
		} else if rec.GetString("status") == timeOffRequestStatusManagerApproved && substantiveChanged {
			// Changing the substance invalidates the manager's decision.
			rec.Set("status", timeOffRequestStatusPending)
			rec.Set("manager_decided_by_user", "")
			rec.Set("manager_decided_at", nil)
			rec.Set("manager_note", "")
		}
		if utf8.RuneCountInString(input.Note) > 1000 {
			return fmt.Errorf("%w: note must be at most 1000 characters", ErrInvalidDocument)
		}
		if err := txApp.Save(rec); err != nil {
			return err
		}
		action := auditActionTimeOffRequestUpdated
		if isNew {
			action = auditActionTimeOffRequestSubmitted
		}
		if err := writeDocumentAuditRow(txApp, tenant, time.Now().UTC(), action, auditResourceTimeOffRequest, rec.Id, map[string]any{
			"attributes": timeOffRequestAuditSnapshot(txApp, tenant.Company.Id, rec),
		}); err != nil {
			return err
		}
		out, err = timeOffRequestResult(txApp, tenant.Company.Id, rec)
		return err
	})
	if txErr != nil {
		return TimeOffRequestResult{}, txErr
	}
	return out, nil
}

// DecideTimeOffRequest applies managerApprove/approve/deny/cancel.
func (s *Service) DecideTimeOffRequest(ctx context.Context, actor *access.Principal, companyID string, requestPublicID int64, decision, note string, generateEntries bool) (TimeOffRequestResult, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return TimeOffRequestResult{}, access.ErrInvalidActor
	}
	var out TimeOffRequestResult
	txErr := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, payrollAuthOptions)
		if err != nil {
			return err
		}
		rec, err := findCompanyRecordByPublicID(txApp, CollectionTimeOffRequests, tenant.Company.Id, requestPublicID)
		if err != nil {
			return err
		}
		nowUTC := time.Now().UTC()
		note = strings.TrimSpace(note)
		switch decision {
		case "manager-approve", "manager_approve":
			if status := rec.GetString("status"); status != timeOffRequestStatusPending {
				return fmt.Errorf("%w: this request is now %s", ErrDocumentConflict, status)
			}
			rec.Set("status", timeOffRequestStatusManagerApproved)
			rec.Set("manager_decided_by_user", actorRecordID(tenant))
			rec.Set("manager_decided_at", nowUTC)
			rec.Set("manager_note", note)
			if err := txApp.Save(rec); err != nil {
				return err
			}
			if err := writeDocumentAuditRow(txApp, tenant, nowUTC, auditActionTimeOffRequestManagerApproved, auditResourceTimeOffRequest, rec.Id, map[string]any{
				"attributes": timeOffRequestAuditSnapshot(txApp, tenant.Company.Id, rec),
			}); err != nil {
				return err
			}
			if err := enqueueTimeOffAwaitingConfirmation(txApp, tenant, rec); err != nil {
				return err
			}
		case "approve":
			status := rec.GetString("status")
			if status != timeOffRequestStatusPending && status != timeOffRequestStatusManagerApproved {
				return fmt.Errorf("%w: this request is now %s", ErrDocumentConflict, status)
			}
			if status == timeOffRequestStatusPending {
				rec.Set("manager_decided_by_user", actorRecordID(tenant))
				rec.Set("manager_decided_at", nowUTC)
			}
			rec.Set("status", timeOffRequestStatusApproved)
			rec.Set("decided_by_user", actorRecordID(tenant))
			rec.Set("decided_at", nowUTC)
			rec.Set("decision_note", note)
			generated, skipped := 0, 0
			if generateEntries {
				policy, err := txApp.FindRecordById(timeOffPoliciesCollection, rec.GetString("policy"))
				if err != nil {
					return err
				}
				profile, err := txApp.FindFirstRecordByFilter(access.CollectionEmployeePayrollProfiles,
					"company = {:company} && contact = {:contact}",
					dbx.Params{"company": tenant.Company.Id, "contact": rec.GetString("contact")})
				if err == nil && profile != nil {
					if err := ensureTimeOffPolicyAssigned(txApp, tenant.Company.Id, profile, policy); err != nil {
						return err
					}
				} else if err != nil && !errors.Is(err, sql.ErrNoRows) {
					return err
				}
				generated, skipped, err = generateTimeOffEntries(txApp, tenant.Company.Id, rec, policy)
				if err != nil {
					return err
				}
			}
			if err := txApp.Save(rec); err != nil {
				return err
			}
			if err := writeDocumentAuditRow(txApp, tenant, nowUTC, auditActionTimeOffRequestApproved, auditResourceTimeOffRequest, rec.Id, map[string]any{
				"attributes":                         timeOffRequestAuditSnapshot(txApp, tenant.Company.Id, rec),
				"generated_entries":                  generated,
				"skipped_days_with_existing_entries": skipped,
			}); err != nil {
				return err
			}
			if err := enqueueTimeOffDecided(txApp, tenant, rec); err != nil {
				return err
			}
		case "deny":
			status := rec.GetString("status")
			if status != timeOffRequestStatusPending && status != timeOffRequestStatusManagerApproved {
				return fmt.Errorf("%w: this request is now %s", ErrDocumentConflict, status)
			}
			rec.Set("status", timeOffRequestStatusDenied)
			rec.Set("decided_by_user", actorRecordID(tenant))
			rec.Set("decided_at", nowUTC)
			rec.Set("decision_note", note)
			if err := txApp.Save(rec); err != nil {
				return err
			}
			if err := writeDocumentAuditRow(txApp, tenant, nowUTC, auditActionTimeOffRequestDenied, auditResourceTimeOffRequest, rec.Id, map[string]any{
				"attributes": timeOffRequestAuditSnapshot(txApp, tenant.Company.Id, rec),
			}); err != nil {
				return err
			}
			if err := enqueueTimeOffDecided(txApp, tenant, rec); err != nil {
				return err
			}
		case "cancel":
			status := rec.GetString("status")
			if status != timeOffRequestStatusPending && status != timeOffRequestStatusManagerApproved && status != timeOffRequestStatusApproved {
				return fmt.Errorf("%w: this request is now %s", ErrDocumentConflict, status)
			}
			removed, affectedRuns, err := cancelTimeOffRequestEntries(txApp, tenant, rec)
			if err != nil {
				return err
			}
			rec.Set("status", timeOffRequestStatusCancelled)
			rec.Set("decided_by_user", actorRecordID(tenant))
			rec.Set("decided_at", nowUTC)
			rec.Set("decision_note", note)
			if err := txApp.Save(rec); err != nil {
				return err
			}
			for _, run := range affectedRuns {
				if _, err := s.pullTimeEntriesInTx(txApp, tenant, run); err != nil {
					return err
				}
			}
			if err := writeDocumentAuditRow(txApp, tenant, nowUTC, auditActionTimeOffRequestCancelled, auditResourceTimeOffRequest, rec.Id, map[string]any{
				"attributes":      timeOffRequestAuditSnapshot(txApp, tenant.Company.Id, rec),
				"removed_entries": removed,
			}); err != nil {
				return err
			}
			if err := enqueueTimeOffDecided(txApp, tenant, rec); err != nil {
				return err
			}
		default:
			return fmt.Errorf("%w: unknown time-off decision", ErrInvalidDocument)
		}
		out, err = timeOffRequestResult(txApp, tenant.Company.Id, rec)
		return err
	})
	if txErr != nil {
		return TimeOffRequestResult{}, txErr
	}
	return out, nil
}

// ListTimeOffRequests returns requests matching the filter.
func (s *Service) ListTimeOffRequests(ctx context.Context, actor *access.Principal, companyID string, filter TimeOffRequestFilter) ([]TimeOffRequestResult, error) {
	var out []TimeOffRequestResult
	err := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, payrollReadOptions)
		if err != nil {
			return err
		}
		params := dbx.Params{"company": tenant.Company.Id}
		statuses := filter.Statuses
		if len(statuses) == 0 {
			statuses = timeOffRequestOpenStatuses
		}
		statusConditions := make([]string, 0, len(statuses))
		for i, status := range statuses {
			if !validTimeOffRequestStatus(status) {
				return fmt.Errorf("%w: invalid time-off status", ErrInvalidDocument)
			}
			key := fmt.Sprintf("status%d", i)
			params[key] = status
			statusConditions = append(statusConditions, "status = {:"+key+"}")
		}
		// The status alternatives are OR'd; the company predicate is applied
		// once to the whole group.
		filterExpr := "company = {:company} && (" + strings.Join(statusConditions, " || ") + ")"
		if filter.ContactID > 0 {
			contact, err := findCompanyContactByPublicID(txApp, tenant.Company.Id, filter.ContactID)
			if err != nil {
				return err
			}
			filterExpr += " && contact = {:contact}"
			params["contact"] = contact.Id
		}
		if filter.PolicyID > 0 {
			policy, err := findCompanyRecordByPublicID(txApp, timeOffPoliciesCollection, tenant.Company.Id, filter.PolicyID)
			if err != nil {
				return err
			}
			filterExpr += " && policy = {:policy}"
			params["policy"] = policy.Id
		}
		if from := strings.TrimSpace(filter.From); from != "" {
			date, err := ParseDateOnly(from)
			if err != nil {
				return fmt.Errorf("%w: invalid from date", ErrInvalidDocument)
			}
			filterExpr += " && end_date >= {:from}"
			params["from"] = string(date)
		}
		if to := strings.TrimSpace(filter.To); to != "" {
			date, err := ParseDateOnly(to)
			if err != nil {
				return fmt.Errorf("%w: invalid to date", ErrInvalidDocument)
			}
			filterExpr += " && start_date <= {:to}"
			params["to"] = string(date)
		}
		records, err := txApp.FindRecordsByFilter(CollectionTimeOffRequests, filterExpr, "start_date,-public_id", 0, 0, params)
		if err != nil {
			return err
		}
		out = make([]TimeOffRequestResult, 0, len(records))
		for _, rec := range records {
			result, err := timeOffRequestResult(txApp, tenant.Company.Id, rec)
			if err != nil {
				return err
			}
			out = append(out, result)
		}
		sort.SliceStable(out, func(i, j int) bool {
			left, right := timeOffStatusRank(out[i].Status), timeOffStatusRank(out[j].Status)
			if left != right {
				return left < right
			}
			if out[i].StartDate != out[j].StartDate {
				return out[i].StartDate < out[j].StartDate
			}
			return out[i].ID > out[j].ID
		})
		return nil
	})
	return out, err
}

// TimeOffBalanceProjection computes the current balance minus in-flight hours.
func (s *Service) TimeOffBalanceProjection(ctx context.Context, actor *access.Principal, companyID string, contactPublicID, policyPublicID, excludePublicID int64) (TimeOffBalanceProjectionResult, error) {
	var out TimeOffBalanceProjectionResult
	err := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, payrollReadOptions)
		if err != nil {
			return err
		}
		contact, err := findCompanyContactByPublicID(txApp, tenant.Company.Id, contactPublicID)
		if err != nil {
			return err
		}
		policy, err := findCompanyRecordByPublicID(txApp, timeOffPoliciesCollection, tenant.Company.Id, policyPublicID)
		if err != nil {
			return err
		}
		profile, err := txApp.FindFirstRecordByFilter(access.CollectionEmployeePayrollProfiles,
			"company = {:company} && contact = {:contact}",
			dbx.Params{"company": tenant.Company.Id, "contact": contact.Id})
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		code := policy.GetString("code")
		var current int64
		if profile != nil {
			balance, err := txApp.FindFirstRecordByFilter("employee_accrual_balances",
				"company = {:company} && profile = {:profile} && code = {:code}",
				dbx.Params{"company": tenant.Company.Id, "profile": profile.Id, "code": code})
			if err == nil && balance != nil {
				current = balance.GetInt64("balance_hundredths")
			} else if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
		}

		var excludeRecordID string
		if excludePublicID > 0 {
			excluded, err := findCompanyRecordByPublicID(txApp, CollectionTimeOffRequests, tenant.Company.Id, excludePublicID)
			if err != nil {
				return err
			}
			excludeRecordID = excluded.Id
		}

		params := dbx.Params{"company": tenant.Company.Id, "contact": contact.Id, "policy": policy.Id}
		exclude := ""
		if excludeRecordID != "" {
			exclude = " && id != {:exclude}"
			params["exclude"] = excludeRecordID
		}
		open, err := txApp.FindRecordsByFilter(CollectionTimeOffRequests,
			"company = {:company} && contact = {:contact} && policy = {:policy}"+exclude+" && (status = 'pending' || status = 'manager_approved')",
			"", 0, 0, params)
		if err != nil {
			return err
		}
		var pending int64
		for _, request := range open {
			pending += hundredthsFromDecimal(request.GetString("total_hours"))
		}
		approved, err := txApp.FindRecordsByFilter(CollectionTimeOffRequests,
			"company = {:company} && contact = {:contact} && policy = {:policy}"+exclude+" && status = 'approved'",
			"", 0, 0, params)
		if err != nil {
			return err
		}
		for _, request := range approved {
			entries, err := txApp.FindRecordsByFilter(CollectionTimeEntries,
				"company = {:company} && time_off_request = {:request}",
				"", 0, 0, dbx.Params{"company": tenant.Company.Id, "request": request.Id})
			if err != nil {
				return err
			}
			for _, entry := range entries {
				unconsumed := entry.GetString("pay_run") == ""
				if !unconsumed {
					run, err := txApp.FindRecordById(CollectionPayRuns, entry.GetString("pay_run"))
					if err != nil && !errors.Is(err, sql.ErrNoRows) {
						return err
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
		out = TimeOffBalanceProjectionResult{
			Current:   float64(current) / 100,
			Pending:   float64(pending) / 100,
			Projected: math.Round(float64(current-pending)) / 100,
		}
		return nil
	})
	return out, err
}

func generateTimeOffEntries(txApp core.App, companyID string, request, policy *core.Record) (generated, skipped int, err error) {
	days, err := businessDays(request.GetString("start_date"), request.GetString("end_date"))
	if err != nil {
		return 0, 0, err
	}
	hours, err := parseTimeOffHoursPerDay(request.GetString("hours_per_day"))
	if err != nil {
		return 0, 0, err
	}
	existing, err := txApp.FindRecordsByFilter(CollectionTimeEntries,
		"company = {:company} && contact = {:contact} && date_worked >= {:start} && date_worked <= {:end}",
		"", 0, 0, dbx.Params{"company": companyID, "contact": request.GetString("contact"),
			"start": request.GetString("start_date"), "end": request.GetString("end_date")})
	if err != nil {
		return 0, 0, err
	}
	existingDates := map[string]bool{}
	for _, entry := range existing {
		existingDates[entry.GetString("date_worked")] = true
	}
	col, err := txApp.FindCollectionByNameOrId(CollectionTimeEntries)
	if err != nil {
		return 0, 0, err
	}
	description := fmt.Sprintf("%s (requested time off)", policy.GetString("name"))
	for _, day := range days {
		if existingDates[day] {
			skipped++
			continue
		}
		publicID, err := NextSequence(txApp, "time_entries.public_id")
		if err != nil {
			return 0, 0, err
		}
		entry := core.NewRecord(col)
		entry.Set("public_id", publicID)
		entry.Set("company", companyID)
		entry.Set("contact", request.GetString("contact"))
		entry.Set("date_worked", day)
		entry.Set("hours", hours)
		entry.Set("pay_code", policy.GetString("code"))
		entry.Set("description", description)
		entry.Set("status", "approved")
		entry.Set("time_off_request", request.Id)
		if err := txApp.Save(entry); err != nil {
			return 0, 0, err
		}
		generated++
	}
	return generated, skipped, nil
}

func cancelTimeOffRequestEntries(txApp core.App, tenant *access.AuthorizedTenant, request *core.Record) (int, []*core.Record, error) {
	entries, err := txApp.FindRecordsByFilter(CollectionTimeEntries,
		"company = {:company} && time_off_request = {:request}",
		"", 0, 0, dbx.Params{"company": tenant.Company.Id, "request": request.Id})
	if err != nil {
		return 0, nil, err
	}
	removed := 0
	runs := map[string]*core.Record{}
	for _, entry := range entries {
		payRunID := entry.GetString("pay_run")
		if payRunID == "" {
			if err := txApp.Delete(entry); err != nil {
				return 0, nil, err
			}
			removed++
			continue
		}
		run, err := txApp.FindRecordById(CollectionPayRuns, payRunID)
		if err != nil {
			return 0, nil, err
		}
		if run.GetString("company") != tenant.Company.Id {
			return 0, nil, fmt.Errorf("%w: time-off entry points at a foreign pay run", ErrDocumentConflict)
		}
		status := run.GetString("status")
		if status == "draft" || status == "calculated" {
			if err := txApp.Delete(entry); err != nil {
				return 0, nil, err
			}
			removed++
			runs[run.Id] = run
		}
	}
	affected := make([]*core.Record, 0, len(runs))
	for _, run := range runs {
		affected = append(affected, run)
	}
	sort.Slice(affected, func(i, j int) bool {
		return affected[i].GetInt64("public_id") < affected[j].GetInt64("public_id")
	})
	return removed, affected, nil
}

func timeOffRequestResult(txApp core.App, companyID string, rec *core.Record) (TimeOffRequestResult, error) {
	contactIDRecord, err := optionalRecordPublicIDChecked(txApp, access.CollectionContacts, companyID, rec.GetString("contact"))
	if err != nil {
		return TimeOffRequestResult{}, err
	}
	contactID := int64(0)
	if contactIDRecord != nil {
		contactID = *contactIDRecord
	}
	employeeName := ""
	if contact, err := txApp.FindRecordById(access.CollectionContacts, rec.GetString("contact")); err == nil && contact.GetString("company") == companyID {
		employeeName = contact.GetString("display_name")
	}
	policyPublicIDRecord, err := optionalRecordPublicIDChecked(txApp, timeOffPoliciesCollection, companyID, rec.GetString("policy"))
	if err != nil {
		return TimeOffRequestResult{}, err
	}
	policyPublicID := int64(0)
	if policyPublicIDRecord != nil {
		policyPublicID = *policyPublicIDRecord
	}
	policyName := ""
	if policy, err := txApp.FindRecordById(timeOffPoliciesCollection, rec.GetString("policy")); err == nil && policy.GetString("company") == companyID {
		policyName = policy.GetString("name")
	}
	managerName := optionalUserName(txApp, rec.GetString("manager_decided_by_user"))
	decidedName := optionalUserName(txApp, rec.GetString("decided_by_user"))
	return TimeOffRequestResult{
		ID:                   rec.GetInt64("public_id"),
		ContactID:            contactID,
		EmployeeName:         employeeName,
		TimeOffPolicyID:      policyPublicID,
		PolicyName:           policyName,
		StartDate:            rec.GetString("start_date"),
		EndDate:              rec.GetString("end_date"),
		HoursPerDay:          rec.GetString("hours_per_day"),
		TotalHours:           rec.GetString("total_hours"),
		EmployeeNote:         rec.GetString("employee_note"),
		Status:               rec.GetString("status"),
		ManagerDecidedByName: managerName,
		ManagerDecidedAt:     optionalDateTime(rec.GetDateTime("manager_decided_at")),
		ManagerNote:          rec.GetString("manager_note"),
		DecidedByName:        decidedName,
		DecidedAt:            optionalDateTime(rec.GetDateTime("decided_at")),
		DecisionNote:         rec.GetString("decision_note"),
	}, nil
}

func timeOffRequestAuditSnapshot(txApp core.App, companyID string, rec *core.Record) map[string]any {
	return map[string]any{
		"id":                         rec.GetInt64("public_id"),
		"contact_id":                 optionalPublicIDValue(txApp, access.CollectionContacts, companyID, rec.GetString("contact")),
		"time_off_policy_id":         optionalPublicIDValue(txApp, timeOffPoliciesCollection, companyID, rec.GetString("policy")),
		"start_date":                 rec.GetString("start_date"),
		"end_date":                   rec.GetString("end_date"),
		"hours_per_day":              mustParseDecimal(rec.GetString("hours_per_day")),
		"total_hours":                mustParseDecimal(rec.GetString("total_hours")),
		"employee_note":              nullableString(rec.GetString("employee_note")),
		"status":                     rec.GetString("status"),
		"manager_decided_by_user_id": rec.GetString("manager_decided_by_user"),
		"manager_note":               nullableString(rec.GetString("manager_note")),
		"decided_by_user_id":         rec.GetString("decided_by_user"),
		"decision_note":              nullableString(rec.GetString("decision_note")),
	}
}

func optionalUserName(txApp core.App, recordID string) string {
	if strings.TrimSpace(recordID) == "" {
		return ""
	}
	user, err := txApp.FindRecordById("users", recordID)
	if err != nil || user == nil {
		return ""
	}
	return user.GetString("name")
}

func optionalDateTime(value types.DateTime) string {
	if value.IsZero() {
		return ""
	}
	return value.String()
}

func businessDays(start, end string) ([]string, error) {
	startDate, err := ParseDateOnly(start)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid start date", ErrInvalidDocument)
	}
	endDate, err := ParseDateOnly(end)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid end date", ErrInvalidDocument)
	}
	if string(endDate) < string(startDate) {
		return nil, fmt.Errorf("%w: the end date must be on or after the start date", ErrInvalidDocument)
	}
	startTime, _ := time.Parse(time.DateOnly, string(startDate))
	endTime, _ := time.Parse(time.DateOnly, string(endDate))
	if endTime.Sub(startTime) > 366*24*time.Hour {
		return nil, fmt.Errorf("%w: a time-off request can cover at most one year", ErrInvalidDocument)
	}
	var days []string
	for cursor := startTime; !cursor.After(endTime); cursor = cursor.AddDate(0, 0, 1) {
		if cursor.Weekday() == time.Saturday || cursor.Weekday() == time.Sunday {
			continue
		}
		days = append(days, cursor.Format(time.DateOnly))
	}
	return days, nil
}

func parseTimeOffHoursPerDay(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	value, err := strconv.ParseFloat(raw, 64)
	if err != nil || math.IsNaN(value) || math.IsInf(value, 0) || value < 0.25 || value > 24 {
		return "", fmt.Errorf("%w: hours per day must be between 0.25 and 24", ErrInvalidDocument)
	}
	return strconv.FormatFloat(value, 'f', 2, 64), nil
}

func mustParseDecimal(raw string) float64 {
	value, _ := strconv.ParseFloat(strings.TrimSpace(raw), 64)
	return value
}

func hundredthsFromDecimal(raw string) int64 {
	return int64(math.Round(mustParseDecimal(raw) * 100))
}

func validTimeOffRequestStatus(status string) bool {
	switch status {
	case timeOffRequestStatusPending, timeOffRequestStatusManagerApproved, timeOffRequestStatusApproved,
		timeOffRequestStatusDenied, timeOffRequestStatusCancelled:
		return true
	default:
		return false
	}
}

func timeOffStatusRank(status string) int {
	switch status {
	case timeOffRequestStatusPending:
		return 0
	case timeOffRequestStatusManagerApproved:
		return 1
	case timeOffRequestStatusApproved:
		return 2
	case timeOffRequestStatusDenied:
		return 3
	case timeOffRequestStatusCancelled:
		return 4
	default:
		return 5
	}
}

func actorRecordID(tenant *access.AuthorizedTenant) string {
	if tenant == nil || tenant.Principal == nil {
		return ""
	}
	return tenant.Principal.ActorID
}
