package web

import (
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/router"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/ledger"
)

type billAppliedPaymentRow struct {
	PaymentID   int64  `db:"payment_id" json:"payment_id"`
	PaymentNo   string `db:"payment_no" json:"payment_no"`
	PaymentDate string `db:"payment_date" json:"payment_date"`
	AmountCents int64  `db:"amount_cents" json:"amount_cents"`
}

// RegisterSubledgerDocumentRoutes mounts Work Items 33, 34, and 39 AR/AP
// document lifecycle endpoints (invoices, credit memos, customer receipts,
// bills, bill payments) and the AR/AP aging report endpoint.
func RegisterSubledgerDocumentRoutes(r *router.Router[*core.RequestEvent], policy *access.Access, service *ledger.Service) {
	base := APIPrefix + "/companies/{slug}"

	registerSalesReceiptRoutes(r, base, policy, service)
	registerDocumentPrintRoutes(r, policy, base)
	for report, kind := range map[string]ledger.AgingKind{"open-invoices": ledger.AgingReceivable, "open-bills": ledger.AgingPayable} {
		r.POST(base+"/reports/"+report+"/reconcile", func(e *core.RequestEvent) error {
			tenant, err := authorizeSectionRoute(e, policy, auth.SectionReports)
			if err != nil {
				return err
			}
			result, err := service.ReconcileDocuments(e.Request.Context(), tenant.Principal, tenant.Company.Id, kind, 0)
			if err != nil {
				return documentAPIError(e, err)
			}
			return e.JSON(http.StatusOK, result)
		})
	}

	// Invoices
	r.GET(base+"/invoices", func(e *core.RequestEvent) error {
		return listSubledgerDocs(e, policy, auth.SectionCustomers, ledger.CollectionInvoices, "invoice_no,invoice_date,due_date,status,subtotal_cents,tax_cents,total_cents,amount_paid_cents,reconciled_cents,customer_po,memo,updated")
	})
	r.GET(base+"/invoices/{id}", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionCustomers)
		if err != nil {
			return err
		}
		id, err := positivePublicID(e.Request.PathValue("id"))
		if err != nil {
			return e.NotFoundError("The requested invoice wasn't found.", nil)
		}
		detail, err := loadInvoiceDetail(e, tenant, id)
		if err != nil {
			return documentAPIError(e, err)
		}
		return e.JSON(http.StatusOK, detail)
	})
	r.POST(base+"/invoices", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionCustomers)
		if err != nil {
			return err
		}
		var input ledger.InvoiceInput
		if err := decodeStrictJSON(e, &input); err != nil || input.ID != 0 {
			if err != nil {
				return err
			}
			return e.BadRequestError("Submit one valid invoice without a body ID.", nil)
		}
		res, err := service.SaveInvoice(e.Request.Context(), tenant.Principal, tenant.Company.Id, input)
		if err != nil {
			return documentAPIError(e, err)
		}
		return e.JSON(http.StatusCreated, res)
	})
	r.PUT(base+"/invoices/{id}", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionCustomers)
		if err != nil {
			return err
		}
		id, err := positivePublicID(e.Request.PathValue("id"))
		if err != nil {
			return e.NotFoundError("The requested invoice wasn't found.", nil)
		}
		var input ledger.InvoiceInput
		if err := decodeStrictJSON(e, &input); err != nil || input.ID != 0 {
			if err != nil {
				return err
			}
			return e.BadRequestError("Submit one valid invoice without a body ID.", nil)
		}
		input.ID = id
		// GuardsEditLockedForm: a staff save honours the editor's lease and
		// refuses while someone else holds it.
		return runStaffLedgerAction(e, policy, tenant, ledger.CollectionInvoices, id, func(s *ledger.Service) (ledger.InvoiceResult, error) {
			return s.SaveInvoice(e.Request.Context(), tenant.Principal, tenant.Company.Id, input)
		})
	})
	r.POST(base+"/invoices/{id}/actions/{action}", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionCustomers)
		if err != nil {
			return err
		}
		id, err := positivePublicID(e.Request.PathValue("id"))
		if err != nil {
			return e.NotFoundError("The requested invoice wasn't found.", nil)
		}
		switch e.Request.PathValue("action") {
		case "reconcile":
			result, err := service.ReconcileDocuments(e.Request.Context(), tenant.Principal, tenant.Company.Id, ledger.AgingReceivable, id)
			if err != nil {
				return documentAPIError(e, err)
			}
			return e.JSON(http.StatusOK, result)
		case "refund":
			return runStaffRefund(e, policy, tenant, ledger.CollectionInvoices, id, func(s *ledger.Service, req refundRequest) (ledger.CustomerRefundResult, error) {
				if req.RefundedReceiptID == 0 {
					return ledger.CustomerRefundResult{}, fmt.Errorf("%w: refunded_receipt_id is required", ledger.ErrInvalidDocument)
				}
				return s.RefundCustomerCredit(e.Request.Context(), tenant.Principal, tenant.Company.Id, req.toInput(0, 0, id))
			})
		case "post":
			return runStaffLedgerAction(e, policy, tenant, ledger.CollectionInvoices, id, func(s *ledger.Service) (ledger.InvoiceResult, error) {
				return s.PostInvoice(e.Request.Context(), tenant.Principal, tenant.Company.Id, id)
			})
		case "void":
			return runStaffLedgerAction(e, policy, tenant, ledger.CollectionInvoices, id, func(s *ledger.Service) (ledger.InvoiceResult, error) {
				return s.VoidInvoice(e.Request.Context(), tenant.Principal, tenant.Company.Id, id)
			})
		default:
			return e.NotFoundError("The requested invoice action wasn't found.", nil)
		}
	})

	r.PUT(base+"/invoices/{id}/payment-schedule", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionCustomers)
		if err != nil {
			return err
		}
		id, err := positivePublicID(e.Request.PathValue("id"))
		if err != nil {
			return e.NotFoundError("The requested invoice wasn't found.", nil)
		}
		var inputs []ledger.InvoicePaymentRequestInput
		if err := decodeStrictJSON(e, &inputs); err != nil {
			return err
		}
		if inputs == nil {
			inputs = []ledger.InvoicePaymentRequestInput{}
		}
		// Laravel's savePaymentSchedule is #[GuardsEditLock] on the invoice, so
		// the save shares the invoice form's server lease.
		return runStaffLedgerAction(e, policy, tenant, ledger.CollectionInvoices, id, func(s *ledger.Service) (ledger.InvoicePaymentSchedule, error) {
			return s.SaveInvoicePaymentRequests(e.Request.Context(), tenant.Principal, tenant.Company.Id, id, inputs)
		})
	})

	// Credit Memos
	r.GET(base+"/credit-memos", func(e *core.RequestEvent) error {
		return listSubledgerDocs(e, policy, auth.SectionCustomers, ledger.CollectionCreditMemos, "credit_memo_no,credit_memo_date,status,subtotal_cents,tax_cents,total_cents,memo,updated")
	})
	r.GET(base+"/credit-memos/{id}", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionCustomers)
		if err != nil {
			return err
		}
		id, err := positivePublicID(e.Request.PathValue("id"))
		if err != nil {
			return e.NotFoundError("The requested credit memo wasn't found.", nil)
		}
		detail, err := loadCreditMemoDetail(e, tenant, id)
		if err != nil {
			return documentAPIError(e, err)
		}
		return e.JSON(http.StatusOK, detail)
	})
	r.POST(base+"/credit-memos", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionCustomers)
		if err != nil {
			return err
		}
		var input ledger.CreditMemoInput
		if err := decodeStrictJSON(e, &input); err != nil {
			return err
		}
		if input.ID != 0 {
			// An update honours the editor's lease (GuardsEditLockedForm).
			return runStaffLedgerAction(e, policy, tenant, ledger.CollectionCreditMemos, input.ID, func(s *ledger.Service) (ledger.CreditMemoResult, error) {
				return s.SaveCreditMemo(e.Request.Context(), tenant.Principal, tenant.Company.Id, input)
			})
		}
		res, err := service.SaveCreditMemo(e.Request.Context(), tenant.Principal, tenant.Company.Id, input)
		if err != nil {
			return documentAPIError(e, err)
		}
		return e.JSON(http.StatusCreated, res)
	})
	r.PUT(base+"/credit-memos/{id}", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionCustomers)
		if err != nil {
			return err
		}
		id, err := positivePublicID(e.Request.PathValue("id"))
		if err != nil {
			return e.NotFoundError("The requested credit memo wasn't found.", nil)
		}
		var input ledger.CreditMemoInput
		if err := decodeStrictJSON(e, &input); err != nil {
			return err
		}
		if input.ID != 0 {
			return e.BadRequestError("Submit the credit memo ID in the path.", nil)
		}
		input.ID = id
		return runStaffLedgerAction(e, policy, tenant, ledger.CollectionCreditMemos, id, func(s *ledger.Service) (ledger.CreditMemoResult, error) {
			return s.SaveCreditMemo(e.Request.Context(), tenant.Principal, tenant.Company.Id, input)
		})
	})
	r.DELETE(base+"/credit-memos/{id}", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionCustomers)
		if err != nil {
			return err
		}
		id, err := positivePublicID(e.Request.PathValue("id"))
		if err != nil {
			return e.NotFoundError("The requested credit memo wasn't found.", nil)
		}
		record, err := findCompanyDocument(e, tenant, ledger.CollectionCreditMemos, id)
		if err != nil {
			return documentAPIError(e, err)
		}
		err = e.App.RunInTransaction(func(tx core.App) error {
			finish, err := beginStaffActionLease(e, tx, tenant, ledger.CollectionCreditMemos, record.Id)
			if err != nil {
				return err
			}
			if finish != nil {
				if err := finish(tx); err != nil {
					return err
				}
			}
			return ledger.NewService(tx, policy).DeleteDraftCreditMemo(e.Request.Context(), tenant.Principal, tenant.Company.Id, id)
		})
		if err != nil {
			return staffActionLeaseError(e, err)
		}
		return e.NoContent(http.StatusNoContent)
	})
	r.POST(base+"/credit-memos/{id}/actions/{action}", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionCustomers)
		if err != nil {
			return err
		}
		id, err := positivePublicID(e.Request.PathValue("id"))
		if err != nil {
			return e.NotFoundError("The requested credit memo wasn't found.", nil)
		}
		switch e.Request.PathValue("action") {
		case "post":
			return runStaffLedgerAction(e, policy, tenant, ledger.CollectionCreditMemos, id, func(s *ledger.Service) (ledger.CreditMemoResult, error) {
				return s.PostCreditMemo(e.Request.Context(), tenant.Principal, tenant.Company.Id, id)
			})
		case "void":
			return runStaffLedgerAction(e, policy, tenant, ledger.CollectionCreditMemos, id, func(s *ledger.Service) (ledger.CreditMemoResult, error) {
				return s.VoidCreditMemo(e.Request.Context(), tenant.Principal, tenant.Company.Id, id)
			})
		case "refund":
			return runStaffRefund(e, policy, tenant, ledger.CollectionCreditMemos, id, func(s *ledger.Service, req refundRequest) (ledger.CustomerRefundResult, error) {
				return s.RefundCustomerCredit(e.Request.Context(), tenant.Principal, tenant.Company.Id, req.toInput(id, 0, req.FromInvoiceID))
			})
		default:
			return e.NotFoundError("The requested credit memo action wasn't found.", nil)
		}
	})

	// Customer Receipts
	r.GET(base+"/customer-receipts", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionCustomers)
		if err != nil {
			return err
		}
		query := e.Request.URL.Query()
		filter := "company = {:company} && deleted_at = ''"
		params := dbx.Params{"company": tenant.Company.Id}
		if status := strings.TrimSpace(query.Get("status")); status != "" && status != "all" {
			filter += " && status = {:status}"
			params["status"] = status
		}
		if search := strings.TrimSpace(query.Get("q")); search != "" {
			filter += " && (receipt_no ~ {:search} || (" + listContactNameFilter + "))"
			params["search"] = search
		}
		page := parseListPage(query)
		total, err := countRecordsByFilter(e.App, ledger.CollectionCustomerReceipts, filter, params)
		if err != nil {
			return e.InternalServerError("Couldn't count receipts.", err)
		}
		records, err := e.App.FindRecordsByFilter(ledger.CollectionCustomerReceipts, filter, "-receipt_date,-public_id", page.Limit, page.Offset, params)
		if err != nil {
			return e.InternalServerError("Couldn't load receipts.", err)
		}
		items := make([]map[string]any, 0, len(records))
		for _, record := range records {
			result, err := ledger.ReadCustomerReceipt(e.App, record)
			if err != nil {
				return documentAPIError(e, err)
			}
			items = append(items, customerReceiptRow(e.App, tenant.Company.Id, record, result))
		}
		return e.JSON(http.StatusOK, map[string]any{"items": items, "meta": paginationMeta(page, total)})
	})
	r.GET(base+"/customer-receipts/{id}", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionCustomers)
		if err != nil {
			return err
		}
		id, err := positivePublicID(e.Request.PathValue("id"))
		if err != nil {
			return e.NotFoundError("The requested receipt wasn't found.", nil)
		}
		detail, err := loadCustomerReceiptDetail(e, tenant, id)
		if err != nil {
			return documentAPIError(e, err)
		}
		return e.JSON(http.StatusOK, detail)
	})
	r.POST(base+"/customer-receipts", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionCustomers)
		if err != nil {
			return err
		}
		var input ledger.CustomerReceiptInput
		if err := decodeStrictJSON(e, &input); err != nil {
			return err
		}
		if input.ID != 0 {
			// An update honours the editor's lease (GuardsEditLockedForm).
			return runStaffLedgerAction(e, policy, tenant, ledger.CollectionCustomerReceipts, input.ID, func(s *ledger.Service) (ledger.CustomerReceiptResult, error) {
				return s.SaveCustomerReceipt(e.Request.Context(), tenant.Principal, tenant.Company.Id, input)
			})
		}
		res, err := service.SaveCustomerReceipt(e.Request.Context(), tenant.Principal, tenant.Company.Id, input)
		if err != nil {
			return documentAPIError(e, err)
		}
		return e.JSON(http.StatusCreated, res)
	})
	r.PUT(base+"/customer-receipts/{id}", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionCustomers)
		if err != nil {
			return err
		}
		id, err := positivePublicID(e.Request.PathValue("id"))
		if err != nil {
			return e.NotFoundError("The requested receipt wasn't found.", nil)
		}
		var input ledger.CustomerReceiptInput
		if err := decodeStrictJSON(e, &input); err != nil {
			return err
		}
		if input.ID != 0 {
			return e.BadRequestError("Submit the receipt ID in the path.", nil)
		}
		input.ID = id
		return runStaffLedgerAction(e, policy, tenant, ledger.CollectionCustomerReceipts, id, func(s *ledger.Service) (ledger.CustomerReceiptResult, error) {
			return s.SaveCustomerReceipt(e.Request.Context(), tenant.Principal, tenant.Company.Id, input)
		})
	})
	r.DELETE(base+"/customer-receipts/{id}", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionCustomers)
		if err != nil {
			return err
		}
		id, err := positivePublicID(e.Request.PathValue("id"))
		if err != nil {
			return e.NotFoundError("The requested receipt wasn't found.", nil)
		}
		record, err := findCompanyDocument(e, tenant, ledger.CollectionCustomerReceipts, id)
		if err != nil {
			return documentAPIError(e, err)
		}
		err = e.App.RunInTransaction(func(tx core.App) error {
			finish, err := beginStaffActionLease(e, tx, tenant, ledger.CollectionCustomerReceipts, record.Id)
			if err != nil {
				return err
			}
			if finish != nil {
				if err := finish(tx); err != nil {
					return err
				}
			}
			return ledger.NewService(tx, policy).DeleteDraftCustomerReceipt(e.Request.Context(), tenant.Principal, tenant.Company.Id, id)
		})
		if err != nil {
			return staffActionLeaseError(e, err)
		}
		return e.NoContent(http.StatusNoContent)
	})
	r.POST(base+"/customer-receipts/{id}/actions/{action}", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionCustomers)
		if err != nil {
			return err
		}
		id, err := positivePublicID(e.Request.PathValue("id"))
		if err != nil {
			return e.NotFoundError("The requested receipt wasn't found.", nil)
		}
		switch e.Request.PathValue("action") {
		case "post":
			return runStaffLedgerAction(e, policy, tenant, ledger.CollectionCustomerReceipts, id, func(s *ledger.Service) (ledger.CustomerReceiptResult, error) {
				return s.PostCustomerReceipt(e.Request.Context(), tenant.Principal, tenant.Company.Id, id)
			})
		case "void":
			return runStaffLedgerAction(e, policy, tenant, ledger.CollectionCustomerReceipts, id, func(s *ledger.Service) (ledger.CustomerReceiptResult, error) {
				return s.VoidCustomerReceipt(e.Request.Context(), tenant.Principal, tenant.Company.Id, id)
			})
		case "refund":
			return runStaffRefund(e, policy, tenant, ledger.CollectionCustomerReceipts, id, func(s *ledger.Service, req refundRequest) (ledger.CustomerRefundResult, error) {
				return s.RefundCustomerCredit(e.Request.Context(), tenant.Principal, tenant.Company.Id, req.toInput(0, id, req.FromInvoiceID))
			})
		default:
			return e.NotFoundError("The requested receipt action wasn't found.", nil)
		}
	})

	r.POST(base+"/currencies", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionSettings)
		if err != nil {
			return err
		}
		var input struct {
			CurrencyCode string `json:"currency_code"`
		}
		if err := decodeStrictJSON(e, &input); err != nil {
			return err
		}
		result, err := service.EnableCompanyCurrency(e.Request.Context(), tenant.Principal, tenant.Company.Id, input.CurrencyCode)
		if err != nil {
			return documentAPIError(e, err)
		}
		return e.JSON(http.StatusOK, result)
	})

	// Bills
	r.GET(base+"/bills", func(e *core.RequestEvent) error {
		return listSubledgerDocs(e, policy, auth.SectionVendors, ledger.CollectionBills, "bill_type,bill_no,vendor_reference,bill_date,due_date,status,subtotal_cents,tax_cents,total_cents,amount_paid_cents,reconciled_cents,currency_code,fx_rate,has_home_total_cents,home_total_cents,memo,updated")
	})
	r.GET(base+"/bills/options", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionVendors)
		if err != nil {
			return err
		}
		if kind := e.Request.URL.Query().Get("picker"); kind != "" {
			return respondFormOptions(e, tenant, "bills", kind)
		}
		options, err := loadBillOptions(e.App, tenant)
		if err != nil {
			return e.InternalServerError("Couldn't load bill options.", err)
		}
		return e.JSON(http.StatusOK, options)
	})
	// Laravel's duplicateBillNoExists: another live bill of this supplier with
	// the same reference. The form asks, so paging can't hide a match.
	r.GET(base+"/bills/duplicate", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionVendors)
		if err != nil {
			return err
		}
		query := e.Request.URL.Query()
		reference := strings.TrimSpace(query.Get("vendor_reference"))
		contactID, err := positivePublicID(query.Get("contact_id"))
		if err != nil {
			return e.BadRequestError("Choose a vendor.", nil)
		}
		if reference == "" || !tenant.Company.GetBool("warn_duplicate_bill_no") {
			return e.JSON(http.StatusOK, map[string]bool{"duplicate": false})
		}
		found, err := e.App.FindRecordsByFilter(ledger.CollectionBills,
			"company = {:company} && contact.company = {:company} && contact.public_id = {:contact} && vendor_reference = {:reference} && status != 'voided' && deleted_at = '' && public_id != {:except}",
			"", 1, 0, dbx.Params{"company": tenant.Company.Id, "contact": contactID, "reference": reference, "except": query.Get("except")})
		if err != nil {
			return e.InternalServerError("Couldn't check the bill number.", err)
		}
		return e.JSON(http.StatusOK, map[string]bool{"duplicate": len(found) > 0})
	})
	r.GET(base+"/bills/{id}", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionVendors)
		if err != nil {
			return err
		}
		id, err := positivePublicID(e.Request.PathValue("id"))
		if err != nil {
			return e.NotFoundError("The requested bill wasn't found.", nil)
		}
		record, err := findCompanyDocument(e, tenant, ledger.CollectionBills, id)
		if err != nil {
			return documentAPIError(e, err)
		}
		if record.GetString("bill_type") != "vendor" {
			return e.NotFoundError("The requested bill wasn't found.", nil)
		}
		result, err := ledger.ReadBill(e.App, record)
		if err != nil {
			return documentAPIError(e, err)
		}
		payments := make([]billAppliedPaymentRow, 0)
		err = e.App.DB().NewQuery(`
			SELECT p.public_id AS payment_id, p.payment_no, p.payment_date, a.amount_cents
			FROM bill_payment_applications AS a
			JOIN bill_payments AS p ON p.id = a.bill_payment AND p.company = a.company
			WHERE a.company = {:company} AND a.bill = {:bill}
			  AND p.payment_type = 'vendor' AND p.status != 'voided' AND p.deleted_at = ''
			ORDER BY p.payment_date, a.public_id
		`).Bind(dbx.Params{"company": tenant.Company.Id, "bill": record.Id}).All(&payments)
		if err != nil {
			return e.InternalServerError("Couldn't load applied payments.", err)
		}
		return e.JSON(http.StatusOK, struct {
			ledger.BillResult
			AppliedPayments []billAppliedPaymentRow `json:"applied_payments"`
		}{result, payments})
	})
	r.POST(base+"/bills", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionVendors)
		if err != nil {
			return err
		}
		var input ledger.BillInput
		if err := decodeStrictJSON(e, &input); err != nil || input.ID != 0 {
			if err != nil {
				return err
			}
			return e.BadRequestError("Submit one valid bill without a body ID.", nil)
		}
		if key := e.Request.Header.Get("Idempotency-Key"); key != "" {
			input.IdempotencyKey = key
		}
		res, err := service.SaveBill(e.Request.Context(), tenant.Principal, tenant.Company.Id, input)
		if err != nil {
			return documentAPIError(e, err)
		}
		return e.JSON(http.StatusCreated, res)
	})
	r.PUT(base+"/bills/{id}", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionVendors)
		if err != nil {
			return err
		}
		id, err := positivePublicID(e.Request.PathValue("id"))
		if err != nil {
			return e.NotFoundError("The requested bill wasn't found.", nil)
		}
		var input ledger.BillInput
		if err := decodeStrictJSON(e, &input); err != nil || input.ID != 0 {
			if err != nil {
				return err
			}
			return e.BadRequestError("Submit one valid bill without a body ID.", nil)
		}
		input.ID = id
		if key := e.Request.Header.Get("Idempotency-Key"); key != "" {
			input.IdempotencyKey = key
		}
		return runStaffLedgerAction(e, policy, tenant, ledger.CollectionBills, id, func(s *ledger.Service) (ledger.BillResult, error) {
			return s.SaveBill(e.Request.Context(), tenant.Principal, tenant.Company.Id, input)
		})
	})
	r.POST(base+"/bills/{id}/actions/{action}", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionVendors)
		if err != nil {
			return err
		}
		id, err := positivePublicID(e.Request.PathValue("id"))
		if err != nil {
			return e.NotFoundError("The requested bill wasn't found.", nil)
		}
		switch e.Request.PathValue("action") {
		case "reconcile":
			result, err := service.ReconcileDocuments(e.Request.Context(), tenant.Principal, tenant.Company.Id, ledger.AgingPayable, id)
			if err != nil {
				return documentAPIError(e, err)
			}
			return e.JSON(http.StatusOK, result)
		case "post":
			return runStaffLedgerAction(e, policy, tenant, ledger.CollectionBills, id, func(s *ledger.Service) (ledger.BillResult, error) {
				return s.PostBill(e.Request.Context(), tenant.Principal, tenant.Company.Id, id)
			})
		case "void":
			return runStaffLedgerAction(e, policy, tenant, ledger.CollectionBills, id, func(s *ledger.Service) (ledger.BillResult, error) {
				return s.VoidBill(e.Request.Context(), tenant.Principal, tenant.Company.Id, id)
			})
		default:
			return e.NotFoundError("The requested bill action wasn't found.", nil)
		}
	})

	// Bill Payments
	r.POST(base+"/bill-payments", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionVendors)
		if err != nil {
			return err
		}
		var input ledger.BillPaymentInput
		post := false
		{
			var body struct {
				ledger.BillPaymentInput
				Post bool `json:"post"`
			}
			if err := decodeStrictJSON(e, &body); err != nil {
				return err
			}
			input, post = body.BillPaymentInput, body.Post
		}
		if key := e.Request.Header.Get("Idempotency-Key"); key != "" {
			input.IdempotencyKey = key
		}
		if post {
			return saveAndPostStaffBillPayment(e, policy, tenant, input)
		}
		if input.ID != 0 {
			// An update honours the editor's lease (GuardsEditLockedForm).
			return runStaffLedgerAction(e, policy, tenant, ledger.CollectionBillPayments, input.ID, func(s *ledger.Service) (ledger.BillPaymentResult, error) {
				return s.SaveBillPayment(e.Request.Context(), tenant.Principal, tenant.Company.Id, input)
			})
		}
		res, err := service.SaveBillPayment(e.Request.Context(), tenant.Principal, tenant.Company.Id, input)
		if err != nil {
			return documentAPIError(e, err)
		}
		return e.JSON(http.StatusCreated, res)
	})
	r.PUT(base+"/bill-payments/{id}", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionVendors)
		if err != nil {
			return err
		}
		id, err := positivePublicID(e.Request.PathValue("id"))
		if err != nil {
			return e.NotFoundError("The requested bill payment wasn't found.", nil)
		}
		var input ledger.BillPaymentInput
		if err := decodeStrictJSON(e, &input); err != nil || input.ID != 0 {
			if err != nil {
				return err
			}
			return e.BadRequestError("Submit one valid bill payment without a body ID.", nil)
		}
		input.ID = id
		if key := e.Request.Header.Get("Idempotency-Key"); key != "" {
			input.IdempotencyKey = key
		}
		return runStaffLedgerAction(e, policy, tenant, ledger.CollectionBillPayments, id, func(s *ledger.Service) (ledger.BillPaymentResult, error) {
			return s.SaveBillPayment(e.Request.Context(), tenant.Principal, tenant.Company.Id, input)
		})
	})
	r.POST(base+"/bill-payments/{id}/actions/{action}", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionVendors)
		if err != nil {
			return err
		}
		id, err := positivePublicID(e.Request.PathValue("id"))
		if err != nil {
			return e.NotFoundError("The requested bill payment wasn't found.", nil)
		}
		switch e.Request.PathValue("action") {
		case "post":
			return runStaffLedgerAction(e, policy, tenant, ledger.CollectionBillPayments, id, func(s *ledger.Service) (ledger.BillPaymentResult, error) {
				return s.PostBillPayment(e.Request.Context(), tenant.Principal, tenant.Company.Id, id)
			})
		case "void":
			return runStaffLedgerAction(e, policy, tenant, ledger.CollectionBillPayments, id, func(s *ledger.Service) (ledger.BillPaymentResult, error) {
				return s.VoidBillPayment(e.Request.Context(), tenant.Principal, tenant.Company.Id, id)
			})
		default:
			return e.NotFoundError("The requested bill payment action wasn't found.", nil)
		}
	})

	// AR / AP Aging Report
	r.GET(base+"/reports/aging", func(e *core.RequestEvent) error {
		tenant, err := authorizeSectionRoute(e, policy, auth.SectionReports)
		if err != nil {
			return err
		}
		kind := ledger.AgingKind(strings.ToLower(strings.TrimSpace(e.Request.URL.Query().Get("kind"))))
		if kind == "" {
			kind = ledger.AgingReceivable
		}
		asOf := strings.TrimSpace(e.Request.URL.Query().Get("as_of"))
		report, err := service.AgingReport(e.Request.Context(), tenant.Principal, tenant.Company.Id, asOf, kind)
		if err != nil {
			return documentAPIError(e, err)
		}
		return e.JSON(http.StatusOK, report)
	})
}

func authorizeAnySectionRoute(e *core.RequestEvent, policy *access.Access, sections ...auth.Section) (*access.AuthorizedTenant, error) {
	e.Response.Header().Set("Cache-Control", "no-store")
	actor, err := policy.AuthenticateRequest(e.App, e)
	if err != nil {
		return nil, access.ToAPIError(e, err)
	}
	tenant, err := policy.AuthorizeCompanyBySlug(e.App, actor, e.Request.PathValue("slug"), access.CompanyAuthOptions{
		AllowedAudiences: []access.ActorKind{access.ActorStaff},
		AnySection:       sections,
	})
	if err != nil {
		return nil, access.ToAPIError(e, err)
	}
	return tenant, nil
}

func authorizeSectionRoute(e *core.RequestEvent, policy *access.Access, section auth.Section) (*access.AuthorizedTenant, error) {
	e.Response.Header().Set("Cache-Control", "no-store")
	actor, err := policy.AuthenticateRequest(e.App, e)
	if err != nil {
		return nil, access.ToAPIError(e, err)
	}
	tenant, err := policy.AuthorizeSection(e.App, actor, e.Request.PathValue("slug"), section)
	if err != nil {
		return nil, access.ToAPIError(e, err)
	}
	return tenant, nil
}

// companyContactNames maps each live contact's public id to its lower-cased
// display name for the lists whose Laravel search matches the related party.
func companyContactNames(app core.App, companyID string) (map[int64]string, error) {
	records, err := app.FindRecordsByFilter(ledger.CollectionContacts,
		"company = {:company} && deleted_at = ''", "display_name", 0, 0,
		dbx.Params{"company": companyID})
	if err != nil {
		return nil, err
	}
	out := make(map[int64]string, len(records))
	for _, rec := range records {
		out[int64(rec.GetFloat("public_id"))] = strings.ToLower(rec.GetString("display_name"))
	}
	return out, nil
}

func listSubledgerDocs(e *core.RequestEvent, policy *access.Access, section auth.Section, collection, fieldsCSV string) error {
	tenant, err := authorizeSectionRoute(e, policy, section)
	if err != nil {
		return err
	}
	query := e.Request.URL.Query()
	filter := "company = {:company} && deleted_at = ''"
	params := dbx.Params{"company": tenant.Company.Id}
	if collection == ledger.CollectionBills {
		// Bill::query()->vendor(): reimbursements have their own Employees list.
		filter += " && bill_type = 'vendor'"
	}
	if status := strings.TrimSpace(query.Get("status")); status != "" && status != "all" {
		if collection == ledger.CollectionAssets && status == "in-service" {
			filter += " && (status = 'in-service' || status = 'active' || status = 'fully_depreciated')"
		} else {
			filter += " && status = {:status}"
			params["status"] = laravelListStatus(collection, status)
		}
	} else if query.Get("open") == "1" {
		filter += " && (status = 'posted' || status = 'partial')"
	}
	if collection == ledger.CollectionAssets {
		// The asset register hides retired rows unless Show inactive is on,
		// and narrows to one category from the filter select.
		if query.Get("inactive") != "1" {
			filter += " && is_active = true"
		}
		if rawCategory := strings.TrimSpace(query.Get("cat")); rawCategory != "" {
			categoryID, err := positivePublicID(rawCategory)
			if err != nil {
				return e.BadRequestError("Choose a valid asset category.", nil)
			}
			category, err := e.App.FindFirstRecordByFilter(ledger.CollectionAssetCategories,
				"company = {:company} && public_id = {:id} && deleted_at = ''",
				dbx.Params{"company": tenant.Company.Id, "id": categoryID})
			if errors.Is(err, sql.ErrNoRows) {
				return e.NotFoundError("The requested asset category wasn't found.", nil)
			}
			if err != nil {
				return e.InternalServerError("Couldn't load the asset category.", err)
			}
			filter += " && asset_category = {:category}"
			params["category"] = category.Id
		}
	}
	numberField := "invoice_no"
	switch collection {
	case ledger.CollectionBills:
		numberField = "bill_no"
	case ledger.CollectionCreditMemos:
		numberField = "credit_memo_no"
	case ledger.CollectionAssets:
		numberField = "asset_no"
	}
	if search := strings.TrimSpace(query.Get("q")); search != "" {
		params["search"] = search
		switch collection {
		case ledger.CollectionAssets:
			filter += " && (asset_no ~ {:search} || name ~ {:search} || serial_number ~ {:search})"
		case ledger.CollectionBills:
			filter += " && (bill_no ~ {:search} || vendor_reference ~ {:search} || (" + listContactNameFilter + "))"
		default:
			filter += " && (" + numberField + " ~ {:search} || (" + listContactNameFilter + "))"
		}
	}
	page := parseListPage(query)
	sort := "-public_id"
	switch collection {
	case ledger.CollectionAssets:
		sort = parseListSort(query, map[string]string{
			"asset_no": "asset_no", "name": "name", "acquired_date": "acquired_date",
			"cost_cents": "cost_cents", "status": "status",
		}, "asset_no", "asc")
	case ledger.CollectionBills:
		sort = parseListSort(query, map[string]string{
			"bill_no": "bill_no", "bill_date": "bill_date", "due_date": "due_date",
			"total_cents": "total_cents", "status": "status", "contact": "contact.display_name",
		}, "bill_date", "desc")
	case ledger.CollectionInvoices:
		sort = parseListSort(query, map[string]string{
			"invoice_no": "invoice_no", "invoice_date": "invoice_date", "due_date": "due_date",
			"total_cents": "total_cents", "status": "status", "contact": "contact.display_name",
		}, "invoice_date", "desc")
	case ledger.CollectionCreditMemos:
		sort = parseListSort(query, map[string]string{
			"credit_memo_no": "credit_memo_no", "credit_memo_date": "credit_memo_date",
			"total_cents": "total_cents", "status": "status", "contact": "contact.display_name",
		}, "credit_memo_date", "desc")
	default:
		sort = parseListSort(query, map[string]string{"public_id": "public_id"}, "public_id", "desc")
	}
	total, err := countRecordsByFilter(e.App, collection, filter, params)
	if err != nil {
		return e.InternalServerError("Couldn't count documents.", err)
	}
	records, err := e.App.FindRecordsByFilter(
		collection,
		filter,
		sort+",-public_id",
		page.Limit,
		page.Offset,
		params,
	)
	if err != nil {
		return e.InternalServerError("Couldn't load documents.", err)
	}
	fields := strings.Split(fieldsCSV, ",")
	items := make([]map[string]any, 0, len(records))
	for _, r := range records {
		row := map[string]any{
			"id":        int64(r.GetFloat("public_id")),
			"record_id": r.Id,
		}
		if contactRecID := r.GetString("contact"); contactRecID != "" {
			if cRec, err := e.App.FindRecordById(ledger.CollectionContacts, contactRecID); err == nil &&
				cRec != nil && cRec.GetString("company") == tenant.Company.Id {
				row["contact_id"] = int64(cRec.GetFloat("public_id"))
				row["contact_name"] = cRec.GetString("display_name")
			}
		}
		for _, f := range fields {
			row[f] = r.Get(f)
		}
		if collection == ledger.CollectionInvoices || collection == ledger.CollectionBills {
			row["balance_cents"] = r.GetInt64("total_cents") - r.GetInt64("amount_paid_cents") - r.GetInt64("reconciled_cents")
		}
		items = append(items, row)
	}
	response := map[string]any{"items": items, "meta": paginationMeta(page, total)}
	if collection == ledger.CollectionBills {
		home := strings.ToUpper(strings.TrimSpace(tenant.Company.GetString("currency_code")))
		if home == "" {
			home = "USD"
		}
		response["home_currency_code"] = home
	}
	return e.JSON(http.StatusOK, response)
}

type refundRequest struct {
	Method             string       `json:"method"`
	AmountCents        ledger.Cents `json:"amount_cents"`
	RefundDate         string       `json:"refund_date"`
	DepositToAccountID int64        `json:"deposit_to_account_id"`
	BankAccountID      int64        `json:"bank_account_id"`
	ChequeNo           string       `json:"cheque_no"`
	PaymentMethodID    int64        `json:"payment_method_id"`
	Reference          string       `json:"reference"`
	ReceiptNo          string       `json:"receipt_no"`
	Memo               string       `json:"memo"`
	RefundedReceiptID  int64        `json:"refunded_receipt_id"`
	FromInvoiceID      int64        `json:"from_invoice_id"`
}

func (r refundRequest) toInput(creditMemoID, refundedReceiptID, fromInvoiceID int64) ledger.CustomerRefundInput {
	if refundedReceiptID == 0 {
		refundedReceiptID = r.RefundedReceiptID
	}
	if fromInvoiceID == 0 {
		fromInvoiceID = r.FromInvoiceID
	}
	return ledger.CustomerRefundInput{
		Method:             r.Method,
		AmountCents:        int64(r.AmountCents),
		RefundDate:         r.RefundDate,
		DepositToAccountID: r.DepositToAccountID,
		BankAccountID:      r.BankAccountID,
		ChequeNo:           r.ChequeNo,
		PaymentMethodID:    r.PaymentMethodID,
		Reference:          r.Reference,
		ReceiptNo:          r.ReceiptNo,
		Memo:               r.Memo,
		CreditMemoID:       creditMemoID,
		RefundedReceiptID:  refundedReceiptID,
		FromInvoiceID:      fromInvoiceID,
	}
}

func runStaffRefund(e *core.RequestEvent, policy *access.Access, tenant *access.AuthorizedTenant, resource string, id int64,
	apply func(*ledger.Service, refundRequest) (ledger.CustomerRefundResult, error)) error {
	var req refundRequest
	if err := decodeStrictJSON(e, &req); err != nil {
		return err
	}
	if resource == ledger.CollectionInvoices {
		// A refund from an invoice spends the payment's credit and leaves the
		// invoice untouched, so the invoice's lease is deliberately not taken
		// (matching Laravel's IssuesCustomerRefunds on the invoice page).
		result, err := apply(ledger.NewService(e.App, policy), req)
		if err != nil {
			return documentAPIError(e, err)
		}
		return e.JSON(http.StatusOK, result)
	}
	return runStaffLedgerAction(e, policy, tenant, resource, id, func(s *ledger.Service) (ledger.CustomerRefundResult, error) {
		return apply(s, req)
	})
}

type invoicePaymentRow struct {
	ApplicationID int64  `json:"application_id"`
	ReceiptID     int64  `json:"receipt_id"`
	ReceiptNo     string `json:"receipt_no"`
	ReceiptDate   string `json:"receipt_date"`
	Method        string `json:"payment_method"`
	Reference     string `json:"reference"`
	AmountCents   int64  `json:"amount_cents"`
}

type invoiceOverpaymentRow struct {
	ReceiptID          int64           `json:"receipt_id"`
	ReceiptNo          string          `json:"receipt_no"`
	ReceiptDate        string          `json:"receipt_date"`
	Method             string          `json:"payment_method"`
	PaymentMethodID    int64           `json:"payment_method_id"`
	DepositToAccountID int64           `json:"deposit_to_account_id"`
	StripeSource       bool            `json:"stripe_source,omitempty"`
	Reference          string          `json:"reference"`
	AmountCents        int64           `json:"amount_cents"`
	AppliedCents       int64           `json:"applied_cents"`
	RefundedCents      int64           `json:"refunded_cents"`
	RemainingCents     int64           `json:"remaining_cents"`
	Refunds            []ledger.Refund `json:"refunds"`
}

type invoiceDetail struct {
	ContactEmail string `json:"contact_email"`
	ledger.InvoiceResult
	ContactName     string                        `json:"contact_name"`
	SalesRepName    string                        `json:"sales_rep_name,omitempty"`
	TermsName       string                        `json:"terms_name,omitempty"`
	Payments        []invoicePaymentRow           `json:"payments"`
	Overpayments    []invoiceOverpaymentRow       `json:"overpayments"`
	PaymentSchedule ledger.InvoicePaymentSchedule `json:"payment_schedule"`
}

func loadInvoiceDetail(e *core.RequestEvent, tenant *access.AuthorizedTenant, id int64) (invoiceDetail, error) {
	record, err := findCompanyDocument(e, tenant, ledger.CollectionInvoices, id)
	if err != nil {
		return invoiceDetail{}, err
	}
	result, err := ledger.ReadInvoice(e.App, record)
	if err != nil {
		return invoiceDetail{}, err
	}
	detail := invoiceDetail{
		InvoiceResult:   result,
		ContactName:     relationDisplayName(e.App, tenant.Company.Id, ledger.CollectionContacts, record.GetString("contact")),
		SalesRepName:    relationDisplayName(e.App, tenant.Company.Id, ledger.CollectionContacts, record.GetString("sales_rep")),
		TermsName:       relationDisplayName(e.App, tenant.Company.Id, "payment_terms", record.GetString("terms")),
		Payments:        []invoicePaymentRow{},
		Overpayments:    []invoiceOverpaymentRow{},
		PaymentSchedule: ledger.InvoicePaymentSchedule{Requests: []ledger.InvoicePaymentRequestResult{}},
	}
	contact, err := e.App.FindFirstRecordByFilter(ledger.CollectionContacts, "company = {:company} && id = {:contact} && deleted_at = ''",
		dbx.Params{"company": tenant.Company.Id, "contact": record.GetString("contact")})
	if err != nil && !isSQLNoRows(err) {
		return invoiceDetail{}, err
	}
	if contact != nil {
		detail.ContactEmail = contact.GetString("email")
	}

	if schedule, err := ledger.InvoicePaymentScheduleFor(e.App, record); err == nil {
		detail.PaymentSchedule = schedule
	}

	type paymentRow struct {
		ApplicationID int64  `db:"application_id"`
		ReceiptID     int64  `db:"receipt_id"`
		ReceiptNo     string `db:"receipt_no"`
		ReceiptDate   string `db:"receipt_date"`
		Method        string `db:"method"`
		Reference     string `db:"reference"`
		AmountCents   int64  `db:"amount_cents"`
	}
	var payments []paymentRow
	if err := e.App.DB().NewQuery(`
		SELECT ra.public_id AS application_id, cr.public_id AS receipt_id,
		       cr.receipt_no, cr.receipt_date, COALESCE(pm.name, '') AS method,
		       COALESCE(cr.reference, '') AS reference, ra.amount_cents
		FROM ` + ledger.CollectionReceiptApplications + ` ra
		INNER JOIN ` + ledger.CollectionCustomerReceipts + ` cr ON cr.id = ra.customer_receipt AND cr.company = ra.company
		LEFT JOIN payment_methods pm ON pm.id = cr.payment_method AND pm.company = cr.company
		WHERE ra.company = {:company} AND ra.invoice = {:invoice}
		  AND cr.status = 'posted' AND (cr.deleted_at = '' OR cr.deleted_at IS NULL)
		ORDER BY cr.receipt_date, cr.public_id
	`).Bind(dbx.Params{"company": tenant.Company.Id, "invoice": record.Id}).All(&payments); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return invoiceDetail{}, err
	}
	for _, row := range payments {
		detail.Payments = append(detail.Payments, invoicePaymentRow{
			ApplicationID: row.ApplicationID, ReceiptID: row.ReceiptID, ReceiptNo: row.ReceiptNo,
			ReceiptDate: row.ReceiptDate, Method: row.Method, Reference: row.Reference, AmountCents: row.AmountCents,
		})
	}

	type overpaymentRow struct {
		RecordID           string `db:"record_id"`
		ReceiptID          int64  `db:"receipt_id"`
		ReceiptNo          string `db:"receipt_no"`
		ReceiptDate        string `db:"receipt_date"`
		Method             string `db:"method"`
		PaymentMethodID    int64  `db:"payment_method_id"`
		DepositToAccountID int64  `db:"deposit_to_account_id"`
		StripeSource       bool   `db:"stripe_source"`
		Reference          string `db:"reference"`
		AmountCents        int64  `db:"amount_cents"`
		AppliedCents       int64  `db:"applied_cents"`
	}
	home := ledger.CompanyHomeCurrency(tenant.Company)
	var overpayments []overpaymentRow
	if err := e.App.DB().NewQuery(`
		SELECT cr.id AS record_id, cr.public_id AS receipt_id, cr.receipt_no, cr.receipt_date,
		       COALESCE(pm.name, '') AS method, COALESCE(pm.public_id, 0) AS payment_method_id,
		       COALESCE(dep.public_id, 0) AS deposit_to_account_id,
		       COALESCE(cr.reference, '') AS reference, cr.amount_cents, cr.stripe_payment_intent_id != '' AS stripe_source,
		       COALESCE((SELECT SUM(ra.amount_cents) FROM ` + ledger.CollectionReceiptApplications + ` ra
		                 WHERE ra.customer_receipt = cr.id AND ra.company = cr.company), 0) AS applied_cents
		FROM ` + ledger.CollectionCustomerReceipts + ` cr
		LEFT JOIN payment_methods pm ON pm.id = cr.payment_method AND pm.company = cr.company
		INNER JOIN accounts dep ON dep.id = cr.deposit_to_account AND dep.company = cr.company
		WHERE cr.company = {:company} AND cr.contact = {:contact}
		  AND cr.status = 'posted' AND cr.amount_cents > 0
		  AND (cr.credit_memo = '' OR cr.credit_memo IS NULL)
		  AND (cr.refunded_receipt = '' OR cr.refunded_receipt IS NULL)
		  AND (cr.deleted_at = '' OR cr.deleted_at IS NULL)
		  AND (cr.currency_code = '' OR cr.currency_code = {:home})
		ORDER BY cr.receipt_date, cr.public_id
	`).Bind(dbx.Params{"company": tenant.Company.Id, "contact": record.GetString("contact"), "home": home}).All(&overpayments); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return invoiceDetail{}, err
	}
	for _, row := range overpayments {
		refunded, err := ledger.RefundedCentsForReceipt(e.App, tenant.Company.Id, row.RecordID)
		if err != nil {
			return invoiceDetail{}, err
		}
		remaining := row.AmountCents - row.AppliedCents - refunded
		if remaining <= 0 {
			continue
		}
		refunds, err := ledger.RefundsForReceipt(e.App, tenant.Company.Id, row.RecordID)
		if err != nil {
			return invoiceDetail{}, err
		}
		detail.Overpayments = append(detail.Overpayments, invoiceOverpaymentRow{
			ReceiptID: row.ReceiptID, ReceiptNo: row.ReceiptNo, ReceiptDate: row.ReceiptDate,
			Method: row.Method, PaymentMethodID: row.PaymentMethodID, DepositToAccountID: row.DepositToAccountID,
			StripeSource: row.StripeSource, Reference: row.Reference, AmountCents: row.AmountCents, AppliedCents: row.AppliedCents,
			RefundedCents: refunded, RemainingCents: remaining, Refunds: refunds,
		})
	}
	return detail, nil
}

type creditMemoDetail struct {
	ledger.CreditMemoResult
	ContactName   string          `json:"contact_name"`
	SalesRepName  string          `json:"sales_rep_name,omitempty"`
	RefundedCents int64           `json:"refunded_cents"`
	Refunds       []ledger.Refund `json:"refunds"`
}

func loadCreditMemoDetail(e *core.RequestEvent, tenant *access.AuthorizedTenant, id int64) (creditMemoDetail, error) {
	record, err := findCompanyDocument(e, tenant, ledger.CollectionCreditMemos, id)
	if err != nil {
		return creditMemoDetail{}, err
	}
	result, err := ledger.ReadCreditMemo(e.App, record)
	if err != nil {
		return creditMemoDetail{}, err
	}
	refunded, err := ledger.RefundedCentsForCreditMemo(e.App, tenant.Company.Id, record.Id)
	if err != nil {
		return creditMemoDetail{}, err
	}
	refunds, err := ledger.RefundsForCreditMemo(e.App, tenant.Company.Id, record.Id)
	if err != nil {
		return creditMemoDetail{}, err
	}
	return creditMemoDetail{
		CreditMemoResult: result,
		ContactName:      relationDisplayName(e.App, tenant.Company.Id, ledger.CollectionContacts, record.GetString("contact")),
		SalesRepName:     relationDisplayName(e.App, tenant.Company.Id, ledger.CollectionContacts, record.GetString("sales_rep")),
		RefundedCents:    refunded,
		Refunds:          refunds,
	}, nil
}

type customerReceiptDetail struct {
	ledger.CustomerReceiptResult
	ContactName        string          `json:"contact_name"`
	DepositAccountName string          `json:"deposit_account_name"`
	PaymentMethodName  string          `json:"payment_method_name"`
	Refunds            []ledger.Refund `json:"refunds"`
}

func loadCustomerReceiptDetail(e *core.RequestEvent, tenant *access.AuthorizedTenant, id int64) (customerReceiptDetail, error) {
	record, err := findCompanyDocument(e, tenant, ledger.CollectionCustomerReceipts, id)
	if err != nil {
		return customerReceiptDetail{}, err
	}
	result, err := ledger.ReadCustomerReceipt(e.App, record)
	if err != nil {
		return customerReceiptDetail{}, err
	}
	refunds, err := ledger.RefundsForReceipt(e.App, tenant.Company.Id, record.Id)
	if err != nil {
		return customerReceiptDetail{}, err
	}
	return customerReceiptDetail{
		CustomerReceiptResult: result,
		ContactName:           relationDisplayName(e.App, tenant.Company.Id, ledger.CollectionContacts, record.GetString("contact")),
		DepositAccountName:    relationDisplayName(e.App, tenant.Company.Id, ledger.CollectionAccounts, record.GetString("deposit_to_account")),
		PaymentMethodName:     relationDisplayName(e.App, tenant.Company.Id, "payment_methods", record.GetString("payment_method")),
		Refunds:               refunds,
	}, nil
}

func customerReceiptRow(app core.App, companyID string, record *core.Record, result ledger.CustomerReceiptResult) map[string]any {
	return map[string]any{
		"id":                    result.ID,
		"record_id":             record.Id,
		"contact_id":            result.ContactID,
		"contact_name":          relationDisplayName(app, companyID, ledger.CollectionContacts, record.GetString("contact")),
		"receipt_no":            result.ReceiptNo,
		"receipt_date":          result.ReceiptDate,
		"deposit_to_account_id": result.DepositToAccountID,
		"deposit_account_name":  relationDisplayName(app, companyID, ledger.CollectionAccounts, record.GetString("deposit_to_account")),
		"payment_method_id":     result.PaymentMethodID,
		"payment_method":        relationDisplayName(app, companyID, "payment_methods", record.GetString("payment_method")),
		"reference":             result.Reference,
		"amount_cents":          result.AmountCents,
		"refunded_cents":        result.RefundedCents,
		"unapplied_cents":       result.UnappliedCents,
		"memo":                  result.Memo,
		"status":                result.Status,
		"journal_entry_id":      result.JournalEntryID,
		"updated":               result.Updated,
	}
}

func findCompanyDocument(e *core.RequestEvent, tenant *access.AuthorizedTenant, collection string, id int64) (*core.Record, error) {
	record, err := e.App.FindFirstRecordByFilter(collection,
		"company = {:company} && public_id = {:id} && deleted_at = ''",
		dbx.Params{"company": tenant.Company.Id, "id": id})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ledger.ErrDocumentNotFound
	}
	if err != nil {
		return nil, err
	}
	return record, nil
}

func loadBillOptions(app core.App, tenant *access.AuthorizedTenant) (map[string]any, error) {
	accounts, err := app.FindRecordsByFilter(ledger.CollectionAccounts,
		"company = {:company} && deleted_at = '' && is_active = true", "code", 0, 0,
		dbx.Params{"company": tenant.Company.Id})
	if err != nil {
		return nil, err
	}
	type billPaymentAccountOption struct {
		reimbursementAccountOption
		CurrencyCode string `json:"currency_code,omitempty"`
	}
	accountRows := make([]billPaymentAccountOption, 0, len(accounts))
	for _, account := range accounts {
		subtype := account.GetString("subtype")
		if subtype != "bank" && subtype != "credit_card" {
			continue
		}
		accountRows = append(accountRows, billPaymentAccountOption{
			reimbursementAccountOption: reimbursementAccountOption{
				ID: int64(account.GetFloat("public_id")), Code: account.GetString("code"),
				Name: account.GetString("name"), Type: account.GetString("type"), Subtype: subtype,
			},
			CurrencyCode: account.GetString("currency_code"),
		})
	}
	methods, err := app.FindRecordsByFilter("payment_methods",
		"company = {:company} && is_active = true", "name", 0, 0, dbx.Params{"company": tenant.Company.Id})
	if err != nil {
		return nil, err
	}
	methodRows := make([]reimbursementOption, 0, len(methods))
	for _, method := range methods {
		methodRows = append(methodRows, reimbursementOption{ID: int64(method.GetFloat("public_id")), Name: method.GetString("name")})
	}
	return map[string]any{
		"today":                  string(ledger.CompanyToday(tenant.Company)),
		"payment_accounts":       accountRows,
		"payment_methods":        methodRows,
		"company_currency_code":  ledger.CompanyHomeCurrency(tenant.Company),
		"warn_duplicate_bill_no": tenant.Company.GetBool("warn_duplicate_bill_no"),
	}, nil
}

func relationDisplayName(app core.App, companyID, collection, recordID string) string {
	recordID = strings.TrimSpace(recordID)
	if recordID == "" {
		return ""
	}
	record, err := app.FindRecordById(collection, recordID)
	if err != nil || record == nil || record.GetString("company") != companyID {
		return ""
	}
	if name := record.GetString("display_name"); name != "" {
		return name
	}
	return record.GetString("name")
}

func documentAPIError(e *core.RequestEvent, err error) error {
	var fields *ledger.V1FieldErrors
	if errors.As(err, &fields) {
		return e.JSON(http.StatusUnprocessableEntity, map[string]any{
			"message": "The given data was invalid.",
			"errors":  fields.Fields,
		})
	}
	switch {
	case errors.Is(err, ledger.ErrInsufficientStock):
		return e.JSON(http.StatusUnprocessableEntity, map[string]any{
			"message": "Insufficient stock to complete this transaction.",
			"errors": map[string][]string{
				"lines": {strings.TrimPrefix(err.Error(), ledger.ErrInsufficientStock.Error()+": ")},
			},
		})
	case errors.Is(err, ledger.ErrInvalidInventory), errors.Is(err, ledger.ErrInventoryConflict):
		text := err.Error()
		if i := strings.LastIndex(text, ": "); i >= 0 {
			text = strings.TrimSpace(text[i+2:])
		}
		return e.JSON(http.StatusUnprocessableEntity, map[string]any{
			"message": "The given data was invalid.",
			"errors": map[string][]string{
				"lines": {text},
			},
		})
	case errors.Is(err, ledger.ErrCreditMemoTotal):
		return e.JSON(http.StatusUnprocessableEntity, map[string]any{
			"message": "The given data was invalid.",
			"errors": map[string][]string{
				"lines": {ledger.ErrCreditMemoTotal.Error()},
			},
		})
	case errors.Is(err, ledger.ErrInvoiceTotal):
		return e.JSON(http.StatusUnprocessableEntity, map[string]any{
			"message": "The given data was invalid.",
			"errors": map[string][]string{
				"lines": {ledger.ErrInvoiceTotal.Error()},
			},
		})
	case errors.Is(err, ledger.ErrMissingExchangeRate):
		return e.Error(http.StatusUnprocessableEntity, "No exchange rate is on file for this currency and date.", nil)
	case errors.Is(err, ledger.ErrV1IdempotencyClash):
		return e.Error(http.StatusConflict, "The request key was already used for a different operation.", nil)
	case errors.Is(err, ledger.ErrInvalidDocument), errors.Is(err, ledger.ErrInvalidCommand), errors.Is(err, ledger.ErrInvalidDate), errors.Is(err, ledger.ErrAmountRange), errors.Is(err, ledger.ErrUnbalanced):
		return e.BadRequestError(err.Error(), nil)
	case errors.Is(err, ledger.ErrDocumentNotFound), errors.Is(err, ledger.ErrJournalNotFound), errors.Is(err, ledger.ErrItemNotFound):
		return e.NotFoundError("The requested document wasn't found.", nil)
	case errors.Is(err, ledger.ErrDocumentConflict), errors.Is(err, ledger.ErrJournalConflict):
		return e.Error(http.StatusConflict, err.Error(), nil)
	case errors.Is(err, ledger.ErrPeriodLocked):
		return e.Error(http.StatusLocked, "The selected period is locked.", nil)
	case errors.Is(err, ledger.ErrTaxPeriodFiled):
		return e.Error(http.StatusUnprocessableEntity, "This tax period has already been filed.", nil)
	default:
		return access.ToAPIError(e, err)
	}
}
