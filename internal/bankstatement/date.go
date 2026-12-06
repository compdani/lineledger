package bankstatement

import (
	"regexp"
	"strconv"
	"strings"
	"time"
)

// DateFormatGuess is the output of GuessDateFormat, mirroring
// App\Services\Banking\Import\Support\DateFormatGuesser::guess().
type DateFormatGuess struct {
	Format    string `json:"format"`
	Ambiguous bool   `json:"ambiguous"`
}

// candidateDateFormats preserves the exact priority order from
// DateFormatGuesser::CANDIDATES (most specific / least ambiguous first).
var candidateDateFormats = []string{
	"Y-m-d", "Y/m/d", "d M Y", "d-M-Y", "d M, Y", "M d, Y", "M d Y", "j M Y", "d F Y", "F j, Y",
	"m/d/Y", "d/m/Y", "m-d-Y", "d-m-Y", "m/d/y", "d/m/y", "Y.m.d", "d.m.Y", "Ymd",
}

var (
	firstPartDigitsPattern = regexp.MustCompile(`^(\d{1,2})[/\-.]`)
	lenientDateLayouts     = []string{
		"2006-01-02",
		"2006/01/02",
		"2006.01.02",
		"2006-1-2",
		"2006/1/2",
		time.RFC3339,
		"2006-01-02 15:04:05",
		"2006-01-02T15:04:05",
		"02 Jan 2006",
		"2 Jan 2006",
		"02-Jan-2006",
		"2-Jan-2006",
		"02 Jan, 2006",
		"2 Jan, 2006",
		"Jan 02, 2006",
		"Jan 2, 2006",
		"Jan 02 2006",
		"Jan 2 2006",
		"02 January 2006",
		"2 January 2006",
		"January 02, 2006",
		"January 2, 2006",
		"January 02 2006",
		"January 2 2006",
		"20060102",
	}
)

// GuessDateFormat infers the PHP date() format string used by a column from a
// sample of raw date strings, and flags US (month-first) vs EU (day-first)
// ambiguity when every sample parses cleanly under both readings.
func GuessDateFormat(samples []string) DateFormatGuess {
	cleaned := make([]string, 0, len(samples))
	for _, s := range samples {
		trimmed := strings.TrimSpace(s)
		if trimmed != "" {
			cleaned = append(cleaned, trimmed)
		}
	}
	if len(cleaned) == 0 {
		return DateFormatGuess{Format: "Y-m-d", Ambiguous: false}
	}

	best := "Y-m-d"
	bestHits := -1

	for _, format := range candidateDateFormats {
		hits := 0
		for _, sample := range cleaned {
			if parsesStrictRoundTrip(sample, format) {
				hits++
			}
		}
		if hits > bestHits {
			bestHits = hits
			best = format
		}
	}

	ambiguous := (allParseStrict(cleaned, "m/d/Y") && allParseStrict(cleaned, "d/m/Y") && !anyHasFirstPartOver12(cleaned)) ||
		(allParseStrict(cleaned, "m-d-Y") && allParseStrict(cleaned, "d-m-Y") && !anyHasFirstPartOver12(cleaned)) ||
		(allParseStrict(cleaned, "m/d/y") && allParseStrict(cleaned, "d/m/y") && !anyHasFirstPartOver12(cleaned))

	return DateFormatGuess{Format: best, Ambiguous: ambiguous}
}

// ParseDate parses a tabular date cell using the configured PHP date() format
// first (accepting both zero-padded and unpadded day/month values like PHP's
// CarbonImmutable::createFromFormat), then falling back to unambiguous lenient
// layouts. Returns canonical ISO YYYY-MM-DD.
func ParseDate(value string, phpFormat string) (string, bool) {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return "", false
	}

	if phpFormat != "" {
		if strictLayout, ok := phpFormatToGoLayout(phpFormat, false); ok {
			if t, err := time.Parse(strictLayout, trimmed); err == nil && t.Year() > 0 {
				return t.Format(time.DateOnly), true
			}
		}
		if flexLayout, ok := phpFormatToGoLayout(phpFormat, true); ok {
			if t, err := time.Parse(flexLayout, trimmed); err == nil && t.Year() > 0 {
				return t.Format(time.DateOnly), true
			}
		}
	}

	for _, layout := range lenientDateLayouts {
		if t, err := time.Parse(layout, trimmed); err == nil && t.Year() > 0 {
			return t.Format(time.DateOnly), true
		}
	}

	return "", false
}

// ParseOFXDate parses an OFX/QFX/QBO date string (e.g. "20260105",
// "20260105120000", "20260105120000.000[-5:EST]") into ISO YYYY-MM-DD by
// strictly validating the leading YYYYMMDD calendar date.
func ParseOFXDate(value string) (string, bool) {
	trimmed := strings.TrimSpace(value)
	if len(trimmed) < 8 {
		return "", false
	}
	prefix := trimmed[:8]
	for i := 0; i < 8; i++ {
		if prefix[i] < '0' || prefix[i] > '9' {
			return "", false
		}
	}
	t, err := time.Parse("20060102", prefix)
	if err != nil || t.Year() == 0 || t.Format("20060102") != prefix {
		return "", false
	}
	return t.Format(time.DateOnly), true
}

func parseStrictISODate(value string) (time.Time, bool) {
	t, err := time.Parse(time.DateOnly, value)
	if err != nil || t.Year() == 0 || t.Format(time.DateOnly) != value {
		return time.Time{}, false
	}
	return t, true
}

func parsesStrictRoundTrip(value string, phpFormat string) bool {
	layout, ok := phpFormatToGoLayout(phpFormat, false)
	if !ok {
		return false
	}
	t, err := time.Parse(layout, value)
	if err != nil || t.Year() == 0 {
		return false
	}
	return t.Format(layout) == value
}

func allParseStrict(samples []string, phpFormat string) bool {
	for _, sample := range samples {
		if !parsesStrictRoundTrip(sample, phpFormat) {
			return false
		}
	}
	return true
}

func anyHasFirstPartOver12(samples []string) bool {
	for _, sample := range samples {
		if m := firstPartDigitsPattern.FindStringSubmatch(sample); len(m) == 2 {
			if n, err := strconv.Atoi(m[1]); err == nil && n > 12 {
				return true
			}
		}
	}
	return false
}

// phpFormatToGoLayout translates PHP date() tokens used in ColumnMapping into a
// Go time.Parse layout. When flexible is true, zero-padded numeric month/day
// tokens ('m', 'd') map to '1'/'2' so unpadded inputs like "1/5/2026" match
// "m/d/Y" the way PHP's CarbonImmutable::createFromFormat does.
func phpFormatToGoLayout(phpFormat string, flexible bool) (string, bool) {
	if phpFormat == "" {
		return "", false
	}
	var b strings.Builder
	b.Grow(len(phpFormat) + 8)
	for i := 0; i < len(phpFormat); i++ {
		ch := phpFormat[i]
		if ch == '\\' && i+1 < len(phpFormat) {
			i++
			b.WriteByte(phpFormat[i])
			continue
		}
		switch ch {
		case 'Y':
			b.WriteString("2006")
		case 'y':
			b.WriteString("06")
		case 'm':
			if flexible {
				b.WriteByte('1')
			} else {
				b.WriteString("01")
			}
		case 'n':
			b.WriteByte('1')
		case 'd':
			if flexible {
				b.WriteByte('2')
			} else {
				b.WriteString("02")
			}
		case 'j':
			b.WriteByte('2')
		case 'M':
			b.WriteString("Jan")
		case 'F':
			b.WriteString("January")
		default:
			b.WriteByte(ch)
		}
	}
	return b.String(), true
}
