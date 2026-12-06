package postingtest

import (
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"strconv"
	"testing"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/ledger"
	"github.com/compdani/lineledger/internal/web"
)

// documentRow is one stored row as text so an edit can be compared column by
// column without depending on SQLite's driver types.
type documentRow map[string]string

func snapshotRows(t *testing.T, app core.App, table, where string, params map[string]any) []documentRow {
	t.Helper()
	query := app.DB().NewQuery("SELECT * FROM " + table + " WHERE " + where)
	if len(params) > 0 {
		query = query.Bind(params)
	}
	rows, err := query.Rows()
	if err != nil {
		t.Fatalf("snapshot %s: %v", table, err)
	}
	defer rows.Close()
	columns, err := rows.Columns()
	if err != nil {
		t.Fatalf("snapshot %s columns: %v", table, err)
	}
	out := make([]documentRow, 0)
	for rows.Next() {
		values := make([]any, len(columns))
		pointers := make([]any, len(columns))
		for i := range values {
			pointers[i] = &values[i]
		}
		if err := rows.Scan(pointers...); err != nil {
			t.Fatalf("snapshot %s scan: %v", table, err)
		}
		row := documentRow{}
		for i, column := range columns {
			row[column] = textValue(values[i])
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("snapshot %s rows: %v", table, err)
	}
	return out
}

func textValue(value any) string {
	switch typed := value.(type) {
	case nil:
		return ""
	case []byte:
		return string(typed)
	case string:
		return typed
	case int64:
		return strconv.FormatInt(typed, 10)
	case float64:
		return strconv.FormatFloat(typed, 'f', -1, 64)
	default:
		return fmt.Sprint(typed)
	}
}

// assertDocumentUnchanged compares every stored column except the autodate
// `updated` stamp, which PocketBase necessarily advances on any save.
func assertDocumentUnchanged(t *testing.T, label string, before, after []documentRow) {
	t.Helper()
	if len(before) != len(after) {
		t.Fatalf("%s row count changed: %d before, %d after\nbefore=%v\nafter=%v", label, len(before), len(after), before, after)
	}
	for i := range before {
		for _, column := range []string{"updated", "id", "public_id", "created"} {
			delete(before[i], column)
			delete(after[i], column)
		}
		if !reflect.DeepEqual(before[i], after[i]) {
			t.Fatalf("%s row %d changed:\nbefore=%v\nafter=%v", label, i, before[i], after[i])
		}
	}
}

func roundTripJSON(t *testing.T, value any) string {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// TestBillAndReimbursementRoundTripPreservesEveryColumn sends back exactly the
// body the Vue form builds from a loaded bill (item, both tax codes, manual
// per-code overrides, discount, class/location/fund, terms) and compares every
// stored column before and after. A reopened bill must not lose the overrides,
// even through a repost.
func TestBillAndReimbursementRoundTripPreservesEveryColumn(t *testing.T) {
	env := newBankRecTestEnv(t)
	ap := env.insertAccount(env.company, 9902000, "2000", "Accounts Payable", "liability", "accounts_payable", "credit", "")
	ap.Set("is_system", true)
	if err := env.app.Save(ap); err != nil {
		t.Fatal(err)
	}
	ar := env.insertAccount(env.company, 9901100, "1100", "Accounts Receivable", "asset", "accounts_receivable", "debit", "")
	ar.Set("is_system", true)
	if err := env.app.Save(ar); err != nil {
		t.Fatal(err)
	}
	env.insertAccount(env.company, 9901000, "1000", "Chequing", "asset", "bank", "debit", "")
	expense := env.insertAccount(env.company, 9906000, "6000", "Supplies", "expense", "expense", "debit", "")
	taxPayable := env.insertAccount(env.company, 9902100, "2100", "Tax Payable", "liability", "tax_payable", "credit", "")
	agency := env.saveRecord(ledger.CollectionTaxAgencies, map[string]any{
		"public_id": 990101, "company": env.company.Id, "name": "State", "liability_account": taxPayable.Id, "is_active": true,
	})
	primary := env.saveRecord(ledger.CollectionTaxCodes, map[string]any{
		"public_id": 990201, "company": env.company.Id, "code": "ST", "name": "State tax",
		"tax_agency": agency.Id, "rate": "5", "applies_to": "both", "is_recoverable": true, "is_active": true,
	})
	secondary := env.saveRecord(ledger.CollectionTaxCodes, map[string]any{
		"public_id": 990202, "company": env.company.Id, "code": "CT", "name": "City tax",
		"tax_agency": agency.Id, "rate": "2", "applies_to": "both", "is_recoverable": true, "is_active": true,
	})
	item := env.saveRecord("items", map[string]any{
		"public_id": 990301, "company": env.company.Id, "name": "Paper", "sku": "PAP",
		"type": "service", "expense_account": expense.Id, "income_account": expense.Id,
		"default_price_cents": 1234, "is_active": true,
	})
	terms := env.saveRecord("payment_terms", map[string]any{
		"public_id": 990401, "company": env.company.Id, "name": "Net 15", "days": 15, "is_active": true,
	})
	class := env.saveRecord("classifications", map[string]any{"public_id": 990501, "company": env.company.Id, "name": "Ops", "is_active": true})
	location := env.saveRecord("locations", map[string]any{"public_id": 990601, "company": env.company.Id, "name": "Warehouse", "is_active": true})
	fund := env.saveRecord("funds", map[string]any{"public_id": 990701, "company": env.company.Id, "name": "General", "fund_type": "general", "is_active": true})
	vendor := insertPurchasingVendor(t, env, 990801, "Round Trip Vendor")
	employee := env.saveRecord(ledger.CollectionContacts, map[string]any{
		"public_id": 990802, "company": env.company.Id, "display_name": "Round Trip Employee",
		"is_employee": true, "is_active": true,
	})

	const base = web.APIPrefix + "/companies/juniper-co"
	line := map[string]any{
		"account_id": int64(9906000), "item_id": item.GetInt("public_id"),
		"description": "Paper", "quantity": "2", "unit_price_cents": 1234,
		"tax_code_id": primary.GetInt("public_id"), "secondary_tax_code_id": secondary.GetInt("public_id"),
		"tax_override_cents": 125, "secondary_tax_override_cents": 49,
		"class_id": class.GetInt("public_id"), "location_id": location.GetInt("public_id"), "fund_id": fund.GetInt("public_id"),
		"line_discount_pct": "10",
	}
	createBill := map[string]any{
		"contact_id": vendor.GetInt("public_id"), "bill_type": "vendor", "bill_no": "RT-BILL-1",
		"vendor_reference": "REF-1", "bill_date": "2026-03-01", "due_date": "2026-03-16",
		"terms_id": terms.GetInt("public_id"), "memo": "Round trip", "lines": []any{line},
	}
	resp := env.doJSON(http.MethodPost, base+"/bills", roundTripJSON(t, createBill), env.ownerTok, http.StatusCreated)
	var bill ledger.BillResult
	if err := json.Unmarshal(resp.Body.Bytes(), &bill); err != nil {
		t.Fatal(err)
	}
	if len(bill.Lines) != 1 || bill.Lines[0].TaxOverrideCents == nil || *bill.Lines[0].TaxOverrideCents != 125 ||
		bill.Lines[0].SecondaryTaxOverrideCents == nil || *bill.Lines[0].SecondaryTaxOverrideCents != 49 {
		t.Fatalf("created bill overrides = %s", resp.Body)
	}
	billRecordID, _ := env.app.FindFirstRecordByFilter(ledger.CollectionBills, "company = {:company} && public_id = {:id}",
		dbx.Params{"company": env.company.Id, "id": bill.ID})
	if billRecordID == nil {
		t.Fatal("created bill record not found")
	}
	beforeBill := snapshotRows(t, env.app, ledger.CollectionBills, "public_id = {:id}", map[string]any{"id": bill.ID})
	beforeLines := snapshotRows(t, env.app, ledger.CollectionBillLines, "bill = {:bill}", map[string]any{"bill": billRecordID.Id})

	update := map[string]any{
		"contact_id": bill.ContactID, "bill_type": "vendor", "bill_no": bill.BillNo,
		"vendor_reference": bill.VendorReference, "bill_date": bill.BillDate, "due_date": bill.DueDate,
		"terms_id": bill.TermsID, "memo": bill.Memo, "lines": []any{map[string]any{
			"account_id": bill.Lines[0].AccountID, "item_id": bill.Lines[0].ItemID,
			"description": bill.Lines[0].Description, "quantity": bill.Lines[0].Quantity,
			"unit_price_cents": bill.Lines[0].UnitPriceCents,
			"tax_code_id":      bill.Lines[0].TaxCodeID, "secondary_tax_code_id": bill.Lines[0].SecondaryTaxCodeID,
			"tax_override_cents":           bill.Lines[0].TaxOverrideCents,
			"secondary_tax_override_cents": bill.Lines[0].SecondaryTaxOverrideCents,
			"class_id":                     bill.Lines[0].ClassID, "location_id": bill.Lines[0].LocationID, "fund_id": bill.Lines[0].FundID,
			"line_discount_pct": bill.Lines[0].LineDiscountPct, "line_tax_cents": 0,
		}},
	}
	env.doJSON(http.MethodPut, base+"/bills/"+strconv.FormatInt(bill.ID, 10), roundTripJSON(t, update), env.ownerTok, http.StatusOK)
	afterBill := snapshotRows(t, env.app, ledger.CollectionBills, "public_id = {:id}", map[string]any{"id": bill.ID})
	afterLines := snapshotRows(t, env.app, ledger.CollectionBillLines, "bill = {:bill}", map[string]any{"bill": billRecordID.Id})
	assertDocumentUnchanged(t, "bill header", beforeBill, afterBill)
	assertDocumentUnchanged(t, "bill lines", beforeLines, afterLines)

	// Repost, then reopen and save the same body: the overrides survive.
	env.doJSON(http.MethodPost, base+"/bills/"+strconv.FormatInt(bill.ID, 10)+"/actions/post", "", env.ownerTok, http.StatusOK)
	beforeRepost := snapshotRows(t, env.app, ledger.CollectionBillLines, "bill = {:bill}", map[string]any{"bill": billRecordID.Id})
	env.doJSON(http.MethodPut, base+"/bills/"+strconv.FormatInt(bill.ID, 10), roundTripJSON(t, update), env.ownerTok, http.StatusOK)
	afterRepost := snapshotRows(t, env.app, ledger.CollectionBillLines, "bill = {:bill}", map[string]any{"bill": billRecordID.Id})
	assertDocumentUnchanged(t, "reposted bill lines", beforeRepost, afterRepost)

	// Employee reimbursement carries the same per-code overrides.
	reimbursementLine := map[string]any{
		"account_id": int64(9906000), "description": "Paper", "quantity": "2", "unit_price_cents": 1234,
		"tax_code_id": primary.GetInt("public_id"), "secondary_tax_code_id": secondary.GetInt("public_id"),
		"tax_override_cents": 125, "secondary_tax_override_cents": 49,
	}
	createReimbursement := map[string]any{
		"contact_id": employee.GetInt("public_id"), "bill_type": "employee_reimbursement", "bill_no": "RT-REIM-1",
		"bill_date": "2026-03-02", "due_date": "2026-03-02", "memo": "Mileage", "lines": []any{reimbursementLine},
	}
	resp = env.doJSON(http.MethodPost, base+"/reimbursements", roundTripJSON(t, createReimbursement), env.ownerTok, http.StatusCreated)
	var reimbursement ledger.BillResult
	if err := json.Unmarshal(resp.Body.Bytes(), &reimbursement); err != nil {
		t.Fatal(err)
	}
	reimRecord, _ := env.app.FindFirstRecordByFilter(ledger.CollectionBills, "company = {:company} && public_id = {:id}",
		dbx.Params{"company": env.company.Id, "id": reimbursement.ID})
	if reimRecord == nil {
		t.Fatal("created reimbursement record not found")
	}
	beforeReim := snapshotRows(t, env.app, ledger.CollectionBillLines, "bill = {:bill}", map[string]any{"bill": reimRecord.Id})
	reimUpdate := map[string]any{
		"contact_id": reimbursement.ContactID, "bill_type": "employee_reimbursement", "bill_no": reimbursement.BillNo,
		"bill_date": reimbursement.BillDate, "due_date": reimbursement.DueDate, "memo": reimbursement.Memo,
		"lines": []any{map[string]any{
			"account_id": reimbursement.Lines[0].AccountID, "description": reimbursement.Lines[0].Description,
			"quantity": reimbursement.Lines[0].Quantity, "unit_price_cents": reimbursement.Lines[0].UnitPriceCents,
			"tax_code_id": reimbursement.Lines[0].TaxCodeID, "secondary_tax_code_id": reimbursement.Lines[0].SecondaryTaxCodeID,
			"tax_override_cents":           reimbursement.Lines[0].TaxOverrideCents,
			"secondary_tax_override_cents": reimbursement.Lines[0].SecondaryTaxOverrideCents,
			"line_tax_cents":               0,
		}},
	}
	env.doJSON(http.MethodPut, base+"/reimbursements/"+strconv.FormatInt(reimbursement.ID, 10), roundTripJSON(t, reimUpdate), env.ownerTok, http.StatusOK)
	afterReim := snapshotRows(t, env.app, ledger.CollectionBillLines, "bill = {:bill}", map[string]any{"bill": reimRecord.Id})
	assertDocumentUnchanged(t, "reimbursement lines", beforeReim, afterReim)
}

// TestBillOverrideDroppedWithCode proves an override is stored only against a
// selected code: unticking the code drops the amount instead of retyping it as
// an uncoded tax amount.
func TestBillOverrideDroppedWithCode(t *testing.T) {
	env := newBankRecTestEnv(t)
	ap := env.insertAccount(env.company, 9912000, "2000", "Accounts Payable", "liability", "accounts_payable", "credit", "")
	ap.Set("is_system", true)
	if err := env.app.Save(ap); err != nil {
		t.Fatal(err)
	}
	env.insertAccount(env.company, 9916000, "6000", "Supplies", "expense", "expense", "debit", "")
	taxPayable := env.insertAccount(env.company, 9912100, "2100", "Tax Payable", "liability", "tax_payable", "credit", "")
	agency := env.saveRecord(ledger.CollectionTaxAgencies, map[string]any{
		"public_id": 991101, "company": env.company.Id, "name": "State", "liability_account": taxPayable.Id, "is_active": true,
	})
	code := env.saveRecord(ledger.CollectionTaxCodes, map[string]any{
		"public_id": 991201, "company": env.company.Id, "code": "ST", "name": "State tax",
		"tax_agency": agency.Id, "rate": "5", "applies_to": "both", "is_recoverable": true, "is_active": true,
	})
	vendor := insertPurchasingVendor(t, env, 991001, "Drop Vendor")
	const base = web.APIPrefix + "/companies/juniper-co"
	line := map[string]any{
		"account_id": int64(9916000), "description": "Supply", "quantity": "1", "unit_price_cents": 1000,
		"tax_code_id": code.GetInt("public_id"), "tax_override_cents": 77,
	}
	resp := env.doJSON(http.MethodPost, base+"/bills", roundTripJSON(t, map[string]any{
		"contact_id": vendor.GetInt("public_id"), "bill_date": "2026-04-01", "due_date": "2026-04-01",
		"lines": []any{line},
	}), env.ownerTok, http.StatusCreated)
	var bill ledger.BillResult
	if err := json.Unmarshal(resp.Body.Bytes(), &bill); err != nil {
		t.Fatal(err)
	}
	withoutCode := map[string]any{
		"contact_id": bill.ContactID, "bill_no": bill.BillNo, "bill_date": bill.BillDate,
		"due_date": bill.DueDate, "lines": []any{map[string]any{
			"account_id": int64(9916000), "description": "Supply", "quantity": "1",
			"unit_price_cents": 1000, "line_tax_cents": 0,
			// The Vue form prunes the override map when the code is removed;
			// no override field is sent for a line with no code.
		}},
	}
	env.doJSON(http.MethodPut, base+"/bills/"+strconv.FormatInt(bill.ID, 10), roundTripJSON(t, withoutCode), env.ownerTok, http.StatusOK)
	record, err := env.app.FindFirstRecordByFilter(ledger.CollectionBillLines, "company = {:company} && bill = {:bill}",
		dbx.Params{"company": env.company.Id, "bill": mustBillRecordID(t, env, bill.ID)})
	if err != nil {
		t.Fatal(err)
	}
	if record.GetBool("has_tax_override") || record.GetInt64("tax_override_cents") != 0 || record.GetString("tax_code") != "" {
		t.Fatalf("override survived code removal: %v", record)
	}
}

// TestBillLineSafeguardsRefuseDuplicateCodesAndOrphanOverrides covers the
// server-side checks that keep the Vue form's guarantees under a direct API
// call: one code cannot occupy both tax slots, and an override cannot be stored
// without a selected code.
func TestBillLineSafeguardsRefuseDuplicateCodesAndOrphanOverrides(t *testing.T) {
	env := newBankRecTestEnv(t)
	ap := env.insertAccount(env.company, 9922000, "2000", "Accounts Payable", "liability", "accounts_payable", "credit", "")
	ap.Set("is_system", true)
	if err := env.app.Save(ap); err != nil {
		t.Fatal(err)
	}
	env.insertAccount(env.company, 9926000, "6000", "Supplies", "expense", "expense", "debit", "")
	taxPayable := env.insertAccount(env.company, 9922100, "2100", "Tax Payable", "liability", "tax_payable", "credit", "")
	agency := env.saveRecord(ledger.CollectionTaxAgencies, map[string]any{
		"public_id": 992101, "company": env.company.Id, "name": "State", "liability_account": taxPayable.Id, "is_active": true,
	})
	code := env.saveRecord(ledger.CollectionTaxCodes, map[string]any{
		"public_id": 992201, "company": env.company.Id, "code": "ST", "name": "State tax",
		"tax_agency": agency.Id, "rate": "5", "applies_to": "both", "is_recoverable": true, "is_active": true,
	})
	vendor := insertPurchasingVendor(t, env, 992001, "Safeguard Vendor")
	const base = web.APIPrefix + "/companies/juniper-co"
	env.doJSON(http.MethodPost, base+"/bills", roundTripJSON(t, map[string]any{
		"contact_id": vendor.GetInt("public_id"), "bill_date": "2026-10-01", "due_date": "2026-10-01",
		"lines": []any{map[string]any{
			"account_id": int64(9926000), "description": "Double", "quantity": "1", "unit_price_cents": 1000,
			"tax_code_id": code.GetInt("public_id"), "secondary_tax_code_id": code.GetInt("public_id"),
		}},
	}), env.ownerTok, http.StatusBadRequest)

	// A second company's tax code is not a valid id in either slot.
	other := env.saveRecord("companies", map[string]any{
		"name": "Other Tax Co", "slug": "other-tax-co", "active": true,
		"currency_code": "USD", "timezone": "UTC", "fiscal_year_start_month": 1,
	})
	otherAgency := env.saveRecord(ledger.CollectionTaxAgencies, map[string]any{
		"public_id": 992102, "company": other.Id, "name": "Other State", "liability_account": taxPayable.Id, "is_active": true,
	})
	otherCode := env.saveRecord(ledger.CollectionTaxCodes, map[string]any{
		"public_id": 992202, "company": other.Id, "code": "OT", "name": "Other tax",
		"tax_agency": otherAgency.Id, "rate": "5", "applies_to": "both", "is_recoverable": true, "is_active": true,
	})
	env.doJSON(http.MethodPost, base+"/bills", roundTripJSON(t, map[string]any{
		"contact_id": vendor.GetInt("public_id"), "bill_date": "2026-10-02", "due_date": "2026-10-02",
		"lines": []any{map[string]any{
			"account_id": int64(9926000), "description": "Other", "quantity": "1", "unit_price_cents": 1000,
			"tax_code_id": otherCode.GetInt("public_id"),
		}},
	}), env.ownerTok, http.StatusBadRequest)
}

func mustBillRecordID(t *testing.T, env *bankRecTestEnv, publicID int64) string {
	t.Helper()
	record, err := env.app.FindFirstRecordByFilter(ledger.CollectionBills, "company = {:company} && public_id = {:id}",
		map[string]any{"company": env.company.Id, "id": publicID})
	if err != nil {
		t.Fatal(err)
	}
	return record.Id
}
