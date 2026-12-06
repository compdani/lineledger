package backup

import (
	"encoding/binary"
	"fmt"
)

const (
	qbwLengthOffset = 0x34
	qbwMagicOffset  = 0x60
	qbwMagic        = "MAUI"
	qbwBlockBytes   = 1024

	// QBWPrefixSize is the number of initial bytes needed by ValidateQBW.
	QBWPrefixSize = qbwMagicOffset + len(qbwMagic)
)

// ValidateQBW checks the legacy MAUI marker and declared length. Pass the
// first QBWPrefixSize bytes from offset zero and the actual length of the same
// payload, determined by counting to EOF or measuring a complete staged file.
// A short prefix or length mismatch returns ErrCorrupt. A complete prefix
// without the MAUI marker returns ErrUnsupportedQBW. The check covers framing
// only and does not read or validate database records.
func ValidateQBW(prefix []byte, actualBytes int64) error {
	if len(prefix) < QBWPrefixSize || actualBytes < int64(QBWPrefixSize) {
		return fmt.Errorf("QBW prefix is incomplete: %w", ErrCorrupt)
	}
	if string(prefix[qbwMagicOffset:QBWPrefixSize]) != qbwMagic {
		return fmt.Errorf("QBW header lacks MAUI marker: %w", ErrUnsupportedQBW)
	}
	blocks := int64(binary.LittleEndian.Uint32(prefix[qbwLengthOffset:])) + 1
	declaredBytes := blocks * qbwBlockBytes
	if declaredBytes != actualBytes {
		return fmt.Errorf("QBW declares %d bytes, received %d: %w", declaredBytes, actualBytes, ErrCorrupt)
	}
	return nil
}
