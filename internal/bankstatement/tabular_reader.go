package bankstatement

import (
	"encoding/csv"
	"fmt"
	"io"
	"strings"
)

type tabularRow struct {
	Number int
	Cells  map[string]string
}

type tabularData struct {
	Headers       []string
	Rows          []tabularRow
	Delimiter     rune
	Encoding      string
	TotalRowsRead int
	HasMoreRows   bool
}

// readCSVTabular reads a bounded CSV stream into normalized headers and
// header-keyed rows. When maxDataRows > 0 (sniff mode), it reads at most
// maxDataRows non-empty data rows and peeks one more row to set HasMoreRows.
// When maxDataRows == 0 (full parse mode), it enforces limits.MaxRows and
// returns ErrTooManyRows if exceeded.
func readCSVTabular(r io.Reader, limits Limits, maxDataRows int) (tabularData, error) {
	limits = limits.effective()

	raw, err := readBounded(r, limits.MaxBytes)
	if err != nil {
		return tabularData{}, err
	}

	text, encoding, err := decodeTextPayload(raw, false)
	if err != nil {
		return tabularData{}, err
	}

	if strings.TrimSpace(text) == "" {
		return tabularData{
			Delimiter: ',',
			Encoding:  encoding,
		}, nil
	}

	delimiter := sniffCSVDelimiter(text)
	reader := csv.NewReader(strings.NewReader(text))
	reader.Comma = delimiter
	reader.FieldsPerRecord = -1
	reader.LazyQuotes = true

	b := newTabularBuilder(limits, maxDataRows)
	recordNum := 0
	for {
		record, readErr := reader.Read()
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return tabularData{}, fmt.Errorf("bankstatement: parse csv row %d: %w", recordNum+1, readErr)
		}
		recordNum++
		if err := b.push(recordNum, record); err != nil {
			return tabularData{}, err
		}
		if b.stopped {
			break
		}
	}

	return b.result(encoding, delimiter), nil
}

// tabularBuilder turns trimmed cell records into normalized headers and
// header-keyed rows. CSV and XLSX both use it so blank columns, duplicate
// headers, and row limits stay on one path.
type tabularBuilder struct {
	limits      Limits
	maxDataRows int
	headers     []string
	rows        []tabularRow
	total       int
	hasMore     bool
	stopped     bool
}

func newTabularBuilder(limits Limits, maxDataRows int) *tabularBuilder {
	return &tabularBuilder{limits: limits, maxDataRows: maxDataRows}
}

func (b *tabularBuilder) push(recordNum int, record []string) error {
	if b.stopped {
		return nil
	}
	if len(record) > b.limits.MaxColumns {
		return fmt.Errorf("%w: row %d has %d columns (limit %d)", ErrTooManyColumns, recordNum, len(record), b.limits.MaxColumns)
	}

	trimmed := make([]string, len(record))
	nonEmpty := false
	for i, cell := range record {
		if len(cell) > b.limits.MaxCellBytes {
			return fmt.Errorf("%w: row %d column %d exceeds %d bytes", ErrFieldTooLarge, recordNum, i+1, b.limits.MaxCellBytes)
		}
		t := trimASCII(cell)
		if t != "" {
			nonEmpty = true
		}
		trimmed[i] = t
	}

	// Skip fully blank rows (leading blanks, separator lines, trailing empties).
	if !nonEmpty {
		return nil
	}

	if b.headers == nil {
		b.headers = normalizeHeaders(trimmed)
		return nil
	}

	if b.maxDataRows > 0 && len(b.rows) >= b.maxDataRows {
		b.hasMore = true
		b.stopped = true
		return nil
	}

	b.total++
	if b.maxDataRows == 0 && b.total > b.limits.MaxRows {
		return fmt.Errorf("%w: limit is %d data rows", ErrTooManyRows, b.limits.MaxRows)
	}

	rowMap := make(map[string]string, len(b.headers))
	for i, header := range b.headers {
		if i < len(trimmed) {
			rowMap[header] = trimmed[i]
		} else {
			rowMap[header] = ""
		}
	}
	// Preserve non-empty extra cells beyond the header count under column_{i+1}.
	for i := len(b.headers); i < len(trimmed); i++ {
		if trimmed[i] == "" {
			continue
		}
		extraKey := fmt.Sprintf("column_%d", i+1)
		if _, exists := rowMap[extraKey]; !exists {
			rowMap[extraKey] = trimmed[i]
		}
	}

	b.rows = append(b.rows, tabularRow{
		Number: recordNum,
		Cells:  rowMap,
	})
	return nil
}

func (b *tabularBuilder) result(encoding string, delimiter rune) tabularData {
	return tabularData{
		Headers:       b.headers,
		Rows:          b.rows,
		Delimiter:     delimiter,
		Encoding:      encoding,
		TotalRowsRead: b.total,
		HasMoreRows:   b.hasMore,
	}
}

// tabularFromRows feeds an already-decoded row matrix through the shared
// header normalization and row limits. Legacy BIFF (.xls) workbooks use it so
// they stay on the same mapping path as CSV and OOXML XLSX.
func tabularFromRows(rows [][]string, maxDataRows int, limits Limits, encoding string) (tabularData, error) {
	b := newTabularBuilder(limits, maxDataRows)
	for i, row := range rows {
		if err := b.push(i+1, row); err != nil {
			return tabularData{}, err
		}
		if b.stopped {
			break
		}
	}
	return b.result(encoding, 0), nil
}

// normalizeHeaders gives empty or duplicate header cells stable synthetic
// names so every column is addressable and map keys never collide. Matches
// RawTabularReader::normaliseHeaders().
func normalizeHeaders(cells []string) []string {
	headers := make([]string, 0, len(cells))
	seen := make(map[string]int, len(cells))

	for i, cell := range cells {
		label := trimASCII(cell)
		if label == "" {
			label = fmt.Sprintf("column_%d", i+1)
		}

		if count, exists := seen[label]; exists {
			count++
			seen[label] = count
			label = fmt.Sprintf("%s (%d)", label, count)
		} else {
			seen[label] = 1
		}

		headers = append(headers, label)
	}

	return headers
}

// sniffCSVDelimiter picks the delimiter from [',', ';', '\t', '|'] that yields
// the most unquoted occurrences on the first non-empty line, defaulting to ','.
// Matches RawTabularReader::sniffDelimiter() while ignoring delimiters inside
// double-quoted header labels.
func sniffCSVDelimiter(text string) rune {
	firstLine := ""
	for _, line := range strings.Split(text, "\n") {
		if strings.TrimSpace(line) != "" {
			firstLine = line
			break
		}
	}
	if firstLine == "" {
		return ','
	}

	candidates := []rune{',', ';', '\t', '|'}
	best := ','
	bestCount := 0
	for _, delim := range candidates {
		count := countUnquotedDelimiter(firstLine, delim)
		if count > bestCount {
			bestCount = count
			best = delim
		}
	}
	return best
}

func countUnquotedDelimiter(line string, delim rune) int {
	inQuotes := false
	count := 0
	runes := []rune(line)
	for i := 0; i < len(runes); i++ {
		ch := runes[i]
		if ch == '"' {
			if inQuotes && i+1 < len(runes) && runes[i+1] == '"' {
				i++
				continue
			}
			inQuotes = !inQuotes
			continue
		}
		if !inQuotes && ch == delim {
			count++
		}
	}
	return count
}
