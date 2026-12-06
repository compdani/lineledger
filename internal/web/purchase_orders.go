package web

import (
	"database/sql"
	"errors"
	"net/http"
	"sort"
	"strings"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/router"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/ledger"
)

type purchaseOrderBillRow struct {
	ID         int64  `db:"id" json:"id"`
	BillNo     string `db:"bill_no" json:"bill_no"`
	BillDate   string `db:"bill_date" json:"bill_date"`
	TotalCents int64  `db:"total_cents" json:"total_cents"`
	Status     string `db:"status" json:"status"`
}

// RegisterPurchaseOrderRoutes mounts the staff purchase-order lifecycle:
// list, show, create, update, receive (convert to a draft bill), cancel, and
// soft-delete. Purchase orders do not post.
func RegisterPurchaseOrderRoutes(r *router.Router[*core.RequestEvent], policy *access.Access, service *ledger.Service) {
	base := APIPrefix + "/companies/{slug}"

	r.GET(base+"/purchase-orders", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionVendors)
		if err != nil {
			return err
		}
		orders, err := service.ListPurchaseOrders(e.Request.Context(), tenant.Principal, tenant.Company.Id, "")
		if err != nil {
			return documentAPIError(e, err)
		}
		query := e.Request.URL.Query()
		status := strings.ToLower(strings.TrimSpace(query.Get("status")))
		switch status {
		case "", "all", "open", "partial", "closed", "cancelled":
		default:
			return e.BadRequestError("Choose open, partial, closed or cancelled purchase orders.", nil)
		}
		names, err := companyContactNames(e.App, tenant.Company.Id)
		if err != nil {
			return e.InternalServerError("Couldn't load the vendor names.", err)
		}
		search := strings.ToLower(strings.TrimSpace(query.Get("q")))
		items := make([]ledger.PurchaseOrderResult, 0, len(orders))
		for _, order := range orders {
			if status != "" && status != "all" && order.Status != status {
				continue
			}
			if search != "" && !strings.Contains(strings.ToLower(order.PONo), search) &&
				!strings.Contains(strings.ToLower(names[order.ContactID]), search) {
				continue
			}
			items = append(items, order)
		}
		sort.SliceStable(items, func(i, j int) bool {
			if items[i].PODate != items[j].PODate {
				return items[i].PODate > items[j].PODate
			}
			return items[i].ID > items[j].ID
		})
		page := parseListPage(query)
		total := int64(len(items))
		start := page.Offset
		if start > len(items) {
			start = len(items)
		}
		end := start + page.Limit
		if end > len(items) {
			end = len(items)
		}
		return e.JSON(http.StatusOK, map[string]any{"items": items[start:end], "meta": paginationMeta(page, total)})
	})
	r.GET(base+"/purchase-orders/{id}", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionVendors)
		if err != nil {
			return err
		}
		id, err := positivePublicID(e.Request.PathValue("id"))
		if err != nil {
			return e.NotFoundError("The requested purchase order wasn't found.", nil)
		}
		order, err := service.GetPurchaseOrder(e.Request.Context(), tenant.Principal, tenant.Company.Id, id)
		if err != nil {
			return documentAPIError(e, err)
		}
		bills := make([]purchaseOrderBillRow, 0)
		err = e.App.DB().NewQuery(`
			SELECT public_id AS id, bill_no, bill_date, total_cents, status
			FROM bills
			WHERE company = {:company} AND purchase_order = {:order}
			  AND bill_type = 'vendor' AND deleted_at = ''
			ORDER BY public_id
		`).Bind(dbx.Params{"company": tenant.Company.Id, "order": order.RecordID}).All(&bills)
		if err != nil {
			return e.InternalServerError("Couldn't load related bills.", err)
		}
		return e.JSON(http.StatusOK, struct {
			ledger.PurchaseOrderResult
			Bills []purchaseOrderBillRow `json:"bills"`
		}{order, bills})
	})
	r.POST(base+"/purchase-orders", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionVendors)
		if err != nil {
			return err
		}
		var input ledger.PurchaseOrderInput
		if err := decodeStrictJSON(e, &input); err != nil || input.ID != 0 {
			if err != nil {
				return err
			}
			return e.BadRequestError("Submit one valid purchase order without a body ID.", nil)
		}
		order, err := service.SavePurchaseOrder(e.Request.Context(), tenant.Principal, tenant.Company.Id, input)
		if err != nil {
			return documentAPIError(e, err)
		}
		return e.JSON(http.StatusCreated, order)
	})
	r.PUT(base+"/purchase-orders/{id}", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionVendors)
		if err != nil {
			return err
		}
		id, err := positivePublicID(e.Request.PathValue("id"))
		if err != nil {
			return e.NotFoundError("The requested purchase order wasn't found.", nil)
		}
		var input ledger.PurchaseOrderInput
		if err := decodeStrictJSON(e, &input); err != nil || input.ID != 0 {
			if err != nil {
				return err
			}
			return e.BadRequestError("Submit one valid purchase order without a body ID.", nil)
		}
		input.ID = id
		return runStaffLedgerAction(e, policy, tenant, ledger.CollectionPurchaseOrders, id, func(s *ledger.Service) (ledger.PurchaseOrderResult, error) {
			return s.SavePurchaseOrder(e.Request.Context(), tenant.Principal, tenant.Company.Id, input)
		})
	})
	r.POST(base+"/purchase-orders/{id}/actions/{action}", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionVendors)
		if err != nil {
			return err
		}
		id, err := positivePublicID(e.Request.PathValue("id"))
		if err != nil {
			return e.NotFoundError("The requested purchase order wasn't found.", nil)
		}
		switch e.Request.PathValue("action") {
		case "receive":
			var body struct {
				Lines []struct {
					LineID   int64  `json:"line_id"`
					Quantity string `json:"quantity"`
				} `json:"lines"`
			}
			if err := decodeStrictJSON(e, &body); err != nil {
				return err
			}
			fulfillment := make([]ledger.PurchaseOrderFulfillment, 0, len(body.Lines))
			for _, line := range body.Lines {
				fulfillment = append(fulfillment, ledger.PurchaseOrderFulfillment{LineID: line.LineID, Quantity: line.Quantity})
			}
			return runStaffLedgerAction(e, policy, tenant, ledger.CollectionPurchaseOrders, id, func(s *ledger.Service) (ledger.BillResult, error) {
				return s.FulfillPurchaseOrder(e.Request.Context(), tenant.Principal, tenant.Company.Id, id, fulfillment)
			})
		case "cancel":
			return runStaffLedgerAction(e, policy, tenant, ledger.CollectionPurchaseOrders, id, func(s *ledger.Service) (ledger.PurchaseOrderResult, error) {
				return s.CancelPurchaseOrder(e.Request.Context(), tenant.Principal, tenant.Company.Id, id)
			})
		default:
			return e.NotFoundError("The requested purchase order action wasn't found.", nil)
		}
	})
	r.DELETE(base+"/purchase-orders/{id}", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionVendors)
		if err != nil {
			return err
		}
		id, err := positivePublicID(e.Request.PathValue("id"))
		if err != nil {
			return e.NotFoundError("The requested purchase order wasn't found.", nil)
		}
		if err := runStaffDeleteAction(e, policy, tenant, ledger.CollectionPurchaseOrders, id, func(s *ledger.Service) error {
			return s.DeletePurchaseOrder(e.Request.Context(), tenant.Principal, tenant.Company.Id, id)
		}); err != nil {
			return err
		}
		return e.NoContent(http.StatusNoContent)
	})
}

// RegisterVendorCreditRoutes mounts the staff vendor-credit lifecycle: list,
// show, create, update, post/repost, void, and soft-delete drafts.
func RegisterVendorCreditRoutes(r *router.Router[*core.RequestEvent], policy *access.Access, service *ledger.Service) {
	base := APIPrefix + "/companies/{slug}"

	r.GET(base+"/vendor-credits", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionVendors)
		if err != nil {
			return err
		}
		credits, err := service.ListVendorCredits(e.Request.Context(), tenant.Principal, tenant.Company.Id)
		if err != nil {
			return documentAPIError(e, err)
		}
		query := e.Request.URL.Query()
		status := strings.ToLower(strings.TrimSpace(query.Get("status")))
		if status == "all" {
			status = ""
		}
		names, err := companyContactNames(e.App, tenant.Company.Id)
		if err != nil {
			return e.InternalServerError("Couldn't load the vendor names.", err)
		}
		search := strings.ToLower(strings.TrimSpace(query.Get("q")))
		items := make([]ledger.VendorCreditResult, 0, len(credits))
		for _, credit := range credits {
			if status != "" && credit.Status != status {
				continue
			}
			if search != "" && !strings.Contains(strings.ToLower(credit.VendorCreditNo), search) &&
				!strings.Contains(names[credit.ContactID], search) {
				continue
			}
			items = append(items, credit)
		}
		sort.SliceStable(items, func(i, j int) bool {
			if items[i].CreditDate != items[j].CreditDate {
				return items[i].CreditDate > items[j].CreditDate
			}
			return items[i].ID > items[j].ID
		})
		page := parseListPage(query)
		total := int64(len(items))
		start := page.Offset
		if start > len(items) {
			start = len(items)
		}
		end := start + page.Limit
		if end > len(items) {
			end = len(items)
		}
		return e.JSON(http.StatusOK, map[string]any{"items": items[start:end], "meta": paginationMeta(page, total)})
	})
	r.GET(base+"/vendor-credits/{id}", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionVendors)
		if err != nil {
			return err
		}
		id, err := positivePublicID(e.Request.PathValue("id"))
		if err != nil {
			return e.NotFoundError("The requested vendor credit wasn't found.", nil)
		}
		credit, err := service.GetVendorCredit(e.Request.Context(), tenant.Principal, tenant.Company.Id, id)
		if err != nil {
			return documentAPIError(e, err)
		}
		return e.JSON(http.StatusOK, credit)
	})
	r.POST(base+"/vendor-credits", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionVendors)
		if err != nil {
			return err
		}
		var input ledger.VendorCreditInput
		if err := decodeStrictJSON(e, &input); err != nil || input.ID != 0 {
			if err != nil {
				return err
			}
			return e.BadRequestError("Submit one valid vendor credit without a body ID.", nil)
		}
		credit, err := service.SaveVendorCredit(e.Request.Context(), tenant.Principal, tenant.Company.Id, input)
		if err != nil {
			return documentAPIError(e, err)
		}
		return e.JSON(http.StatusCreated, credit)
	})
	r.PUT(base+"/vendor-credits/{id}", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionVendors)
		if err != nil {
			return err
		}
		id, err := positivePublicID(e.Request.PathValue("id"))
		if err != nil {
			return e.NotFoundError("The requested vendor credit wasn't found.", nil)
		}
		var input ledger.VendorCreditInput
		if err := decodeStrictJSON(e, &input); err != nil || input.ID != 0 {
			if err != nil {
				return err
			}
			return e.BadRequestError("Submit one valid vendor credit without a body ID.", nil)
		}
		input.ID = id
		return runStaffLedgerAction(e, policy, tenant, ledger.CollectionVendorCredits, id, func(s *ledger.Service) (ledger.VendorCreditResult, error) {
			return s.SaveVendorCredit(e.Request.Context(), tenant.Principal, tenant.Company.Id, input)
		})
	})
	r.POST(base+"/vendor-credits/{id}/actions/{action}", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionVendors)
		if err != nil {
			return err
		}
		id, err := positivePublicID(e.Request.PathValue("id"))
		if err != nil {
			return e.NotFoundError("The requested vendor credit wasn't found.", nil)
		}
		switch e.Request.PathValue("action") {
		case "post":
			return runStaffLedgerAction(e, policy, tenant, ledger.CollectionVendorCredits, id, func(s *ledger.Service) (ledger.VendorCreditResult, error) {
				return s.PostVendorCredit(e.Request.Context(), tenant.Principal, tenant.Company.Id, id)
			})
		case "void":
			return runStaffLedgerAction(e, policy, tenant, ledger.CollectionVendorCredits, id, func(s *ledger.Service) (ledger.VendorCreditResult, error) {
				return s.VoidVendorCredit(e.Request.Context(), tenant.Principal, tenant.Company.Id, id)
			})
		default:
			return e.NotFoundError("The requested vendor credit action wasn't found.", nil)
		}
	})
	r.DELETE(base+"/vendor-credits/{id}", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionVendors)
		if err != nil {
			return err
		}
		id, err := positivePublicID(e.Request.PathValue("id"))
		if err != nil {
			return e.NotFoundError("The requested vendor credit wasn't found.", nil)
		}
		if err := runStaffDeleteAction(e, policy, tenant, ledger.CollectionVendorCredits, id, func(s *ledger.Service) error {
			return s.DeleteDraftVendorCredit(e.Request.Context(), tenant.Principal, tenant.Company.Id, id)
		}); err != nil {
			return err
		}
		return e.NoContent(http.StatusNoContent)
	})
}

// runStaffDeleteAction takes the editor's lease before a soft delete, then
// removes the record. It finishes the lease first because a deleted record no
// longer passes the lease's live-record check.
func runStaffDeleteAction(e *core.RequestEvent, policy *access.Access, tenant *access.AuthorizedTenant,
	resource string, id int64, apply func(*ledger.Service) error) error {
	err := e.App.RunInTransaction(func(tx core.App) error {
		record, err := tx.FindFirstRecordByFilter(resource, "company = {:company} && public_id = {:id} && deleted_at = ''",
			dbx.Params{"company": tenant.Company.Id, "id": id})
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return ledger.ErrDocumentNotFound
			}
			return err
		}
		finish, err := beginStaffActionLease(e, tx, tenant, resource, record.Id)
		if err != nil {
			return err
		}
		if finish != nil {
			if err := finish(tx); err != nil {
				return err
			}
		}
		return apply(ledger.NewService(tx, policy))
	})
	if err != nil {
		return staffActionLeaseError(e, err)
	}
	return nil
}
