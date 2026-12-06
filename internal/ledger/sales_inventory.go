package ledger

import (
	"fmt"
	"math/big"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
)

type saleStockLine struct {
	item   *core.Record
	qty    int64
	lineID string
}

func saleStockLines(app core.App, company string, lines []*core.Record) ([]saleStockLine, error) {
	var stock []saleStockLine
	for _, line := range lines {
		itemID := line.GetString("item")
		if itemID == "" {
			continue
		}
		item, err := app.FindRecordById(CollectionItems, itemID)
		if err != nil || item.GetString("company") != company {
			return nil, fmt.Errorf("%w: sale item is unavailable", ErrInvalidDocument)
		}
		qty, err := parseQtyMicros(line.GetString("quantity"))
		if err != nil {
			return nil, err
		}
		if qty <= 0 {
			continue
		}
		if item.GetBool("track_inventory") {
			stock = append(stock, saleStockLine{item: item, qty: qty, lineID: line.Id})
		}
		if item.GetString("type") != "bundle" {
			continue
		}
		components, err := app.FindRecordsByFilter(itemComponentsCollection,
			"company = {:company} && item = {:item}", "line_order", 0, 0,
			dbx.Params{"company": company, "item": item.Id})
		if err != nil {
			return nil, err
		}
		for _, component := range components {
			child, err := app.FindRecordById(CollectionItems, component.GetString("component_item"))
			if err != nil || child.GetString("company") != company {
				return nil, fmt.Errorf("%w: bundle component is unavailable", ErrInvalidDocument)
			}
			if !child.GetBool("track_inventory") {
				continue
			}
			ratio, err := parseQtyMicros(component.GetString("quantity"))
			if err != nil {
				return nil, err
			}
			count, err := roundDivHalfAway(new(big.Int).Mul(big.NewInt(qty), big.NewInt(ratio)), inventoryQtyScale)
			if err != nil {
				return nil, err
			}
			if count > 0 {
				stock = append(stock, saleStockLine{item: child, qty: count, lineID: line.Id})
			}
		}
	}
	return stock, nil
}

func saleStockJournalLines(app core.App, book *accountBook, company *core.Record, date DateOnly, kind, source, notes string, lines []*core.Record) ([]subledgerJournalLine, error) {
	returning := kind == "credit_memo"
	stock, err := saleStockLines(app, company.Id, lines)
	if err != nil || len(stock) == 0 {
		return nil, err
	}
	method, err := companyCostingMethod(company)
	if err != nil {
		return nil, err
	}
	if !returning {
		required := make(map[string]int64)
		for _, line := range stock {
			required[line.item.Id], err = addSafe(required[line.item.Id], line.qty)
			if err != nil {
				return nil, err
			}
		}
		for _, line := range stock {
			available, err := parseQtyMicros(blankQty(line.item.GetString("qty_on_hand")))
			if err != nil {
				return nil, err
			}
			if request := required[line.item.Id]; request > available {
				requested, _ := formatQtyMicros(request)
				onHand, _ := formatQtyMicros(available)
				sku := line.item.GetString("sku")
				if sku == "" {
					sku = "—"
				}
				return nil, fmt.Errorf("%w: Insufficient stock for %s (SKU %s): requested %s, on hand %s.",
					ErrInsufficientStock, line.item.GetString("name"), sku, requested, onHand)
			}
		}
	}

	type accountPair struct{ cogs, inventory string }
	type costGroup struct {
		cogs, inventory *core.Record
		value           int64
	}
	var groups []costGroup
	indices := make(map[accountPair]int)
	for _, line := range stock {
		item, err := app.FindRecordById(CollectionItems, line.item.Id)
		if err != nil {
			return nil, err
		}
		inventory, err := resolveInventoryAssetAccount(app, company.Id, item)
		if err != nil {
			return nil, err
		}
		cogsID := item.GetString("cogs_account")
		if cogsID == "" {
			cogsID = company.GetString("default_cogs_account")
		}
		cogs := book.byID[cogsID]
		if cogsID == "" {
			cogs = book.systemBySubtype("cost_of_goods_sold")
		}
		if cogs == nil || !cogs.GetBool("is_active") || accountDeleted(cogs) {
			return nil, fmt.Errorf("%w: item %s has no active cost of goods sold account", ErrInvalidInventory, item.GetString("name"))
		}
		var value int64
		details := stockMovementDetails{line: line.lineID, notes: notes}
		if returning {
			unit, err := saleReturnUnitCost(app, item)
			if err != nil {
				return nil, err
			}
			value, err = applyInboundStockForSource(app, company.Id, item, method, string(date), kind, source, line.qty, unit, details)
			if err != nil {
				return nil, err
			}
		} else {
			value, err = applyOutboundStockForSource(app, company.Id, item, method, string(date), kind, source, line.qty, details)
			if err != nil {
				return nil, err
			}
		}
		key := accountPair{cogs.Id, inventory.Id}
		index, exists := indices[key]
		if !exists {
			index = len(groups)
			indices[key] = index
			groups = append(groups, costGroup{cogs: cogs, inventory: inventory})
		}
		groups[index].value, err = addSafe(groups[index].value, value)
		if err != nil {
			return nil, err
		}
	}
	var journal []subledgerJournalLine
	for _, group := range groups {
		switch {
		case group.value < 0:
			journal = append(journal, subledgerJournalLine{account: group.cogs, debit: -group.value, memo: "COGS"},
				subledgerJournalLine{account: group.inventory, credit: -group.value, memo: "Inventory consumed"})
		case group.value > 0:
			journal = append(journal, subledgerJournalLine{account: group.inventory, debit: group.value, memo: "Inventory returned"},
				subledgerJournalLine{account: group.cogs, credit: group.value, memo: "COGS returned"})
		}
	}
	return journal, nil
}

func saleReturnUnitCost(app core.App, item *core.Record) (int64, error) {
	qty, err := parseQtyMicros(blankQty(item.GetString("qty_on_hand")))
	if err != nil {
		return 0, err
	}
	if qty > 0 {
		return item.GetInt64("avg_cost_cents"), nil
	}
	// A fully sold item has no on-hand average. Use its last live issue cost.
	var issues []*core.Record
	err = app.RecordQuery(CollectionStockMovements).Where(dbx.NewExp(`
		company = {:company} AND item = {:item} AND movement_type = 'out'
		AND NOT EXISTS (
			SELECT 1 FROM stock_movements reversal
			WHERE reversal.reversal_of_movement = stock_movements.id
		)
	`, dbx.Params{"company": item.GetString("company"), "item": item.Id})).
		OrderBy("public_id DESC").Limit(1).All(&issues)
	if err != nil || len(issues) == 0 {
		return 0, err
	}
	return issues[0].GetInt64("unit_cost_cents"), nil
}

func reverseSaleStock(app core.App, company *core.Record, kind, source, date string) error {
	method, err := companyCostingMethod(company)
	if err != nil {
		return err
	}
	return reverseStockForSource(app, company.Id, method, kind, source, date, "")
}
