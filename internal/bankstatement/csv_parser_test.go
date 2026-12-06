package bankstatement

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/text/encoding/unicode"
)

func TestCSVParserSingleSignedFixture(t *testing.T) {
	mgr := NewDefaultManager()
	path := filepath.Join("testdata", "single_signed.csv")

	probe, err := mgr.SniffFile(path, FormatCSV)
	if err != nil {
		t.Fatalf("SniffFile: %v", err)
	}
	if probe.NeedsMapping || probe.DetectedMapping == nil {
		t.Fatalf("expected auto-detected mapping, got %+v", probe)
	}
	if probe.Confidence == nil || *probe.Confidence < 0.9 {
		t.Fatalf("expected high confidence, got %v", probe.Confidence)
	}
	if probe.Delimiter != "," || probe.Encoding != "utf-8" {
		t.Fatalf("unexpected delimiter/encoding: %q / %q", probe.Delimiter, probe.Encoding)
	}
	if probe.SampledRows != 3 || probe.HasMoreRows {
		t.Fatalf("unexpected sniff counts: sampled=%d hasMore=%v", probe.SampledRows, probe.HasMoreRows)
	}

	stmt, err := mgr.ParseFile(path, FormatCSV, ParseOptions{Mapping: probe.DetectedMapping})
	if err != nil {
		t.Fatalf("ParseFile: %v", err)
	}

	if stmt.Count() != 3 {
		t.Fatalf("Count() = %d, want 3", stmt.Count())
	}
	wantAmounts := []int64{-450, 200000, -12000}
	wantBalances := []int64{99550, 299550, 287550}
	for i := range wantAmounts {
		if stmt.Transactions[i].AmountCents != wantAmounts[i] {
			t.Errorf("txn[%d].AmountCents = %d, want %d", i, stmt.Transactions[i].AmountCents, wantAmounts[i])
		}
		if stmt.Transactions[i].BalanceCents == nil || *stmt.Transactions[i].BalanceCents != wantBalances[i] {
			t.Errorf("txn[%d].BalanceCents = %v, want %d", i, stmt.Transactions[i].BalanceCents, wantBalances[i])
		}
	}
	if stmt.BeginDate != "2026-01-03" || stmt.EndDate != "2026-01-06" {
		t.Errorf("period = %s..%s, want 2026-01-03..2026-01-06", stmt.BeginDate, stmt.EndDate)
	}
	if stmt.EndBalanceCents == nil || *stmt.EndBalanceCents != 287550 {
		t.Errorf("EndBalanceCents = %v, want 287550", stmt.EndBalanceCents)
	}
	if stmt.Meta.Parser != "tabular" || stmt.Meta.Format != FormatCSV || stmt.Meta.AIUsed {
		t.Errorf("unexpected meta: %+v", stmt.Meta)
	}
}

func TestCSVParserDebitCreditFixtureAndAmbiguity(t *testing.T) {
	mgr := NewDefaultManager()
	path := filepath.Join("testdata", "debit_credit.csv")

	probe, err := mgr.SniffFile(path, FormatCSV)
	if err != nil {
		t.Fatalf("SniffFile: %v", err)
	}
	if !probe.DateFormatAmbiguous {
		t.Fatal("expected DateFormatAmbiguous = true for 01/03..01/06/2026")
	}

	stmt, err := mgr.ParseFile(path, FormatCSV, ParseOptions{})
	if err != nil {
		t.Fatalf("ParseFile: %v", err)
	}
	if stmt.Meta.AmountMode != AmountModeDebitCredit {
		t.Fatalf("AmountMode = %q, want %q", stmt.Meta.AmountMode, AmountModeDebitCredit)
	}
	if !stmt.Meta.DateFormatAmbiguous {
		t.Error("expected Meta.DateFormatAmbiguous = true")
	}
	want := []int64{-450, 200000, -12000}
	for i, w := range want {
		if stmt.Transactions[i].AmountCents != w {
			t.Errorf("txn[%d].AmountCents = %d, want %d", i, stmt.Transactions[i].AmountCents, w)
		}
	}
	if stmt.EndBalanceCents != nil {
		t.Errorf("expected nil EndBalanceCents when no balance column, got %d", *stmt.EndBalanceCents)
	}
}

func TestCSVParserFlippedSignChronologicalAndReverseChronological(t *testing.T) {
	mgr := NewDefaultManager()

	// Chronological fixture matching Laravel TabularStatementParserTest.
	stmt, err := mgr.ParseFile(filepath.Join("testdata", "flipped_sign.csv"), FormatCSV, ParseOptions{})
	if err != nil {
		t.Fatalf("ParseFile: %v", err)
	}
	if !stmt.Meta.FlipSign {
		t.Fatal("expected FlipSign = true on chronological falling-balance CSV")
	}
	if stmt.Transactions[0].AmountCents != -5000 || stmt.Transactions[1].AmountCents != -4000 || stmt.Transactions[2].AmountCents != 2500 {
		t.Fatalf("unexpected chronological flipped amounts: %+v", stmt.Transactions)
	}

	// Reverse-chronological (newest first) flipped-sign CSV.
	revFlipped := strings.Join([]string{
		"Date,Description,Amount,Balance",
		"2026-03-03,Refund,-25.00,935.00",
		"2026-03-02,Fuel,40.00,910.00",
		"2026-03-01,Groceries,50.00,950.00",
	}, "\n")
	revStmt, err := mgr.Parse(strings.NewReader(revFlipped), FormatCSV, ParseOptions{})
	if err != nil {
		t.Fatalf("Parse reverse flipped: %v", err)
	}
	if !revStmt.Meta.FlipSign {
		t.Fatal("expected FlipSign = true on reverse-chronological flipped CSV")
	}
	if revStmt.Transactions[0].AmountCents != 2500 || revStmt.Transactions[2].AmountCents != -5000 {
		t.Fatalf("unexpected reverse flipped amounts: %+v", revStmt.Transactions)
	}
	if revStmt.EndDate != "2026-03-03" || revStmt.EndBalanceCents == nil || *revStmt.EndBalanceCents != 93500 {
		t.Fatalf("expected latest date 2026-03-03 closing balance 93500, got date=%s bal=%v", revStmt.EndDate, revStmt.EndBalanceCents)
	}

	// Reverse-chronological normal-sign CSV must NOT flip.
	revNormal := strings.Join([]string{
		"Date,Description,Amount,Balance",
		"2026-03-03,Refund,25.00,935.00",
		"2026-03-02,Fuel,-40.00,910.00",
		"2026-03-01,Groceries,-50.00,950.00",
	}, "\n")
	revNormStmt, err := mgr.Parse(strings.NewReader(revNormal), FormatCSV, ParseOptions{})
	if err != nil {
		t.Fatalf("Parse reverse normal: %v", err)
	}
	if revNormStmt.Meta.FlipSign {
		t.Fatal("expected FlipSign = false on reverse-chronological normal-sign CSV")
	}
}

func TestCSVParserEUSemicolonCheckNumbersAndZeroBalance(t *testing.T) {
	mgr := NewDefaultManager()
	stmt, err := mgr.ParseFile(filepath.Join("testdata", "eu_semicolon.csv"), FormatCSV, ParseOptions{})
	if err != nil {
		t.Fatalf("ParseFile eu_semicolon.csv: %v", err)
	}
	if stmt.Meta.Delimiter != ";" || stmt.Meta.DecimalSeparator != "," || stmt.Meta.DateFormat != "d/m/Y" {
		t.Fatalf("unexpected EU meta: %+v", stmt.Meta)
	}
	if stmt.Count() != 3 {
		t.Fatalf("Count() = %d, want 3", stmt.Count())
	}
	if stmt.Transactions[0].Date != "2026-01-15" || stmt.Transactions[0].AmountCents != -123456 || stmt.Transactions[0].CheckNumber != "1042" {
		t.Fatalf("unexpected txn[0]: %+v", stmt.Transactions[0])
	}
	if stmt.Transactions[2].AmountCents != -1525 || stmt.EndBalanceCents == nil || *stmt.EndBalanceCents != 1125019 {
		t.Fatalf("unexpected txn[2] / end balance: %+v / %v", stmt.Transactions[2], stmt.EndBalanceCents)
	}

	// Explicit $0.00 closing balance must be preserved as non-nil &0.
	zeroCSV := "Date,Description,Amount,Balance\n2026-01-05,Closeout,-50.00,0.00\n"
	zeroStmt, err := mgr.Parse(strings.NewReader(zeroCSV), FormatCSV, ParseOptions{})
	if err != nil {
		t.Fatalf("Parse zero balance: %v", err)
	}
	if zeroStmt.EndBalanceCents == nil || *zeroStmt.EndBalanceCents != 0 {
		t.Fatalf("EndBalanceCents = %v, want non-nil 0", zeroStmt.EndBalanceCents)
	}
}

func TestCSVParserSkipsJunkRowsWithDiagnostics(t *testing.T) {
	csvData := strings.Join([]string{
		"Date,Description,Amount",
		"not a date,opening balance,",
		"2026-02-01,Rent,-1500.00",
		"2026-02-02,Missing amount,",
		"2026-02-03,Overflow,999999999999999.00",
		"Total,,−1500.00",
	}, "\n")

	stmt, err := NewDefaultManager().Parse(strings.NewReader(csvData), FormatCSV, ParseOptions{})
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if stmt.Count() != 1 || stmt.Transactions[0].Description != "Rent" || stmt.Transactions[0].AmountCents != -150000 {
		t.Fatalf("unexpected transactions: %+v", stmt.Transactions)
	}
	if stmt.Meta.RowsSkipped != 4 {
		t.Fatalf("RowsSkipped = %d, want 4", stmt.Meta.RowsSkipped)
	}
	wantCodes := []string{"invalid_date", "missing_amount", "amount_out_of_range", "invalid_date"}
	if len(stmt.Meta.Diagnostics) != len(wantCodes) {
		t.Fatalf("Diagnostics = %+v, want %d entries", stmt.Meta.Diagnostics, len(wantCodes))
	}
	for i, code := range wantCodes {
		if stmt.Meta.Diagnostics[i].Code != code {
			t.Errorf("Diagnostics[%d].Code = %q, want %q", i, stmt.Meta.Diagnostics[i].Code, code)
		}
		if stmt.Meta.Diagnostics[i].Row <= 1 {
			t.Errorf("Diagnostics[%d].Row = %d, expected > 1", i, stmt.Meta.Diagnostics[i].Row)
		}
	}
}

func TestCSVParserUnrecognizedHeadersManualMappingAndJSONRoundTrip(t *testing.T) {
	csvData := "Col1,Col2,Col3,Col4\n2026-01-05,Payroll,Direct Deposit,2000.00\n"
	mgr := NewDefaultManager()

	probe, err := mgr.Sniff(strings.NewReader(csvData), FormatCSV)
	if err != nil {
		t.Fatalf("Sniff: %v", err)
	}
	if !probe.NeedsMapping || probe.DetectedMapping != nil {
		t.Fatalf("expected NeedsMapping=true, got %+v", probe)
	}
	if _, err := mgr.Parse(strings.NewReader(csvData), FormatCSV, ParseOptions{}); !errors.Is(err, ErrMappingRequired) {
		t.Fatalf("Parse without mapping err = %v, want ErrMappingRequired", err)
	}

	// Unmarshal Laravel nullable JSON mapping with multiple description columns.
	rawJSON := `{
		"amountMode": "single",
		"dateColumn": "Col1",
		"descriptionColumns": ["Col2", "", "Col3"],
		"amountColumn": "Col4",
		"debitColumn": null,
		"creditColumn": null,
		"balanceColumn": null,
		"checkNumberColumn": null,
		"dateFormat": "Y-m-d",
		"decimalSeparator": ".",
		"flipSign": false
	}`
	var mapping ColumnMapping
	if err := json.Unmarshal([]byte(rawJSON), &mapping); err != nil {
		t.Fatalf("UnmarshalJSON ColumnMapping: %v", err)
	}
	if !mapping.IsComplete() || len(mapping.DescriptionColumns) != 2 {
		t.Fatalf("unexpected unmarshaled mapping: %+v", mapping)
	}

	stmt, err := mgr.Parse(strings.NewReader(csvData), FormatCSV, ParseOptions{Mapping: &mapping})
	if err != nil {
		t.Fatalf("Parse with explicit mapping: %v", err)
	}
	if stmt.Count() != 1 || stmt.Transactions[0].Description != "Payroll — Direct Deposit" || stmt.Transactions[0].AmountCents != 200000 {
		t.Fatalf("unexpected mapped txn: %+v", stmt.Transactions)
	}
}

func TestCSVParserEncodingsDuplicateHeadersAndLineEndings(t *testing.T) {
	mgr := NewDefaultManager()

	// 1. UTF-8 BOM + CRLF + duplicate/blank headers.
	bomCSV := "\xEF\xBB\xBFDate,,Amount,Amount\r\n2026-01-05,Ignored,-10.00,99.00\r\n"
	probe, err := mgr.Sniff(strings.NewReader(bomCSV), FormatCSV)
	if err != nil {
		t.Fatalf("Sniff BOM: %v", err)
	}
	if probe.Encoding != "utf-8-bom" {
		t.Errorf("Encoding = %q, want utf-8-bom", probe.Encoding)
	}
	wantHeaders := []string{"Date", "column_2", "Amount", "Amount (2)"}
	if strings.Join(probe.Headers, "|") != strings.Join(wantHeaders, "|") {
		t.Errorf("Headers = %v, want %v", probe.Headers, wantHeaders)
	}

	// 2. Windows-1252 high byte (0xE9 = é) + legacy CR-only line endings.
	win1252 := append([]byte("Date,Description,Amount\r2026-01-05,CAF"), 0xC9)
	win1252 = append(win1252, []byte(" MONTREAL,-12.50\r")...)
	stmtWin, err := mgr.Parse(bytes.NewReader(win1252), FormatCSV, ParseOptions{})
	if err != nil {
		t.Fatalf("Parse Windows-1252: %v", err)
	}
	if stmtWin.Meta.Encoding != "windows-1252" {
		t.Errorf("Encoding = %q, want windows-1252", stmtWin.Meta.Encoding)
	}
	if stmtWin.Count() != 1 || stmtWin.Transactions[0].Description != "CAFÉ MONTREAL" {
		t.Fatalf("unexpected Windows-1252 txn: %+v", stmtWin.Transactions)
	}

	// 3. UTF-16 LE BOM + tab delimiter (Excel Unicode Text export).
	utf16Text := "Date\tDescription\tAmount\r\n2026-01-05\tCaf\u00e9\t-8.25\r\n"
	utf16Bytes, err := unicode.UTF16(unicode.LittleEndian, unicode.UseBOM).NewEncoder().Bytes([]byte(utf16Text))
	if err != nil {
		t.Fatalf("encode utf-16le: %v", err)
	}
	stmtU16, err := mgr.Parse(bytes.NewReader(utf16Bytes), FormatCSV, ParseOptions{})
	if err != nil {
		t.Fatalf("Parse UTF-16LE: %v", err)
	}
	if stmtU16.Meta.Encoding != "utf-16le" || stmtU16.Meta.Delimiter != "\t" {
		t.Errorf("UTF-16LE meta = encoding:%q delim:%q", stmtU16.Meta.Encoding, stmtU16.Meta.Delimiter)
	}
	if stmtU16.Count() != 1 || stmtU16.Transactions[0].Description != "Café" || stmtU16.Transactions[0].AmountCents != -825 {
		t.Fatalf("unexpected UTF-16LE txn: %+v", stmtU16.Transactions)
	}

	// 4. Binary NUL bytes must be rejected with ErrBinaryContent.
	binaryFakeCSV := []byte("PK\x03\x04\x00\x00fake-xlsx-renamed-to-csv")
	if _, err := mgr.Parse(bytes.NewReader(binaryFakeCSV), FormatCSV, ParseOptions{}); !errors.Is(err, ErrBinaryContent) {
		t.Fatalf("binary CSV err = %v, want ErrBinaryContent", err)
	}
}

func TestCSVParserPaginationRangeMetadataAndResourceBounds(t *testing.T) {
	// Build a 30-row CSV to test Sniff window (25 sampled, 10 preview, HasMoreRows=true)
	// and ParsedStatement.Paginate().
	var buf strings.Builder
	buf.WriteString("Date,Description,Amount\n")
	for day := 1; day <= 30; day++ {
		fmt.Fprintf(&buf, "2026-01-%02d,Item %02d,-%d.00\n", day, day, day)
	}
	payload := buf.String()

	mgr := NewDefaultManager()
	probe, err := mgr.Sniff(strings.NewReader(payload), FormatCSV)
	if err != nil {
		t.Fatalf("Sniff 30 rows: %v", err)
	}
	if probe.SampledRows != DefaultSniffRows || len(probe.SampleRows) != DefaultSampleRows || !probe.HasMoreRows {
		t.Fatalf("unexpected sniff window: sampled=%d sampleLen=%d hasMore=%v", probe.SampledRows, len(probe.SampleRows), probe.HasMoreRows)
	}

	stmt, err := mgr.Parse(strings.NewReader(payload), FormatCSV, ParseOptions{})
	if err != nil {
		t.Fatalf("Parse 30 rows: %v", err)
	}

	page, err := stmt.Paginate(PageOptions{
		Offset:   2,
		Limit:    3,
		FromDate: "2026-01-10",
		ToDate:   "2026-01-20",
	})
	if err != nil {
		t.Fatalf("Paginate: %v", err)
	}
	if page.Total != 11 || len(page.Items) != 3 || !page.HasMore || page.NextOffset != 5 {
		t.Fatalf("unexpected page: %+v", page)
	}
	if page.RangeBeginDate != "2026-01-10" || page.RangeEndDate != "2026-01-20" {
		t.Fatalf("unexpected page range: %s..%s", page.RangeBeginDate, page.RangeEndDate)
	}
	if page.Items[0].Date != "2026-01-12" || page.Items[2].Date != "2026-01-14" {
		t.Fatalf("unexpected page items: %+v", page.Items)
	}

	if _, err := stmt.Paginate(PageOptions{FromDate: "2026-01-20", ToDate: "2026-01-10"}); !errors.Is(err, ErrInvalidPageOptions) {
		t.Fatalf("inverted range err = %v, want ErrInvalidPageOptions", err)
	}

	// Resource bounds: MaxBytes, MaxRows, MaxColumns, MaxCellBytes, MaxTransactions.
	if _, err := mgr.Parse(strings.NewReader(payload), FormatCSV, ParseOptions{Limits: Limits{MaxBytes: 64}}); !errors.Is(err, ErrFileTooLarge) {
		t.Fatalf("MaxBytes err = %v, want ErrFileTooLarge", err)
	}
	if _, err := mgr.Parse(strings.NewReader(payload), FormatCSV, ParseOptions{Limits: Limits{MaxRows: 10}}); !errors.Is(err, ErrTooManyRows) {
		t.Fatalf("MaxRows err = %v, want ErrTooManyRows", err)
	}
	if _, err := mgr.Parse(strings.NewReader(payload), FormatCSV, ParseOptions{Limits: Limits{MaxColumns: 2}}); !errors.Is(err, ErrTooManyColumns) {
		t.Fatalf("MaxColumns err = %v, want ErrTooManyColumns", err)
	}
	if _, err := mgr.Parse(strings.NewReader(payload), FormatCSV, ParseOptions{Limits: Limits{MaxCellBytes: 5}}); !errors.Is(err, ErrFieldTooLarge) {
		t.Fatalf("MaxCellBytes err = %v, want ErrFieldTooLarge", err)
	}
	if _, err := mgr.Parse(strings.NewReader(payload), FormatCSV, ParseOptions{Limits: Limits{MaxTransactions: 5}}); !errors.Is(err, ErrTooManyTransactions) {
		t.Fatalf("MaxTransactions err = %v, want ErrTooManyTransactions", err)
	}
}
