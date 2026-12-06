package quickbooks

import (
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/encoding/charmap"
)

// ErrNotJournalCSV is the file-level diagnostic when no Journal header row is
// found. The text matches StreamingGeneralLedgerReader::readCsv so callers can
// show the same instruction to export the Journal report. An account-grouped
// General Ledger export fails this check because it has no Account column
// paired with Debit, Credit, or Amount.
var ErrNotJournalCSV = errors.New(`Could not find a column header row. Export the QuickBooks "Journal" report to CSV — it has Account and Debit/Credit columns. (The General Ledger report is organised by account and cannot be imported directly.)`)

// JournalLine is one split row. Account is the source label, including a
// QuickBooks "NUMBER · NAME" or colon path, and is not rewritten. DebitCents
// and CreditCents are exact integer cents. Name is the line contact; Memo is
// the line memo. Empty strings are the PHP nulls from an absent or blank cell.
type JournalLine struct {
	Account     string `json:"account"`
	DebitCents  int64  `json:"debit_cents"`
	CreditCents int64  `json:"credit_cents"`
	Name        string `json:"name,omitempty"`
	Memo        string `json:"memo,omitempty"`
	// AccountRecordID and ContactRecordID name the company's account and
	// contact exactly when the source already links them, as a restored
	// QuickBooks backup does. Parsed files leave them empty, and Account and
	// Name are matched by label instead.
	AccountRecordID string `json:"-"`
	ContactRecordID string `json:"-"`
}

// JournalTransaction is one QuickBooks Journal transaction, yielded in source
// order. Key is the group identifier later used by
// GeneralLedgerReplayImporter::hash: the Trans # when that column exists and
// the cell is non-empty, otherwise Type|Num|Date with a blank type stored as
// TXN. Type, Num, Date, Name, and Memo come from the row that starts the
// group. Lines stay in file order.
//
// Parsing stops at that normalized shape. It does not hash, dedupe, resolve
// accounts, skip zero-dollar transactions, post, or read IIF.
type JournalTransaction struct {
	Key   string        `json:"key"`
	Type  string        `json:"type,omitempty"`
	Num   string        `json:"num,omitempty"`
	Date  string        `json:"date,omitempty"`
	Name  string        `json:"name,omitempty"`
	Memo  string        `json:"memo,omitempty"`
	Lines []JournalLine `json:"lines"`
	// ContactRecordID is the exact company contact for Name, when known.
	ContactRecordID string `json:"-"`
}

// JournalCSVReader streams a QuickBooks Desktop Journal CSV. The reader keeps
// the open transaction and, at most, the following start row. It does not
// accumulate the file.
type JournalCSVReader struct {
	csv            *csv.Reader
	cols           map[string]int
	hasDebitCredit bool
	hasTrans       bool
	pending        []string
	stop           error
}

// NewJournalCSVReader scans preamble rows until it finds a Journal header.
// Report titles, blank rows, padding columns, quoted fields, a leading UTF-8
// BOM, and Windows-1252 data cells are accepted. A nil reader is an error.
// A CSV that never names Account plus Debit, Credit, or Amount returns
// ErrNotJournalCSV, including a General Ledger export and an Account Listing.
func NewJournalCSVReader(r io.Reader) (*JournalCSVReader, error) {
	if r == nil {
		return nil, errors.New("quickbooks: read journal CSV: nil reader")
	}

	reader := csv.NewReader(r)
	reader.FieldsPerRecord = -1
	reader.LazyQuotes = true

	for {
		record, err := reader.Read()
		if errors.Is(err, io.EOF) {
			return nil, ErrNotJournalCSV
		}
		if err != nil {
			return nil, fmt.Errorf("quickbooks: read journal CSV: %w", err)
		}
		if blankCSVLine(record) {
			continue
		}

		cols, ok := journalColumnMap(record)
		if !ok {
			continue
		}

		_, debit := cols["debit"]
		_, credit := cols["credit"]
		_, trans := cols["trans"]

		return &JournalCSVReader{
			csv:            reader,
			cols:           cols,
			hasDebitCredit: debit && credit,
			hasTrans:       trans,
		}, nil
	}
}

// Next returns the next normalized transaction. io.EOF means the file is
// exhausted. A later Next repeats the same terminal error.
func (r *JournalCSVReader) Next() (JournalTransaction, error) {
	if r.stop != nil {
		return JournalTransaction{}, r.stop
	}

	txn, err := r.nextTransaction()
	if err != nil {
		r.stop = err
		return JournalTransaction{}, err
	}

	return txn, nil
}

func (r *JournalCSVReader) nextTransaction() (JournalTransaction, error) {
	start, err := r.nextStart()
	if err != nil {
		return JournalTransaction{}, err
	}

	txn, err := r.transactionFrom(start)
	if err != nil {
		return JournalTransaction{}, err
	}

	for {
		row, err := r.readRow()
		if errors.Is(err, io.EOF) {
			return txn, nil
		}
		if err != nil {
			return JournalTransaction{}, err
		}
		if r.startsTransaction(row) {
			r.pending = row
			return txn, nil
		}
		if err := r.appendLine(&txn, row); err != nil {
			return JournalTransaction{}, err
		}
	}
}

func (r *JournalCSVReader) nextStart() ([]string, error) {
	for {
		row, err := r.readRow()
		if err != nil {
			return nil, err
		}
		if r.startsTransaction(row) {
			return row, nil
		}
	}
}

func (r *JournalCSVReader) readRow() ([]string, error) {
	if r.pending != nil {
		row := r.pending
		r.pending = nil
		return row, nil
	}

	for {
		record, err := r.csv.Read()
		if errors.Is(err, io.EOF) {
			return nil, io.EOF
		}
		if err != nil {
			return nil, fmt.Errorf("quickbooks: read journal CSV: %w", err)
		}
		if blankCSVLine(record) {
			continue
		}
		return append([]string(nil), record...), nil
	}
}

func (r *JournalCSVReader) startsTransaction(row []string) bool {
	if r.hasTrans {
		return journalCell(row, r.cols, "trans") != ""
	}
	return journalCell(row, r.cols, "type") != "" || journalCell(row, r.cols, "date") != ""
}

func (r *JournalCSVReader) transactionFrom(row []string) (JournalTransaction, error) {
	txn := JournalTransaction{
		Key:   journalCell(row, r.cols, "trans"),
		Type:  journalCell(row, r.cols, "type"),
		Num:   journalCell(row, r.cols, "num"),
		Date:  journalCell(row, r.cols, "date"),
		Name:  journalCell(row, r.cols, "name"),
		Memo:  journalCell(row, r.cols, "memo"),
		Lines: []JournalLine{},
	}
	if err := r.appendLine(&txn, row); err != nil {
		return JournalTransaction{}, err
	}
	return finalizeJournalKey(txn), nil
}

func (r *JournalCSVReader) appendLine(txn *JournalTransaction, row []string) error {
	account := journalCell(row, r.cols, "account")
	if account == "" {
		return nil
	}

	debit, credit, err := r.amounts(row)
	if err != nil {
		return err
	}

	txn.Lines = append(txn.Lines, JournalLine{
		Account:     account,
		DebitCents:  debit,
		CreditCents: credit,
		Name:        journalCell(row, r.cols, "name"),
		Memo:        journalCell(row, r.cols, "memo"),
	})
	return nil
}

// amounts follows readCsv: both Debit and Credit columns use those cells,
// signs included. Any other accepted header uses the signed Amount column,
// where a positive value is a debit and a negative value is a credit.
// A header that has only one of Debit or Credit therefore does not read that
// column; PHP takes the same branch and the missing Amount becomes 0.
func (r *JournalCSVReader) amounts(row []string) (int64, int64, error) {
	if r.hasDebitCredit {
		debit, err := journalAmount(journalCell(row, r.cols, "debit"))
		if err != nil {
			return 0, 0, err
		}
		credit, err := journalAmount(journalCell(row, r.cols, "credit"))
		if err != nil {
			return 0, 0, err
		}
		return debit, credit, nil
	}

	amount, err := journalAmount(journalCell(row, r.cols, "amount"))
	if err != nil {
		return 0, 0, err
	}
	if amount >= 0 {
		return amount, 0, nil
	}
	return 0, -amount, nil
}

func finalizeJournalKey(txn JournalTransaction) JournalTransaction {
	if txn.Key != "" {
		return txn
	}
	typ := txn.Type
	if typ == "" {
		typ = "TXN"
	}
	txn.Key = typ + "|" + txn.Num + "|" + txn.Date
	return txn
}

func blankCSVLine(record []string) bool {
	return len(record) == 0 || (len(record) == 1 && record[0] == "")
}

// journalColumnMap maps the header aliases readCsv understands. The first
// matching column wins. Headers are trimmed and lower-cased only; they are
// not Windows-1252 decoded, matching the PHP header scan.
func journalColumnMap(record []string) (map[string]int, bool) {
	cols := make(map[string]int)
	for i, cell := range record {
		key := journalColumnKey(journalHeaderCell(cell))
		if key == "" {
			continue
		}
		if _, exists := cols[key]; !exists {
			cols[key] = i
		}
	}

	_, account := cols["account"]
	_, debit := cols["debit"]
	_, credit := cols["credit"]
	_, amount := cols["amount"]
	if account && (debit || credit || amount) {
		return cols, true
	}
	return nil, false
}

func journalColumnKey(header string) string {
	switch {
	case strings.Contains(header, "trans") && (strings.Contains(header, "#") || strings.Contains(header, "no") || strings.Contains(header, "num")):
		return "trans"
	case header == "type":
		return "type"
	case header == "date":
		return "date"
	case header == "num" || header == "number" || header == "doc num":
		return "num"
	case header == "name":
		return "name"
	case header == "memo" || header == "description" || header == "memo/description":
		return "memo"
	case header == "account":
		return "account"
	case header == "debit":
		return "debit"
	case header == "credit":
		return "credit"
	case header == "amount":
		return "amount"
	default:
		return ""
	}
}

// journalHeaderCell prepares one header for alias matching. PHP trims with
// trim() and does not remove U+FEFF, so a BOM stuck to the first header can
// hide an exact Account column. One leading BOM is removed here so a
// header-first Journal export still matches. Data cells strip one BOM in
// journalCellText, which is what StreamingGeneralLedgerReader::normalize does.
func journalHeaderCell(value string) string {
	value = trimCell(value)
	value = strings.TrimPrefix(value, "\uFEFF")
	value = trimCell(value)
	return strings.ToLower(value)
}

func journalCell(record []string, cols map[string]int, key string) string {
	index, ok := cols[key]
	if !ok || index >= len(record) {
		return ""
	}
	return journalCellText(record[index])
}

// journalCellText matches StreamingGeneralLedgerReader::normalize, with an
// empty string in place of PHP null. Invalid UTF-8 is decoded as
// Windows-1252. One leading U+FEFF is removed, then trim(). normalizeCell is
// not used because it strips every leading BOM.
func journalCellText(value string) string {
	if !utf8.ValidString(value) {
		decoded, err := charmap.Windows1252.NewDecoder().String(value)
		if err == nil {
			value = decoded
		} else {
			value = strings.ToValidUTF8(value, "\uFFFD")
		}
	}
	value = strings.TrimPrefix(value, "\uFEFF")
	return trimCell(value)
}

type journalCentsStatus int

const (
	journalCentsEmpty journalCentsStatus = iota
	journalCentsInvalid
	journalCentsOK
	journalCentsOverflow
)

// journalAmount parses one money cell into cents. A blank or non-numeric cell
// is 0, because readCsv substitutes 0 for CsvParser::parseCents null.
//
// parseCents deletes ',', '$', and spaces, then does (int) round((float) * 100).
// This decoder uses the same deletions and then reads the decimal as an
// integer. It does not convert through float64. At most two fractional digits
// are taken as cents. A further digit of 5 or more rounds half away from zero
// on that exact decimal, which is where PHP's float rounding disagrees: PHP
// yields 100 cents for "1.005", and this yields 101. Values that fit in int64
// stay exact past the 53-bit mantissa. A cent amount that does not fit in
// int64 is an error; PHP casts the rounded float instead.
//
// Scientific notation is invalid here and becomes 0. PHP is_numeric accepts
// it ("1e2" is 10000 cents). "123,45" becomes 12345 dollars, which is what
// the PHP implementation does after deleting commas.
func journalAmount(value string) (int64, error) {
	cents, status := parseJournalCents(value)
	switch status {
	case journalCentsOK, journalCentsEmpty, journalCentsInvalid:
		return cents, nil
	default:
		shown := value
		if len(shown) > 64 {
			shown = shown[:64] + "…"
		}
		return 0, fmt.Errorf("quickbooks: journal amount %q exceeds int64 cents", shown)
	}
}

func parseJournalCents(value string) (int64, journalCentsStatus) {
	if value == "" {
		return 0, journalCentsEmpty
	}

	cleaned := strings.NewReplacer(",", "", "$", "", " ", "").Replace(value)
	if cleaned == "" {
		return 0, journalCentsInvalid
	}

	sign := int64(1)
	switch cleaned[0] {
	case '+':
		cleaned = cleaned[1:]
	case '-':
		sign = -1
		cleaned = cleaned[1:]
	}
	if cleaned == "" || !containsASCIIDigit(cleaned) {
		return 0, journalCentsInvalid
	}

	whole, frac, _ := strings.Cut(cleaned, ".")
	if strings.Contains(frac, ".") || !digitsOnly(whole) || !digitsOnly(frac) {
		return 0, journalCentsInvalid
	}
	if whole == "" {
		whole = "0"
	}

	dollars, err := strconv.ParseInt(whole, 10, 64)
	if err != nil {
		return 0, journalCentsOverflow
	}
	if dollars > math.MaxInt64/100 {
		return 0, journalCentsOverflow
	}
	cents := dollars * 100

	if frac != "" {
		two := frac
		if len(two) > 2 {
			two = two[:2]
		}
		for len(two) < 2 {
			two += "0"
		}
		add := int64(two[0]-'0')*10 + int64(two[1]-'0')
		if cents > math.MaxInt64-add {
			return 0, journalCentsOverflow
		}
		cents += add
		if len(frac) > 2 && frac[2] >= '5' {
			if cents == math.MaxInt64 {
				return 0, journalCentsOverflow
			}
			cents++
		}
	}

	if sign < 0 {
		cents = -cents
	}
	return cents, journalCentsOK
}

func containsASCIIDigit(value string) bool {
	for i := 0; i < len(value); i++ {
		if value[i] >= '0' && value[i] <= '9' {
			return true
		}
	}
	return false
}

func digitsOnly(value string) bool {
	for i := 0; i < len(value); i++ {
		if value[i] < '0' || value[i] > '9' {
			return false
		}
	}
	return true
}
