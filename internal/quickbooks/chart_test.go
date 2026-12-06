package quickbooks

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

type failingReader struct {
	err error
}

func (r failingReader) Read([]byte) (int, error) {
	return 0, r.err
}

func fixture(t *testing.T, relative string) *os.File {
	t.Helper()

	path := filepath.Join("..", "..", "migration", "oracles", "fixtures", "quickbooks", relative)
	file, err := os.Open(path)
	if err != nil {
		t.Fatalf("open fixture %s: %v", path, err)
	}
	t.Cleanup(func() { _ = file.Close() })
	return file
}

func TestParseChartTemplate(t *testing.T) {
	input := "ignored preamble\n" +
		" Code , NAME ,SubType,parent_code, description \n" +
		"6110, Vehicle Expenses , EXPENSE ,,Fleet costs\n" +
		"6120,Fuel,expense,6110,\n"

	chart, err := ParseChart(strings.NewReader(input))
	if err != nil {
		t.Fatalf("parse template: %v", err)
	}

	if chart.Format != FormatTemplate {
		t.Fatalf("format = %q, want %q", chart.Format, FormatTemplate)
	}
	if !chart.OK() {
		t.Fatalf("unexpected diagnostics: %+v", chart.Diagnostics)
	}
	if len(chart.Rows) != 2 {
		t.Fatalf("rows = %d, want 2", len(chart.Rows))
	}

	parent := chart.Rows[0]
	if parent.Row != 2 || parent.Code != "6110" || parent.Name != "Vehicle Expenses" ||
		parent.Subtype != SubtypeExpense || parent.Type != AccountTypeExpense ||
		parent.ParentCode != "" || parent.Description != "Fleet costs" {
		t.Fatalf("parent row = %+v", parent)
	}

	child := chart.Rows[1]
	if child.Row != 3 || child.Code != "6120" || child.Name != "Fuel" ||
		child.Subtype != SubtypeExpense || child.Type != AccountTypeExpense ||
		child.ParentCode != "6110" {
		t.Fatalf("child row = %+v", child)
	}
}

func TestParseChartAccountListingPreamblePaddingAndBOM(t *testing.T) {
	input := "\uFEFF" +
		",,Account,,Type,,Balance Total,,Description,,Accnt. #,,Tax Line\n" +
		",,8801 · Cash - Bank of Montreal,,Bank,,401.12,,,,8801,,<Unassigned>\n" +
		",,8802 · Trade Payable,,Accounts Payable,,0.00,,,,8802,,<Unassigned>\n" +
		",,8803 · Undeposited Funds,,Other Current Asset,,0.00,,,,8803,,<Unassigned>\n" +
		",,Reconciliation Discrepancies,,Expense,,,,Bank rec diffs,,,,<Unassigned>\n"

	chart, err := ParseChart(strings.NewReader(input))
	if err != nil {
		t.Fatalf("parse account listing: %v", err)
	}

	if chart.Format != FormatAccountListing {
		t.Fatalf("format = %q, want %q", chart.Format, FormatAccountListing)
	}
	if !chart.OK() {
		t.Fatalf("unexpected diagnostics: %+v", chart.Diagnostics)
	}
	if len(chart.Rows) != 4 {
		t.Fatalf("rows = %d, want 4", len(chart.Rows))
	}

	bank := chart.Rows[0]
	if bank.Row != 2 || bank.Code != "8801" || bank.Name != "Cash - Bank of Montreal" ||
		bank.Subtype != SubtypeBank || bank.Type != AccountTypeAsset ||
		bank.Path != "Cash - Bank of Montreal" || bank.ParentLabel != "" {
		t.Fatalf("bank row = %+v", bank)
	}

	payable := chart.Rows[1]
	if payable.Code != "8802" || payable.Subtype != SubtypeAccountsPayable || payable.Type != AccountTypeLiability {
		t.Fatalf("payable row = %+v", payable)
	}

	undeposited := chart.Rows[2]
	if undeposited.Code != "8803" || undeposited.Subtype != SubtypeUndepositedFunds ||
		undeposited.Type != AccountTypeAsset {
		t.Fatalf("undeposited row = %+v", undeposited)
	}

	numberless := chart.Rows[3]
	if numberless.Row != 5 || numberless.Code != "" ||
		numberless.Name != "Reconciliation Discrepancies" ||
		numberless.Subtype != SubtypeExpense || numberless.Type != AccountTypeExpense ||
		numberless.Description != "Bank rec diffs" || numberless.Path != "Reconciliation Discrepancies" {
		t.Fatalf("numberless row = %+v", numberless)
	}
}

func TestParseChartQuickBooksHierarchyWithoutNumbers(t *testing.T) {
	input := "Account,Type,Accnt. #,Description\n" +
		"Domian Name Reg/Renew,Expense,,\n" +
		"Pass Through Expense,Expense,,\n" +
		"Pass Through Expense:Hosting,Expense,,\n" +
		"Pass Through Expense:Hosting:Domian Name Reg/Renew,Expense,,\n" +
		"Pass Through Expense:Hosting:Email Hosting,Expense,,\n"

	chart, err := ParseChart(strings.NewReader(input))
	if err != nil {
		t.Fatalf("parse hierarchy: %v", err)
	}
	if !chart.OK() {
		t.Fatalf("unexpected diagnostics: %+v", chart.Diagnostics)
	}
	if len(chart.Rows) != 5 {
		t.Fatalf("rows = %d, want 5", len(chart.Rows))
	}

	topLevel := chart.Rows[0]
	if topLevel.Code != "" || topLevel.Name != "Domian Name Reg/Renew" ||
		topLevel.Path != "Domian Name Reg/Renew" || topLevel.ParentLabel != "" || topLevel.ParentNumber != "" {
		t.Fatalf("top-level row = %+v", topLevel)
	}

	hosting := chart.Rows[2]
	if hosting.Name != "Hosting" || hosting.Path != "Pass Through Expense:Hosting" ||
		hosting.ParentLabel != "Pass Through Expense" || hosting.ParentNumber != "" ||
		hosting.ParentPathKey() != "pass through expense" {
		t.Fatalf("hosting row = %+v", hosting)
	}

	nested := chart.Rows[3]
	if nested.Name != "Domian Name Reg/Renew" ||
		nested.Path != "Pass Through Expense:Hosting:Domian Name Reg/Renew" ||
		nested.ParentLabel != "Pass Through Expense:Hosting" || nested.ParentNumber != "" {
		t.Fatalf("nested row = %+v", nested)
	}
}

func TestParseChartQuickBooksHierarchyWithNumbers(t *testing.T) {
	input := "Account,Type,Accnt. #\n" +
		"6000 · Pass Through Expense,Expense,6000\n" +
		"6000 · Pass Through Expense:6010 · Hosting,Expense,6010\n" +
		"6000 · Pass Through Expense:6010 · Hosting:6011 · Domain Names,Expense,6011\n"

	chart, err := ParseChart(strings.NewReader(input))
	if err != nil {
		t.Fatalf("parse numbered hierarchy: %v", err)
	}
	if !chart.OK() {
		t.Fatalf("unexpected diagnostics: %+v", chart.Diagnostics)
	}

	hosting := chart.Rows[1]
	if hosting.Code != "6010" || hosting.Name != "Hosting" ||
		hosting.Path != "Pass Through Expense:Hosting" ||
		hosting.ParentLabel != "Pass Through Expense" || hosting.ParentNumber != "6000" ||
		hosting.PathKey() != "pass through expense:hosting" {
		t.Fatalf("hosting row = %+v", hosting)
	}

	nested := chart.Rows[2]
	if nested.Code != "6011" || nested.Name != "Domain Names" ||
		nested.Path != "Pass Through Expense:Hosting:Domain Names" ||
		nested.ParentLabel != "Pass Through Expense:Hosting" || nested.ParentNumber != "6010" {
		t.Fatalf("nested row = %+v", nested)
	}
}

func TestParseChartQuickBooksNumberColumnAliases(t *testing.T) {
	tests := []struct {
		name   string
		header string
		row    string
		want   string
	}{
		{name: "accnt. #", header: "Accnt. #", row: "9001", want: "9001"},
		{name: "accnt.#", header: "Accnt.#", row: "9002", want: "9002"},
		{name: "account #", header: "Account #", row: "9003", want: "9003"},
		{name: "number", header: "Number", row: "9004", want: "9004"},
		{name: "label fallback", header: "Number", row: "", want: "9005"},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			label := "9005 · Label Account"
			if test.row != "" {
				label = "Label Account"
			}
			input := "Account,Type," + test.header + "\n" + label + ",Bank," + test.row + "\n"

			chart, err := ParseChart(strings.NewReader(input))
			if err != nil {
				t.Fatalf("parse: %v", err)
			}
			if len(chart.Rows) != 1 || chart.Rows[0].Code != test.want {
				t.Fatalf("rows = %+v, want code %q", chart.Rows, test.want)
			}
		})
	}
}

func TestParseChartHeaderSelectionAndDuplicateHeaders(t *testing.T) {
	t.Run("native template wins", func(t *testing.T) {
		input := "code,name,subtype,Account,Type\n" +
			"1,Template Row,expense,QB Row,Bank\n"

		chart, err := ParseChart(strings.NewReader(input))
		if err != nil {
			t.Fatalf("parse: %v", err)
		}
		if chart.Format != FormatTemplate || chart.Rows[0].Name != "Template Row" ||
			chart.Rows[0].ParentCode != "" || chart.Rows[0].Path != "" {
			t.Fatalf("chart = %+v", chart)
		}
	})

	t.Run("first duplicate header wins", func(t *testing.T) {
		input := "Account,Type,Description,Description\n" +
			"1000 · Bank,Bank,first,second\n"

		chart, err := ParseChart(strings.NewReader(input))
		if err != nil {
			t.Fatalf("parse: %v", err)
		}
		if chart.Rows[0].Description != "first" {
			t.Fatalf("description = %q, want first", chart.Rows[0].Description)
		}
	})

	t.Run("preamble before header", func(t *testing.T) {
		input := "QuickBooks Desktop\nAccount Listing\nAs of Dec 31, 2025\n" +
			"Account,Type,Accnt. #\n" +
			"1000 · Bank,Bank,1000\n"

		chart, err := ParseChart(strings.NewReader(input))
		if err != nil {
			t.Fatalf("parse: %v", err)
		}
		if len(chart.Rows) != 1 || chart.Rows[0].Row != 2 {
			t.Fatalf("rows = %+v, want first data row 2", chart.Rows)
		}
	})
}

func TestParseChartWindows1252AndBOM(t *testing.T) {
	var input bytes.Buffer
	input.WriteString("Account,Type,Accnt. #,Description\n")
	input.Write([]byte{'1', '0', '0', '0', ' ', 0xB7, ' ', 'C', 'a', 'f', 0xE9, ',', 'B', 'a', 'n', 'k', ',', '1', '0', '0', '0', ',', 'O', 'w', 'n', 'e', 'r', 0x92, 's', ' ', 'e', 'q', 'u', 'i', 't', 'y', '\n'})

	chart, err := ParseChart(bytes.NewReader(input.Bytes()))
	if err != nil {
		t.Fatalf("parse Windows-1252: %v", err)
	}
	if len(chart.Rows) != 1 {
		t.Fatalf("rows = %d, want 1", len(chart.Rows))
	}

	row := chart.Rows[0]
	if row.Name != "Café" || row.Path != "Café" || row.Description != "Owner’s equity" {
		t.Fatalf("row = %+v", row)
	}

	for _, value := range []string{row.Name, row.Path, row.Description} {
		if !utf8.ValidString(value) {
			t.Fatalf("value is not valid UTF-8: %q", value)
		}
	}

	bomInput := "\uFEFFcode,name,subtype\n1,Bank,bank\n"
	bomChart, err := ParseChart(strings.NewReader(bomInput))
	if err != nil {
		t.Fatalf("parse BOM template: %v", err)
	}
	if bomChart.Format != FormatTemplate || len(bomChart.Rows) != 1 || bomChart.Rows[0].Code != "1" {
		t.Fatalf("BOM chart = %+v", bomChart)
	}
}

func TestParseChartQuotedFieldsAndEmbeddedNewlines(t *testing.T) {
	input := "code,name,subtype,description\n" +
		"1000,\"Bank, Main\",expense,\"Line one\nline two\"\n"

	chart, err := ParseChart(strings.NewReader(input))
	if err != nil {
		t.Fatalf("parse quoted CSV: %v", err)
	}
	if len(chart.Rows) != 1 {
		t.Fatalf("rows = %d, want 1", len(chart.Rows))
	}

	row := chart.Rows[0]
	if row.Name != "Bank, Main" || row.Description != "Line one\nline two" {
		t.Fatalf("row = %+v", row)
	}
}

func TestParseChartSkipsBlankRows(t *testing.T) {
	templateChart, err := ParseChart(strings.NewReader("code,name,subtype\n,,\n1000,Bank,bank\n"))
	if err != nil {
		t.Fatalf("parse blank template row: %v", err)
	}
	if len(templateChart.Rows) != 1 || templateChart.Rows[0].Code != "1000" || templateChart.Rows[0].Row != 2 {
		t.Fatalf("template chart = %+v", templateChart)
	}

	listingChart, err := ParseChart(strings.NewReader("Account,Type\n,\n1000 · Bank,Bank\n"))
	if err != nil {
		t.Fatalf("parse blank listing row: %v", err)
	}
	if len(listingChart.Rows) != 1 || listingChart.Rows[0].Code != "1000" || listingChart.Rows[0].Row != 2 {
		t.Fatalf("listing chart = %+v", listingChart)
	}
}

func TestParseChartReadErrors(t *testing.T) {
	readErr := errors.New("synthetic read failure")

	if _, err := ParseChart(failingReader{err: readErr}); !errors.Is(err, readErr) {
		t.Fatalf("header read error = %v, want %v", err, readErr)
	}

	input := io.MultiReader(
		strings.NewReader("code,name,subtype\n1000,Bank,bank\n"),
		failingReader{err: readErr},
	)
	if _, err := ParseChart(input); !errors.Is(err, readErr) {
		t.Fatalf("data read error = %v, want %v", err, readErr)
	}
}

func TestParseChartDiagnostics(t *testing.T) {
	t.Run("template", func(t *testing.T) {
		input := "preamble\ncode,name,subtype\n" +
			",Missing Code,expense\n" +
			"9000,,expense\n" +
			"9001,Valid,expense\n" +
			"9002,Bad,wat\n"

		chart, err := ParseChart(strings.NewReader(input))
		if err != nil {
			t.Fatalf("parse: %v", err)
		}
		if len(chart.Rows) != 4 {
			t.Fatalf("rows = %d, want 4", len(chart.Rows))
		}

		want := []Diagnostic{
			{Row: 2, Message: "code, name and subtype are required."},
			{Row: 3, Message: "code, name and subtype are required."},
			{Row: 5, Message: "Unknown subtype 'wat'. Valid values: " + validSubtypeList},
		}
		if len(chart.Diagnostics) != len(want) {
			t.Fatalf("diagnostics = %+v, want %+v", chart.Diagnostics, want)
		}
		for i := range want {
			if chart.Diagnostics[i] != want[i] {
				t.Fatalf("diagnostic %d = %+v, want %+v", i, chart.Diagnostics[i], want[i])
			}
		}
		if chart.Rows[3].Type != "" || chart.Rows[3].Subtype != Subtype("wat") {
			t.Fatalf("invalid subtype row = %+v", chart.Rows[3])
		}
	})

	t.Run("quickbooks", func(t *testing.T) {
		input := "QuickBooks Desktop\nAccount,Type\n" +
			"Numberless,Expense\n" +
			"Unknown Type,Mystery\n" +
			"Typeless,\n" +
			"1000 · Bank,\n"

		chart, err := ParseChart(strings.NewReader(input))
		if err != nil {
			t.Fatalf("parse: %v", err)
		}
		if len(chart.Rows) != 4 {
			t.Fatalf("rows = %d, want 4", len(chart.Rows))
		}
		if chart.Rows[0].Code != "" || chart.Rows[0].Subtype != SubtypeExpense {
			t.Fatalf("numberless row = %+v", chart.Rows[0])
		}
		if chart.Rows[1].Subtype != SubtypeOtherAsset || chart.Rows[1].Type != AccountTypeAsset {
			t.Fatalf("unknown type fallback row = %+v", chart.Rows[1])
		}

		want := []Diagnostic{
			{Row: 4, Message: "code, name and subtype are required."},
			{Row: 5, Message: "code, name and subtype are required."},
		}
		if len(chart.Diagnostics) != len(want) {
			t.Fatalf("diagnostics = %+v, want %+v", chart.Diagnostics, want)
		}
		for i := range want {
			if chart.Diagnostics[i] != want[i] {
				t.Fatalf("diagnostic %d = %+v, want %+v", i, chart.Diagnostics[i], want[i])
			}
		}
	})
}

func TestParseChartHeaderErrors(t *testing.T) {
	tests := []struct {
		name  string
		input string
	}{
		{name: "empty", input: ""},
		{name: "preamble only", input: "QuickBooks Desktop\nAccount Listing\n"},
		{name: "missing subtype", input: "code,name\n1,Bank\n"},
		{name: "missing account type", input: "Account,Accnt. #\n1000 · Bank,1000\n"},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			chart, err := ParseChart(strings.NewReader(test.input))
			if !errors.Is(err, ErrNoHeader) {
				t.Fatalf("error = %v, want ErrNoHeader", err)
			}
			if err.Error() != ErrNoHeader.Error() {
				t.Fatalf("error text = %q, want %q", err.Error(), ErrNoHeader.Error())
			}
			if len(chart.Rows) != 0 || len(chart.Diagnostics) != 0 {
				t.Fatalf("chart = %+v, want empty", chart)
			}
		})
	}

	if _, err := ParseChart(nil); err == nil {
		t.Fatal("nil reader must return an error")
	}
}

func TestParseChartHeaderOnly(t *testing.T) {
	chart, err := ParseChart(strings.NewReader("code,name,subtype\n"))
	if err != nil {
		t.Fatalf("parse header only: %v", err)
	}
	if chart.Format != FormatTemplate || len(chart.Rows) != 0 || !chart.OK() {
		t.Fatalf("chart = %+v", chart)
	}
}

func TestParseChartOracleFixtures(t *testing.T) {
	t.Run("account listing", func(t *testing.T) {
		chart, err := ParseChart(fixture(t, filepath.Join("full-history-journal-csv", "account-listing.csv")))
		if err != nil {
			t.Fatalf("parse fixture: %v", err)
		}
		if chart.Format != FormatAccountListing || !chart.OK() || len(chart.Rows) != 7 {
			t.Fatalf("chart = %+v", chart)
		}

		first := chart.Rows[0]
		if first.Row != 2 || first.Code != "102" || first.Name != "Bank of Montreal" ||
			first.Subtype != SubtypeBank || first.Type != AccountTypeAsset || first.Path != "Bank of Montreal" {
			t.Fatalf("first row = %+v", first)
		}

		last := chart.Rows[len(chart.Rows)-1]
		if last.Code != "869" || last.Name != "Salary - Funeral Operations" ||
			last.Subtype != SubtypeExpense || last.Type != AccountTypeExpense {
			t.Fatalf("last row = %+v", last)
		}
	})

	t.Run("opening balance with padding and numberless account", func(t *testing.T) {
		chart, err := ParseChart(fixture(t, filepath.Join("opening-balance", "accounts.csv")))
		if err != nil {
			t.Fatalf("parse fixture: %v", err)
		}
		if chart.Format != FormatAccountListing || !chart.OK() || len(chart.Rows) != 8 {
			t.Fatalf("chart = %+v", chart)
		}

		nested := chart.Rows[6]
		if nested.Code != "8811" || nested.Name != "Processing Fees" ||
			nested.Path != "Merchant Fees:Processing Fees" ||
			nested.ParentLabel != "Merchant Fees" || nested.ParentNumber != "8810" ||
			nested.ParentPathKey() != "merchant fees" {
			t.Fatalf("nested row = %+v", nested)
		}

		numberless := chart.Rows[7]
		if numberless.Code != "" || numberless.Name != "Reconciliation Discrepancies" ||
			numberless.Subtype != SubtypeExpense || numberless.Path != "Reconciliation Discrepancies" {
			t.Fatalf("numberless row = %+v", numberless)
		}
	})

	t.Run("template", func(t *testing.T) {
		chart, err := ParseChart(fixture(t, filepath.Join("full-history-reconstruction", "accounts.csv")))
		if err != nil {
			t.Fatalf("parse fixture: %v", err)
		}
		if chart.Format != FormatTemplate || !chart.OK() || len(chart.Rows) != 11 {
			t.Fatalf("chart = %+v", chart)
		}

		first := chart.Rows[0]
		if first.Code != "7001" || first.Name != "Operating Bank" ||
			first.Subtype != SubtypeBank || first.Type != AccountTypeAsset ||
			first.Description != "Synthetic operating account" {
			t.Fatalf("first row = %+v", first)
		}

		last := chart.Rows[len(chart.Rows)-1]
		if last.Code != "7090" || last.Name != "QB Opening Balance Equity" || last.Subtype != SubtypeEquity {
			t.Fatalf("last row = %+v", last)
		}
	})
}

func TestSubtypeMappings(t *testing.T) {
	tests := []struct {
		label string
		want  Subtype
	}{
		{label: "Bank", want: SubtypeBank},
		{label: "Accounts Receivable", want: SubtypeAccountsReceivable},
		{label: "ar", want: SubtypeAccountsReceivable},
		{label: "Other Current Asset", want: SubtypeCurrentAsset},
		{label: "OCASSET", want: SubtypeCurrentAsset},
		{label: "Fixed Asset", want: SubtypeFixedAsset},
		{label: "fixasset", want: SubtypeFixedAsset},
		{label: "Other Asset", want: SubtypeOtherAsset},
		{label: "oasset", want: SubtypeOtherAsset},
		{label: "Accounts Payable", want: SubtypeAccountsPayable},
		{label: "ap", want: SubtypeAccountsPayable},
		{label: "Credit Card", want: SubtypeCreditCard},
		{label: "ccard", want: SubtypeCreditCard},
		{label: "Other Current Liability", want: SubtypeCurrentLiability},
		{label: "ocliab", want: SubtypeCurrentLiability},
		{label: "Long Term Liability", want: SubtypeLongTermLiability},
		{label: "ltliab", want: SubtypeLongTermLiability},
		{label: "Equity", want: SubtypeEquity},
		{label: "Income", want: SubtypeIncome},
		{label: "inc", want: SubtypeIncome},
		{label: "Other Income", want: SubtypeOtherIncome},
		{label: "exinc", want: SubtypeOtherIncome},
		{label: "Cost of Goods Sold", want: SubtypeCostOfGoodsSold},
		{label: "cogs", want: SubtypeCostOfGoodsSold},
		{label: "Expense", want: SubtypeExpense},
		{label: "exp", want: SubtypeExpense},
		{label: "Other Expense", want: SubtypeOtherExpense},
		{label: "exexp", want: SubtypeOtherExpense},
		{label: "Mystery Type", want: SubtypeOtherAsset},
	}

	for _, test := range tests {
		t.Run(test.label, func(t *testing.T) {
			if got := SubtypeForQuickBooksType(test.label); got != test.want {
				t.Fatalf("SubtypeForQuickBooksType(%q) = %q, want %q", test.label, got, test.want)
			}
			if !test.want.Valid() {
				t.Fatalf("%q is not a valid subtype", test.want)
			}
		})
	}
}

func TestSubtypeAccountTypes(t *testing.T) {
	tests := map[Subtype]AccountType{
		SubtypeBank:                  AccountTypeAsset,
		SubtypeAccountsReceivable:    AccountTypeAsset,
		SubtypeUndepositedFunds:      AccountTypeAsset,
		SubtypeInventory:             AccountTypeAsset,
		SubtypeCurrentAsset:          AccountTypeAsset,
		SubtypeFixedAsset:            AccountTypeAsset,
		SubtypeOtherAsset:            AccountTypeAsset,
		SubtypeAccountsPayable:       AccountTypeLiability,
		SubtypeCreditCard:            AccountTypeLiability,
		SubtypeTaxPayable:            AccountTypeLiability,
		SubtypeCurrentLiability:      AccountTypeLiability,
		SubtypeLongTermLiability:     AccountTypeLiability,
		SubtypeOtherLiability:        AccountTypeLiability,
		SubtypeEquity:                AccountTypeEquity,
		SubtypeRetainedEarnings:      AccountTypeEquity,
		SubtypeUnrestrictedNetAssets: AccountTypeEquity,
		SubtypeRestrictedNetAssets:   AccountTypeEquity,
		SubtypeEndowmentNetAssets:    AccountTypeEquity,
		SubtypeIncome:                AccountTypeIncome,
		SubtypeOtherIncome:           AccountTypeIncome,
		SubtypeCostOfGoodsSold:       AccountTypeExpense,
		SubtypeExpense:               AccountTypeExpense,
		SubtypeOtherExpense:          AccountTypeExpense,
	}

	for subtype, want := range tests {
		if got := subtype.AccountType(); got != want {
			t.Fatalf("%q account type = %q, want %q", subtype, got, want)
		}
	}

	if Subtype("not_a_subtype").Valid() || Subtype("not_a_subtype").AccountType() != "" {
		t.Fatal("unknown subtype must be invalid and have no account type")
	}

	if got, ok := ParseSubtype(" EXPENSE "); !ok || got != SubtypeExpense {
		t.Fatalf("ParseSubtype = %q, %v", got, ok)
	}
	if got, ok := ParseSubtype("not_a_subtype"); ok || got != Subtype("not_a_subtype") {
		t.Fatalf("ParseSubtype invalid = %q, %v", got, ok)
	}
}
