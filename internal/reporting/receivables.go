package reporting

import (
	"cmp"
	"context"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/ledger"
)

type outstandingDocument struct {
	ID        int64        `db:"doc_id"`
	ContactID int64        `db:"contact_id"`
	JournalID int64        `db:"journal_id"`
	Name      string       `db:"name"`
	Number    string       `db:"doc_no"`
	Date      string       `db:"doc_date"`
	Due       string       `db:"due_date"`
	Currency  string       `db:"currency_code"`
	Rate      string       `db:"fx_rate"`
	Paid      ledger.Cents `db:"paid"`
	Total     ledger.Cents `db:"total"`
	Balance   ledger.Cents `db:"balance"`
	Days      int
	Bucket    int
}

func outstandingDocuments(ctx context.Context, app core.App, company, asOf string, receivable bool) ([]outstandingDocument, error) {
	source := invoices
	if !receivable {
		source = bills
	}
	source.statuses = "'posted', 'partial'"
	filter, err := postedDocumentPredicate(app, source, "d")
	if err != nil {
		return nil, err
	}
	if !receivable {
		filter += " AND d.bill_type = 'vendor'"
	}
	collection, err := app.FindCachedCollectionByNameOrId(source.table)
	if err != nil {
		return nil, err
	}
	balance := "(CAST(d.total_cents AS INTEGER) - CAST(d.amount_paid_cents AS INTEGER)"
	if collection.Fields.GetByName("reconciled_cents") != nil {
		balance += " - CAST(d.reconciled_cents AS INTEGER)"
	}
	balance += ")"
	var result []outstandingDocument
	err = app.DB().NewQuery(`
		SELECT d.public_id AS doc_id, COALESCE(c.public_id, 0) AS contact_id,
			COALESCE(j.public_id, 0) AS journal_id, COALESCE(c.display_name, '(unknown)') AS name,
			d.` + source.number + ` AS doc_no, d.` + source.date + ` AS doc_date, d.due_date,
			d.currency_code, d.fx_rate, CAST(d.amount_paid_cents AS INTEGER) AS paid,
			CAST(d.total_cents AS INTEGER) AS total, ` + balance + ` AS balance
		FROM ` + source.table + ` d
		LEFT JOIN contacts c ON c.id = d.contact AND c.company = d.company
		LEFT JOIN journal_entries j ON j.id = d.journal_entry AND j.company = d.company AND j.is_posted = TRUE
		WHERE d.company = {:company} AND d.` + source.date + ` <= {:as_of} AND ` + filter + `
			AND ` + balance + ` > 0
		ORDER BY d.public_id`).Bind(dbx.Params{"company": company, "as_of": asOf}).WithContext(ctx).All(&result)
	if err != nil {
		return nil, err
	}
	cutoff, _ := time.Parse(time.DateOnly, asOf)
	for i := range result {
		due, err := parseDate(result[i].Due)
		if err != nil {
			return nil, fmt.Errorf("document %s has an invalid due date: %w", result[i].Number, err)
		}
		result[i].Days = max(0, int(cutoff.Unix()/86400-due.Unix()/86400))
		switch days := result[i].Days; {
		case days == 0:
			result[i].Bucket = 0
		case days <= 30:
			result[i].Bucket = 1
		case days <= 60:
			result[i].Bucket = 2
		case days <= 90:
			result[i].Bucket = 3
		default:
			result[i].Bucket = 4
		}
	}
	return result, nil
}

type controlBalance struct {
	ID      int64        `db:"contact_id"`
	Name    string       `db:"name"`
	Balance ledger.Cents `db:"balance"`
}

func controlBalances(ctx context.Context, app core.App, company, asOf string, receivable bool) ([]controlBalance, error) {
	subtype, sign := "accounts_payable", -1
	if receivable {
		subtype, sign = "accounts_receivable", 1
	}
	var result []controlBalance
	err := app.DB().NewQuery(`
		SELECT COALESCE(c.public_id, 0) AS contact_id, COALESCE(c.display_name, '(unknown)') AS name,
			{:sign} * SUM(CAST(l.debit_cents AS INTEGER) - CAST(l.credit_cents AS INTEGER)) AS balance
		FROM journal_lines l
		JOIN journal_entries j ON j.id = l.journal_entry AND j.company = l.company
		JOIN accounts a ON a.id = l.account AND a.company = l.company
		LEFT JOIN contacts c ON c.id = l.contact AND c.company = l.company
		WHERE l.company = {:company} AND a.subtype = {:subtype}
			AND l.is_posted = TRUE AND j.is_posted = TRUE AND j.entry_date <= {:as_of}
		GROUP BY c.public_id, c.display_name ORDER BY c.public_id`).Bind(dbx.Params{
		"company": company, "as_of": asOf, "subtype": subtype, "sign": sign,
	}).WithContext(ctx).All(&result)
	return result, err
}

func OpenDocuments(receivable bool) Builder {
	return func(ctx context.Context, app core.App, tenant *access.AuthorizedTenant, p Parameters) ([]Table, error) {
		docs, err := outstandingDocuments(ctx, app, tenant.Company.Id, p.AsOf, receivable)
		if err != nil {
			return nil, err
		}
		controls, err := controlBalances(ctx, app, tenant.Company.Id, p.AsOf, receivable)
		if err != nil {
			return nil, err
		}
		kind := "bill"
		if receivable {
			kind = "invoice"
		}
		numberKey, dateKey := kind+"_no", kind+"_date"
		table := newTable("documents", Column{"type", "Type", Text}, Column{numberKey, "Document", Text}, Column{"name", "Name", Text},
			Column{dateKey, "Date", Date}, Column{"due_date", "Due", Date}, Column{"days_overdue", "Days Overdue", Integer},
			Column{"total", "Total", Cents}, Column{"paid", "Paid", Cents}, Column{"balance", "Balance", Cents})
		byContact := make(map[int64]ledger.Cents)
		names := make(map[int64]string)
		var total, paid, gross, credits ledger.Cents
		for _, doc := range docs {
			byContact[doc.ContactID], err = byContact[doc.ContactID].Add(doc.Balance)
			if err != nil {
				return nil, err
			}
			names[doc.ContactID] = doc.Name
			for target, amount := range map[*ledger.Cents]ledger.Cents{&total: doc.Total, &paid: doc.Paid, &gross: doc.Balance} {
				*target, err = target.Add(amount)
				if err != nil {
					return nil, err
				}
			}
			table.Rows = append(table.Rows, Row{Values: map[string]any{
				"id": doc.ID, "type": kind, numberKey: doc.Number, "contact_id": doc.ContactID, "name": doc.Name,
				dateKey: doc.Date, "due_date": doc.Due, "days_overdue": doc.Days, "total": doc.Total, "paid": doc.Paid, "balance": doc.Balance,
			}, Drills: renameDrill(documentDrill(tenant.Company.GetString("slug"), doc.JournalID), numberKey)})
		}
		gl := make(map[int64]ledger.Cents)
		for _, balance := range controls {
			gl[balance.ID] = balance.Balance
		}
		contacts := make([]int64, 0, len(byContact))
		for id := range byContact {
			contacts = append(contacts, id)
		}
		slices.Sort(contacts)
		for _, id := range contacts {
			credit := max(0, byContact[id]-max(0, gl[id]))
			if credit == 0 {
				continue
			}
			credits, err = credits.Add(credit)
			if err != nil {
				return nil, err
			}
			table.Rows = append(table.Rows, Row{Values: map[string]any{
				"id": id, "type": "credit", numberKey: "", "contact_id": id, "name": names[id],
				dateKey: "", "due_date": nil, "days_overdue": 0, "total": -credit, "paid": ledger.Cents(0), "balance": -credit,
			}})
		}
		sortReportRows(table.Rows, p.Sort, p.Direction, dateKey)
		table.Totals = map[string]any{"total": total - credits, "paid": paid, "balance": gross - credits,
			"gross_balance": gross, "credits": credits, "count": len(docs)}
		return []Table{table}, nil
	}
}

func renameDrill(drill map[string]Drill, key string) map[string]Drill {
	if target, ok := drill["no"]; ok {
		return map[string]Drill{key: target}
	}
	return nil
}

// AgingTotals is the summary arrow of OpenDocumentAgingBuilder::summary(),
// including its per-contact GL reconciling rows and unattributed catch-all.
type AgingTotals struct {
	Current ledger.Cents
	B1To30  ledger.Cents
	B31To60 ledger.Cents
	B61To90 ledger.Cents
	B90Plus ledger.Cents
	Total   ledger.Cents
}

// OpenDocumentAgingTotals runs the same aging arithmetic as the AR/AP aging
// report and returns only the totals. The insights card uses this so its
// total_ar_cents matches Laravel's OpenDocumentAgingBuilder total, including
// ledger reconciling rows that have no open document.
func OpenDocumentAgingTotals(ctx context.Context, app core.App, companyID, asOf string, receivable, owingOnly bool) (AgingTotals, error) {
	company, err := app.FindRecordById("companies", companyID)
	if err != nil {
		return AgingTotals{}, err
	}
	docs, err := outstandingDocuments(ctx, app, companyID, asOf, receivable)
	if err != nil {
		return AgingTotals{}, err
	}
	controls, err := controlBalances(ctx, app, companyID, asOf, receivable)
	if err != nil {
		return AgingTotals{}, err
	}
	contacts, err := agingByContact(docs, controls, company.GetString("currency_code"), receivable)
	if err != nil {
		return AgingTotals{}, err
	}
	var totals AgingTotals
	for id, contact := range contacts {
		if contact.total == 0 || (owingOnly && contact.total < 0) {
			delete(contacts, id)
			continue
		}
		totals.Current, err = totals.Current.Add(contact.amounts[0])
		if err != nil {
			return AgingTotals{}, err
		}
		totals.B1To30, err = totals.B1To30.Add(contact.amounts[1])
		if err != nil {
			return AgingTotals{}, err
		}
		totals.B31To60, err = totals.B31To60.Add(contact.amounts[2])
		if err != nil {
			return AgingTotals{}, err
		}
		totals.B61To90, err = totals.B61To90.Add(contact.amounts[3])
		if err != nil {
			return AgingTotals{}, err
		}
		totals.B90Plus, err = totals.B90Plus.Add(contact.amounts[4])
		if err != nil {
			return AgingTotals{}, err
		}
		totals.Total, err = totals.Total.Add(contact.total)
		if err != nil {
			return AgingTotals{}, err
		}
	}
	return totals, nil
}

const unattributedContactID int64 = -1

var agingKeys = [...]string{"current", "b1_30", "b31_60", "b61_90", "b90_plus"}
var agingLabels = [...]string{"Current", "1–30 days", "31–60 days", "61–90 days", "90+ days"}

type contactAging struct {
	name       string
	amounts    [len(agingKeys)]ledger.Cents
	total      ledger.Cents
	adjustment ledger.Cents
}

func Aging(receivable bool) Builder {
	return func(ctx context.Context, app core.App, tenant *access.AuthorizedTenant, p Parameters) ([]Table, error) {
		docs, err := outstandingDocuments(ctx, app, tenant.Company.Id, p.AsOf, receivable)
		if err != nil {
			return nil, err
		}
		controls, err := controlBalances(ctx, app, tenant.Company.Id, p.AsOf, receivable)
		if err != nil {
			return nil, err
		}
		contacts, err := agingByContact(docs, controls, tenant.Company.GetString("currency_code"), receivable)
		if err != nil {
			return nil, err
		}
		if p.Kind == "named_contacts" {
			if err := filterNamedContacts(ctx, app, tenant.Company.Id, contacts, receivable); err != nil {
				return nil, err
			}
		}
		for id, contact := range contacts {
			if contact.total == 0 || (p.OpenOnly && contact.total < 0) || (p.Contact != 0 && p.Contact != id) {
				delete(contacts, id)
			}
		}
		slug := tenant.Company.GetString("slug")
		if p.View == "detail" {
			return agingDetail(contacts, docs, slug, p)
		}
		return agingSummary(contacts, slug, p, receivable)
	}
}

func agingByContact(docs []outstandingDocument, controls []controlBalance, currency string, receivable bool) (map[int64]*contactAging, error) {
	contacts := make(map[int64]*contactAging)
	for i := range docs {
		doc := &docs[i]
		if doc.Currency != "" && !strings.EqualFold(doc.Currency, currency) {
			rate, ok := ledger.NormalizeFXRate(doc.Rate)
			if !ok {
				return nil, ledger.ErrInvalidExchangeRate
			}
			converted, err := doc.Balance.MultiplyDecimal(rate, ledger.RoundHalfAwayFromZero)
			if err != nil {
				return nil, err
			}
			doc.Balance = converted
		}
		contact := contacts[doc.ContactID]
		if contact == nil {
			contact = &contactAging{name: doc.Name}
			contacts[doc.ContactID] = contact
		}
		var err error
		contact.total, err = contact.total.Add(doc.Balance)
		if err != nil {
			return nil, err
		}
		contact.amounts[doc.Bucket], err = contact.amounts[doc.Bucket].Add(doc.Balance)
		if err != nil {
			return nil, err
		}
	}
	var ledgerTotal ledger.Cents
	for _, control := range controls {
		var err error
		ledgerTotal, err = ledgerTotal.Add(control.Balance)
		if err != nil {
			return nil, err
		}
		if control.ID == 0 {
			continue
		}
		contact := contacts[control.ID]
		if contact == nil {
			contact = &contactAging{name: control.Name}
			contacts[control.ID] = contact
		}
		contact.adjustment, err = control.Balance.Sub(contact.total)
		if err != nil {
			return nil, err
		}
		contact.total = control.Balance
		contact.amounts[0], err = contact.amounts[0].Add(contact.adjustment)
		if err != nil {
			return nil, err
		}
	}
	var attributed ledger.Cents
	for _, contact := range contacts {
		var err error
		attributed, err = attributed.Add(contact.total)
		if err != nil {
			return nil, err
		}
	}
	remaining, err := ledgerTotal.Sub(attributed)
	if err != nil {
		return nil, err
	}
	if remaining != 0 {
		label := "(Unattributed AP — no vendor)"
		if receivable {
			label = "(Unattributed AR — no customer)"
		}
		// A distinct key keeps the catch-all from overwriting real documents
		// that have no contact, which also use id 0.
		contacts[unattributedContactID] = &contactAging{name: label, amounts: [len(agingKeys)]ledger.Cents{remaining}, total: remaining, adjustment: remaining}
	}
	return contacts, nil
}

func agingSummary(contacts map[int64]*contactAging, slug string, p Parameters, receivable bool) ([]Table, error) {
	table := newTable("summary", Column{"name", "Name", Text})
	for i, key := range agingKeys {
		table.Columns = append(table.Columns, Column{key, agingLabels[i], Cents})
	}
	table.Columns = append(table.Columns, Column{"total", "Total", Cents})
	totals := make(map[string]ledger.Cents)
	for _, column := range table.Columns[1:] {
		totals[column.Key] = 0
	}
	for id, contact := range contacts {
		row := Row{Values: map[string]any{"contact_id": id, "name": contact.name, "total": contact.total}}
		for i, key := range agingKeys {
			row.Values[key] = contact.amounts[i]
		}
		for _, column := range table.Columns[1:] {
			next, err := totals[column.Key].Add(row.Values[column.Key].(ledger.Cents))
			if err != nil {
				return nil, err
			}
			totals[column.Key] = next
		}
		if id > 0 {
			path := "/reports/ap-aging"
			if receivable {
				path = "/reports/ar-aging"
			}
			query := url.Values{"as_of": {p.AsOf}, "view": {"detail"}, "contact": {strconv.FormatInt(id, 10)},
				"open_only": {strconv.FormatBool(p.OpenOnly)}}
			row.Drills = map[string]Drill{"name": companyDrill(slug, path, query)}
		}
		table.Rows = append(table.Rows, row)
	}
	sortReportRows(table.Rows, p.Sort, p.Direction, "name")
	table.Totals = make(map[string]any, len(totals))
	for key, value := range totals {
		table.Totals[key] = value
	}
	return []Table{table}, nil
}

func agingDetail(contacts map[int64]*contactAging, docs []outstandingDocument, slug string, p Parameters) ([]Table, error) {
	tables := make([]Table, 0, len(agingKeys)+1)
	for i, key := range agingKeys {
		table := newTable(key, Column{"doc_no", "Document", Text}, Column{"name", "Name", Text}, Column{"doc_date", "Date", Date},
			Column{"due_date", "Due", Date}, Column{"days_overdue", "Days Overdue", Integer}, Column{"balance", "Balance", Cents})
		table.Label = agingLabels[i]
		table.Totals = map[string]any{"subtotal": ledger.Cents(0)}
		tables = append(tables, table)
	}
	var grand ledger.Cents
	for _, doc := range docs {
		if contacts[doc.ContactID] == nil {
			continue
		}
		table := &tables[doc.Bucket]
		table.Rows = append(table.Rows, Row{Values: map[string]any{
			"doc_id": doc.ID, "doc_no": doc.Number, "contact_id": doc.ContactID, "name": doc.Name,
			"doc_date": doc.Date, "due_date": doc.Due, "days_overdue": doc.Days, "balance": doc.Balance,
		}, Drills: renameDrill(documentDrill(slug, doc.JournalID), "doc_no")})
		subtotal, err := table.Totals["subtotal"].(ledger.Cents).Add(doc.Balance)
		if err != nil {
			return nil, err
		}
		table.Totals["subtotal"] = subtotal
		grand, err = grand.Add(doc.Balance)
		if err != nil {
			return nil, err
		}
	}
	for _, table := range tables {
		sortReportRows(table.Rows, p.Sort, p.Direction, "doc_no")
	}
	adjustments := newTable("adjustments", Column{"name", "Name", Text}, Column{"amount", "Amount", Cents})
	ids := make([]int64, 0, len(contacts))
	for id := range contacts {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	var total ledger.Cents
	for _, id := range ids {
		contact := contacts[id]
		if contact.adjustment != 0 {
			adjustments.Rows = append(adjustments.Rows, Row{Values: map[string]any{"contact_id": id, "name": contact.name, "amount": contact.adjustment}})
			var err error
			total, err = total.Add(contact.adjustment)
			if err != nil {
				return nil, err
			}
		}
	}
	grand, err := grand.Add(total)
	if err != nil {
		return nil, err
	}
	adjustments.Totals = map[string]any{"subtotal": total, "grand_total": grand}
	return append(tables, adjustments), nil
}

func sortReportRows(rows []Row, field, direction, tie string) {
	slices.SortStableFunc(rows, func(a, b Row) int {
		if n := compareReportCells(a.Values[field], b.Values[field]); n != 0 {
			if direction == "desc" {
				return -n
			}
			return n
		}
		if n := compareReportCells(a.Values[tie], b.Values[tie]); n != 0 {
			return n
		}
		return compareReportCells(a.Values["contact_id"], b.Values["contact_id"])
	})
}

func compareReportCells(a, b any) int {
	switch value := a.(type) {
	case int:
		other, _ := b.(int)
		return cmp.Compare(value, other)
	case int64:
		other, _ := b.(int64)
		return cmp.Compare(value, other)
	case ledger.Cents:
		other, _ := b.(ledger.Cents)
		return cmp.Compare(value, other)
	default:
		left, _ := a.(string)
		right, _ := b.(string)
		return cmp.Compare(strings.ToLower(left), strings.ToLower(right))
	}
}

func UnattributedAR(ctx context.Context, app core.App, tenant *access.AuthorizedTenant, p Parameters) ([]Table, error) {
	base := `
		FROM journal_lines l
		JOIN journal_entries j ON j.id = l.journal_entry AND j.company = l.company
		JOIN accounts a ON a.id = l.account AND a.company = l.company
		WHERE l.company = {:company} AND l.is_posted = TRUE AND j.is_posted = TRUE AND j.voided_at = ''
			AND l.contact = '' AND a.subtype = 'accounts_receivable'`
	params := dbx.Params{"company": tenant.Company.Id}
	var total ledger.Cents
	err := app.DB().NewQuery(`SELECT COALESCE(SUM(CAST(l.debit_cents AS INTEGER)-CAST(l.credit_cents AS INTEGER)),0)` + base).
		Bind(params).WithContext(ctx).Row(&total)
	if err != nil {
		return nil, err
	}
	if _, err := ledger.NewCents(int64(total)); err != nil {
		return nil, err
	}
	if p.Search != "" {
		base += " AND (j.memo LIKE {:search} OR l.memo LIKE {:search} OR j.entry_no LIKE {:search})"
		params["search"] = "%" + p.Search + "%"
	}
	var lines []postedLine
	err = app.DB().NewQuery(`
		SELECT l.public_id AS line_id, j.public_id AS entry_id, j.entry_date, j.entry_no, j.source_kind,
			j.memo AS entry_memo, l.memo AS line_memo,
			CAST(l.debit_cents AS INTEGER) AS debit, CAST(l.credit_cents AS INTEGER) AS credit` + base +
		` ORDER BY j.entry_date, j.entry_no, l.public_id LIMIT 500`).
		Bind(params).WithContext(ctx).All(&lines)
	if err != nil {
		return nil, err
	}
	table := newTable("lines", Column{"entry_date", "Date", Date}, Column{"entry_no", "Entry #", Text}, Column{"source_type", "Source", Text},
		Column{"entry_memo", "Entry Memo", Text}, Column{"line_memo", "Line Memo", Text},
		Column{"debit_cents", "Debit", Cents}, Column{"credit_cents", "Credit", Cents})
	for _, line := range lines {
		table.Rows = append(table.Rows, Row{Values: map[string]any{
			"id": line.ID, "entry_date": line.Date, "entry_no": line.Number, "source_type": nullableText(sourceLabel(line.Source)),
			"entry_memo": nullableText(line.EntryMemo), "line_memo": nullableText(line.Memo),
			"debit_cents": line.Debit, "credit_cents": line.Credit,
		}, Drills: map[string]Drill{"entry_no": line.drill(tenant.Company.GetString("slug"))}})
	}
	table.Totals = map[string]any{"net": total}
	return []Table{table}, nil
}

// filterNamedContacts applies the MCP customer/vendor balance contract to the
// aging calculation. Unattributed control balances are retained in staff
// reconciliation reports.
func filterNamedContacts(ctx context.Context, app core.App, company string, contacts map[int64]*contactAging, receivable bool) error {
	role := "is_vendor"
	if receivable {
		role = "is_customer"
	}
	var available []int64
	if err := app.DB().NewQuery("SELECT public_id FROM contacts WHERE company = {:company} AND deleted_at = '' AND " + role + " = TRUE").
		WithContext(ctx).Bind(dbx.Params{"company": company}).Column(&available); err != nil {
		return err
	}
	allowed := make(map[int64]bool, len(available))
	for _, id := range available {
		allowed[id] = true
	}
	for id := range contacts {
		if !allowed[id] {
			delete(contacts, id)
		}
	}
	return nil
}
