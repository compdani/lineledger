package maintenance

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/jobs"
	"github.com/compdani/lineledger/internal/reporting"
)

const (
	ReportEmailScheduleCollection = "report_email_schedules"
	ReportEmailsKind              = "reports.send-scheduled"
	ReportEmailsCompanyKind       = "reports.send-scheduled-for-company"
	ReportEmailKind               = "reports.email"
)

type ScheduledReportEmail struct {
	Schedule string `json:"schedule"`
	Report   string `json:"report"`
	On       string `json:"on"`
	Revision int    `json:"revision"`
}

var ErrReportEmailUnavailable = errors.New("the schedule has no available reports")

var reportEmailSchedule = jobs.Schedule{Kind: ReportEmailsKind, Hour: 7}

func (s *Service) fanOutReportEmails(ctx context.Context, lease *jobs.Lease) error {
	return fanOutCompanies(ctx, lease, ReportEmailsCompanyKind, `
		SELECT DISTINCT c.id FROM companies c JOIN report_email_schedules s ON s.company = c.id
		WHERE c.active = 1 AND c.deleted_at = '' AND s.is_active = 1 AND s.next_run_date != ''
		ORDER BY c.id`)
}

func (s *Service) reportEmailsForCompany(ctx context.Context, lease *jobs.Lease) error {
	companyID := lease.Work().CompanyID
	company, err := s.app.FindRecordById("companies", companyID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil || !company.GetBool("active") || company.GetString("deleted_at") != "" {
		return err
	}
	at := time.Now()
	today, err := reportEmailDate(company, at)
	if err != nil {
		return err
	}
	schedules, err := s.app.FindRecordsByFilter(ReportEmailScheduleCollection,
		"company = {:company} && is_active = true && next_run_date != '' && next_run_date <= {:today}", "id", 0, 0,
		dbx.Params{"company": companyID, "today": today})
	if err != nil {
		return err
	}
	var failures []error
	for _, schedule := range schedules {
		if err := ctx.Err(); err != nil {
			return err
		}
		err := lease.Transaction(func(tx core.App) error {
			return s.queueReportEmails(tx, companyID, schedule.Id, at)
		})
		if err != nil {
			failures = append(failures, err)
		}
	}
	return errors.Join(failures...)
}

func reportEmailDate(company *core.Record, at time.Time) (string, error) {
	location := time.UTC
	if zone := company.GetString("timezone"); zone != "" {
		var err error
		location, err = time.LoadLocation(zone)
		if err != nil {
			return "", err
		}
	}
	return at.In(location).Format(time.DateOnly), nil
}

func (s *Service) queueReportEmails(tx core.App, companyID, scheduleID string, at time.Time) error {
	schedule, err := tx.FindRecordById(ReportEmailScheduleCollection, scheduleID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	on := schedule.GetString("next_run_date")
	if schedule.GetString("company") != companyID || !schedule.GetBool("is_active") || on == "" {
		return nil
	}
	company, err := tx.FindRecordById("companies", companyID)
	if err != nil {
		return err
	}
	today, err := reportEmailDate(company, at)
	if err != nil || on > today {
		return err
	}
	_, reports, err := s.authorizeReportEmail(tx, schedule, at)
	if reportEmailAccessLost(err) {
		return pauseRecurring(tx, schedule, "The schedule owner can no longer open these reports.")
	}
	if errors.Is(err, ErrReportEmailUnavailable) {
		return pauseRecurring(tx, schedule, "The saved report or group has no reports available for email.")
	}
	if err != nil {
		return err
	}
	for _, report := range reports {
		payload := ScheduledReportEmail{Schedule: scheduleID, Report: report.Id, On: on, Revision: schedule.GetInt("revision")}
		if _, err := jobs.Enqueue(tx, jobs.Outbox, jobs.Intent{
			CompanyID: companyID, Kind: ReportEmailKind, Payload: payload,
			DedupeKey: "report-email:" + scheduleID + ":" + fmt.Sprint(payload.Revision) + ":" + on + ":" + report.Id,
		}); err != nil {
			return err
		}
	}
	return advanceReportEmailSchedule(tx, schedule, today)
}

// advanceReportEmailSchedule records one generated occurrence and hops the
// next run date past today, applying the schedule's end rule. Missed runs send
// once, never once per missed day.
func advanceReportEmailSchedule(tx core.App, schedule *core.Record, today string) error {
	on := schedule.GetString("next_run_date")
	next, err := time.Parse(time.DateOnly, on)
	if err != nil {
		return err
	}
	for next.Format(time.DateOnly) <= today {
		next, err = nextRecurringDate(schedule, next)
		if err != nil {
			return err
		}
	}
	count := schedule.GetInt64("occurrences_generated") + 1
	schedule.Set("occurrences_generated", count)
	schedule.Set("last_sent_at", time.Now().UTC())
	schedule.Set("next_run_date", next.Format(time.DateOnly))
	if recurringEnded(schedule, next.Format(time.DateOnly), count) {
		schedule.Set("is_active", false)
		schedule.Set("next_run_date", "")
	}
	return tx.Save(schedule)
}

// ReportEmailTargets resolves the owned target and checks every eligible
// report before a schedule can be written, queued, or delivered.
func ReportEmailTargets(tx core.App, engine *reporting.Engine, actor *access.Principal, company, reportID, groupID string, at time.Time) ([]*core.Record, error) {
	if (reportID == "") == (groupID == "") {
		return nil, ErrReportEmailUnavailable
	}
	bind := dbx.Params{"company": company, "user": actor.ActorID}
	const owner = "company = {:company} && user = {:user}"
	var reports []*core.Record
	if groupID != "" {
		bind["target"] = groupID
		_, err := tx.FindFirstRecordByFilter("memorized_report_groups", owner+" && id = {:target}", bind)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrReportEmailUnavailable
		}
		if err != nil {
			return nil, err
		}
		reports, err = tx.FindRecordsByFilter("memorized_reports", owner+" && group = {:target}", "name,id", 0, 0, bind)
		if err != nil {
			return nil, err
		}
	} else {
		bind["target"] = reportID
		report, err := tx.FindFirstRecordByFilter("memorized_reports", owner+" && id = {:target}", bind)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrReportEmailUnavailable
		}
		if err != nil {
			return nil, err
		}
		reports = []*core.Record{report}
	}
	var eligible []*core.Record
	for _, report := range reports {
		key := report.GetString("report_key")
		if !reporting.Printable(key) || !engine.Available(key) {
			continue
		}
		query, err := scheduledReportQuery(report)
		if err != nil {
			return nil, err
		}
		if _, _, err := engine.Prepare(tx, actor, company, key, query, at); err != nil {
			return nil, err
		}
		eligible = append(eligible, report)
	}
	if len(eligible) == 0 {
		return nil, ErrReportEmailUnavailable
	}
	return eligible, nil
}

func (s *Service) authorizeReportEmail(tx core.App, schedule *core.Record, at time.Time) (*access.Principal, []*core.Record, error) {
	user, err := tx.FindRecordById(auth.CollectionUsers, schedule.GetString("user"))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil, access.ErrUnauthenticated
	}
	if err != nil {
		return nil, nil, err
	}
	actor, err := s.reportAccess.ResolvePrincipal(tx, user)
	if err != nil {
		return nil, nil, err
	}
	company := schedule.GetString("company")
	_, err = s.reportAccess.AuthorizeInTx(tx, actor, company, access.CompanyAuthOptions{
		AllowedAudiences: []access.ActorKind{access.ActorStaff}, AllSections: []auth.Section{auth.SectionReports},
	})
	if err != nil {
		return nil, nil, err
	}
	reports, err := ReportEmailTargets(tx, s.reportEngine, actor, company, schedule.GetString("report"), schedule.GetString("group"), at)
	return actor, reports, err
}

func reportEmailAccessLost(err error) bool {
	return errors.Is(err, access.ErrUnauthenticated) || errors.Is(err, access.ErrAccountIneligible) ||
		errors.Is(err, access.ErrAccessDenied) || errors.Is(err, access.ErrSectionDisabled) ||
		errors.Is(err, access.ErrSectionForbidden) || errors.Is(err, access.ErrLegalAcceptanceRequired) ||
		errors.Is(err, access.ErrCompanySetupIncomplete)
}

func scheduledReportQuery(report *core.Record) (url.Values, error) {
	query := url.Values{}
	if err := json.Unmarshal([]byte(report.GetString("settings")), &query); err != nil {
		return nil, err
	}
	if rangePreset := query.Get("range"); rangePreset != "" && rangePreset != "custom" {
		query.Del("start")
		query.Del("end")
	}
	if asOfPreset := query.Get("period"); asOfPreset != "" && asOfPreset != "custom" {
		query.Del("as_of")
	}
	return query, nil
}

// SendDueReportEmailsNow is the `reports:send-scheduled --sync` path. It queues
// the due emails and advances their schedules in one transaction, like the
// worker, and then sends what is queued. Each email is claimed before it is
// sent, so the server running at the same time cannot send it as well, and one
// that could not be sent stays queued for the server to retry.
func (s *Service) SendDueReportEmailsNow(ctx context.Context, companyID string) (int, error) {
	company, err := s.app.FindRecordById("companies", companyID)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err != nil || !company.GetBool("active") || company.GetString("deleted_at") != "" {
		return 0, err
	}
	at := time.Now()
	today, err := reportEmailDate(company, at)
	if err != nil {
		return 0, err
	}
	schedules, err := s.app.FindRecordsByFilter(ReportEmailScheduleCollection,
		"company = {:company} && is_active = true && next_run_date != '' && next_run_date <= {:today}", "id", 0, 0,
		dbx.Params{"company": companyID, "today": today})
	if err != nil {
		return 0, err
	}
	var failures []error
	for _, schedule := range schedules {
		if err := s.app.RunInTransaction(func(tx core.App) error {
			return s.queueReportEmails(tx, companyID, schedule.Id, at)
		}); err != nil {
			failures = append(failures, err)
		}
	}
	sent := 0
	for {
		if err := ctx.Err(); err != nil {
			return sent, errors.Join(append(failures, err)...)
		}
		found, err := jobs.RunOne(ctx, s.app, jobs.Handler{Queue: jobs.Outbox, Serial: true, Kind: ReportEmailKind, Run: s.sendScheduledReport})
		if err != nil {
			failures = append(failures, err)
		}
		if !found {
			return sent, errors.Join(failures...)
		}
		if err == nil {
			sent++
		}
	}
}

func (s *Service) sendScheduledReport(ctx context.Context, lease *jobs.Lease) error {
	work := lease.Work()
	var target ScheduledReportEmail
	if err := json.Unmarshal(work.Payload, &target); err != nil || target.Schedule == "" || target.Report == "" || target.Revision < 1 {
		return jobs.ErrPermanent
	}
	var delivery mailDelivery
	var reportUpdated, replyTo string
	at := time.Now()
	read := func(tx core.App, render bool) (bool, error) {
		schedule, err := tx.FindRecordById(ReportEmailScheduleCollection, target.Schedule)
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		if schedule.GetString("company") != work.CompanyID || schedule.GetInt("revision") != target.Revision ||
			schedule.GetString("paused_reason") != "" {
			return false, nil
		}
		actor, reports, err := s.authorizeReportEmail(tx, schedule, at)
		if reportEmailAccessLost(err) {
			return false, pauseRecurring(tx, schedule, "The schedule owner can no longer open these reports.")
		}
		if errors.Is(err, ErrReportEmailUnavailable) {
			return false, pauseRecurring(tx, schedule, "The saved report or group has no reports available for email.")
		}
		if err != nil {
			return false, err
		}
		for _, report := range reports {
			if report.Id != target.Report {
				continue
			}
			if !render {
				return report.GetString("updated") == reportUpdated && actor.Email == replyTo, nil
			}
			reportUpdated, replyTo = report.GetString("updated"), actor.Email
			delivery, err = s.scheduledReportMail(ctx, tx, actor, schedule, report, at)
			return err == nil, err
		}
		return false, nil
	}
	var eligible bool
	if err := lease.Transaction(func(tx core.App) error {
		var err error
		eligible, err = read(tx, true)
		return err
	}); err != nil {
		return err
	}
	if !eligible {
		return jobs.ErrCancelled
	}
	return s.deliverMail(ctx, lease, delivery, func(tx core.App) (bool, error) {
		return read(tx, false)
	})
}

// scheduledReportMail renders one memorized report for a schedule and builds
// the CSV/XLSX attachment message. The caller re-checks the owner's live access
// immediately before delivery.
func (s *Service) scheduledReportMail(ctx context.Context, tx core.App, actor *access.Principal, schedule, report *core.Record, at time.Time) (mailDelivery, error) {
	key := report.GetString("report_key")
	query, err := scheduledReportQuery(report)
	if err != nil {
		return mailDelivery{}, err
	}
	result, err := s.reportEngine.RunInTx(ctx, tx, actor, schedule.GetString("company"), key, query, at, true)
	if err != nil {
		return mailDelivery{}, err
	}
	var recipients []string
	if err := json.Unmarshal([]byte(schedule.GetString("recipients")), &recipients); err != nil {
		return mailDelivery{}, jobs.ErrPermanent
	}
	subject := schedule.GetString("subject")
	if subject == "" {
		company, err := s.app.FindRecordById("companies", schedule.GetString("company"))
		if err != nil {
			return mailDelivery{}, err
		}
		brand := strings.TrimSpace(company.GetString("brand_name"))
		if brand == "" {
			brand = strings.TrimSpace(company.GetString("name"))
		}
		subject = reporting.Label(key) + " from " + brand
	}
	text := schedule.GetString("body")
	if text == "" {
		text = "Attached is your scheduled " + reporting.Label(key) + " report."
	}
	name := strings.TrimPrefix(result.Key, "reports.")
	var csv, xlsx bytes.Buffer
	if err := reporting.ExportCSV(&csv, []reporting.Result{result}); err != nil {
		return mailDelivery{}, err
	}
	attachments := []mailAttachment{{name + ".csv", "text/csv; charset=utf-8", csv.Bytes()}}
	if schedule.GetBool("attach_xlsx") {
		if err := reporting.ExportXLSX(&xlsx, []reporting.Result{result}); err != nil {
			return mailDelivery{}, err
		}
		attachments = append(attachments, mailAttachment{name + ".xlsx", "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet", xlsx.Bytes()})
	}
	return mailDelivery{To: recipients, Subject: subject, Text: text, ReplyTo: actor.Email, Attachments: attachments}, nil
}
