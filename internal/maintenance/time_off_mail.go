package maintenance

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/mail"
	"net/url"
	"strconv"
	"strings"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/jobs"
	"github.com/compdani/lineledger/internal/ledger"
)

// sendTimeOffSubmitted delivers the employee's submission notice to the
// designated approver (or a Payroll-section member). The recipient is rechecked
// at send time: an inactive or revoked member, a lost Payroll section on a
// fallback recipient, a no-longer-pending request or an inactive company gets
// nothing.
func (s *Service) sendTimeOffSubmitted(ctx context.Context, lease *jobs.Lease) error {
	work := lease.Work()
	var payload ledger.TimeOffNoticePayload
	if err := json.Unmarshal(work.Payload, &payload); err != nil || payload.RequestID == "" || payload.UserID == "" {
		return jobs.ErrPermanent
	}
	company, err := s.app.FindRecordById(auth.CollectionCompanies, work.CompanyID)
	if errors.Is(err, sql.ErrNoRows) {
		return jobs.ErrCancelled
	}
	if err != nil {
		return err
	}
	if !auth.IsCompanyActive(company) {
		return jobs.ErrCancelled
	}
	user, err := s.app.FindRecordById(auth.CollectionUsers, payload.UserID)
	if errors.Is(err, sql.ErrNoRows) {
		return jobs.ErrCancelled
	}
	if err != nil {
		return err
	}
	if !auth.IsStaffEligible(user) {
		return jobs.ErrCancelled
	}
	membership, err := auth.FindActiveMembership(s.app, company.Id, user.Id)
	if err != nil {
		if errors.Is(err, auth.ErrMembershipNotFound) || errors.Is(err, auth.ErrIneligibleAccount) || errors.Is(err, auth.ErrCompanyInactive) {
			return jobs.ErrCancelled
		}
		return err
	}
	if !payload.Designated && !auth.CanAccessSection(membership, auth.SectionPayroll) {
		return jobs.ErrCancelled
	}
	recipient := strings.TrimSpace(user.Email())
	if recipient == "" {
		return jobs.ErrCancelled
	}
	request, employee, policy, _, err := s.timeOffNoticeData(company, payload.RequestID)
	if err != nil {
		return err
	}
	if request.GetString("status") != "pending" {
		return jobs.ErrCancelled
	}
	hours := payrollHours(request.GetString("total_hours"))
	subject := employee.GetString("display_name") + " requested time off"
	text := employee.GetString("display_name") + " requested " + hours + " hours of " + policy.GetString("name") +
		" from " + request.GetString("start_date") + " to " + request.GetString("end_date") + "."
	if note := strings.TrimSpace(request.GetString("employee_note")); note != "" {
		text += "\n\nNote: \"" + note + "\""
	}
	text += "\n\nReview the request: " + strings.TrimRight(s.app.Settings().Meta.AppURL, "/") + "/" +
		url.PathEscape(company.GetString("slug")) + "/time-off-requests"
	return s.deliverMail(ctx, lease, mailDelivery{To: []string{recipient}, Subject: subject, Text: text}, nil)
}

// sendTimeOffAwaitingConfirmation delivers the step-one payroll notice. The
// recipient is rechecked at send time: an inactive or revoked member, or one
// who lost the Payroll section after the manager decided, gets nothing.
func (s *Service) sendTimeOffAwaitingConfirmation(ctx context.Context, lease *jobs.Lease) error {
	work := lease.Work()
	var payload ledger.TimeOffNoticePayload
	if err := json.Unmarshal(work.Payload, &payload); err != nil || payload.RequestID == "" || payload.UserID == "" {
		return jobs.ErrPermanent
	}
	company, err := s.app.FindRecordById(auth.CollectionCompanies, work.CompanyID)
	if errors.Is(err, sql.ErrNoRows) {
		return jobs.ErrCancelled
	}
	if err != nil {
		return err
	}
	if !auth.IsCompanyActive(company) {
		return jobs.ErrCancelled
	}
	user, err := s.app.FindRecordById(auth.CollectionUsers, payload.UserID)
	if errors.Is(err, sql.ErrNoRows) {
		return jobs.ErrCancelled
	}
	if err != nil {
		return err
	}
	if !auth.IsStaffEligible(user) {
		return jobs.ErrCancelled
	}
	enabled, err := access.SectionEnabled(s.app, company, auth.SectionPayroll)
	if err != nil {
		return err
	}
	if !enabled {
		return jobs.ErrCancelled
	}
	membership, err := auth.FindActiveMembership(s.app, company.Id, user.Id)
	if err != nil {
		if errors.Is(err, auth.ErrMembershipNotFound) || errors.Is(err, auth.ErrIneligibleAccount) || errors.Is(err, auth.ErrCompanyInactive) {
			return jobs.ErrCancelled
		}
		return err
	}
	if !auth.CanAccessSection(membership, auth.SectionPayroll) {
		return jobs.ErrCancelled
	}
	recipient := strings.TrimSpace(user.Email())
	if recipient == "" {
		return jobs.ErrCancelled
	}

	request, employee, policy, manager, err := s.timeOffNoticeData(company, payload.RequestID)
	if err != nil {
		return err
	}
	hours := payrollHours(request.GetString("total_hours"))
	subject := "Time off for " + employee.GetString("display_name") + " awaits payroll confirmation"
	text := "The absence was approved by " + manager + ". Confirm the pay treatment to schedule it into payroll: " +
		hours + " hours of " + policy.GetString("name") + ", " + request.GetString("start_date") + " to " + request.GetString("end_date") + ".\n\n" +
		"Confirm in payroll: " + strings.TrimRight(s.app.Settings().Meta.AppURL, "/") + "/" +
		url.PathEscape(company.GetString("slug")) + "/time-off-requests"
	return s.deliverMail(ctx, lease, mailDelivery{To: []string{recipient}, Subject: subject, Text: text}, nil)
}

// sendTimeOffDecided delivers the employee's final decision. It mirrors
// TimeOffRequestDecided: the company's brand is the sender name and the
// platform mailbox becomes no-reply.
func (s *Service) sendTimeOffDecided(ctx context.Context, lease *jobs.Lease) error {
	work := lease.Work()
	var payload ledger.TimeOffNoticePayload
	if err := json.Unmarshal(work.Payload, &payload); err != nil || payload.RequestID == "" {
		return jobs.ErrPermanent
	}
	company, err := s.app.FindRecordById(auth.CollectionCompanies, work.CompanyID)
	if errors.Is(err, sql.ErrNoRows) {
		return jobs.ErrCancelled
	}
	if err != nil {
		return err
	}
	if !auth.IsCompanyActive(company) {
		return jobs.ErrCancelled
	}
	request, employee, policy, _, err := s.timeOffNoticeData(company, payload.RequestID)
	if err != nil {
		return err
	}
	// A decision reversed before its mail left is told by the later mail.
	if payload.Status != "" && payload.Status != request.GetString("status") {
		return jobs.ErrCancelled
	}
	outcome := ""
	switch request.GetString("status") {
	case "approved":
		outcome = "was approved"
	case "denied":
		outcome = "was denied"
	case "cancelled":
		outcome = "was cancelled"
	default:
		return jobs.ErrCancelled
	}
	recipient := strings.TrimSpace(employee.GetString("email"))
	if _, err := mail.ParseAddress(recipient); err != nil {
		return jobs.ErrCancelled
	}
	note := strings.TrimSpace(request.GetString("decision_note"))
	if note == "" {
		note = strings.TrimSpace(request.GetString("manager_note"))
	}
	hours := payrollHours(request.GetString("total_hours"))
	subject := "Your time-off request " + outcome
	text := "Your request for " + hours + " hours of " + policy.GetString("name") +
		" (" + request.GetString("start_date") + " to " + request.GetString("end_date") + ") " + outcome + "."
	if note != "" {
		text += "\n\nComment: \"" + note + "\""
	}
	text += "\n\nView in your portal: " + strings.TrimRight(s.app.Settings().Meta.AppURL, "/") +
		"/my-pay/" + url.PathEscape(company.GetString("slug")) + "/time-off"
	name := strings.TrimSpace(company.GetString("brand_name"))
	if name == "" {
		name = strings.TrimSpace(company.GetString("name"))
	}
	return s.deliverMail(ctx, lease, mailDelivery{
		To: []string{recipient}, Subject: subject, Text: text, SenderName: name,
	}, nil)
}

// timeOffNoticeData reloads and scopes every referenced record. A missing or
// foreign request, employee or policy cancels the notice instead of mailing
// stale details.
func (s *Service) timeOffNoticeData(company *core.Record, requestID string) (*core.Record, *core.Record, *core.Record, string, error) {
	request, err := s.app.FindFirstRecordByFilter(ledger.CollectionTimeOffRequests,
		"company = {:company} && id = {:id}",
		dbx.Params{"company": company.Id, "id": requestID})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil, nil, "", jobs.ErrCancelled
	}
	if err != nil {
		return nil, nil, nil, "", err
	}
	employee, err := s.app.FindRecordById(access.CollectionContacts, request.GetString("contact"))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil, nil, "", jobs.ErrCancelled
	}
	if err != nil {
		return nil, nil, nil, "", err
	}
	if employee == nil || employee.GetString("company") != company.Id || employee.GetString("deleted_at") != "" {
		return nil, nil, nil, "", jobs.ErrCancelled
	}
	policy, err := s.app.FindRecordById("time_off_policies", request.GetString("policy"))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil, nil, "", jobs.ErrCancelled
	}
	if err != nil {
		return nil, nil, nil, "", err
	}
	if policy == nil || policy.GetString("company") != company.Id {
		return nil, nil, nil, "", jobs.ErrCancelled
	}
	manager := "a manager"
	if userID := request.GetString("manager_decided_by_user"); userID != "" {
		if user, err := s.app.FindRecordById(auth.CollectionUsers, userID); err == nil {
			if name := strings.TrimSpace(user.GetString("name")); name != "" {
				manager = name
			}
		}
	}
	return request, employee, policy, manager, nil
}

// payrollHours trims the stored two-decimal hours the way Laravel's
// rtrim(rtrim(number_format(...))) notification text does.
func payrollHours(raw string) string {
	value, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
	if err != nil {
		return strings.TrimSpace(raw)
	}
	return strconv.FormatFloat(value, 'f', -1, 64)
}
