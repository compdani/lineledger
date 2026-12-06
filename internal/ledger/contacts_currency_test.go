package ledger_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/pocketbase/core"

	"github.com/compdani/lineledger/internal/audit"
	"github.com/compdani/lineledger/internal/ledger"
)

// setTestCompanyCurrency seeds one company_currencies row exactly as the
// Laravel EnableCompanyCurrency action would leave it, without creating the
// AR/AP control accounts these contact-only tests do not need.
func setTestCompanyCurrency(t *testing.T, app core.App, companyID, code string, active bool) *core.Record {
	t.Helper()
	col, err := app.FindCollectionByNameOrId(ledger.CollectionCompanyCurrencies)
	if err != nil {
		t.Fatalf("find company_currencies: %v", err)
	}
	rec := core.NewRecord(col)
	rec.Set("company", companyID)
	rec.Set("currency_code", code)
	rec.Set("is_home", false)
	rec.Set("is_active", active)
	if err := app.Save(rec); err != nil {
		t.Fatalf("seed company currency %s: %v", code, err)
	}
	return rec
}

func TestContactCurrencyDTOOmittedVersusReset(t *testing.T) {
	var omitted ledger.ContactInput
	if err := json.Unmarshal([]byte(`{"display_name":"Acme","is_customer":true}`), &omitted); err != nil {
		t.Fatal(err)
	}
	if omitted.CurrencyCode != nil {
		t.Fatalf("omitted currency decoded as %q", *omitted.CurrencyCode)
	}
	raw, err := json.Marshal(omitted)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "currency_code") {
		t.Fatalf("omitted currency re-marshaled: %s", raw)
	}

	var nullValue ledger.ContactInput
	if err := json.Unmarshal([]byte(`{"currency_code":null}`), &nullValue); err != nil {
		t.Fatal(err)
	}
	if nullValue.CurrencyCode != nil {
		t.Fatal("JSON null must decode as omitted, not an explicit reset")
	}

	var reset ledger.ContactInput
	if err := json.Unmarshal([]byte(`{"display_name":"Acme","currency_code":""}`), &reset); err != nil {
		t.Fatal(err)
	}
	if reset.CurrencyCode == nil || *reset.CurrencyCode != "" {
		t.Fatalf("explicit home reset decoded as %#v", reset.CurrencyCode)
	}
	raw, err = json.Marshal(reset)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"currency_code":""`) {
		t.Fatalf("explicit reset lost on roundtrip: %s", raw)
	}

	var supplied ledger.ContactInput
	if err := json.Unmarshal([]byte(`{"currency_code":" usd "}`), &supplied); err != nil {
		t.Fatal(err)
	}
	if supplied.CurrencyCode == nil || *supplied.CurrencyCode != " usd " {
		t.Fatalf("supplied currency decoded as %#v", supplied.CurrencyCode)
	}

	result := ledger.ContactResult{CurrencyCode: "USD"}
	raw, err = json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"currency_code":"USD"`) {
		t.Fatalf("result currency missing from JSON: %s", raw)
	}
	var roundTrip ledger.ContactResult
	if err := json.Unmarshal(raw, &roundTrip); err != nil {
		t.Fatal(err)
	}
	if roundTrip.CurrencyCode != "USD" {
		t.Fatalf("result currency roundtrip = %q", roundTrip.CurrencyCode)
	}
}

func TestContactCurrencySaveValidationAndPreservation(t *testing.T) {
	env := newAccountEnv(t)
	svc := ledger.NewService(env.app, env.access)
	ctx := context.Background()

	setTestCompanyCurrency(t, env.app, env.company.Id, "USD", true)
	setTestCompanyCurrency(t, env.app, env.company.Id, "EUR", true)
	setTestCompanyCurrency(t, env.app, env.company.Id, "GBP", false)
	// JPY is a known zero-decimal currency: schema-legal but not selectable.
	setTestCompanyCurrency(t, env.app, env.company.Id, "JPY", true)

	usd := " usd "
	created, err := svc.SaveContact(ctx, env.actor, env.company.Id, ledger.ContactInput{
		DisplayName: "US Vendor", IsVendor: true, Active: true, CurrencyCode: &usd,
	})
	if err != nil {
		t.Fatalf("create USD vendor: %v", err)
	}
	if created.CurrencyCode != "USD" {
		t.Fatalf("created currency = %q, want USD", created.CurrencyCode)
	}
	stored := contactByPublicID(t, env.app, env.company.Id, created.ID)
	if stored.GetString("currency_code") != "USD" {
		t.Fatalf("stored currency = %q, want USD", stored.GetString("currency_code"))
	}
	if contactAuditCount(t, env.app, "contact.created") != 1 {
		t.Fatal("create did not write one audit row")
	}

	// Disabled, unrecognized, unsupported, and malformed codes are refused.
	for _, tc := range []struct {
		name string
		code string
	}{
		{"disabled", "GBP"},
		{"unrecognized", "ZZZ"},
		{"unsupported zero-decimal", "JPY"},
		{"malformed", "US"},
	} {
		code := tc.code
		if _, err := svc.SaveContact(ctx, env.actor, env.company.Id, ledger.ContactInput{
			DisplayName: "Refused " + tc.name, IsVendor: true, Active: true, CurrencyCode: &code,
		}); !errors.Is(err, ledger.ErrInvalidContact) {
			t.Fatalf("%s currency err = %v, want ErrInvalidContact", tc.name, err)
		}
	}

	// Another tenant cannot borrow this tenant's enabled currency.
	if _, err := svc.SaveContact(ctx, env.otherActor, env.other.Id, ledger.ContactInput{
		DisplayName: "Opposite Tenant", IsCustomer: true, Active: true, CurrencyCode: &usd,
	}); !errors.Is(err, ledger.ErrInvalidContact) {
		t.Fatalf("cross-tenant currency err = %v, want ErrInvalidContact", err)
	}

	// An omitted currency creates a home contact, and the company's own code is
	// normalized to the same empty home representation as the contact form.
	homeCreate, err := svc.SaveContact(ctx, env.actor, env.company.Id, ledger.ContactInput{
		DisplayName: "Home Default", IsCustomer: true, Active: true,
	})
	if err != nil || homeCreate.CurrencyCode != "" {
		t.Fatalf("omitted create currency = %+v, err=%v", homeCreate, err)
	}
	homeCode := "cad"
	homeExplicit, err := svc.SaveContact(ctx, env.actor, env.company.Id, ledger.ContactInput{
		DisplayName: "Home Explicit", IsCustomer: true, Active: true, CurrencyCode: &homeCode,
	})
	if err != nil || homeExplicit.CurrencyCode != "" {
		t.Fatalf("home-code create currency = %+v, err=%v", homeExplicit, err)
	}

	// Omitting the field preserves the stored currency and is a true no-op, so
	// even a stale ExpectedUpdated still succeeds.
	unchanged, err := svc.SaveContact(ctx, env.actor, env.company.Id, ledger.ContactInput{
		ID: created.ID, ExpectedUpdated: "1999-01-01 00:00:00.000Z",
		DisplayName: "US Vendor", IsVendor: true, Active: true,
	})
	if err != nil {
		t.Fatalf("omitted currency update: %v", err)
	}
	if unchanged.CurrencyCode != "USD" || unchanged.Updated != created.Updated {
		t.Fatalf("omitted currency changed the contact: %+v", unchanged)
	}
	if contactAuditCount(t, env.app, "contact.updated") != 0 {
		t.Fatal("omitted currency no-op wrote an audit row")
	}

	renamed, err := svc.SaveContact(ctx, env.actor, env.company.Id, ledger.ContactInput{
		ID: created.ID, ExpectedUpdated: created.Updated,
		DisplayName: "US Vendor Ltd", IsVendor: true, Active: true,
	})
	if err != nil {
		t.Fatalf("rename with omitted currency: %v", err)
	}
	if renamed.CurrencyCode != "USD" || renamed.Updated == created.Updated {
		t.Fatalf("rename lost currency: %+v", renamed)
	}

	home := ""
	resetHome, err := svc.SaveContact(ctx, env.actor, env.company.Id, ledger.ContactInput{
		ID: created.ID, ExpectedUpdated: renamed.Updated,
		DisplayName: "US Vendor Ltd", IsVendor: true, Active: true, CurrencyCode: &home,
	})
	if err != nil {
		t.Fatalf("currency-only reset: %v", err)
	}
	if resetHome.CurrencyCode != "" {
		t.Fatalf("currency after reset = %q", resetHome.CurrencyCode)
	}
	restored, err := svc.SaveContact(ctx, env.actor, env.company.Id, ledger.ContactInput{
		ID: created.ID, ExpectedUpdated: resetHome.Updated,
		DisplayName: "US Vendor Ltd", IsVendor: true, Active: true, CurrencyCode: &usd,
	})
	if err != nil {
		t.Fatalf("set currency after reset: %v", err)
	}
	if restored.CurrencyCode != "USD" {
		t.Fatalf("currency after restore = %q", restored.CurrencyCode)
	}
	// A stale token cannot change only the currency.
	if _, err := svc.SaveContact(ctx, env.actor, env.company.Id, ledger.ContactInput{
		ID: created.ID, ExpectedUpdated: renamed.Updated,
		DisplayName: "US Vendor Ltd", IsVendor: true, Active: true, CurrencyCode: &home,
	}); !errors.Is(err, ledger.ErrContactConflict) {
		t.Fatalf("stale currency-only update err = %v, want ErrContactConflict", err)
	}
	if got := contactByPublicID(t, env.app, env.company.Id, created.ID).GetString("currency_code"); got != "USD" {
		t.Fatalf("stale currency-only update stored %q", got)
	}

	// A currency-only reset must still write an audit row and advance updated.
	beforeReset := contactAuditCount(t, env.app, "contact.updated")
	currencyReset, err := svc.SaveContact(ctx, env.actor, env.company.Id, ledger.ContactInput{
		ID: created.ID, ExpectedUpdated: restored.Updated,
		DisplayName: "US Vendor Ltd", IsVendor: true, Active: true, CurrencyCode: &home,
	})
	if err != nil {
		t.Fatalf("currency-only home reset: %v", err)
	}
	if currencyReset.CurrencyCode != "" || currencyReset.Updated == restored.Updated {
		t.Fatalf("home reset did not write: %+v", currencyReset)
	}
	if got := contactAuditCount(t, env.app, "contact.updated"); got != beforeReset+1 {
		t.Fatalf("currency-only reset audit rows = %d, want %d", got, beforeReset+1)
	}

	// Once the contact has an invoice, Laravel ignores a supplied currency and
	// keeps the stored one while still applying the other fields.
	reSet, err := svc.SaveContact(ctx, env.actor, env.company.Id, ledger.ContactInput{
		ID: created.ID, ExpectedUpdated: currencyReset.Updated,
		DisplayName: "US Vendor Ltd", IsVendor: true, Active: true, CurrencyCode: &usd,
	})
	if err != nil {
		t.Fatalf("re-set USD: %v", err)
	}
	lockedContact, err := svc.SaveContact(ctx, env.actor, env.company.Id, ledger.ContactInput{
		ID: created.ID, ExpectedUpdated: reSet.Updated,
		DisplayName: "US Vendor Ltd", IsVendor: true, Active: true, CurrencyCode: &usd,
	})
	if err != nil {
		t.Fatalf("refresh locked contact: %v", err)
	}
	storedRec := contactByPublicID(t, env.app, env.company.Id, created.ID)
	insertContactInvoice(t, env, env.company, storedRec, 881001, "INV-CURRENCY-LOCK")

	eur := "EUR"
	lockedUpdate, err := svc.SaveContact(ctx, env.actor, env.company.Id, ledger.ContactInput{
		ID: created.ID, ExpectedUpdated: lockedContact.Updated,
		DisplayName: "US Vendor Locked", IsVendor: true, Active: true, CurrencyCode: &eur,
	})
	if err != nil {
		t.Fatalf("locked currency update: %v", err)
	}
	if lockedUpdate.CurrencyCode != "USD" || lockedUpdate.DisplayName != "US Vendor Locked" {
		t.Fatalf("locked update = %+v", lockedUpdate)
	}
	lockedHome, err := svc.SaveContact(ctx, env.actor, env.company.Id, ledger.ContactInput{
		ID: created.ID, ExpectedUpdated: lockedUpdate.Updated,
		DisplayName: "US Vendor Locked", IsVendor: true, Active: true, CurrencyCode: &home,
	})
	if err != nil {
		t.Fatalf("locked home reset: %v", err)
	}
	if lockedHome.CurrencyCode != "USD" {
		t.Fatalf("locked home reset changed currency to %q", lockedHome.CurrencyCode)
	}

	// The lock ignores soft-deleted transaction rows, matching Eloquent's
	// SoftDeletes scope; a delete is still a 404 for the contact itself.
	deleted, err := svc.SaveContact(ctx, env.actor, env.company.Id, ledger.ContactInput{
		DisplayName: "Deleted Vendor", IsVendor: true, Active: true, CurrencyCode: &usd,
	})
	if err != nil {
		t.Fatalf("create deleted vendor: %v", err)
	}
	deletedRec := contactByPublicID(t, env.app, env.company.Id, deleted.ID)
	deletedRec.Set("deleted_at", time.Now().UTC())
	if err := env.app.Save(deletedRec); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SaveContact(ctx, env.actor, env.company.Id, ledger.ContactInput{
		ID: deleted.ID, ExpectedUpdated: deleted.Updated,
		DisplayName: "Resurrect", IsVendor: true, Active: true, CurrencyCode: &home,
	}); !errors.Is(err, ledger.ErrContactNotFound) {
		t.Fatalf("soft-deleted currency update err = %v, want ErrContactNotFound", err)
	}
	if got := contactByPublicID(t, env.app, env.company.Id, deleted.ID).GetString("currency_code"); got != "USD" {
		t.Fatalf("soft-deleted currency changed to %q", got)
	}

	report, err := audit.Verify(env.app, env.company.Id)
	if err != nil {
		t.Fatal(err)
	}
	if !report.OK {
		t.Fatalf("contact currency audit chain = %+v", report)
	}
}

func TestContactCurrencyMergeSafety(t *testing.T) {
	env := newAccountEnv(t)
	svc := ledger.NewService(env.app, env.access)
	ctx := context.Background()
	setTestCompanyCurrency(t, env.app, env.company.Id, "USD", true)
	setTestCompanyCurrency(t, env.app, env.company.Id, "EUR", true)

	usd, eur := "USD", "EUR"
	sourceUSD, err := svc.SaveContact(ctx, env.actor, env.company.Id, ledger.ContactInput{
		DisplayName: "US Duplicate", IsVendor: true, Active: true, CurrencyCode: &usd,
	})
	if err != nil {
		t.Fatal(err)
	}
	targetEUR, err := svc.SaveContact(ctx, env.actor, env.company.Id, ledger.ContactInput{
		DisplayName: "EU Survivor", IsVendor: true, Active: true, CurrencyCode: &eur,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.MergeContact(ctx, env.actor, env.company.Id, sourceUSD.ID, targetEUR.ID); !errors.Is(err, ledger.ErrContactCurrencyMismatch) {
		t.Fatalf("cross-currency merge err = %v, want ErrContactCurrencyMismatch", err)
	}
	if got := contactByPublicID(t, env.app, env.company.Id, sourceUSD.ID); got.GetBool("is_active") == false || !got.GetDateTime("deleted_at").IsZero() {
		t.Fatal("refused cross-currency merge touched the source")
	}
	if contactAuditCount(t, env.app, "contact.merged") != 0 {
		t.Fatal("refused merge wrote an audit row")
	}

	targetUSD, err := svc.SaveContact(ctx, env.actor, env.company.Id, ledger.ContactInput{
		DisplayName: "US Survivor", Phone: "555", IsVendor: true, Active: true, CurrencyCode: &usd,
	})
	if err != nil {
		t.Fatal(err)
	}
	merged, err := svc.MergeContact(ctx, env.actor, env.company.Id, sourceUSD.ID, targetUSD.ID)
	if err != nil {
		t.Fatalf("same-currency merge: %v", err)
	}
	if merged.Target.CurrencyCode != "USD" || merged.Target.ID != targetUSD.ID || len(merged.MovedReferences) != 0 {
		t.Fatalf("merge result = %+v", merged)
	}
	if got := contactByPublicID(t, env.app, env.company.Id, targetUSD.ID).GetString("currency_code"); got != "USD" {
		t.Fatalf("merge target currency = %q", got)
	}
}

func TestContactCurrencyVendorDefaultReachesSaveBill(t *testing.T) {
	ctx := context.Background()
	f := newBillFXTestFixture(t, true)

	usd := "usd"
	vendor, err := f.svc.SaveContact(ctx, f.env.actor, f.company.Id, ledger.ContactInput{
		DisplayName: "Contact Save Vendor", IsVendor: true, Active: true, CurrencyCode: &usd,
	})
	if err != nil {
		t.Fatalf("create vendor through SaveContact: %v", err)
	}
	if vendor.CurrencyCode != "USD" {
		t.Fatalf("vendor currency = %q, want USD", vendor.CurrencyCode)
	}

	draft, err := f.svc.SaveBill(ctx, f.env.actor, f.company.Id, ledger.BillInput{
		ContactID: vendor.ID,
		BillNo:    "CONTACT-CURRENCY-1",
		BillDate:  "2026-03-01",
		DueDate:   "2026-03-31",
		Lines:     []ledger.DocumentLineInput{{AccountID: 7106, Description: "Hosting", Quantity: "1", UnitPriceCents: 2500}},
	})
	if err != nil {
		t.Fatalf("SaveBill with contact-created vendor: %v", err)
	}
	if draft.CurrencyCode != "USD" {
		t.Fatalf("SaveBill inherited %q, want USD from contact", draft.CurrencyCode)
	}

	home := ""
	homeVendor, err := f.svc.SaveContact(ctx, f.env.actor, f.company.Id, ledger.ContactInput{
		DisplayName: "Home Vendor", IsVendor: true, Active: true, CurrencyCode: &home,
	})
	if err != nil {
		t.Fatalf("create home vendor: %v", err)
	}
	homeDraft, err := f.svc.SaveBill(ctx, f.env.actor, f.company.Id, ledger.BillInput{
		ContactID: homeVendor.ID,
		BillNo:    "CONTACT-CURRENCY-HOME",
		BillDate:  "2026-03-01",
		DueDate:   "2026-03-31",
		Lines:     []ledger.DocumentLineInput{{AccountID: 7106, Description: "Local", Quantity: "1", UnitPriceCents: 2500}},
	})
	if err != nil {
		t.Fatalf("SaveBill with home vendor: %v", err)
	}
	if homeDraft.CurrencyCode != "" {
		t.Fatalf("home SaveBill inherited %q, want home", homeDraft.CurrencyCode)
	}
}
