package web

import (
	"database/sql"
	"errors"
	"net/http"
	"strings"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/router"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/ledger"
)

func registerSalesReceiptRoutes(r *router.Router[*core.RequestEvent], base string, policy *access.Access, service *ledger.Service) {
	path := base + "/sales-receipts"
	r.GET(path+"/options", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionCustomers)
		if err != nil {
			return err
		}
		options, err := ledger.LoadSalesReceiptOptions(e.Request.Context(), e.App, tenant.Company)
		if err != nil {
			return documentAPIError(e, err)
		}
		return e.JSON(http.StatusOK, options)
	})
	r.GET(path, func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionCustomers)
		if err != nil {
			return err
		}
		query := e.Request.URL.Query()
		filter := "company = {:company} && deleted_at = ''"
		params := dbx.Params{"company": tenant.Company.Id}
		if search := strings.TrimSpace(query.Get("q")); search != "" {
			filter += " && (sales_receipt_no ~ {:search} || contact.display_name ~ {:search})"
			params["search"] = search
		}
		page := parseListPage(query)
		// PocketBase cannot count a filter that reaches through the contact
		// relation, so slice the ordered set in Go for the page window.
		records, err := e.App.FindRecordsByFilter(ledger.CollectionSalesReceipts, filter, "-receipt_date,-public_id", 0, 0, params)
		if err != nil {
			return e.InternalServerError("Couldn't load sales receipts.", err)
		}
		total := int64(len(records))
		start := page.Offset
		if start > len(records) {
			start = len(records)
		}
		end := start + page.Limit
		if end > len(records) {
			end = len(records)
		}
		records = records[start:end]
		type listRow struct {
			ledger.SalesReceiptResult
			DepositAccountName string `json:"deposit_account_name"`
		}
		items := make([]listRow, 0, len(records))
		for _, record := range records {
			item, err := ledger.ReadSalesReceipt(e.App, record, false)
			if err != nil {
				return documentAPIError(e, err)
			}
			items = append(items, listRow{item, relationDisplayName(e.App, tenant.Company.Id, ledger.CollectionAccounts, record.GetString("deposit_to_account"))})
		}
		return e.JSON(http.StatusOK, map[string]any{"items": items, "meta": paginationMeta(page, total)})
	})

	r.POST(path, func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionCustomers)
		if err != nil {
			return err
		}
		var input ledger.SalesReceiptInput
		if err := decodeStrictJSON(e, &input); err != nil {
			return err
		}
		if input.ID != 0 {
			return e.BadRequestError("Submit a new sales receipt without a body ID.", nil)
		}
		result, err := service.SaveSalesReceipt(e.Request.Context(), tenant.Principal, tenant.Company.Id, input)
		if err != nil {
			return documentAPIError(e, err)
		}
		return e.JSON(http.StatusCreated, result)
	})

	withReceiptID := func(handler func(*core.RequestEvent, *access.AuthorizedTenant, int64) error) func(*core.RequestEvent) error {
		return func(e *core.RequestEvent) error {
			tenant, err := authorizeSectionRoute(e, policy, auth.SectionCustomers)
			if err != nil {
				return err
			}
			id, err := positivePublicID(e.Request.PathValue("id"))
			if err != nil {
				return e.NotFoundError("The requested sales receipt wasn't found.", nil)
			}
			return handler(e, tenant, id)
		}
	}
	r.GET(path+"/{id}", withReceiptID(func(e *core.RequestEvent, tenant *access.AuthorizedTenant, id int64) error {
		record, err := e.App.FindFirstRecordByFilter(ledger.CollectionSalesReceipts,
			"company = {:company} && public_id = {:id} && deleted_at = ''",
			dbx.Params{"company": tenant.Company.Id, "id": id})
		if errors.Is(err, sql.ErrNoRows) {
			return e.NotFoundError("The requested sales receipt wasn't found.", nil)
		}
		if err != nil {
			return documentAPIError(e, err)
		}
		result, err := ledger.ReadSalesReceipt(e.App, record, true)
		if err != nil {
			return documentAPIError(e, err)
		}
		return e.JSON(http.StatusOK, result)
	}))
	r.PUT(path+"/{id}", withReceiptID(func(e *core.RequestEvent, tenant *access.AuthorizedTenant, id int64) error {
		var input ledger.SalesReceiptInput
		if err := decodeStrictJSON(e, &input); err != nil {
			return err
		}
		if input.ID != 0 {
			return e.BadRequestError("Submit the receipt ID in the path.", nil)
		}
		input.ID = id
		return runStaffLedgerAction(e, policy, tenant, ledger.CollectionSalesReceipts, id, func(s *ledger.Service) (ledger.SalesReceiptResult, error) {
			return s.SaveSalesReceipt(e.Request.Context(), tenant.Principal, tenant.Company.Id, input)
		})
	}))
	r.POST(path+"/{id}/actions/{action}", withReceiptID(func(e *core.RequestEvent, tenant *access.AuthorizedTenant, id int64) error {
		ctx := e.Request.Context()
		switch e.Request.PathValue("action") {
		case "post":
			return runStaffLedgerAction(e, policy, tenant, ledger.CollectionSalesReceipts, id, func(s *ledger.Service) (ledger.SalesReceiptResult, error) {
				return s.PostSalesReceipt(ctx, tenant.Principal, tenant.Company.Id, id)
			})
		case "void":
			return runStaffLedgerAction(e, policy, tenant, ledger.CollectionSalesReceipts, id, func(s *ledger.Service) (ledger.SalesReceiptResult, error) {
				return s.VoidSalesReceipt(ctx, tenant.Principal, tenant.Company.Id, id)
			})
		default:
			return e.NotFoundError("The requested sales receipt action wasn't found.", nil)
		}
	}))
	r.DELETE(path+"/{id}", withReceiptID(func(e *core.RequestEvent, tenant *access.AuthorizedTenant, id int64) error {
		err := e.App.RunInTransaction(func(tx core.App) error {
			record, err := tx.FindFirstRecordByFilter(ledger.CollectionSalesReceipts,
				"company = {:company} && public_id = {:id} && deleted_at = ''",
				dbx.Params{"company": tenant.Company.Id, "id": id})
			if err != nil {
				return err
			}
			finish, err := beginStaffActionLease(e, tx, tenant, ledger.CollectionSalesReceipts, record.Id)
			if err != nil {
				return err
			}
			if finish != nil {
				if err := finish(tx); err != nil {
					return err
				}
			}
			return ledger.NewService(tx, policy).DeleteDraftSalesReceipt(e.Request.Context(), tenant.Principal, tenant.Company.Id, id)
		})
		if err != nil {
			return staffActionLeaseError(e, err)
		}
		return e.NoContent(http.StatusNoContent)
	}))
}
