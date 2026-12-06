package ledger_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/compdani/lineledger/internal/ledger"
)

func seedSaleStock(t *testing.T, svc *ledger.Service, env *accountEnv, itemID, offsetID int64) {
	t.Helper()
	ctx := context.Background()
	draft, err := svc.CreateStockAdjustment(ctx, env.actor, env.company.Id, ledger.StockAdjustmentInput{
		AdjustmentDate: "2026-11-01",
		Reason:         "recount",
		Lines: []ledger.StockAdjustmentLineInput{
			{ItemID: itemID, QtyChange: "5", UnitCostCents: inventoryCents(100)},
			{ItemID: itemID, QtyChange: "5", UnitCostCents: inventoryCents(300)},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.PostStockAdjustment(ctx, env.actor, env.company.Id, draft.ID, offsetID); err != nil {
		t.Fatal(err)
	}
}

func assertSaleInventory(t *testing.T, svc *ledger.Service, env *accountEnv, qty string, value int64, day string) {
	t.Helper()
	report, err := svc.InventoryValuation(context.Background(), env.actor, env.company.Id, day)
	if err != nil || len(report.Items) != 1 || report.Items[0].QtyOnHand != qty || report.TotalValuationCents != value || report.DifferenceCents != 0 {
		t.Fatalf("inventory %s: %+v, err=%v, want %s units at %d cents and zero difference", day, report, err, qty, value)
	}
}

// Mirrors Laravel tests/Feature/Inventory/InvoicePostsCogsTest.php (post,
// shortage, repost, void) and FifoCostingTest.php (oldest layers first) /
// WeightedAverageCostingTest.php (issue at average).
func TestInvoiceTrackedStockLifecycle(t *testing.T) {
	for _, tc := range []struct {
		method        string
		first, second int64
	}{
		{"fifo", 800, 300},
		{"weighted_average", 1200, 600},
	} {
		t.Run(tc.method, func(t *testing.T) {
			env := newAccountEnv(t)
			ctx := context.Background()
			svc := ledger.NewService(env.app, env.access)
			env.company.Set("inventory_costing_method", tc.method)
			if err := env.app.Save(env.company); err != nil {
				t.Fatal(err)
			}
			inventory := env.insertAccount(t, env.company, 9501400, "1400", "Inventory", "asset", "inventory", "debit", true)
			cogs := env.insertAccount(t, env.company, 9505000, "5000", "COGS", "expense", "cost_of_goods_sold", "debit", true)
			income := env.insertAccount(t, env.company, 9504000, "4000", "Sales", "income", "income", "credit", false)
			env.insertAccount(t, env.company, 9501200, "1200", "Accounts Receivable", "asset", "accounts_receivable", "debit", true)
			item := mustInventoryItem(t, svc, env, inventory)
			seedSaleStock(t, svc, env, item.ID, publicID(t, cogs))
			contact := insertTaxContact(t, env, env.company, 9500001, "Buyer", true, false)
			input := ledger.InvoiceInput{ContactID: contact.GetInt64("public_id"), InvoiceDate: "2026-11-02",
				Lines: []ledger.DocumentLineInput{{ItemID: item.ID, AccountID: publicID(t, income), Quantity: "11", UnitPriceCents: 900}}}
			draft, err := svc.SaveInvoice(ctx, env.actor, env.company.Id, input)
			if err != nil {
				t.Fatal(err)
			}
			before := countCompanyRows(t, env.app, ledger.CollectionJournalEntries, env.company.Id)
			if _, err := svc.PostInvoice(ctx, env.actor, env.company.Id, draft.ID); !errors.Is(err, ledger.ErrInsufficientStock) {
				t.Fatalf("shortage error = %v", err)
			}
			if got := countCompanyRows(t, env.app, ledger.CollectionJournalEntries, env.company.Id); got != before {
				t.Fatalf("shortage left %d new journal entries", got-before)
			}
			assertSaleInventory(t, svc, env, "10", 2000, "2026-11-02")

			input.ID, input.Lines[0].Quantity = draft.ID, "6"
			if _, err := svc.SaveInvoice(ctx, env.actor, env.company.Id, input); err != nil {
				t.Fatal(err)
			}
			posted, err := svc.PostInvoice(ctx, env.actor, env.company.Id, draft.ID)
			if err != nil {
				t.Fatal(err)
			}
			journal := journalByPublicID(t, env, posted.JournalEntryID)
			lines := journalLines(t, env, journal.Id)
			assertJournalLeg(t, lines, cogs.Id, tc.first, 0)
			assertJournalLeg(t, lines, inventory.Id, 0, tc.first)
			assertSaleInventory(t, svc, env, "4", 2000-tc.first, "2026-11-02")
			layers := stockLayers(t, env.app, env.company.Id, itemRecordID(t, env.app, env.company.Id, item.ID))
			if len(layers) != 2 || layers[0].GetString("qty_remaining") != "0" || layers[1].GetString("qty_remaining") != "4" {
				t.Fatalf("same-day layer consumption = %+v", layers)
			}

			input.Lines[0].Quantity = "11"
			if _, err := svc.SaveInvoice(ctx, env.actor, env.company.Id, input); !errors.Is(err, ledger.ErrInsufficientStock) {
				t.Fatalf("repost shortage error = %v", err)
			}
			assertSaleInventory(t, svc, env, "4", 2000-tc.first, "2026-11-02")

			input.Lines[0].Quantity = "3"
			for range 2 {
				reposted, err := svc.SaveInvoice(ctx, env.actor, env.company.Id, input)
				if err != nil || reposted.JournalEntryID != posted.JournalEntryID {
					t.Fatalf("repost = %+v, err=%v", reposted, err)
				}
				assertJournalLeg(t, journalLines(t, env, journal.Id), cogs.Id, tc.second, 0)
				assertSaleInventory(t, svc, env, "7", 2000-tc.second, "2026-11-02")
			}

			memo, err := svc.SaveCreditMemo(ctx, env.actor, env.company.Id, ledger.CreditMemoInput{
				ContactID: input.ContactID, CreditMemoDate: "2026-11-03",
				Lines: []ledger.DocumentLineInput{{ItemID: item.ID, AccountID: publicID(t, income), Quantity: "1", UnitPriceCents: 900}},
			})
			if err != nil {
				t.Fatal(err)
			}
			memo, err = svc.PostCreditMemo(ctx, env.actor, env.company.Id, memo.ID)
			if err != nil {
				t.Fatal(err)
			}
			returnCost := int64(200)
			if tc.method == "fifo" {
				returnCost = 243
			}
			lines = journalLines(t, env, journalByPublicID(t, env, memo.JournalEntryID).Id)
			assertJournalLeg(t, lines, cogs.Id, 0, returnCost)
			assertJournalLeg(t, lines, inventory.Id, returnCost, 0)
			assertSaleInventory(t, svc, env, "8", 2000-tc.second+returnCost, "2026-11-03")
			repostedMemo, err := svc.SaveCreditMemo(ctx, env.actor, env.company.Id, ledger.CreditMemoInput{
				ID: memo.ID, ContactID: input.ContactID, CreditMemoDate: "2026-11-03",
				Lines: []ledger.DocumentLineInput{{ItemID: item.ID, AccountID: publicID(t, income), Quantity: "2", UnitPriceCents: 900}},
			})
			if err != nil || repostedMemo.JournalEntryID != memo.JournalEntryID {
				t.Fatalf("reposted credit memo = %+v, err=%v", repostedMemo, err)
			}
			assertSaleInventory(t, svc, env, "9", 2000-tc.second+2*returnCost, "2026-11-03")
			if _, err := svc.VoidCreditMemo(ctx, env.actor, env.company.Id, memo.ID); err != nil {
				t.Fatal(err)
			}
			voidDay := time.Now().AddDate(0, 0, 2).Format(time.DateOnly)
			assertSaleInventory(t, svc, env, "7", 2000-tc.second, voidDay)
			if _, err := svc.VoidInvoice(ctx, env.actor, env.company.Id, posted.ID); err != nil {
				t.Fatal(err)
			}
			assertSaleInventory(t, svc, env, "10", 2000, voidDay)
			assertSaleInventory(t, svc, env, "9", 2000-tc.second+2*returnCost, "2026-11-03")
			assertInventoryIntegrity(t, env)
		})
	}
}
