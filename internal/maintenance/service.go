package maintenance

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"ganigeorgiev.com/pocketbase/pocketbase/apis"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/router"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/documents"
	"github.com/compdani/lineledger/internal/jobs"
	"github.com/compdani/lineledger/internal/ledger"
	"github.com/compdani/lineledger/internal/reporting"
	"github.com/compdani/lineledger/internal/stripe"
)

const (
	RatesFetchKind   = "rates.fetch"
	RatesHealthKind  = "rates.health"
	SecurityKind     = "security.monitor"
	FailedJobsKind   = "ops.monitor-failed-jobs"
	OperatorMailKind = "ops.alert-email"
)

type Settings struct {
	Stripe                 *stripe.Service
	RateProvider           RateProvider
	FXMaxAgeHours          int
	FXAlertEmail           string
	OpsAlertEmail          string
	SecurityAlertEmail     string
	SecurityFailedLogins   int
	SecurityKeyRevocations int
	SecurityWindow         time.Duration
	FailedJobsWindow       time.Duration
	Inbox                  *documents.Service
	// ExtraHandlers lets another package (the support desk) register durable
	// outbox handlers on this service's single worker pool.
	ExtraHandlers []jobs.Handler
}

type Service struct {
	Settings
	app          core.App
	reportAccess *access.Access
	reportEngine *reporting.Engine
}

func New(app core.App, config Settings) *Service {
	if config.RateProvider == nil {
		config.RateProvider = Frankfurter{}
	}
	if config.FXMaxAgeHours == 0 {
		config.FXMaxAgeHours = 26
	}
	config.FXMaxAgeHours = max(1, config.FXMaxAgeHours)
	if config.SecurityFailedLogins < 1 {
		config.SecurityFailedLogins = 10
	}
	if config.SecurityKeyRevocations < 1 {
		config.SecurityKeyRevocations = 5
	}
	if config.SecurityWindow <= 0 {
		config.SecurityWindow = time.Hour
	}
	if config.FailedJobsWindow <= 0 {
		config.FailedJobsWindow = time.Hour
	}
	if config.OpsAlertEmail == "" {
		config.OpsAlertEmail = config.FXAlertEmail
	}
	if config.SecurityAlertEmail == "" {
		config.SecurityAlertEmail = config.FXAlertEmail
	}
	policy := access.New()
	return &Service{app: app, Settings: config, reportAccess: policy, reportEngine: reporting.NewEngine(policy, reporting.StaffBuilders(policy))}
}

func (s *Service) Bind(additional ...jobs.Handler) error {
	s.app.OnServe().BindFunc(func(e *core.ServeEvent) error {
		for _, schedule := range []jobs.Schedule{
			{Kind: RatesFetchKind, Hour: 6},
			{Kind: RecurringKind, Hour: 2},
			{Kind: ReminderKind, Hour: 7, Minute: 30},
			reportEmailSchedule,
			{Kind: DepreciationKind, Hour: 2, Minute: 30},
			{Kind: TimeOffKind, Hour: 1},
			{Kind: RatesHealthKind, Hour: 8, Minute: 30},
			{Kind: SecurityKind, Hourly: true, Lookback: 24},
			{Kind: FailedJobsKind, Hourly: true, Lookback: 24},
		} {
			if err := schedule.Register(e.App); err != nil {
				return fmt.Errorf("register %s: %w", schedule.Kind, err)
			}
		}
		return e.Next()
	})
	if err := jobs.ObserveTerminalFailures(s.app, s.scheduledTaskFailed); err != nil {
		return err
	}
	handlers := []jobs.Handler{
		{Queue: jobs.Job, Kind: stripe.ApplyKind, Run: s.applyStripeEvent},
		{Queue: jobs.Outbox, Kind: stripe.BrokenMailKind, Run: s.sendStripeBroken},
		{Queue: jobs.Outbox, Kind: stripe.ReceiptMailKind, Run: s.sendStripeReceipt},
		{Queue: jobs.Job, Serial: true, Kind: RatesFetchKind, Run: s.fetchRates},
		{Queue: jobs.Job, Serial: true, Kind: RecurringKind, Run: s.fanOutRecurring},
		{Queue: jobs.Job, Serial: true, Kind: RecurringCompanyKind, Run: s.recurringForCompany},
		{Queue: jobs.Job, Serial: true, Kind: ReminderKind, Run: s.fanOutReminders},
		{Queue: jobs.Job, Serial: true, Kind: ReminderCompanyKind, Run: s.remindersForCompany},
		{Queue: jobs.Job, Serial: true, Kind: DepreciationKind, Run: s.fanOutDepreciation},
		{Queue: jobs.Job, Serial: true, Kind: DepreciationCompanyKind, Run: s.depreciationForCompany},
		{Queue: jobs.Job, Serial: true, Kind: TimeOffKind, Run: s.fanOutTimeOff},
		{Queue: jobs.Job, Serial: true, Kind: TimeOffCompanyKind, Run: s.timeOffForCompany},
		{Queue: jobs.Job, Serial: true, Kind: RatesHealthKind, Run: s.checkRates},
		{Queue: jobs.Job, Serial: true, Kind: SecurityKind, Run: s.scanSecurity},
		{Queue: jobs.Job, Serial: true, Kind: FailedJobsKind, Run: s.scanFailedJobs},
		{Queue: jobs.Outbox, Kind: OperatorMailKind, Run: s.sendAlert},
		{Queue: jobs.Outbox, Kind: ReminderEmailKind, Run: s.sendReminder},
		{Queue: jobs.Outbox, Kind: InvoiceEmailKind, Run: s.sendRecurringInvoice},
		{Queue: jobs.Outbox, Kind: ledger.TimeOffSubmittedOutboxKind, Run: s.sendTimeOffSubmitted},
		{Queue: jobs.Outbox, Kind: ledger.TimeOffAwaitingOutboxKind, Run: s.sendTimeOffAwaitingConfirmation},
		{Queue: jobs.Outbox, Kind: ledger.TimeOffDecidedOutboxKind, Run: s.sendTimeOffDecided},
		{Queue: jobs.Job, Serial: true, Kind: ReportEmailsKind, Run: s.fanOutReportEmails},
		{Queue: jobs.Job, Serial: true, Kind: ReportEmailsCompanyKind, Run: s.reportEmailsForCompany},
		{Queue: jobs.Outbox, Serial: true, Kind: ReportEmailKind, Run: s.sendScheduledReport},
	}
	if s.Inbox != nil {
		handlers = append(handlers, s.Inbox.RegisterJob())
	}
	handlers = append(handlers, s.ExtraHandlers...)
	return jobs.Bind(s.app, 2, append(handlers, additional...)...)
}

func (s *Service) RegisterRoutes(r *router.Router[*core.RequestEvent]) {
	fxLimiter := newMinuteLimiter(60)
	r.GET("/health/fx", func(e *core.RequestEvent) error {
		if !fxLimiter.allow(e.RealIP(), time.Now()) {
			throttleResponse(e.Response)
			return nil
		}
		e.Response.Header().Set("Cache-Control", "no-store")
		ctx, cancel := context.WithTimeout(e.Request.Context(), 2*time.Second)
		defer cancel()
		status, err := s.RateHealth(ctx, time.Now())
		if err != nil {
			return e.JSON(http.StatusServiceUnavailable, map[string]any{"status": "unavailable", "healthy": false})
		}
		code := http.StatusOK
		if !status.Healthy {
			code = http.StatusServiceUnavailable
		}
		return e.JSON(code, status)
	}).Bind(apis.SkipSuccessActivityLog())
}
