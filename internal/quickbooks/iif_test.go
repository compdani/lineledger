package quickbooks

import (
	"bytes"
	"errors"
	"io"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"
)

func readIIF(t *testing.T, r io.Reader) []JournalTransaction {
	t.Helper()

	reader, err := NewIIFReader(r)
	if err != nil {
		t.Fatalf("NewIIFReader: %v", err)
	}

	var got []JournalTransaction
	for {
		txn, err := reader.Next()
		if errors.Is(err, io.EOF) {
			if got == nil {
				return []JournalTransaction{}
			}
			return got
		}
		if err != nil {
			t.Fatalf("Next: %v", err)
		}
		got = append(got, txn)
	}
}

func readIIFTypes(t *testing.T, r io.Reader) map[string]Subtype {
	t.Helper()

	got, err := ParseIIFAccountTypes(r)
	if err != nil {
		t.Fatalf("ParseIIFAccountTypes: %v", err)
	}
	if got == nil {
		t.Fatal("account types map is nil")
	}
	return got
}

func TestIIFReaderFixtures(t *testing.T) {
	coast := "Coastal Bank"
	recv := "Trade Receivables"
	gst := "GST/HST Payable"
	equity := "Opening Balance Equity"
	consult := "Consulting Revenue"
	rental := "Equipment Rental"
	supplies := "Office Supplies"
	payroll := "Payroll Expense"
	harbour := "Harbour Design Co."
	lakeside := "Lakeside Interiors"
	receiver := "Receiver General"
	summit := "Summit Tool Rental"

	accountTypes := map[string]Subtype{
		"coastal bank":           SubtypeBank,
		"trade receivables":      SubtypeAccountsReceivable,
		"gst/hst payable":        SubtypeCurrentLiability,
		"opening balance equity": SubtypeEquity,
		"consulting revenue":     SubtypeIncome,
		"equipment rental":       SubtypeExpense,
		"office supplies":        SubtypeExpense,
		"payroll expense":        SubtypeExpense,
	}

	tests := []struct {
		name  string
		file  string
		want  []JournalTransaction
		types map[string]Subtype
	}{
		{
			name:  "accounts",
			file:  "full-history-iif/accounts.iif",
			want:  []JournalTransaction{},
			types: accountTypes,
		},
		{
			name: "2024",
			file: "full-history-iif/transactions-2024.iif",
			want: []JournalTransaction{
				jt("IIF-1001", "Deposit", "", "2024-01-03", harbour, "Opening balance",
					jl(coast, 6_000_000, 0, harbour, "Opening balance"),
					jl(equity, 0, 6_000_000, harbour, "Opening balance"),
				),
				jt("IIF-1002", "Invoice", "INV-5001", "2024-02-10", harbour, "February retainer",
					jl(recv, 1_260_000, 0, harbour, "February retainer"),
					jl(consult, 0, 1_200_000, harbour, "February retainer"),
					jl(gst, 0, 60_000, harbour, "February retainer"),
				),
				jt("IIF-1003", "Payment", "", "2024-03-05", harbour, "Receipt",
					jl(coast, 1_260_000, 0, harbour, "Receipt"),
					jl(recv, 0, 1_260_000, harbour, "Receipt"),
				),
				jt("IIF-1004", "Cheque", "CHQ-6001", "2024-04-15", receiver, "Payroll",
					jl(payroll, 420_000, 0, receiver, "Payroll"),
					jl(coast, 0, 420_000, receiver, "Payroll"),
				),
				jt("IIF-1005", "Cheque", "CHQ-6002", "2024-12-20", summit, "Equipment and supplies",
					jl(rental, 120_000, 0, summit, "Equipment and supplies"),
					jl(supplies, 30_000, 0, summit, "Equipment and supplies"),
					jl(coast, 0, 150_000, summit, "Equipment and supplies"),
				),
				jt("IIF-1006", "Journal", "JE-7001", "2024-12-31", "", "Rounding test",
					jl(coast, 20_000, 0, "", "Rounding test"),
					jl(consult, 0, 19_999, "", "Rounding test"),
				),
				jt("IIF-1007", "Cheque", "CHQ-VOID", "2024-12-31", "Voided cheque", "Zero-dollar cheque",
					jl(coast, 0, 0, "Voided cheque", "Zero-dollar cheque"),
					jl(coast, 0, 0, "Voided cheque", "Zero-dollar cheque"),
				),
			},
		},
		{
			name: "2025",
			file: "full-history-iif/transactions-2025.iif",
			want: []JournalTransaction{
				jt("IIF-2001", "Invoice", "INV-5002", "2025-01-25", lakeside, "January retainer",
					jl(recv, 1_260_000, 0, lakeside, "January retainer"),
					jl(consult, 0, 1_200_000, lakeside, "January retainer"),
					jl(gst, 0, 60_000, lakeside, "January retainer"),
				),
				jt("IIF-2002", "Payment", "", "2025-02-20", lakeside, "Receipt",
					jl(coast, 1_260_000, 0, lakeside, "Receipt"),
					jl(recv, 0, 1_260_000, lakeside, "Receipt"),
				),
				jt("IIF-2003", "Cheque", "CHQ-6003", "2025-03-20", receiver, "Payroll",
					jl(payroll, 460_000, 0, receiver, "Payroll"),
					jl(coast, 0, 460_000, receiver, "Payroll"),
				),
				jt("IIF-2004", "Journal", "JE-7002", "2025-06-30", summit, "Equipment rental",
					jl(rental, 90_000, 0, summit, "Equipment rental"),
					jl(coast, 0, 90_000, summit, "Equipment rental"),
				),
			},
		},
		{
			name: "overlap keeps the repeated source group",
			file: "full-history-iif/transactions-overlap.iif",
			want: []JournalTransaction{
				jt("IIF-1002", "Invoice", "INV-5001", "2024-02-10", harbour, "February retainer",
					jl(recv, 1_260_000, 0, harbour, "February retainer"),
					jl(consult, 0, 1_200_000, harbour, "February retainer"),
					jl(gst, 0, 60_000, harbour, "February retainer"),
				),
				jt("IIF-2002", "Payment", "", "2025-02-20", lakeside, "Receipt",
					jl(coast, 1_260_000, 0, lakeside, "Receipt"),
					jl(recv, 0, 1_260_000, lakeside, "Receipt"),
				),
				jt("IIF-3001", "Deposit", "DEP-8001", "2025-04-05", lakeside, "Deposit",
					jl(coast, 400_000, 0, lakeside, "Deposit"),
					jl(recv, 0, 400_000, lakeside, "Deposit"),
				),
			},
		},
		{
			name: "diagnostics keep unknown accounts and imbalances",
			file: "full-history-iif/transactions-diagnostics.iif",
			want: []JournalTransaction{
				jt("IIF-9001", "Journal", "JE-DIAG-1", "2025-05-01", "", "Valid diagnostic entry",
					jl(coast, 5_000, 0, "", "Valid diagnostic entry"),
					jl(consult, 0, 5_000, "", "Valid diagnostic entry"),
				),
				jt("IIF-9002", "Journal", "JE-DIAG-2", "2025-05-02", "", "Unknown account diagnostic",
					jl(coast, 7_500, 0, "", "Unknown account diagnostic"),
					jl("Ghost Account", 0, 7_500, "", "Unknown account diagnostic"),
				),
				jt("IIF-9003", "Journal", "JE-DIAG-3", "2025-05-03", "", "Large imbalance diagnostic",
					jl(coast, 10_000, 0, "", "Large imbalance diagnostic"),
					jl(consult, 0, 4_000, "", "Large imbalance diagnostic"),
				),
			},
		},
		{
			name: "locked company file is still parsed",
			file: "full-history-iif/transactions-locked.iif",
			want: []JournalTransaction{
				jt("IIF-4001", "Journal", "JE-LOCK-1", "2025-07-01", "", "Locked-company test",
					jl(coast, 1_000, 0, "", "Locked-company test"),
					jl(consult, 0, 1_000, "", "Locked-company test"),
				),
			},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			assertJournal(t, readIIF(t, fixture(t, test.file)), test.want)
			wantTypes := test.types
			if wantTypes == nil {
				wantTypes = map[string]Subtype{}
			}
			gotTypes := readIIFTypes(t, fixture(t, test.file))
			if !reflect.DeepEqual(gotTypes, wantTypes) {
				t.Fatalf("types = %#v, want %#v", gotTypes, wantTypes)
			}
		})
	}
}

func TestIIFReconstructionFixtures(t *testing.T) {
	recv := "7003 · Trade Receivables"
	consult := "7010 · Consulting Revenue"
	gst := "7005 · GST/HST Payable"
	product := "7011 · Product Revenue"
	undeposited := "7002 · Undeposited Funds"
	bank := "7001 · Operating Bank"
	expense := "7021 · Office Expense"
	ap := "7004 · Trade Payables"
	rental := "7022 · Equipment Rental"
	sub := "7020 · Subcontract Expense"
	equity := "7090 · QB Opening Balance Equity"
	cedar := "Cedar Ridge Studio"
	lantern := "Lantern Bay Co-op"
	summit := "Summit Paper Co."
	quarry := "Quarry Lane Freight"
	harbour := "Harbourline Consulting"
	north := "Northwind Retail"

	year2024 := []JournalTransaction{
		jt("4001", "Invoice", "INV-2401", "2024-01-10", cedar, "January consulting",
			jl(recv, 100_000, 0, cedar, "January consulting"),
			jl(consult, 0, 90_000, cedar, "January consulting"),
			jl(gst, 0, 10_000, cedar, "January consulting"),
		),
		jt("4002", "Invoice", "INV-2402", "2024-01-15", cedar, "January product sale",
			jl(recv, 50_000, 0, cedar, "January product sale"),
			jl(product, 0, 50_000, cedar, "January product sale"),
		),
		jt("4003", "Payment", "PMT-8801", "2024-02-01", cedar, "Receipt into undeposited funds",
			jl(undeposited, 70_000, 0, cedar, "Receipt into undeposited funds"),
			jl(recv, 0, 70_000, cedar, "Receipt into undeposited funds"),
		),
		jt("4004", "Invoice", "INV-2403", "2024-02-10", lantern, "February consulting",
			jl(recv, 80_000, 0, lantern, "February consulting"),
			jl(consult, 0, 80_000, lantern, "February consulting"),
		),
		jt("4005", "Payment", "PMT-8802", "2024-03-01", lantern, "Receipt into undeposited funds",
			jl(undeposited, 50_000, 0, lantern, "Receipt into undeposited funds"),
			jl(recv, 0, 50_000, lantern, "Receipt into undeposited funds"),
		),
		jt("4006", "Deposit", "DEP-2401", "2024-03-15", cedar, "Customer receipts deposited",
			jl(bank, 120_000, 0, cedar, "Customer receipts deposited"),
			jl(undeposited, 0, 70_000, cedar, "Customer receipts deposited"),
			jl(undeposited, 0, 50_000, lantern, "Customer receipts deposited"),
		),
		jt("4007", "Bill", "BILL-2401", "2024-03-05", summit, "Paper order",
			jl(expense, 30_000, 0, summit, "Paper order"),
			jl(ap, 0, 30_000, summit, "Paper order"),
		),
		jt("4008", "Bill", "BILL-2402", "2024-03-20", summit, "Office supplies",
			jl(expense, 20_000, 0, summit, "Office supplies"),
			jl(ap, 0, 20_000, summit, "Office supplies"),
		),
		jt("4009", "Bill Pmt -Check", "4401", "2024-04-01", summit, "April payment",
			jl(ap, 40_000, 0, summit, "April payment"),
			jl(bank, 0, 40_000, summit, "April payment"),
		),
		jt("4010", "Bill", "BILL-2403", "2024-04-10", quarry, "Equipment delivery",
			jl(rental, 60_000, 0, quarry, "Equipment delivery"),
			jl(ap, 0, 60_000, quarry, "Equipment delivery"),
		),
		jt("4011", "Bill Pmt -Check", "4402", "2024-05-01", quarry, "Partial payment",
			jl(ap, 20_000, 0, quarry, "Partial payment"),
			jl(bank, 0, 20_000, quarry, "Partial payment"),
		),
		jt("4012", "Cheque", "9001", "2024-05-15", "Receiver General", "Payroll remittance",
			jl(sub, 12_583, 0, "Receiver General", "Payroll remittance"),
			jl(bank, 0, 12_583, "Receiver General", "Payroll remittance"),
		),
		jt("4013", "Credit Memo", "CM-2401", "2024-06-01", cedar, "Service credit",
			jl(consult, 10_000, 0, cedar, "Service credit"),
			jl(recv, 0, 10_000, cedar, "Service credit"),
		),
	}
	year2025 := []JournalTransaction{
		jt("5001", "Invoice", "INV-2501", "2025-01-10", harbour, "January retainer",
			jl(recv, 120_000, 0, harbour, "January retainer"),
			jl(consult, 0, 120_000, harbour, "January retainer"),
		),
		jt("5002", "Payment", "PMT-8803", "2025-01-20", harbour, "Retainer receipt",
			jl(bank, 50_000, 0, harbour, "Retainer receipt"),
			jl(recv, 0, 50_000, harbour, "Retainer receipt"),
		),
		jt("5003", "Journal", "JE-5001", "2025-02-01", "", "Bank charges",
			jl(expense, 4_500, 0, "", "Bank charges"),
			jl(bank, 0, 4_500, "", "Bank charges"),
		),
		jt("5004", "Sales Receipt", "SR-1", "2025-02-15", north, "Counter sale",
			jl(bank, 25_000, 0, north, "Counter sale"),
			jl(product, 0, 25_000, north, "Counter sale"),
		),
		jt("5005", "Transfer", "TR-1", "2025-03-01", "", "Owner draw",
			jl(equity, 30_000, 0, "", "Owner draw"),
			jl(bank, 0, 30_000, "", "Owner draw"),
		),
		jt("5006", "Invoice", "INV-2502", "2025-04-01", lantern, "April consulting",
			jl(recv, 40_000, 0, lantern, "April consulting"),
			jl(consult, 0, 40_000, lantern, "April consulting"),
		),
		jt("5007", "Bill Pmt -Check", "4403", "2025-05-01", summit, "Final payment",
			jl(ap, 10_000, 0, summit, "Final payment"),
			jl(bank, 0, 10_000, summit, "Final payment"),
		),
		jt("5008", "Cheque", "9002", "2025-06-01", cedar, "Service refund",
			jl(sub, 7_500, 0, cedar, "Service refund"),
			jl(bank, 0, 7_500, cedar, "Service refund"),
		),
		jt("5009", "Deposit", "DEP-2501", "2025-07-01", "", "Counter sales deposit",
			jl(bank, 150_000, 0, "", "Counter sales deposit"),
			jl(product, 0, 150_000, "", "Counter sales deposit"),
		),
		jt("5010", "Invoice", "INV-2503", "2025-08-01", "", "Unnamed cash sale",
			jl(recv, 15_000, 0, "", "Unnamed cash sale"),
			jl(consult, 0, 15_000, "", "Unnamed cash sale"),
		),
	}

	assertJournal(t, readIIF(t, fixture(t, "full-history-reconstruction/journal-2024.iif")), year2024)
	assertJournal(t, readIIF(t, fixture(t, "full-history-reconstruction/journal-2025.iif")), year2025)

	deposit := year2024[5]
	got := readIIF(t, fixture(t, "full-history-reconstruction/journal-2024.iif"))
	if got[5].Name != deposit.Name || got[5].Lines[2].Name != lantern {
		t.Fatalf("split contacts = header %q line %q", got[5].Name, got[5].Lines[2].Name)
	}

	for _, file := range []string{
		"full-history-reconstruction/journal-2024.iif",
		"full-history-reconstruction/journal-2025.iif",
	} {
		types := readIIFTypes(t, fixture(t, file))
		if len(types) != 0 {
			t.Fatalf("%s types = %#v", file, types)
		}
	}
}

func TestIIFMissingTRNSHeader(t *testing.T) {
	reader, err := NewIIFReader(strings.NewReader("TRNS\t1\tBank\t10.00\n!TRNS\tTRNSID\tACCNT\tAMOUNT\n"))
	if err != nil {
		t.Fatalf("NewIIFReader: %v", err)
	}
	if _, err := reader.Next(); !errors.Is(err, ErrIIFMissingTRNSHeader) {
		t.Fatalf("Next error = %v", err)
	}
	if _, err := reader.Next(); !errors.Is(err, ErrIIFMissingTRNSHeader) {
		t.Fatalf("repeated Next error = %v", err)
	}

	// A different header does not satisfy !TRNS.
	before := "!ACCNT\tNAME\tACCNTTYPE\nACCNT\tBank\tBANK\nTRNS\t1\tBank\t1.00\n"
	reader, err = NewIIFReader(strings.NewReader(before))
	if err != nil {
		t.Fatalf("NewIIFReader: %v", err)
	}
	if _, err := reader.Next(); !errors.Is(err, ErrIIFMissingTRNSHeader) {
		t.Fatalf("Next after ACCNT error = %v", err)
	}
}

func TestIIFEncodingsQuotedAndFallbackKey(t *testing.T) {
	var input bytes.Buffer
	input.WriteString("!TRNS\tTRNSID\tTRNSTYPE\tDATE\tACCNT\tNAME\tAMOUNT\tDOCNUM\tMEMO\r\n")
	input.WriteString("!SPL\tSPLID\tTRNSTYPE\tDATE\tACCNT\tNAME\tAMOUNT\tDOCNUM\tMEMO\r\n")
	input.WriteString("TRNS\t1\tInvoice\t2024-09-01\tBank\t")
	input.WriteString("\uFEFFCafé Society")
	input.WriteByte('\t')
	input.WriteString("10.00\tINV-1\t")
	input.Write([]byte{'p', 'a', 'i', 'd', 0x97, 'i', 'n', ' ', 'f', 'u', 'l', 'l'})
	input.WriteString("\r\nSPL\t1\tInvoice\t2024-09-01\tIncome\t")
	input.WriteString("\uFEFFCafé Society")
	input.WriteString("\t-10.00\tINV-1\t")
	input.Write([]byte{'p', 'a', 'i', 'd', 0x97, 'i', 'n', ' ', 'f', 'u', 'l', 'l'})
	input.WriteString("\r\nENDTRNS\r\n")

	got := readIIF(t, bytes.NewReader(input.Bytes()))
	assertJournal(t, got, []JournalTransaction{
		jt("1", "Invoice", "INV-1", "2024-09-01", "Café Society", "paid—in full",
			jl("Bank", 1_000, 0, "Café Society", "paid—in full"),
			jl("Income", 0, 1_000, "Café Society", "paid—in full"),
		),
	})
	for _, value := range []string{got[0].Name, got[0].Memo, got[0].Lines[0].Name, got[0].Lines[1].Memo} {
		if !utf8.ValidString(value) {
			t.Fatalf("value is not valid UTF-8: %q", value)
		}
	}

	quoted := "" +
		"!TRNS\tTRNSID\tTRNSTYPE\tDATE\tACCNT\tNAME\tAMOUNT\tDOCNUM\tMEMO\n" +
		"!SPL\tSPLID\tTRNSTYPE\tDATE\tACCNT\tNAME\tAMOUNT\tDOCNUM\tMEMO\n" +
		"\n" +
		"TRNS\t\"1001\"\t\"Invoice\"\t\"2024-01-15\"\t\"200 · AR\"\t\"Acme, Co\"\t\"10.50\"\t\"INV-1\"\t\"Line memo\"\n" +
		"SPL\t\"1001\"\t\"Invoice\"\t\"2024-01-15\"\t\"Income\"\t\"Acme, Co\"\t\"-10.50\"\t\"INV-1\"\t\"Line memo\"\n" +
		"ENDTRNS\n"
	assertJournal(t, readIIF(t, strings.NewReader(quoted)), []JournalTransaction{
		jt("1001", "Invoice", "INV-1", "2024-01-15", "Acme, Co", "Line memo",
			jl("200 · AR", 1_050, 0, "Acme, Co", "Line memo"),
			jl("Income", 0, 1_050, "Acme, Co", "Line memo"),
		),
	})

	// No TRNSID column: the key falls back to Type|Num|Date, and a blank type is TXN.
	fallback := "" +
		"!TRNS\tTRNSTYPE\tDATE\tACCNT\tNAME\tAMOUNT\tDOCNUM\tMEMO\n" +
		"!SPL\tTRNSTYPE\tDATE\tACCNT\tNAME\tAMOUNT\tDOCNUM\tMEMO\n" +
		"TRNS\tCheque\t2024-08-02\tBank\tLandlord\t-200.00\t101\tRent\n" +
		"SPL\t\t2024-08-02\tExpense\t\t200.00\t\tSplit memo\n" +
		"ENDTRNS\n" +
		"TRNS\t\t\tBank\t\t5.00\t\t\n" +
		"ENDTRNS\n"
	assertJournal(t, readIIF(t, strings.NewReader(fallback)), []JournalTransaction{
		jt("Cheque|101|2024-08-02", "Cheque", "101", "2024-08-02", "Landlord", "Rent",
			jl("Bank", 0, 20_000, "Landlord", "Rent"),
			jl("Expense", 20_000, 0, "", "Split memo"),
		),
		jt("TXN||", "", "", "", "", "",
			jl("Bank", 500, 0, "", ""),
		),
	})
}

func TestIIFLineRules(t *testing.T) {
	// Blank ACCNT is skipped. The block is still yielded, and the SPL line remains.
	blankAccount := "" +
		"!TRNS\tTRNSID\tTRNSTYPE\tDATE\tACCNT\tNAME\tAMOUNT\tDOCNUM\tMEMO\n" +
		"!SPL\tSPLID\tTRNSTYPE\tDATE\tACCNT\tNAME\tAMOUNT\tDOCNUM\tMEMO\n" +
		"TRNS\t7\tJournal\t2024-01-01\t\tNobody\t10.00\tJE-7\tNote\n" +
		"SPL\t7\tJournal\t2024-01-01\tIncome\t\t-10.00\tJE-7\tNote\n" +
		"ENDTRNS\n"
	assertJournal(t, readIIF(t, strings.NewReader(blankAccount)), []JournalTransaction{
		jt("7", "Journal", "JE-7", "2024-01-01", "Nobody", "Note",
			jl("Income", 0, 1_000, "", "Note"),
		),
	})

	// SPL before the first TRNS is ignored. Later SPL rows use the !SPL columns,
	// which are not in the same order as !TRNS. Lower-case headers still match.
	columns := "" +
		"!TRNS\ttrnsid\taccnt\tamount\tmemo\n" +
		"!SPL\tamount\taccnt\tmemo\n" +
		"SPL\t99.00\tGhost\tnope\n" +
		"TRNS\t1\tBank\t10.00\tOpen\n" +
		"SPL\t-10.00\tIncome\tClose\n" +
		"ENDTRNS\n"
	assertJournal(t, readIIF(t, strings.NewReader(columns)), []JournalTransaction{
		jt("1", "", "", "", "", "Open",
			jl("Bank", 1_000, 0, "", "Open"),
			jl("Income", 0, 1_000, "", "Close"),
		),
	})

	// Without !SPL, split rows are ignored.
	noSplHeader := "" +
		"!TRNS\tTRNSID\tACCNT\tAMOUNT\n" +
		"TRNS\t1\tBank\t10.00\n" +
		"SPL\t1\tIncome\t-10.00\n" +
		"ENDTRNS\n"
	assertJournal(t, readIIF(t, strings.NewReader(noSplHeader)), []JournalTransaction{
		jt("1", "", "", "", "", "", jl("Bank", 1_000, 0, "", "")),
	})

	// An open block at EOF is not yielded. A later TRNS replaces it, so only
	// the block that reaches ENDTRNS is returned.
	unterminated := "" +
		"!TRNS\tTRNSID\tACCNT\tAMOUNT\n" +
		"!SPL\tSPLID\tACCNT\tAMOUNT\n" +
		"TRNS\t1\tBank\t10.00\n" +
		"SPL\t1\tIncome\t-10.00\n"
	if got := readIIF(t, strings.NewReader(unterminated)); len(got) != 0 {
		t.Fatalf("unterminated = %#v", got)
	}

	replaced := "" +
		"!TRNS\tTRNSID\tACCNT\tAMOUNT\n" +
		"TRNS\t1\tBank\t10.00\n" +
		"TRNS\t2\tCash\t3.00\n" +
		"ENDTRNS\n"
	assertJournal(t, readIIF(t, strings.NewReader(replaced)), []JournalTransaction{
		jt("2", "", "", "", "", "", jl("Cash", 300, 0, "", "")),
	})
}

func TestIIFLongLine(t *testing.T) {
	memo := strings.Repeat("m", 70*1024)
	input := "!TRNS\tTRNSID\tACCNT\tAMOUNT\tMEMO\nTRNS\t1\tBank\t1.00\t" + memo + "\nENDTRNS\n"
	got := readIIF(t, strings.NewReader(input))
	if len(got) != 1 || len(got[0].Lines) != 1 || got[0].Memo != memo || got[0].Lines[0].Memo != memo || got[0].Lines[0].DebitCents != 100 {
		t.Fatalf("long line txn = %#v", got)
	}
}

func TestIIFAmountOverflowRepeats(t *testing.T) {
	input := "!TRNS\tTRNSID\tACCNT\tAMOUNT\nTRNS\t1\tBank\t92233720368547758.08\nENDTRNS\n"
	reader, err := NewIIFReader(strings.NewReader(input))
	if err != nil {
		t.Fatalf("NewIIFReader: %v", err)
	}
	if _, err := reader.Next(); err == nil || !strings.Contains(err.Error(), "exceeds int64 cents") {
		t.Fatalf("Next error = %v", err)
	}
	if _, err := reader.Next(); err == nil || !strings.Contains(err.Error(), "exceeds int64 cents") {
		t.Fatalf("repeated Next error = %v", err)
	}
}

func TestIIFRepeatedEOF(t *testing.T) {
	reader, err := NewIIFReader(strings.NewReader("!TRNS\tTRNSID\tACCNT\tAMOUNT\nTRNS\t1\tBank\t1.00\nENDTRNS\n"))
	if err != nil {
		t.Fatalf("NewIIFReader: %v", err)
	}
	txn, err := reader.Next()
	if err != nil {
		t.Fatalf("Next: %v", err)
	}
	if txn.Key != "1" || len(txn.Lines) != 1 || txn.Lines[0].DebitCents != 100 {
		t.Fatalf("txn = %#v", txn)
	}
	if _, err := reader.Next(); !errors.Is(err, io.EOF) {
		t.Fatalf("first EOF = %v", err)
	}
	if _, err := reader.Next(); !errors.Is(err, io.EOF) {
		t.Fatalf("second EOF = %v", err)
	}
}

func TestIIFNilAndReadErrors(t *testing.T) {
	if _, err := NewIIFReader(nil); err == nil {
		t.Fatal("expected nil reader error")
	}

	readErr := errors.New("short read")
	reader, err := NewIIFReader(&errAfterData{
		data: []byte("!TRNS\tTRNSID\tACCNT\tAMOUNT\nTRNS\t1\tBank\t1.00\nENDTRNS\n"),
		err:  readErr,
	})
	if err != nil {
		t.Fatalf("NewIIFReader: %v", err)
	}
	txn, err := reader.Next()
	if err != nil {
		t.Fatalf("Next: %v", err)
	}
	if txn.Key != "1" || txn.Lines[0].DebitCents != 100 {
		t.Fatalf("txn = %#v", txn)
	}
	if _, err := reader.Next(); !errors.Is(err, readErr) {
		t.Fatalf("read error = %v", err)
	}
	if _, err := reader.Next(); !errors.Is(err, readErr) {
		t.Fatalf("repeated read error = %v", err)
	}
}

func TestParseIIFAccountTypes(t *testing.T) {
	empty, err := ParseIIFAccountTypes(strings.NewReader(""))
	if err != nil {
		t.Fatalf("empty: %v", err)
	}
	if empty == nil || len(empty) != 0 {
		t.Fatalf("empty = %#v", empty)
	}
	blank, err := ParseIIFAccountTypes(strings.NewReader("\n\n"))
	if err != nil || blank == nil || len(blank) != 0 {
		t.Fatalf("blank lines = %#v, err %v", blank, err)
	}

	if _, err := ParseIIFAccountTypes(nil); err == nil {
		t.Fatal("expected nil reader error")
	}
	readErr := errors.New("disk failed")
	if _, err := ParseIIFAccountTypes(failingReader{err: readErr}); !errors.Is(err, readErr) {
		t.Fatalf("read error = %v", err)
	}

	var input bytes.Buffer
	input.WriteString("ACCNT\tToo Soon\tBANK\n")
	input.WriteString("!ACCNT\tName\tAccntType\tEXTRA\n")
	input.WriteString("ACCNT\t\tBANK\n")
	input.WriteString("ACCNT\tNo Type\t\n")
	input.WriteString("ACCNT\t\uFEFFCoastal Bank\tBank\n")
	input.Write([]byte("ACCNT\tCaf\xe9 Society\tOCASSET\n"))
	input.WriteString("ACCNT\tMystery\tNOTATYPE\n")

	got := readIIFTypes(t, bytes.NewReader(input.Bytes()))
	want := map[string]Subtype{
		"coastal bank": SubtypeBank,
		"café society": SubtypeCurrentAsset,
		"mystery":      SubtypeOtherAsset,
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("types = %#v, want %#v", got, want)
	}
	if !utf8.ValidString("café society") {
		t.Fatal("expected key is not valid UTF-8")
	}

	// Account rows and transactions in one file stay independent.
	combined := "" +
		"!ACCNT\tNAME\tACCNTTYPE\n" +
		"ACCNT\tBank\tBANK\n" +
		"!TRNS\tTRNSID\tACCNT\tAMOUNT\n" +
		"!SPL\tSPLID\tACCNT\tAMOUNT\n" +
		"TRNS\t1\tBank\t5.00\n" +
		"SPL\t1\tEquity\t-5.00\n" +
		"ENDTRNS\n"
	assertJournal(t, readIIF(t, strings.NewReader(combined)), []JournalTransaction{
		jt("1", "", "", "", "", "",
			jl("Bank", 500, 0, "", ""),
			jl("Equity", 0, 500, "", ""),
		),
	})
	types := readIIFTypes(t, strings.NewReader(combined))
	if len(types) != 1 || types["bank"] != SubtypeBank {
		t.Fatalf("combined types = %#v", types)
	}
}
