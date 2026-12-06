package main

import (
	"fmt"
	"strings"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/audit"
	"github.com/compdani/lineledger/internal/ledger"
	"github.com/compdani/lineledger/internal/web"
	"github.com/spf13/cobra"
)

// newUpgradeCommand ports Laravel's app:upgrade. The Go migrations are
// self-contained (no Laravel data backfills), so the steps are: apply every
// system + application migration, then optionally run the integrity check.
type upgradeApp interface {
	core.App
	RunAllMigrations() error
}

func newUpgradeCommand(app upgradeApp) *cobra.Command {
	var dryRun, verify bool
	var company string
	command := &cobra.Command{
		Use:          "app:upgrade",
		Short:        "Run every post-release step in order: migrate, then optionally verify ledger integrity",
		Args:         cobra.NoArgs,
		SilenceUsage: true,
		RunE: func(command *cobra.Command, _ []string) error {
			scope := ""
			if strings.TrimSpace(company) != "" {
				record, err := findCompanyForUpgrade(command, app, company)
				if err != nil {
					return err
				}
				scope = record.Id
				fmt.Fprintf(command.OutOrStdout(), "Limiting the check to company %s (#%s).\n", record.GetString("slug"), record.Id)
			}
			pending, err := pendingApplicationMigrations(command, app)
			if err != nil {
				return err
			}
			if dryRun {
				fmt.Fprintln(command.OutOrStdout(), "Dry run — nothing will be written.")
				if pending == 0 {
					fmt.Fprintln(command.OutOrStdout(), "Migrations: up to date; a live run would migrate nothing.")
				} else {
					fmt.Fprintf(command.OutOrStdout(), "Migrations: %d pending; a live run would apply them.\n", pending)
				}
			} else {
				if err := app.RunAllMigrations(); err != nil {
					return fmt.Errorf("Migrations failed: %w", err)
				}
				if pending == 0 {
					fmt.Fprintln(command.OutOrStdout(), "Migrations: up to date.")
				} else {
					fmt.Fprintf(command.OutOrStdout(), "Migrations: applied %d migration(s).\n", pending)
				}
			}
			if !verify {
				return nil
			}
			return verifyUpgradeIntegrity(command, app, scope)
		},
	}
	command.Flags().BoolVar(&dryRun, "dry-run", false, "Show what would change without writing")
	command.Flags().BoolVar(&verify, "verify", false, "Run integrity:check afterwards")
	command.Flags().StringVar(&company, "company", "", "Limit the integrity check to one company ID or slug")
	return command
}

func pendingApplicationMigrations(command *cobra.Command, app core.App) (int, error) {
	applied, err := web.AppliedMigrations(command.Context(), app)
	if err != nil {
		return 0, err
	}
	return len(web.PendingMigrations(web.RegisteredApplicationMigrations(), applied)), nil
}

func findCompanyForUpgrade(command *cobra.Command, app core.App, argument string) (*core.Record, error) {
	record, err := app.FindFirstRecordByFilter("companies", "id = {:value} || slug = {:value}", map[string]any{"value": strings.TrimSpace(argument)})
	if err != nil {
		return nil, fmt.Errorf("No company matches %q.", argument)
	}
	return record, nil
}

func verifyUpgradeIntegrity(command *cobra.Command, app core.App, companyID string) error {
	filter := "deleted_at = ''"
	params := map[string]any{}
	if companyID != "" {
		filter += " && id = {:company}"
		params["company"] = companyID
	}
	companies, err := app.FindRecordsByFilter("companies", filter, "id", 0, 0, params)
	if err != nil {
		return err
	}
	failures := 0
	for _, company := range companies {
		report, err := ledger.CheckIntegrity(command.Context(), app, company.Id)
		if err != nil {
			return err
		}
		auditReport, err := audit.Verify(app, company.Id)
		if err != nil {
			return err
		}
		if !auditReport.OK {
			report.Issues = append([]ledger.IntegrityIssue{{
				Code:    ledger.IssueAuditHashChain,
				Message: "Audit hash chain failed verification (run `audit:verify " + company.Id + " --full` for detail).",
			}}, report.Issues...)
		}
		if !report.OK {
			failures++
			fmt.Fprintf(command.ErrOrStderr(), "Company %s — %d issue(s).\n", company.Id, len(report.Issues))
			for _, issue := range report.Issues {
				fmt.Fprintf(command.ErrOrStderr(), "  - %s: %s\n", issue.Code, issue.Message)
			}
		}
	}
	if failures > 0 {
		return fmt.Errorf("Integrity check failed for %d company(ies).", failures)
	}
	fmt.Fprintln(command.OutOrStdout(), "Integrity check: passed.")
	return nil
}
