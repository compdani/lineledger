package postingtest

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/apis"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/audit"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/ledger"
	"github.com/compdani/lineledger/internal/web"
	_ "github.com/compdani/lineledger/migrations"
)

func TestBankingAssetsAndStatementsRoutes(t *testing.T) {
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
	web.RegisterBankingAssetsReportsRoutes(router, policy, service)
	mux, err := router.BuildMux()
	if err != nil {
		t.Fatal(err)
	}

	company := saveJournalRouteRecord(t, app, "companies", map[string]any{
		"name": "Bank Co", "slug": "bank-co", "active": true,
		"currency_code": "CAD", "timezone": "UTC", "fiscal_year_start_month": 1,
		"setup_completed_at": time.Now().UTC(),
	})
	staff := saveJournalRouteRecord(t, app, "users", map[string]any{
		"name": "Bank Owner", "email": "bank-owner@example.test", "password": "Example!12345",
		"verified": true, "active": true,
	})
	saveJournalRouteRecord(t, app, "company_members", map[string]any{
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

	for _, a := range []struct {
		pubID                            int64
		code, name, typ, subtype, normal string
		sys                              bool
	}{
		{9801, "1000", "Chequing", "asset", "bank", "debit", false},
		{9802, "1500", "Equipment", "asset", "fixed_asset", "debit", false},
		{9803, "1510", "Accum Dep", "asset", "fixed_asset", "credit", false},
		{9804, "3900", "Retained Earnings", "equity", "retained_earnings", "credit", true},
		{9805, "4000", "Sales", "income", "income", "credit", false},
		{9806, "6900", "Depreciation Expense", "expense", "other_expense", "debit", false},
	} {
		saveJournalRouteRecord(t, app, ledger.CollectionAccounts, map[string]any{
			"public_id": a.pubID, "company": company.Id, "code": a.code, "name": a.name,
			"type": a.typ, "subtype": a.subtype, "normal_balance": a.normal,
			"is_active": true, "is_system": a.sys, "balance_cents": 0,
		})
	}

	doJSON := func(method, path, body, authToken string, want int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if authToken != "" {
			req.Header.Set("Authorization", "Bearer "+authToken)
		}
		res := httptest.NewRecorder()
		mux.ServeHTTP(res, req)
		if res.Code != want {
			t.Fatalf("%s %s: status=%d want %d; body=%s", method, path, res.Code, want, res.Body)
		}
		return res
	}

	const base = web.APIPrefix + "/companies/bank-co"
	doJSON(http.MethodGet, base+"/deposits", "", "", http.StatusUnauthorized)

	// Deposit + Cheque -> Register -> Asset + Depreciation -> P&L + Balance Sheet.
	depRes := doJSON(http.MethodPost, base+"/deposits",
		`{"bank_account_id":9801,"deposit_date":"2026-01-05","lines":[{"account_id":9805,"description":"Sales","amount_cents":50000}]}`,
		token, http.StatusCreated)
	var dep ledger.DepositResult
	if err := json.Unmarshal(depRes.Body.Bytes(), &dep); err != nil {
		t.Fatal(err)
	}
	doJSON(http.MethodPost, base+"/deposits/"+strconv.FormatInt(dep.ID, 10)+"/actions/post", "", token, http.StatusOK)

	chqRes := doJSON(http.MethodPost, base+"/cheques",
		`{"bank_account_id":9801,"payee_name":"Vendor","cheque_no":"500","cheque_date":"2026-01-10","lines":[{"account_id":9802,"description":"Desk","amount_cents":12000}]}`,
		token, http.StatusCreated)
	var chq ledger.ChequeResult
	if err := json.Unmarshal(chqRes.Body.Bytes(), &chq); err != nil {
		t.Fatal(err)
	}
	doJSON(http.MethodPost, base+"/cheques/"+strconv.FormatInt(chq.ID, 10)+"/actions/post", "", token, http.StatusOK)

	regRes := doJSON(http.MethodGet, base+"/accounts/9801/register?from=2026-01-01&to=2026-01-31", "", token, http.StatusOK)
	var reg ledger.AccountRegisterResult
	if err := json.Unmarshal(regRes.Body.Bytes(), &reg); err != nil || reg.ClosingBalanceCents != 38000 {
		t.Fatalf("register = %+v, err=%v", reg, err)
	}

	assetRes := doJSON(http.MethodPost, base+"/assets",
		`{"name":"Desk","asset_account_id":9802,"accum_depreciation_account_id":9803,"depreciation_expense_account_id":9806,"acquired_date":"2026-01-10","cost_cents":12000,"salvage_value_cents":0,"useful_life_months":12}`,
		token, http.StatusCreated)
	var asset ledger.AssetResult
	if err := json.Unmarshal(assetRes.Body.Bytes(), &asset); err != nil {
		t.Fatal(err)
	}
	doJSON(http.MethodPost, base+"/assets/"+strconv.FormatInt(asset.ID, 10)+"/actions/depreciate", `{"period":"2026-01"}`, token, http.StatusOK)

	pnlRes := doJSON(http.MethodGet, base+"/reports/profit-and-loss?from=2026-01-01&to=2026-01-31", "", token, http.StatusOK)
	var pnl ledger.ProfitAndLossReport
	if err := json.Unmarshal(pnlRes.Body.Bytes(), &pnl); err != nil || pnl.NetIncomeCents != 49000 {
		t.Fatalf("pnl = %+v, err=%v", pnl, err)
	}

	bsRes := doJSON(http.MethodGet, base+"/reports/balance-sheet?as_of=2026-01-31", "", token, http.StatusOK)
	var bs ledger.BalanceSheetReport
	if err := json.Unmarshal(bsRes.Body.Bytes(), &bs); err != nil || !bs.Balanced || bs.TotalAssetsCents != 49000 {
		t.Fatalf("bs = %+v, err=%v", bs, err)
	}

	comparePNL := doJSON(http.MethodGet, base+"/reports/profit-and-loss?from=2026-02-01&to=2026-02-28&compare=prior_period&preset=last_month", "", token, http.StatusOK)
	var comparedPNL ledger.ProfitAndLossReport
	if err := json.Unmarshal(comparePNL.Body.Bytes(), &comparedPNL); err != nil ||
		comparedPNL.Comparison == nil || comparedPNL.Comparison.From != "2026-01-01" ||
		comparedPNL.Comparison.To != "2026-01-31" || comparedPNL.Comparison.NetIncomeCents != 49000 {
		t.Fatalf("pnl comparison = %+v, err=%v", comparedPNL, err)
	}
	compareBS := doJSON(http.MethodGet, base+"/reports/balance-sheet?as_of=2026-03-31&compare=prior_period", "", token, http.StatusOK)
	var comparedBS ledger.BalanceSheetReport
	if err := json.Unmarshal(compareBS.Body.Bytes(), &comparedBS); err != nil ||
		comparedBS.Comparison == nil || comparedBS.Comparison.AsOf != "2026-02-28" ||
		comparedBS.Comparison.TotalAssetsCents != 49000 {
		t.Fatalf("balance sheet comparison = %+v, err=%v", comparedBS, err)
	}

	integrity, err := ledger.CheckIntegrity(context.Background(), app, company.Id)
	if err != nil || !integrity.OK {
		t.Fatalf("integrity = %+v, err=%v", integrity, err)
	}
	auditRep, err := audit.Verify(app, company.Id)
	if err != nil || !auditRep.OK {
		t.Fatalf("audit = %+v, err=%v", auditRep, err)
	}

	// Archive / restore / delete: Laravel's asset page actions. Deletion is a
	// soft delete, so the depreciation entries and journal links stay.
	lifeAssetRes := doJSON(http.MethodPost, base+"/assets",
		`{"asset_no":"FA-LIFE","name":"Lifecycle asset","asset_account_id":9802,"accum_depreciation_account_id":9803,"depreciation_expense_account_id":9806,"acquired_date":"2026-02-01","in_service_date":"2026-02-01","cost_cents":12000,"salvage_value_cents":0,"useful_life_months":12,"auto_depreciate":true}`,
		token, http.StatusCreated)
	var lifeAsset ledger.AssetResult
	if err := json.Unmarshal(lifeAssetRes.Body.Bytes(), &lifeAsset); err != nil {
		t.Fatal(err)
	}
	actor, err := policy.ResolvePrincipal(app, staff)
	if err != nil {
		t.Fatal(err)
	}
	depreciate := func(at time.Time) {
		t.Helper()
		if err := service.GenerateDepreciationDrafts(context.Background(), actor, company.Id, at); err != nil {
			t.Fatal(err)
		}
	}
	countDepreciation := func() int {
		t.Helper()
		var count int
		if err := app.DB().NewQuery(`SELECT COUNT(*) FROM asset_depreciation_entries
			WHERE company = {:company} AND asset = {:asset}`).
			Bind(dbx.Params{"company": company.Id, "asset": ledgerRecord(t, app, ledger.CollectionAssets, lifeAsset.ID).Id}).
			Row(&count); err != nil {
			t.Fatal(err)
		}
		return count
	}
	archived := func() bool {
		t.Helper()
		var active bool
		if err := app.DB().NewQuery(`SELECT is_active FROM assets WHERE company = {:company} AND public_id = {:id}`).
			Bind(dbx.Params{"company": company.Id, "id": lifeAsset.ID}).Row(&active); err != nil {
			t.Fatal(err)
		}
		return active
	}

	doJSON(http.MethodPost, base+"/assets/"+strconv.FormatInt(lifeAsset.ID, 10)+"/actions/archive", "", token, http.StatusNoContent)
	if archived() || countDepreciation() != 0 {
		t.Fatalf("archived asset stayed active or depreciated (active=%v entries=%d)", archived(), countDepreciation())
	}
	var activeList struct {
		Items []struct {
			ID int64 `json:"id"`
		} `json:"items"`
	}
	if err := json.Unmarshal(doJSON(http.MethodGet, base+"/assets?inactive=1", "", token, http.StatusOK).Body.Bytes(), &activeList); err != nil {
		t.Fatal(err)
	}
	seenInactive := false
	for _, item := range activeList.Items {
		if item.ID == lifeAsset.ID {
			seenInactive = true
		}
	}
	if !seenInactive {
		t.Fatalf("archived asset missing from the show-inactive list: %+v", activeList.Items)
	}
	// An archived asset is not part of a depreciation run.
	depreciate(time.Date(2026, time.March, 1, 23, 0, 0, 0, time.UTC))
	if count := countDepreciation(); count != 0 {
		t.Fatalf("archived asset produced %d depreciation entries", count)
	}

	doJSON(http.MethodPost, base+"/assets/"+strconv.FormatInt(lifeAsset.ID, 10)+"/actions/restore", "", token, http.StatusNoContent)
	if !archived() {
		t.Fatal("restored asset is still inactive")
	}
	depreciate(time.Date(2026, time.March, 1, 23, 0, 0, 0, time.UTC))
	entriesBeforeDelete := countDepreciation()
	if entriesBeforeDelete == 0 {
		t.Fatal("restored asset did not depreciate")
	}

	doJSON(http.MethodDelete, base+"/assets/"+strconv.FormatInt(lifeAsset.ID, 10), "", token, http.StatusNoContent)
	doJSON(http.MethodGet, base+"/assets/"+strconv.FormatInt(lifeAsset.ID, 10), "", token, http.StatusNotFound)
	doJSON(http.MethodPost, base+"/assets/"+strconv.FormatInt(lifeAsset.ID, 10)+"/actions/depreciate", `{"period":"2026-03"}`, token, http.StatusNotFound)
	doJSON(http.MethodPost, base+"/assets/"+strconv.FormatInt(lifeAsset.ID, 10)+"/actions/restore", "", token, http.StatusNotFound)
	record := ledgerRecord(t, app, ledger.CollectionAssets, lifeAsset.ID)
	if record.GetString("deleted_at") == "" {
		t.Fatal("delete was not a soft delete")
	}
	if count := countDepreciation(); count != entriesBeforeDelete {
		t.Fatalf("delete removed depreciation rows: %d then %d", entriesBeforeDelete, count)
	}
	depreciate(time.Date(2026, time.April, 1, 23, 0, 0, 0, time.UTC))
	if count := countDepreciation(); count != entriesBeforeDelete {
		t.Fatalf("deleted asset depreciated: %d entries", count)
	}
	// The deleted row is hidden from the register even with show-inactive on.
	if err := json.Unmarshal(doJSON(http.MethodGet, base+"/assets?inactive=1", "", token, http.StatusOK).Body.Bytes(), &activeList); err != nil {
		t.Fatal(err)
	}
	for _, item := range activeList.Items {
		if item.ID == lifeAsset.ID {
			t.Fatalf("deleted asset still listed: %+v", activeList.Items)
		}
	}
}
