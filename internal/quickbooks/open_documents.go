package quickbooks

import (
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
	"time"
)

// OpenInvoiceFormat identifies which of the two accepted open-invoice CSV
// layouts was read.
type OpenInvoiceFormat string

const (
	// OpenInvoiceFormatTemplate is LineLedger's own open-invoice template:
	// customer_display_name, invoice_no, balance_remaining, with optional
	// invoice_date, due_date and memo.
	OpenInvoiceFormatTemplate OpenInvoiceFormat = "template"

	// OpenInvoiceFormatQuickBooksReport is a native QuickBooks Desktop
	// "Open Invoices" report. Its rows are grouped by customer and include
	// Invoice, Payment and Journal lines with an Open Balance.
	OpenInvoiceFormatQuickBooksReport OpenInvoiceFormat = "quickbooks_report"
)

// OpenInvoiceRow is one normalized open invoice. Empty strings are the PHP
// nulls from an absent or blank cell.
//
// Row is the 1-based import row used in diagnostics. Like the Laravel
// importer, the first emitted row is row 2. For a QuickBooks report, rows are
// numbered after netting and emission, exactly as
// OpenInvoicesImporter::run numbers the normalized rows.
//
// BalanceRemainingCents is the exact cent value of RawBalance; HasBalance is
// false when the balance cell is blank or not numeric. A QuickBooks report
// always emits HasBalance true because a positive Open Balance is required.
type OpenInvoiceRow struct {
	Row int `json:"row"`

	CustomerDisplayName   string `json:"customer_display_name"`
	InvoiceNo             string `json:"invoice_no"`
	InvoiceDate           string `json:"invoice_date,omitempty"`
	DueDate               string `json:"due_date,omitempty"`
	BalanceRemainingCents int64  `json:"balance_remaining_cents"`
	HasBalance            bool   `json:"has_balance"`
	RawBalance            string `json:"raw_balance,omitempty"`
	Memo                  string `json:"memo,omitempty"`
	// ContactRecordID names the customer directly when a backup import
	// already linked it. It is never read from a file.
	ContactRecordID string `json:"-"`
}

// OpenInvoicesFile is the parse result for one open-invoices CSV.
type OpenInvoicesFile struct {
	Format                     OpenInvoiceFormat `json:"format"`
	AutoCreateMissingCustomers bool              `json:"auto_create_missing_customers"`
	Rows                       []OpenInvoiceRow  `json:"rows"`
}

// ErrNoOpenInvoiceHeader is returned when a QuickBooks report parse never
// finds its header row. The text matches
// OpenInvoicesImporter::parseQuickBooks.
var ErrNoOpenInvoiceHeader = errors.New(`Could not find a header row. Use the template (customer_display_name, invoice_no, balance_remaining) or a QuickBooks "Open Invoices" report.`)

// ParseOpenInvoices reads either the LineLedger open-invoices template or a
// native QuickBooks Desktop "Open Invoices" report. It is pure: it performs no
// tenant lookups and no writes.
//
// The format is selected the way OpenInvoicesImporter::isQuickBooksFormat does
// it: within the first 15 records, a customer_display_name header wins and a
// row containing both Open Balance and Type selects the report. A report sets
// AutoCreateMissingCustomers because the customer name printed by QuickBooks is
// authoritative.
//
// Report rows are grouped under the customer name in column 0; a column-0
// value starting with "total" ends the group. Missing and zero Open Balances
// are skipped. Each customer's negative lines (payments and credits) are netted
// against the positive lines oldest-first, and only lines with a remaining
// balance are emitted. An item without a Num falls back to
// "OB-<customer>-<n>", where n counts every sorted positive item, including
// ones the credit fully covered, matching netOpenItems.
//
// Template rows use the CsvParser::parse rules: headers are case-insensitive,
// a BOM is stripped, Windows-1252 cells are decoded, values are trimmed, blank
// rows are skipped and the required headers are customer_display_name,
// invoice_no and balance_remaining. A blank or non-numeric balance is kept with
// HasBalance false so the importer can report it; a balance that overflows
// int64 cents is an error.
func ParseOpenInvoices(r io.Reader) (OpenInvoicesFile, error) {
	if r == nil {
		return OpenInvoicesFile{}, errors.New("quickbooks: parse open invoices: nil reader")
	}

	records, err := readOpenDocumentCSV(r, "open invoices")
	if err != nil {
		return OpenInvoicesFile{}, err
	}

	if openInvoiceFormat(records) == OpenInvoiceFormatQuickBooksReport {
		return parseQuickBooksOpenInvoices(records)
	}

	return parseTemplateOpenInvoices(records)
}

func readOpenDocumentCSV(r io.Reader, label string) ([][]string, error) {
	reader := csv.NewReader(r)
	reader.FieldsPerRecord = -1
	reader.LazyQuotes = true

	records, err := reader.ReadAll()
	if err != nil {
		return nil, fmt.Errorf("quickbooks: read %s CSV: %w", label, err)
	}
	return records, nil
}

// openInvoiceFormat mirrors isQuickBooksFormat. Detection is limited to the
// first 15 records, and the template header wins when a record carries both
// accepted header sets.
func openInvoiceFormat(records [][]string) OpenInvoiceFormat {
	limit := len(records)
	if limit > 15 {
		limit = 15
	}

	for _, record := range records[:limit] {
		columns := headerMap(record)

		if _, ok := columns["customer_display_name"]; ok {
			return OpenInvoiceFormatTemplate
		}
		_, open := columns["open balance"]
		_, typ := columns["type"]
		if open && typ {
			return OpenInvoiceFormatQuickBooksReport
		}
	}

	return OpenInvoiceFormatTemplate
}

func parseTemplateOpenInvoices(records [][]string) (OpenInvoicesFile, error) {
	headers, columns, err := openDocumentTemplateHeader(records, []string{
		"customer_display_name", "invoice_no", "balance_remaining",
	})
	if err != nil {
		return OpenInvoicesFile{}, err
	}

	file := OpenInvoicesFile{
		Format:                     OpenInvoiceFormatTemplate,
		AutoCreateMissingCustomers: false,
		Rows:                       make([]OpenInvoiceRow, 0),
	}

	for _, cells := range records[1:] {
		// CsvParser keeps a row when any header-covered cell is non-blank;
		// cells past the header do not count.
		if !itemsRowHasValue(cells, len(headers)) {
			continue
		}

		rowNumber := len(file.Rows) + 2
		rawBalance := cell(cells, columns, "balance_remaining")
		balance, hasBalance, err := openDocumentTemplateCents(rawBalance, "open invoices", rowNumber)
		if err != nil {
			return OpenInvoicesFile{}, err
		}

		file.Rows = append(file.Rows, OpenInvoiceRow{
			Row:                   rowNumber,
			CustomerDisplayName:   cell(cells, columns, "customer_display_name"),
			InvoiceNo:             cell(cells, columns, "invoice_no"),
			InvoiceDate:           cell(cells, columns, "invoice_date"),
			DueDate:               cell(cells, columns, "due_date"),
			BalanceRemainingCents: balance,
			HasBalance:            hasBalance,
			RawBalance:            rawBalance,
			Memo:                  cell(cells, columns, "memo"),
		})
	}

	return file, nil
}

// openDocumentTemplateHeader applies the CsvParser::parse header rules: the
// first record is the header, names are lower-cased and trimmed, and a later
// duplicate header replaces an earlier one. An empty input is the file-level
// "CSV file is empty." error; missing required columns are reported in the
// required list's order.
func openDocumentTemplateHeader(records [][]string, required []string) ([]string, map[string]int, error) {
	if len(records) == 0 {
		return nil, nil, errors.New("CSV file is empty.")
	}

	header := records[0]
	headers := make([]string, len(header))
	columns := make(map[string]int, len(header))
	for i, value := range header {
		key := strings.ToLower(normalizeCell(value))
		headers[i] = key
		if key == "" {
			continue
		}
		// CsvParser's per-row assignment makes the last duplicate header win.
		columns[key] = i
	}

	missing := make([]string, 0, len(required))
	for _, wanted := range required {
		if !containsHeader(headers, wanted) {
			missing = append(missing, wanted)
		}
	}
	if len(missing) > 0 {
		return nil, nil, errors.New("CSV is missing required column(s): " + strings.Join(missing, ", "))
	}

	return headers, columns, nil
}

// openDocumentTemplateCents mirrors CsvParser::parseCents for a template
// balance: blank and non-numeric values are not a balance. Unlike PHP's float
// cast, a value that does not fit in int64 cents is an error.
func openDocumentTemplateCents(raw, label string, rowNumber int) (int64, bool, error) {
	if raw == "" {
		return 0, false, nil
	}

	cents, status := parseJournalCents(raw)
	switch status {
	case journalCentsOK:
		return cents, true, nil
	case journalCentsOverflow:
		return 0, false, fmt.Errorf(
			"quickbooks: %s row %d: balance_remaining %q exceeds int64 cents",
			label, rowNumber, raw,
		)
	default:
		return 0, false, nil
	}
}

type openInvoiceItem struct {
	num  string
	date string
	due  string
	open int64
}

type openInvoiceGroup struct {
	customer string
	items    []openInvoiceItem
}

// parseQuickBooksOpenInvoices mirrors OpenInvoicesImporter::parseQuickBooks and
// netOpenItems. Groups keep their first-encounter order because it is the
// report's customer order.
func parseQuickBooksOpenInvoices(records [][]string) (OpenInvoicesFile, error) {
	columns := map[string]int(nil)
	headerIndex := -1

	for i, record := range records {
		if blankCSVLine(record) {
			continue
		}
		candidate := headerMap(record)
		_, open := candidate["open balance"]
		_, typ := candidate["type"]
		if open && typ {
			columns = candidate
			headerIndex = i
			break
		}
	}

	if columns == nil {
		return OpenInvoicesFile{}, ErrNoOpenInvoiceHeader
	}

	groups := make([]openInvoiceGroup, 0)
	groupIndex := make(map[string]int)
	current := ""

	for _, cells := range records[headerIndex+1:] {
		if blankCSVLine(cells) {
			continue
		}

		section := openDocumentValueAt(cells, 0)
		if section != "" {
			if strings.HasPrefix(strings.ToLower(section), "total") {
				current = ""
			} else {
				current = section
			}
			continue
		}

		if current == "" {
			continue
		}

		rawOpen := cell(cells, columns, "open balance")
		open, status := parseJournalCents(rawOpen)
		switch status {
		case journalCentsOverflow:
			return OpenInvoicesFile{}, fmt.Errorf(
				"quickbooks: open invoices: open balance %q exceeds int64 cents", rawOpen,
			)
		case journalCentsOK:
			// Keep going; zero balances are skipped below.
		default:
			continue
		}
		if open == 0 {
			continue
		}

		index, ok := groupIndex[current]
		if !ok {
			index = len(groups)
			groupIndex[current] = index
			groups = append(groups, openInvoiceGroup{customer: current})
		}
		groups[index].items = append(groups[index].items, openInvoiceItem{
			num:  cell(cells, columns, "num"),
			date: cell(cells, columns, "date"),
			due:  cell(cells, columns, "due date"),
			open: open,
		})
	}

	file := OpenInvoicesFile{
		Format:                     OpenInvoiceFormatQuickBooksReport,
		AutoCreateMissingCustomers: true,
		Rows:                       make([]OpenInvoiceRow, 0),
	}

	for _, group := range groups {
		positives := make([]openInvoiceItem, 0, len(group.items))
		var credit int64
		for _, item := range group.items {
			switch {
			case item.open > 0:
				positives = append(positives, item)
			case item.open < 0:
				credit -= item.open
			}
		}

		// PHP 8's usort is stable, so equal dates keep report order.
		sort.SliceStable(positives, func(i, j int) bool {
			return sortableDate(positives[i].date) < sortableDate(positives[j].date)
		})

		for index, item := range positives {
			applied := item.open
			if credit < applied {
				applied = credit
			}
			credit -= applied
			remaining := item.open - applied
			if remaining <= 0 {
				continue
			}

			invoiceNo := item.num
			if invoiceNo == "" {
				invoiceNo = fmt.Sprintf("OB-%s-%d", group.customer, index+1)
			}

			file.Rows = append(file.Rows, OpenInvoiceRow{
				Row:                   len(file.Rows) + 2,
				CustomerDisplayName:   group.customer,
				InvoiceNo:             invoiceNo,
				InvoiceDate:           item.date,
				DueDate:               item.due,
				BalanceRemainingCents: remaining,
				HasBalance:            true,
				RawBalance:            formatOpenDocumentCents(remaining),
			})
		}
	}

	return file, nil
}

// openDocumentValueAt mirrors valueAt: the trimmed and decoded cell, or "" when
// the index is absent or the cell is blank.
func openDocumentValueAt(cells []string, index int) string {
	if index < 0 || index >= len(cells) {
		return ""
	}
	return normalizeCell(cells[index])
}

// sortableDate mirrors OpenInvoicesImporter::sortableDate: a parseable date is
// normalized to YYYY-MM-DD; an unparseable value sorts as its raw text.
func sortableDate(value string) string {
	trimmed := trimCell(value)
	if trimmed == "" {
		return ""
	}

	for _, layout := range []string{
		"2006-01-02",
		"2006/01/02",
		"01/02/2006",
		"1/2/2006",
		"January 2, 2006",
		"Jan 2, 2006",
		"2 January 2006",
		"02-Jan-2006",
		"2006-01-02 15:04:05",
	} {
		if parsed, err := time.Parse(layout, trimmed); err == nil {
			return parsed.Format("2006-01-02")
		}
	}

	return value
}

// formatOpenDocumentCents renders cents the way
// number_format($remaining / 100, 2, '.', ”) does: no thousands separator.
func formatOpenDocumentCents(cents int64) string {
	sign := ""
	abs := cents
	if abs < 0 {
		sign = "-"
		abs = -abs
	}
	return fmt.Sprintf("%s%d.%02d", sign, abs/100, abs%100)
}

// OpenBillRow is one normalized open bill. Empty strings are the PHP nulls from
// an absent or blank cell.
//
// Row is the 1-based import row used in diagnostics; the first data row is 2.
// BalanceRemainingCents is the exact cent value of RawBalance; HasBalance is
// false when the balance cell is blank or not numeric.
type OpenBillRow struct {
	Row int `json:"row"`

	VendorDisplayName     string `json:"vendor_display_name"`
	BillNo                string `json:"bill_no"`
	VendorReference       string `json:"vendor_reference,omitempty"`
	BillDate              string `json:"bill_date,omitempty"`
	DueDate               string `json:"due_date,omitempty"`
	BalanceRemainingCents int64  `json:"balance_remaining_cents"`
	HasBalance            bool   `json:"has_balance"`
	RawBalance            string `json:"raw_balance,omitempty"`
	Memo                  string `json:"memo,omitempty"`
	// ContactRecordID names the vendor directly when a backup import already
	// linked it. It is never read from a file.
	ContactRecordID string `json:"-"`
}

// OpenBillsFile is the parse result for one open-bills CSV.
type OpenBillsFile struct {
	Rows []OpenBillRow `json:"rows"`
}

// ParseOpenBills reads a LineLedger open-bills template CSV:
// vendor_display_name, bill_no and balance_remaining are required, with
// optional vendor_reference, bill_date, due_date and memo. It mirrors
// OpenBillsImporter plus CsvParser::parse, so headers are case-insensitive, a
// BOM is stripped, Windows-1252 cells are decoded, values are trimmed and
// completely blank rows are skipped.
//
// The first record is the header. An empty input returns "CSV file is empty.";
// a header without a required column returns
// "CSV is missing required column(s): ...". A balance that overflows int64
// cents is an error; blank and non-numeric balances are kept with HasBalance
// false for the importer to report.
//
// Parsing stops at the normalized row shape: no tenant lookups or writes happen
// here.
func ParseOpenBills(r io.Reader) (OpenBillsFile, error) {
	if r == nil {
		return OpenBillsFile{}, errors.New("quickbooks: parse open bills: nil reader")
	}

	records, err := readOpenDocumentCSV(r, "open bills")
	if err != nil {
		return OpenBillsFile{}, err
	}

	headers, columns, err := openDocumentTemplateHeader(records, []string{
		"vendor_display_name", "bill_no", "balance_remaining",
	})
	if err != nil {
		return OpenBillsFile{}, err
	}

	bills := OpenBillsFile{Rows: make([]OpenBillRow, 0)}

	for _, cells := range records[1:] {
		if !itemsRowHasValue(cells, len(headers)) {
			continue
		}

		rowNumber := len(bills.Rows) + 2
		rawBalance := cell(cells, columns, "balance_remaining")
		balance, hasBalance, err := openDocumentTemplateCents(rawBalance, "open bills", rowNumber)
		if err != nil {
			return OpenBillsFile{}, err
		}

		bills.Rows = append(bills.Rows, OpenBillRow{
			Row:                   rowNumber,
			VendorDisplayName:     cell(cells, columns, "vendor_display_name"),
			BillNo:                cell(cells, columns, "bill_no"),
			VendorReference:       cell(cells, columns, "vendor_reference"),
			BillDate:              cell(cells, columns, "bill_date"),
			DueDate:               cell(cells, columns, "due_date"),
			BalanceRemainingCents: balance,
			HasBalance:            hasBalance,
			RawBalance:            rawBalance,
			Memo:                  cell(cells, columns, "memo"),
		})
	}

	return bills, nil
}
