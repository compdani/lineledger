package ops

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/audit"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/spf13/cobra"
)

func newAuditVerifyCommand(app core.App) *cobra.Command {
	var checkpointPath string
	command := &cobra.Command{
		Use:   "audit-verify <company-slug>",
		Short: "Verify a company's accounting audit chain",
		Args:  cobra.ExactArgs(1),
		RunE: func(command *cobra.Command, args []string) error {
			slug := strings.TrimSpace(args[0])
			company, err := findOperatorCompany(app, slug)
			if err != nil {
				return err
			}
			checkpoint, err := readAuditCheckpoint(checkpointPath)
			if err != nil {
				return err
			}
			report, err := audit.VerifySnapshot(app, company.Id, checkpoint)
			if err != nil {
				return err
			}
			encoder := json.NewEncoder(command.OutOrStdout())
			encoder.SetIndent("", "  ")
			if err := encoder.Encode(report); err != nil {
				return err
			}
			if !report.OK {
				return fmt.Errorf("audit chain verification failed for company %q", slug)
			}
			return nil
		},
		SilenceUsage: true,
	}
	command.Flags().StringVar(&checkpointPath, "checkpoint", "", "trusted external checkpoint JSON file")
	return command
}

func findOperatorCompany(app core.App, slug string) (*core.Record, error) {
	if slug == "" {
		return nil, errors.New("company slug is empty")
	}
	company, err := app.FindFirstRecordByFilter(auth.CollectionCompanies, "slug = {:slug}", dbx.Params{"slug": slug})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("company %q was not found", slug)
	}
	return company, err
}
