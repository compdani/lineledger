package ledger

import (
	"bufio"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/types"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/jobs"
	"github.com/compdani/lineledger/internal/quickbooks/backup"
)

const (
	QuickBooksBackupStep             = "backup_inspection"
	QuickBooksBackupMaxBytes         = 100 << 20
	quickBooksBackupMaxExpandedBytes = 512 << 20
	quickBooksBackupKind             = "quickbooks.backup_inspection"
	quickBooksBackupDecoder          = "legacy-qbb-v7"
	quickBooksBackupReportBudget     = 1_600_000
	quickBooksBackupRetention        = 24 * time.Hour
)

type quickBooksBackupSource struct {
	UploadID string `json:"upload_id"`
	SHA256   string `json:"sha256"`
	Size     int64  `json:"size_bytes"`
	File     string `json:"file"`
	Decoder  string `json:"decoder"`
}

type quickBooksBackupReport struct {
	Format                backup.Format                `json:"format"`
	Diagnostic            string                       `json:"diagnostic"`
	SourceSHA256          string                       `json:"source_sha256"`
	Decoder               string                       `json:"decoder"`
	CompressedBytes       int64                        `json:"compressed_bytes"`
	ExpandedBytes         int64                        `json:"expanded_bytes,omitempty"`
	ChartDiagnostic       string                       `json:"chart_diagnostic,omitempty"`
	Chart                 *backup.ChartPreview         `json:"chart,omitempty"`
	ChartCreated          int                          `json:"chart_created,omitempty"`
	ChartRestorable       bool                         `json:"chart_restorable,omitempty"`
	Coverage              []quickBooksBackupCoverage   `json:"coverage,omitempty"`
	Lists                 *backup.MAUIListPreview      `json:"lists,omitempty"`
	Directory             *backup.MAUIDirectoryPreview `json:"directory,omitempty"`
	Journal               *backup.MAUIJournalPreview   `json:"journal,omitempty"`
	OpenBalances          *backup.MAUIOpenBalances     `json:"open_balances,omitempty"`
	Inventory             *backup.MAUIInventoryPreview `json:"inventory,omitempty"`
	TrialBalance          *backup.MAUITrialBalance     `json:"trial_balance,omitempty"`
	UnattributedFamilies  []backup.MAUIFamilyCount     `json:"unattributed_families,omitempty"`
	ConfigurationRestored int                          `json:"configuration_restored,omitempty"`
	// History counts the transactions staged for the General ledger step.
	// HistoryDiagnostic says why a decoded backup has no staged history.
	History           *quickBooksBackupHistorySummary `json:"history,omitempty"`
	HistoryDiagnostic string                          `json:"history_diagnostic,omitempty"`
}

// The job collection is private. Only the report is returned by Setup.
type quickBooksBackupStage struct {
	quickBooksBackupReport
	backupDirectoryEvidence
	Accounts              []quickBooksBackupAccount              `json:"staged_accounts,omitempty"`
	Approval              *quickBooksBackupApproval              `json:"chart_approval,omitempty"`
	Applied               *quickBooksBackupApplied               `json:"chart_applied,omitempty"`
	ConfigurationApproval *quickBooksBackupConfigurationApproval `json:"configuration_approval,omitempty"`
	ConfigurationApplied  *quickBooksBackupConfigurationApplied  `json:"configuration_applied,omitempty"`
	HistoryFile           *quickBooksBackupHistoryRef            `json:"history_file,omitempty"`
	HistoryApproval       *quickBooksBackupApproval              `json:"history_approval,omitempty"`
}

func (s *Service) EnqueueQuickBooksBackup(actor *access.Principal, companyID, runID string, fence int, upload *core.Record) (*QuickBooksJobView, error) {
	var view *QuickBooksJobView
	err := s.withQuickBooksBackupRun(actor, companyID, runID, func(tx core.App, run *core.Record) error {
		if run.GetInt("fencing_token") != fence {
			return ErrJobFenced
		}
		existing, err := findQuickBooksBackupJob(tx, run)
		if err != nil {
			return err
		}
		if existing != nil {
			if !quickBooksBackupExpired(existing, time.Now()) {
				return fmt.Errorf("%w: cancel or dismiss the current backup inspection before submitting another", ErrJournalConflict)
			}
			if err := discardQuickBooksBackup(tx, existing); err != nil {
				return err
			}
		}
		if upload.IsNew() || upload.Collection().Name != CollectionQuickBooksUploads ||
			upload.GetString("company") != companyID || upload.GetString("run") != run.Id ||
			upload.GetString("step") != QuickBooksBackupStep {
			return ErrInvalidCommand
		}
		source := quickBooksBackupSource{
			UploadID: upload.Id, SHA256: upload.GetString("sha256"),
			Size: int64(upload.GetInt("size_bytes")), File: upload.GetString("file"), Decoder: quickBooksBackupDecoder,
		}
		receipt, err := jobs.Enqueue(tx, jobs.Job, jobs.Intent{
			CompanyID: companyID, Kind: quickBooksBackupKind, DedupeKey: quickBooksBackupKind + ":" + upload.Id,
			Payload: source,
		})
		if err != nil {
			return err
		}
		job, err := tx.FindRecordById(CollectionJobs, receipt.ID)
		if err != nil {
			return err
		}
		job.Set("run", run.Id)
		job.Set("fencing_token", run.GetInt("fencing_token"))
		job.Set("progress_total", 1)
		if err := tx.Save(job); err != nil {
			return err
		}
		projected := projectQuickBooksJob(job)
		view = &projected
		return nil
	})
	return view, err
}

func (s *Service) QuickBooksBackup(actor *access.Principal, companyID, runID string) (*QuickBooksJobView, error) {
	var view *QuickBooksJobView
	err := s.withQuickBooksBackupRun(actor, companyID, runID, func(tx core.App, run *core.Record) error {
		job, err := findQuickBooksBackupJob(tx, run)
		if err == nil && job != nil && !quickBooksBackupExpired(job, time.Now()) {
			projected := projectQuickBooksJob(job)
			if projected.ProgressDone == 1 {
				var report quickBooksBackupReport
				if err := job.UnmarshalJSONField("result", &report); err != nil {
					return err
				}
				projected.Result, err = json.Marshal(report)
				if err != nil {
					return err
				}
				// Report and source removal commit together. A worker can
				// stop after that commit but before acknowledging the lease.
				projected.Status = JobStatusCompleted
				projected.LastError = ""
			}
			view = &projected
		}
		return err
	})
	return view, err
}

func (s *Service) DismissQuickBooksBackup(actor *access.Principal, companyID, runID, jobID string) error {
	return s.withQuickBooksBackupRun(actor, companyID, runID, func(tx core.App, run *core.Record) error {
		job, err := findQuickBooksBackupJob(tx, run)
		if err != nil {
			return err
		}
		if job == nil || job.Id != jobID {
			return ErrJobNotFound
		}
		return discardQuickBooksBackup(tx, job)
	})
}

func (s *Service) RetryQuickBooksBackup(actor *access.Principal, companyID, runID, jobID string) error {
	return s.withQuickBooksBackupRun(actor, companyID, runID, func(tx core.App, run *core.Record) error {
		job, err := findQuickBooksBackupJob(tx, run)
		if err != nil {
			return err
		}
		if job == nil || job.Id != jobID || quickBooksBackupExpired(job, time.Now()) {
			return ErrJobNotFound
		}
		if job.GetString("status") != JobStatusFailed {
			return fmt.Errorf("%w: only a failed inspection can be retried", ErrJournalConflict)
		}
		return jobs.Replay(tx, jobs.Job, job.Id, func(tx core.App, work jobs.Work) error {
			_, _, err := loadQuickBooksBackupSource(tx, job, work.Payload)
			return err
		})
	})
}

func (s *Service) withQuickBooksBackupRun(actor *access.Principal, companyID, runID string, fn func(core.App, *core.Record) error) error {
	return s.app.RunInTransaction(func(tx core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(tx, actor, companyID, wizardAuthOptions)
		if err != nil {
			return err
		}
		run, err := requireInProgressMigrationRun(tx, tenant.Company.Id)
		if err != nil {
			return err
		}
		if run.Id != runID {
			return ErrJobNotFound
		}
		return fn(tx, run)
	})
}

func findQuickBooksBackupJob(tx core.App, run *core.Record) (*core.Record, error) {
	job, err := tx.FindFirstRecordByFilter(CollectionJobs, "kind = {:kind} && company = {:company} && run = {:run}", dbx.Params{
		"kind": quickBooksBackupKind, "company": run.GetString("company"), "run": run.Id,
	})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return job, err
}

func loadQuickBooksBackupSource(tx core.App, job *core.Record, raw json.RawMessage) (quickBooksBackupSource, *core.Record, error) {
	var source quickBooksBackupSource
	if err := json.Unmarshal(raw, &source); err != nil || source.Size < 1 || source.Size > QuickBooksBackupMaxBytes {
		return source, nil, fmt.Errorf("%w: backup inspection source is unavailable", ErrInvalidCommand)
	}
	// Pending jobs from earlier decoders can be upgraded in place.
	switch source.Decoder {
	case quickBooksBackupDecoder, "legacy-qbb-v6", "legacy-qbb-v5", "legacy-qbb-v4", "legacy-qbb-v3", "legacy-qbb-v2", "legacy-qbb-v1":
	default:
		return source, nil, fmt.Errorf("%w: backup inspection source is unavailable", ErrInvalidCommand)
	}
	upload, err := findQuickBooksBackupUpload(tx, job, source.UploadID)
	if err != nil {
		return source, nil, err
	}
	if upload == nil || upload.GetString("sha256") != source.SHA256 ||
		int64(upload.GetInt("size_bytes")) != source.Size || upload.GetString("file") != source.File {
		return source, nil, fmt.Errorf("%w: backup inspection source has changed", ErrInvalidCommand)
	}
	return source, upload, nil
}

func findQuickBooksBackupUpload(tx core.App, job *core.Record, uploadID string) (*core.Record, error) {
	upload, err := tx.FindFirstRecordByFilter(CollectionQuickBooksUploads,
		"id = {:id} && company = {:company} && run = {:run} && step = {:step}", dbx.Params{
			"id": uploadID, "company": job.GetString("company"), "run": job.GetString("run"), "step": QuickBooksBackupStep,
		})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return upload, err
}

func runBackupForLease(tx core.App, work jobs.Work) (*core.Record, error) {
	job, err := tx.FindRecordById(CollectionJobs, work.ID)
	if err != nil {
		return nil, err
	}
	run, err := findCompanyMigrationRun(tx, work.CompanyID)
	if err != nil {
		return nil, err
	}
	if run == nil || run.Id != job.GetString("run") || job.GetString("company") != work.CompanyID ||
		job.GetString("kind") != quickBooksBackupKind || run.GetString("status") != string(QuickBooksStatusInProgress) ||
		job.GetInt("fencing_token") != run.GetInt("fencing_token") || quickBooksBackupExpired(job, time.Now()) {
		return nil, ErrJobFenced
	}
	return job, nil
}

func (s *Service) runQueuedQuickBooksBackup(parent context.Context, lease *jobs.Lease) error {
	work := lease.Work()
	var source quickBooksBackupSource
	var upload *core.Record
	err := lease.Transaction(func(tx core.App) error {
		job, err := runBackupForLease(tx, work)
		if err != nil {
			return err
		}
		if job.GetInt("progress_done") == 1 {
			return nil // The report was saved before a worker restart.
		}
		source, upload, err = loadQuickBooksBackupSource(tx, job, work.Payload)
		return err
	})
	if errors.Is(err, ErrInvalidCommand) {
		return jobs.ErrPermanent
	}
	if errors.Is(err, ErrJobFenced) {
		return jobs.ErrJobCanceled
	}
	if err == nil && upload == nil {
		return nil
	}
	if err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(parent, 2*time.Minute)
	defer cancel()
	fsys, err := s.app.NewFilesystem()
	if err != nil {
		return errors.New("open backup inspection storage")
	}
	defer fsys.Close()
	fsys.SetContext(ctx)
	reader, err := fsys.GetReader(upload.BaseFilesPath() + "/" + source.File)
	if err != nil {
		return errors.New("open staged backup")
	}
	report, history, readErr := inspectQuickBooksBackup(ctx, reader, source, func() error {
		return lease.Transaction(func(tx core.App) error {
			_, err := runBackupForLease(tx, work)
			return err
		})
	})
	_ = reader.Close()
	if errors.Is(readErr, ErrJobFenced) {
		return jobs.ErrJobCanceled
	}
	if readErr != nil {
		return readErr
	}
	err = lease.Transaction(func(tx core.App) error {
		job, err := runBackupForLease(tx, work)
		if err != nil {
			return err
		}
		_, currentUpload, err := loadQuickBooksBackupSource(tx, job, work.Payload)
		if err != nil {
			return err
		}
		if history != nil {
			if report.HistoryFile, err = stageQuickBooksBackupHistory(tx, job, history); err != nil {
				return err
			}
		}
		job.Set("result", report)
		job.Set("progress_done", 1)
		job.Set("completed_at", time.Now().UTC())
		if err := tx.Save(job); err != nil {
			return err
		}
		return tx.Delete(currentUpload)
	})
	if errors.Is(err, ErrJobFenced) {
		return jobs.ErrJobCanceled
	}
	if errors.Is(err, ErrInvalidCommand) {
		return jobs.ErrPermanent
	}
	return err
}

type quickBooksBackupReader struct {
	ctx       context.Context
	reader    io.Reader
	check     func() error
	nextCheck time.Time
}

func (r *quickBooksBackupReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	if now := time.Now(); !now.Before(r.nextCheck) {
		if err := r.check(); err != nil {
			return 0, err
		}
		r.nextCheck = now.Add(2 * time.Second)
	}
	return r.reader.Read(p)
}

// inspectQuickBooksBackup returns the report and, for a decoded backup, the
// encoded transaction history to stage beside it.
func inspectQuickBooksBackup(ctx context.Context, reader io.Reader, source quickBooksBackupSource, check func() error) (quickBooksBackupStage, []byte, error) {
	bounded := &io.LimitedReader{R: reader, N: source.Size + 1}
	hash := sha256.New()
	src := bufio.NewReader(&quickBooksBackupReader{ctx: ctx, reader: io.TeeReader(bounded, hash), check: check})
	prefix, err := src.Peek(8)
	if err != nil && !errors.Is(err, io.EOF) {
		return quickBooksBackupStage{}, nil, err
	}
	report := quickBooksBackupStage{quickBooksBackupReport: quickBooksBackupReport{
		Format: backup.DetectFormat(prefix), SourceSHA256: source.SHA256, Decoder: quickBooksBackupDecoder, CompressedBytes: source.Size,
		ChartDiagnostic: "chart_unavailable",
	}}
	expanded, output := io.Pipe()
	type chartResult struct {
		preview   backup.ChartPreview
		accounts  []backup.MAUIAccount
		discovery backup.MAUIDiscovery
		history   *backup.MAUITransactionHistory
		err       error
	}
	chartDone := make(chan chartResult, 1)
	go func() {
		var res chartResult
		defer func() {
			// The decoders read untrusted bytes, and the job runner's recover
			// does not cover this goroutine. Report a panic as an invalid chart.
			if r := recover(); r != nil {
				res = chartResult{err: fmt.Errorf("backup decoder panic: %v", r)}
			}
			// If chart parsing stops early, let extraction finish independently.
			_, _ = io.Copy(io.Discard, expanded)
			_ = expanded.Close()
			chartDone <- res
		}()
		res.accounts, res.discovery, res.history, res.err = backup.ReadMAUIInspectionWithHistory(ctx, bufio.NewReaderSize(expanded, 64<<10), quickBooksBackupMaxExpandedBytes)
		if res.err == nil {
			res.preview, res.err = backup.PreviewMAUIChart(ctx, res.accounts)
		}
	}()
	result, err := backup.ExtractLegacy(ctx, src, output, backup.Limits{
		MaxCompressedBytes: QuickBooksBackupMaxBytes, MaxExpandedBytes: quickBooksBackupMaxExpandedBytes,
	})
	_ = output.CloseWithError(err)
	chart := <-chartDone
	switch {
	case err == nil:
		report.Diagnostic = "legacy_header_validated"
		report.Directory = chart.discovery.Directory
		report.ScanLimited = chart.discovery.DirectoryScanLimited
		if report.Directory != nil {
			for _, contact := range report.Directory.Contacts {
				if contact.Role == "job" && contact.ParentID != 0 {
					if report.Parents == nil {
						report.Parents = make(map[uint32]uint32)
					}
					report.Parents[contact.ID] = uint32(contact.ParentID)
				}
			}
		}
		report.ExpandedBytes = result.ExpandedBytes
		report.UnattributedFamilies = chart.discovery.UnattributedFamilies
		if lists := chart.discovery.Lists; len(lists.Terms) != 0 || len(lists.PaymentMethods) != 0 {
			report.Lists = &lists
		}
		switch {
		case errors.Is(chart.err, backup.ErrChartLimit):
			report.ChartDiagnostic = "chart_limit"
		case errors.Is(chart.err, backup.ErrUnsupportedQBW):
			report.ChartDiagnostic = "unsupported_chart"
		case chart.err != nil:
			report.ChartDiagnostic = "invalid_chart"
		case chart.preview.TotalRows == 0:
			report.ChartDiagnostic = "no_accounts"
		default:
			report.ChartDiagnostic = ""
			report.Chart = &chart.preview
			report.Accounts = stageQuickBooksBackupAccounts(chart.accounts)
			report.ChartRestorable = len(report.Accounts) > 0
			if !report.ChartRestorable {
				report.ChartDiagnostic = "restore_limit"
			}
		}
	case errors.Is(err, backup.ErrUnsupportedBackup):
		report.Diagnostic = "unsupported_backup"
	case errors.Is(err, backup.ErrUnsupportedQBW):
		report.Diagnostic = "unsupported_qbw"
	case errors.Is(err, backup.ErrUnrecognizedBackup):
		report.Diagnostic = "unrecognized_backup"
	case errors.Is(err, backup.ErrCorrupt):
		report.Diagnostic = "malformed_backup"
	case errors.Is(err, backup.ErrExpandedLimit), errors.Is(err, backup.ErrCompressedLimit):
		report.Diagnostic = "backup_limit"
	default:
		return quickBooksBackupStage{}, nil, err
	}
	// Early decoder exits still require exact byte identity before publishing a report.
	if _, err := io.Copy(io.Discard, src); err != nil {
		return quickBooksBackupStage{}, nil, err
	}
	if err := ctx.Err(); err != nil {
		return quickBooksBackupStage{}, nil, err
	}
	if bounded.N != 1 || hex.EncodeToString(hash.Sum(nil)) != source.SHA256 {
		return quickBooksBackupStage{}, nil, jobs.ErrPermanent
	}
	if report.Diagnostic == "legacy_header_validated" {
		report.Journal = chart.discovery.Journal
		report.OpenBalances = chart.discovery.OpenBalances
		report.Inventory = chart.discovery.Inventory
		report.TrialBalance = chart.discovery.TrialBalance
	}
	var history []byte
	if report.Diagnostic == "legacy_header_validated" && chart.err == nil {
		history, err = stageableQuickBooksBackupHistory(&report, chart.history)
		if err != nil {
			return quickBooksBackupStage{}, nil, err
		}
	}
	report.Coverage = backupRestoreCoverage(report.ChartRestorable, report.Format, report.Diagnostic, chart.discovery)
	if err := report.fitBudget(); err != nil {
		return quickBooksBackupStage{}, nil, err
	}
	return report, history, nil
}

// stageableQuickBooksBackupHistory sets the report's history summary and
// returns the file to stage. A backup without transactions stages nothing.
func stageableQuickBooksBackupHistory(report *quickBooksBackupStage, history *backup.MAUITransactionHistory) ([]byte, error) {
	if history == nil {
		report.HistoryDiagnostic = "history_limit"
		return nil, nil
	}
	if len(history.Transactions)+len(history.Unreadable) == 0 {
		return nil, nil
	}
	data, err := encodeQuickBooksBackupHistory(history, stageableQuickBooksBackupOpenItems(report.OpenBalances, history), report.SourceSHA256)
	if err != nil {
		return nil, err
	}
	if len(data) > quickBooksBackupHistoryMaxBytes {
		report.HistoryDiagnostic = "history_limit"
		return nil, nil
	}
	summary := summarizeQuickBooksBackupHistory(history)
	report.History = &summary
	return data, nil
}

// Keep the chart and list review data ahead of optional sample rows. The
// existing job budget also leaves room for later chart and list approvals.
func (report *quickBooksBackupStage) fitBudget() error {
	encoded, err := json.Marshal(report)
	if err != nil || len(encoded) <= quickBooksBackupReportBudget {
		return err
	}
	if balances := report.OpenBalances; balances != nil {
		for _, side := range []*backup.MAUIOpenSide{balances.Receivables, balances.Payables} {
			if side != nil && len(side.Documents)+len(side.Unapplied) > 0 {
				side.Documents, side.Unapplied = nil, nil
				balances.SamplesOmitted = true
			}
		}
		encoded, err = json.Marshal(report)
		if err != nil || len(encoded) <= quickBooksBackupReportBudget {
			return err
		}
	}
	if trial := report.TrialBalance; trial != nil && len(trial.Rows) > 0 {
		trial.Rows = nil
		trial.SamplesOmitted = true
		encoded, err = json.Marshal(report)
		if err != nil || len(encoded) <= quickBooksBackupReportBudget {
			return err
		}
	}
	if inventory := report.Inventory; inventory != nil && (len(inventory.Items) > 0 || len(inventory.Movements) > 0) {
		inventory.Items, inventory.Movements = nil, nil
		inventory.SamplesOmitted = true
		encoded, err = json.Marshal(report)
		if err != nil || len(encoded) <= quickBooksBackupReportBudget {
			return err
		}
	}
	if journal := report.Journal; journal != nil {
		journal.Splits.Groups = nil
		journal.Applications.Samples = nil
		journal.SamplesOmitted = true
		encoded, err = json.Marshal(report)
		if err != nil || len(encoded) <= quickBooksBackupReportBudget {
			return err
		}
	}
	// The chart review has its own staged rows. Reduce the Setup sample
	// before making that review unavailable on an exceptionally large report.
	if report.Chart != nil {
		for len(report.Chart.PreviewRows) > 0 {
			report.Chart.PreviewRows = report.Chart.PreviewRows[:len(report.Chart.PreviewRows)/2]
			encoded, err = json.Marshal(report)
			if err != nil || len(encoded) <= quickBooksBackupReportBudget {
				return err
			}
		}
	}
	if report.ChartRestorable {
		report.Accounts = nil
		report.ChartRestorable = false
		report.ChartDiagnostic = "restore_limit"
		for i := range report.Coverage {
			if report.Coverage[i].Class == "accounts" {
				report.Coverage[i].Status = "unresolved"
				break
			}
		}
	}
	encoded, err = json.Marshal(report)
	if err == nil && len(encoded) > quickBooksBackupReportBudget {
		return fmt.Errorf("%w: backup inspection report exceeds storage budget", jobs.ErrPermanent)
	}
	return err
}

func quickBooksBackupExpired(job *core.Record, now time.Time) bool {
	return !job.GetDateTime("created").Time().Add(quickBooksBackupRetention).After(now)
}

// Unlink the inspection from the wizard and scrub the source and report. An
// in-flight lease still owns its bookkeeping and stops at its next fence check.
func discardQuickBooksBackup(tx core.App, job *core.Record) error {
	var source quickBooksBackupSource
	if err := json.Unmarshal([]byte(job.GetString("payload")), &source); err != nil {
		return err
	}
	upload, err := findQuickBooksBackupUpload(tx, job, source.UploadID)
	if err != nil {
		return err
	}
	if upload != nil {
		if err := tx.Delete(upload); err != nil {
			return err
		}
	}
	if err := deleteQuickBooksBackupHistory(tx, job); err != nil {
		return err
	}
	job.Set("run", "")
	job.Set("payload", nil)
	job.Set("result", nil)
	status := job.GetString("status")
	if status == JobStatusQueued || status == JobStatusRunning {
		job.Set("canceled_at", time.Now().UTC())
	}
	if status == JobStatusQueued {
		job.Set("status", JobStatusCanceled)
		job.Set("terminal_at", time.Now().UTC())
	}
	return tx.Save(job)
}

func discardQuickBooksBackupForRun(tx core.App, run *core.Record) error {
	job, err := findQuickBooksBackupJob(tx, run)
	if err != nil || job == nil {
		return err
	}
	return discardQuickBooksBackup(tx, job)
}

func RegisterQuickBooksBackupPrune(app core.App) error {
	prune := func() {
		if err := pruneQuickBooksBackups(app, time.Now()); err != nil {
			app.Logger().Error("QuickBooks backup inspection cleanup failed", "error", err)
		}
	}
	prune()
	return app.Cron().Add("ll_quickbooks_backup_prune", "17 * * * *", prune)
}

func pruneQuickBooksBackups(app core.App, now time.Time) error {
	return app.RunInTransaction(func(tx core.App) error {
		records, err := tx.FindRecordsByFilter(CollectionJobs, "kind = {:kind} && run != '' && created <= {:before}",
			"", 0, 0, dbx.Params{"kind": quickBooksBackupKind, "before": now.UTC().Add(-quickBooksBackupRetention).Format(types.DefaultDateLayout)})
		if err != nil {
			return err
		}
		for _, job := range records {
			if err := discardQuickBooksBackup(tx, job); err != nil {
				return err
			}
		}
		return nil
	})
}
