package reporting

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strconv"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/ledger"
)

type documentSource struct {
	table, lines, foreignKey, date, number, label, contact string
	statuses, amount, quantity                             string
	sign                                                   ledger.Cents
}

var invoices = documentSource{
	"invoices", "invoice_lines", "invoice", "invoice_date", "invoice_no", "Invoice", "contact",
	"'posted', 'partial', 'paid'", "line_subtotal_cents", "l.quantity", 1,
}

var creditMemos = documentSource{
	"credit_memos", "credit_memo_lines", "credit_memo", "credit_memo_date", "credit_memo_no", "Credit memo", "contact",
	"'posted'", "line_subtotal_cents", "l.quantity", -1,
}

var payNowSales = documentSource{
	"sales_receipts", "sales_receipt_lines", "sales_receipt", "receipt_date", "sales_receipt_no", "Sales receipt", "contact",
	"'posted'", "line_subtotal_cents", "l.quantity", 1,
}

var bills = documentSource{
	"bills", "bill_lines", "bill", "bill_date", "bill_no", "Bill", "contact",
	"'posted', 'partial', 'paid'", "line_subtotal_cents", "l.quantity", 1,
}

var expenses = documentSource{
	"expenses", "expense_lines", "expense", "expense_date", "expense_no", "Expense", "payee_contact",
	"'posted'", "amount_cents", "0", 1,
}

var vendorCredits = documentSource{
	"vendor_credits", "vendor_credit_lines", "vendor_credit", "vendor_credit_date", "vendor_credit_no", "Vendor credit", "contact",
	"'posted'", "line_subtotal_cents", "l.quantity", -1,
}

func postedDocumentPredicate(app core.App, source documentSource, alias string) (string, error) {
	collection, err := app.FindCachedCollectionByNameOrId(source.table)
	if err != nil {
		return "", err
	}
	filter := alias + ".status IN (" + source.statuses + ")"
	if collection.Fields.GetByName("deleted_at") != nil {
		filter += " AND COALESCE(" + alias + ".deleted_at, '') = ''"
	}
	return filter, nil
}

type dimensionRow struct {
	ID     int64        `db:"group_id"`
	Label  string       `db:"label"`
	Amount ledger.Cents `db:"amount"`
	Qty    float64      `db:"qty"`
}

func SalesSummary(group string) Builder {
	sources := []documentSource{invoices, creditMemos}
	if group != "sales_rep" {
		sources = append(sources, payNowSales)
	}
	name := map[string]string{"contact": "Customer", "item": "Item", "sales_rep": "Sales rep"}[group]
	return dimensionSummary(sources, group, name, "Sales")
}

func PurchaseSummary(group string) Builder {
	sources := []documentSource{bills}
	if group == "contact" {
		sources = append(sources, expenses)
	}
	// Vendor credits net against purchases, mirroring
	// SalesPurchaseReportBuilder::purchasesByDimension.
	sources = append(sources, vendorCredits)
	name := map[string]string{"contact": "Vendor", "item": "Item"}[group]
	return dimensionSummary(sources, group, name, "Purchases")
}

func dimensionSummary(sources []documentSource, group, name, amount string) Builder {
	return func(ctx context.Context, app core.App, tenant *access.AuthorizedTenant, p Parameters) ([]Table, error) {
		current, err := groupDocumentLines(ctx, app, tenant.Company.Id, sources, group, p)
		if err != nil {
			return nil, err
		}
		var prior map[int64]dimensionRow
		if p.Prior != nil {
			priorPeriod := p
			priorPeriod.Period = *p.Prior
			prior, err = groupDocumentLines(ctx, app, tenant.Company.Id, sources, group, priorPeriod)
			if err != nil {
				return nil, err
			}
		}
		return documentSummaryTable(tenant.Company.GetString("slug"), group, name, amount, p, current, prior)
	}
}

func groupDocumentLines(ctx context.Context, app core.App, company string, sources []documentSource, group string, p Parameters) (map[int64]dimensionRow, error) {
	// Laravel's sales and purchase dimensions are class and location.
	p.Fund = 0
	result := make(map[int64]dimensionRow)
	for _, source := range sources {
		groupRelation, table, label, fallback := "d."+source.contact, "contacts", "display_name", "No contact"
		switch group {
		case "item":
			groupRelation, table, label, fallback = "l.item", "items", "name", "No item"
		case "sales_rep":
			groupRelation, fallback = "d.sales_rep", "No sales rep"
		}
		params := dbx.Params{"company": company, "start": p.Start, "end": p.End, "fallback": fallback}
		filter, err := postedDocumentPredicate(app, source, "d")
		if err != nil {
			return nil, err
		}
		dimensionFilter, err := lineDimensions(app, source.lines, company, p, params)
		if err != nil {
			return nil, err
		}
		filter += dimensionFilter
		if p.Contact != 0 {
			filter += " AND d." + source.contact + " IN (SELECT id FROM contacts WHERE company = {:company} AND public_id = {:contact})"
			params["contact"] = p.Contact
		}
		var rows []dimensionRow
		err = app.DB().NewQuery(`
			SELECT COALESCE(g.public_id, 0) AS group_id, COALESCE(g.` + label + `, {:fallback}) AS label,
				SUM(CAST(l.` + source.amount + ` AS INTEGER)) AS amount,
				SUM(CAST(` + source.quantity + ` AS REAL)) AS qty
			FROM ` + source.table + ` d
			JOIN ` + source.lines + ` l ON l.` + source.foreignKey + ` = d.id AND l.company = d.company
			LEFT JOIN ` + table + ` g ON g.id = ` + groupRelation + ` AND g.company = d.company
			WHERE d.company = {:company} AND d.` + source.date + ` BETWEEN {:start} AND {:end} AND ` + filter + `
			GROUP BY g.public_id, g.` + label).Bind(params).WithContext(ctx).All(&rows)
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			mixed := result[row.ID]
			mixed.ID, mixed.Label = row.ID, row.Label
			mixed.Amount, err = mixed.Amount.Add(row.Amount * source.sign)
			if err != nil {
				return nil, err
			}
			mixed.Qty += row.Qty * float64(source.sign)
			result[row.ID] = mixed
		}
	}
	for id, row := range result {
		if row.Amount == 0 && row.Qty == 0 {
			delete(result, id)
		}
	}
	return result, nil
}

func documentSummaryTable(slug, group, name, amount string, p Parameters, current, prior map[int64]dimensionRow) ([]Table, error) {
	table := newTable("summary", Column{"label", name, Text})
	if group == "item" {
		table.Columns = append(table.Columns, Column{"qty", "Qty", Decimal})
		if p.Prior != nil {
			table.Columns = append(table.Columns, Column{"prior_qty", "Prior Qty", Decimal}, Column{"qty_change", "Qty Change", Decimal})
		}
	}
	table.Columns = append(table.Columns, Column{"amount_cents", amount, Cents})
	if p.Prior != nil {
		table.Columns = append(table.Columns, Column{"prior_amount_cents", "Prior", Cents},
			Column{"change_cents", "Change", Cents}, Column{"change_pct", "% Change", Decimal})
	}
	keys := make([]int64, 0, len(current)+len(prior))
	for id := range current {
		keys = append(keys, id)
	}
	for id := range prior {
		if _, present := current[id]; !present {
			keys = append(keys, id)
		}
	}
	slices.SortFunc(keys, func(a, b int64) int {
		if order := cmp.Compare(current[b].Amount, current[a].Amount); order != 0 {
			return order
		}
		if _, aCurrent := current[a]; aCurrent {
			if _, bCurrent := current[b]; !bCurrent {
				return -1
			}
		} else if _, bCurrent := current[b]; bCurrent {
			return 1
		}
		if order := cmp.Compare(prior[b].Amount, prior[a].Amount); order != 0 {
			return order
		}
		return cmp.Compare(a, b)
	})

	var amountTotal, priorTotal ledger.Cents
	var qtyTotal, priorQty float64
	for _, id := range keys {
		cur, old := current[id], prior[id]
		label := cur.Label
		if label == "" {
			label = old.Label
		}
		values := map[string]any{"key": nil, "label": label, "qty": cur.Qty, "amount_cents": cur.Amount}
		if id != 0 {
			values["key"] = id
		}
		var err error
		amountTotal, err = amountTotal.Add(cur.Amount)
		if err != nil {
			return nil, err
		}
		qtyTotal += cur.Qty
		if p.Prior != nil {
			change, err := cur.Amount.Sub(old.Amount)
			if err != nil {
				return nil, err
			}
			priorTotal, err = priorTotal.Add(old.Amount)
			if err != nil {
				return nil, err
			}
			priorQty += old.Qty
			values["prior_qty"], values["prior_amount_cents"] = old.Qty, old.Amount
			values["qty_change"] = cur.Qty - old.Qty
			values["change_cents"], values["change_pct"] = change, nil
			if old.Amount != 0 {
				values["change_pct"] = float64(change) / float64(max(old.Amount, -old.Amount)) * 100
			}
		}
		row := Row{Values: values}
		if id != 0 && group == "sales_rep" {
			query := url.Values{"start": {p.Start}, "end": {p.End}}
			if p.Compare != "" {
				query.Set("compare", p.Compare)
			}
			if p.Preset != "" {
				query.Set("range", p.Preset)
			}
			for name, dim := range map[string]int64{"class": p.Class, "location": p.Location} {
				if dim != 0 {
					query.Set(name, strconv.FormatInt(dim, 10))
				}
			}
			row.Drills = map[string]Drill{"label": companyDrill(slug, "/reports/sales-by-rep/"+strconv.FormatInt(id, 10), query)}
		}
		table.Rows = append(table.Rows, row)
	}
	table.Totals = map[string]any{"amount_cents": amountTotal}
	if group == "item" {
		table.Totals["qty"] = qtyTotal
	}
	if p.Prior != nil {
		change, err := amountTotal.Sub(priorTotal)
		if err != nil {
			return nil, err
		}
		table.Totals["prior_amount_cents"] = priorTotal
		if group == "item" {
			table.Totals["prior_qty"], table.Totals["qty_change"] = priorQty, qtyTotal-priorQty
		}
		table.Totals["change_cents"] = change
	}
	return []Table{table}, nil
}

func lineDimensions(app core.App, collectionName, company string, p Parameters, params dbx.Params) (string, error) {
	filter := ""
	for _, dim := range []struct {
		name string
		id   int64
	}{{"class", p.Class}, {"location", p.Location}, {"fund", p.Fund}} {
		if dim.id == 0 {
			continue
		}
		collection, err := app.FindCachedCollectionByNameOrId(collectionName)
		if err != nil {
			return "", err
		}
		field, ok := collection.Fields.GetByName(dim.name).(*core.RelationField)
		if !ok {
			return "", fmt.Errorf("%w: %s tracking is unavailable", ledger.ErrInvalidCommand, dim.name)
		}
		record, err := app.FindFirstRecordByFilter(field.CollectionId, "company = {:company} && public_id = {:id}", dbx.Params{"company": company, "id": dim.id})
		if errors.Is(err, sql.ErrNoRows) {
			return "", fmt.Errorf("%w: %s was not found", ledger.ErrInvalidCommand, dim.name)
		}
		if err != nil {
			return "", err
		}
		params[dim.name] = record.Id
		filter += " AND l.\"" + dim.name + "\" = {:" + dim.name + "}"
	}
	return filter, nil
}

type salesDocumentRow struct {
	ID          int64        `db:"document_id"`
	ContactID   int64        `db:"contact_id"`
	JournalID   int64        `db:"journal_id"`
	ContactName string       `db:"contact_name"`
	Date        string       `db:"document_date"`
	Number      string       `db:"document_no"`
	Amount      ledger.Cents `db:"amount"`
	Source      documentSource
}

func SalesCustomerDetail(ctx context.Context, app core.App, tenant *access.AuthorizedTenant, p Parameters) ([]Table, error) {
	var documents []salesDocumentRow
	for _, source := range []documentSource{invoices, creditMemos, payNowSales} {
		filter, err := postedDocumentPredicate(app, source, "d")
		if err != nil {
			return nil, err
		}
		var rows []salesDocumentRow
		err = app.DB().NewQuery(`
			SELECT d.public_id AS document_id, COALESCE(c.public_id, 0) AS contact_id,
				COALESCE(c.display_name, 'No contact') AS contact_name,
				d.` + source.date + ` AS document_date, d.` + source.number + ` AS document_no,
				COALESCE(j.public_id, 0) AS journal_id, CAST(d.subtotal_cents AS INTEGER) AS amount
			FROM ` + source.table + ` d
			LEFT JOIN contacts c ON c.id = d.contact AND c.company = d.company
			LEFT JOIN journal_entries j ON j.id = d.journal_entry AND j.company = d.company AND j.is_posted = TRUE
			WHERE d.company = {:company} AND d.` + source.date + ` BETWEEN {:start} AND {:end} AND ` + filter + `
			ORDER BY d.public_id`).Bind(dbx.Params{"company": tenant.Company.Id, "start": p.Start, "end": p.End}).WithContext(ctx).All(&rows)
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			row.Source = source
			documents = append(documents, row)
		}
	}
	slices.SortStableFunc(documents, func(a, b salesDocumentRow) int {
		if order := cmp.Compare(a.ContactName, b.ContactName); order != 0 {
			return order
		}
		return cmp.Compare(a.Date, b.Date)
	})
	table := newTable("documents", Column{"contact", "Customer", Text}, Column{"date", "Date", Date},
		Column{"type", "Type", Text}, Column{"no", "Document", Text}, Column{"amount_cents", "Amount", Cents})
	var total ledger.Cents
	for _, row := range documents {
		amount := row.Amount * row.Source.sign
		var err error
		total, err = total.Add(amount)
		if err != nil {
			return nil, err
		}
		values := map[string]any{"contact_id": row.ContactID, "contact": row.ContactName, "date": row.Date,
			"type": row.Source.label, "no": row.Number, "amount_cents": amount}
		slug := tenant.Company.GetString("slug")
		drills := documentDrill(slug, row.JournalID)
		if row.Source == payNowSales {
			drills = map[string]Drill{"no": companyDrill(slug, "/sales-receipts/"+strconv.FormatInt(row.ID, 10), nil)}
		}
		table.Rows = append(table.Rows, Row{Values: values, Drills: drills})
	}
	table.Totals = map[string]any{"amount_cents": total}
	return []Table{table}, nil
}

type repDocumentRow struct {
	salesDocumentRow
	Account     int64  `db:"account_id"`
	AccountCode string `db:"account_code"`
	AccountName string `db:"account_name"`
}

func SalesRepDetail(ctx context.Context, app core.App, tenant *access.AuthorizedTenant, p Parameters) ([]Table, error) {
	rep, err := app.FindFirstRecordByFilter(ledger.CollectionContacts, "company = {:company} && public_id = {:rep}",
		dbx.Params{"company": tenant.Company.Id, "rep": p.Rep})
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ledger.ErrDocumentNotFound
		}
		return nil, err
	}
	current, err := repDocuments(ctx, app, tenant.Company.Id, rep.Id, p)
	if err != nil {
		return nil, err
	}
	slug := tenant.Company.GetString("slug")
	if p.View == "accounts" {
		var prior []repDocumentRow
		if p.Prior != nil {
			priorParams := p
			priorParams.Period = *p.Prior
			prior, err = repDocuments(ctx, app, tenant.Company.Id, rep.Id, priorParams)
			if err != nil {
				return nil, err
			}
		}
		return repAccountsTable(slug, p, current, prior)
	}
	table := newTable("documents", Column{"account_code", "Account Code", Text}, Column{"account_name", "Account", Text},
		Column{"date", "Date", Date}, Column{"type", "Type", Text}, Column{"no", "Document", Text},
		Column{"contact", "Customer", Text}, Column{"amount_cents", "Amount", Cents})
	var total ledger.Cents
	for _, row := range current {
		total, err = total.Add(row.Amount)
		if err != nil {
			return nil, err
		}
		table.Rows = append(table.Rows, Row{Values: map[string]any{
			"account_code": row.AccountCode, "account_name": row.AccountName,
			"date": row.Date, "type": row.Source.label, "no": row.Number, "contact": row.ContactName, "amount_cents": row.Amount,
		}, Drills: documentDrill(slug, row.JournalID)})
	}
	table.Totals = map[string]any{"amount_cents": total}
	return []Table{table}, nil
}

func repAccountsTable(slug string, p Parameters, current, prior []repDocumentRow) ([]Table, error) {
	aggregate := func(rows []repDocumentRow) (map[int64]dimensionRow, error) {
		result := make(map[int64]dimensionRow)
		for _, row := range rows {
			key := row.Account
			amount, err := result[key].Amount.Add(row.Amount)
			if err != nil {
				return nil, err
			}
			result[key] = dimensionRow{ID: key, Label: accountLabel(postedLine{Code: row.AccountCode, Name: row.AccountName}), Amount: amount}
		}
		return result, nil
	}
	cur, err := aggregate(current)
	if err != nil {
		return nil, err
	}
	old, err := aggregate(prior)
	if err != nil {
		return nil, err
	}
	tables, err := documentSummaryTable(slug, "account", "Account", "Sales", p, cur, old)
	if err != nil {
		return nil, err
	}
	table := &tables[0]
	table.Key = "accounts"
	table.Columns[0].Label = "Account"
	table.Columns = slices.DeleteFunc(table.Columns, func(c Column) bool { return c.Key == "qty" || c.Key == "prior_qty" })
	delete(table.Totals, "qty")
	delete(table.Totals, "prior_qty")
	for _, row := range table.Rows {
		delete(row.Values, "qty")
		delete(row.Values, "prior_qty")
	}
	slices.SortStableFunc(table.Rows, func(a, b Row) int {
		return cmp.Compare(a.Values["label"].(string), b.Values["label"].(string))
	})
	return tables, nil
}

func repDocuments(ctx context.Context, app core.App, company, rep string, p Parameters) ([]repDocumentRow, error) {
	var documents []repDocumentRow
	for _, source := range []documentSource{invoices, creditMemos} {
		filter, err := postedDocumentPredicate(app, source, "d")
		if err != nil {
			return nil, err
		}
		params := dbx.Params{"company": company, "rep": rep, "start": p.Start, "end": p.End}
		dimensions, err := lineDimensions(app, source.lines, company, p, params)
		if err != nil {
			return nil, err
		}
		var rows []repDocumentRow
		err = app.DB().NewQuery(`
			SELECT d.public_id AS document_id, COALESCE(c.public_id, 0) AS contact_id,
				COALESCE(c.display_name, 'No contact') AS contact_name,
				d.` + source.date + ` AS document_date, d.` + source.number + ` AS document_no,
				COALESCE(j.public_id, 0) AS journal_id,
				a.public_id AS account_id, a.code AS account_code, a.name AS account_name,
				SUM(CAST(l.` + source.amount + ` AS INTEGER)) AS amount
			FROM ` + source.table + ` d
			JOIN ` + source.lines + ` l ON l.` + source.foreignKey + ` = d.id AND l.company = d.company
			JOIN accounts a ON a.id = l.account AND a.company = d.company
			LEFT JOIN contacts c ON c.id = d.contact AND c.company = d.company
			LEFT JOIN journal_entries j ON j.id = d.journal_entry AND j.company = d.company AND j.is_posted = TRUE
			WHERE d.company = {:company} AND d.sales_rep = {:rep} AND d.` + source.date + ` BETWEEN {:start} AND {:end}
				AND ` + filter + dimensions + `
			GROUP BY d.public_id, c.public_id, c.display_name, d.` + source.date + `, d.` + source.number + `,
				j.public_id, a.public_id, a.code, a.name`).Bind(params).WithContext(ctx).All(&rows)
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			row.Source = source
			row.Amount *= source.sign
			documents = append(documents, row)
		}
	}
	slices.SortStableFunc(documents, func(a, b repDocumentRow) int {
		if order := cmp.Compare(a.AccountCode, b.AccountCode); order != 0 {
			return order
		}
		if order := cmp.Compare(a.AccountName, b.AccountName); order != 0 {
			return order
		}
		if order := cmp.Compare(a.Date, b.Date); order != 0 {
			return order
		}
		return cmp.Compare(a.Number, b.Number)
	})
	return documents, nil
}

func documentDrill(slug string, journalID int64) map[string]Drill {
	if journalID == 0 {
		return nil
	}
	return map[string]Drill{"no": companyDrill(slug, "/journal-entries/"+strconv.FormatInt(journalID, 10), nil)}
}

// OpenPurchaseOrders lists purchase orders that are still open or partially
// received, newest first. It mirrors Laravel's openPurchaseOrders source query:
// stored status open/partial, live (not soft-deleted) orders, with the vendor
// name and totals.
func OpenPurchaseOrders(ctx context.Context, app core.App, tenant *access.AuthorizedTenant, p Parameters) ([]Table, error) {
	type row struct {
		ID           int64        `db:"doc_id"`
		RecordID     string       `db:"record_id"`
		PONo         string       `db:"po_no"`
		Vendor       string       `db:"vendor"`
		PODate       string       `db:"po_date"`
		ExpectedDate string       `db:"expected_date"`
		Status       string       `db:"status"`
		Subtotal     ledger.Cents `db:"subtotal"`
		Tax          ledger.Cents `db:"tax"`
		Total        ledger.Cents `db:"total"`
	}
	var rows []row
	err := app.DB().NewQuery(`
		SELECT po.id AS record_id, po.public_id AS doc_id, po.po_no, COALESCE(c.display_name, '') AS vendor,
			po.po_date, po.expected_date, po.status,
			CAST(po.subtotal_cents AS INTEGER) AS subtotal,
			CAST(po.tax_cents AS INTEGER) AS tax,
			CAST(po.total_cents AS INTEGER) AS total
		FROM purchase_orders po
		LEFT JOIN contacts c ON c.id = po.contact AND c.company = po.company
		WHERE po.company = {:company}
		  AND po.status = 'open'
		  AND (po.deleted_at = '' OR po.deleted_at IS NULL)
		ORDER BY po.po_date DESC, po.public_id DESC`).
		Bind(dbx.Params{"company": tenant.Company.Id}).WithContext(ctx).All(&rows)
	if err != nil {
		return nil, err
	}
	table := newTable("purchase_orders",
		Column{"po_no", "PO #", Text}, Column{"vendor", "Vendor", Text},
		Column{"po_date", "Date", Date}, Column{"expected_date", "Expected", Date},
		Column{"status", "Status", Text}, Column{"total", "Total", Cents})
	for _, r := range rows {
		order, err := app.FindRecordById("purchase_orders", r.RecordID)
		if err != nil {
			return nil, err
		}
		effective, err := ledger.EffectivePurchaseOrderStatusOf(app, tenant.Company.Id, order)
		if err != nil {
			return nil, err
		}
		if effective != "open" && effective != "partial" {
			continue
		}
		table.Rows = append(table.Rows, Row{Values: map[string]any{
			"id": r.ID, "po_no": r.PONo, "vendor": r.Vendor, "po_date": r.PODate,
			"expected_date": r.ExpectedDate, "status": effective,
			"subtotal": r.Subtotal, "tax": r.Tax, "total": r.Total,
		}})
	}
	return []Table{table}, nil
}
