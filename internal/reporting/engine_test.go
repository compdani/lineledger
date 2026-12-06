package reporting

import (
	"bytes"
	"net/url"
	"os/exec"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
)

func TestCatalogMatchesLaravel(t *testing.T) {
	if _, err := exec.LookPath("php"); err != nil {
		t.Skip("PHP is required to execute Laravel's catalog definitions")
	}
	got, err := exec.Command("php", "../../migration/oracles/bin/export-report-catalog.php").CombinedOutput()
	if err != nil {
		t.Fatalf("Laravel catalog: %v\n%s", err, got)
	}
	if !bytes.Equal(got, catalogJSON) {
		t.Fatal("catalog.json differs from the US subset of Laravel ReportCatalog; run go generate ./internal/reporting")
	}
}

func TestReportParameters(t *testing.T) {
	companies := core.NewBaseCollection("companies")
	companies.Fields.Add(
		&core.TextField{Name: "timezone"},
		&core.NumberField{Name: "fiscal_year_start_month", OnlyInt: true},
		&core.BoolField{Name: "features_classes"},
	)
	company := core.NewRecord(companies)
	company.Set("timezone", "America/Chicago")
	company.Set("fiscal_year_start_month", 4)
	company.Set("features_classes", true)
	now := time.Date(2026, 7, 1, 2, 0, 0, 0, time.UTC)
	query := url.Values{
		"range": {"this_fiscal_quarter_to_date"}, "compare": {"prior_period"}, "basis": {"cash"},
		"class": {"10"}, "location": {"20"}, "fund": {"30"},
	}
	got, err := ParseParameters("reports.income-statement", query, company, now)
	if err != nil {
		t.Fatal(err)
	}
	if got.Start != "2026-04-01" || got.End != "2026-06-30" || got.Prior == nil ||
		got.Prior.Start != "2026-01-01" || got.Prior.End != "2026-03-31" ||
		got.Basis != "cash" || got.Class != 10 || got.Location != 0 || got.Fund != 0 {
		t.Fatalf("unexpected report parameters: %+v, prior %+v", got, got.Prior)
	}
	got, err = ParseParameters("reports.balance-sheet", url.Values{"as_of": {"2024-02-29"}, "compare": {"prior_year"}}, company, now)
	if err != nil || got.Prior == nil || got.Prior.AsOf != "2023-03-01" {
		t.Fatalf("expected Carbon year overflow, got %+v and %v", got, err)
	}
	if _, err := ParseParameters("reports.transactions", url.Values{"start": {"2026-02-30"}}, company, now); err == nil {
		t.Fatal("accepted invalid date")
	}
}

func TestCustomerStatementPresetsUseCompanyDate(t *testing.T) {
	companies := core.NewBaseCollection("companies")
	companies.Fields.Add(&core.TextField{Name: "timezone"}, &core.NumberField{Name: "fiscal_year_start_month"})
	company := core.NewRecord(companies)
	company.Set("timezone", "America/Chicago")
	company.Set("fiscal_year_start_month", 7)
	now := time.Date(2026, 12, 1, 2, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name, kind, start, end string
	}{
		{"", "open-invoices", "", "2026-11-30"},
		{"", "activity", "2026-07-01", "2026-11-30"},
		{"all", "open-invoices", "", "2026-11-30"},
		{"all", "activity", "1970-01-01", "2026-11-30"},
		{"this_month", "open-invoices", "2026-11-01", "2026-11-30"},
		{"this_month_to_date", "open-invoices", "2026-11-01", "2026-11-30"},
		{"this_fiscal_quarter", "open-invoices", "2026-10-01", "2026-12-31"},
		{"this_fiscal_quarter_to_date", "open-invoices", "2026-10-01", "2026-11-30"},
		{"this_fiscal_year", "open-invoices", "2026-07-01", "2027-06-30"},
		{"this_fiscal_year_to_date", "activity", "2026-07-01", "2026-11-30"},
		{"last_month", "activity", "2026-10-01", "2026-10-31"},
		{"last_fiscal_quarter", "activity", "2026-07-01", "2026-09-30"},
		{"last_fiscal_year", "activity", "2025-07-01", "2026-06-30"},
		{"last_fiscal_year_to_date", "activity", "2025-07-01", "2025-11-30"},
		{"custom", "open-invoices", "2026-10-04", "2026-10-19"},
	} {
		t.Run(tc.kind+"/"+tc.name, func(t *testing.T) {
			query := url.Values{"type": {tc.kind}, "range": {tc.name}}
			if tc.name == "custom" {
				query.Set("start", tc.start)
				query.Set("end", tc.end)
			}
			p, err := ParseParameters("reports.contact-statement", query, company, now)
			if err != nil || p.Start != tc.start || p.End != tc.end {
				t.Fatalf("period = %s to %s, want %s to %s (%v)", p.Start, p.End, tc.start, tc.end, err)
			}
		})
	}
}
