package migrations_test

import (
	"testing"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
)

func TestBillMulticurrencyBaselineSchema(t *testing.T) {
	app := newMigratedApp(t)

	// Verify company_currencies is a locked base collection with expected relations and fields.
	cc, err := app.FindCollectionByNameOrId("company_currencies")
	if err != nil {
		t.Fatalf("find company_currencies collection: %v", err)
	}
	if cc.Type != core.CollectionTypeBase {
		t.Fatalf("company_currencies type = %q, want base", cc.Type)
	}
	if cc.ListRule != nil || cc.ViewRule != nil || cc.CreateRule != nil || cc.UpdateRule != nil || cc.DeleteRule != nil {
		t.Fatalf("company_currencies must stay locked (all API rules nil)")
	}
	if compRel, ok := cc.Fields.GetByName("company").(*core.RelationField); !ok || !compRel.Required || !compRel.CascadeDelete {
		t.Fatalf("company_currencies.company must be required cascading relation: %#v", compRel)
	}
	for _, relName := range []string{"ar_account", "ap_account", "gain_loss_account"} {
		rel, ok := cc.Fields.GetByName(relName).(*core.RelationField)
		if !ok || rel.Required || rel.CascadeDelete {
			t.Fatalf("company_currencies.%s must be optional non-cascading relation: %#v", relName, rel)
		}
	}
	for _, fieldName := range []string{"company", "currency_code", "is_home", "is_active", "ar_account", "ap_account", "gain_loss_account"} {
		if cc.Fields.GetByName(fieldName) == nil {
			t.Fatalf("company_currencies missing field %q", fieldName)
		}
	}
	assertHasIndexContaining(t, cc, "idx_company_currencies_company_code")
	assertHasIndexContaining(t, cc, "idx_company_currencies_company_active")

	// Verify contacts.currency_code and bills FX columns exist and remain optional.
	contacts, err := app.FindCollectionByNameOrId("contacts")
	if err != nil {
		t.Fatalf("find contacts collection: %v", err)
	}
	if f, ok := contacts.Fields.GetByName("currency_code").(*core.TextField); !ok || f.Required || f.Max != 3 {
		t.Fatalf("unexpected contacts.currency_code field: %#v", contacts.Fields.GetByName("currency_code"))
	}

	bills, err := app.FindCollectionByNameOrId("bills")
	if err != nil {
		t.Fatalf("find bills collection: %v", err)
	}
	for _, fieldName := range []string{"currency_code", "fx_rate", "has_home_total_cents", "home_total_cents"} {
		if bills.Fields.GetByName(fieldName) == nil {
			t.Fatalf("bills missing field %q", fieldName)
		}
	}

	// Verify field validation: empty strings allowed on home contacts/bills, malformed values rejected.
	companiesCol, err := app.FindCollectionByNameOrId("companies")
	if err != nil {
		t.Fatalf("find companies: %v", err)
	}
	compRec := core.NewRecord(companiesCol)
	compRec.Set("name", "FX Test Co")
	compRec.Set("slug", "fx-test-co")
	compRec.Set("active", true)
	compRec.Set("currency_code", "CAD")
	compRec.Set("fiscal_year_start_month", 1)
	if err := app.Save(compRec); err != nil {
		t.Fatalf("save test company: %v", err)
	}

	homeContact := core.NewRecord(contacts)
	homeContact.Set("public_id", 1)
	homeContact.Set("company", compRec.Id)
	homeContact.Set("display_name", "Home Vendor")
	homeContact.Set("is_vendor", true)
	if err := app.Save(homeContact); err != nil {
		t.Fatalf("save home contact with empty currency_code: %v", err)
	}

	badContact := core.NewRecord(contacts)
	badContact.Set("public_id", 2)
	badContact.Set("company", compRec.Id)
	badContact.Set("display_name", "Bad Vendor")
	badContact.Set("is_vendor", true)
	badContact.Set("currency_code", "usd")
	if err := app.Save(badContact); err == nil {
		t.Fatal("expected lowercase contacts.currency_code to fail schema validation")
	}

	homeBill := core.NewRecord(bills)
	homeBill.Set("public_id", 1)
	homeBill.Set("company", compRec.Id)
	homeBill.Set("contact", homeContact.Id)
	homeBill.Set("bill_type", "vendor")
	homeBill.Set("bill_no", "BILL-HOME-1")
	homeBill.Set("bill_date", "2026-03-01")
	homeBill.Set("due_date", "2026-03-31")
	homeBill.Set("status", "draft")
	homeBill.Set("subtotal_cents", 1000)
	homeBill.Set("tax_cents", 0)
	homeBill.Set("total_cents", 1000)
	if err := app.Save(homeBill); err != nil {
		t.Fatalf("save home bill with empty FX fields: %v", err)
	}

	badBill := core.NewRecord(bills)
	badBill.Set("public_id", 2)
	badBill.Set("company", compRec.Id)
	badBill.Set("contact", homeContact.Id)
	badBill.Set("bill_type", "vendor")
	badBill.Set("bill_no", "BILL-BAD-RATE")
	badBill.Set("bill_date", "2026-03-01")
	badBill.Set("due_date", "2026-03-31")
	badBill.Set("status", "draft")
	badBill.Set("subtotal_cents", 1000)
	badBill.Set("tax_cents", 0)
	badBill.Set("total_cents", 1000)
	badBill.Set("currency_code", "USD")
	badBill.Set("fx_rate", "0")
	if err := app.Save(badBill); err == nil {
		t.Fatal("expected zero bills.fx_rate to fail schema validation")
	}

	ccRec1 := core.NewRecord(cc)
	ccRec1.Set("company", compRec.Id)
	ccRec1.Set("currency_code", "USD")
	ccRec1.Set("is_home", false)
	ccRec1.Set("is_active", true)
	if err := app.Save(ccRec1); err != nil {
		t.Fatalf("save company_currencies USD: %v", err)
	}
	ccDup := core.NewRecord(cc)
	ccDup.Set("company", compRec.Id)
	ccDup.Set("currency_code", "USD")
	ccDup.Set("is_home", false)
	ccDup.Set("is_active", true)
	if err := app.Save(ccDup); err == nil {
		t.Fatal("expected duplicate (company, currency_code) to fail unique index")
	}
}
