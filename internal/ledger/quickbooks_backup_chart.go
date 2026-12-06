package ledger

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/audit"
	"github.com/compdani/lineledger/internal/quickbooks"
	"github.com/compdani/lineledger/internal/quickbooks/backup"
)

// Leave space in the private job result for its Setup report and chart receipt.
const quickBooksBackupChartBytes = 1_200_000

type quickBooksBackupAccount struct {
	ID       uint32 `json:"id"`
	ParentID uint32 `json:"parent_id,omitempty"`
	Number   string `json:"number,omitempty"`
	Name     string `json:"name"`
	TypeCode uint8  `json:"type_code"`
	// Accounts QuickBooks remembers for reconciliation adjustments on this
	// account. Staged only when the referenced account is in the backup.
	ServiceChargeID uint32 `json:"service_charge_id,omitempty"`
	InterestID      uint32 `json:"interest_id,omitempty"`
}

type QuickBooksBackupChartRow struct {
	quickBooksBackupAccount
	Path       string `json:"path"`
	NativeType string `json:"native_type,omitempty"`
	Exclusion  string `json:"exclusion,omitempty"`
}

type QuickBooksBackupChartReview struct {
	Rows        []QuickBooksBackupChartRow `json:"rows"`
	Destination string                     `json:"destination"`
	SelectedIDs []uint32                   `json:"selected_ids,omitempty"`
}

type QuickBooksBackupChartRequest struct {
	Fence       int      `json:"fencing_token"`
	SourceHash  string   `json:"source_sha256"`
	SelectedIDs []uint32 `json:"selected_ids"`
	Approval    string   `json:"approval,omitempty"`
	Destination string   `json:"destination,omitempty"`
}

type QuickBooksBackupChartPlan struct {
	Approval    string                `json:"approval,omitempty"`
	Destination string                `json:"destination"`
	Result      QuickBooksChartResult `json:"result"`
}

type quickBooksBackupApproval struct {
	Actor       string   `json:"actor"`
	Token       string   `json:"token"`
	Selection   string   `json:"selection"`
	SelectedIDs []uint32 `json:"selected_ids,omitempty"`
}

type quickBooksBackupApplied struct {
	quickBooksBackupApproval
	Summary QuickBooksChartSummary `json:"summary"`
}

type quickBooksBackupAccountReference struct {
	SourceSHA256   string `json:"sha256"`
	SourceID       uint32 `json:"id"`
	SourceParentID uint32 `json:"parent_id,omitempty"`
	SourceTypeCode uint8  `json:"type_code"`
	// Backup IDs of the reconciliation adjustment accounts. They are resolved
	// through the same backup's audit references when reconciliation starts.
	ServiceChargeID uint32 `json:"service_charge_id,omitempty"`
	InterestID      uint32 `json:"interest_id,omitempty"`
}

type quickBooksBackupChartOptions struct {
	selected       map[int]bool
	sourceAccounts map[int]quickBooksBackupAccount
	sourceHash     string
	applied        map[int]string

	// chartOnly replaces the starting chart: built-in accounts adopt the
	// backup's matching accounts and unused starting accounts are removed.
	chartOnly bool
	// keepOpeningEquity keeps Opening Balance Equity, which the opening
	// balance steps post against, when the backup has none.
	keepOpeningEquity bool
}

func (restore *quickBooksBackupChartOptions) reference(row int) *quickBooksBackupAccountReference {
	source := restore.sourceAccounts[row]
	return &quickBooksBackupAccountReference{
		SourceSHA256: restore.sourceHash, SourceID: source.ID,
		SourceParentID: source.ParentID, SourceTypeCode: source.TypeCode,
		ServiceChargeID: source.ServiceChargeID, InterestID: source.InterestID,
	}
}

func (r QuickBooksChartResult) hasBackupChartChanges() bool {
	if r.Summary.WouldCreate > 0 || r.Summary.LinkedExisting > 0 {
		return true
	}
	for _, row := range r.Starter {
		if row.Action == QuickBooksStarterRemoved || row.Action == QuickBooksStarterAdopted || row.NewCode != "" {
			return true
		}
	}
	return false
}

func stageQuickBooksBackupAccounts(accounts []backup.MAUIAccount) []quickBooksBackupAccount {
	if len(accounts) > QuickBooksChartMaxRows {
		return nil
	}
	known := make(map[uint32]bool, len(accounts))
	for _, account := range accounts {
		known[account.ID] = true
	}
	reference := func(id uint16) uint32 {
		if id == 0 || !known[uint32(id)] {
			return 0
		}
		return uint32(id)
	}
	rows := make([]quickBooksBackupAccount, 0, len(accounts))
	for _, account := range accounts {
		row := quickBooksBackupAccount{
			ID: account.ID, ParentID: uint32(account.ParentID), Number: account.Number, Name: account.Name, TypeCode: account.TypeCode,
		}
		if native := account.NativeType(); native == "BANK" || native == "CCARD" {
			row.ServiceChargeID = reference(account.ServiceChargeID)
			row.InterestID = reference(account.InterestID)
		}
		rows = append(rows, row)
	}
	encoded, err := json.Marshal(rows)
	if err != nil || len(encoded) > quickBooksBackupChartBytes {
		return nil
	}
	pathBytes := 0
	for _, row := range quickBooksBackupChartRows(rows) {
		pathBytes += len(row.Path)
		if pathBytes > 6<<20 {
			return nil
		}
	}
	return rows
}

// Walk the validated hierarchy in parent-first order. The ordinal used by
// the chart planner is also the ordinal shown in the restore review.
func quickBooksBackupChartRows(accounts []quickBooksBackupAccount) []QuickBooksBackupChartRow {
	byID := make(map[uint32]quickBooksBackupAccount, len(accounts))
	for _, account := range accounts {
		byID[account.ID] = account
	}

	rows := make([]QuickBooksBackupChartRow, 0, len(accounts))
	index := make(map[uint32]int, len(accounts))
	pathCounts := make(map[string]int, len(accounts))
	codeCounts := make(map[string]int, len(accounts))
	var appendRow func(quickBooksBackupAccount)
	appendRow = func(account quickBooksBackupAccount) {
		if _, seen := index[account.ID]; seen {
			return
		}
		row := QuickBooksBackupChartRow{
			quickBooksBackupAccount: account,
			Path:                    strings.TrimSpace(account.Name),
			NativeType:              (backup.MAUIAccount{TypeCode: account.TypeCode}).NativeType(),
		}
		if account.ParentID != 0 {
			appendRow(byID[account.ParentID])
			row.Path = rows[index[account.ParentID]].Path + ":" + row.Path
		}
		pathCounts[strings.ToLower(row.Path)]++
		codeCounts[strings.ToLower(strings.TrimSpace(row.Number))]++
		index[row.ID] = len(rows)
		rows = append(rows, row)
	}
	for _, account := range accounts {
		appendRow(account)
	}
	for i := range rows {
		row := &rows[i]
		switch {
		case row.NativeType == "NONPOSTING":
			row.Exclusion = "nonposting"
		case row.NativeType == "":
			row.Exclusion = "unknown_type"
		case row.ParentID != 0 && rows[index[row.ParentID]].Exclusion != "":
			row.Exclusion = "unavailable_parent"
		case strings.TrimSpace(row.Name) == "" || validateQuickBooksRowText(strings.TrimSpace(row.Number), row.Name, "") != "":
			row.Exclusion = "invalid_account"
		case pathCounts[strings.ToLower(row.Path)] > 1 ||
			(row.Number != "" && codeCounts[strings.ToLower(strings.TrimSpace(row.Number))] > 1):
			row.Exclusion = "ambiguous_chart"
		}
	}
	return rows
}

func (s *Service) ReviewQuickBooksBackupChart(actor *access.Principal, companyID, runID, jobID string) (QuickBooksBackupChartReview, error) {
	var review QuickBooksBackupChartReview
	err := s.withQuickBooksBackupRun(actor, companyID, runID, func(tx core.App, run *core.Record) error {
		_, stage, err := loadQuickBooksBackupChart(tx, run, jobID)
		if err != nil {
			return err
		}
		tenant, err := s.authorizer.AuthorizeInTx(tx, actor, companyID, quickBooksImportAuthorization(accountWriteAuthOptions))
		if err != nil {
			return err
		}
		review = QuickBooksBackupChartReview{
			Rows: quickBooksBackupChartRows(stage.Accounts), Destination: tenant.Company.GetString("name"),
		}
		if approval := stage.Approval; approval != nil && approval.Actor == tenant.Principal.ActorID {
			review.SelectedIDs = approval.SelectedIDs
		}
		return nil
	})
	return review, err
}

func (s *Service) RestoreQuickBooksBackupChart(ctx context.Context, actor *access.Principal, companyID, runID, jobID string, req QuickBooksBackupChartRequest, commit bool) (QuickBooksBackupChartPlan, error) {
	var response QuickBooksBackupChartPlan
	err := retryQuickBooksTransaction(ctx, func() error {
		return s.withQuickBooksBackupRun(actor, companyID, runID, func(tx core.App, run *core.Record) error {
			job, stage, err := loadQuickBooksBackupChart(tx, run, jobID)
			if err != nil {
				return err
			}
			if req.SourceHash != stage.SourceSHA256 || req.Fence != run.GetInt("fencing_token") {
				return ErrJobFenced
			}
			tenant, err := s.authorizer.AuthorizeInTx(tx, actor, companyID, quickBooksImportAuthorization(accountWriteAuthOptions))
			if err != nil {
				return err
			}
			destination := tenant.Company.GetString("name")
			actorID := tenant.Principal.ActorID
			chart, options, err := prepareQuickBooksBackupChart(ctx, tx, companyID, stage, req.SelectedIDs)
			if err != nil {
				return err
			}
			options.chartOnly = quickBooksBackupChartOnly(run)
			options.keepOpeningEquity = QuickBooksMigrationMode(run.GetString("mode")) == QuickBooksModeOpeningBalance
			selection, err := quickBooksBackupDigest(struct {
				Destination string
				Selected    map[int]bool
				ChartOnly   bool
			}{destination, options.selected, options.chartOnly})
			if err != nil {
				return err
			}
			response = QuickBooksBackupChartPlan{Destination: destination}
			if commit {
				if req.Approval == "" || req.Destination != destination {
					return fmt.Errorf("%w: approve the current preview and confirm the destination company", ErrInvalidCommand)
				}
				if applied := stage.Applied; applied != nil && applied.Actor == actorID &&
					applied.Token == req.Approval && applied.Selection == selection {
					response.Result = QuickBooksChartResult{Summary: applied.Summary}
					return nil
				}
				if approval := stage.Approval; approval == nil || approval.Actor != actorID ||
					approval.Token != req.Approval || approval.Selection != selection {
					return fmt.Errorf("%w: preview this account selection again", ErrJournalConflict)
				}
			}

			plan, err := s.runQuickBooksChartInTx(ctx, tx, actor, companyID, chart, false, &options)
			if err != nil {
				return err
			}
			plan.Summary.Rows = len(options.selected)
			response.Result = plan
			if plan.HasErrors() || !plan.hasBackupChartChanges() {
				if commit {
					return fmt.Errorf("%w: the destination chart changed; preview this selection again", ErrJournalConflict)
				}
				if stage.Approval != nil && stage.Approval.Actor == actorID {
					stage.Approval = nil
					job.Set("result", stage)
					return tx.Save(job)
				}
				return nil
			}
			token, err := quickBooksBackupDigest(struct {
				Job, Hash, Actor, Selection string
				Plan                        QuickBooksChartResult
			}{jobID, stage.SourceSHA256, actorID, selection, plan})
			if err != nil {
				return err
			}
			approval := quickBooksBackupApproval{Actor: actorID, Token: token, Selection: selection}
			if !commit {
				approval.SelectedIDs = req.SelectedIDs
				stage.Approval = &approval
				response.Approval = token
			} else {
				if token != req.Approval {
					return fmt.Errorf("%w: the destination chart changed; preview this selection again", ErrJournalConflict)
				}
				applied, err := s.runQuickBooksChartInTx(ctx, tx, actor, companyID, chart, true, &options)
				if err != nil {
					return err
				}
				if applied.HasErrors() || applied.Summary.Created != plan.Summary.WouldCreate || applied.Summary.LinkedExisting != plan.Summary.LinkedExisting {
					return fmt.Errorf("%w: the applied chart differs from the approved preview", ErrJournalConflict)
				}
				applied.Summary.Rows = plan.Summary.Rows
				// Return the same bounded receipt on a retry.
				response.Result = QuickBooksChartResult{Summary: applied.Summary}
				stage.Applied = &quickBooksBackupApplied{quickBooksBackupApproval: approval, Summary: applied.Summary}
				stage.Approval = nil
				stage.ChartCreated += applied.Summary.Created
				results := decodeStepResults(run)
				results["chart_of_accounts"] = map[string]any{
					"committed_at": time.Now().UTC().Format(time.RFC3339), "file_sha256": stage.SourceSHA256,
					"source": "qbb", "summary": applied.Summary, "source_created": stage.ChartCreated,
				}
				run.Set("step_results", results)
				run.Set("revision", run.GetInt("revision")+1)
				if err := tx.Save(run); err != nil {
					return err
				}
			}
			job.Set("result", stage)
			return tx.Save(job)
		})
	})
	return response, err
}

func loadQuickBooksBackupChart(tx core.App, run *core.Record, jobID string) (*core.Record, quickBooksBackupStage, error) {
	job, stage, err := loadQuickBooksBackupStage(tx, run, jobID)
	if err != nil {
		return nil, stage, err
	}
	if !stage.ChartRestorable || len(stage.Accounts) == 0 {
		return nil, stage, fmt.Errorf("%w: no restorable chart from this backup", ErrInvalidCommand)
	}
	return job, stage, nil
}

func loadQuickBooksBackupStage(tx core.App, run *core.Record, jobID string) (*core.Record, quickBooksBackupStage, error) {
	var stage quickBooksBackupStage
	job, err := findQuickBooksBackupJob(tx, run)
	if err != nil {
		return nil, stage, err
	}
	if job == nil || job.Id != jobID || quickBooksBackupExpired(job, time.Now()) {
		return nil, stage, ErrJobNotFound
	}
	if job.GetInt("fencing_token") != run.GetInt("fencing_token") {
		return nil, stage, ErrJobFenced
	}
	if job.GetInt("progress_done") != 1 {
		return nil, stage, fmt.Errorf("%w: backup decoding is incomplete", ErrJournalConflict)
	}
	var source quickBooksBackupSource
	if err := job.UnmarshalJSONField("payload", &source); err != nil {
		return nil, stage, err
	}
	if err := job.UnmarshalJSONField("result", &stage); err != nil {
		return nil, stage, err
	}
	if (stage.Decoder != quickBooksBackupDecoder && stage.Decoder != "legacy-qbb-v6" && stage.Decoder != "legacy-qbb-v5" && stage.Decoder != "legacy-qbb-v4" && stage.Decoder != "legacy-qbb-v3") ||
		stage.SourceSHA256 != source.SHA256 || stage.Diagnostic != "legacy_header_validated" {
		return nil, stage, fmt.Errorf("%w: no validated data from this backup", ErrInvalidCommand)
	}
	return job, stage, nil
}

func prepareQuickBooksBackupChart(ctx context.Context, tx core.App, companyID string, stage quickBooksBackupStage, selected []uint32) (quickbooks.Chart, quickBooksBackupChartOptions, error) {
	chart := quickbooks.Chart{Format: "quickbooks_backup"}
	options := quickBooksBackupChartOptions{
		selected: make(map[int]bool), sourceAccounts: make(map[int]quickBooksBackupAccount), sourceHash: stage.SourceSHA256,
		applied: make(map[int]string),
	}
	ids := make(map[uint32]bool, len(selected))
	for _, id := range selected {
		ids[id] = true
	}
	if len(ids) == 0 || len(ids) != len(selected) || len(ids) > len(stage.Accounts) {
		return chart, options, fmt.Errorf("%w: select distinct backup accounts to review", ErrInvalidCommand)
	}

	var references []struct {
		SourceID uint32 `db:"source_id"`
		RecordID string `db:"resource_id"`
	}
	err := tx.DB().NewQuery(`
		SELECT json_extract(payload, '$.quickbooks_backup.id') AS source_id, resource_id
		FROM ` + CollectionAuditRows + `
		WHERE company = {:company} AND action = {:action}
		  AND json_extract(payload, '$.quickbooks_backup.sha256') = {:hash}
	`).Bind(dbx.Params{"company": companyID, "action": auditActionAccountCreated, "hash": stage.SourceSHA256}).WithContext(ctx).All(&references)
	if err != nil {
		return chart, options, err
	}
	prior := make(map[uint32]string, len(references))
	for _, reference := range references {
		prior[reference.SourceID] = reference.RecordID
	}

	paths := make(map[uint32]string, len(stage.Accounts))
	for i, account := range quickBooksBackupChartRows(stage.Accounts) {
		if account.Exclusion != "" {
			continue
		}
		row := i + 1
		subtype := quickbooks.SubtypeForQuickBooksType(account.NativeType)
		if account.NativeType == "OCASSET" && strings.EqualFold(strings.TrimSpace(account.Name), "Undeposited Funds") {
			subtype = quickbooks.SubtypeUndepositedFunds
		}
		chart.Rows = append(chart.Rows, quickbooks.Row{
			Row: row, Code: account.Number, Name: account.Name, Path: account.Path,
			ParentLabel: paths[account.ParentID], Subtype: subtype, Type: subtype.AccountType(),
		})
		paths[account.ID] = account.Path
		options.sourceAccounts[row] = account.quickBooksBackupAccount
		if recordID, ok := prior[account.ID]; ok {
			options.applied[row] = recordID
		}
		if ids[account.ID] {
			options.selected[row] = true
		}
	}
	if len(options.selected) != len(ids) {
		return chart, options, fmt.Errorf("%w: selection includes an unknown or excluded source account", ErrInvalidCommand)
	}
	return chart, options, nil
}

func quickBooksBackupDigest(value any) (string, error) {
	encoded, err := json.Marshal(value)
	if err != nil {
		return "", err
	}
	return audit.HashBytes(encoded), nil
}

type quickBooksBackupCoverage struct {
	Class            string `json:"class"`
	Status           string `json:"status"`
	CandidateRecords int    `json:"candidate_records,omitempty"`
}

func backupRestoreCoverage(chartRestorable bool, format backup.Format, diagnostic string, discovery backup.MAUIDiscovery) []quickBooksBackupCoverage {
	coverage := []quickBooksBackupCoverage{
		{Class: "company_identity"}, {Class: "company_settings"}, {Class: "accounts"}, {Class: "control_accounts"},
		{Class: "terms"}, {Class: "payment_methods"}, {Class: "tax"}, {Class: "classes"},
		{Class: "customers_jobs"}, {Class: "vendors"}, {Class: "company_contacts"}, {Class: "payees"},
		{Class: "items"}, {Class: "inventory"}, {Class: "fixed_assets"},
		{Class: "receivables_payables"}, {Class: "applications"}, {Class: "transactions_splits"},
		{Class: "bank_reconciliation"}, {Class: "trial_balance"}, {Class: "open_work"},
		{Class: "payroll_tax_continuity"}, {Class: "documents_attachments"},
	}
	for i := range coverage {
		coverage[i].Status = "unresolved"
		if format != backup.FormatLegacy {
			coverage[i].Status = "unsupported"
		} else if diagnostic != "legacy_header_validated" {
			coverage[i].Status = "unavailable"
		}
		if coverage[i].Class == "accounts" && chartRestorable {
			coverage[i].Status = "decoded"
		}
		if diagnostic == "legacy_header_validated" {
			if directory := discovery.Directory; directory != nil {
				switch coverage[i].Class {
				case "customers_jobs":
					if directory.Totals["customer"]+directory.Totals["job"] > 0 {
						coverage[i].Status = "preview"
					}
				case "vendors", "payees", "classes":
					role := map[string]string{"vendors": "vendor", "payees": "payee", "classes": "class"}[coverage[i].Class]
					if directory.Totals[role] > 0 {
						coverage[i].Status = "preview"
					}
				}
			}
			switch coverage[i].Class {
			case "transactions_splits":
				if journal := discovery.Journal; journal != nil {
					coverage[i].CandidateRecords = journal.Splits.CandidateRecords
					if journal.Splits.DecodedGroups > 0 {
						coverage[i].Status = "preview"
					}
				}
			case "receivables_payables":
				if balances := discovery.OpenBalances; balances != nil {
					if balances.Limited {
						coverage[i].Status = "limited"
					} else if balances.Receivables != nil || balances.Payables != nil {
						coverage[i].Status = "preview"
					}
				}
			case "trial_balance":
				if trial := discovery.TrialBalance; trial != nil {
					coverage[i].CandidateRecords = trial.AccountCount
					if trial.Limited {
						coverage[i].Status = "limited"
					} else {
						coverage[i].Status = "preview"
					}
				}
			case "inventory":
				if inventory := discovery.Inventory; inventory != nil {
					coverage[i].CandidateRecords = inventory.InventoryItems
					switch {
					case inventory.Limited:
						coverage[i].Status = "limited"
					case inventory.InventoryItems > 0 || inventory.MovementCount > 0:
						coverage[i].Status = "preview"
					}
				}
			case "applications":
				if journal := discovery.Journal; journal != nil {
					applications := journal.Applications
					coverage[i].CandidateRecords = applications.CandidateRecords
					if applications.ReciprocalPairs > applications.UnclassifiedPairs {
						coverage[i].Status = "preview"
					}
				}
			case "terms":
				coverage[i].CandidateRecords = discovery.TermsCandidates
				if discovery.TermsCandidates > backup.MAUIListPreviewLimit {
					coverage[i].Status = "limited"
				} else if len(discovery.Lists.Terms) != 0 {
					coverage[i].Status = "decoded"
				}
			case "payment_methods":
				coverage[i].CandidateRecords = discovery.PaymentMethodCandidates
				if discovery.PaymentMethodCandidates > backup.MAUIListPreviewLimit {
					coverage[i].Status = "limited"
				} else if len(discovery.Lists.PaymentMethods) != 0 {
					coverage[i].Status = "decoded"
				}
			}
		}
	}
	return coverage
}

// QuickBooksBackupReconciliationAccounts returns the public IDs of the
// service-charge and interest accounts QuickBooks remembered for a bank or
// credit-card account restored from a backup. Each is resolved only when the
// referenced account was restored from the same backup and is still active in
// the company; otherwise its result is zero. Callers check the account type.
func QuickBooksBackupReconciliationAccounts(ctx context.Context, app core.App, companyID, accountRecordID string) (serviceCharge, interest int64, err error) {
	lookup := func(field string) (int64, error) {
		var publicID int64
		err := app.DB().NewQuery(`
			SELECT a.public_id
			FROM ` + CollectionAuditRows + ` AS src
			INNER JOIN ` + CollectionAuditRows + ` AS dst
			        ON dst.company = src.company
			       AND dst.action = src.action
			       AND dst.resource_type = src.resource_type
			       AND json_extract(dst.payload, '$.quickbooks_backup.sha256') = json_extract(src.payload, '$.quickbooks_backup.sha256')
			       AND json_extract(dst.payload, '$.quickbooks_backup.id') = json_extract(src.payload, '$.quickbooks_backup.` + field + `')
			INNER JOIN ` + CollectionAccounts + ` AS a
			        ON a.id = dst.resource_id
			       AND a.company = src.company
			       AND a.deleted_at = ''
			       AND a.is_active = 1
			WHERE src.company = {:company}
			  AND src.resource_type = {:type}
			  AND src.resource_id = {:account}
			  AND src.action = {:action}
			  AND json_extract(src.payload, '$.quickbooks_backup.` + field + `') > 0
			LIMIT 1
		`).Bind(dbx.Params{
			"company": companyID, "type": auditResourceAccount, "account": accountRecordID, "action": auditActionAccountCreated,
		}).WithContext(ctx).Row(&publicID)
		if errors.Is(err, sql.ErrNoRows) {
			return 0, nil
		}
		if err != nil {
			return 0, fmt.Errorf("lookup QuickBooks backup %s: %w", field, err)
		}
		return publicID, nil
	}
	if serviceCharge, err = lookup("service_charge_id"); err != nil {
		return 0, 0, err
	}
	if interest, err = lookup("interest_id"); err != nil {
		return 0, 0, err
	}
	return serviceCharge, interest, nil
}

// quickBooksBackupChartOnly reports the Setup choice to use only the backup's
// accounts instead of keeping the starting chart beside them.
func quickBooksBackupChartOnly(run *core.Record) bool {
	setup, _ := decodeStepResults(run)["setup"].(map[string]any)
	only, _ := setup["backup_chart_only"].(bool)
	return only
}
