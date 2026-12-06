package postingtest

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/apis"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/ledger"
	"github.com/compdani/lineledger/internal/web"
)

func TestCompanyCurrencySettingsRoutes(t *testing.T) {
	env := newBankRecTestEnv(t)
	router, err := apis.NewRouter(env.app)
	if err != nil {
		t.Fatal(err)
	}
	web.RegisterSubledgerDocumentRoutes(router, env.policy, env.service)
	web.RegisterCompanyCurrencySettingsRoutes(router, env.policy, env.service)
	mux, err := router.BuildMux()
	if err != nil {
		t.Fatal(err)
	}
	env.mux = mux

	ctx := context.Background()
	enabled, err := env.service.EnableCompanyCurrency(ctx, env.actor, env.company.Id, "USD")
	if err != nil {
		t.Fatalf("enable USD: %v", err)
	}
	ar, err := env.app.FindFirstRecordByFilter(
		ledger.CollectionAccounts,
		"company = {:company} && public_id = {:id}",
		dbx.Params{"company": env.company.Id, "id": enabled.ARAccountID},
	)
	if err != nil {
		t.Fatalf("find USD AR account: %v", err)
	}

	other := env.saveRecord("companies", map[string]any{
		"name": "Other Co", "slug": "other-co", "active": true,
		"currency_code": "CAD", "timezone": "UTC", "fiscal_year_start_month": 1,
		"setup_completed_at": time.Now().UTC(),
	})
	otherAP := env.insertAccount(other, 88001, "2000", "Other AP", "liability", "accounts_payable", "credit", "USD")
	cc, err := env.app.FindFirstRecordByFilter(
		ledger.CollectionCompanyCurrencies,
		"company = {:company} && currency_code = {:code}",
		dbx.Params{"company": env.company.Id, "code": "USD"},
	)
	if err != nil {
		t.Fatalf("find USD currency row: %v", err)
	}
	cc.Set("ap_account", otherAP.Id)
	if err := env.app.Save(cc); err != nil {
		t.Fatalf("point AP at another tenant: %v", err)
	}
	env.saveRecord(ledger.CollectionCompanyCurrencies, map[string]any{
		"company": env.company.Id, "currency_code": "EUR", "is_home": false, "is_active": false,
	})

	env.saveRecord(ledger.CollectionExchangeRates, map[string]any{
		"company": env.company.Id, "base_code": "USD", "quote_code": "CAD",
		"rate": "1.25000000", "rate_date": "2026-11-20", "source": "manual",
	})
	env.saveRecord(ledger.CollectionExchangeRates, map[string]any{
		"company": "", "base_code": "EUR", "quote_code": "CAD",
		"rate": "1.50000000", "rate_date": "2026-11-18", "source": "api", "provider": "board",
	})
	env.saveRecord(ledger.CollectionExchangeRates, map[string]any{
		"company": other.Id, "base_code": "USD", "quote_code": "CAD",
		"rate": "9.99000000", "rate_date": "2026-12-31", "source": "manual",
	})
	env.saveRecord(ledger.CollectionExchangeRates, map[string]any{
		"company": env.company.Id, "base_code": "USD", "quote_code": "EUR",
		"rate": "3.00000000", "rate_date": "2026-12-30", "source": "manual",
	})
	for i := 0; i < 26; i++ {
		env.saveRecord(ledger.CollectionExchangeRates, map[string]any{
			"company": env.company.Id, "base_code": "USD", "quote_code": "CAD",
			"rate": "1.01", "rate_date": time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).AddDate(0, 0, i).Format(time.DateOnly),
			"source": "opening",
		})
	}

	const base = web.APIPrefix + "/companies/juniper-co/currencies"
	_, accountant := env.createStaffMember(env.company, "Avery Accountant", "avery@example.test", auth.RoleAccountant, nil)
	_, purchasing := env.createStaffMember(env.company, "Pat Purchasing", "pat@example.test", auth.RoleCustom, []string{string(auth.SectionVendors)})
	bare := env.saveRecord("users", map[string]any{
		"name": "No Legal", "email": "nolegal@example.test", "password": "Password!12345",
		"verified": true, "active": true,
	})
	env.saveRecord("company_members", map[string]any{
		"company": env.company.Id, "user": bare.Id, "role": string(auth.RoleOwner), "active": true,
	})
	bareTok, err := bare.NewAuthToken()
	if err != nil {
		t.Fatal(err)
	}

	env.doJSON(http.MethodGet, base, "", "", http.StatusUnauthorized)
	env.doJSON(http.MethodGet, base, "", accountant, http.StatusForbidden)
	env.doJSON(http.MethodGet, base, "", purchasing, http.StatusForbidden)
	env.doJSON(http.MethodGet, base, "", bareTok, http.StatusForbidden)
	env.doJSON(http.MethodGet, web.APIPrefix+"/companies/other-co/currencies", "", env.ownerTok, http.StatusNotFound)
	env.doJSON(http.MethodPost, base+"/rates", `{"currency_code":"USD","rate":"1.35","rate_date":"2026-11-27"}`, accountant, http.StatusForbidden)

	resp := env.doJSON(http.MethodGet, base, "", env.ownerTok, http.StatusOK)
	if resp.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("Cache-Control = %q", resp.Header().Get("Cache-Control"))
	}
	body := resp.Body.String()
	if strings.Contains(body, "9.99000000") || strings.Contains(body, "3.00000000") || strings.Contains(body, other.Id) {
		t.Fatalf("settings leaked another tenant or a non-home pair: %s", body)
	}
	if strings.Contains(body, "2026-01-01") || strings.Contains(body, "2026-01-02") || strings.Contains(body, "2026-01-03") {
		t.Fatalf("rate list exceeded 25 rows: %s", body)
	}
	for _, want := range []string{`"rate":"1.25000000"`, `"rate":"1.50000000"`, "2026-11-20", "2026-11-18", "2026-01-04"} {
		if !strings.Contains(body, want) {
			t.Fatalf("body missing %s: %s", want, body)
		}
	}
	var settings ledger.CompanyCurrencySettings
	if err := json.Unmarshal(resp.Body.Bytes(), &settings); err != nil {
		t.Fatalf("decode settings: %v", err)
	}
	if settings.HomeCurrency.Code != "CAD" || settings.HomeCurrency.Name != "Canadian Dollar" || !settings.HomeSelectable {
		t.Fatalf("home = %+v", settings.HomeCurrency)
	}
	if settings.Available == nil || settings.Currencies == nil || settings.Rates == nil {
		t.Fatal("settings arrays must be present")
	}
	for _, code := range []string{"CAD", "USD", "EUR", "JPY"} {
		for _, option := range settings.Available {
			if option.Code == code {
				t.Fatalf("available includes %s: %+v", code, settings.Available)
			}
		}
	}
	var usd, eur *ledger.EnabledCurrencyView
	for i := range settings.Currencies {
		switch settings.Currencies[i].CurrencyCode {
		case "USD":
			usd = &settings.Currencies[i]
		case "EUR":
			eur = &settings.Currencies[i]
		case "CAD":
			t.Fatal("home currency listed as a foreign currency")
		}
	}
	if usd == nil || !usd.IsActive || usd.ARAccount == nil || usd.ARAccount.ID != enabled.ARAccountID || usd.ARAccount.Code != ar.GetString("code") || usd.APAccount != nil || usd.GainLossAccount != nil {
		t.Fatalf("USD mapping = %+v", usd)
	}
	if eur == nil || eur.IsActive {
		t.Fatalf("EUR = %+v", eur)
	}
	if len(settings.Rates) != 25 {
		t.Fatalf("rates = %d, want 25", len(settings.Rates))
	}
	var sawExact, sawShared bool
	for _, rate := range settings.Rates {
		if rate.QuoteCode != "CAD" {
			t.Fatalf("quote = %s", rate.QuoteCode)
		}
		if rate.Rate == "1.25000000" {
			sawExact = true
			if rate.Shared || rate.BaseCode != "USD" || rate.RateDate != "2026-11-20" || rate.Source != "manual" {
				t.Fatalf("exact rate = %+v", rate)
			}
		}
		if rate.Rate == "1.50000000" {
			sawShared = true
			if !rate.Shared || rate.BaseCode != "EUR" || rate.Provider != "board" || rate.Source != "api" {
				t.Fatalf("shared rate = %+v", rate)
			}
		}
	}
	if !sawExact || !sawShared {
		t.Fatalf("missing stored rates: %+v", settings.Rates)
	}

	jpy := env.saveRecord("companies", map[string]any{
		"name": "Yen Co", "slug": "yen-co", "active": true,
		"currency_code": "JPY", "timezone": "UTC", "fiscal_year_start_month": 1,
		"setup_completed_at": time.Now().UTC(),
	})
	env.saveRecord("company_members", map[string]any{
		"company": jpy.Id, "user": env.owner.Id, "role": string(auth.RoleOwner), "active": true,
	})
	jpyResp := env.doJSON(http.MethodGet, web.APIPrefix+"/companies/yen-co/currencies", "", env.ownerTok, http.StatusOK)
	var jpySettings ledger.CompanyCurrencySettings
	if err := json.Unmarshal(jpyResp.Body.Bytes(), &jpySettings); err != nil {
		t.Fatal(err)
	}
	if jpySettings.HomeCurrency.Code != "JPY" || jpySettings.HomeCurrency.Name != "Japanese Yen" || jpySettings.HomeSelectable || len(jpySettings.Available) != 0 {
		t.Fatalf("JPY home settings = %+v", jpySettings)
	}

	savedResp := env.doJSON(http.MethodPost, base+"/rates", `{"currency_code":"usd","rate":"1.3500","rate_date":"2026-11-27"}`, env.ownerTok, http.StatusOK)
	if savedResp.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("rate Cache-Control = %q", savedResp.Header().Get("Cache-Control"))
	}
	var saved ledger.ExchangeRate
	if err := json.Unmarshal(savedResp.Body.Bytes(), &saved); err != nil {
		t.Fatal(err)
	}
	if saved.CompanyID != env.company.Id || saved.BaseCode != "USD" || saved.QuoteCode != "CAD" || saved.Rate != "1.35" || string(saved.RateDate) != "2026-11-27" || saved.Source != ledger.ExchangeRateSourceManual {
		t.Fatalf("saved rate = %+v", saved)
	}
	inactiveRate := env.doJSON(http.MethodPost, base+"/rates", `{"currency_code":"EUR","rate":"1.47","rate_date":"2026-11-21"}`, env.ownerTok, http.StatusOK)
	if !strings.Contains(inactiveRate.Body.String(), `"rate":"1.47"`) || !strings.Contains(inactiveRate.Body.String(), `"quote_code":"CAD"`) {
		t.Fatalf("inactive currency rate = %s", inactiveRate.Body.String())
	}

	env.doJSON(http.MethodPost, base+"/rates", `{"currency_code":"GBP","rate":"1.70","rate_date":"2026-11-27"}`, env.ownerTok, http.StatusBadRequest)
	env.doJSON(http.MethodPost, base+"/rates", `{"currency_code":"CAD","rate":"1.00","rate_date":"2026-11-27"}`, env.ownerTok, http.StatusBadRequest)
	env.doJSON(http.MethodPost, base+"/rates", `{"currency_code":"USD","rate":"0","rate_date":"2026-11-27"}`, env.ownerTok, http.StatusBadRequest)
	env.doJSON(http.MethodPost, base+"/rates", `{"currency_code":"USD","rate":"-1.2","rate_date":"2026-11-27"}`, env.ownerTok, http.StatusBadRequest)
	env.doJSON(http.MethodPost, base+"/rates", `{"currency_code":"USD","rate":"1.123456789","rate_date":"2026-11-27"}`, env.ownerTok, http.StatusBadRequest)
	env.doJSON(http.MethodPost, base+"/rates", `{"currency_code":"USD","rate":"1.2","rate_date":"2026-13-01"}`, env.ownerTok, http.StatusBadRequest)
	env.doJSON(http.MethodPost, base+"/rates", `{"currency_code":"USD","rate":"1.2","rate_date":"2026-11-27","home_currency":"EUR"}`, env.ownerTok, http.StatusBadRequest)
	bad := env.doJSON(http.MethodPost, base+"/rates", `{"currency_code":"USD","rate":"nope","rate_date":"2026-11-27"}`, env.ownerTok, http.StatusBadRequest)
	if bad.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("validation Cache-Control = %q", bad.Header().Get("Cache-Control"))
	}

	enabledGBP := env.doJSON(http.MethodPost, base, `{"currency_code":"GBP"}`, env.ownerTok, http.StatusOK)
	if !strings.Contains(enabledGBP.Body.String(), `"currency_code":"GBP"`) {
		t.Fatalf("enable GBP = %s", enabledGBP.Body.String())
	}
	again := env.doJSON(http.MethodGet, base, "", env.ownerTok, http.StatusOK)
	if !strings.Contains(again.Body.String(), `"rate":"1.35"`) || !strings.Contains(again.Body.String(), `"currency_code":"GBP"`) {
		t.Fatalf("settings after writes = %s", again.Body.String())
	}
	if strings.Contains(again.Body.String(), "9.99000000") {
		t.Fatalf("post-write snapshot leaked another tenant: %s", again.Body.String())
	}
}

func TestCompanyCurrencyDeactivateRoute(t *testing.T) {
	env := newBankRecTestEnv(t)
	router, err := apis.NewRouter(env.app)
	if err != nil {
		t.Fatal(err)
	}
	web.RegisterSubledgerDocumentRoutes(router, env.policy, env.service)
	web.RegisterCompanyCurrencySettingsRoutes(router, env.policy, env.service)
	mux, err := router.BuildMux()
	if err != nil {
		t.Fatal(err)
	}
	env.mux = mux
	ctx := context.Background()
	if _, err := env.service.EnableCompanyCurrency(ctx, env.actor, env.company.Id, "USD"); err != nil {
		t.Fatal(err)
	}
	env.service.EnableCompanyCurrency(ctx, env.actor, env.company.Id, "EUR")
	usdRow, err := env.app.FindFirstRecordByFilter(ledger.CollectionCompanyCurrencies,
		"company = {:company} && currency_code = 'USD'", dbx.Params{"company": env.company.Id})
	if err != nil {
		t.Fatal(err)
	}
	homeRow, err := env.app.FindFirstRecordByFilter(ledger.CollectionCompanyCurrencies,
		"company = {:company} && currency_code = 'CAD'", dbx.Params{"company": env.company.Id})
	if err != nil {
		t.Fatal(err)
	}
	other := env.saveRecord("companies", map[string]any{
		"name": "Other Deactivate", "slug": "other-deactivate", "active": true,
		"currency_code": "CAD", "timezone": "UTC", "fiscal_year_start_month": 1,
	})
	foreignRow := env.saveRecord(ledger.CollectionCompanyCurrencies, map[string]any{
		"company": other.Id, "currency_code": "GBP", "is_home": false, "is_active": true,
	})
	const base = web.APIPrefix + "/companies/juniper-co/currencies"
	_, accountant := env.createStaffMember(env.company, "Dana Accountant", "dana@example.test", auth.RoleAccountant, nil)

	env.doJSON(http.MethodPost, base+"/"+usdRow.Id+"/deactivate", "", "", http.StatusUnauthorized)
	env.doJSON(http.MethodPost, base+"/"+usdRow.Id+"/deactivate", "", accountant, http.StatusForbidden)
	env.doJSON(http.MethodPost, web.APIPrefix+"/companies/other-deactivate/currencies/"+usdRow.Id+"/deactivate", "", env.ownerTok, http.StatusNotFound)
	env.doJSON(http.MethodPost, base+"/missing-id/deactivate", "", env.ownerTok, http.StatusBadRequest)
	env.doJSON(http.MethodPost, base+"/"+foreignRow.Id+"/deactivate", "", env.ownerTok, http.StatusBadRequest)
	env.doJSON(http.MethodPost, base+"/"+homeRow.Id+"/deactivate", "", env.ownerTok, http.StatusBadRequest)

	resp := env.doJSON(http.MethodPost, base+"/"+usdRow.Id+"/deactivate", "", env.ownerTok, http.StatusOK)
	if !strings.Contains(resp.Body.String(), `"currency_code":"USD"`) || !strings.Contains(resp.Body.String(), `"is_active":false`) {
		t.Fatalf("deactivate = %s", resp.Body.String())
	}
	live, err := env.app.FindRecordById(ledger.CollectionCompanyCurrencies, usdRow.Id)
	if err != nil || live.GetBool("is_active") {
		t.Fatalf("USD row still active: %+v %v", live, err)
	}
	settings := env.doJSON(http.MethodGet, base, "", env.ownerTok, http.StatusOK).Body.String()
	if !strings.Contains(settings, `"currency_code":"USD"`) || !strings.Contains(settings, `"is_active":false`) {
		t.Fatalf("settings after deactivate = %s", settings)
	}

	// The revaluation list is present even when no run has happened, and a
	// stored run is projected with its journal number.
	if !strings.Contains(settings, `"revaluations":[]`) {
		t.Fatalf("empty revaluation list missing: %s", settings)
	}
	env.saveRecord("currency_revaluations", map[string]any{
		"company": env.company.Id, "public_id": 1, "as_of_date": "2026-11-30",
		"rate_snapshot": map[string]string{"USD": "1.35"},
	})
	settings = env.doJSON(http.MethodGet, base, "", env.ownerTok, http.StatusOK).Body.String()
	if !strings.Contains(settings, `"as_of_date":"2026-11-30"`) || !strings.Contains(settings, `"rate_snapshot":{"USD":"1.35"}`) {
		t.Fatalf("revaluation history = %s", settings)
	}
}
