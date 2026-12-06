package maintenance

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/types"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/jobs"
)

type Alert struct {
	Recipient string `json:"recipient"`
	Subject   string `json:"subject"`
	Text      string `json:"text"`
	// SiteAdminOnly marks an alert that fell back to the active site admins.
	// Delivery rechecks the recipient is still one.
	SiteAdminOnly bool `json:"site_admin_only,omitempty"`
	// Check and Window* let delivery recheck the alert condition is still true.
	Check       string    `json:"check,omitempty"`
	WindowStart time.Time `json:"window_start,omitempty"`
	WindowEnd   time.Time `json:"window_end,omitempty"`
	// MaxAttempts matches Laravel's queue rule for this message. Infrastructure
	// alarms are sent inline there and must not retry through a broken queue.
	MaxAttempts int `json:"max_attempts,omitempty"`
}

// scheduledTaskFailed is Laravel's SchedulerFailureAlert::for(): a cron-style
// durable schedule that reaches terminal failure emails ops immediately and
// does not retry, because the queue may be part of the failure.
func (s *Service) scheduledTaskFailed(tx core.App, work jobs.Work) error {
	if !strings.HasPrefix(work.DedupeKey, "cron:") {
		return nil
	}
	command := strings.Replace(work.Kind, ".", ":", 1)
	recipients, err := s.alertRecipients(s.OpsAlertEmail)
	if err != nil {
		return err
	}
	subject := "LineLedger: scheduled task failed — " + command
	text := "The scheduled command `" + command + "` did not complete successfully.\n\n" +
		"Check the scheduler and worker on the app server."
	for _, recipient := range recipients {
		item := Alert{
			Recipient:     recipient.Email,
			Subject:       subject,
			Text:          text,
			SiteAdminOnly: recipient.SiteAdmin,
			MaxAttempts:   1,
		}
		if _, err := jobs.Enqueue(tx, jobs.Outbox, jobs.Intent{
			CompanyID:   work.CompanyID,
			Kind:        OperatorMailKind,
			DedupeKey:   "scheduled-task-failed:" + work.ID + "-" + strconv.Itoa(work.Attempt) + ":email:" + hashEmail(recipient.Email),
			Payload:     item,
			MaxAttempts: 1,
		}); err != nil && !errors.Is(err, jobs.ErrDedupeConflict) {
			return err
		}
	}
	return nil
}

// SendAlertMail exposes the outbox SMTP delivery path to the support desk so
// every platform message shares the same receipt and recheck semantics.
func (s *Service) SendAlertMail(ctx context.Context, lease *jobs.Lease, alert Alert) error {
	return s.sendAlertMail(ctx, lease, alert)
}

func (s *Service) alert(lease *jobs.Lease, payload Alert) error {
	s.app.Logger().Warn(payload.Subject, "detail", payload.Text)
	recipients, err := s.alertRecipients(payload.Recipient)
	if err != nil {
		return err
	}
	for _, recipient := range recipients {
		item := payload
		item.Recipient = recipient.Email
		item.SiteAdminOnly = recipient.SiteAdmin
		if err := lease.Transaction(func(tx core.App) error {
			_, err := jobs.Enqueue(tx, jobs.Outbox, jobs.Intent{
				Kind:        OperatorMailKind,
				DedupeKey:   alertDedupeKey(lease.Work().DedupeKey, recipient.Email),
				Payload:     item,
				MaxAttempts: item.MaxAttempts,
			})
			return err
		}); err != nil && !errors.Is(err, jobs.ErrDedupeConflict) {
			return err
		}
	}
	// The alert itself is now durable; completing this fan-out job is success,
	// not a failure (a failure would also trip the scheduled-task alarm).
	return nil
}

type alertRecipient struct {
	Email     string
	SiteAdmin bool
}

// alertRecipients mirrors Laravel's AlertRecipients::for(): an explicit address
// wins; otherwise every enabled, verified site admin is told.
func (s *Service) alertRecipients(configured string) ([]alertRecipient, error) {
	configured = trimSpace(configured)
	if configured != "" {
		return []alertRecipient{{Email: configured}}, nil
	}
	admins, err := s.app.FindRecordsByFilter(auth.CollectionUsers,
		"site_admin = true && active = true && verified = true && disabled_at = ''", "created", 0, 0)
	if err != nil {
		return nil, err
	}
	out := make([]alertRecipient, 0, len(admins))
	for _, admin := range admins {
		if email := trimSpace(admin.Email()); email != "" {
			out = append(out, alertRecipient{Email: email, SiteAdmin: true})
		}
	}
	return out, nil
}

func alertDedupeKey(workKey, email string) string {
	sum := sha256.Sum256([]byte(email))
	return workKey + ":email:" + hex.EncodeToString(sum[:8])
}

func trimSpace(value string) string {
	for len(value) > 0 && (value[0] == ' ' || value[0] == '\t' || value[0] == '\n' || value[0] == '\r') {
		value = value[1:]
	}
	for len(value) > 0 {
		last := value[len(value)-1]
		if last != ' ' && last != '\t' && last != '\n' && last != '\r' {
			break
		}
		value = value[:len(value)-1]
	}
	return value
}

func (s *Service) checkRates(ctx context.Context, lease *jobs.Lease) error {
	if _, err := lease.Work().Window(); err != nil {
		return err
	}
	report, err := s.RateHealth(ctx, time.Now())
	if err != nil || report.Healthy {
		return err
	}
	return s.alert(lease, Alert{
		Recipient:   s.FXAlertEmail,
		Subject:     "LineLedger: exchange rates are stale",
		Text:        report.Reason + "\n\nView FX health: " + strings.TrimRight(s.app.Settings().Meta.AppURL, "/") + "/health/fx",
		MaxAttempts: 1,
	})
}

func (s *Service) scanFailedJobs(ctx context.Context, lease *jobs.Lease) error {
	window, err := lease.Work().Window()
	if err != nil {
		return err
	}
	total, err := s.FailedJobsCount(ctx, window)
	if err != nil || total == 0 {
		return err
	}
	return s.alert(lease, Alert{
		Recipient: s.OpsAlertEmail,
		Subject:   "LineLedger: queued jobs failed",
		Text: fmt.Sprintf("%d jobs or outbound deliveries reached terminal failure in the window ending %s.",
			total, window.Start.Format(time.RFC3339)),
		Check: "failed_jobs", WindowStart: window.Start.Add(-s.FailedJobsWindow), WindowEnd: window.Start,
		MaxAttempts: 1,
	})
}

// FailedJobsCount counts newly failed durable jobs and outbound deliveries in
// one monitor window.
func (s *Service) FailedJobsCount(ctx context.Context, window jobs.Window) (int, error) {
	return s.failedJobsCountWithin(ctx, window, s.FailedJobsWindow)
}

func (s *Service) failedJobsCountWithin(ctx context.Context, window jobs.Window, lookback time.Duration) (int, error) {
	var total int
	err := s.app.DB().NewQuery(`
		SELECT (
			SELECT COUNT(*) FROM ll_jobs WHERE status = 'failed'
				AND kind NOT IN ('ops.monitor-failed-jobs', 'security.monitor', 'rates.health')
				AND (CASE WHEN terminal_at = '' THEN updated ELSE terminal_at END) >= {:from}
				AND (CASE WHEN terminal_at = '' THEN updated ELSE terminal_at END) < {:until}
		) + (
			SELECT COUNT(*) FROM ll_outbox WHERE state = 'failed' AND kind != 'ops.alert-email'
				AND terminal_at >= {:from} AND terminal_at < {:until}
		)`).WithContext(ctx).Bind(windowParams(window, lookback)).Row(&total)
	return total, err
}

func (s *Service) scanSecurity(ctx context.Context, lease *jobs.Lease) error {
	window, err := lease.Work().Window()
	if err != nil {
		return err
	}
	result, err := s.SecurityFindings(ctx, window)
	if err != nil {
		return err
	}
	if result.total() == 0 && result.Revocations < s.SecurityKeyRevocations {
		return nil
	}
	return s.alert(lease, Alert{
		Recipient: s.SecurityAlertEmail,
		Subject:   "LineLedger: security anomalies detected",
		Text: fmt.Sprintf(
			"Window ending %s. Failed-login IP groups %d, attempted-address groups %d, lockouts %d, key revocations %d, role escalations %d.",
			window.Start.Format(time.RFC3339), result.IPSpikes, result.EmailSpikes, result.Lockouts, result.Revocations, result.Escalations),
		Check: "security", WindowStart: window.Start.Add(-s.SecurityWindow), WindowEnd: window.Start,
		MaxAttempts: 1,
	})
}

// SecurityFindings counts Laravel's five security-detector families in one
// monitor window.
func (s *Service) SecurityFindings(ctx context.Context, window jobs.Window) (SecurityAnomalies, error) {
	return s.securityFindingsWithin(ctx, window, s.SecurityWindow)
}

func (s *Service) securityFindingsWithin(ctx context.Context, window jobs.Window, lookback time.Duration) (SecurityAnomalies, error) {
	return ScanSecurityAnomalies(ctx, s.app, window.Start.Add(-lookback), window.Start, s.SecurityFailedLogins, s.SecurityKeyRevocations)
}

// RunSecurityMonitor is the operator command form of the hourly schedule. It
// stores the same durable, deduplicated alert and returns the finding count so
// the CLI can exit non-zero, like security:monitor.
func (s *Service) RunSecurityMonitor(ctx context.Context, at time.Time, window time.Duration, alert bool) (SecurityAnomalies, error) {
	if window <= 0 {
		window = s.SecurityWindow
	}
	if at.IsZero() {
		at = time.Now().UTC()
	}
	start := at.UTC().Truncate(time.Hour)
	work := jobs.Window{Start: start}
	result, err := s.securityFindingsWithin(ctx, work, window)
	if err != nil {
		return result, err
	}
	if !alert || (result.total() == 0 && result.Revocations < s.SecurityKeyRevocations) {
		return result, nil
	}
	return result, s.enqueueManualAlert(Alert{
		Recipient: s.SecurityAlertEmail,
		Subject:   "LineLedger: security anomalies detected",
		Text: fmt.Sprintf(
			"Window ending %s. Failed-login IP groups %d, attempted-address groups %d, lockouts %d, key revocations %d, role escalations %d.",
			start.Format(time.RFC3339), result.IPSpikes, result.EmailSpikes, result.Lockouts, result.Revocations, result.Escalations),
		Check: "security", WindowStart: start.Add(-window), WindowEnd: start,
	}, "security:monitor", start)
}

// RunFailedJobsMonitor is the operator command form of ops:monitor-failed-jobs.
func (s *Service) RunFailedJobsMonitor(ctx context.Context, at time.Time, window time.Duration, alert bool) (int, error) {
	if window <= 0 {
		window = s.FailedJobsWindow
	}
	if at.IsZero() {
		at = time.Now().UTC()
	}
	start := at.UTC().Truncate(time.Hour)
	total, err := s.failedJobsCountWithin(ctx, jobs.Window{Start: start}, window)
	if err != nil || total == 0 || !alert {
		return total, err
	}
	return total, s.enqueueManualAlert(Alert{
		Recipient: s.OpsAlertEmail,
		Subject:   "LineLedger: queued jobs failed",
		Text: fmt.Sprintf("%d jobs or outbound deliveries reached terminal failure in the window ending %s.",
			total, start.Format(time.RFC3339)),
		Check: "failed_jobs", WindowStart: start.Add(-window), WindowEnd: start,
	}, "ops:monitor-failed-jobs", start)
}

func (s *Service) enqueueManualAlert(payload Alert, kind string, start time.Time) error {
	if payload.MaxAttempts <= 0 {
		payload.MaxAttempts = 1
	}
	recipients, err := s.alertRecipients(payload.Recipient)
	if err != nil {
		return err
	}
	return s.app.RunInTransaction(func(tx core.App) error {
		for _, recipient := range recipients {
			item := payload
			item.Recipient = recipient.Email
			item.SiteAdminOnly = recipient.SiteAdmin
			_, err := jobs.Enqueue(tx, jobs.Outbox, jobs.Intent{
				Kind:        OperatorMailKind,
				DedupeKey:   kind + ":" + start.Format(time.RFC3339) + ":email:" + hashEmail(recipient.Email),
				Payload:     item,
				MaxAttempts: item.MaxAttempts,
			})
			if err != nil && !errors.Is(err, jobs.ErrDedupeConflict) {
				return err
			}
		}
		return nil
	})
}

func hashEmail(email string) string {
	sum := sha256.Sum256([]byte(email))
	return hex.EncodeToString(sum[:8])
}

func windowParams(window jobs.Window, lookback time.Duration) dbx.Params {
	return dbx.Params{
		"from":  window.Start.Add(-lookback).UTC().Format(types.DefaultDateLayout),
		"until": window.Start.UTC().Format(types.DefaultDateLayout),
	}
}
