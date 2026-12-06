package ops

import (
	"encoding/json"
	"fmt"
	"strings"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/ledger"
	"github.com/spf13/cobra"
)

func newLedgerCheckCommand(app core.App) *cobra.Command {
	return &cobra.Command{
		Use:          "ledger-check <company-slug>",
		Short:        "Check a company's posted journals and account balances",
		Args:         cobra.ExactArgs(1),
		SilenceUsage: true,
		RunE: func(command *cobra.Command, args []string) error {
			slug := strings.TrimSpace(args[0])
			company, err := findOperatorCompany(app, slug)
			if err != nil {
				return err
			}
			report, err := ledger.CheckIntegrity(command.Context(), app, company.Id)
			if err != nil {
				return err
			}
			encoder := json.NewEncoder(command.OutOrStdout())
			encoder.SetIndent("", "  ")
			if err := encoder.Encode(report); err != nil {
				return err
			}
			if !report.OK {
				return fmt.Errorf("ledger integrity check failed for company %q", slug)
			}
			return nil
		},
	}
}
