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

const quickBooksSubledgerBasePath = APIPrefix + "/companies/{slug}/import-from-quickbooks"

// RegisterQuickBooksSubledgers mounts the QuickBooks onboarding sub-ledger
// preview/commit endpoints (customers, vendors, items, open invoices, open
// bills, inventory opening balances, fixed assets) and the control-account
// contact backfill endpoint.
//
// Each date-aware step accepts both the wizard's canonical snake_case key
// (e.g. open_invoices, inventory_opening_balance) and kebab-case aliases
// (open-invoices, inventory-opening) and falls back to the active migration
// run's conversion date and original-date flags when omitted from the form.
func RegisterQuickBooksSubledgers(r *router.Router[*core.RequestEvent], policy *access.Access, service *ledger.Service) {
	registerContact := func(path string, role quickbooks.ContactRole) {
		r.POST(quickBooksSubledgerBasePath+"/"+path+"/{mode}", func(e *core.RequestEvent) error {
			return handleQuickBooksContacts(e, policy, service, role)
		})
	}
	registerContact("customers", quickbooks.ContactRoleCustomer)
	registerContact("vendors", quickbooks.ContactRoleVendor)

	r.POST(quickBooksSubledgerBasePath+"/items/{mode}", func(e *core.RequestEvent) error {
		return handleQuickBooksItems(e, policy, service)
	})

	for _, path := range []string{"open_invoices", "open-invoices"} {
		r.POST(quickBooksSubledgerBasePath+"/"+path+"/{mode}", func(e *core.RequestEvent) error {
			return handleQuickBooksOpenInvoices(e, policy, service)
		})
	}

	for _, path := range []string{"open_bills", "open-bills"} {
		r.POST(quickBooksSubledgerBasePath+"/"+path+"/{mode}", func(e *core.RequestEvent) error {
			return handleQuickBooksOpenBills(e, policy, service)
		})
	}

	for _, path := range []string{"inventory_opening_balance", "inventory-opening"} {
		r.POST(quickBooksSubledgerBasePath+"/"+path+"/{mode}", func(e *core.RequestEvent) error {
			return handleQuickBooksInventoryOpening(e, policy, service)
		})
	}

	for _, path := range []string{"fixed_assets", "fixed-assets"} {
		r.POST(quickBooksSubledgerBasePath+"/"+path+"/{mode}", func(e *core.RequestEvent) error {
			return handleQuickBooksFixedAssets(e, policy, service)
		})
	}

	r.POST(quickBooksSubledgerBasePath+"/backfill-control-contacts", func(e *core.RequestEvent) error {
		e.Response.Header().Set("Cache-Control", "no-store")
		tenant, err := authorizeQuickBooksRoute(e, policy)
		if err != nil {
			return err
		}
		updated, err := service.BackfillQuickBooksControlContacts(e.Request.Context(), tenant.Principal, tenant.Company.Id)
		if err != nil {
			return quickBooksSubledgerError(e, err)
		}
		return e.JSON(http.StatusOK, map[string]any{"updated": updated})
	})
}

func prepareQuickBooksSubledgerUpload(e *core.RequestEvent, policy *access.Access) (mode string, tenant *access.AuthorizedTenant, reader io.ReadCloser, err error) {
	mode = e.Request.PathValue("mode")
	if mode != "preview" && mode != "commit" {
		return "", nil, nil, e.NotFoundError("The requested import action wasn't found.", nil)
	}
	e.Response.Header().Set("Cache-Control", "no-store")
	tenant, err = authorizeQuickBooksRoute(e, policy)
	if err != nil {
		return "", nil, nil, err
	}
	e.Request.Body = http.MaxBytesReader(e.Response, e.Request.Body, quickBooksChartMaxUpload+(1<<16))
	if err := e.Request.ParseMultipartForm(quickBooksChartMaxUpload); err != nil {
		return "", nil, nil, e.BadRequestError("Upload one CSV file of up to 5 MB.", nil)
	}
	file, header, err := e.Request.FormFile("file")
	if err != nil {
		return "", nil, nil, e.BadRequestError("Upload one CSV file of up to 5 MB.", nil)
	}
	if header.Size > quickBooksChartMaxUpload {
		_ = file.Close()
		return "", nil, nil, e.BadRequestError("Upload one CSV file of up to 5 MB.", nil)
	}
	if err := rejectQuickBooksBackupUpload(e, header); err != nil {
		_ = file.Close()
		return "", nil, nil, err
	}
	return mode, tenant, file, nil
}

func resolveQuickBooksConversionOptions(
	e *core.RequestEvent,
	service *ledger.Service,
	tenant *access.AuthorizedTenant,
	originalDateKey string,
) (conversionDate string, useOriginalDate bool, err error) {
	conversionDate = strings.TrimSpace(e.Request.FormValue("conversion_date"))
	rawUseOrig := strings.TrimSpace(e.Request.FormValue("use_original_date"))
	if rawUseOrig == "" {
		rawUseOrig = strings.TrimSpace(e.Request.FormValue("use_original_dates"))
	}
	if rawUseOrig == "" && originalDateKey != "" {
		rawUseOrig = strings.TrimSpace(e.Request.FormValue(originalDateKey))
	}

	var run *ledger.QuickBooksMigrationRun
	if conversionDate == "" || (originalDateKey != "" && rawUseOrig == "") {
		if active, runErr := service.StartOrResumeQuickBooksMigration(e.Request.Context(), tenant.Principal, tenant.Company.Id, "", ""); runErr == nil {
			run = &active
		}
	}
	if conversionDate == "" && run != nil {
		conversionDate = strings.TrimSpace(run.ConversionDate)
		if conversionDate == "" {
			conversionDate = strings.TrimSpace(run.HistoryStartDate)
		}
	}
	if conversionDate == "" {
		return "", false, e.BadRequestError("conversion_date is required (YYYY-MM-DD).", nil)
	}

	if originalDateKey != "" {
		if rawUseOrig != "" {
			useOriginalDate = parseFormBoolDefault(rawUseOrig, true)
		} else if run != nil {
			if originalDateKey == "open_invoices_use_original_date" {
				useOriginalDate = run.OpenInvoicesUseOriginalDate
			} else {
				useOriginalDate = run.OpenBillsUseOriginalDate
			}
		} else {
			useOriginalDate = true
		}
	}
	return conversionDate, useOriginalDate, nil
}

func handleQuickBooksContacts(e *core.RequestEvent, policy *access.Access, service *ledger.Service, role quickbooks.ContactRole) error {
	mode, tenant, file, err := prepareQuickBooksSubledgerUpload(e, policy)
	if err != nil {
		return err
	}
	defer file.Close()

	parsed, parseErr := quickbooks.ParseContacts(io.LimitReader(file, quickBooksChartMaxUpload), role)
	if parseErr != nil {
		return e.JSON(http.StatusOK, ledger.QuickBooksContactsResult{
			DryRun:      mode == "preview",
			PreviewRows: []ledger.QuickBooksContactsPreviewRow{},
			CreatedIDs:  []int64{},
			Errors:      []quickbooks.Diagnostic{{Row: 0, Message: parseErr.Error()}},
		})
	}

	var result ledger.QuickBooksContactsResult
	if mode == "preview" {
		result, err = service.PreviewQuickBooksContacts(e.Request.Context(), tenant.Principal, tenant.Company.Id, parsed)
	} else {
		result, err = service.CommitQuickBooksContacts(e.Request.Context(), tenant.Principal, tenant.Company.Id, parsed)
	}
	if err != nil {
		return quickBooksSubledgerError(e, err)
	}
	return e.JSON(http.StatusOK, result)
}

func handleQuickBooksItems(e *core.RequestEvent, policy *access.Access, service *ledger.Service) error {
	mode, tenant, file, err := prepareQuickBooksSubledgerUpload(e, policy)
	if err != nil {
		return err
	}
	defer file.Close()

	parsed, parseErr := quickbooks.ParseItems(io.LimitReader(file, quickBooksChartMaxUpload))
	if parseErr != nil {
		return e.JSON(http.StatusOK, ledger.QuickBooksItemsResult{
			DryRun:      mode == "preview",
			PreviewRows: []ledger.QuickBooksItemsPreviewRow{},
			CreatedIDs:  []int64{},
			Errors:      []quickbooks.Diagnostic{{Row: 0, Message: parseErr.Error()}},
		})
	}

	var result ledger.QuickBooksItemsResult
	if mode == "preview" {
		result, err = service.PreviewQuickBooksItems(e.Request.Context(), tenant.Principal, tenant.Company.Id, parsed)
	} else {
		result, err = service.CommitQuickBooksItems(e.Request.Context(), tenant.Principal, tenant.Company.Id, parsed)
	}
	if err != nil {
		return quickBooksSubledgerError(e, err)
	}
	return e.JSON(http.StatusOK, result)
}

func handleQuickBooksOpenInvoices(e *core.RequestEvent, policy *access.Access, service *ledger.Service) error {
	mode, tenant, file, err := prepareQuickBooksSubledgerUpload(e, policy)
	if err != nil {
		return err
	}
	defer file.Close()

	conversionDate, useOriginalDate, err := resolveQuickBooksConversionOptions(e, service, tenant, "open_invoices_use_original_date")
	if err != nil {
		return err
	}

	parsed, parseErr := quickbooks.ParseOpenInvoices(io.LimitReader(file, quickBooksChartMaxUpload))
	if parseErr != nil {
		return e.JSON(http.StatusOK, ledger.QuickBooksOpenInvoicesResult{
			DryRun:      mode == "preview",
			PreviewRows: []ledger.QuickBooksOpenInvoicesPreviewRow{},
			CreatedIDs:  []int64{},
			Errors:      []quickbooks.Diagnostic{{Row: 0, Message: parseErr.Error()}},
		})
	}

	var result ledger.QuickBooksOpenInvoicesResult
	if mode == "preview" {
		result, err = service.PreviewQuickBooksOpenInvoices(e.Request.Context(), tenant.Principal, tenant.Company.Id, conversionDate, useOriginalDate, parsed)
	} else {
		result, err = service.CommitQuickBooksOpenInvoices(e.Request.Context(), tenant.Principal, tenant.Company.Id, conversionDate, useOriginalDate, parsed)
	}
	if err != nil {
		return quickBooksSubledgerError(e, err)
	}
	return e.JSON(http.StatusOK, result)
}

func handleQuickBooksOpenBills(e *core.RequestEvent, policy *access.Access, service *ledger.Service) error {
	mode, tenant, file, err := prepareQuickBooksSubledgerUpload(e, policy)
	if err != nil {
		return err
	}
	defer file.Close()

	conversionDate, useOriginalDate, err := resolveQuickBooksConversionOptions(e, service, tenant, "open_bills_use_original_date")
	if err != nil {
		return err
	}

	parsed, parseErr := quickbooks.ParseOpenBills(io.LimitReader(file, quickBooksChartMaxUpload))
	if parseErr != nil {
		return e.JSON(http.StatusOK, ledger.QuickBooksOpenBillsResult{
			DryRun:      mode == "preview",
			PreviewRows: []ledger.QuickBooksOpenBillsPreviewRow{},
			CreatedIDs:  []int64{},
			Errors:      []quickbooks.Diagnostic{{Row: 0, Message: parseErr.Error()}},
		})
	}

	var result ledger.QuickBooksOpenBillsResult
	if mode == "preview" {
		result, err = service.PreviewQuickBooksOpenBills(e.Request.Context(), tenant.Principal, tenant.Company.Id, conversionDate, useOriginalDate, parsed)
	} else {
		result, err = service.CommitQuickBooksOpenBills(e.Request.Context(), tenant.Principal, tenant.Company.Id, conversionDate, useOriginalDate, parsed)
	}
	if err != nil {
		return quickBooksSubledgerError(e, err)
	}
	return e.JSON(http.StatusOK, result)
}

func handleQuickBooksInventoryOpening(e *core.RequestEvent, policy *access.Access, service *ledger.Service) error {
	mode, tenant, file, err := prepareQuickBooksSubledgerUpload(e, policy)
	if err != nil {
		return err
	}
	defer file.Close()

	conversionDate, _, err := resolveQuickBooksConversionOptions(e, service, tenant, "")
	if err != nil {
		return err
	}

	parsed, parseErr := quickbooks.ParseInventoryOpening(io.LimitReader(file, quickBooksChartMaxUpload))
	if parseErr != nil {
		return e.JSON(http.StatusOK, ledger.QuickBooksInventoryOpeningResult{
			DryRun:      mode == "preview",
			PreviewRows: []ledger.QuickBooksInventoryOpeningPreviewRow{},
			CreatedIDs:  []int64{},
			Errors:      []quickbooks.Diagnostic{{Row: 0, Message: parseErr.Error()}},
		})
	}

	var result ledger.QuickBooksInventoryOpeningResult
	if mode == "preview" {
		result, err = service.PreviewQuickBooksInventoryOpening(e.Request.Context(), tenant.Principal, tenant.Company.Id, conversionDate, parsed)
	} else {
		result, err = service.CommitQuickBooksInventoryOpening(e.Request.Context(), tenant.Principal, tenant.Company.Id, conversionDate, parsed)
	}
	if err != nil {
		return quickBooksSubledgerError(e, err)
	}
	return e.JSON(http.StatusOK, result)
}

func handleQuickBooksFixedAssets(e *core.RequestEvent, policy *access.Access, service *ledger.Service) error {
	mode, tenant, file, err := prepareQuickBooksSubledgerUpload(e, policy)
	if err != nil {
		return err
	}
	defer file.Close()

	conversionDate, _, err := resolveQuickBooksConversionOptions(e, service, tenant, "")
	if err != nil {
		return err
	}

	parsed, parseErr := quickbooks.ParseFixedAssets(io.LimitReader(file, quickBooksChartMaxUpload))
	if parseErr != nil {
		return e.JSON(http.StatusOK, ledger.QuickBooksFixedAssetsResult{
			DryRun:      mode == "preview",
			PreviewRows: []ledger.QuickBooksFixedAssetsPreviewRow{},
			CreatedIDs:  []int64{},
			Errors:      []quickbooks.Diagnostic{{Row: 0, Message: parseErr.Error()}},
		})
	}

	var result ledger.QuickBooksFixedAssetsResult
	if mode == "preview" {
		result, err = service.PreviewQuickBooksFixedAssets(e.Request.Context(), tenant.Principal, tenant.Company.Id, conversionDate, parsed)
	} else {
		result, err = service.CommitQuickBooksFixedAssets(e.Request.Context(), tenant.Principal, tenant.Company.Id, conversionDate, parsed)
	}
	if err != nil {
		return quickBooksSubledgerError(e, err)
	}
	return e.JSON(http.StatusOK, result)
}

func quickBooksSubledgerError(e *core.RequestEvent, err error) error {
	switch {
	case errors.Is(err, ledger.ErrInvalidCommand), errors.Is(err, ledger.ErrAmountRange):
		return e.BadRequestError(err.Error(), nil)
	case errors.Is(err, ledger.ErrPeriodLocked):
		return e.Error(http.StatusLocked, "The selected period is locked.", nil)
	default:
		return access.ToAPIError(e, err)
	}
}
