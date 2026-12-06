package bankstatement

import (
	"fmt"
	"io"
)

// XLSXParser parses OOXML (.xlsx) bank statements with the same column
// mapping path as CSVParser. It reads only the first worksheet.
// Mirrors App\Services\Banking\Import\Parsers\TabularStatementParser for Excel
// and RawTabularReader::readXlsx (first sheet, OpenSpout cell-to-text conversion).
type XLSXParser struct {
	Detector ColumnMappingDetector
	Limits   Limits
}

// Supports reports true only for FormatXLSX, which also covers legacy .xls
// (BIFF8) payloads because both extensions map to the Excel format in
// BankStatementFormat::fromExtension. PDF has its own parser.
func (p XLSXParser) Supports(format Format) bool {
	return format == FormatXLSX
}

// Sniff reads a bounded prefix of the first worksheet (default 25 data rows),
// computes its header signature, and detects a ColumnMapping.
func (p XLSXParser) Sniff(r io.Reader, format Format) (StatementProbe, error) {
	if !p.Supports(format) {
		return StatementProbe{}, fmt.Errorf("%w: %s", ErrUnsupportedFormat, format.Label())
	}

	limits := p.Limits.effective()
	data, err := readXLSXTabular(r, limits, limits.SniffRows)
	if err != nil {
		return StatementProbe{}, err
	}
	return probeFromTabular(p.Detector, data, format, limits), nil
}

// Parse converts every valid first-sheet row into a normalized transaction
// using an explicit ColumnMapping or the deterministic detector.
func (p XLSXParser) Parse(r io.Reader, format Format, opts ParseOptions) (ParsedStatement, error) {
	if !p.Supports(format) {
		return ParsedStatement{}, fmt.Errorf("%w: %s", ErrUnsupportedFormat, format.Label())
	}

	limits := opts.Limits
	if limits == (Limits{}) {
		limits = p.Limits
	}
	limits = limits.effective()

	data, err := readXLSXTabular(r, limits, 0)
	if err != nil {
		return ParsedStatement{}, err
	}
	return statementFromTabular(p.Detector, data, format, opts, limits)
}
