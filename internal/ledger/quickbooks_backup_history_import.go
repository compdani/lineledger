package ledger

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/quickbooks"
)

// QuickBooksBackupHistoryRequest previews or approves the import of a
// backup's staged transaction history.
type QuickBooksBackupHistoryRequest struct {
	Fence                 int    `json:"fencing_token"`
	SourceHash            string `json:"source_sha256"`
	Approval              string `json:"approval,omitempty"`
	Destination           string `json:"destination,omitempty"`
	AcceptMissingAccounts bool   `json:"accept_missing_accounts,omitempty"`
}

// QuickBooksBackupHistoryType counts the importable transactions of one
// QuickBooks type.
type QuickBooksBackupHistoryType struct {
	Type         string `json:"type"`
	Transactions int    `json:"transactions"`
}

// QuickBooksBackupHistoryPlan is the dry run of a backup history import. Its
// Result.Backup lists the transactions left for manual entry.
type QuickBooksBackupHistoryPlan struct {
	Approval    string                        `json:"approval,omitempty"`
	Destination string                        `json:"destination"`
	Types       []QuickBooksBackupHistoryType `json:"types"`
	Result      QuickBooksReplayResult        `json:"result"`
}

func quickBooksBackupHistoryOptions() QuickBooksReplayOptions {
	return QuickBooksReplayOptions{LinkContactNames: true, ReconstructDocuments: true, BackupDocuments: true, PreviewSkipsPosted: true}
}

// PreviewQuickBooksBackupHistory dry-runs the import of the staged history
// into the company's accounts and contacts restored from the same backup. The
// approval it returns covers this mapping, these totals, this destination and
// this person.
func (s *Service) PreviewQuickBooksBackupHistory(ctx context.Context, actor *access.Principal, companyID, runID, jobID string, req QuickBooksBackupHistoryRequest) (QuickBooksBackupHistoryPlan, error) {
	plan, token, err := s.planQuickBooksBackupHistory(ctx, actor, companyID, runID, jobID, req)
	if err != nil {
		return plan, err
	}
	err = s.withQuickBooksBackupRun(actor, companyID, runID, func(tx core.App, run *core.Record) error {
		job, stage, err := findQuickBooksBackupHistoryJob(tx, run, jobID)
		if err != nil {
			return err
		}
		if token == "" {
			stage.HistoryApproval = nil
		} else {
			stage.HistoryApproval = &quickBooksBackupApproval{Actor: actor.ActorID, Token: token}
		}
		job.Set("result", stage)
		return tx.Save(job)
	})
	if err != nil {
		return QuickBooksBackupHistoryPlan{}, err
	}
	plan.Approval = token
	return plan, nil
}

// ImportQuickBooksBackupHistory queues the approved import. The preview is
// computed again and must match the approval exactly.
func (s *Service) ImportQuickBooksBackupHistory(ctx context.Context, actor *access.Principal, companyID, runID, jobID string, req QuickBooksBackupHistoryRequest) (QuickBooksJobView, error) {
	if req.Approval == "" {
		return QuickBooksJobView{}, fmt.Errorf("%w: approve the current preview and confirm the destination company", ErrInvalidCommand)
	}
	plan, token, err := s.planQuickBooksBackupHistory(ctx, actor, companyID, runID, jobID, req)
	if err != nil {
		return QuickBooksJobView{}, err
	}
	if req.Destination != plan.Destination {
		return QuickBooksJobView{}, fmt.Errorf("%w: approve the current preview and confirm the destination company", ErrInvalidCommand)
	}
	err = s.withQuickBooksBackupRun(actor, companyID, runID, func(tx core.App, run *core.Record) error {
		_, stage, err := findQuickBooksBackupHistoryJob(tx, run, jobID)
		if err != nil {
			return err
		}
		if approval := stage.HistoryApproval; approval == nil || approval.Actor != actor.ActorID ||
			approval.Token != req.Approval || token != req.Approval {
			return fmt.Errorf("%w: the backup or the company changed; preview the import again", ErrJournalConflict)
		}
		return nil
	})
	if err != nil {
		return QuickBooksJobView{}, err
	}
	if plan.Result.Backup.UnresolvedByReason[QuickBooksBackupUnresolvedAccountsGap] > 0 && !req.AcceptMissingAccounts {
		return QuickBooksJobView{}, fmt.Errorf("%w: confirm leaving out transactions that use accounts that were not restored", ErrInvalidCommand)
	}
	view, err := s.EnqueueQuickBooksReplayJob(ctx, actor, companyID, QuickBooksReplayJobPayload{BackupJobID: jobID})
	if err != nil {
		return QuickBooksJobView{}, err
	}
	// The approval is spent. A retry previews again; the replay itself skips
	// transactions already posted.
	_ = s.withQuickBooksBackupRun(actor, companyID, runID, func(tx core.App, run *core.Record) error {
		job, stage, err := findQuickBooksBackupHistoryJob(tx, run, jobID)
		if err != nil || stage.HistoryApproval == nil {
			return err
		}
		stage.HistoryApproval = nil
		job.Set("result", stage)
		return tx.Save(job)
	})
	return view, nil
}

// planQuickBooksBackupHistory returns the dry run and its approval token. The
// token is empty when nothing new can be imported or the dry run has errors.
func (s *Service) planQuickBooksBackupHistory(ctx context.Context, actor *access.Principal, companyID, runID, jobID string, req QuickBooksBackupHistoryRequest) (QuickBooksBackupHistoryPlan, string, error) {
	var (
		out   QuickBooksBackupHistoryPlan
		job   *core.Record
		stage quickBooksBackupStage
	)
	err := s.withQuickBooksBackupRun(actor, companyID, runID, func(tx core.App, run *core.Record) error {
		var err error
		job, stage, err = findQuickBooksBackupHistoryJob(tx, run, jobID)
		if err != nil {
			return err
		}
		if req.SourceHash != stage.SourceSHA256 || req.Fence != run.GetInt("fencing_token") {
			return ErrJobFenced
		}
		if QuickBooksMigrationMode(run.GetString("mode")) != QuickBooksModeFullHistory {
			return fmt.Errorf("%w: importing transactions requires the full history mode", ErrInvalidCommand)
		}
		tenant, err := s.authorizer.AuthorizeInTx(tx, actor, companyID, quickBooksImportAuthorization(postingAuthOptions))
		if err != nil {
			return err
		}
		out.Destination = tenant.Company.GetString("name")
		return nil
	})
	if err != nil {
		return out, "", err
	}
	history, err := loadQuickBooksBackupHistory(ctx, s.app, job)
	if err != nil {
		return out, "", err
	}
	plan, err := planQuickBooksBackupReplay(ctx, s.app, companyID, stage, history)
	if err != nil {
		return out, "", err
	}
	result, err := s.PreviewQuickBooksReplay(ctx, actor, companyID, []QuickBooksReplaySource{quickBooksBackupReplaySource(plan)}, quickBooksBackupHistoryOptions())
	if err != nil {
		return out, "", err
	}
	plan.describe(&result)
	out.Result = result
	counts := make(map[string]int)
	for _, txn := range plan.Transactions {
		counts[txn.Type]++
	}
	for kind, n := range counts {
		out.Types = append(out.Types, QuickBooksBackupHistoryType{Type: kind, Transactions: n})
	}
	slices.SortFunc(out.Types, func(a, b QuickBooksBackupHistoryType) int {
		return cmp.Or(cmp.Compare(b.Transactions, a.Transactions), strings.Compare(a.Type, b.Type))
	})
	summary := result.Summary
	if summary.Transactions-summary.SkippedDuplicate-summary.SkippedZero == 0 || result.HasErrors() {
		return out, "", nil
	}
	mapping, err := plan.digest()
	if err != nil {
		return out, "", err
	}
	token, err := quickBooksBackupDigest(struct {
		Job, Hash, Actor, Destination, Mapping string
		Summary                                QuickBooksReplaySummary
		Unresolved                             int
	}{jobID, stage.SourceSHA256, actor.ActorID, out.Destination, mapping, result.Summary, len(plan.Unresolved)})
	return out, token, err
}

// digest fingerprints the exact accounts, contacts and amounts to post.
func (plan quickBooksBackupReplay) digest() (string, error) {
	type line struct {
		Account, Contact string
		Debit, Credit    int64
	}
	type txn struct {
		Key, Type, Date, Contact string
		Lines                    []line
	}
	out := make([]txn, len(plan.Transactions))
	for i, block := range plan.Transactions {
		out[i] = txn{Key: block.Key, Type: block.Type, Date: block.Date, Contact: block.ContactRecordID}
		for _, l := range block.Lines {
			out[i].Lines = append(out[i].Lines, line{l.AccountRecordID, l.ContactRecordID, l.DebitCents, l.CreditCents})
		}
	}
	return quickBooksBackupDigest(struct {
		Transactions []txn
		Unresolved   []QuickBooksBackupUnresolvedTransaction
	}{out, plan.Unresolved})
}

// describe names each preview row and diagnostic by its QuickBooks Trans #
// rather than the replay's internal key and stream position, and attaches
// the list of transactions left out.
func (plan quickBooksBackupReplay) describe(result *QuickBooksReplayResult) {
	trans := func(key string) string {
		if i := strings.LastIndex(key, ":"); i >= 0 {
			key = key[i+1:]
		}
		return key
	}
	for i := range result.PreviewRows {
		result.PreviewRows[i].Trans = trans(result.PreviewRows[i].Trans)
	}
	for i, diagnostic := range result.Errors {
		if diagnostic.Row > 0 && diagnostic.Row <= len(plan.Transactions) {
			result.Errors[i] = quickbooks.Diagnostic{Message: "Trans #" + trans(plan.Transactions[diagnostic.Row-1].Key) + ": " + diagnostic.Message}
		}
	}
	result.Backup = plan.summary()
}
