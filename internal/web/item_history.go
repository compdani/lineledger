package web

import (
	"net/http"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/ledger"
)

type itemHistoryRow struct {
	ID             int64  `db:"id" json:"id"`
	Date           string `db:"movement_date" json:"movement_date"`
	Source         string `db:"source" json:"source"`
	SourceID       int64  `db:"source_id" json:"source_id"`
	Quantity       string `db:"qty_change" json:"qty_change"`
	UnitCost       int64  `db:"unit_cost_cents" json:"unit_cost_cents"`
	Value          int64  `db:"value_cents" json:"value_cents"`
	Notes          string `db:"notes" json:"notes"`
	JournalEntryID int64  `db:"journal_entry_id" json:"journal_entry_id,omitempty"`
	Reversal       bool   `db:"reversal" json:"reversal"`
}

func pagedItemHistory(e *core.RequestEvent, tenant *access.AuthorizedTenant, id int64) error {
	const size = 50
	page := parseListPage(e.Request.URL.Query())
	page.PerPage, page.Limit, page.Offset = size, size, (page.Page-1)*size
	items := make([]itemHistoryRow, 0, size)
	var total int64
	err := e.App.RunInTransaction(func(tx core.App) error {
		item, err := tx.FindFirstRecordByFilter(ledger.CollectionItems,
			"company = {:company} && public_id = {:id} && deleted_at = ''",
			dbx.Params{"company": tenant.Company.Id, "id": id})
		if isSQLNoRows(err) {
			return ledger.ErrItemNotFound
		}
		if err != nil {
			return err
		}
		params := dbx.Params{"company": tenant.Company.Id, "item": item.Id, "limit": page.Limit, "offset": page.Offset}
		ctx := e.Request.Context()
		if err := tx.DB().NewQuery(`
			SELECT COUNT(*) FROM stock_movements WHERE company = {:company} AND item = {:item}
		`).Bind(params).WithContext(ctx).Row(&total); err != nil {
			return err
		}
		return tx.DB().NewQuery(`
			SELECT m.public_id AS id, m.movement_date, m.qty_change, m.unit_cost_cents, m.value_cents,
				CASE m.source_kind
					WHEN 'stock_adjustment' THEN 'StockAdjustment'
					WHEN 'bill' THEN CASE WHEN b.bill_type = 'employee_reimbursement' THEN 'Reimbursement' ELSE 'Bill' END
					WHEN 'invoice' THEN 'Invoice'
					WHEN 'credit_memo' THEN 'CreditMemo'
					WHEN 'sales_receipt' THEN 'SalesReceipt'
					ELSE COALESCE(NULLIF(m.source_kind, ''), 'Manual')
				END AS source,
				COALESCE(adj.public_id, b.public_id, i.public_id, c.public_id, sale.public_id, 0) AS source_id,
				m.notes, COALESCE(j.public_id, 0) AS journal_entry_id,
				m.reversal_of_movement != '' AS reversal
			FROM stock_movements m
			LEFT JOIN stock_adjustments adj ON m.source_kind = 'stock_adjustment' AND adj.id = m.source_id AND adj.company = m.company
			LEFT JOIN bills b ON m.source_kind = 'bill' AND b.id = m.source_id AND b.company = m.company
			LEFT JOIN invoices i ON m.source_kind = 'invoice' AND i.id = m.source_id AND i.company = m.company
			LEFT JOIN credit_memos c ON m.source_kind = 'credit_memo' AND c.id = m.source_id AND c.company = m.company
			LEFT JOIN sales_receipts sale ON m.source_kind = 'sales_receipt' AND sale.id = m.source_id AND sale.company = m.company
			LEFT JOIN journal_entries j ON j.id = m.journal_entry AND j.company = m.company
			WHERE m.company = {:company} AND m.item = {:item}
			ORDER BY m.movement_date DESC, m.public_id DESC LIMIT {:limit} OFFSET {:offset}
		`).Bind(params).WithContext(ctx).All(&items)
	})
	if err != nil {
		return inventoryAPIError(e, err)
	}
	return e.JSON(http.StatusOK, map[string]any{"items": items, "meta": paginationMeta(page, total)})
}
