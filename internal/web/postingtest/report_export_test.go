package postingtest

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/ledger"
	"github.com/compdani/lineledger/internal/reporting"
	"github.com/compdani/lineledger/internal/web"
	"github.com/xuri/excelize/v2"
)

func TestStaffReportExportsReuseFiltersAndAccess(t *testing.T) {
	env := newReportTest(t)
	replayReportJournal(t, env)
	period := "?start=2023-01-01&end=2025-12-31&page=2&per=25"
	csvBody := env.get(t, "/general-ledger/export/csv"+period, http.StatusOK)
	csvReader := csv.NewReader(bytes.NewReader(csvBody))
	csvReader.FieldsPerRecord = -1
	rows, err := csvReader.ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) < 25 || !strings.Contains(string(csvBody), "JE-000001") {
		t.Fatalf("general ledger export still paginated: %d records", len(rows))
	}
	xlsx := env.get(t, "/general-ledger/export/xlsx"+period, http.StatusOK)
	workbook, err := excelize.OpenReader(bytes.NewReader(xlsx))
	if err != nil {
		t.Fatal(err)
	}
	defer workbook.Close()
	if len(workbook.GetSheetList()) < 2 {
		t.Fatalf("general ledger sections missing: %v", workbook.GetSheetList())
	}
	env.get(t, "/inventory-valuation/export/xlsx?as_of=2025-12-31", http.StatusOK)
	env.get(t, "/trial-balance/export/csv?as_of=2025-12-31", http.StatusOK)
	env.get(t, "/balance-sheet/export/xlsx?as_of=2025-12-31&compare=prior_year", http.StatusOK)
	env.get(t, "/1099-summary/export/pdf?year=2026", http.StatusBadRequest)
	env.member.Set("active", false)
	if err := env.app.Save(env.member); err != nil {
		t.Fatal(err)
	}
	env.get(t, "/general-ledger/export/csv"+period, http.StatusNotFound)
	env.get(t, "/balance-sheet/export/xlsx?as_of=2025-12-31", http.StatusNotFound)
}

func TestStaffReportExportsPreserveAmountsAndText(t *testing.T) {
	env := newReportTest(t)
	saveJournalRouteRecord(t, env.app, ledger.CollectionContacts, map[string]any{
		"company": env.company.Id, "public_id": 1, "display_name": "=1+1", "is_vendor": true, "is_active": true,
	})
	csvBody := env.get(t, "/vendor-contact-list/export/csv", http.StatusOK)
	if !strings.Contains(string(csvBody), "'=1+1") || !strings.Contains(string(csvBody), "0.00") {
		t.Fatalf("CSV formula protection or cents missing: %s", csvBody)
	}
	xlsx := env.get(t, "/vendor-contact-list/export/xlsx", http.StatusOK)
	workbook, err := excelize.OpenReader(bytes.NewReader(xlsx))
	if err != nil {
		t.Fatal(err)
	}
	defer workbook.Close()
	sheet := workbook.GetSheetList()[0]
	rows, err := workbook.GetRows(sheet)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) < 2 || rows[1][0] != "=1+1" || !strings.Contains(strings.Join(rows[1], ","), "0.00") {
		t.Fatalf("XLSX changed vendor row: %v", rows)
	}
	formula, err := workbook.GetCellFormula(sheet, "A2")
	if err != nil || formula != "" {
		t.Fatalf("XLSX stored formula %q, err=%v", formula, err)
	}
}

func TestStaffReportExportsCarryHandComputedMoney(t *testing.T) {
	env := newReportTest(t)
	replayReportJournal(t, env)
	// 2025 Sales (4000): 50,000 + 52,500 + 55,000 + 57,500 cents = 215,000
	// cents; Advertising (6000) is 61,000 cents, so net income is 154,000.
	csvBody := env.get(t, "/income-statement/export/csv?start=2025-01-01&end=2025-12-31", http.StatusOK)
	if !strings.Contains(string(csvBody), "Section,Code,Account,Amount") ||
		!strings.Contains(string(csvBody), "Net Income") || strings.Contains(string(csvBody), "net_income") ||
		!strings.Contains(string(csvBody), "Sales") || !strings.Contains(string(csvBody), "2150.00") {
		t.Fatalf("income CSV lacks the hand-computed 2,150.00: %s", csvBody)
	}
	xlsx := env.get(t, "/income-statement/export/xlsx?start=2025-01-01&end=2025-12-31", http.StatusOK)
	workbook, err := excelize.OpenReader(bytes.NewReader(xlsx))
	if err != nil {
		t.Fatal(err)
	}
	defer workbook.Close()
	found := false
	for _, sheet := range workbook.GetSheetList() {
		rows, err := workbook.GetRows(sheet)
		if err != nil {
			t.Fatal(err)
		}
		for _, cells := range rows {
			if slices.Contains(cells, "2,150.00") {
				found = true
			}
		}
	}
	if !found {
		t.Fatal("income XLSX lacks the hand-computed 2,150.00")
	}
}

func TestStaffReportPrintUsesFiltersAndLiveAccess(t *testing.T) {
	env := newReportTest(t)
	replayReportJournal(t, env)
	const path = "/reports/print/reports.income-statement?range=custom&start=2025-03-01&end=2025-03-31"
	req := httptest.NewRequest(http.MethodGet, web.APIPrefix+"/companies/report-fixture"+path, nil)
	req.Header.Set("Authorization", "Bearer "+env.token)
	res := httptest.NewRecorder()
	env.handler.ServeHTTP(res, req)
	if res.Code != http.StatusOK || res.Header().Get("Content-Type") != "application/pdf" ||
		!strings.HasPrefix(res.Header().Get("Content-Disposition"), "inline;") ||
		!strings.Contains(res.Header().Get("Content-Disposition"), "income-statement-2025-03-01-2025-03-31.pdf") ||
		res.Header().Get("Cache-Control") != "no-store" || !bytes.HasPrefix(res.Body.Bytes(), []byte("%PDF")) {
		t.Fatalf("print response: status %d, headers %v", res.Code, res.Header())
	}
	assertPrintedText(t, res.Body.Bytes(), "Income Statement", "Report fixture", "2025-03-01 to 2025-03-31", "Generated", "Net Income")
	if !bytes.Contains(res.Body.Bytes(), []byte("/MediaBox [0 0 612.00 792.00]")) {
		t.Fatal("report PDF must use portrait US Letter")
	}
	year := httptest.NewRequest(http.MethodGet, web.APIPrefix+"/companies/report-fixture/reports/print/reports.income-statement?start=2025-01-01&end=2025-12-31", nil)
	year.Header.Set("Authorization", "Bearer "+env.token)
	yearPDF := httptest.NewRecorder()
	env.handler.ServeHTTP(yearPDF, year)
	if yearPDF.Code != http.StatusOK {
		t.Fatalf("full year PDF: %d %s", yearPDF.Code, yearPDF.Body)
	}
	assertPrintedText(t, yearPDF.Body.Bytes(), "2,150.00", "1,540.00")
	env.get(t, "/print/reports.general-ledger", http.StatusNotFound)
	env.get(t, "/print/reports.membership-roster", http.StatusForbidden)
	env.get(t, "/print/reports.nonexistent", http.StatusNotFound)
	env.member.Set("active", false)
	if err := env.app.Save(env.member); err != nil {
		t.Fatal(err)
	}
	env.getCompany(t, path, http.StatusNotFound)
	env.token = ""
	env.getCompany(t, path, http.StatusUnauthorized)
}

func TestStaffReportViewerProjectsLegacyAndDetailReports(t *testing.T) {
	env := newReportTest(t)
	replayReportJournal(t, env)
	env.get(t, "/view/reports.sales-by-rep-detail/definition", http.StatusOK)
	env.get(t, "/view/reports.sales-by-rep-detail", http.StatusNotFound)
	env.get(t, "/view/reports.inventory-movement/definition", http.StatusOK)
	env.get(t, "/view/reports.missing/definition", http.StatusNotFound)
	var result reporting.Result
	if err := json.Unmarshal(env.get(t, "/view/reports.balance-sheet?as_of=2025-12-31", http.StatusOK), &result); err != nil {
		t.Fatal(err)
	}
	if result.Parameters.AsOf != "2025-12-31" || len(result.Tables) == 0 || result.Tables[0].Key != "assets" {
		t.Fatalf("legacy endpoint did not use the tabular projection: %+v", result)
	}
	env.get(t, "/view/reports.balance-sheet/export/xlsx?as_of=2025-12-31", http.StatusOK)
	env.get(t, "/view/reports.statement-of-operations/definition", http.StatusForbidden)
}

func TestPagePDFsAndPackageAllowlist(t *testing.T) {
	env := newReportTest(t)
	env.company.Set("features_payroll", true)
	env.company.Set("organization_type", "non_profit")
	env.company.Set("features_membership", true)
	if err := env.app.Save(env.company); err != nil {
		t.Fatal(err)
	}

	pages := strings.Fields(`
		reports.account-list reports.ap-aging reports.ar-aging reports.balance-sheet reports.cash-flow reports.cash-on-hand
		reports.contact-statement reports.customer-contact-list reports.form-1099 reports.income-statement reports.membership-roster
		reports.open-bills reports.open-invoices reports.purchases-by-item reports.purchases-by-vendor reports.sales-by-customer
		reports.sales-by-item reports.sales-by-rep reports.sales-tax reports.statement-of-changes-in-net-assets
		reports.statement-of-financial-position reports.statement-of-operations reports.transactions reports.trial-balance
		reports.vendor-activity reports.vendor-contact-list payroll.reports.register
	`)
	packages := strings.Fields(`
		reports.income-statement reports.balance-sheet reports.cash-flow reports.trial-balance reports.ar-aging reports.ap-aging
		reports.transactions reports.account-list reports.cash-on-hand reports.customer-contact-list reports.vendor-contact-list reports.membership-roster
	`)
	for key := range reporting.StaffBuilders(access.New()) {
		if got, want := reporting.PagePrintable(key), slices.Contains(pages, key); got != want {
			t.Errorf("page PDF eligibility for %s = %v, want %v", key, got, want)
		}
		if got, want := reporting.Printable(key), slices.Contains(packages, key); got != want {
			t.Errorf("package PDF eligibility for %s = %v, want %v", key, got, want)
		}
	}
	checkPDF := func(path, filename string, want int) {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, web.APIPrefix+path, nil)
		req.Header.Set("Authorization", "Bearer "+env.token)
		res := httptest.NewRecorder()
		env.handler.ServeHTTP(res, req)
		if res.Code != want {
			t.Fatalf("%s = %d, want %d: %s", path, res.Code, want, res.Body)
		}
		if want == http.StatusOK && (!bytes.HasPrefix(res.Body.Bytes(), []byte("%PDF")) ||
			!strings.Contains(res.Header().Get("Content-Disposition"), filename)) {
			t.Fatalf("%s: invalid PDF or filename: %v", path, res.Header())
		}
	}
	const route = "/companies/report-fixture/reports/print/"
	reportActionContact(t, env, 1, "Statement Customer", true)
	tax := reportActionAccount(t, env, 1, "2200", "liability", "tax_payable", "credit")
	saveJournalRouteRecord(t, env.app, ledger.CollectionTaxAgencies, map[string]any{
		"company": env.company.Id, "public_id": 1, "name": "Tax agency", "liability_account": tax.Id, "is_active": true,
	})
	const period = "start=2025-01-01&end=2025-02-28"
	for _, key := range pages {
		if key == "payroll.reports.register" {
			continue
		}
		query := period
		filename := ""
		switch key {
		case "reports.contact-statement":
			query += "&contact=1&kind=ar"
		case "reports.sales-by-customer":
			filename = "sales-by-customer-2025-01-01-2025-02-28.pdf"
		case "reports.form-1099":
			query = "year=2025&all=1"
			filename = "1099-summary-2025.pdf"
		}
		checkPDF(route+key+"?"+query, filename, http.StatusOK)
	}
	checkPDF(route+"reports.sales-tax?"+period+"&agency=1&bucket=collected", "sales-tax-collected-2025-01-01-2025-02-28.pdf", http.StatusOK)
	checkPDF(route+"reports.sales-tax?"+period+"&agency=500&bucket=collected", "", http.StatusNotFound)
	register := "payroll.reports.register?from=2025-01-01&to=2025-02-28"
	env.member.Set("role", auth.RoleCustom)
	env.member.Set("sections", []string{string(auth.SectionReports)})
	if err := env.app.Save(env.member); err != nil {
		t.Fatal(err)
	}
	checkPDF(route+register, "", http.StatusForbidden)
	env.member.Set("sections", []string{string(auth.SectionPayroll)})
	if err := env.app.Save(env.member); err != nil {
		t.Fatal(err)
	}
	checkPDF(route+register, "payroll-register-2025-01-01-to-2025-02-28.pdf", http.StatusOK)
	checkPDF("/companies/not-this-company/reports/print/"+register, "", http.StatusNotFound)
}
