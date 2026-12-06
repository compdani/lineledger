package reporting

import (
	"context"
	"net/url"
	"strconv"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/ledger"
)

type taxReportAgency struct {
	ID      int64  `db:"public_id"`
	Name    string `db:"name"`
	Account string `db:"account"`
	Label   string `db:"label"`
}

type taxReportLine struct {
	EntryID      int64        `db:"entry_id"`
	Date         string       `db:"entry_date"`
	Number       string       `db:"entry_no"`
	OriginNumber string       `db:"origin_no"`
	Source       string       `db:"kind"`
	SourceID     int64        `db:"source_id"`
	Effect       ledger.Cents `db:"effect"`
	Reversed     bool         `db:"is_reversal"`
	Remittance   bool         `db:"is_remittance"`
}

func SalesTax(ctx context.Context, app core.App, tenant *access.AuthorizedTenant, p Parameters) ([]Table, error) {
	var agencies []taxReportAgency
	err := app.DB().NewQuery(`
		SELECT agency.public_id, agency.name, a.id AS account, a.code || ' — ' || a.name AS label
		FROM tax_agencies agency
		JOIN accounts a ON a.id = agency.liability_account AND a.company = agency.company
		WHERE agency.company = {:company}
		ORDER BY agency.name, agency.public_id`).Bind(dbx.Params{"company": tenant.Company.Id}).WithContext(ctx).All(&agencies)
	if err != nil {
		return nil, err
	}
	table := newTable("agencies", Column{"agency", "Agency", Text}, Column{"payable_account", "Payable Account", Text},
		Column{"collected", "Tax Collected", Cents}, Column{"paid", "Tax Paid", Cents}, Column{"net", "Net Tax", Cents})
	detail := newTable("lines", Column{"entry_date", "Date", Date}, Column{"entry_no", "Entry #", Text}, Column{"document", "Document", Text},
		Column{"amount_cents", "Amount", Cents}, Column{"balance_effect_cents", "Balance Effect", Cents})
	var totalCollected, totalPaid, detailTotal ledger.Cents
	slug := tenant.Company.GetString("slug")
	found := false
	for _, agency := range agencies {
		lines, err := taxableLines(ctx, app, tenant.Company.Id, agency.Account, p)
		if err != nil {
			return nil, err
		}
		var collected, paid ledger.Cents
		agencyDetail := p.Agency == agency.ID && p.Bucket != ""
		found = found || p.Agency == agency.ID
		for _, line := range lines {
			bucket, amount := salesTaxBucket(line)
			switch bucket {
			case "collected":
				collected, err = collected.Add(amount)
			case "paid":
				paid, err = paid.Add(amount)
			}
			if err != nil {
				return nil, err
			}
			if agencyDetail && p.Bucket == bucket {
				detailTotal, err = detailTotal.Add(amount)
				if err != nil {
					return nil, err
				}
				detail.Rows = append(detail.Rows, Row{Values: map[string]any{
					"entry_date": line.Date, "entry_no": line.Number, "document": taxDocumentLabel(app, tenant.Company.Id, line),
					"amount_cents": amount, "balance_effect_cents": line.Effect,
				}, Drills: map[string]Drill{"entry_no": postedLine{EntryID: line.EntryID}.drill(slug)}})
			}
		}
		totalCollected, err = totalCollected.Add(collected)
		if err != nil {
			return nil, err
		}
		totalPaid, err = totalPaid.Add(paid)
		if err != nil {
			return nil, err
		}
		net, err := collected.Sub(paid)
		if err != nil {
			return nil, err
		}
		drills := make(map[string]Drill)
		for _, bucket := range []string{"collected", "paid"} {
			query := url.Values{"start": {p.Start}, "end": {p.End}, "agency": {strconv.FormatInt(agency.ID, 10)}, "bucket": {bucket}}
			drills[bucket] = companyDrill(slug, "/reports/sales-tax", query)
		}
		table.Rows = append(table.Rows, Row{Values: map[string]any{
			"agency_id": agency.ID, "agency": agency.Name, "payable_account": agency.Label,
			"collected": collected, "paid": paid, "net": net,
		}, Drills: drills})
	}
	net, err := totalCollected.Sub(totalPaid)
	if err != nil {
		return nil, err
	}
	table.Totals = map[string]any{"collected": totalCollected, "paid": totalPaid, "net": net}
	if p.Agency != 0 && !found {
		return nil, ledger.ErrDocumentNotFound
	}
	if p.Bucket != "" {
		detail.Totals = map[string]any{"amount_cents": detailTotal}
		return []Table{table, detail}, nil
	}
	return []Table{table}, nil
}

func taxableLines(ctx context.Context, app core.App, company, account string, p Parameters) ([]taxReportLine, error) {
	var lines []taxReportLine
	err := app.DB().NewQuery(`
		WITH scoped AS (
			SELECT j.public_id AS entry_id, j.entry_date, j.entry_no,
				COALESCE(origin.entry_no, j.entry_no) AS origin_no,
				COALESCE(origin.id, j.id) AS origin_id, COALESCE(origin.source_kind, j.source_kind) AS kind,
				COALESCE(origin.source_public_id, j.source_public_id) AS source_id,
				CAST(l.credit_cents AS INTEGER) - CAST(l.debit_cents AS INTEGER) AS effect,
				origin.id IS NOT NULL AS is_reversal, l.public_id AS line_id
			FROM journal_lines l
			JOIN journal_entries j ON j.id = l.journal_entry AND j.company = l.company
			LEFT JOIN journal_entries origin ON origin.id = j.reverses_entry AND origin.company = j.company
			WHERE l.company = {:company} AND l.account = {:account}
				AND l.is_posted = TRUE AND j.is_posted = TRUE AND l.entry_date BETWEEN {:start} AND {:end}
		)
		SELECT s.entry_id, s.entry_date, s.entry_no, s.origin_no, s.kind, s.source_id, s.effect, s.is_reversal,
			(s.kind IN ('', 'qbd_import', 'cheque', 'expense', 'deposit')
			  AND EXISTS (
				SELECT 1 FROM journal_lines leg
				JOIN accounts a ON a.id = leg.account AND a.company = leg.company
				WHERE leg.company = {:company} AND leg.journal_entry = s.origin_id AND leg.account != {:account}
					AND a.subtype IN ('bank', 'credit_card', 'undeposited_funds')
			  )
			  AND NOT EXISTS (
				SELECT 1 FROM journal_lines leg
				JOIN accounts a ON a.id = leg.account AND a.company = leg.company
				WHERE leg.company = {:company} AND leg.journal_entry = s.origin_id AND leg.account != {:account}
					AND a.subtype NOT IN ('bank', 'credit_card', 'undeposited_funds', 'tax_payable')
			  )) AS is_remittance
		FROM scoped s ORDER BY s.entry_date, s.line_id`).Bind(dbx.Params{
		"company": company, "account": account, "start": p.Start, "end": p.End,
	}).WithContext(ctx).All(&lines)
	return lines, err
}

func salesTaxBucket(line taxReportLine) (string, ledger.Cents) {
	if line.Remittance || line.Source == "tax_return_payment" {
		return "payment", -line.Effect
	}
	switch line.Source {
	case "tax_return":
		return "adjustment", line.Effect
	case "opening_balance":
		return "opening", line.Effect
	case "invoice", "sales_receipt", "credit_memo":
		return "collected", line.Effect
	case "bill", "cheque", "expense", "vendor_credit":
		return "paid", -line.Effect
	default:
		// Laravel falls back to the posted leg's polarity for manual journals.
		if line.Effect > 0 {
			return "collected", line.Effect
		}
		if line.Effect < 0 {
			return "paid", -line.Effect
		}
		return "", 0
	}
}

func taxDocumentLabel(app core.App, company string, line taxReportLine) string {
	label := "Journal " + line.OriginNumber
	var table, field, prefix, suffix string
	switch line.Source {
	case "invoice":
		table, field, prefix = "invoices", "invoice_no", "Invoice "
	case "sales_receipt":
		table, field, prefix = "sales_receipts", "sales_receipt_no", "Sales receipt "
	case "credit_memo":
		table, field, prefix = "credit_memos", "credit_memo_no", "Credit memo "
	case "bill":
		table, field, prefix = "bills", "bill_no", "Bill "
	case "cheque":
		table, field, prefix = "cheques", "cheque_no", "Cheque "
	case "deposit":
		table, field, prefix = "deposits", "deposit_no", "Deposit "
	case "expense":
		table, field, prefix = "expenses", "reference", "Expense "
	case "tax_return_payment":
		table, field, prefix = "tax_return_payments", "payment_no", "Tax payment "
	case "tax_return":
		table, field, prefix, suffix = "tax_returns", "tax_return_no", "Tax return ", " adjustments"
	case "opening_balance":
		label = "Opening balance"
	}
	if table != "" && line.SourceID != 0 {
		record, err := app.FindFirstRecordByFilter(table, "company = {:company} && public_id = {:id}",
			dbx.Params{"company": company, "id": line.SourceID})
		if err == nil {
			number := record.GetString(field)
			if number == "" {
				number = "#" + strconv.FormatInt(line.SourceID, 10)
			}
			label = prefix + number + suffix
		}
	}
	if line.Reversed {
		label = "Void of " + label
	}
	return label
}
