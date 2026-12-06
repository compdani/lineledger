package postingtest

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/compdani/lineledger/internal/ledger"
)

// TestSalesDocumentRoundTrip covers invoices, credit memos, estimates, sales
// orders and sales receipts: every header and line column set by Laravel's form
// must survive a load-and-save with exactly the body the Vue form sends.
func TestSalesDocumentRoundTrip(t *testing.T) {
	f := newDocumentFixture(t)
	style := f.env.saveRecord("form_styles", map[string]any{
		"public_id": 970951, "company": f.env.company.Id, "name": "Classic", "layout": "classic",
		"show_logo": true, "is_default": false, "is_active": true,
	})
	styleID := int64(style.GetFloat("public_id"))

	// Invoice, with every header field and a document-level discount.
	invoiceBody := map[string]any{
		"contact_id": f.customer, "invoice_no": "RT-INV-1", "invoice_date": "2026-05-01", "due_date": "2026-05-31",
		"terms_id": f.terms, "sales_rep_id": f.employee, "form_style_id": styleID,
		"customer_po": "PO-9", "ship_date": "2026-05-02", "ship_via": "Courier", "fob": "Origin",
		"tracking_no": "TRACK-1", "customer_message": "Thanks", "memo": "Invoice memo",
		"document_discount_pct": "10",
		"lines": []any{map[string]any{
			"account_id": f.income, "item_id": f.item, "description": "Widget", "service_date": "2026-05-01",
			"quantity": "4", "unit_price_cents": 2500, "line_discount_pct": "5", "line_markup_pct": "2",
			"tax_code_id": f.taxCode, "secondary_tax_code_id": f.taxCode2,
			"class_id": f.class, "location_id": f.location, "fund_id": f.fund,
		}},
	}
	resp := f.post(t, "/invoices", invoiceBody, http.StatusCreated)
	var invoice ledger.InvoiceResult
	if err := json.Unmarshal(*resp, &invoice); err != nil {
		t.Fatal(err)
	}
	before := snapshotHeader(t, f, ledger.CollectionInvoices, invoice.ID)
	beforeLines := snapshotRows(t, f.env.app, ledger.CollectionInvoiceLines, "invoice = {:id}",
		map[string]any{"id": recordIDByPublicID(t, f.env, ledger.CollectionInvoices, invoice.ID)})
	f.put(t, f.idPath("/invoices", invoice.ID), map[string]any{
		"contact_id": invoice.ContactID, "invoice_no": invoice.InvoiceNo, "invoice_date": invoice.InvoiceDate,
		"due_date": invoice.DueDate, "terms_id": invoice.TermsID, "sales_rep_id": invoice.SalesRepID,
		"form_style_id": invoice.FormStyleID, "customer_po": invoice.CustomerPO, "ship_date": invoice.ShipDate,
		"ship_via": invoice.ShipVia, "fob": invoice.FOB, "tracking_no": invoice.TrackingNo,
		"customer_message": invoice.CustomerMessage, "memo": invoice.Memo,
		"document_discount_pct": invoice.DocumentDiscountPct,
		"lines": []any{map[string]any{
			"account_id": invoice.Lines[0].AccountID, "item_id": invoice.Lines[0].ItemID,
			"description": invoice.Lines[0].Description, "service_date": invoice.Lines[0].ServiceDate,
			"quantity": invoice.Lines[0].Quantity, "unit_price_cents": invoice.Lines[0].UnitPriceCents,
			"line_discount_pct": invoice.Lines[0].LineDiscountPct, "line_markup_pct": invoice.Lines[0].LineMarkupPct,
			"tax_code_id": invoice.Lines[0].TaxCodeID, "secondary_tax_code_id": invoice.Lines[0].SecondaryTaxCodeID,
			"class_id": invoice.Lines[0].ClassID, "location_id": invoice.Lines[0].LocationID,
			"fund_id": invoice.Lines[0].FundID, "line_tax_cents": 0,
		}},
	})
	after := snapshotHeader(t, f, ledger.CollectionInvoices, invoice.ID)
	afterLines := snapshotRows(t, f.env.app, ledger.CollectionInvoiceLines, "invoice = {:id}",
		map[string]any{"id": recordIDByPublicID(t, f.env, ledger.CollectionInvoices, invoice.ID)})
	assertDocumentUnchanged(t, "invoice", before, after)
	assertDocumentUnchanged(t, "invoice lines", beforeLines, afterLines)
	if invoice.DocumentDiscountCents <= 0 || invoice.DocumentDiscountPct != "10" {
		t.Fatalf("invoice document discount missing: %+v", invoice)
	}
	if invoice.TermsID != f.terms || invoice.SalesRepID != f.employee || invoice.FormStyleID != styleID ||
		invoice.CustomerPO != "PO-9" || invoice.ShipDate != "2026-05-02" || invoice.ShipVia != "Courier" ||
		invoice.FOB != "Origin" || invoice.TrackingNo != "TRACK-1" || invoice.CustomerMessage != "Thanks" ||
		invoice.Lines[0].ServiceDate != "2026-05-01" || invoice.Lines[0].LineDiscountPct != "5" ||
		invoice.Lines[0].LineMarkupPct != "2" || invoice.Lines[0].SecondaryTaxCodeID != f.taxCode2 ||
		invoice.Lines[0].ClassID != f.class || invoice.Lines[0].LocationID != f.location || invoice.Lines[0].FundID != f.fund {
		t.Fatalf("invoice lost fields on create: %s", resp)
	}

	// Clearing the document discount stores zero, not the old amount.
	clearedInvoice := map[string]any{
		"contact_id": invoice.ContactID, "invoice_no": invoice.InvoiceNo, "invoice_date": invoice.InvoiceDate,
		"due_date": invoice.DueDate, "document_discount_pct": "", "memo": invoice.Memo,
		"lines": []any{map[string]any{
			"account_id": invoice.Lines[0].AccountID, "description": invoice.Lines[0].Description,
			"quantity": invoice.Lines[0].Quantity, "unit_price_cents": invoice.Lines[0].UnitPriceCents,
			"line_tax_cents": 0,
		}},
	}
	f.put(t, f.idPath("/invoices", invoice.ID), clearedInvoice)
	cleared := snapshotHeader(t, f, ledger.CollectionInvoices, invoice.ID)
	if cleared[0]["document_discount_cents"] != "0" || cleared[0]["document_discount_pct"] != "" {
		t.Fatalf("invoice discount did not clear: %v", cleared)
	}

	// Credit memo.
	memoBody := map[string]any{
		"contact_id": f.customer, "credit_memo_no": "RT-CM-1", "credit_memo_date": "2026-05-03",
		"sales_rep_id": f.employee, "memo": "Credit memo", "customer_message": "Sorry",
		"lines": []any{map[string]any{
			"account_id": f.income, "item_id": f.item, "description": "Return", "service_date": "2026-05-03",
			"quantity": "1", "unit_price_cents": 2500, "line_discount_pct": "5",
			"tax_code_id": f.taxCode, "secondary_tax_code_id": f.taxCode2,
			"class_id": f.class, "location_id": f.location, "fund_id": f.fund,
		}},
	}
	resp = f.post(t, "/credit-memos", memoBody, http.StatusCreated)
	var memo ledger.CreditMemoResult
	if err := json.Unmarshal(*resp, &memo); err != nil {
		t.Fatal(err)
	}
	if memo.CustomerMessage != "Sorry" || memo.SalesRepID != f.employee ||
		memo.Lines[0].ServiceDate != "2026-05-03" || memo.Lines[0].SecondaryTaxCodeID != f.taxCode2 ||
		memo.Lines[0].ClassID != f.class || memo.Lines[0].LocationID != f.location || memo.Lines[0].FundID != f.fund {
		t.Fatalf("credit memo lost fields on create: %s", resp)
	}
	before = snapshotHeader(t, f, ledger.CollectionCreditMemos, memo.ID)
	beforeLines = snapshotRows(t, f.env.app, ledger.CollectionCreditMemoLines, "credit_memo = {:id}",
		map[string]any{"id": recordIDByPublicID(t, f.env, ledger.CollectionCreditMemos, memo.ID)})
	f.put(t, f.idPath("/credit-memos", memo.ID), map[string]any{
		"contact_id": memo.ContactID, "credit_memo_no": memo.CreditMemoNo,
		"credit_memo_date": memo.CreditMemoDate, "sales_rep_id": memo.SalesRepID,
		"memo": memo.Memo, "customer_message": memo.CustomerMessage,
		"lines": []any{map[string]any{
			"account_id": memo.Lines[0].AccountID, "item_id": memo.Lines[0].ItemID,
			"description": memo.Lines[0].Description, "service_date": memo.Lines[0].ServiceDate,
			"quantity": memo.Lines[0].Quantity, "unit_price_cents": memo.Lines[0].UnitPriceCents,
			"line_discount_pct": memo.Lines[0].LineDiscountPct, "tax_code_id": memo.Lines[0].TaxCodeID,
			"secondary_tax_code_id": memo.Lines[0].SecondaryTaxCodeID,
			"class_id":              memo.Lines[0].ClassID, "location_id": memo.Lines[0].LocationID,
			"fund_id": memo.Lines[0].FundID, "line_tax_cents": 0,
		}},
	})
	after = snapshotHeader(t, f, ledger.CollectionCreditMemos, memo.ID)
	afterLines = snapshotRows(t, f.env.app, ledger.CollectionCreditMemoLines, "credit_memo = {:id}",
		map[string]any{"id": recordIDByPublicID(t, f.env, ledger.CollectionCreditMemos, memo.ID)})
	assertDocumentUnchanged(t, "credit memo", before, after)
	assertDocumentUnchanged(t, "credit memo lines", beforeLines, afterLines)

	// Estimate.
	estimateBody := map[string]any{
		"contact_id": f.customer, "estimate_no": "RT-EST-1", "estimate_date": "2026-05-04",
		"expires_on": "2026-06-04", "terms_id": f.terms, "sales_rep_id": f.employee,
		"customer_po": "PO-10", "memo": "Estimate memo", "customer_message": "Quote",
		"lines": []any{map[string]any{
			"account_id": f.income, "item_id": f.item, "description": "Widget", "service_date": "2026-05-05",
			"quantity": "2", "unit_price_cents": 2500, "line_discount_pct": "3",
			"tax_code_id": f.taxCode, "secondary_tax_code_id": f.taxCode2,
			"class_id": f.class, "location_id": f.location, "fund_id": f.fund,
		}},
	}
	resp = f.post(t, "/estimates", estimateBody, http.StatusCreated)
	var estimate ledger.EstimateResult
	if err := json.Unmarshal(*resp, &estimate); err != nil {
		t.Fatal(err)
	}
	if estimate.TermsID != f.terms || estimate.SalesRepID != f.employee || estimate.CustomerPO != "PO-10" ||
		estimate.CustomerMessage != "Quote" || estimate.ExpiresOn != "2026-06-04" ||
		estimate.Lines[0].ServiceDate != "2026-05-05" || estimate.Lines[0].SecondaryTaxCodeID != f.taxCode2 ||
		estimate.Lines[0].ClassID != f.class || estimate.Lines[0].LocationID != f.location || estimate.Lines[0].FundID != f.fund {
		t.Fatalf("estimate lost fields on create: %s", resp)
	}
	before = snapshotHeader(t, f, ledger.CollectionEstimates, estimate.ID)
	beforeLines = snapshotRows(t, f.env.app, ledger.CollectionEstimateLines, "estimate = {:id}",
		map[string]any{"id": recordIDByPublicID(t, f.env, ledger.CollectionEstimates, estimate.ID)})
	f.put(t, f.idPath("/estimates", estimate.ID), map[string]any{
		"contact_id": estimate.ContactID, "estimate_no": estimate.EstimateNo,
		"estimate_date": estimate.EstimateDate, "expires_on": estimate.ExpiresOn,
		"terms_id": estimate.TermsID, "sales_rep_id": estimate.SalesRepID,
		"customer_po": estimate.CustomerPO, "memo": estimate.Memo, "customer_message": estimate.CustomerMessage,
		"lines": []any{map[string]any{
			"account_id": estimate.Lines[0].AccountID, "item_id": estimate.Lines[0].ItemID,
			"description": estimate.Lines[0].Description, "service_date": estimate.Lines[0].ServiceDate,
			"quantity": estimate.Lines[0].Quantity, "unit_price_cents": estimate.Lines[0].UnitPriceCents,
			"line_discount_pct": estimate.Lines[0].LineDiscountPct, "tax_code_id": estimate.Lines[0].TaxCodeID,
			"secondary_tax_code_id": estimate.Lines[0].SecondaryTaxCodeID,
			"class_id":              estimate.Lines[0].ClassID, "location_id": estimate.Lines[0].LocationID,
			"fund_id": estimate.Lines[0].FundID,
		}},
	})
	after = snapshotHeader(t, f, ledger.CollectionEstimates, estimate.ID)
	afterLines = snapshotRows(t, f.env.app, ledger.CollectionEstimateLines, "estimate = {:id}",
		map[string]any{"id": recordIDByPublicID(t, f.env, ledger.CollectionEstimates, estimate.ID)})
	assertDocumentUnchanged(t, "estimate", before, after)
	assertDocumentUnchanged(t, "estimate lines", beforeLines, afterLines)

	// A percentage above 100 is refused inside the write transaction.
	f.env.doJSON(http.MethodPost, f.path("/invoices"), roundTripJSON(t, map[string]any{
		"contact_id": f.customer, "invoice_date": "2026-05-01", "due_date": "2026-05-31",
		"document_discount_pct": "150",
		"lines": []any{map[string]any{
			"account_id": f.income, "description": "Bad discount", "quantity": "1",
			"unit_price_cents": 1000, "line_tax_cents": 0,
		}},
	}), f.env.ownerTok, http.StatusBadRequest)

	// New sales-order header rules: customer PO length and ship-date shape.
	for _, bad := range []map[string]any{
		{
			"contact_id": f.customer, "order_date": "2026-05-06", "customer_po": strings.Repeat("x", 101),
			"lines": []any{map[string]any{"account_id": f.income, "description": "Bad", "quantity": "1", "unit_price_cents": 1000}},
		},
		{
			"contact_id": f.customer, "order_date": "2026-05-06", "ship_date": "not-a-date",
			"lines": []any{map[string]any{"account_id": f.income, "description": "Bad", "quantity": "1", "unit_price_cents": 1000}},
		},
	} {
		f.env.doJSON(http.MethodPost, f.path("/sales-orders"), roundTripJSON(t, bad), f.env.ownerTok, http.StatusUnprocessableEntity)
	}

	// Sales order, including the shipping fields the Go collection first missed.
	orderBody := map[string]any{
		"contact_id": f.customer, "order_no": "RT-SO-1", "order_date": "2026-05-06",
		"expected_date": "2026-05-20", "terms_id": f.terms, "sales_rep_id": f.employee,
		"customer_po": "PO-11", "ship_date": "2026-05-07", "ship_via": "Courier", "fob": "Destination",
		"tracking_no": "TRACK-2", "memo": "Order memo", "customer_message": "Order thanks",
		"lines": []any{map[string]any{
			"account_id": f.income, "item_id": f.item, "description": "Widget", "service_date": "2026-05-08",
			"quantity": "6", "unit_price_cents": 2500, "line_discount_pct": "4",
			"tax_code_id": f.taxCode, "secondary_tax_code_id": f.taxCode2,
			"class_id": f.class, "location_id": f.location, "fund_id": f.fund,
		}},
	}
	resp = f.post(t, "/sales-orders", orderBody, http.StatusCreated)
	var order ledger.SalesOrderResult
	if err := json.Unmarshal(*resp, &order); err != nil {
		t.Fatal(err)
	}
	if order.CustomerPO != "PO-11" || order.ShipDate != "2026-05-07" || order.ShipVia != "Courier" ||
		order.FOB != "Destination" || order.TrackingNo != "TRACK-2" || order.TermsID != f.terms ||
		order.SalesRepID != f.employee || order.Lines[0].ServiceDate != "2026-05-08" ||
		order.Lines[0].SecondaryTaxCodeID != f.taxCode2 || order.Lines[0].ItemID != f.item ||
		order.Lines[0].ClassID != f.class || order.Lines[0].LocationID != f.location || order.Lines[0].FundID != f.fund {
		t.Fatalf("sales order lost fields on create: %s", resp)
	}
	before = snapshotHeader(t, f, ledger.CollectionSalesOrders, order.ID)
	beforeLines = snapshotRows(t, f.env.app, ledger.CollectionSalesOrderLines, "sales_order = {:id}",
		map[string]any{"id": recordIDByPublicID(t, f.env, ledger.CollectionSalesOrders, order.ID)})
	f.put(t, f.idPath("/sales-orders", order.ID), map[string]any{
		"contact_id": order.ContactID, "order_no": order.OrderNo, "order_date": order.OrderDate,
		"expected_date": order.ExpectedDate, "terms_id": order.TermsID, "sales_rep_id": order.SalesRepID,
		"customer_po": order.CustomerPO, "ship_date": order.ShipDate, "ship_via": order.ShipVia,
		"fob": order.FOB, "tracking_no": order.TrackingNo, "memo": order.Memo,
		"customer_message": order.CustomerMessage,
		"lines": []any{map[string]any{
			"account_id": order.Lines[0].AccountID, "item_id": order.Lines[0].ItemID,
			"description": order.Lines[0].Description, "service_date": order.Lines[0].ServiceDate,
			"quantity": order.Lines[0].Quantity, "unit_price_cents": order.Lines[0].UnitPriceCents,
			"line_discount_pct": order.Lines[0].LineDiscountPct, "tax_code_id": order.Lines[0].TaxCodeID,
			"secondary_tax_code_id": order.Lines[0].SecondaryTaxCodeID,
			"class_id":              order.Lines[0].ClassID, "location_id": order.Lines[0].LocationID,
			"fund_id": order.Lines[0].FundID,
		}},
	})
	after = snapshotHeader(t, f, ledger.CollectionSalesOrders, order.ID)
	afterLines = snapshotRows(t, f.env.app, ledger.CollectionSalesOrderLines, "sales_order = {:id}",
		map[string]any{"id": recordIDByPublicID(t, f.env, ledger.CollectionSalesOrders, order.ID)})
	assertDocumentUnchanged(t, "sales order", before, after)
	assertDocumentUnchanged(t, "sales order lines", beforeLines, afterLines)

	// Clearing a shipping field stores an empty value, not the old one.
	clearedOrder := map[string]any{
		"contact_id": order.ContactID, "order_no": order.OrderNo, "order_date": order.OrderDate,
		"customer_po": "", "ship_date": "", "ship_via": "", "fob": "", "tracking_no": "",
		"lines": []any{map[string]any{
			"account_id": order.Lines[0].AccountID, "description": order.Lines[0].Description,
			"quantity": order.Lines[0].Quantity, "unit_price_cents": order.Lines[0].UnitPriceCents,
		}},
	}
	f.put(t, f.idPath("/sales-orders", order.ID), clearedOrder)
	clearedRows := snapshotHeader(t, f, ledger.CollectionSalesOrders, order.ID)
	for _, key := range []string{"customer_po", "ship_date", "ship_via", "fob", "tracking_no"} {
		if clearedRows[0][key] != "" {
			t.Fatalf("sales order %s did not clear: %v", key, clearedRows)
		}
	}

	// Sales receipt.
	receiptBody := map[string]any{
		"contact_id": f.customer, "sales_receipt_no": "RT-SR-1", "receipt_date": "2026-05-09",
		"deposit_to_account_id": f.bank, "payment_method_id": f.method, "reference": "SR-REF",
		"memo": "Sales receipt memo",
		"lines": []any{map[string]any{
			"account_id": f.income, "item_id": f.item, "description": "Widget", "service_date": "2026-05-09",
			"quantity": "2", "unit_price_cents": 2500, "line_discount_pct": "5",
			"tax_code_id": f.taxCode, "secondary_tax_code_id": f.taxCode2,
			"class_id": f.class, "location_id": f.location, "fund_id": f.fund,
		}},
	}
	resp = f.post(t, "/sales-receipts", receiptBody, http.StatusCreated)
	var salesReceipt ledger.SalesReceiptResult
	if err := json.Unmarshal(*resp, &salesReceipt); err != nil {
		t.Fatal(err)
	}
	if salesReceipt.Reference != "SR-REF" || salesReceipt.PaymentMethodID != f.method ||
		salesReceipt.Lines[0].ServiceDate != "2026-05-09" || salesReceipt.Lines[0].SecondaryTaxCodeID != f.taxCode2 ||
		salesReceipt.Lines[0].ClassID != f.class || salesReceipt.Lines[0].LocationID != f.location ||
		salesReceipt.Lines[0].FundID != f.fund {
		t.Fatalf("sales receipt lost fields on create: %s", resp)
	}
	before = snapshotHeader(t, f, ledger.CollectionSalesReceipts, salesReceipt.ID)
	beforeLines = snapshotRows(t, f.env.app, ledger.CollectionSalesReceiptLines, "sales_receipt = {:id}",
		map[string]any{"id": recordIDByPublicID(t, f.env, ledger.CollectionSalesReceipts, salesReceipt.ID)})
	f.put(t, f.idPath("/sales-receipts", salesReceipt.ID), map[string]any{
		"contact_id": salesReceipt.ContactID, "sales_receipt_no": salesReceipt.SalesReceiptNo,
		"receipt_date": salesReceipt.ReceiptDate, "deposit_to_account_id": salesReceipt.DepositToAccountID,
		"payment_method_id": salesReceipt.PaymentMethodID, "reference": salesReceipt.Reference,
		"memo": salesReceipt.Memo,
		"lines": []any{map[string]any{
			"account_id": salesReceipt.Lines[0].AccountID, "item_id": salesReceipt.Lines[0].ItemID,
			"description": salesReceipt.Lines[0].Description, "service_date": salesReceipt.Lines[0].ServiceDate,
			"quantity": salesReceipt.Lines[0].Quantity, "unit_price_cents": salesReceipt.Lines[0].UnitPriceCents,
			"line_discount_pct":     salesReceipt.Lines[0].LineDiscountPct,
			"tax_code_id":           salesReceipt.Lines[0].TaxCodeID,
			"secondary_tax_code_id": salesReceipt.Lines[0].SecondaryTaxCodeID,
			"class_id":              salesReceipt.Lines[0].ClassID, "location_id": salesReceipt.Lines[0].LocationID,
			"fund_id": salesReceipt.Lines[0].FundID, "line_tax_cents": 0,
		}},
	})
	after = snapshotHeader(t, f, ledger.CollectionSalesReceipts, salesReceipt.ID)
	afterLines = snapshotRows(t, f.env.app, ledger.CollectionSalesReceiptLines, "sales_receipt = {:id}",
		map[string]any{"id": recordIDByPublicID(t, f.env, ledger.CollectionSalesReceipts, salesReceipt.ID)})
	assertDocumentUnchanged(t, "sales receipt", before, after)
	assertDocumentUnchanged(t, "sales receipt lines", beforeLines, afterLines)

	// Customer receipt applies to the posted invoice.
	f.env.doJSON(http.MethodPost, f.path(f.idPath("/invoices", invoice.ID)+"/actions/post"), "", f.env.ownerTok, http.StatusOK)
	customerReceiptBody := map[string]any{
		"contact_id": f.customer, "receipt_no": "RT-REC-1", "receipt_date": "2026-05-10",
		"deposit_to_account_id": f.bank, "payment_method_id": f.method, "reference": "REC-REF",
		"amount_cents": 5000, "memo": "Receipt memo",
		"applications": []any{map[string]any{"invoice_id": invoice.ID, "amount_cents": 5000}},
	}
	resp = f.post(t, "/customer-receipts", customerReceiptBody, http.StatusCreated)
	var customerReceipt ledger.CustomerReceiptResult
	if err := json.Unmarshal(*resp, &customerReceipt); err != nil {
		t.Fatal(err)
	}
	if customerReceipt.Reference != "REC-REF" || customerReceipt.PaymentMethodID != f.method ||
		len(customerReceipt.Applications) != 1 || customerReceipt.Applications[0].AmountCents != 5000 {
		t.Fatalf("customer receipt lost fields on create: %s", resp)
	}
	before = snapshotHeader(t, f, ledger.CollectionCustomerReceipts, customerReceipt.ID)
	beforeApps := snapshotRows(t, f.env.app, ledger.CollectionReceiptApplications, "customer_receipt = {:id}",
		map[string]any{"id": recordIDByPublicID(t, f.env, ledger.CollectionCustomerReceipts, customerReceipt.ID)})
	f.put(t, f.idPath("/customer-receipts", customerReceipt.ID), map[string]any{
		"contact_id": customerReceipt.ContactID, "receipt_no": customerReceipt.ReceiptNo,
		"receipt_date": customerReceipt.ReceiptDate, "deposit_to_account_id": customerReceipt.DepositToAccountID,
		"payment_method_id": customerReceipt.PaymentMethodID, "reference": customerReceipt.Reference,
		"amount_cents": customerReceipt.AmountCents, "memo": customerReceipt.Memo,
		"applications": []any{map[string]any{
			"invoice_id":   customerReceipt.Applications[0].InvoiceID,
			"amount_cents": customerReceipt.Applications[0].AmountCents,
		}},
	})
	after = snapshotHeader(t, f, ledger.CollectionCustomerReceipts, customerReceipt.ID)
	afterApps := snapshotRows(t, f.env.app, ledger.CollectionReceiptApplications, "customer_receipt = {:id}",
		map[string]any{"id": recordIDByPublicID(t, f.env, ledger.CollectionCustomerReceipts, customerReceipt.ID)})
	assertDocumentUnchanged(t, "customer receipt", before, after)
	assertDocumentUnchanged(t, "customer receipt applications", beforeApps, afterApps)
}
