package ledger_test

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/compdani/lineledger/internal/ledger"
)

func TestMonthlyDepreciationDraftsMatchReferenceSchedule(t *testing.T) {
	env := newAccountEnv(t)
	svc := ledger.NewService(env.app, env.access)
	ctx := context.Background()
	env.company.Set("timezone", "America/Toronto")
	env.company.Set("lock_date", "2026-01-31")
	if err := env.app.Save(env.company); err != nil {
		t.Fatal(err)
	}
	env.insertAccount(t, env.company, 9702, "1500", "Equipment", "asset", "fixed_asset", "debit", false)
	env.insertAccount(t, env.company, 9703, "1510", "Accumulated Depreciation", "asset", "fixed_asset", "credit", false)
	env.insertAccount(t, env.company, 9711, "6900", "Depreciation Expense", "expense", "other_expense", "debit", false)
	for _, fixture := range []struct {
		name string
		auto bool
	}{
		{"Equipment 1", true}, {"Equipment 2", true}, {"Excluded", false},
	} {
		if _, err := svc.SaveAsset(ctx, env.actor, env.company.Id, ledger.AssetInput{
			Name: fixture.name, AssetAccountID: 9702, AccumDepreciationAccountID: 9703,
			DepreciationExpenseAcctID: 9711, AcquiredDate: "2026-01-06", InServiceDate: "2026-01-07",
			CostCents: 1101, SalvageValueCents: 100, UsefulLifeMonths: 3, AutoDepreciate: fixture.auto,
		}); err != nil {
			t.Fatal(err)
		}
	}
	run := func(at time.Time) {
		t.Helper()
		if err := svc.GenerateDepreciationDrafts(ctx, env.actor, env.company.Id, at); err != nil {
			t.Fatal(err)
		}
	}
	params := dbx.Params{"company": env.company.Id}
	// 02:30 UTC is still March 31 in Toronto, so March is unfinished.
	run(time.Date(2026, 4, 1, 2, 30, 0, 0, time.UTC))
	stamps := func() []string {
		t.Helper()
		var dates []string
		err := env.app.DB().NewQuery(`
			SELECT entry_date FROM journal_entries WHERE company = {:company} AND NOT is_posted
			ORDER BY entry_date
		`).Bind(params).Column(&dates)
		if err != nil {
			t.Fatal(err)
		}
		return dates
	}
	if got := stamps(); !slices.Equal(got, []string{"2026-02-28"}) {
		t.Fatalf("first drafts = %v", got)
	}
	next := time.Date(2026, 4, 2, 2, 30, 0, 0, time.UTC)
	run(next)
	run(next)
	if got := stamps(); !slices.Equal(got, []string{"2026-02-28", "2026-03-31"}) {
		t.Fatalf("repeated drafts = %v", got)
	}
	var amounts []int
	err := env.app.DB().NewQuery(`
		SELECT amount_cents FROM asset_depreciation_entries
		WHERE company = {:company} ORDER BY period, asset
	`).Bind(params).Column(&amounts)
	if err != nil || !slices.Equal(amounts, []int{333, 333, 335, 335}) {
		t.Fatalf("draft coverage cents = %v, err = %v", amounts, err)
	}
	asset, err := env.app.FindFirstRecordByFilter("assets", "company = {:company} && name = 'Equipment 1'", params)
	if err != nil {
		t.Fatal(err)
	}
	_, err = svc.PostAssetDepreciation(ctx, env.actor, env.company.Id, int64(asset.GetFloat("public_id")), "2026-03")
	if !errors.Is(err, ledger.ErrDocumentConflict) {
		t.Fatalf("manual duplicate = %v", err)
	}
}
