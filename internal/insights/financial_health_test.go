package insights

import (
	"testing"
	"time"
)

func TestFinancialHealthUsesNaturalGLBalancesAndNetBurn(t *testing.T) {
	today := time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC)
	f := newFigureFixture(t, today)
	company := f.company("financial-health", map[string]any{"fiscal_year_start_month": 11, "currency_code": "USD"})
	other := f.company("foreign-health", nil)
	cash := f.account(company, 1, "1000", "asset", "bank", "debit", 0)
	ar := f.account(company, 2, "1100", "asset", "accounts_receivable", "debit", 0)
	ap := f.account(company, 3, "2000", "liability", "accounts_payable", "credit", 0)
	inventory := f.account(company, 4, "1400", "asset", "inventory", "debit", 0)
	longTerm := f.account(company, 5, "2800", "liability", "long_term_liability", "credit", 0)
	investment := f.account(company, 6, "1500", "asset", "other_asset", "debit", 0)
	equity := f.account(company, 7, "3000", "equity", "owner_equity", "credit", 0)
	income := f.account(company, 8, "4000", "income", "income", "credit", 0)
	expense := f.account(company, 9, "6100", "expense", "expense", "debit", 0)
	cogs := f.account(company, 10, "5100", "expense", "cost_of_goods_sold", "debit", 0)
	f.balancedEntry(company, "OPEN", "2026-08-31", cash, equity, 3_500_000)
	f.balancedEntry(company, "LONG", "2026-10-31", investment, longTerm, 1_500_000)
	f.balancedEntry(company, "STOCK", "2026-11-01", inventory, ap, 500_000)
	f.balancedEntry(company, "SALE", "2026-11-01", ar, income, 250_000)
	f.balancedEntry(company, "COGS", "2026-11-30", cogs, inventory, 100_000)
	f.balancedEntry(company, "EXPENSE", "2026-11-30", expense, cash, 500_000)
	f.balancedEntry(company, "PRIOR-INCOME", "2026-09-01", cash, income, 50_000)
	f.balancedEntry(company, "PRIOR-EXPENSE", "2026-10-31", expense, cash, 50_000)
	f.invoice(company, "OPEN-IS-NOT-GL", "2026-11-02", "2026-11-29", "posted", 888_888, 0, 0, nil)
	f.line(other, f.entry(other, "FOREIGN", "2026-11-02"), cash, "2026-11-02", 2_000_000, 0)
	f.line(company, f.entry(other, "FOREIGN-HEADER", "2026-11-02"), cash, "2026-11-02", 2_000_000, 0)
	f.line(company, f.entry(company, "FOREIGN-ACCOUNT", "2026-11-02"),
		f.account(other, 11, "1999", "asset", "bank", "debit", 0), "2026-11-02", 2_000_000, 0)

	health, err := financialHealth(f.app, company, today)
	if err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]int64{
		"cash": 3_000_000, "ar": 250_000, "ap": 500_000, "inventory": 400_000,
		"current_assets": 3_650_000, "current_liabilities": 500_000, "revenue": 250_000,
		"cogs": 100_000, "gross_profit": 150_000, "operating_expense": 500_000, "net_income": -350_000,
	} {
		if got := health.Period[key+"_cents"].Cents; got != want {
			t.Errorf("%s = %d, want %d", key, got, want)
		}
	}
	for key, want := range map[string]string{
		"current_ratio": "7.30×", "quick_ratio": "6.50×", "gross_margin": "60%",
		"net_margin": "-140%", "dso_days": "30 days", "dpo_days": "150 days", "cash_runway_months": "25.7 months",
	} {
		if got := health.Ratios[key].Display; got != want {
			t.Errorf("%s = %q, want %q", key, got, want)
		}
	}
	if !health.HasData || health.Period["net_income_cents"].Display != "-$3,500" {
		t.Errorf("unexpected financial health display: %+v", health)
	}
	series, err := financialMonthlySeries(f.app, company, today, 3)
	if err != nil || len(series) != 3 || series[0].Month != "2026-09-01" || series[0].Label != "Sep 2026" ||
		series[0].Net.Cents != 50_000 || series[1].Net.Cents != -50_000 || series[2].Net.Cents != -350_000 {
		t.Fatalf("monthly series = %+v, %v", series, err)
	}
	if got := cashRunway(0, nil); got != (ratioValue{Display: "—"}) {
		t.Fatalf("runway without series = %+v", got)
	}
	emptyCompany := f.company("empty-health", nil)
	empty, err := financialHealth(f.app, emptyCompany, today)
	if err != nil || empty.HasData || empty.Ratios["dso_days"] != (ratioValue{Display: "—"}) ||
		empty.Ratios["current_ratio"] != (ratioValue{Display: "—"}) ||
		empty.Ratios["cash_runway_months"] != (ratioValue{Display: "Not burning cash"}) {
		t.Fatalf("empty financial health = %+v, %v", empty, err)
	}
}

func TestFinancialHealthUsesOnlyCurrentSubtypesAndFallsBackForDPO(t *testing.T) {
	today := time.Date(2026, 6, 30, 0, 0, 0, 0, time.UTC)
	f := newFigureFixture(t, today)
	company := f.company("current-health", map[string]any{"fiscal_year_start_month": 1, "currency_code": "USD"})
	cash := f.account(company, 1, "1000", "asset", "bank", "debit", 0)
	undeposited := f.account(company, 2, "1010", "asset", "undeposited_funds", "debit", 0)
	currentAsset := f.account(company, 3, "1200", "asset", "current_asset", "debit", 0)
	ar := f.account(company, 4, "1100", "asset", "accounts_receivable", "debit", 0)
	inventory := f.account(company, 5, "1400", "asset", "inventory", "debit", 0)
	fixed := f.account(company, 6, "1800", "asset", "fixed_asset", "debit", 0)
	otherAsset := f.account(company, 7, "1900", "asset", "other_asset", "debit", 0)
	ap := f.account(company, 8, "2000", "liability", "accounts_payable", "credit", 0)
	card := f.account(company, 9, "2100", "liability", "credit_card", "credit", 0)
	tax := f.account(company, 10, "2200", "liability", "tax_payable", "credit", 0)
	currentLiability := f.account(company, 11, "2300", "liability", "current_liability", "credit", 0)
	longTerm := f.account(company, 12, "2800", "liability", "long_term_liability", "credit", 0)
	equity := f.account(company, 13, "3000", "equity", "owner_equity", "credit", 0)
	expense := f.account(company, 14, "6100", "expense", "expense", "debit", 0)
	f.balancedEntry(company, "CASH", "2026-01-02", cash, equity, 300_000)
	f.balancedEntry(company, "UNDEPOSITED", "2026-01-02", undeposited, equity, 100_000)
	f.balancedEntry(company, "CURRENT", "2026-01-02", currentAsset, equity, 200_000)
	f.balancedEntry(company, "AR", "2026-01-02", ar, equity, 400_000)
	f.balancedEntry(company, "INVENTORY", "2026-01-02", inventory, equity, 500_000)
	f.balancedEntry(company, "FIXED", "2026-01-02", fixed, equity, 900_000)
	f.balancedEntry(company, "OTHER", "2026-01-02", otherAsset, equity, 900_000)
	f.balancedEntry(company, "AP", "2026-01-02", equity, ap, 100_000)
	f.balancedEntry(company, "CARD", "2026-01-02", equity, card, 200_000)
	f.balancedEntry(company, "TAX", "2026-01-02", equity, tax, 300_000)
	f.balancedEntry(company, "CURRENT-LIABILITY", "2026-01-02", equity, currentLiability, 400_000)
	f.balancedEntry(company, "LONG-TERM", "2026-01-02", equity, longTerm, 900_000)
	f.balancedEntry(company, "EXPENSE", "2026-02-01", expense, cash, 100_000)

	health, err := financialHealth(f.app, company, today)
	if err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]int64{
		"current_assets": 1_400_000, "current_liabilities": 1_000_000,
		"cash": 300_000, "ar": 400_000, "ap": 100_000, "inventory": 500_000,
		"revenue": 0, "cogs": 0, "operating_expense": 100_000, "net_income": -100_000,
	} {
		if got := health.Period[key+"_cents"].Cents; got != want {
			t.Errorf("%s = %d, want %d", key, got, want)
		}
	}
	for key, want := range map[string]string{
		"current_ratio": "1.40×", "quick_ratio": "0.90×", "gross_margin": "—",
		"net_margin": "—", "dso_days": "—", "dpo_days": "181 days", "cash_runway_months": "Not burning cash",
	} {
		if got := health.Ratios[key].Display; got != want {
			t.Errorf("%s = %q, want %q", key, got, want)
		}
	}
}

func TestFinancialRatioDisplayFormats(t *testing.T) {
	for _, tc := range []struct {
		numerator, denominator, scale int64
		style, want                   string
	}{
		{123456, 100, 1, "multiple", "1,234.56×"},
		{0, 100, 1, "multiple", "0.00×"},
		{-150, 100, 1, "multiple", "-1.50×"},
		{3, 2, 1, "percent", "150%"},
		{-3, 2, 1, "percent", "-150%"},
		{0, 2, 1, "percent", "0%"},
		{1, 1, 1, "days", "1 day"},
		{0, 1, 1, "days", "0 days"},
		{3, 2, 1, "days", "2 days"},
		{0, 0, 1, "multiple", "—"},
	} {
		if got := healthRatio(tc.numerator, tc.denominator, tc.scale, tc.style).Display; got != tc.want {
			t.Errorf("healthRatio(%d,%d,%d,%q) = %q, want %q", tc.numerator, tc.denominator, tc.scale, tc.style, got, tc.want)
		}
	}
	for _, tc := range []struct {
		cash int64
		net  int64
		want string
	}{
		{3_000_000, -350_000, "25.7 months"},
		{100_000, -300_000, "1 month"},
		{100000, 0, "Not burning cash"},
		{0, -100000, "0 months"},
	} {
		series := []financialMonth{{Net: healthValue{Cents: tc.net / 3}}, {Net: healthValue{Cents: tc.net / 3}}, {Net: healthValue{Cents: tc.net - 2*(tc.net/3)}}}
		if got := cashRunway(tc.cash, series).Display; got != tc.want {
			t.Errorf("cashRunway(%d,%d) = %q, want %q", tc.cash, tc.net, got, tc.want)
		}
	}
}
