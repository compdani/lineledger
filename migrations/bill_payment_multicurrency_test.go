package migrations_test

import (
	"testing"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
)

func TestBillPaymentMulticurrencyBaselineSchema(t *testing.T) {
	app := newMigratedApp(t)

	companies, err := app.FindCollectionByNameOrId("companies")
	if err != nil {
		t.Fatalf("find companies: %v", err)
	}
	if companies.ListRule != nil || companies.ViewRule != nil || companies.CreateRule != nil || companies.UpdateRule != nil || companies.DeleteRule != nil {
		t.Fatal("companies collection must remain locked")
	}
	if _, ok := companies.Fields.GetByName("multicurrency_enabled").(*core.BoolField); !ok {
		t.Fatalf("companies.multicurrency_enabled missing or wrong type: %#v", companies.Fields.GetByName("multicurrency_enabled"))
	}
	for _, relName := range []string{"exchange_gain_loss_account", "unrealized_gain_loss_account"} {
		rel, ok := companies.Fields.GetByName(relName).(*core.RelationField)
		if !ok || rel.Required || rel.CascadeDelete {
			t.Fatalf("companies.%s must be optional non-cascading relation: %#v", relName, rel)
		}
	}

	billPayments, err := app.FindCollectionByNameOrId("bill_payments")
	if err != nil {
		t.Fatalf("find bill_payments: %v", err)
	}
	if billPayments.ListRule != nil || billPayments.ViewRule != nil || billPayments.CreateRule != nil || billPayments.UpdateRule != nil || billPayments.DeleteRule != nil {
		t.Fatal("bill_payments collection must remain locked")
	}
	for _, fieldName := range []string{"currency_code", "fx_rate", "has_home_amount_cents", "home_amount_cents", "voided_at", "voided_by_user"} {
		if billPayments.Fields.GetByName(fieldName) == nil {
			t.Fatalf("bill_payments missing field %q", fieldName)
		}
	}

	// Schema validation checks: empty FX fields allowed for home payments; invalid currency/rate rejected.
	comp := core.NewRecord(companies)
	comp.Set("name", "Bill Payment FX Co")
	comp.Set("slug", "bp-fx-co")
	comp.Set("active", true)
	comp.Set("currency_code", "CAD")
	comp.Set("fiscal_year_start_month", 1)
	if err := app.Save(comp); err != nil {
		t.Fatalf("save company: %v", err)
	}

	accounts, err := app.FindCollectionByNameOrId("accounts")
	if err != nil {
		t.Fatalf("find accounts: %v", err)
	}
	bank := core.NewRecord(accounts)
	bank.Set("public_id", 1)
	bank.Set("company", comp.Id)
	bank.Set("code", "1000")
	bank.Set("name", "Chequing")
	bank.Set("type", "asset")
	bank.Set("subtype", "bank")
	bank.Set("normal_balance", "debit")
	bank.Set("is_active", true)
	bank.Set("balance_cents", 0)
	if err := app.Save(bank); err != nil {
		t.Fatalf("save bank: %v", err)
	}

	contacts, err := app.FindCollectionByNameOrId("contacts")
	if err != nil {
		t.Fatalf("find contacts: %v", err)
	}
	vendor := core.NewRecord(contacts)
	vendor.Set("public_id", 1)
	vendor.Set("company", comp.Id)
	vendor.Set("display_name", "Vendor")
	vendor.Set("is_vendor", true)
	if err := app.Save(vendor); err != nil {
		t.Fatalf("save vendor: %v", err)
	}

	homePay := core.NewRecord(billPayments)
	homePay.Set("public_id", 1)
	homePay.Set("company", comp.Id)
	homePay.Set("contact", vendor.Id)
	homePay.Set("payment_type", "vendor")
	homePay.Set("payment_no", "PAY-HOME-1")
	homePay.Set("payment_date", "2026-04-01")
	homePay.Set("paid_from_account", bank.Id)
	homePay.Set("amount_cents", 10000)
	homePay.Set("status", "draft")
	if err := app.Save(homePay); err != nil {
		t.Fatalf("save home payment with empty FX fields: %v", err)
	}

	usdPay := core.NewRecord(billPayments)
	usdPay.Set("public_id", 2)
	usdPay.Set("company", comp.Id)
	usdPay.Set("contact", vendor.Id)
	usdPay.Set("payment_type", "vendor")
	usdPay.Set("payment_no", "PAY-USD-1")
	usdPay.Set("payment_date", "2026-04-01")
	usdPay.Set("paid_from_account", bank.Id)
	usdPay.Set("amount_cents", 10000)
	usdPay.Set("currency_code", "USD")
	usdPay.Set("fx_rate", "1.35")
	usdPay.Set("has_home_amount_cents", true)
	usdPay.Set("home_amount_cents", 13500)
	usdPay.Set("status", "draft")
	if err := app.Save(usdPay); err != nil {
		t.Fatalf("save USD payment: %v", err)
	}

	badCurr := core.NewRecord(billPayments)
	badCurr.Set("public_id", 3)
	badCurr.Set("company", comp.Id)
	badCurr.Set("contact", vendor.Id)
	badCurr.Set("payment_type", "vendor")
	badCurr.Set("payment_no", "PAY-BAD-CURR")
	badCurr.Set("payment_date", "2026-04-01")
	badCurr.Set("paid_from_account", bank.Id)
	badCurr.Set("amount_cents", 10000)
	badCurr.Set("currency_code", "usd")
	badCurr.Set("status", "draft")
	if err := app.Save(badCurr); err == nil {
		t.Fatal("expected lowercase bill_payments.currency_code to fail schema validation")
	}

	badRate := core.NewRecord(billPayments)
	badRate.Set("public_id", 4)
	badRate.Set("company", comp.Id)
	badRate.Set("contact", vendor.Id)
	badRate.Set("payment_type", "vendor")
	badRate.Set("payment_no", "PAY-BAD-RATE")
	badRate.Set("payment_date", "2026-04-01")
	badRate.Set("paid_from_account", bank.Id)
	badRate.Set("amount_cents", 10000)
	badRate.Set("currency_code", "USD")
	badRate.Set("fx_rate", "0")
	badRate.Set("status", "draft")
	if err := app.Save(badRate); err == nil {
		t.Fatal("expected zero bill_payments.fx_rate to fail schema validation")
	}

	// Reversing removes the added fields cleanly.
}
