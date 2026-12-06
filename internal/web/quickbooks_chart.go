package web

import (
	"errors"
	"io"
	"net/http"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/router"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/ledger"
	"github.com/compdani/lineledger/internal/quickbooks"
)

// quickBooksChartMaxUpload bounds one chart file. A chart of QuickBooks
// accounts is small; this is far above any real listing.
const quickBooksChartMaxUpload = 5 << 20

const quickBooksChartPath = APIPrefix + "/companies/{slug}/import-from-quickbooks/chart/{mode}"

// RegisterQuickBooksChart mounts the chart-of-accounts step shared by both
// QuickBooks import modes. POST .../chart/preview evaluates the uploaded file
// without writing; POST .../chart/commit imports the valid rows in one
// transaction. Both require the Settings section like the template downloads,
// and the ledger service repeats Accounting authorization inside its
// transaction.
func RegisterQuickBooksChart(r *router.Router[*core.RequestEvent], policy *access.Access, service *ledger.Service) {
	r.POST(quickBooksChartPath, func(e *core.RequestEvent) error {
		mode := e.Request.PathValue("mode")
		if mode != "preview" && mode != "commit" {
			return e.NotFoundError("The requested import action wasn't found.", nil)
		}
		e.Response.Header().Set("Cache-Control", "no-store")
		actor, err := policy.AuthenticateRequest(e.App, e)
		if err != nil {
			return access.ToAPIError(e, err)
		}
		tenant, err := policy.AuthorizeCompanyBySlug(e.App, actor, e.Request.PathValue("slug"), access.CompanyAuthOptions{
			AllSections:          ledger.QuickBooksImportSections,
			AllowIncompleteSetup: true,
		})
		if err != nil {
			return access.ToAPIError(e, err)
		}

		chart, err := readQuickBooksChartUpload(e)
		if errors.Is(err, errQuickBooksNoHeader) {
			return e.JSON(http.StatusOK, ledger.QuickBooksChartResult{
				DryRun:      mode == "preview",
				PreviewRows: []ledger.QuickBooksChartPreviewRow{},
				CreatedIDs:  []int64{},
				Errors:      []quickbooks.Diagnostic{{Row: 0, Message: quickbooks.ErrNoHeader.Error()}},
				Summary:     ledger.QuickBooksChartSummary{Errors: 1},
			})
		}
		if err != nil {
			return err
		}

		var result ledger.QuickBooksChartResult
		if mode == "preview" {
			result, err = service.PreviewQuickBooksChart(e.Request.Context(), tenant.Principal, tenant.Company.Id, chart)
		} else {
			result, err = service.CommitQuickBooksChart(e.Request.Context(), tenant.Principal, tenant.Company.Id, chart)
		}
		if err != nil {
			return quickBooksChartError(e, err)
		}
		return e.JSON(http.StatusOK, result)
	})
}

// readQuickBooksChartUpload parses the multipart "file" part. A file the
// parser rejects at file level (no recognizable header) is reported as a 422
// with the Laravel diagnostic message so the wizard can show it inline.
func readQuickBooksChartUpload(e *core.RequestEvent) (quickbooks.Chart, error) {
	e.Request.Body = http.MaxBytesReader(e.Response, e.Request.Body, quickBooksChartMaxUpload+(1<<16))
	if err := e.Request.ParseMultipartForm(quickBooksChartMaxUpload); err != nil {
		return quickbooks.Chart{}, e.BadRequestError("Upload one CSV file of up to 5 MB.", nil)
	}
	file, header, err := e.Request.FormFile("file")
	if err != nil {
		return quickbooks.Chart{}, e.BadRequestError("Upload one CSV file of up to 5 MB.", nil)
	}
	defer file.Close()
	if header.Size > quickBooksChartMaxUpload {
		return quickbooks.Chart{}, e.BadRequestError("Upload one CSV file of up to 5 MB.", nil)
	}
	if err := rejectQuickBooksBackupUpload(e, header); err != nil {
		return quickbooks.Chart{}, err
	}
	chart, err := quickbooks.ParseChart(io.LimitReader(file, quickBooksChartMaxUpload))
	if err != nil {
		if errors.Is(err, quickbooks.ErrNoHeader) {
			return quickbooks.Chart{}, errQuickBooksNoHeader
		}
		return quickbooks.Chart{}, e.BadRequestError("The file could not be read as CSV.", nil)
	}
	return chart, nil
}

// errQuickBooksNoHeader marks a file with neither accepted header layout. The
// importer reports it as a file-level (row 0) diagnostic, not an HTTP error.
var errQuickBooksNoHeader = errors.New("quickbooks chart: no header")

func quickBooksChartError(e *core.RequestEvent, err error) error {
	switch {
	case errors.Is(err, ledger.ErrInvalidAccount), errors.Is(err, ledger.ErrInvalidCommand):
		return e.BadRequestError("The chart import contains invalid values.", nil)
	default:
		return access.ToAPIError(e, err)
	}
}
