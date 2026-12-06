package postingtest

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/editlock"
	"github.com/compdani/lineledger/internal/ledger"
	"github.com/compdani/lineledger/internal/web"
	"github.com/xuri/excelize/v2"
)

func TestListsSectionCatalogWritesAndPickerReads(t *testing.T) {
	e := newParityEnv(t)
	base := web.APIPrefix + "/companies/parity-co"
	_, lists := e.member(e.company, "Lists", "lists-only@example.test", auth.RoleCustom, []string{"lists"})
	_, inventory := e.member(e.company, "Stock", "stock-only@example.test", auth.RoleCustom, []string{"inventory"})
	_, settings := e.member(e.company, "Settings", "settings-only@example.test", auth.RoleCustom, []string{"settings"})
	for _, token := range []string{lists, inventory, settings, e.accountingTok, e.customersTok, e.vendorsTok} {
		recordCompanyStepUp(t, e.app, token)
	}
	const initialItem = `{"name":"Catalog service","type":"service","active":true}`
	e.do(http.MethodPost, base+"/items", initialItem, inventory, http.StatusForbidden)
	created := decodeJSON[struct {
		ID       int64  `json:"id"`
		RecordID string `json:"record_id"`
		Updated  string `json:"updated"`
	}](t, e.do(http.MethodPost, base+"/items", initialItem, lists, http.StatusCreated).Body.Bytes())
	item := fmt.Sprintf("%s/items/%d", base, created.ID)
	updatedItem := fmt.Sprintf(`{"name":"Updated service","type":"service","active":true,"expected_updated":%q}`, created.Updated)
	e.do(http.MethodGet, item, "", inventory, http.StatusOK)
	e.do(http.MethodGet, item, "", lists, http.StatusOK)
	e.do(http.MethodPut, item, updatedItem, inventory, http.StatusForbidden)
	// Laravel's Lists page has no delete, so there is no such route.
	for _, token := range []string{lists, inventory, e.ownerTok} {
		e.do(http.MethodDelete, item, "", token, http.StatusNotFound)
	}
	e.do(http.MethodGet, item, "", lists, http.StatusOK)
	// The cost is left out for a member with Lists alone.
	stored := ledgerRecord(t, e.app, ledger.CollectionItems, created.ID)
	stored.Set("avg_cost_cents", 4321)
	if err := e.app.Save(stored); err != nil {
		t.Fatal(err)
	}
	for token, want := range map[string]bool{lists: false, inventory: true, e.ownerTok: true} {
		for _, path := range []string{item, base + "/items"} {
			if body := e.do(http.MethodGet, path, "", token, http.StatusOK).Body.String(); strings.Contains(body, "4321") != want {
				t.Fatalf("%s shows the cost = %t, want %t", path, !want, want)
			}
		}
	}
	fresh := ledgerRecord(t, e.app, ledger.CollectionItems, created.ID)
	updatedItem = fmt.Sprintf(`{"name":"Updated service","type":"service","active":true,"expected_updated":%q}`, fresh.GetString("updated"))
	e.do(http.MethodGet, base+"/items", "", e.customersTok, http.StatusForbidden)
	for path, token := range map[string]string{
		"/form-options/estimates/items":       e.customersTok,
		"/form-options/purchase-orders/items": e.vendorsTok,
	} {
		e.do(http.MethodGet, base+"/reference-lists/items", "", token, http.StatusForbidden)
		picker := e.do(http.MethodGet, base+path, "", token, http.StatusOK)
		if !strings.Contains(picker.Body.String(), "Catalog service") || strings.Contains(picker.Body.String(), "qty_on_hand") {
			t.Fatalf("item picker response %s", picker.Body)
		}
	}
	for _, token := range []string{inventory, settings, e.accountingTok} {
		e.do(http.MethodGet, base+"/reference-lists/items", "", token, http.StatusForbidden)
	}

	lockBody := fmt.Sprintf(`{"resource":"items","record_id":%q}`, created.RecordID)
	e.do(http.MethodPost, base+"/edit-locks", lockBody, inventory, http.StatusForbidden)
	lease := decodeJSON[editlock.Result](t, e.do(http.MethodPost, base+"/edit-locks", lockBody, lists, http.StatusOK).Body.Bytes())
	if lease.Token == "" || lease.Version == "" {
		t.Fatalf("missing item lease: %+v", lease)
	}
	e.do(http.MethodPut, item, updatedItem, e.ownerTok, http.StatusLocked)
	mutateWithLease := func(method, body string, want int) {
		t.Helper()
		req := httptest.NewRequest(method, item, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+lists)
		req.Header.Set("X-Edit-Lock-Token", lease.Token)
		req.Header.Set("X-Edit-Lock-Version", lease.Version)
		if response := e.doRaw(req); response.Code != want {
			t.Fatalf("%s %s status=%d want=%d: %s", method, item, response.Code, want, response.Body)
		}
	}
	mutateWithLease(http.MethodPut, updatedItem, http.StatusOK)

	e.do(http.MethodGet, base+"/item-categories", "", inventory, http.StatusOK)
	e.do(http.MethodGet, base+"/item-categories", "", lists, http.StatusOK)
	e.do(http.MethodPost, base+"/item-categories", `{"name":"Inventory cannot create"}`, inventory, http.StatusForbidden)
	e.do(http.MethodPost, base+"/item-categories", `{"name":"Hardware"}`, lists, http.StatusCreated)
	otherCategory := e.record(ledger.CollectionItemCategories, map[string]any{
		"company": e.other.Id, "public_id": 867, "name": "Foreign category", "is_active": true,
	})
	e.do(http.MethodDelete, fmt.Sprintf("%s/reference-lists/item-categories/%d", base, otherCategory.GetInt64("public_id")), "", lists, http.StatusNotFound)
	e.do(http.MethodGet, base+"/reference-lists/item-categories", "", inventory, http.StatusForbidden)
	e.do(http.MethodGet, base+"/reference-lists/item-categories", "", lists, http.StatusOK)

	e.do(http.MethodPost, base+"/asset-categories", `{"name":"Equipment"}`, e.accountingTok, http.StatusForbidden)
	e.do(http.MethodPost, base+"/asset-categories", `{"name":"Equipment"}`, lists, http.StatusCreated)
	e.do(http.MethodGet, base+"/asset-categories", "", e.accountingTok, http.StatusOK)
	e.do(http.MethodGet, base+"/reference-lists/asset-categories", "", e.accountingTok, http.StatusForbidden)
	e.do(http.MethodGet, base+"/reference-lists/asset-categories", "", lists, http.StatusOK)
	e.do(http.MethodGet, base+"/accounts", "", lists, http.StatusForbidden)
	options := e.do(http.MethodGet, base+"/settings/lists/items/account-options", "", lists, http.StatusOK)
	if strings.Contains(options.Body.String(), "balance_cents") || !strings.Contains(options.Body.String(), "Supplies") || strings.Contains(options.Body.String(), "Accounts receivable") {
		t.Fatalf("account options response %s", options.Body)
	}
	e.do(http.MethodGet, base+"/settings/lists/items/account-options", "", settings, http.StatusForbidden)
	e.do(http.MethodGet, base+"/settings/lists/items/account-options", "", e.accountingTok, http.StatusForbidden)
	e.account(7500, "3000", "Owner equity", "equity", "equity", "credit")
	e.account(7510, "1500", "Fixed assets", "asset", "fixed_asset", "debit")
	e.account(7520, "1400", "Stock on hand", "asset", "inventory", "debit")
	type accountOption struct {
		ID      int64  `json:"id"`
		Code    string `json:"code"`
		Name    string `json:"name"`
		Type    string `json:"type"`
		Subtype string `json:"subtype"`
		Active  bool   `json:"active"`
	}
	decodeOptions := func(list string) []accountOption {
		t.Helper()
		var raw struct {
			Items []map[string]any `json:"items"`
		}
		body := e.do(http.MethodGet, base+"/settings/lists/"+list+"/account-options", "", lists, http.StatusOK).Body.Bytes()
		if err := json.Unmarshal(body, &raw); err != nil {
			t.Fatal(err)
		}
		out := make([]accountOption, 0, len(raw.Items))
		for _, item := range raw.Items {
			for key := range item {
				switch key {
				case "id", "code", "name", "type", "subtype", "active":
				default:
					t.Fatalf("account option exposes field %q: %s", key, body)
				}
			}
			encoded, _ := json.Marshal(item)
			var option accountOption
			if err := json.Unmarshal(encoded, &option); err != nil {
				t.Fatal(err)
			}
			out = append(out, option)
		}
		return out
	}
	itemOptions := decodeOptions("items")
	for _, option := range itemOptions {
		if option.Type == "equity" || option.Subtype == "accounts_receivable" || option.Subtype == "accounts_payable" || option.Subtype == "undeposited_funds" || !option.Active {
			t.Fatalf("item account option outside Laravel selectable set: %+v", option)
		}
	}
	var sawInventory, sawFixed bool
	for _, option := range itemOptions {
		sawInventory = sawInventory || option.Subtype == "inventory"
		sawFixed = sawFixed || option.Subtype == "fixed_asset"
	}
	if !sawInventory || !sawFixed {
		t.Fatalf("item account options missing Laravel subtypes: %+v", itemOptions)
	}
	assetOptions := decodeOptions("asset-categories")
	if len(assetOptions) == 0 {
		t.Fatal("asset account options empty")
	}
	for _, option := range assetOptions {
		if option.Subtype != "fixed_asset" && option.Type != "expense" {
			t.Fatalf("asset account option outside Laravel set: %+v", option)
		}
	}
	e.do(http.MethodGet, base+"/settings/lists/asset-categories/account-options", "", e.accountingTok, http.StatusForbidden)
	e.do(http.MethodGet, base+"/settings/lists/asset-categories/account-options", "", settings, http.StatusForbidden)
}

func TestListsCSVPreviewCommitDuplicatesAndLimits(t *testing.T) {
	e := newParityEnv(t)
	base := web.APIPrefix + "/companies/parity-co/settings/lists/"
	_, lists := e.member(e.company, "Lists", "import-lists@example.test", auth.RoleCustom, []string{"lists"})
	recordCompanyStepUp(t, e.app, lists)
	recordCompanyStepUp(t, e.app, e.accountingTok)
	upload := func(list, mode, content, token string, want int) ledger.QuickBooksItemsResult {
		t.Helper()
		var body bytes.Buffer
		form := multipart.NewWriter(&body)
		file, err := form.CreateFormFile("file", "import.csv")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := file.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
		if err := form.Close(); err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(http.MethodPost, base+list+"/import/"+mode, &body)
		req.Header.Set("Content-Type", form.FormDataContentType())
		req.Header.Set("Authorization", "Bearer "+token)
		rec := e.doRaw(req)
		if rec.Code != want {
			t.Fatalf("%s: got status %d, want %d: %s", req.URL, rec.Code, want, rec.Body)
		}
		if want != http.StatusOK {
			return ledger.QuickBooksItemsResult{}
		}
		return decodeJSON[ledger.QuickBooksItemsResult](t, rec.Body.Bytes())
	}
	categories := "name,parent_name,is_active\nHardware,,\nBolts,hardware,no\nHARDWARE,,no\n"
	items := "sku,name,item_category,income_account_code,default_tax_code,default_price\n" +
		"A,Initial,Hardware,4000,SALES5,25.10\nA,Should not overwrite,Other,5000,,15.20\n" +
		",No SKU,Tools,4000,,1\n,Second blank SKU,TOOLS,4000,,2\n"
	upload("items", "preview", items, e.accountingTok, http.StatusForbidden)
	upload("item-categories", "commit", categories, e.accountingTok, http.StatusForbidden)
	preview := upload("item-categories", "preview", categories, lists, http.StatusOK)
	if !preview.DryRun || !preview.OK() || len(preview.PreviewRows) != 3 || preview.Summary.SkippedExisting != 1 || preview.Summary.Created != 0 {
		t.Fatalf("category preview: %+v", preview)
	}
	invalidCategories := "name,parent_name\nShould roll back,\nInvalid,Missing\n"
	rejected := upload("item-categories", "commit", invalidCategories, lists, http.StatusOK)
	if rejected.OK() || rejected.Errors[0].Row != 3 || rejected.Summary.Created != 0 {
		t.Fatalf("invalid category commit: %+v", rejected)
	}
	created := upload("item-categories", "commit", categories, lists, http.StatusOK)
	if !created.OK() || created.Summary.Created != 2 || created.Summary.SkippedExisting != 1 {
		t.Fatalf("category commit: %+v", created)
	}
	rows, err := e.app.FindRecordsByFilter(ledger.CollectionItemCategories, "company = {:company}", "public_id", 0, 0, map[string]any{"company": e.company.Id})
	if err != nil || len(rows) != 2 || rows[0].GetString("name") != "Hardware" || !rows[0].GetBool("is_active") ||
		rows[1].GetString("parent") != rows[0].Id || rows[1].GetBool("is_active") {
		t.Fatalf("category records: %v %v", rows, err)
	}

	preview = upload("items", "preview", items, lists, http.StatusOK)
	if !preview.DryRun || !preview.OK() || preview.Summary.Rows != 4 || preview.Summary.SkippedExisting != 1 {
		t.Fatalf("item preview: %+v", preview)
	}
	badItems := "sku,name,item_category,income_account_code,default_tax_code,type\n" +
		"ROLLBACK,Valid,Unexpected,4000,,service\nB,Bad,,987,OTHER,missing\n"
	rejected = upload("items", "commit", badItems, lists, http.StatusOK)
	if len(rejected.Errors) != 3 || rejected.Summary.Created != 0 {
		t.Fatalf("invalid item commit: %+v", rejected)
	}
	created = upload("items", "commit", items, lists, http.StatusOK)
	if !created.OK() || created.Summary.Created != 3 || created.Summary.SkippedExisting != 1 {
		t.Fatalf("item commit: %+v", created)
	}
	rows, err = e.app.FindRecordsByFilter(ledger.CollectionItems, "company = {:company}", "public_id", 0, 0, map[string]any{"company": e.company.Id})
	if err != nil || len(rows) != 3 || rows[0].GetString("name") != "Initial" || rows[0].GetInt64("default_price_cents") != 2510 ||
		rows[0].GetString("default_tax_code") != e.tax5.Id || rows[1].GetString("item_category") == "" ||
		rows[1].GetString("item_category") != rows[2].GetString("item_category") {
		t.Fatalf("item records: %v %v", rows, err)
	}
	replayed := upload("items", "commit", "sku,name\nA,Still should not overwrite\n", lists, http.StatusOK)
	if !replayed.OK() || replayed.Summary.Created != 0 || replayed.Summary.SkippedExisting != 1 {
		t.Fatalf("duplicate handling: %+v", replayed)
	}
	invalid := upload("items", "preview", "sku\n1\n", lists, http.StatusOK)
	if len(invalid.Errors) != 1 || !strings.Contains(invalid.Errors[0].Message, "required column") {
		t.Fatalf("header diagnostic: %+v", invalid)
	}
	limited := upload("item-categories", "commit", "name\n"+strings.Repeat("X\n", ledger.QuickBooksChartMaxRows+1), lists, http.StatusOK)
	if limited.OK() || !strings.Contains(limited.Errors[0].Message, "maximum") {
		t.Fatalf("row limit result: %+v", limited)
	}
	upload("items", "preview", "name\n"+strings.Repeat("x", 2<<20), lists, http.StatusBadRequest)
}

func TestDepositReceiptExportsSelectionTotalAndTenant(t *testing.T) {
	e := newParityEnv(t)
	base := web.APIPrefix + "/companies/parity-co/deposits/undeposited-receipts/export/"
	undeposited := e.account(7400, "1200", "Undeposited", "asset", "undeposited_funds", "debit")
	e.record(ledger.CollectionSalesReceipts, map[string]any{
		"company": e.company.Id, "public_id": 8111, "sales_receipt_no": "=Sale", "receipt_date": "2026-11-02",
		"contact": e.customer.Id, "deposit_to_account": undeposited.Id, "total_cents": 4200, "status": "posted", "reference": "@Sale",
	})
	e.record(ledger.CollectionCustomerReceipts, map[string]any{
		"company": e.company.Id, "public_id": 8111, "receipt_no": "+Refund", "receipt_date": "2026-11-03",
		"contact": e.customer.Id, "deposit_to_account": undeposited.Id, "amount_cents": -700, "status": "posted", "reference": "-Refund",
	})
	otherContact := e.contact(8300, "Foreign customer", map[string]any{"is_customer": true}, e.other)
	otherUndeposited := e.account(7401, "1200", "Other Undeposited", "asset", "undeposited_funds", "debit", e.other)
	e.record(ledger.CollectionCustomerReceipts, map[string]any{
		"company": e.other.Id, "public_id": 8112, "receipt_no": "Foreign", "receipt_date": "2026-11-03",
		"deposit_to_account": otherUndeposited.Id, "contact": otherContact.Id, "amount_cents": 500, "status": "posted",
	})
	const request = `{"date":"2026-11-04","rows":[{"source":"customer","id":8111,"selected":true},{"source":"sales","id":8111,"selected":false}]}`
	e.do(http.MethodPost, base+"csv", request, e.customersTok, http.StatusForbidden)
	e.do(http.MethodPost, base+"csv", strings.Replace(request, "8111", "8112", 1), e.bankingTok, http.StatusBadRequest)
	csvFile := e.do(http.MethodPost, base+"csv", request, e.bankingTok, http.StatusOK)
	if got := csvFile.Header().Get("Content-Disposition"); !strings.Contains(got, "undeposited-receipts-2026-11-04.csv") {
		t.Fatalf("CSV filename: %s", got)
	}
	want := [][]string{
		{"Selected", "Date", "Receipt #", "From", "Payment type", "Ref", "Amount"},
		{"Yes", "2026-11-03", "'+Refund", "Acme Customer", "", "'-Refund", "-7.00"},
		{"No", "2026-11-02", "'=Sale", "Acme Customer", "", "'@Sale", "42.00"},
		{"", "", "", "", "", "TOTAL", "35.00"},
	}
	records, err := csv.NewReader(csvFile.Body).ReadAll()
	if err != nil || !reflect.DeepEqual(records, want) {
		t.Fatalf("receipt CSV: %q, %v", records, err)
	}

	xlsxFile := e.do(http.MethodPost, base+"xlsx", request, e.bankingTok, http.StatusOK)
	book, err := excelize.OpenReader(xlsxFile.Body)
	if err != nil {
		t.Fatal(err)
	}
	defer book.Close()
	sheet := "Undeposited receipts"
	for cell, want := range map[string]string{"A4": "Yes", "C4": "'+Refund", "F4": "'-Refund", "A5": "No", "C5": "'=Sale", "F5": "'@Sale", "F6": "TOTAL", "G6": "35.00"} {
		got, err := book.GetCellValue(sheet, cell)
		if err != nil || got != want {
			t.Fatalf("receipt XLSX %s=%q, want %q (%v)", cell, got, want, err)
		}
	}
	pdf := e.do(http.MethodPost, base+"pdf", request, e.bankingTok, http.StatusOK)
	if !bytes.HasPrefix(pdf.Body.Bytes(), []byte("%PDF")) {
		t.Fatal("invalid receipt PDF")
	}
}
