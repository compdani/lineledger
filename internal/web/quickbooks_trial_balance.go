package web

import (
	"errors"
	"io"
	"net/http"
	"strings"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/router"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/ledger"
	"github.com/compdani/lineledger/internal/quickbooks"
)

const quickBooksTrialBalancePath = APIPrefix + "/companies/{slug}/import-from-quickbooks/trial-balance/{mode}"

// RegisterQuickBooksTrialBalance mounts the opening-balance trial balance CSV
// preview and commit endpoints.
func RegisterQuickBooksTrialBalance(r *router.Router[*core.RequestEvent], policy *access.Access, service *ledger.Service) {
	r.POST(quickBooksTrialBalancePath, func(e *core.RequestEvent) error {
		mode := e.Request.PathValue("mode")
		if mode != "preview" && mode != "commit" {
			return e.NotFoundError("The requested import action wasn't found.", nil)
		}
		e.Response.Header().Set("Cache-Control", "no-store")
		tenant, err := authorizeQuickBooksRoute(e, policy)
		if err != nil {
			return err
		}

		e.Request.Body = http.MaxBytesReader(e.Response, e.Request.Body, quickBooksChartMaxUpload+(1<<16))
		if err := e.Request.ParseMultipartForm(quickBooksChartMaxUpload); err != nil {
			return e.BadRequestError("Upload one CSV file of up to 5 MB.", nil)
		}
		conversionDate := strings.TrimSpace(e.Request.FormValue("conversion_date"))
		if conversionDate == "" {
			return e.BadRequestError("conversion_date is required (YYYY-MM-DD).", nil)
		}

		file, header, err := e.Request.FormFile("file")
		if err != nil {
			return e.BadRequestError("Upload one CSV file of up to 5 MB.", nil)
		}
		defer file.Close()
		if header.Size > quickBooksChartMaxUpload {
			return e.BadRequestError("Upload one CSV file of up to 5 MB.", nil)
		}

		if err := rejectQuickBooksBackupUpload(e, header); err != nil {
			return err
		}
		parsed, parseErr := quickbooks.ParseTrialBalance(io.LimitReader(file, quickBooksChartMaxUpload))
		if parseErr != nil {
			return e.JSON(http.StatusOK, ledger.QuickBooksTrialBalanceResult{
				DryRun:      mode == "preview",
				PreviewRows: []ledger.QuickBooksTrialBalancePreviewRow{},
				CreatedIDs:  []int64{},
				Errors:      []quickbooks.Diagnostic{{Row: 0, Message: parseErr.Error()}},
			})
		}

		rows := make([]ledger.QuickBooksTrialBalanceRow, len(parsed.Rows))
		for i, r := range parsed.Rows {
			rows[i] = ledger.QuickBooksTrialBalanceRow{
				Row:         r.Row,
				AccountCode: r.AccountCode,
				DebitCents:  r.DebitCents,
				CreditCents: r.CreditCents,
			}
		}

		var result ledger.QuickBooksTrialBalanceResult
		if mode == "preview" {
			result, err = service.PreviewQuickBooksTrialBalance(e.Request.Context(), tenant.Principal, tenant.Company.Id, conversionDate, rows)
		} else {
			result, err = service.CommitQuickBooksTrialBalance(e.Request.Context(), tenant.Principal, tenant.Company.Id, conversionDate, rows)
		}
		if err != nil {
			switch {
			case errors.Is(err, ledger.ErrInvalidCommand), errors.Is(err, ledger.ErrAmountRange):
				return e.BadRequestError(err.Error(), nil)
			case errors.Is(err, ledger.ErrDocumentConflict):
				return e.Error(http.StatusConflict, err.Error(), nil)
			case errors.Is(err, ledger.ErrPeriodLocked):
				return e.Error(http.StatusLocked, "The selected conversion period is locked.", nil)
			default:
				return access.ToAPIError(e, err)
			}
		}
		return e.JSON(http.StatusOK, result)
	})
}
