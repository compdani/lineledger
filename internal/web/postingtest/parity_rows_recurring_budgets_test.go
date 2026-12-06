package postingtest

import (
	"fmt"
	"net/http"
	"testing"
)

func TestParityRowsRecurringDocuments(t *testing.T) {
	e := newParityEnv(t)
	base := e.base("parity-co") + "/recurring-documents/invoice"
	input := func(contact int64, cents int64) string {
		return fmt.Sprintf(`{"frequency":"monthly","day_anchor":"last_day","start_date":"2026-09-02","end_type":"never",
			"automation_mode":"draft","contact_id":%d,"memo":"Recurring",
			"lines":[{"account_id":4000,"description":"Service","quantity":"1.2500","unit_price_cents":%d}]}`, contact, cents)
	}
	create := func(contact int64, cents int64) map[string]any {
		t.Helper()
		var out map[string]any
		e.json(http.MethodPost, base, input(contact, cents), e.customersTok, http.StatusCreated, &out)
		return out
	}

	t.Run("web.recurring.create", func(t *testing.T) {
		e.t = t
		created := create(6001, 200)
		if created["document_type"] != "invoice" || created["automation_mode"] != "draft" ||
			created["next_run_date"] != "2026-09-30" {
			t.Fatalf("recurring invoice = %+v", created)
		}
		e.do(http.MethodPost, base, input(6002, 200), e.customersTok, http.StatusUnprocessableEntity)
		e.do(http.MethodPost, base, input(6101, 200), e.customersTok, http.StatusUnprocessableEntity)
		e.do(http.MethodPost, base, `{"frequency":"monthly","day_anchor":"last_day","start_date":"2026-09-02",
			"end_type":"never","automation_mode":"draft","contact_id":6001,"lines":[]}`,
			e.customersTok, http.StatusUnprocessableEntity)
	})

	t.Run("web.recurring.index", func(t *testing.T) {
		e.t = t
		create(6001, 300)
		var bill map[string]any
		e.json(http.MethodPost, e.base("parity-co")+"/recurring-documents/bill", input(6002, 300),
			e.vendorsTok, http.StatusCreated, &bill)
		if bill["document_type"] != "bill" {
			t.Fatalf("recurring bill = %+v", bill)
		}
		var list struct {
			Items []map[string]any `json:"items"`
			Meta  struct {
				Page       int   `json:"page"`
				PerPage    int   `json:"per_page"`
				Total      int64 `json:"total"`
				TotalPages int   `json:"total_pages"`
			} `json:"meta"`
		}
		listBase := e.base("parity-co") + "/recurring-documents"
		e.json(http.MethodGet, listBase, "", e.customersTok, http.StatusOK, &list)
		if list.Meta.Total != 3 || list.Meta.PerPage != 25 || len(list.Items) != 3 {
			t.Fatalf("recurring list = %+v", list)
		}
		// Active first, then the next run date.
		if list.Items[0]["is_active"] != true || list.Items[0]["next_run_date"] != "2026-09-30" {
			t.Fatalf("recurring order = %+v", list.Items)
		}
		// The page is shared by Customers and Vendors.
		e.json(http.MethodGet, listBase, "", e.vendorsTok, http.StatusOK, &list)
		if list.Meta.Total != 3 {
			t.Fatalf("vendor recurring list = %+v", list)
		}
		e.json(http.MethodGet, listBase+"?type=invoice", "", e.customersTok, http.StatusOK, &list)
		if list.Meta.Total != 2 || list.Items[0]["document_type"] != "invoice" {
			t.Fatalf("recurring invoice filter = %+v", list.Items)
		}
		e.json(http.MethodGet, listBase+"?type=bill", "", e.customersTok, http.StatusOK, &list)
		if list.Meta.Total != 1 || list.Items[0]["document_type"] != "bill" {
			t.Fatalf("recurring bill filter = %+v", list.Items)
		}
		e.do(http.MethodGet, listBase+"?type=estimate", "", e.customersTok, http.StatusBadRequest)
		e.json(http.MethodGet, listBase+"?per_page=2&page=2", "", e.customersTok, http.StatusOK, &list)
		if len(list.Items) != 1 || list.Meta.Page != 2 || list.Meta.TotalPages != 2 {
			t.Fatalf("recurring page 2 = %+v", list)
		}
		e.json(http.MethodGet, listBase+"?per_page=1&page=99", "", e.customersTok, http.StatusOK, &list)
		if len(list.Items) != 0 || list.Meta.Total != 3 {
			t.Fatalf("recurring page past end = %+v", list)
		}
		e.do(http.MethodGet, e.base("other-parity")+"/recurring-documents", "", e.customersTok, http.StatusNotFound)
		e.do(http.MethodGet, base, "", e.vendorsTok, http.StatusOK)
	})

	t.Run("web.recurring.edit", func(t *testing.T) {
		e.t = t
		created := create(6001, 400)
		id := created["id"].(string)
		var updated map[string]any
		e.json(http.MethodPut, fmt.Sprintf("%s/%s", base, id), `{"frequency":"monthly","day_anchor":"last_day",
			"start_date":"2026-09-02","end_type":"never","automation_mode":"draft","contact_id":6001,"memo":"Changed",
			"lines":[{"account_id":4000,"description":"Changed","quantity":"1","unit_price_cents":500}]}`,
			e.customersTok, http.StatusOK, &updated)
		if updated["memo"] != "Changed" {
			t.Fatalf("updated recurring = %+v", updated)
		}
		e.do(http.MethodPut, e.base("other-parity")+fmt.Sprintf("/recurring-documents/invoice/%s", id),
			input(6101, 500), e.ownerTok, http.StatusNotFound)
		e.do(http.MethodPut, fmt.Sprintf("%s/%s", base, id), input(6001, 500), e.vendorsTok, http.StatusOK)
	})

	t.Run("web.recurring.show", func(t *testing.T) {
		e.t = t
		created := create(6001, 600)
		id := created["id"].(string)
		var detail map[string]any
		e.json(http.MethodGet, fmt.Sprintf("%s/%s", base, id), "", e.customersTok, http.StatusOK, &detail)
		if detail["document_type"] != "invoice" || detail["is_active"] != true {
			t.Fatalf("recurring detail = %+v", detail)
		}
		var generated struct {
			Generated struct {
				ID     int64 `json:"id"`
				Posted bool  `json:"posted"`
			} `json:"generated"`
			Schedule struct {
				Generated int64 `json:"occurrences_generated"`
			} `json:"schedule"`
		}
		e.json(http.MethodPost, fmt.Sprintf("%s/%s/generate", base, id), "", e.customersTok, http.StatusOK, &generated)
		if generated.Generated.ID == 0 || generated.Generated.Posted || generated.Schedule.Generated != 1 {
			t.Fatalf("generated recurring = %+v", generated)
		}
		var paused map[string]any
		e.json(http.MethodPost, fmt.Sprintf("%s/%s/pause", base, id), "", e.customersTok, http.StatusOK, &paused)
		if paused["is_active"] != false {
			t.Fatalf("paused recurring = %+v", paused)
		}
		e.do(http.MethodGet, e.base("other-parity")+fmt.Sprintf("/recurring-documents/invoice/%s", id), "", e.ownerTok, http.StatusNotFound)
		e.do(http.MethodGet, fmt.Sprintf("%s/%s", base, id), "", e.vendorsTok, http.StatusOK)
	})
}

func TestParityRowsBudgets(t *testing.T) {
	e := newParityEnv(t)
	base := e.base("parity-co") + "/budgets"
	class := e.record("classifications", map[string]any{
		"public_id": 9001, "company": e.company.Id, "name": "Department A", "is_active": true,
	})
	location := e.record("locations", map[string]any{
		"public_id": 9002, "company": e.company.Id, "name": "Head Office", "is_active": true,
	})
	_ = class
	_ = location
	create := func(name string, year int) int64 {
		e.t.Helper()
		var out struct {
			ID int64 `json:"id"`
		}
		e.json(http.MethodPost, base, fmt.Sprintf(`{"name":%q,"fiscal_year":%d,"class_id":9001,"location_id":9002,
			"notes":"Plan","lines":[{"account":4000,"months":[0,0,0,0,0,0,0,0,0,0,0,1]},
			{"account":5000,"months":[0,0,0,0,0,0,0,0,0,0,0,0]}]}`, name, year),
			e.reportsTok, http.StatusCreated, &out)
		return out.ID
	}
	_ = create

	t.Run("web.budgets.create", func(t *testing.T) {
		e.t = t
		var created struct {
			ID         int64  `json:"id"`
			Name       string `json:"name"`
			FiscalYear int    `json:"fiscal_year"`
			ClassID    int64  `json:"class_id"`
			LocationID int64  `json:"location_id"`
			LineCount  int    `json:"lines_count"`
			Lines      []struct {
				Account int64   `json:"account"`
				Months  []int64 `json:"months"`
			} `json:"lines"`
		}
		e.json(http.MethodPost, base, `{"name":"FY2026 plan","fiscal_year":2026,"class_id":9001,"location_id":9002,
			"notes":"Draft","lines":[{"account":4000,"months":[10000,20000,0,0,0,0,0,0,0,0,0,0]},
			{"account":5000,"months":[5000,0,0,0,0,0,0,0,0,0,0,0]}]}`, e.reportsTok, http.StatusCreated, &created)
		if created.ID == 0 || created.Name != "FY2026 plan" || created.FiscalYear != 2026 ||
			created.ClassID != 9001 || created.LocationID != 9002 || len(created.Lines) != 2 ||
			created.Lines[0].Months[0] != 10000 || created.Lines[0].Months[1] != 20000 {
			t.Fatalf("budget = %+v", created)
		}
		e.do(http.MethodPost, base, `{"name":"","fiscal_year":2026,"lines":[{"account":4000,"months":[]}]}`,
			e.reportsTok, http.StatusUnprocessableEntity)
		e.do(http.MethodPost, base, `{"name":"No lines","fiscal_year":2026,"lines":[]}`,
			e.reportsTok, http.StatusUnprocessableEntity)
		e.do(http.MethodPost, base, `{"name":"Foreign account","fiscal_year":2026,
			"lines":[{"account":6001,"months":[]}]}`, e.reportsTok, http.StatusUnprocessableEntity)
		e.do(http.MethodPost, base, `{"name":"Role","fiscal_year":2026,
			"lines":[{"account":4000,"months":[]}]}`, e.accountingTok, http.StatusForbidden)
		e.do(http.MethodGet, e.base("other-parity")+"/budgets", "", e.reportsTok, http.StatusNotFound)
	})

	t.Run("web.budgets.index", func(t *testing.T) {
		e.t = t
		create("FY2025 plan", 2025)
		create("Alpha plan", 2026)
		var list struct {
			Items []struct {
				ID         int64  `json:"id"`
				Name       string `json:"name"`
				FiscalYear int    `json:"fiscal_year"`
				ClassID    int64  `json:"class_id"`
				LocationID int64  `json:"location_id"`
				LineCount  int    `json:"lines_count"`
			} `json:"items"`
		}
		e.json(http.MethodGet, base, "", e.reportsTok, http.StatusOK, &list)
		if len(list.Items) < 2 || list.Items[0].FiscalYear != 2026 || list.Items[0].Name != "Alpha plan" ||
			list.Items[0].ClassID != 9001 || list.Items[0].LocationID != 9002 || list.Items[0].LineCount != 1 {
			t.Fatalf("budget list = %+v", list.Items)
		}
		e.do(http.MethodGet, base, "", e.accountingTok, http.StatusForbidden)
		e.do(http.MethodGet, e.base("other-parity")+"/budgets", "", e.reportsTok, http.StatusNotFound)
	})

	t.Run("web.budgets.edit", func(t *testing.T) {
		e.t = t
		created := create("Editable plan", 2026)
		var updated map[string]any
		e.json(http.MethodPut, fmt.Sprintf("%s/%d", base, created), `{"name":"Renamed plan","fiscal_year":2026,
			"class_id":9001,"location_id":9002,"notes":"Changed","lines":[{"account":4000,"months":[1,2,3,4,5,6,7,8,9,10,11,12]}]}`,
			e.reportsTok, http.StatusOK, &updated)
		if updated["name"] != "Renamed plan" {
			t.Fatalf("updated budget = %+v", updated)
		}
		e.do(http.MethodPut, e.base("other-parity")+fmt.Sprintf("/budgets/%d", created),
			`{"name":"Steal","fiscal_year":2026,"lines":[{"account":6001,"months":[]}]}`, e.ownerTok, http.StatusNotFound)
	})
}
