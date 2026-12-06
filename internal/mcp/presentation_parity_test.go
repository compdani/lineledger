package mcp

import (
	"strings"
	"testing"
	"time"

	"github.com/compdani/lineledger/internal/ledger"
)

func TestMoneyUsesUSCurrencyPresentation(t *testing.T) {
	for _, tc := range []struct {
		code  string
		cents ledger.Cents
		want  string
	}{
		{"USD", 123456, "$1,234.56"},
		{"CAD", 123456, "CA$1,234.56"},
		{"EUR", -123456, "-€1,234.56"},
		{"GBP", 123456, "£1,234.56"},
		{"JPY", 123456, "¥1,235"},
	} {
		if got := moneyInCurrency(tc.code, tc.cents); got != tc.want {
			t.Errorf("%s %d = %q, want %q", tc.code, tc.cents, got, tc.want)
		}
	}
}

func TestCompanyProfileShowsUSFilingAndContributionMethod(t *testing.T) {
	f := newTestMCP(t)
	key := f.credential(1, []string{"*"}, time.Time{}, time.Time{})
	for _, tc := range []struct{ org, method, label string }{
		{"non_profit", "restricted_fund", "Restricted fund method"},
		{"club", "deferral", "Deferral method"},
		{"charity", "", "Deferral (default)"},
		{"sole_proprietorship", "", ""},
	} {
		f.company.Set("organization_type", tc.org)
		f.company.Set("contribution_method", tc.method)
		if err := f.app.Save(f.company); err != nil {
			t.Fatal(err)
		}
		profile := f.call(QAPath, key, "company-profile-tool", nil)
		if profile.IsError {
			t.Fatal(profile.Content[0].Text)
		}
		text := profile.Content[0].Text
		if !strings.Contains(text, "CRA filing: none (non-Canadian, or an organization type with no CRA return).") {
			t.Fatalf("missing filing status for %s: %s", tc.org, text)
		}
		if tc.label != "" && !strings.Contains(text, "Contribution method: "+tc.label) {
			t.Fatalf("missing contribution method for %s: %s", tc.org, text)
		}
		if tc.label == "" && strings.Contains(text, "Contribution method:") {
			t.Fatalf("unexpected contribution method for %s: %s", tc.org, text)
		}
	}
}
