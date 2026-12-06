package ledger_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"

	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/ledger"
)

func (e *journalEnv) createFXAccount(company *core.Record, publicID int64, code, name, acctType, subtype, normalBalance, currencyCode string) *core.Record {
	e.t.Helper()
	rec := core.NewRecord(e.collection(testAccountsCollection))
	rec.Set("public_id", publicID)
	rec.Set("company", company.Id)
	rec.Set("code", code)
	rec.Set("name", name)
	rec.Set("type", acctType)
	rec.Set("subtype", subtype)
	rec.Set("normal_balance", normalBalance)
	rec.Set("is_active", true)
	rec.Set("balance_cents", int64(0))
	if currencyCode != "" {
		rec.Set("currency_code", currencyCode)
	}
	e.save(rec, "fx account "+code)
	return rec
}

func (e *journalEnv) loadJournalLinesForEntry(companyID string, entryPublicID int64) []*core.Record {
	e.t.Helper()
	entry, err := e.app.FindFirstRecordByFilter(
		testJournalEntriesCollection,
		"company = {:company} && public_id = {:public_id}",
		dbx.Params{"company": companyID, "public_id": entryPublicID},
	)
	if err != nil {
		e.t.Fatalf("find journal entry %d: %v", entryPublicID, err)
	}
	lines, err := e.app.FindRecordsByFilter(
		testJournalLinesCollection,
		"company = {:company} && journal_entry = {:entry}",
		"+line_order,+public_id",
		0,
		0,
		dbx.Params{"company": companyID, "entry": entry.Id},
	)
	if err != nil {
		e.t.Fatalf("find journal lines for entry %d: %v", entryPublicID, err)
	}
	return lines
}

func TestExchangeRatesCollectionSchemaConstraintsAndCascade(t *testing.T) {
	env := newJournalEnv(t)

	col := env.collection(ledger.CollectionExchangeRates)
	if col.ListRule != nil || col.ViewRule != nil || col.CreateRule != nil || col.UpdateRule != nil || col.DeleteRule != nil {
		t.Fatalf("exchange_rates must stay locked (all API rules nil), got list=%v view=%v create=%v update=%v delete=%v",
			col.ListRule, col.ViewRule, col.CreateRule, col.UpdateRule, col.DeleteRule)
	}

	// Schema-level validation rejects malformed currency codes, non-positive or >8-decimal rates, and invalid sources.
	invalidRecords := []struct {
		name   string
		fields map[string]any
	}{
		{"lowercase base", map[string]any{"base_code": "usd", "quote_code": "CAD", "rate": "1.35", "rate_date": "2026-01-01", "source": "api"}},
		{"short quote", map[string]any{"base_code": "USD", "quote_code": "CA", "rate": "1.35", "rate_date": "2026-01-01", "source": "api"}},
		{"zero rate", map[string]any{"base_code": "USD", "quote_code": "CAD", "rate": "0", "rate_date": "2026-01-01", "source": "api"}},
		{"zero fractional rate", map[string]any{"base_code": "USD", "quote_code": "CAD", "rate": "0.00000000", "rate_date": "2026-01-01", "source": "api"}},
		{"negative rate", map[string]any{"base_code": "USD", "quote_code": "CAD", "rate": "-1.35", "rate_date": "2026-01-01", "source": "api"}},
		{"9 decimal places", map[string]any{"base_code": "USD", "quote_code": "CAD", "rate": "1.123456789", "rate_date": "2026-01-01", "source": "api"}},
		{"scientific notation", map[string]any{"base_code": "USD", "quote_code": "CAD", "rate": "1e2", "rate_date": "2026-01-01", "source": "api"}},
		{"bad date pattern", map[string]any{"base_code": "USD", "quote_code": "CAD", "rate": "1.35", "rate_date": "2026/01/01", "source": "api"}},
		{"unknown source", map[string]any{"base_code": "USD", "quote_code": "CAD", "rate": "1.35", "rate_date": "2026-01-01", "source": "feed"}},
	}
	for _, tc := range invalidRecords {
		rec := core.NewRecord(col)
		for k, v := range tc.fields {
			rec.Set(k, v)
		}
		if err := env.app.Save(rec); err == nil {
			t.Fatalf("%s: expected schema validation error, but save succeeded", tc.name)
		}
	}

	// Unique index prevents duplicate shared/global rows (company = '') as well as duplicate tenant rows.
	firstGlobal := core.NewRecord(col)
	firstGlobal.Set("base_code", "USD")
	firstGlobal.Set("quote_code", "CAD")
	firstGlobal.Set("rate", "1.35000000")
	firstGlobal.Set("rate_date", "2026-01-01")
	firstGlobal.Set("source", ledger.ExchangeRateSourceAPI)
	if err := env.app.Save(firstGlobal); err != nil {
		t.Fatalf("save first global rate: %v", err)
	}

	dupGlobal := core.NewRecord(col)
	dupGlobal.Set("base_code", "USD")
	dupGlobal.Set("quote_code", "CAD")
	dupGlobal.Set("rate", "1.36")
	dupGlobal.Set("rate_date", "2026-01-01")
	dupGlobal.Set("source", ledger.ExchangeRateSourceAPI)
	if err := env.app.Save(dupGlobal); err == nil {
		t.Fatal("expected unique index violation for duplicate global (company='', pair, date, source)")
	}

	// Cascade delete removes a deleted company's overrides while keeping shared/global and other-tenant rows.
	otherCompany := env.createCompany("FX Cascade Co", "fx-cascade-co")
	if _, err := ledger.UpsertExchangeRate(env.app, ledger.ExchangeRateWriteInput{
		CompanyID: otherCompany.Id,
		BaseCode:  "USD",
		QuoteCode: "CAD",
		Rate:      "1.42",
		RateDate:  "2026-01-05",
		Source:    ledger.ExchangeRateSourceManual,
	}); err != nil {
		t.Fatalf("upsert other company rate: %v", err)
	}
	if _, err := ledger.UpsertExchangeRate(env.app, ledger.ExchangeRateWriteInput{
		CompanyID: env.company.Id,
		BaseCode:  "USD",
		QuoteCode: "CAD",
		Rate:      "1.45",
		RateDate:  "2026-01-05",
		Source:    ledger.ExchangeRateSourceManual,
	}); err != nil {
		t.Fatalf("upsert primary company rate: %v", err)
	}

	if err := env.app.Delete(otherCompany); err != nil {
		t.Fatalf("delete otherCompany: %v", err)
	}
	remainingOther, err := env.app.FindRecordsByFilter(ledger.CollectionExchangeRates, "company = {:c}", "", 0, 0, dbx.Params{"c": otherCompany.Id})
	if err != nil {
		t.Fatalf("query deleted company rates: %v", err)
	}
	if len(remainingOther) != 0 {
		t.Fatalf("expected cascade delete of deleted company's rates, got %d remaining", len(remainingOther))
	}
	// Primary company and global rates remain intact.
	if rate, err := ledger.LookupExchangeRate(env.app, "", "USD", "CAD", "2026-01-05"); err != nil || rate != "1.35" {
		t.Fatalf("shared rate after cascade = (%q, %v), want (1.35, nil)", rate, err)
	}
	if rate, err := ledger.LookupExchangeRate(env.app, env.company.Id, "USD", "CAD", "2026-01-05"); err != nil || rate != "1.45" {
		t.Fatalf("primary company rate after cascade = (%q, %v), want (1.45, nil)", rate, err)
	}
}

func TestExchangeRateLookupPrecedenceTenantIsolationAndAsOf(t *testing.T) {
	env := newJournalEnv(t)
	companyA := env.company
	companyB := env.createCompany("FX Beta Ltd", "fx-beta-ltd")

	// Identity: home currency always returns "1" without any stored rows.
	if rate, err := ledger.LookupExchangeRate(env.app, companyA.Id, "cad", "CAD", "2026-01-01"); err != nil || rate != "1" {
		t.Fatalf("same-currency lookup = (%q, %v), want (\"1\", nil)", rate, err)
	}

	// No stored rates yet -> ErrMissingExchangeRate.
	if _, err := ledger.LookupExchangeRate(env.app, companyA.Id, "GBP", "CAD", "2026-02-01"); !errors.Is(err, ledger.ErrMissingExchangeRate) {
		t.Fatalf("missing rate err = %v, want ErrMissingExchangeRate", err)
	}

	// Seed shared/global provider rates on 2026-01-01 (1.30) and 2026-01-10 (1.40).
	fetchedAt := time.Date(2026, 1, 10, 6, 0, 0, 0, time.UTC)
	if _, err := ledger.UpsertSharedProviderExchangeRate(env.app, "USD", "CAD", "1.30000000", "2026-01-01", "frankfurter", fetchedAt); err != nil {
		t.Fatalf("seed global 2026-01-01: %v", err)
	}
	if _, err := ledger.UpsertSharedProviderExchangeRate(env.app, "USD", "CAD", "1.40", "2026-01-10", "frankfurter", fetchedAt); err != nil {
		t.Fatalf("seed global 2026-01-10: %v", err)
	}

	// As-of date selection: before earliest -> missing; between -> earlier; on/after -> newer.
	if _, err := ledger.LookupExchangeRate(env.app, companyB.Id, "USD", "CAD", "2025-12-31"); !errors.Is(err, ledger.ErrMissingExchangeRate) {
		t.Fatalf("before earliest date err = %v, want ErrMissingExchangeRate", err)
	}
	if rate, err := ledger.LookupExchangeRate(env.app, companyB.Id, "USD", "CAD", "2026-01-05"); err != nil || rate != "1.3" {
		t.Fatalf("as of 2026-01-05 = (%q, %v), want (\"1.3\", nil)", rate, err)
	}
	if rate, err := ledger.LookupExchangeRate(env.app, companyB.Id, "USD", "CAD", "2026-01-15"); err != nil || rate != "1.4" {
		t.Fatalf("as of 2026-01-15 = (%q, %v), want (\"1.4\", nil)", rate, err)
	}

	// Tenant override for Company A on 2026-01-08 (1.50):
	// - On 2026-01-05 (before A's override): A falls back to shared rate 1.3.
	// - On 2026-01-08 and 2026-01-15 (even though shared has newer 2026-01-10): A's tenant override 1.5 wins (matching Laravel ExchangeRateService::rateFor).
	// - Company B is completely isolated from A's override and still sees shared rates 1.3 / 1.4.
	if _, err := ledger.UpsertExchangeRate(env.app, ledger.ExchangeRateWriteInput{
		CompanyID: companyA.Id,
		BaseCode:  "USD",
		QuoteCode: "CAD",
		Rate:      "1.50",
		RateDate:  "2026-01-08",
		Source:    ledger.ExchangeRateSourceManual,
	}); err != nil {
		t.Fatalf("seed company A override: %v", err)
	}

	if rate, err := ledger.LookupExchangeRate(env.app, companyA.Id, "USD", "CAD", "2026-01-05"); err != nil || rate != "1.3" {
		t.Fatalf("company A before override = (%q, %v), want (\"1.3\", nil)", rate, err)
	}
	if rate, err := ledger.LookupExchangeRate(env.app, companyA.Id, "USD", "CAD", "2026-01-08"); err != nil || rate != "1.5" {
		t.Fatalf("company A on override date = (%q, %v), want (\"1.5\", nil)", rate, err)
	}
	if rate, err := ledger.LookupExchangeRate(env.app, companyA.Id, "USD", "CAD", "2026-01-15"); err != nil || rate != "1.5" {
		t.Fatalf("company A after newer shared rate = (%q, %v), want (\"1.5\", nil)", rate, err)
	}
	if rate, err := ledger.LookupExchangeRate(env.app, companyB.Id, "USD", "CAD", "2026-01-08"); err != nil || rate != "1.3" {
		t.Fatalf("company B on 2026-01-08 = (%q, %v), want (\"1.3\", nil)", rate, err)
	}
	if rate, err := ledger.LookupExchangeRate(env.app, companyB.Id, "USD", "CAD", "2026-01-15"); err != nil || rate != "1.4" {
		t.Fatalf("company B on 2026-01-15 = (%q, %v), want (\"1.4\", nil)", rate, err)
	}

	// Tenant-only pair (EUR->CAD) on Company A never leaks to Company B.
	if _, err := ledger.UpsertExchangeRate(env.app, ledger.ExchangeRateWriteInput{
		CompanyID: companyA.Id,
		BaseCode:  "EUR",
		QuoteCode: "CAD",
		Rate:      "1.47123456",
		RateDate:  "2026-01-01",
		Source:    ledger.ExchangeRateSourceManual,
	}); err != nil {
		t.Fatalf("seed company A EUR rate: %v", err)
	}
	if rate, err := ledger.LookupExchangeRate(env.app, companyA.Id, "EUR", "CAD", "2026-01-15"); err != nil || rate != "1.47123456" {
		t.Fatalf("company A EUR lookup = (%q, %v), want (\"1.47123456\", nil)", rate, err)
	}
	if _, err := ledger.LookupExchangeRate(env.app, companyB.Id, "EUR", "CAD", "2026-01-15"); !errors.Is(err, ledger.ErrMissingExchangeRate) {
		t.Fatalf("company B EUR lookup err = %v, want ErrMissingExchangeRate (no cross-tenant leakage)", err)
	}

	// Same-date source precedence within the same scope: manual > opening > api.
	// Insert in reverse order (manual first, then opening, then api) to prove source rank, not insertion order or random ID, decides.
	for _, row := range []struct {
		source string
		rate   string
	}{
		{ledger.ExchangeRateSourceManual, "1.63"},
		{ledger.ExchangeRateSourceOpening, "1.62"},
		{ledger.ExchangeRateSourceAPI, "1.61"},
	} {
		if _, err := ledger.UpsertExchangeRate(env.app, ledger.ExchangeRateWriteInput{
			CompanyID: companyA.Id,
			BaseCode:  "GBP",
			QuoteCode: "CAD",
			Rate:      row.rate,
			RateDate:  "2026-02-01",
			Source:    row.source,
		}); err != nil {
			t.Fatalf("seed GBP %s: %v", row.source, err)
		}
	}
	got, err := ledger.LookupStoredExchangeRate(env.app, companyA.Id, "GBP", "CAD", "2026-02-01")
	if err != nil {
		t.Fatalf("lookup GBP same-date precedence: %v", err)
	}
	if got.Source != ledger.ExchangeRateSourceManual || got.Rate != "1.63" {
		t.Fatalf("expected manual 1.63 to beat opening and api, got source=%q rate=%q", got.Source, got.Rate)
	}

	// Opening beats API on the same date when no manual exists.
	for _, row := range []struct {
		source string
		rate   string
	}{
		{ledger.ExchangeRateSourceOpening, "0.92"},
		{ledger.ExchangeRateSourceAPI, "0.91"},
	} {
		if _, err := ledger.UpsertExchangeRate(env.app, ledger.ExchangeRateWriteInput{
			CompanyID: companyA.Id,
			BaseCode:  "AUD",
			QuoteCode: "CAD",
			Rate:      row.rate,
			RateDate:  "2026-02-01",
			Source:    row.source,
		}); err != nil {
			t.Fatalf("seed AUD %s: %v", row.source, err)
		}
	}
	gotAUD, err := ledger.LookupStoredExchangeRate(env.app, companyA.Id, "AUD", "CAD", "2026-02-01")
	if err != nil {
		t.Fatalf("lookup AUD same-date precedence: %v", err)
	}
	if gotAUD.Source != ledger.ExchangeRateSourceOpening || gotAUD.Rate != "0.92" {
		t.Fatalf("expected opening 0.92 to beat api, got source=%q rate=%q", gotAUD.Source, gotAUD.Rate)
	}
}

func TestExchangeRateValidatedWritesAndAuthorization(t *testing.T) {
	env := newJournalEnv(t)
	svc := ledger.NewService(env.app, env.access)
	ctx := context.Background()

	// Owner can record and update a company manual override via Service.SetManualExchangeRate.
	saved, err := svc.SetManualExchangeRate(ctx, env.actor, env.company.Id, ledger.ManualExchangeRateInput{
		ForeignCurrency: "usd",
		Rate:            "001.35000000",
		RateDate:        "2026-03-01",
	})
	if err != nil {
		t.Fatalf("SetManualExchangeRate create: %v", err)
	}
	if saved.CompanyID != env.company.Id || saved.BaseCode != "USD" || saved.QuoteCode != "CAD" ||
		saved.Rate != "1.35" || saved.Source != ledger.ExchangeRateSourceManual {
		t.Fatalf("unexpected saved manual rate: %+v", saved)
	}

	// Upserting the same (company, base, quote, date, source) updates in place rather than inserting a duplicate.
	updated, err := svc.SetManualExchangeRate(ctx, env.actor, env.company.Id, ledger.ManualExchangeRateInput{
		ForeignCurrency: "USD",
		Rate:            "1.38",
		RateDate:        "2026-03-01",
	})
	if err != nil {
		t.Fatalf("SetManualExchangeRate update: %v", err)
	}
	if updated.ID != saved.ID || updated.Rate != "1.38" {
		t.Fatalf("expected in-place update on id %q -> 1.38, got id=%q rate=%q", saved.ID, updated.ID, updated.Rate)
	}

	// Audit row was written for the manual override.
	auditRows, err := env.app.FindRecordsByFilter(
		testAuditCollection,
		"company = {:c} && action = 'exchange_rate.upserted'",
		"",
		0,
		0,
		dbx.Params{"c": env.company.Id},
	)
	if err != nil || len(auditRows) != 2 {
		t.Fatalf("expected 2 exchange_rate.upserted audit rows, got len=%d err=%v", len(auditRows), err)
	}

	// Staff member lacking SectionSettings (accountant role) is denied.
	acctStaff := env.createStaff("fx.accountant@example.test")
	env.acceptCurrentLegal(acctStaff)
	mem := core.NewRecord(env.collection(auth.CollectionCompanyMembers))
	mem.Set("company", env.company.Id)
	mem.Set("user", acctStaff.Id)
	mem.Set("role", string(auth.RoleAccountant))
	mem.Set("sections", []string{})
	mem.Set("active", true)
	env.save(mem, "accountant membership")
	acctPrincipal, err := env.access.ResolvePrincipal(env.app, acctStaff)
	if err != nil {
		t.Fatalf("resolve accountant principal: %v", err)
	}
	if _, err := svc.SetManualExchangeRate(ctx, acctPrincipal, env.company.Id, ledger.ManualExchangeRateInput{
		ForeignCurrency: "USD",
		Rate:            "1.40",
		RateDate:        "2026-03-02",
	}); !errors.Is(err, access.ErrSectionForbidden) {
		t.Fatalf("accountant SetManualExchangeRate err = %v, want ErrSectionForbidden", err)
	}
	// Accountant CAN read stored rates via Service.LookupExchangeRate (SectionAccounting).
	lookedUp, err := svc.LookupExchangeRate(ctx, acctPrincipal, env.company.Id, "USD", "", "2026-03-05")
	if err != nil || lookedUp.Rate != "1.38" {
		t.Fatalf("accountant LookupExchangeRate = (%+v, %v), want rate 1.38", lookedUp, err)
	}

	// Provider helper upserts shared/global api rate in place and updates fetched_at.
	t1 := time.Date(2026, 3, 1, 6, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 3, 1, 12, 30, 0, 0, time.UTC)
	p1, err := ledger.UpsertSharedProviderExchangeRate(env.app, "eur", "cad", "1.4500", "2026-03-01", "frankfurter", t1)
	if err != nil {
		t.Fatalf("UpsertSharedProviderExchangeRate initial: %v", err)
	}
	p2, err := ledger.UpsertSharedProviderExchangeRate(env.app, "EUR", "CAD", "1.4625", "2026-03-01", "frankfurter", t2)
	if err != nil {
		t.Fatalf("UpsertSharedProviderExchangeRate update: %v", err)
	}
	if p2.ID != p1.ID || p2.CompanyID != "" || p2.Rate != "1.4625" || p2.Source != ledger.ExchangeRateSourceAPI || p2.Provider != "frankfurter" {
		t.Fatalf("unexpected provider upsert result: %+v vs %+v", p2, p1)
	}
	storedProvider, err := ledger.LookupStoredExchangeRate(env.app, "", "EUR", "CAD", "2026-03-01")
	if err != nil || storedProvider.FetchedAt == nil || !storedProvider.FetchedAt.Equal(t2) {
		t.Fatalf("stored provider fetched_at = %v (err=%v), want %v", storedProvider.FetchedAt, err, t2)
	}

	// Input validation rejects invalid writes before touching PocketBase.
	for _, bad := range []struct {
		name  string
		input ledger.ExchangeRateWriteInput
	}{
		{"same currency", ledger.ExchangeRateWriteInput{BaseCode: "CAD", QuoteCode: "CAD", Rate: "1", RateDate: "2026-03-01", Source: "manual"}},
		{"zero rate", ledger.ExchangeRateWriteInput{BaseCode: "USD", QuoteCode: "CAD", Rate: "0", RateDate: "2026-03-01", Source: "api"}},
		{"invalid calendar date", ledger.ExchangeRateWriteInput{BaseCode: "USD", QuoteCode: "CAD", Rate: "1.35", RateDate: "2026-02-30", Source: "api"}},
		{"unknown company", ledger.ExchangeRateWriteInput{CompanyID: "nonexistentco99", BaseCode: "USD", QuoteCode: "CAD", Rate: "1.35", RateDate: "2026-03-01", Source: "manual"}},
		{"invalid source", ledger.ExchangeRateWriteInput{BaseCode: "USD", QuoteCode: "CAD", Rate: "1.35", RateDate: "2026-03-01", Source: "scraped"}},
		{"control char provider", ledger.ExchangeRateWriteInput{BaseCode: "USD", QuoteCode: "CAD", Rate: "1.35", RateDate: "2026-03-01", Source: "api", Provider: "bad\nprovider"}},
	} {
		if _, err := ledger.UpsertExchangeRate(env.app, bad.input); !errors.Is(err, ledger.ErrInvalidExchangeRate) {
			t.Fatalf("%s: err = %v, want ErrInvalidExchangeRate", bad.name, err)
		}
	}
}

func TestV1JournalAutoFXLookupPrecedenceIsolationAndRounding(t *testing.T) {
	env := newJournalEnv(t)
	svc := ledger.NewService(env.app, env.access)
	ctx := context.Background()

	// Primary company (CAD home): USD Bank, USD Card, CAD OBE.
	usdBank := env.createFXAccount(env.company, 201, "1015", "USD Chequing", "asset", "bank", "debit", "USD")
	usdCard := env.createFXAccount(env.company, 202, "2105", "USD Credit Card", "liability", "credit_card", "credit", "USD")
	obe := env.createFXAccount(env.company, 203, "3000", "Opening Balance Equity", "equity", "equity", "credit", "")

	// Second company (CAD home) to verify tenant isolation in REST v1 journal writes.
	companyB := env.createCompany("Journal FX Beta", "journal-fx-beta")
	env.addMembership(companyB, env.staff)
	actorB := env.authorize(companyB)
	usdBankB := env.createFXAccount(companyB, 301, "1015", "USD Chequing B", "asset", "bank", "debit", "USD")
	obeB := env.createFXAccount(companyB, 302, "3000", "Opening Balance Equity B", "equity", "equity", "credit", "")

	// Seed shared rates: 2026-01-01 = 1.30, 2026-03-01 = 1.35.
	fetchedAt := time.Date(2026, 3, 1, 6, 0, 0, 0, time.UTC)
	if _, err := ledger.UpsertSharedProviderExchangeRate(env.app, "USD", "CAD", "1.30", "2026-01-01", "frankfurter", fetchedAt); err != nil {
		t.Fatalf("seed shared 2026-01-01: %v", err)
	}
	if _, err := ledger.UpsertSharedProviderExchangeRate(env.app, "USD", "CAD", "1.35", "2026-03-01", "frankfurter", fetchedAt); err != nil {
		t.Fatalf("seed shared 2026-03-01: %v", err)
	}
	// Seed Company A tenant override: 2026-03-01 = 1.40.
	if _, err := svc.SetManualExchangeRate(ctx, env.actor, env.company.Id, ledger.ManualExchangeRateInput{
		ForeignCurrency: "USD",
		Rate:            "1.40",
		RateDate:        "2026-03-01",
	}); err != nil {
		t.Fatalf("seed company A override 2026-03-01: %v", err)
	}

	// 1. Tenant-specific override wins for Company A (1.40 on 2026-03-05), while Company B uses shared rate (1.35).
	resA, err := svc.V1CreateJournalEntry(ctx, env.actor, env.company.Id, ledger.V1JournalSaveInput{
		Post:      true,
		EntryDate: "2026-03-05",
		Memo:      "Company A foreign-only line uses tenant override",
		Lines: []ledger.V1JournalLineInput{
			{AccountID: 201, ForeignDebitCents: 1_000_000}, // no fx_rate -> 1.40 -> 1,400,000 CAD
			{AccountID: 203, CreditCents: 1_400_000},
		},
	})
	if err != nil {
		t.Fatalf("company A create with tenant override: %v", err)
	}
	linesA := env.loadJournalLinesForEntry(env.company.Id, resA.EntryID)
	if linesA[0].GetString("fx_rate") != "1.4" || linesA[0].GetInt("debit_cents") != 1_400_000 || linesA[0].GetInt("foreign_debit_cents") != 1_000_000 {
		t.Fatalf("company A line mismatch: rate=%q debit=%d foreign=%d", linesA[0].GetString("fx_rate"), linesA[0].GetInt("debit_cents"), linesA[0].GetInt("foreign_debit_cents"))
	}

	resB, err := svc.V1CreateJournalEntry(ctx, actorB, companyB.Id, ledger.V1JournalSaveInput{
		Post:      true,
		EntryDate: "2026-03-05",
		Memo:      "Company B foreign-only line uses shared rate",
		Lines: []ledger.V1JournalLineInput{
			{AccountID: 301, ForeignDebitCents: 1_000_000}, // no fx_rate -> shared 1.35 -> 1,350,000 CAD
			{AccountID: 302, CreditCents: 1_350_000},
		},
	})
	if err != nil {
		t.Fatalf("company B create with shared rate: %v", err)
	}
	linesB := env.loadJournalLinesForEntry(companyB.Id, resB.EntryID)
	if linesB[0].GetString("fx_rate") != "1.35" || linesB[0].GetInt("debit_cents") != 1_350_000 {
		t.Fatalf("company B line mismatch: rate=%q debit=%d (must not see Company A override)", linesB[0].GetString("fx_rate"), linesB[0].GetInt("debit_cents"))
	}
	_ = usdBankB
	_ = obeB

	// 2. As-of date before Company A's 2026-03-01 override falls back to shared 2026-01-01 rate (1.30).
	resEarlyA, err := svc.V1CreateJournalEntry(ctx, env.actor, env.company.Id, ledger.V1JournalSaveInput{
		Post:      true,
		EntryDate: "2026-02-15",
		Memo:      "Before override date uses shared 1.30",
		Lines: []ledger.V1JournalLineInput{
			{AccountID: 201, ForeignDebitCents: 100_000}, // 1.30 -> 130,000 CAD
			{AccountID: 203, CreditCents: 130_000},
		},
	})
	if err != nil {
		t.Fatalf("company A before override date: %v", err)
	}
	linesEarlyA := env.loadJournalLinesForEntry(env.company.Id, resEarlyA.EntryID)
	if linesEarlyA[0].GetString("fx_rate") != "1.3" || linesEarlyA[0].GetInt("debit_cents") != 130_000 {
		t.Fatalf("expected shared 1.3 / 130000 on 2026-02-15, got rate=%q debit=%d", linesEarlyA[0].GetString("fx_rate"), linesEarlyA[0].GetInt("debit_cents"))
	}

	// 3. No-rate behavior: entry_date before earliest stored rate (2025-12-31) fails with lines.0.fx_rate validation error and rolls back.
	_, err = svc.V1CreateJournalEntry(ctx, env.actor, env.company.Id, ledger.V1JournalSaveInput{
		Post:      true,
		EntryDate: "2025-12-31",
		Memo:      "Before any USD rate on file",
		Lines: []ledger.V1JournalLineInput{
			{AccountID: 201, ForeignDebitCents: 100_000},
			{AccountID: 203, CreditCents: 130_000},
		},
	})
	var fieldErr *ledger.V1FieldErrors
	if !errors.As(err, &fieldErr) || len(fieldErr.Fields["lines.0.fx_rate"]) == 0 {
		t.Fatalf("expected V1FieldErrors on lines.0.fx_rate when no rate on file, got %v", err)
	}

	// 4. Explicit fx_rate overrides stored rates (both tenant and shared).
	resExplicit, err := svc.V1CreateJournalEntry(ctx, env.actor, env.company.Id, ledger.V1JournalSaveInput{
		Post:      true,
		EntryDate: "2026-03-05",
		Memo:      "Explicit rate beats stored tenant 1.40",
		Lines: []ledger.V1JournalLineInput{
			{AccountID: 201, ForeignDebitCents: 100_000, FXRate: "1.37"},
			{AccountID: 203, CreditCents: 137_000},
		},
	})
	if err != nil {
		t.Fatalf("explicit rate override: %v", err)
	}
	linesExplicit := env.loadJournalLinesForEntry(env.company.Id, resExplicit.EntryID)
	if linesExplicit[0].GetString("fx_rate") != "1.37" || linesExplicit[0].GetInt("debit_cents") != 137_000 {
		t.Fatalf("explicit rate mismatch: rate=%q debit=%d", linesExplicit[0].GetString("fx_rate"), linesExplicit[0].GetInt("debit_cents"))
	}

	// 5. Implied rate (home + foreign without fx_rate) takes precedence over stored rate (1.40).
	resImplied, err := svc.V1CreateJournalEntry(ctx, env.actor, env.company.Id, ledger.V1JournalSaveInput{
		Post:      true,
		EntryDate: "2026-03-05",
		Memo:      "Implied rate beats stored tenant 1.40",
		Lines: []ledger.V1JournalLineInput{
			{AccountID: 201, DebitCents: 1_351_234, ForeignDebitCents: 1_000_000},
			{AccountID: 203, CreditCents: 1_351_234},
		},
	})
	if err != nil {
		t.Fatalf("implied rate precedence: %v", err)
	}
	linesImplied := env.loadJournalLinesForEntry(env.company.Id, resImplied.EntryID)
	if linesImplied[0].GetString("fx_rate") != "1.351234" || linesImplied[0].GetInt("debit_cents") != 1_351_234 {
		t.Fatalf("implied rate mismatch: rate=%q debit=%d", linesImplied[0].GetString("fx_rate"), linesImplied[0].GetInt("debit_cents"))
	}

	// 6. Home-only line on foreign account derives foreign cents using stored rate with half-up rounding.
	if _, err := svc.SetManualExchangeRate(ctx, env.actor, env.company.Id, ledger.ManualExchangeRateInput{
		ForeignCurrency: "USD",
		Rate:            "1.3487",
		RateDate:        "2026-04-01",
	}); err != nil {
		t.Fatalf("seed 1.3487 rate: %v", err)
	}
	resHomeOnly, err := svc.V1CreateJournalEntry(ctx, env.actor, env.company.Id, ledger.V1JournalSaveInput{
		Post:      true,
		EntryDate: "2026-04-01",
		Memo:      "Home-only line derives foreign cents half-up",
		Lines: []ledger.V1JournalLineInput{
			{AccountID: 201, DebitCents: 1_350_000}, // 1,350,000 / 1.3487 = 1,000,963.891... -> 1,000,964
			{AccountID: 203, CreditCents: 1_350_000},
		},
	})
	if err != nil {
		t.Fatalf("home-only auto FX: %v", err)
	}
	linesHomeOnly := env.loadJournalLinesForEntry(env.company.Id, resHomeOnly.EntryID)
	if linesHomeOnly[0].GetString("fx_rate") != "1.3487" || linesHomeOnly[0].GetInt("foreign_debit_cents") != 1_000_964 {
		t.Fatalf("home-only derived foreign mismatch: rate=%q foreign=%d want 1000964", linesHomeOnly[0].GetString("fx_rate"), linesHomeOnly[0].GetInt("foreign_debit_cents"))
	}

	// 7. Cents rounding: half-up multiplication and multi-line rounding plug using automatic stored rate.
	if _, err := svc.SetManualExchangeRate(ctx, env.actor, env.company.Id, ledger.ManualExchangeRateInput{
		ForeignCurrency: "USD",
		Rate:            "1.005",
		RateDate:        "2026-04-05",
	}); err != nil {
		t.Fatalf("seed 1.005 rate: %v", err)
	}
	resHalfUp, err := svc.V1CreateJournalEntry(ctx, env.actor, env.company.Id, ledger.V1JournalSaveInput{
		Post:      true,
		EntryDate: "2026-04-05",
		Memo:      "100 foreign cents * 1.005 = 100.5 -> 101 home cents",
		Lines: []ledger.V1JournalLineInput{
			{AccountID: 201, ForeignDebitCents: 100},
			{AccountID: 203, CreditCents: 101},
		},
	})
	if err != nil {
		t.Fatalf("half-up rounding entry: %v", err)
	}
	linesHalfUp := env.loadJournalLinesForEntry(env.company.Id, resHalfUp.EntryID)
	if linesHalfUp[0].GetInt("debit_cents") != 101 || linesHalfUp[0].GetString("fx_rate") != "1.005" {
		t.Fatalf("half-up mismatch: debit=%d rate=%q", linesHalfUp[0].GetInt("debit_cents"), linesHalfUp[0].GetString("fx_rate"))
	}

	// Rounding plug with auto-looked-up stored rate 1.5:
	// 0.01 + 0.01 USD debits round to 2 + 2 = 4; 0.02 USD credit rounds to 3 -> plugged to 4 on largest derived line.
	if _, err := svc.SetManualExchangeRate(ctx, env.actor, env.company.Id, ledger.ManualExchangeRateInput{
		ForeignCurrency: "USD",
		Rate:            "1.5",
		RateDate:        "2026-04-10",
	}); err != nil {
		t.Fatalf("seed 1.5 rate: %v", err)
	}
	resPlug, err := svc.V1CreateJournalEntry(ctx, env.actor, env.company.Id, ledger.V1JournalSaveInput{
		Post:      true,
		EntryDate: "2026-04-10",
		Memo:      "Auto-FX rounding plug balances derived foreign lines",
		Lines: []ledger.V1JournalLineInput{
			{AccountID: 201, ForeignDebitCents: 1},
			{AccountID: 201, ForeignDebitCents: 1},
			{AccountID: 202, ForeignCreditCents: 2},
		},
	})
	if err != nil {
		t.Fatalf("auto-FX rounding plug entry: %v", err)
	}
	linesPlug := env.loadJournalLinesForEntry(env.company.Id, resPlug.EntryID)
	if linesPlug[0].GetInt("debit_cents") != 2 || linesPlug[1].GetInt("debit_cents") != 2 || linesPlug[2].GetInt("credit_cents") != 4 {
		t.Fatalf("unexpected rounding plug result: debits=[%d,%d] credit=%d",
			linesPlug[0].GetInt("debit_cents"), linesPlug[1].GetInt("debit_cents"), linesPlug[2].GetInt("credit_cents"))
	}

	// 8. Updating an existing entry to a new entry_date re-resolves the stored rate for the new date.
	draft, err := svc.V1CreateJournalEntry(ctx, env.actor, env.company.Id, ledger.V1JournalSaveInput{
		Post:      false,
		EntryDate: "2026-02-15", // shared 1.30
		Memo:      "Draft to move across rate date",
		Lines: []ledger.V1JournalLineInput{
			{AccountID: 201, ForeignDebitCents: 100_000},
			{AccountID: 203, CreditCents: 130_000},
		},
	})
	if err != nil {
		t.Fatalf("create draft: %v", err)
	}
	if _, err := svc.V1UpdateJournalEntry(ctx, env.actor, env.company.Id, ledger.V1JournalSaveInput{
		EntryID:   draft.EntryID,
		EntryDate: "2026-03-05", // tenant override 1.40
		Memo:      "Moved to 2026-03-05",
		Lines: []ledger.V1JournalLineInput{
			{AccountID: 201, ForeignDebitCents: 100_000},
			{AccountID: 203, CreditCents: 140_000},
		},
	}); err != nil {
		t.Fatalf("update draft to new rate date: %v", err)
	}
	updatedLines := env.loadJournalLinesForEntry(env.company.Id, draft.EntryID)
	if updatedLines[0].GetString("fx_rate") != "1.4" || updatedLines[0].GetInt("debit_cents") != 140_000 {
		t.Fatalf("updated draft rate mismatch: rate=%q debit=%d", updatedLines[0].GetString("fx_rate"), updatedLines[0].GetInt("debit_cents"))
	}

	// 9. Exact half-up division (3 / 2 = 1.5 -> 2) and high-precision 8-decimal stored rate.
	if _, err := svc.SetManualExchangeRate(ctx, env.actor, env.company.Id, ledger.ManualExchangeRateInput{
		ForeignCurrency: "USD",
		Rate:            "2",
		RateDate:        "2026-04-12",
	}); err != nil {
		t.Fatalf("seed rate 2: %v", err)
	}
	resHalfDiv, err := svc.V1CreateJournalEntry(ctx, env.actor, env.company.Id, ledger.V1JournalSaveInput{
		Post:      true,
		EntryDate: "2026-04-12",
		Memo:      "3 home cents / 2 = 1.5 -> 2 foreign cents",
		Lines: []ledger.V1JournalLineInput{
			{AccountID: 201, DebitCents: 3},
			{AccountID: 203, CreditCents: 3},
		},
	})
	if err != nil {
		t.Fatalf("half-up division entry: %v", err)
	}
	linesHalfDiv := env.loadJournalLinesForEntry(env.company.Id, resHalfDiv.EntryID)
	if linesHalfDiv[0].GetInt("foreign_debit_cents") != 2 || linesHalfDiv[0].GetString("fx_rate") != "2" {
		t.Fatalf("half-up division mismatch: foreign=%d rate=%q", linesHalfDiv[0].GetInt("foreign_debit_cents"), linesHalfDiv[0].GetString("fx_rate"))
	}

	if _, err := svc.SetManualExchangeRate(ctx, env.actor, env.company.Id, ledger.ManualExchangeRateInput{
		ForeignCurrency: "USD",
		Rate:            "1.34567891",
		RateDate:        "2026-04-15",
	}); err != nil {
		t.Fatalf("seed 8-decimal rate: %v", err)
	}
	resPrecise, err := svc.V1CreateJournalEntry(ctx, env.actor, env.company.Id, ledger.V1JournalSaveInput{
		Post:      true,
		EntryDate: "2026-04-15",
		Memo:      "100000 * 1.34567891 = 134567.891 -> 134568",
		Lines: []ledger.V1JournalLineInput{
			{AccountID: 201, ForeignDebitCents: 100_000},
			{AccountID: 203, CreditCents: 134_568},
		},
	})
	if err != nil {
		t.Fatalf("8-decimal precision entry: %v", err)
	}
	linesPrecise := env.loadJournalLinesForEntry(env.company.Id, resPrecise.EntryID)
	if linesPrecise[0].GetInt("debit_cents") != 134_568 || linesPrecise[0].GetString("fx_rate") != "1.34567891" {
		t.Fatalf("8-decimal precision mismatch: debit=%d rate=%q", linesPrecise[0].GetInt("debit_cents"), linesPrecise[0].GetString("fx_rate"))
	}

	// 10. Strict tenant isolation in V1 journal when NO shared rate exists:
	// Company A has a EUR manual override; Company B has a EUR account and must get lines.0.fx_rate error.
	eurBankB := env.createFXAccount(companyB, 303, "1016", "EUR Chequing B", "asset", "bank", "debit", "EUR")
	if _, err := svc.SetManualExchangeRate(ctx, env.actor, env.company.Id, ledger.ManualExchangeRateInput{
		ForeignCurrency: "EUR",
		Rate:            "1.48",
		RateDate:        "2026-03-01",
	}); err != nil {
		t.Fatalf("seed company A EUR rate: %v", err)
	}
	_, err = svc.V1CreateJournalEntry(ctx, actorB, companyB.Id, ledger.V1JournalSaveInput{
		Post:      true,
		EntryDate: "2026-03-05",
		Memo:      "Company B must not see Company A's EUR override",
		Lines: []ledger.V1JournalLineInput{
			{AccountID: 303, ForeignDebitCents: 100_000},
			{AccountID: 302, CreditCents: 148_000},
		},
	})
	var eurFieldErr *ledger.V1FieldErrors
	if !errors.As(err, &eurFieldErr) || len(eurFieldErr.Fields["lines.0.fx_rate"]) == 0 {
		t.Fatalf("expected V1FieldErrors on lines.0.fx_rate for Company B EUR (no shared rate), got %v", err)
	}

	_ = eurBankB
	_ = usdBank
	_ = usdCard
	_ = obe
}
