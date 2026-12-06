package postingtest

import (
	"net/http"
	"testing"
)

// TestParityEnvSmoke keeps the shared fixture honest: the standard company is
// usable by the row tests and its owner can create an invoice with exact cents.
func TestParityEnvSmoke(t *testing.T) {
	e := newParityEnv(t)
	var invoice struct {
		ID            int64  `json:"id"`
		InvoiceNo     string `json:"invoice_no"`
		SubtotalCents int64  `json:"subtotal_cents"`
		TaxCents      int64  `json:"tax_cents"`
		TotalCents    int64  `json:"total_cents"`
	}
	_, _ = e, invoice
	e.json(http.MethodPost, e.base("parity-co")+"/invoices", `{
		"contact_id": 6001, "invoice_no": "INV-T1", "invoice_date": "2026-03-01", "due_date": "2026-03-31",
		"lines": [{"account_id": 4000, "description": "Work", "quantity": "1", "unit_price_cents": 10000}]
	}`, e.ownerTok, http.StatusCreated, &invoice)
	if invoice.InvoiceNo != "INV-T1" || invoice.SubtotalCents != 10000 || invoice.TotalCents != 10000 || invoice.TaxCents != 0 {
		t.Fatalf("invoice = %+v", invoice)
	}
}
