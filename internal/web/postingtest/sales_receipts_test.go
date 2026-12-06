package postingtest

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/pocketbase/apis"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/editlock"
	"github.com/compdani/lineledger/internal/ledger"
	"github.com/compdani/lineledger/internal/reporting"
	"github.com/compdani/lineledger/internal/web"
)

type salesReceiptTest struct {
	*bankRecTestEnv
	uf, bank, income *core.Record
}

func newSalesReceiptTest(t *testing.T) salesReceiptTest {
	t.Helper()
	env := newBankRecTestEnv(t)
	env.company.Set("currency_code", "USD")
	env.company.Set("address_country", "US")
	env.company.Set("timezone", "America/Chicago")
	if err := env.app.Save(env.company); err != nil {
		t.Fatal(err)
	}
	router, err := apis.NewRouter(env.app)
	if err != nil {
		t.Fatal(err)
	}
	web.RegisterSubledgerDocumentRoutes(router, env.policy, env.service)
	web.RegisterBankingAssetsReportsRoutes(router, env.policy, env.service)
	web.RegisterReportingRoutes(router, env.policy)
	env.mux, err = router.BuildMux()
	if err != nil {
		t.Fatal(err)
	}
	return salesReceiptTest{
		bankRecTestEnv: env,
		uf:             env.insertAccount(env.company, 1201, "1201", "Undeposited Funds", "asset", "undeposited_funds", "debit", ""),
		bank:           env.insertAccount(env.company, 1011, "1011", "Checking", "asset", "bank", "debit", ""),
		income:         env.insertAccount(env.company, 4001, "4001", "Sales", "income", "income", "credit", ""),
	}
}

func (e salesReceiptTest) do(method, path, body, token string, lease editlock.Result, want int) []byte {
	e.t.Helper()
	req := httptest.NewRequest(method, web.APIPrefix+"/companies/juniper-co"+path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	if lease.Token != "" {
		req.Header.Set("X-Edit-Lock-Token", lease.Token)
		req.Header.Set("X-Edit-Lock-Version", lease.Version)
	}
	res := httptest.NewRecorder()
	e.mux.ServeHTTP(res, req)
	if res.Code != want {
		e.t.Fatalf("%s %s: status %d, want %d, body %s", method, path, res.Code, want, res.Body)
	}
	return res.Body.Bytes()
}

func (e salesReceiptTest) receipt(method, path, body string, lease editlock.Result, want int) ledger.SalesReceiptResult {
	e.t.Helper()
	var result ledger.SalesReceiptResult
	if err := json.Unmarshal(e.do(method, path, body, e.ownerTok, lease, want), &result); err != nil {
		e.t.Fatal(err)
	}
	return result
}

func (e salesReceiptTest) balance(account *core.Record, expected int64) {
	e.t.Helper()
	row, err := e.app.FindRecordById(ledger.CollectionAccounts, account.Id)
	if err != nil || row.GetInt64("balance_cents") != expected {
		e.t.Fatalf("account %s: %+v, err=%v, want balance %d cents", account.GetString("name"), row, err, expected)
	}
}

// Mirrors Laravel tests/Feature/SalesReceipts/SalesReceiptFormTest.php and
// SalesReceiptPostingTest.php (draft, post, walk-in, lock-date and void).
// For the inventory side, mirrors Inventory/InvoicePostsCogsTest.php.
func TestSalesReceiptHTTPFormAndPosting(t *testing.T) {
	env := newSalesReceiptTest(t)
	empty := editlock.Result{}
	assets := env.insertAccount(env.company, 1401, "1401", "Inventory", "asset", "inventory", "debit", "")
	cogs := env.insertAccount(env.company, 5011, "5011", "COGS", "expense", "cost_of_goods_sold", "debit", "")
	tax := env.insertAccount(env.company, 2201, "2201", "Sales Tax Payable", "liability", "tax_payable", "credit", "")
	agency := env.saveRecord(ledger.CollectionTaxAgencies, map[string]any{
		"public_id": 187, "company": env.company.Id, "name": "State sales tax", "liability_account": tax.Id, "is_active": true,
	})
	env.saveRecord(ledger.CollectionTaxCodes, map[string]any{
		"public_id": 188, "company": env.company.Id, "code": "STATE", "name": "State 8.25%", "tax_agency": agency.Id,
		"rate": "8.25", "applies_to": "sale_only", "is_active": true,
	})
	env.saveRecord("payment_methods", map[string]any{
		"company": env.company.Id, "public_id": 111, "name": "Market cash", "is_active": true,
	})
	item, err := env.service.SaveItem(context.Background(), env.actor, env.company.Id, ledger.ItemInput{
		Name: "Widget", Type: "inventory", Active: true, TrackInventory: true,
		InventoryAssetAccountID: 1401, COGSAccountID: 5011, IncomeAccountID: 4001,
	})
	if err != nil {
		t.Fatal(err)
	}
	unitCost := int64(320)
	adjustment, err := env.service.CreateStockAdjustment(context.Background(), env.actor, env.company.Id, ledger.StockAdjustmentInput{
		AdjustmentDate: "2026-11-01", Reason: "recount",
		Lines: []ledger.StockAdjustmentLineInput{{ItemID: item.ID, QtyChange: "2", UnitCostCents: &unitCost}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := env.service.PostStockAdjustment(context.Background(), env.actor, env.company.Id, adjustment.ID, 5011); err != nil {
		t.Fatal(err)
	}
	editor, editorToken := env.createStaffMember(env.company, "Sales clerk", "receipt-clerk@example.test", auth.RoleCustom, []string{"customers"})
	env.do(http.MethodGet, "/sales-receipts/options", "", editorToken, empty, 200)
	body := fmt.Sprintf(`{"receipt_date":"2026-11-05","deposit_to_account_id":1201,"payment_method_id":111,"memo":"Market counter",
		"lines":[{"item_id":%d,"quantity":"2","unit_price_cents":1234,"line_discount_pct":"10","tax_code_id":188}]}`, item.ID)
	draft := env.receipt(http.MethodPost, "/sales-receipts", body, empty, 201)
	if draft.SalesReceiptNo != "SR-000001" || draft.ContactID != 0 || draft.Status != "draft" || draft.SubtotalCents != 2221 ||
		draft.TaxCents != 183 || draft.TotalCents != 2404 || draft.JournalEntryID != 0 || len(draft.Lines) != 1 || draft.Lines[0].LineDiscountCents != 247 {
		t.Fatalf("draft = %+v", draft)
	}
	path := fmt.Sprintf("/sales-receipts/%d", draft.ID)
	if got := env.receipt(http.MethodGet, path, "", empty, 200); got.Lines[0].LineDiscountPct != "10" {
		t.Fatalf("persisted discount = %+v", got.Lines[0])
	}
	var salesOnly ledger.SalesReceiptResult
	if err := json.Unmarshal(env.do(http.MethodGet, path, "", editorToken, empty, 200), &salesOnly); err != nil {
		t.Fatal(err)
	}
	if salesOnly.DepositAccountName != "Undeposited Funds" || salesOnly.PaymentMethodName != "Market cash" ||
		len(salesOnly.Lines) != 1 || salesOnly.Lines[0].AccountLabel != "4001 — Sales" || salesOnly.Lines[0].TaxLabel != "State 8.25%" {
		t.Fatalf("receipt display labels = %+v", salesOnly)
	}
	if got := env.do(http.MethodGet, "/sales-receipts?q=SR-000001&status=draft", "", editorToken, empty, 200); !strings.Contains(string(got), draft.SalesReceiptNo) ||
		!strings.Contains(string(got), `"deposit_account_name":"Undeposited Funds"`) {
		t.Fatalf("draft missing from list: %s", got)
	}
	env.balance(env.uf, 0)
	manager := editlock.New(nil, nil)
	lease, err := manager.Acquire(env.app, editor.Id, env.company.Id, editlock.ResourceSalesReceipts, draft.RecordID, false)
	if err != nil || !lease.Acquired {
		t.Fatalf("staff sales receipt lease: %+v, %v", lease, err)
	}
	env.do(http.MethodPut, path, body, env.ownerTok, empty, 423)
	var posted ledger.SalesReceiptResult
	if err := json.Unmarshal(env.do(http.MethodPost, path+"/actions/post", "", editorToken, lease, 200), &posted); err != nil {
		t.Fatal(err)
	}
	if err := manager.Release(env.app, editor.Id, lease.Token); err != nil {
		t.Fatal(err)
	}
	if posted.Status != "posted" || posted.JournalEntryID == 0 {
		t.Fatalf("posted = %+v", posted)
	}
	env.balance(env.uf, 2404)
	env.balance(env.income, 2221)
	env.balance(tax, 183)
	env.balance(assets, 0)
	env.balance(cogs, 0)
	newBody := strings.Replace(body, `"quantity":"2"`, `"quantity":"1"`, 1)
	edited := env.receipt(http.MethodPut, path, newBody, empty, 200)
	if edited.JournalEntryID != posted.JournalEntryID || edited.TotalCents != 1203 {
		t.Fatalf("edited = %+v", edited)
	}
	env.balance(env.uf, 1203)
	env.balance(assets, 320)

	env.company.Set("lock_date", "2026-11-06")
	if err := env.app.Save(env.company); err != nil {
		t.Fatal(err)
	}
	locked := env.receipt(http.MethodPost, "/sales-receipts", body, empty, 201)
	lockedPath := fmt.Sprintf("/sales-receipts/%d", locked.ID)
	env.do(http.MethodPost, lockedPath+"/actions/post", "", env.ownerTok, empty, 423)
	env.do(http.MethodDelete, lockedPath, "", env.ownerTok, empty, 204)
	env.do(http.MethodGet, lockedPath, "", env.ownerTok, empty, 404)
	deleted, err := env.app.FindRecordById(ledger.CollectionSalesReceipts, locked.RecordID)
	if err != nil || deleted.GetString("deleted_at") == "" {
		t.Fatalf("draft was not soft-deleted: %+v, %v", deleted, err)
	}
	voided := env.receipt(http.MethodPost, path+"/actions/void", "", empty, 200)
	if voided.Status != "voided" {
		t.Fatalf("voided = %+v", voided)
	}
	env.balance(env.uf, 0)
	env.balance(env.income, 0)
	env.balance(tax, 0)
	env.balance(assets, 640)
	loc, err := time.LoadLocation("America/Chicago")
	if err != nil {
		t.Fatal(err)
	}
	today := time.Now().In(loc).Format(time.DateOnly)
	stock, err := env.service.InventoryValuation(context.Background(), env.actor, env.company.Id, today)
	if err != nil || stock.DifferenceCents != 0 || stock.TotalValuationCents != 640 || stock.Items[0].QtyOnHand != "2" {
		t.Fatalf("valuation after void = %+v, %v", stock, err)
	}
}

// Mirrors Laravel tests/Feature/SalesReceipts/SalesReceiptDepositTest.php
// and SalesReceiptReportTest.php (deposit picker, posted batch, pre-tax sales).
func TestSalesReceiptUndepositedFundsAndReports(t *testing.T) {
	env := newSalesReceiptTest(t)
	empty := editlock.Result{}
	env.saveRecord(ledger.CollectionContacts, map[string]any{
		"public_id": 972, "company": env.company.Id, "display_name": "Walk-in Buyer", "is_customer": true, "is_active": true,
	})
	body := `{"contact_id":972,"receipt_date":"2026-11-05","deposit_to_account_id":1201,"post":true,
		"lines":[{"account_id":4001,"description":"Walk-in sale","quantity":"1","unit_price_cents":2460}]}`
	posted := env.receipt(http.MethodPost, "/sales-receipts", body, empty, 201)
	if posted.Status != "posted" || posted.ContactName != "Walk-in Buyer" {
		t.Fatalf("post from form = %+v", posted)
	}
	const picker = "/deposits/undeposited-sales-receipts"
	checkPicker := func(want int) {
		t.Helper()
		var list struct {
			Items []ledger.UndepositedSalesReceipt
		}
		if err := json.Unmarshal(env.do(http.MethodGet, picker, "", env.ownerTok, empty, 200), &list); err != nil {
			t.Fatal(err)
		}
		if len(list.Items) != want || (want > 0 && (list.Items[0].ID != posted.ID || list.Items[0].Amount != 2460)) {
			t.Fatalf("picker = %+v, want %d item(s)", list.Items, want)
		}
	}
	checkPicker(1)
	depositBody := fmt.Sprintf(`{"bank_account_id":1011,"deposit_date":"2026-11-06","lines":[{"sales_receipt_id":%d}]}`, posted.ID)
	var deposit ledger.DepositResult
	if err := json.Unmarshal(env.do(http.MethodPost, "/deposits", depositBody, env.ownerTok, empty, 201), &deposit); err != nil {
		t.Fatal(err)
	}
	env.do(http.MethodPost, "/deposits", depositBody, env.ownerTok, empty, 409)
	path := fmt.Sprintf("/deposits/%d/actions/", deposit.ID)
	env.do(http.MethodPost, path+"post", "", env.ownerTok, empty, 200)
	env.balance(env.uf, 0)
	env.balance(env.bank, 2460)
	checkPicker(0)
	env.do(http.MethodPost, fmt.Sprintf("/sales-receipts/%d/actions/void", posted.ID), "", env.ownerTok, empty, 409)
	env.do(http.MethodPost, path+"void", "", env.ownerTok, empty, 200)
	checkPicker(1)

	for route, amount := range map[string]float64{"sales-by-customer": 2460, "sales-by-customer-detail": 2460, "sales-by-item": 2460, "sales-by-rep": 0} {
		var report reporting.Result
		path := "/reports/" + route + "?start=2026-11-01&end=2026-11-30"
		if err := json.Unmarshal(env.do(http.MethodGet, path, "", env.ownerTok, empty, 200), &report); err != nil {
			t.Fatal(err)
		}
		if len(report.Tables) == 0 || report.Tables[0].Totals["amount_cents"] != amount {
			t.Fatalf("%s totals = %+v, want %v", route, report.Tables, amount)
		}
	}
}

// Extends the balanced pay-now journal case in Laravel
// tests/Feature/SalesReceipts/SalesReceiptPostingTest.php with the poster's
// single locked rate and rounding plug for a foreign-currency receipt.
func TestSalesReceiptForeignRateAndRounding(t *testing.T) {
	env := newSalesReceiptTest(t)
	empty := editlock.Result{}
	otherIncome := env.insertAccount(env.company, 4002, "4002", "Other Sales", "income", "income", "credit", "")
	env.saveRecord(ledger.CollectionContacts, map[string]any{
		"public_id": 973, "company": env.company.Id, "display_name": "Euro Buyer", "currency_code": "EUR",
		"is_customer": true, "is_active": true,
	})
	const date = "2026-11-05"
	if _, err := ledger.UpsertSharedProviderExchangeRate(env.app, "EUR", "USD", "1.25", date, "fixture", time.Now()); err != nil {
		t.Fatal(err)
	}
	body := `{"contact_id":973,"receipt_date":"2026-11-05","deposit_to_account_id":1011,"post":true,
		"lines":[{"account_id":4001,"quantity":"1","unit_price_cents":101},
		         {"account_id":4002,"quantity":"1","unit_price_cents":101}]}`
	posted := env.receipt(http.MethodPost, "/sales-receipts", body, empty, 201)
	if posted.CurrencyCode != "EUR" || posted.FXRate != "1.25" || posted.TotalCents != 202 || posted.HomeTotalCents != 253 {
		t.Fatalf("foreign posted receipt = %+v", posted)
	}
	env.balance(env.bank, 253)
	env.balance(env.income, 127)
	env.balance(otherIncome, 126)
	if _, err := ledger.UpsertSharedProviderExchangeRate(env.app, "EUR", "USD", "1.40", date, "fixture", time.Now()); err != nil {
		t.Fatal(err)
	}
	path := fmt.Sprintf("/sales-receipts/%d", posted.ID)
	reposted := env.receipt(http.MethodPut, path, body, empty, 200)
	if reposted.JournalEntryID != posted.JournalEntryID || reposted.FXRate != posted.FXRate || reposted.HomeTotalCents != 253 {
		t.Fatalf("foreign receipt rate changed on repost: %+v", reposted)
	}
	env.receipt(http.MethodPost, path+"/actions/void", "", empty, 200)
	env.balance(env.bank, 0)
	env.balance(env.income, 0)
	env.balance(otherIncome, 0)
}

func TestConcurrentSalesReceiptsGetDistinctNumbers(t *testing.T) {
	env := newSalesReceiptTest(t)
	const workers = 6
	numbers := make(chan string, workers)
	errs := make(chan error, workers)
	for i := 0; i < workers; i++ {
		go func() {
			receipt, err := env.service.SaveSalesReceipt(context.Background(), env.actor, env.company.Id, ledger.SalesReceiptInput{
				ReceiptDate:        "2026-11-05",
				DepositToAccountID: 1201,
				Lines: []ledger.SalesReceiptLineInput{{
					DocumentLineInput: ledger.DocumentLineInput{AccountID: 4001, Quantity: "1", UnitPriceCents: 1000},
				}},
			})
			if err != nil {
				errs <- err
				return
			}
			numbers <- receipt.SalesReceiptNo
		}()
	}
	seen := map[string]bool{}
	for i := 0; i < workers; i++ {
		select {
		case err := <-errs:
			t.Fatalf("concurrent receipt: %v", err)
		case number := <-numbers:
			if number == "" || seen[number] {
				t.Fatalf("duplicate or empty receipt number %q (seen %v)", number, seen)
			}
			seen[number] = true
		}
	}
	if len(seen) != workers {
		t.Fatalf("receipt numbers = %v", seen)
	}
}
