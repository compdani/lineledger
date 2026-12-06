package quickbooks

import (
	"fmt"
	"strings"
)

// labelSegment is one account in a QuickBooks label. QuickBooks separates
// hierarchy segments with a colon and, when account numbers are on, prefixes
// each segment with its number and a middot ("6000 · Pass Through Expense").
type labelSegment struct {
	code string
	name string
}

// AccountLabel is the parsed leaf and path representation of a QuickBooks
// account label, matching QuickBooksAccountLabel in the Laravel application.
type AccountLabel struct {
	Code    string
	Name    string
	Path    string
	PathKey string
}

// ParseAccountLabel extracts the leaf code, leaf name, colon-separated display
// path (without account numbers), and case-folded path key from a QuickBooks
// account label.
func ParseAccountLabel(label string) AccountLabel {
	segments := splitLabel(label)
	leaf := segments[len(segments)-1]
	path := displayPath(segments)
	return AccountLabel{
		Code:    leaf.code,
		Name:    leaf.name,
		Path:    path,
		PathKey: pathKey(path),
	}
}

// FormatCentsLabel renders integer cents as a comma-grouped decimal string
// (e.g. 123456 -> "1,234.56", -50 -> "-0.50"), matching CsvParser::centsLabel().
func FormatCentsLabel(cents int64) string {
	negative := cents < 0
	var abs uint64
	if negative {
		abs = uint64(-(cents + 1)) + 1
	} else {
		abs = uint64(cents)
	}
	whole := abs / 100
	frac := abs % 100

	wholeStr := fmt.Sprintf("%d", whole)
	if len(wholeStr) > 3 {
		var b strings.Builder
		rem := len(wholeStr) % 3
		if rem > 0 {
			b.WriteString(wholeStr[:rem])
		}
		for i := rem; i < len(wholeStr); i += 3 {
			if b.Len() > 0 {
				b.WriteByte(',')
			}
			b.WriteString(wholeStr[i : i+3])
		}
		wholeStr = b.String()
	}

	if negative {
		return fmt.Sprintf("-%s.%02d", wholeStr, frac)
	}
	return fmt.Sprintf("%s.%02d", wholeStr, frac)
}

// splitLabel parses a QuickBooks account label root first. It mirrors
// QuickBooksAccountLabel::segments(): only a middot with text on both sides
// splits a number from a name.
func splitLabel(label string) []labelSegment {
	parts := strings.Split(trimCell(label), ":")
	segments := make([]labelSegment, len(parts))

	for i, part := range parts {
		part = trimCell(part)
		segments[i] = labelSegment{name: part}

		if before, after, ok := strings.Cut(part, "·"); ok {
			code := trimCell(before)
			name := trimCell(after)

			if code != "" && name != "" {
				segments[i] = labelSegment{code: code, name: name}
			}
		}
	}

	return segments
}

// displayPath joins the segment names without account numbers.
func displayPath(segments []labelSegment) string {
	names := make([]string, len(segments))
	for i, segment := range segments {
		names[i] = segment.name
	}
	return strings.Join(names, ":")
}

// parentDisplayPath returns the path above the leaf, or "" for a top-level
// account.
func parentDisplayPath(segments []labelSegment) string {
	if len(segments) < 2 {
		return ""
	}
	return displayPath(segments[:len(segments)-1])
}

// parentNumber returns the immediate parent segment's own number, or "" when
// the account is top-level or its parent has no number.
func parentNumber(segments []labelSegment) string {
	if len(segments) < 2 {
		return ""
	}
	return segments[len(segments)-2].code
}

// pathKey is the case-insensitive key two labels for the same path share.
func pathKey(path string) string {
	return strings.ToLower(path)
}
