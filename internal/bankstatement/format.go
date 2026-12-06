package bankstatement

import (
	"path/filepath"
	"slices"
	"strings"
)

// Format identifies the shape of an uploaded bank statement file. It mirrors
// App\Enums\BankStatementFormat.
type Format string

const (
	FormatCSV  Format = "csv"
	FormatXLSX Format = "xlsx"
	FormatOFX  Format = "ofx"
	FormatQFX  Format = "qfx"
	FormatQBO  Format = "qbo"
	FormatPDF  Format = "pdf"
)

var allowedUploadExtensions = []string{"csv", "xlsx", "xls", "ofx", "qfx", "qbo", "pdf"}

// Valid reports whether f is a known BankStatementFormat value.
func (f Format) Valid() bool {
	switch f {
	case FormatCSV, FormatXLSX, FormatOFX, FormatQFX, FormatQBO, FormatPDF:
		return true
	default:
		return false
	}
}

// Label returns the human-readable label matching BankStatementFormat::label().
func (f Format) Label() string {
	switch f {
	case FormatCSV:
		return "CSV"
	case FormatXLSX:
		return "Excel"
	case FormatOFX:
		return "OFX"
	case FormatQFX:
		return "QFX (Quicken)"
	case FormatQBO:
		return "QBO (QuickBooks)"
	case FormatPDF:
		return "PDF"
	default:
		return string(f)
	}
}

// NeedsColumnMapping reports whether the format is tabular and requires a
// bank-specific column mapping (CSV and Excel).
func (f Format) NeedsColumnMapping() bool {
	return f == FormatCSV || f == FormatXLSX
}

// IsOFXFamily reports whether f belongs to the OFX family (OFX, QFX, QBO).
func (f Format) IsOFXFamily() bool {
	return f == FormatOFX || f == FormatQFX || f == FormatQBO
}

// HasStableTransactionIDs reports whether the format carries bank-assigned
// per-transaction identifiers (OFX FITID) for stable cross-import dedupe.
func (f Format) HasStableTransactionIDs() bool {
	return f.IsOFXFamily()
}

// IsSelfDescribing reports whether the format carries statement period and
// closing balance metadata without a column mapping (PDF and OFX family).
// Matches StatementMetadataExtractor::SELF_DESCRIBING.
func (f Format) IsSelfDescribing() bool {
	return f == FormatPDF || f.IsOFXFamily()
}

// ContentSniffAliases returns the extra MIME-extension aliases a real upload of
// this format may sniff as (plain-text SGML/XML/CSV sniff as txt/xml while
// binary formats sniff directly). Matches BankStatementFormat::contentSniffAliases().
func (f Format) ContentSniffAliases() []string {
	switch f {
	case FormatOFX, FormatQFX, FormatQBO:
		return []string{"txt", "xml"}
	case FormatCSV:
		return []string{"txt"}
	case FormatXLSX, FormatPDF:
		return nil
	default:
		return nil
	}
}

// FormatFromExtension resolves a Format from a file extension (with or without
// a leading dot, case-insensitive). Matches BankStatementFormat::fromExtension().
func FormatFromExtension(ext string) (Format, bool) {
	cleaned := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(ext)), ".")
	switch cleaned {
	case "csv", "txt":
		return FormatCSV, true
	case "xlsx", "xls":
		return FormatXLSX, true
	case "ofx":
		return FormatOFX, true
	case "qfx":
		return FormatQFX, true
	case "qbo":
		return FormatQBO, true
	case "pdf":
		return FormatPDF, true
	default:
		return "", false
	}
}

// FormatFromFilename extracts the extension from filename and resolves its Format.
func FormatFromFilename(filename string) (Format, bool) {
	ext := filepath.Ext(strings.TrimSpace(filename))
	if ext == "" {
		return "", false
	}
	return FormatFromExtension(ext)
}

// AllowedUploadExtensions returns a copy of the configured upload extension
// allowlist from config/banking.php (note: .txt is intentionally excluded from
// upload extensions even though FormatFromExtension maps txt to CSV).
func AllowedUploadExtensions() []string {
	return slices.Clone(allowedUploadExtensions)
}

// IsAllowedUploadExtension reports whether ext is permitted by the bank
// statement upload allowlist.
func IsAllowedUploadExtension(ext string) bool {
	cleaned := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(ext)), ".")
	return slices.Contains(allowedUploadExtensions, cleaned)
}
