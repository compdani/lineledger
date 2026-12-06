package quickbooks

import (
	"strings"
	"unicode/utf8"

	"golang.org/x/text/encoding/charmap"
)

// normalizeCell converts a QuickBooks Desktop CSV cell to UTF-8, removes a
// leading UTF-8 BOM, and trims it the way PHP's trim() does. QuickBooks exports
// are commonly Windows-1252, so cells that are not valid UTF-8 are decoded as
// Windows-1252.
func normalizeCell(value string) string {
	if !utf8.ValidString(value) {
		decoded, err := charmap.Windows1252.NewDecoder().String(value)
		if err == nil {
			value = decoded
		} else {
			value = strings.ToValidUTF8(value, "\uFFFD")
		}
	}

	// Match ltrim($value, "\u{FEFF}") without cutting bytes out of a valid
	// multi-byte character.
	value = strings.TrimLeft(value, "\uFEFF")

	return trimCell(value)
}

// trimCell mirrors PHP's default trim() character list. In particular it does
// not strip non-ASCII spaces, which is consistent with the Laravel importer.
func trimCell(value string) string {
	return strings.Trim(value, " \t\n\r\x00\v")
}

// headerMap lower-cases and trims each header cell. Like the Laravel importer,
// the first occurrence of a header wins.
func headerMap(cells []string) map[string]int {
	columns := make(map[string]int, len(cells))

	for i, cell := range cells {
		header := strings.ToLower(normalizeCell(cell))
		if header == "" {
			continue
		}
		if _, exists := columns[header]; !exists {
			columns[header] = i
		}
	}

	return columns
}

// cell returns the normalized value at a known column, or "" when the column
// is absent or the cell is empty.
func cell(cells []string, columns map[string]int, key string) string {
	index, ok := columns[key]
	if !ok || index >= len(cells) {
		return ""
	}
	return normalizeCell(cells[index])
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}
