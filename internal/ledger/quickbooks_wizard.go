package ledger

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"slices"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/audit"
	"github.com/compdani/lineledger/internal/auth"
)

const (
	CollectionDataMigrationRuns = access.CollectionDataMigrationRuns
	CollectionQuickBooksUploads = access.CollectionQuickBooksUploads

	auditResourceMigrationRun      = "data_migration_run"
	auditActionMigrationFinalized  = "quickbooks_migration.finalized"
	auditActionMigrationAbandoned  = "quickbooks_migration.abandoned"
	auditActionMigrationRolledBack = "quickbooks_migration.rolled_back"
)

// QuickBooksMigrationMode identifies which onboarding flow a company is running.
type QuickBooksMigrationMode string

const (
	QuickBooksModeOpeningBalance QuickBooksMigrationMode = "opening_balance"
	QuickBooksModeFullHistory    QuickBooksMigrationMode = "full_history"
)

// QuickBooksMigrationStatus tracks a migration run's lifecycle.
type QuickBooksMigrationStatus string

const (
	QuickBooksStatusInProgress QuickBooksMigrationStatus = "in_progress"
	QuickBooksStatusCompleted  QuickBooksMigrationStatus = "completed"
	QuickBooksStatusAbandoned  QuickBooksMigrationStatus = "abandoned"
)

var (
	openingBalanceSteps = []string{
		"setup",
		"chart_of_accounts",
		"confirm_control_accounts",
		"customers",
		"vendors",
		"items",
		"open_invoices",
		"open_bills",
		"inventory_opening_balance",
		"fixed_assets",
		"trial_balance",
		"review",
	}
	fullHistorySteps = []string{
		"setup",
		"chart_of_accounts",
		"confirm_control_accounts",
		"customers",
		"vendors",
		"general_ledger",
		"open_invoices",
		"open_bills",
		"review",
	}

	wizardAuthOptions = access.CompanyAuthOptions{
		AllowedAudiences: []access.ActorKind{
			access.ActorStaff,
			access.ActorWorker,
		},
		AllSections:          QuickBooksImportSections,
		AllowIncompleteSetup: true,
	}
)

// QuickBooksImportSections are both needed for every part of the import.
// Laravel needs only Settings. An import writes to the whole ledger, so here it
// needs Accounting as well (decided 2026-11-29).
var QuickBooksImportSections = []auth.Section{auth.SectionSettings, auth.SectionAccounting}

// The import commands keep their own machine scopes and company-setup checks.
func quickBooksImportAuthorization(options access.CompanyAuthOptions) access.CompanyAuthOptions {
	options.AllSections = QuickBooksImportSections
	options.AnySection = nil
	return options
}

// StepsForMode returns the 1-indexed ordered step keys for mode.
func StepsForMode(mode QuickBooksMigrationMode) []string {
	if mode == QuickBooksModeFullHistory {
		return slices.Clone(fullHistorySteps)
	}
	return slices.Clone(openingBalanceSteps)
}

// QuickBooksMigrationRun is the serialized wizard state returned to callers.
type QuickBooksMigrationRun struct {
	ID                          string                    `json:"id"`
	Mode                        QuickBooksMigrationMode   `json:"mode"`
	Status                      QuickBooksMigrationStatus `json:"status"`
	ConversionDate              string                    `json:"conversion_date"`
	HistoryStartDate            string                    `json:"history_start_date,omitempty"`
	CurrentStep                 int                       `json:"current_step"`
	StepKey                     string                    `json:"step_key"`
	Steps                       []string                  `json:"steps"`
	FencingToken                int                       `json:"fencing_token"`
	Revision                    int64                     `json:"revision"`
	OpenInvoicesUseOriginalDate bool                      `json:"open_invoices_use_original_date"`
	OpenBillsUseOriginalDate    bool                      `json:"open_bills_use_original_date"`
	AutoCreateAccounts          bool                      `json:"auto_create_accounts"`
	LinkContactNames            bool                      `json:"link_contact_names"`
	ReconstructDocuments        bool                      `json:"reconstruct_documents"`
	SourceFormat                string                    `json:"source_format,omitempty"`
	BackupChartOnly             bool                      `json:"backup_chart_only"`
	StepResults                 map[string]any            `json:"step_results"`
	Fresh                       bool                      `json:"is_fresh"`
	StartedAt                   string                    `json:"started_at,omitempty"`
	CompletedAt                 string                    `json:"completed_at,omitempty"`
}

// QuickBooksMigrationSetupInput updates setup options on an in-progress run.
type QuickBooksMigrationSetupInput struct {
	Mode                        *QuickBooksMigrationMode `json:"mode,omitempty"`
	ConversionDate              *string                  `json:"conversion_date,omitempty"`
	HistoryStartDate            *string                  `json:"history_start_date,omitempty"`
	OpenInvoicesUseOriginalDate *bool                    `json:"open_invoices_use_original_date,omitempty"`
	OpenBillsUseOriginalDate    *bool                    `json:"open_bills_use_original_date,omitempty"`
	AutoCreateAccounts          *bool                    `json:"auto_create_accounts,omitempty"`
	LinkContactNames            *bool                    `json:"link_contact_names,omitempty"`
	ReconstructDocuments        *bool                    `json:"reconstruct_documents,omitempty"`
	SourceFormat                *string                  `json:"source_format,omitempty"`
	// BackupChartOnly restores only the backup's accounts: built-in accounts
	// adopt the backup's matching ones and unused starting accounts go.
	BackupChartOnly *bool `json:"backup_chart_only,omitempty"`
}

// QuickBooksStepBinding binds one wizard step commit to the run's mode, step
// revision, file fingerprint, and normalized options so retries replay the
// original outcome and mismatched payloads fail with ErrJournalConflict.
type QuickBooksStepBinding struct {
	Step             string
	ExpectedRevision int64
	IdempotencyKey   string
	FileSHA256       string
	Options          map[string]any
}

// StartOrResumeQuickBooksMigration mirrors QuickBooksMigrationService::startOrResume.
func (s *Service) StartOrResumeQuickBooksMigration(
	ctx context.Context,
	actor *access.Principal,
	companyID string,
	mode QuickBooksMigrationMode,
	conversionDate string,
) (QuickBooksMigrationRun, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return QuickBooksMigrationRun{}, access.ErrInvalidActor
	}
	if mode != "" && mode != QuickBooksModeOpeningBalance && mode != QuickBooksModeFullHistory {
		return QuickBooksMigrationRun{}, fmt.Errorf("%w: unsupported migration mode %q", ErrInvalidCommand, mode)
	}
	if conversionDate != "" {
		if _, err := ParseDateOnly(strings.TrimSpace(conversionDate)); err != nil {
			return QuickBooksMigrationRun{}, fmt.Errorf("%w: invalid conversion date %q", ErrInvalidCommand, conversionDate)
		}
	}

	var out QuickBooksMigrationRun
	err := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, wizardAuthOptions)
		if err != nil {
			return err
		}
		nowUTC := time.Now().UTC()
		existing, err := findCompanyMigrationRun(txApp, tenant.Company.Id)
		if err != nil {
			return err
		}

		if existing != nil && existing.GetString("status") == string(QuickBooksStatusInProgress) {
			currentMode := QuickBooksMigrationMode(existing.GetString("mode"))
			if mode != "" && mode != currentMode && isMigrationRunFresh(existing) {
				existing.Set("mode", string(mode))
				existing.Set("current_step", 1)
				existing.Set("step_results", map[string]any{})
				existing.Set("revision", existing.GetInt("revision")+1)
				if err := txApp.Save(existing); err != nil {
					return fmt.Errorf("switch migration mode: %w", err)
				}
			}
			out = projectMigrationRun(existing)
			return nil
		}

		chosenMode := mode
		if chosenMode == "" {
			chosenMode = QuickBooksModeOpeningBalance
		}
		chosenDate := strings.TrimSpace(conversionDate)
		if chosenDate == "" {
			chosenDate = defaultConversionDate(tenant.Company, nowUTC)
		}

		if existing != nil {
			existing.Set("status", string(QuickBooksStatusInProgress))
			existing.Set("mode", string(chosenMode))
			existing.Set("conversion_date", chosenDate)
			existing.Set("current_step", 1)
			existing.Set("step_results", map[string]any{})
			existing.Set("started_at", nowUTC)
			existing.Set("fencing_token", existing.GetInt("fencing_token")+1)
			existing.Set("completed_at", "")
			existing.Set("revision", existing.GetInt("revision")+1)
			if err := txApp.Save(existing); err != nil {
				return fmt.Errorf("restart migration run: %w", err)
			}
			out = projectMigrationRun(existing)
			return nil
		}

		col, err := txApp.FindCollectionByNameOrId(CollectionDataMigrationRuns)
		if err != nil {
			return fmt.Errorf("load %s collection: %w", CollectionDataMigrationRuns, err)
		}
		rec := core.NewRecord(col)
		rec.Set("company", tenant.Company.Id)
		rec.Set("status", string(QuickBooksStatusInProgress))
		rec.Set("mode", string(chosenMode))
		rec.Set("conversion_date", chosenDate)
		rec.Set("current_step", 1)
		rec.Set("revision", 1)
		rec.Set("open_invoices_use_original_date", true)
		rec.Set("open_bills_use_original_date", true)
		rec.Set("auto_create_accounts", false)
		rec.Set("link_contact_names", true)
		rec.Set("reconstruct_documents", false)
		rec.Set("source_format", "csv")
		rec.Set("step_results", map[string]any{})
		rec.Set("started_at", nowUTC)
		if err := txApp.Save(rec); err != nil {
			return fmt.Errorf("create migration run: %w", err)
		}
		out = projectMigrationRun(rec)
		return nil
	})
	if err != nil {
		return QuickBooksMigrationRun{}, err
	}
	return out, nil
}

// UpdateQuickBooksMigrationSetup updates options on the company's in-progress run.
func (s *Service) UpdateQuickBooksMigrationSetup(
	ctx context.Context,
	actor *access.Principal,
	companyID string,
	input QuickBooksMigrationSetupInput,
) (QuickBooksMigrationRun, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return QuickBooksMigrationRun{}, access.ErrInvalidActor
	}
	var out QuickBooksMigrationRun
	err := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, wizardAuthOptions)
		if err != nil {
			return err
		}
		run, err := requireInProgressMigrationRun(txApp, tenant.Company.Id)
		if err != nil {
			return err
		}

		if input.Mode != nil {
			m := *input.Mode
			if m != QuickBooksModeOpeningBalance && m != QuickBooksModeFullHistory {
				return fmt.Errorf("%w: unsupported migration mode %q", ErrInvalidCommand, m)
			}
			if string(m) != run.GetString("mode") {
				if !isMigrationRunFresh(run) {
					return fmt.Errorf("%w: cannot switch migration mode after steps have been committed", ErrJournalConflict)
				}
				run.Set("mode", string(m))
				run.Set("current_step", 1)
				run.Set("step_results", map[string]any{})
			}
		}
		if input.ConversionDate != nil {
			d := strings.TrimSpace(*input.ConversionDate)
			if d != "" {
				if _, err := ParseDateOnly(d); err != nil {
					return fmt.Errorf("%w: invalid conversion date %q", ErrInvalidCommand, d)
				}
			}
			run.Set("conversion_date", d)
		}
		if input.HistoryStartDate != nil {
			d := strings.TrimSpace(*input.HistoryStartDate)
			if d != "" {
				if _, err := ParseDateOnly(d); err != nil {
					return fmt.Errorf("%w: invalid history start date %q", ErrInvalidCommand, d)
				}
			}
			run.Set("history_start_date", d)
		}
		if input.OpenInvoicesUseOriginalDate != nil {
			run.Set("open_invoices_use_original_date", *input.OpenInvoicesUseOriginalDate)
		}
		if input.OpenBillsUseOriginalDate != nil {
			run.Set("open_bills_use_original_date", *input.OpenBillsUseOriginalDate)
		}
		if input.AutoCreateAccounts != nil {
			run.Set("auto_create_accounts", *input.AutoCreateAccounts)
		}
		if input.LinkContactNames != nil {
			run.Set("link_contact_names", *input.LinkContactNames)
		}
		if input.ReconstructDocuments != nil {
			run.Set("reconstruct_documents", *input.ReconstructDocuments)
		}
		if input.SourceFormat != nil {
			sf := strings.TrimSpace(*input.SourceFormat)
			if sf != "" && sf != "csv" && sf != "iif" {
				return fmt.Errorf("%w: unsupported source format %q", ErrInvalidCommand, sf)
			}
			run.Set("source_format", sf)
		}

		var setupExtra map[string]any
		if input.BackupChartOnly != nil {
			setupExtra = map[string]any{"backup_chart_only": *input.BackupChartOnly}
		}
		markQuickBooksStepDone(run, "setup", setupExtra)
		run.Set("revision", run.GetInt("revision")+1)
		if err := txApp.Save(run); err != nil {
			return fmt.Errorf("update migration setup: %w", err)
		}
		out = projectMigrationRun(run)
		return nil
	})
	if err != nil {
		return QuickBooksMigrationRun{}, err
	}
	return out, nil
}

// JumpToQuickBooksMigrationStep moves current_step (clamped to [1, lastStep])
// without clearing any committed step results.
func (s *Service) JumpToQuickBooksMigrationStep(
	ctx context.Context,
	actor *access.Principal,
	companyID string,
	step int,
) (QuickBooksMigrationRun, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return QuickBooksMigrationRun{}, access.ErrInvalidActor
	}
	var out QuickBooksMigrationRun
	err := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, wizardAuthOptions)
		if err != nil {
			return err
		}
		run, err := requireInProgressMigrationRun(txApp, tenant.Company.Id)
		if err != nil {
			return err
		}
		steps := StepsForMode(QuickBooksMigrationMode(run.GetString("mode")))
		clamped := max(1, min(step, len(steps)))
		run.Set("current_step", clamped)
		if err := txApp.Save(run); err != nil {
			return fmt.Errorf("jump migration step: %w", err)
		}
		out = projectMigrationRun(run)
		return nil
	})
	if err != nil {
		return QuickBooksMigrationRun{}, err
	}
	return out, nil
}

// SkipQuickBooksMigrationStep records an optional step skip and advances by 1
// without losing prior step results.
func (s *Service) SkipQuickBooksMigrationStep(
	ctx context.Context,
	actor *access.Principal,
	companyID string,
	stepKey string,
) (QuickBooksMigrationRun, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return QuickBooksMigrationRun{}, access.ErrInvalidActor
	}
	var out QuickBooksMigrationRun
	err := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, wizardAuthOptions)
		if err != nil {
			return err
		}
		run, err := requireInProgressMigrationRun(txApp, tenant.Company.Id)
		if err != nil {
			return err
		}
		steps := StepsForMode(QuickBooksMigrationMode(run.GetString("mode")))
		idx := slices.Index(steps, stepKey)
		if idx < 0 || stepKey == "setup" || stepKey == "review" {
			return fmt.Errorf("%w: step %q cannot be skipped in mode %q", ErrInvalidCommand, stepKey, run.GetString("mode"))
		}
		results := decodeStepResults(run)
		if existing, ok := results[stepKey].(map[string]any); !ok || existing["committed_at"] == nil {
			results[stepKey] = map[string]any{
				"skipped":    true,
				"skipped_at": time.Now().UTC().Format(time.RFC3339),
			}
		}
		run.Set("step_results", results)
		run.Set("current_step", min(idx+2, len(steps)))
		run.Set("revision", run.GetInt("revision")+1)
		if err := txApp.Save(run); err != nil {
			return fmt.Errorf("skip migration step: %w", err)
		}
		out = projectMigrationRun(run)
		return nil
	})
	if err != nil {
		return QuickBooksMigrationRun{}, err
	}
	return out, nil
}

// CommitQuickBooksStepBound executes fn under a strict idempotency binding over
// (company, mode, step, expected_revision, file_sha256, options). Replaying the
// same IdempotencyKey with the same binding returns the original stored JSON
// outcome without re-running fn; replaying with a different fingerprint,
// options, mode, or step fails with ErrJournalConflict.
func (s *Service) CommitQuickBooksStepBound(
	ctx context.Context,
	actor *access.Principal,
	companyID string,
	binding QuickBooksStepBinding,
	fn func(txApp core.App, tenant *access.AuthorizedTenant, run *core.Record) (any, error),
) (rawResult json.RawMessage, replayed bool, err error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return nil, false, access.ErrInvalidActor
	}
	idemKey := strings.TrimSpace(binding.IdempotencyKey)
	if idemKey == "" || len(idemKey) > maxIdempotencyKeyRunes || strings.ContainsAny(idemKey, "\r\n\x00") {
		return nil, false, fmt.Errorf("%w: valid idempotency key is required for step commit", ErrInvalidCommand)
	}
	if binding.Step == "" || fn == nil {
		return nil, false, fmt.Errorf("%w: step and commit callback are required", ErrInvalidCommand)
	}

	txErr := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, wizardAuthOptions)
		if err != nil {
			return err
		}
		run, err := findCompanyMigrationRun(txApp, tenant.Company.Id)
		if err != nil {
			return err
		}
		if run == nil {
			return fmt.Errorf("%w: no QuickBooks migration run found", ErrJournalNotFound)
		}

		mode := run.GetString("mode")
		reqHash, err := hashQuickBooksStepBinding(tenant.Company.Id, mode, binding)
		if err != nil {
			return err
		}

		op := "qb_step:" + binding.Step
		existingRaw, found, err := lookupQuickBooksCommandResult(txApp, tenant.Company.Id, tenant.Principal.ActorID, op, idemKey, reqHash)
		if err != nil {
			return err
		}
		if found {
			rawResult = existingRaw
			replayed = true
			return nil
		}

		if run.GetString("status") != string(QuickBooksStatusInProgress) {
			return fmt.Errorf("%w: migration run is not in progress", ErrJournalConflict)
		}
		if binding.ExpectedRevision > 0 && int64(run.GetInt("revision")) != binding.ExpectedRevision {
			return fmt.Errorf("%w: stale migration run revision", ErrJournalConflict)
		}

		outcome, err := fn(txApp, tenant, run)
		if err != nil {
			return err
		}

		encoded, err := json.Marshal(outcome)
		if err != nil {
			return fmt.Errorf("encode step commit outcome: %w", err)
		}
		var stepPayload map[string]any
		_ = json.Unmarshal(encoded, &stepPayload)
		if stepPayload == nil {
			stepPayload = map[string]any{}
		}
		stepPayload["committed_at"] = time.Now().UTC().Format(time.RFC3339)
		if binding.FileSHA256 != "" {
			stepPayload["file_sha256"] = binding.FileSHA256
		}

		results := decodeStepResults(run)
		results[binding.Step] = stepPayload
		run.Set("step_results", results)
		run.Set("revision", run.GetInt("revision")+1)
		if err := txApp.Save(run); err != nil {
			return fmt.Errorf("persist step commit result: %w", err)
		}

		if err := saveQuickBooksCommandResult(txApp, tenant.Company.Id, tenant.Principal.ActorID, op, idemKey, reqHash, encoded); err != nil {
			return err
		}

		rawResult = encoded
		return nil
	})
	if txErr != nil {
		return nil, false, txErr
	}
	return rawResult, replayed, nil
}

// FinalizeQuickBooksMigration completes the migration run and applies the mode's
// book lock rule: opening_balance always locks at conversion_date; full_history
// leaves books open unless lockBooks is true and history_start_date is set.
func (s *Service) FinalizeQuickBooksMigration(
	ctx context.Context,
	actor *access.Principal,
	companyID string,
	lockBooks bool,
) (QuickBooksMigrationRun, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return QuickBooksMigrationRun{}, access.ErrInvalidActor
	}
	var out QuickBooksMigrationRun
	err := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, wizardAuthOptions)
		if err != nil {
			return err
		}
		run, err := requireInProgressMigrationRun(txApp, tenant.Company.Id)
		if err != nil {
			return err
		}

		nowUTC := time.Now().UTC()
		mode := QuickBooksMigrationMode(run.GetString("mode"))
		appliedLockDate := ""
		if mode == QuickBooksModeOpeningBalance {
			if conv := strings.TrimSpace(run.GetString("conversion_date")); conv != "" {
				tenant.Company.Set("lock_date", conv)
				if err := txApp.Save(tenant.Company); err != nil {
					return fmt.Errorf("lock company at conversion date: %w", err)
				}
				appliedLockDate = conv
			}
		} else if lockBooks {
			if start := strings.TrimSpace(run.GetString("history_start_date")); start != "" {
				tenant.Company.Set("lock_date", start)
				if err := txApp.Save(tenant.Company); err != nil {
					return fmt.Errorf("lock company at history start date: %w", err)
				}
				appliedLockDate = start
			}
		}

		if err := discardQuickBooksBackupForRun(txApp, run); err != nil {
			return err
		}
		run.Set("status", string(QuickBooksStatusCompleted))
		run.Set("completed_at", nowUTC)
		run.Set("revision", run.GetInt("revision")+1)
		if err := txApp.Save(run); err != nil {
			return fmt.Errorf("finalize migration run: %w", err)
		}

		if err := writeMigrationAuditRow(txApp, tenant, nowUTC, auditActionMigrationFinalized, run.Id, map[string]any{
			"mode":      string(mode),
			"lock_date": appliedLockDate,
		}); err != nil {
			return err
		}

		out = projectMigrationRun(run)
		return nil
	})
	if err != nil {
		return QuickBooksMigrationRun{}, err
	}
	return out, nil
}

// RollbackQuickBooksFullHistory hard-deletes ONLY replay-owned journal entries
// (source_external_id != ”) and their lines for this company, recomputes
// affected account balance caches from remaining posted lines so non-replay
// work stays intact, clears step_results["general_ledger"], and appends a
// chained audit row. It is repeat-safe.
func (s *Service) RollbackQuickBooksFullHistory(
	ctx context.Context,
	actor *access.Principal,
	companyID string,
) (int64, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return 0, access.ErrInvalidActor
	}
	var removed int64
	err := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, wizardAuthOptions)
		if err != nil {
			return err
		}
		run, err := requireInProgressMigrationRun(txApp, tenant.Company.Id)
		if err != nil {
			return err
		}
		if QuickBooksMigrationMode(run.GetString("mode")) != QuickBooksModeFullHistory {
			return fmt.Errorf("%w: rollback is only supported for full_history runs", ErrInvalidCommand)
		}
		if strings.TrimSpace(tenant.Company.GetString("lock_date")) != "" {
			return fmt.Errorf("%w: cannot roll back while company is locked", ErrPeriodLocked)
		}
		removed, err = rollbackFullHistoryInTx(txApp, tenant, run, time.Now().UTC())
		return err
	})
	if err != nil {
		return 0, err
	}
	return removed, nil
}

// AbandonQuickBooksMigration ends an in-progress migration run. Opening-balance
// runs preserve already-committed steps; full-history runs roll back all
// replay-owned journals and rebuild affected account balances before marking
// the run abandoned.
func (s *Service) AbandonQuickBooksMigration(
	ctx context.Context,
	actor *access.Principal,
	companyID string,
) (QuickBooksMigrationRun, int64, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return QuickBooksMigrationRun{}, 0, access.ErrInvalidActor
	}
	var (
		out     QuickBooksMigrationRun
		removed int64
	)
	err := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, wizardAuthOptions)
		if err != nil {
			return err
		}
		run, err := requireInProgressMigrationRun(txApp, tenant.Company.Id)
		if err != nil {
			return err
		}
		nowUTC := time.Now().UTC()
		mode := QuickBooksMigrationMode(run.GetString("mode"))

		if mode == QuickBooksModeFullHistory {
			if strings.TrimSpace(tenant.Company.GetString("lock_date")) != "" {
				return fmt.Errorf("%w: cannot abandon full-history import while company is locked", ErrPeriodLocked)
			}
			var err error
			removed, err = rollbackFullHistoryInTx(txApp, tenant, run, nowUTC)
			if err != nil {
				return err
			}
		}

		if err := discardQuickBooksBackupForRun(txApp, run); err != nil {
			return err
		}
		run.Set("status", string(QuickBooksStatusAbandoned))
		run.Set("completed_at", nowUTC)
		run.Set("revision", run.GetInt("revision")+1)
		if err := txApp.Save(run); err != nil {
			return fmt.Errorf("abandon migration run: %w", err)
		}

		if err := writeMigrationAuditRow(txApp, tenant, nowUTC, auditActionMigrationAbandoned, run.Id, map[string]any{
			"mode":                    string(mode),
			"removed_journal_entries": removed,
		}); err != nil {
			return err
		}

		out = projectMigrationRun(run)
		return nil
	})
	if err != nil {
		return QuickBooksMigrationRun{}, 0, err
	}
	return out, removed, nil
}

func rollbackFullHistoryInTx(txApp core.App, tenant *access.AuthorizedTenant, run *core.Record, nowUTC time.Time) (int64, error) {
	var count int64
	if err := txApp.DB().NewQuery(`
		SELECT COUNT(*)
		FROM ` + CollectionJournalEntries + `
		WHERE company = {:company}
		  AND source_external_id != ''
	`).Bind(dbx.Params{"company": tenant.Company.Id}).Row(&count); err != nil {
		return 0, fmt.Errorf("count replay journal entries: %w", err)
	}

	var affectedAccountRows []struct {
		AccountID string `db:"account"`
	}
	if count > 0 {
		if err := txApp.DB().NewQuery(`
			SELECT DISTINCT jl.account AS account
			FROM ` + CollectionJournalLines + ` jl
			INNER JOIN ` + CollectionJournalEntries + ` je ON je.id = jl.journal_entry
			WHERE je.company = {:company}
			  AND je.source_external_id != ''
		`).Bind(dbx.Params{"company": tenant.Company.Id}).All(&affectedAccountRows); err != nil {
			return 0, fmt.Errorf("find affected rollback accounts: %w", err)
		}

		if err := deleteReconstructedDocumentsInTx(txApp, tenant.Company.Id); err != nil {
			return 0, err
		}

		if _, err := txApp.DB().NewQuery(`
			DELETE FROM ` + CollectionJournalLines + `
			WHERE journal_entry IN (
				SELECT id FROM ` + CollectionJournalEntries + `
				WHERE company = {:company}
				  AND source_external_id != ''
			)
		`).Bind(dbx.Params{"company": tenant.Company.Id}).Execute(); err != nil {
			return 0, fmt.Errorf("delete replay journal lines: %w", err)
		}

		if _, err := txApp.DB().NewQuery(`
			DELETE FROM ` + CollectionJournalEntries + `
			WHERE company = {:company}
			  AND source_external_id != ''
		`).Bind(dbx.Params{"company": tenant.Company.Id}).Execute(); err != nil {
			return 0, fmt.Errorf("delete replay journal entries: %w", err)
		}

		for _, row := range affectedAccountRows {
			if err := recomputeAccountBalanceInTx(txApp, tenant.Company.Id, row.AccountID); err != nil {
				return 0, err
			}
		}
	}

	results := decodeStepResults(run)
	delete(results, "general_ledger")
	run.Set("step_results", results)
	run.Set("revision", run.GetInt("revision")+1)
	if err := discardQuickBooksBackupForRun(txApp, run); err != nil {
		return 0, err
	}
	run.Set("fencing_token", run.GetInt("fencing_token")+1)
	if err := txApp.Save(run); err != nil {
		return 0, fmt.Errorf("clear general_ledger step result: %w", err)
	}
	if err := cancelActiveRunJobsInTx(txApp, tenant.Company.Id, run.Id, nowUTC, "fenced by full-history rollback"); err != nil {
		return 0, err
	}

	if err := writeMigrationAuditRow(txApp, tenant, nowUTC, auditActionMigrationRolledBack, run.Id, map[string]any{
		"removed_journal_entries": count,
		"recomputed_accounts":     len(affectedAccountRows),
	}); err != nil {
		return 0, err
	}
	return count, nil
}

func recomputeAccountBalanceInTx(txApp core.App, companyID, accountRecordID string) error {
	acc, err := txApp.FindRecordById(CollectionAccounts, accountRecordID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		return fmt.Errorf("load account %s for recompute: %w", accountRecordID, err)
	}
	if acc.GetString("company") != companyID {
		return nil
	}

	var rows []struct {
		DebitCents  int64 `db:"debit_cents"`
		CreditCents int64 `db:"credit_cents"`
	}
	if err := txApp.DB().NewQuery(`
		SELECT
			CAST(debit_cents AS INTEGER) AS debit_cents,
			CAST(credit_cents AS INTEGER) AS credit_cents
		FROM ` + CollectionJournalLines + `
		WHERE company = {:company}
		  AND account = {:account}
		  AND is_posted = true
	`).Bind(dbx.Params{
		"company": companyID,
		"account": accountRecordID,
	}).All(&rows); err != nil {
		return fmt.Errorf("read posted lines for account %s: %w", accountRecordID, err)
	}

	totalDebit := new(big.Int)
	totalCredit := new(big.Int)
	for _, r := range rows {
		totalDebit.Add(totalDebit, big.NewInt(r.DebitCents))
		totalCredit.Add(totalCredit, big.NewInt(r.CreditCents))
	}
	net := new(big.Int).Sub(totalDebit, totalCredit)
	if strings.TrimSpace(acc.GetString("normal_balance")) == normalBalanceCredit {
		net.Neg(net)
	}
	if !withinSafeSigned(net) {
		return ErrAmountRange
	}
	acc.Set("balance_cents", net.Int64())
	if err := txApp.Save(acc); err != nil {
		return fmt.Errorf("save recomputed balance for account %s: %w", accountRecordID, err)
	}
	return nil
}

func findCompanyMigrationRun(txApp core.App, companyID string) (*core.Record, error) {
	rec, err := txApp.FindFirstRecordByFilter(
		CollectionDataMigrationRuns,
		"company = {:company}",
		dbx.Params{"company": companyID},
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("lookup data migration run: %w", err)
	}
	return rec, nil
}

func requireInProgressMigrationRun(txApp core.App, companyID string) (*core.Record, error) {
	run, err := findCompanyMigrationRun(txApp, companyID)
	if err != nil {
		return nil, err
	}
	if run == nil {
		return nil, fmt.Errorf("%w: no migration run found for company", ErrJournalNotFound)
	}
	if run.GetString("status") != string(QuickBooksStatusInProgress) {
		return nil, fmt.Errorf("%w: migration run is not in progress", ErrJournalConflict)
	}
	return run, nil
}

// markQuickBooksStepDone records a step of the run's mode as committed,
// replacing an earlier skip. The caller saves the run.
func markQuickBooksStepDone(run *core.Record, step string, extra map[string]any) {
	if !slices.Contains(StepsForMode(QuickBooksMigrationMode(run.GetString("mode"))), step) {
		return
	}
	results := decodeStepResults(run)
	entry := map[string]any{}
	if existing, ok := results[step].(map[string]any); ok && existing["skipped"] == nil {
		for key, value := range existing {
			entry[key] = value
		}
	}
	for key, value := range extra {
		entry[key] = value
	}
	entry["committed_at"] = time.Now().UTC().Format(time.RFC3339)
	results[step] = entry
	run.Set("step_results", results)
}

func decodeStepResults(run *core.Record) map[string]any {
	raw := strings.TrimSpace(run.GetString("step_results"))
	if raw == "" || raw == "null" {
		return map[string]any{}
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(raw), &m); err != nil || m == nil {
		return map[string]any{}
	}
	return m
}

func isMigrationRunFresh(run *core.Record) bool {
	for k, v := range decodeStepResults(run) {
		if k == "setup" {
			continue
		}
		if obj, ok := v.(map[string]any); ok {
			if _, committed := obj["committed_at"]; committed {
				return false
			}
		}
	}
	return true
}

func projectMigrationRun(run *core.Record) QuickBooksMigrationRun {
	mode := QuickBooksMigrationMode(run.GetString("mode"))
	steps := StepsForMode(mode)
	stepNum := run.GetInt("current_step")
	stepKey := "unknown"
	if stepNum >= 1 && stepNum <= len(steps) {
		stepKey = steps[stepNum-1]
	}
	return QuickBooksMigrationRun{
		ID:                          run.Id,
		Mode:                        mode,
		Status:                      QuickBooksMigrationStatus(run.GetString("status")),
		ConversionDate:              run.GetString("conversion_date"),
		HistoryStartDate:            run.GetString("history_start_date"),
		CurrentStep:                 stepNum,
		StepKey:                     stepKey,
		Steps:                       steps,
		Revision:                    int64(run.GetInt("revision")),
		FencingToken:                run.GetInt("fencing_token"),
		OpenInvoicesUseOriginalDate: run.GetBool("open_invoices_use_original_date"),
		OpenBillsUseOriginalDate:    run.GetBool("open_bills_use_original_date"),
		AutoCreateAccounts:          run.GetBool("auto_create_accounts"),
		LinkContactNames:            run.GetBool("link_contact_names"),
		ReconstructDocuments:        run.GetBool("reconstruct_documents"),
		SourceFormat:                run.GetString("source_format"),
		BackupChartOnly:             quickBooksBackupChartOnly(run),
		StepResults:                 decodeStepResults(run),
		Fresh:                       isMigrationRunFresh(run),
		StartedAt:                   run.GetString("started_at"),
		CompletedAt:                 run.GetString("completed_at"),
	}
}

func defaultConversionDate(company *core.Record, nowUTC time.Time) string {
	fyStart := company.GetInt("fiscal_year_start_month")
	if fyStart < 1 || fyStart > 12 {
		fyStart = 1
	}
	today := companyToday(company, nowUTC)
	todayTime, err := time.Parse(time.DateOnly, string(today))
	if err != nil {
		todayTime = nowUTC
	}
	endMonth := fyStart - 1
	if endMonth == 0 {
		endMonth = 12
	}
	year := todayTime.Year()
	// Last day of endMonth = day 0 of endMonth+1.
	candidate := time.Date(year, time.Month(endMonth+1), 0, 0, 0, 0, 0, time.UTC)
	if candidate.After(todayTime) {
		candidate = time.Date(year-1, time.Month(endMonth+1), 0, 0, 0, 0, 0, time.UTC)
	}
	return candidate.Format(time.DateOnly)
}

func hashQuickBooksStepBinding(companyID, mode string, b QuickBooksStepBinding) (string, error) {
	payload := map[string]any{
		"company_id":  companyID,
		"mode":        mode,
		"step":        b.Step,
		"file_sha256": b.FileSHA256,
		"options":     b.Options,
	}
	encoded, err := json.Marshal(payload)
	if err != nil {
		return "", fmt.Errorf("marshal step binding: %w", err)
	}
	sum := sha256.Sum256(encoded)
	return hex.EncodeToString(sum[:]), nil
}

func lookupQuickBooksCommandResult(txApp core.App, companyID, actorID, operation, key, requestHash string) (json.RawMessage, bool, error) {
	rec, err := txApp.FindFirstRecordByFilter(
		CollectionCommandResults,
		"company = {:company} && actor_id = {:actor_id} && operation = {:operation} && key = {:key}",
		dbx.Params{
			"company":   companyID,
			"actor_id":  actorID,
			"operation": operation,
			"key":       key,
		},
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, false, nil
		}
		return nil, false, fmt.Errorf("lookup step command receipt: %w", err)
	}
	if rec.GetString("request_hash") != requestHash {
		return nil, false, fmt.Errorf("%w: idempotency key already used with a different step file or options", ErrJournalConflict)
	}
	return json.RawMessage(rec.GetString("result")), true, nil
}

func saveQuickBooksCommandResult(txApp core.App, companyID, actorID, operation, key, requestHash string, raw json.RawMessage) error {
	col, err := txApp.FindCollectionByNameOrId(CollectionCommandResults)
	if err != nil {
		return fmt.Errorf("load %s collection: %w", CollectionCommandResults, err)
	}
	rec := core.NewRecord(col)
	rec.Set("company", companyID)
	rec.Set("actor_id", actorID)
	rec.Set("operation", operation)
	rec.Set("key", key)
	rec.Set("request_hash", requestHash)
	rec.Set("result", raw)
	if err := txApp.Save(rec); err != nil {
		return fmt.Errorf("save step command receipt: %w", err)
	}
	return nil
}

func writeMigrationAuditRow(txApp core.App, tenant *access.AuthorizedTenant, nowUTC time.Time, action, resourceID string, payload map[string]any) error {
	actorCollection := strings.TrimSpace(tenant.Principal.Collection)
	if actorCollection == "" {
		actorCollection = string(tenant.Principal.Kind)
	}
	err := audit.Append(txApp, audit.Event{
		RequestDetails:  tenant.Principal.AuditRequest,
		CompanyID:       tenant.Company.Id,
		ActorCollection: actorCollection,
		ActorID:         tenant.Principal.ActorID,
		Action:          action,
		ResourceType:    auditResourceMigrationRun,
		ResourceID:      resourceID,
		OccurredAt:      nowUTC,
		Payload:         boundAuditPayload(payload),
	})
	if err != nil {
		return fmt.Errorf("append migration audit row: %w", err)
	}
	return nil
}
