package companies

import "testing"

func TestSlugifyMatchesLaravelStrSlug(t *testing.T) {
	cases := map[string]string{
		"Acme LLC":             "acme-llc",
		"Café & Co.":           "cafe-co",
		"  Northwind Traders ": "northwind-traders",
		"Smith @ Home":         "smith-at-home",
		"Sträßle GmbH":         "strassle-gmbh",
		"Æther Works":          "aether-works",
		"100% Organic":         "100-organic",
		"---":                  "",
		"!!!":                  "",
	}
	for name, want := range cases {
		if got := Slugify(name); got != want {
			t.Fatalf("Slugify(%q) = %q, want %q", name, got, want)
		}
	}
}

func TestReservedCompanyNamesMatchLaravel(t *testing.T) {
	for _, name := range []string{"settings", "Settings", " companies ", "API", "welcome", "new"} {
		if !IsReservedCompanyName(name) {
			t.Fatalf("%q should be reserved", name)
		}
	}
	for _, name := range []string{"Acme", "Acme Settings", "Cedar Ridge Trading"} {
		if IsReservedCompanyName(name) {
			t.Fatalf("%q should be allowed", name)
		}
	}
}

func TestSlugSuffix(t *testing.T) {
	cases := []struct {
		base, slug string
		want       int
		ok         bool
	}{
		{"acme", "acme", 0, true},
		{"acme", "acme-1", 1, true},
		{"acme", "acme-10", 10, true},
		{"acme", "acme-01", 1, true},
		{"acme", "acme-one", 0, false},
		{"acme", "acme-", 0, false},
		{"acme", "acme-two-3", 0, false},
		{"acme", "other", 0, false},
	}
	for _, tc := range cases {
		got, ok := slugSuffix(tc.base, tc.slug)
		if got != tc.want || ok != tc.ok {
			t.Fatalf("slugSuffix(%q, %q) = %d, %v; want %d, %v", tc.base, tc.slug, got, ok, tc.want, tc.ok)
		}
	}
}
