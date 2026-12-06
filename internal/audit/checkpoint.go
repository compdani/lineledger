package audit

import (
	"errors"
	"fmt"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
)

const CheckpointVersion = 1

const IssueCheckpointMismatch IssueCode = "external_checkpoint_mismatch"

type Checkpoint struct {
	Version   int    `json:"version"`
	CompanyID string `json:"company_id"`
	Sequence  int64  `json:"sequence"`
	RowHash   string `json:"row_hash"`
}

// NewCheckpoint anchors a successfully verified, nonempty chain.
func NewCheckpoint(report Report) (Checkpoint, error) {
	if !report.OK || report.LastSequence == 0 {
		return Checkpoint{}, errors.New("audit checkpoint requires a verified nonempty chain")
	}
	checkpoint := Checkpoint{CheckpointVersion, report.CompanyID, report.LastSequence, report.TipHash}
	return checkpoint, checkpoint.validate(report.CompanyID)
}

func (c Checkpoint) validate(companyID string) error {
	if c.Version != CheckpointVersion || companyID == "" || c.CompanyID != companyID ||
		c.Sequence < 1 || c.Sequence > MaxSafeInt || !IsLowerHex64(c.RowHash) {
		return errors.New("invalid audit checkpoint or checkpoint belongs to a different company")
	}
	return nil
}

// VerifySnapshot checks the whole chain and an optional trusted external
// checkpoint against the same database snapshot.
func VerifySnapshot(app core.App, companyID string, checkpoint *Checkpoint) (Report, error) {
	if app == nil || app.DB() == nil {
		return Report{}, ErrInvalidApp
	}
	if checkpoint != nil {
		if err := checkpoint.validate(companyID); err != nil {
			return Report{}, err
		}
	}

	var report Report
	err := app.RunInTransaction(func(tx core.App) error {
		var err error
		report, err = Verify(tx, companyID)
		if err != nil || checkpoint == nil {
			return err
		}

		var count int
		err = tx.DB().NewQuery(`SELECT COUNT(*) FROM ll_audit_rows
			WHERE company = {:company} AND sequence = {:sequence} AND row_hash = {:hash}`).
			Bind(dbx.Params{"company": companyID, "sequence": checkpoint.Sequence, "hash": checkpoint.RowHash}).
			Row(&count)
		if err != nil {
			return fmt.Errorf("verify external audit checkpoint: %w", err)
		}
		if count != 1 {
			report.OK = false
			report.Issues = append(report.Issues, Issue{
				Code: IssueCheckpointMismatch, Sequence: checkpoint.Sequence,
				Message: "the externally recorded sequence and hash do not match the audit chain",
			})
		}
		return nil
	})
	if err != nil {
		return Report{}, err
	}
	return report, nil
}
