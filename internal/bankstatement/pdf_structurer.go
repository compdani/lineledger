package bankstatement

import (
	"regexp"
	"strconv"
	"strings"
	"time"
)

// PdfTextStructurer port of App\Services\Banking\Import\Support\PdfTextStructurer.
//
// It turns plain text extracted from a statement PDF into transactions using
// the same two strategies as Laravel:
//
//  1. Running-balance delta (preferred): an opening-balance row plus a trailing
//     running-balance column signs every amount from balance[i]-balance[i-1].
//  2. Trailing amount (fallback): a leading date, then a signed amount and an
//     optional running balance.
//
// Dates without a year ("Mar 09") take the year inferred from the statement
// text. The output feeds the same fingerprint, dedupe and commit path as the
// CSV/XLSX/OFX parsers.
var (
	pdfMoneyPattern   = regexp.MustCompile(`(?i)\(?-?\$?\d[\d,]*\.\d{2}\)?(?:\s?(?:CR|DR))?`)
	pdfOpeningPattern = regexp.MustCompile(`(?i)\b(opening balance|balance (brought|carried) forward|previous balance|balance forward)\b`)
	pdfSummaryPattern = regexp.MustCompile(`(?i)\b(closing|sub-?total|totals?)\b`)
	pdfClosingPattern = regexp.MustCompile(`(?i)\b(closing|ending|new)\s+(balance|totals?)\b`)
	pdfWhitespace     = regexp.MustCompile(`\s+`)
	pdfYearPattern    = regexp.MustCompile(`(20\d{2})`)
	pdfPeriodPattern  = regexp.MustCompile(`(?i)\b(period|statement|closing|ending|as of|date)\b`)
	pdfYearOnly       = regexp.MustCompile(`\b(20\d{2})\b`)

	pdfMonthAbbrev = map[string]int{
		"jan": 1, "feb": 2, "mar": 3, "apr": 4, "may": 5, "jun": 6,
		"jul": 7, "aug": 8, "sep": 9, "oct": 10, "nov": 11, "dec": 12,
	}

	pdfMonthFirstPattern = regexp.MustCompile(`(?i)^\s*([A-Za-z]{3})[a-z]*\.?\s+(\d{1,2})`)
	pdfDayFirstPattern   = regexp.MustCompile(`(?i)^\s*(\d{1,2})\s+([A-Za-z]{3})[a-z]*\.?`)
	pdfFullDatePattern   = regexp.MustCompile(`^\s*(\d{4}-\d{1,2}-\d{1,2}|\d{1,2}[\/.]\d{1,2}[\/.]\d{2,4}|[A-Za-z]{3,9}\.?\s+\d{1,2},?\s+\d{4}|\d{1,2}[ -][A-Za-z]{3,9}\.?[ -]\d{2,4})`)
)

type pdfMoneyToken struct {
	cents  int64
	offset int
}

type pdfEvent struct {
	date   string
	end    int
	line   string
	tokens []pdfMoneyToken
}

type pdfStructure struct {
	transactions []ParsedTransaction
	beginDate    string
	endDate      string
	endBalance   *int64
	skipped      int
}

// structurePDFText parses extracted statement text.
func structurePDFText(text string) pdfStructure {
	lines := splitPDFLines(text)
	year := inferPDFYear(lines, time.Now().UTC().Year())

	events := make([]pdfEvent, 0, len(lines))
	for _, line := range lines {
		date, end, ok := leadingPDFDate(line, year)
		if !ok {
			continue
		}
		tokens := moneyTokens(line)
		if len(tokens) == 0 {
			continue
		}
		events = append(events, pdfEvent{date: date, end: end, line: line, tokens: tokens})
	}

	seed, hasSeed := openingSeed(events)
	var out pdfStructure
	if hasSeed {
		out = pdfByBalanceDelta(events, seed)
	} else {
		out = pdfByTrailingAmount(events)
	}
	if out.endBalance == nil {
		out.endBalance = pdfClosingBalance(lines)
	}
	return out
}

func splitPDFLines(text string) []string {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	return strings.Split(text, "\n")
}

func moneyTokens(line string) []pdfMoneyToken {
	matches := pdfMoneyPattern.FindAllStringIndex(line, -1)
	tokens := make([]pdfMoneyToken, 0, len(matches))
	for _, m := range matches {
		cents, ok, err := ParseAmount(line[m[0]:m[1]], ".")
		if err != nil || !ok {
			continue
		}
		tokens = append(tokens, pdfMoneyToken{cents: cents, offset: m[0]})
	}
	return tokens
}

func pdfByBalanceDelta(events []pdfEvent, seed int64) pdfStructure {
	previous := seed
	out := pdfStructure{transactions: make([]ParsedTransaction, 0, len(events))}

	for _, event := range events {
		balance := event.tokens[len(event.tokens)-1].cents

		// The opening-balance row only seeds the running balance; never emit it.
		if pdfOpeningPattern.MatchString(event.line) {
			previous = balance
			continue
		}
		// Summary rows carry column totals, not a running balance.
		if pdfSummaryPattern.MatchString(event.line) {
			continue
		}

		amount := balance - previous
		previous = balance
		if amount == 0 {
			out.skipped++
			continue
		}

		out.transactions = append(out.transactions, pdfTransaction(event, amount, &balance))
		extendPDFPeriod(&out, event.date)
	}
	if len(out.transactions) > 0 {
		end := previous
		out.endBalance = &end
	}
	return out
}

func pdfByTrailingAmount(events []pdfEvent) pdfStructure {
	out := pdfStructure{transactions: make([]ParsedTransaction, 0, len(events))}

	for _, event := range events {
		if pdfOpeningPattern.MatchString(event.line) || pdfSummaryPattern.MatchString(event.line) {
			out.skipped++
			continue
		}

		var amount int64
		var balance *int64
		if len(event.tokens) >= 2 {
			amount = event.tokens[len(event.tokens)-2].cents
			end := event.tokens[len(event.tokens)-1].cents
			balance = &end
			out.endBalance = &end
		} else {
			amount = event.tokens[0].cents
		}

		out.transactions = append(out.transactions, pdfTransaction(event, amount, balance))
		extendPDFPeriod(&out, event.date)
	}
	return out
}

func pdfTransaction(event pdfEvent, amount int64, balance *int64) ParsedTransaction {
	txn := ParsedTransaction{
		Date:        event.date,
		AmountCents: amount,
		Description: descriptionBetweenOffsets(event.line, event.end, event.tokens[0].offset),
		Raw:         map[string]string{"line": trimASCII(event.line)},
	}
	if balance != nil {
		txn.BalanceCents = balance
	}
	return txn
}

func extendPDFPeriod(out *pdfStructure, date string) {
	if out.beginDate == "" || date < out.beginDate {
		out.beginDate = date
	}
	if out.endDate == "" || date >= out.endDate {
		out.endDate = date
	}
}

func descriptionBetweenOffsets(line string, start, moneyOffset int) string {
	if start < 0 {
		start = 0
	}
	if start > len(line) {
		start = len(line)
	}
	var slice string
	if moneyOffset > start {
		slice = line[start:moneyOffset]
	} else {
		slice = line[start:]
	}
	return trimASCII(pdfWhitespace.ReplaceAllString(slice, " "))
}

func openingSeed(events []pdfEvent) (int64, bool) {
	for _, event := range events {
		if pdfOpeningPattern.MatchString(event.line) {
			return event.tokens[len(event.tokens)-1].cents, true
		}
	}
	return 0, false
}

func pdfClosingBalance(lines []string) *int64 {
	for _, line := range lines {
		if !pdfClosingPattern.MatchString(line) {
			continue
		}
		tokens := moneyTokens(line)
		if len(tokens) > 0 {
			value := tokens[len(tokens)-1].cents
			return &value
		}
	}
	return nil
}

func inferPDFYear(lines []string, fallback int) int {
	for _, line := range lines {
		m := pdfYearPattern.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		if pdfPeriodPattern.MatchString(line) {
			if year, err := strconv.Atoi(m[1]); err == nil {
				return year
			}
		}
	}

	counts := make(map[int]int)
	for _, line := range lines {
		for _, found := range pdfYearOnly.FindAllString(line, -1) {
			if year, err := strconv.Atoi(found); err == nil {
				counts[year]++
			}
		}
	}
	best, bestCount := 0, 0
	for year, count := range counts {
		if count > bestCount || (count == bestCount && year > best) {
			best, bestCount = year, count
		}
	}
	if best > 0 {
		return best
	}
	return fallback
}

// leadingPDFDate returns the parsed ISO date and the byte offset where the
// date token ends.
func leadingPDFDate(line string, year int) (string, int, bool) {
	// "Mar 09" / "Mar. 9" — month abbreviation then day, no year.
	if m := pdfMonthFirstPattern.FindStringSubmatchIndex(line); m != nil {
		tokenEnd := m[5]
		if tokenEnd >= len(line) || line[tokenEnd] < '0' || line[tokenEnd] > '9' {
			month, ok := pdfMonthAbbrev[strings.ToLower(line[m[2]:m[3]])]
			if ok {
				day := parseSmallInt(line[m[4]:m[5]])
				if date, valid := makePDFDate(year, month, day); valid {
					return date, tokenEnd, true
				}
			}
		}
	}

	// "09 Mar" — day then month abbreviation, no year.
	if m := pdfDayFirstPattern.FindStringSubmatchIndex(line); m != nil {
		month, ok := pdfMonthAbbrev[strings.ToLower(line[m[4]:m[5]])]
		if ok {
			day := parseSmallInt(line[m[2]:m[3]])
			if date, valid := makePDFDate(year, month, day); valid {
				return date, m[5], true
			}
		}
	}

	// Full dates that carry their own year.
	if m := pdfFullDatePattern.FindStringSubmatchIndex(line); m != nil {
		parsed := parsePDFFullDate(strings.TrimSpace(line[m[2]:m[3]]))
		if parsed != "" {
			return parsed, m[3], true
		}
	}
	return "", 0, false
}

func parseSmallInt(value string) int {
	n := 0
	for _, c := range value {
		if c < '0' || c > '9' {
			return 0
		}
		n = n*10 + int(c-'0')
	}
	return n
}

func makePDFDate(year, month, day int) (string, bool) {
	if month < 1 || month > 12 || day < 1 || day > 31 {
		return "", false
	}
	t := time.Date(year, time.Month(month), day, 0, 0, 0, 0, time.UTC)
	if t.Year() != year || int(t.Month()) != month || t.Day() != day {
		return "", false
	}
	return t.Format(time.DateOnly), true
}

func parsePDFFullDate(value string) string {
	if value == "" {
		return ""
	}
	layouts := []string{
		"2006-01-02", "2006-1-2",
		"01/02/2006", "1/2/2006",
		"02/01/2006", "2/1/2006",
		"Jan 2, 2006", "Jan 2 2006",
		"2 Jan 2006", "02 Jan 2006",
		"2-Jan-2006", "02-Jan-2006",
		"02/01/06", "2/1/06",
		"01/02/06", "1/2/06",
	}
	for _, layout := range layouts {
		if t, err := time.Parse(layout, value); err == nil && t.Year() > 0 {
			return t.Format(time.DateOnly)
		}
	}
	if iso, ok := ParseDate(value, ""); ok {
		return iso
	}
	return ""
}
