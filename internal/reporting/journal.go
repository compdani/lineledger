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
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/ledger"
)

// The journal includes posted reversals. Voiding a document must reverse its
// impact in the reversal period without rewriting the original period.
type postedLine struct {
	ID           int64        `db:"line_id"`
	EntryID      int64        `db:"entry_id"`
	Account      int64        `db:"account_id"`
	Contact      int64        `db:"contact_id"`
	SourceID     int64        `db:"source_id"`
	Order        int          `db:"line_order"`
	Date         string       `db:"entry_date"`
	Number       string       `db:"entry_no"`
	EntryMemo    string       `db:"entry_memo"`
	Memo         string       `db:"line_memo"`
	Code         string       `db:"account_code"`
	Name         string       `db:"account_name"`
	ContactName  string       `db:"contact_name"`
	Source       string       `db:"source_kind"`
	Debit        ledger.Cents `db:"debit"`
	Credit       ledger.Cents `db:"credit"`
	Vendor       bool         `db:"is_vendor"`
	Void         bool         `db:"is_void"`
	VoidReversal bool         `db:"is_void_reversal"`
}

func journalLines(ctx context.Context, app core.App, company string, p Parameters) ([]postedLine, error) {
	params := dbx.Params{"company": company, "start": p.Start, "end": p.End}
	dimensions, err := lineDimensions(app, ledger.CollectionJournalLines, company, p, params)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ledger.ErrDocumentNotFound
		}
		return nil, err
	}
	filter := "l.company = {:company} AND l.is_posted = TRUE AND j.is_posted = TRUE AND l.entry_date BETWEEN {:start} AND {:end}" + dimensions
	if p.Account != 0 {
		filter += " AND a.public_id = {:account}"
		params["account"] = p.Account
	}
	if p.Contact != 0 {
		filter += " AND c.public_id = {:contact}"
		params["contact"] = p.Contact
	}
	if p.Source != "" {
		source, ok := transactionSource(p.Source)
		if !ok {
			return nil, fmt.Errorf("%w: unknown transaction source", ledger.ErrInvalidCommand)
		}
		if source == "journal" {
			filter += " AND j.source_kind IN ('', 'manual')"
		} else {
			filter += " AND j.source_kind = {:source}"
			params["source"] = source
		}
	}
	var lines []postedLine
	err = app.DB().NewQuery(`
		SELECT l.public_id AS line_id, j.public_id AS entry_id, a.public_id AS account_id,
			COALESCE(c.public_id, 0) AS contact_id, COALESCE(c.display_name, '') AS contact_name,
			j.source_public_id AS source_id, j.source_kind, l.entry_date, j.entry_no, l.line_order,
			j.memo AS entry_memo, l.memo AS line_memo, a.code AS account_code, a.name AS account_name,
			COALESCE(c.is_vendor, FALSE) AS is_vendor, j.voided_at != '' AS is_void, voided.id IS NOT NULL AS is_void_reversal,
			CAST(l.debit_cents AS INTEGER) AS debit, CAST(l.credit_cents AS INTEGER) AS credit
		FROM journal_lines l
		JOIN journal_entries j ON j.id = l.journal_entry AND j.company = l.company
		JOIN accounts a ON a.id = l.account AND a.company = l.company
		LEFT JOIN contacts c ON c.id = l.contact AND c.company = l.company
		LEFT JOIN journal_entries voided ON voided.id = j.reverses_entry AND voided.company = j.company
			AND voided.reversed_by_entry = j.id AND voided.voided_at != ''
		WHERE ` + filter + `
		ORDER BY l.entry_date, l.public_id`).Bind(params).WithContext(ctx).All(&lines)
	return lines, err
}

var sourceNames = map[string]string{
	"Invoice": "invoice", "CreditMemo": "credit_memo", "CustomerReceipt": "customer_receipt",
	"SalesReceipt": "sales_receipt", "Bill": "bill", "BillPayment": "bill_payment",
	"VendorCredit": "vendor_credit", "Expense": "expense", "Cheque": "cheque",
	"Deposit": "deposit", "BankTransfer": "transfer", "Transfer": "transfer",
}

func transactionSource(name string) (string, bool) {
	if name == "journal" {
		return name, true
	}
	if kind, ok := sourceNames[name]; ok {
		return kind, true
	}
	for _, kind := range sourceNames {
		if name == kind {
			return name, true
		}
	}
	return "", false
}

func newTable(key string, columns ...Column) Table {
	return Table{Key: key, Columns: columns, Rows: []Row{}}
}

func (line postedLine) drill(slug string) Drill {
	return companyDrill(slug, "/journal-entries/"+strconv.FormatInt(line.EntryID, 10), nil)
}

func companyDrill(slug, path string, query url.Values) Drill {
	return Drill{Path: "/companies/" + slug + path, Query: query}
}

func debitCredit(lines []postedLine) (ledger.Cents, ledger.Cents, error) {
	var debit, credit ledger.Cents
	for _, line := range lines {
		var err error
		debit, err = debit.Add(line.Debit)
		if err != nil {
			return 0, 0, err
		}
		credit, err = credit.Add(line.Credit)
		if err != nil {
			return 0, 0, err
		}
	}
	return debit, credit, nil
}

func pageBounds(length int, p Parameters) (int, int) {
	if p.PerPage == 0 {
		return 0, length
	}
	start := min(length, (p.Page-1)*p.PerPage)
	return start, min(length, start+p.PerPage)
}

func GeneralLedger(ctx context.Context, app core.App, tenant *access.AuthorizedTenant, p Parameters) ([]Table, error) {
	lines, err := journalLines(ctx, app, tenant.Company.Id, p)
	if err != nil {
		return nil, err
	}
	slug := tenant.Company.GetString("slug")
	if p.Account != 0 {
		return singleAccountLedger(ctx, app, tenant.Company, p, lines)
	}

	slices.SortStableFunc(lines, func(a, b postedLine) int {
		if order := cmp.Compare(a.Date, b.Date); order != 0 {
			return order
		}
		if order := cmp.Compare(a.EntryID, b.EntryID); order != 0 {
			return order
		}
		if order := cmp.Compare(a.Order, b.Order); order != 0 {
			return order
		}
		return cmp.Compare(a.ID, b.ID)
	})
	var entries [][]postedLine
	for _, line := range lines {
		if len(entries) == 0 || entries[len(entries)-1][0].EntryID != line.EntryID {
			entries = append(entries, []postedLine{line})
		} else {
			entries[len(entries)-1] = append(entries[len(entries)-1], line)
		}
	}
	headers := newTable("entries", Column{"date", "Date", Date}, Column{"entry_no", "Entry #", Text},
		Column{"memo", "Memo", Text}, Column{"total_debit", "Debit", Cents}, Column{"total_credit", "Credit", Cents})
	detail := newTable("lines", Column{"entry_no", "Entry #", Text}, Column{"account_code", "Account Code", Text},
		Column{"account_name", "Account Name", Text}, Column{"memo", "Memo", Text}, Column{"debit", "Debit", Cents}, Column{"credit", "Credit", Cents})
	start, end := pageBounds(len(entries), p)
	for _, entry := range entries[start:end] {
		header := entry[0]
		debit, credit, err := debitCredit(entry)
		if err != nil {
			return nil, err
		}
		drills := map[string]Drill{"entry_no": header.drill(slug)}
		headers.Rows = append(headers.Rows, Row{Values: map[string]any{
			"date": header.Date, "entry_no": header.Number, "memo": nullableText(header.EntryMemo),
			"total_debit": debit, "total_credit": credit,
		}, Drills: drills})
		for _, line := range entry {
			detail.Rows = append(detail.Rows, Row{Values: map[string]any{
				"entry_no": line.Number, "account_code": line.Code, "account_name": line.Name,
				"memo": nullableText(line.Memo), "debit": line.Debit, "credit": line.Credit,
			}, Drills: drills})
		}
	}
	debit, credit, err := debitCredit(lines)
	if err != nil {
		return nil, err
	}
	headers.Totals = map[string]any{"total_debit": debit, "total_credit": credit, "entry_count": len(entries), "line_count": len(lines)}
	return []Table{headers, detail}, nil
}

func singleAccountLedger(ctx context.Context, app core.App, company *core.Record, p Parameters, lines []postedLine) ([]Table, error) {
	account, err := app.FindFirstRecordByFilter(ledger.CollectionAccounts, "company = {:company} && public_id = {:account}", dbx.Params{
		"company": company.Id, "account": p.Account,
	})
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ledger.ErrDocumentNotFound
		}
		return nil, err
	}
	sign := ledger.Cents(1)
	if account.GetString("normal_balance") == "credit" {
		sign = -1
	}
	startDate, _ := time.Parse(time.DateOnly, p.Start)
	openingStart := "0001-01-01"
	switch account.GetString("type") {
	case "income", "expense":
		month := company.GetInt("fiscal_year_start_month")
		if month < 1 || month > 12 {
			month = 1
		}
		openingStart = fiscalStart(startDate, month).Format(time.DateOnly)
	}
	var opening ledger.Cents
	err = app.DB().NewQuery(`
		SELECT COALESCE(SUM(CAST(l.debit_cents AS INTEGER) - CAST(l.credit_cents AS INTEGER)), 0)
		FROM journal_lines l
		JOIN journal_entries j ON j.id = l.journal_entry AND j.company = l.company
		WHERE l.company = {:company} AND l.account = {:account} AND l.is_posted = TRUE AND j.is_posted = TRUE
		  AND l.entry_date >= {:first} AND l.entry_date < {:start}`).Bind(dbx.Params{
		"company": company.Id, "account": account.Id, "first": openingStart, "start": p.Start,
	}).WithContext(ctx).Row(&opening)
	if err != nil {
		return nil, err
	}
	opening, err = ledger.NewCents(int64(opening * sign))
	if err != nil {
		return nil, err
	}
	start, end := pageBounds(len(lines), p)
	contra, err := contraAccounts(ctx, app, company.Id, account.Id, lines[start:end])
	if err != nil {
		return nil, err
	}
	table := newTable("lines", Column{"date", "Date", Date}, Column{"entry_no", "Entry #", Text}, Column{"memo", "Memo", Text},
		Column{"split", "Split", Text}, Column{"debit", "Debit", Cents}, Column{"credit", "Credit", Cents}, Column{"running", "Balance", Cents})
	running, pageOpening := opening, opening
	for i, line := range lines {
		if i == start {
			pageOpening = running
		}
		running, err = running.Add((line.Debit - line.Credit) * sign)
		if err != nil {
			return nil, err
		}
		if i < start || i >= end {
			continue
		}
		memo := line.Memo
		if memo == "" {
			memo = line.EntryMemo
		}
		table.Rows = append(table.Rows, Row{Values: map[string]any{
			"date": line.Date, "entry_no": line.Number, "memo": nullableText(memo), "split": contra[line.EntryID],
			"debit": line.Debit, "credit": line.Credit, "running": running,
		}, Drills: map[string]Drill{"entry_no": line.drill(company.GetString("slug"))}})
	}
	if start == len(lines) {
		pageOpening = running
	}
	table.Totals = map[string]any{"opening": opening, "page_opening": pageOpening, "closing": running, "line_count": len(lines)}
	return []Table{table}, nil
}

func contraAccounts(ctx context.Context, app core.App, company, account string, lines []postedLine) (map[int64]string, error) {
	result := make(map[int64]string)
	if len(lines) == 0 {
		return result, nil
	}
	ids := make([]string, 0, len(lines))
	seen := make(map[int64]bool)
	for _, line := range lines {
		if !seen[line.EntryID] {
			seen[line.EntryID] = true
			ids = append(ids, strconv.FormatInt(line.EntryID, 10))
		}
	}
	var rows []struct {
		ID    int64  `db:"entry_id"`
		Label string `db:"label"`
	}
	err := app.DB().NewQuery(`
		SELECT j.public_id AS entry_id,
			CASE WHEN COUNT(DISTINCT a.id) > 1 THEN '—Split—' ELSE MIN(a.name) END AS label
		FROM journal_entries j
		JOIN journal_lines l ON l.journal_entry = j.id AND l.company = j.company
		JOIN accounts a ON a.id = l.account AND a.company = j.company
		WHERE j.company = {:company} AND a.id != {:account}
		  AND j.public_id IN (` + strings.Join(ids, ",") + `)
		GROUP BY j.public_id`).Bind(dbx.Params{"company": company, "account": account}).WithContext(ctx).All(&rows)
	for _, row := range rows {
		result[row.ID] = row.Label
	}
	return result, err
}

func Transactions(ctx context.Context, app core.App, tenant *access.AuthorizedTenant, p Parameters) ([]Table, error) {
	lines, err := journalLines(ctx, app, tenant.Company.Id, p)
	if err != nil {
		return nil, err
	}
	grouped := p.Group != "" && p.Group != "none"
	table := newTable("transactions", Column{"date", "Date", Date}, Column{"entry_no", "Entry #", Text},
		Column{"account", "Account", Text}, Column{"name", "Name", Text}, Column{"memo", "Memo", Text},
		Column{"debit", "Debit", Cents}, Column{"credit", "Credit", Cents})
	var groups []Table
	if grouped {
		table.Columns = append([]Column{{"group", "Group", Text}}, table.Columns...)
		slices.SortStableFunc(lines, func(a, b postedLine) int {
			switch p.Group {
			case "account":
				if order := cmp.Compare(a.Code, b.Code); order != 0 {
					return order
				}
				return cmp.Compare(a.Account, b.Account)
			case "contact":
				if a.Contact == 0 && b.Contact != 0 {
					return 1
				}
				if a.Contact != 0 && b.Contact == 0 {
					return -1
				}
				if order := cmp.Compare(a.ContactName, b.ContactName); order != 0 {
					return order
				}
				return cmp.Compare(a.Contact, b.Contact)
			case "source":
				return cmp.Compare(sourceLabel(a.Source), sourceLabel(b.Source))
			}
			return 0
		})
		subtotals := newTable("groups", Column{"group", "Group", Text}, Column{"debit", "Debit", Cents},
			Column{"credit", "Credit", Cents}, Column{"count", "Count", Integer})
		for i := 0; i < len(lines); {
			key, label := transactionGroup(lines[i], p.Group)
			end := i + 1
			for end < len(lines) {
				next, _ := transactionGroup(lines[end], p.Group)
				if next != key {
					break
				}
				end++
			}
			debit, credit, err := debitCredit(lines[i:end])
			if err != nil {
				return nil, err
			}
			subtotals.Rows = append(subtotals.Rows, Row{Values: map[string]any{
				"group": label, "debit": debit, "credit": credit, "count": end - i,
			}})
			i = end
		}
		groups = []Table{subtotals}
	}
	slug := tenant.Company.GetString("slug")
	start, end := pageBounds(len(lines), p)
	for _, line := range lines[start:end] {
		memo := line.Memo
		if memo == "" {
			memo = line.EntryMemo
		}
		var name any
		if line.Contact != 0 {
			name = line.ContactName
		}
		values := map[string]any{
			"date": line.Date, "entry_no": line.Number, "account": accountLabel(line), "name": name,
			"memo": nullableText(memo), "debit": line.Debit, "credit": line.Credit,
		}
		if grouped {
			_, values["group"] = transactionGroup(line, p.Group)
		}
		table.Rows = append(table.Rows, Row{Values: values, Drills: map[string]Drill{"entry_no": line.drill(slug)}})
	}
	debit, credit, err := debitCredit(lines)
	if err != nil {
		return nil, err
	}
	table.Totals = map[string]any{"debit": debit, "credit": credit, "line_count": len(lines)}
	return append([]Table{table}, groups...), nil
}

func accountLabel(line postedLine) string {
	if line.Code == "" {
		return line.Name
	}
	return line.Code + " — " + line.Name
}

func nullableText(value string) any {
	if value == "" {
		return nil
	}
	return value
}

func transactionGroup(line postedLine, group string) (string, string) {
	switch group {
	case "account":
		return strconv.FormatInt(line.Account, 10), accountLabel(line)
	case "contact":
		label := line.ContactName
		if line.Contact == 0 {
			label = "(No name)"
		}
		return strconv.FormatInt(line.Contact, 10), label
	case "source":
		if label := sourceLabel(line.Source); label != "" {
			return label, label
		}
		return "", "Journal entry"
	default:
		return line.Date[:7], line.Date[:7]
	}
}

func sourceLabel(kind string) string {
	switch kind {
	case "", "manual":
		return ""
	case "transfer":
		return "Transfer"
	}
	for name, source := range sourceNames {
		if source == kind {
			return name
		}
	}
	return kind
}
