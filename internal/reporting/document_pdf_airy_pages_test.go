package reporting

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"io"
	"regexp"
	"strings"
	"testing"
	"unicode/utf16"
)

var pdfPageObject = regexp.MustCompile(`/Type /Page[^s]`)
var pdfTextOperation = regexp.MustCompile(`(?s)\(((?:\\.|[^\\)])*)\)\s*Tj`)

// airyTestDocument is a long invoice with every optional section the Airy view
// prints, so the page-break and footer behaviour can be checked end to end.
func airyTestDocument(footer string) DocumentPDF {
	doc := DocumentPDF{
		Company:             "Northwind Studio",
		Currency:            "USD",
		Title:               "Invoice",
		Number:              "INV-2002",
		Date:                "7/4/2026",
		Recipient:           "Acme Tools",
		RecipientLabel:      "Bill To",
		Address:             []string{"1 Main St", "Springfield, IL 62701"},
		ShipTo:              []string{"9 Depot Road", "Springfield, IL 62702"},
		CompanyAddress:      []string{"500 Oak Ave", "Chicago, IL 60601"},
		footer:              footer,
		paymentInstructions: "Pay by ACH to Northwind Studio.\nInclude invoice INV-2002.",
		taxNumber:           "12-3456789",
	}
	doc.showCompanyName = true
	doc.showCompanyAddress = true
	doc.showTaxNumber = true
	doc.Columns = []DocumentColumn{
		{Label: "Item", Weight: 2},
		{Label: "Description", Weight: 5},
		{Label: "Qty", Weight: 1, Numeric: true},
		{Label: "Amount", Weight: 2, Numeric: true},
	}
	for i := 0; i < 70; i++ {
		doc.Rows = append(doc.Rows, []string{"Design service", "Installation and configuration work for the Springfield office", "1", "100.00"})
	}
	doc.AddDetail("Due Date", "8/3/2026")
	doc.AddDetail("Terms", "Net 30")
	doc.AddDetail("Customer PO", "PO-77")
	doc.AddDetail("Sales Rep", "Dana Lee")
	doc.AddDetail("Ship Via", "UPS Ground")
	doc.AddDetail("Tracking Number", "1Z999AA10123456784")
	doc.AddTotal("Subtotal", 700000)
	doc.AddTotal("State tax 8.25%", 57750)
	doc.AddTotal("Total", 757750)
	doc.AddTotal("Amount Paid", 100000)
	doc.AddTotal("Balance Due", 657750)
	return doc
}

// pdfPageTexts returns the decoded text of each page stream, in page order.
func pdfPageTexts(t *testing.T, pdf []byte) []string {
	t.Helper()
	var pages []string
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
		var page strings.Builder
		for _, operation := range pdfTextOperation.FindAllSubmatch(data, -1) {
			raw := pdfLiteralUnescape(operation[1])
			if len(raw)%2 != 0 {
				continue
			}
			codes := make([]uint16, len(raw)/2)
			for i := range codes {
				codes[i] = binary.BigEndian.Uint16(raw[i*2:])
			}
			page.WriteString(string(utf16.Decode(codes)))
			page.WriteByte(' ')
		}
		if page.Len() > 0 {
			pages = append(pages, strings.Join(strings.Fields(page.String()), " "))
		}
	}
	return pages
}

func pdfLiteralUnescape(value []byte) []byte {
	var out []byte
	for i := 0; i < len(value); i++ {
		c := value[i]
		if c == '\\' && i+1 < len(value) {
			i++
			c = value[i]
			switch c {
			case 'r':
				c = '\r'
			case 'n':
				c = '\n'
			}
		}
		out = append(out, c)
	}
	return out
}

func TestAiryFooterPrintsInEveryPageMarginAndTotalsStayTogether(t *testing.T) {
	footer := "Thank you for your business. Questions? Call 555-0100 and ask for the Northwind Studio billing team, Monday to Friday."
	doc := airyTestDocument(footer)
	doc.layout = "airy"
	var out bytes.Buffer
	if err := PrintDocumentPDF(&out, doc); err != nil {
		t.Fatalf("airy: %v", err)
	}
	raw := out.Bytes()
	pages := pdfPageTexts(t, raw)
	pageObjects := len(pdfPageObject.FindAll(raw, -1))
	if len(pages) < 2 || pageObjects < 2 {
		t.Fatalf("pages = %d (objects %d), want a multi-page invoice", len(pages), pageObjects)
	}
	for i, page := range pages {
		if !strings.Contains(page, "Thank you for your business.") {
			t.Fatalf("page %d is missing the fixed footer: %q", i+1, page)
		}
	}
	last := pages[len(pages)-1]
	for _, want := range []string{"BALANCE DUE", "6,577.50", "Subtotal", "State tax 8.25%", "Payment"} {
		if !strings.Contains(last, want) {
			t.Fatalf("last page is missing %q: %q", want, last)
		}
	}
	all := strings.Join(pages, " ")
	for _, want := range []string{"SHIP TO", "9 Depot Road", "Ship Via", "UPS Ground", "P.O. # PO-77", "Rep Dana Lee", "Tax No. 12-3456789"} {
		if !strings.Contains(all, want) {
			t.Fatalf("airy invoice is missing %q: %q", want, all)
		}
	}
}

func TestAiryTotalsPrintDiscountAndPaymentsOnce(t *testing.T) {
	doc := DocumentPDF{totals: []documentText{
		{"Subtotal", "1,000.00"},
		{"Discount", "-100.00"},
		{"Total", "900.00"},
		{"Amount Paid", "200.00"},
		{"Reconciled", "50.00"},
		{"Balance Due", "650.00"},
	}}
	got := airyTotals(doc)
	want := map[string]string{"Discount": "-100.00", "Payment": "-200.00", "Credits and adjustments": "-50.00"}
	for _, row := range got {
		if value, ok := want[row.label]; ok && row.value != value {
			t.Fatalf("%s = %q, want %q", row.label, row.value, value)
		}
	}
}

func TestAiryPlainInvoicePrintsOnlyTheBalanceDue(t *testing.T) {
	doc := DocumentPDF{
		Company: "Northwind Studio", Currency: "USD", Title: "Invoice", Number: "INV-1",
		Recipient: "Acme Tools", Address: []string{"1 Main St"},
	}
	doc.showCompanyName = true
	doc.Columns = []DocumentColumn{{Label: "Description", Weight: 5}, {Label: "Amount", Weight: 2, Numeric: true}}
	doc.Rows = [][]string{{"Design services", "1,200.00"}}
	doc.AddTotal("Subtotal", 120000)
	doc.AddTotal("Total", 120000)
	doc.AddTotal("Balance Due", 120000)
	doc.layout = "airy"
	var out bytes.Buffer
	if err := PrintDocumentPDF(&out, doc); err != nil {
		t.Fatal(err)
	}
	text := strings.Join(pdfPageTexts(t, out.Bytes()), " ")
	if !strings.Contains(text, "BALANCE DUE") {
		t.Fatalf("plain invoice lacks the balance: %q", text)
	}
	if strings.Contains(text, "SUBTOTAL") {
		t.Fatalf("plain invoice printed a subtotal breakdown: %q", text)
	}
}
