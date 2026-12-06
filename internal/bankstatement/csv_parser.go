package bankstatement

import (
	"errors"
	"fmt"
	"io"
	"strings"
)

// CSVParser parses CSV bank statements deterministically using either an
// explicit ColumnMapping or one inferred by ColumnMappingDetector.
// Mirrors App\Services\Banking\Import\Parsers\TabularStatementParser for CSV.
type CSVParser struct {
	Detector ColumnMappingDetector
	Limits   Limits
}

// Supports reports true only for FormatCSV. OOXML .xlsx is handled by XLSXParser.
func (p CSVParser) Supports(format Format) bool {
	return format == FormatCSV
}

// Sniff reads a bounded prefix of a CSV statement (default 25 data rows),
// computes its header signature, detects a ColumnMapping, and returns up to
// SampleRows (default 10) preview rows plus pagination/encoding metadata.
func (p CSVParser) Sniff(r io.Reader, format Format) (StatementProbe, error) {
	if !p.Supports(format) {
		return StatementProbe{}, fmt.Errorf("%w: %s", ErrUnsupportedFormat, format.Label())
	}

	limits := p.Limits.effective()
	data, err := readCSVTabular(r, limits, limits.SniffRows)
	if err != nil {
		return StatementProbe{}, err
	}
	return probeFromTabular(p.Detector, data, format, limits), nil
}

// Parse deterministically converts every valid CSV row into a normalized
// ParsedTransaction, applying exact cents, date/sign rules, check numbers,
// running balance extraction, and structured skip diagnostics.
func (p CSVParser) Parse(r io.Reader, format Format, opts ParseOptions) (ParsedStatement, error) {
	if !p.Supports(format) {
		return ParsedStatement{}, fmt.Errorf("%w: %s", ErrUnsupportedFormat, format.Label())
	}

	limits := opts.Limits
	if limits == (Limits{}) {
		limits = p.Limits
	}
	limits = limits.effective()

	data, err := readCSVTabular(r, limits, 0)
	if err != nil {
		return ParsedStatement{}, err
	}
	return statementFromTabular(p.Detector, data, format, opts, limits)
}

func probeFromTabular(detector ColumnMappingDetector, data tabularData, format Format, limits Limits) StatementProbe {
	rawRows := make([]map[string]string, len(data.Rows))
	for i, row := range data.Rows {
		rawRows[i] = row.Cells
	}

	detection := detector.Detect(data.Headers, rawRows)

	sampleCount := len(rawRows)
	if sampleCount > limits.SampleRows {
		sampleCount = limits.SampleRows
	}
	sampleRows := make([]map[string]string, sampleCount)
	copy(sampleRows, rawRows[:sampleCount])

	probe := StatementProbe{
		Format:              format,
		NeedsMapping:        detection.Mapping == nil,
		HeaderSignature:     HeaderSignature(data.Headers),
		Headers:             data.Headers,
		SampleRows:          sampleRows,
		SampledRows:         len(rawRows),
		HasMoreRows:         data.HasMoreRows || len(rawRows) > sampleCount,
		DetectedMapping:     detection.Mapping,
		Confidence:          detection.Confidence,
		DateFormatAmbiguous: detection.DateFormatAmbiguous,
		Encoding:            data.Encoding,
	}
	if data.Delimiter != 0 {
		probe.Delimiter = string(data.Delimiter)
	}
	return probe
}

func statementFromTabular(detector ColumnMappingDetector, data tabularData, format Format, opts ParseOptions, limits Limits) (ParsedStatement, error) {
	var (
		mapping             ColumnMapping
		hasMapping          bool
		dateFormatAmbiguous bool
	)

	if opts.Mapping != nil {
		mapping = opts.Mapping.Normalized()
		hasMapping = true
	} else if len(data.Headers) > 0 {
		rawRows := make([]map[string]string, len(data.Rows))
		for i, row := range data.Rows {
			rawRows[i] = row.Cells
		}
		detection := detector.Detect(data.Headers, rawRows)
		if detection.Mapping != nil {
			mapping = detection.Mapping.Normalized()
			hasMapping = true
			dateFormatAmbiguous = detection.DateFormatAmbiguous
		}
	}

	if !hasMapping || !mapping.IsComplete() {
		return ParsedStatement{}, ErrMappingRequired
	}

	transactions := make([]ParsedTransaction, 0, len(data.Rows))
	var (
		diagnostics []Diagnostic
		skipped     int
		beginDate   string
		endDate     string
		endBalance  *int64
	)

	for _, row := range data.Rows {
		txn, diag, ok := csvRowToTransaction(row, mapping)
		if !ok {
			skipped++
			if diag != nil {
				diagnostics = append(diagnostics, *diag)
			}
			continue
		}

		if len(transactions) >= limits.MaxTransactions {
			return ParsedStatement{}, fmt.Errorf("%w: limit is %d transactions", ErrTooManyTransactions, limits.MaxTransactions)
		}

		transactions = append(transactions, txn)

		if beginDate == "" || txn.Date < beginDate {
			beginDate = txn.Date
		}
		// Latest date wins for the closing balance; ties resolve to file order.
		if endDate == "" || txn.Date >= endDate {
			endDate = txn.Date
			if txn.BalanceCents != nil {
				endBalance = int64Ptr(*txn.BalanceCents)
			}
		}
	}

	meta := ParseMeta{
		Parser:              "tabular",
		Format:              format,
		Encoding:            data.Encoding,
		DateFormat:          mapping.DateFormat,
		DateFormatAmbiguous: dateFormatAmbiguous,
		DecimalSeparator:    mapping.DecimalSeparator,
		AmountMode:          mapping.AmountMode,
		FlipSign:            mapping.FlipSign,
		HeaderSignature:     HeaderSignature(data.Headers),
		TotalRowsRead:       data.TotalRowsRead,
		RowsSkipped:         skipped,
		AIUsed:              false,
		TransactionMinDate:  beginDate,
		TransactionMaxDate:  endDate,
		Diagnostics:         diagnostics,
	}
	if data.Delimiter != 0 {
		meta.Delimiter = string(data.Delimiter)
	}

	return ParsedStatement{
		Transactions:    transactions,
		BeginDate:       beginDate,
		EndDate:         endDate,
		EndBalanceCents: endBalance,
		Meta:            meta,
	}, nil
}

func csvRowToTransaction(row tabularRow, mapping ColumnMapping) (ParsedTransaction, *Diagnostic, bool) {
	rawDate := row.Cells[mapping.DateColumn]
	isoDate, ok := ParseDate(rawDate, mapping.DateFormat)
	if !ok {
		return ParsedTransaction{}, &Diagnostic{
			Row:     row.Number,
			Code:    "invalid_date",
			Field:   mapping.DateColumn,
			Message: fmt.Sprintf("skipped row %d: unparseable date %q", row.Number, rawDate),
		}, false
	}

	amountCents, amtDiag, amtOK := csvRowAmount(row, mapping)
	if !amtOK {
		return ParsedTransaction{}, amtDiag, false
	}

	description := csvRowDescription(row.Cells, mapping)

	var checkNumber string
	if mapping.CheckNumberColumn != "" {
		checkNumber = strings.TrimSpace(row.Cells[mapping.CheckNumberColumn])
	}

	var balancePtr *int64
	if mapping.BalanceColumn != "" {
		if bal, balOK, balErr := ParseAmount(row.Cells[mapping.BalanceColumn], mapping.DecimalSeparator); balOK && balErr == nil {
			balancePtr = int64Ptr(bal)
		}
	}

	rawCopy := make(map[string]string, len(row.Cells))
	for k, v := range row.Cells {
		rawCopy[k] = v
	}

	return ParsedTransaction{
		Date:         isoDate,
		AmountCents:  amountCents,
		Description:  description,
		CheckNumber:  checkNumber,
		BalanceCents: balancePtr,
		Raw:          rawCopy,
		RowNumber:    row.Number,
	}, nil, true
}

func csvRowAmount(row tabularRow, mapping ColumnMapping) (int64, *Diagnostic, bool) {
	if mapping.AmountMode == AmountModeDebitCredit {
		var (
			outVal int64
			outOK  bool
			outErr error
			inVal  int64
			inOK   bool
			inErr  error
		)
		if mapping.DebitColumn != "" {
			outVal, outOK, outErr = ParseAmount(row.Cells[mapping.DebitColumn], mapping.DecimalSeparator)
		}
		if mapping.CreditColumn != "" {
			inVal, inOK, inErr = ParseAmount(row.Cells[mapping.CreditColumn], mapping.DecimalSeparator)
		}

		if outErr != nil {
			return 0, amountDiagnostic(row.Number, mapping.DebitColumn, row.Cells[mapping.DebitColumn], outErr), false
		}
		if inErr != nil {
			return 0, amountDiagnostic(row.Number, mapping.CreditColumn, row.Cells[mapping.CreditColumn], inErr), false
		}
		if !outOK && !inOK {
			return 0, &Diagnostic{
				Row:     row.Number,
				Code:    "missing_amount",
				Field:   mapping.DebitColumn + "/" + mapping.CreditColumn,
				Message: fmt.Sprintf("skipped row %d: both debit and credit cells are blank", row.Number),
			}, false
		}

		// Statement "credit"/"deposit" = money in = positive book delta;
		// "debit"/"withdrawal" = money out = negative book delta.
		inAbs := absInt64(inVal)
		outAbs := absInt64(outVal)
		net := inAbs - outAbs
		if net < -MaxSafeCents || net > MaxSafeCents {
			return 0, &Diagnostic{
				Row:     row.Number,
				Code:    "amount_out_of_range",
				Field:   mapping.DebitColumn + "/" + mapping.CreditColumn,
				Message: fmt.Sprintf("skipped row %d: net amount exceeds safe cent range", row.Number),
			}, false
		}
		return net, nil, true
	}

	rawAmount := row.Cells[mapping.AmountColumn]
	amount, ok, err := ParseAmount(rawAmount, mapping.DecimalSeparator)
	if err != nil {
		return 0, amountDiagnostic(row.Number, mapping.AmountColumn, rawAmount, err), false
	}
	if !ok {
		return 0, &Diagnostic{
			Row:     row.Number,
			Code:    "missing_amount",
			Field:   mapping.AmountColumn,
			Message: fmt.Sprintf("skipped row %d: blank amount cell", row.Number),
		}, false
	}

	if mapping.FlipSign {
		amount = -amount
	}
	return amount, nil, true
}

func amountDiagnostic(rowNum int, field, raw string, err error) *Diagnostic {
	code := "invalid_amount"
	if errors.Is(err, ErrAmountRange) {
		code = "amount_out_of_range"
	}
	return &Diagnostic{
		Row:     rowNum,
		Code:    code,
		Field:   field,
		Message: fmt.Sprintf("skipped row %d: %v (%q)", rowNum, err, raw),
	}
}

func csvRowDescription(row map[string]string, mapping ColumnMapping) string {
	parts := make([]string, 0, len(mapping.DescriptionColumns))
	for _, col := range mapping.DescriptionColumns {
		val := strings.TrimSpace(row[col])
		if val != "" {
			parts = append(parts, val)
		}
	}
	return strings.Join(parts, " — ")
}

func absInt64(v int64) int64 {
	if v < 0 {
		return -v
	}
	return v
}
