package postingtest

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/compdani/lineledger/internal/ledger"
	"github.com/compdani/lineledger/internal/reporting"
	"github.com/xuri/excelize/v2"
)

func TestParityRowsReports(t *testing.T) {
	e := newParityEnv(t)
	base := e.base("parity-co") + "/reports"
	post := func(date, memo string, debit, credit int64, cents ledger.Cents) {
		t.Helper()
		actor, err := e.policy.ResolvePrincipal(e.app, e.owner)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := e.service.V1CreateJournalEntry(t.Context(), actor, e.company.Id, ledger.V1JournalSaveInput{
			Post: true, EntryDate: date, Memo: memo,
			Lines: []ledger.V1JournalLineInput{{AccountID: debit, DebitCents: cents}, {AccountID: credit, CreditCents: cents}},
		}); err != nil {
			t.Fatal(err)
		}
	}
	post("2026-01-10", "Sale", 1000, 4000, 125000)
	post("2026-02-10", "Supplies", 5000, 1000, 25000)

	t.Run("web.reports.index", func(t *testing.T) {
		e.t = t
		var catalog struct {
			Categories []struct {
				Key     string `json:"key"`
				Reports []struct {
					Key string `json:"key"`
				} `json:"reports"`
			} `json:"categories"`
		}
		e.json(http.MethodGet, base, "", e.reportsTok, http.StatusOK, &catalog)
		keys := map[string]bool{}
		for _, category := range catalog.Categories {
			for _, report := range category.Reports {
				keys[report.Key] = true
			}
		}
		for _, want := range []string{"reports.trial-balance", "reports.income-statement", "reports.balance-sheet", "reports.ar-aging", "reports.ap-aging"} {
			if !keys[want] {
				t.Fatalf("catalog missing %s: %+v", want, keys)
			}
		}
		// The inventory module switch removes its reports from the catalog.
		e.company.Set("features_inventory", false)
		if err := e.app.Save(e.company); err != nil {
			t.Fatal(err)
		}
		e.json(http.MethodGet, base, "", e.reportsTok, http.StatusOK, &catalog)
		for _, category := range catalog.Categories {
			for _, report := range category.Reports {
				if report.Key == "reports.inventory-valuation" {
					t.Fatalf("inventory report stayed after the module switch: %+v", report.Key)
				}
			}
		}
		e.company.Set("features_inventory", true)
		if err := e.app.Save(e.company); err != nil {
			t.Fatal(err)
		}
		e.do(http.MethodGet, base, "", e.customersTok, http.StatusForbidden)
		e.do(http.MethodGet, e.base("other-parity")+"/reports", "", e.reportsTok, http.StatusNotFound)
	})

	t.Run("web.reports.trial-balance", func(t *testing.T) {
		e.t = t
		var trial ledger.TrialBalance
		e.json(http.MethodGet, base+"/trial-balance?as_of=2026-12-31", "", e.reportsTok, http.StatusOK, &trial)
		if trial.TotalDebitCents != 125000 || trial.TotalCreditCents != 125000 {
			t.Fatalf("trial balance totals = %d/%d", trial.TotalDebitCents, trial.TotalCreditCents)
		}
		debits := map[int64]ledger.Cents{}
		credits := map[int64]ledger.Cents{}
		for _, account := range trial.Accounts {
			debits[account.ID] = account.DebitCents
			credits[account.ID] = account.CreditCents
		}
		if debits[1000] != 100000 || credits[4000] != 125000 || debits[5000] != 25000 {
			t.Fatalf("trial balance accounts = debit %+v credit %+v", debits, credits)
		}
		filter := "?as_of=2026-12-31&type=asset"
		reportPath := base + "/view/reports.trial-balance"
		var report reporting.Result
		e.json(http.MethodGet, reportPath+filter, "", e.reportsTok, http.StatusOK, &report)
		table := report.Tables[0]
		if len(table.Rows) != 1 || table.Rows[0].Values["code"] != "1000" ||
			table.Totals["debit_cents"] != float64(100000) || table.Totals["credit_cents"] != float64(0) {
			t.Fatalf("filtered trial balance = %+v", table)
		}
		query := "account=1000&end=2026-12-31&start=2026-01-01"
		for _, column := range []string{"code", "name"} {
			drill := table.Rows[0].Drills[column]
			if !strings.HasSuffix(drill.Path, "/companies/parity-co/reports/general-ledger") || drill.Query.Encode() != query {
				t.Fatalf("%s drill = %+v", column, drill)
			}
		}
		csv := e.do(http.MethodGet, reportPath+"/export/csv"+filter, "", e.reportsTok, http.StatusOK).Body.String()
		if strings.Contains(csv, "http") || strings.Contains(csv, "4000") || !strings.Contains(csv, "1000.00,0.00") {
			t.Fatalf("trial balance CSV = %s", csv)
		}
		xlsx := e.do(http.MethodGet, reportPath+"/export/xlsx"+filter, "", e.reportsTok, http.StatusOK)
		book, err := excelize.OpenReader(bytes.NewReader(xlsx.Body.Bytes()))
		if err != nil {
			t.Fatal(err)
		}
		defer book.Close()
		rows, err := book.GetRows(book.GetSheetName(0))
		if err != nil || strings.Contains(fmt.Sprint(rows), "4000") || !strings.Contains(fmt.Sprint(rows), "1000") {
			t.Fatalf("trial balance workbook = %v, %v", rows, err)
		}
		e.do(http.MethodGet, reportPath+"?as_of=2026-12-31&type=nonsense", "", e.reportsTok, http.StatusBadRequest)
		e.do(http.MethodGet, reportPath+"?as_of=2026-12-31&balance_type=nonsense", "", e.reportsTok, http.StatusBadRequest)
		e.do(http.MethodGet, base+"/trial-balance?as_of=nope", "", e.reportsTok, http.StatusBadRequest)
		e.do(http.MethodGet, base+"/trial-balance?as_of=2026-12-31", "", e.customersTok, http.StatusForbidden)
	})

	t.Run("web.reports.memorized", func(t *testing.T) {
		e.t = t
		var created struct {
			ID string `json:"id"`
		}
		e.json(http.MethodPost, base+"/memorized", `{"name":"Year end TB","report_key":"reports.trial-balance",
			"settings":{"as_of":["2026-12-31"]}}`, e.reportsTok, http.StatusCreated, &created)
		if created.ID == "" {
			t.Fatal("saved report has no id")
		}
		var list struct {
			Items []struct {
				ID   string `json:"id"`
				Name string `json:"name"`
			} `json:"items"`
		}
		e.json(http.MethodGet, base+"/memorized", "", e.reportsTok, http.StatusOK, &list)
		if len(list.Items) != 1 || list.Items[0].Name != "Year end TB" {
			t.Fatalf("memorized list = %+v", list.Items)
		}
		var run reporting.Result
		e.json(http.MethodGet, base+"/memorized/"+created.ID+"/run", "", e.reportsTok, http.StatusOK, &run)
		if len(run.Tables) != 1 || run.Tables[0].Totals["debit_cents"] != float64(125000) {
			t.Fatalf("memorized run = %+v", run)
		}
		e.do(http.MethodGet, base+"/memorized/"+created.ID+"/run", "", e.customersTok, http.StatusForbidden)
		e.do(http.MethodGet, base+"/memorized", "", e.customersTok, http.StatusForbidden)
	})
}

func TestParityRowsReportGroups(t *testing.T) {
	e := newParityEnv(t)
	base := "/api/lineledger/settings/report-groups"

	t.Run("web.report-groups.index", func(t *testing.T) {
		e.t = t
		var created struct {
			ID        string   `json:"id"`
			Name      string   `json:"name"`
			Companies []string `json:"companies"`
			CanEdit   bool     `json:"can_edit"`
		}
		e.json(http.MethodPost, base, fmt.Sprintf(`{"name":"Both books","companies":[%q,%q]}`, e.company.Id, e.other.Id),
			e.multiTok, http.StatusCreated, &created)
		if created.ID == "" || created.Name != "Both books" || len(created.Companies) != 2 || !created.CanEdit {
			t.Fatalf("created group = %+v", created)
		}
		var list struct {
			Items []struct {
				ID   string `json:"id"`
				Name string `json:"name"`
			} `json:"items"`
		}
		e.json(http.MethodGet, base, "", e.multiTok, http.StatusOK, &list)
		if len(list.Items) != 1 || list.Items[0].ID != created.ID {
			t.Fatalf("group list = %+v", list.Items)
		}
		// Groups are per-user: another staff member does not see this one.
		e.json(http.MethodGet, base, "", e.otherTok, http.StatusOK, &list)
		if len(list.Items) != 0 {
			t.Fatalf("other user's group list = %+v", list.Items)
		}
		e.do(http.MethodPost, base, `{"name":"","companies":[]}`, e.multiTok, http.StatusBadRequest)
		e.do(http.MethodGet, base, "", "", http.StatusUnauthorized)
	})

	t.Run("web.report-groups.edit", func(t *testing.T) {
		e.t = t
		var created struct {
			ID      string `json:"id"`
			Updated string `json:"updated"`
		}
		e.json(http.MethodPost, base, fmt.Sprintf(`{"name":"Editable","companies":[%q,%q]}`, e.company.Id, e.other.Id), e.multiTok, http.StatusCreated, &created)
		var detail struct {
			ID            string                      `json:"id"`
			Name          string                      `json:"name"`
			Updated       string                      `json:"updated"`
			AccountLabels map[string]map[int64]string `json:"account_labels"`
		}
		e.json(http.MethodGet, base+"/"+created.ID+"/edit", "", e.multiTok, http.StatusOK, &detail)
		if detail.Name != "Editable" {
			t.Fatalf("group detail = %+v", detail)
		}
		if len(detail.AccountLabels[e.company.Id]) == 0 || len(detail.AccountLabels[e.other.Id]) == 0 {
			t.Fatalf("expected account_labels for both companies, got %+v", detail.AccountLabels)
		}
		var updated struct {
			Name string `json:"name"`
		}
		// The optimistic token is the millisecond autodate; make sure the
		// rename lands in a later millisecond so the stale write is testable.
		time.Sleep(2 * time.Millisecond)
		e.json(http.MethodPut, base+"/"+created.ID+"/edit", fmt.Sprintf(`{"name":"Renamed","companies":[%q,%q],
			"updated":%q}`, e.company.Id, e.other.Id, detail.Updated), e.multiTok, http.StatusOK, &updated)
		if updated.Name != "Renamed" {
			t.Fatalf("renamed group = %+v", updated)
		}
		e.do(http.MethodPut, base+"/"+created.ID+"/edit", fmt.Sprintf(`{"name":"Stale","companies":[%q,%q],
			"updated":%q}`, e.company.Id, e.other.Id, detail.Updated), e.multiTok, http.StatusConflict)
		e.do(http.MethodGet, base+"/"+created.ID+"/edit", "", e.otherTok, http.StatusNotFound)
	})
}

func TestParityRowsTaxReturnsIndex(t *testing.T) {
	t.Run("web.tax-returns.index", func(t *testing.T) {
		e := newParityEnv(t)
		base := e.base("parity-co") + "/tax-returns"
		for i := 0; i < 28; i++ {
			e.do(http.MethodPost, base+"/drafts", fmt.Sprintf(`{"tax_agency_id":300,"tax_return_no":"TR-IDX-%03d",
			"period_start":"2025-%02d-01","period_end":"2025-%02d-28"}`, i, i%12+1, i%12+1),
				e.reportsTok, http.StatusCreated)
		}
		var page struct {
			Items []struct {
				TaxReturnNo string `json:"tax_return_no"`
				Status      string `json:"status"`
			} `json:"items"`
			Meta struct {
				Total   int `json:"total"`
				PerPage int `json:"per_page"`
			} `json:"meta"`
		}
		e.json(http.MethodGet, base, "", e.reportsTok, http.StatusOK, &page)
		if len(page.Items) != 25 || page.Meta.Total != 28 || page.Meta.PerPage != 25 {
			t.Fatalf("tax returns page = %d/%d meta=%+v", len(page.Items), page.Meta.Total, page.Meta)
		}
		e.json(http.MethodGet, base+"?q=TR-IDX-027", "", e.reportsTok, http.StatusOK, &page)
		if len(page.Items) != 1 || page.Items[0].TaxReturnNo != "TR-IDX-027" {
			t.Fatalf("tax return search = %+v", page.Items)
		}
		e.json(http.MethodGet, base+"?status=draft", "", e.reportsTok, http.StatusOK, &page)
		if page.Meta.Total != 28 {
			t.Fatalf("tax return status filter = %d", page.Meta.Total)
		}
		e.do(http.MethodGet, base, "", e.accountingTok, http.StatusForbidden)
		e.do(http.MethodGet, e.base("other-parity")+"/tax-returns", "", e.reportsTok, http.StatusNotFound)
		_ = strings.ToLower

	})
}

func TestReportGroupCompanyCountOnCreateAndEdit(t *testing.T) {
	e := newParityEnv(t)
	const base = "/api/lineledger/settings/report-groups"
	ids := []string{e.company.Id, e.other.Id}
	for n := len(ids); n < 11; n++ {
		company := saveJournalRouteRecord(t, e.app, "companies", map[string]any{
			"name": fmt.Sprintf("Extra Books %d", n), "slug": fmt.Sprintf("extra-books-%d", n),
			"active": true, "currency_code": "USD", "address_country": "US", "fiscal_year_start_month": 1,
			"setup_completed_at": time.Now(),
		})
		saveJournalRouteRecord(t, e.app, "company_members", map[string]any{
			"company": company.Id, "user": e.multi.Id, "role": "owner", "active": true,
		})
		ids = append(ids, company.Id)
	}
	payload := func(companies []string) string {
		t.Helper()
		body, err := json.Marshal(map[string]any{"name": "Combined Books", "companies": companies})
		if err != nil {
			t.Fatal(err)
		}
		return string(body)
	}
	var created struct{ ID string }
	e.json(http.MethodPost, base, payload(ids[:2]), e.multiTok, http.StatusCreated, &created)
	path := base + "/" + created.ID + "/edit"
	for _, invalid := range [][]string{ids[:1], ids, {ids[0], ids[0]}} {
		e.do(http.MethodPost, base, payload(invalid), e.multiTok, http.StatusBadRequest)
		e.do(http.MethodPut, path, payload(invalid), e.multiTok, http.StatusBadRequest)
	}
	e.do(http.MethodPut, path, payload(ids[:10]), e.multiTok, http.StatusOK)
	for _, legacy := range [][]string{ids[:1], ids} {
		record := saveJournalRouteRecord(t, e.app, "report_groups", map[string]any{
			"name": "Legacy Books", "user": e.multi.Id, "companies": legacy, "currency_code": "USD",
			"settings": map[string]any{},
		})
		e.do(http.MethodGet, base+"/"+record.Id+"/edit", "", e.multiTok, http.StatusOK)
		e.do(http.MethodGet, base+"/"+record.Id+"/edit", "", e.otherTok, http.StatusNotFound)
	}
}
