package apiv1

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"

	"github.com/compdani/lineledger/internal/audit"
	"github.com/compdani/lineledger/internal/ledger"
)

func TestAccountDefaultTaxCodeRoundTripOmissionNullAndDelete(t *testing.T) {
	a := newAPITest(t)
	writer := a.issue(a.path, a.token, `["accounts:write"]`)
	reader := a.issue(a.path, a.token, `["accounting:read"]`)
	taxWriter := a.issue(a.path, a.token, `["tax-codes:write"]`)

	payable := a.journalAccount(a.company.Id, 2200, "2200", "GST Payable", "liability", "tax_payable", "credit", "")
	agency := a.journalTaxAgency(a.company.Id, 601, "State Revenue", payable.Id)
	gst := a.journalTaxCode(a.company.Id, agency.Id, 701, "GST", "GST 5%", "5", true)
	hst := a.journalTaxCode(a.company.Id, agency.Id, 702, "HST", "HST 13%", "13", true)
	inactive := a.journalTaxCode(a.company.Id, agency.Id, 703, "OLD", "Inactive Tax", "7", false)

	other := a.createCompany("second")
	otherPayable := a.journalAccount(other.Id, 3200, "2200", "Other GST Payable", "liability", "tax_payable", "credit", "")
	otherAgency := a.journalTaxAgency(other.Id, 602, "Other State Revenue", otherPayable.Id)
	foreign := a.journalTaxCode(other.Id, otherAgency.Id, 801, "GST", "Foreign GST", "5", true)

	base := `{"code":"7811","name":"Consulting Income","subtype":"income"}`
	created := readData[accountResource](t, a.request(http.MethodPost, accountsURL, writer.Plaintext, "",
		base[:len(base)-1]+`,"default_tax_code_id":701}`, 201))
	if created.DefaultTaxCodeID == nil || *created.DefaultTaxCodeID != 701 || created.Type != "income" {
		t.Fatalf("create did not return the tax code public id: %+v", created)
	}
	stored, err := accountRecord(a.app, a.company.Id, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.GetString("default_tax_code") != gst.Id {
		t.Fatalf("native default_tax_code = %q, want tax code record %s", stored.GetString("default_tax_code"), gst.Id)
	}

	path := fmt.Sprintf("%s/%d", accountsURL, created.ID)
	shown := readData[accountResource](t, a.request(http.MethodGet, path, reader.Plaintext, "", "", 200))
	if shown.DefaultTaxCodeID == nil || *shown.DefaultTaxCodeID != 701 {
		t.Fatalf("show did not project default_tax_code_id: %+v", shown)
	}
	var list struct {
		Data []accountResource `json:"data"`
	}
	listRes := a.request(http.MethodGet, accountsURL+"?search=7811", reader.Plaintext, "", "", 200)
	if err := json.Unmarshal(listRes.Body.Bytes(), &list); err != nil || len(list.Data) != 1 ||
		list.Data[0].DefaultTaxCodeID == nil || *list.Data[0].DefaultTaxCodeID != 701 {
		t.Fatalf("list did not project default_tax_code_id: %+v err=%v", list.Data, err)
	}

	// Omission keeps the stored relation. An explicit null clears it.
	renamed := readData[accountResource](t, a.request(http.MethodPatch, path, writer.Plaintext, "",
		`{"code":"7811","name":"Consulting Renamed","subtype":"income"}`, 200))
	if renamed.Name != "Consulting Renamed" || renamed.DefaultTaxCodeID == nil || *renamed.DefaultTaxCodeID != 701 {
		t.Fatalf("omitted default_tax_code_id changed the relation: %+v", renamed)
	}
	cleared := readData[accountResource](t, a.request(http.MethodPut, path, writer.Plaintext, "",
		`{"code":"7811","name":"Consulting Renamed","subtype":"income","default_tax_code_id":null}`, 200))
	if cleared.DefaultTaxCodeID != nil {
		t.Fatalf("null did not clear default_tax_code_id: %+v", cleared)
	}
	stored, err = accountRecord(a.app, a.company.Id, created.ID)
	if err != nil || stored.GetString("default_tax_code") != "" {
		t.Fatalf("native relation after null = %q err=%v", stored.GetString("default_tax_code"), err)
	}

	// Integer strings and inactive codes are accepted. The API does not limit the
	// relation to income or expense accounts.
	tagged := readData[accountResource](t, a.request(http.MethodPatch, path, writer.Plaintext, "",
		`{"code":"7811","name":"Consulting Renamed","subtype":"income","default_tax_code_id":"703"}`, 200))
	if tagged.DefaultTaxCodeID == nil || *tagged.DefaultTaxCodeID != 703 {
		t.Fatalf("inactive tax code was rejected: %+v (record %s)", tagged, inactive.Id)
	}
	empty := readData[accountResource](t, a.request(http.MethodPatch, path, writer.Plaintext, "",
		`{"code":"7811","name":"Consulting Renamed","subtype":"income","default_tax_code_id":"  "}`, 200))
	if empty.DefaultTaxCodeID != nil {
		t.Fatalf("blank string did not clear the default tax code: %+v", empty)
	}

	bank := readData[accountResource](t, a.request(http.MethodPost, accountsURL, writer.Plaintext, "",
		`{"code":"10901","name":"Petty Cash","subtype":"bank","default_tax_code_id":702}`, 201))
	if bank.DefaultTaxCodeID == nil || *bank.DefaultTaxCodeID != 702 {
		t.Fatalf("bank account did not keep default_tax_code_id: %+v", bank)
	}
	bankStored, err := accountRecord(a.app, a.company.Id, bank.ID)
	if err != nil || bankStored.GetString("default_tax_code") != hst.Id {
		t.Fatalf("bank native relation = %q err=%v", bankStored.GetString("default_tax_code"), err)
	}

	// Deleting the tax code clears the optional reference and leaves the account.
	a.request(http.MethodDelete, fmt.Sprintf("%s/%d", taxCodesURL, 702), taxWriter.Plaintext, "", "", 204)
	afterDelete := readData[accountResource](t, a.request(http.MethodGet, fmt.Sprintf("%s/%d", accountsURL, bank.ID), reader.Plaintext, "", "", 200))
	if afterDelete.Code != "10901" || afterDelete.DefaultTaxCodeID != nil {
		t.Fatalf("tax code delete cascaded or left the reference: %+v", afterDelete)
	}
	bankStored, err = accountRecord(a.app, a.company.Id, bank.ID)
	if err != nil || bankStored.GetString("default_tax_code") != "" {
		t.Fatalf("native relation after tax delete = %q err=%v", bankStored.GetString("default_tax_code"), err)
	}
	if _, err := a.app.FindRecordById(ledger.CollectionTaxCodes, hst.Id); err == nil {
		t.Fatal("deleted tax code record still exists")
	}

	foreignBody := fmt.Sprintf(`{"code":"7813","name":"Foreign Tax","subtype":"income","default_tax_code_id":%d}`, foreign.GetInt64("public_id"))
	errs := readValidation(t, a.request(http.MethodPost, accountsURL, writer.Plaintext, "", foreignBody, 422))
	if len(errs["default_tax_code_id"]) == 0 || errs["default_tax_code_id"][0] != "The selected default tax code id is invalid." {
		t.Fatalf("foreign tax code error = %+v", errs)
	}
	if got := accountsByCode(t, a.app, a.company.Id, "7813"); len(got) != 0 {
		t.Fatal("foreign tax code persisted an account")
	}

	for _, tc := range []struct {
		name, raw, message string
	}{
		{"unknown", "999999", "The selected default tax code id is invalid."},
		{"zero", "0", "The selected default tax code id is invalid."},
		{"negative", "-5", "The selected default tax code id is invalid."},
		{"float", "1.5", "The default tax code id field must be an integer."},
		{"boolean", "true", "The default tax code id field must be an integer."},
		{"text", `"abc"`, "The default tax code id field must be an integer."},
		{"native record id", fmt.Sprintf("%q", gst.Id), "The default tax code id field must be an integer."},
	} {
		body := fmt.Sprintf(`{"code":"7814","name":"Bad Tax","subtype":"income","default_tax_code_id":%s}`, tc.raw)
		got := readValidation(t, a.request(http.MethodPost, accountsURL, writer.Plaintext, "", body, 422))
		if len(got["default_tax_code_id"]) == 0 || got["default_tax_code_id"][0] != tc.message {
			t.Fatalf("%s: error = %+v", tc.name, got)
		}
	}
	if got := accountsByCode(t, a.app, a.company.Id, "7814"); len(got) != 0 {
		t.Fatal("invalid tax code persisted an account")
	}

	assertAudit(t, a.app, a.company.Id, "account.created", writer.ID, "key", writer.Plaintext, digest(writer.Plaintext))
	assertAudit(t, a.app, a.company.Id, "account.updated", writer.ID, "key", writer.Plaintext, digest(writer.Plaintext))
}

// TestAccountCurrencyMatchesLaravelSaveAccount ports the currency branch of
// App\Actions\Accounting\SaveAccount and the StoreAccountRequest rule list: a
// lowercase code is uppercased before validation, only an active foreign
// currency is accepted, only a multi-currency company's bank / credit-card
// account with no journal lines stores it, and an ineligible save silently
// keeps the stored value.
func TestAccountCurrencyMatchesLaravelSaveAccount(t *testing.T) {
	a := newAPITest(t)
	writer := a.issue(a.path, a.token, `["accounts:write"]`)
	reader := a.issue(a.path, a.token, `["accounts:read"]`)

	// Without a currency row, any non-null code is refused and nothing is saved.
	currency := readValidation(t, a.request(http.MethodPost, accountsURL, writer.Plaintext, "",
		`{"code":"1015","name":"USD Bank","subtype":"bank","currency_code":"USD"}`, 422))
	if len(currency["currency_code"]) == 0 || currency["currency_code"][0] != "The selected currency code is invalid." {
		t.Fatalf("disabled currency error = %+v", currency)
	}
	if got := accountsByCode(t, a.app, a.company.Id, "1015"); len(got) != 0 {
		t.Fatal("refused currency still created an account")
	}

	a.company.Set("multicurrency_enabled", true)
	if err := a.app.Save(a.company); err != nil {
		t.Fatal(err)
	}
	home := a.save("company_currencies", map[string]any{
		"company": a.company.Id, "currency_code": "USD", "is_home": true, "is_active": true,
	})
	a.save("company_currencies", map[string]any{
		"company": a.company.Id, "currency_code": "EUR", "is_home": false, "is_active": false,
	})
	a.save("company_currencies", map[string]any{
		"company": a.company.Id, "currency_code": "GBP", "is_home": false, "is_active": true,
	})
	_ = home

	// Lowercase is uppercased before the rule runs, exactly like
	// prepareForValidation. The response keeps the stored code.
	uk := readData[accountResource](t, a.request(http.MethodPost, accountsURL, writer.Plaintext, "",
		`{"code":"1016","name":"GBP Bank","subtype":"bank","currency_code":"gbp"}`, 201))
	if uk.CurrencyCode == nil || *uk.CurrencyCode != "GBP" {
		t.Fatalf("currency was not uppercased and stored: %+v", uk)
	}
	// The home currency and inactive foreign currencies are not selectable.
	for i, code := range []string{"USD", "EUR"} {
		body := fmt.Sprintf(`{"code":"102%d","name":"Bad Bank","subtype":"bank","currency_code":%q}`, i, code)
		errs := readValidation(t, a.request(http.MethodPost, accountsURL, writer.Plaintext, "", body, 422))
		if len(errs["currency_code"]) == 0 {
			t.Fatalf("%s was accepted: %+v", code, errs)
		}
	}
	// A non-bank account is valid input but the action never stores a currency.
	income := readData[accountResource](t, a.request(http.MethodPost, accountsURL, writer.Plaintext, "",
		`{"code":"7815","name":"Consulting","subtype":"income","currency_code":"GBP"}`, 201))
	if income.CurrencyCode != nil {
		t.Fatalf("income account stored a currency: %+v", income)
	}
	// Null and an empty string both validate and clear an eligible account.
	cleared := readData[accountResource](t, a.request(http.MethodPatch, fmt.Sprintf("%s/%d", accountsURL, uk.ID), writer.Plaintext, "",
		`{"code":"1016","name":"GBP Bank","subtype":"bank","currency_code":null}`, 200))
	if cleared.CurrencyCode != nil {
		t.Fatalf("null did not clear the currency: %+v", cleared)
	}
	blank := readData[accountResource](t, a.request(http.MethodPut, fmt.Sprintf("%s/%d", accountsURL, uk.ID), writer.Plaintext, "",
		`{"code":"1016","name":"GBP Bank","subtype":"bank","currency_code":""}`, 200))
	if blank.CurrencyCode != nil {
		t.Fatalf("blank string did not clear the currency: %+v", blank)
	}
	restored := readData[accountResource](t, a.request(http.MethodPatch, fmt.Sprintf("%s/%d", accountsURL, uk.ID), writer.Plaintext, "",
		`{"code":"1016","name":"GBP Bank","subtype":"bank","currency_code":"GBP"}`, 200))
	if restored.CurrencyCode == nil || *restored.CurrencyCode != "GBP" {
		t.Fatalf("currency was not restored: %+v", restored)
	}

	// A posted journal line freezes the currency: Laravel's currencyEligible
	// returns false and SaveAccount simply does not assign the field.
	credit := a.journalAccount(a.company.Id, 3102, "4010", "Other Sales", "income", "income", "credit", "")
	journal := a.issue(a.path, a.token, `["journal-entries:write"]`)
	freeze := fmt.Sprintf(`{"entry_date":"2026-05-20","memo":"Currency freeze","lines":[
		{"account_id":%d,"debit_cents":1000,"credit_cents":0,"currency_code":"GBP","fx_rate":"1","foreign_debit_cents":1000},
		{"account_id":%d,"debit_cents":0,"credit_cents":1000}
	]}`, uk.ID, int64(credit.GetInt("public_id")))
	a.request(http.MethodPost, journalEntriesURL, journal.Plaintext, "", freeze, 201)
	frozen := readData[accountResource](t, a.request(http.MethodPatch, fmt.Sprintf("%s/%d", accountsURL, uk.ID), writer.Plaintext, "",
		`{"code":"1016","name":"GBP Bank","subtype":"bank","currency_code":null}`, 200))
	if frozen.CurrencyCode == nil || *frozen.CurrencyCode != "GBP" {
		t.Fatalf("transacted account lost its currency: %+v", frozen)
	}
	// The relation survives a read and the list projection.
	shown := readData[accountResource](t, a.request(http.MethodGet, fmt.Sprintf("%s/%d", accountsURL, uk.ID), reader.Plaintext, "", "", 200))
	if shown.CurrencyCode == nil || *shown.CurrencyCode != "GBP" {
		t.Fatalf("show lost the currency: %+v", shown)
	}
}

func TestAccountDefaultTaxCodeRollsBackWithTheAccountWrite(t *testing.T) {
	a := newAPITest(t)
	writer := a.issue(a.path, a.token, `["accounts:write"]`)

	payable := a.journalAccount(a.company.Id, 2200, "2200", "GST Payable", "liability", "tax_payable", "credit", "")
	agency := a.journalTaxAgency(a.company.Id, 601, "State Revenue", payable.Id)
	a.journalTaxCode(a.company.Id, agency.Id, 701, "GST", "GST 5%", "5", true)
	a.journalTaxCode(a.company.Id, agency.Id, 702, "HST", "HST 13%", "13", true)

	before, err := audit.Verify(a.app, a.company.Id)
	if err != nil || !before.OK {
		t.Fatalf("initial audit report: %+v, %v", before, err)
	}
	createHook := a.app.OnRecordCreate(ledger.CollectionAccounts)
	createID := createHook.BindFunc(func(e *core.RecordEvent) error {
		if e.Record.GetString("code") == "7819" {
			return errors.New("synthetic account tax failure")
		}
		return e.Next()
	})
	a.request(http.MethodPost, accountsURL, writer.Plaintext, "",
		`{"code":"7819","name":"Rollback Income","subtype":"income","default_tax_code_id":701}`, 500)
	createHook.Unbind(createID)
	if got := accountsByCode(t, a.app, a.company.Id, "7819"); len(got) != 0 {
		t.Fatal("failed create left the account and its tax relation")
	}
	afterCreate, err := audit.Verify(a.app, a.company.Id)
	if err != nil || !afterCreate.OK || afterCreate.CheckedRows != before.CheckedRows {
		t.Fatalf("create rollback did not restore the audit chain: %+v, %v", afterCreate, err)
	}

	created := readData[accountResource](t, a.request(http.MethodPost, accountsURL, writer.Plaintext, "",
		`{"code":"7819","name":"Rollback Income","subtype":"income","default_tax_code_id":701}`, 201))
	if created.DefaultTaxCodeID == nil || *created.DefaultTaxCodeID != 701 {
		t.Fatalf("retry did not store the tax code: %+v", created)
	}
	path := fmt.Sprintf("%s/%d", accountsURL, created.ID)

	updateHook := a.app.OnRecordUpdate(ledger.CollectionAccounts)
	updateID := updateHook.BindFunc(func(e *core.RecordEvent) error {
		if e.Record.GetString("name") == "Should Roll Back" {
			return errors.New("synthetic account tax update failure")
		}
		return e.Next()
	})
	a.request(http.MethodPatch, path, writer.Plaintext, "",
		`{"code":"7819","name":"Should Roll Back","subtype":"income","default_tax_code_id":702}`, 500)
	updateHook.Unbind(updateID)
	unchanged := readData[accountResource](t, a.request(http.MethodGet, path, writer.Plaintext, "", "", 200))
	if unchanged.Name != "Rollback Income" || unchanged.DefaultTaxCodeID == nil || *unchanged.DefaultTaxCodeID != 701 {
		t.Fatalf("failed update did not roll back name and tax code: %+v", unchanged)
	}
}

func TestAccountDefaultTaxCodeMachineWriteRespectsLease(t *testing.T) {
	a := newAPITest(t)
	writer := a.issue(a.path, a.token, `["accounts:read","accounts:write"]`)
	payable := a.journalAccount(a.company.Id, 2200, "2200", "GST Payable", "liability", "tax_payable", "credit", "")
	agency := a.journalTaxAgency(a.company.Id, 601, "State Revenue", payable.Id)
	a.journalTaxCode(a.company.Id, agency.Id, 701, "GST", "GST 5%", "5", true)
	a.journalTaxCode(a.company.Id, agency.Id, 702, "HST", "HST 13%", "13", true)

	account := readData[accountResource](t, a.request(http.MethodPost, accountsURL, writer.Plaintext, "",
		`{"code":"7811","name":"Consulting","subtype":"income","default_tax_code_id":701}`, 201))
	record, err := accountRecord(a.app, a.company.Id, account.ID)
	if err != nil {
		t.Fatal(err)
	}
	path := fmt.Sprintf("%s/%d", accountsURL, account.ID)
	leaseResponse := a.request(http.MethodPost, "/api/lineledger/companies/first/edit-locks", a.token, "",
		fmt.Sprintf(`{"resource":"accounts","record_id":%q}`, record.Id), 200)
	var lease struct {
		Acquired bool   `json:"acquired"`
		Token    string `json:"token"`
	}
	if err := json.Unmarshal(leaseResponse.Body.Bytes(), &lease); err != nil || !lease.Acquired || lease.Token == "" {
		t.Fatal("staff could not acquire an account lease")
	}
	locked := a.request(http.MethodPatch, path, writer.Plaintext, "",
		`{"code":"7811","name":"Consulting","subtype":"income","default_tax_code_id":702}`, http.StatusLocked)
	if locked.Header().Get("Retry-After") == "" || strings.Contains(locked.Body.String(), lease.Token) {
		t.Fatal("leased tax-code write omitted Retry-After or disclosed the lease token")
	}
	current := readData[accountResource](t, a.request(http.MethodGet, path, writer.Plaintext, "", "", 200))
	if current.DefaultTaxCodeID == nil || *current.DefaultTaxCodeID != 701 {
		t.Fatalf("leased write changed the tax code: %+v", current)
	}
	a.request(http.MethodPost, "/api/lineledger/edit-locks/release", a.token, "",
		fmt.Sprintf(`{"token":%q}`, lease.Token), 204)
	current = readData[accountResource](t, a.request(http.MethodPatch, path, writer.Plaintext, "",
		`{"code":"7811","name":"Consulting","subtype":"income","default_tax_code_id":702}`, 200))
	if current.DefaultTaxCodeID == nil || *current.DefaultTaxCodeID != 702 {
		t.Fatalf("tax code was not saved after the lease was released: %+v", current)
	}
}

func TestAccountDefaultTaxCodeBaselineSchema(t *testing.T) {
	app := newAPITest(t).app
	accounts, err := app.FindCollectionByNameOrId(ledger.CollectionAccounts)
	if err != nil {
		t.Fatal(err)
	}
	taxCodes, err := app.FindCollectionByNameOrId(ledger.CollectionTaxCodes)
	if err != nil {
		t.Fatal(err)
	}
	field := accounts.Fields.GetByName("default_tax_code")
	hasIndex := false
	for _, idx := range accounts.Indexes {
		if strings.Contains(idx, "idx_accounts_company_default_tax_code") {
			hasIndex = true
			break
		}
	}
	rel, ok := field.(*core.RelationField)
	if !ok || rel.CollectionId != taxCodes.Id || rel.Required || rel.CascadeDelete || rel.MaxSelect != 1 {
		t.Fatalf("accounts.default_tax_code = %#v", field)
	}
	if !hasIndex {
		t.Fatalf("missing default tax code index: %v", accounts.Indexes)
	}
}

func accountsByCode(t *testing.T, app core.App, companyID, code string) []*core.Record {
	t.Helper()
	recs, err := app.FindRecordsByFilter(ledger.CollectionAccounts, "company = {:company} && code = {:code}", "", 0, 0,
		dbx.Params{"company": companyID, "code": code})
	if err != nil {
		t.Fatal(err)
	}
	return recs
}
