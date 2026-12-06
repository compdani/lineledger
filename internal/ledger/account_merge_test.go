package ledger_test

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"

	"github.com/compdani/lineledger/internal/ledger"
)

func TestMergeAccountsMovesReferencesAndRecomputesBalance(t *testing.T) {
	env := newAccountEnv(t)
	svc := ledger.NewService(env.app, env.access)
	ctx := context.Background()

	loser := env.insertAccount(t, env.company, 1, "1200", "Old Receivable", "asset", "accounts_receivable", "debit", false)
	survivor := env.insertAccount(t, env.company, 2, "1100", "Accounts Receivable", "asset", "accounts_receivable", "debit", false)
	otherSurvivor := env.insertAccount(t, env.company, 3, "1300", "Other Current Asset", "asset", "current_asset", "debit", false)
	child := env.insertAccount(t, env.company, 4, "1210", "Sub Account", "asset", "accounts_receivable", "debit", false)
	child.Set("parent", loser.Id)
	env.save(child, "child parent")

	// Two posted lines on the loser and one on the survivor. The survivor's
	// cached balance must become the sum; the loser is zeroed.
	addPostedLine := func(account *core.Record, debit int64, publicID int64) {
		t.Helper()
		entry := core.NewRecord(env.collection(ledger.CollectionJournalEntries))
		entry.Set("public_id", publicID)
		entry.Set("company", env.company.Id)
		entry.Set("entry_no", "JE-MERGE-"+string(rune('A'+publicID%26)))
		entry.Set("entry_date", "2026-06-01")
		entry.Set("is_posted", true)
		entry.Set("revision", 1)
		env.save(entry, "journal")
		line := core.NewRecord(env.collection(ledger.CollectionJournalLines))
		line.Set("public_id", publicID)
		line.Set("journal_entry", entry.Id)
		line.Set("account", account.Id)
		line.Set("company", env.company.Id)
		line.Set("debit_cents", debit)
		line.Set("credit_cents", 0)
		line.Set("line_order", 0)
		line.Set("is_posted", true)
		line.Set("entry_date", "2026-06-01")
		env.save(line, "journal line")
	}
	addPostedLine(loser, 500, 1)
	addPostedLine(loser, 250, 2)
	addPostedLine(survivor, 200, 3)

	contact := core.NewRecord(env.collection("contacts"))
	contact.Set("public_id", int64(1))
	contact.Set("company", env.company.Id)
	contact.Set("display_name", "Merge Customer")
	contact.Set("is_customer", true)
	contact.Set("is_active", true)
	contact.Set("default_income_account", otherSurvivor.Id)
	env.save(contact, "contact")

	invoice := core.NewRecord(env.collection("invoices"))
	invoice.Set("public_id", int64(1))
	invoice.Set("company", env.company.Id)
	invoice.Set("contact", contact.Id)
	invoice.Set("invoice_no", "INV-MERGE-1")
	invoice.Set("invoice_date", "2026-06-01")
	invoice.Set("due_date", "2026-06-01")
	invoice.Set("status", "draft")
	env.save(invoice, "invoice")
	line := core.NewRecord(env.collection("invoice_lines"))
	line.Set("public_id", int64(1))
	line.Set("company", env.company.Id)
	line.Set("invoice", invoice.Id)
	line.Set("account", loser.Id)
	line.Set("description", "Merge line")
	line.Set("quantity", "1")
	line.Set("unit_price_cents", int64(100))
	line.Set("line_subtotal_cents", int64(100))
	line.Set("line_total_cents", int64(100))
	line.Set("line_order", 0)
	env.save(line, "invoice line")

	result, err := svc.MergeAccounts(ctx, env.actor, env.company.Id, 1, 2)
	if err != nil {
		t.Fatalf("merge: %v", err)
	}
	if result.LoserID != 1 || result.Survivor.ID != 2 || result.Survivor.BalanceCents != 950 {
		t.Fatalf("merge result = %+v", result)
	}
	if result.Moved["journal_lines.account"] != 2 {
		t.Fatalf("moved journal lines = %d, want 2: %+v", result.Moved["journal_lines.account"], result.Moved)
	}
	if result.Moved["invoice_lines.account"] != 1 {
		t.Fatalf("moved invoice lines = %d, want 1", result.Moved["invoice_lines.account"])
	}
	if result.Moved["accounts.parent"] != 1 {
		t.Fatalf("moved children = %d, want 1", result.Moved["accounts.parent"])
	}
	retired := env.accountByPublicID(t, env.company.Id, 1)
	if retired.GetBool("is_active") || retired.GetInt64("balance_cents") != 0 || retired.GetString("deleted_at") == "" {
		t.Fatalf("loser was not retired: %+v", retired)
	}
	child = env.accountByPublicID(t, env.company.Id, 4)
	if child.GetString("parent") != survivor.Id {
		t.Fatal("child account did not follow the survivor")
	}
	var repointed int
	if err := env.app.DB().NewQuery("SELECT COUNT(*) FROM invoice_lines WHERE account = {:id}").
		Bind(dbx.Params{"id": survivor.Id}).Row(&repointed); err != nil {
		t.Fatal(err)
	}
	if repointed != 1 {
		t.Fatalf("invoice line references on survivor = %d, want 1", repointed)
	}
	if got := env.auditCount(t, "account.merged"); got != 2 {
		t.Fatalf("account.merged audit rows = %d, want 2", got)
	}
	env.assertAudit(t, "account.merged", 2, `"absorbed":{"code":"1200","id":1,"name":"Old Receivable"}`)
}

func TestMergeAccountsRefusesInvalidTargets(t *testing.T) {
	env := newAccountEnv(t)
	svc := ledger.NewService(env.app, env.access)
	ctx := context.Background()

	bank := env.insertAccount(t, env.company, 1, "1000", "Bank", "asset", "bank", "debit", false)
	bankTwo := env.insertAccount(t, env.company, 2, "1010", "Bank Two", "asset", "bank", "debit", false)
	env.insertAccount(t, env.company, 3, "1100", "A/R", "asset", "accounts_receivable", "debit", true)
	env.insertAccount(t, env.company, 4, "4000", "Sales", "income", "income", "credit", false)
	foreign := env.insertAccount(t, env.company, 7, "1040", "Euro Bank", "asset", "bank", "debit", false)
	foreign.Set("currency_code", "EUR")
	env.save(foreign, "euro bank")
	systemBank := env.insertAccount(t, env.company, 8, "1050", "System Bank", "asset", "bank", "debit", true)
	inactive := env.insertAccount(t, env.company, 5, "1020", "Inactive Bank", "asset", "bank", "debit", false)
	inactive.Set("is_active", false)
	env.save(inactive, "inactive bank")
	parent := env.insertAccount(t, env.company, 6, "1030", "Parent Bank", "asset", "bank", "debit", false)
	bankTwo.Set("parent", bank.Id)
	env.save(bankTwo, "bank child")

	if _, err := svc.MergeAccounts(ctx, env.actor, env.company.Id, 1, 1); !errors.Is(err, ledger.ErrInvalidAccount) {
		t.Fatalf("self merge err = %v", err)
	}
	if _, err := svc.MergeAccounts(ctx, env.actor, env.company.Id, 3, 1); !errors.Is(err, ledger.ErrInvalidAccount) {
		t.Fatalf("system loser err = %v", err)
	}
	if _, err := svc.MergeAccounts(ctx, env.actor, env.company.Id, 1, 4); !errors.Is(err, ledger.ErrInvalidAccount) {
		t.Fatalf("different type err = %v", err)
	}
	if _, err := svc.MergeAccounts(ctx, env.actor, env.company.Id, 8, 1); !errors.Is(err, ledger.ErrInvalidAccount) {
		t.Fatalf("system loser err = %v", err)
	}
	if _, err := svc.MergeAccounts(ctx, env.actor, env.company.Id, 1, 7); !errors.Is(err, ledger.ErrInvalidAccount) {
		t.Fatalf("different currency err = %v", err)
	}
	if _, err := svc.MergeAccounts(ctx, env.actor, env.company.Id, 1, 5); !errors.Is(err, ledger.ErrAccountConflict) {
		t.Fatalf("inactive survivor err = %v", err)
	}
	if _, err := svc.MergeAccounts(ctx, env.actor, env.company.Id, 1, 2); !errors.Is(err, ledger.ErrInvalidAccount) {
		t.Fatalf("merge into own child err = %v", err)
	}
	if _, err := svc.MergeAccounts(ctx, env.otherActor, env.other.Id, 1, 2); !errors.Is(err, ledger.ErrAccountNotFound) {
		t.Fatalf("cross-company merge err = %v", err)
	}
	_ = parent
	_ = systemBank
}

func TestMergeAccountsRefusesSharedBudgetAndReconciledBank(t *testing.T) {
	env := newAccountEnv(t)
	svc := ledger.NewService(env.app, env.access)
	ctx := context.Background()

	loser := env.insertAccount(t, env.company, 1, "1000", "Bank", "asset", "bank", "debit", false)
	survivor := env.insertAccount(t, env.company, 2, "1010", "Bank Two", "asset", "bank", "debit", false)

	budget := core.NewRecord(env.collection("budgets"))
	budget.Set("public_id", int64(1))
	budget.Set("company", env.company.Id)
	budget.Set("name", "2026 Budget")
	budget.Set("fiscal_year", int64(2026))
	env.save(budget, "budget")
	for index, account := range []*core.Record{loser, survivor} {
		line := core.NewRecord(env.collection("budget_lines"))
		line.Set("budget", budget.Id)
		line.Set("account", account.Id)
		line.Set("line_order", int64(index))
		env.save(line, "budget line")
	}
	if _, err := svc.MergeAccounts(ctx, env.actor, env.company.Id, 1, 2); !errors.Is(err, ledger.ErrAccountConflict) {
		t.Fatalf("shared budget err = %v", err)
	}

	// Remove the budget conflict, then add reconciliation history.
	if _, err := env.app.DB().NewQuery("DELETE FROM budget_lines").Execute(); err != nil {
		t.Fatal(err)
	}
	reconciliation := core.NewRecord(env.collection("bank_reconciliations"))
	reconciliation.Set("public_id", int64(1))
	reconciliation.Set("company", env.company.Id)
	reconciliation.Set("account", loser.Id)
	reconciliation.Set("statement_date", "2026-06-30")
	reconciliation.Set("status", "completed")
	env.save(reconciliation, "reconciliation")
	if _, err := svc.MergeAccounts(ctx, env.actor, env.company.Id, 1, 2); !errors.Is(err, ledger.ErrAccountConflict) {
		t.Fatalf("reconciled bank err = %v", err)
	}
}

func TestMergeAccountsMergesIntoSystemAndFoldsOpeningRows(t *testing.T) {
	env := newAccountEnv(t)
	svc := ledger.NewService(env.app, env.access)
	ctx := context.Background()

	loser := env.insertAccount(t, env.company, 1, "1200", "Legacy A/R", "asset", "accounts_receivable", "debit", false)
	survivor := env.insertAccount(t, env.company, 2, "1100", "A/R", "asset", "accounts_receivable", "debit", true)

	state := core.NewRecord(env.collection("opening_balance_states"))
	state.Set("company", env.company.Id)
	state.Set("as_of_date", "2025-12-31")
	state.Set("status", "active")
	env.save(state, "opening state")
	for index, pair := range []struct {
		account *core.Record
		debit   int64
		credit  int64
	}{
		{loser, 300, 0},
		{survivor, 0, 100},
	} {
		row := core.NewRecord(env.collection("opening_balance_rows"))
		row.Set("company", env.company.Id)
		row.Set("opening_balance_state", state.Id)
		row.Set("account", pair.account.Id)
		row.Set("debit_cents", pair.debit)
		row.Set("credit_cents", pair.credit)
		env.save(row, "opening row")
		_ = index
	}
	if _, err := svc.MergeAccounts(ctx, env.actor, env.company.Id, 1, 2); err != nil {
		t.Fatalf("merge into system: %v", err)
	}
	rows, err := env.app.FindRecordsByFilter("opening_balance_rows",
		"company = {:company} && opening_balance_state = {:state}", "", 0, 0,
		dbx.Params{"company": env.company.Id, "state": state.Id})
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].GetInt64("debit_cents") != 200 || rows[0].GetInt64("credit_cents") != 0 {
		t.Fatalf("folded opening rows = %d %+v", len(rows), rows)
	}
	if rows[0].GetString("account") != survivor.Id {
		t.Fatal("opening row did not move to the survivor")
	}
}

func TestMergeAccountsKeepsClosedPeriodOpen(t *testing.T) {
	env := newAccountEnv(t)
	svc := ledger.NewService(env.app, env.access)
	ctx := context.Background()

	env.company.Set("lock_date", "2026-06-30")
	env.save(env.company, "locked company")
	env.insertAccount(t, env.company, 1, "1200", "Legacy", "asset", "accounts_receivable", "debit", false)
	env.insertAccount(t, env.company, 2, "1100", "A/R", "asset", "accounts_receivable", "debit", false)
	if _, err := svc.MergeAccounts(ctx, env.actor, env.company.Id, 1, 2); err != nil {
		t.Fatalf("merge in locked period: %v", err)
	}
}

// Every account reference must follow a merge: the relations of the live
// schema and the JSON columns that hold account numbers.
func TestMergeAccountsFollowsEveryReference(t *testing.T) {
	env := newAccountEnv(t)
	source, err := os.ReadFile("account_merge.go")
	if err != nil {
		t.Fatal(err)
	}
	accounts := env.collection(ledger.CollectionAccounts)
	collections, err := env.app.FindAllCollections()
	if err != nil {
		t.Fatal(err)
	}
	for _, collection := range collections {
		for _, field := range collection.Fields {
			relation, ok := field.(*core.RelationField)
			if !ok || relation.CollectionId != accounts.Id || collection.Name == "accounts" || collection.Name == "opening_balance_rows" {
				continue
			}
			if !strings.Contains(string(source), `{"`+collection.Name+`", "`+relation.Name+`"}`) {
				t.Errorf("%s.%s does not follow an account merge", collection.Name, relation.Name)
			}
		}
	}

	env.insertAccount(t, env.company, 1, "5000", "Old", "expense", "expense", "debit", false)
	env.insertAccount(t, env.company, 2, "5100", "New", "expense", "expense", "debit", false)
	set := func(table, column, value string) {
		t.Helper()
		if _, err := env.app.DB().NewQuery("INSERT INTO " + table + " (id, company, " + column + ") VALUES ({:id}, {:company}, {:value})").
			Bind(dbx.Params{"id": "merge" + table[:6] + "00", "company": env.company.Id, "value": value}).Execute(); err != nil {
			t.Fatalf("%s: %v", table, err)
		}
	}
	set("recurring_documents", "template", `{"contact_id":1,"lines":[{"account_id":1},{"account_id":11}]}`)
	set("report_sections", "settings", `[{"name":"A","accounts":[2,1,3]}]`)
	set("tax_returns", "return_adjustments", `[{"account_id":1,"amount_cents":1}]`)
	set("employee_recurring_items", "data", `{"expense_account_id":1,"amount_cents":1,"liability_account_id":4}`)
	if _, err := env.app.DB().NewQuery("UPDATE companies SET settings = {:v} WHERE id = {:id}").Bind(dbx.Params{
		"id": env.company.Id, "v": `{"invoice_settings":{"default_sales_account_id":1},"x":1}`}).Execute(); err != nil {
		t.Fatal(err)
	}
	if _, err := env.app.DB().NewQuery("INSERT INTO report_groups (id, settings) VALUES ('mergegroup00001', {:v})").Bind(dbx.Params{
		"v": `{"lines":[{"accounts":[{"company":"` + env.company.Id + `","account":1},{"company":"othercompany000","account":1}]}]}`}).Execute(); err != nil {
		t.Fatal(err)
	}
	if _, err := ledger.NewService(env.app, env.access).MergeAccounts(context.Background(), env.actor, env.company.Id, 1, 2); err != nil {
		t.Fatal(err)
	}
	for query, want := range map[string]string{
		"SELECT template FROM recurring_documents":            `{"contact_id":1,"lines":[{"account_id":2},{"account_id":11}]}`,
		"SELECT settings FROM report_sections":                `[{"accounts":[2,3],"name":"A"}]`,
		"SELECT return_adjustments FROM tax_returns":          `[{"account_id":2,"amount_cents":1}]`,
		"SELECT data FROM employee_recurring_items":           `{"amount_cents":1,"expense_account_id":2,"liability_account_id":4}`,
		"SELECT settings FROM companies WHERE settings != ''": `{"invoice_settings":{"default_sales_account_id":2},"x":1}`,
		"SELECT settings FROM report_groups":                  `{"lines":[{"accounts":[{"account":2,"company":"` + env.company.Id + `"},{"account":1,"company":"othercompany000"}]}]}`,
	} {
		var got string
		if err := env.app.DB().NewQuery(query).Row(&got); err != nil || got != want {
			t.Errorf("%s = %s, want %s (%v)", query, got, want, err)
		}
	}
}

func TestMergeAccountsPrunesIncompatibleCashFlowMembership(t *testing.T) {
	env := newAccountEnv(t)
	service := ledger.NewService(env.app, env.access)
	loser := env.insertAccount(t, env.company, 1, "1500", "Old property", "asset", "fixed_asset", "debit", false)
	env.insertAccount(t, env.company, 2, "1501", "Property", "asset", "fixed_asset", "debit", false)
	loser.Set("cash_flow_activity", "operating")
	env.save(loser, "cash-flow override")
	if _, err := env.app.DB().NewQuery(`INSERT INTO report_sections(id, company, statement, settings)
		VALUES ('testsections001', {:company}, 'cash-flow',
			'[{"name":"Operations","group_key":"operating","accounts":[1]},{"name":"Investments","group_key":"investing","accounts":[2]}]')`).
		Bind(dbx.Params{"company": env.company.Id}).Execute(); err != nil {
		t.Fatal(err)
	}
	if _, err := service.MergeAccounts(t.Context(), env.actor, env.company.Id, 1, 2); err != nil {
		t.Fatal(err)
	}
	var settings string
	if err := env.app.DB().NewQuery("SELECT settings FROM report_sections WHERE id = 'testsections001'").Row(&settings); err != nil {
		t.Fatal(err)
	}
	if settings != `[{"accounts":[],"group_key":"operating","name":"Operations"},{"accounts":[2],"group_key":"investing","name":"Investments"}]` {
		t.Fatalf("merged section membership = %s", settings)
	}
}
