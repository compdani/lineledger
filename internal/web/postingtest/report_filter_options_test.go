package postingtest

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/compdani/lineledger/internal/reporting"
)

func TestReportFilterOptionsUseReportSectionAndCompany(t *testing.T) {
	e := newParityEnv(t)
	e.company.Set("features_classes", true)
	e.company.Set("features_locations", true)
	if err := e.app.Save(e.company); err != nil {
		t.Fatal(err)
	}
	for _, option := range []struct {
		table, owner, name string
		id                 int
	}{
		{"classifications", e.company.Id, "Downtown", 8210},
		{"classifications", e.company.Id, "North", 8211},
		{"classifications", e.other.Id, "Foreign class", 8212},
		{"locations", e.company.Id, "Warehouse", 8220},
	} {
		e.record(option.table, map[string]any{"company": option.owner, "public_id": option.id, "name": option.name, "is_active": true})
	}
	const path = "/reports/view/reports.income-statement/definition"
	res := e.do(http.MethodGet, e.base("parity-co")+path, "", e.reportsTok, http.StatusOK)
	var def reporting.ViewDefinition
	if err := json.Unmarshal(res.Body.Bytes(), &def); err != nil {
		t.Fatal(err)
	}
	want := []reporting.FilterOption{{ID: 8210, Label: "Downtown"}, {ID: 8211, Label: "North"}}
	var chosen []reporting.FilterOption
	for _, option := range def.FilterOptions["class"] {
		if option.ID >= 8210 {
			chosen = append(chosen, option)
		}
	}
	if !slices.Equal(chosen, want) || !slices.Contains(def.FilterOptions["location"], reporting.FilterOption{ID: 8220, Label: "Warehouse"}) {
		t.Fatalf("unexpected options: %#v", def.FilterOptions)
	}
	const directory = "/reports/view/reports.transactions/definition"
	res = e.do(http.MethodGet, e.base("parity-co")+directory, "", e.reportsTok, http.StatusOK)
	var body struct {
		Options map[string][]map[string]any `json:"filter_options"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"account", "contact", "class", "location"} {
		rows := body.Options[field]
		if len(rows) == 0 {
			t.Fatalf("no %s choices", field)
		}
		for _, row := range rows {
			if len(row) != 2 || row["id"] == nil || row["label"] == nil {
				t.Fatalf("excess or missing fields for %s: %#v", field, row)
			}
		}
	}
	e.record("contacts", map[string]any{"company": e.company.Id, "public_id": 8230, "display_name": "Only Employee", "is_employee": true, "is_active": true})
	for _, budget := range []struct {
		id      int
		name    string
		deleted any
	}{{8240, "Plan", ""}, {8241, "Discarded", "2026-01-01 00:00:00.000Z"}} {
		e.record("budgets", map[string]any{"company": e.company.Id, "public_id": budget.id, "name": budget.name, "fiscal_year": 2026, "deleted_at": budget.deleted})
	}
	choices := func(key, parameter string) []int64 {
		t.Helper()
		res := e.do(http.MethodGet, e.base("parity-co")+"/reports/view/"+key+"/definition", "", e.reportsTok, http.StatusOK)
		var got reporting.ViewDefinition
		if err := json.Unmarshal(res.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		var ids []int64
		for _, option := range got.FilterOptions[parameter] {
			ids = append(ids, int64(option.ID))
		}
		return ids
	}
	for key, want := range map[string][2]bool{
		"reports.ar-aging": {true, false}, "reports.ap-aging": {false, true}, "reports.contact-statement": {true, true},
	} {
		ids := choices(key, "contact")
		if len(ids) == 0 {
			t.Fatalf("%s offers no contacts", key)
		}
		if got := [2]bool{slices.Contains(ids, 6001), slices.Contains(ids, 6002)}; got != want || slices.Contains(ids, 8230) {
			t.Errorf("%s offers customer/vendor %v, want %v (%v)", key, got, want, ids)
		}
	}
	if ids := choices("reports.budget-vs-actual", "budget"); !slices.Equal(ids, []int64{8240}) {
		t.Errorf("budgets = %v", ids)
	}
	if label, _ := body.Options["account"][0]["label"].(string); !strings.Contains(label, " — ") {
		t.Errorf("account label = %q", label)
	}
	e.do(http.MethodGet, e.base("parity-co")+path, "", e.customersTok, http.StatusForbidden)
	e.do(http.MethodGet, e.base("other-parity")+path, "", e.reportsTok, http.StatusNotFound)
}
