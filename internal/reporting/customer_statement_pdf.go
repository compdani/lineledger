package reporting

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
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

type statementColumn struct {
	key, label                string
	weight                    float64
	numeric, fixed, defaultOn bool
}

var openStatementColumns = []statementColumn{
	{"invoice_date", "Date", 11, false, true, true},
	{"invoice_no", "Invoice #", 15, false, true, true},
	{"po", "P.O. #", 12, false, false, false},
	{"memo", "Memo", 32, false, false, true},
	{"terms", "Terms", 10, false, false, false},
	{"due_date", "Due Date", 11, false, false, true},
	{"days_past_due", "Days Past Due", 9, true, false, false},
	{"original", "Original Amount", 17, true, false, true},
	{"paid", "Amount Paid", 13, true, false, false},
	{"balance", "Balance", 14, true, true, true},
}

var activityStatementColumns = []statementColumn{
	{"date", "Date", 12, false, true, true},
	{"type", "Type", 13, false, false, true},
	{"doc_no", "Doc #", 13, false, true, true},
	{"po", "P.O. #", 12, false, false, false},
	{"memo", "Memo", 23, false, false, true},
	{"charges", "Charges", 13, true, true, true},
	{"payments", "Payments", 13, true, true, true},
	{"running", "Balance", 13, true, true, true},
}

// CustomerStatementDocument builds the customer-facing open invoices or
// activity statement with the same AR aging calculations as the staff report.
func CustomerStatementDocument(ctx context.Context, app core.App, tenant *access.AuthorizedTenant, contactID int64, query url.Values, now time.Time) (DocumentPDF, string, error) {
	company := tenant.Company
	var doc DocumentPDF
	contact, err := app.FindFirstRecordByFilter("contacts", "company = {:company} && public_id = {:id} && deleted_at = '' && is_customer = true",
		dbx.Params{"company": company.Id, "id": contactID})
	if errors.Is(err, sql.ErrNoRows) {
		return doc, "", ledger.ErrDocumentNotFound
	}
	if err != nil {
		return doc, "", err
	}
	doc = NewDocumentPDF(company, "Customer Statement", "")
	doc.splitHeader = true
	doc.printHeading = "STATEMENT"
	doc.LoadLogo(app, company)
	doc.Recipient, doc.Address = DocumentContact(contact, "billing")
	doc.RecipientLabel = "Customer Statement For"
	activity := query.Get("type") == "activity"
	start, end, err := CustomerStatementPeriod(company, query, now, activity)
	if err != nil {
		return doc, "", err
	}
	doc.AddDetail("Statement Date", DocumentDate(end))
	if start != "" {
		doc.AddDetail("Period", DocumentDate(start)+" – "+DocumentDate(end))
	} else {
		doc.AddDetail("As Of", DocumentDate(end))
	}

	docs, err := outstandingDocuments(ctx, app, company.Id, end, true)
	if err != nil {
		return doc, "", err
	}
	docs = slices.DeleteFunc(docs, func(d outstandingDocument) bool { return d.ContactID != contactID })
	controls, err := controlBalances(ctx, app, company.Id, end, true)
	if err != nil {
		return doc, "", err
	}
	controls = slices.DeleteFunc(controls, func(c controlBalance) bool { return c.ID != contactID })
	// agingByContact converts the balances in its input to home currency.
	aging, err := agingByContact(docs, controls, doc.Currency, true)
	if err != nil {
		return doc, "", err
	}
	agingRow := aging[contactID]
	if agingRow == nil {
		agingRow = &contactAging{}
	}
	columns := strings.TrimSpace(query.Get("cols"))
	if columns == "" {
		kind := "open-invoices"
		if activity {
			kind = "activity"
		}
		if saved, ok := loadDocumentPDFSettings(company).InvoiceSettings.StatementColumns[kind]; ok && saved != nil {
			columns = "none," + strings.Join(saved, ",")
		}
	}
	if activity {
		doc.Title = "Customer Statement - Activity"
		doc.AddDetail("Type", "Activity")
		err = addStatementActivity(ctx, app, tenant, &doc, contactID, start, end, columns)
	} else {
		doc.Title = "Customer Statement - Open Invoices"
		doc.AddDetail("Type", "Open Invoices")
		err = addStatementInvoices(ctx, app, tenant, &doc, docs, contact.Id, start, columns, agingRow.total)
	}
	if err != nil {
		return doc, "", err
	}
	for i, label := range agingLabels {
		doc.aging = append(doc.aging, documentText{label, DocumentMoney(int64(agingRow.amounts[i]))})
	}
	doc.aging = append(doc.aging, documentText{"Total Due", DocumentMoney(int64(agingRow.total))})
	doc.AddTotal("Total Due", int64(agingRow.total))
	filename := "statement-" + strings.ToLower(strings.Join(strings.Fields(doc.Recipient), "-")) + "-" + end
	return doc, filename, nil
}

// CustomerStatementPeriod resolves the same dates for the preview, PDF and email.
func CustomerStatementPeriod(company *core.Record, query url.Values, now time.Time, activity bool) (string, string, error) {
	location, err := time.LoadLocation(company.GetString("timezone"))
	if err != nil {
		location = time.UTC
	}
	local := now.In(location)
	today := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, time.UTC)
	fiscalMonth := company.GetInt("fiscal_year_start_month")
	if fiscalMonth < 1 || fiscalMonth > 12 {
		fiscalMonth = 1
	}
	preset := strings.TrimSpace(query.Get("range"))
	start := strings.TrimSpace(query.Get("start"))
	end := strings.TrimSpace(query.Get("end"))
	if !activity && query.Get("as_of") != "" {
		end = strings.TrimSpace(query.Get("as_of"))
	}
	if preset == "" && start == "" {
		preset = "all"
		if activity {
			preset = "this_fiscal_year_to_date"
		}
	}
	if preset == "custom" && start == "" && end != "" {
		date, err := parseDate(end)
		if err != nil {
			return "", "", err
		}
		start = time.Date(date.Year(), time.January, 1, 0, 0, 0, 0, time.UTC).Format(time.DateOnly)
	}
	from, to, err := rangeDates(preset, start, end, today, fiscalMonth)
	if err != nil {
		return "", "", err
	}
	if !activity && preset == "all" {
		return "", to.Format(time.DateOnly), nil
	}
	return from.Format(time.DateOnly), to.Format(time.DateOnly), nil
}

func selectStatementColumns(doc *DocumentPDF, available []statementColumn, selected string) []statementColumn {
	selection := strings.Split(selected, ",")
	var columns []statementColumn
	for _, column := range available {
		if column.fixed || (strings.TrimSpace(selected) == "" && column.defaultOn) ||
			slices.ContainsFunc(selection, func(key string) bool { return strings.TrimSpace(key) == column.key }) {
			columns = append(columns, column)
			doc.Columns = append(doc.Columns, DocumentColumn{column.label, column.weight, column.numeric})
		}
	}
	return columns
}

func statementPDFColumns(columns []statementColumn) []statementColumn {
	// An outgoing statement must never include a staff memo.
	return slices.DeleteFunc(slices.Clone(columns), func(column statementColumn) bool { return column.key == "memo" })
}

func appendStatementRow(doc *DocumentPDF, columns []statementColumn, values map[string]string) {
	row := make([]string, len(columns))
	for i, column := range columns {
		row[i] = values[column.key]
	}
	doc.Rows = append(doc.Rows, row)
}

func addStatementInvoices(ctx context.Context, app core.App, tenant *access.AuthorizedTenant, doc *DocumentPDF, invoices []outstandingDocument, contactID, start, selected string, glTotal ledger.Cents) error {
	var metadata []struct {
		PublicID int64  `db:"public_id"`
		PO       string `db:"customer_po"`
		Terms    string `db:"terms"`
	}
	err := app.DB().NewQuery(`
		SELECT i.public_id, i.customer_po, COALESCE(t.name, '') AS terms
		FROM invoices i LEFT JOIN payment_terms t ON t.id = i.terms AND t.company = i.company
		WHERE i.company = {:company} AND i.contact = {:contact} AND i.deleted_at = ''
		  AND i.status IN ('posted', 'partial')`).Bind(dbx.Params{"company": tenant.Company.Id, "contact": contactID}).WithContext(ctx).All(&metadata)
	if err != nil {
		return err
	}
	index := make(map[int64]int, len(metadata))
	for i, row := range metadata {
		index[row.PublicID] = i
	}
	columns := selectStatementColumns(doc, statementPDFColumns(openStatementColumns), selected)
	slices.SortFunc(invoices, func(a, b outstandingDocument) int {
		if order := cmp.Compare(a.Date, b.Date); order != 0 {
			return order
		}
		return cmp.Compare(a.Number, b.Number)
	})
	var forward, listed ledger.Cents
	for _, invoice := range invoices {
		listed += invoice.Balance
		if start != "" && invoice.Date < start {
			forward += invoice.Balance
		}
	}
	if forward != 0 {
		doc.addSummaryRow("Balance forward", DocumentMoney(int64(forward)))
	}
	for _, invoice := range invoices {
		if start != "" && invoice.Date < start {
			continue
		}
		total := invoice.Total
		if invoice.Currency != "" && !strings.EqualFold(invoice.Currency, doc.Currency) {
			rate, ok := ledger.NormalizeFXRate(invoice.Rate)
			if !ok {
				return ledger.ErrInvalidExchangeRate
			}
			total, err = total.MultiplyDecimal(rate, ledger.RoundHalfAwayFromZero)
			if err != nil {
				return err
			}
		}
		row := map[string]string{
			"invoice_date": DocumentDate(invoice.Date), "invoice_no": invoice.Number, "due_date": DocumentDate(invoice.Due),
			"original": DocumentMoney(int64(total)), "paid": DocumentMoney(int64(total - invoice.Balance)),
			"balance": DocumentMoney(int64(invoice.Balance)),
		}
		if invoice.Days > 0 {
			row["days_past_due"] = strconv.Itoa(invoice.Days)
		}
		if i, ok := index[invoice.ID]; ok {
			row["po"], row["terms"] = metadata[i].PO, metadata[i].Terms
		}
		appendStatementRow(doc, columns, row)
	}
	if difference := glTotal - listed; difference != 0 {
		label := "Other balance"
		if difference < 0 {
			label = "Credits on account"
		}
		doc.addSummaryRow(label, DocumentMoney(int64(difference)))
	}
	return nil
}

func addStatementActivity(ctx context.Context, app core.App, tenant *access.AuthorizedTenant, doc *DocumentPDF, id int64, start, end, selected string) error {
	tables, err := ContactStatement(ctx, app, tenant, Parameters{Contact: id, Start: start, End: end, Kind: "ar"})
	if err != nil {
		return err
	}
	table := tables[0]
	columns := selectStatementColumns(doc, statementPDFColumns(activityStatementColumns), selected)
	money := func(values map[string]any, key string) string {
		amount, _ := values[key].(ledger.Cents)
		return DocumentMoney(int64(amount))
	}
	doc.addSummaryRow("Opening Balance", money(table.Totals, "opening"))
	for _, row := range table.Rows {
		values := row.Values
		date, _ := values["date"].(string)
		entry := map[string]string{"date": DocumentDate(date), "running": money(values, "running")}
		for _, key := range []string{"type", "doc_no"} {
			entry[key], _ = values[key].(string)
		}
		entry["po"], _ = values["customer_po"].(string)
		if values["debit"] != ledger.Cents(0) {
			entry["charges"] = money(values, "debit")
		}
		if values["credit"] != ledger.Cents(0) {
			entry["payments"] = money(values, "credit")
		}
		appendStatementRow(doc, columns, entry)
	}
	doc.addSummaryRow("Closing Balance", money(table.Totals, "closing"))
	return nil
}
