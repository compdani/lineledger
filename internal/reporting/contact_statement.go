package reporting

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"slices"
	"strconv"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/ledger"
)

func ContactStatement(ctx context.Context, app core.App, tenant *access.AuthorizedTenant, p Parameters) ([]Table, error) {
	company := tenant.Company
	contact, err := app.FindFirstRecordByFilter("contacts", "company = {:company} && public_id = {:contact} && deleted_at = ''",
		dbx.Params{"company": company.Id, "contact": p.Contact})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ledger.ErrDocumentNotFound
	}
	if err != nil {
		return nil, err
	}
	if p.View == "open-invoices" {
		return contactOpenInvoicesStatement(ctx, app, tenant, p, contact)
	}
	if p.Kind != "ar" && p.Kind != "ap" {
		p.Kind = "ar"
		if contact.GetBool("is_vendor") && !contact.GetBool("is_customer") {
			p.Kind = "ap"
		}
	}
	subtype := "accounts_receivable"
	if p.Kind == "ap" {
		subtype = "accounts_payable"
	}
	bind := dbx.Params{"company": company.Id, "contact": contact.Id, "subtype": subtype, "start": p.Start, "end": p.End}
	base := `
		FROM journal_lines l
		JOIN journal_entries j ON j.id = l.journal_entry AND j.company = l.company
		JOIN accounts a ON a.id = l.account AND a.company = l.company
		WHERE l.company = {:company} AND l.is_posted = TRUE AND j.is_posted = TRUE
			AND a.subtype = {:subtype} AND l.contact = {:contact}`
	var opening ledger.Cents
	err = app.DB().NewQuery(`SELECT COALESCE(SUM(CAST(l.debit_cents AS INTEGER) - CAST(l.credit_cents AS INTEGER)),0)` + base +
		` AND l.entry_date < {:start}`).Bind(bind).WithContext(ctx).Row(&opening)
	if err != nil {
		return nil, err
	}
	if _, err := ledger.NewCents(int64(opening)); err != nil {
		return nil, err
	}
	var lines []postedLine
	err = app.DB().NewQuery(`
		SELECT l.public_id AS line_id, j.public_id AS entry_id, j.source_public_id AS source_id, j.source_kind,
			l.entry_date, j.entry_no, j.memo AS entry_memo, l.memo AS line_memo,
			CAST(l.debit_cents AS INTEGER) AS debit, CAST(l.credit_cents AS INTEGER) AS credit` + base +
		` AND l.entry_date BETWEEN {:start} AND {:end} ORDER BY l.entry_date, j.entry_no, l.public_id`).
		Bind(bind).WithContext(ctx).All(&lines)
	if err != nil {
		return nil, err
	}
	table := newTable("statement", Column{"date", "Date", Date}, Column{"type", "Type", Text}, Column{"doc_no", "Document", Text})
	if p.Kind == "ar" {
		table.Columns = append(table.Columns, Column{"sales_rep", "Rep", Text}, Column{"customer_po", "Customer PO", Text})
	}
	table.Columns = append(table.Columns, Column{"memo", "Memo", Text}, Column{"debit", "Debit", Cents},
		Column{"credit", "Credit", Cents}, Column{"running", "Running Balance", Cents})
	table.Label = contact.GetString("display_name")
	for _, line := range lines {
		if line.Debit == 0 && line.Credit == 0 {
			continue
		}
		row, err := contactStatementRow(app, company, line)
		if err != nil {
			return nil, err
		}
		table.Rows = append(table.Rows, row)
	}
	slices.SortStableFunc(table.Rows, func(a, b Row) int {
		if order := cmp.Compare(a.Values["date"].(string), b.Values["date"].(string)); order != 0 {
			return order
		}
		return cmp.Compare(a.Values["doc_no"].(string), b.Values["doc_no"].(string))
	})
	running := opening
	for _, row := range table.Rows {
		running, err = running.Add(row.Values["debit"].(ledger.Cents) - row.Values["credit"].(ledger.Cents))
		if err != nil {
			return nil, err
		}
		row.Values["running"] = running
	}
	debit, credit, err := debitCredit(lines)
	if err != nil {
		return nil, err
	}
	table.Totals = map[string]any{"opening": opening, "period_debit": debit, "period_credit": credit, "closing": running, "kind": p.Kind}
	return []Table{table}, nil
}

func contactStatementRow(app core.App, company *core.Record, line postedLine) (Row, error) {
	label, number, memo := "Journal", line.Number, line.EntryMemo
	if memo == "" {
		memo = line.Memo
	}
	slug := company.GetString("slug")
	drill := line.drill(slug)
	rep, po := "", ""
	if source, ok := contactStatementDocuments[line.Source]; ok && line.SourceID != 0 {
		label = source.label
		drill = companyDrill(slug, "/"+source.path+"/"+strconv.FormatInt(line.SourceID, 10), nil)
		collection, err := app.FindCachedCollectionByNameOrId(source.table)
		if err != nil {
			return Row{}, err
		}
		filter := "company = {:company} && public_id = {:id}"
		if collection.Fields.GetByName("deleted_at") != nil {
			filter += " && deleted_at = ''"
		}
		doc, err := app.FindFirstRecordByFilter(source.table, filter, dbx.Params{"company": company.Id, "id": line.SourceID})
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return Row{}, err
		}
		if doc != nil {
			if n := doc.GetString(source.number); n != "" {
				number = n
			}
			po = doc.GetString("customer_po")
			if repID := doc.GetString("sales_rep"); repID != "" {
				contact, err := app.FindFirstRecordByFilter("contacts", "id = {:id} && company = {:company} && deleted_at = ''",
					dbx.Params{"id": repID, "company": company.Id})
				if err != nil && !errors.Is(err, sql.ErrNoRows) {
					return Row{}, err
				}
				if contact != nil {
					rep = contact.GetString("display_name")
				}
			}
		}
	}
	return Row{Values: map[string]any{"date": line.Date, "doc_no": number, "type": label, "memo": memo,
		"sales_rep": rep, "customer_po": po, "debit": line.Debit, "credit": line.Credit}, Drills: map[string]Drill{"doc_no": drill}}, nil
}
