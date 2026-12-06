package ops

import (
	"fmt"
	"os"
	"strings"

	"ganigeorgiev.com/pocketbase/pocketbase"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/editlock"
	"github.com/spf13/cobra"
)

// RegisterOperatorCLI adds the operator-only "ops" command group to the
// PocketBase root command.
//
// Parent wiring (cmd/lineledger/main.go), after pocketbase.New() and
// auth.Register(app), before app.Start():
//
//	ops.RegisterOperatorCLI(app)
//
// The command is only reachable through the local binary. It registers no HTTP
// routes and does not add, remove, or run PocketBase cron jobs.
func RegisterOperatorCLI(app *pocketbase.PocketBase) {
	if app == nil || app.RootCmd == nil {
		return
	}
	for _, command := range app.RootCmd.Commands() {
		if command.Name() == "ops" {
			return
		}
	}
	app.RootCmd.AddCommand(newOperatorCommand(app, os.LookupEnv))
}

func newOperatorCommand(app core.App, lookupEnv func(string) (string, bool)) *cobra.Command {
	command := &cobra.Command{
		Use:   "ops",
		Short: "Juniper Tally settings, maintenance, and integrity commands",
		Long: "Operator-only commands for Juniper Tally settings, maintenance, and integrity.\n" +
			"These commands are local-CLI only; they are never exposed over HTTP.\n" +
			"Secrets are read from the environment or a secret file, never from arguments.",
	}

	command.AddCommand(newBootstrapCommand(app, lookupEnv), newAuditVerifyCommand(app),
		newLedgerCheckCommand(app), newEditLocksPruneCommand(app), newAuditCheckpointCommand(app))

	return command
}

func newEditLocksPruneCommand(app core.App) *cobra.Command {
	return &cobra.Command{
		Use:          "edit-locks-prune",
		Short:        "Remove edit leases outside the configured retention window",
		Args:         cobra.NoArgs,
		SilenceUsage: true,
		RunE: func(command *cobra.Command, _ []string) error {
			deleted, err := editlock.PruneExpired(app)
			if err != nil {
				return err
			}
			_, err = fmt.Fprintf(command.OutOrStdout(), "Pruned %d edit lock(s).\n", deleted)
			return err
		},
	}
}

type bootstrapFlags struct {
	appURL         string
	appName        string
	senderName     string
	senderAddress  string
	smtpEnabled    bool
	smtpHost       string
	smtpPort       int
	smtpTLS        bool
	smtpAuthMethod string
	smtpLocalName  string
	superuserIPs   string
	superuserMFA   string
	requestLogDays int
	dryRun         bool
}

func newBootstrapCommand(app core.App, lookupEnv func(string) (string, bool)) *cobra.Command {
	defaults := DefaultConfig()
	flags := &bootstrapFlags{}

	command := &cobra.Command{
		Use:          "bootstrap",
		Short:        "Apply canonical metadata, SMTP, rate limits, request logs, and the superuser boundary",
		SilenceUsage: true,
		Args:         cobra.NoArgs,
		RunE: func(command *cobra.Command, _ []string) error {
			cfg, err := loadConfigFromEnv(lookupEnv)
			if err != nil {
				return err
			}
			if err := flags.apply(command, &cfg); err != nil {
				return err
			}

			report, err := ApplyWithOptions(app, cfg, ApplyOptions{DryRun: flags.dryRun})
			if err != nil {
				return err
			}

			_, err = fmt.Fprintln(command.OutOrStdout(), report.String())
			return err
		},
	}

	command.Flags().StringVar(&flags.appURL, "app-url", defaults.PublicURL, "canonical public origin (no path)")
	command.Flags().StringVar(&flags.appName, "app-name", defaults.AppName, "native application name")
	command.Flags().StringVar(&flags.senderName, "sender-name", defaults.SenderName, "native mail sender display name")
	command.Flags().StringVar(&flags.senderAddress, "sender-address", defaults.SenderAddress, "native mail sender address")
	command.Flags().BoolVar(&flags.smtpEnabled, "smtp-enabled", defaults.SMTP.Enabled, "enable native SMTP (enabled automatically when --smtp-host is set)")
	command.Flags().StringVar(&flags.smtpHost, "smtp-host", defaults.SMTP.Host, "SMTP host")
	command.Flags().IntVar(&flags.smtpPort, "smtp-port", defaults.SMTP.Port, "SMTP port")
	command.Flags().BoolVar(&flags.smtpTLS, "smtp-tls", defaults.SMTP.TLS, "use implicit TLS (port 465); false uses STARTTLS when offered")
	command.Flags().StringVar(&flags.smtpAuthMethod, "smtp-auth-method", defaults.SMTP.AuthMethod, "SMTP auth method: PLAIN or LOGIN")
	command.Flags().StringVar(&flags.smtpLocalName, "smtp-local-name", defaults.SMTP.LocalName, "optional SMTP EHLO/HELO local name")
	command.Flags().StringVar(&flags.superuserIPs, "superuser-ips", joinIPs(defaults.Superuser.IPs), "superuser IP allowlist (comma or space separated IPs/CIDRs; empty clears it)")
	command.Flags().StringVar(&flags.superuserMFA, "superuser-mfa", string(defaults.Superuser.MFA), "superuser MFA policy: auto, enabled, or disabled")
	command.Flags().IntVar(&flags.requestLogDays, "request-log-days", defaults.Logs.MaxDays, "native request log retention in days")
	command.Flags().BoolVar(&flags.dryRun, "dry-run", false, "validate native models without writing settings or the superuser collection")

	return command
}

func (f *bootstrapFlags) apply(command *cobra.Command, cfg *Config) error {
	changed := command.Flags().Changed

	if changed("app-url") {
		cfg.PublicURL = f.appURL
	}
	if changed("app-name") {
		cfg.AppName = f.appName
	}
	if changed("sender-name") {
		cfg.SenderName = f.senderName
	}
	if changed("sender-address") {
		cfg.SenderAddress = f.senderAddress
	}
	if changed("smtp-host") {
		cfg.SMTP.Host = f.smtpHost
		if !changed("smtp-enabled") {
			cfg.SMTP.Enabled = cfg.SMTP.Host != ""
		}
	}
	if changed("smtp-enabled") {
		cfg.SMTP.Enabled = f.smtpEnabled
	}
	if changed("smtp-port") {
		cfg.SMTP.Port = f.smtpPort
	}
	if changed("smtp-tls") {
		cfg.SMTP.TLS = f.smtpTLS
	}
	if changed("smtp-auth-method") {
		cfg.SMTP.AuthMethod = f.smtpAuthMethod
	}
	if changed("smtp-local-name") {
		cfg.SMTP.LocalName = f.smtpLocalName
	}
	if changed("superuser-ips") {
		ips, err := parseIPList(f.superuserIPs)
		if err != nil {
			return fmt.Errorf("--superuser-ips: %w", err)
		}
		cfg.Superuser.IPs = ips
	}
	if changed("superuser-mfa") {
		policy, err := parseMFAPolicy(f.superuserMFA)
		if err != nil {
			return fmt.Errorf("--superuser-mfa: %w", err)
		}
		cfg.Superuser.MFA = policy
	}
	if changed("request-log-days") {
		cfg.Logs.MaxDays = f.requestLogDays
	}

	return nil
}

func joinIPs(ips []string) string {
	return strings.Join(ips, ",")
}
