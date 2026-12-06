package bankstatement

import (
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"strings"
)

// NormalizeDescription canonicalizes a transaction description identically to
// App\Services\Classification\Support\DescriptionNormalizer::normalize():
// ASCII-trimmed, ASCII-lowercased, with every run of ASCII whitespace collapsed
// to a single space. Keeping this byte-stable ensures identical SHA-1
// fingerprints with the Laravel application.
func NormalizeDescription(description string) string {
	trimmed := trimASCII(description)
	if trimmed == "" {
		return ""
	}

	var b strings.Builder
	b.Grow(len(trimmed))
	inSpace := false

	for i := 0; i < len(trimmed); i++ {
		c := trimmed[i]
		if isASCIIWhitespace(c) {
			if !inSpace {
				b.WriteByte(' ')
				inSpace = true
			}
			continue
		}
		inSpace = false
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		b.WriteByte(c)
	}

	return b.String()
}

// Fingerprint computes the stable lowercase hex SHA-1 fingerprint of a
// statement line, matching App\Services\Banking\Import\Support\StatementFingerprint::for().
// When externalID (OFX FITID) is non-empty it dominates the hash so re-imports
// dedupe even if the bank rewrites the description.
func Fingerprint(accountID int64, isoDate string, amountCents int64, description string, externalID string) string {
	var payload string
	if externalID != "" {
		payload = fmt.Sprintf("%d|fitid|%s", accountID, externalID)
	} else {
		payload = fmt.Sprintf("%d|%s|%d|%s", accountID, isoDate, amountCents, NormalizeDescription(description))
	}
	sum := sha1.Sum([]byte(payload))
	return hex.EncodeToString(sum[:])
}

// FingerprintTransaction computes the stable SHA-1 fingerprint for a
// ParsedTransaction scoped to accountID.
func FingerprintTransaction(accountID int64, txn ParsedTransaction) string {
	return Fingerprint(accountID, txn.Date, txn.AmountCents, txn.Description, txn.ExternalID)
}

// HeaderSignature computes the stable lowercase hex SHA-1 signature of a
// tabular statement's column headers, matching RawTabularReader::headerSignature().
func HeaderSignature(headers []string) string {
	normalized := make([]string, len(headers))
	for i, h := range headers {
		normalized[i] = asciiLower(trimASCII(h))
	}
	sum := sha1.Sum([]byte(strings.Join(normalized, "|")))
	return hex.EncodeToString(sum[:])
}

func trimASCII(s string) string {
	return strings.Trim(s, " \t\n\r\x00\v")
}

func isASCIIWhitespace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\n' || b == '\r' || b == '\f' || b == '\v'
}

func asciiLower(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		b.WriteByte(c)
	}
	return b.String()
}
