package main

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/audit"
	"github.com/compdani/lineledger/internal/jobs"
	"github.com/compdani/lineledger/internal/ledger"
	"github.com/compdani/lineledger/internal/maintenance"
	"github.com/spf13/cobra"
)

// registerOperatorVerificationCommands adds Laravel's top-level audit:verify
// and integrity:check commands. The nested `ops` commands remain available for
// the external-checkpoint workflow.
func registerOperatorVerificationCommands(app *pocketbase.PocketBase) {
	if app == nil || app.RootCmd == nil {
		return
	}
	app.RootCmd.AddCommand(newAuditVerifyCommand(app), newIntegrityCheckCommand(app))
}

func verificationCompanies(app core.App, argument string) ([]*core.Record, error) {
	filter := "deleted_at = ''"
	params := dbx.Params{}
	if argument != "" {
		filter += " && (id = {:company} || slug = {:company})"
		params["company"] = strings.TrimSpace(argument)
	}
	companies, err := app.FindRecordsByFilter("companies", filter, "id", 0, 0, params)
	if err != nil {
		return nil, err
	}
	if argument != "" && len(companies) == 0 {
		return nil, fmt.Errorf("No company matches %q.", argument)
	}
	return companies, nil
}

func newAuditVerifyCommand(app core.App) *cobra.Command {
	var full bool
	var noAlert bool
	command := &cobra.Command{
		Use:          "audit:verify [company]",
		Short:        "Verify the integrity of the accounting audit log hash chain",
		Args:         cobra.MaximumNArgs(1),
		SilenceUsage: true,
		RunE: func(command *cobra.Command, args []string) error {
			_ = full // VerifySnapshot always walks from genesis; kept for CLI parity.
			argument := ""
			if len(args) == 1 {
				argument = args[0]
			}
			companies, err := verificationCompanies(app, argument)
			if err != nil {
				return err
			}
			issues := map[string][]string{}
			checkedAny := false
			for _, company := range companies {
				report, err := audit.VerifySnapshot(app, company.Id, nil)
				if err != nil {
					return err
				}
				if report.CheckedRows > 0 || report.LastSequence > 0 {
					checkedAny = true
				}
				fmt.Fprintf(command.OutOrStdout(), "Company %s — checked %d row(s), %d issue(s).\n",
					company.Id, report.CheckedRows, len(report.Issues))
				for _, issue := range report.Issues {
					line := fmt.Sprintf("%s: %s", issue.Code, issue.Message)
					fmt.Fprintln(command.ErrOrStderr(), "  - "+line)
					issues[company.Id] = append(issues[company.Id], line)
				}
			}
			if !checkedAny && len(issues) == 0 {
				fmt.Fprintln(command.OutOrStdout(), "No audit rows found.")
				return nil
			}
			if len(issues) == 0 {
				fmt.Fprintln(command.OutOrStdout(), "Audit chain intact.")
				return nil
			}
			if !noAlert {
				queueVerificationAlert(app, command, "LineLedger: ledger integrity check failed", issues)
			}
			return errors.New("Audit chain integrity check FAILED.")
		},
	}
	command.Flags().BoolVar(&full, "full", false, "Re-verify from genesis (the port always does)")
	command.Flags().BoolVar(&noAlert, "no-alert", false, "Report failures without queueing an alert email")
	return command
}

func newIntegrityCheckCommand(app core.App) *cobra.Command {
	var fix bool
	var noAlert bool
	command := &cobra.Command{
		Use:          "integrity:check [company]",
		Short:        "Verify posted journals, account caches, and sub-ledgers",
		Args:         cobra.MaximumNArgs(1),
		SilenceUsage: true,
		RunE: func(command *cobra.Command, args []string) error {
			argument := ""
			if len(args) == 1 {
				argument = args[0]
			}
			companies, err := verificationCompanies(app, argument)
			if err != nil {
				return err
			}
			if len(companies) == 0 {
				fmt.Fprintln(command.OutOrStdout(), "No companies to check.")
				return nil
			}
			issues := map[string][]string{}
			for _, company := range companies {
				report, err := ledger.CheckIntegrity(command.Context(), app, company.Id)
				if err != nil {
					return err
				}
				if fix {
					// Found, repaired and checked again in one transaction: a posting in
					// between would otherwise be overwritten with the older balance.
					if err := app.RunInTransaction(func(tx core.App) error {
						found, err := ledger.CheckIntegrity(command.Context(), tx, company.Id)
						if err != nil {
							return err
						}
						if err := fixIntegrityCaches(tx, found.Issues); err != nil {
							return err
						}
						report, err = ledger.CheckIntegrity(command.Context(), tx, company.Id)
						return err
					}); err != nil {
						return err
					}
				}
				auditReport, auditErr := audit.Verify(app, company.Id)
				if auditErr != nil {
					return auditErr
				}
				if !auditReport.OK {
					report.Issues = append([]ledger.IntegrityIssue{{
						Code:    ledger.IssueAuditHashChain,
						Message: "Audit hash chain failed verification (run `audit:verify " + company.Id + " --full` for detail).",
					}}, report.Issues...)
				}
				fmt.Fprintf(command.OutOrStdout(), "Company %s — %d issue(s).\n", company.Id, len(report.Issues))
				for _, issue := range report.Issues {
					line := fmt.Sprintf("%s: %s", issue.Code, issue.Message)
					fmt.Fprintln(command.ErrOrStderr(), "  - "+line)
					issues[company.Id] = append(issues[company.Id], line)
				}
			}
			if len(issues) == 0 {
				fmt.Fprintln(command.OutOrStdout(), "Ledger integrity OK.")
				return nil
			}
			if !noAlert {
				queueVerificationAlert(app, command, "LineLedger: ledger integrity check failed", issues)
			}
			return errors.New("Ledger integrity check FAILED.")
		},
	}
	command.Flags().BoolVar(&fix, "fix", false, "Recompute drifted account-balance caches")
	command.Flags().BoolVar(&noAlert, "no-alert", false, "Report failures without queueing an alert email")
	return command
}

func fixIntegrityCaches(tx core.App, issues []ledger.IntegrityIssue) error {
	for _, issue := range issues {
		switch issue.Code {
		case ledger.IssueBalanceCacheMismatch:
			if issue.ExpectedCents == nil {
				continue
			}
			for _, record := range issue.Records {
				if record.Collection != ledger.CollectionAccounts || record.ID == "" {
					continue
				}
				account, err := tx.FindRecordById(ledger.CollectionAccounts, record.ID)
				if err != nil {
					return err
				}
				account.Set("balance_cents", *issue.ExpectedCents)
				if err := tx.Save(account); err != nil {
					return err
				}
			}
		case ledger.IssuePaymentCacheMismatch:
			if issue.ExpectedCents == nil || len(issue.Records) == 0 {
				continue
			}
			record := issue.Records[0]
			if record.Collection != ledger.CollectionInvoices && record.Collection != ledger.CollectionBills {
				continue
			}
			document, err := tx.FindRecordById(record.Collection, record.ID)
			if err != nil {
				return err
			}
			cached := document.GetInt64("amount_paid_cents")
			expected := *issue.ExpectedCents
			if err := ledger.RepairPaidCache(tx, document, expected); err != nil {
				return err
			}
			payload := map[string]any{"expected_cents": expected, "actual_cents": cached}
			if record.Collection == ledger.CollectionInvoices {
				payload["invoice_id"] = record.PublicID
			} else {
				payload["bill_id"] = record.PublicID
			}
			if err := audit.Append(tx, audit.Event{
				CompanyID: document.GetString("company"), ActorCollection: "system", ActorID: "integrity:check",
				Action: "integrity.payment_cache_repaired", ResourceType: strings.TrimSuffix(record.Collection, "s"),
				ResourceID: document.Id, OccurredAt: time.Now().UTC(), Payload: payload,
			}); err != nil {
				return err
			}
		}
	}
	return nil
}

func queueVerificationAlert(app core.App, command *cobra.Command, subject string, issues map[string][]string) {
	// Laravel's services.ledger_integrity.alert_email: the dedicated address,
	// then the exchange-rate operator address, then active site admins.
	recipients, recipientErr := maintenance.IntegrityAlertRecipients(app)
	if recipientErr != nil {
		fmt.Fprintf(command.OutOrStdout(), "Could not load site admins for the alert: %v\n", recipientErr)
		return
	}
	if len(recipients) == 0 {
		fmt.Fprintln(command.OutOrStdout(), "No alert email configured and no active site admin; skipping email.")
		return
	}
	var body strings.Builder
	for company, lines := range issues {
		fmt.Fprintf(&body, "Company %s\n", company)
		for _, line := range lines {
			fmt.Fprintf(&body, "- %s\n", line)
		}
	}
	err := app.RunInTransaction(func(tx core.App) error {
		for _, recipient := range recipients {
			_, err := jobs.Enqueue(tx, jobs.Outbox, jobs.Intent{
				Kind: maintenance.OperatorMailKind,
				DedupeKey: "operator-alert:" + time.Now().UTC().Format("2006-01-02") + ":" +
					maintenanceSubjectKey(subject) + ":email:" + maintenanceRecipientKey(recipient),
				Payload:     maintenance.Alert{Recipient: recipient, Subject: subject, Text: body.String(), MaxAttempts: 1},
				MaxAttempts: 1,
			})
			if err != nil && !errors.Is(err, jobs.ErrDedupeConflict) {
				return err
			}
		}
		return nil
	})
	if err != nil {
		fmt.Fprintf(command.OutOrStdout(), "Could not queue the alert email: %v\n", err)
		return
	}
	fmt.Fprintf(command.OutOrStdout(), "Alert queued to %s.\n", strings.Join(recipients, ", "))
}

func maintenanceRecipientKey(email string) string {
	sum := sha256.Sum256([]byte(strings.ToLower(strings.TrimSpace(email))))
	return hex.EncodeToString(sum[:8])
}

func maintenanceSubjectKey(subject string) string {
	replacer := strings.NewReplacer(" ", "-", ":", "")
	return replacer.Replace(strings.ToLower(subject))
}
