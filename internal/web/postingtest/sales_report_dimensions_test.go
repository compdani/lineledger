package postingtest

import (
	"context"
	"net/http"
	"testing"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/editlock"
	"github.com/compdani/lineledger/internal/ledger"
	"github.com/compdani/lineledger/internal/reporting"
)

func TestSalesReceiptReportDimensionsFootToProfitInsights(t *testing.T) {
	env := newSalesReceiptTest(t)
	env.company.Set("features_funds", true)
	env.company.Set("contribution_method", "restricted_fund")
	if err := env.app.Save(env.company); err != nil {
		t.Fatal(err)
	}
	other := env.saveRecord("companies", map[string]any{
		"name": "Other Sales", "slug": "other-sales-dimensions", "active": true, "currency_code": "USD",
		"fiscal_year_start_month": 1, "timezone": "UTC",
	})
	for _, dim := range []struct {
		collection string
		id         int64
		company    *core.Record
		name       string
	}{
		{ledger.CollectionClassifications, 21, env.company, "Service"},
		{ledger.CollectionClassifications, 22, env.company, "Retail"},
		{ledger.CollectionClassifications, 23, other, "Other tenant"},
		{ledger.CollectionLocations, 31, env.company, "North"},
		{"funds", 41, env.company, "General fund"},
	} {
		env.saveRecord(dim.collection, map[string]any{
			"company": dim.company.Id, "public_id": dim.id, "name": dim.name, "is_active": true,
		})
	}
	env.saveRecord(ledger.CollectionContacts, map[string]any{
		"company": env.company.Id, "public_id": 972, "display_name": "Buyer", "is_customer": true, "is_active": true,
	})
	const input = `{"contact_id":972,"receipt_date":"2026-11-05","deposit_to_account_id":1201,"post":true,
		"lines":[{"account_id":4001,"description":"Service","quantity":"1","unit_price_cents":5000,"class_id":21,"location_id":31,"fund_id":41},
		         {"account_id":4001,"description":"Retail","quantity":"1","unit_price_cents":7000,"class_id":22}]}`
	env.receipt(http.MethodPost, "/sales-receipts", input, editlock.Result{}, http.StatusCreated)
	const period = "?start=2026-11-01&end=2026-11-30"
	get := func(path string) reporting.Result {
		t.Helper()
		body := env.do(http.MethodGet, "/reports/"+path, "", env.ownerTok, editlock.Result{}, http.StatusOK)
		return decodeJSON[reporting.Result](t, body)
	}
	for _, tc := range []struct {
		path   string
		amount float64
	}{
		{"sales-by-customer" + period, 12000},
		{"sales-by-customer" + period + "&class=21", 5000},
		{"sales-by-customer" + period + "&class=22", 7000},
		{"sales-by-customer" + period + "&location=31", 5000},
		{"sales-by-customer" + period + "&fund=41", 12000},
		{"sales-by-customer" + period + "&class=21&location=31&fund=41", 5000},
		{"sales-by-item" + period + "&class=21", 5000},
		{"sales-by-item" + period + "&class=22", 7000},
		{"sales-by-item" + period + "&location=31", 5000},
		{"sales-by-item" + period + "&fund=41", 12000},
		{"sales-by-rep" + period + "&class=21&location=31", 0},
		{"sales-by-customer-detail" + period, 12000},
	} {
		result := get(tc.path)
		if got := result.Tables[0].Totals["amount_cents"]; got != tc.amount {
			t.Errorf("%s total = %v, want %v", tc.path, got, tc.amount)
		}
	}
	env.do(http.MethodGet, "/reports/sales-by-customer"+period+"&class=23", "", env.ownerTok, editlock.Result{}, http.StatusBadRequest)
	profit := get("profit-insights" + period + "&class=21&location=31")
	for _, table := range profit.Tables {
		if table.Key == "customer_movers" {
			if len(table.Rows) != 1 || table.Rows[0].Values["current"] != float64(5000) {
				t.Fatalf("Profit Insights customer movers = %+v", table.Rows)
			}
			break
		}
	}
	// The HTTP allowlist has no fund parameter on these reports, but the
	// builder itself must also ignore a Fund set by an internal caller:
	// Laravel's salesByDimension has no fund argument at all.
	tenant, err := env.policy.AuthorizeInTx(env.app, env.actor, env.company.Id, access.CompanyAuthOptions{
		AllowedAudiences: []access.ActorKind{access.ActorStaff},
		AllSections:      []auth.Section{auth.SectionReports},
	})
	if err != nil {
		t.Fatal(err)
	}
	tables, err := reporting.SalesSummary("contact")(context.Background(), env.app, tenant, reporting.Parameters{
		Period: reporting.Period{Start: "2026-11-01", End: "2026-11-30"}, Fund: 41,
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := tables[0].Totals["amount_cents"]; got != ledger.Cents(12000) {
		t.Fatalf("fund-filtered builder total = %v, want 12000", got)
	}
}
