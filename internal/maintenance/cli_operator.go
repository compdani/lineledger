package maintenance

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/editlock"
	"github.com/compdani/lineledger/internal/jobs"
	"github.com/compdani/lineledger/internal/ledger"
	"github.com/spf13/cobra"
)

// RegisterOperatorCommands adds Laravel's manual operator commands. The
// scheduled paths enqueue the same durable kinds, so a hand-run and a cron run
// share their idempotency keys and cannot generate or send twice.
func RegisterOperatorCommands(app *pocketbase.PocketBase, service *Service) {
	if app == nil || app.RootCmd == nil || service == nil {
		return
	}
	app.RootCmd.AddCommand(
		newRatesFetchCommand(app, service),
		newRatesHealthCommand(app, service),
		newRecurringCommand(app, service),
		newRemindersCommand(app, service),
		newDepreciationCommand(app, service),
		newEditLocksPruneCommand(app),
	)
}

func activeCompanies(app core.App, argument string) ([]*core.Record, error) {
	filter := "active = true && deleted_at = ''"
	params := dbx.Params{}
	if argument != "" {
		filter += " && (id = {:company} || slug = {:company})"
		params["company"] = strings.TrimSpace(argument)
	}
	companies, err := app.FindRecordsByFilter("companies", filter, "id", 0, 0, params)
	if err != nil {
		return nil, err
	}
	if len(companies) == 0 {
		return nil, errors.New("No matching company.")
	}
	return companies, nil
}

func newRatesFetchCommand(app core.App, service *Service) *cobra.Command {
	var date string
	command := &cobra.Command{
		Use:          "rates:fetch",
		Short:        "Fetch today's exchange rates for every active foreign currency",
		Args:         cobra.NoArgs,
		SilenceUsage: true,
		RunE: func(command *cobra.Command, _ []string) error {
			fetchDate := time.Now().UTC()
			if strings.TrimSpace(date) != "" {
				parsed, err := time.Parse(time.DateOnly, strings.TrimSpace(date))
				if err != nil {
					return errors.New("--date must be a valid YYYY-MM-DD date")
				}
				fetchDate = parsed
			}
			stored, problems := fetchRatesForDate(command.Context(), app, service.RateProvider, ledger.DateOnly(fetchDate.Format(time.DateOnly)))
			for _, problem := range problems {
				fmt.Fprintln(command.ErrOrStderr(), problem)
			}
			if stored == 0 && len(problems) == 0 {
				fmt.Fprintln(command.OutOrStdout(), "No active foreign currencies to fetch.")
				return nil
			}
			fmt.Fprintf(command.OutOrStdout(), "Stored %d rate(s) for %s.\n", stored, fetchDate.Format(time.DateOnly))
			// Laravel continues past provider failures and exits successfully.
			return nil
		},
	}
	command.Flags().StringVar(&date, "date", "", "Fetch for a specific date (Y-m-d); defaults to today")
	return command
}

func fetchRatesForDate(ctx context.Context, app core.App, provider RateProvider, date ledger.DateOnly) (int, []error) {
	pairs, err := activePairs(ctx, app)
	if err != nil {
		return 0, []error{err}
	}
	stored := 0
	var problems []error
	for current := 0; current < len(pairs); {
		end := current + 1
		for end < len(pairs) && pairs[end].Base == pairs[current].Base {
			end++
		}
		group := pairs[current:end]
		current = end
		base := group[0].Base
		quotes := make([]string, 0, len(group))
		for _, pair := range group {
			quotes = append(quotes, pair.Quote)
		}
		rates, err := provider.Rates(ctx, base, quotes, date)
		if err != nil {
			problems = append(problems, fmt.Errorf("%s → [%s]: %w", base, strings.Join(quotes, ","), err))
			continue
		}
		fetchedAt := time.Now().UTC()
		err = app.RunInTransaction(func(tx core.App) error {
			for _, quote := range quotes {
				rate, ok := providerRate(rates[quote].String())
				if !ok {
					problems = append(problems, fmt.Errorf("%s → %s: provider rate missing or invalid", base, quote))
					continue
				}
				if _, err := ledger.UpsertSharedProviderExchangeRate(tx, base, quote, rate, date, "frankfurter", fetchedAt); err != nil {
					return err
				}
				stored++
			}
			return nil
		})
		if err != nil {
			problems = append(problems, err)
		}
	}
	return stored, problems
}

func newRatesHealthCommand(app core.App, service *Service) *cobra.Command {
	var noAlert bool
	command := &cobra.Command{
		Use:          "rates:health",
		Short:        "Verify provider exchange rates are fresh; alert when a pair is stale",
		Args:         cobra.NoArgs,
		SilenceUsage: true,
		RunE: func(command *cobra.Command, _ []string) error {
			status, err := service.RateHealth(command.Context(), time.Now())
			if err != nil {
				return err
			}
			if status.Healthy {
				fmt.Fprintln(command.OutOrStdout(), status.Reason)
				return nil
			}
			fmt.Fprintln(command.ErrOrStderr(), status.Reason)
			for _, pair := range status.StalePairs {
				fmt.Fprintf(command.OutOrStdout(), "  %s → %s: %s\n", pair.Base, pair.Quote, pair.Reason)
			}
			if !noAlert {
				service.queueOperatorAlert(app, command.OutOrStdout(), "Exchange rate health check failed: "+status.Reason)
			}
			return fmt.Errorf("exchange rate health check failed")
		},
	}
	command.Flags().BoolVar(&noAlert, "no-alert", false, "Report failures without queueing an alert email")
	return command
}

func newRecurringCommand(app core.App, service *Service) *cobra.Command {
	var sync bool
	command := &cobra.Command{
		Use:          "recurring:generate [company]",
		Short:        "Generate Draft invoices, bills, and journal entries from due recurring schedules",
		Args:         cobra.MaximumNArgs(1),
		SilenceUsage: true,
		RunE: func(command *cobra.Command, args []string) error {
			argument := ""
			if len(args) == 1 {
				argument = args[0]
			}
			companies, err := activeCompanies(app, argument)
			if err != nil {
				return err
			}
			now := time.Now()
			if sync {
				for _, company := range companies {
					generated, err := RunRecurringForCompany(command.Context(), app, company.Id, now)
					if err != nil {
						return fmt.Errorf("%s: %w", company.GetString("slug"), err)
					}
					fmt.Fprintf(command.OutOrStdout(), "%s — generated %d draft(s).\n", company.GetString("slug"), generated)
				}
				return nil
			}
			return app.RunInTransaction(func(tx core.App) error {
				for _, company := range companies {
					// Each run works again: a schedule due today may be newer than the last run.
					key := "recurring.generate:manual:" + company.Id + ":" + now.UTC().Format(time.RFC3339Nano)
					if _, err := jobs.Enqueue(tx, jobs.Job, jobs.Intent{
						CompanyID: company.Id, Kind: RecurringCompanyKind, DedupeKey: key,
						Payload: jobs.Window{Start: now},
					}); err != nil {
						return err
					}
					fmt.Fprintf(command.OutOrStdout(), "%s — queued.\n", company.GetString("slug"))
				}
				return nil
			})
		},
	}
	command.Flags().BoolVar(&sync, "sync", false, "Generate inline instead of queueing a durable job per company")
	return command
}

// RunRecurringForCompany generates every due schedule for one company with a
// worker actor. Occurrence rows are the idempotency backstop, so a hand-run and
// the scheduled worker can overlap without creating a second draft.
func RunRecurringForCompany(ctx context.Context, app core.App, companyID string, at time.Time) (int, error) {
	var before int
	if err := app.DB().NewQuery("SELECT COUNT(*) FROM ll_recurring_occurrences WHERE company = {:company}").
		Bind(dbx.Params{"company": companyID}).Row(&before); err != nil {
		return 0, err
	}
	for _, table := range []string{"recurring_documents", "recurring_journal_entries"} {
		var ids []string
		if err := app.DB().NewQuery("SELECT id FROM " + table + " WHERE company = {:company} AND is_active = 1 AND deleted_at = '' AND next_run_date != '' ORDER BY id").
			Bind(dbx.Params{"company": companyID}).Column(&ids); err != nil {
			return 0, err
		}
		for _, id := range ids {
			err := app.RunInTransaction(func(tx core.App) error {
				actor, err := access.NewWorkerPrincipal(tx, RecurringCompanyKind, "manual-recurring", companyID)
				if err != nil {
					return err
				}
				return generateRecurring(ctx, tx, actor, table, id, at)
			})
			if errors.Is(err, access.ErrAccessDenied) {
				continue
			}
			if err != nil {
				return 0, err
			}
		}
	}
	var after int
	if err := app.DB().NewQuery("SELECT COUNT(*) FROM ll_recurring_occurrences WHERE company = {:company}").
		Bind(dbx.Params{"company": companyID}).Row(&after); err != nil {
		return 0, err
	}
	return after - before, nil
}

func newRemindersCommand(app core.App, service *Service) *cobra.Command {
	var sync bool
	command := &cobra.Command{
		Use:          "reminders:send [company]",
		Short:        "Email automated payment reminders for invoices whose due date reached a tier",
		Args:         cobra.MaximumNArgs(1),
		SilenceUsage: true,
		RunE: func(command *cobra.Command, args []string) error {
			argument := ""
			if len(args) == 1 {
				argument = args[0]
			}
			companies, err := activeCompanies(app, argument)
			if err != nil {
				return err
			}
			now := time.Now()
			if sync {
				for _, company := range companies {
					queued, err := RunRemindersForCompany(command.Context(), app, company.Id, now)
					if err != nil {
						return fmt.Errorf("%s: %w", company.GetString("slug"), err)
					}
					fmt.Fprintf(command.OutOrStdout(), "%s — sent %d reminder(s).\n", company.GetString("slug"), queued)
				}
				return nil
			}
			return app.RunInTransaction(func(tx core.App) error {
				for _, company := range companies {
					// Each run works again: a schedule due today may be newer than the last run.
					key := "reminders.send:manual:" + company.Id + ":" + now.UTC().Format(time.RFC3339Nano)
					if _, err := jobs.Enqueue(tx, jobs.Job, jobs.Intent{
						CompanyID: company.Id, Kind: ReminderCompanyKind, DedupeKey: key,
						Payload: jobs.Window{Start: now},
					}); err != nil {
						return err
					}
					fmt.Fprintf(command.OutOrStdout(), "%s — queued.\n", company.GetString("slug"))
				}
				return nil
			})
		},
	}
	command.Flags().BoolVar(&sync, "sync", false, "Queue reminders inline instead of a durable job per company")
	return command
}

// RunRemindersForCompany queues every due reminder once. Delivery stays in the
// fenced outbox; a second run finds the same per-invoice/tier dedupe keys.
func RunRemindersForCompany(ctx context.Context, app core.App, companyID string, at time.Time) (int, error) {
	var before int
	if err := app.DB().NewQuery("SELECT COUNT(*) FROM ll_outbox WHERE company = {:company} AND kind = {:kind}").
		Bind(dbx.Params{"company": companyID, "kind": ReminderEmailKind}).Row(&before); err != nil {
		return 0, err
	}
	err := app.RunInTransaction(func(tx core.App) error {
		company, err := tx.FindRecordById(auth.CollectionCompanies, companyID)
		if err != nil {
			return err
		}
		return queueDueReminders(ctx, tx, company, at)
	})
	if err != nil {
		return 0, err
	}
	var after int
	if err := app.DB().NewQuery("SELECT COUNT(*) FROM ll_outbox WHERE company = {:company} AND kind = {:kind}").
		Bind(dbx.Params{"company": companyID, "kind": ReminderEmailKind}).Row(&after); err != nil {
		return 0, err
	}
	return after - before, nil
}

func newDepreciationCommand(app core.App, service *Service) *cobra.Command {
	var sync bool
	command := &cobra.Command{
		Use:          "depreciation:generate [company]",
		Short:        "Generate Draft monthly book-depreciation entries for auto-depreciating assets",
		Args:         cobra.MaximumNArgs(1),
		SilenceUsage: true,
		RunE: func(command *cobra.Command, args []string) error {
			argument := ""
			if len(args) == 1 {
				argument = args[0]
			}
			companies, err := activeCompanies(app, argument)
			if err != nil {
				return err
			}
			now := time.Now()
			if sync {
				for _, company := range companies {
					generated, err := RunDepreciationForCompany(command.Context(), app, company.Id, now)
					if err != nil {
						return fmt.Errorf("%s: %w", company.GetString("slug"), err)
					}
					fmt.Fprintf(command.OutOrStdout(), "%s — generated %d draft(s).\n", company.GetString("slug"), generated)
				}
				return nil
			}
			return app.RunInTransaction(func(tx core.App) error {
				for _, company := range companies {
					// Each run works again: a schedule due today may be newer than the last run.
					key := "depreciation.generate:manual:" + company.Id + ":" + now.UTC().Format(time.RFC3339Nano)
					if _, err := jobs.Enqueue(tx, jobs.Job, jobs.Intent{
						CompanyID: company.Id, Kind: DepreciationCompanyKind, DedupeKey: key,
						Payload: jobs.Window{Start: now},
					}); err != nil {
						return err
					}
					fmt.Fprintf(command.OutOrStdout(), "%s — queued.\n", company.GetString("slug"))
				}
				return nil
			})
		},
	}
	command.Flags().BoolVar(&sync, "sync", false, "Generate inline instead of queueing a durable job per company")
	return command
}

func RunDepreciationForCompany(ctx context.Context, app core.App, companyID string, at time.Time) (int, error) {
	var before int
	if err := app.DB().NewQuery("SELECT COUNT(*) FROM asset_depreciation_entries WHERE company = {:company}").
		Bind(dbx.Params{"company": companyID}).Row(&before); err != nil {
		return 0, err
	}
	err := app.RunInTransaction(func(tx core.App) error {
		actor, err := access.NewWorkerPrincipal(tx, DepreciationCompanyKind, "manual-depreciation", companyID)
		if err != nil {
			return err
		}
		return ledger.NewService(tx, nil).GenerateDepreciationDrafts(ctx, actor, companyID, at)
	})
	if err != nil {
		return 0, err
	}
	var after int
	if err := app.DB().NewQuery("SELECT COUNT(*) FROM asset_depreciation_entries WHERE company = {:company}").
		Bind(dbx.Params{"company": companyID}).Row(&after); err != nil {
		return 0, err
	}
	return after - before, nil
}

func newEditLocksPruneCommand(app core.App) *cobra.Command {
	return &cobra.Command{
		Use:          "edit-locks:prune",
		Short:        "Delete released edit-lock rows untouched for the configured retention window",
		Args:         cobra.NoArgs,
		SilenceUsage: true,
		RunE: func(command *cobra.Command, _ []string) error {
			deleted, err := editlock.PruneExpired(app)
			if err != nil {
				return err
			}
			fmt.Fprintf(command.OutOrStdout(), "Pruned %d edit lock(s).\n", deleted)
			return nil
		},
	}
}

func (s *Service) queueOperatorAlert(app core.App, out interface{ Write([]byte) (int, error) }, message string) {
	if strings.TrimSpace(s.FXAlertEmail) == "" {
		fmt.Fprintln(out, "No alert email configured (EXCHANGE_RATE_HEALTH_ALERT_EMAIL); skipping email.")
		return
	}
	err := app.RunInTransaction(func(tx core.App) error {
		_, err := jobs.Enqueue(tx, jobs.Outbox, jobs.Intent{
			Kind: OperatorMailKind, DedupeKey: "fx-health:" + time.Now().UTC().Format("2006-01-02"),
			Payload: Alert{Recipient: s.FXAlertEmail, Subject: "LineLedger: exchange rates are stale", Text: message},
		})
		return err
	})
	if err != nil {
		fmt.Fprintf(out, "Could not queue the alert email: %v\n", err)
		return
	}
	fmt.Fprintf(out, "Alert queued to %s.\n", s.FXAlertEmail)
}

var _ = auth.CollectionCompanies
