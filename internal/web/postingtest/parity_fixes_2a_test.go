package postingtest

import (
	"errors"
	"fmt"
	"net/http"
	"testing"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/ledger"
)

func TestParityFixes2ABankRegisterScope(t *testing.T) {
	e := newParityEnv(t)
	e.account(1030, "1030", "Card", "liability", "credit_card", "credit")
	closed := e.account(1040, "1040", "Closed", "asset", "bank", "debit")
	closed.Set("is_active", false)
	if err := e.app.Save(closed); err != nil {
		t.Fatal(err)
	}
	e.do(http.MethodGet, e.base("parity-co")+"/accounts/1030/register", "", e.bankingTok, http.StatusOK)
	var accounts struct {
		Items []struct {
			ID int64 `json:"id"`
		} `json:"items"`
	}
	e.json(http.MethodGet, e.base("parity-co")+"/banking/register/accounts", "", e.bankingTok, http.StatusOK, &accounts)
	if len(accounts.Items) != 3 || accounts.Items[2].ID != 1030 {
		t.Fatalf("register accounts = %+v", accounts.Items)
	}
	// The service refuses a member without Banking on its own, not only the route.
	for _, user := range []*core.Record{e.accounting, e.customers} {
		actor, err := e.policy.ResolvePrincipal(e.app, user)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := e.service.AccountRegister(t.Context(), actor, e.company.Id, 1000, "", "", ""); !errors.Is(err, access.ErrSectionForbidden) {
			t.Fatalf("register for %s = %v", user.GetString("name"), err)
		}
	}
}

func TestParityFixes2AChequeNumbers(t *testing.T) {
	e := newParityEnv(t)
	e.account(1020, "1020", "Second", "asset", "bank", "debit")
	actor, err := e.policy.ResolvePrincipal(e.app, e.owner)
	if err != nil {
		t.Fatal(err)
	}
	save := func(bank int64, number, want string) {
		t.Helper()
		cheque, err := e.service.SaveCheque(t.Context(), actor, e.company.Id, ledger.ChequeInput{
			BankAccountID: bank, PayeeName: "Payee", ChequeNo: number, ChequeDate: "2026-10-01",
			Lines: []ledger.BankingLineInput{{AccountID: 5000, AmountCents: 100}},
		})
		if err != nil || cheque.ChequeNo != want {
			t.Fatalf("cheque on %d = %q, %v; want %q", bank, cheque.ChequeNo, err, want)
		}
	}
	save(1000, "A0099x", "A0099x")
	save(1000, "", "A0100x")
	save(1000, "0007", "0007")
	save(1000, "", "0008")
	// Another chequebook has its own sequence.
	save(1020, "", "1001")
	// The other company's bank account is not reachable.
	e.do(http.MethodGet, e.base("parity-co")+"/cheques/number?bank_account_id=6001&number=1", "", e.bankingTok, http.StatusNotFound)
}

func TestParityFixes2AAssetLifecycleAccess(t *testing.T) {
	e := newParityEnv(t)
	e.account(1500, "1500", "Equipment", "asset", "fixed_asset", "debit")
	e.account(1510, "1510", "Accumulated", "asset", "fixed_asset", "credit")
	e.account(6900, "6900", "Depreciation", "expense", "expense", "debit")
	var asset struct {
		ID int64 `json:"id"`
	}
	e.json(http.MethodPost, e.base("parity-co")+"/assets", `{"asset_no":"FA-1","name":"Van","asset_account_id":1500,"accum_depreciation_account_id":1510,"depreciation_expense_account_id":6900,"acquired_date":"2026-02-01","in_service_date":"2026-02-01","cost_cents":12000,"useful_life_months":12}`,
		e.accountingTok, http.StatusCreated, &asset)
	e.other.Set("features_fixed_assets", true)
	if err := e.app.Save(e.other); err != nil {
		t.Fatal(err)
	}
	for _, route := range [][2]string{{http.MethodPost, "/actions/archive"}, {http.MethodPost, "/actions/restore"}, {http.MethodDelete, ""}} {
		path := fmt.Sprintf("/assets/%d%s", asset.ID, route[1])
		e.do(route[0], e.base("parity-co")+path, "", e.bankingTok, http.StatusForbidden)
		// The other company's owner, through their own company.
		e.do(route[0], e.base("other-parity")+path, "", e.otherTok, http.StatusNotFound)
	}
	rec := ledgerRecord(t, e.app, ledger.CollectionAssets, asset.ID)
	if !rec.GetBool("is_active") || rec.GetString("deleted_at") != "" {
		t.Fatal("a refused request changed the asset")
	}
	// The member who may do it.
	e.do(http.MethodPost, fmt.Sprintf("%s/assets/%d/actions/archive", e.base("parity-co"), asset.ID), "", e.accountingTok, http.StatusNoContent)
}

func TestParityFixes2AVendorCreditScope(t *testing.T) {
	e := newParityEnv(t)
	line := func(id int64, company *core.Record, account *core.Record, posted bool, debit, credit int64) {
		t.Helper()
		entry := e.record("journal_entries", map[string]any{
			"public_id": id, "company": company.Id, "entry_no": fmt.Sprintf("E-%d", id),
			"entry_date": "2026-05-01", "revision": 1, "is_posted": posted,
		})
		e.record("journal_lines", map[string]any{
			"public_id": id, "company": company.Id, "journal_entry": entry.Id, "account": account.Id,
			"contact": e.vendor.Id, "entry_date": "2026-05-01", "debit_cents": debit, "credit_cents": credit, "is_posted": posted,
		})
	}
	e.record("bills", map[string]any{
		"public_id": 8801, "company": e.company.Id, "contact": e.vendor.Id, "bill_no": "B-1", "bill_type": "vendor",
		"bill_date": "2026-05-01", "due_date": "2026-05-31", "status": "posted", "subtotal_cents": 10000, "total_cents": 10000,
		"currency_code": "USD", "exchange_rate": "1",
	})
	otherAP := e.account(6020, "2000", "Other payables", "liability", "accounts_payable", "credit", e.other)
	line(8901, e.company, e.ap, true, 0, 7000)
	line(8902, e.company, e.ap, false, 0, 500)        // draft
	line(8903, e.company, e.taxPayable, true, 0, 300) // not payables
	line(8904, e.other, otherAP, true, 0, 900)        // another company
	var options struct {
		Credit *struct {
			Credit int64 `json:"credit_cents"`
			Net    int64 `json:"net_cents"`
		} `json:"credit_summary"`
	}
	e.json(http.MethodGet, e.base("parity-co")+"/bill-payments/options?role=vendor&contact_id=6002", "", e.vendorsTok, http.StatusOK, &options)
	if options.Credit == nil || options.Credit.Net != 7000 || options.Credit.Credit != 3000 {
		t.Fatalf("available credit = %+v", options.Credit)
	}
}

func TestParityFixes2AAccountOptions(t *testing.T) {
	e := newParityEnv(t)
	e.company.Set("multicurrency_enabled", true)
	if err := e.app.Save(e.company); err != nil {
		t.Fatal(err)
	}
	e.record("company_currencies", map[string]any{"company": e.company.Id, "currency_code": "EUR", "is_home": false, "is_active": true})
	// A stray row for the home currency must not make it selectable.
	e.record("company_currencies", map[string]any{"company": e.company.Id, "currency_code": "USD", "is_home": false, "is_active": true})
	e.account(3900, "3900", "Opening Balance Equity", "equity", "equity", "credit")
	base := e.base("parity-co") + "/accounts"
	type result struct {
		ID       int64  `json:"id"`
		Currency string `json:"currency_code"`
		Balance  int64  `json:"balance_cents"`
		Expenses bool   `json:"use_for_expenses"`
		Activity string `json:"cash_flow_activity"`
	}
	e.do(http.MethodPost, base, `{"code":"1201","name":"Home","subtype":"bank","active":true,"currency_code":"USD"}`, e.accountingTok, http.StatusBadRequest)
	var foreign result
	e.json(http.MethodPost, base, `{"code":"1202","name":"Euro","subtype":"bank","active":true,"currency_code":"EUR","opening_balance_cents":5000,"opening_balance_as_of":"2026-01-15"}`, e.accountingTok, http.StatusCreated, &foreign)
	lines, err := e.app.CountRecords("journal_lines", dbx.HashExp{"company": e.company.Id})
	if err != nil || foreign.Currency != "EUR" || foreign.Balance != 0 || lines != 0 {
		t.Fatalf("foreign account opening = %+v, %d lines, %v", foreign, lines, err)
	}
	// A system account never becomes an expense payment source.
	system := e.account(2300, "2300", "Payroll liabilities", "liability", "current_liability", "credit")
	system.Set("is_system", true)
	if err := e.app.Save(system); err != nil {
		t.Fatal(err)
	}
	system = ledgerRecord(t, e.app, ledger.CollectionAccounts, 2300)
	var edited result
	e.json(http.MethodPut, base+"/2300", fmt.Sprintf(`{"code":"2300","name":"Payroll due","subtype":"current_liability","active":true,"use_for_expenses":true,"expected_updated":%q}`,
		system.GetString("updated")), e.accountingTok, http.StatusOK, &edited)
	if edited.Expenses {
		t.Fatalf("system account = %+v", edited)
	}
	// Income and expense accounts take no cash flow activity.
	var income result
	e.json(http.MethodPost, base, `{"code":"4100","name":"Fees","subtype":"income","active":true,"cash_flow_activity":"investing"}`, e.accountingTok, http.StatusCreated, &income)
	if income.Activity != "" {
		t.Fatalf("income account = %+v", income)
	}
}
