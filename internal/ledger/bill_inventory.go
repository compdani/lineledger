package ledger

import (
	"fmt"
	"math/big"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
)

// billStockReceiptsInTx records one inbound stock layer per tracked-item bill
// line, matching Laravel BillPoster::writeStockReceipts: the receipt unit cost
// is (line subtotal + non-recoverable tax) divided by the quantity, converted
// to home cents at the bill's locked rate for a foreign bill.
func billStockReceiptsInTx(
	txApp core.App,
	company *core.Record,
	book *accountBook,
	bill *core.Record,
	lineRecs []*core.Record,
	plan billPostingPlan,
	journalID string,
) error {
	method, err := companyCostingMethod(company)
	if err != nil {
		return err
	}
	for _, lr := range lineRecs {
		itemID := lr.GetString("item")
		if itemID == "" {
			continue
		}
		item, err := txApp.FindRecordById(CollectionItems, itemID)
		if err != nil || item.GetString("company") != company.Id {
			return fmt.Errorf("%w: bill item is unavailable", ErrInvalidDocument)
		}
		if !item.GetBool("track_inventory") {
			continue
		}
		qty, err := parseQtyMicros(lr.GetString("quantity"))
		if err != nil || qty <= 0 {
			continue
		}
		base := lr.GetInt64("line_subtotal_cents")
		grossUp, _, err := billLineTaxLegs(txApp, book, company, lr)
		if err != nil {
			return err
		}
		base += int64(grossUp)
		if plan.isForeign {
			converted, err := Cents(base).MultiplyDecimal(plan.fxRate, RoundHalfAwayFromZero)
			if err != nil {
				return fmt.Errorf("%w: bill stock cost conversion: %v", ErrAmountRange, err)
			}
			base = int64(converted)
		}
		unitCost, err := roundDivHalfAway(new(big.Int).Mul(big.NewInt(base), big.NewInt(inventoryQtyScale)), qty)
		if err != nil {
			return err
		}
		if _, err := applyInboundStockForSource(
			txApp, company.Id, item, method, bill.GetString("bill_date"), BillSourceKind, bill.Id, qty, unitCost,
			stockMovementDetails{line: lr.Id, journal: journalID, notes: "Bill " + bill.GetString("bill_no")},
		); err != nil {
			return err
		}
	}
	return nil
}

// reverseBillStockInTx reverses every live stock movement the bill created.
// It uses the same source marker the receipt wrote.
func reverseBillStockInTx(txApp core.App, company *core.Record, bill *core.Record) error {
	method, err := companyCostingMethod(company)
	if err != nil {
		return err
	}
	return reverseStockForSource(txApp, company.Id, method, BillSourceKind, bill.Id, "", "")
}
