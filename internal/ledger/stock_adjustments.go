package ledger

import (
	"context"
	"fmt"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
)

func stockAdjustmentWriteAuth(actor *access.Principal) access.CompanyAuthOptions {
	options := inventoryWriteAuthOptions
	if actor != nil && actor.Kind == access.ActorAPIKey {
		options.RequiredScopes = []string{"stock-adjustments:write"}
	}
	return options
}

// ReadStockAdjustment projects the full draft or posted document after the
// caller has authorized access to the record's tenant.
func ReadStockAdjustment(app core.App, record *core.Record) (StockAdjustmentResult, error) {
	return loadStockAdjustmentResult(app, record.GetString("company"), record)
}

func (s *Service) DeleteDraftStockAdjustment(ctx context.Context, actor *access.Principal, company string, id int64) error {
	return s.runInventoryTx(ctx, "delete stock adjustment", func(tx core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(tx, actor, company, stockAdjustmentWriteAuth(actor))
		if err != nil {
			return err
		}
		record, err := findCompanyAdjustment(tx, company, id)
		if err != nil {
			return err
		}
		if record == nil {
			return ErrItemNotFound
		}
		if record.GetString("status") != "draft" {
			return fmt.Errorf("%w: only a draft stock adjustment can be deleted", ErrInventoryConflict)
		}
		if _, err := tx.DB().NewQuery("DELETE FROM stock_adjustment_lines WHERE company = {:company} AND stock_adjustment = {:id}").
			Bind(dbx.Params{"company": company, "id": record.Id}).Execute(); err != nil {
			return err
		}
		if err := writeDocumentAuditRow(tx, tenant, time.Now().UTC(), "stock_adjustment.deleted", auditResourceStockAdjustment, record.Id,
			map[string]any{"adjustment_no": record.GetString("adjustment_no")}); err != nil {
			return err
		}
		return tx.Delete(record)
	})
}

func stockAdjustmentOffset(book *accountBook, company, item, adjustment *core.Record) *core.Record {
	if adjustment.GetString("reason") == "opening_balance" {
		return book.openingBalanceEquity()
	}
	if id := item.GetString("cogs_account"); id != "" {
		return book.byID[id]
	}
	if id := company.GetString("default_cogs_account"); id != "" {
		return book.byID[id]
	}
	return book.systemBySubtype("cost_of_goods_sold")
}
