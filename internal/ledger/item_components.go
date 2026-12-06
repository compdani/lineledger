package ledger

import (
	"fmt"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
)

const itemComponentsCollection = "item_components"

type ItemComponentInput struct {
	ItemID   int64  `json:"component_item_id"`
	Quantity string `json:"quantity"`
}

type ItemComponent struct {
	ItemComponentInput
	Name           string `json:"name"`
	TrackInventory bool   `json:"track_inventory"`
}

func LoadItemComponents(app core.App, company, item string) ([]ItemComponent, error) {
	rows := make([]struct {
		ID       int64  `db:"public_id"`
		Name     string `db:"name"`
		Tracks   bool   `db:"track_inventory"`
		Quantity string `db:"quantity"`
	}, 0)
	err := app.DB().NewQuery(`
		SELECT child.public_id, child.name, child.track_inventory, c.quantity
		FROM item_components c
		JOIN items child ON child.id = c.component_item AND child.company = c.company
		WHERE c.company = {:company} AND c.item = {:item}
		ORDER BY c.line_order
	`).Bind(dbx.Params{"company": company, "item": item}).All(&rows)
	if err != nil {
		return nil, err
	}
	items := make([]ItemComponent, 0, len(rows))
	for _, row := range rows {
		items = append(items, ItemComponent{ItemComponentInput{row.ID, row.Quantity}, row.Name, row.Tracks})
	}
	return items, nil
}

func replaceItemComponents(tx core.App, item *core.Record, inputs *[]ItemComponentInput) error {
	bundle := item.GetString("type") == "bundle"
	if bundle && inputs == nil {
		return nil
	}
	if !bundle && inputs != nil && len(*inputs) != 0 {
		return fmt.Errorf("%w: only bundles can have components", ErrInvalidInventory)
	}
	company := item.GetString("company")
	if _, err := tx.DB().NewQuery("DELETE FROM item_components WHERE company = {:company} AND item = {:item}").
		Bind(dbx.Params{"company": company, "item": item.Id}).Execute(); err != nil {
		return err
	}
	if !bundle {
		return nil
	}
	if len(*inputs) == 0 || len(*inputs) > 1000 {
		return fmt.Errorf("%w: select between one and 1000 bundle components", ErrInvalidInventory)
	}
	col, err := tx.FindCollectionByNameOrId(itemComponentsCollection)
	if err != nil {
		return err
	}
	for index, input := range *inputs {
		child, err := findCompanyItem(tx, company, input.ItemID)
		if err != nil {
			return err
		}
		if child == nil || child.Id == item.Id || !child.GetBool("is_active") || child.GetString("type") == "bundle" {
			return fmt.Errorf("%w: select an active non-bundle item for component %d", ErrInvalidInventory, index+1)
		}
		quantity, err := parseQtyMicros(input.Quantity)
		if err != nil || quantity < 0 || quantity > 999999999999 {
			return fmt.Errorf("%w: invalid quantity for component %d", ErrInvalidInventory, index+1)
		}
		text, err := formatQtyMicros(quantity)
		if err != nil {
			return err
		}
		record := core.NewRecord(col)
		record.Set("company", company)
		record.Set("item", item.Id)
		record.Set("component_item", child.Id)
		record.Set("quantity", text)
		record.Set("line_order", index)
		if err := tx.Save(record); err != nil {
			return err
		}
	}
	return nil
}
