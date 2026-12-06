package postingtest

import (
	"bytes"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/editlock"
	"github.com/compdani/lineledger/internal/ledger"
	"github.com/compdani/lineledger/internal/web"
	"github.com/xuri/excelize/v2"
)

// postCSV sends one file per content and returns the response.
func postCSV(t *testing.T, mux http.Handler, path, token string, contents ...string) *httptest.ResponseRecorder {
	t.Helper()
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	for _, content := range contents {
		file, err := form.CreateFormFile("file", "import.csv")
		if err != nil {
			t.Fatal(err)
		}
		_, _ = file.Write([]byte(content))
	}
	_ = form.Close()
	req := httptest.NewRequest(http.MethodPost, path, &body)
	req.Header.Set("Content-Type", form.FormDataContentType())
	req.Header.Set("Authorization", "Bearer "+token)
	res := httptest.NewRecorder()
	mux.ServeHTTP(res, req)
	return res
}

func TestListsImportRules(t *testing.T) {
	e := newParityEnv(t)
	web.RegisterQuickBooksSubledgers(e.router, e.policy, e.service)
	mux, err := e.router.BuildMux()
	if err != nil {
		t.Fatal(err)
	}
	_, lists := e.member(e.company, "Lists", "rules-lists@example.test", auth.RoleCustom, []string{"lists"})
	recordCompanyStepUp(t, e.app, lists)
	base := web.APIPrefix + "/companies/parity-co/settings/lists/"
	run := func(path string, token string, content string) ledger.QuickBooksItemsResult {
		t.Helper()
		res := postCSV(t, mux, path, token, content)
		if res.Code != http.StatusOK {
			t.Fatalf("%s %.80q = %d: %s", path, content, res.Code, res.Body)
		}
		return decodeJSON[ledger.QuickBooksItemsResult](t, res.Body.Bytes())
	}
	count := func(collection string) int64 {
		t.Helper()
		n, err := e.app.CountRecords(collection, dbx.HashExp{"company": e.company.Id})
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	long := strings.Repeat("n", 256)

	// Categories.
	blank := run(base+"item-categories/import/commit", lists, "name,parent_name\n,Anything\n")
	if len(blank.Errors) != 1 || blank.Errors[0].Row != 2 || blank.Errors[0].Message != "name is required." || !blank.DryRun {
		t.Fatalf("blank name = %+v", blank)
	}
	nested := run(base+"item-categories/import/commit", lists, "name,parent_name\nPanels,\nWood,PANELS\n")
	if !nested.OK() || nested.Summary.Created != 2 {
		t.Fatalf("parent with another case = %+v", nested)
	}
	aborted := run(base+"item-categories/import/commit", lists, "name\nFine\n"+long+"\n")
	if len(aborted.Errors) != 1 || aborted.Errors[0].Row != 0 || !strings.HasPrefix(aborted.Errors[0].Message, "Import aborted: ") || aborted.Summary.Created != 0 || count(ledger.CollectionItemCategories) != 2 {
		t.Fatalf("refused category = %+v", aborted)
	}

	// Items.
	e.record(ledger.CollectionTaxCodes, map[string]any{
		"company": e.other.Id, "public_id": 95001, "code": "THEIRS", "name": "Theirs", "rate": "5",
		"tax_agency": e.record(ledger.CollectionTaxAgencies, map[string]any{"company": e.other.Id, "public_id": 95002, "name": "Agency", "is_active": true, "liability_account": e.account(95003, "2199", "Their tax", "liability", "tax_payable", "credit", e.other).Id}).Id,
		"applies_to": "both", "is_active": true,
	})
	for csv, message := range map[string]string{
		"name,default_tax_code\nWidget,THEIRS\n": "Tax code 'THEIRS' not found.",
		"name,default_price\nRebate,-5.00\n":     "default_price must be non-negative.",
		"name,reorder_point\nWidget,lots\n":      "reorder_point is not a valid quantity.",
	} {
		if result := run(base+"items/import/commit", lists, csv); len(result.Errors) != 1 || result.Errors[0].Message != message || count(ledger.CollectionItems) != 0 {
			t.Fatalf("%q = %+v", csv, result)
		}
	}
	for _, csv := range []string{"name\nFine\n" + long + "\n", "name,item_category\nFine,\nOther," + long + "\n"} {
		if result := run(base+"items/import/commit", lists, csv); len(result.Errors) != 1 || !strings.HasPrefix(result.Errors[0].Message, "Import aborted: ") || result.Summary.Created != 0 || count(ledger.CollectionItems) != 0 {
			t.Fatalf("refused item = %+v", result)
		}
	}
	gone := e.record(ledger.CollectionItems, map[string]any{"company": e.company.Id, "public_id": 95010, "name": "Gone", "sku": "GONE", "type": "service", "is_active": true, "deleted_at": "2026-01-01 00:00:00.000Z"})
	if result := run(base+"items/import/commit", lists, "sku,name\nGONE,Again\n"); !result.OK() || result.Summary.SkippedExisting != 1 || result.Summary.Created != 0 {
		t.Fatalf("SKU of a deleted item = %+v", result)
	}
	// The QuickBooks import keeps its own rules.
	quickbooks := web.APIPrefix + "/companies/parity-co/import-from-quickbooks/items/"
	recordCompanyStepUp(t, e.app, e.ownerTok)
	for csv, message := range map[string]string{
		"name,default_tax_code\nWidget,SALES5\n": "Tax code 'SALES5' not found.",
		"name,default_price\nWidget,-1.00\n":     "default_price must be non-negative.",
	} {
		if result := run(quickbooks+"preview", e.ownerTok, csv); len(result.Errors) != 1 || result.Errors[0].Message != message {
			t.Fatalf("QuickBooks %q = %+v", csv, result)
		}
	}
	if result := run(quickbooks+"preview", e.ownerTok, "sku,name\nGONE,Again\n"); !result.OK() || result.Summary.SkippedExisting != 0 {
		t.Fatalf("QuickBooks SKU of deleted %s = %+v", gone.Id, result)
	}

	// Requests.
	for path, want := range map[string]int{"items/import/delete": 404, "customers/import/preview": 404, "items/import/preview": 200} {
		if res := postCSV(t, mux, base+path, lists, "name\nX\n"); res.Code != want {
			t.Errorf("%s = %d, want %d: %s", path, res.Code, want, res.Body)
		}
	}
	for name, files := range map[string][]string{
		"two files": {"name\nX\n", "name\nY\n"}, "binary": {"name\n\x00\x01\x02\xff\xfe\x00\n"}, "over 2 MB": {"name\nX\n" + strings.Repeat("\n", 2<<20)},
	} {
		if res := postCSV(t, mux, base+"items/import/preview", lists, files...); res.Code != http.StatusBadRequest {
			t.Errorf("%s = %d: %s", name, res.Code, res.Body)
		}
	}
}

func TestListsItemUpdatesAndPickers(t *testing.T) {
	e := newParityEnv(t)
	base := web.APIPrefix + "/companies/parity-co"
	_, lists := e.member(e.company, "Lists", "items-lists@example.test", auth.RoleCustom, []string{"lists"})
	recordCompanyStepUp(t, e.app, lists)
	item := func(company *core.Record, id int64, name string, extra map[string]any) *core.Record {
		fields := map[string]any{"company": company.Id, "public_id": id, "name": name, "type": "service", "is_active": true}
		for key, value := range extra {
			fields[key] = value
		}
		return e.record(ledger.CollectionItems, fields)
	}
	own := item(e.company, 96001, "Own", map[string]any{"avg_cost_cents": 4321, "income_account": e.income.Id, "expense_account": e.expense.Id, "default_tax_code": e.tax5.Id})
	foreign := item(e.other, 96002, "Foreign", nil)
	deleted := item(e.company, 96003, "Deleted", map[string]any{"deleted_at": "2026-01-01 00:00:00.000Z"})
	item(e.company, 96004, "Retired", map[string]any{"is_active": false})
	path := func(record *core.Record) string {
		return fmt.Sprintf("%s/items/%d", base, record.GetInt64("public_id"))
	}
	body := func(record *core.Record) string {
		fresh, err := e.app.FindRecordById(ledger.CollectionItems, record.Id)
		if err != nil {
			t.Fatal(err)
		}
		return fmt.Sprintf(`{"name":"Saved","type":"service","active":true,"expected_updated":%q}`, fresh.GetString("updated"))
	}
	for _, record := range []*core.Record{foreign, deleted} {
		e.do(http.MethodPut, path(record), body(record), lists, http.StatusNotFound)
	}
	if saved := e.do(http.MethodPut, path(own), body(own), lists, http.StatusOK).Body.String(); strings.Contains(saved, "4321") {
		t.Fatalf("the saved item shows the cost to a Lists member: %s", saved)
	}

	// A save without the lease makes an open editor's lease stale.
	lease := decodeJSON[editlock.Result](t, e.do(http.MethodPost, base+"/edit-locks", fmt.Sprintf(`{"resource":"items","record_id":%q}`, own.Id), lists, http.StatusOK).Body.Bytes())
	e.do(http.MethodPut, path(own), body(own), lists, http.StatusOK)
	stale := httptest.NewRequest(http.MethodPut, path(own), strings.NewReader(body(own)))
	stale.Header.Set("Content-Type", "application/json")
	stale.Header.Set("Authorization", "Bearer "+lists)
	stale.Header.Set("X-Edit-Lock-Token", lease.Token)
	stale.Header.Set("X-Edit-Lock-Version", lease.Version)
	if res := e.doRaw(stale); res.Code < 400 {
		t.Fatalf("stale lease saved the item: %d %s", res.Code, res.Body)
	}

	fresh := item(e.company, 96005, "Picker", map[string]any{"income_account": e.income.Id, "expense_account": e.expense.Id, "default_tax_code": e.tax5.Id})
	theirs := e.account(96100, "4999", "Their income", "income", "income", "credit", e.other)
	item(e.company, 96006, "Crossed", map[string]any{"income_account": theirs.Id})
	for i := range 500 {
		item(e.company, 97000+int64(i), fmt.Sprintf("Bulk %d", i), nil)
	}
	var picker struct {
		Items []map[string]any `json:"items"`
	}
	if err := json.Unmarshal(e.do(http.MethodGet, base+"/form-options/purchase-orders/items", "", e.vendorsTok, http.StatusOK).Body.Bytes(), &picker); err != nil {
		t.Fatal(err)
	}
	byName := map[any]map[string]any{}
	for _, row := range picker.Items {
		byName[row["name"]] = row
	}
	if len(byName) != 503 || byName["Retired"] != nil || byName["Deleted"] != nil || byName["Foreign"] != nil {
		t.Fatalf("picker has %d items", len(byName))
	}
	row := byName[fresh.GetString("name")]
	for field, want := range map[string]*core.Record{"income_account_id": e.income, "expense_account_id": e.expense, "default_tax_code_id": e.tax5} {
		if row[field] != float64(want.GetInt64("public_id")) {
			t.Errorf("picker %s = %v", field, row[field])
		}
	}
	if byName["Crossed"]["income_account_id"] != nil {
		t.Errorf("picker shows another company's account: %v", byName["Crossed"])
	}

	// Account pickers.
	e.account(96101, "8101", "Closed income", "income", "income", "credit").Set("is_active", false)
	closed, _ := e.app.FindFirstRecordByFilter(ledger.CollectionAccounts, "public_id = 96101")
	closed.Set("is_active", false)
	removed := e.account(96102, "8102", "Removed income", "income", "income", "credit")
	removed.Set("deleted_at", "2026-01-01 00:00:00.000Z")
	for _, record := range []*core.Record{closed, removed} {
		if err := e.app.Save(record); err != nil {
			t.Fatal(err)
		}
	}
	e.account(96103, "8103", "Undeposited", "asset", "undeposited_funds", "debit")
	options := e.do(http.MethodGet, base+"/settings/lists/items/account-options", "", lists, http.StatusOK).Body.String()
	for _, name := range []string{"Closed income", "Removed income", "Their income", "Undeposited", e.ar.GetString("name"), e.ap.GetString("name")} {
		if strings.Contains(options, fmt.Sprintf("%q", name)) {
			t.Errorf("account options offer %s", name)
		}
	}
	e.do(http.MethodGet, base+"/settings/lists/customers/account-options", "", lists, http.StatusNotFound)
}

func TestDepositReceiptExportDetails(t *testing.T) {
	e := newParityEnv(t)
	path := web.APIPrefix + "/companies/parity-co/deposits/undeposited-receipts/export/"
	undeposited := e.account(7400, "1200", "Undeposited", "asset", "undeposited_funds", "debit")
	tricky := e.account(7410, "=1", "Bank", "asset", "bank", "debit")
	var receipts []*core.Record
	for i, cents := range []int64{4200, 1050} {
		receipts = append(receipts, e.record(ledger.CollectionSalesReceipts, map[string]any{
			"company": e.company.Id, "public_id": 98001 + i, "sales_receipt_no": fmt.Sprintf("SR-%d", i+1), "receipt_date": "2026-11-02",
			"contact": e.customer.Id, "deposit_to_account": undeposited.Id, "total_cents": cents, "status": "posted",
		}))
	}
	draft := func(company *core.Record, id int64, receipt *core.Record) {
		deposit := e.record(ledger.CollectionDeposits, map[string]any{"company": company.Id, "public_id": id, "deposit_no": fmt.Sprint("D-", id), "deposit_date": "2026-11-03", "bank_account": e.bank.Id, "status": "draft"})
		if receipt != nil {
			e.record("deposit_lines", map[string]any{"company": company.Id, "public_id": id, "deposit": deposit.Id, "sales_receipt": receipt.Id, "amount_cents": 1050, "line_no": 1})
		}
	}
	draft(e.company, 98101, receipts[1])
	draft(e.other, 98102, nil)
	const rows = `"rows":[{"source":"sales","id":98001,"selected":true}]`
	send := func(format, body string, want int) *httptest.ResponseRecorder {
		t.Helper()
		return e.do(http.MethodPost, path+format, body, e.bankingTok, want)
	}
	// The receipt on the draft is offered only while that draft is edited.
	const both = `"rows":[{"source":"sales","id":98001,"selected":true},{"source":"sales","id":98002,"selected":false}]`
	send("csv", `{"date":"2026-11-04",`+both+`}`, http.StatusBadRequest)
	details := `{"deposit_id":98101,"bank_account_id":7410,"date":"2026-11-04",` + both + `}`
	text := documentPDFText(t, send("pdf", details, http.StatusOK).Body.Bytes())
	for _, want := range []string{"1 of 2 selected · 42.00", "=1 — Bank", "SR-2", "TOTAL 52.50"} {
		if !strings.Contains(text, want) {
			t.Errorf("PDF lacks %q: %s", want, text)
		}
	}
	book, err := excelize.OpenReader(send("xlsx", details, http.StatusOK).Body)
	if err != nil {
		t.Fatal(err)
	}
	defer book.Close()
	for cell, want := range map[string]string{"B2": "'=1 — " + tricky.GetString("name"), "A3": "1 of 2 selected · 42.00"} {
		if got, err := book.GetCellValue("Undeposited receipts", cell); err != nil || got != want {
			t.Errorf("%s = %q, want %q (%v)", cell, got, want, err)
		}
	}
	for name, body := range map[string]string{
		"bad date":               `{"date":"2026-02-31",` + rows + `}`,
		"not a bank":             `{"date":"2026-11-04","bank_account_id":7400,` + rows + `}`,
		"the same receipt twice": `{"date":"2026-11-04","rows":[{"source":"sales","id":98001,"selected":true},{"source":"sales","id":98001,"selected":true}]}`,
		"an unknown receipt":     `{"date":"2026-11-04","rows":[{"source":"sales","id":99999,"selected":true}]}`,
	} {
		t.Log(name)
		send("csv", body, http.StatusBadRequest)
	}
	send("csv", `{"date":"2026-11-04","deposit_id":98102,`+rows+`}`, http.StatusNotFound)
	send("html", `{"date":"2026-11-04",`+rows+`}`, http.StatusNotFound)
	today := string(ledger.CompanyToday(e.company))
	if got := send("csv", `{`+rows+`}`, http.StatusOK).Header().Get("Content-Disposition"); !strings.Contains(got, today) {
		t.Errorf("default date: %s", got)
	}
}
