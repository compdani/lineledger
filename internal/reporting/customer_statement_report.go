package reporting

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/ledger"
)

type statementInvoiceDetail struct {
	ID         int64  `db:"doc_id"`
	Memo       string `db:"memo"`
	CustomerPO string `db:"customer_po"`
	Terms      string `db:"terms"`
}

// contactOpenInvoicesStatement is the staff screen's open-invoice flavour of a
// customer statement, matching Laravel CustomerStatementBuilder::openInvoices:
// the open invoices in the period, a balance-forward row for older invoices,
// one adjustment row so the total ties to the AR control balance, and the
// aging strip as of the end date.
func contactOpenInvoicesStatement(ctx context.Context, app core.App, tenant *access.AuthorizedTenant, p Parameters, contact *core.Record) ([]Table, error) {
	company := tenant.Company
	contactID := contact.GetInt64("public_id")
	docs, err := outstandingDocuments(ctx, app, company.Id, p.End, true)
	if err != nil {
		return nil, err
	}
	details := map[int64]statementInvoiceDetail{}
	if len(docs) > 0 {
		var rows []statementInvoiceDetail
		err := app.DB().NewQuery(`
			SELECT d.public_id AS doc_id, COALESCE(d.memo, '') AS memo,
			       COALESCE(d.customer_po, '') AS customer_po, COALESCE(t.name, '') AS terms
			FROM invoices d
			LEFT JOIN payment_terms t ON t.id = d.terms AND t.company = d.company
			WHERE d.company = {:company} AND d.invoice_date <= {:as_of}`).
			Bind(dbx.Params{"company": company.Id, "as_of": p.End}).WithContext(ctx).All(&rows)
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			details[row.ID] = row
		}
	}
	controls, err := controlBalances(ctx, app, company.Id, p.End, true)
	if err != nil {
		return nil, err
	}
	var totalDue ledger.Cents
	var aging [len(agingKeys)]ledger.Cents
	for _, control := range controls {
		if control.ID != contactID {
			continue
		}
		totalDue = control.Balance
	}
	table := newTable("statement",
		Column{"type", "Type", Text},
		Column{"invoice_no", "Invoice", Text},
		Column{"memo", "Memo", Text},
		Column{"customer_po", "Customer PO", Text},
		Column{"terms", "Terms", Text},
		Column{"invoice_date", "Date", Date},
		Column{"due_date", "Due", Date},
		Column{"days_past_due", "Days Past Due", Integer},
		Column{"total", "Total", Cents},
		Column{"paid", "Paid", Cents},
		Column{"balance", "Balance", Cents},
		Column{"label", "Label", Text},
	)
	table.Label = contact.GetString("display_name")
	var forward, listed ledger.Cents
	for _, doc := range docs {
		if doc.ContactID != contactID {
			continue
		}
		total, paid, balance, err := statementHomeCents(company, doc)
		if err != nil {
			return nil, err
		}
		detail := details[doc.ID]
		if p.Start != "" && doc.Date < p.Start {
			forward, err = forward.Add(balance)
			if err != nil {
				return nil, err
			}
			continue
		}
		listed, err = listed.Add(balance)
		if err != nil {
			return nil, err
		}
		table.Rows = append(table.Rows, Row{Values: map[string]any{
			"type": "invoice", "invoice_no": doc.Number, "memo": detail.Memo,
			"customer_po": detail.CustomerPO, "terms": detail.Terms,
			"invoice_date": doc.Date, "due_date": doc.Due, "days_past_due": doc.Days,
			"total": total, "paid": paid, "balance": balance, "label": "",
		}})
	}
	for _, doc := range docs {
		if doc.ContactID == contactID && doc.Date <= p.End {
			aging[doc.Bucket], _ = aging[doc.Bucket].Add(doc.Balance)
		}
	}
	if forward != 0 {
		table.Rows = append([]Row{{Values: map[string]any{
			"type": "forward", "invoice_no": "", "memo": "", "customer_po": "", "terms": "",
			"invoice_date": nil, "due_date": nil, "days_past_due": 0,
			"total": forward, "paid": ledger.Cents(0), "balance": forward, "label": "Balance forward",
		}}}, table.Rows...)
	}
	difference, err := totalDue.Sub(listed + forward)
	if err != nil {
		return nil, err
	}
	if difference != 0 {
		label := "Other balance"
		if difference < 0 {
			label = "Credits on account"
		}
		table.Rows = append(table.Rows, Row{Values: map[string]any{
			"type": "adjustment", "invoice_no": "", "memo": "", "customer_po": "", "terms": "",
			"invoice_date": nil, "due_date": nil, "days_past_due": 0,
			"total": difference, "paid": ledger.Cents(0), "balance": difference, "label": label,
		}})
	}
	table.Totals = map[string]any{
		"total_due": totalDue, "balance_forward": forward, "listed": listed, "difference": difference,
		"current": aging[0], "b1_30": aging[1], "b31_60": aging[2], "b61_90": aging[3], "b90_plus": aging[4],
		"aging_total": totalDue, "count": len(table.Rows), "start": p.Start, "as_of": p.End,
	}
	return []Table{table}, nil
}

func statementHomeCents(company *core.Record, doc outstandingDocument) (ledger.Cents, ledger.Cents, ledger.Cents, error) {
	total, paid, balance := doc.Total, doc.Paid, doc.Balance
	currency := strings.ToUpper(strings.TrimSpace(doc.Currency))
	home := strings.ToUpper(strings.TrimSpace(company.GetString("currency_code")))
	if currency == "" || currency == home {
		return total, paid, balance, nil
	}
	rate, ok := ledger.NormalizeFXRate(doc.Rate)
	if !ok {
		return 0, 0, 0, ledger.ErrInvalidExchangeRate
	}
	var err error
	if total, err = total.MultiplyDecimal(rate, ledger.RoundHalfAwayFromZero); err != nil {
		return 0, 0, 0, err
	}
	if paid, err = paid.MultiplyDecimal(rate, ledger.RoundHalfAwayFromZero); err != nil {
		return 0, 0, 0, err
	}
	if balance, err = balance.MultiplyDecimal(rate, ledger.RoundHalfAwayFromZero); err != nil {
		return 0, 0, 0, err
	}
	return total, paid, balance, nil
}

func contactStatementContact(app core.App, companyID string, publicID int64) (*core.Record, error) {
	contact, err := app.FindFirstRecordByFilter("contacts",
		"company = {:company} && public_id = {:contact} && deleted_at = ''",
		dbx.Params{"company": companyID, "contact": publicID})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ledger.ErrDocumentNotFound
	}
	return contact, err
}
