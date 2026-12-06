package postingtest

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/ledger"
	"github.com/compdani/lineledger/internal/web"
)

func TestStaffExpenseOptionsRoute(t *testing.T) {
	env := newBankRecTestEnv(t)
	env.insertAccount(env.company, 1001, "1000", "Chequing", "asset", "bank", "debit", "")
	env.insertAccount(env.company, 1002, "6000", "Supplies", "expense", "expense", "debit", "")
	env.saveRecord(access.CollectionPaymentMethods, map[string]any{
		"public_id": 1101, "company": env.company.Id, "name": "Visa", "is_card": true, "is_active": true,
	})
	env.saveRecord(ledger.CollectionContacts, map[string]any{
		"public_id": 1201, "company": env.company.Id, "display_name": "Office Store", "is_vendor": true, "is_active": true,
	})
	env.saveRecord(ledger.CollectionTaxCodes, map[string]any{
		"public_id": 1301, "company": env.company.Id, "code": "LOW", "name": "Low-rate tax",
		"rate": "0.0500", "applies_to": "both", "is_recoverable": true, "is_active": true,
	})

	draft, err := env.service.SaveExpense(context.Background(), env.actor, env.company.Id, ledger.ExpenseInput{
		PaymentAccountID: 1001,
		PaymentMethodID:  int64Pointer(1101),
		ExpenseDate:      "2026-06-10",
		PayeeContactID:   int64Pointer(1201),
		Lines: []ledger.ExpenseLineInput{
			{AccountID: 1002, AmountCents: 10000, TaxCodeID: int64Pointer(1301)},
		},
	})
	if err != nil {
		t.Fatalf("save expense fixture: %v", err)
	}

	if draft.TaxCents != 5 {
		t.Fatalf("expense tax on 100.00 at 0.05%% = %d cents, want 5", draft.TaxCents)
	}
	mux := env.mux

	const base = web.APIPrefix + "/companies/juniper-co/expenses/options"
	_, purchasing := env.createStaffMember(env.company, "Purchasing", "options.purchases@example.test", auth.RoleCustom, []string{string(auth.SectionVendors)})
	_, banking := env.createStaffMember(env.company, "Banking", "options.banking@example.test", auth.RoleCustom, []string{string(auth.SectionBanking)})

	expenseOptionsDo(t, mux, base, "", http.StatusUnauthorized)
	expenseOptionsDo(t, mux, base, banking, http.StatusForbidden)

	resp := expenseOptionsDo(t, mux, base, purchasing, http.StatusOK)
	if cache := resp.Header().Get("Cache-Control"); cache != "no-store" {
		t.Fatalf("Cache-Control = %q, want no-store", cache)
	}
	var options ledger.ExpenseOptions
	if err := json.Unmarshal(resp.Body.Bytes(), &options); err != nil {
		t.Fatalf("decode options: %v; body=%s", err, resp.Body)
	}
	if options.CurrencyCode != "CAD" || options.Today == "" {
		t.Fatalf("metadata = %+v", options)
	}
	if len(options.PaymentAccounts) != 1 || options.PaymentAccounts[0].ID != 1001 ||
		options.PaymentAccounts[0].Code != "1000" || options.PaymentAccounts[0].Name != "Chequing" ||
		options.PaymentAccounts[0].CurrencyCode != "CAD" || !options.PaymentAccounts[0].Active {
		t.Fatalf("payment accounts = %+v", options.PaymentAccounts)
	}
	if len(options.LineAccounts) != 2 || options.LineAccounts[1].ID != 1002 {
		t.Fatalf("line accounts = %+v", options.LineAccounts)
	}
	if len(options.PaymentMethods) != 1 || options.PaymentMethods[0].ID != 1101 || options.PaymentMethods[0].Name != "Visa" {
		t.Fatalf("payment methods = %+v", options.PaymentMethods)
	}
	if len(options.Payees) != 1 || options.Payees[0].ID != 1201 || options.Payees[0].Name != "Office Store" {
		t.Fatalf("payees = %+v", options.Payees)
	}
	if len(options.TaxCodes) != 1 || options.TaxCodes[0].ID != 1301 || options.TaxCodes[0].RatePercent != "0.05" ||
		!options.TaxCodes[0].IsRecoverable || !options.TaxCodes[0].Active {
		t.Fatalf("tax codes = %+v", options.TaxCodes)
	}

	var raw map[string]json.RawMessage
	if err := json.Unmarshal(resp.Body.Bytes(), &raw); err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"payment_accounts", "line_accounts", "payment_methods", "payees", "tax_codes"} {
		value := strings.TrimSpace(string(raw[field]))
		if value == "" || value == "null" || !strings.HasPrefix(value, "[") {
			t.Fatalf("%s is not a JSON array: %s", field, value)
		}
	}
	if body := resp.Body.String(); strings.Contains(body, "balance_cents") || strings.Contains(body, "notes") {
		t.Fatalf("options leaked private record details: %s", body)
	}

	path := base + "?expense_id=" + strconv.FormatInt(draft.ID, 10)
	resp = expenseOptionsDo(t, mux, path, purchasing, http.StatusOK)
	if cache := resp.Header().Get("Cache-Control"); cache != "no-store" {
		t.Fatalf("expense options Cache-Control = %q, want no-store", cache)
	}
	for name, rawID := range map[string]string{
		"missing": "999999", "zero": "0", "negative": "-2", "malformed": "bogus",
	} {
		resp = expenseOptionsDo(t, mux, base+"?expense_id="+rawID, purchasing, http.StatusNotFound)
		if cache := resp.Header().Get("Cache-Control"); cache != "no-store" {
			t.Fatalf("%s expense id Cache-Control = %q, want no-store", name, cache)
		}
	}
}

func expenseOptionsDo(t *testing.T, mux http.Handler, path, token string, want int) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != want {
		t.Fatalf("GET %s: status=%d want %d; body=%s", path, rec.Code, want, rec.Body.String())
	}
	return rec
}

func int64Pointer(value int64) *int64 {
	return &value
}
