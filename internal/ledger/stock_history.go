package ledger

import (
	"context"
	"fmt"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
)

type StockMovementView struct {
	ID             int64  `json:"id"`
	Date           string `json:"movement_date"`
	Kind           string `json:"movement_type"`
	SourceKind     string `json:"source_kind"`
	SourceID       string `json:"source_id"`
	Notes          string `json:"notes"`
	JournalEntryID int64  `json:"journal_entry_id,omitempty"`
	Quantity       string `json:"qty_change"`
	QuantityAfter  string `json:"qty_after"`
	UnitCost       int64  `json:"unit_cost_cents"`
	Value          int64  `json:"value_cents"`
	ValueAfter     int64  `json:"value_after_cents"`
}

func (s *Service) StockHistory(ctx context.Context, actor *access.Principal, company string, itemID int64, from, through string) ([]StockMovementView, error) {
	if from != "" {
		if _, err := ParseDateOnly(from); err != nil {
			return nil, ErrInvalidDate
		}
	}
	if _, err := ParseDateOnly(through); err != nil || (from != "" && through < from) {
		return nil, ErrInvalidDate
	}
	result := make([]StockMovementView, 0)
	err := s.runInventoryTx(ctx, "stock history", func(tx core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(tx, actor, company, inventoryValuationAuthOptions)
		if err != nil {
			return err
		}
		item, err := findCompanyItem(tx, tenant.Company.Id, itemID)
		if err != nil {
			return err
		}
		if item == nil {
			return ErrItemNotFound
		}
		movements, err := stockMovementsThrough(tx, company, item.Id, through)
		if err != nil {
			return err
		}
		result = result[:0]
		var runningQty, runningValue int64
		for _, row := range movements {
			qty, err := parseQtyMicros(row.GetString("qty_change"))
			if err != nil {
				return err
			}
			runningQty += qty
			quantityAfter, err := formatQtyMicros(runningQty)
			if err != nil {
				return err
			}
			value := row.GetInt64("value_cents")
			runningValue, err = addSafe(runningValue, value)
			if err != nil {
				return err
			}
			day := row.GetString("movement_date")
			if day >= from {
				result = append(result, StockMovementView{
					ID: row.GetInt64("public_id"), Date: day, Kind: row.GetString("movement_type"),
					Notes: row.GetString("notes"), JournalEntryID: companyStockJournalPublicID(tx, company, row.GetString("journal_entry")),
					SourceKind: row.GetString("source_kind"), SourceID: row.GetString("source_id"),
					Quantity: row.GetString("qty_change"), QuantityAfter: quantityAfter,
					UnitCost: row.GetInt64("unit_cost_cents"), Value: value, ValueAfter: runningValue,
				})
			}
		}
		return nil
	})
	return result, err
}

func stockMovementsThrough(tx core.App, company, item, through string) ([]*core.Record, error) {
	return tx.FindRecordsByFilter(CollectionStockMovements,
		"company = {:company} && item = {:item} && movement_date <= {:through}",
		"movement_date,sequence_order,public_id", 0, 0,
		dbx.Params{"company": company, "item": item, "through": through})
}

func valuationThrough(tx core.App, company, item, through string, moves []*core.Record) (value, quantity int64, layers []InventoryLayerView, err error) {
	byLayer := make(map[string]int64)
	for _, move := range moves {
		qty, err := parseQtyMicros(move.GetString("qty_change"))
		if err != nil {
			return 0, 0, nil, err
		}
		quantity += qty
		if _, err := formatQtyMicros(quantity); err != nil {
			return 0, 0, nil, err
		}
		byLayer[move.GetString("stock_layer")] += qty
		value, err = addSafe(value, move.GetInt64("value_cents"))
		if err != nil {
			return 0, 0, nil, err
		}
	}
	layers = make([]InventoryLayerView, 0, len(byLayer))
	records, err := tx.FindRecordsByFilter(CollectionStockLayers, "company = {:company} && item = {:item} && layer_date <= {:through}",
		"layer_date,sequence_order,public_id", 0, 0, dbx.Params{"company": company, "item": item, "through": through})
	if err != nil {
		return 0, 0, nil, err
	}
	for _, row := range records {
		remaining := byLayer[row.Id]
		if remaining <= 0 {
			continue
		}
		text, err := formatQtyMicros(remaining)
		if err != nil {
			return 0, 0, nil, err
		}
		layers = append(layers, InventoryLayerView{
			ID: row.GetInt64("public_id"), LayerDate: row.GetString("layer_date"), QtyInitial: row.GetString("qty_initial"),
			QtyRemaining: text, UnitCostCents: row.GetInt64("unit_cost_cents"), SequenceOrder: row.GetInt64("sequence_order"),
		})
	}
	if quantity < 0 {
		return 0, 0, nil, fmt.Errorf("%w: negative stock at %s", ErrInventoryConflict, through)
	}
	return value, quantity, layers, nil
}

func companyStockJournalPublicID(app core.App, company, journalID string) int64 {
	if journalID == "" {
		return 0
	}
	record, err := app.FindFirstRecordByFilter(CollectionJournalEntries, "id = {:id} && company = {:company}",
		dbx.Params{"id": journalID, "company": company})
	if err != nil {
		return 0
	}
	return record.GetInt64("public_id")
}
