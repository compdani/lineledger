package companies

import (
	"testing"
)

func TestUSStandardChartMatchesAmericanDefaults(t *testing.T) {
	features := map[string]bool{
		"inventory": true, "employees": true, "fixed_assets": true,
		"sales_tax": true,
	}
	rows := BuildChart("general", "sole_proprietorship", false, features)
	if len(rows) != len(USChart()) {
		t.Fatalf("standard general chart has %d rows, want %d", len(rows), len(USChart()))
	}
	for i, want := range USChart() {
		got := rows[i]
		if got.Code != want.Code || got.Name != want.Name || got.Subtype != want.Subtype || got.IsSystem != want.IsSystem || got.Description != want.Description {
			t.Fatalf("row %d = %+v, want %+v", i, got, want)
		}
		if !got.DefaultSelected {
			t.Fatalf("%s must be default selected", got.Code)
		}
		if isCoreCode(want.Code) != got.Locked {
			t.Fatalf("%s locked = %v, want %v", got.Code, got.Locked, isCoreCode(want.Code))
		}
	}
}

func isCoreCode(code string) bool {
	for _, row := range usCoreAccounts {
		if row.Code == code {
			return true
		}
	}
	return false
}

func TestChartFeatureGatesDropOnlyTheUnusedAccounts(t *testing.T) {
	rows := BuildChart("retail", "corporation", false, map[string]bool{
		"inventory": false, "employees": false, "fixed_assets": false, "sales_tax": false,
	})
	codes := map[string]bool{}
	for _, row := range rows {
		codes[row.Code] = true
	}
	for _, code := range []string{"1400", "5000", "2300", "2200", "1500", "1510"} {
		if codes[code] {
			t.Fatalf("gated account %s must be dropped", code)
		}
	}
	for _, code := range []string{"1000", "1100", "2000", "3900", "5100"} {
		if !codes[code] {
			t.Fatalf("core account %s must remain", code)
		}
	}
}

func TestChartMissingFeatureKeysDefaultOn(t *testing.T) {
	rows := BuildChart("general", "other", false, map[string]bool{"inventory": true})
	codes := map[string]bool{}
	for _, row := range rows {
		codes[row.Code] = true
	}
	for _, code := range []string{"2200", "2300", "1500"} {
		if !codes[code] {
			t.Fatalf("missing feature key must keep %s, like Laravel's ?? true", code)
		}
	}
}

func TestChartMinimalKeepsOnlyTheCore(t *testing.T) {
	rows := BuildChart("restaurant", "other", true, nil)
	if len(rows) != len(USCoreChart()) {
		t.Fatalf("minimal chart has %d rows, want %d", len(rows), len(USCoreChart()))
	}
	for i, want := range USCoreChart() {
		if rows[i].Code != want.Code {
			t.Fatalf("minimal row %d = %s, want %s", i, rows[i].Code, want.Code)
		}
	}
}

func TestChartOrganizationTypeEquityAndNonProfitScaffolding(t *testing.T) {
	corp := BuildChart("general", "corporation", false, nil)
	if nameOf(corp, "3100") != "Common Stock" || nameOf(corp, "3200") != "Shareholder Distributions" {
		t.Fatalf("corporation equity = %q / %q", nameOf(corp, "3100"), nameOf(corp, "3200"))
	}
	club := BuildChart("general", "club", false, nil)
	if nameOf(club, "3900") != "Net Assets" || nameOf(club, "3000") != "Opening Balance Net Assets" {
		t.Fatalf("club equity rename = %q / %q", nameOf(club, "3900"), nameOf(club, "3000"))
	}
	for _, code := range []string{"2510", "3100", "4200"} {
		if nameOf(club, code) == "" {
			t.Fatalf("club missing %s", code)
		}
	}
	npo := BuildChart("general", "non_profit", false, nil)
	for _, code := range []string{"2500", "2510", "3100", "3200"} {
		if nameOf(npo, code) == "" {
			t.Fatalf("non-profit missing %s", code)
		}
	}
	if nameOf(npo, "3300") != "" {
		t.Fatal("endowment net assets is charity-only")
	}
	charity := BuildChart("general", "charity", false, nil)
	if nameOf(charity, "3300") != "Endowment Net Assets" {
		t.Fatal("charity must gain endowment net assets")
	}
}

func TestSelectChartRowsHonoursLockedAndExplicitSelection(t *testing.T) {
	rows := []ChartRow{
		{Code: "1000", Locked: false},
		{Code: "1100", Locked: true},
		{Code: "2000", Locked: true},
	}
	if got := SelectChartRows(rows, nil); len(got) != 3 {
		t.Fatalf("nil selection keeps every row, got %d", len(got))
	}
	got := SelectChartRows(rows, []string{"1000", "9999"})
	if len(got) != 3 {
		t.Fatalf("explicit selection must keep locked rows plus known codes, got %d", len(got))
	}
	got = SelectChartRows(rows, []string{})
	if len(got) != 2 || got[0].Code != "1100" || got[1].Code != "2000" {
		t.Fatalf("empty selection keeps only locked rows, got %+v", got)
	}
}

func TestIndustryRecommendedFeaturesMatchLaravel(t *testing.T) {
	cases := map[string][]string{
		"general":               {},
		"contractor":            {"inventory", "fixed_assets", "estimates", "employees"},
		"non_profit":            {"employees", "fixed_assets", "membership", "fundraising"},
		"manufacturing":         {"inventory", "fixed_assets", "estimates", "employees"},
		"retail":                {"inventory", "fixed_assets"},
		"professional_services": {"employees", "estimates"},
		"health_wellness":       {"recurring_invoices", "membership"},
		"restaurant":            {"inventory", "fixed_assets", "employees"},
		"real_estate":           {"employees", "fixed_assets"},
		"freelancer":            {},
	}
	for value, on := range cases {
		industry := IndustryByValue(value)
		for _, module := range []string{"inventory", "employees", "fixed_assets", "estimates", "sales_orders", "recurring_invoices", "recurring_bills", "classes", "locations", "budgets", "membership", "fundraising"} {
			want := contains(on, module)
			if industry.Recommended[module] != want {
				t.Fatalf("%s.%s = %v, want %v", value, module, industry.Recommended[module], want)
			}
		}
	}
}

func nameOf(rows []ChartRow, code string) string {
	for _, row := range rows {
		if row.Code == code {
			return row.Name
		}
	}
	return ""
}

func contains(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}
