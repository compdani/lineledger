package bankstatement

import (
	"bytes"
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

func TestOFXParserSGMLFixture(t *testing.T) {
	mgr := NewDefaultManager()
	path := filepath.Join("testdata", "bank_sgml.ofx")

	probe, err := mgr.SniffFile(path, FormatOFX)
	if err != nil {
		t.Fatalf("SniffFile: %v", err)
	}
	if probe.NeedsMapping {
		t.Fatal("OFX must never require column mapping")
	}
	if probe.BeginDate != "2026-01-01" || probe.EndDate != "2026-01-31" || probe.EndBalanceCents == nil || *probe.EndBalanceCents != 187550 {
		t.Fatalf("unexpected OFX probe: %+v", probe)
	}

	stmt, err := mgr.ParseFile(path, FormatOFX, ParseOptions{})
	if err != nil {
		t.Fatalf("ParseFile: %v", err)
	}
	if stmt.Count() != 3 {
		t.Fatalf("Count() = %d, want 3", stmt.Count())
	}

	if stmt.Transactions[0].AmountCents != 200000 || stmt.Transactions[0].ExternalID != "FIT-1" ||
		stmt.Transactions[0].Date != "2026-01-05" || stmt.Transactions[0].Description != "PAYROLL DEPOSIT" {
		t.Errorf("unexpected txn[0]: %+v", stmt.Transactions[0])
	}
	if stmt.Transactions[1].AmountCents != -12000 || stmt.Transactions[1].ExternalID != "FIT-2" ||
		stmt.Transactions[1].Description != "HYDRO BILL PYMT" {
		t.Errorf("unexpected txn[1]: %+v", stmt.Transactions[1])
	}
	if stmt.Transactions[2].AmountCents != -450 || stmt.Transactions[2].ExternalID != "FIT-3" ||
		stmt.Transactions[2].Description != "COFFEE" {
		t.Errorf("unexpected txn[2]: %+v", stmt.Transactions[2])
	}

	if stmt.BeginDate != "2026-01-01" || stmt.EndDate != "2026-01-31" || stmt.Currency != "CAD" {
		t.Errorf("unexpected statement header: begin=%s end=%s cur=%s", stmt.BeginDate, stmt.EndDate, stmt.Currency)
	}
	if stmt.EndBalanceCents == nil || *stmt.EndBalanceCents != 187550 {
		t.Errorf("EndBalanceCents = %v, want 187550", stmt.EndBalanceCents)
	}
	if stmt.Meta.OFXDialect != "sgml" || stmt.Meta.OFXVersion != "102" || stmt.Meta.BankID != "900" ||
		stmt.Meta.AccountType != "CHECKING" || stmt.Meta.AccountIDLast4 != "6789" {
		t.Errorf("unexpected OFX meta: %+v", stmt.Meta)
	}
}

func TestOFXParserXMLFixture(t *testing.T) {
	mgr := NewDefaultManager()
	stmt, err := mgr.ParseFile(filepath.Join("testdata", "bank_xml.ofx"), FormatOFX, ParseOptions{})
	if err != nil {
		t.Fatalf("ParseFile bank_xml.ofx: %v", err)
	}
	if stmt.Count() != 2 {
		t.Fatalf("Count() = %d, want 2", stmt.Count())
	}
	if stmt.Transactions[0].Date != "2026-02-04" || stmt.Transactions[0].AmountCents != -42575 ||
		stmt.Transactions[0].ExternalID != "XML-FIT-01" || stmt.Transactions[0].CheckNumber != "1088" ||
		stmt.Transactions[0].Description != "AT&T Mobility Monthly Plan & Data" {
		t.Fatalf("unexpected XML txn[0]: %+v", stmt.Transactions[0])
	}
	// DTEND omitted in XML fixture => EndDate falls back to LEDGERBAL DTASOF.
	if stmt.BeginDate != "2026-02-01" || stmt.EndDate != "2026-02-28" || stmt.Currency != "USD" {
		t.Fatalf("unexpected period/currency: %s..%s %s", stmt.BeginDate, stmt.EndDate, stmt.Currency)
	}
	if stmt.EndBalanceCents == nil || *stmt.EndBalanceCents != 458660 {
		t.Fatalf("EndBalanceCents = %v, want 458660", stmt.EndBalanceCents)
	}
	if stmt.Meta.AvailableBalanceCents == nil || *stmt.Meta.AvailableBalanceCents != 450000 {
		t.Fatalf("AvailableBalanceCents = %v, want 450000", stmt.Meta.AvailableBalanceCents)
	}
	if stmt.Meta.OFXDialect != "xml" || stmt.Meta.OFXVersion != "220" || stmt.Meta.AccountType != "SAVINGS" {
		t.Fatalf("unexpected XML meta: %+v", stmt.Meta)
	}
}

func TestOFXParserQFXCreditCardAndQBOWebConnectFixtures(t *testing.T) {
	mgr := NewDefaultManager()

	// QFX credit card feed (<CCSTMTRS>) with explicit $0.00 closing balance.
	qfx, err := mgr.ParseFile(filepath.Join("testdata", "creditcard.qfx"), FormatQFX, ParseOptions{})
	if err != nil {
		t.Fatalf("ParseFile creditcard.qfx: %v", err)
	}
	if qfx.Count() != 2 || qfx.Meta.Format != FormatQFX {
		t.Fatalf("unexpected QFX count/format: %d / %s", qfx.Count(), qfx.Meta.Format)
	}
	if qfx.Transactions[0].AmountCents != -8999 || qfx.Transactions[1].AmountCents != 8999 {
		t.Fatalf("unexpected QFX amounts: %+v", qfx.Transactions)
	}
	if qfx.EndBalanceCents == nil || *qfx.EndBalanceCents != 0 {
		t.Fatalf("QFX EndBalanceCents = %v, want non-nil 0", qfx.EndBalanceCents)
	}
	if qfx.Meta.AccountType != "CREDITCARD" || qfx.Meta.AccountIDLast4 != "4444" || qfx.Meta.IntuitBID != "3000" {
		t.Fatalf("unexpected QFX meta: %+v", qfx.Meta)
	}

	// QBO (QuickBooks Web Connect bank feed).
	qbo, err := mgr.ParseFile(filepath.Join("testdata", "webconnect.qbo"), FormatQBO, ParseOptions{})
	if err != nil {
		t.Fatalf("ParseFile webconnect.qbo: %v", err)
	}
	if qbo.Count() != 2 || qbo.Meta.Format != FormatQBO || qbo.Meta.IntuitBID != "2430" {
		t.Fatalf("unexpected QBO result: count=%d meta=%+v", qbo.Count(), qbo.Meta)
	}
	if qbo.Transactions[0].CheckNumber != "204" || qbo.Transactions[0].ExternalID != "20260405000001" ||
		qbo.Transactions[0].Description != "ACME PROPERTY MGMT APRIL RENT" || qbo.Transactions[0].AmountCents != -150000 {
		t.Fatalf("unexpected QBO txn[0]: %+v", qbo.Transactions[0])
	}
	if qbo.Transactions[1].AmountCents != 345025 || qbo.EndBalanceCents == nil || *qbo.EndBalanceCents != 1245025 {
		t.Fatalf("unexpected QBO txn[1]/balance: %+v / %v", qbo.Transactions[1], qbo.EndBalanceCents)
	}
}

func TestOFXParserEncodingDiagnosticsIsolationAndBounds(t *testing.T) {
	mgr := NewDefaultManager()

	// Windows-1252 QBO payload with French accented name (0xC9 = É) and unclosed STMTTRN
	// immediately followed by LEDGERBAL (must not bleed BALAMT into last transaction).
	rawWin := append(
		[]byte("OFXHEADER:100\r\nDATA:OFXSGML\r\nVERSION:102\r\nCHARSET:1252\r\n\r\n"+
			"<OFX><BANKMSGSRSV1><STMTTRNRS><STMTRS><CURDEF>CAD"+
			"<BANKTRANLIST><DTSTART>20260501<DTEND>20260531"+
			"<STMTTRN><DTPOSTED>20260502<TRNAMT>-75,50<FITID>Q-1<NAME>HYDRO-QU"),
		0xC9,
	)
	rawWin = append(rawWin, []byte("BEC"+
		"<STMTTRN><DTPOSTED>20260503<TRNAMT>-10.00<FITID>Q-1<NAME>DUP FITID"+
		"<STMTTRN><DTPOSTED>20260504<TRNAMT>-5.00<NAME>NO FITID"+
		"<STMTTRN><DTPOSTED>bad-date<TRNAMT>-1.00<FITID>Q-BAD1<NAME>SKIP DATE"+
		"<STMTTRN><DTPOSTED>20260505<TRNAMT>not-money<FITID>Q-BAD2<NAME>SKIP AMT"+
		"</BANKTRANLIST><LEDGERBAL><BALAMT>500.00<DTASOF>20260531</LEDGERBAL>"+
		"</STMTRS></STMTTRNRS></BANKMSGSRSV1></OFX>")...)

	stmt, err := mgr.Parse(bytes.NewReader(rawWin), FormatQBO, ParseOptions{})
	if err != nil {
		t.Fatalf("Parse QBO Windows-1252: %v", err)
	}
	if stmt.Meta.Encoding != "windows-1252" {
		t.Errorf("Encoding = %q, want windows-1252", stmt.Meta.Encoding)
	}
	if stmt.Count() != 3 {
		t.Fatalf("Count() = %d, want 3 valid transactions", stmt.Count())
	}
	if stmt.Transactions[0].Description != "HYDRO-QUÉBEC" || stmt.Transactions[0].AmountCents != -7550 {
		t.Fatalf("unexpected accented/comma-decimal txn[0]: %+v", stmt.Transactions[0])
	}
	if stmt.Meta.RowsSkipped != 2 {
		t.Errorf("RowsSkipped = %d, want 2", stmt.Meta.RowsSkipped)
	}
	if stmt.EndBalanceCents == nil || *stmt.EndBalanceCents != 50000 {
		t.Errorf("EndBalanceCents = %v, want 50000", stmt.EndBalanceCents)
	}

	codes := make(map[string]bool)
	for _, d := range stmt.Meta.Diagnostics {
		codes[d.Code] = true
	}
	for _, wantCode := range []string{"duplicate_fitid", "missing_fitid", "invalid_date", "invalid_amount"} {
		if !codes[wantCode] {
			t.Errorf("expected diagnostic %q in %+v", wantCode, stmt.Meta.Diagnostics)
		}
	}

	// Non-OFX text yields empty statement + missing_ofx_root diagnostic (never panics).
	garbage, err := mgr.Parse(strings.NewReader("not really ofx"), FormatOFX, ParseOptions{})
	if err != nil {
		t.Fatalf("Parse non-OFX: %v", err)
	}
	if garbage.Count() != 0 || len(garbage.Meta.Diagnostics) == 0 || garbage.Meta.Diagnostics[0].Code != "missing_ofx_root" {
		t.Fatalf("expected missing_ofx_root diagnostic, got %+v", garbage.Meta.Diagnostics)
	}

	// Resource bounds on OFX.
	if _, err := mgr.Parse(bytes.NewReader(rawWin), FormatQBO, ParseOptions{Limits: Limits{MaxBytes: 50}}); !errors.Is(err, ErrFileTooLarge) {
		t.Fatalf("OFX MaxBytes err = %v, want ErrFileTooLarge", err)
	}
	if _, err := mgr.Parse(bytes.NewReader(rawWin), FormatQBO, ParseOptions{Limits: Limits{MaxTransactions: 2}}); !errors.Is(err, ErrTooManyTransactions) {
		t.Fatalf("OFX MaxTransactions err = %v, want ErrTooManyTransactions", err)
	}
	if _, err := mgr.Parse(bytes.NewReader(rawWin), FormatQBO, ParseOptions{Limits: Limits{MaxCellBytes: 4}}); !errors.Is(err, ErrFieldTooLarge) {
		t.Fatalf("OFX MaxCellBytes err = %v, want ErrFieldTooLarge", err)
	}
	if _, err := mgr.Parse(bytes.NewReader([]byte("%PDF-1.7\x00binary")), FormatOFX, ParseOptions{}); !errors.Is(err, ErrBinaryContent) {
		t.Fatalf("OFX binary err = %v, want ErrBinaryContent", err)
	}
}
