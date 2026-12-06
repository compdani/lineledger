package ledger

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
)

// purchaseOrderAuthOptions is the machine scope for purchase orders. Staff
// still need the vendors section; a key needs purchase-orders:write, which
// purchases:write also satisfies.
var purchaseOrderAuthOptions = access.CompanyAuthOptions{
	AllowedAudiences: []access.ActorKind{
		access.ActorStaff,
		access.ActorAPIKey,
		access.ActorIntegration,
		access.ActorWorker,
	},
	AllSections:    []auth.Section{auth.SectionVendors},
	RequiredScopes: []string{"purchase-orders:write"},
}

// PurchaseOrderLineInput is one non-posting purchase-order line. Amounts are
// truncated toward zero exactly like every other document.
type PurchaseOrderLineInput struct {
	AccountID          int64  `json:"account_id"`
	Description        string `json:"description"`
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

// PurchaseOrderInput creates (ID==0) or replaces an open purchase order (ID>0).
type PurchaseOrderInput struct {
	ID             int64                    `json:"id"`
	ContactID      int64                    `json:"contact_id"`
	NewContactName string                   `json:"new_contact_name,omitempty"`
	PONo           string                   `json:"po_no"`
	PODate         string                   `json:"po_date"`
	ExpectedDate   string                   `json:"expected_date"`
	TermsID        int64                    `json:"terms_id,omitempty"`
	Memo           string                   `json:"memo"`
	VendorMessage  string                   `json:"vendor_message"`
	ShipTo         string                   `json:"ship_to"`
	IdempotencyKey string                   `json:"idempotency_key,omitempty"`
	Lines          []PurchaseOrderLineInput `json:"lines"`
}

// PurchaseOrderLineResult is one stored purchase-order line with its live
// billed and backordered quantities.
type PurchaseOrderLineResult struct {
	ID                 int64  `json:"id"`
	RecordID           string `json:"-"`
	AccountID          int64  `json:"account_id"`
	ItemID             int64  `json:"item_id,omitempty"`
	TaxCodeID          int64  `json:"tax_code_id,omitempty"`
	SecondaryTaxCodeID int64  `json:"secondary_tax_code_id,omitempty"`
	Description        string `json:"description"`
	Quantity           string `json:"quantity"`
	UnitPriceCents     Cents  `json:"unit_price_cents"`
	LineSubtotalCents  Cents  `json:"line_subtotal_cents"`
	LineTaxCents       Cents  `json:"line_tax_cents"`
	SecondaryTaxCents  Cents  `json:"secondary_tax_cents"`
	LineTotalCents     Cents  `json:"line_total_cents"`
	ClassID            int64  `json:"class_id,omitempty"`
	LocationID         int64  `json:"location_id,omitempty"`
	FundID             int64  `json:"fund_id,omitempty"`
	LineOrder          int    `json:"line_order"`
	QtyBilled          string `json:"qty_billed"`
	QtyBackordered     string `json:"qty_backordered"`
	LineDiscountCents  Cents  `json:"line_discount_cents"`
	LineDiscountPct    string `json:"line_discount_pct,omitempty"`
}

// PurchaseOrderResult is one purchase order. Status is the effective status:
// cancelled is sticky, otherwise open, partial, or closed from linked bills.
type PurchaseOrderResult struct {
	ID            int64                     `json:"id"`
	RecordID      string                    `json:"record_id,omitempty"`
	ContactID     int64                     `json:"contact_id"`
	PONo          string                    `json:"po_no"`
	PODate        string                    `json:"po_date"`
	ExpectedDate  string                    `json:"expected_date"`
	TermsID       int64                     `json:"terms_id,omitempty"`
	Status        string                    `json:"status"`
	SubtotalCents Cents                     `json:"subtotal_cents"`
	TaxCents      Cents                     `json:"tax_cents"`
	TotalCents    Cents                     `json:"total_cents"`
	Memo          string                    `json:"memo"`
	VendorMessage string                    `json:"vendor_message"`
	ShipTo        string                    `json:"ship_to"`
	Lines         []PurchaseOrderLineResult `json:"lines"`
	Updated       string                    `json:"updated"`
	Replayed      bool                      `json:"replayed,omitempty"`
}

// EffectivePurchaseOrderStatus matches Laravel PurchaseOrder::effectiveStatus.
// ordered and billed are parallel quantities scaled by 10,000. Cancelled is
// sticky. Closed means every line is fully billed. Partial means some quantity
// is billed. Otherwise the order is open.
func EffectivePurchaseOrderStatus(stored string, ordered, billed []int64) string {
	if stored == "cancelled" {
		return "cancelled"
	}
	if len(ordered) == 0 {
		return "open"
	}
	anyBilled := false
	allBilled := true
	for i := range ordered {
		got := int64(0)
		if i < len(billed) {
			got = billed[i]
		}
		if got > 0 {
			anyBilled = true
		}
		if ordered[i]-got > 0 {
			allBilled = false
		}
	}
	if allBilled {
		return "closed"
	}
	if anyBilled {
		return "partial"
	}
	return "open"
}

// ListPurchaseOrders returns every live order, newest first, optionally
// filtered by effective status.
func (s *Service) ListPurchaseOrders(ctx context.Context, actor *access.Principal, companyID, status string) ([]PurchaseOrderResult, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return nil, access.ErrInvalidActor
	}
	var out []PurchaseOrderResult
	txErr := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, purchaseOrderAuthOptions)
		if err != nil {
			return err
		}
		records, err := txApp.FindRecordsByFilter(
			CollectionPurchaseOrders,
			"company = {:company} && deleted_at = ''",
			"-public_id", 0, 0,
			dbx.Params{"company": tenant.Company.Id},
		)
		if err != nil {
			return err
		}
		status = strings.ToLower(strings.TrimSpace(status))
		for _, rec := range records {
			res, err := loadPurchaseOrderResultInTx(txApp, tenant.Company.Id, rec)
			if err != nil {
				return err
			}
			if status != "" && res.Status != status {
				continue
			}
			out = append(out, res)
		}
		return nil
	})
	if txErr != nil {
		return nil, txErr
	}
	if out == nil {
		out = []PurchaseOrderResult{}
	}
	return out, nil
}

// GetPurchaseOrder returns one live purchase order.
func (s *Service) GetPurchaseOrder(ctx context.Context, actor *access.Principal, companyID string, publicID int64) (PurchaseOrderResult, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return PurchaseOrderResult{}, access.ErrInvalidActor
	}
	var out PurchaseOrderResult
	txErr := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, purchaseOrderAuthOptions)
		if err != nil {
			return err
		}
		rec, err := findCompanyRecordByPublicID(txApp, CollectionPurchaseOrders, tenant.Company.Id, publicID)
		if err != nil || isRecordSoftDeleted(rec) {
			return ErrDocumentNotFound
		}
		out, err = loadPurchaseOrderResultInTx(txApp, tenant.Company.Id, rec)
		return err
	})
	if txErr != nil {
		return PurchaseOrderResult{}, txErr
	}
	return out, nil
}

// SavePurchaseOrder creates or replaces an open purchase order. Purchase
// orders do not post.
func (s *Service) SavePurchaseOrder(ctx context.Context, actor *access.Principal, companyID string, input PurchaseOrderInput) (PurchaseOrderResult, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return PurchaseOrderResult{}, access.ErrInvalidActor
	}
	if input.ID < 0 || input.ID > MaxSafeCents {
		return PurchaseOrderResult{}, fmt.Errorf("%w: invalid purchase order id", ErrInvalidDocument)
	}
	poDate, err := ParseDateOnly(strings.TrimSpace(input.PODate))
	if err != nil {
		return PurchaseOrderResult{}, fmt.Errorf("%w: invalid po_date", ErrInvalidDocument)
	}
	expected := strings.TrimSpace(input.ExpectedDate)
	if expected != "" {
		expectedDate, err := ParseDateOnly(expected)
		if err != nil {
			return PurchaseOrderResult{}, fmt.Errorf("%w: invalid expected_date", ErrInvalidDocument)
		}
		expected = string(expectedDate)
	}
	if len(input.Lines) == 0 {
		return PurchaseOrderResult{}, fmt.Errorf("%w: at least one purchase order line is required", ErrInvalidDocument)
	}

	var out PurchaseOrderResult
	txErr := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, purchaseOrderAuthOptions)
		if err != nil {
			return err
		}
		payload := input
		payload.IdempotencyKey = ""
		idemKey, reqHash, replayed, found, err := checkV1Idempotency[PurchaseOrderResult](
			txApp, tenant, "purchase_order.save", input.IdempotencyKey, payload,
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
			contact, err := createDocumentContactInTx(txApp, tenant, actor, input.NewContactName, input.ContactID, documentContactVendor)
			if err != nil {
				return err
			}
			input.ContactID = contact.GetInt64("public_id")
		}
		contactRec, err := findCompanyContactByPublicID(txApp, tenant.Company.Id, input.ContactID)
		if err != nil {
			return err
		}
		if !contactRec.GetBool("is_vendor") {
			return fmt.Errorf("%w: contact %d is not a vendor", ErrInvalidDocument, input.ContactID)
		}

		vlines, taxes, err := purchaseOrderLinesInTx(txApp, tenant.Company.Id, input.Lines)
		if err != nil {
			return err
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
		poNo := strings.TrimSpace(input.PONo)
		if input.ID != 0 {
			rec, err = findCompanyRecordByPublicID(txApp, CollectionPurchaseOrders, tenant.Company.Id, input.ID)
			if err != nil || isRecordSoftDeleted(rec) {
				return ErrDocumentNotFound
			}
			status, err := purchaseOrderEffectiveInTx(txApp, tenant.Company.Id, rec)
			if err != nil {
				return err
			}
			if status != "open" {
				return fmt.Errorf("%w: this purchase order can no longer be edited", ErrDocumentConflict)
			}
			if poNo == "" {
				poNo = rec.GetString("po_no")
			}
			if _, err := txApp.DB().NewQuery("DELETE FROM " + CollectionPurchaseOrderLines + " WHERE purchase_order = {:order}").
				Bind(dbx.Params{"order": rec.Id}).Execute(); err != nil {
				return fmt.Errorf("clear purchase order lines: %w", err)
			}
		} else {
			col, err := txApp.FindCollectionByNameOrId(CollectionPurchaseOrders)
			if err != nil {
				return err
			}
			pubID, err := NextSequence(txApp, "purchase_orders.public_id")
			if err != nil {
				return err
			}
			if poNo == "" {
				seq, err := NextSequence(txApp, "company:"+tenant.Company.Id+":po_no")
				if err != nil {
					return err
				}
				poNo = fmt.Sprintf("PO-%06d", seq)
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
		rec.Set("contact", contactRec.Id)
		rec.Set("terms", termID)
		rec.Set("po_no", poNo)
		rec.Set("po_date", string(poDate))
		rec.Set("expected_date", expected)
		rec.Set("subtotal_cents", int64(subtotal))
		rec.Set("tax_cents", int64(taxTotal))
		rec.Set("total_cents", int64(grand))
		rec.Set("memo", strings.TrimSpace(input.Memo))
		rec.Set("vendor_message", strings.TrimSpace(input.VendorMessage))
		rec.Set("ship_to", strings.TrimSpace(input.ShipTo))
		if err := txApp.Save(rec); err != nil {
			if isUniqueConstraintError(err) {
				return fmt.Errorf("%w: po_no %q already exists", ErrDocumentConflict, poNo)
			}
			return fmt.Errorf("save purchase order: %w", err)
		}
		for i := range vlines {
			vlines[i].itemRecordID = taxes[i].itemID
			vlines[i].taxCodeRecordID = taxes[i].taxID
			vlines[i].secondaryTaxRecord = taxes[i].secondaryID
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
		}
		if _, err := saveDocLinesInTx(txApp, tenant.Company.Id, CollectionPurchaseOrderLines, "purchase_order", "purchase_order_lines.public_id", rec.Id, vlines); err != nil {
			return err
		}
		out, err = loadPurchaseOrderResultInTx(txApp, tenant.Company.Id, rec)
		if err != nil {
			return err
		}
		if idemKey != "" {
			stored := out
			stored.Replayed = false
			if err := saveV1Idempotency(txApp, tenant, "purchase_order.save", idemKey, reqHash, stored); err != nil {
				return err
			}
		}
		return nil
	})
	if txErr != nil {
		return PurchaseOrderResult{}, txErr
	}
	return out, nil
}

type purchaseOrderLineTax struct {
	primary     Cents
	secondary   Cents
	itemID      string
	taxID       string
	secondaryID string
}

func purchaseOrderLinesInTx(txApp core.App, companyID string, inputs []PurchaseOrderLineInput) ([]validatedDocLine, []purchaseOrderLineTax, error) {
	docLines := make([]DocumentLineInput, 0, len(inputs))
	taxes := make([]purchaseOrderLineTax, 0, len(inputs))
	for _, ln := range inputs {
		qty, err := canonicalPositiveQty(ln.Quantity)
		if err != nil {
			return nil, nil, fmt.Errorf("%w: invalid quantity %q", ErrInvalidDocument, ln.Quantity)
		}
		sub, err := ln.UnitPriceCents.MultiplyDecimal(qty, RoundTowardZero)
		if err != nil {
			return nil, nil, fmt.Errorf("%w: purchase order line amount overflow", ErrInvalidDocument)
		}
		if err := validateLineAdjustments(DocumentLineInput{
			LineDiscountCents: ln.LineDiscountCents, LineDiscountPct: ln.LineDiscountPct,
		}); err != nil {
			return nil, nil, err
		}
		adjusted, err := applyLineAdjustments(sub, ln.LineDiscountCents, ln.LineDiscountPct, 0, "")
		if err != nil {
			return nil, nil, err
		}
		sub = adjusted.subtotal
		var primary, secondary Cents
		var taxID, secondaryID, itemID string
		if ln.TaxCodeID != 0 {
			code, err := resolveTaxCodeRecord(txApp, companyID, ln.TaxCodeID)
			if err != nil {
				return nil, nil, err
			}
			if !isPurchaseUsableTaxCode(code) {
				return nil, nil, fmt.Errorf("%w: tax code %d is unavailable for purchases", ErrInvalidDocument, ln.TaxCodeID)
			}
			primary, err = taxForCode(sub, code)
			if err != nil {
				return nil, nil, err
			}
			taxID = code.Id
		}
		if ln.SecondaryTaxCodeID != 0 {
			code, err := resolveTaxCodeRecord(txApp, companyID, ln.SecondaryTaxCodeID)
			if err != nil {
				return nil, nil, err
			}
			if !isPurchaseUsableTaxCode(code) {
				return nil, nil, fmt.Errorf("%w: tax code %d is unavailable for purchases", ErrInvalidDocument, ln.SecondaryTaxCodeID)
			}
			secondary, err = taxForCode(sub, code)
			if err != nil {
				return nil, nil, err
			}
			secondaryID = code.Id
		}
		if ln.ItemID != 0 {
			itemID, err = resolveItemRecordID(txApp, companyID, ln.ItemID)
			if err != nil {
				return nil, nil, err
			}
		}
		combined, err := primary.Add(secondary)
		if err != nil {
			return nil, nil, err
		}
		docLines = append(docLines, DocumentLineInput{
			AccountID: ln.AccountID, Description: ln.Description,
			Quantity: qty, UnitPriceCents: ln.UnitPriceCents, LineTaxCents: combined,
			ClassID: ln.ClassID, LocationID: ln.LocationID, FundID: ln.FundID,
			LineDiscountCents: ln.LineDiscountCents, LineDiscountPct: ln.LineDiscountPct,
		})
		taxes = append(taxes, purchaseOrderLineTax{primary: primary, secondary: secondary, itemID: itemID, taxID: taxID, secondaryID: secondaryID})
	}
	vlines, _, _, _, err := validateDocLinesInTx(txApp, companyID, docLines, false)
	if err != nil {
		return nil, nil, err
	}
	if len(vlines) != len(taxes) {
		return nil, nil, fmt.Errorf("%w: purchase order line count mismatch", ErrInvalidDocument)
	}
	return vlines, taxes, nil
}

// CancelPurchaseOrder marks an order cancelled. A fully billed order is
// terminal and cannot be cancelled.
func (s *Service) CancelPurchaseOrder(ctx context.Context, actor *access.Principal, companyID string, publicID int64) (PurchaseOrderResult, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return PurchaseOrderResult{}, access.ErrInvalidActor
	}
	var out PurchaseOrderResult
	txErr := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, purchaseOrderAuthOptions)
		if err != nil {
			return err
		}
		rec, err := findCompanyRecordByPublicID(txApp, CollectionPurchaseOrders, tenant.Company.Id, publicID)
		if err != nil || isRecordSoftDeleted(rec) {
			return ErrDocumentNotFound
		}
		status, err := purchaseOrderEffectiveInTx(txApp, tenant.Company.Id, rec)
		if err != nil {
			return err
		}
		switch status {
		case "cancelled":
			return fmt.Errorf("%w: purchase order is already cancelled", ErrDocumentConflict)
		case "closed":
			return fmt.Errorf("%w: a fully billed purchase order cannot be cancelled", ErrDocumentConflict)
		}
		rec.Set("status", "cancelled")
		if err := txApp.Save(rec); err != nil {
			return err
		}
		out, err = loadPurchaseOrderResultInTx(txApp, tenant.Company.Id, rec)
		return err
	})
	if txErr != nil {
		return PurchaseOrderResult{}, txErr
	}
	return out, nil
}

// DeletePurchaseOrder soft-deletes an order that has no billed quantity. Its
// number stays taken, matching Laravel's SoftDeletes model.
func (s *Service) DeletePurchaseOrder(ctx context.Context, actor *access.Principal, companyID string, publicID int64) error {
	if s == nil || s.app == nil || s.authorizer == nil {
		return access.ErrInvalidActor
	}
	return s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, purchaseOrderAuthOptions)
		if err != nil {
			return err
		}
		rec, err := findCompanyRecordByPublicID(txApp, CollectionPurchaseOrders, tenant.Company.Id, publicID)
		if err != nil || isRecordSoftDeleted(rec) {
			return ErrDocumentNotFound
		}
		status, err := purchaseOrderEffectiveInTx(txApp, tenant.Company.Id, rec)
		if err != nil {
			return err
		}
		if status == "partial" || status == "closed" {
			return fmt.Errorf("%w: a purchase order with bills cannot be deleted; cancel it instead", ErrDocumentConflict)
		}
		rec.Set("deleted_at", time.Now().UTC())
		return txApp.Save(rec)
	})
}

// PurchaseOrderFulfillment is one requested bill quantity, keyed by the
// purchase-order line public id.
type PurchaseOrderFulfillment struct {
	LineID   int64
	Quantity string
}

// FulfillPurchaseOrder creates one draft bill for the requested quantities,
// drawing down each order line. No posting or inventory movement happens here:
// when the caller posts the draft, the normal bill poster receives stock for
// tracked items.
func (s *Service) FulfillPurchaseOrder(ctx context.Context, actor *access.Principal, companyID string, orderPublicID int64, lines []PurchaseOrderFulfillment) (BillResult, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return BillResult{}, access.ErrInvalidActor
	}
	var out BillResult
	txErr := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, purchaseOrderAuthOptions)
		if err != nil {
			return err
		}
		order, err := findCompanyRecordByPublicID(txApp, CollectionPurchaseOrders, tenant.Company.Id, orderPublicID)
		if err != nil || isRecordSoftDeleted(order) {
			return ErrDocumentNotFound
		}
		status, err := purchaseOrderEffectiveInTx(txApp, tenant.Company.Id, order)
		if err != nil {
			return err
		}
		if status != "open" && status != "partial" {
			return fmt.Errorf("%w: this purchase order cannot be received", ErrDocumentConflict)
		}
		stored, err := loadPurchaseOrderLinesInTx(txApp, tenant.Company.Id, order.Id)
		if err != nil {
			return err
		}
		byPublic := map[int64]purchaseOrderStoredLine{}
		for _, ln := range stored {
			byPublic[ln.publicID] = ln
		}
		billed, err := billedQtyByPurchaseOrderLineInTx(txApp, tenant.Company.Id, lineRecordIDsFromPurchase(stored))
		if err != nil {
			return err
		}
		type requestedLine struct {
			stored purchaseOrderStoredLine
			qty    string
			scaled int64
		}
		requested := make([]requestedLine, 0, len(lines))
		seen := map[int64]bool{}
		for _, req := range lines {
			if seen[req.LineID] {
				return fmt.Errorf("%w: purchase order line %d was requested twice", ErrInvalidDocument, req.LineID)
			}
			seen[req.LineID] = true
			ln, ok := byPublic[req.LineID]
			if !ok {
				return fmt.Errorf("%w: purchase order line %d was not found", ErrInvalidDocument, req.LineID)
			}
			qty, err := canonicalPositiveQty(req.Quantity)
			if err != nil {
				return fmt.Errorf("%w: invalid quantity for line %d", ErrInvalidDocument, req.LineID)
			}
			scaled, err := scaleQty(qty)
			if err != nil {
				return fmt.Errorf("%w: invalid quantity for line %d", ErrInvalidDocument, req.LineID)
			}
			ordered, _ := scaleQty(ln.quantity)
			back := ordered - billed[ln.recordID]
			if back < 0 {
				back = 0
			}
			if scaled > back {
				return fmt.Errorf("%w: cannot bill more than the outstanding quantity for a line", ErrInvalidDocument)
			}
			requested = append(requested, requestedLine{stored: ln, qty: qty, scaled: scaled})
		}
		if len(requested) == 0 {
			return fmt.Errorf("%w: select at least one quantity to bill", ErrInvalidDocument)
		}

		docLines := make([]DocumentLineInput, 0, len(requested))
		for _, req := range requested {
			docLines = append(docLines, DocumentLineInput{
				AccountID: req.stored.accountPublicID, Description: req.stored.description,
				Quantity: req.qty, UnitPriceCents: req.stored.unitPrice,
				ClassID: req.stored.classPublicID, LocationID: req.stored.locationPublicID, FundID: req.stored.fundPublicID,
			})
		}
		vlines, _, _, _, err := validateDocLinesInTx(txApp, tenant.Company.Id, docLines, false)
		if err != nil {
			return err
		}
		for i := range requested {
			ln := requested[i].stored
			var primary, secondary Cents
			if ln.taxCodeID != "" {
				code, err := txApp.FindRecordById(CollectionTaxCodes, ln.taxCodeID)
				if err != nil {
					return err
				}
				primary, err = taxForCode(vlines[i].lineSubtotal, code)
				if err != nil {
					return err
				}
			}
			if ln.secondaryTaxID != "" {
				code, err := txApp.FindRecordById(CollectionTaxCodes, ln.secondaryTaxID)
				if err != nil {
					return err
				}
				secondary, err = taxForCode(vlines[i].lineSubtotal, code)
				if err != nil {
					return err
				}
			}
			vlines[i].lineTax = primary
			vlines[i].secondaryTax = secondary
			combined, err := primary.Add(secondary)
			if err != nil {
				return err
			}
			total, err := vlines[i].lineSubtotal.Add(combined)
			if err != nil {
				return err
			}
			vlines[i].lineTotal = total
			vlines[i].itemRecordID = ln.itemID
			vlines[i].taxCodeRecordID = ln.taxCodeID
			vlines[i].secondaryTaxRecord = ln.secondaryTaxID
		}

		billDate := string(companyToday(tenant.Company, time.Now()))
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
		if grand <= 0 {
			return fmt.Errorf("%w: bill total must be positive", ErrInvalidDocument)
		}
		billCol, err := txApp.FindCollectionByNameOrId(CollectionBills)
		if err != nil {
			return err
		}
		billPubID, err := NextSequence(txApp, quickBooksBillSeqScope)
		if err != nil {
			return err
		}
		seq, err := NextSequence(txApp, "company:"+tenant.Company.Id+":bill_no")
		if err != nil {
			return err
		}
		billNo := fmt.Sprintf("BILL-%06d", seq)
		bill := core.NewRecord(billCol)
		bill.Set("public_id", billPubID)
		bill.Set("company", tenant.Company.Id)
		bill.Set("contact", order.GetString("contact"))
		bill.Set("purchase_order", order.Id)
		bill.Set("bill_type", "vendor")
		bill.Set("bill_no", billNo)
		bill.Set("vendor_reference", "")
		bill.Set("bill_date", billDate)
		due := billDate
		termID := strings.TrimSpace(order.GetString("terms"))
		if termID != "" {
			bill.Set("terms", termID)
			if term, err := txApp.FindRecordById("payment_terms", termID); err == nil && term.GetString("company") == tenant.Company.Id {
				if next, err := addDays(DateOnly(billDate), term.GetInt("days")); err == nil {
					due = string(next)
				}
			}
		}
		bill.Set("due_date", due)
		bill.Set("status", "draft")
		bill.Set("subtotal_cents", int64(subtotal))
		bill.Set("tax_cents", int64(taxTotal))
		bill.Set("total_cents", int64(grand))
		bill.Set("amount_paid_cents", 0)
		bill.Set("is_opening_balance", false)
		bill.Set("memo", order.GetString("memo"))
		bill.Set("currency_code", "")
		bill.Set("fx_rate", "")
		bill.Set("has_home_total_cents", false)
		bill.Set("home_total_cents", int64(0))
		if err := saveObservedDraft(txApp, tenant, bill, "bill"); err != nil {
			if isUniqueConstraintError(err) {
				return fmt.Errorf("%w: bill_no %q already exists", ErrDocumentConflict, billNo)
			}
			return fmt.Errorf("save fulfillment bill: %w", err)
		}
		saved, err := saveDocLinesInTx(txApp, tenant.Company.Id, CollectionBillLines, "bill", quickBooksBillLineSeqScope, bill.Id, vlines)
		if err != nil {
			return err
		}
		if len(saved) != len(requested) {
			return fmt.Errorf("%w: fulfillment line count mismatch", ErrInvalidDocument)
		}
		lineRecs, err := txApp.FindRecordsByFilter(
			CollectionBillLines, "company = {:company} && bill = {:bill}", "line_order,public_id", 0, 0,
			dbx.Params{"company": tenant.Company.Id, "bill": bill.Id},
		)
		if err != nil {
			return err
		}
		for i := range requested {
			if i >= len(lineRecs) {
				break
			}
			lineRecs[i].Set("purchase_order_line", requested[i].stored.recordID)
			if err := txApp.Save(lineRecs[i]); err != nil {
				return err
			}
		}
		out, err = loadBillResultInTx(txApp, tenant.Company.Id, bill)
		if err != nil {
			return err
		}
		if err := writeDocumentAuditRow(txApp, tenant, time.Now().UTC(), "purchase_order.received", "purchase_order", order.Id, map[string]any{
			"po_no":      order.GetString("po_no"),
			"bill_id":    billPubID,
			"bill_no":    billNo,
			"line_count": len(requested),
		}); err != nil {
			return err
		}
		return nil
	})
	if txErr != nil {
		return BillResult{}, txErr
	}
	return out, nil
}

type purchaseOrderStoredLine struct {
	recordID         string
	publicID         int64
	accountPublicID  int64
	description      string
	quantity         string
	unitPrice        Cents
	itemID           string
	taxCodeID        string
	secondaryTaxID   string
	classPublicID    int64
	locationPublicID int64
	fundPublicID     int64
}

func loadPurchaseOrderLinesInTx(txApp core.App, companyID, orderID string) ([]purchaseOrderStoredLine, error) {
	recs, err := txApp.FindRecordsByFilter(
		CollectionPurchaseOrderLines,
		"company = {:company} && purchase_order = {:order}",
		"line_order,public_id", 0, 0,
		dbx.Params{"company": companyID, "order": orderID},
	)
	if err != nil {
		return nil, err
	}
	out := make([]purchaseOrderStoredLine, 0, len(recs))
	for _, rec := range recs {
		acc, err := txApp.FindRecordById(CollectionAccounts, rec.GetString("account"))
		if err != nil {
			return nil, err
		}
		out = append(out, purchaseOrderStoredLine{
			recordID:         rec.Id,
			publicID:         int64(rec.GetFloat("public_id")),
			accountPublicID:  int64(acc.GetFloat("public_id")),
			description:      rec.GetString("description"),
			quantity:         rec.GetString("quantity"),
			unitPrice:        Cents(rec.GetFloat("unit_price_cents")),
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

func lineRecordIDsFromPurchase(lines []purchaseOrderStoredLine) []string {
	ids := make([]string, len(lines))
	for i := range lines {
		ids[i] = lines[i].recordID
	}
	return ids
}

// EffectivePurchaseOrderStatusOf projects one purchase order's derived status
// (open, partial, closed or cancelled) from its stored status and the quantity
// billed against each line. Reporting uses it so fully received orders are not
// listed as open.
func EffectivePurchaseOrderStatusOf(txApp core.App, companyID string, order *core.Record) (string, error) {
	return purchaseOrderEffectiveInTx(txApp, companyID, order)
}

func purchaseOrderEffectiveInTx(txApp core.App, companyID string, order *core.Record) (string, error) {
	lines, err := loadPurchaseOrderLinesInTx(txApp, companyID, order.Id)
	if err != nil {
		return "", err
	}
	billed, err := billedQtyByPurchaseOrderLineInTx(txApp, companyID, lineRecordIDsFromPurchase(lines))
	if err != nil {
		return "", err
	}
	ordered := make([]int64, len(lines))
	got := make([]int64, len(lines))
	for i, ln := range lines {
		ordered[i], _ = scaleQty(ln.quantity)
		got[i] = billed[ln.recordID]
	}
	return EffectivePurchaseOrderStatus(order.GetString("status"), ordered, got), nil
}

func billedQtyByPurchaseOrderLineInTx(txApp core.App, companyID string, lineIDs []string) (map[string]int64, error) {
	out := map[string]int64{}
	if len(lineIDs) == 0 {
		return out, nil
	}
	params := dbx.Params{"company": companyID}
	holders := make([]string, len(lineIDs))
	for i, id := range lineIDs {
		key := "pl" + fmt.Sprint(i)
		holders[i] = "{:" + key + "}"
		params[key] = id
	}
	type row struct {
		LineID   string `db:"purchase_order_line"`
		Quantity string `db:"quantity"`
	}
	var rows []row
	err := txApp.DB().NewQuery(`
		SELECT bl.purchase_order_line AS purchase_order_line, bl.quantity AS quantity
		FROM ` + CollectionBillLines + ` bl
		INNER JOIN ` + CollectionBills + ` b ON b.id = bl.bill AND b.company = bl.company
		WHERE bl.company = {:company}
		  AND bl.purchase_order_line IN (` + strings.Join(holders, ", ") + `)
		  AND b.status != 'voided'
		  AND (b.deleted_at = '' OR b.deleted_at IS NULL)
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

func loadPurchaseOrderResultInTx(txApp core.App, companyID string, rec *core.Record) (PurchaseOrderResult, error) {
	contact, err := txApp.FindRecordById(CollectionContacts, rec.GetString("contact"))
	if err != nil {
		return PurchaseOrderResult{}, err
	}
	lines, err := loadPurchaseOrderLinesInTx(txApp, companyID, rec.Id)
	if err != nil {
		return PurchaseOrderResult{}, err
	}
	billed, err := billedQtyByPurchaseOrderLineInTx(txApp, companyID, lineRecordIDsFromPurchase(lines))
	if err != nil {
		return PurchaseOrderResult{}, err
	}
	ordered := make([]int64, len(lines))
	got := make([]int64, len(lines))
	projected := make([]PurchaseOrderLineResult, 0, len(lines))
	for i, ln := range lines {
		ordered[i], _ = scaleQty(ln.quantity)
		got[i] = billed[ln.recordID]
		sub, err := ln.unitPrice.MultiplyDecimal(ln.quantity, RoundTowardZero)
		if err != nil {
			return PurchaseOrderResult{}, err
		}
		lineTax := Cents(lookupRecordCents(txApp, CollectionPurchaseOrderLines, ln.recordID, "line_tax_cents"))
		secondary := Cents(lookupRecordCents(txApp, CollectionPurchaseOrderLines, ln.recordID, "secondary_tax_cents"))
		total, err := sub.Add(lineTax)
		if err != nil {
			return PurchaseOrderResult{}, err
		}
		total, err = total.Add(secondary)
		if err != nil {
			return PurchaseOrderResult{}, err
		}
		back := ordered[i] - got[i]
		if back < 0 {
			back = 0
		}
		projected = append(projected, PurchaseOrderLineResult{
			ID: ln.publicID, RecordID: ln.recordID, AccountID: ln.accountPublicID,
			ItemID:             lookupRecordPublicID(txApp, CollectionItems, ln.itemID),
			TaxCodeID:          lookupRecordPublicID(txApp, CollectionTaxCodes, ln.taxCodeID),
			SecondaryTaxCodeID: lookupRecordPublicID(txApp, CollectionTaxCodes, ln.secondaryTaxID),
			Description:        ln.description, Quantity: ln.quantity, UnitPriceCents: ln.unitPrice,
			LineSubtotalCents: sub, LineTaxCents: lineTax, SecondaryTaxCents: secondary,
			LineTotalCents: total, LineOrder: i,
			ClassID: ln.classPublicID, LocationID: ln.locationPublicID, FundID: ln.fundPublicID,
			QtyBilled: formatQty4(got[i]), QtyBackordered: formatQty4(back),
			LineDiscountCents: Cents(lookupRecordCents(txApp, CollectionPurchaseOrderLines, ln.recordID, "line_discount_cents")),
			LineDiscountPct:   lookupRecordStringField(txApp, CollectionPurchaseOrderLines, ln.recordID, "line_discount_pct"),
		})
	}
	termsID := lookupRecordPublicID(txApp, "payment_terms", rec.GetString("terms"))
	status := EffectivePurchaseOrderStatus(rec.GetString("status"), ordered, got)
	return PurchaseOrderResult{
		ID: int64(rec.GetFloat("public_id")), RecordID: rec.Id,
		ContactID: int64(contact.GetFloat("public_id")), PONo: rec.GetString("po_no"),
		PODate: rec.GetString("po_date"), ExpectedDate: rec.GetString("expected_date"),
		TermsID: termsID, Status: status,
		SubtotalCents: Cents(rec.GetFloat("subtotal_cents")), TaxCents: Cents(rec.GetFloat("tax_cents")),
		TotalCents: Cents(rec.GetFloat("total_cents")), Memo: rec.GetString("memo"),
		VendorMessage: rec.GetString("vendor_message"), ShipTo: rec.GetString("ship_to"),
		Lines: projected, Updated: rec.GetString("updated"),
	}, nil
}

func lookupRecordCents(txApp core.App, collection, recordID, field string) int64 {
	if recordID == "" {
		return 0
	}
	rec, err := txApp.FindRecordById(collection, recordID)
	if err != nil || rec == nil {
		return 0
	}
	return rec.GetInt64(field)
}

// sortPurchaseOrdersByStatus is kept for callers that group the staff list by
// Laravel's status tabs.
func lookupRecordStringField(txApp core.App, collection, recordID, field string) string {
	if recordID == "" {
		return ""
	}
	rec, err := txApp.FindRecordById(collection, recordID)
	if err != nil || rec == nil {
		return ""
	}
	return rec.GetString(field)
}

func sortPurchaseOrdersByStatus(orders []PurchaseOrderResult, status string) []PurchaseOrderResult {
	if status == "" {
		return orders
	}
	out := make([]PurchaseOrderResult, 0, len(orders))
	for _, order := range orders {
		if order.Status == status {
			out = append(out, order)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].ID > out[j].ID })
	return out
}
