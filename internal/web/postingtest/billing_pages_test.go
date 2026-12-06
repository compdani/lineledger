package postingtest

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/editlock"

	"github.com/compdani/lineledger/internal/ledger"
)

// TestBillPaymentAssetAndTaxPageRoutes proves the staff page APIs behind the
// bills/payments, fixed-asset and sales-tax screens: list/detail shapes,
// create-and-post as one unit, batch payment grouping, asset editing, the live
// tax preview, filing, and a filed return's payment.
func TestBillPaymentAssetAndTaxPageRoutes(t *testing.T) {
	env := newBankRecTestEnv(t)
	const base = "/api/lineledger/companies/juniper-co"

	bankRecord := env.insertAccount(env.company, 7001, "1000", "Chequing", "asset", "bank", "debit", "")
	payable := env.insertAccount(env.company, 7002, "2000", "Payables", "liability", "accounts_payable", "credit", "")
	payable.Set("is_system", true)
	if err := env.app.Save(payable); err != nil {
		t.Fatal(err)
	}
	env.insertAccount(env.company, 7003, "5000", "Supplies", "expense", "expense", "debit", "")
	env.insertAccount(env.company, 7004, "1500", "Equipment", "asset", "fixed_asset", "debit", "")
	env.insertAccount(env.company, 7005, "1510", "Accumulated depreciation", "asset", "fixed_asset", "credit", "")
	env.insertAccount(env.company, 7006, "6500", "Depreciation expense", "expense", "expense", "debit", "")
	env.insertAccount(env.company, 7007, "2100", "Sales tax payable", "liability", "tax_payable", "credit", "")
	for _, contact := range []struct {
		id   int64
		name string
	}{
		{7101, "Paper Co"}, {7102, "Ink Co"},
	} {
		env.saveRecord(ledger.CollectionContacts, map[string]any{
			"public_id": contact.id, "company": env.company.Id, "display_name": contact.name,
			"is_vendor": true, "is_active": true,
		})
	}

	ctx := context.Background()
	savePostedBill := func(contactID int64, number string, cents ledger.Cents) ledger.BillResult {
		t.Helper()
		bill, err := env.service.SaveBill(ctx, env.actor, env.company.Id, ledger.BillInput{
			ContactID: contactID, BillType: "vendor", BillNo: number, BillDate: "2026-05-01", DueDate: "2026-05-20",
			Lines: []ledger.DocumentLineInput{{AccountID: 7003, Quantity: "1", UnitPriceCents: cents}},
		})
		if err != nil {
			t.Fatalf("SaveBill %s: %v", number, err)
		}
		if _, err := env.service.PostBill(ctx, env.actor, env.company.Id, bill.ID); err != nil {
			t.Fatalf("PostBill %s: %v", number, err)
		}
		return bill
	}
	first := savePostedBill(7101, "BILL-100", 10000)
	second := savePostedBill(7102, "BILL-200", 6000)

	// Options expose the vendor, bank account, and both open bills.
	options := env.doJSON(http.MethodGet, base+"/bill-payments/options", "", env.ownerTok, http.StatusOK)
	var optionBody struct {
		Contacts   []map[string]any `json:"contacts"`
		Accounts   []map[string]any `json:"accounts"`
		OpenBills  []map[string]any `json:"open_bills"`
		NextNumber string           `json:"next_payment_no"`
	}
	if err := json.Unmarshal(options.Body.Bytes(), &optionBody); err != nil {
		t.Fatal(err)
	}
	if len(optionBody.Contacts) != 2 || len(optionBody.Accounts) != 1 || len(optionBody.OpenBills) != 2 {
		t.Fatalf("unexpected bill payment options: %+v", optionBody)
	}

	// One create-and-post call, matching Laravel's create-then-post transaction.
	created := env.doJSON(http.MethodPost, base+"/bill-payments", fmt.Sprintf(`{
		"contact_id": 7101, "payment_type": "vendor", "payment_date": "2026-05-10",
		"paid_from_account_id": 7001, "amount_cents": 10000, "post": true,
		"applications": [{"bill_id": %d, "amount_cents": 10000}]
	}`, first.ID), env.ownerTok, http.StatusOK)
	var payment ledger.BillPaymentResult
	if err := json.Unmarshal(created.Body.Bytes(), &payment); err != nil {
		t.Fatal(err)
	}
	if payment.Status != "posted" || payment.JournalEntryID == 0 {
		t.Fatalf("payment was not posted: %+v", payment)
	}

	list := env.doJSON(http.MethodGet, base+"/bill-payments?q=PAY", "", env.ownerTok, http.StatusOK)
	var listBody struct {
		Items []map[string]any `json:"items"`
	}
	if err := json.Unmarshal(list.Body.Bytes(), &listBody); err != nil {
		t.Fatal(err)
	}
	if len(listBody.Items) != 1 {
		t.Fatalf("bill payment list = %+v", listBody.Items)
	}
	detail := env.doJSON(http.MethodGet, fmt.Sprintf("%s/bill-payments/%d", base, payment.ID), "", env.ownerTok, http.StatusOK)
	if !containsJSON(detail.Body.Bytes(), "Paper Co") {
		t.Fatalf("payment detail lacks the payee: %s", detail.Body)
	}

	// Batch pays each supplier once.
	batch := env.doJSON(http.MethodPost, base+"/bill-payments/batch", fmt.Sprintf(`{
		"payment_date": "2026-05-11", "paid_from_account_id": 7001, "memo": "Batch",
		"rows": [{"bill_id": %d, "amount_cents": 6000}]
	}`, second.ID), env.ownerTok, http.StatusCreated)
	var batchBody struct {
		Count int `json:"count"`
	}
	if err := json.Unmarshal(batch.Body.Bytes(), &batchBody); err != nil {
		t.Fatal(err)
	}
	if batchBody.Count != 1 {
		t.Fatalf("batch created %d payments, want 1 (one supplier had the only open balance)", batchBody.Count)
	}

	// Fixed assets: create, edit through the leased PUT, and read back.
	assetCreated := env.doJSON(http.MethodPost, base+"/assets", `{
		"asset_no": "FA-100", "name": "Press", "asset_account_id": 7004,
		"accum_depreciation_account_id": 7005, "depreciation_expense_account_id": 7006,
		"acquired_date": "2026-01-01", "in_service_date": "2026-02-01",
		"cost_cents": 240000, "salvage_value_cents": 0, "useful_life_months": 24,
		"auto_depreciate": false, "status": "active", "is_active": true
	}`, env.ownerTok, http.StatusCreated)
	var asset ledger.AssetResult
	if err := json.Unmarshal(assetCreated.Body.Bytes(), &asset); err != nil {
		t.Fatal(err)
	}
	updated := env.doJSON(http.MethodPut, fmt.Sprintf("%s/assets/%d", base, asset.ID), `{
		"asset_no": "FA-100", "name": "Press (rebuilt)", "description": "Two-colour",
		"serial_number": "SN-1", "location": "Bay 2", "asset_account_id": 7004,
		"accum_depreciation_account_id": 7005, "depreciation_expense_account_id": 7006,
		"acquired_date": "2026-01-01", "in_service_date": "2026-02-01",
		"cost_cents": 240000, "salvage_value_cents": 0, "useful_life_months": 24,
		"auto_depreciate": true, "status": "active", "notes": "Edited", "is_active": true
	}`, env.ownerTok, http.StatusOK)
	if !containsJSON(updated.Body.Bytes(), "Press (rebuilt)") {
		t.Fatalf("asset edit was not persisted: %s", updated.Body)
	}
	env.doJSON(http.MethodGet, fmt.Sprintf("%s/assets/%d", base, asset.ID), "", env.ownerTok, http.StatusOK)
	env.doJSON(http.MethodGet, base+"/assets/depreciation-drafts", "", env.ownerTok, http.StatusOK)

	// Payroll cheque print: the PDF route renders a real cheque for the number.
	run := env.saveRecord("pay_runs", map[string]any{
		"public_id": 7300, "company": env.company.Id, "pay_run_no": "PR-7300", "pay_frequency": "monthly",
		"period_start": "2026-04-01", "period_end": "2026-04-30", "pay_date": "2026-04-30",
		"status": "posted", "net_cents": 50000,
	})
	contact := env.saveRecord(ledger.CollectionContacts, map[string]any{
		"public_id": 7103, "company": env.company.Id, "display_name": "Pat Employee",
		"is_employee": true, "is_active": true,
	})
	item := env.saveRecord("pay_run_items", map[string]any{
		"public_id": 7301, "company": env.company.Id, "pay_run": run.Id, "contact": contact.Id,
	})
	env.saveRecord("payroll_cheques", map[string]any{
		"public_id": 7302, "company": env.company.Id, "pay_run": run.Id, "pay_run_item": item.Id,
		"payee_contact": contact.Id, "bank_account": bankRecord.Id, "cheque_no": "9001",
		"cheque_date": "2026-04-30", "payee_name": "Pat Employee", "status": "posted", "amount_cents": 50000,
	})
	cheque := httptest.NewRequest(http.MethodGet, base+"/payroll-cheques/7302/print", nil)
	cheque.Header.Set("Authorization", "Bearer "+env.ownerTok)
	chequeRes := httptest.NewRecorder()
	env.mux.ServeHTTP(chequeRes, cheque)
	if chequeRes.Code != http.StatusOK || len(chequeRes.Body.Bytes()) < 5 || string(chequeRes.Body.Bytes()[:5]) != "%PDF-" {
		t.Fatalf("payroll cheque print: status=%d body=%q", chequeRes.Code, chequeRes.Body.String()[:min(20, len(chequeRes.Body.String()))])
	}

	// Sales tax: options, live preview, draft save, file, and one payment.
	agency, err := env.service.SaveTaxAgency(ctx, env.actor, env.company.Id, ledger.TaxAgencyInput{
		Name: "State Revenue", LiabilityAccountID: 7007, IsActive: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	optionsTax := env.doJSON(http.MethodGet, base+"/tax-returns/options", "", env.ownerTok, http.StatusOK)
	if !containsJSON(optionsTax.Body.Bytes(), "State Revenue") {
		t.Fatalf("tax options lack the agency: %s", optionsTax.Body)
	}
	preview := env.doJSON(http.MethodPost, base+"/tax-returns/preview", fmt.Sprintf(`{
		"tax_agency_id": %d, "period_start": "2026-01-01", "period_end": "2026-03-31",
		"excluded_journal_line_ids": [], "adjustments": []
	}`, agency.ID), env.ownerTok, http.StatusOK)
	var previewBody ledger.TaxFiling
	if err := json.Unmarshal(preview.Body.Bytes(), &previewBody); err != nil {
		t.Fatal(err)
	}
	if previewBody.Status != "draft" || previewBody.Reconciliation == nil {
		t.Fatalf("tax preview shape: %+v", previewBody)
	}
	if _, ok := previewBody.Reconciliation["difference_cents"]; !ok {
		t.Fatalf("tax preview lacks the reconciliation: %+v", previewBody.Reconciliation)
	}
	createdReturn := env.doJSON(http.MethodPost, base+"/tax-returns", fmt.Sprintf(`{
		"tax_agency_id": %d, "period_start": "2026-01-01", "period_end": "2026-03-31", "notes": "Q1"
	}`, agency.ID), env.ownerTok, http.StatusCreated)
	var prepared ledger.TaxReturnResult
	if err := json.Unmarshal(createdReturn.Body.Bytes(), &prepared); err != nil {
		t.Fatal(err)
	}
	env.doJSON(http.MethodPut, fmt.Sprintf("%s/tax-returns/%d", base, prepared.ID), fmt.Sprintf(`{
		"tax_agency_id": %d, "tax_return_no": "TR-900", "period_start": "2026-01-01",
		"period_end": "2026-03-31", "notes": "Q1", "excluded_journal_line_ids": [], "adjustments": []
	}`, agency.ID), env.ownerTok, http.StatusOK)
	// A draft's figures are live, but it is still the saved return, with the
	// handle its edit lease needs.
	var draft struct {
		Return ledger.TaxFiling `json:"return"`
	}
	if err := json.Unmarshal(env.doJSON(http.MethodGet, fmt.Sprintf("%s/tax-returns/%d", base, prepared.ID), "", env.ownerTok, http.StatusOK).Body.Bytes(), &draft); err != nil {
		t.Fatal(err)
	}
	if saved, err := env.app.FindRecordById(ledger.CollectionTaxReturns, draft.Return.RecordID); err != nil ||
		saved.GetInt64("public_id") != prepared.ID || draft.Return.ID != prepared.ID || draft.Return.TaxReturnNo != "TR-000001" {
		t.Fatalf("draft = %+v, %v", draft.Return, err)
	}
	// While someone else is editing it, saving answers that it is locked.
	editor, _ := env.createStaffMember(env.company, "Second Owner", "second-owner@example.test", auth.RoleOwner, nil)
	lease, err := editlock.New(env.policy, nil).Acquire(env.app, editor.Id, env.company.Id, editlock.ResourceTaxReturns, draft.Return.RecordID, false)
	if err != nil {
		t.Fatal(err)
	}
	env.doJSON(http.MethodPut, fmt.Sprintf("%s/tax-returns/%d", base, prepared.ID), fmt.Sprintf(
		`{"tax_agency_id": %d, "period_start": "2026-01-01", "period_end": "2026-03-31"}`, agency.ID), env.ownerTok, http.StatusLocked)
	if err := editlock.New(env.policy, nil).Release(env.app, editor.Id, lease.Token); err != nil {
		t.Fatal(err)
	}
	filed := env.doJSON(http.MethodPost, fmt.Sprintf("%s/tax-returns/%d/actions/post", base, prepared.ID), `{}`, env.ownerTok, http.StatusOK)
	if !containsJSON(filed.Body.Bytes(), `"status":"filed"`) {
		t.Fatalf("tax return not filed: %s", filed.Body)
	}
	env.doJSON(http.MethodGet, fmt.Sprintf("%s/tax-returns/%d", base, prepared.ID), "", env.ownerTok, http.StatusOK)
	env.doJSON(http.MethodPost, fmt.Sprintf("%s/tax-returns/%d/payments", base, prepared.ID), `{
		"payment_date": "2026-04-20", "direction": "outgoing", "bank_account_id": 7001,
		"net_amount_cents": 0
	}`, env.ownerTok, http.StatusBadRequest)
	paymentBody := env.doJSON(http.MethodPost, fmt.Sprintf("%s/tax-returns/%d/payments", base, prepared.ID), `{
		"payment_date": "2026-04-20", "direction": "outgoing", "bank_account_id": 7001,
		"net_amount_cents": 500
	}`, env.ownerTok, http.StatusCreated)
	if !containsJSON(paymentBody.Body.Bytes(), `"status":"posted"`) {
		t.Fatalf("tax payment not posted: %s", paymentBody.Body)
	}

	// Banking review: a committed import line is listed and can be excluded.
	bank := env.insertAccount(env.company, 7008, "1010", "Savings", "asset", "bank", "debit", "")
	imp := env.saveRecord("bank_statement_imports", map[string]any{
		"public_id": 7200, "company": env.company.Id, "account": bank.Id,
		"source_format": "csv", "status": "committed", "line_count": 1,
		"statement_begin_balance_cents": 0, "statement_end_balance_cents": 0,
	})
	line := env.saveRecord("bank_statement_lines", map[string]any{
		"public_id": 7201, "company": env.company.Id, "bank_statement_import": imp.Id,
		"account": bank.Id, "line_order": 1, "txn_date": "2026-05-05",
		"amount_cents": -1234, "description": "Uncleared", "fingerprint": "review-1",
		"match_status": "unmatched",
	})
	other := env.saveRecord("companies", map[string]any{
		"name": "Other Co", "slug": "other-co", "active": true, "currency_code": "USD",
		"timezone": "UTC", "fiscal_year_start_month": 1, "setup_completed_at": time.Now().UTC(),
	})
	_, otherTok := env.createStaffMember(other, "Other Owner", "other-owner@example.test", auth.RoleOwner, nil)
	for _, path := range []string{
		"/bill-payments", "/bill-payments/options", "/assets", "/assets/depreciation-drafts",
		"/tax-returns", "/tax-returns/options", "/bank-statement-review",
	} {
		req := httptest.NewRequest(http.MethodGet, base+path, nil)
		req.Header.Set("Authorization", "Bearer "+otherTok)
		res := httptest.NewRecorder()
		env.mux.ServeHTTP(res, req)
		if res.Code != http.StatusForbidden && res.Code != http.StatusNotFound {
			t.Fatalf("cross-company GET %s: status=%d body=%s", path, res.Code, res.Body)
		}
	}

	review := env.doJSON(http.MethodGet, base+"/bank-statement-review", "", env.ownerTok, http.StatusOK)
	if !containsJSON(review.Body.Bytes(), "Uncleared") {
		t.Fatalf("review queue lacks the committed line: %s", review.Body)
	}
	env.doJSON(http.MethodPost, fmt.Sprintf("%s/bank-statement-lines/%d/actions/exclude", base, line.GetInt64("public_id")), `{"excluded":true}`, env.ownerTok, http.StatusOK)
	excluded := env.doJSON(http.MethodGet, base+"/bank-statement-review?show_excluded=1", "", env.ownerTok, http.StatusOK)
	if !containsJSON(excluded.Body.Bytes(), "Uncleared") {
		t.Fatalf("excluded line missing: %s", excluded.Body)
	}

}

func containsJSON(body []byte, needle string) bool {
	return json.Valid(body) && len(needle) > 0 && string(body) != "" && indexOf(string(body), needle) >= 0
}

func indexOf(haystack, needle string) int {
	for i := 0; i+len(needle) <= len(haystack); i++ {
		if haystack[i:i+len(needle)] == needle {
			return i
		}
	}
	return -1
}
