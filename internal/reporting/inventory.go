package reporting

import (
	"context"
	"strconv"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/ledger"
)

func InventoryStockStatus(ctx context.Context, app core.App, tenant *access.AuthorizedTenant, _ Parameters) ([]Table, error) {
	var items []struct {
		ID       int64        `db:"item_id"`
		Name     string       `db:"name"`
		SKU      string       `db:"sku"`
		Quantity float64      `db:"quantity"`
		Reorder  *float64     `db:"reorder"`
		UnitCost ledger.Cents `db:"cost"`
	}
	err := app.DB().NewQuery(`
		SELECT public_id AS item_id, name, sku, CAST(qty_on_hand AS REAL) AS quantity,
			CAST(NULLIF(reorder_point, '') AS REAL) AS reorder, CAST(avg_cost_cents AS INTEGER) AS cost
		FROM items
		WHERE company = {:company} AND track_inventory = TRUE AND deleted_at = ''
		ORDER BY name, public_id`).Bind(dbx.Params{"company": tenant.Company.Id}).WithContext(ctx).All(&items)
	if err != nil {
		return nil, err
	}
	table := newTable("stock", Column{"name", "Item", Text}, Column{"sku", "SKU", Text}, Column{"qty_on_hand", "On Hand", Decimal},
		Column{"reorder_point", "Reorder Point", Decimal}, Column{"unit_cost_cents", "Unit Cost", Cents}, Column{"below_reorder", "Below Reorder", Boolean})
	for _, item := range items {
		var reorder any
		below := item.Reorder != nil && item.Quantity <= *item.Reorder
		if item.Reorder != nil {
			reorder = *item.Reorder
		}
		table.Rows = append(table.Rows, Row{Values: map[string]any{
			"item_id": item.ID, "name": item.Name, "sku": nullableText(item.SKU), "qty_on_hand": item.Quantity,
			"reorder_point": reorder, "unit_cost_cents": item.UnitCost, "below_reorder": below,
		}, Drills: map[string]Drill{"name": companyDrill(tenant.Company.GetString("slug"),
			"/inventory/items/"+strconv.FormatInt(item.ID, 10)+"/stock-history", nil)}})
	}
	return []Table{table}, nil
}
