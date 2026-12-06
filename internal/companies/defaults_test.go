package companies

import (
	"testing"
)

func TestUSChartMatchesLaravelAmericanDefaults(t *testing.T) {
	chart := USChart()
	if len(chart) != 33 {
		t.Fatalf("US chart rows = %d, want 33", len(chart))
	}
	seen := map[string]bool{}
	for _, row := range chart {
		if row.Code == "" || row.Name == "" || row.Subtype == "" {
			t.Fatalf("incomplete seed row: %#v", row)
		}
		if seen[row.Code] {
			t.Fatalf("duplicate account code %s", row.Code)
		}
		seen[row.Code] = true
		if row.Type() == "" || row.NormalBalance() == "" {
			t.Fatalf("%s has no type or normal balance", row.Code)
		}
	}

	wantSystem := []string{"1100", "1200", "1400", "2000", "2200", "2300", "3900", "5000"}
	for _, code := range wantSystem {
		row := chartByCode(t, chart, code)
		if !row.IsSystem {
			t.Fatalf("%s must be a system account", code)
		}
	}
	if row := chartByCode(t, chart, "1000"); row.Name != "Checking" || row.Subtype != "bank" {
		t.Fatalf("1000 = %#v", row)
	}
	if row := chartByCode(t, chart, "2200"); row.Name != "Sales Tax Payable" || row.Subtype != "tax_payable" {
		t.Fatalf("2200 = %#v", row)
	}
	if row := chartByCode(t, chart, "1510"); row.NormalBalance() != "debit" {
		t.Fatalf("1510 normal balance = %s, want debit (Laravel uses the FixedAsset subtype)", row.NormalBalance())
	}
	if row := chartByCode(t, chart, "2700"); row.Description == "" {
		t.Fatal("2700 should keep the Bank Loan description")
	}
}

func TestUSCoreChartIsThePostingMinimum(t *testing.T) {
	core := USCoreChart()
	if len(core) != 10 {
		t.Fatalf("US core chart rows = %d, want 10", len(core))
	}
	required := []string{"1000", "1100", "1200", "1400", "2000", "2200", "2300", "3000", "3900", "5000"}
	for _, code := range required {
		_ = chartByCode(t, core, code)
	}
	for _, row := range core {
		if row.Code == "6000" {
			t.Fatal("core chart unexpectedly contains an operating expense")
		}
	}
}

func TestUSPaymentAndTaxDefaults(t *testing.T) {
	terms := PaymentTermSeeds()
	if len(terms) != 4 || terms[0].Name != "Due on receipt" || terms[0].Days != 0 ||
		terms[3].Name != "Net 60" || terms[3].Days != 60 {
		t.Fatalf("payment terms = %#v", terms)
	}
	methods := PaymentMethodSeeds()
	if len(methods) != 5 || methods[0].Name != "Cash" || methods[1].Name != "Check" ||
		!methods[1].IsCheque || methods[2].Name != "ACH" || methods[3].Name != "Wire" ||
		methods[4].Name != "Credit card" || !methods[4].IsCard {
		t.Fatalf("payment methods = %#v", methods)
	}
	agencies := TaxAgencySeeds()
	if len(agencies) != 1 || agencies[0].Name != "State Department of Revenue" {
		t.Fatalf("tax agencies = %#v", agencies)
	}
	codes := TaxCodeSeeds()
	if len(codes) != 2 || codes[0].Code != "TAX" || codes[0].Name != "Sales Tax" ||
		codes[0].RateBasisPoints != 0 || codes[1].Code != "EX" || codes[1].Name != "Exempt" {
		t.Fatalf("tax codes = %#v", codes)
	}
	if rate := taxRatePercent(0); rate != "0" {
		t.Fatalf("0 basis points = %q, want 0", rate)
	}
	if rate := taxRatePercent(997); rate != "9.97" {
		t.Fatalf("997 basis points = %q, want 9.97", rate)
	}
	if rate := taxRatePercent(1300); rate != "13" {
		t.Fatalf("1300 basis points = %q, want 13", rate)
	}
}

func TestUSCapabilities(t *testing.T) {
	if len(InScopeCapabilities) != 2 {
		t.Fatalf("in-scope capabilities = %#v", InScopeCapabilities)
	}
	for _, capability := range InScopeCapabilities {
		if capability != CapabilityForm1099 && capability != CapabilityVendor1099Tracking {
			t.Fatalf("unexpected capability %q", capability)
		}
	}
}

func TestUSRegionsAndTimezoneDefaults(t *testing.T) {
	if len(USRegions) != 51 {
		t.Fatalf("US regions = %d, want 50 states and DC", len(USRegions))
	}
	if _, ok := NormalizeRegion("wa"); !ok {
		t.Fatal("wa should normalize to WA")
	}
	if _, ok := NormalizeRegion("QC"); ok {
		t.Fatal("QC is not a US state")
	}
	if _, ok := NormalizeRegion(""); !ok {
		t.Fatal("an empty region is allowed")
	}
	cases := map[string]string{
		"WA": "America/Los_Angeles",
		"AZ": "America/Phoenix",
		"CO": "America/Denver",
		"TX": "America/Chicago",
		"AK": "America/Anchorage",
		"HI": "Pacific/Honolulu",
		"":   "America/New_York",
	}
	for region, want := range cases {
		if got := DefaultTimezone(region); got != want {
			t.Fatalf("DefaultTimezone(%q) = %q, want %q", region, got, want)
		}
	}
}

func chartByCode(t *testing.T, rows []AccountSeed, code string) AccountSeed {
	t.Helper()
	for _, row := range rows {
		if row.Code == code {
			return row
		}
	}
	t.Fatalf("account code %s not found", code)
	return AccountSeed{}
}
