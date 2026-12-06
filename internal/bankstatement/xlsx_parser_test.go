package bankstatement

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestXLSXParserSingleSignedDatesAndAmounts(t *testing.T) {
	book, err := buildWorkbook(false, []xlsxSheet{singleSignedXLSXSheet()})
	if err != nil {
		t.Fatalf("build workbook: %v", err)
	}
	mgr := NewDefaultManager()

	probe, err := mgr.Sniff(bytes.NewReader(book), FormatXLSX)
	if err != nil {
		t.Fatalf("Sniff: %v", err)
	}
	if probe.NeedsMapping || probe.DetectedMapping == nil {
		t.Fatalf("expected auto-detected mapping, got %+v", probe)
	}
	if probe.Encoding != "utf-8" || probe.Delimiter != "" {
		t.Fatalf("encoding/delimiter = %q / %q", probe.Encoding, probe.Delimiter)
	}
	wantHeaders := []string{"Date", "Description", "Amount", "Balance"}
	if strings.Join(probe.Headers, "|") != strings.Join(wantHeaders, "|") {
		t.Fatalf("headers = %v", probe.Headers)
	}
	if probe.HeaderSignature != HeaderSignature(wantHeaders) {
		t.Fatal("header signature drifted from the CSV normalization path")
	}
	csvProbe, err := mgr.SniffFile(filepath.Join("testdata", "single_signed.csv"), FormatCSV)
	if err != nil {
		t.Fatalf("csv sniff: %v", err)
	}
	if probe.HeaderSignature != csvProbe.HeaderSignature {
		t.Fatalf("xlsx signature %s != csv signature %s", probe.HeaderSignature, csvProbe.HeaderSignature)
	}

	stmt, err := mgr.Parse(bytes.NewReader(book), FormatXLSX, ParseOptions{Mapping: probe.DetectedMapping})
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if stmt.Count() != 3 || stmt.Meta.Parser != "tabular" || stmt.Meta.Format != FormatXLSX || stmt.Meta.Delimiter != "" {
		t.Fatalf("unexpected statement meta: count=%d meta=%+v", stmt.Count(), stmt.Meta)
	}
	wantAmounts := []int64{-450, 200000, -12000}
	wantBalances := []int64{99550, 299550, 287550}
	wantDates := []string{"2026-01-03", "2026-01-05", "2026-01-06"}
	wantRawAmounts := []string{"-4.5", "2000", "-120"}
	for i := range wantAmounts {
		txn := stmt.Transactions[i]
		if txn.Date != wantDates[i] || txn.AmountCents != wantAmounts[i] {
			t.Errorf("txn[%d] = %s %d, want %s %d", i, txn.Date, txn.AmountCents, wantDates[i], wantAmounts[i])
		}
		if txn.BalanceCents == nil || *txn.BalanceCents != wantBalances[i] {
			t.Errorf("txn[%d] balance = %v, want %d", i, txn.BalanceCents, wantBalances[i])
		}
		if txn.Raw["Date"] != wantDates[i] || txn.Raw["Amount"] != wantRawAmounts[i] {
			t.Errorf("txn[%d] raw = %#v", i, txn.Raw)
		}
	}
	if stmt.BeginDate != "2026-01-03" || stmt.EndDate != "2026-01-06" || stmt.EndBalanceCents == nil || *stmt.EndBalanceCents != 287550 {
		t.Fatalf("period/balance = %s..%s %v", stmt.BeginDate, stmt.EndDate, stmt.EndBalanceCents)
	}
}

func TestXLSXParserDebitCreditBlankCellsAndFlippedSign(t *testing.T) {
	mgr := NewDefaultManager()

	debitBook, err := buildWorkbook(false, []xlsxSheet{debitCreditXLSXSheet()})
	if err != nil {
		t.Fatalf("build debit workbook: %v", err)
	}
	debit, err := mgr.Parse(bytes.NewReader(debitBook), FormatXLSX, ParseOptions{})
	if err != nil {
		t.Fatalf("Parse debit/credit: %v", err)
	}
	if debit.Meta.AmountMode != AmountModeDebitCredit || !debit.Meta.DateFormatAmbiguous {
		t.Fatalf("expected debit/credit and ambiguous MDY dates, meta=%+v", debit.Meta)
	}
	want := []int64{-450, 200000, -12000}
	for i, amount := range want {
		txn := debit.Transactions[i]
		if txn.AmountCents != amount {
			t.Errorf("txn[%d].AmountCents = %d, want %d", i, txn.AmountCents, amount)
		}
	}
	if debit.Transactions[0].Raw["Deposits"] != "" || debit.Transactions[1].Raw["Withdrawals"] != "" {
		t.Fatalf("blank debit/credit cells shifted: %#v / %#v", debit.Transactions[0].Raw, debit.Transactions[1].Raw)
	}
	if debit.EndBalanceCents != nil {
		t.Fatal("expected no closing balance without a balance column")
	}

	flipBook, err := buildWorkbook(false, []xlsxSheet{flippedSignXLSXSheet()})
	if err != nil {
		t.Fatalf("build flipped workbook: %v", err)
	}
	flipped, err := mgr.Parse(bytes.NewReader(flipBook), FormatXLSX, ParseOptions{})
	if err != nil {
		t.Fatalf("Parse flipped: %v", err)
	}
	if !flipped.Meta.FlipSign {
		t.Fatal("expected FlipSign from the falling Excel balance")
	}
	if flipped.Transactions[0].AmountCents != -5000 || flipped.Transactions[1].AmountCents != -4000 || flipped.Transactions[2].AmountCents != 2500 {
		t.Fatalf("unexpected flipped amounts: %+v", flipped.Transactions)
	}
	if flipped.EndDate != "2026-03-03" || flipped.EndBalanceCents == nil || *flipped.EndBalanceCents != 93500 {
		t.Fatalf("closing = %s %v", flipped.EndDate, flipped.EndBalanceCents)
	}
}

func TestXLSXParserBlankColumnsCheckedInFixtures(t *testing.T) {
	if os.Getenv("WRITE_XLSX_FIXTURES") == "1" {
		if err := writeXLSXFixtures(); err != nil {
			t.Fatalf("write fixtures: %v", err)
		}
	}

	mgr := NewDefaultManager()
	stmt, err := mgr.ParseFile(filepath.Join("testdata", "blank_columns.xlsx"), FormatXLSX, ParseOptions{})
	if err != nil {
		t.Fatalf("ParseFile blank columns: %v", err)
	}
	if len(stmt.Transactions) != 1 {
		t.Fatalf("expected 1 transaction, got %d", len(stmt.Transactions))
	}
	txn := stmt.Transactions[0]
	if txn.Date != "2026-01-05" || txn.Description != "COFFEE" || txn.AmountCents != -450 {
		t.Fatalf("blank column txn = %+v", txn)
	}
	if _, ok := txn.Raw["column_2"]; !ok || txn.Raw["column_2"] != "" {
		t.Fatalf("expected preserved blank header column_2, raw=%#v", txn.Raw)
	}
	if txn.Raw["Amount"] != "-4.5" {
		t.Fatalf("amount raw = %q", txn.Raw["Amount"])
	}

	// The other checked-in workbooks must parse to the same cents as the CSV fixtures.
	signed, err := mgr.ParseFile(filepath.Join("testdata", "single_signed.xlsx"), FormatXLSX, ParseOptions{})
	if err != nil {
		t.Fatalf("ParseFile single_signed.xlsx: %v", err)
	}
	if signed.Count() != 3 || signed.Transactions[1].AmountCents != 200000 || signed.Transactions[0].Date != "2026-01-03" {
		t.Fatalf("checked-in single_signed.xlsx = %+v", signed.Transactions)
	}
	debit, err := mgr.ParseFile(filepath.Join("testdata", "debit_credit.xlsx"), FormatXLSX, ParseOptions{})
	if err != nil {
		t.Fatalf("ParseFile debit_credit.xlsx: %v", err)
	}
	if debit.Count() != 3 || debit.Meta.AmountMode != AmountModeDebitCredit || debit.Transactions[2].AmountCents != -12000 {
		t.Fatalf("checked-in debit_credit.xlsx = %+v meta=%+v", debit.Transactions, debit.Meta)
	}
	flipped, err := mgr.ParseFile(filepath.Join("testdata", "flipped_sign.xlsx"), FormatXLSX, ParseOptions{})
	if err != nil {
		t.Fatalf("ParseFile flipped_sign.xlsx: %v", err)
	}
	if !flipped.Meta.FlipSign || flipped.Count() != 3 || flipped.Transactions[0].AmountCents != -5000 || flipped.Transactions[2].AmountCents != 2500 {
		t.Fatalf("checked-in flipped_sign.xlsx = %+v flip=%v", flipped.Transactions, flipped.Meta.FlipSign)
	}
}

func TestXLSXParserFirstSheetDecimalsFormulasAnd1904(t *testing.T) {
	mgr := NewDefaultManager()

	// Second sheet holds a different amount and must be ignored.
	// The first sheet uses a formula cached value, a 4-dp numeric cell,
	// an ISO date cell, a comma-formatted amount stored as text, and a junk row.
	first := xlsxSheet{
		Name: "Statement",
		Rows: [][]xlsxCell{
			{{Kind: "shared", Value: "Date"}, {Kind: "shared", Value: "Description"}, {Kind: "shared", Value: "Amount"}},
			{{Kind: "iso", Value: "2026-04-01T00:00:00"}, {Kind: "inline", Value: "PAYROLL DEPOSIT"}, {Kind: "shared", Value: "2,000.00"}},
			{{Kind: "date", Value: "46025.75"}, {Kind: "shared", Value: "Rounded"}, {Kind: "number", Value: "1.23456"}},
			{{Kind: "date", Value: "46113"}, {Kind: "shared", Value: "Formula fee"}, {Kind: "formula", Value: "-4.5"}},
			{{Kind: "shared", Value: "Total"}, {Kind: "shared", Value: "junk"}, {Kind: "number", Value: "1"}},
		},
	}
	second := xlsxSheet{
		Name: "Ignored",
		Rows: [][]xlsxCell{
			{{Kind: "shared", Value: "Date"}, {Kind: "shared", Value: "Description"}, {Kind: "shared", Value: "Amount"}},
			{{Kind: "date", Value: "46025"}, {Kind: "shared", Value: "SHOULD NOT IMPORT"}, {Kind: "number", Value: "999"}},
		},
	}
	book, err := buildWorkbook(false, []xlsxSheet{first, second})
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	stmt, err := mgr.Parse(bytes.NewReader(book), FormatXLSX, ParseOptions{})
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if stmt.Count() != 3 || stmt.Meta.RowsSkipped != 1 {
		t.Fatalf("count=%d skipped=%d txns=%+v", stmt.Count(), stmt.Meta.RowsSkipped, stmt.Transactions)
	}
	if stmt.Transactions[0].Description != "PAYROLL DEPOSIT" || stmt.Transactions[0].AmountCents != 200000 || stmt.Transactions[0].Date != "2026-04-01" {
		t.Fatalf("text amount/iso date = %+v", stmt.Transactions[0])
	}
	if stmt.Transactions[1].Date != "2026-01-03" || stmt.Transactions[1].AmountCents != 123 || stmt.Transactions[1].Raw["Amount"] != "1.2346" {
		t.Fatalf("4dp amount = %+v", stmt.Transactions[1])
	}
	if stmt.Transactions[2].Description != "Formula fee" || stmt.Transactions[2].AmountCents != -450 || stmt.Transactions[2].Date != "2026-04-01" {
		t.Fatalf("formula row = %+v", stmt.Transactions[2])
	}
	for _, txn := range stmt.Transactions {
		if strings.Contains(txn.Description, "SHOULD NOT IMPORT") {
			t.Fatal("second worksheet was parsed")
		}
	}

	date1904 := xlsxSheet{
		Name: "Statement",
		Rows: [][]xlsxCell{
			{{Kind: "shared", Value: "Date"}, {Kind: "shared", Value: "Amount"}},
			{{Kind: "date", Value: "44563"}, {Kind: "number", Value: "-1.25"}},
		},
	}
	book1904, err := buildWorkbook(true, []xlsxSheet{date1904})
	if err != nil {
		t.Fatalf("build 1904: %v", err)
	}
	stmt1904, err := mgr.Parse(bytes.NewReader(book1904), FormatXLSX, ParseOptions{})
	if err != nil {
		t.Fatalf("Parse 1904: %v", err)
	}
	if stmt1904.Count() != 1 || stmt1904.Transactions[0].Date != "2026-01-03" || stmt1904.Transactions[0].AmountCents != -125 {
		t.Fatalf("1904 workbook = %+v", stmt1904.Transactions)
	}
}

func TestXLSXParserBoundsTruncationAndMalformed(t *testing.T) {
	mgr := NewDefaultManager()
	book, err := buildWorkbook(false, []xlsxSheet{singleSignedXLSXSheet()})
	if err != nil {
		t.Fatalf("build: %v", err)
	}

	if _, err := mgr.Parse(bytes.NewReader(book), FormatXLSX, ParseOptions{Limits: Limits{MaxBytes: int64(len(book) - 1)}}); !errors.Is(err, ErrFileTooLarge) {
		t.Fatalf("truncated-by-limit err = %v, want ErrFileTooLarge", err)
	}
	cut := book[:len(book)*2/3]
	if _, err := mgr.Parse(bytes.NewReader(cut), FormatXLSX, ParseOptions{}); !errors.Is(err, ErrMalformedWorkbook) {
		t.Fatalf("truncated zip err = %v, want ErrMalformedWorkbook", err)
	}
	if _, err := mgr.Parse(strings.NewReader("this is not a workbook"), FormatXLSX, ParseOptions{}); !errors.Is(err, ErrMalformedWorkbook) {
		t.Fatalf("plain text err = %v, want ErrMalformedWorkbook", err)
	}
	if _, err := mgr.Parse(strings.NewReader("%PDF-1.7"), FormatXLSX, ParseOptions{}); !errors.Is(err, ErrMalformedWorkbook) {
		t.Fatalf("pdf bytes as xlsx err = %v, want ErrMalformedWorkbook", err)
	}
	if _, err := mgr.Parse(strings.NewReader("<OFX>"), Format("xml"), ParseOptions{}); !errors.Is(err, ErrUnsupportedFormat) {
		t.Fatalf("unknown format err = %v, want ErrUnsupportedFormat", err)
	}

	ole := append([]byte{0xD0, 0xCF, 0x11, 0xE0, 0xA1, 0xB1, 0x1A, 0xE1}, bytes.Repeat([]byte{0}, 64)...)
	if _, err := mgr.Parse(bytes.NewReader(ole), FormatXLSX, ParseOptions{}); !errors.Is(err, ErrMalformedWorkbook) {
		t.Fatalf("truncated OLE err = %v, want ErrMalformedWorkbook", err)
	}

	encrypted, err := zipParts([]zipPart{{name: "EncryptionInfo", body: "encrypted"}, {name: "EncryptedPackage", body: "secret"}})
	if err != nil {
		t.Fatalf("zip encrypted: %v", err)
	}
	if _, err := mgr.Parse(bytes.NewReader(encrypted), FormatXLSX, ParseOptions{}); !errors.Is(err, ErrEncryptedWorkbook) {
		t.Fatalf("encrypted err = %v, want ErrEncryptedWorkbook", err)
	}

	broken, err := zipParts([]zipPart{
		{name: "xl/workbook.xml", body: "<workbook><sheets><sheet id=\"rId1\"/></sheets>"},
		{name: "xl/_rels/workbook.xml.rels", body: `<Relationships><Relationship Id="rId1" Target="worksheets/sheet1.xml"/></Relationships>`},
		{name: "xl/worksheets/sheet1.xml", body: "<worksheet><sheetData><row>"},
	})
	if err != nil {
		t.Fatalf("zip broken: %v", err)
	}
	if _, err := mgr.Parse(bytes.NewReader(broken), FormatXLSX, ParseOptions{}); !errors.Is(err, ErrMalformedWorkbook) {
		t.Fatalf("broken sheet err = %v, want ErrMalformedWorkbook", err)
	}

	rows := make([][]xlsxCell, 0, 31)
	rows = append(rows, []xlsxCell{{Kind: "shared", Value: "Date"}, {Kind: "shared", Value: "Amount"}})
	for day := 1; day <= 30; day++ {
		rows = append(rows, []xlsxCell{
			{Kind: "shared", Value: fmt.Sprintf("2026-01-%02d", day)},
			{Kind: "number", Value: "-1.00"},
		})
	}
	wide, err := buildWorkbook(false, []xlsxSheet{{Name: "Statement", Rows: rows}})
	if err != nil {
		t.Fatalf("build wide: %v", err)
	}
	probe, err := mgr.Sniff(bytes.NewReader(wide), FormatXLSX)
	if err != nil {
		t.Fatalf("Sniff 30: %v", err)
	}
	if probe.SampledRows != DefaultSniffRows || len(probe.SampleRows) != DefaultSampleRows || !probe.HasMoreRows {
		t.Fatalf("sniff window sampled=%d sample=%d hasMore=%v", probe.SampledRows, len(probe.SampleRows), probe.HasMoreRows)
	}
	if _, err := mgr.Parse(bytes.NewReader(wide), FormatXLSX, ParseOptions{Limits: Limits{MaxRows: 10}}); !errors.Is(err, ErrTooManyRows) {
		t.Fatalf("MaxRows err = %v", err)
	}
	if _, err := mgr.Parse(bytes.NewReader(wide), FormatXLSX, ParseOptions{Limits: Limits{MaxTransactions: 5}}); !errors.Is(err, ErrTooManyTransactions) {
		t.Fatalf("MaxTransactions err = %v", err)
	}

	tooWide := xlsxSheet{Name: "Statement", Rows: [][]xlsxCell{{
		{Kind: "shared", Value: "Date"}, {Kind: "shared", Value: "Description"}, {Kind: "shared", Value: "Amount"},
	}, {
		{Kind: "shared", Value: "2026-01-05"}, {Kind: "shared", Value: "COFFEE"}, {Kind: "number", Value: "-1"},
	}}}
	tooWideBook, err := buildWorkbook(false, []xlsxSheet{tooWide})
	if err != nil {
		t.Fatalf("build columns: %v", err)
	}
	if _, err := mgr.Parse(bytes.NewReader(tooWideBook), FormatXLSX, ParseOptions{Limits: Limits{MaxColumns: 2}}); !errors.Is(err, ErrTooManyColumns) {
		t.Fatalf("MaxColumns err = %v", err)
	}

	huge := xlsxSheet{Name: "Statement", Rows: [][]xlsxCell{
		{{Kind: "shared", Value: "Date"}, {Kind: "shared", Value: "Description"}, {Kind: "shared", Value: "Amount"}},
		{{Kind: "shared", Value: "2026-01-05"}, {Kind: "shared", Value: strings.Repeat("A", 80)}, {Kind: "number", Value: "-1"}},
	}}
	hugeBook, err := buildWorkbook(false, []xlsxSheet{huge})
	if err != nil {
		t.Fatalf("build cell: %v", err)
	}
	if _, err := mgr.Parse(bytes.NewReader(hugeBook), FormatXLSX, ParseOptions{Limits: Limits{MaxCellBytes: 16}}); !errors.Is(err, ErrFieldTooLarge) {
		t.Fatalf("MaxCellBytes err = %v", err)
	}

	inflated := inflateSheetXML(500, 100)
	bomb, err := zipParts([]zipPart{{name: "xl/worksheets/sheet1.xml", body: inflated}})
	if err != nil {
		t.Fatalf("zip bomb: %v", err)
	}
	if len(bomb) >= len(inflated)/2 {
		t.Fatalf("expected a compressible sheet, zip=%d xml=%d", len(bomb), len(inflated))
	}
	if _, err := mgr.Parse(bytes.NewReader(bomb), FormatXLSX, ParseOptions{Limits: Limits{MaxBytes: int64(len(bomb))}}); !errors.Is(err, ErrFileTooLarge) {
		t.Fatalf("decompression budget err = %v, want ErrFileTooLarge (zip=%d xml=%d)", err, len(bomb), len(inflated))
	}
}

func TestXLSXRichTextAndAbsoluteSheetTarget(t *testing.T) {
	sheet := `<?xml version="1.0" encoding="UTF-8"?>` +
		`<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheetData>` +
		`<row r="1"><c r="A1" t="inlineStr"><is><t>Date</t></is></c><c r="B1" t="inlineStr"><is><t>Description</t></is></c><c r="C1" t="inlineStr"><is><t>Amount</t></is></c></row>` +
		`<row r="2"><c r="A2" t="d"><v>2026-02-02</v></c>` +
		`<c r="B2" t="inlineStr"><is><r><t>COFFEE</t></r><r><t xml:space="preserve"> SHOP</t></r></is></c>` +
		`<c r="C2"><v>-4.5</v></c></row>` +
		`</sheetData></worksheet>`
	book, err := zipParts([]zipPart{
		{name: "xl/workbook.xml", body: `<?xml version="1.0" encoding="UTF-8"?><workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"><sheets><sheet name="Statement" sheetId="1" r:id="rId1"/></sheets></workbook>`},
		{name: "xl/_rels/workbook.xml.rels", body: `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="/xl/worksheets/sheet1.xml"/></Relationships>`},
		{name: "xl/worksheets/sheet1.xml", body: sheet},
	})
	if err != nil {
		t.Fatalf("zip: %v", err)
	}
	stmt, err := NewDefaultManager().Parse(bytes.NewReader(book), FormatXLSX, ParseOptions{})
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if stmt.Count() != 1 || stmt.Transactions[0].Description != "COFFEE SHOP" || stmt.Transactions[0].AmountCents != -450 || stmt.Transactions[0].Date != "2026-02-02" {
		t.Fatalf("rich text row = %+v", stmt.Transactions)
	}
}

func TestXLSXCellFormattingHelpers(t *testing.T) {
	if got, err := stringifyExcelNumber("-4.50"); err != nil || got != "-4.5" {
		t.Fatalf("stringify -4.50 = %q %v", got, err)
	}
	if got, err := stringifyExcelNumber("2000"); err != nil || got != "2000" {
		t.Fatalf("stringify 2000 = %q %v", got, err)
	}
	if got, err := stringifyExcelNumber("1.23456"); err != nil || got != "1.2346" {
		t.Fatalf("stringify 1.23456 = %q %v", got, err)
	}
	if iso, ok := excelSerialToISO(46025, false); !ok || iso != "2026-01-03" {
		t.Fatalf("serial 46025 = %q %v", iso, ok)
	}
	if iso, ok := excelSerialToISO(25569, false); !ok || iso != "1970-01-01" {
		t.Fatalf("serial 25569 = %q %v", iso, ok)
	}
	if iso, ok := excelSerialToISO(44563, true); !ok || iso != "2026-01-03" {
		t.Fatalf("1904 serial = %q %v", iso, ok)
	}
	if iso, ok := excelSerialToISO(61, false); !ok || iso != "1900-03-01" {
		t.Fatalf("serial 61 = %q %v", iso, ok)
	}

	styles := []byte(`<?xml version="1.0" encoding="UTF-8"?>
<styleSheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main">
  <numFmts count="2">
    <numFmt numFmtId="164" formatCode="yyyy-mm-dd"/>
    <numFmt numFmtId="165" formatCode="[$-409]#,##0.00"/>
  </numFmts>
  <cellXfs count="4">
    <xf numFmtId="0"/>
    <xf numFmtId="14" applyNumberFormat="1"/>
    <xf numFmtId="164" applyNumberFormat="1"/>
    <xf numFmtId="165" applyNumberFormat="1"/>
  </cellXfs>
</styleSheet>`)
	flags, err := parseDateStyleFlags(styles)
	if err != nil {
		t.Fatalf("styles: %v", err)
	}
	want := []bool{false, true, true, false}
	if len(flags) != len(want) {
		t.Fatalf("flags = %v", flags)
	}
	for i := range want {
		if flags[i] != want[i] {
			t.Errorf("style %d date = %v, want %v", i, flags[i], want[i])
		}
	}
	if !isDateFormatCode("mm/dd/yyyy") || isDateFormatCode(`"mm" 0.00`) || !isDateFormatCode(`[$-409]mmmm\ d\,\ yyyy`) {
		t.Fatal("date format code detection drifted")
	}
}

func singleSignedXLSXSheet() xlsxSheet {
	return xlsxSheet{
		Name: "Statement",
		Rows: [][]xlsxCell{
			{{Kind: "shared", Value: "Date"}, {Kind: "shared", Value: "Description"}, {Kind: "shared", Value: "Amount"}, {Kind: "shared", Value: "Balance"}},
			{{Kind: "date", Value: "46025"}, {Kind: "shared", Value: "COFFEE SHOP"}, {Kind: "number", Value: "-4.5"}, {Kind: "number", Value: "995.5"}},
			{{Kind: "date", Value: "46027"}, {Kind: "shared", Value: "PAYROLL DEPOSIT"}, {Kind: "number", Value: "2000"}, {Kind: "number", Value: "2995.5"}},
			{{Kind: "date", Value: "46028"}, {Kind: "shared", Value: "HYDRO BILL"}, {Kind: "number", Value: "-120"}, {Kind: "number", Value: "2875.5"}},
		},
	}
}

func debitCreditXLSXSheet() xlsxSheet {
	return xlsxSheet{
		Name: "Statement",
		Rows: [][]xlsxCell{
			{{Kind: "shared", Value: "Transaction Date"}, {Kind: "shared", Value: "Details"}, {Kind: "shared", Value: "Withdrawals"}, {Kind: "shared", Value: "Deposits"}},
			{{Kind: "shared", Value: "01/03/2026"}, {Kind: "shared", Value: "Coffee Shop"}, {Kind: "number", Value: "4.5"}, {Kind: "blank"}},
			{{Kind: "shared", Value: "01/05/2026"}, {Kind: "shared", Value: "Payroll Deposit"}, {Kind: "blank"}, {Kind: "number", Value: "2000"}},
			{{Kind: "shared", Value: "01/06/2026"}, {Kind: "shared", Value: "Hydro Bill"}, {Kind: "number", Value: "120"}, {Kind: "blank"}},
		},
	}
}

func flippedSignXLSXSheet() xlsxSheet {
	return xlsxSheet{
		Name: "Statement",
		Rows: [][]xlsxCell{
			{{Kind: "shared", Value: "Date"}, {Kind: "shared", Value: "Description"}, {Kind: "shared", Value: "Amount"}, {Kind: "shared", Value: "Balance"}},
			{{Kind: "date", Value: "46082"}, {Kind: "shared", Value: "Groceries"}, {Kind: "number", Value: "50"}, {Kind: "number", Value: "950"}},
			{{Kind: "date", Value: "46083"}, {Kind: "shared", Value: "Fuel"}, {Kind: "number", Value: "40"}, {Kind: "number", Value: "910"}},
			{{Kind: "date", Value: "46084"}, {Kind: "shared", Value: "Refund"}, {Kind: "number", Value: "-25"}, {Kind: "number", Value: "935"}},
		},
	}
}

func blankColumnsXLSXSheet() xlsxSheet {
	return xlsxSheet{
		Name: "Statement",
		Rows: [][]xlsxCell{
			{{Kind: "shared", Value: "Date"}, {Kind: "blank"}, {Kind: "shared", Value: "Description"}, {Kind: "shared", Value: "Amount"}},
			{{Kind: "date", Value: "46027"}, {Kind: "blank"}, {Kind: "shared", Value: "COFFEE"}, {Kind: "number", Value: "-4.5"}},
		},
	}
}

func writeXLSXFixtures() error {
	fixtures := []struct {
		name  string
		sheet xlsxSheet
	}{
		{"single_signed.xlsx", singleSignedXLSXSheet()},
		{"debit_credit.xlsx", debitCreditXLSXSheet()},
		{"blank_columns.xlsx", blankColumnsXLSXSheet()},
		{"flipped_sign.xlsx", flippedSignXLSXSheet()},
	}
	for _, fixture := range fixtures {
		body, err := buildWorkbook(false, []xlsxSheet{fixture.sheet})
		if err != nil {
			return err
		}
		path := filepath.Join("testdata", fixture.name)
		if err := os.WriteFile(path, body, 0o644); err != nil {
			return err
		}
	}
	return nil
}

type xlsxSheet struct {
	Name string
	Rows [][]xlsxCell
}

type xlsxCell struct {
	Kind  string
	Value string
}

func buildWorkbook(date1904 bool, sheets []xlsxSheet) ([]byte, error) {
	if len(sheets) == 0 {
		return nil, errors.New("no sheets")
	}
	shared := make([]string, 0)
	sharedIndex := make(map[string]int)
	intern := func(value string) int {
		if idx, ok := sharedIndex[value]; ok {
			return idx
		}
		idx := len(shared)
		shared = append(shared, value)
		sharedIndex[value] = idx
		return idx
	}

	var sheetParts []zipPart
	var sheetXML strings.Builder
	var rels strings.Builder
	rels.WriteString(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>`)
	rels.WriteString(`<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">`)
	sheetXML.WriteString(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>`)
	sheetXML.WriteString(`<workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships">`)
	if date1904 {
		sheetXML.WriteString(`<workbookPr date1904="1"/>`)
	}
	sheetXML.WriteString(`<sheets>`)

	for i, sheet := range sheets {
		name := sheet.Name
		if name == "" {
			name = "Sheet" + strconv.Itoa(i+1)
		}
		rid := "rId" + strconv.Itoa(i+1)
		fmt.Fprintf(&sheetXML, `<sheet name="%s" sheetId="%d" r:id="%s"/>`, xmlText(name), i+1, rid)
		target := fmt.Sprintf("worksheets/sheet%d.xml", i+1)
		fmt.Fprintf(&rels, `<Relationship Id="%s" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="%s"/>`, rid, target)

		var body strings.Builder
		body.WriteString(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>`)
		body.WriteString(`<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheetData>`)
		for r, row := range sheet.Rows {
			rowNum := r + 1
			fmt.Fprintf(&body, `<row r="%d">`, rowNum)
			for c, cell := range row {
				if cell.Kind == "blank" || (cell.Kind == "" && cell.Value == "") {
					continue
				}
				ref := xlsxColName(c+1) + strconv.Itoa(rowNum)
				switch cell.Kind {
				case "shared", "":
					fmt.Fprintf(&body, `<c r="%s" t="s"><v>%d</v></c>`, ref, intern(cell.Value))
				case "number":
					fmt.Fprintf(&body, `<c r="%s"><v>%s</v></c>`, ref, xmlText(cell.Value))
				case "date":
					fmt.Fprintf(&body, `<c r="%s" s="1"><v>%s</v></c>`, ref, xmlText(cell.Value))
				case "inline":
					fmt.Fprintf(&body, `<c r="%s" t="inlineStr"><is><t>%s</t></is></c>`, ref, xmlText(cell.Value))
				case "bool":
					fmt.Fprintf(&body, `<c r="%s" t="b"><v>%s</v></c>`, ref, xmlText(cell.Value))
				case "formula":
					fmt.Fprintf(&body, `<c r="%s"><f>1+1</f><v>%s</v></c>`, ref, xmlText(cell.Value))
				case "iso":
					fmt.Fprintf(&body, `<c r="%s" t="d"><v>%s</v></c>`, ref, xmlText(cell.Value))
				default:
					return nil, fmt.Errorf("unknown cell kind %q", cell.Kind)
				}
			}
			body.WriteString(`</row>`)
		}
		body.WriteString(`</sheetData></worksheet>`)
		sheetParts = append(sheetParts, zipPart{name: "xl/" + target, body: body.String()})
	}
	sheetXML.WriteString(`</sheets></workbook>`)
	rels.WriteString(`</Relationships>`)

	var sst strings.Builder
	sst.WriteString(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>`)
	fmt.Fprintf(&sst, `<sst xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" count="%d" uniqueCount="%d">`, len(shared), len(shared))
	for _, value := range shared {
		fmt.Fprintf(&sst, `<si><t>%s</t></si>`, xmlText(value))
	}
	sst.WriteString(`</sst>`)

	styles := `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` +
		`<styleSheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main">` +
		`<cellXfs count="2"><xf numFmtId="0"/><xf numFmtId="14" applyNumberFormat="1"/></cellXfs>` +
		`</styleSheet>`

	parts := []zipPart{
		{name: "[Content_Types].xml", body: contentTypes(len(sheets), len(shared) > 0)},
		{name: "xl/workbook.xml", body: sheetXML.String()},
		{name: "xl/_rels/workbook.xml.rels", body: rels.String()},
		{name: "xl/styles.xml", body: styles},
	}
	if len(shared) > 0 {
		parts = append(parts, zipPart{name: "xl/sharedStrings.xml", body: sst.String()})
	}
	parts = append(parts, sheetParts...)
	return zipParts(parts)
}

func contentTypes(sheets int, shared bool) string {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>`)
	b.WriteString(`<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">`)
	b.WriteString(`<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>`)
	b.WriteString(`<Default Extension="xml" ContentType="application/xml"/>`)
	b.WriteString(`<Override PartName="/xl/workbook.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.sheet.main+xml"/>`)
	b.WriteString(`<Override PartName="/xl/styles.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.styles+xml"/>`)
	if shared {
		b.WriteString(`<Override PartName="/xl/sharedStrings.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.sharedStrings+xml"/>`)
	}
	for i := 1; i <= sheets; i++ {
		fmt.Fprintf(&b, `<Override PartName="/xl/worksheets/sheet%d.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.worksheet+xml"/>`, i)
	}
	b.WriteString(`</Types>`)
	return b.String()
}

type zipPart struct {
	name string
	body string
}

func zipParts(parts []zipPart) ([]byte, error) {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, part := range parts {
		hdr := &zip.FileHeader{Name: part.name, Method: zip.Deflate}
		hdr.Modified = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
		w, err := zw.CreateHeader(hdr)
		if err != nil {
			return nil, err
		}
		if _, err := w.Write([]byte(part.body)); err != nil {
			return nil, err
		}
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func xmlText(value string) string {
	var b bytes.Buffer
	_ = xml.EscapeText(&b, []byte(value))
	return b.String()
}

func xlsxColName(n int) string {
	var b []byte
	for n > 0 {
		n--
		b = append([]byte{byte('A' + n%26)}, b...)
		n /= 26
	}
	return string(b)
}

func inflateSheetXML(rows, width int) string {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?><worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheetData>`)
	payload := strings.Repeat("N", width)
	for r := 1; r <= rows; r++ {
		fmt.Fprintf(&b, `<row r="%d"><c r="A%d" t="inlineStr"><is><t>%s</t></is></c></row>`, r, r, payload)
	}
	b.WriteString(`</sheetData></worksheet>`)
	return b.String()
}
