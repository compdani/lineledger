package postingtest

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/ledger"
)

func TestStaffBankRulesThroughStatementMatching(t *testing.T) {
	env := newBankRecTestEnv(t)
	env.insertAccount(env.company, 101, "1000", "Chequing", "asset", "bank", "debit", "")
	env.insertAccount(env.company, 102, "6000", "Utilities", "expense", "expense", "debit", "")
	env.insertAccount(env.company, 103, "1100", "Receivables", "asset", "accounts_receivable", "debit", "")
	env.saveRecord(ledger.CollectionContacts, map[string]any{
		"public_id": 501, "company": env.company.Id, "display_name": "City Power",
		"is_vendor": true, "is_active": true, "billing_line1": "Private address",
	})
	const rulesPath = "/api/lineledger/companies/juniper-co/bank-rules"
	const importsPath = "/api/lineledger/companies/juniper-co/bank-statement-imports"
	const create = `{"name":"Utilities","match_type":"contains","match_pattern":"city power","action_account_id":102,"priority":10}`

	_, salesToken := env.createStaffMember(env.company, "Sales Staff", "rules-sales@example.test", auth.RoleCustom, []string{string(auth.SectionCustomers)})
	env.doJSON(http.MethodPost, rulesPath, create, "", http.StatusUnauthorized)
	env.doJSON(http.MethodPost, rulesPath, create, salesToken, http.StatusForbidden)
	_, bankingToken := env.createStaffMember(env.company, "Banking Staff", "rules-banking@example.test", auth.RoleCustom, []string{string(auth.SectionBanking)})
	options := env.doJSON(http.MethodGet, rulesPath+"/options", "", bankingToken, http.StatusOK).Body.String()
	for _, label := range []string{"Chequing", "Utilities", "City Power"} {
		if !strings.Contains(options, label) {
			t.Errorf("missing picker option %q: %s", label, options)
		}
	}
	for _, private := range []string{"Receivables", "Private address", "balance_cents", "billing_line1"} {
		if strings.Contains(options, private) {
			t.Errorf("picker exposed %q: %s", private, options)
		}
	}

	invalid := strings.Replace(create, `"action_account_id":102`, `"action_account_id":9900`, 1)
	bad := env.doJSON(http.MethodPost, rulesPath, invalid, env.ownerTok, http.StatusUnprocessableEntity)
	if !strings.Contains(bad.Body.String(), `"action_account_id"`) {
		t.Fatalf("missing field error: %s", bad.Body)
	}
	rule := decodeBankStatementResponse[ledger.BankRuleResult](t, env.doJSON(http.MethodPost, rulesPath, create, env.ownerTok, http.StatusCreated))
	if rule.ID <= 0 || !rule.Active || rule.ActionAccountID != 102 {
		t.Fatalf("created rule = %+v", rule)
	}
	rulePath := fmt.Sprintf("%s/%d", rulesPath, rule.ID)
	other := env.saveRecord("companies", map[string]any{
		"name": "Other", "slug": "other", "active": true, "currency_code": "CAD", "timezone": "UTC",
		"setup_completed_at": time.Now().UTC(), "fiscal_year_start_month": 1,
	})
	_, otherToken := env.createStaffMember(other, "Other Staff", "rules-other@example.test", auth.RoleOwner, nil)
	foreign := strings.Replace(rulePath, "/juniper-co/", "/other/", 1)
	env.doJSON(http.MethodGet, foreign, "", otherToken, http.StatusNotFound)
	env.doJSON(http.MethodDelete, foreign, "", otherToken, http.StatusNotFound)

	const source = "Date,Description,Amount\n2026-05-20,CITY POWER WEB 1234,-25.00\n"
	staged := decodeBankStatementResponse[ledger.BankStatementImportResult](t, uploadBankStatement(t, env, http.MethodPost, importsPath, source, `{"account_id":101}`, "", http.StatusCreated))
	matchPath := fmt.Sprintf("%s/%d/matches", importsPath, staged.ID)
	result := decodeBankStatementResponse[ledger.BankStatementMatchResult](t, env.doJSON(http.MethodPost, matchPath, `{}`, env.ownerTok, http.StatusOK))
	if len(result.Lines) != 1 {
		t.Fatalf("matched lines = %+v", result.Lines)
	}
	line := result.Lines[0].Line
	if line.MatchStatus != ledger.StatementLineMatchStatusUnmatched || line.SuggestionSource != ledger.StatementSuggestionSourceRule ||
		line.SuggestedAccountID == nil || *line.SuggestedAccountID != 102 {
		t.Fatalf("rule suggestion = %+v", line)
	}
	saveFromLine := fmt.Sprintf(`{"statement_line_id":%d,"action_account_id":102}`, line.ID)
	learned := decodeBankStatementResponse[ledger.BankRuleResult](t, env.doJSON(http.MethodPost, rulesPath+"/from-statement-line", saveFromLine, env.ownerTok, http.StatusOK))
	if learned.MatchType != ledger.BankRuleMatchMerchantKey || learned.ID == rule.ID {
		t.Fatalf("rule from statement line = %+v", learned)
	}

	disable := strings.TrimSuffix(create, "}") + `,"is_active":false}`
	updated := decodeBankStatementResponse[ledger.BankRuleResult](t, env.doJSON(http.MethodPut, rulePath, disable, env.ownerTok, http.StatusOK))
	if updated.ID != rule.ID || updated.Active {
		t.Fatalf("updated rule = %+v", updated)
	}
	env.doJSON(http.MethodDelete, rulePath, "", env.ownerTok, http.StatusNoContent)
	list := decodeBankStatementResponse[[]ledger.BankRuleResult](t, env.doJSON(http.MethodGet, rulesPath, "", env.ownerTok, http.StatusOK))
	if len(list) != 1 || list[0].ID != learned.ID {
		t.Fatalf("remaining rules = %+v", list)
	}
	entries, err := env.app.FindAllRecords(ledger.CollectionJournalEntries)
	if err != nil || len(entries) != 0 {
		t.Fatalf("journal entry count = %d, err = %v", len(entries), err)
	}
}
