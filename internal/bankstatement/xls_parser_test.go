package bankstatement

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func readXSLLegacyFixture(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatalf("read legacy xls fixture %s: %v", name, err)
	}
	return data
}

func TestXLSParserSingleSignedFirstSheetOnly(t *testing.T) {
	book := readXSLLegacyFixture(t, "legacy_single_signed.xls")
	mgr := NewDefaultManager()

	probe, err := mgr.Sniff(bytes.NewReader(book), FormatXLSX)
	if err != nil {
		t.Fatalf("Sniff legacy xls: %v", err)
	}
	if probe.NeedsMapping || probe.DetectedMapping == nil {
		t.Fatalf("expected auto-detected mapping, got %+v", probe)
	}
	wantHeaders := []string{"Date", "Description", "Amount", "Balance"}
	if strings.Join(probe.Headers, "|") != strings.Join(wantHeaders, "|") {
		t.Fatalf("headers = %v, want %v", probe.Headers, wantHeaders)
	}
	if probe.HeaderSignature != HeaderSignature(wantHeaders) {
		t.Fatal("legacy xls header signature drifted from the CSV/XLSX path")
	}

	stmt, err := mgr.Parse(bytes.NewReader(book), FormatXLSX, ParseOptions{Mapping: probe.DetectedMapping})
	if err != nil {
		t.Fatalf("Parse legacy xls: %v", err)
	}
	if stmt.Count() != 3 {
		t.Fatalf("transaction count = %d, want 3 (second sheet must be ignored)", stmt.Count())
	}
	wantAmounts := []int64{-450, 200000, -12000}
	wantBalances := []int64{99550, 299550, 287550}
	wantDates := []string{"2026-01-03", "2026-01-05", "2026-01-06"}
	for i := range wantAmounts {
		txn := stmt.Transactions[i]
		if txn.Date != wantDates[i] || txn.AmountCents != wantAmounts[i] {
			t.Errorf("txn[%d] = %s %d, want %s %d", i, txn.Date, txn.AmountCents, wantDates[i], wantAmounts[i])
		}
		if txn.BalanceCents == nil || *txn.BalanceCents != wantBalances[i] {
			t.Errorf("txn[%d] balance = %v, want %d", i, txn.BalanceCents, wantBalances[i])
		}
	}
	if stmt.BeginDate != "2026-01-03" || stmt.EndDate != "2026-01-06" {
		t.Fatalf("period = %s..%s", stmt.BeginDate, stmt.EndDate)
	}
	if stmt.EndBalanceCents == nil || *stmt.EndBalanceCents != 287550 {
		t.Fatalf("closing balance = %v, want 287550", stmt.EndBalanceCents)
	}
	for _, txn := range stmt.Transactions {
		if txn.Description == "DECOY" {
			t.Fatal("second worksheet leaked into the parsed statement")
		}
	}
}

func TestXLSParserDebitCreditBlankCells(t *testing.T) {
	book := readXSLLegacyFixture(t, "legacy_debit_credit.xls")
	mgr := NewDefaultManager()

	stmt, err := mgr.Parse(bytes.NewReader(book), FormatXLSX, ParseOptions{})
	if err != nil {
		t.Fatalf("Parse legacy debit/credit: %v", err)
	}
	if stmt.Meta.AmountMode != AmountModeDebitCredit {
		t.Fatalf("amount mode = %q, want %q", stmt.Meta.AmountMode, AmountModeDebitCredit)
	}
	want := []int64{-450, 200000, -12000}
	if len(stmt.Transactions) != len(want) {
		t.Fatalf("transaction count = %d, want %d", len(stmt.Transactions), len(want))
	}
	for i, amount := range want {
		if stmt.Transactions[i].AmountCents != amount {
			t.Errorf("txn[%d].AmountCents = %d, want %d", i, stmt.Transactions[i].AmountCents, amount)
		}
	}
	if stmt.Transactions[0].Raw["Deposits"] != "" || stmt.Transactions[1].Raw["Withdrawals"] != "" {
		t.Fatalf("blank debit/credit cells shifted: %#v / %#v", stmt.Transactions[0].Raw, stmt.Transactions[1].Raw)
	}
	if stmt.EndBalanceCents == nil || *stmt.EndBalanceCents != 287550 {
		t.Fatalf("closing balance = %v, want 287550", stmt.EndBalanceCents)
	}
}

func TestXLSParserMalformedAndLegacyVersions(t *testing.T) {
	mgr := NewDefaultManager()

	ole := append([]byte{0xD0, 0xCF, 0x11, 0xE0, 0xA1, 0xB1, 0x1A, 0xE1}, bytes.Repeat([]byte{0}, 64)...)
	if _, err := mgr.Parse(bytes.NewReader(ole), FormatXLSX, ParseOptions{}); !errors.Is(err, ErrMalformedWorkbook) {
		t.Fatalf("truncated OLE err = %v, want ErrMalformedWorkbook", err)
	}
	if _, err := mgr.Parse(strings.NewReader("not a workbook"), FormatXLSX, ParseOptions{}); !errors.Is(err, ErrMalformedWorkbook) {
		t.Fatalf("plain text err = %v, want ErrMalformedWorkbook", err)
	}
}

func TestDecodeRKNumbers(t *testing.T) {
	cases := []struct {
		rk   uint32
		want float64
	}{
		{rk: 0xFFFFFFFE, want: -1},
		{rk: 0x00000006, want: 1},
		{rk: 0x00000007, want: 0.01},
		{rk: 0xFFFFFFFF, want: -0.01},
	}
	for _, tc := range cases {
		if got := decodeRK(tc.rk); got != tc.want {
			t.Errorf("decodeRK(%#x) = %v, want %v", tc.rk, got, tc.want)
		}
	}
}

func biffTestRecord(id uint16, data []byte) []byte {
	out := make([]byte, 4+len(data))
	out[0] = byte(id)
	out[1] = byte(id >> 8)
	out[2] = byte(len(data))
	out[3] = byte(len(data) >> 8)
	copy(out[4:], data)
	return out
}

func TestBIFFEncryptionAndOldVersionRejected(t *testing.T) {
	bof := biffTestRecord(biffRecordBOF, []byte{0x00, 0x06, 0x10, 0x00, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0})

	encrypted := append([]byte{}, bof...)
	encrypted = append(encrypted, biffTestRecord(biffRecordFILEPASS, []byte{0x01, 0x00, 0x01, 0x00})...)
	encrypted = append(encrypted, biffTestRecord(biffRecordEOF, nil)...)
	if _, err := readBIFFGlobals(encrypted, DefaultLimits()); !errors.Is(err, ErrEncryptedWorkbook) {
		t.Fatalf("FILEPASS err = %v, want ErrEncryptedWorkbook", err)
	}

	oldBOF := biffTestRecord(biffRecordBOF, []byte{0x00, 0x05, 0x10, 0x00, 0, 0, 0, 0})
	if _, err := readBIFFGlobals(oldBOF, DefaultLimits()); !errors.Is(err, ErrLegacyXLS) {
		t.Fatalf("BIFF5 err = %v, want ErrLegacyXLS", err)
	}
}
