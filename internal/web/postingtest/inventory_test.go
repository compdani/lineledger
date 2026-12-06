package postingtest

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/pocketbase/apis"
	"ganigeorgiev.com/pocketbase/pocketbase/core"

	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/ledger"
	"github.com/compdani/lineledger/internal/web"
	_ "github.com/compdani/lineledger/migrations"
)

func TestInventoryHTTPRoutes(t *testing.T) {
	app := core.NewBaseApp(core.BaseAppConfig{DataDir: migratedTemplate(t)})
	if err := app.Bootstrap(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = app.ClearBootstrap() })
	app.Settings().Logs.MaxDays = 0
	if err := app.RunAppMigrations(); err != nil {
		t.Fatal(err)
	}

	policy := access.New()
	router, err := apis.NewRouter(app)
	if err != nil {
		t.Fatal(err)
	}
	service := ledger.NewService(app, policy)
	web.RegisterInventoryRoutes(router, policy, service)
	mux, err := router.BuildMux()
	if err != nil {
		t.Fatal(err)
	}

	company := saveJournalRouteRecord(t, app, "companies", map[string]any{
		"name": "Inventory Co", "slug": "inventory-co", "active": true,
		"currency_code": "CAD", "timezone": "UTC", "fiscal_year_start_month": 1,
		"setup_completed_at": time.Now().UTC(),
	})
	otherCompany := saveJournalRouteRecord(t, app, "companies", map[string]any{
		"name": "Other Inventory", "slug": "other-inventory", "active": true,
		"currency_code": "CAD", "timezone": "UTC", "fiscal_year_start_month": 1,
		"setup_completed_at": time.Now().UTC(),
	})
	saveJournalRouteRecord(t, app, "accounts", map[string]any{
		"company": company.Id, "public_id": 1400, "code": "1400", "name": "Inventory Asset",
		"type": "asset", "subtype": "inventory", "normal_balance": "debit",
		"is_active": true, "is_system": true, "balance_cents": 0,
	})
	saveJournalRouteRecord(t, app, "accounts", map[string]any{
		"company": company.Id, "public_id": 5000, "code": "5000", "name": "COGS",
		"type": "expense", "subtype": "cost_of_goods_sold", "normal_balance": "debit",
		"is_active": true, "is_system": false, "balance_cents": 0,
	})
	saveJournalRouteRecord(t, app, "accounts", map[string]any{
		"company": company.Id, "public_id": 4000, "code": "4000", "name": "Sales",
		"type": "income", "subtype": "income", "normal_balance": "credit",
		"is_active": true, "is_system": false, "balance_cents": 0,
	})
	staff := saveJournalRouteRecord(t, app, "users", map[string]any{
		"name": "Inventory Owner", "email": "inventory-owner@example.test", "password": "Example!12345",
		"verified": true, "active": true,
	})
	member := saveJournalRouteRecord(t, app, "company_members", map[string]any{
		"company": company.Id, "user": staff.Id, "role": string(auth.RoleOwner), "active": true,
	})
	for _, doc := range policy.Options().RequiredLegalDocs {
		saveJournalRouteRecord(t, app, "legal_acceptances", map[string]any{
			"user": staff.Id, "document_key": doc.Key, "version": doc.Version,
			"accepted_at": time.Now().UTC(),
		})
	}
	token, err := staff.NewAuthToken()
	if err != nil {
		t.Fatal(err)
	}

	do := func(method, path, body, authToken string, want int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if authToken != "" {
			req.Header.Set("Authorization", "Bearer "+authToken)
		}
		res := httptest.NewRecorder()
		mux.ServeHTTP(res, req)
		if res.Code != want {
			t.Fatalf("%s %s: status = %d, want %d; body=%s", method, path, res.Code, want, res.Body)
		}
		if res.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%s %s Cache-Control = %q", method, path, res.Header().Get("Cache-Control"))
		}
		return res
	}

	const base = web.APIPrefix + "/companies/inventory-co"
	const other = web.APIPrefix + "/companies/other-inventory"

	do(http.MethodGet, base+"/items", "", "", http.StatusUnauthorized)
	do(http.MethodPost, base+"/item-categories", `{"name":"Anon"}`, "", http.StatusUnauthorized)
	do(http.MethodGet, other+"/items", "", token, http.StatusNotFound)
	do(http.MethodPost, other+"/items", `{"name":"Nope","type":"inventory","track_inventory":true,"active":true}`, token, http.StatusNotFound)
	do(http.MethodPost, base+"/items", `{"id":4,"name":"Body","type":"service","active":true}`, token, http.StatusBadRequest)
	do(http.MethodGet, base+"/reports/inventory-valuation", "", token, http.StatusBadRequest)

	var category ledger.ItemCategoryResult
	if err := json.Unmarshal(do(http.MethodPost, base+"/item-categories", `{"name":"Hardware"}`, token, http.StatusCreated).Body.Bytes(), &category); err != nil {
		t.Fatal(err)
	}
	if category.ID != 1 || category.Name != "Hardware" {
		t.Fatalf("category = %+v", category)
	}
	do(http.MethodPost, base+"/item-categories", `{"name":"hardware"}`, token, http.StatusConflict)

	var item ledger.ItemResult
	if err := json.Unmarshal(do(http.MethodPost, base+"/items", `{
		"name":"Bolt","sku":"B-1","type":"inventory","track_inventory":true,"active":true,
		"item_category_id":1,"inventory_asset_account_id":1400,"cogs_account_id":5000,
		"default_price_cents":250
	}`, token, http.StatusCreated).Body.Bytes(), &item); err != nil {
		t.Fatal(err)
	}
	if item.ID != 1 || item.SKU != "B-1" || item.ItemCategoryID != 1 || item.InventoryAssetAccountID != 1400 || item.QtyOnHand != "0" {
		t.Fatalf("item = %+v", item)
	}
	var page struct {
		Items []ledger.ItemResult `json:"items"`
		Next  *int64              `json:"next_after"`
	}
	if err := json.Unmarshal(do(http.MethodGet, base+"/items?limit=1", "", token, http.StatusOK).Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 1 || page.Items[0].ID != item.ID || page.Next != nil {
		t.Fatalf("item page = %+v", page)
	}
	saveJournalRouteRecord(t, app, "items", map[string]any{
		"company": otherCompany.Id, "public_id": 99, "name": "Foreign item", "type": "service", "is_active": true,
	})
	do(http.MethodGet, other+"/inventory/items/99/history", "", token, http.StatusNotFound)
	var history struct {
		Items []struct {
			ID     int64  `json:"id"`
			Source string `json:"source"`
		} `json:"items"`
		Meta struct {
			Page  int `json:"page"`
			Total int `json:"total"`
		} `json:"meta"`
	}
	if err := json.Unmarshal(do(http.MethodGet, base+"/inventory/items/1/history", "", token, http.StatusOK).Body.Bytes(), &history); err != nil {
		t.Fatal(err)
	}
	if len(history.Items) != 0 || history.Meta.Page != 1 || history.Meta.Total != 0 {
		t.Fatalf("item history = %+v", history)
	}
	// Laravel's items page and SaveItem do not enforce a unique SKU (the column
	// is only indexed for search), so a duplicate is saveable.
	duplicate := decodeItem(t, do(http.MethodPost, base+"/items", `{
		"name":"Bolt Copy","sku":"B-1","type":"service","active":true,
		"income_account_id":1400,"default_price_cents":250
	}`, token, http.StatusCreated))
	if duplicate.ID == item.ID || duplicate.SKU != "B-1" || duplicate.Name != "Bolt Copy" {
		t.Fatalf("duplicate-SKU item = %+v", duplicate)
	}
	updated := decodeItem(t, do(http.MethodPut, base+"/items/1", `{
		"name":"Hex Bolt","sku":"B-1","type":"inventory","track_inventory":true,"active":true,
		"item_category_id":1,"inventory_asset_account_id":1400,"cogs_account_id":5000,
		"default_price_cents":250,"expected_updated":"`+item.Updated+`"
	}`, token, http.StatusOK))
	if updated.Name != "Hex Bolt" || updated.Updated == item.Updated {
		t.Fatalf("updated item = %+v", updated)
	}
	do(http.MethodPut, base+"/items/1", `{
		"name":"Stale","sku":"B-1","type":"inventory","track_inventory":true,"active":true,
		"expected_updated":"`+item.Updated+`"
	}`, token, http.StatusConflict)

	settingsURL := base + "/settings/inventory"
	var invSettings struct {
		CostingMethod          string `json:"costing_method"`
		CanChangeCostingMethod bool   `json:"can_change_costing_method"`
		AssetAccountID         int64  `json:"default_inventory_asset_account_id"`
		COGSAccountID          int64  `json:"default_cogs_account_id"`
	}
	if err := json.Unmarshal(do(http.MethodGet, settingsURL, "", token, http.StatusOK).Body.Bytes(), &invSettings); err != nil {
		t.Fatal(err)
	}
	if invSettings.CostingMethod != "weighted_average" || !invSettings.CanChangeCostingMethod || invSettings.AssetAccountID != 0 {
		t.Fatalf("initial inventory settings = %+v", invSettings)
	}
	if err := json.Unmarshal(do(http.MethodPut, settingsURL, `{
		"costing_method":"weighted_average","default_inventory_asset_account_id":1400,"default_cogs_account_id":5000
	}`, token, http.StatusOK).Body.Bytes(), &invSettings); err != nil {
		t.Fatal(err)
	}
	if invSettings.AssetAccountID != 1400 || invSettings.COGSAccountID != 5000 {
		t.Fatalf("saved inventory settings = %+v", invSettings)
	}
	var draft ledger.StockAdjustmentResult
	if err := json.Unmarshal(do(http.MethodPost, base+"/stock-adjustments", `{
		"adjustment_date":"2026-11-01","reason":"recount","notes":"count",
		"lines":[{"item_id":1,"qty_change":"10","unit_cost_cents":250}]
	}`, token, http.StatusCreated).Body.Bytes(), &draft); err != nil {
		t.Fatal(err)
	}
	if draft.Status != "draft" || draft.AdjustmentNo == "" || len(draft.Lines) != 1 || draft.Lines[0].ValueCents != 2500 {
		t.Fatalf("draft = %+v", draft)
	}

	type stockAdjustmentRows struct {
		Items []ledger.StockAdjustmentResult `json:"items"`
	}
	listed := decodeJSON[stockAdjustmentRows](t, do(http.MethodGet, base+"/stock-adjustments?page=1", "", token, http.StatusOK).Body.Bytes())
	if len(listed.Items) != 1 || listed.Items[0].ID != draft.ID || listed.Items[0].LineCount != 1 || len(listed.Items[0].Lines) != 0 {
		t.Fatalf("adjustment list = %+v", listed)
	}

	company.Set("lock_date", "2026-11-01")
	if err := app.Save(company); err != nil {
		t.Fatal(err)
	}
	do(http.MethodPost, base+"/stock-adjustments/1/actions/post", `{"offset_account_id":5000}`, token, http.StatusLocked)
	company.Set("lock_date", "")
	if err := app.Save(company); err != nil {
		t.Fatal(err)
	}

	var posted ledger.StockAdjustmentResult
	if err := json.Unmarshal(do(http.MethodPost, base+"/stock-adjustments/1/actions/post", `{"offset_account_id":5000}`, token, http.StatusOK).Body.Bytes(), &posted); err != nil {
		t.Fatal(err)
	}
	if posted.Status != "posted" || posted.JournalEntryID == 0 || posted.Lines[0].ValueCents != 2500 {
		t.Fatalf("posted = %+v", posted)
	}
	type historyRow struct {
		Source   string `json:"source"`
		SourceID int64  `json:"source_id"`
		Quantity string `json:"qty_change"`
		Notes    string `json:"notes"`
		Reversal bool   `json:"reversal"`
	}
	var itemHistory struct {
		Items []historyRow `json:"items"`
	}
	if err := json.Unmarshal(do(http.MethodGet, base+"/inventory/items/1/history", "", token, http.StatusOK).Body.Bytes(), &itemHistory); err != nil {
		t.Fatal(err)
	}
	if len(itemHistory.Items) != 1 || itemHistory.Items[0].Source != "StockAdjustment" ||
		itemHistory.Items[0].SourceID != draft.ID || itemHistory.Items[0].Quantity != "10" || itemHistory.Items[0].Notes != "count" {
		t.Fatalf("item history = %+v", itemHistory.Items)
	}
	viewed := decodeAdjustment(t, do(http.MethodGet, base+"/stock-adjustments/1", "", token, http.StatusOK))
	if viewed.Status != "posted" || viewed.Lines[0].QtyChange != "10" {
		t.Fatalf("viewed = %+v", viewed)
	}

	var report ledger.InventoryValuationReport
	if err := json.Unmarshal(do(http.MethodGet, base+"/reports/inventory-valuation?as_of=2026-11-26", "", token, http.StatusOK).Body.Bytes(), &report); err != nil {
		t.Fatal(err)
	}
	if report.DifferenceCents != 0 || report.TotalValuationCents != 2500 || report.LedgerInventoryBalanceCents != 2500 ||
		len(report.Items) != 1 || report.Items[0].QtyOnHand != "10" {
		t.Fatalf("valuation = %+v", report)
	}

	short := decodeAdjustment(t, do(http.MethodPost, base+"/stock-adjustments", `{
		"adjustment_date":"2026-11-02","reason":"shrinkage",
		"lines":[{"item_id":1,"qty_change":"-11"}]
	}`, token, http.StatusCreated))
	do(http.MethodPost, base+"/stock-adjustments/"+jsonID(short.ID)+"/actions/post", `{"offset_account_id":5000}`, token, http.StatusUnprocessableEntity)
	// Each adjustment counts only its own lines.
	both := decodeJSON[stockAdjustmentRows](t, do(http.MethodGet, base+"/stock-adjustments?page=1", "", token, http.StatusOK).Body.Bytes())
	if len(both.Items) != 2 || both.Items[0].LineCount != 1 || both.Items[1].LineCount != 1 {
		t.Fatalf("adjustment line counts = %+v", both.Items)
	}

	voided := decodeAdjustment(t, do(http.MethodPost, base+"/stock-adjustments/1/actions/void", ``, token, http.StatusOK))
	if voided.Status != "voided" || voided.VoidedAt == "" {
		t.Fatalf("voided = %+v", voided)
	}
	if err := json.Unmarshal(do(http.MethodGet, base+"/inventory/items/1/history", "", token, http.StatusOK).Body.Bytes(), &itemHistory); err != nil {
		t.Fatal(err)
	}
	if len(itemHistory.Items) != 2 || !itemHistory.Items[0].Reversal || itemHistory.Items[0].Quantity != "-10" {
		t.Fatalf("item history after void = %+v", itemHistory.Items)
	}
	if err := json.Unmarshal(do(http.MethodGet, base+"/reports/inventory-valuation?as_of="+time.Now().AddDate(0, 0, 2).Format(time.DateOnly), "", token, http.StatusOK).Body.Bytes(), &report); err != nil {
		t.Fatal(err)
	}
	if report.DifferenceCents != 0 || report.TotalValuationCents != 0 || report.LedgerInventoryBalanceCents != 0 {
		t.Fatalf("voided valuation = %+v", report)
	}

	// Once a stock movement exists the costing method is locked and a submitted
	// change is ignored, exactly like Laravel's form.
	if err := json.Unmarshal(do(http.MethodPut, settingsURL, `{
		"costing_method":"fifo","default_inventory_asset_account_id":1400,"default_cogs_account_id":5000
	}`, token, http.StatusOK).Body.Bytes(), &invSettings); err != nil {
		t.Fatal(err)
	}
	if invSettings.CostingMethod != "weighted_average" || invSettings.CanChangeCostingMethod {
		t.Fatalf("locked inventory settings = %+v", invSettings)
	}

	t.Run("server list pages", func(t *testing.T) {
		saveJournalRouteRecord(t, app, "items", map[string]any{
			"company": otherCompany.Id, "public_id": 98, "name": "Another company's stock",
			"type": "inventory", "track_inventory": true, "is_active": true,
			"qty_on_hand": "10", "avg_cost_cents": 500,
		})
		for i := range 27 {
			saveJournalRouteRecord(t, app, "items", map[string]any{
				"company": company.Id, "public_id": 1000 + i, "name": fmt.Sprintf("Part %02d", 26-i),
				"sku": fmt.Sprintf("SKU-%02d", i), "type": "inventory", "track_inventory": true, "is_active": true,
				"qty_on_hand": "1.5", "avg_cost_cents": 101,
				"reorder_point": []string{"1.5", "1.6", ""}[i%3],
			})
			date := "2026-12-01"
			if i == 0 {
				date = "2026-12-02"
			}
			saveJournalRouteRecord(t, app, "stock_adjustments", map[string]any{
				"company": company.Id, "public_id": 1000 + i, "adjustment_no": fmt.Sprintf("S-%02d", i),
				"adjustment_date": date, "reason": "recount", "status": "draft",
				"notes": []string{"Cycle", "Damage"}[i%2],
			})
		}
		type stockPage struct {
			Items []struct {
				ID    int64  `json:"id"`
				Name  string `json:"name"`
				Low   bool   `json:"low_stock"`
				Value int64  `json:"value_cents"`
			} `json:"items"`
			Meta struct {
				Total int `json:"total"`
				Pages int `json:"total_pages"`
			} `json:"meta"`
			Value int64 `json:"total_value_cents"`
		}
		list := func(query string) stockPage {
			t.Helper()
			return decodeJSON[stockPage](t, do(http.MethodGet, base+"/items?"+query, "", token, http.StatusOK).Body.Bytes())
		}
		first := list("page=1")
		if len(first.Items) != 25 || first.Meta.Total != 28 || first.Meta.Pages != 2 ||
			first.Items[0].Name != "Hex Bolt" || first.Items[1].Name != "Part 00" || first.Value != 27*152 {
			t.Fatalf("inventory first page = %+v", first)
		}
		second := list("page=2")
		if len(second.Items) != 3 || second.Items[2].Name != "Part 26" {
			t.Fatalf("inventory second page = %+v", second)
		}
		low := list("page=1&low=1&q=SKU-01")
		if len(low.Items) != 1 || !low.Items[0].Low || low.Items[0].Value != 152 || low.Value != first.Value {
			t.Fatalf("low stock page = %+v", low)
		}
		low = list("page=1&low=1&q=Part")
		if len(low.Items) != 9 {
			t.Fatalf("below reorder (excluding equal and unset) = %+v", low)
		}
		do(http.MethodGet, other+"/items?page=1", "", token, http.StatusNotFound)

		type adjustmentPage struct {
			Items []ledger.StockAdjustmentResult `json:"items"`
		}
		adjustments := func(query string) []ledger.StockAdjustmentResult {
			t.Helper()
			return decodeJSON[adjustmentPage](t, do(http.MethodGet, base+"/stock-adjustments?"+query, "", token, http.StatusOK).Body.Bytes()).Items
		}
		rows := adjustments("page=1")
		if len(rows) != 25 || rows[0].ID != 1000 || rows[1].ID != 1026 || rows[24].ID != 1003 {
			t.Fatalf("adjustment list of %d out of date/id order", len(rows))
		}
		older := adjustments("page=2")
		if len(older) < 2 || older[0].ID != 1002 || older[1].ID != 1001 {
			t.Fatalf("adjustment second page = %+v", older)
		}
		notes := adjustments("page=1&q=Damage")
		number := adjustments("page=1&q=S-00")
		if len(notes) != 13 || notes[0].ID != 1025 || len(number) != 1 || number[0].ID != 1000 {
			t.Fatalf("adjustment search returned %d notes and %d numbers", len(notes), len(number))
		}
	})

	member.Set("active", false)
	if err := app.Save(member); err != nil {
		t.Fatal(err)
	}
	do(http.MethodGet, base+"/items", "", token, http.StatusNotFound)
	do(http.MethodGet, base+"/items/1", "", token, http.StatusNotFound)
	do(http.MethodPost, base+"/item-categories", `{"name":"After"}`, token, http.StatusNotFound)
	do(http.MethodPost, base+"/stock-adjustments/1/actions/void", ``, token, http.StatusNotFound)
	do(http.MethodGet, base+"/reports/inventory-valuation?as_of=2026-11-26", "", token, http.StatusNotFound)
}

func decodeItem(t *testing.T, res *httptest.ResponseRecorder) ledger.ItemResult {
	t.Helper()
	var result ledger.ItemResult
	if err := json.Unmarshal(res.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	return result
}

func decodeAdjustment(t *testing.T, res *httptest.ResponseRecorder) ledger.StockAdjustmentResult {
	t.Helper()
	var result ledger.StockAdjustmentResult
	if err := json.Unmarshal(res.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	return result
}
