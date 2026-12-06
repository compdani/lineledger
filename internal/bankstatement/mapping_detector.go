package bankstatement

import (
	"math"
	"regexp"
	"slices"
	"strings"
)

var (
	dateSynonyms = []string{
		"date", "transaction date", "posted date", "posting date",
		"date posted", "trans date", "value date", "effective date",
		"transaction date posted",
	}
	descriptionSynonyms = []string{
		"description", "memo", "payee", "details", "narrative",
		"transaction", "name", "particulars", "merchant", "note",
	}
	amountSynonyms = []string{
		"amount", "transaction amount", "value",
		"amount cad", "amount usd", "net amount",
	}
	debitSynonyms = []string{
		"debit", "withdrawal", "withdrawals", "money out", "paid out",
		"payment", "payments", "debit amount", "withdrawal amount",
		"funds out", "outflow",
	}
	creditSynonyms = []string{
		"credit", "deposit", "deposits", "money in", "paid in",
		"credit amount", "deposit amount", "funds in", "inflow",
	}
	balanceSynonyms = []string{
		"balance", "running balance", "balance amount",
		"ledger balance", "account balance",
	}
	checkSynonyms = []string{
		"cheque", "check", "cheque number", "check number",
		"cheque no", "check no", "chq", "serial",
	}

	nonAlnumPattern        = regexp.MustCompile(`[^a-z0-9]+`)
	commaDecimalEndPattern = regexp.MustCompile(`,\d{2}$`)
	euThousandsPattern     = regexp.MustCompile(`^\d{1,3}(?:\.\d{3})*,\d{2}$`)
)

// ColumnMappingDetector deterministically infers a tabular ColumnMapping from
// header synonyms and sampled rows, mirroring
// App\Services\Banking\Import\Mapping\ColumnMappingDetector.
type ColumnMappingDetector struct{}

// DetectionResult bundles the detected mapping with date-ambiguity and
// confidence signals.
type DetectionResult struct {
	Mapping             *ColumnMapping
	Confidence          *float64
	DateFormatAmbiguous bool
}

// Detect inspects headers and sampled rows and returns a DetectionResult.
// Mapping is nil when at least a date column and an amount (or debit/credit)
// column cannot be identified.
func (d ColumnMappingDetector) Detect(headers []string, rows []map[string]string) DetectionResult {
	if len(headers) == 0 {
		return DetectionResult{}
	}

	used := make([]string, 0, 6)
	addUsed := func(col string) {
		if col != "" {
			used = append(used, col)
		}
	}

	dateCol := matchHeader(headers, dateSynonyms, nil)
	if dateCol == "" {
		return DetectionResult{}
	}
	addUsed(dateCol)

	debitCol := matchHeader(headers, debitSynonyms, used)
	addUsed(debitCol)

	creditCol := matchHeader(headers, creditSynonyms, used)
	addUsed(creditCol)

	amountCol := matchHeader(headers, amountSynonyms, used)
	addUsed(amountCol)

	balanceCol := matchHeader(headers, balanceSynonyms, used)
	addUsed(balanceCol)

	checkCol := matchHeader(headers, checkSynonyms, used)
	addUsed(checkCol)

	var descCols []string
	if desc := matchHeader(headers, descriptionSynonyms, used); desc != "" {
		descCols = []string{desc}
	} else {
		descCols = []string{}
	}

	dateSamples := sampleColumn(rows, dateCol, 12)
	dateGuess := GuessDateFormat(dateSamples)

	if debitCol != "" && creditCol != "" {
		mapping := ColumnMapping{
			AmountMode:         AmountModeDebitCredit,
			DateColumn:         dateCol,
			DescriptionColumns: descCols,
			DebitColumn:        debitCol,
			CreditColumn:       creditCol,
			BalanceColumn:      balanceCol,
			CheckNumberColumn:  checkCol,
			DateFormat:         dateGuess.Format,
			DecimalSeparator:   detectDecimalSeparator(rows, []string{debitCol, creditCol}),
		}
		conf := d.Confidence(mapping)
		return DetectionResult{
			Mapping:             &mapping,
			Confidence:          &conf,
			DateFormatAmbiguous: dateGuess.Ambiguous,
		}
	}

	if amountCol == "" {
		if creditCol != "" {
			amountCol = creditCol
		} else {
			amountCol = debitCol
		}
	}
	if amountCol == "" {
		return DetectionResult{}
	}

	decimalSep := detectDecimalSeparator(rows, []string{amountCol})
	flipSign := detectFlipSign(rows, dateCol, amountCol, balanceCol, dateGuess.Format, decimalSep)

	mapping := ColumnMapping{
		AmountMode:         AmountModeSingle,
		DateColumn:         dateCol,
		DescriptionColumns: descCols,
		AmountColumn:       amountCol,
		BalanceColumn:      balanceCol,
		CheckNumberColumn:  checkCol,
		DateFormat:         dateGuess.Format,
		DecimalSeparator:   decimalSep,
		FlipSign:           flipSign,
	}
	conf := d.Confidence(mapping)
	return DetectionResult{
		Mapping:             &mapping,
		Confidence:          &conf,
		DateFormatAmbiguous: dateGuess.Ambiguous,
	}
}

// Confidence returns a 0.0-1.0 heuristic score matching
// ColumnMappingDetector::confidence().
func (d ColumnMappingDetector) Confidence(mapping ColumnMapping) float64 {
	score := 0.0
	if isExactHeader(mapping.DateColumn, dateSynonyms) {
		score += 0.4
	} else {
		score += 0.2
	}

	if mapping.AmountMode == AmountModeDebitCredit {
		if isExactHeader(mapping.DebitColumn, debitSynonyms) {
			score += 0.3
		} else {
			score += 0.15
		}
		if isExactHeader(mapping.CreditColumn, creditSynonyms) {
			score += 0.3
		} else {
			score += 0.15
		}
	} else {
		singleSynonyms := make([]string, 0, len(amountSynonyms)+len(creditSynonyms)+len(debitSynonyms))
		singleSynonyms = append(singleSynonyms, amountSynonyms...)
		singleSynonyms = append(singleSynonyms, creditSynonyms...)
		singleSynonyms = append(singleSynonyms, debitSynonyms...)
		if isExactHeader(mapping.AmountColumn, singleSynonyms) {
			score += 0.5
		} else {
			score += 0.25
		}
	}

	rounded := math.Round(score*100) / 100
	if rounded > 1.0 {
		return 1.0
	}
	return rounded
}

func matchHeader(headers []string, synonyms []string, exclude []string) string {
	// Exact normalized match wins over a substring match.
	for _, header := range headers {
		if slices.Contains(exclude, header) {
			continue
		}
		norm := normalizeHeaderLabel(header)
		if slices.Contains(synonyms, norm) {
			return header
		}
	}

	for _, header := range headers {
		if slices.Contains(exclude, header) {
			continue
		}
		norm := normalizeHeaderLabel(header)
		if norm == "" {
			continue
		}
		for _, synonym := range synonyms {
			if strings.Contains(norm, synonym) {
				return header
			}
		}
	}

	return ""
}

func isExactHeader(header string, synonyms []string) bool {
	if header == "" {
		return false
	}
	return slices.Contains(synonyms, normalizeHeaderLabel(header))
}

func normalizeHeaderLabel(header string) string {
	lower := asciiLower(trimASCII(header))
	collapsed := nonAlnumPattern.ReplaceAllString(lower, " ")
	return strings.TrimSpace(collapsed)
}

func sampleColumn(rows []map[string]string, column string, limit int) []string {
	if column == "" || limit <= 0 {
		return nil
	}
	values := make([]string, 0, limit)
	for _, row := range rows {
		val := strings.TrimSpace(row[column])
		if val != "" {
			values = append(values, val)
			if len(values) >= limit {
				break
			}
		}
	}
	return values
}

// detectDecimalSeparator detects European comma decimals (e.g. "45,50" or
// "1.234,56") vs Anglo dot decimals ("1,234.56").
func detectDecimalSeparator(rows []map[string]string, columns []string) string {
	for _, col := range columns {
		if col == "" {
			continue
		}
		for _, val := range sampleColumn(rows, col, 12) {
			// Strip trailing parens/CR/DR/currency symbols so "(1.234,56)" is recognized too.
			numeric := amountKeepPattern.ReplaceAllString(val, "")
			if commaDecimalEndPattern.MatchString(numeric) {
				if !strings.Contains(numeric, ".") || euThousandsPattern.MatchString(numeric) {
					return ","
				}
			}
		}
	}
	return "."
}

// detectFlipSign verifies a single amount column's sign convention against a
// running-balance column. It handles both chronological (oldest-first) and
// reverse-chronological (newest-first) statement exports.
func detectFlipSign(rows []map[string]string, dateCol, amountCol, balanceCol, dateFormat, decimalSep string) bool {
	if balanceCol == "" {
		return false
	}

	type point struct {
		date    string
		amount  int64
		balance int64
	}

	points := make([]point, 0, len(rows))
	for _, row := range rows {
		amt, amtOK, amtErr := ParseAmount(row[amountCol], decimalSep)
		bal, balOK, balErr := ParseAmount(row[balanceCol], decimalSep)
		if !amtOK || amtErr != nil || !balOK || balErr != nil {
			continue
		}
		dt, _ := ParseDate(row[dateCol], dateFormat)
		points = append(points, point{
			date:    dt,
			amount:  amt,
			balance: bal,
		})
	}

	if len(points) < 2 {
		return false
	}

	// Determine whether dates are strictly reverse-chronological (newest-first).
	ascSteps := 0
	descSteps := 0
	for i := 1; i < len(points); i++ {
		if points[i-1].date != "" && points[i].date != "" {
			if points[i].date > points[i-1].date {
				ascSteps++
			} else if points[i].date < points[i-1].date {
				descSteps++
			}
		}
	}
	reverseChron := descSteps > 0 && ascSteps == 0

	asIs := 0
	flipped := 0

	for i := 1; i < len(points); i++ {
		var step, amt int64
		if reverseChron {
			// Newer row is i-1, older row is i: bal[i-1] = bal[i] + effectiveAmt[i-1].
			step = points[i-1].balance - points[i].balance
			amt = points[i-1].amount
		} else {
			// Older row is i-1, newer row is i: bal[i] = bal[i-1] + effectiveAmt[i].
			step = points[i].balance - points[i-1].balance
			amt = points[i].amount
		}
		if amt == 0 {
			continue
		}
		if step == amt {
			asIs++
		} else if step == -amt {
			flipped++
		}
	}

	return flipped > asIs
}
