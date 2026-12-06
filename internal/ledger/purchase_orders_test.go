package ledger_test

import (
	"context"
	"errors"
	"testing"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"

	"github.com/compdani/lineledger/internal/ledger"
)

func purchaseTestContact(t *testing.T, env *accountEnv, name string) *core.Record {
	t.Helper()
	contact := core.NewRecord(env.collection(ledger.CollectionContacts))
	contact.Set("public_id", int64(9001))
	contact.Set("company", env.company.Id)
	contact.Set("display_name", name)
	contact.Set("is_vendor", true)
	contact.Set("is_active", true)
	env.save(contact, "vendor "+name)
	return contact
}

func purchaseTestAccounts(t *testing.T, env *accountEnv) (expense, ap, asset *core.Record) {
	t.Helper()
	expense = env.insertAccount(t, env.company, 9706000, "6000", "Supplies", "expense", "expense", "debit", false)
	ap = env.insertAccount(t, env.company, 9702000, "2000", "Accounts Payable", "liability", "accounts_payable", "credit", true)
	asset = env.insertAccount(t, env.company, 9701400, "1400", "Inventory Asset", "asset", "inventory", "debit", true)
	return expense, ap, asset
}

func poID(t *testing.T, rec *core.Record) int64 {
	t.Helper()
	return int64(rec.GetFloat("public_id"))
}

// TestPurchaseOrderLifecyclePartialReceiptAndStatus mirrors
// tests/Feature/Purchasing/FulfillPurchaseOrderTest.php: auto number and
// totals, partial receipt into a linked draft bill, derived status, over-bill
// refusal, close, and backordered quantity restored when a bill is voided.
func TestPurchaseOrderLifecyclePartialReceiptAndStatus(t *testing.T) {
	env := newAccountEnv(t)
	svc := ledger.NewService(env.app, env.access)
	ctx := context.Background()
	expense, _, _ := purchaseTestAccounts(t, env)
	vendor := purchaseTestContact(t, env, "Acme Supply")

	order, err := svc.SavePurchaseOrder(ctx, env.actor, env.company.Id, ledger.PurchaseOrderInput{
		ContactID: poID(t, vendor),
		PODate:    "2026-01-05",
		Lines: []ledger.PurchaseOrderLineInput{{
			AccountID: poID(t, expense), Description: "Widget", Quantity: "10", UnitPriceCents: 10000,
		}},
	})
	if err != nil {
		t.Fatalf("create purchase order: %v", err)
	}
	if order.PONo == "" || order.Status != "open" || order.TotalCents != 100000 || len(order.Lines) != 1 {
		t.Fatalf("purchase order = %+v", order)
	}
	line := order.Lines[0]
	if line.QtyBilled != "0.0000" || line.QtyBackordered != "10.0000" {
		t.Fatalf("line quantities = billed %s backordered %s", line.QtyBilled, line.QtyBackordered)
	}

	bill, err := svc.FulfillPurchaseOrder(ctx, env.actor, env.company.Id, order.ID, []ledger.PurchaseOrderFulfillment{
		{LineID: line.ID, Quantity: "4"},
	})
	if err != nil {
		t.Fatalf("partial receive: %v", err)
	}
	if bill.Status != "draft" || bill.PurchaseOrderID != order.ID || bill.JournalEntryID != 0 || bill.TotalCents != 40000 {
		t.Fatalf("fulfillment bill = %+v", bill)
	}
	if len(bill.Lines) != 1 || bill.Lines[0].Quantity != "4.0000" {
		t.Fatalf("fulfillment lines = %+v", bill.Lines)
	}
	order, err = svc.GetPurchaseOrder(ctx, env.actor, env.company.Id, order.ID)
	if err != nil {
		t.Fatalf("reload order: %v", err)
	}
	if order.Status != "partial" || order.Lines[0].QtyBilled != "4.0000" || order.Lines[0].QtyBackordered != "6.0000" {
		t.Fatalf("partial order = %+v", order)
	}

	if _, err := svc.FulfillPurchaseOrder(ctx, env.actor, env.company.Id, order.ID, []ledger.PurchaseOrderFulfillment{
		{LineID: line.ID, Quantity: "7"},
	}); !errors.Is(err, ledger.ErrInvalidDocument) {
		t.Fatalf("over-receive err = %v", err)
	}

	second, err := svc.FulfillPurchaseOrder(ctx, env.actor, env.company.Id, order.ID, []ledger.PurchaseOrderFulfillment{
		{LineID: line.ID, Quantity: "6"},
	})
	if err != nil {
		t.Fatalf("final receive: %v", err)
	}
	order, err = svc.GetPurchaseOrder(ctx, env.actor, env.company.Id, order.ID)
	if err != nil || order.Status != "closed" || order.Lines[0].QtyBackordered != "0.0000" {
		t.Fatalf("closed order = %+v, err=%v", order, err)
	}
	if _, err := svc.CancelPurchaseOrder(ctx, env.actor, env.company.Id, order.ID); !errors.Is(err, ledger.ErrDocumentConflict) {
		t.Fatalf("cancel closed order err = %v", err)
	}

	// Voiding the second draft's posted bill restores the outstanding quantity.
	posted, err := svc.PostBill(ctx, env.actor, env.company.Id, second.ID)
	if err != nil {
		t.Fatalf("post fulfillment bill: %v", err)
	}
	if _, err := svc.VoidBill(ctx, env.actor, env.company.Id, posted.ID); err != nil {
		t.Fatalf("void fulfillment bill: %v", err)
	}
	order, err = svc.GetPurchaseOrder(ctx, env.actor, env.company.Id, order.ID)
	if err != nil || order.Status != "partial" || order.Lines[0].QtyBackordered != "6.0000" {
		t.Fatalf("restored order = %+v, err=%v", order, err)
	}
}

// TestPurchaseOrderReceivesStockWhenFulfillmentBillIsPosted mirrors the
// tracked-item case in tests/Feature/Purchasing/FulfillPurchaseOrderTest.php
// and BillPoster colour: posting the draft receives 20 units at 500 cents.
func TestPurchaseOrderReceivesStockWhenFulfillmentBillIsPosted(t *testing.T) {
	env := newAccountEnv(t)
	svc := ledger.NewService(env.app, env.access)
	ctx := context.Background()
	expense, _, asset := purchaseTestAccounts(t, env)
	vendor := purchaseTestContact(t, env, "Stock Vendor")
	item, err := svc.SaveItem(ctx, env.actor, env.company.Id, ledger.ItemInput{
		Name: "Tracked Widget", SKU: "PO-W-1", Type: "inventory", TrackInventory: true, Active: true,
		InventoryAssetAccountID: poID(t, asset),
	})
	if err != nil {
		t.Fatalf("create item: %v", err)
	}

	order, err := svc.SavePurchaseOrder(ctx, env.actor, env.company.Id, ledger.PurchaseOrderInput{
		ContactID: poID(t, vendor),
		PODate:    "2026-01-06",
		Lines: []ledger.PurchaseOrderLineInput{{
			AccountID: poID(t, expense), ItemID: item.ID, Description: "Tracked widget",
			Quantity: "20", UnitPriceCents: 500,
		}},
	})
	if err != nil {
		t.Fatalf("create purchase order: %v", err)
	}
	bill, err := svc.FulfillPurchaseOrder(ctx, env.actor, env.company.Id, order.ID, []ledger.PurchaseOrderFulfillment{
		{LineID: order.Lines[0].ID, Quantity: "20"},
	})
	if err != nil {
		t.Fatalf("receive: %v", err)
	}
	posted, err := svc.PostBill(ctx, env.actor, env.company.Id, bill.ID)
	if err != nil {
		t.Fatalf("post bill: %v", err)
	}
	if posted.JournalEntryID == 0 {
		t.Fatal("posted bill has no journal entry")
	}
	rec := itemByPublicID(t, env.app, env.company.Id, item.ID)
	if got := rec.GetString("qty_on_hand"); got != "20.0000" && got != "20" {
		t.Fatalf("qty_on_hand = %q", got)
	}
	if got := rec.GetInt64("avg_cost_cents"); got != 500 {
		t.Fatalf("avg cost = %d, want 500", got)
	}
	layers, err := env.app.FindRecordsByFilter(ledger.CollectionStockLayers,
		"company = {:company} && item = {:item}", "public_id", 10, 0,
		dbx.Params{"company": env.company.Id, "item": rec.Id})
	if err != nil || len(layers) != 1 {
		t.Fatalf("stock layers = %d, err=%v", len(layers), err)
	}
	if layers[0].GetInt64("unit_cost_cents") != 500 || layers[0].GetString("source_kind") != "bill" {
		t.Fatalf("stock layer = %+v", layers[0])
	}
}

// TestVendorCreditPostingApplicationAndVoidRestoration mirrors
// tests/Feature/Accounting/VendorCreditPostingTest.php: DR AP, CR expense,
// AP netting, and void restoring the vendor balance. The application case
// mirrors tests/Feature/Accounting/BillReconcilerTest.php where a posted
// credit nets the bill without double-counting.
func TestVendorCreditPostingApplicationAndVoidRestoration(t *testing.T) {
	env := newAccountEnv(t)
	svc := ledger.NewService(env.app, env.access)
	ctx := context.Background()
	expense, ap, _ := purchaseTestAccounts(t, env)
	vendor := purchaseTestContact(t, env, "Credit Vendor")

	bill, err := svc.SaveBill(ctx, env.actor, env.company.Id, ledger.BillInput{
		ContactID: poID(t, vendor), BillDate: "2026-01-10",
		Lines: []ledger.DocumentLineInput{{AccountID: poID(t, expense), Description: "x", Quantity: "1", UnitPriceCents: 30000}},
	})
	if err != nil {
		t.Fatalf("create bill: %v", err)
	}
	if _, err := svc.PostBill(ctx, env.actor, env.company.Id, bill.ID); err != nil {
		t.Fatalf("post bill: %v", err)
	}

	credit, err := svc.SaveVendorCredit(ctx, env.actor, env.company.Id, ledger.VendorCreditInput{
		ContactID: poID(t, vendor), CreditDate: "2026-01-12",
		Lines: []ledger.VendorCreditLineInput{{AccountID: poID(t, expense), Description: "Return to vendor", Quantity: "2", UnitPriceCents: 5000}},
	})
	if err != nil {
		t.Fatalf("save vendor credit: %v", err)
	}
	if credit.Status != "draft" || credit.TotalCents != 10000 || credit.VendorCreditNo == "" {
		t.Fatalf("draft credit = %+v", credit)
	}
	posted, err := svc.PostVendorCredit(ctx, env.actor, env.company.Id, credit.ID)
	if err != nil {
		t.Fatalf("post vendor credit: %v", err)
	}
	if posted.Status != "posted" || posted.JournalEntryID == 0 {
		t.Fatalf("posted credit = %+v", posted)
	}
	if got := apBalanceCents(t, env, vendor.Id); got != 20000 {
		t.Fatalf("vendor AP after credit = %d, want 20000", got)
	}
	lines := journalLinesByAccount(t, env, posted.JournalEntryID)
	if lines[poID(t, ap)] != [2]int64{10000, 0} {
		t.Fatalf("AP line = %+v, want debit 10000", lines[poID(t, ap)])
	}
	if lines[poID(t, expense)] != [2]int64{0, 10000} {
		t.Fatalf("expense line = %+v, want credit 10000", lines[poID(t, expense)])
	}
	if !journalBalanced(lines) {
		t.Fatalf("credit journal is unbalanced: %+v", lines)
	}

	voided, err := svc.VoidVendorCredit(ctx, env.actor, env.company.Id, posted.ID)
	if err != nil {
		t.Fatalf("void vendor credit: %v", err)
	}
	if voided.Status != "void" || voided.VoidedAt == "" {
		t.Fatalf("voided credit = %+v", voided)
	}
	if got := apBalanceCents(t, env, vendor.Id); got != 30000 {
		t.Fatalf("vendor AP after void = %d, want 30000", got)
	}
}

// TestVendorCreditNegativeLineAndRepost covers Laravel's signed-line
// behaviour and VendorCreditPoster::repost, mirroring
// tests/Feature/Accounting/VendorCreditPostingTest.php.
func TestVendorCreditNegativeLineAndRepost(t *testing.T) {
	env := newAccountEnv(t)
	svc := ledger.NewService(env.app, env.access)
	ctx := context.Background()
	expense, ap, _ := purchaseTestAccounts(t, env)
	vendor := purchaseTestContact(t, env, "Discount Vendor")

	credit, err := svc.SaveVendorCredit(ctx, env.actor, env.company.Id, ledger.VendorCreditInput{
		ContactID: poID(t, vendor), CreditDate: "2026-02-01",
		Lines: []ledger.VendorCreditLineInput{
			{AccountID: poID(t, expense), Description: "Materials", Quantity: "1", UnitPriceCents: 5000},
			{AccountID: poID(t, expense), Description: "Vendor discount", Quantity: "1", UnitPriceCents: -1500},
		},
	})
	if err != nil {
		t.Fatalf("save credit: %v", err)
	}
	posted, err := svc.PostVendorCredit(ctx, env.actor, env.company.Id, credit.ID)
	if err != nil {
		t.Fatalf("post credit: %v", err)
	}
	if posted.TotalCents != 3500 {
		t.Fatalf("total = %d, want 3500", posted.TotalCents)
	}
	lines := journalLinesByAccount(t, env, posted.JournalEntryID)
	if lines[poID(t, ap)] != [2]int64{3500, 0} || lines[poID(t, expense)] != [2]int64{0, 3500} {
		t.Fatalf("journal lines = %+v", lines)
	}

	reposted, err := svc.SaveVendorCredit(ctx, env.actor, env.company.Id, ledger.VendorCreditInput{
		ID: posted.ID, ContactID: poID(t, vendor), CreditDate: "2026-02-01",
		Lines: []ledger.VendorCreditLineInput{
			{AccountID: poID(t, expense), Description: "Materials", Quantity: "1", UnitPriceCents: 6000},
		},
	})
	if err != nil {
		t.Fatalf("repost credit: %v", err)
	}
	if reposted.JournalEntryID != posted.JournalEntryID || reposted.TotalCents != 6000 {
		t.Fatalf("reposted credit = %+v", reposted)
	}
	if got := apBalanceCents(t, env, vendor.Id); got != -6000 {
		t.Fatalf("vendor AP after repost = %d, want -6000", got)
	}
}

func apBalanceCents(t *testing.T, env *accountEnv, contactID string) int64 {
	t.Helper()
	var total int64
	err := env.app.DB().NewQuery(`
		SELECT COALESCE(SUM(CAST(jl.credit_cents AS INTEGER) - CAST(jl.debit_cents AS INTEGER)), 0)
		FROM journal_lines jl
		JOIN journal_entries je ON je.id = jl.journal_entry AND je.company = jl.company
		JOIN accounts a ON a.id = jl.account AND a.company = jl.company
		WHERE jl.company = {:company} AND jl.contact = {:contact}
		  AND a.subtype = 'accounts_payable' AND je.is_posted = TRUE`).
		Bind(dbx.Params{"company": env.company.Id, "contact": contactID}).Row(&total)
	if err != nil {
		t.Fatalf("AP balance: %v", err)
	}
	return total
}

func journalLinesByAccount(t *testing.T, env *accountEnv, journalPublicID int64) map[int64][2]int64 {
	t.Helper()
	je, err := env.app.FindFirstRecordByFilter(ledger.CollectionJournalEntries,
		"company = {:company} && public_id = {:id}", dbx.Params{"company": env.company.Id, "id": journalPublicID})
	if err != nil {
		t.Fatalf("find journal: %v", err)
	}
	lines, err := env.app.FindRecordsByFilter(ledger.CollectionJournalLines,
		"journal_entry = {:je}", "public_id", 100, 0, dbx.Params{"je": je.Id})
	if err != nil {
		t.Fatalf("find journal lines: %v", err)
	}
	out := map[int64][2]int64{}
	for _, line := range lines {
		acc, err := env.app.FindRecordById(ledger.CollectionAccounts, line.GetString("account"))
		if err != nil {
			t.Fatal(err)
		}
		id := int64(acc.GetFloat("public_id"))
		value := out[id]
		value[0] += line.GetInt64("debit_cents")
		value[1] += line.GetInt64("credit_cents")
		out[id] = value
	}
	return out
}

func journalBalanced(lines map[int64][2]int64) bool {
	var debit, credit int64
	for _, value := range lines {
		debit += value[0]
		credit += value[1]
	}
	return debit == credit && debit > 0
}
