package postingtest

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/compdani/lineledger/internal/audit"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/ledger"
	"github.com/compdani/lineledger/internal/web"
)

func TestStaffExpenseRoutes(t *testing.T) {
	env := newBankRecTestEnv(t)
	env.insertAccount(env.company, 1001, "1000", "Chequing", "asset", "bank", "debit", "")
	env.insertAccount(env.company, 1002, "6000", "Supplies", "expense", "expense", "debit", "")
	_, purchases := env.createStaffMember(env.company, "Purchasing", "purchases@example.test", auth.RoleCustom, []string{string(auth.SectionVendors)})
	_, banking := env.createStaffMember(env.company, "Banking", "banking@example.test", auth.RoleCustom, []string{string(auth.SectionBanking)})

	const base = web.APIPrefix + "/companies/juniper-co/expenses"
	const body = `{"payment_account_id":1001,"expense_date":"2026-02-01","reference":"Supplies","payee_name":"Office Store","lines":[{"account_id":1002,"amount_cents":425}]}`
	env.doJSON(http.MethodGet, base, "", "", http.StatusUnauthorized)
	env.doJSON(http.MethodPost, base, body, banking, http.StatusForbidden)
	env.doJSON(http.MethodGet, base+"?offset=-1", "", purchases, http.StatusUnprocessableEntity)

	var created ledger.ExpenseResult
	resp := env.doJSON(http.MethodPost, base, body, purchases, http.StatusCreated)
	if err := json.Unmarshal(resp.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if created.ID <= 0 || created.Status != "draft" || created.AmountCents != 425 || resp.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("unexpected draft response: %s", resp.Body)
	}
	path := base + "/" + strconv.FormatInt(created.ID, 10)
	env.doJSON(http.MethodGet, path, "", purchases, http.StatusOK)
	env.doJSON(http.MethodGet, base+"/bogus", "", purchases, http.StatusNotFound)
	resp = env.doJSON(http.MethodGet, base+"?search=Supplies&payment_account_id=1001", "", purchases, http.StatusOK)
	var list struct{ Items []ledger.ExpenseResult }
	if err := json.Unmarshal(resp.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Items) != 1 || list.Items[0].ID != created.ID {
		t.Fatalf("unexpected list response: %s", resp.Body)
	}

	env.doJSON(http.MethodPut, path, strings.Replace(body, "425", "500", 1), purchases, http.StatusOK)
	env.company.Set("warn_date", "2026-02-01")
	if err := env.app.Save(env.company); err != nil {
		t.Fatal(err)
	}
	resp = env.doJSON(http.MethodPost, path+"/actions/post", "{}", purchases, http.StatusConflict)
	if !strings.Contains(resp.Body.String(), `"confirmation_required":true`) {
		t.Fatalf("expected warning confirmation: %s", resp.Body)
	}
	env.doJSON(http.MethodPost, path+"/actions/post", `{"confirm_warnings":true}`, purchases, http.StatusOK)
	env.doJSON(http.MethodDelete, path, "", purchases, http.StatusConflict)
	resp = env.doJSON(http.MethodPost, path+"/actions/void", `{"void_date":"2026-02-02"}`, purchases, http.StatusOK)
	var voided ledger.ExpenseResult
	if err := json.Unmarshal(resp.Body.Bytes(), &voided); err != nil {
		t.Fatal(err)
	}
	if voided.Status != "void" || voided.ReversalJournalEntryID == nil || voided.AmountCents != 500 {
		t.Fatalf("unexpected void response: %s", resp.Body)
	}

	resp = env.doJSON(http.MethodPost, base, body, purchases, http.StatusCreated)
	var draft ledger.ExpenseResult
	if err := json.Unmarshal(resp.Body.Bytes(), &draft); err != nil {
		t.Fatal(err)
	}
	draftPath := base + "/" + strconv.FormatInt(draft.ID, 10)
	env.doJSON(http.MethodDelete, draftPath, "", purchases, http.StatusNoContent)
	env.doJSON(http.MethodGet, draftPath, "", purchases, http.StatusNotFound)
	report, err := audit.Verify(env.app, env.company.Id)
	if err != nil || !report.OK {
		t.Fatalf("verify audit: %+v, %v", report, err)
	}
}

func TestStaffExpenseForeignCurrencyAndTaxReturn(t *testing.T) {
	env := newBankRecTestEnv(t)
	env.insertAccount(env.company, 1001, "1000", "US Chequing", "asset", "bank", "debit", "USD")
	env.insertAccount(env.company, 1002, "6000", "Supplies", "expense", "expense", "debit", "")
	payable := env.insertAccount(env.company, 1003, "2000", "Tax Payable", "liability", "tax_payable", "credit", "")
	agency := env.saveRecord(ledger.CollectionTaxAgencies, map[string]any{
		"public_id": 601, "company": env.company.Id, "name": "Federal", "liability_account": payable.Id, "is_active": true,
	})
	env.saveRecord(ledger.CollectionTaxCodes, map[string]any{
		"public_id": 701, "company": env.company.Id, "code": "TAX", "name": "Tax",
		"tax_agency": agency.Id, "rate": "5", "applies_to": "both", "is_recoverable": true, "is_active": true,
	})

	const base = web.APIPrefix + "/companies/juniper-co/expenses"
	const body = `{"payment_account_id":1001,"expense_date":"2026-02-01","payee_name":"Office Store","lines":[{"account_id":1002,"amount_cents":10000,"tax_code_id":701}]}`
	resp := env.doJSON(http.MethodPost, base, body, env.ownerTok, http.StatusCreated)
	var draft ledger.ExpenseResult
	if err := json.Unmarshal(resp.Body.Bytes(), &draft); err != nil {
		t.Fatal(err)
	}
	path := base + "/" + strconv.FormatInt(draft.ID, 10)
	resp = env.doJSON(http.MethodGet, base+"/options?expense_id="+strconv.FormatInt(draft.ID, 10), "", env.ownerTok, http.StatusOK)
	var options ledger.ExpenseOptions
	if err := json.Unmarshal(resp.Body.Bytes(), &options); err != nil {
		t.Fatal(err)
	}
	if options.CurrencyCode != "CAD" || len(options.PaymentAccounts) != 1 || options.PaymentAccounts[0].CurrencyCode != "USD" {
		t.Fatalf("unexpected currency options: %s", resp.Body)
	}
	resp = env.doJSON(http.MethodPost, path+"/actions/post", "{}", env.ownerTok, http.StatusUnprocessableEntity)
	if !strings.Contains(resp.Body.String(), "No exchange rate") {
		t.Fatalf("unexpected missing rate error: %s", resp.Body)
	}
	if _, err := ledger.UpsertSharedProviderExchangeRate(env.app, "USD", "CAD", "1.35", "2026-02-01", "fixture", time.Now()); err != nil {
		t.Fatal(err)
	}
	resp = env.doJSON(http.MethodPost, path+"/actions/post", "{}", env.ownerTok, http.StatusOK)
	var posted ledger.ExpenseResult
	if err := json.Unmarshal(resp.Body.Bytes(), &posted); err != nil {
		t.Fatal(err)
	}
	if posted.CurrencyCode != "USD" || posted.FXRate != "1.35" || posted.HomeAmountCents == nil ||
		*posted.HomeAmountCents != 14175 || posted.AmountCents != 10500 || posted.TaxCents != 500 {
		t.Fatalf("unexpected posted currency amounts: %s", resp.Body)
	}
	report, err := env.service.PrepareTaxReturn(context.Background(), env.actor, env.company.Id, ledger.TaxReturnInput{
		TaxAgencyID: 601, PeriodStart: "2026-02-01", PeriodEnd: "2026-02-28",
	})
	if err != nil || report.InputTaxCents != 675 {
		t.Fatalf("expected 675 home cents in tax return, got %+v, %v", report, err)
	}
}
