package postingtest

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"io"
	"net/http"
	"strings"
	"testing"
	"unicode/utf16"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/ledger"
	"github.com/compdani/lineledger/internal/web"
)

// documentPDFText returns the printed text of one document PDF, normalized.
func documentPDFText(t *testing.T, pdf []byte) string {
	t.Helper()
	if !bytes.HasPrefix(pdf, []byte("%PDF-")) {
		t.Fatal("response is not a PDF")
	}
	var extracted strings.Builder
	for _, chunk := range bytes.Split(pdf, []byte("\nstream\n"))[1:] {
		stream, _, _ := bytes.Cut(chunk, []byte("\nendstream"))
		z, err := zlib.NewReader(bytes.NewReader(stream))
		if err != nil {
			continue
		}
		data, err := io.ReadAll(z)
		_ = z.Close()
		if err != nil {
			t.Fatal(err)
		}
		for _, operation := range pdfTextOperation.FindAllSubmatch(data, -1) {
			raw := pdfLiteralUnescape(operation[1])
			if len(raw)%2 != 0 {
				continue
			}
			codes := make([]uint16, len(raw)/2)
			for i := range codes {
				codes[i] = binary.BigEndian.Uint16(raw[i*2:])
			}
			extracted.WriteString(string(utf16.Decode(codes)))
			extracted.WriteByte(' ')
		}
	}
	return strings.Join(strings.Fields(extracted.String()), " ")
}

// TestBillReimbursementAndPurchaseOrderPDFFields pins the Blade view's fields
// for the two purchasing PDFs: the reimbursement party label and hidden
// terms/due/reference, the bill's vendor terms, and the PO ship-to block that
// always carries the company address under ship_to.
func TestBillReimbursementAndPurchaseOrderPDFFields(t *testing.T) {
	env := newPurchasingRouteEnv(t)
	env.company.Set("currency_code", "USD")
	env.company.Set("address_region", "TX")
	env.company.Set("settings", map[string]any{
		"address_line1": "123 Main St", "address_city": "Austin",
		"address_region": "TX", "address_postal_code": "78701",
		"invoice_settings": map[string]any{"footer_message": "Thank you."},
	})
	if err := env.app.Save(env.company); err != nil {
		t.Fatal(err)
	}
	contact := env.saveRecord(ledger.CollectionContacts, map[string]any{
		"public_id": 801, "company": env.company.Id, "display_name": "Shoreline LLC",
		"is_vendor": true, "is_employee": true, "is_active": true,
		"billing_line1": "15 Market Street", "billing_city": "Austin", "billing_region": "TX",
	})
	cost := env.insertAccount(env.company, 802, "6000", "Materials", "expense", "expense", "debit", "")
	terms := env.saveRecord("payment_terms", map[string]any{
		"public_id": 803, "company": env.company.Id, "name": "Net 30", "days": 30, "is_active": true,
	})
	bill := func(id int64, number, kind string) *core.Record {
		t.Helper()
		doc := env.saveRecord(ledger.CollectionBills, map[string]any{
			"public_id": id, "company": env.company.Id, "contact": contact.Id, "bill_no": number,
			"bill_type": kind, "bill_date": "2026-05-01", "due_date": "2026-12-15", "status": "draft",
			"terms": terms.Id, "vendor_reference": "REF-9", "memo": "Hidden memo",
			"subtotal_cents": 10000, "tax_cents": 0, "total_cents": 10000,
		})
		env.saveRecord(ledger.CollectionBillLines, map[string]any{
			"public_id": id, "company": env.company.Id, "bill": doc.Id, "account": cost.Id,
			"description": "Mileage", "quantity": "1", "unit_price_cents": 10000,
			"line_subtotal_cents": 10000, "line_tax_cents": 0, "line_total_cents": 10000, "line_order": 0,
		})
		return doc
	}
	bill(810, "BILL-PDF-1", "vendor")
	bill(811, "REIM-PDF-1", "employee_reimbursement")
	const base = web.APIPrefix + "/companies/juniper-co"
	printPDF := func(path string) string {
		t.Helper()
		result := env.doJSON(http.MethodGet, base+path, "", env.ownerTok, http.StatusOK)
		return documentPDFText(t, result.Body.Bytes())
	}

	billText := printPDF("/bills/810/print")
	if !strings.Contains(billText, "Vendor") || !strings.Contains(billText, "Terms Net 30") ||
		!strings.Contains(billText, "Due Date 12/15/2026") || !strings.Contains(billText, "Reference REF-9") {
		t.Fatalf("bill PDF fields: %q", billText)
	}
	if strings.Contains(billText, "Hidden memo") {
		t.Fatalf("bill PDF printed a memo Laravel hides: %q", billText)
	}
	if strings.Contains(billText, "Balance Due") || strings.Contains(billText, "Reconciled") {
		t.Fatalf("unpaid bill PDF printed a balance Laravel hides: %q", billText)
	}

	reimbursementText := printPDF("/reimbursements/811/print")
	if !strings.Contains(reimbursementText, "Pay To") {
		t.Fatalf("reimbursement PDF lacks Pay To: %q", reimbursementText)
	}
	for _, unwanted := range []string{"Terms", "Due Date", "Reference", "Hidden memo", "Employee"} {
		if strings.Contains(reimbursementText, unwanted) {
			t.Fatalf("reimbursement PDF printed %q: %q", unwanted, reimbursementText)
		}
	}

	order := env.saveRecord(ledger.CollectionPurchaseOrders, map[string]any{
		"public_id": 820, "company": env.company.Id, "contact": contact.Id, "po_no": "PO-PDF-1",
		"po_date": "2026-05-01", "expected_date": "2026-06-01", "status": "open", "ship_to": "Warehouse 5", "terms": terms.Id,
		"subtotal_cents": 10000, "tax_cents": 0, "total_cents": 10000,
	})
	env.saveRecord(ledger.CollectionPurchaseOrderLines, map[string]any{
		"public_id": 820, "company": env.company.Id, "purchase_order": order.Id, "account": cost.Id,
		"description": "Widget", "quantity": "1", "unit_price_cents": 10000,
		"line_subtotal_cents": 10000, "line_tax_cents": 0, "line_total_cents": 10000, "line_order": 0,
	})
	poText := printPDF("/purchase-orders/820/print")
	shipIndex := strings.Index(poText, "Ship To")
	if shipIndex < 0 {
		t.Fatalf("purchase order PDF lacks a Ship To block: %q", poText)
	}
	for _, want := range []string{"Warehouse 5", "123 Main St", "Austin, TX 78701"} {
		if !strings.Contains(poText[shipIndex:], want) {
			t.Fatalf("purchase order Ship To block lacks %q: %q", want, poText)
		}
	}
	for _, want := range []string{"Expected 6/1/2026", "Terms Net 30"} {
		if !strings.Contains(poText, want) {
			t.Fatalf("purchase order PDF lacks %q: %q", want, poText)
		}
	}
	if strings.Contains(poText, "Expected Date") {
		t.Fatalf("purchase order PDF uses the wrong expected label: %q", poText)
	}

	// A bill prints no discount lines, and each line shows the tax's name and rate.
	tax := env.saveRecord(ledger.CollectionTaxCodes, map[string]any{
		"public_id": 830, "company": env.company.Id, "code": "ZTAX", "name": "County levy", "rate": "5",
		"tax_agency": env.saveRecord(ledger.CollectionTaxAgencies, map[string]any{
			"public_id": 831, "company": env.company.Id, "name": "County", "liability_account": cost.Id, "is_active": true,
		}).Id, "applies_to": "both", "is_active": true,
	})
	method := env.saveRecord("payment_methods", map[string]any{
		"public_id": 832, "company": env.company.Id, "name": "Wire transfer", "is_active": true,
	})
	env.company.Set("settings", map[string]any{"invoice_settings": map[string]any{"show_tax_column": true}})
	if err := env.app.Save(env.company); err != nil {
		t.Fatal(err)
	}
	detailed := bill(812, "BILL-PDF-2", "vendor")
	detailed.Set("document_discount_cents", 150)
	detailed.Set("tax_cents", 500)
	detailed.Set("total_cents", 10500)
	detailed.Set("amount_paid_cents", 2500)
	detailed.Set("reconciled_cents", 1000)
	detailed.Set("payment_method", method.Id)
	line := ledgerRecord(t, env.app, ledger.CollectionBillLines, 812)
	line.Set("line_discount_cents", 175)
	line.Set("tax_code", tax.Id)
	line.Set("line_tax_cents", 500)
	for _, record := range []*core.Record{detailed, line} {
		if err := env.app.Save(record); err != nil {
			t.Fatal(err)
		}
	}
	text := printPDF("/bills/812/print")
	for _, unwanted := range []string{"Discount", "1.50", "1.75", "Wire transfer", "ZTAX"} {
		if strings.Contains(text, unwanted) {
			t.Fatalf("bill PDF printed %q: %q", unwanted, text)
		}
	}
	// 105.00 less 25.00 paid and 10.00 reconciled; the tax once per line and once in the totals.
	if !strings.Contains(text, "Paid") || !strings.Contains(text, "70.00") || strings.Count(text, "5.00%") != 2 {
		t.Fatalf("paid bill PDF: %q", text)
	}
	sales := env.saveRecord(ledger.CollectionSalesOrders, map[string]any{
		"public_id": 840, "company": env.company.Id, "contact": contact.Id, "order_no": "SO-PDF-1",
		"order_date": "2026-05-01", "expected_date": "2026-06-01", "tracking_no": "1Z9", "status": "open", "total_cents": 1,
	})
	env.saveRecord(ledger.CollectionSalesOrderLines, map[string]any{
		"public_id": 840, "company": env.company.Id, "sales_order": sales.Id, "account": cost.Id,
		"description": "Widget", "quantity": "1", "unit_price_cents": 1, "line_subtotal_cents": 1, "line_total_cents": 1,
	})
	text = printPDF("/sales-orders/840/print")
	if !strings.Contains(text, "Expected 6/1/2026") || !strings.Contains(text, "Tracking # 1Z9") {
		t.Fatalf("sales order PDF: %q", text)
	}
}
