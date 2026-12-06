package ledger

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/quickbooks"
)

var listImportAuthOptions = access.CompanyAuthOptions{
	AllowedAudiences: []access.ActorKind{access.ActorStaff},
	AllSections:      []auth.Section{auth.SectionLists},
}

var errListImportValidation = errors.New("list import has row errors")

func (s *Service) ImportListItems(ctx context.Context, actor *access.Principal, companyID string, file quickbooks.ItemsFile, commit bool) (QuickBooksItemsResult, error) {
	return s.runQuickBooksItems(ctx, actor, companyID, file, commit, true)
}

func loadListImportTaxCodes(tx core.App, companyID string) (map[string]string, error) {
	records, err := tx.FindRecordsByFilter(CollectionTaxCodes, "company = {:company}", "public_id", 0, 0, dbx.Params{"company": companyID})
	if err != nil {
		return nil, err
	}
	codes := make(map[string]string, len(records))
	for _, record := range records {
		codes[record.GetString("code")] = record.Id
	}
	return codes, nil
}

// listImportSaveError reports a refused record as an aborted import, as
// Laravel does, and leaves a busy database to the retry loop.
func listImportSaveError(err error) error {
	if isBusyError(err) {
		return err
	}
	return &quickBooksImportAbort{reason: err.Error()}
}

func (s *Service) ImportListItemCategories(ctx context.Context, actor *access.Principal, companyID string, rows []quickbooks.ItemCategoryRow, commit bool) (QuickBooksItemsResult, error) {
	if err := requireService(s, ctx); err != nil {
		return QuickBooksItemsResult{}, err
	}
	if err := boundedRowCount(len(rows)); err != nil {
		return QuickBooksItemsResult{}, err
	}
	var result QuickBooksItemsResult
	err := s.runQuickBooksSubledger(ctx, "item categories", func(tx core.App) error {
		if _, err := s.authorizer.AuthorizeInTx(tx, actor, companyID, listImportAuthOptions); err != nil {
			return err
		}
		names, err := loadItemCategories(tx, companyID)
		if err != nil {
			return err
		}
		result = QuickBooksItemsResult{
			DryRun:      !commit,
			PreviewRows: make([]QuickBooksItemsPreviewRow, 0),
			Errors:      make([]quickbooks.Diagnostic, 0),
			CreatedIDs:  emptySubledgerIDs(),
			Summary:     QuickBooksItemsSummary{Rows: len(rows)},
		}
		for _, row := range rows {
			if err := ctx.Err(); err != nil {
				return err
			}
			if row.Name == "" {
				result.Errors = append(result.Errors, quickbooks.Diagnostic{Row: row.Row, Message: "name is required."})
				continue
			}
			key := strings.ToLower(row.Name)
			if _, ok := names[key]; ok {
				result.Summary.SkippedExisting++
				result.PreviewRows = append(result.PreviewRows, QuickBooksItemsPreviewRow{Row: row.Row, Name: row.Name, Action: QuickBooksChartActionSkipExists})
				continue
			}
			var parentID string
			if row.ParentName != "" {
				var found bool
				parentID, found = names[strings.ToLower(row.ParentName)]
				if !found {
					result.Errors = append(result.Errors, quickbooks.Diagnostic{Row: row.Row,
						Message: fmt.Sprintf("Parent category '%s' not found. List the parent before its children.", row.ParentName)})
					continue
				}
			}
			result.PreviewRows = append(result.PreviewRows, QuickBooksItemsPreviewRow{Row: row.Row, Name: row.Name, Action: QuickBooksChartActionCreate})
			names[key] = ""
			if !commit {
				continue
			}
			category, err := createImportedItemCategory(tx, companyID, row.Name, parentID, row.Active)
			if err != nil {
				return listImportSaveError(err)
			}
			names[key] = category.Id
			result.Summary.Created++
			result.CreatedIDs = append(result.CreatedIDs, category.GetInt64("public_id"))
		}
		if commit && !result.OK() {
			return errListImportValidation
		}
		return nil
	})
	if errors.Is(err, errListImportValidation) {
		result.DryRun = true
		result.CreatedIDs = emptySubledgerIDs()
		result.Summary.Created = 0
		return result, nil
	}
	return finishSubledgerAbort(result, err, func(res *QuickBooksItemsResult) {
		res.CreatedIDs = emptySubledgerIDs()
		res.Summary.Created = 0
		res.Errors = append(res.Errors, quickbooks.Diagnostic{Row: 0, Message: "Import aborted: " + err.Error()})
	})
}
