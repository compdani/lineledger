package apiv1

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/audit"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/ledger"
)

const itemsURL = "/api/v1/items"

type itemFixture struct {
	income  *core.Record
	expense *core.Record
	asset   *core.Record
	cogs    *core.Record
	equity  *core.Record
	gst     *core.Record
	pst     *core.Record
}

func (a *apiTest) seedItemFixture() itemFixture {
	a.t.Helper()
	f := itemFixture{
		income:  a.journalAccount(a.company.Id, 501, "4000", "Sales", "income", "income", "credit", ""),
		expense: a.journalAccount(a.company.Id, 502, "5000", "Supplies", "expense", "expense", "debit", ""),
		asset:   a.journalAccount(a.company.Id, 503, "1400", "Inventory", "asset", "inventory", "debit", ""),
		cogs:    a.journalAccount(a.company.Id, 504, "5001", "Cost of Goods Sold", "expense", "cost_of_goods_sold", "debit", ""),
		equity:  a.journalAccount(a.company.Id, 505, "3000", "Opening Balance Equity", "equity", "equity", "credit", ""),
	}
	payable := a.journalAccount(a.company.Id, 506, "2200", "Tax Payable", "liability", "tax_payable", "credit", "")
	agency := a.journalTaxAgency(a.company.Id, 601, "State Revenue", payable.Id)
	f.gst = a.journalTaxCode(a.company.Id, agency.Id, 701, "GST", "GST 5%", "5", true)
	f.pst = a.journalTaxCode(a.company.Id, agency.Id, 702, "PST", "PST 7%", "7", true)
	return f
}

func encodeItemBody(t *testing.T, fields map[string]any) string {
	t.Helper()
	encoded, err := json.Marshal(fields)
	if err != nil {
		t.Fatal(err)
	}
	return string(encoded)
}

func itemPtr(value int64) *int64 { return &value }

func assertIntPtr(t *testing.T, got *int64, want int64, label string) {
	t.Helper()
	if got == nil || *got != want {
		t.Fatalf("%s = %v, want %d", label, got, want)
	}
}

func assertNilIntPtr(t *testing.T, got *int64, label string) {
	t.Helper()
	if got != nil {
		t.Fatalf("%s = %d, want null", label, *got)
	}
}

func decodeItemList(t *testing.T, body []byte) ([]itemResource, pageLinks, pageMeta) {
	t.Helper()
	var response struct {
		Data  []itemResource `json:"data"`
		Links pageLinks      `json:"links"`
		Meta  pageMeta       `json:"meta"`
	}
	if err := json.Unmarshal(body, &response); err != nil {
		t.Fatal(err)
	}
	return response.Data, response.Links, response.Meta
}

func TestItemCRUDRoundTripsResourceAndStableIDs(t *testing.T) {
	a := newAPITest(t)
	f := a.seedItemFixture()
	writer := a.issue(a.path, a.token, `["inventory:write"]`)
	reader := a.issue(a.path, a.token, `["items:read"]`)

	created := readData[itemResource](t, a.request(http.MethodPost, itemsURL, writer.Plaintext, "", encodeItemBody(t, map[string]any{
		"name":                          "Widget",
		"sku":                           "W-1",
		"description":                   "A widget",
		"income_account_id":             f.income.GetInt64("public_id"),
		"expense_account_id":            f.expense.GetInt64("public_id"),
		"default_tax_code_id":           f.gst.GetInt64("public_id"),
		"default_secondary_tax_code_id": f.pst.GetInt64("public_id"),
		"default_price_cents":           123456789,
		"reorder_point":                 "10.5",
		"is_active":                     false,
	}), http.StatusCreated))
	if created.ID <= 0 || created.Name != "Widget" || created.DefaultPriceCents != 123456789 {
		t.Fatalf("created item = %+v", created)
	}
	if created.SKU == nil || *created.SKU != "W-1" || created.Description == nil || *created.Description != "A widget" {
		t.Fatalf("created nullable text = %+v", created)
	}
	assertIntPtr(t, created.IncomeAccountID, f.income.GetInt64("public_id"), "income_account_id")
	assertIntPtr(t, created.ExpenseAccountID, f.expense.GetInt64("public_id"), "expense_account_id")
	assertIntPtr(t, created.DefaultTaxCodeID, f.gst.GetInt64("public_id"), "default_tax_code_id")
	assertIntPtr(t, created.DefaultSecondaryTaxCodeID, f.pst.GetInt64("public_id"), "default_secondary_tax_code_id")
	assertNilIntPtr(t, created.InventoryAssetAccountID, "inventory_asset_account_id")
	assertNilIntPtr(t, created.COGSAccountID, "cogs_account_id")
	if created.ReorderPoint == nil || *created.ReorderPoint != "10.5000" {
		t.Fatalf("reorder_point = %v, want 10.5000", created.ReorderPoint)
	}
	if created.QtyOnHand != "0.0000" || created.UnitCostCents != 0 || created.TrackInventory || created.IsActive {
		t.Fatalf("created inventory projection = %+v", created)
	}
	if created.CreatedAt == nil {
		t.Fatal("created_at is null")
	}
	if _, err := time.Parse(time.RFC3339, *created.CreatedAt); err != nil {
		t.Fatalf("created_at %q is not ISO-8601: %v", *created.CreatedAt, err)
	}

	stored, err := itemRecord(a.app, a.company.Id, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.GetString("type") != "service" || stored.GetString("default_tax_code") != f.gst.Id ||
		stored.GetString("default_secondary_tax_code") != f.pst.Id {
		t.Fatalf("native item = type %q tax %q/%q", stored.GetString("type"),
			stored.GetString("default_tax_code"), stored.GetString("default_secondary_tax_code"))
	}

	shown := readData[itemResource](t, a.request(http.MethodGet,
		fmt.Sprintf("%s/%d", itemsURL, created.ID), reader.Plaintext, "", "", http.StatusOK))
	if shown.ID != created.ID || shown.Name != "Widget" || shown.DefaultPriceCents != 123456789 ||
		shown.ReorderPoint == nil || *shown.ReorderPoint != "10.5000" {
		t.Fatalf("show item = %+v", shown)
	}

	// A full update without the optional keys clears them, exactly like
	// StoreItemRequest/UpdateItemRequest + SaveItem. is_active is preserved when
	// omitted.
	updated := readData[itemResource](t, a.request(http.MethodPatch,
		fmt.Sprintf("%s/%d", itemsURL, created.ID), writer.Plaintext, "",
		encodeItemBody(t, map[string]any{
			"name":              "Widget Renamed",
			"income_account_id": f.income.GetInt64("public_id"),
		}), http.StatusOK))
	if updated.Name != "Widget Renamed" || updated.SKU != nil || updated.Description != nil ||
		updated.ExpenseAccountID != nil || updated.DefaultTaxCodeID != nil ||
		updated.DefaultSecondaryTaxCodeID != nil || updated.DefaultPriceCents != 0 ||
		updated.ReorderPoint != nil || updated.IsActive {
		t.Fatalf("full update did not replace optional fields: %+v", updated)
	}

	tracked := readData[itemResource](t, a.request(http.MethodPut,
		fmt.Sprintf("%s/%d", itemsURL, created.ID), writer.Plaintext, "",
		encodeItemBody(t, map[string]any{
			"name":                       "Widget Tracked",
			"income_account_id":          f.income.GetInt64("public_id"),
			"track_inventory":            true,
			"inventory_asset_account_id": f.asset.GetInt64("public_id"),
			"cogs_account_id":            f.cogs.GetInt64("public_id"),
			"default_price_cents":        2500,
			"is_active":                  true,
		}), http.StatusOK))
	if !tracked.TrackInventory || !tracked.IsActive || tracked.DefaultPriceCents != 2500 {
		t.Fatalf("tracked update = %+v", tracked)
	}
	assertIntPtr(t, tracked.InventoryAssetAccountID, f.asset.GetInt64("public_id"), "inventory_asset_account_id")
	assertIntPtr(t, tracked.COGSAccountID, f.cogs.GetInt64("public_id"), "cogs_account_id")
	stored, err = itemRecord(a.app, a.company.Id, created.ID)
	if err != nil || stored.GetString("type") != "inventory" {
		t.Fatalf("native tracked type = %q err=%v", stored.GetString("type"), err)
	}

	// Omitting track_inventory on update turns tracking off and clears the two
	// inventory accounts, matching SaveItem's derived service type.
	untracked := readData[itemResource](t, a.request(http.MethodPatch,
		fmt.Sprintf("%s/%d", itemsURL, created.ID), writer.Plaintext, "",
		encodeItemBody(t, map[string]any{
			"name":              "Widget Service",
			"income_account_id": f.income.GetInt64("public_id"),
		}), http.StatusOK))
	if untracked.TrackInventory || untracked.InventoryAssetAccountID != nil || untracked.COGSAccountID != nil {
		t.Fatalf("untracked update = %+v", untracked)
	}
	stored, err = itemRecord(a.app, a.company.Id, created.ID)
	if err != nil || stored.GetString("type") != "service" || stored.GetString("inventory_asset_account") != "" {
		t.Fatalf("native service type = %q err=%v", stored.GetString("type"), err)
	}

	a.request(http.MethodDelete, fmt.Sprintf("%s/%d", itemsURL, created.ID), writer.Plaintext, "", "", http.StatusNoContent)
	a.request(http.MethodGet, fmt.Sprintf("%s/%d", itemsURL, created.ID), reader.Plaintext, "", "", http.StatusNotFound)
	deleted, err := a.app.FindRecordById(ledger.CollectionItems, stored.Id)
	if err != nil || deleted.GetDateTime("deleted_at").IsZero() {
		t.Fatalf("soft delete deleted_at = %v err=%v", deleted.GetDateTime("deleted_at"), err)
	}
	recreated := readData[itemResource](t, a.request(http.MethodPost, itemsURL, writer.Plaintext, "", encodeItemBody(t, map[string]any{
		"name":              "Replacement",
		"income_account_id": f.income.GetInt64("public_id"),
	}), http.StatusCreated))
	if recreated.ID == created.ID || recreated.ID <= created.ID {
		t.Fatalf("recreate public id = %d, previous %d", recreated.ID, created.ID)
	}

	var deletedAudit int
	if err := a.app.DB().NewQuery("SELECT COUNT(*) FROM " + audit.CollectionAuditRows +
		" WHERE company = {:company} AND action = {:action} AND resource_id = {:id}").
		Bind(dbx.Params{"company": a.company.Id, "action": auditActionItemDeleted, "id": stored.Id}).
		Row(&deletedAudit); err != nil || deletedAudit != 1 {
		t.Fatalf("item.deleted audit rows = %d err=%v", deletedAudit, err)
	}
	if report, err := audit.Verify(a.app, a.company.Id); err != nil || !report.OK {
		t.Fatalf("audit chain after item deletion: %+v err=%v", report, err)
	}
}

func TestItemListFiltersSortsSearchesAndPaginates(t *testing.T) {
	a := newAPITest(t)
	f := a.seedItemFixture()
	writer := a.issue(a.path, a.token, `["items:read", "items:write"]`)
	income := f.income.GetInt64("public_id")

	for _, item := range []struct {
		name   string
		sku    string
		price  int
		active bool
	}{
		{"Zulu", "SKU-B", 300, true},
		{"Alpha", "SKU-C", 100, true},
		{"Mike", "ZZZ-9", 200, false},
	} {
		readData[itemResource](t, a.request(http.MethodPost, itemsURL, writer.Plaintext, "", encodeItemBody(t, map[string]any{
			"name": item.name, "sku": item.sku, "income_account_id": income,
			"default_price_cents": item.price, "is_active": item.active,
		}), http.StatusCreated))
	}

	names := func(path string) []string {
		items, _, _ := decodeItemList(t, a.request(http.MethodGet, itemsURL+path, writer.Plaintext, "", "", http.StatusOK).Body.Bytes())
		out := make([]string, len(items))
		for i, item := range items {
			out[i] = item.Name
		}
		return out
	}
	equal := func(got []string, want ...string) bool {
		if len(got) != len(want) {
			return false
		}
		for i := range got {
			if got[i] != want[i] {
				return false
			}
		}
		return true
	}

	// Default sort is name asc. status is ignored because status_column is null.
	if got := names(""); !equal(got, "Alpha", "Mike", "Zulu") {
		t.Fatalf("default order = %v", got)
	}
	if got := names("?status=inactive"); !equal(got, "Alpha", "Mike", "Zulu") {
		t.Fatalf("status filter changed the list: %v", got)
	}
	if got := names("?sort=default_price_cents&direction=desc"); !equal(got, "Zulu", "Mike", "Alpha") {
		t.Fatalf("price desc order = %v", got)
	}
	if got := names("?sort=sku&direction=asc"); !equal(got, "Zulu", "Alpha", "Mike") {
		t.Fatalf("sku asc order = %v", got)
	}
	if got := names("?sort=id&direction=asc"); !equal(got, "Zulu", "Alpha", "Mike") {
		t.Fatalf("id asc order = %v", got)
	}
	if got := names("?sort=not_sortable&direction=desc"); !equal(got, "Alpha", "Mike", "Zulu") {
		t.Fatalf("unknown sort did not fall back: %v", got)
	}
	if got := names("?search=ZZZ-9"); !equal(got, "Mike") {
		t.Fatalf("sku search = %v", got)
	}
	if got := names("?search=alp"); !equal(got, "Alpha") {
		t.Fatalf("name search = %v", got)
	}

	items, links, meta := decodeItemList(t, a.request(http.MethodGet, itemsURL+"?per_page=1&page=2&sort=name&direction=asc",
		writer.Plaintext, "", "", http.StatusOK).Body.Bytes())
	if len(items) != 1 || items[0].Name != "Mike" || meta.Total != 3 || meta.PerPage != 1 ||
		meta.CurrentPage != 2 || meta.LastPage != 3 {
		t.Fatalf("pagination = items %v meta %+v", items, meta)
	}
	if links.Next == nil || !strings.Contains(*links.Next, "page=3") ||
		!strings.Contains(*links.Next, "sort=name") {
		t.Fatalf("next link = %v", links.Next)
	}

	// per_page is capped at 100 and page is clamped to 1.
	_, _, meta = decodeItemList(t, a.request(http.MethodGet, itemsURL+"?per_page=1000&page=0",
		writer.Plaintext, "", "", http.StatusOK).Body.Bytes())
	if meta.PerPage != 100 || meta.CurrentPage != 1 {
		t.Fatalf("capped pagination = %+v", meta)
	}
}

func TestItemValidationTenantScopesAndServerManagedFields(t *testing.T) {
	a := newAPITest(t)
	f := a.seedItemFixture()
	writer := a.issue(a.path, a.token, `["items:write"]`)
	other := a.createCompany("second")
	foreignIncome := a.journalAccount(other.Id, 951, "4000", "Foreign Sales", "income", "income", "credit", "")
	foreignPayable := a.journalAccount(other.Id, 952, "2200", "Foreign Tax Payable", "liability", "tax_payable", "credit", "")
	foreignAgency := a.journalTaxAgency(other.Id, 953, "Foreign State Revenue", foreignPayable.Id)
	foreignTax := a.journalTaxCode(other.Id, foreignAgency.Id, 954, "FOREIGN", "Foreign Tax", "5", true)
	inactive := a.save(ledger.CollectionAccounts, map[string]any{
		"company": a.company.Id, "public_id": 507, "code": "4099", "name": "Inactive Sales",
		"type": "income", "subtype": "income", "normal_balance": "credit", "is_active": false,
		"balance_cents": 0,
	})
	deleted := a.save(ledger.CollectionAccounts, map[string]any{
		"company": a.company.Id, "public_id": 508, "code": "4098", "name": "Deleted Sales",
		"type": "income", "subtype": "income", "normal_balance": "credit", "is_active": true,
		"balance_cents": 0,
	})
	deleted.Set("deleted_at", time.Now().UTC())
	if err := a.app.Save(deleted); err != nil {
		t.Fatal(err)
	}

	income := f.income.GetInt64("public_id")
	post := func(body string) map[string][]string {
		return readValidation(t, a.request(http.MethodPost, itemsURL, writer.Plaintext, "", body, http.StatusUnprocessableEntity))
	}

	cases := []struct {
		name  string
		body  string
		field string
		want  string
	}{
		{"missing name", `{"income_account_id":501}`, "name", "required"},
		{"null name", `{"name":null,"income_account_id":501}`, "name", "required"},
		{"blank name", `{"name":"   ","income_account_id":501}`, "name", "required"},
		{"numeric name", `{"name":123,"income_account_id":501}`, "name", "must be a string"},
		{"long name", `{"name":"` + strings.Repeat("x", 256) + `","income_account_id":501}`, "name", "255 characters"},
		{"long sku", `{"name":"Thing","sku":"` + strings.Repeat("s", 101) + `","income_account_id":501}`, "sku", "100 characters"},
		{"missing income", `{"name":"Thing"}`, "income_account_id", "required"},
		{"null income", `{"name":"Thing","income_account_id":null}`, "income_account_id", "required"},
		{"fractional income", `{"name":"Thing","income_account_id":1.5}`, "income_account_id", "must be an integer"},
		{"zero income", `{"name":"Thing","income_account_id":0}`, "income_account_id", "selected income account id is invalid"},
		{"foreign income", fmt.Sprintf(`{"name":"Thing","income_account_id":%d}`, foreignIncome.GetInt64("public_id")),
			"income_account_id", "selected income account id is invalid"},
		{"deleted income", fmt.Sprintf(`{"name":"Thing","income_account_id":%d}`, deleted.GetInt64("public_id")),
			"income_account_id", "selected income account id is invalid"},
		{"negative price", fmt.Sprintf(`{"name":"Thing","income_account_id":%d,"default_price_cents":-1}`, income),
			"default_price_cents", "at least 0"},
		{"price too high", fmt.Sprintf(`{"name":"Thing","income_account_id":%d,"default_price_cents":1000000000000}`, income),
			"default_price_cents", "not be greater than 999999999999"},
		{"fractional price", fmt.Sprintf(`{"name":"Thing","income_account_id":%d,"default_price_cents":1.5}`, income),
			"default_price_cents", "must be an integer"},
		{"negative reorder", fmt.Sprintf(`{"name":"Thing","income_account_id":%d,"reorder_point":-1}`, income),
			"reorder_point", "at least 0"},
		{"fraction syntax", fmt.Sprintf(`{"name":"Thing","income_account_id":%d,"reorder_point":"1/2"}`, income),
			"reorder_point", "must be a number"},
		{"text reorder", fmt.Sprintf(`{"name":"Thing","income_account_id":%d,"reorder_point":"abc"}`, income),
			"reorder_point", "must be a number"},
		{"negative opening", fmt.Sprintf(`{"name":"Thing","income_account_id":%d,"opening_qty":-1}`, income),
			"opening_qty", "at least 0"},
		{"fractional opening cost", fmt.Sprintf(`{"name":"Thing","income_account_id":%d,"opening_cost_cents":1.5}`, income),
			"opening_cost_cents", "must be an integer"},
		{"null active", fmt.Sprintf(`{"name":"Thing","income_account_id":%d,"is_active":null}`, income),
			"is_active", "must be true or false"},
		{"text tracking", fmt.Sprintf(`{"name":"Thing","income_account_id":%d,"track_inventory":"yes"}`, income),
			"track_inventory", "must be true or false"},
		{"tracking without asset", fmt.Sprintf(`{"name":"Thing","income_account_id":%d,"track_inventory":true}`, income),
			"inventory_asset_account_id", "required when track inventory is true"},
		{"foreign asset", fmt.Sprintf(`{"name":"Thing","income_account_id":%d,"track_inventory":true,"inventory_asset_account_id":%d,"cogs_account_id":%d}`, income, foreignIncome.GetInt64("public_id"), f.cogs.GetInt64("public_id")),
			"inventory_asset_account_id", "selected inventory asset account id is invalid"},
		{"foreign cogs", fmt.Sprintf(`{"name":"Thing","income_account_id":%d,"track_inventory":true,"inventory_asset_account_id":%d,"cogs_account_id":%d}`, income, f.asset.GetInt64("public_id"), foreignIncome.GetInt64("public_id")),
			"cogs_account_id", "selected cogs account id is invalid"},
		{"foreign tax", fmt.Sprintf(`{"name":"Thing","income_account_id":%d,"default_tax_code_id":%d}`, income, foreignTax.GetInt64("public_id")),
			"default_tax_code_id", "selected default tax code id is invalid"},
		{"zero secondary tax", fmt.Sprintf(`{"name":"Thing","income_account_id":%d,"default_secondary_tax_code_id":0}`, income),
			"default_secondary_tax_code_id", "selected default secondary tax code id is invalid"},
	}
	for _, tc := range cases {
		fields := post(tc.body)
		if len(fields[tc.field]) == 0 || !strings.Contains(strings.Join(fields[tc.field], " "), tc.want) {
			t.Fatalf("%s: errors = %+v, want %s containing %q", tc.name, fields, tc.field, tc.want)
		}
	}

	// The two required_if failures are reported together.
	requiredBoth := post(fmt.Sprintf(`{"name":"Thing","income_account_id":%d,"track_inventory":true}`, income))
	if len(requiredBoth["inventory_asset_account_id"]) == 0 || len(requiredBoth["cogs_account_id"]) == 0 {
		t.Fatalf("missing both inventory accounts = %+v", requiredBoth)
	}

	// Inactive accounts are valid in Laravel's exists rule; only the tenant and
	// presence matter. The API accepts them while the staff save path keeps its
	// active-account check.
	inactiveItem := readData[itemResource](t, a.request(http.MethodPost, itemsURL, writer.Plaintext, "", encodeItemBody(t, map[string]any{
		"name": "Inactive Revenue Item", "income_account_id": inactive.GetInt64("public_id"),
	}), http.StatusCreated))
	assertIntPtr(t, inactiveItem.IncomeAccountID, inactive.GetInt64("public_id"), "inactive income_account_id")

	// qty_on_hand, unit_cost_cents, avg_cost_cents, type, and item_category_id are
	// not in the v1 request. They must never be taken from the body.
	managed := readData[itemResource](t, a.request(http.MethodPost, itemsURL, writer.Plaintext, "", encodeItemBody(t, map[string]any{
		"name": "Managed Fields", "income_account_id": income, "qty_on_hand": "99", "reorder_point": 1.23456,
		"avg_cost_cents": 1234, "unit_cost_cents": 5678, "type": "inventory", "item_category_id": 42,
	}), http.StatusCreated))
	if managed.ReorderPoint == nil || *managed.ReorderPoint != "1.2346" {
		t.Fatalf("reorder point was not rounded: %+v", managed)
	}
	if managed.QtyOnHand != "0.0000" || managed.UnitCostCents != 0 || managed.TrackInventory {
		t.Fatalf("server-managed fields leaked into the item: %+v", managed)
	}
	stored, err := itemRecord(a.app, a.company.Id, managed.ID)
	if err != nil || stored.GetString("type") != "service" || stored.GetString("item_category") != "" {
		t.Fatalf("native managed fields type=%q category=%q err=%v", stored.GetString("type"), stored.GetString("item_category"), err)
	}

	// SaveItem validates but then discards both inventory accounts when the
	// item is not tracked.
	discarded := readData[itemResource](t, a.request(http.MethodPost, itemsURL, writer.Plaintext, "", encodeItemBody(t, map[string]any{
		"name": "Untracked Accounts", "income_account_id": income,
		"inventory_asset_account_id": f.asset.GetInt64("public_id"),
		"cogs_account_id":            f.cogs.GetInt64("public_id"),
	}), http.StatusCreated))
	assertNilIntPtr(t, discarded.InventoryAssetAccountID, "untracked inventory_asset_account_id")
	assertNilIntPtr(t, discarded.COGSAccountID, "untracked cogs_account_id")

	// No rejected request persisted an item.
	_, _, meta := decodeItemList(t, a.request(http.MethodGet, itemsURL, writer.Plaintext, "", "", http.StatusOK).Body.Bytes())
	if meta.Total != 3 {
		t.Fatalf("validation created items: total = %d", meta.Total)
	}
}

func TestItemDefaultTaxRoundTripAndTaxCodeDelete(t *testing.T) {
	a := newAPITest(t)
	f := a.seedItemFixture()
	writer := a.issue(a.path, a.token, `["items:write"]`)
	taxWriter := a.issue(a.path, a.token, `["tax-codes:write"]`)

	created := readData[itemResource](t, a.request(http.MethodPost, itemsURL, writer.Plaintext, "", encodeItemBody(t, map[string]any{
		"name": "Taxed", "income_account_id": f.income.GetInt64("public_id"),
		"default_tax_code_id": f.gst.GetInt64("public_id"), "default_secondary_tax_code_id": f.pst.GetInt64("public_id"),
	}), http.StatusCreated))
	assertIntPtr(t, created.DefaultTaxCodeID, f.gst.GetInt64("public_id"), "default_tax_code_id")
	assertIntPtr(t, created.DefaultSecondaryTaxCodeID, f.pst.GetInt64("public_id"), "default_secondary_tax_code_id")
	stored, err := itemRecord(a.app, a.company.Id, created.ID)
	if err != nil || stored.GetString("default_tax_code") != f.gst.Id ||
		stored.GetString("default_secondary_tax_code") != f.pst.Id {
		t.Fatalf("native tax relations = %q/%q err=%v", stored.GetString("default_tax_code"),
			stored.GetString("default_secondary_tax_code"), err)
	}

	// An omitted tax key clears the relation; an explicit null does the same.
	cleared := readData[itemResource](t, a.request(http.MethodPatch, fmt.Sprintf("%s/%d", itemsURL, created.ID),
		writer.Plaintext, "", encodeItemBody(t, map[string]any{
			"name": "Taxed", "income_account_id": f.income.GetInt64("public_id"),
		}), http.StatusOK))
	assertNilIntPtr(t, cleared.DefaultTaxCodeID, "default_tax_code_id after omission")
	assertNilIntPtr(t, cleared.DefaultSecondaryTaxCodeID, "default_secondary_tax_code_id after omission")

	// A single default round-trips through PATCH, and deleting that tax code
	// clears the optional pointer without touching the item.
	readData[itemResource](t, a.request(http.MethodPatch, fmt.Sprintf("%s/%d", itemsURL, created.ID),
		writer.Plaintext, "", encodeItemBody(t, map[string]any{
			"name": "Taxed", "income_account_id": f.income.GetInt64("public_id"),
			"default_tax_code_id": f.pst.GetInt64("public_id"),
		}), http.StatusOK))
	a.request(http.MethodDelete, fmt.Sprintf("%s/%d", "/api/v1/tax-codes", f.pst.GetInt64("public_id")),
		taxWriter.Plaintext, "", "", http.StatusNoContent)
	afterDelete := readData[itemResource](t, a.request(http.MethodGet,
		fmt.Sprintf("%s/%d", itemsURL, created.ID), writer.Plaintext, "", "", http.StatusOK))
	assertNilIntPtr(t, afterDelete.DefaultTaxCodeID, "default_tax_code_id after tax delete")
	if afterDelete.Name != "Taxed" || afterDelete.IncomeAccountID == nil {
		t.Fatalf("tax delete changed the item: %+v", afterDelete)
	}
}

func TestItemOpeningBalancePostsStockAndJournal(t *testing.T) {
	a := newAPITest(t)
	f := a.seedItemFixture()
	writer := a.issue(a.path, a.token, `["items:write"]`)
	income := f.income.GetInt64("public_id")

	created := readData[itemResource](t, a.request(http.MethodPost, itemsURL, writer.Plaintext, "", encodeItemBody(t, map[string]any{
		"name": "Stocked", "income_account_id": income,
		"track_inventory": true, "inventory_asset_account_id": f.asset.GetInt64("public_id"),
		"cogs_account_id": f.cogs.GetInt64("public_id"),
		"opening_qty":     "10.5", "opening_cost_cents": 400,
	}), http.StatusCreated))
	if created.QtyOnHand != "10.5000" || created.UnitCostCents != 400 || !created.TrackInventory {
		t.Fatalf("opening projection = %+v", created)
	}
	stored, err := itemRecord(a.app, a.company.Id, created.ID)
	if err != nil || stored.GetString("qty_on_hand") != "10.5" || stored.GetInt64("avg_cost_cents") != 400 {
		t.Fatalf("native opening cache qty=%q avg=%d err=%v",
			stored.GetString("qty_on_hand"), stored.GetInt64("avg_cost_cents"), err)
	}

	var adjustment struct {
		ID          string `db:"id"`
		PublicID    int64  `db:"public_id"`
		Status      string `db:"status"`
		Reason      string `db:"reason"`
		Notes       string `db:"notes"`
		JournalName string `db:"journal_entry"`
	}
	if err := a.app.DB().NewQuery(`SELECT id, public_id, status, reason, notes, journal_entry
		FROM stock_adjustments WHERE company = {:company} AND reason = 'opening_balance'`).
		Bind(dbx.Params{"company": a.company.Id}).One(&adjustment); err != nil {
		t.Fatal(err)
	}
	if adjustment.Status != "posted" || adjustment.Reason != "opening_balance" ||
		!strings.Contains(adjustment.Notes, "Opening balance for Stocked") || adjustment.JournalName == "" {
		t.Fatalf("opening adjustment = %+v", adjustment)
	}
	var line struct {
		Qty      string `db:"qty_change"`
		UnitCost int64  `db:"unit_cost_cents"`
		Value    int64  `db:"value_cents"`
	}
	if err := a.app.DB().NewQuery(`SELECT qty_change, unit_cost_cents, value_cents FROM stock_adjustment_lines
		WHERE company = {:company} AND stock_adjustment = {:adjustment}`).
		Bind(dbx.Params{"company": a.company.Id, "adjustment": adjustment.ID}).One(&line); err != nil {
		t.Fatal(err)
	}
	if line.Qty != "10.5" || line.UnitCost != 400 || line.Value != 4200 {
		t.Fatalf("opening line = %+v", line)
	}
	var movement struct {
		Type     string `db:"movement_type"`
		Qty      string `db:"qty_change"`
		UnitCost int64  `db:"unit_cost_cents"`
		Value    int64  `db:"value_cents"`
	}
	if err := a.app.DB().NewQuery(`SELECT movement_type, qty_change, unit_cost_cents, value_cents
		FROM stock_movements WHERE company = {:company} AND item = {:item}`).
		Bind(dbx.Params{"company": a.company.Id, "item": stored.Id}).One(&movement); err != nil {
		t.Fatal(err)
	}
	if movement.Type != "in" || movement.Qty != "10.5" || movement.UnitCost != 400 || movement.Value != 4200 {
		t.Fatalf("opening movement = %+v", movement)
	}
	var totals struct {
		Debits  int64 `db:"debits"`
		Credits int64 `db:"credits"`
	}
	if err := a.app.DB().NewQuery(`SELECT COALESCE(SUM(debit_cents), 0) AS debits, COALESCE(SUM(credit_cents), 0) AS credits
		FROM journal_lines WHERE journal_entry = {:entry}`).
		Bind(dbx.Params{"entry": adjustment.JournalName}).One(&totals); err != nil {
		t.Fatal(err)
	}
	if totals.Debits != 4200 || totals.Credits != 4200 {
		t.Fatalf("opening journal = %+v", totals)
	}

	// Opening qty is honored only on the first transition to tracking. A later
	// update with another opening quantity leaves the cache and ledger alone.
	readData[itemResource](t, a.request(http.MethodPatch, fmt.Sprintf("%s/%d", itemsURL, created.ID),
		writer.Plaintext, "", encodeItemBody(t, map[string]any{
			"name": "Stocked", "income_account_id": income, "track_inventory": true,
			"inventory_asset_account_id": f.asset.GetInt64("public_id"),
			"cogs_account_id":            f.cogs.GetInt64("public_id"),
			"opening_qty":                "99", "opening_cost_cents": 100,
		}), http.StatusOK))
	stored, err = itemRecord(a.app, a.company.Id, created.ID)
	if err != nil || stored.GetString("qty_on_hand") != "10.5" || stored.GetInt64("avg_cost_cents") != 400 {
		t.Fatalf("repeat opening changed the cache qty=%q avg=%d err=%v",
			stored.GetString("qty_on_hand"), stored.GetInt64("avg_cost_cents"), err)
	}
	var adjustments int
	if err := a.app.DB().NewQuery("SELECT COUNT(*) FROM stock_adjustments WHERE company = {:company}").
		Bind(dbx.Params{"company": a.company.Id}).Row(&adjustments); err != nil || adjustments != 1 {
		t.Fatalf("repeat opening created %d adjustments err=%v", adjustments, err)
	}

	// An untracked item ignores opening qty entirely.
	untracked := readData[itemResource](t, a.request(http.MethodPost, itemsURL, writer.Plaintext, "", encodeItemBody(t, map[string]any{
		"name": "Not Stocked", "income_account_id": income, "opening_qty": "5", "opening_cost_cents": 100,
	}), http.StatusCreated))
	if untracked.QtyOnHand != "0.0000" || untracked.UnitCostCents != 0 {
		t.Fatalf("untracked opening = %+v", untracked)
	}
	if err := a.app.DB().NewQuery("SELECT COUNT(*) FROM stock_adjustments WHERE company = {:company}").
		Bind(dbx.Params{"company": a.company.Id}).Row(&adjustments); err != nil || adjustments != 1 {
		t.Fatalf("untracked opening created adjustments: %d err=%v", adjustments, err)
	}

	// Enabling tracking on an existing untracked item honors opening qty once.
	enabled := readData[itemResource](t, a.request(http.MethodPatch, fmt.Sprintf("%s/%d", itemsURL, untracked.ID),
		writer.Plaintext, "", encodeItemBody(t, map[string]any{
			"name": "Not Stocked", "income_account_id": income, "track_inventory": true,
			"inventory_asset_account_id": f.asset.GetInt64("public_id"),
			"cogs_account_id":            f.cogs.GetInt64("public_id"),
			"opening_qty":                "2", "opening_cost_cents": 100,
		}), http.StatusOK))
	if enabled.QtyOnHand != "2.0000" || enabled.UnitCostCents != 100 {
		t.Fatalf("enabling tracking opening = %+v", enabled)
	}
	if err := a.app.DB().NewQuery("SELECT COUNT(*) FROM stock_adjustments WHERE company = {:company}").
		Bind(dbx.Params{"company": a.company.Id}).Row(&adjustments); err != nil || adjustments != 2 {
		t.Fatalf("enabling tracking adjustments = %d err=%v", adjustments, err)
	}
}

func TestItemOpeningBalanceFailsAtomicallyWithoutEquity(t *testing.T) {
	a := newAPITest(t)
	f := a.seedItemFixture()
	writer := a.issue(a.path, a.token, `["items:write"]`)
	if err := a.app.Delete(f.equity); err != nil {
		t.Fatal(err)
	}
	res := a.request(http.MethodPost, itemsURL, writer.Plaintext, "", encodeItemBody(t, map[string]any{
		"name": "No Equity", "income_account_id": f.income.GetInt64("public_id"),
		"track_inventory": true, "inventory_asset_account_id": f.asset.GetInt64("public_id"),
		"cogs_account_id": f.cogs.GetInt64("public_id"),
		"opening_qty":     "1", "opening_cost_cents": 100,
	}), http.StatusUnprocessableEntity)
	if !strings.Contains(res.Body.String(), "could not be posted") {
		t.Fatalf("missing equity error = %s", res.Body.String())
	}
	var items int
	if err := a.app.DB().NewQuery("SELECT COUNT(*) FROM items WHERE company = {:company}").
		Bind(dbx.Params{"company": a.company.Id}).Row(&items); err != nil || items != 0 {
		t.Fatalf("failed opening left %d items err=%v", items, err)
	}
	var adjustments int
	if err := a.app.DB().NewQuery("SELECT COUNT(*) FROM stock_adjustments WHERE company = {:company}").
		Bind(dbx.Params{"company": a.company.Id}).Row(&adjustments); err != nil || adjustments != 0 {
		t.Fatalf("failed opening left %d adjustments err=%v", adjustments, err)
	}
}

func TestItemScopesTenantIsolationAndDisabledSection(t *testing.T) {
	a := newAPITest(t)
	f := a.seedItemFixture()
	reader := a.issue(a.path, a.token, `["items:read"]`)
	writer := a.issue(a.path, a.token, `["items:write"]`)
	accounting := a.issue(a.path, a.token, `["accounting:write"]`)
	income := f.income.GetInt64("public_id")

	created := readData[itemResource](t, a.request(http.MethodPost, itemsURL, writer.Plaintext, "", encodeItemBody(t, map[string]any{
		"name": "Scoped", "income_account_id": income,
	}), http.StatusCreated))
	a.request(http.MethodGet, itemsURL, reader.Plaintext, "", "", http.StatusOK)
	a.request(http.MethodGet, fmt.Sprintf("%s/%d", itemsURL, created.ID), writer.Plaintext, "", "", http.StatusOK)
	a.request(http.MethodPost, itemsURL, reader.Plaintext, "", encodeItemBody(t, map[string]any{
		"name": "Forbidden", "income_account_id": income,
	}), http.StatusForbidden)
	a.request(http.MethodGet, itemsURL, accounting.Plaintext, "", "", http.StatusForbidden)

	other := a.createCompany("second")
	_, otherToken := a.createMember(other.Id, "other-owner", auth.RoleOwner, access.New())
	foreign := a.issue("/api/lineledger/companies/second/api-keys", otherToken, `["items:write"]`)
	a.request(http.MethodGet, fmt.Sprintf("%s/%d", itemsURL, created.ID), foreign.Plaintext, "", "", http.StatusNotFound)
	a.request(http.MethodDelete, fmt.Sprintf("%s/%d", itemsURL, created.ID), foreign.Plaintext, "", "", http.StatusNotFound)
	a.request(http.MethodGet, itemsURL+"/not-a-number", reader.Plaintext, "", "", http.StatusNotFound)
	a.request(http.MethodGet, fmt.Sprintf("%s/%d", itemsURL, created.ID), reader.Plaintext, "", "", http.StatusOK)

	// The section kill switch applies to the items resource.
	section, err := a.app.FindFirstRecordByFilter(auth.CollectionSiteSettings, "key = 'disabled_sections'")
	if err != nil {
		section = a.save(auth.CollectionSiteSettings, map[string]any{
			"key": access.SiteSettingDisabledSections,
		})
	}
	section.Set("enabled", true)
	section.Set("value", []string{string(auth.SectionInventory)})
	if err := a.app.Save(section); err != nil {
		t.Fatal(err)
	}
	a.request(http.MethodGet, itemsURL, reader.Plaintext, "", "", http.StatusNotFound)
	// Staff edit items under Lists. A key keeps the Inventory rule: switching
	// Lists off does not stop it.
	section.Set("value", []string{string(auth.SectionLists)})
	if err := a.app.Save(section); err != nil {
		t.Fatal(err)
	}
	a.request(http.MethodPost, itemsURL, writer.Plaintext, "", encodeItemBody(t, map[string]any{
		"name": "Lists off", "income_account_id": income,
	}), http.StatusCreated)
}

func TestItemDefaultTaxMigrationShape(t *testing.T) {
	a := newAPITest(t)
	items, err := a.app.FindCollectionByNameOrId(ledger.CollectionItems)
	if err != nil {
		t.Fatal(err)
	}
	taxCodes, err := a.app.FindCollectionByNameOrId(ledger.CollectionTaxCodes)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"default_tax_code", "default_secondary_tax_code"} {
		field, ok := items.Fields.GetByName(name).(*core.RelationField)
		if !ok || field.CollectionId != taxCodes.Id || field.Required || field.CascadeDelete ||
			field.MaxSelect != 1 {
			t.Fatalf("items.%s = %#v", name, items.Fields.GetByName(name))
		}
	}
	for _, index := range []string{
		"idx_items_company_default_tax_code",
		"idx_items_company_default_secondary_tax_code",
	} {
		found := false
		for _, raw := range items.Indexes {
			if strings.Contains(raw, index) {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("missing index %s in %v", index, items.Indexes)
		}
	}
}
