package ledger_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/ledger"
)

func TestBankRulePatternParity(t *testing.T) {
	if ledger.BankRuleSpecificity(ledger.BankRuleMatchEquals) != 0 ||
		ledger.BankRuleSpecificity(ledger.BankRuleMatchMerchantKey) != 1 ||
		ledger.BankRuleSpecificity(ledger.BankRuleMatchStartsWith) != 2 ||
		ledger.BankRuleSpecificity(ledger.BankRuleMatchContains) != 3 ||
		ledger.BankRuleSpecificity(ledger.BankRuleMatchRegex) != 4 {
		t.Fatalf("specificity drifted from BankRuleMatchType")
	}
	if ledger.BankRuleSpecificity(ledger.BankRuleMatchMerchantKey) >= ledger.BankRuleSpecificity(ledger.BankRuleMatchContains) {
		t.Fatal("merchant-key should beat contains at the same priority")
	}

	cases := []struct {
		kind    string
		pattern string
		text    string
		want    bool
	}{
		{ledger.BankRuleMatchContains, "stripe", "STRIPE PAYOUT 123", true},
		{ledger.BankRuleMatchStartsWith, "stripe", "Stripe payout", true},
		{ledger.BankRuleMatchStartsWith, "stripe", "Refund from Stripe", false},
		{ledger.BankRuleMatchEquals, "STRIPE", "Stripe", true},
		{ledger.BankRuleMatchRegex, `cheque #\d+`, "Cheque #1042", true},
		{ledger.BankRuleMatchRegex, `(?=cheque)`, "cheque", false},
		{ledger.BankRuleMatchRegex, `(a)\1`, "aa", false},
		{ledger.BankRuleMatchContains, "", "stripe", false},
		{ledger.BankRuleMatchMerchantKey, "Pre-Authorized Payment, L SOCIO DIGITAL FEE/FRA    ,", "PRE-AUTHORIZED PAYMENT, L SOCIO DIGITAL FEE/FRA REF 8812", true},
		{ledger.BankRuleMatchMerchantKey, "L SOCIO DIGITAL FEE/FRA", "PRE-AUTHORIZED PAYMENT, ROGERS", false},
		{ledger.BankRuleMatchMerchantKey, "pre authorized payment l socio digital fee fra", "PRE-AUTHORIZED PAYMENT, L SOCIO DIGITAL FEE/FRA REF 1", true},
		{ledger.BankRuleMatchMerchantKey, "Pre-Authorized Payment, L SOCIO DIGITAL FEE/FRA", "L SOCIO DIGITAL FEE/FRA 2026-09-03", false},
		{ledger.BankRuleMatchMerchantKey, "chq", "anything", false},
		{ledger.BankRuleMatchEquals, "AWS", "", false},
	}
	for _, tc := range cases {
		got := ledger.BankRuleMatches(tc.kind, tc.pattern, tc.text)
		if got != tc.want {
			t.Errorf("BankRuleMatches(%s, %q, %q) = %v, want %v", tc.kind, tc.pattern, tc.text, got, tc.want)
		}
	}
}

func TestBankRuleCRUDEvaluationAndFromLine(t *testing.T) {
	env := newAccountEnv(t)
	svc := ledger.NewService(env.app, env.access)
	ctx := context.Background()

	col, err := env.app.FindCollectionByNameOrId(ledger.CollectionBankRules)
	if err != nil {
		t.Fatalf("bank_rules collection: %v", err)
	}
	if col.ListRule != nil || col.ViewRule != nil || col.CreateRule != nil || col.UpdateRule != nil || col.DeleteRule != nil {
		t.Fatal("bank_rules API rules must stay locked")
	}

	insertBankRecTestAccount(t, env, env.company, 9910, "1000", "Operating", "asset", "bank", "debit", "CAD")
	insertBankRecTestAccount(t, env, env.company, 9911, "6100", "Meals", "expense", "expense", "debit", "CAD")
	expB := insertBankRecTestAccount(t, env, env.company, 9912, "6200", "Software", "expense", "expense", "debit", "CAD")
	insertBankRecTestAccount(t, env, env.company, 9913, "1200", "Accounts Receivable", "asset", "accounts_receivable", "debit", "CAD")
	inactive := insertBankRecTestAccount(t, env, env.company, 9914, "6300", "Retired", "expense", "expense", "debit", "CAD")
	inactive.Set("is_active", false)
	if err := env.app.Save(inactive); err != nil {
		t.Fatalf("deactivate account: %v", err)
	}
	insertBankRecTestAccount(t, env, env.other, 9915, "6100", "Other Meals", "expense", "expense", "debit", "CAD")
	insertMatchTestContact(t, env.app, env.company.Id, 9921, "L Socio Digital", true, expB, nil)
	insertMatchTestContact(t, env.app, env.company.Id, 9922, "Closed Vendor", false, expB, nil)

	journalsBefore := countCompanyCollectionRecords(t, env.app, ledger.CollectionJournalEntries, env.company.Id)
	linesBefore := countCompanyCollectionRecords(t, env.app, ledger.CollectionJournalLines, env.company.Id)

	if _, err := svc.SaveBankRule(ctx, env.salesActor, env.company.Id, ledger.BankRuleInput{
		Name: "Nope", MatchType: ledger.BankRuleMatchContains, MatchPattern: "nope", ActionAccountID: 9911, Active: boolPtr(true),
	}); !errors.Is(err, access.ErrSectionForbidden) {
		t.Fatalf("sales save: %v", err)
	}

	if _, err := svc.SaveBankRule(ctx, env.actor, env.company.Id, ledger.BankRuleInput{
		Name: "AR", MatchType: ledger.BankRuleMatchContains, MatchPattern: "ar", ActionAccountID: 9913, Active: boolPtr(true),
	}); !isBankRuleField(err, "action_account_id") {
		t.Fatalf("control account should be rejected, got %v", err)
	}
	if _, err := svc.SaveBankRule(ctx, env.actor, env.company.Id, ledger.BankRuleInput{
		Name: "Dead", MatchType: ledger.BankRuleMatchContains, MatchPattern: "dead", ActionAccountID: 9914, Active: boolPtr(true),
	}); !isBankRuleField(err, "action_account_id") {
		t.Fatalf("inactive account should be rejected, got %v", err)
	}
	if _, err := svc.SaveBankRule(ctx, env.actor, env.company.Id, ledger.BankRuleInput{
		Name: "Foreign", MatchType: ledger.BankRuleMatchContains, MatchPattern: "foreign", ActionAccountID: 9915, Active: boolPtr(true),
	}); !isBankRuleField(err, "action_account_id") {
		t.Fatalf("other-tenant account should be rejected, got %v", err)
	}
	if _, err := svc.SaveBankRule(ctx, env.actor, env.company.Id, ledger.BankRuleInput{
		Name: "Bad contact", MatchType: ledger.BankRuleMatchContains, MatchPattern: "vendor", ActionAccountID: 9911, ActionContactID: 9922, Active: boolPtr(true),
	}); !isBankRuleField(err, "action_contact_id") {
		t.Fatalf("inactive contact should be rejected, got %v", err)
	}
	if _, err := svc.SaveBankRule(ctx, env.actor, env.company.Id, ledger.BankRuleInput{
		Name: "Lookahead", MatchType: ledger.BankRuleMatchRegex, MatchPattern: "(?=cheque)", ActionAccountID: 9911, Active: boolPtr(true),
	}); !isBankRuleField(err, "match_pattern") {
		t.Fatalf("PCRE lookahead should be rejected, got %v", err)
	}

	active := true
	broad, err := svc.SaveBankRule(ctx, env.actor, env.company.Id, ledger.BankRuleInput{
		Name: "Any payment", MatchType: ledger.BankRuleMatchContains, MatchPattern: "payment",
		ActionAccountID: 9911, Priority: 0, Active: &active,
	})
	if err != nil {
		t.Fatalf("save contains rule: %v", err)
	}
	specific, err := svc.SaveBankRule(ctx, env.actor, env.company.Id, ledger.BankRuleInput{
		Name: "L Socio Digital", MatchType: ledger.BankRuleMatchMerchantKey,
		MatchPattern:    "pre authorized payment l socio digital fee fra",
		ActionAccountID: 9912, ActionContactID: 9921, Priority: 0, Active: &active,
	})
	if err != nil {
		t.Fatalf("save merchant rule: %v", err)
	}
	late, err := svc.SaveBankRule(ctx, env.actor, env.company.Id, ledger.BankRuleInput{
		Name: "Stripe late", MatchType: ledger.BankRuleMatchEquals, MatchPattern: "Stripe",
		ActionAccountID: 9912, Priority: 0, Active: &active,
	})
	if err != nil {
		t.Fatalf("save late equals rule: %v", err)
	}
	early, err := svc.SaveBankRule(ctx, env.actor, env.company.Id, ledger.BankRuleInput{
		Name: "Stripe early", MatchType: ledger.BankRuleMatchEquals, MatchPattern: "Stripe",
		ActionAccountID: 9911, Priority: 0, Active: &active,
	})
	if err != nil {
		t.Fatalf("save early equals rule: %v", err)
	}
	// Recreate in public-id order: delete both and insert the lower id first.
	if err := svc.DeleteBankRule(ctx, env.actor, env.company.Id, late.ID); err != nil {
		t.Fatalf("delete late: %v", err)
	}
	if err := svc.DeleteBankRule(ctx, env.actor, env.company.Id, early.ID); err != nil {
		t.Fatalf("delete early: %v", err)
	}
	firstEquals, err := svc.SaveBankRule(ctx, env.actor, env.company.Id, ledger.BankRuleInput{
		Name: "Stripe first", MatchType: ledger.BankRuleMatchEquals, MatchPattern: "Stripe",
		ActionAccountID: 9911, Priority: 5, Active: &active,
	})
	if err != nil {
		t.Fatalf("save first equals: %v", err)
	}
	secondEquals, err := svc.SaveBankRule(ctx, env.actor, env.company.Id, ledger.BankRuleInput{
		Name: "Stripe second", MatchType: ledger.BankRuleMatchEquals, MatchPattern: "Stripe",
		ActionAccountID: 9912, Priority: 1, Active: &active,
	})
	if err != nil {
		t.Fatalf("save second equals: %v", err)
	}
	if _, err := svc.SaveBankRule(ctx, env.actor, env.company.Id, ledger.BankRuleInput{
		Name: "Dormant", MatchType: ledger.BankRuleMatchContains, MatchPattern: "dormant",
		ActionAccountID: 9911, Active: boolPtr(false),
	}); err != nil {
		t.Fatalf("save inactive rule: %v", err)
	}
	if _, err := svc.SaveBankRule(ctx, env.otherActor, env.other.Id, ledger.BankRuleInput{
		Name: "Other tenant", MatchType: ledger.BankRuleMatchContains, MatchPattern: "payment",
		ActionAccountID: 9915, Active: &active,
	}); err != nil {
		t.Fatalf("save other tenant rule: %v", err)
	}

	matches, err := svc.EvaluateBankRules(ctx, env.actor, env.company.Id, []string{
		"PRE-AUTHORIZED PAYMENT, L SOCIO DIGITAL FEE/FRA REF 8812",
		"Stripe",
		"dormant vendor",
		"CHQ 00123",
	})
	if err != nil {
		t.Fatalf("evaluate: %v", err)
	}
	if len(matches) != 2 {
		t.Fatalf("evaluate matches = %+v", matches)
	}
	if matches[0].Index != 0 || matches[0].Rule.ID != specific.ID || matches[0].Rule.ActionAccountID != 9912 ||
		matches[0].Rule.ActionContactID == nil || *matches[0].Rule.ActionContactID != 9921 {
		t.Fatalf("merchant-key should beat contains: %+v", matches[0])
	}
	if matches[1].Index != 1 || matches[1].Rule.ID != secondEquals.ID || matches[1].Rule.ActionAccountID != 9912 {
		t.Fatalf("lower priority number should win over an older rule: %+v (first=%d second=%d)", matches[1], firstEquals.ID, secondEquals.ID)
	}
	if _, err := svc.EvaluateBankRules(ctx, env.salesActor, env.company.Id, []string{"Stripe"}); !errors.Is(err, access.ErrSectionForbidden) {
		t.Fatalf("sales evaluate: %v", err)
	}

	listed, err := svc.ListBankRules(ctx, env.actor, env.company.Id)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(listed) < 2 || listed[0].Priority > listed[1].Priority {
		t.Fatalf("list should be priority order: %+v", listed)
	}
	renamed, err := svc.SaveBankRule(ctx, env.actor, env.company.Id, ledger.BankRuleInput{
		ID: broad.ID, Name: "Any payment renamed", MatchType: ledger.BankRuleMatchContains, MatchPattern: "payment",
		ActionAccountID: 9911, Priority: 0,
	})
	if err != nil {
		t.Fatalf("update without active flag: %v", err)
	}
	if !renamed.Active || renamed.Name != "Any payment renamed" {
		t.Fatalf("nil active should keep the stored flag: %+v", renamed)
	}
	got, err := svc.GetBankRule(ctx, env.actor, env.company.Id, broad.ID)
	if err != nil || got.Name != "Any payment renamed" {
		t.Fatalf("get updated rule: %+v err=%v", got, err)
	}
	if _, err := svc.GetBankRule(ctx, env.otherActor, env.other.Id, broad.ID); !errors.Is(err, ledger.ErrBankRuleNotFound) {
		t.Fatalf("other tenant should not see the rule, got %v", err)
	}

	// "Always do this" upserts one merchant-key rule and fills siblings only.
	staged, err := svc.PreviewBankStatementImport(ctx, env.actor, env.company.Id, ledger.BankStatementImportPreviewInput{
		AccountID:        9910,
		OriginalFilename: "rules.csv",
		Data: []byte(strings.Join([]string{
			"Date,Description,Amount",
			`2026-06-10,"PRE-AUTHORIZED PAYMENT, L SOCIO DIGITAL FEE/FRA REF 8812",-2520.00`,
			`2026-06-11,"Pre-Authorized Payment, L SOCIO DIGITAL FEE/FRA    ,",-2500.00`,
			"2026-06-12,TIM HORTONS #1234,-9.99",
			"2026-06-13,CHQ 00123,-10.00",
		}, "\n") + "\n"),
	})
	if err != nil {
		t.Fatalf("stage csv: %v", err)
	}
	if _, err := svc.CreateBankRuleFromStatementLine(ctx, env.actor, env.company.Id, ledger.BankRuleFromLineInput{
		StatementLineID: staged.Lines[3].ID, ActionAccountID: 9911,
	}); err == nil || !isBankRuleField(err, "rule") {
		t.Fatalf("generic description should be rejected, got %v", err)
	}
	fromLine, err := svc.CreateBankRuleFromStatementLine(ctx, env.actor, env.company.Id, ledger.BankRuleFromLineInput{
		StatementLineID: staged.Lines[0].ID, ActionAccountID: 9911, ActionContactID: 9921,
	})
	if err != nil {
		t.Fatalf("create from line: %v", err)
	}
	if fromLine.MatchType != ledger.BankRuleMatchMerchantKey ||
		fromLine.MatchPattern != "pre authorized payment l socio digital fee fra" ||
		fromLine.Name != "L Socio Digital" || fromLine.ActionAccountID != 9911 || !fromLine.Active {
		t.Fatalf("from-line rule: %+v", fromLine)
	}
	reloaded, err := svc.GetBankStatementImport(ctx, env.actor, env.company.Id, staged.ID)
	if err != nil {
		t.Fatalf("reload import: %v", err)
	}
	if reloaded.Lines[0].SuggestionSource != ledger.StatementSuggestionSourceRule ||
		reloaded.Lines[0].SuggestedAccountID == nil || *reloaded.Lines[0].SuggestedAccountID != 9911 ||
		reloaded.Lines[0].SuggestedContactID == nil || *reloaded.Lines[0].SuggestedContactID != 9921 ||
		reloaded.Lines[0].MatchStatus != ledger.StatementLineMatchStatusUnmatched {
		t.Fatalf("source line suggestion: %+v", reloaded.Lines[0])
	}
	if reloaded.Lines[1].SuggestedAccountID == nil || *reloaded.Lines[1].SuggestedAccountID != 9911 ||
		reloaded.Lines[1].SuggestedContactID == nil || *reloaded.Lines[1].SuggestedContactID != 9921 ||
		reloaded.Lines[1].MatchStatus != ledger.StatementLineMatchStatusUnmatched {
		t.Fatalf("sibling should pick up the rule: %+v", reloaded.Lines[1])
	}
	if reloaded.Lines[2].SuggestedAccountID != nil || reloaded.Lines[3].SuggestedAccountID != nil {
		t.Fatalf("unrelated lines should stay blank: %+v / %+v", reloaded.Lines[2], reloaded.Lines[3])
	}
	updated, err := svc.CreateBankRuleFromStatementLine(ctx, env.actor, env.company.Id, ledger.BankRuleFromLineInput{
		StatementLineID: staged.Lines[1].ID, ActionAccountID: 9912,
	})
	if err != nil {
		t.Fatalf("update from line: %v", err)
	}
	if updated.ID != fromLine.ID || updated.ActionAccountID != 9912 {
		t.Fatalf("same payee should update the existing rule: first=%+v second=%+v", fromLine, updated)
	}
	rulesAfter, err := svc.ListBankRules(ctx, env.actor, env.company.Id)
	if err != nil {
		t.Fatalf("list after upsert: %v", err)
	}
	merchantCount := 0
	for _, rule := range rulesAfter {
		if rule.MatchType == ledger.BankRuleMatchMerchantKey && rule.MatchPattern == fromLine.MatchPattern {
			merchantCount++
		}
	}
	if merchantCount != 1 {
		t.Fatalf("merchant-key rules for the payee = %d, want 1", merchantCount)
	}
	if countCompanyCollectionRecords(t, env.app, ledger.CollectionJournalEntries, env.company.Id) != journalsBefore {
		t.Fatal("bank rule writes posted a journal entry")
	}
	if countCompanyCollectionRecords(t, env.app, ledger.CollectionJournalLines, env.company.Id) != linesBefore {
		t.Fatal("bank rule writes posted a journal line")
	}
}

func TestBankRuleSuggestionsPrecedeHistory(t *testing.T) {
	env := newAccountEnv(t)
	svc := ledger.NewService(env.app, env.access)
	ctx := context.Background()

	bank := insertBankRecTestAccount(t, env, env.company, 9930, "1000", "Operating", "asset", "bank", "debit", "CAD")
	expA := insertBankRecTestAccount(t, env, env.company, 9931, "6100", "Meals", "expense", "expense", "debit", "CAD")
	insertBankRecTestAccount(t, env, env.company, 9932, "6200", "Software", "expense", "expense", "debit", "CAD")
	gst := insertMatchTestTaxCode(t, env.app, env.company.Id, 9941, "GST", "both", true)
	insertMatchTestContact(t, env.app, env.company.Id, 9942, "Stream Co", true, expA, gst)

	seedCreatedHistoryLine(t, env.app, env.company.Id, bank, 9930, "2026-06-01", -1500, "NETFLIX", expA, nil)

	active := true
	if _, err := svc.SaveBankRule(ctx, env.actor, env.company.Id, ledger.BankRuleInput{
		Name: "Netflix", MatchType: ledger.BankRuleMatchContains, MatchPattern: "netflix",
		ActionAccountID: 9932, ActionContactID: 9942, Priority: 1, Active: &active,
	}); err != nil {
		t.Fatalf("save netflix rule: %v", err)
	}
	if _, err := svc.SaveBankRule(ctx, env.actor, env.company.Id, ledger.BankRuleInput{
		Name: "Coffee", MatchType: ledger.BankRuleMatchContains, MatchPattern: "coffee",
		ActionAccountID: 9932, Priority: 0, Active: &active,
	}); err != nil {
		t.Fatalf("save coffee rule: %v", err)
	}

	staged, err := svc.PreviewBankStatementImport(ctx, env.actor, env.company.Id, ledger.BankStatementImportPreviewInput{
		AccountID:        9930,
		OriginalFilename: "suggest.csv",
		Data: []byte(strings.Join([]string{
			"Date,Description,Amount",
			"2026-06-20,NETFLIX,-15.00",
			"2026-06-20,NETFLIX REFUND,15.00",
			"2026-06-20,AWS,-10.00",
			"2026-06-21,COFFEE SHOP,-8.00",
		}, "\n") + "\n"),
	})
	if err != nil {
		t.Fatalf("stage suggestions: %v", err)
	}
	coffee, err := env.app.FindRecordById(ledger.CollectionBankStatementLines, staged.Lines[3].RecordID)
	if err != nil {
		t.Fatalf("load coffee line: %v", err)
	}
	coffee.Set("suggestion_source", ledger.StatementSuggestionSourceUser)
	if err := env.app.Save(coffee); err != nil {
		t.Fatalf("mark staff choice: %v", err)
	}

	journalsBefore := countCompanyCollectionRecords(t, env.app, ledger.CollectionJournalEntries, env.company.Id)
	res, err := svc.MatchBankStatementImport(ctx, env.actor, env.company.Id, ledger.BankStatementMatchInput{ImportID: staged.ID})
	if err != nil {
		t.Fatalf("match: %v", err)
	}
	if l := res.Lines[0].Line; l.SuggestedAccountID == nil || *l.SuggestedAccountID != 9932 ||
		l.SuggestedContactID == nil || *l.SuggestedContactID != 9942 ||
		l.SuggestedTaxCodeID == nil || *l.SuggestedTaxCodeID != 9941 ||
		l.SuggestionSource != ledger.StatementSuggestionSourceRule ||
		!strings.Contains(l.MatchReason, `rule "Netflix"`) {
		t.Fatalf("rule should beat history and fill outflow tax: %+v", l)
	}
	if l := res.Lines[1].Line; l.SuggestedAccountID == nil || *l.SuggestedAccountID != 9932 ||
		l.SuggestedTaxCodeID != nil || l.SuggestionSource != ledger.StatementSuggestionSourceRule {
		t.Fatalf("inflow should not receive a purchase tax code: %+v", l)
	}
	if l := res.Lines[2].Line; l.SuggestedAccountID != nil {
		t.Fatalf("unruled line should stay blank: %+v", l)
	}
	if l := res.Lines[3].Line; l.SuggestedAccountID != nil || l.SuggestionSource != ledger.StatementSuggestionSourceUser {
		t.Fatalf("staff choice should be preserved: %+v", l)
	}

	second, err := svc.MatchBankStatementImport(ctx, env.actor, env.company.Id, ledger.BankStatementMatchInput{ImportID: staged.ID})
	if err != nil {
		t.Fatalf("second match: %v", err)
	}
	if second.Lines[0].Line.MatchReason != res.Lines[0].Line.MatchReason ||
		strings.Count(second.Lines[0].Line.MatchReason, "Categorized by rule") != 1 {
		t.Fatalf("second match changed the rule reason: %q", second.Lines[0].Line.MatchReason)
	}
	if countCompanyCollectionRecords(t, env.app, ledger.CollectionJournalEntries, env.company.Id) != journalsBefore {
		t.Fatal("matching with rules posted a journal entry")
	}

	eurOFX := strings.ReplaceAll(oneTxnOFXFixture("FIT-EUR-RULE", "USD DEPOSIT", "10.00", "20260301", "10.00"), "<CURDEF>CAD", "<CURDEF>EUR")
	if _, err := svc.SaveBankRule(ctx, env.actor, env.company.Id, ledger.BankRuleInput{
		Name: "Deposit", MatchType: ledger.BankRuleMatchContains, MatchPattern: "usd",
		ActionAccountID: 9932, Active: &active,
	}); err != nil {
		t.Fatalf("save currency rule: %v", err)
	}
	stagedEUR, err := svc.PreviewBankStatementImport(ctx, env.actor, env.company.Id, ledger.BankStatementImportPreviewInput{
		AccountID: 9930, OriginalFilename: "eur.ofx", Data: []byte(eurOFX),
	})
	if err != nil {
		t.Fatalf("stage eur ofx: %v", err)
	}
	eurMatch, err := svc.PreviewBankStatementImportMatches(ctx, env.actor, env.company.Id, ledger.BankStatementMatchInput{ImportID: stagedEUR.ID})
	if err != nil {
		t.Fatalf("preview eur: %v", err)
	}
	if !eurMatch.CurrencyMismatch || eurMatch.Lines[0].Line.SuggestedAccountID != nil {
		t.Fatalf("currency mismatch should suppress rule suggestions: %+v", eurMatch.Lines[0].Line)
	}
}

func isBankRuleField(err error, field string) bool {
	var fe *ledger.V1FieldErrors
	if !errors.As(err, &fe) || fe == nil {
		return false
	}
	_, ok := fe.Fields[field]
	return ok
}
