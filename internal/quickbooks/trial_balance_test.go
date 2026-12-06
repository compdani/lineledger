package quickbooks

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestParseTrialBalanceFixture(t *testing.T) {
	got, err := ParseTrialBalance(fixture(t, "opening-balance/trial-balance.csv"))
	if err != nil {
		t.Fatalf("ParseTrialBalance: %v", err)
	}

	want := []TrialBalanceRow{
		{Row: 2, AccountCode: "8801", DebitCents: 1_200_000, CreditCents: 0, RawDebit: "12000.00"},
		{Row: 3, AccountCode: "1300", DebitCents: 90_000, CreditCents: 0, RawDebit: "900.00"},
		{Row: 4, AccountCode: "8810", DebitCents: 30_000, CreditCents: 0, RawDebit: "300.00"},
		{Row: 5, AccountCode: "6040", DebitCents: 100_000, CreditCents: 0, RawDebit: "1000.00"},
		{Row: 6, AccountCode: "2100", DebitCents: 0, CreditCents: 120_000, RawCredit: "1200.00"},
		{Row: 7, AccountCode: "4000", DebitCents: 0, CreditCents: 1_000_000, RawCredit: "10000.00"},
		{Row: 8, AccountCode: "4900", DebitCents: 0, CreditCents: 0, RawDebit: "0.00", RawCredit: "0.00"},
	}
	if len(got.Rows) != len(want) {
		t.Fatalf("len = %d, want %d\n%#v", len(got.Rows), len(want), got.Rows)
	}
	for i := range want {
		if got.Rows[i] != want[i] {
			t.Fatalf("row %d = %+v, want %+v", i, got.Rows[i], want[i])
		}
	}
}

func TestParseTrialBalanceEdges(t *testing.T) {
	_, err := ParseTrialBalance(strings.NewReader(""))
	if !errors.Is(err, ErrTrialBalanceEmpty) {
		t.Fatalf("empty error = %v", err)
	}

	// The first record encoding/csv returns is the header, including a
	// whitespace-only row. A title row is not scanned past.
	_, err = ParseTrialBalance(strings.NewReader("   \naccount_code,debit,credit\n1000,1.00,\n"))
	if err == nil || !strings.HasPrefix(err.Error(), "CSV is missing required column(s): account_code") {
		t.Fatalf("whitespace header error = %v", err)
	}

	_, err = ParseTrialBalance(strings.NewReader("Trial Balance\naccount_code,debit,credit\n1000,1.00,\n"))
	if err == nil || !strings.HasPrefix(err.Error(), "CSV is missing required column(s): account_code") {
		t.Fatalf("preamble error = %v", err)
	}

	_, err = ParseTrialBalance(strings.NewReader("debit,credit\n1.00,\n"))
	if err == nil || !strings.HasPrefix(err.Error(), "CSV is missing required column(s): account_code") {
		t.Fatalf("missing column error = %v", err)
	}

	if _, err := ParseTrialBalance(nil); err == nil {
		t.Fatal("expected nil reader error")
	}
	if _, err := ParseTrialBalance(nil); errors.Is(err, ErrTrialBalanceEmpty) {
		t.Fatal("nil reader reported as an empty file")
	}

	headerOnly, err := ParseTrialBalance(strings.NewReader("account_code,debit,credit\n"))
	if err != nil || headerOnly.Rows == nil || len(headerOnly.Rows) != 0 {
		t.Fatalf("header only = %+v, err %v", headerOnly, err)
	}

	var encoded bytes.Buffer
	encoded.WriteString("\uFEFFAccount_Code,Debit,Credit\n")
	encoded.Write([]byte{0xC9, 'q', 'u', 'i', 't', 'y'})
	encoded.WriteString(",\" $1,200.50 \",10.00\n")
	got, err := ParseTrialBalance(bytes.NewReader(encoded.Bytes()))
	if err != nil {
		t.Fatalf("encoded: %v", err)
	}
	if len(got.Rows) != 1 {
		t.Fatalf("encoded rows = %#v", got.Rows)
	}
	row := got.Rows[0]
	if row.Row != 2 || row.AccountCode != "Équity" || row.DebitCents != 120_050 || row.CreditCents != 1_000 ||
		row.RawDebit != "$1,200.50" || row.RawCredit != "10.00" {
		t.Fatalf("encoded row = %+v", row)
	}
	if !utf8.ValidString(row.AccountCode) {
		t.Fatalf("account code is not valid UTF-8: %q", row.AccountCode)
	}

	// Both sides are kept for the importer. Blank lines and a row whose header
	// cells are all empty do not consume a row number. A non-numeric amount is
	// 0 and the trimmed text is preserved. A zero balance and a blank account
	// code are not filtered here.
	blank := "" +
		"account_code,debit,credit,note\n" +
		"\n" +
		"1000,abc,xyz\n" +
		",,,\n" +
		",, ,\n" +
		"2000,0.00,0.00\n" +
		",10.00,\n" +
		"3000,\"$1,200.50\",25.00\n" +
		",,,\n"
	got, err = ParseTrialBalance(strings.NewReader(blank))
	if err != nil {
		t.Fatalf("blank lines: %v", err)
	}
	want := []TrialBalanceRow{
		{Row: 2, AccountCode: "1000", DebitCents: 0, CreditCents: 0, RawDebit: "abc", RawCredit: "xyz"},
		{Row: 3, AccountCode: "2000", DebitCents: 0, CreditCents: 0, RawDebit: "0.00", RawCredit: "0.00"},
		{Row: 4, AccountCode: "", DebitCents: 1_000, CreditCents: 0, RawDebit: "10.00"},
		{Row: 5, AccountCode: "3000", DebitCents: 120_050, CreditCents: 2_500, RawDebit: "$1,200.50", RawCredit: "25.00"},
	}
	if len(got.Rows) != len(want) {
		t.Fatalf("len = %d, want %d\n%#v", len(got.Rows), len(want), got.Rows)
	}
	for i := range want {
		if got.Rows[i] != want[i] {
			t.Fatalf("row %d = %+v, want %+v", i, got.Rows[i], want[i])
		}
	}

	// Cells past the header do not keep a row. The last duplicate account_code
	// wins, and a duplicate that clears the only value drops the row.
	pastHeader, err := ParseTrialBalance(strings.NewReader("account_code,debit,credit\n,,,stray\n1000,1.00,\n"))
	if err != nil {
		t.Fatalf("past header: %v", err)
	}
	if len(pastHeader.Rows) != 1 || pastHeader.Rows[0].Row != 2 || pastHeader.Rows[0].AccountCode != "1000" || pastHeader.Rows[0].DebitCents != 100 {
		t.Fatalf("past header rows = %#v", pastHeader.Rows)
	}

	lastWins, err := ParseTrialBalance(strings.NewReader("account_code,debit,account_code\nDROP,5.00,\nOLD,1.00,2000\n"))
	if err != nil {
		t.Fatalf("last wins: %v", err)
	}
	// First data row's last account_code is empty, but debit keeps it.
	// Second row's account code is the last column.
	if len(lastWins.Rows) != 2 ||
		lastWins.Rows[0].AccountCode != "" || lastWins.Rows[0].DebitCents != 500 || lastWins.Rows[0].Row != 2 ||
		lastWins.Rows[1].AccountCode != "2000" || lastWins.Rows[1].DebitCents != 100 || lastWins.Rows[1].Row != 3 {
		t.Fatalf("last wins = %#v", lastWins.Rows)
	}

	cleared, err := ParseTrialBalance(strings.NewReader("account_code,account_code\nDROP,\n1000,1000\n"))
	if err != nil {
		t.Fatalf("cleared duplicate: %v", err)
	}
	if len(cleared.Rows) != 1 || cleared.Rows[0].Row != 2 || cleared.Rows[0].AccountCode != "1000" {
		t.Fatalf("cleared duplicate = %#v", cleared.Rows)
	}

	_, err = ParseTrialBalance(strings.NewReader("account_code,debit,credit\n1000,92233720368547758.08,\n"))
	if err == nil || !strings.Contains(err.Error(), "exceeds int64 cents") {
		t.Fatalf("overflow error = %v", err)
	}
	_, err = ParseTrialBalance(strings.NewReader("account_code,debit,credit\n1000,,92233720368547758.08\n"))
	if err == nil || !strings.Contains(err.Error(), "exceeds int64 cents") {
		t.Fatalf("credit overflow error = %v", err)
	}

	readErr := errors.New("disk failed")
	if _, err := ParseTrialBalance(failingReader{err: readErr}); !errors.Is(err, readErr) {
		t.Fatalf("read error = %v", err)
	}
}

func TestTrialBalanceRowJSON(t *testing.T) {
	bare, err := json.Marshal(TrialBalanceRow{Row: 2, AccountCode: "1000", DebitCents: 1})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if string(bare) != `{"row":2,"account_code":"1000","debit_cents":1,"credit_cents":0}` {
		t.Fatalf("bare json = %s", bare)
	}

	withRaw, err := json.Marshal(TrialBalanceRow{
		Row:         2,
		AccountCode: "1000",
		DebitCents:  120050,
		RawDebit:    "$1,200.50",
	})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if string(withRaw) != `{"row":2,"account_code":"1000","debit_cents":120050,"credit_cents":0,"raw_debit":"$1,200.50"}` {
		t.Fatalf("raw json = %s", withRaw)
	}
}
