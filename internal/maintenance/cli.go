package maintenance

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/jobs"
	"github.com/compdani/lineledger/internal/ledger"
	"github.com/compdani/lineledger/internal/payroll"
	"github.com/spf13/cobra"
)

func RegisterCLI(app *pocketbase.PocketBase) {
	var date string
	command := &cobra.Command{
		Use:   "payroll:accrue-time-off [company]",
		Short: "Advance calendar-based time-off accrual balances",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if date != "" {
				if _, err := time.Parse(time.DateOnly, date); err != nil {
					return errors.New("--date must be a valid YYYY-MM-DD date")
				}
			}
			filter := "active = true && deleted_at = ''"
			params := dbx.Params{}
			if len(args) == 1 {
				filter += " && (id = {:company} || slug = {:company})"
				params["company"] = args[0]
			}
			companies, err := app.FindRecordsByFilter("companies", filter, "id", 0, 0, params)
			if err != nil {
				return err
			}
			if len(companies) == 0 {
				return errors.New("no matching active company")
			}
			var failures []error
			for _, company := range companies {
				at := time.Now()
				if date != "" {
					loc := time.UTC
					if zone := company.GetString("timezone"); zone != "" {
						loc, err = time.LoadLocation(zone)
						if err != nil {
							failures = append(failures, fmt.Errorf("%s: %w", company.GetString("slug"), err))
							continue
						}
					}
					at, _ = time.ParseInLocation(time.DateOnly, date, loc)
				}
				advanced, err := payroll.AdvanceTimeOff(cmd.Context(), app, company, at)
				if err != nil {
					failures = append(failures, fmt.Errorf("%s: %w", company.GetString("slug"), err))
					continue
				}
				fmt.Fprintf(cmd.OutOrStdout(), "%s: %d assignments accrued or rolled over\n", company.GetString("slug"), advanced)
			}
			return errors.Join(failures...)
		},
	}
	command.Flags().StringVar(&date, "date", "", "company-local date (YYYY-MM-DD)")
	app.RootCmd.AddCommand(command, newPayrollBackfillCommand(app), newReportEmailCommand(app),
		newSecurityMonitorCommand(app), newFailedJobsMonitorCommand(app))
}

func newSecurityMonitorCommand(app *pocketbase.PocketBase) *cobra.Command {
	var window int
	var noAlert bool
	command := &cobra.Command{
		Use:   "security:monitor",
		Short: "Scan the security log for anomalies and alert ops",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			service := New(app, Settings{
				SecurityAlertEmail:     os.Getenv("SECURITY_ALERT_EMAIL"),
				SecurityFailedLogins:   positiveEnv("SECURITY_ALERT_FAILED_LOGIN_THRESHOLD"),
				SecurityKeyRevocations: positiveEnv("SECURITY_ALERT_API_KEY_REVOCATION_THRESHOLD"),
			})
			lookback := time.Duration(window) * time.Minute
			result, err := service.RunSecurityMonitor(cmd.Context(), time.Now(), lookback, !noAlert)
			if err != nil {
				return err
			}
			if result.total() == 0 && result.Revocations < service.SecurityKeyRevocations {
				fmt.Fprintln(cmd.OutOrStdout(), "No security anomalies in the window.")
				return nil
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Failed-login IP groups %d, attempted-address groups %d, lockouts %d, key revocations %d, role escalations %d.\n",
				result.IPSpikes, result.EmailSpikes, result.Lockouts, result.Revocations, result.Escalations)
			return errors.New("security anomalies detected")
		},
	}
	command.Flags().IntVar(&window, "window", 60, "look-back window in minutes")
	command.Flags().BoolVar(&noAlert, "no-alert", false, "report anomalies without queueing an email")
	return command
}

func newFailedJobsMonitorCommand(app *pocketbase.PocketBase) *cobra.Command {
	var window int
	var noAlert bool
	command := &cobra.Command{
		Use:   "ops:monitor-failed-jobs",
		Short: "Report queued jobs that failed in the recent window and alert ops",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			service := New(app, Settings{
				OpsAlertEmail:    os.Getenv("OPS_ALERT_EMAIL"),
				FailedJobsWindow: time.Duration(window) * time.Minute,
			})
			lookback := time.Duration(window) * time.Minute
			total, err := service.RunFailedJobsMonitor(cmd.Context(), time.Now(), lookback, !noAlert)
			if err != nil {
				return err
			}
			if total == 0 {
				fmt.Fprintln(cmd.OutOrStdout(), "No failed jobs in the window.")
				return nil
			}
			fmt.Fprintf(cmd.OutOrStdout(), "%d failed job(s) in the window.\n", total)
			return fmt.Errorf("%d failed job(s) detected", total)
		},
	}
	command.Flags().IntVar(&window, "window", 60, "look-back window in minutes")
	command.Flags().BoolVar(&noAlert, "no-alert", false, "report failures without queueing an email")
	return command
}

func positiveEnv(name string) int {
	value, err := strconv.Atoi(os.Getenv(name))
	if err != nil || value <= 0 {
		return 0
	}
	return value
}

func newReportEmailCommand(app *pocketbase.PocketBase) *cobra.Command {
	var sync bool
	command := &cobra.Command{
		Use: "reports:send-scheduled [company]", Short: "Queue due scheduled report emails",
		Args: cobra.MaximumNArgs(1), SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			filter := "active = true && deleted_at = ''"
			bind := dbx.Params{}
			if len(args) == 1 {
				filter += " && (id = {:company} || slug = {:company})"
				bind["company"] = args[0]
			}
			companies, err := app.FindRecordsByFilter("companies", filter, "id", 0, 0, bind)
			if err != nil {
				return err
			}
			if len(companies) == 0 {
				return errors.New("no matching active company")
			}
			if sync {
				service := New(app, Settings{})
				var failures []error
				for _, company := range companies {
					sent, err := service.SendDueReportEmailsNow(cmd.Context(), company.Id)
					if err != nil {
						failures = append(failures, fmt.Errorf("%s: %w", company.GetString("slug"), err))
						continue
					}
					fmt.Fprintf(cmd.OutOrStdout(), "%s: sent %d report email(s)\n", company.GetString("slug"), sent)
				}
				return errors.Join(failures...)
			}
			window := jobs.Window{Start: time.Now().UTC()}
			return app.RunInTransaction(func(tx core.App) error {
				for _, company := range companies {
					if _, err := jobs.Enqueue(tx, jobs.Job, jobs.Intent{
						CompanyID: company.Id, Kind: ReportEmailsCompanyKind, Payload: window,
						DedupeKey: "manual:" + ReportEmailsCompanyKind + ":" + company.Id + ":" + window.Start.Format(time.RFC3339Nano),
					}); err != nil {
						return err
					}
					fmt.Fprintf(cmd.OutOrStdout(), "%s: queued\n", company.GetString("slug"))
				}
				return nil
			})
		},
	}
	command.Flags().BoolVar(&sync, "sync", false, "Send inline instead of dispatching a queued job per company")
	return command
}

func newPayrollBackfillCommand(app *pocketbase.PocketBase) *cobra.Command {
	return &cobra.Command{
		Use: "payroll:backfill-accounts [company]", Short: "Create missing payroll posting accounts",
		Args: cobra.MaximumNArgs(1), SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			filter := "deleted_at = ''"
			params := dbx.Params{}
			if len(args) == 1 {
				filter += " && (id = {:company} || slug = {:company})"
				params["company"] = args[0]
			}
			companies, err := app.FindRecordsByFilter("companies", filter, "id", 0, 0, params)
			if err != nil {
				return err
			}
			if len(companies) == 0 {
				return errors.New("no matching company")
			}
			for _, company := range companies {
				created, err := ledger.BackfillPayrollAccounts(cmd.Context(), app, company.Id)
				if err != nil {
					return err
				}
				fmt.Fprintf(cmd.OutOrStdout(), "%s: created %d payroll accounts\n", company.GetString("slug"), created)
			}
			return nil
		},
	}
}
