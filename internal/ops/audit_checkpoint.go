package ops

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/audit"
	"github.com/spf13/cobra"
)

func newAuditCheckpointCommand(app core.App) *cobra.Command {
	return &cobra.Command{
		Use:          "audit-checkpoint <company-slug>",
		Short:        "Verify an audit chain and write its checkpoint as JSON to stdout",
		Args:         cobra.ExactArgs(1),
		SilenceUsage: true,
		RunE: func(command *cobra.Command, args []string) error {
			company, err := findOperatorCompany(app, strings.TrimSpace(args[0]))
			if err != nil {
				return err
			}
			report, err := audit.VerifySnapshot(app, company.Id, nil)
			if err != nil {
				return err
			}
			checkpoint, err := audit.NewCheckpoint(report)
			if err != nil {
				return err
			}
			return json.NewEncoder(command.OutOrStdout()).Encode(checkpoint)
		},
	}
}

func readAuditCheckpoint(path string) (*audit.Checkpoint, error) {
	if path == "" {
		return nil, nil
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	const maxCheckpointBytes = 4096
	data, err := io.ReadAll(io.LimitReader(file, maxCheckpointBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxCheckpointBytes {
		return nil, errors.New("audit checkpoint file exceeds 4096 bytes")
	}
	var checkpoint audit.Checkpoint
	if err := json.Unmarshal(data, &checkpoint); err != nil {
		return nil, err
	}
	return &checkpoint, nil
}
