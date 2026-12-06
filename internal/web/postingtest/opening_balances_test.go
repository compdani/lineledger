package postingtest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/apis"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/audit"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/editlock"
	"github.com/compdani/lineledger/internal/ledger"
	"github.com/compdani/lineledger/internal/quickbooks"
	"github.com/compdani/lineledger/internal/web"
)

const openingPath = web.APIPrefix + "/companies/juniper-co/opening-balances"

func newOpeningBalanceEnv(t *testing.T) *bankRecTestEnv {
	t.Helper()
	env := newBankRecTestEnv(t)
	router, err := apis.NewRouter(env.app)
	if err != nil {
		t.Fatal(err)
	}
	web.RegisterOpeningBalanceRoutes(router, env.policy, env.service)
	web.RegisterBankReconciliationRoutes(router, env.policy, env.service)
	web.RegisterBankingAssetsReportsRoutes(router, env.policy, env.service)
	web.RegisterSubledgerDocumentRoutes(router, env.policy, env.service)
	web.RegisterJournalRoutes(router, env.policy, env.service)
	web.RegisterQuickBooksTrialBalance(router, env.policy, env.service)
	if err := web.RegisterSPA(router, fstest.MapFS{"index.html": {Data: []byte("<html><title>Test SPA</title></html>")}}); err != nil {
		t.Fatal(err)
	}
	env.mux, err = router.BuildMux()
	if err != nil {
		t.Fatal(err)
	}
	env.company.Set("currency_code", "USD")
	if err := env.app.Save(env.company); err != nil {
		t.Fatal(err)
	}
	return env
}

func openingView(t *testing.T, env *bankRecTestEnv, step string) ledger.OpeningBalanceView {
	t.Helper()
	res := env.doJSON(http.MethodGet, openingPath+step, "", env.ownerTok, http.StatusOK)
	var view ledger.OpeningBalanceView
	if err := json.Unmarshal(res.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	return view
}

func openingImport(t *testing.T, env *bankRecTestEnv, path, token, data string, status int) ledger.OpeningBalanceImport {
	t.Helper()
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	file, err := form.CreateFormFile("file", "opening.csv")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.Write([]byte(data)); err != nil {
		t.Fatal(err)
	}
	if err := form.Close(); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, path, &body)
	req.Header.Set("Content-Type", form.FormDataContentType())
	req.Header.Set("Authorization", "Bearer "+token)
	out := httptest.NewRecorder()
	env.mux.ServeHTTP(out, req)
	if out.Code != status {
		t.Fatalf("%s returned %d, want %d: %s", path, out.Code, status, out.Body.String())
	}
	var result ledger.OpeningBalanceImport
	if status == http.StatusOK {
		if err := json.Unmarshal(out.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
	}
	return result
}

func TestOpeningBalancesOwnerRoutesAndTemplates(t *testing.T) {
	env := newOpeningBalanceEnv(t)
	for _, path := range []string{"", "/trial-balance", "/receivables", "/payables", "/cheques", "/deposits", "/templates/trial_balance"} {
		env.doJSON(http.MethodGet, openingPath+path, "", "", http.StatusUnauthorized)
		env.doJSON(http.MethodGet, openingPath+path, "", env.ownerTok, http.StatusOK)
	}
	for i, role := range []auth.CompanyRole{auth.RoleAdmin, auth.RoleAccountant, auth.RoleCustom} {
		user, token := env.createStaffMember(env.company, string(role), fmt.Sprintf("opening-role-%d@example.test", i), role, []string{"accounting", "banking", "customers", "vendors"})
		actor, err := env.policy.ResolvePrincipal(env.app, user)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := env.service.GetOpeningBalances(context.Background(), actor, env.company.Id); !errors.Is(err, access.ErrPermissionDenied) {
			t.Fatalf("service permitted %s: %v", role, err)
		}
		for _, path := range []string{"", "/trial-balance", "/receivables", "/payables", "/cheques", "/deposits", "/templates/trial_balance"} {
			env.doJSON(http.MethodGet, openingPath+path, "", token, http.StatusForbidden)
			if !strings.HasPrefix(path, "/templates") {
				env.doJSON(http.MethodPost, openingPath+path, `{"action":"save"}`, token, http.StatusForbidden)
			}
		}
		openingImport(t, env, openingPath+"/import/trial_balance/commit", token, "account_code,debit\n1000,1", http.StatusForbidden)
	}
	for step, header := range map[string]string{
		"trial_balance":       "account_code,debit,credit",
		"customer_balances":   "customer_display_name,balance,document_no",
		"vendor_balances":     "vendor_display_name,balance,document_no",
		"outstanding_cheques": "bank_account_code,cheque_no,cheque_date,payee_name,amount,memo",
		"deposits_in_transit": "bank_account_code,deposit_date,description,amount,memo",
		"inventory":           "sku,qty_on_hand,unit_cost",
		"fixed_assets":        "asset_no,name,category_name,asset_account_code",
	} {
		out := env.doJSON(http.MethodGet, openingPath+"/templates/"+step, "", env.ownerTok, http.StatusOK)
		if !strings.HasPrefix(out.Body.String(), header) || !strings.Contains(out.Header().Get("Content-Disposition"), "opening-balances-"+step+"-template.csv") {
			t.Errorf("template %s: %s %s", step, out.Header(), out.Body.String())
		}
	}
	env.doJSON(http.MethodGet, openingPath+"/templates/unknown", "", env.ownerTok, http.StatusNotFound)
	env.doJSON(http.MethodGet, "/juniper-co/opening-balances/payables", "", "", http.StatusOK)
	if got := openingView(t, env, "").AsOf; got != fmt.Sprintf("%d-12-31", time.Now().UTC().Year()-1) {
		t.Fatalf("default as-of date = %s", got)
	}
	for _, name := range []string{access.CollectionOpeningBalanceRows, access.CollectionOpeningBalanceStates} {
		col, err := env.app.FindCollectionByNameOrId(name)
		if err != nil {
			t.Fatal(err)
		}
		if col.ListRule != nil || col.ViewRule != nil || col.CreateRule != nil || col.UpdateRule != nil || col.DeleteRule != nil {
			t.Fatalf("%s exposes native API rules", name)
		}
	}
}

func TestOpeningBalancesPostingAndReconciliation(t *testing.T) {
	env := newOpeningBalanceEnv(t)
	bank := env.insertAccount(env.company, 9100, "1000", "Checking", "asset", "bank", "debit", "")
	obe := env.insertAccount(env.company, 9101, "3000", "Opening Balance Equity", "equity", "equity", "credit", "")
	ar := env.insertAccount(env.company, 9102, "1100", "Accounts Receivable", "asset", "accounts_receivable", "debit", "")
	ap := env.insertAccount(env.company, 9103, "2000", "Accounts Payable", "liability", "accounts_payable", "credit", "")
	for _, account := range []*core.Record{ar, ap} {
		account.Set("is_system", true)
		if err := env.app.Save(account); err != nil {
			t.Fatal(err)
		}
	}
	customer := env.saveRecord(ledger.CollectionContacts, map[string]any{"company": env.company.Id, "public_id": 9401, "display_name": "Customer", "is_customer": true, "is_active": true})
	vendor := env.saveRecord(ledger.CollectionContacts, map[string]any{"company": env.company.Id, "public_id": 9402, "display_name": "Vendor", "is_vendor": true, "is_active": true})
	post := func(step, body string, status int) {
		t.Helper()
		env.doJSON(http.MethodPost, openingPath+step, body, env.ownerTok, status)
	}
	post("", `{"action":"save","as_of_date":"2026-06-30"}`, 204)
	env.postEntry(env.company, "2026-05-01", 9100, 9101, 200, "Existing activity")
	post("/trial-balance", `{"action":"save","id":9100,"debit_cents":10000}`, 204)
	first := openingView(t, env, "/trial-balance")
	if first.JournalID == 0 || first.Dirty {
		t.Fatalf("initial journal = %+v", first)
	}
	post("/trial-balance", `{"action":"save","id":9102,"debit_cents":850}`, 204)
	post("/trial-balance", `{"action":"save","id":9103,"credit_cents":175}`, 204)
	post("/trial-balance", `{"action":"save","id":9100,"debit_cents":2,"credit_cents":1}`, 400)
	post("/receivables", `{"action":"save","id":9401,"amount_cents":850,"number":"OLD-INV"}`, 204)
	post("/payables", `{"action":"save","id":9402,"amount_cents":175,"number":"OLD-BILL"}`, 204)
	invoice := findOpeningTestDoc(t, env, ledger.CollectionInvoices, "contact", customer.Id)
	bill := findOpeningTestDoc(t, env, ledger.CollectionBills, "contact", vendor.Id)
	assertOpeningJournal(t, env, invoice.GetString("journal_entry"), map[string]int64{ar.Id: 850, obe.Id: -850})
	assertOpeningJournal(t, env, bill.GetString("journal_entry"), map[string]int64{ap.Id: -175, obe.Id: 175})
	post("/receivables", `{"action":"save","id":9401,"amount_cents":900,"number":"RENAMED"}`, 204)
	reposted := findOpeningTestDoc(t, env, ledger.CollectionInvoices, "contact", customer.Id)
	if reposted.Id != invoice.Id || reposted.GetString("journal_entry") != invoice.GetString("journal_entry") || reposted.GetString("invoice_no") != "RENAMED" {
		t.Fatalf("invoice did not repost in place: %v", reposted)
	}
	post("/receivables", `{"action":"save","id":9401,"amount_cents":-250,"number":"OLD-CREDIT"}`, 204)
	post("/payables", `{"action":"save","id":9402,"amount_cents":-300,"number":"VC-1"}`, 204)
	memo := findOpeningTestDoc(t, env, ledger.CollectionCreditMemos, "contact", customer.Id)
	credit := findOpeningTestDoc(t, env, ledger.CollectionVendorCredits, "contact", vendor.Id)
	assertOpeningJournal(t, env, memo.GetString("journal_entry"), map[string]int64{ar.Id: -250, obe.Id: 250})
	assertOpeningJournal(t, env, credit.GetString("journal_entry"), map[string]int64{ap.Id: 300, obe.Id: -300})
	post("/cheques", `{"action":"save","bank_id":9100,"amount_cents":2000,"number":"50","date":"2026-06-15","name":"Office"}`, 204)
	post("/deposits", `{"action":"save","bank_id":9100,"amount_cents":500,"date":"2026-06-29","name":"Cash sales"}`, 204)
	deposit := findOpeningTestDoc(t, env, ledger.CollectionDeposits, "bank_account", bank.Id)
	cheque := findOpeningTestDoc(t, env, ledger.CollectionCheques, "bank_account", bank.Id)
	assertOpeningJournal(t, env, deposit.GetString("journal_entry"), map[string]int64{bank.Id: 500, obe.Id: -500})
	assertOpeningJournal(t, env, cheque.GetString("journal_entry"), map[string]int64{bank.Id: -2000, obe.Id: 2000})
	post("/deposits", fmt.Sprintf(`{"action":"save","id":%d,"bank_id":9100,"amount_cents":700,"date":"2026-06-29","name":"Revised cash sales"}`, deposit.GetInt64("public_id")), 204)
	post("/cheques", fmt.Sprintf(`{"action":"save","id":%d,"bank_id":9100,"amount_cents":2500,"number":"50","date":"2026-06-15","name":"Office"}`, cheque.GetInt64("public_id")), 204)
	state := findOpeningTestDoc(t, env, access.CollectionOpeningBalanceStates, "company", env.company.Id)
	view := openingView(t, env, "")
	if view.JournalID != first.JournalID || view.Dirty || view.ReceivablesDetail != -250 || view.PayablesDetail != -300 ||
		len(view.Items) != 2 || view.Items[0].Amount != 2500 || view.Items[1].Amount != 700 || view.Items[1].Name != "Revised cash sales" {
		t.Fatalf("reload = %+v", view)
	}
	// Laravel oracle: target minus existing activity, plus outstanding check,
	// minus deposit in transit: 10000 - 200 + 2500 - 700 = 11600.
	assertOpeningJournal(t, env, state.GetString("journal_entry"), map[string]int64{bank.Id: 11600, obe.Id: -11600})
	begin := env.doJSON(http.MethodPost, web.APIPrefix+"/companies/juniper-co/bank-reconciliations", `{"account_id":9100,"statement_date":"2026-07-01","ending_balance_cents":11800}`, env.ownerTok, http.StatusCreated)
	var session web.BankReconciliationSession
	if err := json.Unmarshal(begin.Body.Bytes(), &session); err != nil {
		t.Fatal(err)
	}
	maintainedLine := env.lineIDsForEntry(env.company.Id, first.JournalID)[9100]
	if len(session.Payments) != 1 || len(session.Deposits) != 3 || !strings.Contains(begin.Body.String(), fmt.Sprintf(`"marked_line_ids":[%d]`, maintainedLine)) {
		t.Fatalf("first reconciliation did not expose outstanding items and auto-mark just the opening line: %s", begin.Body.String())
	}
	recPath := fmt.Sprintf("%s/companies/juniper-co/bank-reconciliations/%d", web.APIPrefix, session.ID)
	existingLine := env.lineIDsForEntry(env.company.Id, envJournalPublicID(t, env, "Existing activity"))[9100]
	env.doJSON(http.MethodPost, recPath+"/actions/toggle-mark", fmt.Sprintf(`{"line_id":%d}`, existingLine), env.ownerTok, 200)
	env.doJSON(http.MethodPost, recPath+"/actions/complete", "", env.ownerTok, 200)
	post("/trial-balance", `{"action":"save","id":9100,"debit_cents":10001}`, 204)
	if held := openingView(t, env, ""); !held.Dirty || !strings.Contains(held.ApplyError, "reconciled") {
		t.Fatalf("completed reconciliation did not hold the draft: %+v", held)
	}
	if _, err := env.service.V1DeleteOrVoidJournalEntry(context.Background(), env.actor, env.company.Id, ledger.V1JournalActionInput{EntryID: first.JournalID}); err == nil {
		t.Fatal("ordinary journal command voided the maintained journal")
	}

	// An ordinary banking editor and the opening workspace share one lease.
	editor, editorToken := env.createStaffMember(env.company, "Bank editor", "opening-bank-editor@example.test", auth.RoleCustom, []string{"banking"})
	manager := editlock.New(env.policy, nil)
	lease, err := manager.Acquire(env.app, editor.Id, env.company.Id, editlock.ResourceCheques, cheque.Id, false)
	if err != nil || !lease.Acquired {
		t.Fatalf("acquire check lease: %+v %v", lease, err)
	}
	itemPath := fmt.Sprintf("%s/companies/juniper-co/cheques/%d", web.APIPrefix, cheque.GetInt64("public_id"))
	env.doJSON(http.MethodGet, itemPath, "", editorToken, 200)
	post("/cheques", fmt.Sprintf(`{"action":"remove","id":%d}`, cheque.GetInt64("public_id")), 423)
	env.doJSON(http.MethodDelete, itemPath, "", env.ownerTok, 423)
	if err := manager.Release(env.app, editor.Id, lease.Token); err != nil {
		t.Fatal(err)
	}
	line := findOpeningTestDoc(t, env, ledger.CollectionJournalLines, "journal_entry", cheque.GetString("journal_entry"))
	line.Set("cleared_at", time.Now().UTC())
	if err := env.app.Save(line); err != nil {
		t.Fatal(err)
	}
	post("/cheques", fmt.Sprintf(`{"action":"remove","id":%d}`, cheque.GetInt64("public_id")), 409)
	env.doJSON(http.MethodDelete, itemPath, "", env.ownerTok, 409)

	post("/payables", `{"action":"save","id":9402,"amount_cents":0}`, 204)
	post("/receivables", `{"action":"save","id":9401,"amount_cents":0}`, 204)
	report, err := audit.Verify(env.app, env.company.Id)
	if err != nil || !report.OK {
		t.Fatalf("audit verification: %+v %v", report, err)
	}
}

func envJournalPublicID(t *testing.T, env *bankRecTestEnv, memo string) int64 {
	t.Helper()
	return findOpeningTestDoc(t, env, ledger.CollectionJournalEntries, "memo", memo).GetInt64("public_id")
}

func findOpeningTestDoc(t *testing.T, env *bankRecTestEnv, collection, filterField, filterValue string) *core.Record {
	t.Helper()
	rec, err := env.app.FindFirstRecordByFilter(collection, "company = {:company} && "+filterField+" = {:value}", dbx.Params{
		"company": env.company.Id, "value": filterValue,
	})
	if err != nil {
		t.Fatal(err)
	}
	return rec
}

func assertOpeningJournal(t *testing.T, env *bankRecTestEnv, journal string, want map[string]int64) {
	t.Helper()
	rows, err := env.app.FindRecordsByFilter(ledger.CollectionJournalLines, "company = {:company} && journal_entry = {:entry}", "", 0, 0, dbx.Params{"company": env.company.Id, "entry": journal})
	if err != nil {
		t.Fatal(err)
	}
	got := make(map[string]int64)
	for _, row := range rows {
		got[row.GetString("account")] += row.GetInt64("debit_cents") - row.GetInt64("credit_cents")
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("journal %s = %v, want %v", journal, got, want)
	}
}

func TestOpeningBalancesConcurrentSavesLockAndImportRollback(t *testing.T) {
	env := newOpeningBalanceEnv(t)
	env.insertAccount(env.company, 9200, "1000", "Checking", "asset", "bank", "debit", "")
	env.insertAccount(env.company, 9201, "3000", "Opening Balance Equity", "equity", "equity", "credit", "")
	env.insertAccount(env.company, 9202, "1500", "Furniture", "asset", "fixed_asset", "debit", "")
	other := env.saveRecord("companies", map[string]any{"name": "Other", "slug": "other-opening", "active": true, "currency_code": "USD", "timezone": "UTC", "fiscal_year_start_month": 1, "setup_completed_at": time.Now().UTC()})
	env.insertAccount(other, 9203, "1600", "Other tenant", "asset", "current_asset", "debit", "")
	env.doJSON(http.MethodPost, openingPath+"/trial-balance", `{"action":"save","id":9203,"debit_cents":100}`, env.ownerTok, 400)
	env.doJSON(http.MethodGet, web.APIPrefix+"/companies/other-opening/opening-balances", "", env.ownerTok, http.StatusNotFound)
	env.doJSON(http.MethodPost, openingPath, `{"action":"save","as_of_date":"2026-06-30"}`, env.ownerTok, 204)
	var group sync.WaitGroup
	errs := make(chan error, 12)
	for i := 0; i < 12; i++ {
		group.Add(1)
		go func() {
			defer group.Done()
			errs <- env.service.SaveOpeningBalance(context.Background(), env.actor, env.company.Id, "trial-balance", ledger.OpeningBalanceCommand{Action: "save", ID: 9200, Debit: 500})
		}()
	}
	group.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	first := openingView(t, env, "")
	entries, err := env.app.FindRecordsByFilter(ledger.CollectionJournalEntries, "company = {:company} && source_kind = 'opening_balance'", "", 0, 0, dbx.Params{"company": env.company.Id})
	if err != nil || len(entries) != 1 || entries[0].GetInt("revision") != 1 {
		t.Fatalf("repeated apply wrote journals: %v %v", entries, err)
	}
	invalid := "account_code,debit,credit\n1500,25,\nBOGUS,30,\n"
	result := openingImport(t, env, openingPath+"/import/trial_balance/commit", env.ownerTok, invalid, 200)
	if len(result.Errors) != 1 || !reflect.DeepEqual(first, openingView(t, env, "")) {
		t.Fatalf("invalid CSV changed the workspace: %+v", result)
	}
	// Trial balance imports replace targets; a missing column is optional.
	result = openingImport(t, env, openingPath+"/import/trial_balance/commit", env.ownerTok, "account_code,debit\n1500,25\n", 200)
	view := openingView(t, env, "/trial-balance")
	if len(result.Errors) != 0 || view.JournalID != first.JournalID || view.Accounts[0].Target || !view.Accounts[1].Target {
		t.Fatalf("target replacement: %+v %+v", result, view)
	}
	env.doJSON(http.MethodPost, openingPath, `{"action":"finalize"}`, env.ownerTok, 204)
	env.doJSON(http.MethodPost, openingPath+"/trial-balance", `{"action":"save","id":9200,"debit_cents":500}`, env.ownerTok, 409)
	openingImport(t, env, openingPath+"/import/trial_balance/commit", env.ownerTok, "account_code,debit\n1000,1", 409)
	fresh, err := env.app.FindRecordById("companies", env.company.Id)
	if err != nil || fresh.GetString("lock_date") != "2026-06-30" {
		t.Fatalf("finalize lock: %v %v", fresh, err)
	}
	fresh.Set("lock_date", "2026-07-31")
	if err := env.app.Save(fresh); err != nil {
		t.Fatal(err)
	}
	env.doJSON(http.MethodPost, openingPath, `{"action":"reopen"}`, env.ownerTok, 204)
	env.doJSON(http.MethodPost, openingPath+"/trial-balance", `{"action":"save","id":9202,"debit_cents":3000}`, env.ownerTok, 204)
	blocked := openingView(t, env, "/trial-balance")
	if blocked.ApplyError == "" || !blocked.Dirty || blocked.Accounts[1].Actual != 2500 || blocked.Accounts[1].Debit != 3000 {
		t.Fatalf("period lock should preserve the staged target: %+v", blocked)
	}
	fresh, err = env.app.FindRecordById("companies", env.company.Id)
	if err != nil || fresh.GetString("lock_date") != "2026-07-31" {
		t.Fatalf("reopen changed an independent lock: %v %v", fresh, err)
	}
	fresh.Set("lock_date", "")
	if err := env.app.Save(fresh); err != nil {
		t.Fatal(err)
	}
	env.doJSON(http.MethodPost, openingPath, `{"action":"retry"}`, env.ownerTok, 204)
	retried := openingView(t, env, "")
	if retried.ApplyError != "" || retried.Dirty || retried.Accounts[1].Actual != 3000 {
		t.Fatalf("retry did not apply the target: %+v", retried)
	}
	if _, err := env.service.CommitQuickBooksTrialBalance(context.Background(), env.actor, env.company.Id, "2026-06-30", []ledger.QuickBooksTrialBalanceRow{{AccountCode: "1500", DebitCents: 3000}}); err == nil {
		t.Fatal("QuickBooks duplicated manual opening targets")
	}
	addNeighbour(t, env.app, env.company)
	if after := openingView(t, env, ""); !reflect.DeepEqual(retried, after) {
		t.Fatalf("neighbor changed opening balances: before=%+v after=%+v", retried, after)
	}
}

func TestOpeningBalancesForeignContactsAndAppliedPayments(t *testing.T) {
	env := newOpeningBalanceEnv(t)
	env.insertAccount(env.company, 9100, "1000", "Checking", "asset", "bank", "debit", "")
	obe := env.insertAccount(env.company, 9101, "3000", "Opening Balance Net Assets", "equity", "equity", "credit", "")
	ar := env.insertAccount(env.company, 9102, "1100", "Accounts Receivable", "asset", "accounts_receivable", "debit", "")
	ap := env.insertAccount(env.company, 9103, "2000", "Accounts Payable", "liability", "accounts_payable", "credit", "")
	for _, account := range []*core.Record{ar, ap} {
		account.Set("is_system", true)
		if err := env.app.Save(account); err != nil {
			t.Fatal(err)
		}
	}
	ctx := context.Background()
	fx, err := env.service.EnableCompanyCurrency(ctx, env.actor, env.company.Id, "CAD")
	if err != nil {
		t.Fatal(err)
	}
	seed := func(rate string) {
		t.Helper()
		_, err := ledger.UpsertExchangeRate(env.app, ledger.ExchangeRateWriteInput{
			CompanyID: env.company.Id, BaseCode: "CAD", QuoteCode: "USD", Rate: rate, RateDate: "2026-06-30", Source: ledger.ExchangeRateSourceManual,
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	foreign := env.saveRecord(ledger.CollectionContacts, map[string]any{"company": env.company.Id, "public_id": 9401, "display_name": "Foreign customer", "currency_code": "CAD", "is_customer": true, "is_vendor": true, "is_active": true})
	home := env.saveRecord(ledger.CollectionContacts, map[string]any{"company": env.company.Id, "public_id": 9402, "display_name": "Home customer", "is_customer": true, "is_active": true})
	env.doJSON(http.MethodPost, openingPath, `{"action":"save","as_of_date":"2026-06-30"}`, env.ownerTok, 204)
	preview := openingImport(t, env, openingPath+"/import/customer_balances/preview", env.ownerTok, `customer_display_name,balance,document_no
Foreign customer,10.005,CAD-099X
`, 200)
	if len(preview.Errors) != 0 || len(preview.Rows) != 1 || preview.Rows[0].Amount != 1001 {
		t.Fatalf("foreign preview and decimal rounding: %+v", preview)
	}
	// The valid home-currency row runs first. The later row has no locked rate.
	aborted := openingImport(t, env, openingPath+"/import/customer_balances/commit", env.ownerTok,
		`customer_display_name,balance
Home customer,20
Foreign customer,10
`, 200)
	if len(aborted.Errors) != 1 || openingView(t, env, "").ReceivablesDetail != 0 {
		t.Fatalf("posting failure partially imported rows: %+v", aborted)
	}
	seed("1.5")
	result := openingImport(t, env, openingPath+"/import/customer_balances/commit", env.ownerTok, `customer_display_name,balance,document_no
Foreign customer,10,CAD-099X
Home customer,20,
`, 200)
	if len(result.Errors) != 0 {
		t.Fatalf("foreign import: %+v", result)
	}
	invoice := findOpeningTestDoc(t, env, ledger.CollectionInvoices, "contact", foreign.Id)
	homeInvoice := findOpeningTestDoc(t, env, ledger.CollectionInvoices, "contact", home.Id)
	if homeInvoice.GetString("invoice_no") != "CAD-100X" {
		t.Fatalf("automatic number did not keep the custom format: %s", homeInvoice.GetString("invoice_no"))
	}
	fxAR := findOpeningTestDoc(t, env, ledger.CollectionAccounts, "public_id", fmt.Sprint(fx.ARAccountID))
	fxAP := findOpeningTestDoc(t, env, ledger.CollectionAccounts, "public_id", fmt.Sprint(fx.APAccountID))
	assertOpeningJournal(t, env, invoice.GetString("journal_entry"), map[string]int64{fxAR.Id: 1500, obe.Id: -1500})
	env.doJSON(http.MethodPost, openingPath+"/payables", `{"action":"save","id":9401,"amount_cents":-700}`, env.ownerTok, 204)
	credit := findOpeningTestDoc(t, env, ledger.CollectionVendorCredits, "contact", foreign.Id)
	assertOpeningJournal(t, env, credit.GetString("journal_entry"), map[string]int64{fxAP.Id: 1050, obe.Id: -1050})
	seed("1.7")
	env.doJSON(http.MethodPost, openingPath+"/receivables", `{"action":"save","id":9401,"amount_cents":1200}`, env.ownerTok, 204)
	assertOpeningJournal(t, env, invoice.GetString("journal_entry"), map[string]int64{fxAR.Id: 1800, obe.Id: -1800})
	homeID := homeInvoice.GetInt64("public_id")
	receipt, err := env.service.SaveCustomerReceipt(ctx, env.actor, env.company.Id, ledger.CustomerReceiptInput{
		ContactID: 9402, ReceiptDate: "2026-07-01", DepositToAccountID: 9100, AmountCents: 800,
		Applications: []ledger.ReceiptApplicationInput{{InvoiceID: homeID, AmountCents: 800}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := env.service.PostCustomerReceipt(ctx, env.actor, env.company.Id, receipt.ID); err != nil {
		t.Fatal(err)
	}
	env.doJSON(http.MethodPost, openingPath+"/receivables", `{"action":"save","id":9402,"amount_cents":2500}`, env.ownerTok, 409)
	env.doJSON(http.MethodPost, openingPath+"/receivables", `{"action":"save","id":9402,"amount_cents":-10}`, env.ownerTok, 409)
	if integrity, err := ledger.CheckIntegrity(ctx, env.app, env.company.Id); err != nil || !integrity.OK {
		t.Fatalf("ledger integrity: %+v %v", integrity, err)
	}
}

func TestOpeningBalancesReusesQuickBooksActivity(t *testing.T) {
	env := newOpeningBalanceEnv(t)
	bank := env.insertAccount(env.company, 9200, "1000", "Checking", "asset", "bank", "debit", "")
	obe := env.insertAccount(env.company, 9201, "3000", "Opening Balance Equity", "equity", "equity", "credit", "")
	result, err := env.service.CommitQuickBooksTrialBalance(context.Background(), env.actor, env.company.Id, "2026-06-30",
		[]ledger.QuickBooksTrialBalanceRow{{AccountCode: "1000", DebitCents: 5000}})
	if err != nil || len(result.CreatedIDs) != 1 {
		t.Fatalf("QuickBooks trial balance: %+v %v", result, err)
	}
	env.doJSON(http.MethodPost, openingPath, `{"action":"save","as_of_date":"2026-06-29"}`, env.ownerTok, 204)
	env.doJSON(http.MethodPost, openingPath+"/trial-balance", `{"action":"save","id":9200,"debit_cents":5000}`, env.ownerTok, 409)
	env.doJSON(http.MethodPost, openingPath, `{"action":"save","as_of_date":"2026-06-30"}`, env.ownerTok, 204)
	env.doJSON(http.MethodPost, openingPath+"/trial-balance", `{"action":"save","id":9200,"debit_cents":5000}`, env.ownerTok, 204)
	view := openingView(t, env, "")
	if view.JournalID != 0 || view.Accounts[0].Actual != 5000 {
		t.Fatalf("matching manual target duplicated the imported journal: %+v", view)
	}
	env.doJSON(http.MethodPost, openingPath+"/trial-balance", `{"action":"save","id":9200,"debit_cents":6000}`, env.ownerTok, 204)
	state := findOpeningTestDoc(t, env, access.CollectionOpeningBalanceStates, "company", env.company.Id)
	assertOpeningJournal(t, env, state.GetString("journal_entry"), map[string]int64{bank.Id: 1000, obe.Id: -1000})
}

func TestOpeningBalancesInventoryAndAssets(t *testing.T) {
	env := newOpeningBalanceEnv(t)
	inventory := env.insertAccount(env.company, 9200, "1400", "Inventory Asset", "asset", "inventory", "debit", "")
	obe := env.insertAccount(env.company, 9201, "3000", "Opening Balance Equity", "equity", "equity", "credit", "")
	asset := env.insertAccount(env.company, 9202, "1500", "Equipment", "asset", "fixed_asset", "debit", "")
	accum := env.insertAccount(env.company, 9203, "1510", "Accumulated depreciation", "asset", "fixed_asset", "credit", "")
	item := env.saveRecord(ledger.CollectionItems, map[string]any{
		"company": env.company.Id, "public_id": 9500, "sku": "PART-1", "name": "Tracked part", "type": "inventory",
		"track_inventory": true, "inventory_asset_account": inventory.Id, "qty_on_hand": "0", "is_active": true,
	})
	env.doJSON(http.MethodPost, openingPath, `{"action":"save","as_of_date":"2026-06-30"}`, env.ownerTok, 204)
	env.doJSON(http.MethodPost, openingPath+"/trial-balance", `{"action":"save","id":9202,"debit_cents":30000}`, env.ownerTok, 204)
	result := openingImport(t, env, openingPath+"/import/inventory/commit", env.ownerTok, "sku,qty_on_hand,unit_cost\nPART-1,3,2.00\n", 200)
	if len(result.Errors) != 0 {
		t.Fatalf("inventory import: %+v", result)
	}
	layer := findOpeningTestDoc(t, env, ledger.CollectionStockLayers, "item", item.Id)
	movement := findOpeningTestDoc(t, env, ledger.CollectionStockMovements, "item", item.Id)
	adjustment := findOpeningTestDoc(t, env, ledger.CollectionStockAdjustments, "id", movement.GetString("source_id"))
	if layer.GetString("qty_remaining") != "3" || adjustment.GetString("status") != "posted" {
		t.Fatalf("inventory opening layer and adjustment: %v %v", layer, adjustment)
	}
	assertOpeningJournal(t, env, adjustment.GetString("journal_entry"), map[string]int64{inventory.Id: 600, obe.Id: -600})
	duplicate, err := env.service.CommitQuickBooksInventoryOpening(context.Background(), env.actor, env.company.Id, "2026-06-30",
		quickbooks.InventoryOpeningFile{Rows: []quickbooks.InventoryOpeningRow{{SKU: "PART-1", QtyOnHand: "3", UnitCostCents: 200, HasUnitCost: true}}})
	if err != nil || len(duplicate.Errors) != 1 || len(duplicate.CreatedIDs) != 0 {
		t.Fatalf("QuickBooks imported the same opening inventory: %+v %v", duplicate, err)
	}
	result = openingImport(t, env, openingPath+"/import/fixed_assets/commit", env.ownerTok,
		"asset_no,name,asset_account_code,acquired_date,cost,accum_depreciation_account_code,accumulated_depreciation_to_date\nFA-1,Equipment,1500,2025-01-10,500.00,1510,50.00\n", 200)
	if len(result.Errors) != 0 {
		t.Fatalf("fixed asset import: %+v", result)
	}
	fixed := findOpeningTestDoc(t, env, ledger.CollectionAssets, "asset_no", "FA-1")
	assertOpeningJournal(t, env, fixed.GetString("opening_journal_entry"), map[string]int64{asset.Id: 50000, accum.Id: -5000, obe.Id: -45000})
	state := findOpeningTestDoc(t, env, access.CollectionOpeningBalanceStates, "company", env.company.Id)
	assertOpeningJournal(t, env, state.GetString("journal_entry"), map[string]int64{asset.Id: -20000, obe.Id: 20000})
}
