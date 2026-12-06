package bankstatement

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"codeberg.org/go-pdf/fpdf"
)

type fixturePDFExtractor struct {
	text string
	err  error
}

func (f fixturePDFExtractor) Extract(context.Context, string) (string, error) {
	return f.text, f.err
}

func readPDFFixtureText(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatalf("read PDF text fixture %s: %v", name, err)
	}
	return string(data)
}

func TestPDFStructuresSingleSignedText(t *testing.T) {
	text := readPDFFixtureText(t, "pdf_single_signed.txt")
	parsed, err := (PDFParser{Extractor: fixturePDFExtractor{text: text}}).Parse(
		strings.NewReader("%PDF-1.7\nsynthetic\n"), FormatPDF, ParseOptions{},
	)
	if err != nil {
		t.Fatalf("Parse PDF text: %v", err)
	}
	if parsed.Count() != 3 {
		t.Fatalf("count = %d, want 3", parsed.Count())
	}
	wantAmounts := []int64{-450, 200000, -12000}
	wantBalances := []int64{99550, 299550, 287550}
	wantDates := []string{"2026-01-03", "2026-01-05", "2026-01-06"}
	for i := range wantAmounts {
		txn := parsed.Transactions[i]
		if txn.Date != wantDates[i] || txn.AmountCents != wantAmounts[i] {
			t.Errorf("txn[%d] = %s %d, want %s %d", i, txn.Date, txn.AmountCents, wantDates[i], wantAmounts[i])
		}
		if txn.BalanceCents == nil || *txn.BalanceCents != wantBalances[i] {
			t.Errorf("txn[%d] balance = %v, want %d", i, txn.BalanceCents, wantBalances[i])
		}
	}
	if parsed.Transactions[0].Description != "COFFEE SHOP" {
		t.Errorf("description = %q", parsed.Transactions[0].Description)
	}
	if parsed.BeginDate != "2026-01-03" || parsed.EndDate != "2026-01-06" {
		t.Fatalf("period = %s..%s", parsed.BeginDate, parsed.EndDate)
	}
	if parsed.EndBalanceCents == nil || *parsed.EndBalanceCents != 287550 {
		t.Fatalf("closing balance = %v, want 287550", parsed.EndBalanceCents)
	}
	if parsed.Meta.Parser != "pdf" || parsed.Meta.Format != FormatPDF || parsed.Meta.AIUsed {
		t.Fatalf("meta = %+v", parsed.Meta)
	}
}

func TestPDFStructuresDayFirstAndParenthesised(t *testing.T) {
	structured := structurePDFText(readPDFFixtureText(t, "pdf_day_first.txt"))
	if len(structured.transactions) != 2 {
		t.Fatalf("count = %d, want 2", len(structured.transactions))
	}
	if got := structured.transactions[0]; got.Date != "2026-01-13" || got.AmountCents != -150000 {
		t.Errorf("first = %s %d", got.Date, got.AmountCents)
	}
	if got := structured.transactions[1]; got.Date != "2026-01-15" || got.AmountCents != 320000 {
		t.Errorf("second = %s %d", got.Date, got.AmountCents)
	}
	if structured.endBalance != nil {
		t.Fatalf("end balance = %v, want nil without a balance column", *structured.endBalance)
	}
}

func TestPDFStructuresBalanceDelta(t *testing.T) {
	structured := structurePDFText(readPDFFixtureText(t, "pdf_balance_delta.txt"))
	if len(structured.transactions) != 3 {
		t.Fatalf("count = %d, want 3", len(structured.transactions))
	}
	want := []struct {
		date   string
		amount int64
		desc   string
	}{
		{"2026-03-09", -44625, "INTERAC e-Transfer Sent, 140610"},
		{"2026-03-20", 200000, "Payroll Deposit"},
		{"2026-03-31", -600, "Plan Fee"},
	}
	for i, w := range want {
		got := structured.transactions[i]
		if got.Date != w.date || got.AmountCents != w.amount {
			t.Errorf("txn[%d] = %s %d, want %s %d", i, got.Date, got.AmountCents, w.date, w.amount)
		}
		if got.Description != w.desc {
			t.Errorf("txn[%d] description = %q, want %q", i, got.Description, w.desc)
		}
	}
	if structured.endBalance == nil || *structured.endBalance != 254775 {
		t.Fatalf("closing balance = %v, want 254775 (the running balance, not totals)", structured.endBalance)
	}
	if structured.beginDate != "2026-03-09" || structured.endDate != "2026-03-31" {
		t.Fatalf("period = %s..%s", structured.beginDate, structured.endDate)
	}
}

func TestPDFStructureUsesLabelledClosingBalance(t *testing.T) {
	text := "2026-01-03  COFFEE SHOP  -4.50\n2026-01-05  PAYROLL  2,000.00\nClosing Balance  1,995.50\n"
	structured := structurePDFText(text)
	if len(structured.transactions) != 2 {
		t.Fatalf("count = %d, want 2", len(structured.transactions))
	}
	if structured.endBalance == nil || *structured.endBalance != 199550 {
		t.Fatalf("closing balance = %v, want 199550", structured.endBalance)
	}
}

func TestPDFStructuresIgnoresLinesWithoutLeadingDate(t *testing.T) {
	text := "Opening Balance 1,000.00\n2026-02-01  RENT  -1,500.00\nPage 1 of 2\n"
	structured := structurePDFText(text)
	if len(structured.transactions) != 1 {
		t.Fatalf("count = %d, want 1", len(structured.transactions))
	}
	if structured.transactions[0].AmountCents != -150000 {
		t.Fatalf("amount = %d", structured.transactions[0].AmountCents)
	}
	if structured.skipped != 0 {
		t.Fatalf("skipped = %d, want 0 (lines without a leading date are ignored, not counted)", structured.skipped)
	}
}

func TestPDFParserErrorsAndExtractorSelection(t *testing.T) {
	pdfBytes := strings.NewReader("%PDF-1.7\nsynthetic\n")
	if _, err := (PDFParser{Extractor: fixturePDFExtractor{text: "   \n"}}).Parse(pdfBytes, FormatPDF, ParseOptions{}); !errors.Is(err, ErrPDFNoText) {
		t.Fatalf("no text err = %v, want ErrPDFNoText", err)
	}
	pdfBytes = strings.NewReader("%PDF-1.7\nsynthetic\n")
	if _, err := (PDFParser{Extractor: fixturePDFExtractor{text: "Account activity with no transactions at all"}}).Parse(pdfBytes, FormatPDF, ParseOptions{}); !errors.Is(err, ErrPDFNoTransactions) {
		t.Fatalf("no transactions err = %v, want ErrPDFNoTransactions", err)
	}
	if _, err := (PDFParser{}).Parse(strings.NewReader("not a pdf"), FormatPDF, ParseOptions{}); !errors.Is(err, ErrMalformedPDF) {
		t.Fatalf("malformed err = %v, want ErrMalformedPDF", err)
	}

	missing := PdftotextExtractor{Binary: filepath.Join(t.TempDir(), "absent-pdftotext")}
	if _, err := missing.Extract(context.Background(), "statement.pdf"); !errors.Is(err, ErrPDFExtractorMissing) {
		t.Fatalf("missing extractor err = %v, want ErrPDFExtractorMissing", err)
	}
}

// TestPdftotextExtractorReadsGeneratedPDF only runs when poppler is installed;
// the fixture text tests above cover structuring without the dependency.
func TestPdftotextExtractorReadsGeneratedPDF(t *testing.T) {
	extractor := PdftotextExtractor{}
	if !extractor.Available() {
		t.Skip("pdftotext is not installed")
	}

	pdf := fpdf.New("P", "mm", "A4", "")
	pdf.AddPage()
	pdf.SetFont("Courier", "", 10)
	lines := []string{
		"2026-01-03  COFFEE SHOP     -4.50     995.50",
		"2026-01-05  PAYROLL         2,000.00  2,995.50",
		"2026-01-06  HYDRO          -120.00    2,875.50",
	}
	y := 20.0
	for _, line := range lines {
		pdf.Text(10, y, line)
		y += 6
	}
	var buf bytes.Buffer
	if err := pdf.Output(&buf); err != nil {
		t.Fatalf("render synthetic PDF: %v", err)
	}

	parsed, err := (PDFParser{Extractor: extractor}).Parse(bytes.NewReader(buf.Bytes()), FormatPDF, ParseOptions{})
	if err != nil {
		t.Fatalf("parse generated PDF: %v", err)
	}
	if parsed.Count() < 1 {
		t.Fatalf("pdftotext extraction produced no transactions: %+v", parsed.Transactions)
	}
}
