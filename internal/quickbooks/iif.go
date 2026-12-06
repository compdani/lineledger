package quickbooks

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"strings"
)

// ErrIIFMissingTRNSHeader is returned when a TRNS row appears before any
// !TRNS header. The text matches StreamingGeneralLedgerReader::readIif.
var ErrIIFMissingTRNSHeader = errors.New("IIF file has a TRNS row before its !TRNS header.")

// IIFReader streams a QuickBooks Desktop IIF file one line at a time. It keeps
// the open TRNS block and the !TRNS / !SPL column maps, and does not accumulate
// the file. Lines are read with bufio.Reader so a long memo is not limited by
// bufio.Scanner's token size.
//
// A block is yielded only on ENDTRNS, matching readIif. A TRNS that is still
// open at EOF is dropped. CSV replay yields that trailing block; IIF does not.
type IIFReader struct {
	in       *bufio.Reader
	trnsCols map[string]int
	splCols  map[string]int
	current  *JournalTransaction
	stop     error
}

// NewIIFReader prepares a streaming IIF reader. A nil reader is an error.
// The file is not scanned up front; the first Next call reads the first line.
func NewIIFReader(r io.Reader) (*IIFReader, error) {
	if r == nil {
		return nil, errors.New("quickbooks: read IIF: nil reader")
	}
	return &IIFReader{in: bufio.NewReader(r)}, nil
}

// Next returns the next normalized transaction. io.EOF means the file is
// exhausted. A later Next repeats the same terminal error, including
// ErrIIFMissingTRNSHeader and a read or amount error.
func (r *IIFReader) Next() (JournalTransaction, error) {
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

func (r *IIFReader) nextTransaction() (JournalTransaction, error) {
	for {
		line, err := readIIFLine(r.in)
		if err != nil {
			return JournalTransaction{}, err
		}

		cells := iifCells(line)
		if len(cells) == 0 {
			continue
		}

		switch cells[0] {
		case "!TRNS":
			r.trnsCols = iifColumns(cells)
		case "!SPL":
			r.splCols = iifColumns(cells)
		case "TRNS":
			if r.trnsCols == nil {
				return JournalTransaction{}, ErrIIFMissingTRNSHeader
			}
			txn := JournalTransaction{
				Key:   iifCell(cells, r.trnsCols, "TRNSID"),
				Type:  iifCell(cells, r.trnsCols, "TRNSTYPE"),
				Num:   iifCell(cells, r.trnsCols, "DOCNUM"),
				Date:  iifCell(cells, r.trnsCols, "DATE"),
				Name:  iifCell(cells, r.trnsCols, "NAME"),
				Memo:  iifCell(cells, r.trnsCols, "MEMO"),
				Lines: []JournalLine{},
			}
			r.current = &txn
			if err := appendIIFLine(r.current, cells, r.trnsCols); err != nil {
				return JournalTransaction{}, err
			}
		case "SPL":
			if r.current != nil && r.splCols != nil {
				if err := appendIIFLine(r.current, cells, r.splCols); err != nil {
					return JournalTransaction{}, err
				}
			}
		case "ENDTRNS":
			if r.current != nil {
				txn := finalizeJournalKey(*r.current)
				r.current = nil
				return txn, nil
			}
		}
	}
}

// appendIIFLine adds one TRNS or SPL distribution. A blank ACCNT is skipped.
// A positive amount is a debit and a negative amount is a credit. The signed
// cell is parsed with journalAmount, so a value that does not fit in int64
// cents is an error.
func appendIIFLine(txn *JournalTransaction, cells []string, cols map[string]int) error {
	account := iifCell(cells, cols, "ACCNT")
	if account == "" {
		return nil
	}

	amount, err := journalAmount(iifCell(cells, cols, "AMOUNT"))
	if err != nil {
		return err
	}

	debit, credit := int64(0), int64(0)
	if amount >= 0 {
		debit = amount
	} else {
		credit = -amount
	}

	txn.Lines = append(txn.Lines, JournalLine{
		Account:     account,
		DebitCents:  debit,
		CreditCents: credit,
		Name:        iifCell(cells, cols, "NAME"),
		Memo:        iifCell(cells, cols, "MEMO"),
	})
	return nil
}

// ParseIIFAccountTypes reads !ACCNT / ACCNT rows into a map keyed by the
// lower-cased account name. The subtype comes from SubtypeForQuickBooksType.
// An empty file returns an initialized empty map. A nil reader or a read
// error is returned. ACCNT rows that appear before !ACCNT, or that omit NAME
// or ACCNTTYPE, are skipped. The scan is line by line and does not load the
// file.
func ParseIIFAccountTypes(r io.Reader) (map[string]Subtype, error) {
	if r == nil {
		return nil, errors.New("quickbooks: read IIF account types: nil reader")
	}

	in := bufio.NewReader(r)
	types := make(map[string]Subtype)
	var cols map[string]int

	for {
		line, err := readIIFLine(in)
		if errors.Is(err, io.EOF) {
			return types, nil
		}
		if err != nil {
			return nil, err
		}

		cells := iifCells(line)
		if len(cells) == 0 {
			continue
		}

		switch cells[0] {
		case "!ACCNT":
			cols = iifColumns(cells)
		case "ACCNT":
			if cols == nil {
				continue
			}
			name := iifCell(cells, cols, "NAME")
			accntType := iifCell(cells, cols, "ACCNTTYPE")
			if name == "" || accntType == "" {
				continue
			}
			types[strings.ToLower(name)] = SubtypeForQuickBooksType(accntType)
		}
	}
}

// readIIFLine returns one IIF record with its trailing CR/LF removed. A long
// line is assembled by bufio.Reader, which grows past its initial buffer.
// io.EOF is returned only when no bytes remain. A final line without a
// newline is still returned.
func readIIFLine(r *bufio.Reader) (string, error) {
	line, err := r.ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", fmt.Errorf("quickbooks: read IIF: %w", err)
	}
	if line == "" {
		return "", io.EOF
	}
	return strings.TrimRight(line, "\r\n"), nil
}

// iifCells splits a tab-delimited IIF line. Each cell loses leading and
// trailing quotes, matching StreamingGeneralLedgerReader::iifCells. Quotes do
// not protect an embedded tab. An empty line yields no cells.
func iifCells(line string) []string {
	line = strings.TrimRight(line, "\r\n")
	if line == "" {
		return nil
	}

	parts := strings.Split(line, "\t")
	cells := make([]string, len(parts))
	for i, part := range parts {
		cells[i] = strings.Trim(part, "\"")
	}
	return cells
}

// iifColumns maps header cells after the record tag. Names are trimmed and
// upper-cased. A later duplicate column replaces the earlier index, which is
// what columnPositions does by assignment. The tag at index 0 is not a column.
func iifColumns(cells []string) map[string]int {
	cols := make(map[string]int, len(cells))
	for i := 1; i < len(cells); i++ {
		cols[strings.ToUpper(trimCell(cells[i]))] = i
	}
	return cols
}

// iifCell returns the normalized value at a header, or "" when the column is
// absent, the row is short, or the cell is blank. journalCellText is the Go
// form of StreamingGeneralLedgerReader::normalize.
func iifCell(cells []string, cols map[string]int, key string) string {
	index, ok := cols[key]
	if !ok || index < 0 || index >= len(cells) {
		return ""
	}
	return journalCellText(cells[index])
}
