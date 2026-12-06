package ledger

import (
	"context"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
)

// salesOrderAuthOptions is the machine scope for sales orders. Staff still
// need the customers section; a key needs sales-orders:write, which
// sales:write also satisfies.
var salesOrderAuthOptions = access.CompanyAuthOptions{
	AllowedAudiences: []access.ActorKind{
		access.ActorStaff,
		access.ActorAPIKey,
		access.ActorIntegration,
		access.ActorWorker,
	},
	AllSections:    []auth.Section{auth.SectionCustomers},
	RequiredScopes: []string{"sales-orders:write"},
}

// SalesOrderLineInput is one non-posting sales-order line. Item and tax code
// references are stored, and tax is calculated the way TaxCalculator::line does.
type SalesOrderLineInput struct {
	AccountID          int64  `json:"account_id"`
	Description        string `json:"description"`
	ServiceDate        string `json:"service_date,omitempty"`
	Quantity           string `json:"quantity"`
	UnitPriceCents     Cents  `json:"unit_price_cents"`
	ItemID             int64  `json:"item_id,omitempty"`
	TaxCodeID          int64  `json:"tax_code_id,omitempty"`
	SecondaryTaxCodeID int64  `json:"secondary_tax_code_id,omitempty"`
	ClassID            int64  `json:"class_id,omitempty"`
	LocationID         int64  `json:"location_id,omitempty"`
	FundID             int64  `json:"fund_id,omitempty"`
	LineDiscountCents  Cents  `json:"line_discount_cents,omitempty"`
	LineDiscountPct    string `json:"line_discount_pct,omitempty"`
}

// SalesOrderInput creates (ID==0) or replaces an open sales order (ID>0).
type SalesOrderInput struct {
	ID              int64                 `json:"id"`
	ContactID       int64                 `json:"contact_id"`
	NewContactName  string                `json:"new_contact_name,omitempty"`
	OrderNo         string                `json:"order_no"`
	OrderDate       string                `json:"order_date"`
	ExpectedDate    string                `json:"expected_date"`
	Memo            string                `json:"memo"`
	CustomerMessage string                `json:"customer_message"`
	TermsID         int64                 `json:"terms_id,omitempty"`
	SalesRepID      int64                 `json:"sales_rep_id,omitempty"`
	IdempotencyKey  string                `json:"idempotency_key,omitempty"`
	CustomerPO      *string               `json:"customer_po,omitempty"`
	ShipDate        *string               `json:"ship_date,omitempty"`
	ShipVia         *string               `json:"ship_via,omitempty"`
	FOB             *string               `json:"fob,omitempty"`
	TrackingNo      *string               `json:"tracking_no,omitempty"`
	Lines           []SalesOrderLineInput `json:"lines"`
}

// SalesOrderLineResult is one stored sales-order line.
type SalesOrderLineResult struct {
	ID                 int64  `json:"id"`
	RecordID           string `json:"-"`
	Description        string `json:"description"`
	ServiceDate        string `json:"service_date,omitempty"`
	Quantity           string `json:"quantity"`
	UnitPriceCents     Cents  `json:"unit_price_cents"`
	AccountID          int64  `json:"account_id"`
	ItemID             int64  `json:"item_id,omitempty"`
	TaxCodeID          int64  `json:"tax_code_id,omitempty"`
	SecondaryTaxCodeID int64  `json:"secondary_tax_code_id,omitempty"`
	LineSubtotal       Cents  `json:"line_subtotal_cents"`
	LineTax            Cents  `json:"line_tax_cents"`
	SecondaryTaxCents  Cents  `json:"secondary_tax_cents,omitempty"`
	LineTotal          Cents  `json:"line_total_cents"`
	LineDiscountCents  Cents  `json:"line_discount_cents"`
	LineDiscountPct    string `json:"line_discount_pct,omitempty"`
	ClassID            int64  `json:"class_id,omitempty"`
	LocationID         int64  `json:"location_id,omitempty"`
	FundID             int64  `json:"fund_id,omitempty"`
}

// SalesOrderResult is one sales order. Status is the stored value; callers
// derive partial and closed with EffectiveSalesOrderStatus.
type SalesOrderResult struct {
	ID              int64                  `json:"id"`
	RecordID        string                 `json:"-"`
	ContactID       int64                  `json:"contact_id"`
	OrderNo         string                 `json:"order_no"`
	OrderDate       string                 `json:"order_date"`
	ExpectedDate    string                 `json:"expected_date"`
	Status          string                 `json:"status"`
	SubtotalCents   Cents                  `json:"subtotal_cents"`
	TaxCents        Cents                  `json:"tax_cents"`
	TotalCents      Cents                  `json:"total_cents"`
	Memo            string                 `json:"memo"`
	CustomerMessage string                 `json:"customer_message"`
	SalesRepID      int64                  `json:"sales_rep_id,omitempty"`
	TermsID         int64                  `json:"terms_id,omitempty"`
	CustomerPO      string                 `json:"customer_po,omitempty"`
	ShipDate        string                 `json:"ship_date,omitempty"`
	ShipVia         string                 `json:"ship_via,omitempty"`
	FOB             string                 `json:"fob,omitempty"`
	TrackingNo      string                 `json:"tracking_no,omitempty"`
	Lines           []SalesOrderLineResult `json:"lines"`
	Updated         string                 `json:"updated"`
	Replayed        bool                   `json:"replayed,omitempty"`
}

// EffectiveSalesOrderStatus matches Laravel SalesOrder::effectiveStatus.
// ordered and invoiced are parallel quantities scaled by 10,000.
// Cancelled is sticky. Closed means every line is fully invoiced. Partial
// means some quantity is invoiced. Otherwise the order is open.
func EffectiveSalesOrderStatus(stored string, ordered, invoiced []int64) string {
	if stored == "cancelled" {
		return "cancelled"
	}
	if len(ordered) == 0 {
		return "open"
	}
	anyInvoiced := false
	allFulfilled := true
	for i := range ordered {
		got := int64(0)
		if i < len(invoiced) {
			got = invoiced[i]
		}
		if got > 0 {
			anyInvoiced = true
		}
		if ordered[i]-got > 0 {
			allFulfilled = false
		}
	}
	if allFulfilled {
		return "closed"
	}
	if anyInvoiced {
		return "partial"
	}
	return "open"
}

// SaveSalesOrder creates or replaces an open sales order. Sales orders do not post.
func (s *Service) SaveSalesOrder(ctx context.Context, actor *access.Principal, companyID string, input SalesOrderInput) (SalesOrderResult, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return SalesOrderResult{}, access.ErrInvalidActor
	}
	orderDate, err := ParseDateOnly(strings.TrimSpace(input.OrderDate))
	if err != nil {
		return SalesOrderResult{}, fmt.Errorf("%w: invalid order_date", ErrInvalidDocument)
	}
	expected := strings.TrimSpace(input.ExpectedDate)
	if expected != "" {
		expectedDate, err := ParseDateOnly(expected)
		if err != nil || string(expectedDate) < string(orderDate) {
			return SalesOrderResult{}, fmt.Errorf("%w: expected_date must be on or after order_date", ErrInvalidDocument)
		}
		expected = string(expectedDate)
	}
	if len(input.Lines) == 0 {
		return SalesOrderResult{}, fmt.Errorf("%w: at least one sales order line is required", ErrInvalidDocument)
	}

	var out SalesOrderResult
	txErr := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, salesOrderAuthOptions)
		if err != nil {
			return err
		}
		payload := input
		payload.IdempotencyKey = ""
		idemKey, reqHash, replayed, found, err := checkV1Idempotency[SalesOrderResult](
			txApp, tenant, "sales_order.save", input.IdempotencyKey, payload,
		)
		if err != nil {
			return err
		}
		if found {
			replayed.Replayed = true
			out = replayed
			return nil
		}
		if strings.TrimSpace(input.NewContactName) != "" {
			contact, err := createDocumentContactInTx(txApp, tenant, actor, input.NewContactName, input.ContactID, documentContactCustomer)
			if err != nil {
				return err
			}
			input.ContactID = contact.GetInt64("public_id")
		}
		contactRec, err := findCompanyContactByPublicID(txApp, tenant.Company.Id, input.ContactID)
		if err != nil {
			return err
		}
		if !contactRec.GetBool("is_customer") {
			return fmt.Errorf("%w: contact %d is not a customer", ErrInvalidDocument, input.ContactID)
		}
		docLines := make([]DocumentLineInput, 0, len(input.Lines))
		type lineTax struct {
			primary     Cents
			secondary   Cents
			itemID      string
			taxID       string
			secondaryID string
		}
		taxes := make([]lineTax, 0, len(input.Lines))
		for _, ln := range input.Lines {
			qty, err := canonicalPositiveQty(ln.Quantity)
			if err != nil {
				return fmt.Errorf("%w: invalid quantity %q", ErrInvalidDocument, ln.Quantity)
			}
			sub, err := ln.UnitPriceCents.MultiplyDecimal(qty, RoundTowardZero)
			if err != nil {
				return fmt.Errorf("%w: sales order line amount overflow", ErrInvalidDocument)
			}
			if err := validateLineAdjustments(DocumentLineInput{
				LineDiscountCents: ln.LineDiscountCents, LineDiscountPct: ln.LineDiscountPct,
			}); err != nil {
				return err
			}
			adjusted, err := applyLineAdjustments(sub, ln.LineDiscountCents, ln.LineDiscountPct, 0, "")
			if err != nil {
				return err
			}
			sub = adjusted.subtotal
			var primary, secondary Cents
			var taxID, secondaryID, itemID string
			if ln.TaxCodeID != 0 {
				code, err := resolveTaxCodeRecord(txApp, tenant.Company.Id, ln.TaxCodeID)
				if err != nil {
					return err
				}
				primary, err = taxForCode(sub, code)
				if err != nil {
					return err
				}
				taxID = code.Id
			}
			if ln.SecondaryTaxCodeID != 0 {
				code, err := resolveTaxCodeRecord(txApp, tenant.Company.Id, ln.SecondaryTaxCodeID)
				if err != nil {
					return err
				}
				secondary, err = taxForCode(sub, code)
				if err != nil {
					return err
				}
				secondaryID = code.Id
			}
			if ln.ItemID != 0 {
				itemID, err = resolveItemRecordID(txApp, tenant.Company.Id, ln.ItemID)
				if err != nil {
					return err
				}
			}
			combined, err := primary.Add(secondary)
			if err != nil {
				return err
			}
			docLines = append(docLines, DocumentLineInput{
				AccountID: ln.AccountID, Description: ln.Description, ServiceDate: ln.ServiceDate,
				Quantity: qty, UnitPriceCents: ln.UnitPriceCents, LineTaxCents: combined,
				ClassID: ln.ClassID, LocationID: ln.LocationID, FundID: ln.FundID,
				LineDiscountCents: ln.LineDiscountCents, LineDiscountPct: ln.LineDiscountPct,
			})
			taxes = append(taxes, lineTax{primary: primary, secondary: secondary, itemID: itemID, taxID: taxID, secondaryID: secondaryID})
		}
		vlines, _, _, _, err := validateDocLinesInTx(txApp, tenant.Company.Id, docLines, false)
		if err != nil {
			return err
		}
		for i := range vlines {
			vlines[i].lineTax = taxes[i].primary
			vlines[i].secondaryTax = taxes[i].secondary
			combined, err := taxes[i].primary.Add(taxes[i].secondary)
			if err != nil {
				return err
			}
			total, err := vlines[i].lineSubtotal.Add(combined)
			if err != nil {
				return err
			}
			vlines[i].lineTotal = total
			vlines[i].itemRecordID = taxes[i].itemID
			vlines[i].taxCodeRecordID = taxes[i].taxID
			vlines[i].secondaryTaxRecord = taxes[i].secondaryID
		}
		var subtotal, taxTotal Cents
		for _, ln := range vlines {
			subtotal, err = subtotal.Add(ln.lineSubtotal)
			if err != nil {
				return err
			}
			taxTotal, err = taxTotal.Add(ln.lineTax)
			if err != nil {
				return err
			}
			taxTotal, err = taxTotal.Add(ln.secondaryTax)
			if err != nil {
				return err
			}
		}
		grand, err := subtotal.Add(taxTotal)
		if err != nil {
			return err
		}

		var rec *core.Record
		orderNo := strings.TrimSpace(input.OrderNo)
		if input.ID != 0 {
			rec, err = findCompanyRecordByPublicID(txApp, CollectionSalesOrders, tenant.Company.Id, input.ID)
			if err != nil {
				return err
			}
			status, err := salesOrderEffectiveInTx(txApp, tenant.Company.Id, rec)
			if err != nil {
				return err
			}
			if status != "open" {
				return fmt.Errorf("%w: this sales order can no longer be edited", ErrDocumentConflict)
			}
			if orderNo == "" {
				orderNo = rec.GetString("order_no")
			}
			if _, err := txApp.DB().NewQuery("DELETE FROM " + CollectionSalesOrderLines + " WHERE sales_order = {:order}").
				Bind(dbx.Params{"order": rec.Id}).Execute(); err != nil {
				return fmt.Errorf("clear sales order lines: %w", err)
			}
		} else {
			col, err := txApp.FindCollectionByNameOrId(CollectionSalesOrders)
			if err != nil {
				return err
			}
			pubID, err := NextSequence(txApp, "sales_orders.public_id")
			if err != nil {
				return err
			}
			if orderNo == "" {
				seq, err := NextSequence(txApp, "company:"+tenant.Company.Id+":order_no")
				if err != nil {
					return err
				}
				orderNo = fmt.Sprintf("SO-%06d", seq)
			}
			rec = core.NewRecord(col)
			rec.Set("public_id", pubID)
			rec.Set("company", tenant.Company.Id)
			rec.Set("status", "open")
		}
		termID, err := optionalTermsRecordID(txApp, tenant.Company.Id, input.TermsID)
		if err != nil {
			return err
		}
		salesRepID, err := resolveSalesRepID(txApp, tenant.Company.Id, input.SalesRepID)
		if err != nil {
			return err
		}
		rec.Set("contact", contactRec.Id)
		rec.Set("terms", termID)
		rec.Set("sales_rep", salesRepID)
		rec.Set("order_no", orderNo)
		rec.Set("order_date", string(orderDate))
		rec.Set("expected_date", expected)
		rec.Set("subtotal_cents", int64(subtotal))
		rec.Set("tax_cents", int64(taxTotal))
		rec.Set("total_cents", int64(grand))
		rec.Set("memo", strings.TrimSpace(input.Memo))
		rec.Set("customer_message", strings.TrimSpace(input.CustomerMessage))
		customerPO := rec.GetString("customer_po")
		if input.CustomerPO != nil || input.ID == 0 {
			customerPO = ""
			if input.CustomerPO != nil {
				customerPO = strings.TrimSpace(*input.CustomerPO)
			}
			if utf8.RuneCountInString(customerPO) > 100 {
				return fmt.Errorf("%w: customer_po must be at most 100 characters", ErrInvalidDocument)
			}
		}
		rec.Set("customer_po", customerPO)
		for field, value := range map[string]*string{
			"ship_via": input.ShipVia, "fob": input.FOB, "tracking_no": input.TrackingNo,
		} {
			if value == nil {
				continue
			}
			text := strings.TrimSpace(*value)
			if utf8.RuneCountInString(text) > 255 {
				return fmt.Errorf("%w: %s must be at most 255 characters", ErrInvalidDocument, field)
			}
			rec.Set(field, text)
		}
		if input.ShipDate != nil {
			shipDate := strings.TrimSpace(*input.ShipDate)
			if shipDate != "" {
				if _, err := ParseDateOnly(shipDate); err != nil {
					return fmt.Errorf("%w: ship_date is invalid", ErrInvalidDocument)
				}
			}
			rec.Set("ship_date", shipDate)
		}
		if err := saveObservedDraft(txApp, tenant, rec, "sales_order"); err != nil {
			if isUniqueConstraintError(err) {
				return fmt.Errorf("%w: order_no %q already exists", ErrDocumentConflict, orderNo)
			}
			return fmt.Errorf("save sales order: %w", err)
		}
		if _, err := saveDocLinesInTx(txApp, tenant.Company.Id, CollectionSalesOrderLines, "sales_order", "sales_order_lines.public_id", rec.Id, vlines); err != nil {
			return err
		}
		out, err = loadSalesOrderResultInTx(txApp, tenant.Company.Id, rec)
		if err != nil {
			return err
		}
		if idemKey != "" {
			stored := out
			stored.Replayed = false
			if err := saveV1Idempotency(txApp, tenant, "sales_order.save", idemKey, reqHash, stored); err != nil {
				return err
			}
		}
		return nil
	})
	if txErr != nil {
		return SalesOrderResult{}, txErr
	}
	return out, nil
}

// CancelSalesOrder marks an order cancelled. A fully invoiced order cannot be cancelled.
func (s *Service) CancelSalesOrder(ctx context.Context, actor *access.Principal, companyID string, orderPublicID int64) (SalesOrderResult, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return SalesOrderResult{}, access.ErrInvalidActor
	}
	var out SalesOrderResult
	txErr := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, salesOrderAuthOptions)
		if err != nil {
			return err
		}
		rec, err := findCompanyRecordByPublicID(txApp, CollectionSalesOrders, tenant.Company.Id, orderPublicID)
		if err != nil {
			return err
		}
		status, err := salesOrderEffectiveInTx(txApp, tenant.Company.Id, rec)
		if err != nil {
			return err
		}
		switch status {
		case "cancelled":
			return fmt.Errorf("%w: sales order is already cancelled", ErrDocumentConflict)
		case "closed":
			return fmt.Errorf("%w: a fully invoiced sales order cannot be cancelled", ErrDocumentConflict)
		}
		rec.Set("status", "cancelled")
		if err := saveObservedDraft(txApp, tenant, rec, "sales_order"); err != nil {
			return err
		}
		out, err = loadSalesOrderResultInTx(txApp, tenant.Company.Id, rec)
		return err
	})
	if txErr != nil {
		return SalesOrderResult{}, txErr
	}
	return out, nil
}

// DeleteSalesOrder soft-deletes an order that has no invoiced quantity. Its
// number stays taken, matching Laravel's SoftDeletes model.
func (s *Service) DeleteSalesOrder(ctx context.Context, actor *access.Principal, companyID string, orderPublicID int64) error {
	if s == nil || s.app == nil || s.authorizer == nil {
		return access.ErrInvalidActor
	}
	return s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, salesOrderAuthOptions)
		if err != nil {
			return err
		}
		rec, err := findCompanyRecordByPublicID(txApp, CollectionSalesOrders, tenant.Company.Id, orderPublicID)
		if err != nil {
			return err
		}
		status, err := salesOrderEffectiveInTx(txApp, tenant.Company.Id, rec)
		if err != nil {
			return err
		}
		if status == "partial" || status == "closed" {
			return fmt.Errorf("%w: a sales order with invoices cannot be deleted; cancel it instead", ErrDocumentConflict)
		}
		if err := WriteObservedDeletion(txApp, tenant, rec, "sales_order"); err != nil {
			return err
		}
		rec.Set("deleted_at", time.Now().UTC())
		return txApp.Save(rec)
	})
}

// SalesOrderFulfillment is one requested invoice quantity, keyed by the
// sales-order line public id.
type SalesOrderFulfillment struct {
	LineID   int64
	Quantity string
}

// FulfillSalesOrder creates one draft invoice for the requested quantities.
// The invoice is not posted. Invoiced quantity is derived from linked invoice
// lines, so voiding that invoice releases the quantity.
func (s *Service) FulfillSalesOrder(ctx context.Context, actor *access.Principal, companyID string, orderPublicID int64, lines []SalesOrderFulfillment) (InvoiceResult, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return InvoiceResult{}, access.ErrInvalidActor
	}
	var out InvoiceResult
	txErr := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, salesOrderAuthOptions)
		if err != nil {
			return err
		}
		order, err := findCompanyRecordByPublicID(txApp, CollectionSalesOrders, tenant.Company.Id, orderPublicID)
		if err != nil {
			return err
		}
		status, err := salesOrderEffectiveInTx(txApp, tenant.Company.Id, order)
		if err != nil {
			return err
		}
		if status != "open" && status != "partial" {
			return fmt.Errorf("%w: this sales order cannot be fulfilled", ErrDocumentConflict)
		}
		stored, err := loadSalesOrderLinesInTx(txApp, tenant.Company.Id, order.Id)
		if err != nil {
			return err
		}
		byPublic := map[int64]salesOrderStoredLine{}
		for _, ln := range stored {
			byPublic[ln.publicID] = ln
		}
		invoiced, err := invoicedQtyByLineInTx(txApp, tenant.Company.Id, lineRecordIDs(stored))
		if err != nil {
			return err
		}
		docLines := make([]DocumentLineInput, 0, len(lines))
		links := make([]string, 0, len(lines))
		seen := map[int64]bool{}
		for _, req := range lines {
			if seen[req.LineID] {
				return fmt.Errorf("%w: sales order line %d was requested twice", ErrInvalidDocument, req.LineID)
			}
			seen[req.LineID] = true
			ln, ok := byPublic[req.LineID]
			if !ok {
				return fmt.Errorf("%w: sales order line %d was not found", ErrInvalidDocument, req.LineID)
			}
			qty, err := canonicalPositiveQty(req.Quantity)
			if err != nil {
				return fmt.Errorf("%w: invalid quantity for line %d", ErrInvalidDocument, req.LineID)
			}
			requested, err := scaleQty(qty)
			if err != nil {
				return fmt.Errorf("%w: invalid quantity for line %d", ErrInvalidDocument, req.LineID)
			}
			ordered, _ := scaleQty(ln.quantity)
			back := ordered - invoiced[ln.recordID]
			if back < 0 {
				back = 0
			}
			if requested > back {
				return fmt.Errorf("%w: cannot invoice more than the outstanding quantity for a line", ErrInvalidDocument)
			}
			docLines = append(docLines, DocumentLineInput{
				AccountID: ln.accountPublicID, Description: ln.description, ServiceDate: ln.serviceDate,
				Quantity: qty, UnitPriceCents: ln.unitPrice, LineTaxCents: Cents(ln.lineTax + ln.secondaryTax),
				ClassID: ln.classPublicID, LocationID: ln.locationPublicID, FundID: ln.fundPublicID,
				LineDiscountCents: ln.discountCents, LineDiscountPct: ln.discountPct,
			})
			links = append(links, ln.recordID)
		}
		if len(docLines) == 0 {
			return fmt.Errorf("%w: select at least one quantity to invoice", ErrInvalidDocument)
		}
		vlines, _, _, _, err := validateDocLinesInTx(txApp, tenant.Company.Id, docLines, false)
		if err != nil {
			return err
		}
		copied := 0
		for i := range lines {
			ln, ok := byPublic[lines[i].LineID]
			if !ok {
				continue
			}
			if copied >= len(vlines) {
				break
			}
			// SaveInvoice recalculates tax from the fulfilled quantity and the
			// order line's tax codes, rather than copying the full-line tax.
			var primary, secondary Cents
			if ln.taxCodeID != "" {
				code, err := txApp.FindRecordById(CollectionTaxCodes, ln.taxCodeID)
				if err != nil {
					return err
				}
				primary, err = taxForCode(vlines[copied].lineSubtotal, code)
				if err != nil {
					return err
				}
			}
			if ln.secondaryTaxID != "" {
				code, err := txApp.FindRecordById(CollectionTaxCodes, ln.secondaryTaxID)
				if err != nil {
					return err
				}
				secondary, err = taxForCode(vlines[copied].lineSubtotal, code)
				if err != nil {
					return err
				}
			}
			vlines[copied].lineTax = primary
			vlines[copied].secondaryTax = secondary
			combined, err := primary.Add(secondary)
			if err != nil {
				return err
			}
			total, err := vlines[copied].lineSubtotal.Add(combined)
			if err != nil {
				return err
			}
			vlines[copied].lineTotal = total
			vlines[copied].itemRecordID = ln.itemID
			vlines[copied].taxCodeRecordID = ln.taxCodeID
			vlines[copied].secondaryTaxRecord = ln.secondaryTaxID
			copied++
		}
		contact, err := txApp.FindRecordById(CollectionContacts, order.GetString("contact"))
		if err != nil {
			return err
		}
		invoiceDate := string(companyToday(tenant.Company, time.Now()))
		out, err = createDraftInvoiceInTx(txApp, tenant, contact, order, invoiceDate, vlines, links)
		return err
	})
	if txErr != nil {
		return InvoiceResult{}, txErr
	}
	return out, nil
}

func createDraftInvoiceInTx(txApp core.App, tenant *access.AuthorizedTenant, contact, order *core.Record, invoiceDate string, vlines []validatedDocLine, lineLinks []string) (InvoiceResult, error) {
	col, err := txApp.FindCollectionByNameOrId(CollectionInvoices)
	if err != nil {
		return InvoiceResult{}, err
	}
	pubID, err := NextSequence(txApp, quickBooksInvoiceSeqScope)
	if err != nil {
		return InvoiceResult{}, err
	}
	seq, err := NextSequence(txApp, "company:"+tenant.Company.Id+":invoice_no")
	if err != nil {
		return InvoiceResult{}, err
	}
	var subtotal, taxTotal Cents
	for _, ln := range vlines {
		subtotal, err = subtotal.Add(ln.lineSubtotal)
		if err != nil {
			return InvoiceResult{}, err
		}
		taxTotal, err = taxTotal.Add(ln.lineTax)
		if err != nil {
			return InvoiceResult{}, err
		}
		taxTotal, err = taxTotal.Add(ln.secondaryTax)
		if err != nil {
			return InvoiceResult{}, err
		}
	}
	grand, err := subtotal.Add(taxTotal)
	if err != nil {
		return InvoiceResult{}, err
	}
	rec := core.NewRecord(col)
	rec.Set("public_id", pubID)
	rec.Set("company", tenant.Company.Id)
	if err := assignSalesCurrency(tenant.Company, rec, contact, "", ""); err != nil {
		return InvoiceResult{}, err
	}
	rec.Set("contact", contact.Id)
	rec.Set("sales_order", order.Id)
	rec.Set("invoice_no", fmt.Sprintf("INV-%06d", seq))
	rec.Set("invoice_date", invoiceDate)
	due := invoiceDate
	if termID := strings.TrimSpace(order.GetString("terms")); termID != "" {
		if term, err := txApp.FindRecordById("payment_terms", termID); err == nil && term.GetString("company") == tenant.Company.Id {
			if next, err := addDays(DateOnly(invoiceDate), term.GetInt("days")); err == nil {
				due = string(next)
			}
			rec.Set("terms", term.Id)
		}
	}
	if rep := strings.TrimSpace(order.GetString("sales_rep")); rep != "" {
		rec.Set("sales_rep", rep)
	}
	rec.Set("due_date", due)
	rec.Set("status", "draft")
	rec.Set("subtotal_cents", int64(subtotal))
	rec.Set("tax_cents", int64(taxTotal))
	rec.Set("total_cents", int64(grand))
	rec.Set("amount_paid_cents", 0)
	rec.Set("is_opening_balance", false)
	rec.Set("memo", order.GetString("memo"))
	rec.Set("customer_po", "")
	if err := saveObservedDraft(txApp, tenant, rec, "invoice"); err != nil {
		return InvoiceResult{}, fmt.Errorf("save fulfillment invoice: %w", err)
	}
	saved, err := saveDocLinesInTx(txApp, tenant.Company.Id, CollectionInvoiceLines, "invoice", quickBooksInvoiceLineSeqScope, rec.Id, vlines)
	if err != nil {
		return InvoiceResult{}, err
	}
	if len(saved) != len(lineLinks) {
		return InvoiceResult{}, fmt.Errorf("%w: fulfillment line count mismatch", ErrInvalidDocument)
	}
	lineRecs, err := txApp.FindRecordsByFilter(CollectionInvoiceLines, "company = {:company} && invoice = {:inv}", "line_order", 0, 0, dbx.Params{"company": tenant.Company.Id, "inv": rec.Id})
	if err != nil {
		return InvoiceResult{}, err
	}
	for i, lineRec := range lineRecs {
		if i >= len(lineLinks) {
			break
		}
		lineRec.Set("sales_order_line", lineLinks[i])
		if err := txApp.Save(lineRec); err != nil {
			return InvoiceResult{}, err
		}
	}
	return loadInvoiceResultInTx(txApp, tenant.Company.Id, rec)
}

type salesOrderStoredLine struct {
	recordID         string
	publicID         int64
	accountPublicID  int64
	description      string
	serviceDate      string
	quantity         string
	unitPrice        Cents
	lineSubtotal     Cents
	lineTax          int64
	secondaryTax     int64
	discountCents    Cents
	discountPct      string
	itemID           string
	taxCodeID        string
	secondaryTaxID   string
	classPublicID    int64
	locationPublicID int64
	fundPublicID     int64
}

func lineRecordIDs(lines []salesOrderStoredLine) []string {
	ids := make([]string, len(lines))
	for i := range lines {
		ids[i] = lines[i].recordID
	}
	return ids
}

func salesOrderEffectiveInTx(txApp core.App, companyID string, order *core.Record) (string, error) {
	lines, err := loadSalesOrderLinesInTx(txApp, companyID, order.Id)
	if err != nil {
		return "", err
	}
	invoiced, err := invoicedQtyByLineInTx(txApp, companyID, lineRecordIDs(lines))
	if err != nil {
		return "", err
	}
	ordered := make([]int64, len(lines))
	got := make([]int64, len(lines))
	for i, ln := range lines {
		ordered[i], _ = scaleQty(ln.quantity)
		got[i] = invoiced[ln.recordID]
	}
	return EffectiveSalesOrderStatus(order.GetString("status"), ordered, got), nil
}

func loadSalesOrderLinesInTx(txApp core.App, companyID, orderID string) ([]salesOrderStoredLine, error) {
	recs, err := txApp.FindRecordsByFilter(
		CollectionSalesOrderLines,
		"company = {:company} && sales_order = {:order}",
		"line_order,public_id",
		0, 0,
		dbx.Params{"company": companyID, "order": orderID},
	)
	if err != nil {
		return nil, err
	}
	out := make([]salesOrderStoredLine, 0, len(recs))
	for _, rec := range recs {
		acc, err := txApp.FindRecordById(CollectionAccounts, rec.GetString("account"))
		if err != nil {
			return nil, err
		}
		out = append(out, salesOrderStoredLine{
			recordID:         rec.Id,
			publicID:         int64(rec.GetFloat("public_id")),
			accountPublicID:  int64(acc.GetFloat("public_id")),
			description:      rec.GetString("description"),
			serviceDate:      rec.GetString("service_date"),
			quantity:         rec.GetString("quantity"),
			unitPrice:        Cents(rec.GetFloat("unit_price_cents")),
			lineSubtotal:     Cents(rec.GetFloat("line_subtotal_cents")),
			lineTax:          int64(rec.GetFloat("line_tax_cents")),
			secondaryTax:     int64(rec.GetFloat("secondary_tax_cents")),
			discountCents:    Cents(rec.GetFloat("line_discount_cents")),
			discountPct:      rec.GetString("line_discount_pct"),
			itemID:           rec.GetString("item"),
			taxCodeID:        rec.GetString("tax_code"),
			secondaryTaxID:   rec.GetString("secondary_tax_code"),
			classPublicID:    lookupRecordPublicID(txApp, CollectionClassifications, rec.GetString("class")),
			locationPublicID: lookupRecordPublicID(txApp, CollectionLocations, rec.GetString("location")),
			fundPublicID:     lookupRecordPublicID(txApp, CollectionFunds, rec.GetString("fund")),
		})
	}
	return out, nil
}

func invoicedQtyByLineInTx(txApp core.App, companyID string, lineIDs []string) (map[string]int64, error) {
	out := map[string]int64{}
	if len(lineIDs) == 0 {
		return out, nil
	}
	params := dbx.Params{"company": companyID}
	holders := make([]string, len(lineIDs))
	for i, id := range lineIDs {
		key := "sl" + fmt.Sprint(i)
		holders[i] = "{:" + key + "}"
		params[key] = id
	}
	type row struct {
		LineID   string `db:"sales_order_line"`
		Quantity string `db:"quantity"`
	}
	var rows []row
	err := txApp.DB().NewQuery(`
		SELECT il.sales_order_line AS sales_order_line, il.quantity AS quantity
		FROM ` + CollectionInvoiceLines + ` il
		INNER JOIN ` + CollectionInvoices + ` i ON i.id = il.invoice AND i.company = il.company
		WHERE il.company = {:company}
		  AND il.sales_order_line IN (` + strings.Join(holders, ", ") + `)
		  AND i.status != 'voided'
		  AND (i.deleted_at = '' OR i.deleted_at IS NULL)
	`).Bind(params).All(&rows)
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		scaled, err := scaleQty(row.Quantity)
		if err != nil {
			continue
		}
		out[row.LineID] += scaled
	}
	return out, nil
}

func loadSalesOrderResultInTx(txApp core.App, companyID string, rec *core.Record) (SalesOrderResult, error) {
	contact, err := txApp.FindRecordById(CollectionContacts, rec.GetString("contact"))
	if err != nil {
		return SalesOrderResult{}, err
	}
	lines, err := loadSalesOrderLinesInTx(txApp, companyID, rec.Id)
	if err != nil {
		return SalesOrderResult{}, err
	}
	projected := make([]SalesOrderLineResult, 0, len(lines))
	for _, ln := range lines {
		projected = append(projected, SalesOrderLineResult{
			ID: ln.publicID, RecordID: ln.recordID, Description: ln.description, ServiceDate: ln.serviceDate,
			Quantity: ln.quantity, UnitPriceCents: ln.unitPrice, AccountID: ln.accountPublicID,
			ItemID:             lookupRecordPublicID(txApp, CollectionItems, ln.itemID),
			TaxCodeID:          lookupRecordPublicID(txApp, CollectionTaxCodes, ln.taxCodeID),
			SecondaryTaxCodeID: lookupRecordPublicID(txApp, CollectionTaxCodes, ln.secondaryTaxID),
			LineSubtotal:       ln.lineSubtotal, LineTax: Cents(ln.lineTax), SecondaryTaxCents: Cents(ln.secondaryTax),
			LineTotal:         ln.lineSubtotal + Cents(ln.lineTax) + Cents(ln.secondaryTax),
			LineDiscountCents: ln.discountCents, LineDiscountPct: ln.discountPct,
			ClassID: ln.classPublicID, LocationID: ln.locationPublicID, FundID: ln.fundPublicID,
		})
	}
	return SalesOrderResult{
		ID: int64(rec.GetFloat("public_id")), RecordID: rec.Id,
		ContactID: int64(contact.GetFloat("public_id")), OrderNo: rec.GetString("order_no"),
		OrderDate: rec.GetString("order_date"), ExpectedDate: rec.GetString("expected_date"),
		Status: rec.GetString("status"), SubtotalCents: Cents(rec.GetFloat("subtotal_cents")),
		TaxCents: Cents(rec.GetFloat("tax_cents")), TotalCents: Cents(rec.GetFloat("total_cents")),
		Memo: rec.GetString("memo"), CustomerMessage: rec.GetString("customer_message"),
		SalesRepID: lookupRecordPublicID(txApp, CollectionContacts, rec.GetString("sales_rep")),
		TermsID:    lookupRecordPublicID(txApp, "payment_terms", rec.GetString("terms")),
		CustomerPO: rec.GetString("customer_po"), ShipDate: rec.GetString("ship_date"),
		ShipVia: rec.GetString("ship_via"), FOB: rec.GetString("fob"), TrackingNo: rec.GetString("tracking_no"),
		Lines: projected, Updated: rec.GetString("updated"),
	}, nil
}

// ScaleQuantity converts a decimal quantity to units of 1/10,000.
func ScaleQuantity(raw string) (int64, error) { return scaleQty(raw) }

// FormatQuantity renders a scaled quantity with four decimal places.
func FormatQuantity(scaled int64) string { return formatQty4(scaled) }

func canonicalPositiveQty(raw string) (string, error) {
	scaled, err := scaleQty(strings.TrimSpace(raw))
	if err != nil || scaled <= 0 || scaled > 1_000_000*10_000 {
		return "", fmt.Errorf("quantity out of range")
	}
	return formatQty4(scaled), nil
}

func scaleQty(raw string) (int64, error) {
	scaled, err := Cents(10_000).MultiplyDecimal(strings.TrimSpace(raw), RoundHalfAwayFromZero)
	if err != nil {
		return 0, err
	}
	return int64(scaled), nil
}

func formatQty4(scaled int64) string {
	sign := ""
	if scaled < 0 {
		sign = "-"
		scaled = -scaled
	}
	return fmt.Sprintf("%s%d.%04d", sign, scaled/10_000, scaled%10_000)
}
