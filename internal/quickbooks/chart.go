package quickbooks

import (
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"strings"
)

// Format identifies which of the two accepted chart CSV layouts was read.
type Format string

const (
	// FormatTemplate is LineLedger's own chart template:
	// code, name, subtype[, parent_code, description].
	FormatTemplate Format = "template"

	// FormatAccountListing is a native QuickBooks Account Listing export:
	// Account, Type[, Accnt. #, Description, ...].
	FormatAccountListing Format = "quickbooks_account_listing"
)

// ErrNoHeader is returned when no supported header row can be found, including
// for an empty input. The importer treats this as row 0 of the import.
var ErrNoHeader = errors.New(`Could not find a header row. Use the template columns (code, name, subtype) or a QuickBooks "Account Listing" export (Account, Type, Accnt. #).`)

// Row is one normalized chart row. Empty strings mean the source cell was
// absent or blank, matching the nullable fields in the Laravel importer.
//
// Row is the 1-based import row used in diagnostics. Like the Laravel
// importer, data rows start at 2 even when the header follows a report
// preamble; blank rows are not counted.
type Row struct {
	Row int `json:"row"`

	Code    string  `json:"code,omitempty"`
	Name    string  `json:"name,omitempty"`
	Subtype Subtype `json:"subtype,omitempty"`
	// Type is the account class derived from Subtype. It is empty when a
	// template row names an unknown subtype.
	Type AccountType `json:"type,omitempty"`

	// ParentCode is the template's parent_code. QuickBooks rows name their
	// parent with ParentLabel and ParentNumber instead.
	ParentCode string `json:"parent_code,omitempty"`

	// ParentLabel is the QuickBooks parent's display path (without numbers),
	// or "" for a top-level account.
	ParentLabel string `json:"parent_label,omitempty"`
	// ParentNumber is the immediate parent segment's own number when the
	// QuickBooks label carries numbers.
	ParentNumber string `json:"parent_number,omitempty"`
	// Path is the QuickBooks display path (without numbers), root first.
	Path string `json:"path,omitempty"`

	Description string `json:"description,omitempty"`
}

// PathKey is the case-insensitive key for Path, matching how the Laravel
// importer compares QuickBooks labels.
func (r Row) PathKey() string {
	return pathKey(r.Path)
}

// ParentPathKey is the case-insensitive key for ParentLabel.
func (r Row) ParentPathKey() string {
	return pathKey(r.ParentLabel)
}

// Diagnostic is a row-specific import problem in the same shape as
// ImportResult::$errors. Row 0 denotes a file-level problem.
type Diagnostic struct {
	Row     int    `json:"row"`
	Message string `json:"message"`
}

// Chart is the parse result. Rows contains every normalized data row, including
// rows with diagnostics, so a caller can preview the file and then decide what
// to skip.
type Chart struct {
	Format      Format       `json:"format"`
	Rows        []Row        `json:"rows"`
	Diagnostics []Diagnostic `json:"diagnostics"`
}

// OK reports whether the chart has no row diagnostics.
func (c Chart) OK() bool {
	return len(c.Diagnostics) == 0
}

// ParseChart reads a LineLedger chart template or a native QuickBooks Account
// Listing CSV. It is pure: it performs no tenant lookups and no writes.
//
// Preamble rows before the header, BOMs, Windows-1252 bytes, padding columns,
// blank rows and variable field counts are tolerated. A native template header
// wins when a row happens to contain both accepted header sets.
//
// ParseChart reports the row-local validation the Laravel importer can decide
// without the chart: missing code/name/subtype and an unknown template subtype.
// The chart returns rows alongside those diagnostics. Parent resolution,
// duplicate/existing-code skipping, generated numberless codes, preview actions
// and all persistence remain deferred; see the package documentation.
func ParseChart(r io.Reader) (Chart, error) {
	if r == nil {
		return Chart{}, errors.New("quickbooks: parse chart: nil reader")
	}

	reader := csv.NewReader(r)
	reader.FieldsPerRecord = -1
	reader.LazyQuotes = true

	columns, format, err := readHeader(reader)
	if err != nil {
		return Chart{}, err
	}

	chart := Chart{
		Format:      format,
		Rows:        make([]Row, 0),
		Diagnostics: make([]Diagnostic, 0),
	}

	for {
		record, err := reader.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return Chart{}, fmt.Errorf("quickbooks: read chart CSV: %w", err)
		}

		row, keep := parseRow(record, columns, format)
		if !keep {
			continue
		}

		row.Row = len(chart.Rows) + 2
		chart.Rows = append(chart.Rows, row)

		if diagnostic, ok := rowDiagnostic(row, format); ok {
			chart.Diagnostics = append(chart.Diagnostics, diagnostic)
		}
	}

	return chart, nil
}

func readHeader(reader *csv.Reader) (map[string]int, Format, error) {
	for {
		record, err := reader.Read()
		if errors.Is(err, io.EOF) {
			return nil, "", ErrNoHeader
		}
		if err != nil {
			return nil, "", fmt.Errorf("quickbooks: read chart CSV: %w", err)
		}

		columns := headerMap(record)

		if hasTemplateHeader(columns) {
			return columns, FormatTemplate, nil
		}
		if hasAccountListingHeader(columns) {
			return columns, FormatAccountListing, nil
		}
	}
}

func hasTemplateHeader(columns map[string]int) bool {
	_, code := columns["code"]
	_, name := columns["name"]
	_, subtype := columns["subtype"]
	return code && name && subtype
}

func hasAccountListingHeader(columns map[string]int) bool {
	_, account := columns["account"]
	_, accountType := columns["type"]
	return account && accountType
}

func parseRow(record []string, columns map[string]int, format Format) (Row, bool) {
	if format == FormatTemplate {
		code := cell(record, columns, "code")
		name := cell(record, columns, "name")
		subtypeValue := cell(record, columns, "subtype")

		if code == "" && name == "" && subtypeValue == "" {
			return Row{}, false
		}

		subtype := Subtype(strings.ToLower(subtypeValue))
		return Row{
			Code:        code,
			Name:        name,
			Subtype:     subtype,
			Type:        subtype.AccountType(),
			ParentCode:  cell(record, columns, "parent_code"),
			Description: cell(record, columns, "description"),
		}, true
	}

	label := cell(record, columns, "account")
	if label == "" {
		return Row{}, false
	}

	segments := splitLabel(label)
	leaf := segments[len(segments)-1]
	typeValue := cell(record, columns, "type")

	var subtype Subtype
	if typeValue != "" {
		subtype = SubtypeForQuickBooksType(typeValue)

		// QuickBooks types Undeposited Funds as "Other Current Asset";
		// recognise it by name so receipts and deposits can find it.
		if strings.Contains(strings.ToLower(leaf.name), "undeposited") {
			subtype = SubtypeUndepositedFunds
		}
	}

	// A QuickBooks account may have no number. A number in the label is a
	// fallback when an explicit number column is absent or blank.
	code := firstNonEmpty(
		cell(record, columns, "accnt. #"),
		cell(record, columns, "accnt.#"),
		cell(record, columns, "account #"),
		cell(record, columns, "number"),
		leaf.code,
	)

	// The Laravel reader keeps every row with an Account cell, even when the
	// leaf name is blank; the row diagnostic then rejects it.
	return Row{
		Code:         code,
		Name:         leaf.name,
		Subtype:      subtype,
		Type:         subtype.AccountType(),
		ParentLabel:  parentDisplayPath(segments),
		ParentNumber: parentNumber(segments),
		Path:         displayPath(segments),
		Description:  cell(record, columns, "description"),
	}, true
}

// rowDiagnostic mirrors the row-local checks from ChartOfAccountsImporter::run
// that need no existing chart: required fields and a known template subtype.
func rowDiagnostic(row Row, format Format) (Diagnostic, bool) {
	if (format == FormatTemplate && row.Code == "") || row.Name == "" || row.Subtype == "" {
		return Diagnostic{
			Row:     row.Row,
			Message: "code, name and subtype are required.",
		}, true
	}

	if !row.Subtype.Valid() {
		return Diagnostic{
			Row:     row.Row,
			Message: fmt.Sprintf("Unknown subtype '%s'. Valid values: %s", row.Subtype, validSubtypeList),
		}, true
	}

	return Diagnostic{}, false
}
