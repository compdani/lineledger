package ledger

import (
	"context"
	"fmt"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/audit"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/quickbooks/backup"
)

const auditActionBackupConfigurationLinked = "quickbooks_migration.backup_configuration_linked"

type QuickBooksBackupConfigurationRequest struct {
	Fence       int               `json:"fencing_token"`
	SourceHash  string            `json:"source_sha256"`
	TermIDs     []uint32          `json:"term_ids"`
	Methods     map[uint32]string `json:"methods"`
	Approval    string            `json:"approval,omitempty"`
	Destination string            `json:"destination,omitempty"`
}

type QuickBooksBackupConfigurationRow struct {
	ID             uint32 `json:"id"`
	Kind           string `json:"kind"`
	Name           string `json:"name"`
	DueDays        int    `json:"due_days"`
	Classification string `json:"classification,omitempty"`
	Action         string `json:"action"`
}

type QuickBooksBackupConfigurationPlan struct {
	Destination string                             `json:"destination"`
	Approval    string                             `json:"approval,omitempty"`
	Rows        []QuickBooksBackupConfigurationRow `json:"rows,omitempty"`
	Created     int                                `json:"created"`
	Matched     int                                `json:"matched"`
}

type quickBooksBackupConfigurationApproval struct {
	Actor     string `json:"actor"`
	Token     string `json:"token"`
	Selection string `json:"selection"`
}

type quickBooksBackupConfigurationApplied struct {
	quickBooksBackupConfigurationApproval
	Result QuickBooksBackupConfigurationPlan `json:"result"`
}

type quickBooksBackupConfigurationMatch struct {
	QuickBooksBackupConfigurationRow
	RecordID string
	Linked   bool
}

func (s *Service) RestoreQuickBooksBackupConfiguration(ctx context.Context, actor *access.Principal, companyID, runID, jobID string, req QuickBooksBackupConfigurationRequest, commit bool) (QuickBooksBackupConfigurationPlan, error) {
	var response QuickBooksBackupConfigurationPlan
	err := retryQuickBooksTransaction(ctx, func() error {
		return s.withQuickBooksBackupRun(actor, companyID, runID, func(tx core.App, run *core.Record) error {
			job, stage, err := loadQuickBooksBackupStage(tx, run, jobID)
			if err != nil {
				return err
			}
			if req.SourceHash != stage.SourceSHA256 || req.Fence != run.GetInt("fencing_token") {
				return ErrJobFenced
			}
			tenant, err := s.authorizer.AuthorizeInTx(tx, actor, companyID, access.CompanyAuthOptions{
				AllSections: []auth.Section{auth.SectionLists}, AllowIncompleteSetup: true,
			})
			if err != nil {
				return err
			}
			destination := tenant.Company.GetString("name")
			for _, coverage := range stage.Coverage {
				selected := (coverage.Class == "terms" && len(req.TermIDs) != 0) ||
					(coverage.Class == "payment_methods" && len(req.Methods) != 0)
				if selected && coverage.CandidateRecords > backup.MAUIListPreviewLimit {
					return fmt.Errorf("%w: the selected list exceeds the restore limit", ErrInvalidCommand)
				}
			}
			rows, err := selectQuickBooksBackupConfiguration(stage.Lists, stage.Decoder, req)
			if err != nil {
				return err
			}
			selection, err := quickBooksBackupDigest(rows)
			if err != nil {
				return err
			}
			actorID := tenant.Principal.ActorID
			response = QuickBooksBackupConfigurationPlan{Destination: destination}
			if commit {
				if req.Approval == "" || req.Destination != destination {
					return fmt.Errorf("%w: approve the current preview and confirm the destination company", ErrInvalidCommand)
				}
				expected := quickBooksBackupConfigurationApproval{Actor: actorID, Token: req.Approval, Selection: selection}
				if applied := stage.ConfigurationApplied; applied != nil && applied.quickBooksBackupConfigurationApproval == expected {
					response = applied.Result
					return nil
				}
				if approval := stage.ConfigurationApproval; approval == nil || *approval != expected {
					return fmt.Errorf("%w: preview these payment settings again", ErrJournalConflict)
				}
			}

			matches, err := planQuickBooksBackupConfiguration(tx, companyID, stage.SourceSHA256, rows)
			if err != nil {
				return err
			}
			hasConflict := false
			for _, match := range matches {
				response.Rows = append(response.Rows, match.QuickBooksBackupConfigurationRow)
				hasConflict = hasConflict || match.Action == "conflict"
			}
			if hasConflict {
				if commit {
					return fmt.Errorf("%w: payment settings changed; preview your selection again", ErrJournalConflict)
				}
				// Invalidate the old approval if a new preview cannot be applied.
				stage.ConfigurationApproval = nil
				job.Set("result", stage)
				return tx.Save(job)
			}
			token, err := quickBooksBackupDigest(struct {
				Job, SourceHash, Actor, Destination string
				Matches                             []quickBooksBackupConfigurationMatch
			}{jobID, stage.SourceSHA256, actorID, destination, matches})
			if err != nil {
				return err
			}
			approval := quickBooksBackupConfigurationApproval{Actor: actorID, Token: token, Selection: selection}
			if !commit {
				stage.ConfigurationApproval = &approval
				response.Approval = token
			} else {
				if token != req.Approval {
					return fmt.Errorf("%w: payment settings changed; preview your selection again", ErrJournalConflict)
				}
				response.Rows = nil
				if err := applyQuickBooksBackupConfiguration(tx, tenant, run, stage.SourceSHA256, matches, &response); err != nil {
					return err
				}
				stage.ConfigurationRestored += response.Created
				stage.ConfigurationApplied = &quickBooksBackupConfigurationApplied{approval, response}
				stage.ConfigurationApproval = nil
			}
			job.Set("result", stage)
			return tx.Save(job)
		})
	})
	return response, err
}

func selectQuickBooksBackupConfiguration(lists *backup.MAUIListPreview, decoder string, req QuickBooksBackupConfigurationRequest) ([]QuickBooksBackupConfigurationRow, error) {
	if lists == nil || len(req.TermIDs)+len(req.Methods) == 0 ||
		len(req.TermIDs) > backup.MAUIListPreviewLimit || len(req.Methods) > backup.MAUIListPreviewLimit {
		return nil, fmt.Errorf("%w: select supported terms or classify named payment methods", ErrInvalidCommand)
	}
	terms := make(map[uint32]bool, len(req.TermIDs))
	for _, id := range req.TermIDs {
		terms[id] = true
	}
	rows := make([]QuickBooksBackupConfigurationRow, 0, len(terms)+len(req.Methods))
	for _, term := range lists.Terms {
		if !terms[term.ID] {
			continue
		}
		if term.DiscountPercent != 0 || term.DiscountDays != 0 || term.DueDays > 365 ||
			(decoder == "legacy-qbb-v3" && term.DueDays == 0 && !strings.EqualFold(term.Name, "Due on Receipt")) {
			return nil, fmt.Errorf("%w: selected terms exceed the supported due-days format", ErrInvalidCommand)
		}
		rows = append(rows, QuickBooksBackupConfigurationRow{ID: term.ID, Kind: "term", Name: term.Name, DueDays: int(term.DueDays)})
	}
	for _, method := range lists.PaymentMethods {
		classification, selected := req.Methods[method.ID]
		if !selected {
			continue
		}
		switch classification {
		case "cheque", "card", "other":
		default:
			return nil, fmt.Errorf("%w: classify every selected payment method", ErrInvalidCommand)
		}
		rows = append(rows, QuickBooksBackupConfigurationRow{ID: method.ID, Kind: "method", Name: method.Name, Classification: classification})
	}
	if len(rows) != len(req.TermIDs)+len(req.Methods) {
		return nil, fmt.Errorf("%w: selection includes duplicate or unknown source IDs", ErrInvalidCommand)
	}
	// Check against the entire decoded list, including unselected names. Two
	// source records with the same identity or label need native evidence.
	for _, row := range rows {
		count := 0
		if row.Kind == "term" {
			for _, term := range lists.Terms {
				if term.ID == row.ID || strings.EqualFold(term.Name, row.Name) {
					count++
				}
			}
		} else {
			for _, method := range lists.PaymentMethods {
				if method.ID == row.ID || strings.EqualFold(method.Name, row.Name) {
					count++
				}
			}
		}
		if count != 1 || row.Name == "" || row.ID == 0 {
			return nil, fmt.Errorf("%w: selected payment settings have ambiguous source names or IDs", ErrInvalidCommand)
		}
	}
	return rows, nil
}

func planQuickBooksBackupConfiguration(tx core.App, companyID, sourceHash string, rows []QuickBooksBackupConfigurationRow) ([]quickBooksBackupConfigurationMatch, error) {
	var links []struct {
		Kind     string `db:"kind"`
		SourceID uint32 `db:"source_id"`
		RecordID string `db:"record_id"`
	}
	err := tx.DB().NewQuery(`
		SELECT json_extract(payload, '$.kind') AS kind, json_extract(payload, '$.source_id') AS source_id,
		       json_extract(payload, '$.record_id') AS record_id
		FROM ` + audit.CollectionAuditRows + `
		WHERE company = {:company} AND action = {:action} AND json_extract(payload, '$.sha256') = {:hash}
	`).Bind(dbx.Params{"company": companyID, "action": auditActionBackupConfigurationLinked, "hash": sourceHash}).All(&links)
	if err != nil {
		return nil, err
	}
	destinations := make(map[string][]*core.Record)
	matches := make([]quickBooksBackupConfigurationMatch, 0, len(rows))
	for _, row := range rows {
		records, loaded := destinations[row.Kind]
		if !loaded {
			records, err = tx.FindRecordsByFilter(quickBooksBackupConfigurationCollection(row.Kind),
				"company = {:company}", "", 0, 0, dbx.Params{"company": companyID})
			if err != nil {
				return nil, err
			}
			destinations[row.Kind] = records
		}
		var linkedID string
		for _, link := range links {
			if link.Kind == row.Kind && link.SourceID == row.ID {
				linkedID = link.RecordID
				break
			}
		}
		match := quickBooksBackupConfigurationMatch{QuickBooksBackupConfigurationRow: row, Linked: linkedID != ""}
		match.Action = "create"
		if match.Linked {
			match.Action = "conflict"
		}
		for _, record := range records {
			if !strings.EqualFold(strings.TrimSpace(record.GetString("name")), row.Name) {
				continue
			}
			if match.RecordID != "" {
				match.Action = "conflict"
				break
			}
			match.RecordID = record.Id
			match.Action = "conflict"
			if (!match.Linked || linkedID == record.Id) && backupConfigurationMatches(record, row) {
				match.Action = "match"
			}
		}
		matches = append(matches, match)
	}
	return matches, nil
}

func backupConfigurationMatches(record *core.Record, row QuickBooksBackupConfigurationRow) bool {
	if !record.GetBool("is_active") {
		return false
	}
	if row.Kind == "term" {
		return record.GetFloat("days") == float64(row.DueDays)
	}
	return record.GetBool("is_cheque") == (row.Classification == "cheque") &&
		record.GetBool("is_card") == (row.Classification == "card")
}

func quickBooksBackupConfigurationCollection(kind string) string {
	if kind == "term" {
		return access.CollectionPaymentTerms
	}
	return access.CollectionPaymentMethods
}

func applyQuickBooksBackupConfiguration(tx core.App, tenant *access.AuthorizedTenant, run *core.Record, sourceHash string, matches []quickBooksBackupConfigurationMatch, response *QuickBooksBackupConfigurationPlan) error {
	now := time.Now().UTC()
	for _, match := range matches {
		recordID := match.RecordID
		if match.Action == "create" {
			collection := quickBooksBackupConfigurationCollection(match.Kind)
			col, err := tx.FindCollectionByNameOrId(collection)
			if err != nil {
				return err
			}
			publicID, err := NextSequence(tx, collection+".public_id")
			if err != nil {
				return err
			}
			record := core.NewRecord(col)
			record.Set("company", tenant.Company.Id)
			record.Set("public_id", publicID)
			record.Set("name", match.Name)
			record.Set("is_active", true)
			if match.Kind == "term" {
				record.Set("days", match.DueDays)
			} else {
				record.Set("is_cheque", match.Classification == "cheque")
				record.Set("is_card", match.Classification == "card")
			}
			if err := tx.Save(record); err != nil {
				return err
			}
			recordID = record.Id
			response.Created++
		} else {
			response.Matched++
		}
		if !match.Linked {
			if err := writeMigrationAuditRow(tx, tenant, now, auditActionBackupConfigurationLinked, run.Id, map[string]any{
				"sha256": sourceHash, "kind": match.Kind, "source_id": match.ID, "record_id": recordID, "action": match.Action,
			}); err != nil {
				return err
			}
		}
	}
	results := decodeStepResults(run)
	results["backup_payment_settings"] = map[string]any{
		"committed_at": now.Format(time.RFC3339), "file_sha256": sourceHash, "source": "qbb",
		"created": response.Created, "matched": response.Matched,
	}
	run.Set("step_results", results)
	run.Set("revision", run.GetInt("revision")+1)
	return tx.Save(run)
}
