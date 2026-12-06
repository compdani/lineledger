package postingtest

import (
	"bytes"
	"context"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/pocketbase/apis"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/audit"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/ledger"
	"github.com/compdani/lineledger/internal/web"
	_ "github.com/compdani/lineledger/migrations"
)

func TestQuickBooksSubledgerRoutesOpeningPipelineAuthAndDuplicateRollback(t *testing.T) {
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
	if err := access.ValidateSchema(app); err != nil {
		t.Fatalf("ValidateSchema: %v", err)
	}

	router, err := apis.NewRouter(app)
	if err != nil {
		t.Fatal(err)
	}
	service := ledger.NewService(app, policy)
	web.RegisterQuickBooksChart(router, policy, service)
	web.RegisterQuickBooksControlAccounts(router, policy, service)
	web.RegisterQuickBooksTrialBalance(router, policy, service)
	web.RegisterQuickBooksWizard(router, policy, service)
	web.RegisterQuickBooksSubledgers(router, policy, service)
	mux, err := router.BuildMux()
	if err != nil {
		t.Fatal(err)
	}

	company := saveJournalRouteRecord(t, app, "companies", map[string]any{
		"name": "Opening Co", "slug": "opening-co", "active": true,
		"currency_code": "CAD", "timezone": "UTC", "fiscal_year_start_month": 1,
		"setup_completed_at": time.Now().UTC(),
	})
	otherCompany := saveJournalRouteRecord(t, app, "companies", map[string]any{
		"name": "Other Co", "slug": "other-co", "active": true,
		"currency_code": "CAD", "timezone": "UTC", "fiscal_year_start_month": 1,
		"setup_completed_at": time.Now().UTC(),
	})
	staff := saveJournalRouteRecord(t, app, "users", map[string]any{
		"name": "Opening Owner", "email": "opening-owner@example.test", "password": "Example!12345",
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

	// Seed the baseline chart accounts needed by the opening-balance oracle fixtures.
	seededAccounts := []struct {
		code, name, typ, subtype, normal string
		isSystem                         bool
		pubID                            int64
	}{
		{"1000", "Chequing", "asset", "bank", "debit", false, 9100},
		{"1100", "Accounts Receivable", "asset", "accounts_receivable", "debit", true, 9101},
		{"1200", "Undeposited Funds", "asset", "undeposited_funds", "debit", true, 9102},
		{"1300", "Prepaid Expenses", "asset", "current_asset", "debit", false, 9103},
		{"1400", "Inventory Asset", "asset", "inventory", "debit", true, 9104},
		{"1500", "Office Equipment", "asset", "fixed_asset", "debit", false, 9105},
		{"1510", "Accumulated Depreciation", "asset", "fixed_asset", "debit", false, 9106},
		{"2000", "Accounts Payable", "liability", "accounts_payable", "credit", true, 9107},
		{"2100", "Credit Card", "liability", "credit_card", "credit", false, 9108},
		{"3000", "Opening Balance Equity", "equity", "equity", "credit", false, 9109},
		{"3900", "Retained Earnings", "equity", "retained_earnings", "credit", true, 9110},
		{"4000", "Sales", "income", "income", "credit", false, 9111},
		{"4100", "Services", "income", "income", "credit", false, 9112},
		{"4900", "Other Income", "income", "other_income", "credit", false, 9113},
		{"5000", "Cost of Goods Sold", "expense", "cost_of_goods_sold", "debit", true, 9114},
		{"6040", "Office Supplies", "expense", "expense", "debit", false, 9115},
		{"6900", "Depreciation Expense", "expense", "other_expense", "debit", false, 9116},
	}
	for _, a := range seededAccounts {
		saveJournalRouteRecord(t, app, ledger.CollectionAccounts, map[string]any{
			"public_id": a.pubID, "company": company.Id, "code": a.code, "name": a.name,
			"type": a.typ, "subtype": a.subtype, "normal_balance": a.normal,
			"is_active": true, "is_system": a.isSystem, "balance_cents": 0,
		})
	}

	readFixture := func(name string) []byte {
		t.Helper()
		b, err := os.ReadFile(filepath.Join("..", "..", "..", "migration", "oracles", "fixtures", "quickbooks", "opening-balance", name))
		if err != nil {
			t.Fatalf("read fixture %s: %v", name, err)
		}
		return b
	}

	postMultipart := func(path, authToken, filename string, payload []byte, fields map[string]string, wantStatus int) *httptest.ResponseRecorder {
		t.Helper()
		var body bytes.Buffer
		w := multipart.NewWriter(&body)
		for k, v := range fields {
			if err := w.WriteField(k, v); err != nil {
				t.Fatal(err)
			}
		}
		part, err := w.CreateFormFile("file", filename)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := part.Write(payload); err != nil {
			t.Fatal(err)
		}
		_ = w.Close()

		req := httptest.NewRequest(http.MethodPost, path, &body)
		req.Header.Set("Content-Type", w.FormDataContentType())
		if authToken != "" {
			req.Header.Set("Authorization", "Bearer "+authToken)
		}
		res := httptest.NewRecorder()
		mux.ServeHTTP(res, req)
		if res.Code != wantStatus {
			t.Fatalf("POST %s: status=%d want %d; body=%s", path, res.Code, wantStatus, res.Body)
		}
		return res
	}

	const base = web.APIPrefix + "/companies/opening-co/import-from-quickbooks"
	const otherBase = web.APIPrefix + "/companies/" + "other-co" + "/import-from-quickbooks"
	_ = otherCompany

	// Anonymous and cross-tenant requests denied.
	postMultipart(base+"/customers/preview", "", "customers.csv", readFixture("customers.csv"), nil, http.StatusUnauthorized)
	postMultipart(otherBase+"/customers/preview", token, "customers.csv", readFixture("customers.csv"), nil, http.StatusNotFound)

	// Start opening-balance run with conversion_date=2026-07-31 so date-aware routes can fall back to run settings.
	startReq := httptest.NewRequest(http.MethodGet, base+"/run?mode=opening_balance&conversion_date=2026-07-31", nil)
	startReq.Header.Set("Authorization", "Bearer "+token)
	startRes := httptest.NewRecorder()
	mux.ServeHTTP(startRes, startReq)
	if startRes.Code != http.StatusOK {
		t.Fatalf("start run: %d %s", startRes.Code, startRes.Body)
	}

	// 1. Chart of accounts commit.
	postMultipart(base+"/chart/commit", token, "accounts.csv", readFixture("accounts.csv"), nil, http.StatusOK)

	// 2. Customers & Vendors preview + commit.
	custPreviewRes := postMultipart(base+"/customers/preview", token, "customers.csv", readFixture("customers.csv"), nil, http.StatusOK)
	var custPreview ledger.QuickBooksContactsResult
	if err := json.Unmarshal(custPreviewRes.Body.Bytes(), &custPreview); err != nil || !custPreview.DryRun || !custPreview.OK() {
		t.Fatalf("customers preview = %+v, err=%v", custPreview, err)
	}
	custCommitRes := postMultipart(base+"/customers/commit", token, "customers.csv", readFixture("customers.csv"), nil, http.StatusOK)
	var custCommit ledger.QuickBooksContactsResult
	if err := json.Unmarshal(custCommitRes.Body.Bytes(), &custCommit); err != nil || !custCommit.OK() || custCommit.Summary.Created != 4 {
		t.Fatalf("customers commit = %+v, err=%v", custCommit, err)
	}

	vendCommitRes := postMultipart(base+"/vendors/commit", token, "vendors.csv", readFixture("vendors.csv"), nil, http.StatusOK)
	var vendCommit ledger.QuickBooksContactsResult
	if err := json.Unmarshal(vendCommitRes.Body.Bytes(), &vendCommit); err != nil || !vendCommit.OK() || vendCommit.Summary.Created != 1 || vendCommit.Summary.Merged != 1 {
		t.Fatalf("vendors commit = %+v, err=%v", vendCommit, err)
	}

	// 3. Items commit.
	itemsRes := postMultipart(base+"/items/commit", token, "items.csv", readFixture("items.csv"), nil, http.StatusOK)
	var itemsCommit ledger.QuickBooksItemsResult
	if err := json.Unmarshal(itemsRes.Body.Bytes(), &itemsCommit); err != nil || !itemsCommit.OK() || itemsCommit.Summary.Created != 2 {
		t.Fatalf("items commit = %+v, err=%v", itemsCommit, err)
	}

	// 4. Open invoices via snake_case path (falling back to run conversion_date).
	invRes := postMultipart(base+"/open_invoices/commit", token, "open-invoices.csv", readFixture("open-invoices.csv"), nil, http.StatusOK)
	var invCommit ledger.QuickBooksOpenInvoicesResult
	if err := json.Unmarshal(invRes.Body.Bytes(), &invCommit); err != nil || !invCommit.OK() || invCommit.Summary.Created != 2 || invCommit.Summary.TotalARCents != 195000 {
		t.Fatalf("open invoices commit = %+v, err=%v", invCommit, err)
	}

	// Re-submitting duplicate open invoices via kebab-case alias aborts & rolls back cleanly.
	dupInvRes := postMultipart(base+"/open-invoices/commit", token, "open-invoices.csv", readFixture("open-invoices.csv"), nil, http.StatusOK)
	var dupInv ledger.QuickBooksOpenInvoicesResult
	if err := json.Unmarshal(dupInvRes.Body.Bytes(), &dupInv); err != nil || dupInv.OK() || dupInv.Summary.Created != 0 {
		t.Fatalf("duplicate open invoices should abort with created=0, got %+v err=%v", dupInv, err)
	}

	// 5. Open bills, inventory opening, fixed assets, trial balance.
	billRes := postMultipart(base+"/open_bills/commit", token, "open-bills.csv", readFixture("open-bills.csv"), nil, http.StatusOK)
	var billCommit ledger.QuickBooksOpenBillsResult
	if err := json.Unmarshal(billRes.Body.Bytes(), &billCommit); err != nil || !billCommit.OK() || billCommit.Summary.Created != 2 || billCommit.Summary.TotalAPCents != 132500 {
		t.Fatalf("open bills commit = %+v, err=%v", billCommit, err)
	}

	invnRes := postMultipart(base+"/inventory_opening_balance/commit", token, "inventory-opening.csv", readFixture("inventory-opening.csv"), nil, http.StatusOK)
	var invnCommit ledger.QuickBooksInventoryOpeningResult
	if err := json.Unmarshal(invnRes.Body.Bytes(), &invnCommit); err != nil || !invnCommit.OK() || invnCommit.Summary.Accepted != 1 || invnCommit.Summary.TotalValueCents != 31250 {
		t.Fatalf("inventory commit = %+v, err=%v", invnCommit, err)
	}

	assetRes := postMultipart(base+"/fixed_assets/commit", token, "fixed-assets.csv", readFixture("fixed-assets.csv"), nil, http.StatusOK)
	var assetCommit ledger.QuickBooksFixedAssetsResult
	if err := json.Unmarshal(assetRes.Body.Bytes(), &assetCommit); err != nil || !assetCommit.OK() || assetCommit.Summary.Accepted != 1 || assetCommit.Summary.TotalCostCents != 2800000 {
		t.Fatalf("fixed assets commit = %+v, err=%v", assetCommit, err)
	}

	tbRes := postMultipart(base+"/trial-balance/commit", token, "trial-balance.csv", readFixture("trial-balance.csv"), map[string]string{
		"conversion_date": "2026-07-31",
	}, http.StatusOK)
	var tbCommit ledger.QuickBooksTrialBalanceResult
	if err := json.Unmarshal(tbRes.Body.Bytes(), &tbCommit); err != nil || !tbCommit.OK() || tbCommit.Summary.Accepted != 6 {
		t.Fatalf("trial balance commit = %+v, err=%v", tbCommit, err)
	}

	// 6. Backfill control contacts endpoint succeeds.
	bfReq := httptest.NewRequest(http.MethodPost, base+"/backfill-control-contacts", nil)
	bfReq.Header.Set("Authorization", "Bearer "+token)
	bfRes := httptest.NewRecorder()
	mux.ServeHTTP(bfRes, bfReq)
	if bfRes.Code != http.StatusOK {
		t.Fatalf("backfill: %d %s", bfRes.Code, bfRes.Body)
	}

	// 7. Finalize run locks through conversion date.
	finReq := httptest.NewRequest(http.MethodPost, base+"/run/finalize", strings.NewReader(`{"lock_books":true}`))
	finReq.Header.Set("Content-Type", "application/json")
	finReq.Header.Set("Authorization", "Bearer "+token)
	finRes := httptest.NewRecorder()
	mux.ServeHTTP(finRes, finReq)
	if finRes.Code != http.StatusOK {
		t.Fatalf("finalize: %d %s", finRes.Code, finRes.Body)
	}

	// Verify ledger integrity and audit chain.
	integrity, err := ledger.CheckIntegrity(context.Background(), app, company.Id)
	if err != nil || !integrity.OK {
		t.Fatalf("integrity = %+v, err=%v", integrity, err)
	}
	auditRep, err := audit.Verify(app, company.Id)
	if err != nil || !auditRep.OK {
		t.Fatalf("audit = %+v, err=%v", auditRep, err)
	}

	// Revoking membership immediately blocks further sub-ledger calls.
	member.Set("active", false)
	if err := app.Save(member); err != nil {
		t.Fatal(err)
	}
	postMultipart(base+"/items/preview", token, "items.csv", readFixture("items.csv"), nil, http.StatusNotFound)
}
