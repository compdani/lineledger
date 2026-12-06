package bankstatement

import (
	"fmt"
	"html"
	"io"
	"regexp"
	"strings"
)

var (
	ofxXMLDeclPattern     = regexp.MustCompile(`(?i)<\?xml\b|<\?OFX\b`)
	ofxVersionHeaderPat   = regexp.MustCompile(`(?im)^VERSION\s*:\s*([0-9.]+)`)
	ofxVersionXMLPat      = regexp.MustCompile(`(?i)<\?OFX\b[^>]*\bVERSION\s*=\s*"([^"]+)"`)
	ofxRootPattern        = regexp.MustCompile(`(?i)<OFX\b`)
	ofxStmtTrnSplitPat    = regexp.MustCompile(`(?i)<STMTTRN\s*>`)
	ofxCommaDecimalAmount = regexp.MustCompile(`^[+-]?\d+,\d{1,2}$`)
)

// OFXParser parses the OFX bank-feed family: OFX (1.x SGML & 2.x XML), QFX
// (Quicken), and QBO (QuickBooks Web Connect), supporting both bank (<STMTRS>)
// and credit card (<CCSTMTRS>) statements.
// Mirrors App\Services\Banking\Import\Parsers\OfxStatementParser.
type OFXParser struct {
	Limits Limits
}

// Supports reports true for FormatOFX, FormatQFX, and FormatQBO.
func (p OFXParser) Supports(format Format) bool {
	return format.IsOFXFamily()
}

// Sniff parses the OFX-family stream into statement-level probe metadata.
// OFX-family files are self-describing so NeedsMapping is always false.
func (p OFXParser) Sniff(r io.Reader, format Format) (StatementProbe, error) {
	if !p.Supports(format) {
		return StatementProbe{}, fmt.Errorf("%w: %s", ErrUnsupportedFormat, format.Label())
	}

	stmt, err := p.Parse(r, format, ParseOptions{Limits: p.Limits})
	if err != nil {
		return StatementProbe{}, err
	}

	return StatementProbe{
		Format:          format,
		NeedsMapping:    false,
		Encoding:        stmt.Meta.Encoding,
		BeginDate:       stmt.BeginDate,
		EndDate:         stmt.EndDate,
		EndBalanceCents: stmt.EndBalanceCents,
		Currency:        stmt.Currency,
		Diagnostics:     stmt.Meta.Diagnostics,
	}, nil
}

// Parse reads an OFX, QFX, or QBO statement into normalized transactions,
// period dates, closing ledger balance, currency, and institution diagnostics.
func (p OFXParser) Parse(r io.Reader, format Format, opts ParseOptions) (ParsedStatement, error) {
	if !p.Supports(format) {
		return ParsedStatement{}, fmt.Errorf("%w: %s", ErrUnsupportedFormat, format.Label())
	}

	limits := opts.Limits
	if limits == (Limits{}) {
		limits = p.Limits
	}
	limits = limits.effective()

	raw, err := readBounded(r, limits.MaxBytes)
	if err != nil {
		return ParsedStatement{}, err
	}

	content, encoding, err := decodeTextPayload(raw, true)
	if err != nil {
		return ParsedStatement{}, err
	}

	dialect := "sgml"
	if ofxXMLDeclPattern.MatchString(content) {
		dialect = "xml"
	}
	ofxVersion := extractOFXVersion(content)

	var diagnostics []Diagnostic
	if !ofxRootPattern.MatchString(content) {
		diagnostics = append(diagnostics, Diagnostic{
			Code:    "missing_ofx_root",
			Message: "input does not contain an <OFX> root element",
		})
	}

	// Isolate <BANKTRANLIST> so statement-level aggregates like <LEDGERBAL>
	// cannot bleed into the last <STMTTRN> when SGML omits closing tags.
	listRegions := extractOFXContainers(content, "BANKTRANLIST")
	if len(listRegions) == 0 {
		listRegions = []string{isolateUnclosedTranList(content)}
	}

	transactions := make([]ParsedTransaction, 0)
	seenFITIDs := make(map[string]int)
	var (
		totalChunks int
		skipped     int
		txnMinDate  string
		txnMaxDate  string
	)

	for _, region := range listRegions {
		parts := ofxStmtTrnSplitPat.Split(region, -1)
		if len(parts) <= 1 {
			continue
		}
		for _, chunk := range parts[1:] {
			totalChunks++
			chunk = untilOFXTransactionEnd(chunk)

			if len(chunk) > limits.MaxCellBytes*4 {
				return ParsedStatement{}, fmt.Errorf("%w: STMTTRN #%d exceeds maximum size", ErrFieldTooLarge, totalChunks)
			}

			rawAmt, err := ofxField(chunk, "TRNAMT", limits.MaxCellBytes)
			if err != nil {
				return ParsedStatement{}, err
			}
			rawDate, err := ofxField(chunk, "DTPOSTED", limits.MaxCellBytes)
			if err != nil {
				return ParsedStatement{}, err
			}

			amtCents, amtOK, amtErr := parseOFXAmount(rawAmt)
			if amtErr != nil {
				skipped++
				diagnostics = append(diagnostics, *amountDiagnostic(totalChunks, "TRNAMT", rawAmt, amtErr))
				continue
			}
			if !amtOK {
				skipped++
				diagnostics = append(diagnostics, Diagnostic{
					Row:     totalChunks,
					Code:    "missing_amount",
					Field:   "TRNAMT",
					Message: fmt.Sprintf("skipped transaction %d: missing TRNAMT", totalChunks),
				})
				continue
			}

			isoDate, dateOK := ParseOFXDate(rawDate)
			if !dateOK {
				skipped++
				diagnostics = append(diagnostics, Diagnostic{
					Row:     totalChunks,
					Code:    "invalid_date",
					Field:   "DTPOSTED",
					Message: fmt.Sprintf("skipped transaction %d: invalid DTPOSTED %q", totalChunks, rawDate),
				})
				continue
			}

			if len(transactions) >= limits.MaxTransactions {
				return ParsedStatement{}, fmt.Errorf("%w: limit is %d transactions", ErrTooManyTransactions, limits.MaxTransactions)
			}

			name, err := ofxField(chunk, "NAME", limits.MaxCellBytes)
			if err != nil {
				return ParsedStatement{}, err
			}
			memo, err := ofxField(chunk, "MEMO", limits.MaxCellBytes)
			if err != nil {
				return ParsedStatement{}, err
			}
			fitid, err := ofxField(chunk, "FITID", limits.MaxCellBytes)
			if err != nil {
				return ParsedStatement{}, err
			}
			checkNum, err := ofxField(chunk, "CHECKNUM", limits.MaxCellBytes)
			if err != nil {
				return ParsedStatement{}, err
			}

			if fitid == "" {
				diagnostics = append(diagnostics, Diagnostic{
					Row:     totalChunks,
					Code:    "missing_fitid",
					Field:   "FITID",
					Message: fmt.Sprintf("transaction %d has no FITID; dedupe will fall back to date/amount/description fingerprint", totalChunks),
				})
			} else if firstIdx, dup := seenFITIDs[fitid]; dup {
				diagnostics = append(diagnostics, Diagnostic{
					Row:     totalChunks,
					Code:    "duplicate_fitid",
					Field:   "FITID",
					Message: fmt.Sprintf("transaction %d repeats FITID %q first seen at transaction %d", totalChunks, fitid, firstIdx),
				})
			} else {
				seenFITIDs[fitid] = totalChunks
			}

			desc := joinOFXDescription(unescapeOFXText(name), unescapeOFXText(memo))
			checkNum = unescapeOFXText(checkNum)

			transactions = append(transactions, ParsedTransaction{
				Date:        isoDate,
				AmountCents: amtCents,
				Description: desc,
				ExternalID:  fitid,
				CheckNumber: checkNum,
				Raw:         map[string]string{"ofx": strings.TrimSpace(chunk)},
				RowNumber:   totalChunks,
			})

			if txnMinDate == "" || isoDate < txnMinDate {
				txnMinDate = isoDate
			}
			if txnMaxDate == "" || isoDate > txnMaxDate {
				txnMaxDate = isoDate
			}
		}
	}

	// Statement-level metadata: period, balances, currency, bank/account/QBO tags.
	listScope := strings.Join(listRegions, "\n")
	rawBeginDate := firstNonEmptyOFXField(listScope, content, "DTSTART", limits.MaxCellBytes)
	rawEndDate := firstNonEmptyOFXField(listScope, content, "DTEND", limits.MaxCellBytes)

	beginDate, _ := ParseOFXDate(rawBeginDate)
	endDate, _ := ParseOFXDate(rawEndDate)

	var (
		endBalance    *int64
		ledgerAsOf    string
		availBalance  *int64
		availableAsOf string
	)

	if ledgerBlock, ok := extractFirstOFXContainer(content, "LEDGERBAL"); ok {
		if rawBal, err := ofxField(ledgerBlock, "BALAMT", limits.MaxCellBytes); err == nil {
			if bal, ok, err := parseOFXAmount(rawBal); ok && err == nil {
				endBalance = int64Ptr(bal)
			}
		}
		if rawAsOf, err := ofxField(ledgerBlock, "DTASOF", limits.MaxCellBytes); err == nil {
			if asOf, ok := ParseOFXDate(rawAsOf); ok {
				ledgerAsOf = asOf
			}
		}
	}

	if endDate == "" && ledgerAsOf != "" {
		endDate = ledgerAsOf
	}

	if availBlock, ok := extractFirstOFXContainer(content, "AVAILBAL"); ok {
		if rawBal, err := ofxField(availBlock, "BALAMT", limits.MaxCellBytes); err == nil {
			if bal, ok, err := parseOFXAmount(rawBal); ok && err == nil {
				availBalance = int64Ptr(bal)
			}
		}
		if rawAsOf, err := ofxField(availBlock, "DTASOF", limits.MaxCellBytes); err == nil {
			if asOf, ok := ParseOFXDate(rawAsOf); ok {
				availableAsOf = asOf
			}
		}
	}

	currency := strings.ToUpper(unescapeOFXText(safeOFXField(content, "CURDEF", limits.MaxCellBytes)))
	bankID := unescapeOFXText(safeOFXField(content, "BANKID", limits.MaxCellBytes))
	acctType := strings.ToUpper(unescapeOFXText(safeOFXField(content, "ACCTTYPE", limits.MaxCellBytes)))
	if acctType == "" && containsFold(content, "<CCSTMTRS") {
		acctType = "CREDITCARD"
	}
	acctID := unescapeOFXText(safeOFXField(content, "ACCTID", limits.MaxCellBytes))
	acctIDLast4 := maskAccountLast4(acctID)
	intuitBID := unescapeOFXText(safeOFXField(content, "INTU.BID", limits.MaxCellBytes))

	return ParsedStatement{
		Transactions:    transactions,
		BeginDate:       beginDate,
		EndDate:         endDate,
		EndBalanceCents: endBalance,
		Currency:        currency,
		Meta: ParseMeta{
			Parser:                "ofx",
			Format:                format,
			Encoding:              encoding,
			TotalRowsRead:         totalChunks,
			RowsSkipped:           skipped,
			AIUsed:                false,
			OFXDialect:            dialect,
			OFXVersion:            ofxVersion,
			BankID:                bankID,
			AccountType:           acctType,
			AccountIDLast4:        acctIDLast4,
			IntuitBID:             intuitBID,
			LedgerBalanceAsOf:     ledgerAsOf,
			AvailableBalanceCents: availBalance,
			AvailableBalanceAsOf:  availableAsOf,
			TransactionMinDate:    txnMinDate,
			TransactionMaxDate:    txnMaxDate,
			Diagnostics:           diagnostics,
		},
	}, nil
}

func parseOFXAmount(raw string) (int64, bool, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return 0, false, nil
	}
	decimalSep := "."
	if ofxCommaDecimalAmount.MatchString(trimmed) {
		decimalSep = ","
	}
	return ParseAmount(trimmed, decimalSep)
}

func joinOFXDescription(name, memo string) string {
	switch {
	case name != "" && memo != "":
		return name + " " + memo
	case name != "":
		return name
	default:
		return memo
	}
}

func unescapeOFXText(value string) string {
	if value == "" || !strings.ContainsRune(value, '&') {
		return value
	}
	return strings.TrimSpace(html.UnescapeString(value))
}

func extractOFXVersion(content string) string {
	prefix := content
	if len(prefix) > 1024 {
		prefix = prefix[:1024]
	}
	if m := ofxVersionHeaderPat.FindStringSubmatch(prefix); len(m) == 2 {
		return strings.TrimSpace(m[1])
	}
	if m := ofxVersionXMLPat.FindStringSubmatch(prefix); len(m) == 2 {
		return strings.TrimSpace(m[1])
	}
	return ""
}

func firstNonEmptyOFXField(primary, fallback, tag string, maxBytes int) string {
	if v := safeOFXField(primary, tag, maxBytes); v != "" {
		return v
	}
	return safeOFXField(fallback, tag, maxBytes)
}

func safeOFXField(haystack, tag string, maxBytes int) string {
	v, err := ofxField(haystack, tag, maxBytes)
	if err != nil {
		return ""
	}
	return v
}

// ofxField extracts the value of a single OFX leaf tag, handling both OFX 1.x
// SGML (unclosed tags terminated by '<' or newline) and OFX 2.x XML (closed
// tags, including multi-line pretty-printed elements).
func ofxField(haystack, tag string, maxBytes int) (string, error) {
	openTag := "<" + tag + ">"
	idx := indexFold(haystack, openTag)
	if idx < 0 {
		return "", nil
	}
	rest := haystack[idx+len(openTag):]

	// First try single-line value stopping at '<', '\r', or '\n' (SGML & compact XML).
	end := strings.IndexAny(rest, "<\r\n")
	if end < 0 {
		end = len(rest)
	}
	if end > maxBytes {
		return "", fmt.Errorf("%w: OFX tag <%s> exceeds %d bytes", ErrFieldTooLarge, tag, maxBytes)
	}
	val := strings.TrimSpace(rest[:end])
	if val != "" {
		return val, nil
	}

	// Fallback for pretty-printed XML where whitespace/newline precedes the text
	// before a matching </TAG>.
	closeTag := "</" + tag + ">"
	closeIdx := indexFold(rest, closeTag)
	if closeIdx < 0 {
		return "", nil
	}
	inner := rest[:closeIdx]
	if strings.ContainsRune(inner, '<') {
		return "", nil
	}
	if len(inner) > maxBytes {
		return "", fmt.Errorf("%w: OFX tag <%s> exceeds %d bytes", ErrFieldTooLarge, tag, maxBytes)
	}
	return strings.TrimSpace(inner), nil
}

// extractOFXContainers returns the inner bodies of all <TAG>...</TAG> blocks
// (case-insensitive).
func extractOFXContainers(content, tag string) []string {
	openTag := "<" + tag + ">"
	closeTag := "</" + tag + ">"
	var results []string
	offset := 0
	for offset < len(content) {
		relOpen := indexFold(content[offset:], openTag)
		if relOpen < 0 {
			break
		}
		bodyStart := offset + relOpen + len(openTag)
		relClose := indexFold(content[bodyStart:], closeTag)
		if relClose < 0 {
			break
		}
		results = append(results, content[bodyStart:bodyStart+relClose])
		offset = bodyStart + relClose + len(closeTag)
	}
	return results
}

func extractFirstOFXContainer(content, tag string) (string, bool) {
	blocks := extractOFXContainers(content, tag)
	if len(blocks) > 0 {
		return blocks[0], true
	}
	// Tolerate unclosed SGML aggregate (e.g. <LEDGERBAL> right before </STMTRS>).
	openTag := "<" + tag + ">"
	idx := indexFold(content, openTag)
	if idx < 0 {
		return "", false
	}
	rest := content[idx+len(openTag):]
	for _, boundary := range []string{"<AVAILBAL>", "<LEDGERBAL>", "</STMTRS>", "</CCSTMTRS>", "</OFX>"} {
		if strings.EqualFold(boundary, openTag) {
			continue
		}
		if pos := indexFold(rest, boundary); pos >= 0 {
			rest = rest[:pos]
		}
	}
	return rest, true
}

// isolateUnclosedTranList bounds the search area when <BANKTRANLIST> is absent
// or lacks a closing </BANKTRANLIST> tag so balance aggregates never bleed in.
func isolateUnclosedTranList(content string) string {
	region := content
	if idx := indexFold(region, "<BANKTRANLIST>"); idx >= 0 {
		region = region[idx+len("<BANKTRANLIST>"):]
	}
	for _, boundary := range []string{"</BANKTRANLIST>", "<LEDGERBAL>", "<AVAILBAL>"} {
		if pos := indexFold(region, boundary); pos >= 0 {
			region = region[:pos]
		}
	}
	return region
}

func untilOFXTransactionEnd(chunk string) string {
	for _, marker := range []string{"</STMTTRN>", "<STMTTRN>", "</BANKTRANLIST>", "<LEDGERBAL>", "<AVAILBAL>"} {
		if pos := indexFold(chunk, marker); pos >= 0 {
			chunk = chunk[:pos]
		}
	}
	return chunk
}

func maskAccountLast4(acctID string) string {
	cleaned := strings.TrimSpace(acctID)
	if cleaned == "" {
		return ""
	}
	if len(cleaned) <= 4 {
		return cleaned
	}
	return cleaned[len(cleaned)-4:]
}

func containsFold(s, substr string) bool {
	return indexFold(s, substr) >= 0
}

// indexFold locates substr in s using ASCII case-insensitive matching without
// allocating a lowercased copy of the full document.
func indexFold(s, substr string) int {
	n := len(substr)
	if n == 0 {
		return 0
	}
	if n > len(s) {
		return -1
	}
	firstLower := asciiLowerByte(substr[0])
	firstUpper := asciiUpperByte(substr[0])
	limit := len(s) - n
	for i := 0; i <= limit; i++ {
		c := s[i]
		if c != firstLower && c != firstUpper {
			continue
		}
		matched := true
		for j := 1; j < n; j++ {
			if asciiLowerByte(s[i+j]) != asciiLowerByte(substr[j]) {
				matched = false
				break
			}
		}
		if matched {
			return i
		}
	}
	return -1
}

func asciiLowerByte(b byte) byte {
	if b >= 'A' && b <= 'Z' {
		return b + ('a' - 'A')
	}
	return b
}

func asciiUpperByte(b byte) byte {
	if b >= 'a' && b <= 'z' {
		return b - ('a' - 'A')
	}
	return b
}
