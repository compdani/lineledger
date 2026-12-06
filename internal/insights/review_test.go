package insights

import (
	"context"
	"fmt"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/ledger"
)

// A voided entry and its reversal cancel out. Leaving out only the voided entry
// would show the reversal as negative revenue and negative cash.
func TestFiguresCancelVoidedEntries(t *testing.T) {
	app := testApp(t)
	company := testCompany(t, app, "void-co", nil)
	save := func(table string, values map[string]any) *core.Record {
		t.Helper()
		collection, err := app.FindCollectionByNameOrId(table)
		if err != nil {
			t.Fatal(err)
		}
		record := core.NewRecord(collection)
		record.Load(values)
		if table == "users" {
			record.SetPassword("Example!123456")
		}
		if err := app.Save(record); err != nil {
			t.Fatalf("%s: %v", table, err)
		}
		return record
	}
	company.Set("setup_completed_at", time.Now().UTC())
	if err := app.Save(company); err != nil {
		t.Fatal(err)
	}
	user := save("users", map[string]any{"name": "O", "email": "o@example.test", "verified": true, "active": true})
	save("company_members", map[string]any{"company": company.Id, "user": user.Id, "role": "owner", "active": true})
	policy := access.New()
	for _, doc := range policy.Options().RequiredLegalDocs {
		save("legal_acceptances", map[string]any{"user": user.Id, "document_key": doc.Key, "version": doc.Version, "accepted_at": time.Now().UTC()})
	}
	account := func(id int64, code, kind, subtype, normal string) {
		save("accounts", map[string]any{"public_id": id, "company": company.Id, "code": code, "name": code, "type": kind, "subtype": subtype, "normal_balance": normal, "is_active": true})
	}
	account(1, "1000", "asset", "bank", "debit")
	account(2, "4000", "income", "income", "credit")
	actor, err := policy.ResolvePrincipal(app, user)
	if err != nil {
		t.Fatal(err)
	}
	service := ledger.NewService(app, policy)
	today := time.Now().UTC()
	post := func(cents ledger.Cents) ledger.Result {
		t.Helper()
		result, err := service.Execute(context.Background(), actor, company.Id, ledger.Command{
			Action: ledger.ActionCreateDraft, IdempotencyKey: fmt.Sprint("draft-", cents), Date: today.Format(time.DateOnly), Lines: []ledger.LineInput{
				{AccountID: 1, DebitCents: cents}, {AccountID: 2, CreditCents: cents},
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		result, err = service.Execute(context.Background(), actor, company.Id, ledger.Command{
			Action: ledger.ActionPost, EntryID: result.EntryID, Revision: result.Revision, IdempotencyKey: fmt.Sprint("post-", cents),
		})
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	post(7000)
	gone := post(5000)
	check := func(want int64) {
		t.Helper()
		health, err := financialHealth(app, company, today)
		if err != nil {
			t.Fatal(err)
		}
		for _, key := range []string{"revenue_cents", "net_income_cents", "cash_cents", "current_assets_cents"} {
			if health.Period[key].Cents != want {
				t.Fatalf("%s = %d, want %d", key, health.Period[key].Cents, want)
			}
		}
	}
	check(12000)
	if _, err := service.Execute(context.Background(), actor, company.Id, ledger.Command{
		Action: ledger.ActionVoid, EntryID: gone.EntryID, Revision: gone.Revision, IdempotencyKey: "void",
	}); err != nil {
		t.Fatal(err)
	}
	check(7000)
}

// Another company setting saved after the page was read is kept.
func TestNarrationSwitchKeepsOtherSettings(t *testing.T) {
	app := testApp(t)
	read := testCompany(t, app, "switch-co", map[string]any{"accounting_basis": "accrual"})
	live, err := app.FindRecordById("companies", read.Id)
	if err != nil {
		t.Fatal(err)
	}
	live.Set("settings", map[string]any{"accounting_basis": "cash"})
	live.Set("phone", "555")
	if err := app.Save(live); err != nil {
		t.Fatal(err)
	}
	if err := setInsightNarration(app, read, true); err != nil {
		t.Fatal(err)
	}
	saved, err := app.FindRecordById("companies", read.Id)
	if err != nil {
		t.Fatal(err)
	}
	var settings map[string]any
	if err := saved.UnmarshalJSONField("settings", &settings); err != nil || settings["accounting_basis"] != "cash" ||
		saved.GetString("phone") != "555" || !companyNarrationEnabled(saved) {
		t.Fatalf("settings = %v, %v", settings, err)
	}
}

// Changing the preference must not put back an account disabled meanwhile.
func TestDashboardPreferenceKeepsTheAccountState(t *testing.T) {
	app := testApp(t)
	users, err := app.FindCollectionByNameOrId("users")
	if err != nil {
		t.Fatal(err)
	}
	read := core.NewRecord(users)
	read.Load(map[string]any{"name": "U", "email": "u@example.test", "verified": true, "active": true})
	read.SetPassword("Example!123456")
	if err := app.Save(read); err != nil {
		t.Fatal(err)
	}
	live, err := app.FindRecordById("users", read.Id)
	if err != nil {
		t.Fatal(err)
	}
	live.Set("active", false)
	live.RefreshTokenKey()
	if err := app.Save(live); err != nil {
		t.Fatal(err)
	}
	if err := SetShowOnDashboard(app, read, false); err != nil {
		t.Fatal(err)
	}
	saved, err := app.FindRecordById("users", read.Id)
	if err != nil || saved.GetBool("active") || saved.TokenKey() != live.TokenKey() || ShowOnDashboard(saved) {
		t.Fatalf("user = %v, %v", saved, err)
	}
}
