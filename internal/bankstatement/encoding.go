package bankstatement

import (
	"bytes"
	"fmt"
	"io"
	"regexp"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/encoding/unicode"
)

var (
	ofxCharsetPattern  = regexp.MustCompile(`(?im)^CHARSET\s*:\s*([A-Z0-9._-]+)`)
	ofxEncodingPattern = regexp.MustCompile(`(?im)^ENCODING\s*:\s*([A-Z0-9._-]+)`)
)

// readBounded reads up to maxBytes from r. If r yields more than maxBytes it
// stops immediately and returns ErrFileTooLarge without buffering the rest.
func readBounded(r io.Reader, maxBytes int64) ([]byte, error) {
	if r == nil {
		return nil, ErrNilReader
	}
	if maxBytes <= 0 {
		maxBytes = DefaultMaxBytes
	}
	limited := io.LimitReader(r, maxBytes+1)
	data, err := io.ReadAll(limited)
	if err != nil {
		return nil, fmt.Errorf("bankstatement: read stream: %w", err)
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("%w: limit is %d bytes", ErrFileTooLarge, maxBytes)
	}
	return data, nil
}

// decodeTextPayload decodes raw statement bytes into normalized UTF-8 text with
// LF line endings and reports the detected encoding label. It handles UTF-8,
// UTF-8 BOM, UTF-16 LE/BE BOM, Windows-1252, and ISO-8859-1, and rejects
// unexpected binary NUL bytes after decoding.
func decodeTextPayload(raw []byte, ofxHints bool) (string, string, error) {
	if len(raw) == 0 {
		return "", "utf-8", nil
	}

	var (
		text     string
		encoding string
	)

	switch {
	case bytes.HasPrefix(raw, []byte{0xEF, 0xBB, 0xBF}):
		trimmed := raw[3:]
		if utf8.Valid(trimmed) {
			text = string(trimmed)
			encoding = "utf-8-bom"
		} else {
			var err error
			text, encoding, err = decodeSingleByte(trimmed, ofxHints)
			if err != nil {
				return "", "", err
			}
		}

	case bytes.HasPrefix(raw, []byte{0xFF, 0xFE}):
		dec := unicode.UTF16(unicode.LittleEndian, unicode.UseBOM).NewDecoder()
		decoded, err := dec.Bytes(raw)
		if err != nil {
			return "", "", fmt.Errorf("bankstatement: decode utf-16le: %w", err)
		}
		text = strings.TrimPrefix(string(decoded), "\uFEFF")
		encoding = "utf-16le"

	case bytes.HasPrefix(raw, []byte{0xFE, 0xFF}):
		dec := unicode.UTF16(unicode.BigEndian, unicode.UseBOM).NewDecoder()
		decoded, err := dec.Bytes(raw)
		if err != nil {
			return "", "", fmt.Errorf("bankstatement: decode utf-16be: %w", err)
		}
		text = strings.TrimPrefix(string(decoded), "\uFEFF")
		encoding = "utf-16be"

	case utf8.Valid(raw):
		text = string(raw)
		encoding = "utf-8"

	default:
		var err error
		text, encoding, err = decodeSingleByte(raw, ofxHints)
		if err != nil {
			return "", "", err
		}
	}

	if strings.IndexByte(text, 0) >= 0 {
		return "", "", ErrBinaryContent
	}

	text = normalizeLineEndings(text)
	return text, encoding, nil
}

func decodeSingleByte(raw []byte, ofxHints bool) (string, string, error) {
	// Reject binary payloads containing NUL bytes before single-byte decoding.
	if bytes.IndexByte(raw, 0) >= 0 {
		return "", "", ErrBinaryContent
	}

	useISO88591 := false
	if ofxHints {
		headerPrefix := raw
		if len(headerPrefix) > 1024 {
			headerPrefix = headerPrefix[:1024]
		}
		if m := ofxCharsetPattern.FindSubmatch(headerPrefix); len(m) == 2 {
			charset := strings.ToUpper(strings.TrimSpace(string(m[1])))
			if charset == "ISO-8859-1" || charset == "ISO8859-1" || charset == "LATIN1" {
				useISO88591 = true
			}
		} else if m := ofxEncodingPattern.FindSubmatch(headerPrefix); len(m) == 2 {
			enc := strings.ToUpper(strings.TrimSpace(string(m[1])))
			if enc == "ISO-8859-1" {
				useISO88591 = true
			}
		}
	}

	if useISO88591 {
		decoded, err := charmap.ISO8859_1.NewDecoder().Bytes(raw)
		if err != nil {
			return "", "", fmt.Errorf("bankstatement: decode iso-8859-1: %w", err)
		}
		return string(decoded), "iso-8859-1", nil
	}

	decoded, err := charmap.Windows1252.NewDecoder().Bytes(raw)
	if err != nil {
		return "", "", fmt.Errorf("bankstatement: decode windows-1252: %w", err)
	}
	return string(decoded), "windows-1252", nil
}

// normalizeLineEndings converts CRLF and legacy CR-only line breaks into LF.
func normalizeLineEndings(s string) string {
	if !strings.ContainsRune(s, '\r') {
		return s
	}
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	return s
}
