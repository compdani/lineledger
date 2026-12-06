package postingtest

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/ledger"
	"github.com/compdani/lineledger/internal/reporting"
	"github.com/compdani/lineledger/internal/web"
	"github.com/xuri/excelize/v2"
)

func (env reportTest) request(t *testing.T, method, path string, input any, want int, target any) []byte {
	t.Helper()
	var body []byte
	if input != nil {
		var err error
		body, err = json.Marshal(input)
		if err != nil {
			t.Fatal(err)
		}
	}
	req := httptest.NewRequest(method, web.APIPrefix+path, bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+env.token)
	if input != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res := httptest.NewRecorder()
	env.handler.ServeHTTP(res, req)
	if res.Code != want {
		t.Fatalf("%s %s: got %d want %d: %s", method, path, res.Code, want, res.Body)
	}
	if target != nil {
		if err := json.Unmarshal(res.Body.Bytes(), target); err != nil {
			t.Fatal(err)
		}
	}
	return res.Body.Bytes()
}

func TestStaffSavedReportsRecheckAccess(t *testing.T) {
	env := newReportTest(t)
	const base = "/companies/report-fixture/reports"
	create := func(path string, input any) string {
		t.Helper()
		var item struct{ ID string }
		env.request(t, http.MethodPost, base+path, input, http.StatusCreated, &item)
		if item.ID == "" {
			t.Fatal("missing saved report ID")
		}
		return item.ID
	}
	group := create("/memorized-groups", map[string]any{"name": "Monthly books"})
	saved := create("/memorized", map[string]any{"name": "Time sheet", "group": group,
		"report_key": "payroll.reports.register", "settings": map[string][]string{"from": {"2025-06-01"}, "to": {"2025-06-30"}},
	})
	pkg := create("/management", map[string]any{"name": "Owner pack", "settings": map[string]any{
		"period_preset": "last_month", "items": []map[string]any{{"report_key": "payroll.reports.register"}},
	}})
	favorite := create("/favorites", map[string]any{"report_key": "reports.cash-flow"})
	env.request(t, http.MethodPost, base+"/favorites", map[string]any{"report_key": "reports.cash-flow"}, http.StatusOK, nil)
	if body := env.get(t, "/favorites", http.StatusOK); strings.Count(string(body), favorite) != 1 {
		t.Fatalf("favorite was duplicated: %s", body)
	}
	var result reporting.Result
	env.getCompany(t, "/reports/memorized/"+saved+"/run", http.StatusOK)
	runGroup := base + "/memorized-groups/" + group + "/run"
	runPackage := base + "/management/" + pkg + "/run"
	env.request(t, http.MethodGet, base+"/memorized/"+saved+"/run", nil, http.StatusOK, &result)
	if result.Parameters.Start != "2025-06-01" || result.Parameters.End != "2025-06-30" {
		t.Fatalf("memorized period differs: %+v", result.Parameters)
	}
	env.request(t, http.MethodGet, runGroup, nil, http.StatusOK, nil)
	env.request(t, http.MethodGet, runPackage, nil, http.StatusOK, nil)
	env.member.Set("role", auth.RoleCustom)
	env.member.Set("sections", []string{string(auth.SectionReports)})
	if err := env.app.Save(env.member); err != nil {
		t.Fatal(err)
	}
	env.request(t, http.MethodGet, base+"/memorized/"+saved+"/run", nil, http.StatusForbidden, nil)
	env.request(t, http.MethodGet, runGroup, nil, http.StatusForbidden, nil)
	env.request(t, http.MethodGet, runPackage, nil, http.StatusForbidden, nil)
	env.request(t, http.MethodDelete, base+"/memorized-groups/"+group, nil, http.StatusNoContent, nil)
	if body := env.get(t, "/memorized/"+saved, http.StatusOK); strings.Contains(string(body), group) {
		t.Fatalf("deleted group still linked: %s", body)
	}
}

func TestStaffCombinedReportsRecheckEveryCompany(t *testing.T) {
	env := newReportTest(t)
	other := saveJournalRouteRecord(t, env.app, "companies", map[string]any{
		"name": "Other US company", "slug": "other-report-fixture", "active": true, "address_country": "US",
		"currency_code": "CAD", "fiscal_year_start_month": 1, "setup_completed_at": time.Now().UTC(),
	})
	user := env.member.GetString("user")
	member := saveJournalRouteRecord(t, env.app, "company_members", map[string]any{
		"company": other.Id, "user": user, "role": string(auth.RoleOwner), "active": true,
	})
	viewer := saveJournalRouteRecord(t, env.app, "users", map[string]any{
		"name": "Shared Group Viewer", "email": "shared-groups@example.test", "password": "Example!12345",
		"verified": true, "active": true,
	})
	viewerToken, err := viewer.NewAuthToken()
	if err != nil {
		t.Fatal(err)
	}
	for _, company := range []string{env.company.Id, other.Id} {
		saveJournalRouteRecord(t, env.app, "company_members", map[string]any{
			"company": company, "user": viewer.Id, "role": string(auth.RoleCustom), "sections": []string{"reports"}, "active": true,
		})
	}
	for _, doc := range access.New().Options().RequiredLegalDocs {
		saveJournalRouteRecord(t, env.app, "legal_acceptances", map[string]any{
			"user": viewer.Id, "document_key": doc.Key, "version": doc.Version, "accepted_at": time.Now().UTC(),
		})
	}
	for i, company := range []string{env.company.Id, other.Id} {
		bank := saveJournalRouteRecord(t, env.app, ledger.CollectionAccounts, map[string]any{
			"company": company, "public_id": 100 + i*10, "code": "1000", "name": "Cash", "type": "asset",
			"subtype": "bank", "normal_balance": "debit", "is_active": true,
		})
		income := saveJournalRouteRecord(t, env.app, ledger.CollectionAccounts, map[string]any{
			"company": company, "public_id": 101 + i*10, "code": "4000", "name": "Sales", "type": "income",
			"subtype": "income", "normal_balance": "credit", "is_active": true,
		})
		journal := saveJournalRouteRecord(t, env.app, ledger.CollectionJournalEntries, map[string]any{
			"company": company, "public_id": i + 1, "entry_no": "SALE", "entry_date": "2026-02-01", "is_posted": true, "revision": 1,
		})
		for n, line := range []struct {
			account       string
			debit, credit int
		}{
			{bank.Id, 123 + i*33, 0}, {income.Id, 0, 123 + i*33},
		} {
			saveJournalRouteRecord(t, env.app, ledger.CollectionJournalLines, map[string]any{
				"company": company, "public_id": 100 + i*10 + n, "journal_entry": journal.Id, "account": line.account,
				"entry_date": "2026-02-01", "is_posted": true, "debit_cents": line.debit, "credit_cents": line.credit,
			})
		}
	}
	const settings = "/settings/report-groups"
	input := map[string]any{"name": "Harbor Books", "companies": []string{env.company.Id, other.Id}}
	var group struct{ ID string }
	env.request(t, http.MethodPost, settings, input, http.StatusCreated, &group)
	shared := env
	shared.token = viewerToken
	shared.request(t, http.MethodGet, settings, nil, http.StatusOK, nil)
	shared.request(t, http.MethodPut, settings+"/"+group.ID+"/edit", input, http.StatusNotFound, nil)
	base := "/report-groups/" + group.ID
	expenseSections := []reporting.CombinedSection{{Name: "Product sales", Bucket: "income", Lines: []int{1}}}
	env.request(t, http.MethodPut, base+"/income-statement/sections", expenseSections, http.StatusOK, nil)
	var result reporting.Result
	dateRange := "?start=2026-01-01&end=2026-12-31"
	shared.request(t, http.MethodGet, base+"/income-statement"+dateRange, nil, http.StatusOK, &result)
	if first := result.Tables[0]; first.Label != "Product sales" || first.Rows[0].Values["total"] != float64(279) ||
		first.Totals["total"] != float64(279) || first.Totals["company_"+env.company.Id] != float64(123) {
		t.Fatalf("combined income differs: %+v", first)
	}
	// Both member companies' figures are present and distinct: the fixture
	// posts 123 and 156 cents of sales, which sum to 279 cents.
	row := result.Tables[0].Rows[0].Values
	if row["company_"+env.company.Id] != float64(123) || row["company_"+other.Id] != float64(156) {
		t.Fatalf("combined company columns = %v", row)
	}
	csvBody := shared.request(t, http.MethodGet, base+"/income-statement/export/csv"+dateRange, nil, http.StatusOK, nil)
	if !strings.Contains(string(csvBody), "2.79") {
		t.Fatalf("combined CSV lacks the 2.79 total: %s", csvBody)
	}
	xlsxBody := shared.request(t, http.MethodGet, base+"/income-statement/export/xlsx"+dateRange, nil, http.StatusOK, nil)
	workbook, err := excelize.OpenReader(bytes.NewReader(xlsxBody))
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, sheet := range workbook.GetSheetList() {
		rows, err := workbook.GetRows(sheet)
		if err != nil {
			t.Fatal(err)
		}
		for _, cells := range rows {
			if slices.Contains(cells, "2.79") {
				found = true
			}
		}
	}
	workbook.Close()
	if !found {
		t.Fatal("combined XLSX lacks the 2.79 total")
	}
	// Combined reports also render through the single existing PDF renderer.
	pdfBody := shared.request(t, http.MethodGet, base+"/income-statement/export/pdf"+dateRange, nil, http.StatusOK, nil)
	if !bytes.HasPrefix(pdfBody, []byte("%PDF")) {
		t.Fatalf("combined PDF is not a PDF: %.40q", pdfBody)
	}
	// The heading is the group, not its first company.
	assertPrintedText(t, pdfBody, "Harbor Books")
	balancePDF := shared.request(t, http.MethodGet, base+"/balance-sheet/export/pdf?as_of=2026-12-31", nil, http.StatusOK, nil)
	assertPrintedText(t, balancePDF, "Bank Cash 1.56 1.23 2.79 Total Assets 1.56 1.23 2.79 LIABILITIES")
	env.request(t, http.MethodPut, base+"/balance-sheet/sections",
		[]reporting.CombinedSection{{Name: "Operating cash", Bucket: "bank", Lines: []int{0}}}, http.StatusOK, nil)
	balancePDF = shared.request(t, http.MethodGet, base+"/balance-sheet/export/pdf?as_of=2026-12-31", nil, http.StatusOK, nil)
	assertPrintedText(t, balancePDF, "Operating cash Cash 1.56 1.23 2.79 Total Operating cash 1.56 1.23 2.79")
	trialBody := shared.request(t, http.MethodGet, base+"/trial-balance/export/csv?as_of=2026-12-31", nil, http.StatusOK, nil)
	if !strings.Contains(string(trialBody), "2.79") {
		t.Fatalf("combined trial balance CSV lacks 2.79: %s", trialBody)
	}
	shared.request(t, http.MethodGet, base+"/cash-flow/sections", nil, http.StatusOK, nil)
	env.request(t, http.MethodPut, base+"/cash-flow/sections",
		[]reporting.CombinedSection{{Name: "Owner activity", Bucket: "financing", Lines: []int{1}}}, http.StatusBadRequest, nil)
	for _, report := range []struct{ key, rangeQuery, metric string }{
		{"balance-sheet", "?as_of=2026-12-31", "total_le"},
		{"cash-flow", dateRange, "cash_ending"},
		{"trial-balance", "?as_of=2026-12-31", ""},
	} {
		env.request(t, http.MethodGet, base+"/"+report.key+report.rangeQuery, nil, http.StatusOK, &result)
		summary := result.Tables[len(result.Tables)-1]
		var got any
		if report.metric == "" {
			got = summary.Totals["debit"]
		} else {
			for _, row := range summary.Rows {
				if row.Values["name"] == report.metric {
					got = row.Values["total"]
				}
			}
		}
		if got != float64(279) {
			t.Fatalf("%s: got %v, want 279 cents", report.key, got)
		}
	}
	other.Set("currency_code", "USD")
	if err := env.app.Save(other); err != nil {
		t.Fatal(err)
	}
	body := env.request(t, http.MethodGet, base+"/trial-balance?as_of=2026-12-31", nil, http.StatusOK, nil)
	var mismatch struct {
		Companies []struct{ Company, Currency string } `json:"currency_mismatches"`
	}
	if err := json.Unmarshal(body, &mismatch); err != nil || len(mismatch.Companies) != 1 ||
		mismatch.Companies[0].Company != other.GetString("name") || mismatch.Companies[0].Currency != "USD" {
		t.Fatalf("currency warning = %+v, %v", mismatch, err)
	}
	member.Set("active", false)
	if err := env.app.Save(member); err != nil {
		t.Fatal(err)
	}
	env.request(t, http.MethodGet, base+"/income-statement"+dateRange, nil, http.StatusNotFound, nil)
	env.request(t, http.MethodPut, settings+"/"+group.ID+"/edit", input, http.StatusNotFound, nil)
	if body := env.request(t, http.MethodGet, settings, nil, http.StatusOK, nil); strings.Contains(string(body), group.ID) {
		t.Fatalf("revoked group visible in catalog: %s", body)
	}
	env.request(t, http.MethodDelete, settings+"/"+group.ID, nil, http.StatusNoContent, nil)
}

func TestStaffCashFlowActivityReclassificationMovesSections(t *testing.T) {
	env := newReportTest(t)
	accounts := replayReportJournal(t, env)
	base := "/companies/report-fixture/reports"
	// 3100 Owner Contributions is equity: its default cash-flow activity is
	// financing. Put it in a custom financing section first.
	sections := []reporting.StatementSection{{Name: "Owner capital", Anchor: "financing", Accounts: []int64{accounts["3100"]}}}
	env.request(t, http.MethodPut, base+"/cash-flow/sections", sections, http.StatusOK, nil)
	var result reporting.Result
	path := "/cash-flow?start=2023-01-01&end=2025-12-31"
	if err := json.Unmarshal(env.get(t, path, http.StatusOK), &result); err != nil {
		t.Fatal(err)
	}
	if table := reportTable(result, "financing_section_1"); table == nil || len(table.Rows) != 1 ||
		table.Rows[0].Values["code"] != "3100" {
		t.Fatalf("owner contributions not in its financing section: %+v", result.Tables)
	}
	env.request(t, http.MethodPut, base+"/cash-flow/activity",
		map[string]any{"account": accounts["3100"], "activity": "operating"}, http.StatusOK, nil)
	var sectionsOut struct {
		Items []reporting.StatementSection `json:"items"`
	}
	if err := json.Unmarshal(env.get(t, "/cash-flow/sections", http.StatusOK), &sectionsOut); err != nil {
		t.Fatal(err)
	}
	if len(sectionsOut.Items) != 1 || len(sectionsOut.Items[0].Accounts) != 0 {
		t.Fatalf("reclassified account stayed in its section: %+v", sectionsOut.Items)
	}
	if err := json.Unmarshal(env.get(t, path, http.StatusOK), &result); err != nil {
		t.Fatal(err)
	}
	if table := reportTable(result, "financing_section_1"); table != nil && len(table.Rows) != 0 {
		t.Fatalf("section still renders the moved account: %+v", table)
	}
	operating := reportTable(result, "operating")
	if operating == nil || !tableHasCode(operating, "3100") {
		t.Fatalf("reclassified account is not under operating: %+v", result.Tables)
	}
	// Only balance-sheet, non-bank accounts may move; unknown accounts 404.
	env.request(t, http.MethodPut, base+"/cash-flow/activity",
		map[string]any{"account": accounts["1000"], "activity": "operating"}, http.StatusBadRequest, nil)
	env.request(t, http.MethodPut, base+"/cash-flow/activity",
		map[string]any{"account": accounts["6000"], "activity": "operating"}, http.StatusBadRequest, nil)
	env.request(t, http.MethodPut, base+"/cash-flow/activity",
		map[string]any{"account": 999999, "activity": "operating"}, http.StatusNotFound, nil)
	otherCompany := saveJournalRouteRecord(t, env.app, "companies", map[string]any{
		"name": "Other sections company", "slug": "other-sections", "active": true, "address_country": "US",
		"currency_code": "CAD", "timezone": "UTC", "fiscal_year_start_month": 1, "setup_completed_at": time.Now().UTC(),
	})
	saveJournalRouteRecord(t, env.app, "accounts", map[string]any{
		"company": otherCompany.Id, "public_id": 9000, "code": "3100", "name": "Their equity",
		"type": "equity", "subtype": "equity", "normal_balance": "credit", "is_active": true,
	})
	env.request(t, http.MethodPut, base+"/cash-flow/activity",
		map[string]any{"account": 9000, "activity": "operating"}, http.StatusNotFound, nil)
	env.request(t, http.MethodPut, base+"/cash-flow/activity",
		map[string]any{"account": accounts["1100"], "activity": "elsewhere"}, http.StatusBadRequest, nil)
	env.member.Set("role", auth.RoleCustom)
	env.member.Set("sections", []string{string(auth.SectionReports)})
	if err := env.app.Save(env.member); err != nil {
		t.Fatal(err)
	}
	env.request(t, http.MethodPut, base+"/cash-flow/activity",
		map[string]any{"account": accounts["1100"], "activity": "operating"}, http.StatusOK, nil)
	env.member.Set("sections", []string{})
	if err := env.app.Save(env.member); err != nil {
		t.Fatal(err)
	}
	env.request(t, http.MethodPut, base+"/cash-flow/activity",
		map[string]any{"account": accounts["1100"], "activity": "operating"}, http.StatusForbidden, nil)
}

func reportTable(result reporting.Result, key string) *reporting.Table {
	for i := range result.Tables {
		if result.Tables[i].Key == key {
			return &result.Tables[i]
		}
	}
	return nil
}

func tableHasCode(table *reporting.Table, code string) bool {
	for _, row := range table.Rows {
		if row.Values["code"] == code {
			return true
		}
	}
	return false
}

func TestStaffStatementSectionsPreserveTotals(t *testing.T) {
	env := newReportTest(t)
	accounts := replayReportJournal(t, env)
	base := "/companies/report-fixture/reports"
	income := []reporting.StatementSection{{Name: "Trading revenue", Anchor: "income", Accounts: []int64{accounts["4000"]}}}
	env.request(t, http.MethodPut, base+"/income-statement/sections", income, http.StatusOK, nil)
	env.request(t, http.MethodGet, base+"/income-statement/sections", nil, http.StatusOK, nil)
	env.request(t, http.MethodPut, base+"/cash-flow/sections", income, http.StatusBadRequest, nil)
	env.request(t, http.MethodPut, base+"/income-statement/sections", append(income, income[0]), http.StatusBadRequest, nil)
	cash := []reporting.StatementSection{{Name: "Payment clearing", Anchor: "operating", Accounts: []int64{accounts["1100"]}}}
	env.request(t, http.MethodPut, base+"/cash-flow/sections", cash, http.StatusOK, nil)
	balance := []reporting.StatementSection{{Name: "Cash accounts", Anchor: "bank", Accounts: []int64{accounts["1000"]}}}
	env.request(t, http.MethodPut, base+"/balance-sheet/sections", balance, http.StatusOK, nil)
	var result reporting.Result
	path := "/income-statement?start=2025-01-01&end=2025-12-31"
	if err := json.Unmarshal(env.get(t, path, http.StatusOK), &result); err != nil {
		t.Fatal(err)
	}
	if first := result.Tables[0]; first.Label != "Trading revenue" || first.Totals["current"] != float64(215000) {
		t.Fatalf("wrong subtotal: %+v", first)
	}
	last := result.Tables[len(result.Tables)-1]
	if last.Rows[0].Values["metric"] != "total_income" || last.Rows[0].Values["current"] != float64(215000) {
		t.Fatalf("grouping changed total: %+v", last)
	}
	env.get(t, "/balance-sheet/export/xlsx?as_of=2025-12-31", http.StatusOK)
}

// TestMemorizedReportOrderPersists proves the saved-report list carries the
// Laravel sort_order and returns new reports in insertion order.
func TestMemorizedReportOrderPersists(t *testing.T) {
	env := newReportTest(t)
	const base = "/companies/report-fixture/reports"
	var created []struct {
		ID        string `json:"id"`
		SortOrder int    `json:"sort_order"`
	}
	for _, name := range []string{"First saved", "Second saved"} {
		var item struct {
			ID        string `json:"id"`
			SortOrder int    `json:"sort_order"`
		}
		env.request(t, http.MethodPost, base+"/memorized", map[string]any{
			"name": name, "report_key": "reports.income-statement", "settings": map[string]any{},
		}, http.StatusCreated, &item)
		created = append(created, struct {
			ID        string `json:"id"`
			SortOrder int    `json:"sort_order"`
		}{item.ID, item.SortOrder})
	}
	if created[0].SortOrder != 0 || created[1].SortOrder != 1 {
		t.Fatalf("new memorized order = %+v", created)
	}
	var list struct {
		Items []struct {
			ID        string `json:"id"`
			SortOrder int    `json:"sort_order"`
		} `json:"items"`
	}
	env.request(t, http.MethodGet, base+"/memorized", nil, http.StatusOK, &list)
	if len(list.Items) != 2 || list.Items[0].SortOrder != 0 || list.Items[1].SortOrder != 1 {
		t.Fatalf("memorized list = %+v", list.Items)
	}
}
