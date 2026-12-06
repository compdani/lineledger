package ledger

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/audit"
	"github.com/compdani/lineledger/internal/jobs"
	"github.com/compdani/lineledger/internal/quickbooks"
)

const (
	CollectionJobs = access.CollectionJobs

	QuickBooksJobKindReplay = "quickbooks_full_history_replay"

	// QuickBooksReplayQueueKind is the one durable pool handler that executes
	// queued QuickBooks general-ledger replays. The ll_jobs record the wizard
	// polls stays a separate row so its progress is not confused with the
	// worker lease.
	QuickBooksReplayQueueKind = "quickbooks.replay"

	// QuickBooksReplayTimeout matches ReplayGeneralLedgerImport::$timeout.
	QuickBooksReplayTimeout = 3600 * time.Second

	JobStatusQueued    = "queued"
	JobStatusRunning   = "running"
	JobStatusCompleted = "completed"
	JobStatusFailed    = "failed"
	JobStatusCanceled  = "canceled"

	defaultJobMaxAttempts = 3
)

var (
	// ErrJobNotFound is returned when a background job does not exist in the
	// caller's authorized company.
	ErrJobNotFound = errors.New("background job not found")

	// ErrJobFenced is returned when a migration run's fencing token advanced
	// (for example, due to full-history rollback or abandon) so a worker must
	// stop immediately without writing further ledger rows.
	ErrJobFenced = errors.New("background job fenced by newer migration state")
)

// QuickBooksReplayJobPayload identifies staged tenant uploads and replay
// options for a durable background QuickBooks General Ledger replay job.
type QuickBooksReplayJobPayload struct {
	UploadIDs            []string `json:"upload_ids"`
	AccountTypesUploadID string   `json:"account_types_upload_id,omitempty"`
	SourceFormat         string   `json:"source_format"`
	AutoCreateAccounts   bool     `json:"auto_create_accounts"`
	LinkContactNames     bool     `json:"link_contact_names"`
	ReconstructDocuments bool     `json:"reconstruct_documents"`
	// BackupJobID replays the transaction history staged by this run's
	// backup inspection instead of uploaded Journal files.
	BackupJobID string `json:"backup_job_id,omitempty"`
}

type quickBooksReplayQueuePayload struct {
	JobID string `json:"job_id"`
}

// QuickBooksJobView is the JSON projection of a durable ll_jobs record.
type QuickBooksJobView struct {
	ID            string          `json:"id"`
	RunID         string          `json:"run_id"`
	Kind          string          `json:"kind"`
	Status        string          `json:"status"`
	FencingToken  int             `json:"fencing_token"`
	ProgressTotal int             `json:"progress_total"`
	ProgressDone  int             `json:"progress_done"`
	Attempts      int             `json:"attempts"`
	MaxAttempts   int             `json:"max_attempts"`
	LastError     string          `json:"last_error,omitempty"`
	Result        json.RawMessage `json:"result,omitempty"`
	StartedAt     string          `json:"started_at,omitempty"`
	CompletedAt   string          `json:"completed_at,omitempty"`
	CanceledAt    string          `json:"canceled_at,omitempty"`
	Created       string          `json:"created"`
	Updated       string          `json:"updated"`
}

// QuickBooksHandlers registers replay and read-only backup inspection with the
// application's durable worker pool.
func (s *Service) QuickBooksHandlers() []jobs.Handler {
	return []jobs.Handler{{
		Queue:  jobs.Job,
		Serial: true,
		Kind:   QuickBooksReplayQueueKind,
		Run:    s.runQueuedQuickBooksReplay,
	}, {
		Queue:  jobs.Job,
		Serial: true,
		Kind:   quickBooksBackupKind,
		Run:    s.runQueuedQuickBooksBackup,
	}}
}

// EnqueueQuickBooksReplayJob validates that all referenced staged uploads belong
// to companyID and, in the same transaction as the job record, enqueues the one
// durable pool handler that will execute it.
func (s *Service) EnqueueQuickBooksReplayJob(
	ctx context.Context,
	actor *access.Principal,
	companyID string,
	payload QuickBooksReplayJobPayload,
) (QuickBooksJobView, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return QuickBooksJobView{}, access.ErrInvalidActor
	}
	payload.BackupJobID = strings.TrimSpace(payload.BackupJobID)
	if payload.BackupJobID != "" {
		if len(payload.UploadIDs) != 0 || payload.AccountTypesUploadID != "" {
			return QuickBooksJobView{}, fmt.Errorf("%w: replay either a backup or uploaded files, not both", ErrInvalidCommand)
		}
		// The backup import links restored records exactly and never
		// creates accounts.
		payload.SourceFormat = quickBooksBackupReplayFormat
		payload.AutoCreateAccounts = false
		payload.LinkContactNames = true
		payload.ReconstructDocuments = true
	} else if len(payload.UploadIDs) == 0 {
		return QuickBooksJobView{}, fmt.Errorf("%w: at least one staged upload_id is required", ErrInvalidCommand)
	}
	format := strings.ToLower(strings.TrimSpace(payload.SourceFormat))
	if payload.BackupJobID != "" {
		format = quickBooksBackupReplayFormat
	}
	if format == "" {
		format = "csv"
	}
	if format != "csv" && format != "iif" && format != quickBooksBackupReplayFormat {
		return QuickBooksJobView{}, fmt.Errorf("%w: unsupported source_format %q", ErrInvalidCommand, payload.SourceFormat)
	}
	payload.SourceFormat = format

	var view QuickBooksJobView
	err := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, wizardAuthOptions)
		if err != nil {
			return err
		}
		if strings.TrimSpace(tenant.Company.GetString("lock_date")) != "" {
			return fmt.Errorf("%w: company books are locked", ErrPeriodLocked)
		}
		run, err := requireInProgressMigrationRun(txApp, tenant.Company.Id)
		if err != nil {
			return err
		}
		if QuickBooksMigrationMode(run.GetString("mode")) != QuickBooksModeFullHistory {
			return fmt.Errorf("%w: background general-ledger replay requires full_history mode", ErrInvalidCommand)
		}

		if payload.BackupJobID != "" {
			if _, _, err := findQuickBooksBackupHistoryJob(txApp, run, payload.BackupJobID); err != nil {
				return err
			}
		}
		// Bind staged files to the active run and their assigned import steps.
		for _, id := range payload.UploadIDs {
			rec, err := txApp.FindFirstRecordByFilter(
				CollectionQuickBooksUploads,
				"id = {:id} && company = {:company} && run = {:run} && step = {:step}",
				dbx.Params{"id": strings.TrimSpace(id), "company": tenant.Company.Id, "run": run.Id, "step": "general_ledger"},
			)
			if err != nil || rec == nil {
				return fmt.Errorf("%w: staged upload %q not found", ErrInvalidCommand, id)
			}
		}
		if tid := strings.TrimSpace(payload.AccountTypesUploadID); tid != "" {
			rec, err := txApp.FindFirstRecordByFilter(
				CollectionQuickBooksUploads,
				"id = {:id} && company = {:company} && run = {:run} && (step = 'chart_of_accounts' || step = 'general_ledger')",
				dbx.Params{"id": tid, "company": tenant.Company.Id, "run": run.Id},
			)
			if err != nil || rec == nil {
				return fmt.Errorf("%w: staged account types upload %q not found", ErrInvalidCommand, tid)
			}
		}

		col, err := txApp.FindCollectionByNameOrId(CollectionJobs)
		if err != nil {
			return fmt.Errorf("find %s collection: %w", CollectionJobs, err)
		}
		job := core.NewRecord(col)
		job.Set("company", tenant.Company.Id)
		job.Set("run", run.Id)
		if tenant.Principal.Kind == access.ActorStaff {
			job.Set("requested_by", tenant.Principal.ActorID)
		}
		job.Set("kind", QuickBooksJobKindReplay)
		job.Set("status", JobStatusQueued)
		job.Set("fencing_token", run.GetInt("fencing_token"))
		job.Set("payload", payload)
		job.Set("progress_total", 0)
		job.Set("progress_done", 0)
		job.Set("attempts", 0)
		job.Set("max_attempts", defaultJobMaxAttempts)
		if err := txApp.Save(job); err != nil {
			return fmt.Errorf("enqueue replay job: %w", err)
		}
		if err := setReplayStepStatus(txApp, run, job.Id, "queued", 0, nil); err != nil {
			return err
		}
		if err := appendReplayAudit(txApp, tenant.Principal, tenant.Company.Id, run.Id, "quickbooks.replay_started", map[string]any{
			"job_id": job.Id, "status": JobStatusQueued, "attempts": 0,
		}); err != nil {
			return err
		}
		if _, err := jobs.Enqueue(txApp, jobs.Job, jobs.Intent{
			CompanyID:   tenant.Company.Id,
			Kind:        QuickBooksReplayQueueKind,
			DedupeKey:   quickBooksReplayDedupeKey(job.Id),
			Payload:     quickBooksReplayQueuePayload{JobID: job.Id},
			MaxAttempts: defaultJobMaxAttempts,
		}); err != nil {
			return fmt.Errorf("enqueue durable replay work: %w", err)
		}
		view = projectQuickBooksJob(job)
		return nil
	})
	if err != nil {
		return QuickBooksJobView{}, err
	}
	return view, nil
}

// GetQuickBooksJob returns the company-scoped projection of a background job.
func (s *Service) GetQuickBooksJob(
	ctx context.Context,
	actor *access.Principal,
	companyID string,
	jobID string,
) (QuickBooksJobView, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return QuickBooksJobView{}, access.ErrInvalidActor
	}
	var view QuickBooksJobView
	err := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, wizardAuthOptions)
		if err != nil {
			return err
		}
		job, err := findQuickBooksJob(txApp, tenant.Company.Id, jobID)
		if err != nil {
			return err
		}
		view = projectQuickBooksJob(job)
		return nil
	})
	if err != nil {
		return QuickBooksJobView{}, err
	}
	return view, nil
}

func quickBooksReplayDedupeKey(jobID string) string {
	return "quickbooks.replay:" + strings.TrimSpace(jobID)
}

func findQuickBooksJob(txApp core.App, companyID, jobID string) (*core.Record, error) {
	job, err := txApp.FindFirstRecordByFilter(
		CollectionJobs,
		"id = {:id} && company = {:company} && kind = {:kind}",
		dbx.Params{"id": strings.TrimSpace(jobID), "company": companyID, "kind": QuickBooksJobKindReplay},
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrJobNotFound
	}
	if err != nil {
		return nil, err
	}
	return job, nil
}

func (s *Service) runQueuedQuickBooksReplay(parent context.Context, lease *jobs.Lease) error {
	if s == nil || s.app == nil || s.authorizer == nil || lease == nil {
		return access.ErrInvalidActor
	}
	var payload quickBooksReplayQueuePayload
	if err := json.Unmarshal(lease.Work().Payload, &payload); err != nil || strings.TrimSpace(payload.JobID) == "" {
		return jobs.ErrPermanent
	}
	ctx, cancel := context.WithTimeout(parent, QuickBooksReplayTimeout)
	defer cancel()

	var actor *access.Principal
	if err := lease.TransactionAsWorker(func(_ core.App, principal *access.Principal) error {
		actor = principal
		return nil
	}); err != nil {
		return err
	}
	if actor == nil {
		return access.ErrInvalidActor
	}
	return s.executeQuickBooksReplayJob(ctx, actor, lease, strings.TrimSpace(payload.JobID))
}

// executeQuickBooksReplayJob is the one replay executor. The durable pool lease
// owns the attempt; every posting transaction rechecks both the QuickBooks job
// status (so a cancel stops before the next commit) and the pool lease.
func (s *Service) executeQuickBooksReplayJob(
	ctx context.Context,
	actor *access.Principal,
	lease *jobs.Lease,
	jobID string,
) error {
	companyID := lease.Work().CompanyID
	var (
		runID        string
		fencingToken int
		stagePayload QuickBooksReplayJobPayload
		uploadRecs   []*core.Record
		typeHintRec  *core.Record
		backupJob    *core.Record
		backupStage  quickBooksBackupStage
		alreadyDone  bool
	)

	claimErr := lease.Transaction(func(txApp core.App) error {
		job, err := findQuickBooksJob(txApp, companyID, jobID)
		if err != nil {
			return err
		}
		switch job.GetString("status") {
		case JobStatusCompleted, JobStatusCanceled:
			alreadyDone = true
			return nil
		}
		runID = job.GetString("run")
		fencingToken = job.GetInt("fencing_token")
		run, err := txApp.FindRecordById(CollectionDataMigrationRuns, runID)
		if err != nil || run == nil ||
			run.GetString("status") != string(QuickBooksStatusInProgress) ||
			run.GetInt("fencing_token") != fencingToken {
			nowUTC := time.Now().UTC()
			job.Set("status", JobStatusCanceled)
			job.Set("canceled_at", nowUTC)
			job.Set("last_error", ErrJobFenced.Error())
			if err := txApp.Save(job); err != nil {
				return fmt.Errorf("mark fenced job canceled: %w", err)
			}
			if run != nil {
				_ = setReplayStepStatus(txApp, run, job.Id, "canceled", 0, map[string]any{
					"message": ErrJobFenced.Error(),
				})
				_ = appendReplayAudit(txApp, actor, companyID, run.Id, "quickbooks.replay_canceled", map[string]any{
					"job_id": job.Id, "status": JobStatusCanceled, "reason": ErrJobFenced.Error(),
				})
			}
			alreadyDone = true
			return nil
		}
		rawPayload := job.GetString("payload")
		if err := json.Unmarshal([]byte(rawPayload), &stagePayload); err != nil {
			return fmt.Errorf("%w: corrupt job payload: %v", ErrInvalidCommand, err)
		}
		if stagePayload.BackupJobID != "" {
			backupJob, backupStage, err = findQuickBooksBackupHistoryJob(txApp, run, stagePayload.BackupJobID)
			if err != nil {
				return err
			}
		}
		uploadRecs = make([]*core.Record, 0, len(stagePayload.UploadIDs))
		for _, uid := range stagePayload.UploadIDs {
			rec, err := txApp.FindFirstRecordByFilter(
				CollectionQuickBooksUploads,
				"id = {:id} && company = {:company} && run = {:run} && step = 'general_ledger'",
				dbx.Params{"id": uid, "company": companyID, "run": runID},
			)
			if err != nil || rec == nil {
				return fmt.Errorf("%w: staged upload %q missing", ErrInvalidCommand, uid)
			}
			uploadRecs = append(uploadRecs, rec)
		}
		if stagePayload.AccountTypesUploadID != "" {
			rec, err := txApp.FindFirstRecordByFilter(
				CollectionQuickBooksUploads,
				"id = {:id} && company = {:company} && run = {:run} && (step = 'chart_of_accounts' || step = 'general_ledger')",
				dbx.Params{"id": stagePayload.AccountTypesUploadID, "company": companyID, "run": runID},
			)
			if err != nil || rec == nil {
				return fmt.Errorf("%w: staged account types upload missing", ErrInvalidCommand)
			}
			typeHintRec = rec
		}

		attempt := job.GetInt("attempts") + 1
		job.Set("status", JobStatusRunning)
		job.Set("worker_id", "jobs:"+lease.Work().ID)
		job.Set("attempts", attempt)
		job.Set("started_at", time.Now().UTC())
		job.Set("last_error", "")
		if err := txApp.Save(job); err != nil {
			return fmt.Errorf("claim replay job: %w", err)
		}
		if err := setReplayStepStatus(txApp, run, job.Id, "running", 0, map[string]any{"attempts": attempt}); err != nil {
			return err
		}
		return appendReplayAudit(txApp, actor, companyID, run.Id, "quickbooks.replay_started", map[string]any{
			"job_id": job.Id, "status": JobStatusRunning, "attempts": attempt,
		})
	})
	if claimErr != nil {
		// A malformed or missing staged input is not transient.
		if errors.Is(claimErr, ErrInvalidCommand) || errors.Is(claimErr, ErrJobNotFound) {
			_ = s.failQueuedQuickBooksReplay(lease, actor, jobID, claimErr, nil)
			return jobs.ErrPermanent
		}
		return claimErr
	}
	if alreadyDone {
		return nil
	}

	// Read and parse staged files outside every write transaction.
	fsys, err := s.app.NewFilesystem()
	if err != nil {
		return s.failQueuedQuickBooksReplay(lease, actor, jobID, fmt.Errorf("open filesystem: %w", err), nil)
	}
	defer fsys.Close()

	readUploadBytes := func(rec *core.Record) ([]byte, error) {
		key := rec.BaseFilesPath() + "/" + rec.GetString("file")
		rc, err := fsys.GetReader(key)
		if err != nil {
			return nil, fmt.Errorf("open staged file %s: %w", rec.Id, err)
		}
		defer rc.Close()
		return io.ReadAll(rc)
	}

	rawFiles := make([][]byte, 0, len(uploadRecs))
	for _, rec := range uploadRecs {
		b, err := readUploadBytes(rec)
		if err != nil {
			return s.failQueuedQuickBooksReplay(lease, actor, jobID, err, nil)
		}
		rawFiles = append(rawFiles, b)
	}

	hints := quickbooks.TypeHints{
		ByCode: make(map[string]quickbooks.Subtype),
		ByName: make(map[string]quickbooks.Subtype),
	}
	if stagePayload.AutoCreateAccounts {
		if stagePayload.SourceFormat == "iif" {
			for _, data := range rawFiles {
				if iifTypes, err := quickbooks.ParseIIFAccountTypes(bytes.NewReader(data)); err == nil {
					for k, v := range iifTypes {
						if _, exists := hints.ByName[k]; !exists {
							hints.ByName[k] = v
						}
					}
				}
			}
		} else if typeHintRec != nil {
			if b, err := readUploadBytes(typeHintRec); err == nil {
				if parsedHints, err := quickbooks.ParseTypeHints(bytes.NewReader(b)); err == nil {
					hints = parsedHints
				}
			}
		}
	}

	sources := make([]QuickBooksReplaySource, 0, len(rawFiles)+1)
	var backupPlan *quickBooksBackupReplay
	if backupJob != nil {
		history, err := loadQuickBooksBackupHistory(ctx, s.app, backupJob)
		if err != nil {
			return s.failQueuedQuickBooksReplay(lease, actor, jobID, err, nil)
		}
		plan, err := planQuickBooksBackupReplay(ctx, s.app, companyID, backupStage, history)
		if err != nil {
			return s.failQueuedQuickBooksReplay(lease, actor, jobID, err, nil)
		}
		backupPlan = &plan
		sources = append(sources, quickBooksBackupReplaySource(plan))
	}
	for _, data := range rawFiles {
		buf := data
		if stagePayload.SourceFormat == "iif" {
			sources = append(sources, func() (QuickBooksTransactionStream, error) {
				return quickbooks.NewIIFReader(bytes.NewReader(buf))
			})
		} else {
			sources = append(sources, func() (QuickBooksTransactionStream, error) {
				return quickbooks.NewJournalCSVReader(bytes.NewReader(buf))
			})
		}
	}

	checkFence := func(txApp core.App) error {
		if err := lease.Check(txApp); err != nil {
			return err
		}
		run, err := txApp.FindRecordById(CollectionDataMigrationRuns, runID)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return ErrJobFenced
			}
			return err
		}
		if run.GetString("status") != string(QuickBooksStatusInProgress) ||
			run.GetInt("fencing_token") != fencingToken {
			return ErrJobFenced
		}
		job, err := txApp.FindRecordById(CollectionJobs, jobID)
		if err != nil || job.GetString("status") != JobStatusRunning {
			return ErrJobFenced
		}
		return nil
	}

	opts := QuickBooksReplayOptions{
		AutoCreateAccounts:   stagePayload.AutoCreateAccounts,
		LinkContactNames:     stagePayload.LinkContactNames,
		ReconstructDocuments: stagePayload.ReconstructDocuments,
		BackupDocuments:      backupPlan != nil,
		TypeHints:            hints,
		CheckFence:           checkFence,
		OnProgress: func(committed int) {
			_ = lease.Transaction(func(txApp core.App) error {
				job, err := txApp.FindRecordById(CollectionJobs, jobID)
				if err != nil || job == nil || job.GetString("status") != JobStatusRunning {
					return nil
				}
				job.Set("progress_done", committed)
				if err := txApp.Save(job); err != nil {
					return err
				}
				run, err := txApp.FindRecordById(CollectionDataMigrationRuns, runID)
				if err != nil || run == nil {
					return nil
				}
				return setReplayStepStatus(txApp, run, jobID, "running", committed, nil)
			})
		},
	}

	replayRes, replayErr := s.CommitQuickBooksReplay(ctx, actor, companyID, sources, opts)
	if replayErr == nil && backupPlan != nil {
		backupPlan.describe(&replayRes)
	}
	if replayErr != nil {
		if errors.Is(replayErr, jobs.ErrLeaseLost) {
			return replayErr
		}
		if errors.Is(replayErr, ErrJobFenced) {
			return s.cancelFencedQuickBooksReplay(lease, actor, jobID, runID)
		}
		if errors.Is(replayErr, context.DeadlineExceeded) {
			return s.failQueuedQuickBooksReplay(lease, actor, jobID,
				fmt.Errorf("replay timed out after %d seconds", int(QuickBooksReplayTimeout/time.Second)), nil)
		}
		return s.failQueuedQuickBooksReplay(lease, actor, jobID, replayErr, nil)
	}

	// Laravel treats a run that committed nothing and reported errors as a real
	// failure the user must fix; other diagnostics are warnings beside the
	// transactions that did commit.
	if replayRes.Summary.Committed == 0 && replayRes.HasErrors() {
		return s.failQueuedQuickBooksReplay(lease, actor, jobID,
			fmt.Errorf("%w: no transactions were committed", ErrInvalidCommand), &replayRes)
	}

	if stagePayload.ReconstructDocuments && replayRes.Summary.DocumentsCreated > 0 {
		if _, err := s.BackfillQuickBooksControlContacts(ctx, actor, companyID); err != nil {
			return s.failQueuedQuickBooksReplay(lease, actor, jobID, err, &replayRes)
		}
	}

	var finishErr error
	finishErr = lease.Transaction(func(txApp core.App) error {
		if err := checkFence(txApp); err != nil {
			return err
		}
		job, err := txApp.FindRecordById(CollectionJobs, jobID)
		if err != nil {
			return err
		}
		nowUTC := time.Now().UTC()
		// Laravel reports processed rows, so a resumed run includes the rows it
		// recognised as already committed rather than stopping short of 100%.
		processed := replayRes.Summary.Committed + replayRes.Summary.SkippedDuplicate
		job.Set("status", JobStatusCompleted)
		job.Set("progress_total", replayRes.Summary.Transactions)
		job.Set("progress_done", processed)
		job.Set("result", replayRes)
		job.Set("completed_at", nowUTC)
		job.Set("last_error", "")
		if err := txApp.Save(job); err != nil {
			return fmt.Errorf("complete replay job: %w", err)
		}

		run, err := txApp.FindRecordById(CollectionDataMigrationRuns, runID)
		if err == nil && run != nil {
			if err := setReplayStepStatus(txApp, run, job.Id, "done", processed, map[string]any{
				"committed_at": nowUTC.Format(time.RFC3339),
				"summary":      replayRes.Summary,
				"warnings":     replayRes.Errors,
			}); err != nil {
				return fmt.Errorf("record general_ledger step result: %w", err)
			}
			if err := appendReplayAudit(txApp, actor, companyID, run.Id, "quickbooks.replay_completed", map[string]any{
				"job_id": job.Id, "status": JobStatusCompleted,
				"committed": replayRes.Summary.Committed,
				"skipped":   replayRes.Summary.SkippedDuplicate,
			}); err != nil {
				return err
			}
		}
		return nil
	})
	if finishErr != nil {
		if errors.Is(finishErr, jobs.ErrLeaseLost) {
			return finishErr
		}
		if errors.Is(finishErr, ErrJobFenced) {
			return s.cancelFencedQuickBooksReplay(lease, actor, jobID, runID)
		}
		return finishErr
	}

	s.cleanupQuickBooksUploads(uploadRecs, typeHintRec)
	return nil
}

// cancelFencedQuickBooksReplay marks a replay canceled when its run or job was
// fenced. The staged files stay in place so the user can start the replay
// again; the run remains in progress and the general_ledger step is open.
func (s *Service) cancelFencedQuickBooksReplay(lease *jobs.Lease, actor *access.Principal, jobID, runID string) error {
	err := lease.Transaction(func(txApp core.App) error {
		job, err := txApp.FindRecordById(CollectionJobs, jobID)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return nil
			}
			return err
		}
		if status := job.GetString("status"); status == JobStatusCompleted || status == JobStatusCanceled {
			return nil
		}
		nowUTC := time.Now().UTC()
		job.Set("status", JobStatusCanceled)
		job.Set("canceled_at", nowUTC)
		job.Set("last_error", ErrJobFenced.Error())
		if err := txApp.Save(job); err != nil {
			return err
		}
		if runID != "" {
			if run, err := txApp.FindRecordById(CollectionDataMigrationRuns, runID); err == nil && run != nil {
				if err := setReplayStepStatus(txApp, run, job.Id, "canceled", 0, map[string]any{
					"message": "Replay canceled.",
				}); err != nil {
					return err
				}
				return appendReplayAudit(txApp, actor, lease.Work().CompanyID, run.Id, "quickbooks.replay_canceled", map[string]any{
					"job_id": job.Id, "status": JobStatusCanceled, "reason": "fenced",
				})
			}
		}
		return nil
	})
	if errors.Is(err, jobs.ErrLeaseLost) {
		return err
	}
	return nil
}

func (s *Service) failQueuedQuickBooksReplay(
	lease *jobs.Lease,
	actor *access.Principal,
	jobID string,
	runErr error,
	result *QuickBooksReplayResult,
) error {
	message := runErr.Error()
	if len(message) > 4000 {
		message = message[:4000]
	}
	err := lease.Transaction(func(txApp core.App) error {
		job, err := txApp.FindRecordById(CollectionJobs, jobID)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return nil
			}
			return err
		}
		status := job.GetString("status")
		if status == JobStatusCompleted || status == JobStatusCanceled {
			return nil
		}
		job.Set("status", JobStatusFailed)
		job.Set("last_error", message)
		if result != nil {
			job.Set("result", result)
		}
		if err := txApp.Save(job); err != nil {
			return err
		}
		runID := job.GetString("run")
		if runID == "" {
			return nil
		}
		run, err := txApp.FindRecordById(CollectionDataMigrationRuns, runID)
		if err != nil || run == nil {
			return nil
		}
		extra := map[string]any{"message": message, "progress": 0}
		if result != nil {
			extra["errors"] = result.Errors
			extra["summary"] = result.Summary
		}
		if err := setReplayStepStatus(txApp, run, job.Id, "failed", 0, extra); err != nil {
			return err
		}
		return appendReplayAudit(txApp, actor, lease.Work().CompanyID, run.Id, "quickbooks.replay_failed", map[string]any{
			"job_id": job.Id, "status": JobStatusFailed, "error": message,
		})
	})
	if err != nil {
		return err
	}
	return runErr
}

func setReplayStepStatus(txApp core.App, run *core.Record, jobID, status string, progress int, extra map[string]any) error {
	if run == nil {
		return nil
	}
	results := decodeStepResults(run)
	entry := map[string]any{}
	if existing, ok := results["general_ledger"].(map[string]any); ok {
		for key, value := range existing {
			entry[key] = value
		}
	}
	entry["job_id"] = jobID
	entry["status"] = status
	entry["progress"] = progress
	for key, value := range extra {
		entry[key] = value
	}
	if status == "canceled" || status == "failed" {
		entry["committed_at"] = ""
	}
	results["general_ledger"] = entry
	run.Set("step_results", results)
	run.Set("revision", run.GetInt("revision")+1)
	return txApp.Save(run)
}

func appendReplayAudit(txApp core.App, actor *access.Principal, companyID, runID, action string, payload map[string]any) error {
	if actor == nil {
		return access.ErrInvalidActor
	}
	actorCollection := strings.TrimSpace(actor.Collection)
	if actorCollection == "" {
		actorCollection = string(actor.Kind)
	}
	err := audit.Append(txApp, audit.Event{
		RequestDetails:  actor.AuditRequest,
		CompanyID:       companyID,
		ActorCollection: actorCollection,
		ActorID:         actor.ActorID,
		Action:          action,
		ResourceType:    auditResourceMigrationRun,
		ResourceID:      runID,
		OccurredAt:      time.Now().UTC(),
		Payload:         boundAuditPayload(payload),
	})
	if err != nil {
		return fmt.Errorf("append replay audit row: %w", err)
	}
	return nil
}

func (s *Service) cleanupQuickBooksUploads(uploads []*core.Record, accountTypes *core.Record) {
	for _, rec := range append(append([]*core.Record(nil), uploads...), accountTypes) {
		if rec == nil || rec.Id == "" {
			continue
		}
		if err := s.app.Delete(rec); err != nil {
			s.app.Logger().Warn("delete staged QuickBooks upload", "upload", rec.Id, "error", err)
		}
	}
}

// CancelQuickBooksReplayJob marks a queued or running replay job canceled. A
// queued replay never executes; a running worker notices inside its next write
// transaction and stops before that commit. The run and staged files stay in a
// state that lets the user start again, and nothing is left "running".
func (s *Service) CancelQuickBooksReplayJob(ctx context.Context, actor *access.Principal, companyID, jobID string) (QuickBooksJobView, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return QuickBooksJobView{}, access.ErrInvalidActor
	}
	var view QuickBooksJobView
	err := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, wizardAuthOptions)
		if err != nil {
			return err
		}
		job, err := findQuickBooksJob(txApp, tenant.Company.Id, jobID)
		if err != nil {
			return err
		}
		switch job.GetString("status") {
		case JobStatusQueued, JobStatusRunning:
		default:
			view = projectQuickBooksJob(job)
			return nil
		}
		nowUTC := time.Now().UTC()
		job.Set("status", JobStatusCanceled)
		job.Set("canceled_at", nowUTC)
		job.Set("last_error", "canceled by operator")
		if err := txApp.Save(job); err != nil {
			return fmt.Errorf("cancel replay job: %w", err)
		}
		if runID := job.GetString("run"); runID != "" {
			if run, err := txApp.FindRecordById(CollectionDataMigrationRuns, runID); err == nil && run != nil {
				if err := setReplayStepStatus(txApp, run, job.Id, "canceled", 0, map[string]any{
					"message": "Replay canceled by operator.",
				}); err != nil {
					return err
				}
				if err := appendReplayAudit(txApp, tenant.Principal, tenant.Company.Id, run.Id, "quickbooks.replay_canceled", map[string]any{
					"job_id": job.Id, "status": JobStatusCanceled, "reason": "operator",
				}); err != nil {
					return err
				}
			}
		}
		view = projectQuickBooksJob(job)
		return nil
	})
	return view, err
}

func cancelActiveRunJobsInTx(txApp core.App, companyID, runID string, nowUTC time.Time, reason string) error {
	active, err := txApp.FindRecordsByFilter(
		CollectionJobs,
		"company = {:company} && run = {:run} && kind = {:kind} && (status = 'queued' || status = 'running')",
		"",
		100,
		0,
		dbx.Params{"company": companyID, "run": runID, "kind": QuickBooksJobKindReplay},
	)
	if err != nil {
		return fmt.Errorf("load active jobs to fence: %w", err)
	}
	for _, job := range active {
		job.Set("status", JobStatusCanceled)
		job.Set("canceled_at", nowUTC)
		job.Set("last_error", reason)
		if err := txApp.Save(job); err != nil {
			return fmt.Errorf("cancel fenced job %s: %w", job.Id, err)
		}
	}
	return nil
}

func projectQuickBooksJob(rec *core.Record) QuickBooksJobView {
	var resRaw json.RawMessage
	if raw := strings.TrimSpace(rec.GetString("result")); raw != "" && raw != "null" {
		resRaw = json.RawMessage(raw)
	}
	return QuickBooksJobView{
		ID:            rec.Id,
		RunID:         rec.GetString("run"),
		Kind:          rec.GetString("kind"),
		Status:        rec.GetString("status"),
		FencingToken:  rec.GetInt("fencing_token"),
		ProgressTotal: rec.GetInt("progress_total"),
		ProgressDone:  rec.GetInt("progress_done"),
		Attempts:      rec.GetInt("attempts"),
		MaxAttempts:   rec.GetInt("max_attempts"),
		LastError:     rec.GetString("last_error"),
		Result:        resRaw,
		StartedAt:     rec.GetString("started_at"),
		CompletedAt:   rec.GetString("completed_at"),
		CanceledAt:    rec.GetString("canceled_at"),
		Created:       rec.GetString("created"),
		Updated:       rec.GetString("updated"),
	}
}
