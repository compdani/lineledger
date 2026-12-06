package ledger

import (
	"context"
	"database/sql"
	"errors"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
)

type AssetSourcePrefill struct {
	SourceType     string `json:"source_type"`
	SourceID       int64  `json:"source_id"`
	Name           string `json:"name"`
	Description    string `json:"description"`
	AssetAccountID int64  `json:"asset_account_id"`
	AcquiredDate   string `json:"acquired_date"`
	CostCents      Cents  `json:"cost_cents"`
}

func ResolveAssetSource(ctx context.Context, app core.App, company, lineType string, id int64) (AssetSourcePrefill, error) {
	var source AssetSourcePrefill
	var lines, parents, relation, date, description, cost, name string
	switch lineType {
	case "bill_line":
		lines, parents, relation, date = "bill_lines", "bills", "bill", "bill_date"
		description, cost, name = "l.description", "l.line_subtotal_cents", "COALESCE(NULLIF(l.description, ''), p.vendor_reference)"
		source.SourceType = "bill"
	case "cheque_line":
		lines, parents, relation, date = "cheque_lines", "cheques", "cheque", "cheque_date"
		description, cost, name = "l.description", "l.amount_cents", "COALESCE(NULLIF(l.description, ''), p.payee_name)"
		source.SourceType = "cheque"
	case "journal_line":
		lines, parents, relation, date = "journal_lines", "journal_entries", "journal_entry", "entry_date"
		description, cost, name = "l.memo", "l.debit_cents", "l.memo"
		source.SourceType = "journal_entry"
	default:
		return AssetSourcePrefill{}, ErrDocumentNotFound
	}
	parentFilter := ""
	if lineType != "journal_line" {
		parentFilter = " AND p.deleted_at = ''"
	}
	var row struct {
		SourceID    int64  `db:"source_id"`
		Name        string `db:"name"`
		Description string `db:"description"`
		AccountID   int64  `db:"account_id"`
		Date        string `db:"acquired_date"`
		Cost        int64  `db:"cost_cents"`
	}
	err := app.DB().NewQuery(`SELECT CAST(p.public_id AS INTEGER) AS source_id, ` + name + ` AS name,
		` + description + ` AS description, CAST(a.public_id AS INTEGER) AS account_id, p.` + date + ` AS acquired_date,
		CAST(` + cost + ` AS INTEGER) AS cost_cents
		FROM ` + lines + ` l JOIN ` + parents + ` p ON p.id = l.` + relation + ` AND p.company = l.company
		JOIN accounts a ON a.id = l.account AND a.company = l.company
		WHERE l.company = {:company} AND l.public_id = {:id}
			AND a.subtype = 'fixed_asset' AND a.deleted_at = ''` + parentFilter).
		Bind(dbx.Params{"company": company, "id": id}).WithContext(ctx).One(&row)
	if errors.Is(err, sql.ErrNoRows) {
		return AssetSourcePrefill{}, ErrDocumentNotFound
	}
	if err != nil {
		return AssetSourcePrefill{}, err
	}
	source.SourceID = row.SourceID
	source.Name = row.Name
	source.Description = row.Description
	source.AssetAccountID = row.AccountID
	source.AcquiredDate = row.Date
	source.CostCents = Cents(row.Cost)
	return source, nil
}
