package apiv1

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/ledger"
	_ "github.com/compdani/lineledger/migrations"
)

const assetCategoriesURL = "/api/v1/asset-categories"

func (a *apiTest) categoryAccount(companyID string, publicID int64, code, name, accountType, subtype string) *core.Record {
	a.t.Helper()
	return a.save("accounts", map[string]any{
		"company": companyID, "public_id": publicID, "code": code, "name": name,
		"type": accountType, "subtype": subtype, "normal_balance": "debit", "is_active": true,
	})
}

func readValidation(t *testing.T, res *httptest.ResponseRecorder) map[string][]string {
	t.Helper()
	var body struct {
		Message string              `json:"message"`
		Errors  map[string][]string `json:"errors"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Message == "" || len(body.Errors) == 0 {
		t.Fatalf("unexpected validation response: %s", res.Body.String())
	}
	return body.Errors
}

func TestAssetCategoriesCRUDMatchesV1Shape(t *testing.T) {
	a := newAPITest(t)
	writer := a.issue(a.path, a.token, `["asset-categories:write"]`)
	reader := a.issue(a.path, a.token, `["accounting:read"]`)

	a.categoryAccount(a.company.Id, 1001, "1800", "Equipment", "asset", "fixed_asset")
	a.categoryAccount(a.company.Id, 1002, "1810", "Accumulated Depreciation", "asset", "fixed_asset")
	a.categoryAccount(a.company.Id, 5001, "5300", "Depreciation Expense", "expense", "expense")

	body := fmt.Sprintf(`{"name":" Equipment ","description":null,"default_asset_account_id":%d,"default_accumulated_depreciation_account_id":"1002","default_depreciation_expense_account_id":5001,"default_useful_life_months":"60","is_active":true}`, int64(1001))
	res := a.request(http.MethodPost, assetCategoriesURL, writer.Plaintext, "", body, 201)
	category := readData[assetCategoryResource](t, res)

	if category.ID != 1 || category.Name != "Equipment" || category.Description != nil || !category.IsActive {
		t.Fatalf("unexpected legacy shape: %+v", category)
	}
	if category.DefaultAssetAccountID == nil || *category.DefaultAssetAccountID != 1001 ||
		category.DefaultAccumulatedDepreciationAccountID == nil || *category.DefaultAccumulatedDepreciationAccountID != 1002 ||
		category.DefaultDepreciationExpenseAccountID == nil || *category.DefaultDepreciationExpenseAccountID != 5001 ||
		category.DefaultUsefulLifeMonths == nil || *category.DefaultUsefulLifeMonths != 60 {
		t.Fatalf("account ids or useful life were not resolved: %+v", category)
	}
	if category.CreatedAt == nil {
		t.Fatal("created_at is missing")
	}
	if _, err := time.Parse(time.RFC3339, *category.CreatedAt); err != nil {
		t.Fatalf("created_at is not ISO-8601: %v", err)
	}

	var raw map[string]any
	if err := json.Unmarshal(res.Body.Bytes(), &raw); err != nil {
		t.Fatal(err)
	}
	data := raw["data"].(map[string]any)
	for _, key := range []string{
		"id", "name", "description", "default_asset_account_id",
		"default_accumulated_depreciation_account_id", "default_depreciation_expense_account_id",
		"default_useful_life_months", "is_active", "created_at",
	} {
		if _, ok := data[key]; !ok {
			t.Fatalf("legacy response key %q is missing", key)
		}
	}
	if _, ok := data["cca_class"]; ok {
		t.Fatal("response claims cca_class support that the v1 resource does not expose")
	}

	shown := readData[assetCategoryResource](t, a.request(http.MethodGet,
		fmt.Sprintf("%s/%d", assetCategoriesURL, category.ID), reader.Plaintext, "", "", 200))
	if shown.ID != category.ID || shown.Name != category.Name {
		t.Fatalf("unexpected show: %+v", shown)
	}

	listRes := a.request(http.MethodGet, assetCategoriesURL+"?search=Equip&per_page=10&sort=name&direction=asc",
		reader.Plaintext, "", "", 200)
	var list struct {
		Data  []assetCategoryResource `json:"data"`
		Links pageLinks               `json:"links"`
		Meta  pageMeta                `json:"meta"`
	}
	if err := json.Unmarshal(listRes.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Data) != 1 || list.Data[0].ID != category.ID || list.Meta.Total != 1 ||
		list.Meta.CurrentPage != 1 || list.Meta.LastPage != 1 || list.Links.First == nil || list.Links.Last == nil {
		t.Fatalf("unexpected list: %+v", list)
	}

	categoryPath := fmt.Sprintf("%s/%d", assetCategoriesURL, category.ID)
	updated := readData[assetCategoryResource](t, a.request(http.MethodPatch, categoryPath, writer.Plaintext, "",
		`{"name":"Hand tools","default_asset_account_id":null,"default_accumulated_depreciation_account_id":null,"default_depreciation_expense_account_id":null,"default_useful_life_months":null,"is_active":true}`, 200))
	if updated.Name != "Hand tools" || updated.DefaultAssetAccountID != nil ||
		updated.DefaultAccumulatedDepreciationAccountID != nil ||
		updated.DefaultDepreciationExpenseAccountID != nil || updated.DefaultUsefulLifeMonths != nil ||
		!updated.IsActive {
		t.Fatalf("unexpected update: %+v", updated)
	}

	a.request(http.MethodPost, assetCategoriesURL, writer.Plaintext, "", `{"name":"Hand tools"}`, 422)
	described := readData[assetCategoryResource](t, a.request(http.MethodPost, assetCategoriesURL, writer.Plaintext, "",
		`{"name":"Described","description":" warehouse text "}`, 201))
	if described.Description == nil || *described.Description != "warehouse text" || !described.IsActive {
		t.Fatalf("description was not stored: %+v", described)
	}
	inactive := readData[assetCategoryResource](t, a.request(http.MethodPatch, categoryPath, writer.Plaintext, "",
		`{"name":"Hand tools","description":"kept","is_active":false}`, 200))
	if inactive.IsActive || inactive.Description == nil || *inactive.Description != "kept" {
		t.Fatalf("is_active false was not stored: %+v", inactive)
	}
	preserved := readData[assetCategoryResource](t, a.request(http.MethodPatch, categoryPath, writer.Plaintext, "",
		`{"name":"Hand tools"}`, 200))
	if preserved.IsActive || preserved.Description != nil {
		t.Fatalf("omitted is_active must stay false and omitted description must clear: %+v", preserved)
	}
	a.request(http.MethodPatch, categoryPath, writer.Plaintext, "", `{"name":"Hand tools","is_active":"nope"}`, 422)
	a.request(http.MethodPatch, categoryPath, writer.Plaintext, "", `{"name":"Hand tools","is_active":null}`, 422)
	a.request(http.MethodPost, assetCategoriesURL, writer.Plaintext, "", `{"name":"Bad description","description":1}`, 422)
	a.request(http.MethodPost, assetCategoriesURL, writer.Plaintext, "",
		fmt.Sprintf(`{"name":"Wrong asset","default_asset_account_id":%d}`, int64(5001)), 422)
	a.request(http.MethodPost, assetCategoriesURL, writer.Plaintext, "",
		fmt.Sprintf(`{"name":"Wrong expense","default_depreciation_expense_account_id":%d}`, int64(1001)), 422)

	assetPath := fmt.Sprintf("%s/%d", assetCategoriesURL, category.ID)
	a.request(http.MethodDelete, assetPath, writer.Plaintext, "", "", 204)
	a.request(http.MethodGet, assetPath, reader.Plaintext, "", "", 404)
	var deletedAt string
	if err := a.app.DB().NewQuery("SELECT deleted_at FROM " + ledger.CollectionAssetCategories + " WHERE company = {:company} AND public_id = {:id}").
		Bind(dbx.Params{"company": a.company.Id, "id": category.ID}).Row(&deletedAt); err != nil {
		t.Fatal(err)
	}
	if deletedAt == "" {
		t.Fatal("delete removed the row or left deleted_at empty")
	}
	recreated := readData[assetCategoryResource](t, a.request(http.MethodPost, assetCategoriesURL, writer.Plaintext, "",
		`{"name":"Hand tools"}`, 201))
	if recreated.ID == category.ID {
		t.Fatal("soft delete reused the public-id sequence")
	}
	if recreated.DefaultAssetAccountID != nil || recreated.DefaultAccumulatedDepreciationAccountID != nil ||
		recreated.DefaultDepreciationExpenseAccountID != nil || recreated.DefaultUsefulLifeMonths != nil ||
		!recreated.IsActive || recreated.Description != nil {
		t.Fatalf("minimal create did not use nullable defaults: %+v", recreated)
	}

	assertAudit(t, a.app, a.company.Id, auditActionAssetCategoryCreated, writer.ID, string(access.ActorAPIKey), writer.Plaintext, digest(writer.Plaintext))
	assertAudit(t, a.app, a.company.Id, auditActionAssetCategoryUpdated, writer.ID, string(access.ActorAPIKey), writer.Plaintext, digest(writer.Plaintext))
	assertAudit(t, a.app, a.company.Id, auditActionAssetCategoryDeleted, writer.ID, string(access.ActorAPIKey), writer.Plaintext, digest(writer.Plaintext))
}

func TestAssetCategoriesListIsTenantScopedLiveAndPaginated(t *testing.T) {
	a := newAPITest(t)
	writer := a.issue(a.path, a.token, `["asset-categories:write"]`)
	reader := a.issue(a.path, a.token, `["asset-categories:read"]`)

	for _, name := range []string{"Zebra", "Alpha", "Mango"} {
		a.request(http.MethodPost, assetCategoriesURL, writer.Plaintext, "", fmt.Sprintf(`{"name":%q}`, name), 201)
	}

	pageOne := a.request(http.MethodGet, assetCategoriesURL+"?per_page=2", reader.Plaintext, "", "", 200)
	var page struct {
		Data  []assetCategoryResource `json:"data"`
		Links pageLinks               `json:"links"`
		Meta  pageMeta                `json:"meta"`
	}
	if err := json.Unmarshal(pageOne.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	if page.Meta.Total != 3 || page.Meta.LastPage != 2 || len(page.Data) != 2 ||
		page.Data[0].Name != "Alpha" || page.Data[1].Name != "Mango" ||
		page.Links.Next == nil || page.Links.Prev != nil {
		t.Fatalf("unexpected first page: %+v", page)
	}

	second := a.request(http.MethodGet, assetCategoriesURL+"?per_page=2&page=2", reader.Plaintext, "", "", 200)
	if err := json.Unmarshal(second.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	if len(page.Data) != 1 || page.Data[0].Name != "Zebra" || page.Meta.CurrentPage != 2 ||
		page.Links.Prev == nil || page.Links.Next != nil {
		t.Fatalf("unexpected second page: %+v", page)
	}

	search := a.request(http.MethodGet, assetCategoriesURL+"?search=ang", reader.Plaintext, "", "", 200)
	if err := json.Unmarshal(search.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	if page.Meta.Total != 1 || len(page.Data) != 1 || page.Data[0].Name != "Mango" {
		t.Fatalf("unexpected search result: %+v", page)
	}

	other := a.createCompany("second")
	_, otherToken := a.createMember(other.Id, "second-admin", auth.RoleAdmin, access.New())
	otherKey := a.issue("/api/lineledger/companies/second/api-keys", otherToken, `["asset-categories:write"]`)
	otherCategory := readData[assetCategoryResource](t, a.request(http.MethodPost, assetCategoriesURL,
		otherKey.Plaintext, "", `{"name":"Other"}`, 201))
	a.categoryAccount(other.Id, 9001, "1800", "Foreign Equipment", "asset", "fixed_asset")

	foreignList := a.request(http.MethodGet, assetCategoriesURL, otherKey.Plaintext, "", "", 200)
	if err := json.Unmarshal(foreignList.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	if page.Meta.Total != 1 || len(page.Data) != 1 || page.Data[0].Name != "Other" {
		t.Fatalf("tenant list leaked or missed rows: %+v", page)
	}
	a.request(http.MethodGet, fmt.Sprintf("%s/%d", assetCategoriesURL, otherCategory.ID), reader.Plaintext, "", "", 404)
	a.request(http.MethodPost, assetCategoriesURL, writer.Plaintext, "",
		`{"name":"Cross tenant","default_asset_account_id":9001}`, 422)

	assetScope := a.issue(a.path, a.token, `["assets:read"]`)
	a.request(http.MethodGet, assetCategoriesURL, assetScope.Plaintext, "", "", 403)
	a.request(http.MethodGet, assetCategoriesURL, "", "", "", 401)

	revoked := a.issue(a.path, a.token, `["asset-categories:read"]`)
	a.request(http.MethodDelete, a.path+"/"+revoked.ID, a.token, "", "", 204)
	a.request(http.MethodGet, assetCategoriesURL, revoked.Plaintext, "", "", 401)
}

func TestAssetCategoryDeleteKeepsReferencedAssets(t *testing.T) {
	a := newAPITest(t)
	writer := a.issue(a.path, a.token, `["asset-categories:write"]`)
	account := a.categoryAccount(a.company.Id, 1001, "1800", "Equipment", "asset", "fixed_asset")
	category := readData[assetCategoryResource](t, a.request(http.MethodPost, assetCategoriesURL, writer.Plaintext, "",
		`{"name":"Fleet"}`, 201))
	categoryRecord, err := a.app.FindFirstRecordByFilter(ledger.CollectionAssetCategories,
		"company = {:company} && public_id = {:id}",
		dbx.Params{"company": a.company.Id, "id": category.ID})
	if err != nil {
		t.Fatal(err)
	}

	asset := a.save("assets", map[string]any{
		"company": a.company.Id, "public_id": 7001, "asset_category": categoryRecord.Id,
		"asset_no": "FA-0001", "name": "Truck", "asset_account": account.Id,
		"acquired_date": "2026-01-15", "in_service_date": "2026-01-15",
		"cost_cents": 100000, "salvage_value_cents": 0, "useful_life_months": 60,
		"accumulated_depreciation_cents": 0, "status": "active",
	})

	categoryPath := fmt.Sprintf("%s/%d", assetCategoriesURL, category.ID)
	a.request(http.MethodDelete, categoryPath, writer.Plaintext, "", "", 204)
	a.request(http.MethodGet, categoryPath, writer.Plaintext, "", "", 404)

	reloaded, err := a.app.FindRecordById(ledger.CollectionAssets, asset.Id)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.GetString("asset_category") != categoryRecord.Id {
		t.Fatalf("soft delete dropped the fixed-asset relation: %q", reloaded.GetString("asset_category"))
	}
	hidden := a.request(http.MethodGet, assetCategoriesURL+"?search=Fleet", writer.Plaintext, "", "", 200)
	var list struct {
		Meta pageMeta `json:"meta"`
	}
	if err := json.Unmarshal(hidden.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if list.Meta.Total != 0 {
		t.Fatalf("soft-deleted category remained searchable: %+v", list.Meta)
	}
}

func TestAssetCategorySearchUsesLegacyLikeSemantics(t *testing.T) {
	a := newAPITest(t)
	writer := a.issue(a.path, a.token, `["asset-categories:write"]`)
	for _, name := range []string{"A_B", "AXB", "Other"} {
		a.request(http.MethodPost, assetCategoriesURL, writer.Plaintext, "", fmt.Sprintf(`{"name":%q}`, name), 201)
	}

	res := a.request(http.MethodGet, assetCategoriesURL+"?search=A_B", writer.Plaintext, "", "", 200)
	var list struct {
		Data []assetCategoryResource `json:"data"`
		Meta pageMeta                `json:"meta"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if list.Meta.Total != 2 || len(list.Data) != 2 {
		t.Fatalf("count and page disagree on LIKE wildcards: %+v", list)
	}

	described := readData[assetCategoryResource](t, a.request(http.MethodPost, assetCategoriesURL, writer.Plaintext, "",
		`{"name":"Vehicles","description":"fleet trucks"}`, 201))
	res = a.request(http.MethodGet, assetCategoriesURL+"?search=truck", writer.Plaintext, "", "", 200)
	if err := json.Unmarshal(res.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if list.Meta.Total != 1 || len(list.Data) != 1 || list.Data[0].ID != described.ID {
		t.Fatalf("search did not match description: %+v", list)
	}
}

func TestAssetCategorySortDirectionMatchesLegacyListFilters(t *testing.T) {
	a := newAPITest(t)
	writer := a.issue(a.path, a.token, `["asset-categories:write"]`)
	for _, name := range []string{"Beta", "Alpha", "Gamma"} {
		a.request(http.MethodPost, assetCategoriesURL, writer.Plaintext, "", fmt.Sprintf(`{"name":%q}`, name), 201)
	}

	res := a.request(http.MethodGet, assetCategoriesURL+"?sort=name", writer.Plaintext, "", "", 200)
	var list struct {
		Data []assetCategoryResource `json:"data"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Data) != 3 || list.Data[0].Name != "Gamma" || list.Data[1].Name != "Beta" || list.Data[2].Name != "Alpha" {
		t.Fatalf("explicit sort without direction must descend: %+v", list.Data)
	}

	res = a.request(http.MethodGet, assetCategoriesURL+"?sort=name&direction=asc", writer.Plaintext, "", "", 200)
	if err := json.Unmarshal(res.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Data) != 3 || list.Data[0].Name != "Alpha" || list.Data[2].Name != "Gamma" {
		t.Fatalf("direction=asc must ascend: %+v", list.Data)
	}
}

func TestAssetCategoryMachineWritesRespectStaffLease(t *testing.T) {
	a := newAPITest(t)
	writer := a.issue(a.path, a.token, `["asset-categories:write"]`)
	reader := a.issue(a.path, a.token, `["asset-categories:read"]`)
	other := a.createCompany("second")
	_, otherToken := a.createMember(other.Id, "second-owner", auth.RoleOwner, access.New())
	foreign := a.issue("/api/lineledger/companies/second/api-keys", otherToken, `["asset-categories:write"]`)

	created := readData[assetCategoryResource](t, a.request(http.MethodPost, assetCategoriesURL, writer.Plaintext, "",
		`{"name":"Vehicles"}`, 201))
	record, err := assetCategoryRecord(a.app, a.company.Id, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	path := fmt.Sprintf("%s/%d", assetCategoriesURL, created.ID)
	leaseResponse := a.request(http.MethodPost, "/api/lineledger/companies/first/edit-locks", a.token, "",
		fmt.Sprintf(`{"resource":"asset_categories","record_id":%q}`, record.Id), 200)
	var lease struct {
		Acquired bool   `json:"acquired"`
		Token    string `json:"token"`
		Noun     string `json:"noun"`
	}
	if err := json.Unmarshal(leaseResponse.Body.Bytes(), &lease); err != nil || !lease.Acquired || lease.Token == "" || lease.Noun != "asset category" {
		t.Fatalf("staff could not acquire an asset category lease: %s", leaseResponse.Body.String())
	}

	const renamed = `{"name":"Renamed fleet"}`
	for _, method := range []string{http.MethodPut, http.MethodPatch, http.MethodDelete} {
		locked := a.request(method, path, writer.Plaintext, "", renamed, http.StatusLocked)
		if locked.Header().Get("Retry-After") == "" {
			t.Fatal("locked response omitted Retry-After")
		}
		var body struct {
			Message string `json:"message"`
		}
		if err := json.Unmarshal(locked.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		if body.Message != "This asset category is being edited by someone else in LineLedger. Try again shortly." {
			t.Fatalf("423 message = %q", body.Message)
		}
		if strings.Contains(locked.Body.String(), lease.Token) || strings.Contains(locked.Body.String(), a.owner.GetString("name")) {
			t.Fatalf("machine lock response disclosed staff details: %s", locked.Body.String())
		}
		a.request(method, path, foreign.Plaintext, "", renamed, http.StatusNotFound)
	}
	a.request(http.MethodPatch, path, writer.Plaintext, "", `{"name":"Vehicles","is_active":"nope"}`, http.StatusLocked)
	a.request(http.MethodPatch, path, reader.Plaintext, "", renamed, http.StatusForbidden)
	current := readData[assetCategoryResource](t, a.request(http.MethodGet, path, writer.Plaintext, "", "", 200))
	if current.Name != "Vehicles" {
		t.Fatal("a rejected machine request changed the asset category")
	}
	extra := readData[assetCategoryResource](t, a.request(http.MethodPost, assetCategoriesURL, writer.Plaintext, "",
		`{"name":"Tools"}`, 201))
	if extra.ID == created.ID {
		t.Fatal("create reused the locked category")
	}

	a.request(http.MethodPost, "/api/lineledger/edit-locks/release", a.token, "",
		fmt.Sprintf(`{"token":%q}`, lease.Token), 204)
	current = readData[assetCategoryResource](t, a.request(http.MethodPatch, path, writer.Plaintext, "", renamed, 200))
	if current.Name != "Renamed fleet" {
		t.Fatal("machine update did not succeed after lease release")
	}
	a.request(http.MethodDelete, path, writer.Plaintext, "", "", 204)
	a.request(http.MethodGet, path, writer.Plaintext, "", "", 404)
	var deletedAt string
	if err := a.app.DB().NewQuery("SELECT deleted_at FROM " + ledger.CollectionAssetCategories + " WHERE id = {:id}").
		Bind(dbx.Params{"id": record.Id}).Row(&deletedAt); err != nil {
		t.Fatal(err)
	}
	if deletedAt == "" {
		t.Fatal("delete after release did not soft-delete the category")
	}
	a.request(http.MethodPost, "/api/lineledger/companies/first/edit-locks", a.token, "",
		fmt.Sprintf(`{"resource":"asset_categories","record_id":%q}`, record.Id), http.StatusNotFound)
	a.request(http.MethodDelete, path, writer.Plaintext, "", "", 404)
}
