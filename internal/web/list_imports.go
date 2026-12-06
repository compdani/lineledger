package web

import (
	"bufio"
	"io"
	"net/http"
	"strings"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/ledger"
	"github.com/compdani/lineledger/internal/quickbooks"
)

const listImportMaxBytes = 2 << 20

func importReferenceList(e *core.RequestEvent, policy *access.Access) error {
	tenant, err := authorizeSectionRoute(e, policy, auth.SectionLists)
	if err != nil {
		return err
	}
	list, mode := e.Request.PathValue("list"), e.Request.PathValue("mode")
	if (list != "items" && list != "item-categories") || (mode != "preview" && mode != "commit") {
		return e.NotFoundError("The requested import action wasn't found.", nil)
	}
	commit := mode == "commit"
	e.Request.Body = http.MaxBytesReader(e.Response, e.Request.Body, listImportMaxBytes+(1<<16))
	if err := e.Request.ParseMultipartForm(listImportMaxBytes); err != nil {
		return e.BadRequestError("Upload one CSV or text file of up to 2 MB.", nil)
	}
	defer e.Request.MultipartForm.RemoveAll()
	if len(e.Request.MultipartForm.File["file"]) != 1 {
		return e.BadRequestError("Upload one CSV or text file of up to 2 MB.", nil)
	}
	file, header, err := e.Request.FormFile("file")
	if err != nil {
		return e.BadRequestError("Upload one CSV or text file of up to 2 MB.", nil)
	}
	defer file.Close()
	if header.Size > listImportMaxBytes {
		return e.BadRequestError("Upload one CSV or text file of up to 2 MB.", nil)
	}
	reader := bufio.NewReader(io.LimitReader(file, listImportMaxBytes))
	sample, _ := reader.Peek(512)
	if len(sample) > 0 && !strings.HasPrefix(http.DetectContentType(sample), "text/plain") {
		return e.BadRequestError("Upload a CSV or text file.", nil)
	}
	ctx := e.Request.Context()
	service := ledger.NewService(e.App, policy)
	var result ledger.QuickBooksItemsResult
	var parseErr error
	if list == "items" {
		var parsed quickbooks.ItemsFile
		parsed, parseErr = quickbooks.ParseItemsWithLimit(reader, ledger.QuickBooksChartMaxRows)
		if parseErr == nil {
			result, err = service.ImportListItems(ctx, tenant.Principal, tenant.Company.Id, parsed, commit)
		}
	} else {
		var parsed []quickbooks.ItemCategoryRow
		parsed, parseErr = quickbooks.ParseItemCategories(reader, ledger.QuickBooksChartMaxRows)
		if parseErr == nil {
			result, err = service.ImportListItemCategories(ctx, tenant.Principal, tenant.Company.Id, parsed, commit)
		}
	}
	if parseErr != nil {
		result = ledger.QuickBooksItemsResult{
			DryRun: true, PreviewRows: []ledger.QuickBooksItemsPreviewRow{}, CreatedIDs: []int64{},
			Errors: []quickbooks.Diagnostic{{Row: 0, Message: parseErr.Error()}},
		}
	}
	if err != nil {
		return quickBooksSubledgerError(e, err)
	}
	return e.JSON(http.StatusOK, result)
}
