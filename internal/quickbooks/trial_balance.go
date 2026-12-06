package quickbooks

import (
	"encoding/csv"
	"errors"
	"fmt"
	"io"
)

// ErrTrialBalanceEmpty is returned when the CSV has no header row. The text
// matches CsvParser::parse.
var ErrTrialBalanceEmpty = errors.New("CSV file is empty.")

// TrialBalanceRow is one data row from an opening trial balance CSV.
// Row is the importer row number: the first kept data row is 2, and each
// later kept row adds 1. Blank rows are not counted.
//
// DebitCents and CreditCents are journalAmount values. A blank or non-numeric
// cell is 0. RawDebit and RawCredit keep the trimmed cell text, including a
// currency symbol or thousands separator, so a later importer can still show
// the source. A row with both sides filled, a zero balance, or a blank
// account code is preserved; those checks belong to the ledger importer.
type TrialBalanceRow struct {
	Row         int    `json:"row"`
	AccountCode string `json:"account_code"`
	DebitCents  int64  `json:"debit_cents"`
	CreditCents int64  `json:"credit_cents"`
	RawDebit    string `json:"raw_debit,omitempty"`
	RawCredit   string `json:"raw_credit,omitempty"`
}

// TrialBalanceCSV is the parse result. Rows contains every kept data row in
// file order.
type TrialBalanceCSV struct {
	Rows []TrialBalanceRow
}

// ParseTrialBalance reads an opening trial balance CSV the way CsvParser::parse
// and TrialBalanceImporter do. The first record is the header. account_code is
// required. debit and credit are optional. Cells are Windows-1252 decoded when
// they are not UTF-8, a leading BOM is removed, and the cell is trimmed.
//
// Completely blank rows are skipped. A row is blank when every header cell is
// empty after that normalization; cells past the header are ignored, matching
// CsvParser. The parse does not drop zero balances or reject account codes.
func ParseTrialBalance(r io.Reader) (TrialBalanceCSV, error) {
	if r == nil {
		return TrialBalanceCSV{}, errors.New("quickbooks: parse trial balance: nil reader")
	}

	reader := csv.NewReader(r)
	reader.FieldsPerRecord = -1
	reader.LazyQuotes = true

	header, err := reader.Read()
	if errors.Is(err, io.EOF) {
		return TrialBalanceCSV{}, ErrTrialBalanceEmpty
	}
	if err != nil {
		return TrialBalanceCSV{}, fmt.Errorf("quickbooks: read trial balance CSV: %w", err)
	}

	headers := make([]string, len(header))
	index := make(map[string]int, len(header))
	for i, cell := range header {
		name := trialBalanceHeader(cell)
		headers[i] = name
		if name == "" {
			continue
		}
		index[name] = i
	}
	if _, ok := index["account_code"]; !ok {
		return TrialBalanceCSV{}, errors.New("CSV is missing required column(s): account_code")
	}

	rows := make([]TrialBalanceRow, 0)
	for {
		record, err := reader.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return TrialBalanceCSV{}, fmt.Errorf("quickbooks: read trial balance CSV: %w", err)
		}

		account, debit, credit, keep := trialBalanceValues(headers, record)
		if !keep {
			continue
		}

		debitCents, err := journalAmount(debit)
		if err != nil {
			return TrialBalanceCSV{}, err
		}
		creditCents, err := journalAmount(credit)
		if err != nil {
			return TrialBalanceCSV{}, err
		}

		rows = append(rows, TrialBalanceRow{
			Row:         len(rows) + 2,
			AccountCode: account,
			DebitCents:  debitCents,
			CreditCents: creditCents,
			RawDebit:    debit,
			RawCredit:   credit,
		})
	}

	return TrialBalanceCSV{Rows: rows}, nil
}

// trialBalanceHeader matches the Journal header scan after a Windows-1252
// decode: trim, drop one leading BOM, trim again, and lower-case. CsvParser
// itself only trims and lower-cases; the BOM strip is what makes a header-first
// export with a leading EF BB BF still find account_code.
func trialBalanceHeader(value string) string {
	return journalHeaderCell(journalCellText(value))
}

// trialBalanceValues applies the last duplicate header, as CsvParser does when
// it writes $row[$header]. The row is kept when any header cell is non-empty.
func trialBalanceValues(headers, record []string) (account, debit, credit string, keep bool) {
	values := make(map[string]string, len(headers))
	for i, header := range headers {
		value := ""
		if i < len(record) {
			value = journalCellText(record[i])
		}
		// Last duplicate header wins, matching CsvParser's $row[$header] =.
		values[header] = value
	}
	for _, value := range values {
		if value != "" {
			keep = true
			break
		}
	}
	if !keep {
		return "", "", "", false
	}
	return values["account_code"], values["debit"], values["credit"], true
}
