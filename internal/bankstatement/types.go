package bankstatement

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
)

const (
	// MaxSafeCents is the largest exact integer cent magnitude shared across
	// PocketBase Number fields, JSON, and JavaScript (2^53 - 1).
	MaxSafeCents int64 = 1<<53 - 1

	// AmountModeSingle maps one signed amount column (optionally negated via FlipSign).
	AmountModeSingle = "single"

	// AmountModeDebitCredit maps separate withdrawal (debit) and deposit (credit)
	// columns; normalized book delta is abs(credit) - abs(debit).
	AmountModeDebitCredit = "debit_credit"

	// DefaultMaxBytes matches config/banking.php max_kilobytes (20 MiB).
	DefaultMaxBytes int64 = 20 * 1024 * 1024

	// DefaultMaxRows bounds CSV data rows parsed in a single statement.
	DefaultMaxRows = 100_000

	// DefaultMaxColumns bounds the number of columns in a CSV statement.
	DefaultMaxColumns = 128

	// DefaultMaxCellBytes bounds a single CSV cell or OFX leaf field value.
	DefaultMaxCellBytes = 64 * 1024

	// DefaultMaxTransactions bounds the number of normalized transactions produced.
	DefaultMaxTransactions = 100_000

	// DefaultSniffRows matches TabularStatementParser::SNIFF_ROWS.
	DefaultSniffRows = 25

	// DefaultSampleRows matches TabularStatementParser::sniff()'s 10-row preview.
	DefaultSampleRows = 10
)

var (
	// ErrNilReader is returned when a nil io.Reader is passed to Sniff or Parse.
	ErrNilReader = errors.New("bankstatement: nil reader")

	// ErrUnsupportedFormat is returned when no parser supports the requested format.
	// CSV, OOXML XLSX, legacy BIFF XLS, PDF, and the OFX family have parsers.
	ErrUnsupportedFormat = errors.New("bankstatement: unsupported statement format")

	// ErrLegacyXLS is returned when an Excel upload uses a pre-BIFF8 binary
	// format. BIFF8 .xls is supported by the same parser as .xlsx.
	ErrLegacyXLS = errors.New("bankstatement: this legacy Excel workbook uses a pre-BIFF8 format")

	// ErrEncryptedWorkbook is returned when an OOXML package is encrypted.
	// Password-protected workbooks are deferred.
	ErrEncryptedWorkbook = errors.New("bankstatement: encrypted Excel workbooks are not supported")

	// ErrMalformedWorkbook is returned when a payload presented as .xlsx is
	// not a readable OOXML spreadsheet package.
	ErrMalformedWorkbook = errors.New("bankstatement: malformed Excel workbook")

	// ErrMalformedPDF is returned when a payload presented as .pdf does not
	// start with a PDF header.
	ErrMalformedPDF = errors.New("bankstatement: malformed PDF statement")

	// ErrPDFExtractorMissing is returned when poppler's pdftotext is not
	// installed or cannot be resolved.
	ErrPDFExtractorMissing = errors.New("PDF statement import requires poppler's pdftotext, which is not installed. Install poppler-utils or upload a CSV or OFX export instead.")

	// ErrPDFUnreadable is returned when pdftotext fails to read the PDF.
	ErrPDFUnreadable = errors.New("This PDF could not be read. If it is a scanned image or password-protected, upload a CSV or OFX export instead.")

	// ErrPDFTextTooLarge is returned when extracted text exceeds the bound.
	ErrPDFTextTooLarge = errors.New("bankstatement: extracted PDF text exceeds the maximum size")

	// ErrPDFNoText is returned when a PDF has no usable text layer, matching
	// PdfStatementParser's guidance message.
	ErrPDFNoText = errors.New("We could not read this PDF — it may be a scanned image or password-protected. Upload a CSV or OFX export instead.")

	// ErrPDFNoTransactions is returned when the text layer has no layout the
	// deterministic rules can turn into transactions.
	ErrPDFNoTransactions = errors.New("We could not pick out transactions from this PDF's layout. Try a CSV or OFX export instead.")

	// ErrMappingRequired is returned when parsing a tabular statement without a
	// complete column mapping (either provided or deterministically detected).
	ErrMappingRequired = errors.New("A column mapping is required to parse this statement.")

	// ErrFileTooLarge is returned when the statement stream exceeds Limits.MaxBytes.
	ErrFileTooLarge = errors.New("bankstatement: statement file exceeds maximum byte limit")

	// ErrTooManyRows is returned when a tabular statement exceeds Limits.MaxRows data rows.
	ErrTooManyRows = errors.New("bankstatement: statement exceeds maximum row limit")

	// ErrTooManyColumns is returned when a tabular row exceeds Limits.MaxColumns.
	ErrTooManyColumns = errors.New("bankstatement: statement exceeds maximum column limit")

	// ErrFieldTooLarge is returned when a cell or OFX tag value exceeds Limits.MaxCellBytes.
	ErrFieldTooLarge = errors.New("bankstatement: statement field exceeds maximum byte limit")

	// ErrTooManyTransactions is returned when parsed transactions exceed Limits.MaxTransactions.
	ErrTooManyTransactions = errors.New("bankstatement: statement exceeds maximum transaction limit")

	// ErrBinaryContent is returned when a text format (CSV or OFX family) contains
	// unexpected binary NUL bytes after encoding decoding.
	ErrBinaryContent = errors.New("bankstatement: unexpected binary content in text statement")

	// ErrInvalidAmount indicates an amount string could not be parsed as a decimal.
	ErrInvalidAmount = errors.New("bankstatement: invalid monetary amount")

	// ErrAmountRange indicates a parsed amount exceeds MaxSafeCents.
	ErrAmountRange = errors.New("bankstatement: amount exceeds safe cent range")

	// ErrInvalidPageOptions indicates invalid pagination or date-range bounds.
	ErrInvalidPageOptions = errors.New("bankstatement: invalid pagination options")
)

// Limits defines resource bounds enforced while reading and parsing statements.
// Zero values fall back to DefaultLimits().
type Limits struct {
	MaxBytes        int64
	MaxRows         int
	MaxColumns      int
	MaxCellBytes    int
	MaxTransactions int
	SniffRows       int
	SampleRows      int
}

// DefaultLimits returns the production-safe resource bounds.
func DefaultLimits() Limits {
	return Limits{
		MaxBytes:        DefaultMaxBytes,
		MaxRows:         DefaultMaxRows,
		MaxColumns:      DefaultMaxColumns,
		MaxCellBytes:    DefaultMaxCellBytes,
		MaxTransactions: DefaultMaxTransactions,
		SniffRows:       DefaultSniffRows,
		SampleRows:      DefaultSampleRows,
	}
}

func (l Limits) effective() Limits {
	d := DefaultLimits()
	if l.MaxBytes <= 0 {
		l.MaxBytes = d.MaxBytes
	}
	if l.MaxRows <= 0 {
		l.MaxRows = d.MaxRows
	}
	if l.MaxColumns <= 0 {
		l.MaxColumns = d.MaxColumns
	}
	if l.MaxCellBytes <= 0 {
		l.MaxCellBytes = d.MaxCellBytes
	}
	if l.MaxTransactions <= 0 {
		l.MaxTransactions = d.MaxTransactions
	}
	if l.SniffRows <= 0 {
		l.SniffRows = d.SniffRows
	}
	if l.SampleRows <= 0 {
		l.SampleRows = d.SampleRows
	}
	return l
}

// ColumnMapping describes how a tabular statement's columns map to a normalized
// transaction. JSON field names match App\Services\Banking\Import\DTO\ColumnMapping.
type ColumnMapping struct {
	AmountMode         string   `json:"amountMode"`
	DateColumn         string   `json:"dateColumn"`
	DescriptionColumns []string `json:"descriptionColumns"`
	AmountColumn       string   `json:"amountColumn"`
	DebitColumn        string   `json:"debitColumn"`
	CreditColumn       string   `json:"creditColumn"`
	BalanceColumn      string   `json:"balanceColumn"`
	CheckNumberColumn  string   `json:"checkNumberColumn"`
	DateFormat         string   `json:"dateFormat"`
	DecimalSeparator   string   `json:"decimalSeparator"`
	FlipSign           bool     `json:"flipSign"`
}

// Normalized returns a copy of m with Laravel ColumnMapping::fromArray defaults
// applied and blank description column names removed.
func (m ColumnMapping) Normalized() ColumnMapping {
	out := m
	if out.AmountMode != AmountModeDebitCredit {
		out.AmountMode = AmountModeSingle
	}
	if strings.TrimSpace(out.DateFormat) == "" {
		out.DateFormat = "Y-m-d"
	}
	if out.DecimalSeparator != "," {
		out.DecimalSeparator = "."
	}
	filtered := make([]string, 0, len(out.DescriptionColumns))
	for _, col := range out.DescriptionColumns {
		if col != "" {
			filtered = append(filtered, col)
		}
	}
	out.DescriptionColumns = filtered
	return out
}

// IsComplete reports whether the mapping has the minimum required columns to
// parse rows (DateColumn plus either AmountColumn or at least one of Debit/Credit).
func (m ColumnMapping) IsComplete() bool {
	if m.DateColumn == "" {
		return false
	}
	if m.AmountMode == AmountModeDebitCredit {
		return m.DebitColumn != "" || m.CreditColumn != ""
	}
	return m.AmountColumn != ""
}

// UnmarshalJSON decodes Laravel's nullable ColumnMapping JSON payload while
// applying defaults matching ColumnMapping::fromArray().
func (m *ColumnMapping) UnmarshalJSON(data []byte) error {
	type wire struct {
		AmountMode         *string  `json:"amountMode"`
		DateColumn         *string  `json:"dateColumn"`
		DescriptionColumns []string `json:"descriptionColumns"`
		AmountColumn       *string  `json:"amountColumn"`
		DebitColumn        *string  `json:"debitColumn"`
		CreditColumn       *string  `json:"creditColumn"`
		BalanceColumn      *string  `json:"balanceColumn"`
		CheckNumberColumn  *string  `json:"checkNumberColumn"`
		DateFormat         *string  `json:"dateFormat"`
		DecimalSeparator   *string  `json:"decimalSeparator"`
		FlipSign           bool     `json:"flipSign"`
	}

	var w wire
	if err := json.Unmarshal(data, &w); err != nil {
		return err
	}

	out := ColumnMapping{
		DescriptionColumns: w.DescriptionColumns,
		FlipSign:           w.FlipSign,
	}
	if w.AmountMode != nil {
		out.AmountMode = *w.AmountMode
	}
	if w.DateColumn != nil {
		out.DateColumn = *w.DateColumn
	}
	if w.AmountColumn != nil {
		out.AmountColumn = *w.AmountColumn
	}
	if w.DebitColumn != nil {
		out.DebitColumn = *w.DebitColumn
	}
	if w.CreditColumn != nil {
		out.CreditColumn = *w.CreditColumn
	}
	if w.BalanceColumn != nil {
		out.BalanceColumn = *w.BalanceColumn
	}
	if w.CheckNumberColumn != nil {
		out.CheckNumberColumn = *w.CheckNumberColumn
	}
	if w.DateFormat != nil {
		out.DateFormat = *w.DateFormat
	}
	if w.DecimalSeparator != nil {
		out.DecimalSeparator = *w.DecimalSeparator
	}

	*m = out.Normalized()
	return nil
}

// Diagnostic records a non-fatal row skip or statement-level parsing notice.
type Diagnostic struct {
	Row     int    `json:"row,omitempty"`
	Code    string `json:"code"`
	Field   string `json:"field,omitempty"`
	Message string `json:"message"`
}

// ParsedTransaction is one normalized, format-agnostic bank statement line.
// AmountCents is a signed book-delta: positive = money into an asset bank
// account (debit to bank), negative = money out (credit to bank).
type ParsedTransaction struct {
	Date         string            `json:"date"`
	AmountCents  int64             `json:"amount_cents"`
	Description  string            `json:"description"`
	ExternalID   string            `json:"external_id,omitempty"`
	CheckNumber  string            `json:"check_number,omitempty"`
	BalanceCents *int64            `json:"balance_cents,omitempty"`
	Raw          map[string]string `json:"raw,omitempty"`
	RowNumber    int               `json:"row_number,omitempty"`
}

// ParseMeta captures deterministic parser diagnostics and statement-level
// metadata, preserving Laravel's parse_meta keys alongside richer diagnostics.
type ParseMeta struct {
	Parser                string       `json:"parser"`
	Format                Format       `json:"format"`
	Encoding              string       `json:"encoding,omitempty"`
	Delimiter             string       `json:"delimiter,omitempty"`
	DateFormat            string       `json:"date_format,omitempty"`
	DateFormatAmbiguous   bool         `json:"date_format_ambiguous,omitempty"`
	DecimalSeparator      string       `json:"decimal_separator,omitempty"`
	AmountMode            string       `json:"amount_mode,omitempty"`
	FlipSign              bool         `json:"flip_sign,omitempty"`
	HeaderSignature       string       `json:"header_signature,omitempty"`
	TotalRowsRead         int          `json:"total_rows_read,omitempty"`
	RowsSkipped           int          `json:"rows_skipped"`
	AIUsed                bool         `json:"ai_used"`
	OFXDialect            string       `json:"ofx_dialect,omitempty"`
	OFXVersion            string       `json:"ofx_version,omitempty"`
	BankID                string       `json:"bank_id,omitempty"`
	AccountType           string       `json:"account_type,omitempty"`
	AccountIDLast4        string       `json:"account_id_last4,omitempty"`
	IntuitBID             string       `json:"intuit_bid,omitempty"`
	LedgerBalanceAsOf     string       `json:"ledger_balance_as_of,omitempty"`
	AvailableBalanceCents *int64       `json:"available_balance_cents,omitempty"`
	AvailableBalanceAsOf  string       `json:"available_balance_as_of,omitempty"`
	TransactionMinDate    string       `json:"transaction_min_date,omitempty"`
	TransactionMaxDate    string       `json:"transaction_max_date,omitempty"`
	Diagnostics           []Diagnostic `json:"diagnostics,omitempty"`
}

// ParsedStatement is the normalized output of parsing one bank statement file.
// Nullable balances use pointers so an explicit $0.00 closing balance is never
// confused with an absent balance.
type ParsedStatement struct {
	Transactions      []ParsedTransaction `json:"transactions"`
	BeginDate         string              `json:"begin_date,omitempty"`
	EndDate           string              `json:"end_date,omitempty"`
	BeginBalanceCents *int64              `json:"begin_balance_cents,omitempty"`
	EndBalanceCents   *int64              `json:"end_balance_cents,omitempty"`
	Currency          string              `json:"currency,omitempty"`
	Meta              ParseMeta           `json:"meta"`
}

// Count returns the number of normalized transactions in the statement.
func (s ParsedStatement) Count() int {
	return len(s.Transactions)
}

// PageOptions selects a deterministic page and optional inclusive ISO date
// range over a ParsedStatement's transactions.
type PageOptions struct {
	Offset   int
	Limit    int
	FromDate string // inclusive YYYY-MM-DD, optional
	ToDate   string // inclusive YYYY-MM-DD, optional
}

// TransactionPage is a paginated, range-annotated view over a statement's
// normalized transactions.
type TransactionPage struct {
	Items          []ParsedTransaction `json:"items"`
	Total          int                 `json:"total"`
	Offset         int                 `json:"offset"`
	Limit          int                 `json:"limit"`
	HasMore        bool                `json:"has_more"`
	NextOffset     int                 `json:"next_offset"`
	RangeBeginDate string              `json:"range_begin_date,omitempty"`
	RangeEndDate   string              `json:"range_end_date,omitempty"`
}

// Paginate returns a deterministic slice of transactions filtered by the
// optional inclusive date range and bounded by Offset/Limit.
func (s ParsedStatement) Paginate(opts PageOptions) (TransactionPage, error) {
	if opts.Offset < 0 || opts.Limit < 0 {
		return TransactionPage{}, fmt.Errorf("%w: offset and limit must be non-negative", ErrInvalidPageOptions)
	}
	if opts.FromDate != "" {
		if _, ok := parseStrictISODate(opts.FromDate); !ok {
			return TransactionPage{}, fmt.Errorf("%w: invalid from_date %q", ErrInvalidPageOptions, opts.FromDate)
		}
	}
	if opts.ToDate != "" {
		if _, ok := parseStrictISODate(opts.ToDate); !ok {
			return TransactionPage{}, fmt.Errorf("%w: invalid to_date %q", ErrInvalidPageOptions, opts.ToDate)
		}
	}
	if opts.FromDate != "" && opts.ToDate != "" && opts.FromDate > opts.ToDate {
		return TransactionPage{}, fmt.Errorf("%w: from_date %s is after to_date %s", ErrInvalidPageOptions, opts.FromDate, opts.ToDate)
	}

	filtered := make([]ParsedTransaction, 0, len(s.Transactions))
	var rangeMin, rangeMax string
	for _, txn := range s.Transactions {
		if opts.FromDate != "" && txn.Date < opts.FromDate {
			continue
		}
		if opts.ToDate != "" && txn.Date > opts.ToDate {
			continue
		}
		filtered = append(filtered, txn)
		if rangeMin == "" || txn.Date < rangeMin {
			rangeMin = txn.Date
		}
		if rangeMax == "" || txn.Date > rangeMax {
			rangeMax = txn.Date
		}
	}

	total := len(filtered)
	start := opts.Offset
	if start > total {
		start = total
	}
	end := total
	if opts.Limit > 0 && start+opts.Limit < end {
		end = start + opts.Limit
	}

	items := make([]ParsedTransaction, end-start)
	copy(items, filtered[start:end])

	hasMore := end < total
	nextOffset := end
	if !hasMore {
		nextOffset = total
	}

	return TransactionPage{
		Items:          items,
		Total:          total,
		Offset:         start,
		Limit:          opts.Limit,
		HasMore:        hasMore,
		NextOffset:     nextOffset,
		RangeBeginDate: rangeMin,
		RangeEndDate:   rangeMax,
	}, nil
}

// StatementProbe is the cheap first-pass result returned by Parser.Sniff.
type StatementProbe struct {
	Format              Format              `json:"format"`
	NeedsMapping        bool                `json:"needs_mapping"`
	HeaderSignature     string              `json:"header_signature,omitempty"`
	Headers             []string            `json:"headers,omitempty"`
	SampleRows          []map[string]string `json:"sample_rows,omitempty"`
	SampledRows         int                 `json:"sampled_rows,omitempty"`
	HasMoreRows         bool                `json:"has_more_rows,omitempty"`
	DetectedMapping     *ColumnMapping      `json:"detected_mapping,omitempty"`
	Confidence          *float64            `json:"confidence,omitempty"`
	DateFormatAmbiguous bool                `json:"date_format_ambiguous,omitempty"`
	Encoding            string              `json:"encoding,omitempty"`
	Delimiter           string              `json:"delimiter,omitempty"`
	BeginDate           string              `json:"begin_date,omitempty"`
	EndDate             string              `json:"end_date,omitempty"`
	EndBalanceCents     *int64              `json:"end_balance_cents,omitempty"`
	Currency            string              `json:"currency,omitempty"`
	Diagnostics         []Diagnostic        `json:"diagnostics,omitempty"`
}

// ParseOptions configures a full statement parse.
type ParseOptions struct {
	Mapping      *ColumnMapping
	HomeCurrency string
	Limits       Limits
	// Context bounds long-running work such as the pdftotext process. A nil
	// context behaves like context.Background().
	Context context.Context
}

// StatementMetadata holds statement-level header facts extracted by
// MetadataExtractor for reconciliation pre-fill.
type StatementMetadata struct {
	BeginDate             string `json:"begin_date,omitempty"`
	EndDate               string `json:"end_date,omitempty"`
	BeginBalanceCents     *int64 `json:"begin_balance_cents,omitempty"`
	EndBalanceCents       *int64 `json:"end_balance_cents,omitempty"`
	AvailableBalanceCents *int64 `json:"available_balance_cents,omitempty"`
	Currency              string `json:"currency,omitempty"`
	BankID                string `json:"bank_id,omitempty"`
	AccountType           string `json:"account_type,omitempty"`
	AccountIDLast4        string `json:"account_id_last4,omitempty"`
	IntuitBID             string `json:"intuit_bid,omitempty"`
}

// Parser parses one bank statement format family (CSV, XLSX, or OFX/QFX/QBO).
type Parser interface {
	Supports(format Format) bool
	Sniff(r io.Reader, format Format) (StatementProbe, error)
	Parse(r io.Reader, format Format, opts ParseOptions) (ParsedStatement, error)
}

func int64Ptr(v int64) *int64 {
	return &v
}

func float64Ptr(v float64) *float64 {
	return &v
}
