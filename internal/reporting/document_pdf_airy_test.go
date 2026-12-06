package reporting

import (
	"bytes"
	"testing"
)

func TestAiryInvoiceLayoutIsItsOwnTwoColumnDesign(t *testing.T) {
	doc := DocumentPDF{
		Company:        "Northwind Studio",
		Currency:       "USD",
		Title:          "Invoice",
		Number:         "INV-1001",
		Date:           "7/4/2026",
		Recipient:      "Acme Tools",
		RecipientLabel: "Bill To",
		Address:        []string{"1 Main St", "Springfield, IL 62701"},
		CompanyAddress: []string{"500 Oak Ave", "Chicago, IL 60601"},
		footer:         "Thank you for your business.",
	}
	doc.showCompanyName = true
	doc.showCompanyAddress = true
	doc.Columns = []DocumentColumn{
		{Label: "Description", Weight: 5},
		{Label: "Qty", Weight: 1, Numeric: true},
		{Label: "Unit Price", Weight: 2, Numeric: true},
		{Label: "Amount", Weight: 2, Numeric: true},
	}
	doc.Rows = [][]string{{"Design services", "1", "1,200.00", "1,200.00"}}
	doc.AddDetail("Due Date", "8/3/2026")
	doc.AddTotal("Total", 120000)
	doc.AddTotal("Balance Due", 120000)
	doc.paymentInstructions = "Pay by ACH to Northwind Studio."

	var classic, airy bytes.Buffer
	if err := PrintDocumentPDF(&classic, doc); err != nil {
		t.Fatalf("classic: %v", err)
	}
	doc.layout = "airy"
	if err := PrintDocumentPDF(&airy, doc); err != nil {
		t.Fatalf("airy: %v", err)
	}
	if !bytes.HasPrefix(classic.Bytes(), []byte("%PDF")) || !bytes.HasPrefix(airy.Bytes(), []byte("%PDF")) {
		t.Fatal("both layouts must produce a PDF")
	}
	if bytes.Equal(classic.Bytes(), airy.Bytes()) {
		t.Fatal("airy layout rendered the classic one-column design")
	}
	if !bytes.Contains(airy.Bytes(), []byte("Airy invoice layout")) {
		t.Fatal("airy layout marker is missing from the PDF metadata")
	}
}

func TestStatementColumnSelectionHonoursColsAndFixedColumns(t *testing.T) {
	doc := DocumentPDF{}
	columns := selectStatementColumns(&doc, openStatementColumns, "none,memo,paid,bogus")
	labels := make([]string, len(columns))
	for i, column := range columns {
		labels[i] = column.label
	}
	want := []string{"Date", "Invoice #", "Memo", "Amount Paid", "Balance"}
	if len(labels) != len(want) {
		t.Fatalf("selected columns = %v, want %v", labels, want)
	}
	for i := range want {
		if labels[i] != want[i] {
			t.Fatalf("selected columns = %v, want %v", labels, want)
		}
	}
	doc = DocumentPDF{}
	none := selectStatementColumns(&doc, openStatementColumns, "none,bogus")
	if len(none) != 3 || none[0].label != "Date" || none[1].label != "Invoice #" || none[2].label != "Balance" {
		t.Fatalf("columns with no optional keys = %+v", none)
	}
}
