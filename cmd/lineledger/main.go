// Command lineledger runs the LineLedger PocketBase backend.
package main

import (
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"strconv"
	"time"

	"ganigeorgiev.com/pocketbase/pocketbase"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/plugins/migratecmd"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/admin"
	"github.com/compdani/lineledger/internal/apiv1"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/backup"
	"github.com/compdani/lineledger/internal/companies"
	"github.com/compdani/lineledger/internal/documents"
	"github.com/compdani/lineledger/internal/editlock"
	"github.com/compdani/lineledger/internal/insights"
	"github.com/compdani/lineledger/internal/jobs"
	"github.com/compdani/lineledger/internal/ledger"
	"github.com/compdani/lineledger/internal/maintenance"
	"github.com/compdani/lineledger/internal/mcp"
	"github.com/compdani/lineledger/internal/ops"
	"github.com/compdani/lineledger/internal/project"
	"github.com/compdani/lineledger/internal/proof"
	"github.com/compdani/lineledger/internal/scheduler"
	"github.com/compdani/lineledger/internal/setup"
	"github.com/compdani/lineledger/internal/stripe"
	"github.com/compdani/lineledger/internal/web"
	"github.com/compdani/lineledger/internal/webassets"
	"github.com/compdani/lineledger/migrations"
)

// buildVersion is set at build time with:
//
//	go build -ldflags "-X main.buildVersion=<version>" ./cmd/lineledger
var buildVersion = "dev"

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	app := pocketbase.NewWithConfig(pocketbase.Config{})
	scheduler.BindClock(app)
	app.RootCmd.Version = buildVersion
	turnstile := auth.TurnstileFromEnv()
	auth.RegisterWithOptions(app, auth.Options{
		Turnstile:              turnstile,
		RequireLegalAcceptance: true,
		LegalTermsVersion:      project.TermsVersion,
		LegalPrivacyVersion:    project.PrivacyVersion,
	})
	policy := access.New()
	policy.Register(app)
	editlock.Register(app, policy)
	journals := ledger.NewService(app, policy)
	documentService := documents.New(app, policy, journals, documents.ConfigFromEnv())
	ops.RegisterOperatorCLI(app)
	maintenance.RegisterCLI(app)
	backupTrust := os.Getenv("LINELEDGER_BACKUP_TRUSTED_KEYS")
	backupOperations := backup.NewOperations(app, policy, backupTrust)
	registerBackupCLI(app, backupOperations, backupTrust)
	admin.RegisterCLI(app)
	setup.Register(app, os.LookupEnv)

	payments := stripe.New(stripe.EnvConfig(), nil, policy)
	maintenanceService := maintenance.New(app, maintenance.Settings{
		Stripe:                 payments,
		RateProvider:           maintenance.Frankfurter{BaseURL: os.Getenv("FRANKFURTER_BASE_URL")},
		FXMaxAgeHours:          positiveEnvInt("EXCHANGE_RATE_HEALTH_MAX_AGE_HOURS"),
		FXAlertEmail:           os.Getenv("EXCHANGE_RATE_HEALTH_ALERT_EMAIL"),
		OpsAlertEmail:          os.Getenv("OPS_ALERT_EMAIL"),
		SecurityAlertEmail:     os.Getenv("SECURITY_ALERT_EMAIL"),
		SecurityFailedLogins:   positiveEnvInt("SECURITY_ALERT_FAILED_LOGIN_THRESHOLD"),
		SecurityKeyRevocations: positiveEnvInt("SECURITY_ALERT_API_KEY_REVOCATION_THRESHOLD"),
		SecurityWindow:         time.Duration(positiveEnvInt("SECURITY_ALERT_WINDOW_MINUTES")) * time.Minute,
		FailedJobsWindow:       time.Duration(positiveEnvInt("OPS_FAILED_JOBS_WINDOW_MINUTES")) * time.Minute,
		Inbox:                  documentService,
	})
	supportEnabled := os.Getenv("SUPPORT_ENABLED") == "" || (os.Getenv("SUPPORT_ENABLED") != "0" && os.Getenv("SUPPORT_ENABLED") != "false")
	adminService := admin.New(app, policy, admin.Settings{
		SupportEnabled:         &supportEnabled,
		Mailer:                 maintenanceService,
		SecurityFailedLogins:   maintenanceService.SecurityFailedLogins,
		SecurityKeyRevocations: maintenanceService.SecurityKeyRevocations,
	})
	maintenanceService.ExtraHandlers = adminService.Hooks()
	insightService := insights.New(app)
	handlers := append(backupOperations.Handlers(), insightService.Handlers()...)
	handlers = append(handlers, journals.QuickBooksHandlers()...)
	if err := maintenanceService.Bind(handlers...); err != nil {
		return err
	}
	maintenance.RegisterOperatorCommands(app, maintenanceService)
	insights.RegisterCLI(app)
	proof.RegisterCLI(app)
	registerOperatorVerificationCommands(app)
	app.RootCmd.AddCommand(newUpgradeCommand(app))

	var webDir string
	app.RootCmd.PersistentFlags().StringVar(
		&webDir,
		"webDir",
		"",
		"optional directory of built Vue assets; empty serves the SPA embedded in this binary",
	)

	// Explicit Go migrations only. Automigrate generation is deliberately off
	// in every environment so collection changes always land as reviewed
	// migration files.
	if err := migratecmd.Register(app, app.RootCmd, migratecmd.Config{
		Dir:          "migrations",
		TemplateLang: migratecmd.TemplateLangGo,
		Automigrate:  false,
	}); err != nil {
		return fmt.Errorf("register PocketBase migrate command: %w", err)
	}

	var closeAssets func() error
	defer func() {
		if closeAssets != nil {
			_ = closeAssets()
		}
	}()
	app.OnServe().BindFunc(func(se *core.ServeEvent) error {
		// LINELEDGER_* setting variables used to reach the native settings
		// only through `ops bootstrap`; apply them on every start.
		if report, applied, err := ops.ApplyEnvAtStartup(se.App, os.LookupEnv); err != nil {
			return err
		} else if applied {
			se.App.Logger().Info("Applied LINELEDGER_* settings from the environment", "smtp", report.SMTPEnabled, "url", report.PublicURL)
		}
		if err := access.ValidateSchema(se.App); err != nil {
			return fmt.Errorf("validate collection access policy: %w", err)
		}
		if err := ledger.RegisterQuickBooksBackupPrune(se.App); err != nil {
			return err
		}
		if err := editlock.RegisterPrune(se.App); err != nil {
			return fmt.Errorf("register edit lease cleanup: %w", err)
		}
		if err := (jobs.Schedule{Kind: backup.PruneKind}).Register(se.App); err != nil {
			return fmt.Errorf("register tenant backup pruning: %w", err)
		}
		if err := scheduler.Register(se.App); err != nil {
			return fmt.Errorf("register durable schedules: %w", err)
		}
		if err := insights.RegisterSchedule(se.App); err != nil {
			return fmt.Errorf("register insight schedule: %w", err)
		}
		if err := mcp.RegisterPrune(se.App); err != nil {
			return fmt.Errorf("register MCP cleanup: %w", err)
		}
		assets, close, err := resolveWebFS(webDir)
		if err != nil {
			return err
		}
		closeAssets = close

		web.RegisterLegacyRedirects(se.Router)
		web.RegisterSessionRoutes(se.Router, policy)
		web.RegisterPeriodOverrideRoutes(se.Router, policy)
		backupDownload := web.RegisterBackupRoutes(se.Router, policy, backupOperations)
		web.RegisterWorkspaceRoutes(se.Router, policy, adminService.WorkspaceSupport)
		web.RegisterGlobalSearchRoute(se.Router, policy)
		web.RegisterReminderRoutes(se.Router, policy)
		web.RegisterCompanyRoutes(se.Router, policy, companies.New(se.App, policy))
		web.RegisterPersonalSettingsRoutes(se.Router, policy, companies.New(se.App, policy))
		web.RegisterCompanyFeatureRoutes(se.Router, policy)
		web.RegisterInvoiceSettingsRoutes(se.Router, policy, companies.New(se.App, policy))
		web.RegisterInvitationRoutes(se.Router, policy)
		web.RegisterProtectedFileRoutes(se.Router, policy)
		web.RegisterAttachmentRoutes(se.Router, policy)
		web.RegisterDocumentRoutes(se.Router, policy, documentService)
		web.RegisterInboxRoutes(se.Router, policy, documentService)
		web.RegisterInboundEmailRoutes(se.Router, documentService)
		web.RegisterInboxEmailSettingsRoutes(se.Router, policy, documentService)
		web.RegisterHealthRoutes(
			se.Router,
			web.NewLivenessHandler(buildVersion),
			web.NewReadinessHandler(buildVersion, append(web.PocketBaseReadinessChecks(se.App),
				web.DataVersionCheck(se.App, migrations.IdentityDataVersion))...),
		)
		web.RegisterCSPReportRoutes(se.Router)
		web.RegisterPublicConfigRoutes(se.Router, turnstile)
		insights.RegisterRoutes(se.Router, policy, insightService)
		proof.RegisterRoutes(se.Router, policy)
		maintenanceService.RegisterRoutes(se.Router)
		if err := adminService.RegisterCompanyFileCleanup(); err != nil {
			return fmt.Errorf("register company file cleanup: %w", err)
		}
		admin.RegisterRoutes(se.Router, adminService)
		web.RegisterJournalRoutes(se.Router, policy, journals)
		web.RegisterJournalEntryTemplateRoutes(se.Router, policy, journals)
		web.RegisterRecurringJournalRoutes(se.Router, policy)
		web.RegisterRecurringDocumentRoutes(se.Router, policy)
		web.RegisterAccountRoutes(se.Router, policy, journals)
		web.RegisterContactDirectoryRoutes(se.Router, policy, journals)
		web.RegisterInventoryRoutes(se.Router, policy, journals)
		web.RegisterSubledgerDocumentRoutes(se.Router, policy, journals)
		web.RegisterBillPaymentPageRoutes(se.Router, policy, journals)
		web.RegisterSalesDocumentOptionsRoutes(se.Router, policy)
		web.RegisterSalesTemplateRoutes(se.Router, policy, journals)
		web.RegisterReimbursementRoutes(se.Router, policy, journals)
		web.RegisterPurchaseOrderRoutes(se.Router, policy, journals)
		web.RegisterVendorCreditRoutes(se.Router, policy, journals)
		web.RegisterEstimateRoutes(se.Router, policy, journals)
		web.RegisterSalesOrderRoutes(se.Router, policy, journals)
		web.RegisterCompanyCurrencySettingsRoutes(se.Router, policy, journals)
		web.RegisterExpenseRoutes(se.Router, policy, journals)
		web.RegisterExpenseOptionRoutes(se.Router, policy, journals)
		web.RegisterReferenceListRoutes(se.Router, policy)
		web.RegisterFundraisingRoutes(se.Router, policy, journals)
		web.RegisterMembershipRoutes(se.Router, policy, journals)
		web.RegisterBankingAssetsReportsRoutes(se.Router, policy, journals)
		web.RegisterBankReconciliationRoutes(se.Router, policy, journals)
		web.RegisterBankStatementImportRoutes(se.Router, policy, journals)
		web.RegisterBankingReviewRoutes(se.Router, policy, journals)
		web.RegisterBankStatementLineOpenBillRoutes(se.Router, policy, journals)
		web.RegisterBankRuleRoutes(se.Router, policy, journals)
		web.RegisterPayrollRoutes(se.Router, policy, journals)
		web.RegisterTaxAndPortalRoutes(se.Router, policy, journals, payments)
		stripeConnect := web.RegisterStripeRoutes(se.Router, policy, payments)
		web.RegisterTrialBalanceRoute(se.Router, policy, journals)
		web.RegisterReportingRoutes(se.Router, policy)
		web.RegisterOpeningBalanceRoutes(se.Router, policy, journals)
		web.RegisterQuickBooksTemplates(se.Router, policy)
		web.RegisterQuickBooksChart(se.Router, policy, journals)
		web.RegisterQuickBooksControlAccounts(se.Router, policy, journals)
		web.RegisterQuickBooksReplay(se.Router, policy, journals)
		web.RegisterQuickBooksTrialBalance(se.Router, policy, journals)
		web.RegisterQuickBooksWizard(se.Router, policy, journals)
		web.RegisterQuickBooksSubledgers(se.Router, policy, journals)
		web.RegisterQuickBooksJobs(se.Router, policy, journals)
		apiv1.RegisterRoutes(se.Router, policy)
		mcp.RegisterRoutes(se.Router, policy)

		if assets == nil {
			se.App.Logger().Info(
				"No built web assets found; serving APIs only.",
				"webDir", webDir,
			)
		} else if err := web.RegisterSPAWithCSP(se.Router, assets, web.ContentSecurityPolicy(turnstile), stripeConnect, backupDownload); err != nil {
			return fmt.Errorf("register SPA routes: %w", err)
		}

		return se.Next()
	})

	return app.Start()
}

// resolveWebFS serves the SPA compiled into the binary unless webDir names a
// local build directory. An explicit missing directory disables the SPA, which
// keeps API-only runs available. An existing non-directory is a configuration
// error.
func resolveWebFS(dir string) (fs.FS, func() error, error) {
	if dir == "" {
		embedded, err := webassets.FS()
		if err != nil {
			return nil, nil, fmt.Errorf("open embedded web assets: %w", err)
		}
		return embedded, func() error { return nil }, nil
	}
	root, err := webAssets(dir)
	if err != nil || root == nil {
		return nil, func() error { return nil }, err
	}
	return root.FS(), root.Close, nil
}

// webAssets returns the configured SPA filesystem, or nil when no build output
// exists yet. A missing directory is the normal pre-frontend state; an
// existing non-directory is a configuration error.
func webAssets(dir string) (*os.Root, error) {
	if dir == "" {
		return nil, nil
	}

	root, err := os.OpenRoot(dir)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil, nil
	case err != nil:
		return nil, fmt.Errorf("inspect web assets directory %q: %w", dir, err)
	}

	return root, nil
}

func positiveEnvInt(name string) int {
	value, _ := strconv.Atoi(os.Getenv(name))
	if value > 0 && value <= 100000 {
		return value
	}
	return 0
}
