package ledger_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"

	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/audit"
	"github.com/compdani/lineledger/internal/ledger"
)

func TestInventoryCategoriesAndItems(t *testing.T) {
	env := newAccountEnv(t)
	svc := ledger.NewService(env.app, env.access)
	ctx := context.Background()

	if _, err := svc.SaveItemCategory(ctx, env.actor, env.company.Id, ledger.ItemCategoryInput{Name: "   "}); !errors.Is(err, ledger.ErrInvalidInventory) {
		t.Fatalf("blank category err = %v", err)
	}
	if _, err := svc.SaveItemCategory(ctx, env.salesActor, env.company.Id, ledger.ItemCategoryInput{Name: "Parts"}); !errors.Is(err, access.ErrSectionForbidden) {
		t.Fatalf("sales category err = %v", err)
	}
	first, err := svc.SaveItemCategory(ctx, env.actor, env.company.Id, ledger.ItemCategoryInput{Name: "  Widgets  "})
	if err != nil {
		t.Fatalf("create category: %v", err)
	}
	if first.ID != 1 || first.Name != "Widgets" || first.Updated == "" {
		t.Fatalf("category = %+v", first)
	}
	if _, err := svc.SaveItemCategory(ctx, env.actor, env.company.Id, ledger.ItemCategoryInput{Name: "widgets"}); !errors.Is(err, ledger.ErrInventoryConflict) {
		t.Fatalf("duplicate category err = %v", err)
	}

	asset := env.insertAccount(t, env.company, 9101400, "1400", "Inventory Asset", "asset", "inventory", "debit", true)
	income := env.insertAccount(t, env.company, 9104000, "4000", "Sales", "income", "income", "credit", false)
	cogs := env.insertAccount(t, env.company, 9105000, "5000", "COGS", "expense", "cost_of_goods_sold", "debit", false)
	otherAsset := env.insertAccount(t, env.other, 9101401, "1400", "Other Inventory", "asset", "inventory", "debit", true)
	_ = asset

	if _, err := svc.SaveItem(ctx, env.actor, env.company.Id, ledger.ItemInput{
		Name: " ", Type: "inventory", TrackInventory: true, Active: true,
	}); !errors.Is(err, ledger.ErrInvalidInventory) {
		t.Fatalf("blank item err = %v", err)
	}
	if _, err := svc.SaveItem(ctx, env.actor, env.company.Id, ledger.ItemInput{
		Name: "Bad Type", Type: "discount", Active: true,
	}); !errors.Is(err, ledger.ErrInvalidInventory) {
		t.Fatalf("bad type err = %v", err)
	}
	if _, err := svc.SaveItem(ctx, env.actor, env.company.Id, ledger.ItemInput{
		ExpectedUpdated: "2020-01-01 00:00:00.000Z",
		Name:            "Too Soon", Type: "service", Active: true,
	}); !errors.Is(err, ledger.ErrInvalidInventory) {
		t.Fatalf("create expected_updated err = %v", err)
	}
	if _, err := svc.SaveItem(ctx, env.actor, env.company.Id, ledger.ItemInput{
		Name: "Missing Category", Type: "inventory", TrackInventory: true, ItemCategoryID: 99, Active: true,
	}); !errors.Is(err, ledger.ErrInvalidInventory) {
		t.Fatalf("missing category err = %v", err)
	}
	if _, err := svc.SaveItem(ctx, env.actor, env.company.Id, ledger.ItemInput{
		Name: "Foreign Asset", Type: "inventory", TrackInventory: true, Active: true,
		InventoryAssetAccountID: publicID(t, otherAsset),
	}); !errors.Is(err, ledger.ErrInvalidInventory) {
		t.Fatalf("foreign account err = %v", err)
	}

	created, err := svc.SaveItem(ctx, env.actor, env.company.Id, ledger.ItemInput{
		Name: "  Bolt  ", SKU: " B-1 ", Type: "inventory", TrackInventory: true, Active: true,
		ItemCategoryID: first.ID, InventoryAssetAccountID: publicID(t, asset),
		IncomeAccountID: publicID(t, income), COGSAccountID: publicID(t, cogs),
		DefaultPriceCents: 1250, ReorderPoint: "2.50", Description: "Hex bolt",
	})
	if err != nil {
		t.Fatalf("create item: %v", err)
	}
	if created.ID != 1 || created.Name != "Bolt" || created.SKU != "B-1" || created.Type != "inventory" ||
		!created.TrackInventory || !created.Active || created.QtyOnHand != "0" || created.AvgCostCents != 0 ||
		created.ItemCategoryID != first.ID || created.InventoryAssetAccountID != publicID(t, asset) ||
		created.DefaultPriceCents != 1250 || created.ReorderPoint != "2.5" || created.Updated == "" {
		t.Fatalf("item = %+v", created)
	}
	// Laravel allows duplicate SKUs; the column is only indexed for search.
	duplicate, err := svc.SaveItem(ctx, env.actor, env.company.Id, ledger.ItemInput{
		Name: "Second", SKU: "B-1", Type: "inventory", TrackInventory: true, Active: true,
	})
	if err != nil || duplicate.ID == created.ID || duplicate.SKU != "B-1" {
		t.Fatalf("duplicate sku item = %+v err = %v", duplicate, err)
	}
	if _, err := svc.SaveItem(ctx, env.otherActor, env.company.Id, ledger.ItemInput{
		ID: created.ID, ExpectedUpdated: created.Updated, Name: "Hijack", Type: "service", Active: true,
	}); !errors.Is(err, access.ErrAccessDenied) {
		t.Fatalf("cross-tenant update err = %v", err)
	}
	if _, err := svc.SaveItem(ctx, env.actor, env.company.Id, ledger.ItemInput{
		ID: 999, ExpectedUpdated: created.Updated, Name: "Missing", Type: "service", Active: true,
	}); !errors.Is(err, ledger.ErrItemNotFound) {
		t.Fatalf("missing item err = %v", err)
	}

	// Laravel treats an "Other charge" item as a flat sell-through line.
	if otherCharge, err := svc.SaveItem(ctx, env.actor, env.company.Id, ledger.ItemInput{
		Name: "Freight", Type: "other_charge", Active: true, IncomeAccountID: publicID(t, income),
	}); err != nil || otherCharge.Type != "other_charge" || otherCharge.TrackInventory {
		t.Fatalf("other charge item = %+v, err=%v", otherCharge, err)
	}

	renamed, err := svc.SaveItem(ctx, env.actor, env.company.Id, ledger.ItemInput{
		ID: created.ID, ExpectedUpdated: created.Updated,
		Name: "Carriage Bolt", SKU: "B-1", Type: "inventory", TrackInventory: true, Active: true,
		ItemCategoryID: first.ID, InventoryAssetAccountID: publicID(t, asset),
		IncomeAccountID: publicID(t, income), COGSAccountID: publicID(t, cogs),
		DefaultPriceCents: 1250, ReorderPoint: "2.5", Description: "Hex bolt",
	})
	if err != nil {
		t.Fatalf("rename: %v", err)
	}
	if renamed.Name != "Carriage Bolt" || renamed.Updated == created.Updated {
		t.Fatalf("rename = %+v", renamed)
	}
	unchanged, err := svc.SaveItem(ctx, env.actor, env.company.Id, ledger.ItemInput{
		ID: created.ID, ExpectedUpdated: "1999-01-01 00:00:00.000Z",
		Name: "Carriage Bolt", SKU: "B-1", Type: "inventory", TrackInventory: true, Active: true,
		ItemCategoryID: first.ID, InventoryAssetAccountID: publicID(t, asset),
		IncomeAccountID: publicID(t, income), COGSAccountID: publicID(t, cogs),
		DefaultPriceCents: 1250, ReorderPoint: "2.5", Description: "Hex bolt",
	})
	if err != nil || unchanged.Updated != renamed.Updated {
		t.Fatalf("unchanged stale update = %+v, err=%v", unchanged, err)
	}
	if _, err := svc.SaveItem(ctx, env.actor, env.company.Id, ledger.ItemInput{
		ID: created.ID, ExpectedUpdated: created.Updated,
		Name: "Stale Name", SKU: "B-1", Type: "inventory", TrackInventory: true, Active: true,
	}); !errors.Is(err, ledger.ErrInventoryConflict) {
		t.Fatalf("stale update err = %v", err)
	}
	if got := itemByPublicID(t, env.app, env.company.Id, created.ID).GetString("name"); got != "Carriage Bolt" {
		t.Fatalf("stale update stored %q", got)
	}
}

func TestInventoryDefaultsToWeightedAverageCosting(t *testing.T) {
	env := newAccountEnv(t)
	svc := ledger.NewService(env.app, env.access)
	ctx := context.Background()
	asset := env.insertAccount(t, env.company, 9302400, "1400", "Inventory Asset", "asset", "inventory", "debit", true)
	offset := env.insertAccount(t, env.company, 9305000, "5000", "COGS", "expense", "cost_of_goods_sold", "debit", false)
	item := mustInventoryItem(t, svc, env, asset)
	post := func(qty string, unit int64) {
		t.Helper()
		cost := unit
		draft, err := svc.CreateStockAdjustment(ctx, env.actor, env.company.Id, ledger.StockAdjustmentInput{
			AdjustmentDate: "2026-11-01", Reason: "recount",
			Lines: []ledger.StockAdjustmentLineInput{{ItemID: item.ID, QtyChange: qty, UnitCostCents: &cost}},
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := svc.PostStockAdjustment(ctx, env.actor, env.company.Id, draft.ID, publicID(t, offset)); err != nil {
			t.Fatal(err)
		}
	}
	post("5", 100)
	post("5", 300)
	issue, err := svc.CreateStockAdjustment(ctx, env.actor, env.company.Id, ledger.StockAdjustmentInput{
		AdjustmentDate: "2026-11-02", Reason: "shrinkage",
		Lines: []ledger.StockAdjustmentLineInput{{ItemID: item.ID, QtyChange: "-5"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	posted, err := svc.PostStockAdjustment(ctx, env.actor, env.company.Id, issue.ID, publicID(t, offset))
	if err != nil {
		t.Fatal(err)
	}
	if posted.Lines[0].ValueCents != -1000 {
		t.Fatalf("default costing issue value = %d, want weighted average -1000", posted.Lines[0].ValueCents)
	}
}

func TestInventoryCategoriesHonourParentAndActive(t *testing.T) {
	env := newAccountEnv(t)
	svc := ledger.NewService(env.app, env.access)
	ctx := context.Background()

	parent, err := svc.SaveItemCategory(ctx, env.actor, env.company.Id, ledger.ItemCategoryInput{Name: "Wholesale"})
	if err != nil {
		t.Fatal(err)
	}
	active := true
	child, err := svc.SaveItemCategory(ctx, env.actor, env.company.Id, ledger.ItemCategoryInput{
		Name: "Discontinued", ParentID: parent.ID, IsActive: &active,
	})
	if err != nil {
		t.Fatal(err)
	}
	if child.ParentID != parent.ID || !child.IsActive {
		t.Fatalf("active child category = %+v", child)
	}
	inactive := false
	archived, err := svc.SaveItemCategory(ctx, env.actor, env.company.Id, ledger.ItemCategoryInput{
		Name: "Archive", ParentID: parent.ID, IsActive: &inactive,
	})
	if err != nil {
		t.Fatal(err)
	}
	if archived.ParentID != parent.ID || archived.IsActive {
		t.Fatalf("inactive category = %+v", archived)
	}
	stored, err := env.app.FindFirstRecordByFilter(ledger.CollectionItemCategories,
		"company = {:company} && public_id = {:id}", dbx.Params{"company": env.company.Id, "id": archived.ID})
	if err != nil {
		t.Fatal(err)
	}
	if stored.GetString("parent") == "" || stored.GetBool("is_active") {
		t.Fatalf("stored category parent=%q active=%v", stored.GetString("parent"), stored.GetBool("is_active"))
	}
	other := env.createCompany("Other categories", "other-categories", true)
	foreignParent := core.NewRecord(env.collection(ledger.CollectionItemCategories))
	foreignParent.Set("company", other.Id)
	foreignParent.Set("public_id", 991)
	foreignParent.Set("name", "Foreign parent")
	foreignParent.Set("is_active", true)
	env.save(foreignParent, "foreign parent category")
	if _, err := svc.SaveItemCategory(ctx, env.actor, env.company.Id, ledger.ItemCategoryInput{
		Name: "Cross company child", ParentID: foreignParent.GetInt64("public_id"),
	}); !errors.Is(err, ledger.ErrInvalidInventory) {
		t.Fatalf("cross-company parent error = %v", err)
	}
}

func TestInventoryFIFOLayersVoidAndShortage(t *testing.T) {
	env := newAccountEnv(t)
	svc := ledger.NewService(env.app, env.access)
	ctx := context.Background()
	env.company.Set("inventory_costing_method", "fifo")
	if err := env.app.Save(env.company); err != nil {
		t.Fatal(err)
	}
	asset := env.insertAccount(t, env.company, 9201400, "1400", "Inventory Asset", "asset", "inventory", "debit", true)
	offset := env.insertAccount(t, env.company, 9205000, "5000", "COGS", "expense", "cost_of_goods_sold", "debit", false)
	item := mustInventoryItem(t, svc, env, asset)

	inbound, err := svc.CreateStockAdjustment(ctx, env.actor, env.company.Id, ledger.StockAdjustmentInput{
		AdjustmentDate: "2026-11-01",
		Reason:         "recount",
		Notes:          "opening layers",
		Lines: []ledger.StockAdjustmentLineInput{
			{ItemID: item.ID, QtyChange: "5", UnitCostCents: inventoryCents(100)},
			{ItemID: item.ID, QtyChange: "5", UnitCostCents: inventoryCents(300)},
		},
	})
	if err != nil {
		t.Fatalf("create inbound: %v", err)
	}
	posted, err := svc.PostStockAdjustment(ctx, env.actor, env.company.Id, inbound.ID, publicID(t, offset))
	if err != nil {
		t.Fatalf("post inbound: %v", err)
	}
	if posted.Status != "posted" || posted.JournalEntryID == 0 || len(posted.Lines) != 2 ||
		posted.Lines[0].ValueCents != 500 || posted.Lines[1].ValueCents != 1500 {
		t.Fatalf("posted inbound = %+v", posted)
	}
	layers := stockLayers(t, env.app, env.company.Id, itemRecordID(t, env.app, env.company.Id, item.ID))
	if len(layers) != 2 || layers[0].GetString("layer_date") != layers[1].GetString("layer_date") ||
		layers[0].GetString("qty_remaining") != "5" || int64(layers[0].GetFloat("unit_cost_cents")) != 100 ||
		layers[1].GetString("qty_remaining") != "5" || int64(layers[1].GetFloat("unit_cost_cents")) != 300 ||
		int64(layers[0].GetFloat("sequence_order")) >= int64(layers[1].GetFloat("sequence_order")) {
		t.Fatalf("same-day layers = %s @ %v seq %v, %s @ %v seq %v",
			layers[0].GetString("qty_remaining"), layers[0].GetFloat("unit_cost_cents"), layers[0].GetFloat("sequence_order"),
			layers[1].GetString("qty_remaining"), layers[1].GetFloat("unit_cost_cents"), layers[1].GetFloat("sequence_order"))
	}

	beforeMoves := countCompanyRows(t, env.app, ledger.CollectionStockMovements, env.company.Id)
	beforeJournals := countCompanyRows(t, env.app, ledger.CollectionJournalEntries, env.company.Id)
	shortage, err := svc.CreateStockAdjustment(ctx, env.actor, env.company.Id, ledger.StockAdjustmentInput{
		AdjustmentDate: "2026-11-02",
		Reason:         "shrinkage",
		Lines: []ledger.StockAdjustmentLineInput{
			{ItemID: item.ID, QtyChange: "-11"},
		},
	})
	if err != nil {
		t.Fatalf("create shortage: %v", err)
	}
	if _, err := svc.PostStockAdjustment(ctx, env.actor, env.company.Id, shortage.ID, publicID(t, offset)); !errors.Is(err, ledger.ErrInsufficientStock) {
		t.Fatalf("shortage err = %v", err)
	}
	if got := countCompanyRows(t, env.app, ledger.CollectionStockMovements, env.company.Id); got != beforeMoves {
		t.Fatalf("shortage left movements %d, want %d", got, beforeMoves)
	}
	if got := countCompanyRows(t, env.app, ledger.CollectionJournalEntries, env.company.Id); got != beforeJournals {
		t.Fatalf("shortage left journals %d, want %d", got, beforeJournals)
	}
	if got := itemByPublicID(t, env.app, env.company.Id, item.ID).GetString("qty_on_hand"); got != "10" {
		t.Fatalf("shortage qty = %q", got)
	}
	if got := adjustmentStatus(t, env.app, env.company.Id, shortage.ID); got != "draft" {
		t.Fatalf("shortage status = %q", got)
	}

	outbound, err := svc.CreateStockAdjustment(ctx, env.actor, env.company.Id, ledger.StockAdjustmentInput{
		AdjustmentDate: "2026-11-01",
		Reason:         "damage",
		Lines: []ledger.StockAdjustmentLineInput{
			{ItemID: item.ID, QtyChange: "-6"},
		},
	})
	if err != nil {
		t.Fatalf("create outbound: %v", err)
	}
	consumed, err := svc.PostStockAdjustment(ctx, env.actor, env.company.Id, outbound.ID, publicID(t, offset))
	if err != nil {
		t.Fatalf("post outbound: %v", err)
	}
	if consumed.Lines[0].ValueCents != -800 {
		t.Fatalf("outbound value = %+v", consumed.Lines[0])
	}
	outs := stockMovements(t, env.app, env.company.Id, "out")
	if len(outs) != 2 || outs[0].GetString("stock_layer") == outs[1].GetString("stock_layer") ||
		outs[0].GetString("source_line_id") == "" || outs[0].GetString("source_line_id") != outs[1].GetString("source_line_id") ||
		outs[0].GetString("journal_entry") == "" || outs[0].GetString("journal_entry") != outs[1].GetString("journal_entry") {
		t.Fatalf("FIFO consumption did not preserve layer identity, source line, and journal: %v", outs)
	}
	history, err := svc.StockHistory(ctx, env.actor, env.company.Id, item.ID, "", "2026-12-01")
	if err != nil || len(history) != 4 || history[0].Notes != "opening layers" || history[0].JournalEntryID != posted.JournalEntryID ||
		history[3].JournalEntryID != consumed.JournalEntryID {
		t.Fatalf("stock history = %+v, %v", history, err)
	}
	if _, err := svc.StockHistory(ctx, env.otherActor, env.other.Id, item.ID, "", "2026-12-01"); !errors.Is(err, ledger.ErrItemNotFound) {
		t.Fatalf("cross-company stock history err = %v", err)
	}
	if len(outs) != 2 || int64(outs[0].GetFloat("unit_cost_cents")) != 100 || outs[0].GetString("qty_change") != "-5" ||
		int64(outs[1].GetFloat("unit_cost_cents")) != 300 || outs[1].GetString("qty_change") != "-1" {
		t.Fatalf("fifo slices = %q @ %v, %q @ %v",
			outs[0].GetString("qty_change"), outs[0].GetFloat("unit_cost_cents"),
			outs[1].GetString("qty_change"), outs[1].GetFloat("unit_cost_cents"))
	}
	layers = stockLayers(t, env.app, env.company.Id, itemRecordID(t, env.app, env.company.Id, item.ID))
	if layers[0].GetString("qty_remaining") != "0" || layers[1].GetString("qty_remaining") != "4" {
		t.Fatalf("consumed layers %s and %s", layers[0].GetString("qty_remaining"), layers[1].GetString("qty_remaining"))
	}

	if _, err := svc.VoidStockAdjustment(ctx, env.actor, env.company.Id, inbound.ID); !errors.Is(err, ledger.ErrInventoryConflict) {
		t.Fatalf("void consumed inbound err = %v", err)
	}
	if got := adjustmentStatus(t, env.app, env.company.Id, inbound.ID); got != "posted" {
		t.Fatalf("inbound status after rejected void = %q", got)
	}
	layers = stockLayers(t, env.app, env.company.Id, itemRecordID(t, env.app, env.company.Id, item.ID))
	if layers[0].GetString("qty_remaining") != "0" || layers[1].GetString("qty_remaining") != "4" {
		t.Fatalf("rejected void changed layers %s and %s", layers[0].GetString("qty_remaining"), layers[1].GetString("qty_remaining"))
	}

	// Exercise a reversal whose original journal still carries the internal
	// source key. Older schemas only expose the source's public number.
	journalCollection, err := env.app.FindCollectionByNameOrId(ledger.CollectionJournalEntries)
	if err != nil {
		t.Fatal(err)
	}
	if journalCollection.Fields.GetByName("source_id") == nil {
		journalCollection.Fields.Add(&core.TextField{Name: "source_id"})
		if err := env.app.Save(journalCollection); err != nil {
			t.Fatal(err)
		}
	}
	original, err := env.app.FindFirstRecordByFilter(ledger.CollectionJournalEntries, "company = {:company} && id = {:id}",
		dbx.Params{"company": env.company.Id, "id": outs[0].GetString("journal_entry")})
	if err != nil {
		t.Fatal(err)
	}
	original.Set("source_id", outs[0].GetString("source_id"))
	if err := env.app.Save(original); err != nil {
		t.Fatal(err)
	}
	// A legacy movement may have no link. The void must leave it unlinked
	// and copy that absence to its reversal.
	outs[1].Set("journal_entry", "")
	if err := env.app.Save(outs[1]); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.VoidStockAdjustment(ctx, env.otherActor, env.other.Id, outbound.ID); err == nil {
		t.Fatal("foreign company voided the adjustment")
	}
	voided, err := svc.VoidStockAdjustment(ctx, env.actor, env.company.Id, outbound.ID)
	if err != nil {
		t.Fatalf("void outbound: %v", err)
	}
	if voided.Status != "voided" || voided.VoidedAt == "" {
		t.Fatalf("voided outbound = %+v", voided)
	}
	reversals := stockMovements(t, env.app, env.company.Id, "void_reversal")
	if len(reversals) != 2 {
		t.Fatalf("expected two reversing FIFO slices, got %d", len(reversals))
	}
	journals := map[string]string{outs[0].Id: outs[0].GetString("journal_entry"), outs[1].Id: ""}
	for _, reversal := range reversals {
		journal, found := journals[reversal.GetString("reversal_of_movement")]
		if !found || reversal.GetString("journal_entry") != journal ||
			reversal.GetString("movement_date") != string(ledger.CompanyToday(env.company)) ||
			reversal.GetString("notes") != "Void of adjustment "+outbound.AdjustmentNo ||
			reversal.GetString("source_line_id") != outs[0].GetString("source_line_id") {
			t.Fatalf("reversal lost source metadata: %v", reversal)
		}
	}
	for _, movement := range stockMovements(t, env.app, env.company.Id, "out") {
		if movement.GetString("journal_entry") != journals[movement.Id] {
			t.Fatalf("void changed original movement journal: %v", movement)
		}
	}
	layers = stockLayers(t, env.app, env.company.Id, itemRecordID(t, env.app, env.company.Id, item.ID))
	if layers[0].GetString("qty_remaining") != "5" || layers[1].GetString("qty_remaining") != "5" {
		t.Fatalf("restored layers %s and %s", layers[0].GetString("qty_remaining"), layers[1].GetString("qty_remaining"))
	}
	// The void's reversal is dated on the company's current date (Laravel's
	// JournalPoster::void), so value as of a date after it.
	report, err := svc.InventoryValuation(ctx, env.actor, env.company.Id, time.Now().AddDate(0, 0, 2).Format(time.DateOnly))
	if err != nil {
		t.Fatalf("valuation: %v", err)
	}
	if report.DifferenceCents != 0 || report.LedgerInventoryBalanceCents != 2000 || report.TotalValuationCents != 2000 {
		t.Fatalf("valuation = %+v", report)
	}
	if len(report.Items) != 1 || report.Items[0].QtyOnHand != "10" || len(report.Items[0].Layers) != 2 {
		t.Fatalf("valuation item = %+v", report.Items)
	}
	assertInventoryIntegrity(t, env)
}

func TestInventoryWeightedAverageAndValuation(t *testing.T) {
	env := newAccountEnv(t)
	svc := ledger.NewService(env.app, env.access)
	ctx := context.Background()
	env.company.Set("inventory_costing_method", "weighted_average")
	if err := env.app.Save(env.company); err != nil {
		t.Fatal(err)
	}
	asset := env.insertAccount(t, env.company, 9301400, "1400", "Inventory Asset", "asset", "inventory", "debit", true)
	offset := env.insertAccount(t, env.company, 9305000, "5000", "COGS", "expense", "cost_of_goods_sold", "debit", false)
	item := mustInventoryItem(t, svc, env, asset)

	for _, line := range []struct {
		qty  string
		cost int64
	}{
		{"10", 100},
		{"10", 300},
	} {
		draft, err := svc.CreateStockAdjustment(ctx, env.actor, env.company.Id, ledger.StockAdjustmentInput{
			AdjustmentDate: "2026-11-03",
			Reason:         "opening_balance",
			Lines: []ledger.StockAdjustmentLineInput{
				{ItemID: item.ID, QtyChange: line.qty, UnitCostCents: inventoryCents(line.cost)},
			},
		})
		if err != nil {
			t.Fatalf("create receipt %s: %v", line.qty, err)
		}
		if _, err := svc.PostStockAdjustment(ctx, env.actor, env.company.Id, draft.ID, publicID(t, offset)); err != nil {
			t.Fatalf("post receipt %s: %v", line.qty, err)
		}
	}
	stored := itemByPublicID(t, env.app, env.company.Id, item.ID)
	if stored.GetString("qty_on_hand") != "20" || int64(stored.GetFloat("avg_cost_cents")) != 200 {
		t.Fatalf("weighted average after receipts qty=%q avg=%v", stored.GetString("qty_on_hand"), stored.GetFloat("avg_cost_cents"))
	}

	issue, err := svc.CreateStockAdjustment(ctx, env.actor, env.company.Id, ledger.StockAdjustmentInput{
		AdjustmentDate: "2026-11-04",
		Reason:         "shrinkage",
		Lines:          []ledger.StockAdjustmentLineInput{{ItemID: item.ID, QtyChange: "-4"}},
	})
	if err != nil {
		t.Fatalf("create issue: %v", err)
	}
	posted, err := svc.PostStockAdjustment(ctx, env.actor, env.company.Id, issue.ID, publicID(t, offset))
	if err != nil {
		t.Fatalf("post issue: %v", err)
	}
	if posted.Lines[0].ValueCents != -800 {
		t.Fatalf("weighted issue value = %d", posted.Lines[0].ValueCents)
	}
	stored = itemByPublicID(t, env.app, env.company.Id, item.ID)
	if stored.GetString("qty_on_hand") != "16" || int64(stored.GetFloat("avg_cost_cents")) != 200 {
		t.Fatalf("weighted average after issue qty=%q avg=%v", stored.GetString("qty_on_hand"), stored.GetFloat("avg_cost_cents"))
	}
	layers := stockLayers(t, env.app, env.company.Id, stored.Id)
	if len(layers) != 2 || layers[0].GetString("qty_remaining") != "6" || layers[1].GetString("qty_remaining") != "10" {
		t.Fatalf("weighted layers remaining %s and %s", layers[0].GetString("qty_remaining"), layers[1].GetString("qty_remaining"))
	}

	report, err := svc.InventoryValuation(ctx, env.actor, env.company.Id, "2026-11-26")
	if err != nil {
		t.Fatalf("valuation: %v", err)
	}
	if report.CostingMethod != "weighted_average" || report.DifferenceCents != 0 ||
		report.TotalValuationCents != 3200 || report.LedgerInventoryBalanceCents != 3200 {
		t.Fatalf("valuation = %+v", report)
	}
	if report.Items[0].AvgCostCents != 200 || report.Items[0].QtyOnHand != "16" || report.Items[0].TotalValueCents != 3200 {
		t.Fatalf("valuation item = %+v", report.Items[0])
	}
	historical, err := svc.InventoryValuation(ctx, env.actor, env.company.Id, "2026-11-03")
	if err != nil || historical.TotalValuationCents != 4000 || historical.DifferenceCents != 0 || len(historical.Items) != 1 || historical.Items[0].QtyOnHand != "20" {
		t.Fatalf("historical valuation = %+v, err=%v", historical, err)
	}
	movements, err := svc.StockHistory(ctx, env.actor, env.company.Id, item.ID, "2026-11-04", "2026-11-04")
	if err != nil || len(movements) != 1 || movements[0].QuantityAfter != "16" || movements[0].ValueAfter != 3200 {
		t.Fatalf("historical movement with running balances = %+v, err=%v", movements, err)
	}
	assertInventoryIntegrity(t, env)
}

func mustInventoryItem(t *testing.T, svc *ledger.Service, env *accountEnv, asset *core.Record) ledger.ItemResult {
	t.Helper()
	item, err := svc.SaveItem(context.Background(), env.actor, env.company.Id, ledger.ItemInput{
		Name: "Widget", SKU: "W-1", Type: "inventory", TrackInventory: true, Active: true,
		InventoryAssetAccountID: publicID(t, asset),
	})
	if err != nil {
		t.Fatalf("create item: %v", err)
	}
	return item
}

func inventoryCents(v int64) *int64 { return &v }

func publicID(t *testing.T, rec *core.Record) int64 {
	t.Helper()
	return int64(rec.GetFloat("public_id"))
}

func itemByPublicID(t *testing.T, app core.App, companyID string, publicID int64) *core.Record {
	t.Helper()
	rec, err := app.FindFirstRecordByFilter(ledger.CollectionItems, "company = {:company} && public_id = {:id}", dbx.Params{
		"company": companyID, "id": publicID,
	})
	if err != nil {
		t.Fatal(err)
	}
	return rec
}

func itemRecordID(t *testing.T, app core.App, companyID string, publicID int64) string {
	t.Helper()
	return itemByPublicID(t, app, companyID, publicID).Id
}

func stockLayers(t *testing.T, app core.App, companyID, itemID string) []*core.Record {
	t.Helper()
	recs, err := app.FindRecordsByFilter(ledger.CollectionStockLayers, "company = {:company} && item = {:item}", "layer_date,sequence_order,public_id", 50, 0, dbx.Params{
		"company": companyID, "item": itemID,
	})
	if err != nil {
		t.Fatal(err)
	}
	return recs
}

func stockMovements(t *testing.T, app core.App, companyID, movementType string) []*core.Record {
	t.Helper()
	recs, err := app.FindRecordsByFilter(ledger.CollectionStockMovements, "company = {:company} && movement_type = {:type}", "sequence_order,public_id", 50, 0, dbx.Params{
		"company": companyID, "type": movementType,
	})
	if err != nil {
		t.Fatal(err)
	}
	return recs
}

func countCompanyRows(t *testing.T, app core.App, collection, companyID string) int {
	t.Helper()
	recs, err := app.FindRecordsByFilter(collection, "company = {:company}", "public_id", 500, 0, dbx.Params{"company": companyID})
	if err != nil {
		t.Fatal(err)
	}
	return len(recs)
}

func adjustmentStatus(t *testing.T, app core.App, companyID string, publicID int64) string {
	t.Helper()
	rec, err := app.FindFirstRecordByFilter(ledger.CollectionStockAdjustments, "company = {:company} && public_id = {:id}", dbx.Params{
		"company": companyID, "id": publicID,
	})
	if err != nil {
		t.Fatal(err)
	}
	return rec.GetString("status")
}

func assertInventoryIntegrity(t *testing.T, env *accountEnv) {
	t.Helper()
	integrity, err := ledger.CheckIntegrity(context.Background(), env.app, env.company.Id)
	if err != nil || !integrity.OK {
		t.Fatalf("integrity = %+v, err=%v", integrity, err)
	}
	report, err := audit.Verify(env.app, env.company.Id)
	if err != nil || !report.OK || report.CheckedRows == 0 {
		t.Fatalf("audit = %+v, err=%v", report, err)
	}
}

func TestInventoryBundleComponentsPostAgainstStock(t *testing.T) {
	env := newAccountEnv(t)
	svc := ledger.NewService(env.app, env.access)
	ctx := context.Background()
	env.company.Set("inventory_costing_method", "fifo")
	if err := env.app.Save(env.company); err != nil {
		t.Fatal(err)
	}
	asset := env.insertAccount(t, env.company, 9401400, "1400", "Inventory Asset", "asset", "inventory", "debit", true)
	income := env.insertAccount(t, env.company, 9404000, "4000", "Sales", "income", "income", "credit", false)
	stock := mustInventoryItem(t, svc, env, asset)
	service, err := svc.SaveItem(ctx, env.actor, env.company.Id, ledger.ItemInput{Name: "Service", Type: "service", Active: true})
	if err != nil {
		t.Fatal(err)
	}
	components := []ledger.ItemComponentInput{{ItemID: stock.ID, Quantity: "2.50"}, {ItemID: service.ID, Quantity: "1"}}
	input := ledger.ItemInput{Name: "Bundle", Type: "bundle", Active: true, IncomeAccountID: publicID(t, income), Components: &components}
	bundle, err := svc.SaveItem(ctx, env.actor, env.company.Id, input)
	if err != nil || len(bundle.Components) != 2 || bundle.Components[0].Quantity != "2.5" || !bundle.Components[0].TrackInventory || bundle.Components[1].ItemID != service.ID {
		t.Fatalf("bundle = %+v, err=%v", bundle, err)
	}

	contact := insertTaxContact(t, env, env.company, 9400001, "Bundle Buyer", true, false)
	// The bundle request extends the item issue asserted by Laravel's
	// tests/Feature/Inventory/InvoicePostsCogsTest.php.
	cogs := env.insertAccount(t, env.company, 9405000, "5000", "COGS", "expense", "cost_of_goods_sold", "debit", true)
	env.insertAccount(t, env.company, 9401200, "1200", "Accounts Receivable", "asset", "accounts_receivable", "debit", true)
	seedSaleStock(t, svc, env, stock.ID, publicID(t, cogs))
	draft, err := svc.SaveInvoice(ctx, env.actor, env.company.Id, ledger.InvoiceInput{
		ContactID: contact.GetInt64("public_id"), InvoiceDate: "2026-11-03",
		Lines: []ledger.DocumentLineInput{{ItemID: bundle.ID, Quantity: "3", UnitPriceCents: 10000}},
	})
	if err != nil {
		t.Fatal(err)
	}
	posted, err := svc.PostInvoice(ctx, env.actor, env.company.Id, draft.ID)
	if err != nil {
		t.Fatal(err)
	}
	lines := journalLines(t, env, journalByPublicID(t, env, posted.JournalEntryID).Id)
	assertJournalLeg(t, lines, cogs.Id, 1250, 0)
	assertJournalLeg(t, lines, asset.Id, 0, 1250)
	assertSaleInventory(t, svc, env, "2.5", 750, "2026-11-03")
	input.ID, input.ExpectedUpdated = bundle.ID, bundle.Updated
	components[0].ItemID = bundle.ID
	if _, err := svc.SaveItem(ctx, env.actor, env.company.Id, input); !errors.Is(err, ledger.ErrInvalidInventory) {
		t.Fatalf("recursive bundle: %v", err)
	}
	native := itemByPublicID(t, env.app, env.company.Id, bundle.ID)
	retained, err := ledger.LoadItemComponents(env.app, env.company.Id, native.Id)
	if err != nil || len(retained) != 2 || retained[0].ItemID != stock.ID {
		t.Fatalf("components after rejected edit: %+v, err=%v", retained, err)
	}
}

func TestCostingUsesFIFOReceiptOrderAndWeightedFractionalCost(t *testing.T) {
	env := newAccountEnv(t)
	svc := ledger.NewService(env.app, env.access)
	ctx := context.Background()
	asset := env.insertAccount(t, env.company, 9201400, "1400", "Inventory Asset", "asset", "inventory", "debit", true)
	offset := env.insertAccount(t, env.company, 9205000, "5000", "COGS", "expense", "cost_of_goods_sold", "debit", false)
	for _, method := range []string{"fifo", "weighted_average"} {
		t.Run(method, func(t *testing.T) {
			env.company.Set("inventory_costing_method", method)
			env.save(env.company, "costing method")
			item, err := svc.SaveItem(ctx, env.actor, env.company.Id, ledger.ItemInput{
				Type: "inventory", TrackInventory: true, Name: method, SKU: method,
				InventoryAssetAccountID: publicID(t, asset), COGSAccountID: publicID(t, offset), Active: true,
			})
			if err != nil {
				t.Fatal(err)
			}
			post := func(date, qty string, unit *int64) ledger.StockAdjustmentResult {
				t.Helper()
				draft, err := svc.CreateStockAdjustment(ctx, env.actor, env.company.Id, ledger.StockAdjustmentInput{
					AdjustmentDate: date, Reason: "recount",
					Lines: []ledger.StockAdjustmentLineInput{{ItemID: item.ID, QtyChange: qty, UnitCostCents: unit}},
				})
				if err != nil {
					t.Fatal(err)
				}
				result, err := svc.PostStockAdjustment(ctx, env.actor, env.company.Id, draft.ID, 0)
				if err != nil {
					t.Fatal(err)
				}
				return result
			}
			if method == "fifo" {
				post("2026-10-03", "0.5", inventoryCents(101))
				post("2026-10-02", "0.5", inventoryCents(105))
				if avg := itemByPublicID(t, env.app, env.company.Id, item.ID).GetInt64("avg_cost_cents"); avg != 103 {
					t.Fatalf("unrounded FIFO average = %d, want 103", avg)
				}
				out := post("2026-10-04", "-0.5", nil)
				if out.Lines[0].ValueCents != -51 {
					t.Fatalf("FIFO issued backdated layer first: %+v", out.Lines[0])
				}
				return
			}
			post("2026-10-03", "0.5", inventoryCents(101))
			// round(0.5 * 101) / 0.5 = 51 / 0.5 = 102 cents.
			if avg := itemByPublicID(t, env.app, env.company.Id, item.ID).GetInt64("avg_cost_cents"); avg != 102 {
				t.Fatalf("fractional weighted receipt average = %d, want 102", avg)
			}
			out := post("2026-10-04", "-0.5", nil)
			if out.Lines[0].ValueCents != -51 {
				t.Fatalf("weighted issue value: %+v", out.Lines[0])
			}
			if avg := itemByPublicID(t, env.app, env.company.Id, item.ID).GetInt64("avg_cost_cents"); avg != 102 {
				t.Fatalf("weighted average after stock reaches zero = %d, want 102", avg)
			}
		})
	}
}

func TestStockAdjustmentDimensionsSurvivePostingAndReversal(t *testing.T) {
	env := newAccountEnv(t)
	svc := ledger.NewService(env.app, env.access)
	ctx := context.Background()
	asset := env.insertAccount(t, env.company, 9201400, "1400", "Inventory Asset", "asset", "inventory", "debit", true)
	offset := env.insertAccount(t, env.company, 9205000, "5000", "COGS", "expense", "cost_of_goods_sold", "debit", false)
	item := mustInventoryItem(t, svc, env, asset)
	dimension := func(collection, company, name string, number int64) *core.Record {
		t.Helper()
		row := core.NewRecord(env.collection(collection))
		row.Set("company", company)
		row.Set("name", name)
		row.Set("public_id", number)
		row.Set("is_active", true)
		env.save(row, name)
		return row
	}
	class := dimension(ledger.CollectionClassifications, env.company.Id, "Warehouse", 261)
	location := dimension(ledger.CollectionLocations, env.company.Id, "Chicago", 263)
	foreign := env.createCompany("Unrelated", "unrelated-inventory-dimensions", true)
	dimension(ledger.CollectionClassifications, foreign.Id, "Foreign class", 264)
	input := ledger.StockAdjustmentInput{
		AdjustmentDate: "2026-10-01", Reason: "write_off",
		Lines: []ledger.StockAdjustmentLineInput{
			{ItemID: item.ID, QtyChange: "2", UnitCostCents: inventoryCents(100), ClassID: 264, LocationID: 263},
			{ItemID: item.ID, QtyChange: "3", UnitCostCents: inventoryCents(100)},
		},
	}
	if _, err := svc.CreateStockAdjustment(ctx, env.actor, env.company.Id, input); !errors.Is(err, ledger.ErrInvalidInventory) {
		t.Fatalf("foreign dimension error = %v", err)
	}
	input.Lines[0].ClassID = 261
	draft, err := svc.CreateStockAdjustment(ctx, env.actor, env.company.Id, input)
	if err != nil {
		t.Fatal(err)
	}
	if draft.Reason != "write_off" || draft.Lines[0].ClassID != 261 || draft.Lines[0].LocationID != 263 {
		t.Fatalf("draft line did not round-trip: %+v", draft)
	}
	posted, err := svc.PostStockAdjustment(ctx, env.actor, env.company.Id, draft.ID, publicID(t, offset))
	if err != nil {
		t.Fatal(err)
	}
	journal, err := env.app.FindFirstRecordByFilter(ledger.CollectionJournalEntries, "company = {:company} && public_id = {:id}",
		dbx.Params{"company": env.company.Id, "id": posted.JournalEntryID})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(journal.GetString("memo"), "Write-off") {
		t.Fatalf("adjustment memo = %q", journal.GetString("memo"))
	}
	checkLines := func(journalID string) {
		t.Helper()
		lines, err := env.app.FindRecordsByFilter(ledger.CollectionJournalLines, "company = {:company} && journal_entry = {:id}",
			"", 0, 0, dbx.Params{"company": env.company.Id, "id": journalID})
		if err != nil {
			t.Fatal(err)
		}
		tagged := 0
		for _, line := range lines {
			if line.GetString("class") == class.Id && line.GetString("location") == location.Id {
				tagged++
			}
		}
		if len(lines) != 4 || tagged != 2 {
			t.Fatalf("journal lines = %d, tagged = %d, want 4 and 2", len(lines), tagged)
		}
	}
	checkLines(journal.Id)
	if _, err := svc.VoidStockAdjustment(ctx, env.actor, env.company.Id, draft.ID); err != nil {
		t.Fatal(err)
	}
	reloaded, err := env.app.FindRecordById(ledger.CollectionJournalEntries, journal.Id)
	if err != nil {
		t.Fatal(err)
	}
	checkLines(reloaded.GetString("reversed_by_entry"))
}

// TestStockAdjustmentUsesTheCompanyCOGSDefault: with no account on the item and
// none chosen, the company's default comes before the system account.
func TestStockAdjustmentUsesTheCompanyCOGSDefault(t *testing.T) {
	env := newAccountEnv(t)
	svc := ledger.NewService(env.app, env.access)
	ctx := context.Background()
	asset := env.insertAccount(t, env.company, 9201400, "1400", "Inventory Asset", "asset", "inventory", "debit", true)
	system := env.insertAccount(t, env.company, 9205000, "5000", "COGS", "expense", "cost_of_goods_sold", "debit", true)
	chosen := env.insertAccount(t, env.company, 9205100, "5100", "Shrinkage", "expense", "cost_of_goods_sold", "debit", false)
	company, err := env.app.FindRecordById("companies", env.company.Id)
	if err != nil {
		t.Fatal(err)
	}
	company.Set("default_cogs_account", chosen.Id)
	if err := env.app.Save(company); err != nil {
		t.Fatal(err)
	}
	item := mustInventoryItem(t, svc, env, asset)
	draft, err := svc.CreateStockAdjustment(ctx, env.actor, env.company.Id, ledger.StockAdjustmentInput{
		AdjustmentDate: "2026-10-01", Reason: "recount",
		Lines: []ledger.StockAdjustmentLineInput{{ItemID: item.ID, QtyChange: "2", UnitCostCents: inventoryCents(100)}},
	})
	if err != nil {
		t.Fatal(err)
	}
	posted, err := svc.PostStockAdjustment(ctx, env.actor, env.company.Id, draft.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	for account, want := range map[string]int{chosen.Id: 1, system.Id: 0} {
		count, err := env.app.CountRecords(ledger.CollectionJournalLines, dbx.HashExp{"company": env.company.Id, "account": account})
		if err != nil || int(count) != want {
			t.Fatalf("entry %d: lines on %s = %d, want %d (%v)", posted.JournalEntryID, account, count, want, err)
		}
	}
}
