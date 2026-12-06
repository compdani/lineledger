package quickbooks

import (
	"reflect"
	"strings"
	"testing"
)

func TestParseOpenInvoicesOracleFixtures(t *testing.T) {
	tests := []struct {
		name string
		file string
		want []OpenInvoiceRow
	}{
		{
			name: "opening-balance",
			file: "opening-balance/open-invoices.csv",
			want: []OpenInvoiceRow{
				{
					Row:                   2,
					CustomerDisplayName:   "Maple Ridge Bakery",
					InvoiceNo:             "INV-100",
					InvoiceDate:           "2026-05-10",
					DueDate:               "2026-06-10",
					BalanceRemainingCents: 105000,
					HasBalance:            true,
					RawBalance:            "1050.00",
				},
				{
					Row:                   3,
					CustomerDisplayName:   "Nordic Fixtures Inc.",
					InvoiceNo:             "INV-200",
					InvoiceDate:           "2026-06-20",
					DueDate:               "2026-07-20",
					BalanceRemainingCents: 90000,
					HasBalance:            true,
					RawBalance:            "900.00",
				},
			},
		},
		{
			name: "full-history-reconstruction",
			file: "full-history-reconstruction/open-invoices.csv",
			want: []OpenInvoiceRow{
				{
					Row:                   2,
					CustomerDisplayName:   "Northwind Retail",
					InvoiceNo:             "INV-OPEN-501",
					InvoiceDate:           "2025-11-01",
					DueDate:               "2025-12-01",
					BalanceRemainingCents: 50000,
					HasBalance:            true,
					RawBalance:            "500.00",
				},
				{
					Row:                   3,
					CustomerDisplayName:   "Juniper Works",
					InvoiceNo:             "INV-OPEN-503",
					InvoiceDate:           "2025-12-05",
					DueDate:               "2026-01-05",
					BalanceRemainingCents: 42000,
					HasBalance:            true,
					RawBalance:            "420.00",
				},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ParseOpenInvoices(fixture(t, tt.file))
			if err != nil {
				t.Fatalf("ParseOpenInvoices: %v", err)
			}

			if got.Format != OpenInvoiceFormatQuickBooksReport {
				t.Fatalf("format = %q, want %q", got.Format, OpenInvoiceFormatQuickBooksReport)
			}
			if !got.AutoCreateMissingCustomers {
				t.Fatal("AutoCreateMissingCustomers = false, want true")
			}
			if !reflect.DeepEqual(got.Rows, tt.want) {
				t.Fatalf("rows\n got: %#v\nwant: %#v", got.Rows, tt.want)
			}
		})
	}
}

func TestParseOpenInvoicesOracleTotals(t *testing.T) {
	tests := []struct {
		file  string
		rows  int
		total int64
	}{
		// Maple Ridge (1200.00 - 150.00) plus Nordic 900.00. Atlas nets to zero.
		{"opening-balance/open-invoices.csv", 2, 195000},
		// Northwind (750.00 - 250.00) plus Juniper 420.00. Harbourline nets to zero.
		{"full-history-reconstruction/open-invoices.csv", 2, 92000},
	}

	for _, tt := range tests {
		got, err := ParseOpenInvoices(fixture(t, tt.file))
		if err != nil {
			t.Fatalf("%s: ParseOpenInvoices: %v", tt.file, err)
		}
		if len(got.Rows) != tt.rows {
			t.Fatalf("%s: rows = %d, want %d", tt.file, len(got.Rows), tt.rows)
		}
		if total := totalOpenInvoiceCents(got.Rows); total != tt.total {
			t.Fatalf("%s: total = %d, want %d", tt.file, total, tt.total)
		}
	}
}

func TestParseOpenBillsOracleFixtures(t *testing.T) {
	tests := []struct {
		name string
		file string
		want []OpenBillRow
	}{
		{
			name: "opening-balance",
			file: "opening-balance/open-bills.csv",
			want: []OpenBillRow{
				{
					Row:                   2,
					VendorDisplayName:     "Prairie Paper Supply",
					BillNo:                "BILL-300",
					VendorReference:       "PO-77",
					BillDate:              "2026-04-05",
					DueDate:               "2026-05-05",
					BalanceRemainingCents: 42500,
					HasBalance:            true,
					RawBalance:            "425.00",
					Memo:                  "Synthetic opening bill",
				},
				{
					Row:                   3,
					VendorDisplayName:     "Atlas Equipment Rental",
					BillNo:                "BILL-301",
					VendorReference:       "RENT-19",
					BillDate:              "2026-06-01",
					DueDate:               "2026-07-01",
					BalanceRemainingCents: 90000,
					HasBalance:            true,
					RawBalance:            "900.00",
					Memo:                  "Synthetic opening bill",
				},
			},
		},
		{
			name: "full-history-reconstruction",
			file: "full-history-reconstruction/open-bills.csv",
			want: []OpenBillRow{
				{
					Row:                   2,
					VendorDisplayName:     "Copperline Fabrication",
					BillNo:                "BILL-OPEN-601",
					VendorReference:       "PO-601",
					BillDate:              "2025-11-05",
					DueDate:               "2025-12-05",
					BalanceRemainingCents: 64000,
					HasBalance:            true,
					RawBalance:            "640.00",
					Memo:                  "Synthetic opening bill",
				},
				{
					Row:                   3,
					VendorDisplayName:     "Summit Paper Co.",
					BillNo:                "BILL-OPEN-602",
					VendorReference:       "PO-602",
					BillDate:              "2025-12-10",
					DueDate:               "2026-01-10",
					BalanceRemainingCents: 26000,
					HasBalance:            true,
					RawBalance:            "260.00",
					Memo:                  "Synthetic opening bill",
				},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ParseOpenBills(fixture(t, tt.file))
			if err != nil {
				t.Fatalf("ParseOpenBills: %v", err)
			}
			if !reflect.DeepEqual(got.Rows, tt.want) {
				t.Fatalf("rows\n got: %#v\nwant: %#v", got.Rows, tt.want)
			}
		})
	}
}

func TestParseOpenBillsOracleTotals(t *testing.T) {
	tests := []struct {
		file  string
		total int64
	}{
		{"opening-balance/open-bills.csv", 132500},
		{"full-history-reconstruction/open-bills.csv", 90000},
	}

	for _, tt := range tests {
		got, err := ParseOpenBills(fixture(t, tt.file))
		if err != nil {
			t.Fatalf("%s: ParseOpenBills: %v", tt.file, err)
		}
		if total := totalOpenBillCents(got.Rows); total != tt.total {
			t.Fatalf("%s: total = %d, want %d", tt.file, total, tt.total)
		}
	}
}

func TestParseOpenInvoicesTemplate(t *testing.T) {
	input := "customer_display_name,invoice_no,invoice_date,due_date,balance_remaining,memo\n" +
		`Acme Construction Ltd.,INV-1042,2026-06-15,2026-07-15,"1,250.00",Carried over from QuickBooks` + "\n" +
		"\n" +
		",INV-2,,,100,\n" +
		"Acme Construction Ltd.,INV-3,not-a-date,,abc,Invalid balance\n" +
		"Acme Construction Ltd.,INV-4,,,0,\n"

	got, err := ParseOpenInvoices(strings.NewReader(input))
	if err != nil {
		t.Fatalf("ParseOpenInvoices: %v", err)
	}

	if got.Format != OpenInvoiceFormatTemplate {
		t.Fatalf("format = %q, want %q", got.Format, OpenInvoiceFormatTemplate)
	}
	if got.AutoCreateMissingCustomers {
		t.Fatal("AutoCreateMissingCustomers = true, want false")
	}

	want := []OpenInvoiceRow{
		{
			Row:                   2,
			CustomerDisplayName:   "Acme Construction Ltd.",
			InvoiceNo:             "INV-1042",
			InvoiceDate:           "2026-06-15",
			DueDate:               "2026-07-15",
			BalanceRemainingCents: 125000,
			HasBalance:            true,
			RawBalance:            "1,250.00",
			Memo:                  "Carried over from QuickBooks",
		},
		{
			Row:                   3,
			InvoiceNo:             "INV-2",
			BalanceRemainingCents: 10000,
			HasBalance:            true,
			RawBalance:            "100",
		},
		{
			Row:                   4,
			CustomerDisplayName:   "Acme Construction Ltd.",
			InvoiceNo:             "INV-3",
			InvoiceDate:           "not-a-date",
			BalanceRemainingCents: 0,
			HasBalance:            false,
			RawBalance:            "abc",
			Memo:                  "Invalid balance",
		},
		{
			Row:                   5,
			CustomerDisplayName:   "Acme Construction Ltd.",
			InvoiceNo:             "INV-4",
			BalanceRemainingCents: 0,
			HasBalance:            true,
			RawBalance:            "0",
		},
	}
	if !reflect.DeepEqual(got.Rows, want) {
		t.Fatalf("rows\n got: %#v\nwant: %#v", got.Rows, want)
	}
}

func TestParseOpenInvoicesQuickBooksNetsOldestFirst(t *testing.T) {
	input := "QuickBooks Desktop\n" +
		"Open Invoices\n" +
		"As of Jul 31, 2026\n" +
		",Type,Date,Num,P. O. #,Terms,Due Date,Aging,Open Balance\n" +
		"Cedar Ridge Studio,,,,,,,,\n" +
		`,Invoice,2026-06-01,LATE-1,,,2026-07-01,,"100.00"` + "\n" +
		`,Invoice,2026-05-01,EARLY-1,,,2026-06-01,,"100.00"` + "\n" +
		",Payment,2026-05-15,,,,,,-150.00\n" +
		"Total Cedar Ridge Studio,,,,,,,,\n"

	got, err := ParseOpenInvoices(strings.NewReader(input))
	if err != nil {
		t.Fatalf("ParseOpenInvoices: %v", err)
	}

	// The oldest invoice is fully covered; the newer one keeps 50.00.
	want := []OpenInvoiceRow{
		{
			Row:                   2,
			CustomerDisplayName:   "Cedar Ridge Studio",
			InvoiceNo:             "LATE-1",
			InvoiceDate:           "2026-06-01",
			DueDate:               "2026-07-01",
			BalanceRemainingCents: 5000,
			HasBalance:            true,
			RawBalance:            "50.00",
		},
	}
	if !reflect.DeepEqual(got.Rows, want) {
		t.Fatalf("rows\n got: %#v\nwant: %#v", got.Rows, want)
	}
}

func TestParseOpenInvoicesQuickBooksFallbackInvoiceNumber(t *testing.T) {
	input := "QuickBooks Desktop\n" +
		"Open Invoices\n" +
		",Type,Date,Num,P. O. #,Terms,Due Date,Aging,Open Balance\n" +
		"Atlas Equipment Rental,,,,,,,,\n" +
		`,Invoice,2026-04-01,,,,"2026-05-01",,"500.00"` + "\n" +
		`,Invoice,2026-04-15,,,,"2026-05-15",,"300.00"` + "\n" +
		",Payment,2026-04-20,,,,,,-600.00\n" +
		"Total Atlas Equipment Rental,,,,,,,,\n" +
		"Juniper Works,,,,,,,,\n" +
		`,Invoice,2026-05-01,,,,"2026-06-01",,"80.00"` + "\n" +
		"Total Juniper Works,,,,,,,,\n"

	got, err := ParseOpenInvoices(strings.NewReader(input))
	if err != nil {
		t.Fatalf("ParseOpenInvoices: %v", err)
	}

	// The first Atlas item is fully covered but still counts in the fallback
	// index, so the emitted item is n=2. Juniper has a single positive item.
	want := []OpenInvoiceRow{
		{
			Row:                   2,
			CustomerDisplayName:   "Atlas Equipment Rental",
			InvoiceNo:             "OB-Atlas Equipment Rental-2",
			InvoiceDate:           "2026-04-15",
			DueDate:               "2026-05-15",
			BalanceRemainingCents: 20000,
			HasBalance:            true,
			RawBalance:            "200.00",
		},
		{
			Row:                   3,
			CustomerDisplayName:   "Juniper Works",
			InvoiceNo:             "OB-Juniper Works-1",
			InvoiceDate:           "2026-05-01",
			DueDate:               "2026-06-01",
			BalanceRemainingCents: 8000,
			HasBalance:            true,
			RawBalance:            "80.00",
		},
	}
	if !reflect.DeepEqual(got.Rows, want) {
		t.Fatalf("rows\n got: %#v\nwant: %#v", got.Rows, want)
	}
}

func TestOpenInvoicesBOMAndWindows1252(t *testing.T) {
	t.Run("quickbooks report", func(t *testing.T) {
		// 0xE9 and 0xE8 are é and è in Windows-1252, invalid UTF-8 alone.
		input := "\uFEFFQuickBooks Desktop\n" +
			"Open Invoices\n" +
			",Type,Date,Num,P. O. #,Terms,Due Date,Aging,Open Balance\n" +
			"Caf\xe9 Cr\xe8me,,,,,,,,\n" +
			`,Invoice,2026-05-10,INV-1,,,2026-06-10,,"100.00"` + "\n" +
			"Total Caf\xe9 Cr\xe8me,,,,,,,,\n"

		got, err := ParseOpenInvoices(strings.NewReader(input))
		if err != nil {
			t.Fatalf("ParseOpenInvoices: %v", err)
		}
		if len(got.Rows) != 1 {
			t.Fatalf("rows = %d, want 1", len(got.Rows))
		}
		if got.Rows[0].CustomerDisplayName != "Café Crème" {
			t.Fatalf("customer = %q, want Café Crème", got.Rows[0].CustomerDisplayName)
		}
	})

	t.Run("template", func(t *testing.T) {
		input := "\uFEFFcustomer_display_name,invoice_no,balance_remaining\n" +
			"Caf\xe9 Cr\xe8me,INV-1,10.00\n"

		got, err := ParseOpenInvoices(strings.NewReader(input))
		if err != nil {
			t.Fatalf("ParseOpenInvoices: %v", err)
		}
		if len(got.Rows) != 1 {
			t.Fatalf("rows = %d, want 1", len(got.Rows))
		}
		if got.Rows[0].CustomerDisplayName != "Café Crème" {
			t.Fatalf("customer = %q, want Café Crème", got.Rows[0].CustomerDisplayName)
		}
	})
}

func TestOpenBillBOMAndWindows1252(t *testing.T) {
	input := "\uFEFFvendor_display_name,bill_no,balance_remaining\n" +
		"Caf\xe9 Fournitures,BILL-1,10.00\n"

	got, err := ParseOpenBills(strings.NewReader(input))
	if err != nil {
		t.Fatalf("ParseOpenBills: %v", err)
	}
	if len(got.Rows) != 1 {
		t.Fatalf("rows = %d, want 1", len(got.Rows))
	}
	if got.Rows[0].VendorDisplayName != "Café Fournitures" {
		t.Fatalf("vendor = %q, want Café Fournitures", got.Rows[0].VendorDisplayName)
	}
}

func TestOpenInvoiceMissingHeaders(t *testing.T) {
	_, err := ParseOpenInvoices(strings.NewReader("customer_display_name,invoice_no\nAcme,INV-1\n"))
	if err == nil {
		t.Fatal("error = nil, want missing-column error")
	}
	if err.Error() != "CSV is missing required column(s): balance_remaining" {
		t.Fatalf("err = %q", err)
	}
}

func TestOpenBillMissingHeaders(t *testing.T) {
	_, err := ParseOpenBills(strings.NewReader("memo\nAnything\n"))
	if err == nil {
		t.Fatal("error = nil, want missing-column error")
	}
	if err.Error() != "CSV is missing required column(s): vendor_display_name, bill_no, balance_remaining" {
		t.Fatalf("err = %q", err)
	}
}

func TestOpenInvoiceEmptyFile(t *testing.T) {
	_, err := ParseOpenInvoices(strings.NewReader(""))
	if err == nil {
		t.Fatal("error = nil, want empty-file error")
	}
	if err.Error() != "CSV file is empty." {
		t.Fatalf("err = %q", err)
	}
}

func TestOpenBillEmptyFile(t *testing.T) {
	_, err := ParseOpenBills(strings.NewReader(""))
	if err == nil {
		t.Fatal("error = nil, want empty-file error")
	}
	if err.Error() != "CSV file is empty." {
		t.Fatalf("err = %q", err)
	}
}

func TestOpenInvoiceNilReader(t *testing.T) {
	if _, err := ParseOpenInvoices(nil); err == nil {
		t.Fatal("ParseOpenInvoices(nil) error = nil, want error")
	}
}

func TestOpenBillNilReader(t *testing.T) {
	if _, err := ParseOpenBills(nil); err == nil {
		t.Fatal("ParseOpenBills(nil) error = nil, want error")
	}
}

func TestOpenInvoiceCentOverflow(t *testing.T) {
	input := "customer_display_name,invoice_no,balance_remaining\n" +
		"Acme,INV-1,99999999999999999999\n"

	_, err := ParseOpenInvoices(strings.NewReader(input))
	if err == nil {
		t.Fatal("error = nil, want overflow error")
	}
	if !strings.Contains(err.Error(), "exceeds int64 cents") {
		t.Fatalf("err = %q", err)
	}
}

func TestOpenBillCentOverflow(t *testing.T) {
	input := "vendor_display_name,bill_no,balance_remaining\n" +
		"Acme,BILL-1,99999999999999999999\n"

	_, err := ParseOpenBills(strings.NewReader(input))
	if err == nil {
		t.Fatal("error = nil, want overflow error")
	}
	if !strings.Contains(err.Error(), "exceeds int64 cents") {
		t.Fatalf("err = %q", err)
	}
}

func totalOpenInvoiceCents(rows []OpenInvoiceRow) int64 {
	var total int64
	for _, row := range rows {
		total += row.BalanceRemainingCents
	}
	return total
}

func totalOpenBillCents(rows []OpenBillRow) int64 {
	var total int64
	for _, row := range rows {
		total += row.BalanceRemainingCents
	}
	return total
}
