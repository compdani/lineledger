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

func readJournal(t *testing.T, r io.Reader) []JournalTransaction {
	t.Helper()

	reader, err := NewJournalCSVReader(r)
	if err != nil {
		t.Fatalf("NewJournalCSVReader: %v", err)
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

func assertJournal(t *testing.T, got, want []JournalTransaction) {
	t.Helper()

	if len(got) != len(want) {
		t.Fatalf("len = %d, want %d\ngot: %#v\nwant: %#v", len(got), len(want), got, want)
	}
	for i := range want {
		if !reflect.DeepEqual(got[i], want[i]) {
			t.Fatalf("txn %d\n got: %#v\nwant: %#v", i, got[i], want[i])
		}
	}
}

func jl(account string, debit, credit int64, name, memo string) JournalLine {
	return JournalLine{
		Account:     account,
		DebitCents:  debit,
		CreditCents: credit,
		Name:        name,
		Memo:        memo,
	}
}

func jt(key, typ, num, date, name, memo string, lines ...JournalLine) JournalTransaction {
	if len(lines) == 0 {
		lines = []JournalLine{}
	}
	return JournalTransaction{
		Key:   key,
		Type:  typ,
		Num:   num,
		Date:  date,
		Name:  name,
		Memo:  memo,
		Lines: lines,
	}
}

func TestJournalCSVSyntheticFixtures(t *testing.T) {
	bank := "102 · Bank of Montreal"
	equity := "680 · Opening Bal Equity"
	ar := "200 · Customer Receivables"
	income := "703 · Funeral Services Revenue"
	gst := "516 · GST Collected"
	payroll := "869 · Salary - Funeral Operations"
	repairs := "841 · Repairs & Maintenance"
	cafe := "Riverside Café"
	north := "Northwind Studio"

	tests := []struct {
		name string
		file string
		want []JournalTransaction
	}{
		{
			name: "2024",
			file: "full-history-journal-csv/journal-2024.csv",
			want: []JournalTransaction{
				jt("1001", "Deposit", "", "2024-01-02", cafe, "Opening balance",
					jl(bank, 5_000_000, 0, cafe, "Opening balance"),
					jl(equity, 0, 5_000_000, cafe, "Opening balance"),
				),
				jt("1002", "Invoice", "INV-1001", "2024-01-15", cafe, "January services",
					jl(ar, 1_050_000, 0, cafe, "January services"),
					jl(income, 0, 1_000_000, cafe, "January services"),
					jl(gst, 0, 50_000, cafe, "January services"),
				),
				jt("1003", "Payment", "", "2024-02-01", cafe, "Receipt",
					jl(bank, 1_050_000, 0, cafe, "Receipt"),
					jl(ar, 0, 1_050_000, cafe, "Receipt"),
				),
				jt("1004", "Cheque", "CHQ-2001", "2024-03-01", "Receiver General", "Payroll",
					jl(payroll, 400_000, 0, "Receiver General", "Payroll"),
					jl(bank, 0, 400_000, "Receiver General", "Payroll"),
				),
				jt("1005", "Journal", "JE-3001", "2024-12-31", "", "Year-end repairs",
					jl(repairs, 125_000, 0, "", "Year-end repairs"),
					jl(bank, 0, 125_000, "", "Year-end repairs"),
				),
				jt("1006", "Journal", "JE-3002", "2024-12-31", "", "Rounding test",
					jl(bank, 10_000, 0, "", "Rounding test"),
					jl(income, 0, 9_999, "", "Rounding test"),
				),
				jt("1007", "Cheque", "CHQ-VOID", "2024-12-31", "Voided cheque", "Zero-dollar cheque",
					jl(bank, 0, 0, "Voided cheque", "Zero-dollar cheque"),
					jl(bank, 0, 0, "Voided cheque", "Zero-dollar cheque"),
				),
			},
		},
		{
			name: "2025",
			file: "full-history-journal-csv/journal-2025.csv",
			want: []JournalTransaction{
				jt("2001", "Invoice", "INV-2001", "2025-01-20", north, "Winter services",
					jl(ar, 2_100_000, 0, north, "Winter services"),
					jl(income, 0, 2_000_000, north, "Winter services"),
					jl(gst, 0, 100_000, north, "Winter services"),
				),
				jt("2002", "Payment", "", "2025-02-15", north, "Receipt",
					jl(bank, 2_100_000, 0, north, "Receipt"),
					jl(ar, 0, 2_100_000, north, "Receipt"),
				),
				jt("2003", "Cheque", "CHQ-2002", "2025-03-15", "Receiver General", "Payroll",
					jl(payroll, 450_000, 0, "Receiver General", "Payroll"),
					jl(bank, 0, 450_000, "Receiver General", "Payroll"),
				),
				jt("2004", "Journal", "JE-4001", "2025-06-30", "", "Mid-year repairs",
					jl(repairs, 200_000, 0, "", "Mid-year repairs"),
					jl(bank, 0, 200_000, "", "Mid-year repairs"),
				),
			},
		},
		{
			name: "overlap keeps the repeated source group",
			file: "full-history-journal-csv/journal-overlap.csv",
			want: []JournalTransaction{
				jt("1002", "Invoice", "INV-1001", "2024-01-15", cafe, "January services",
					jl(ar, 1_050_000, 0, cafe, "January services"),
					jl(income, 0, 1_000_000, cafe, "January services"),
					jl(gst, 0, 50_000, cafe, "January services"),
				),
				jt("2002", "Payment", "", "2025-02-15", north, "Receipt",
					jl(bank, 2_100_000, 0, north, "Receipt"),
					jl(ar, 0, 2_100_000, north, "Receipt"),
				),
				jt("3001", "Deposit", "DEP-3001", "2025-04-01", north, "Deposit",
					jl(bank, 350_000, 0, north, "Deposit"),
					jl(ar, 0, 350_000, north, "Deposit"),
				),
			},
		},
		{
			name: "diagnostics keep unknown accounts and imbalances",
			file: "full-history-journal-csv/journal-diagnostics.csv",
			want: []JournalTransaction{
				jt("9001", "Journal", "JE-DIAG-1", "2025-05-01", "", "Valid diagnostic entry",
					jl(bank, 5_000, 0, "", "Valid diagnostic entry"),
					jl(income, 0, 5_000, "", "Valid diagnostic entry"),
				),
				jt("9002", "Journal", "JE-DIAG-2", "2025-05-02", "", "Unknown account diagnostic",
					jl(bank, 7_500, 0, "", "Unknown account diagnostic"),
					jl("999 · Ghost Account", 0, 7_500, "", "Unknown account diagnostic"),
				),
				jt("9003", "Journal", "JE-DIAG-3", "2025-05-03", "", "Large imbalance diagnostic",
					jl(bank, 10_000, 0, "", "Large imbalance diagnostic"),
					jl(income, 0, 4_000, "", "Large imbalance diagnostic"),
				),
			},
		},
		{
			name: "locked company file is still parsed",
			file: "full-history-journal-csv/journal-locked.csv",
			want: []JournalTransaction{
				jt("4001", "Journal", "JE-LOCK-1", "2025-07-01", "", "Locked-company test",
					jl(bank, 1_000, 0, "", "Locked-company test"),
					jl(income, 0, 1_000, "", "Locked-company test"),
				),
			},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			assertJournal(t, readJournal(t, fixture(t, test.file)), test.want)
		})
	}
}

func TestJournalCSVReconstructionFixtures(t *testing.T) {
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

	assertJournal(t, readJournal(t, fixture(t, "full-history-reconstruction/journal-2024.csv")), year2024)
	assertJournal(t, readJournal(t, fixture(t, "full-history-reconstruction/journal-2025.csv")), year2025)

	deposit := year2024[5]
	if deposit.Name != cedar || deposit.Lines[2].Name != lantern {
		t.Fatalf("split contacts = header %q line %q", deposit.Name, deposit.Lines[2].Name)
	}
}

func TestJournalCSVPreambleAliasesQuotedAndGrouping(t *testing.T) {
	preamble := "" +
		"Acme Funeral Services,,,,,,,,\n" +
		"Journal,,,,,,,,\n" +
		"Accrual Basis,,,,,,,,\n" +
		"\n" +
		"trans_no,type,date,num,name,memo,account,debit,credit\n" +
		",,,,,,Bank,10.00,\n" +
		"9001,Invoice,2024-07-01,INV-7,Acme Co,,AR,425.00,\n" +
		",,,,,,Income,,425.00\n"
	assertJournal(t, readJournal(t, strings.NewReader(preamble)), []JournalTransaction{
		jt("9001", "Invoice", "INV-7", "2024-07-01", "Acme Co", "",
			jl("AR", 42_500, 0, "Acme Co", ""),
			jl("Income", 0, 42_500, "", ""),
		),
	})

	aliases := "" +
		" Transaction Number , Type , Date , Doc Num , Name , Memo/Description , Account , Debit , Credit \n" +
		"1,Cheque,2024-08-02,101,Landlord,Rent,Bank,,200.00\n" +
		",,,,,Split memo,Expense,200.00,\n"
	got := readJournal(t, strings.NewReader(aliases))
	assertJournal(t, got, []JournalTransaction{
		jt("1", "Cheque", "101", "2024-08-02", "Landlord", "Rent",
			jl("Bank", 0, 20_000, "Landlord", "Rent"),
			jl("Expense", 20_000, 0, "", "Split memo"),
		),
	})

	descriptionFirst := "" +
		"Trans #,Description,Memo,Account,Debit,Credit\n" +
		"1,Keep,Drop,Bank,1.00,\n"
	assertJournal(t, readJournal(t, strings.NewReader(descriptionFirst)), []JournalTransaction{
		jt("1", "", "", "", "", "Keep", jl("Bank", 100, 0, "", "Keep")),
	})

	quoted := "Trans #,Type,Date,Num,Name,Memo,Account,Debit,Credit\n" +
		"\"1001\",\"Invoice\",\"2024-01-15\",\"INV-1\",\"Acme, Co\",\"Line one\nline two\",\"200 · AR\",\"10.50\",\"\"\n" +
		",,,,,,Income,,10.50\n"
	assertJournal(t, readJournal(t, strings.NewReader(quoted)), []JournalTransaction{
		jt("1001", "Invoice", "INV-1", "2024-01-15", "Acme, Co", "Line one\nline two",
			jl("200 · AR", 1_050, 0, "Acme, Co", "Line one\nline two"),
			jl("Income", 0, 1_050, "", ""),
		),
	})

	noTrans := "" +
		"type,date,num,name,memo,account,debit,credit\n" +
		"Invoice,2024-08-01,INV-1,Acme Co,,AR,600.00,\n" +
		",,,,,Income,,600.00\n" +
		"Cheque,2024-08-02,101,Landlord,,Bank,,200.00\n" +
		",,,,,Income,200.00,\n" +
		",2024-08-03,,,Repeated date starts a group,Expense,5.00,\n"
	assertJournal(t, readJournal(t, strings.NewReader(noTrans)), []JournalTransaction{
		jt("Invoice|INV-1|2024-08-01", "Invoice", "INV-1", "2024-08-01", "Acme Co", "",
			jl("AR", 60_000, 0, "Acme Co", ""),
			jl("Income", 0, 60_000, "", ""),
		),
		jt("Cheque|101|2024-08-02", "Cheque", "101", "2024-08-02", "Landlord", "",
			jl("Bank", 0, 20_000, "Landlord", ""),
			jl("Income", 20_000, 0, "", ""),
		),
		jt("TXN||2024-08-03", "", "", "2024-08-03", "", "Repeated date starts a group",
			jl("Expense", 500, 0, "", "Repeated date starts a group"),
		),
	})

	emptyAccount := "" +
		"Trans #,Type,Date,Num,Name,Memo,Account,Debit,Credit\n" +
		"7,Journal,2024-01-01,JE-7,Nobody,Note,,\n" +
		"8,Journal,2024-01-02,,,,Bank,1.00,\n" +
		",,,,,,Income,,1.00\n"
	assertJournal(t, readJournal(t, strings.NewReader(emptyAccount)), []JournalTransaction{
		jt("7", "Journal", "JE-7", "2024-01-01", "Nobody", "Note"),
		jt("8", "Journal", "", "2024-01-02", "", "",
			jl("Bank", 100, 0, "", ""),
			jl("Income", 0, 100, "", ""),
		),
	})
}

func TestJournalCSVEncodings(t *testing.T) {
	var input bytes.Buffer
	input.WriteString("Trans #,Type,Date,Num,Name,Memo,Account,Debit,Credit\n")
	input.WriteString("1,Invoice,2024-09-01,INV-1,")
	input.Write([]byte{'C', 'a', 'f', 0xE9, ' ', 'S', 'o', 'c', 'i', 'e', 't', 'y'})
	input.WriteByte(',')
	input.Write([]byte{'p', 'a', 'i', 'd', 0x97, 'i', 'n', ' ', 'f', 'u', 'l', 'l'})
	input.WriteString(",Bank,100.00,\n,,,,,,Income,,100.00\n")

	got := readJournal(t, bytes.NewReader(input.Bytes()))
	assertJournal(t, got, []JournalTransaction{
		jt("1", "Invoice", "INV-1", "2024-09-01", "Café Society", "paid—in full",
			jl("Bank", 10_000, 0, "Café Society", "paid—in full"),
			jl("Income", 0, 10_000, "", ""),
		),
	})
	for _, value := range []string{got[0].Name, got[0].Memo, got[0].Lines[0].Account} {
		if !utf8.ValidString(value) {
			t.Fatalf("value is not valid UTF-8: %q", value)
		}
	}

	bomPreamble := "\uFEFFAcme Funeral Services,,,,,,,,\n" +
		"Journal,,,,,,,,\n" +
		"Trans #,Type,Date,Num,Name,Memo,Account,Debit,Credit\n" +
		"1,Invoice,2024-07-01,INV-7,Acme,,Bank,425.00,\n" +
		",,,,,,Income,,425.00\n"
	assertJournal(t, readJournal(t, strings.NewReader(bomPreamble)), []JournalTransaction{
		jt("1", "Invoice", "INV-7", "2024-07-01", "Acme", "",
			jl("Bank", 42_500, 0, "Acme", ""),
			jl("Income", 0, 42_500, "", ""),
		),
	})

	// PHP trim() leaves a BOM on the first header, so "\uFEFFAccount" would
	// not equal "account". The reader removes that one BOM.
	bomHeader := "\uFEFFAccount,Debit,Credit,Type,Date\n" +
		"Bank,1.00,,JE,2024-01-01\n" +
		"Income,,1.00,,\n"
	assertJournal(t, readJournal(t, strings.NewReader(bomHeader)), []JournalTransaction{
		jt("JE||2024-01-01", "JE", "", "2024-01-01", "", "",
			jl("Bank", 100, 0, "", ""),
			jl("Income", 0, 100, "", ""),
		),
	})
}

func TestJournalCSVAmounts(t *testing.T) {
	// 1.005 is 101 cents. PHP's float round((float)"1.005" * 100) is 100.
	// 1e2 is left at 0; PHP is_numeric accepts it as 10000 cents.
	// 123,45 follows the PHP code (commas deleted) and is 1,234,500 cents.
	debitCredit := "" +
		"Trans #,Account,Debit,Credit,Amount\n" +
		"1,A,\"  $1,234.56 \",,\"99.00\"\n" +
		",B,1.005,\n" +
		",C,\"123,45\",\n" +
		",D,.5,\n" +
		",E,5.,\n" +
		",F,10.235,\n" +
		",G,0.005,\n" +
		",H,0.004,\n" +
		",I,abc,\n" +
		",J,(100.00),\n" +
		",K,1e2,\n" +
		",L,-5.00,\n" +
		",M,,-5.00,\n" +
		",N,100,\n"
	got := readJournal(t, strings.NewReader(debitCredit))
	if len(got) != 1 {
		t.Fatalf("len = %d", len(got))
	}
	wantDebits := []int64{123456, 101, 1234500, 50, 500, 1024, 1, 0, 0, 0, 0, -500, 0, 10000}
	wantCredits := []int64{0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, -500, 0}
	if len(got[0].Lines) != len(wantDebits) {
		t.Fatalf("lines = %#v", got[0].Lines)
	}
	for i, line := range got[0].Lines {
		if line.DebitCents != wantDebits[i] || line.CreditCents != wantCredits[i] {
			t.Fatalf("line %d = %+v, want debit %d credit %d", i, line, wantDebits[i], wantCredits[i])
		}
	}
	if got[0].Lines[0].DebitCents == 9900 {
		t.Fatalf("Amount column was used even though Debit and Credit exist")
	}

	signed := "" +
		"Trans #,Type,Date,Name,Memo,Account,Amount\n" +
		"1,Deposit,2024-01-02,Cafe,Open,Bank,50.00\n" +
		",,,,,Equity,-50.00\n" +
		",,,,,Zero,0\n"
	assertJournal(t, readJournal(t, strings.NewReader(signed)), []JournalTransaction{
		jt("1", "Deposit", "", "2024-01-02", "Cafe", "Open",
			jl("Bank", 5_000, 0, "Cafe", "Open"),
			jl("Equity", 0, 5_000, "", ""),
			jl("Zero", 0, 0, "", ""),
		),
	})

	// A Debit column without Credit is still a recognized header, and PHP
	// then reads the absent Amount column as 0.
	debitOnly := "Trans #,Account,Debit\n1,Bank,5.00\n"
	assertJournal(t, readJournal(t, strings.NewReader(debitOnly)), []JournalTransaction{
		jt("1", "", "", "", "", "", jl("Bank", 0, 0, "", "")),
	})

	overflow := "Trans #,Account,Debit,Credit\n1,Bank,92233720368547758.08,\n"
	reader, err := NewJournalCSVReader(strings.NewReader(overflow))
	if err != nil {
		t.Fatalf("NewJournalCSVReader: %v", err)
	}
	if _, err := reader.Next(); err == nil || !strings.Contains(err.Error(), "exceeds int64 cents") {
		t.Fatalf("Next error = %v", err)
	}
}

func TestJournalCSVRejectsWrongExports(t *testing.T) {
	cases := []struct {
		name  string
		input string
	}{
		{
			name:  "general ledger",
			input: "type,date,num,name,memo,split,amount,balance\nGeneral Journal,2024-07-31,YREN,,,102 · Cash,100.00,100.00\n",
		},
		{name: "empty", input: ""},
		{name: "iif", input: "!TRNS\tTRNSID\tDATE\tACCNT\tAMOUNT\nTRNS\t1\t2024-01-01\tBank\t10.00\n"},
		{name: "account without money columns", input: "Account,Name\nBank,Cash\n"},
	}

	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			_, err := NewJournalCSVReader(strings.NewReader(test.input))
			if !errors.Is(err, ErrNotJournalCSV) {
				t.Fatalf("error = %v", err)
			}
			if err.Error() != ErrNotJournalCSV.Error() || !strings.Contains(err.Error(), "Journal") || !strings.Contains(err.Error(), "General Ledger") {
				t.Fatalf("diagnostic = %q", err.Error())
			}
		})
	}

	_, err := NewJournalCSVReader(fixture(t, "full-history-journal-csv/account-listing.csv"))
	if !errors.Is(err, ErrNotJournalCSV) {
		t.Fatalf("account listing error = %v", err)
	}

	headerOnly := readJournal(t, strings.NewReader("Trans #,Type,Date,Account,Debit,Credit\n"))
	if len(headerOnly) != 0 {
		t.Fatalf("header only = %#v", headerOnly)
	}

	if _, err := NewJournalCSVReader(nil); err == nil {
		t.Fatal("expected nil reader error")
	}

	readErr := errors.New("disk failed")
	if _, err := NewJournalCSVReader(failingReader{err: readErr}); !errors.Is(err, readErr) {
		t.Fatalf("read error = %v", err)
	}
}

type errAfterData struct {
	data []byte
	off  int
	err  error
}

func (r *errAfterData) Read(p []byte) (int, error) {
	if r.off >= len(r.data) {
		return 0, r.err
	}
	n := copy(p, r.data[r.off:])
	r.off += n
	return n, nil
}

func TestJournalCSVNextStopsOnReadError(t *testing.T) {
	readErr := errors.New("short read")
	reader, err := NewJournalCSVReader(&errAfterData{
		data: []byte("Trans #,Account,Debit,Credit\n1,Bank,1.00,\n"),
		err:  readErr,
	})
	if err != nil {
		t.Fatalf("NewJournalCSVReader: %v", err)
	}
	if _, err := reader.Next(); !errors.Is(err, readErr) {
		t.Fatalf("Next error = %v", err)
	}
	if _, err := reader.Next(); !errors.Is(err, readErr) {
		t.Fatalf("second Next error = %v", err)
	}
}

func TestJournalCSVRepeatedEOF(t *testing.T) {
	reader, err := NewJournalCSVReader(strings.NewReader("Trans #,Account,Debit,Credit\n1,Bank,1.00,\n,Income,,1.00\n"))
	if err != nil {
		t.Fatalf("NewJournalCSVReader: %v", err)
	}
	txn, err := reader.Next()
	if err != nil {
		t.Fatalf("Next: %v", err)
	}
	if txn.Key != "1" || len(txn.Lines) != 2 || txn.Lines[0].DebitCents != 100 || txn.Lines[1].CreditCents != 100 {
		t.Fatalf("txn = %#v", txn)
	}
	if _, err := reader.Next(); !errors.Is(err, io.EOF) {
		t.Fatalf("first EOF = %v", err)
	}
	if _, err := reader.Next(); !errors.Is(err, io.EOF) {
		t.Fatalf("second EOF = %v", err)
	}
}
