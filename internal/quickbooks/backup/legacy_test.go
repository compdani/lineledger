package backup_test

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"testing"
	"testing/iotest"

	"github.com/compdani/lineledger/internal/quickbooks/backup"
)

func TestExtractLegacy(t *testing.T) {
	want := legacyQBW(17)
	copy(want[8613:], bytes.Repeat([]byte{0xff}, 8500))
	copy(want[17113:], bytes.Repeat([]byte{0x5a}, len(want)-17113))

	for _, tc := range []struct {
		name  string
		sizes [5]uint16
		wrap  func(io.Reader) io.Reader
	}{
		{"observed metadata sizes", [5]uint16{6, 10, 1, 42, 4}, iotest.OneByteReader},
		{"variable metadata sizes", [5]uint16{6, 20000, 3, 1, 8}, iotest.DataErrReader},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := metadata(tc.sizes)
			// Split the QBW marker across literals and expand runs larger than a chunk.
			appendCommand(src, 0xf077, 98, want[:98])
			appendCommand(src, 0xf077, 15, want[98:113])
			appendCommand(src, 0xf0f0, 8500, nil)
			appendCommand(src, 0xf0ff, 8500, nil)
			appendCommand(src, 0xf077, uint16(len(want)-17113), want[17113:])
			compressed := src.Len()
			var dst bytes.Buffer
			limits := backup.Limits{MaxCompressedBytes: int64(compressed), MaxExpandedBytes: int64(len(want))}
			got, err := backup.ExtractLegacy(t.Context(), tc.wrap(src), &dst, limits)
			if err != nil {
				t.Fatal(err)
			}
			if got.CompressedBytes != int64(compressed) || got.ExpandedBytes != int64(len(want)) {
				t.Fatalf("result = %+v, want %d compressed and %d expanded bytes", got, compressed, len(want))
			}
			if !bytes.Equal(dst.Bytes(), want) {
				t.Fatal("expanded output differs from fixture")
			}
		})
	}
}

func TestExtractLegacyRejectsInvalidInput(t *testing.T) {
	good := legacyBackup(legacyQBW(1))
	corruptMetadata := bytes.Clone(good)
	corruptMetadata[14] = 0
	unknownMetadata := bytes.Clone(good)
	unknownMetadata[20] = 5
	unknownQBW := legacyQBW(1)
	clear(unknownQBW[0x60:0x64])
	wrongLength := legacyQBW(1)
	binary.LittleEndian.PutUint32(wrongLength[0x34:], 1)
	limits := backup.Limits{MaxCompressedBytes: 4096, MaxExpandedBytes: 4096}

	for _, tc := range []struct {
		name string
		src  []byte
		want error
	}{
		{"empty", nil, backup.ErrUnrecognizedBackup},
		{"unrecognized", []byte("other file"), backup.ErrUnrecognizedBackup},
		{"unsupported compound file", []byte("\xd0\xcf\x11\xe0\xa1\xb1\x1a\xe1"), backup.ErrUnsupportedBackup},
		{"truncated signature", good[:4], backup.ErrCorrupt},
		{"truncated metadata header", good[:7], backup.ErrCorrupt},
		{"truncated metadata payload", good[:10], backup.ErrCorrupt},
		{"corrupt metadata magic", corruptMetadata, backup.ErrCorrupt},
		{"unknown metadata field", unknownMetadata, backup.ErrUnsupportedBackup},
		{"missing QBW", good[:103], backup.ErrCorrupt},
		{"truncated command header", good[:106], backup.ErrCorrupt},
		{"truncated literal", good[:len(good)-1], backup.ErrCorrupt},
		{"trailing partial command", bytes.Join([][]byte{good, {0x77}}, nil), backup.ErrCorrupt},
		{"zero-length command", bytes.Join([][]byte{good, {0x77, 0xf0, 0, 0}}, nil), backup.ErrCorrupt},
		{"unknown command", bytes.Join([][]byte{good, {0x99, 0xf0, 1, 0}}, nil), backup.ErrUnsupportedBackup},
		{"unsupported embedded format", legacyBackup(unknownQBW), backup.ErrUnsupportedQBW},
		{"declared size mismatch", legacyBackup(wrongLength), backup.ErrCorrupt},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := backup.ExtractLegacy(t.Context(), bytes.NewReader(tc.src), io.Discard, limits)
			if !errors.Is(err, tc.want) || got != (backup.Result{}) {
				t.Fatalf("result = %+v, error = %v, want zero result and %v", got, err, tc.want)
			}
		})
	}
}

func TestExtractLegacyLimits(t *testing.T) {
	src := metadata([5]uint16{6, 10, 1, 42, 4})
	appendCommand(src, 0xf077, uint16(backup.QBWPrefixSize), legacyQBW(1)[:backup.QBWPrefixSize])
	appendCommand(src, 0xf0f0, uint16(1024-backup.QBWPrefixSize), nil)
	valid := bytes.Clone(src.Bytes())
	for _, tc := range []struct {
		name       string
		src        []byte
		compressed int64
		expanded   int64
		written    int
		want       error
	}{
		{"invalid compressed limit", valid, 0, 1024, 0, backup.ErrInvalidLimits},
		{"invalid expanded limit", valid, int64(len(valid)), -1, 0, backup.ErrInvalidLimits},
		{"compressed limit inside literal", valid, 150, 1024, 0, backup.ErrCompressedLimit},
		{"compressed limit at command boundary", append(bytes.Clone(valid), 0x77, 0xf0), int64(len(valid)), 1024, 1024, backup.ErrCompressedLimit},
		{"expanded limit inside run", valid, int64(len(valid)), 1023, backup.QBWPrefixSize, backup.ErrExpandedLimit},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var dst bytes.Buffer
			src := bytes.NewReader(tc.src)
			limits := backup.Limits{MaxCompressedBytes: tc.compressed, MaxExpandedBytes: tc.expanded}
			got, err := backup.ExtractLegacy(t.Context(), src, &dst, limits)
			if !errors.Is(err, tc.want) || got != (backup.Result{}) || dst.Len() != tc.written {
				t.Fatalf("result = %+v, error = %v, wrote %d bytes, want zero result, %v, %d bytes", got, err, dst.Len(), tc.want, tc.written)
			}
			if errors.Is(err, backup.ErrCompressedLimit) && int64(len(tc.src)-src.Len()) != tc.compressed+1 {
				t.Fatalf("compressed limit %d consumed %d bytes", tc.compressed, len(tc.src)-src.Len())
			}
		})
	}
}

func TestExtractLegacyCancellationAndIOErrors(t *testing.T) {
	input := legacyBackup(legacyQBW(13))
	limits := backup.Limits{MaxCompressedBytes: int64(len(input)), MaxExpandedBytes: 13 * 1024}
	t.Run("already canceled", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		src := bytes.NewReader(input)
		got, err := backup.ExtractLegacy(ctx, src, io.Discard, limits)
		if !errors.Is(err, context.Canceled) || got != (backup.Result{}) || src.Len() != len(input) {
			t.Fatalf("result = %+v, err = %v, read %d bytes", got, err, len(input)-src.Len())
		}
	})
	t.Run("canceled during read", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		src := readerFunc(func([]byte) (int, error) {
			cancel()
			return 0, io.EOF
		})
		if _, err := backup.ExtractLegacy(ctx, src, io.Discard, limits); !errors.Is(err, context.Canceled) {
			t.Fatalf("error = %v, want context.Canceled", err)
		}
	})
	t.Run("canceled after partial output", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		var dst bytes.Buffer
		writer := writerFunc(func(p []byte) (int, error) {
			cancel()
			return dst.Write(p)
		})
		got, err := backup.ExtractLegacy(ctx, bytes.NewReader(input), writer, limits)
		if !errors.Is(err, context.Canceled) || got != (backup.Result{}) || dst.Len() == 0 || int64(dst.Len()) >= limits.MaxExpandedBytes {
			t.Fatalf("result = %+v, err = %v, wrote %d bytes", got, err, dst.Len())
		}
	})
	t.Run("read error at end of stream", func(t *testing.T) {
		read := false
		src := readerFunc(func(p []byte) (int, error) {
			if read {
				return 0, io.EOF
			}
			read = true
			return copy(p, input), io.ErrClosedPipe
		})
		if _, err := backup.ExtractLegacy(t.Context(), src, io.Discard, limits); !errors.Is(err, io.ErrClosedPipe) {
			t.Fatalf("error = %v, want io.ErrClosedPipe", err)
		}
	})
	t.Run("short write", func(t *testing.T) {
		dst := writerFunc(func(p []byte) (int, error) { return len(p) - 1, nil })
		if _, err := backup.ExtractLegacy(t.Context(), bytes.NewReader(input), dst, limits); !errors.Is(err, io.ErrShortWrite) {
			t.Fatalf("error = %v, want io.ErrShortWrite", err)
		}
	})
}

func TestValidateQBW(t *testing.T) {
	prefix := legacyQBW(1)[:backup.QBWPrefixSize]
	if err := backup.ValidateQBW(prefix, 1024); err != nil {
		t.Fatal(err)
	}
	if err := backup.ValidateQBW(prefix[:len(prefix)-1], 1024); !errors.Is(err, backup.ErrCorrupt) {
		t.Fatalf("error = %v, want ErrCorrupt for short prefix", err)
	}
	binary.LittleEndian.PutUint32(prefix[0x34:], 1<<32-1)
	if err := backup.ValidateQBW(prefix, 1<<42); err != nil {
		t.Fatalf("maximum declared length: %v", err)
	}
}

func legacyQBW(blocks uint32) []byte {
	qbw := make([]byte, blocks*1024)
	binary.LittleEndian.PutUint32(qbw[0x34:], blocks-1)
	copy(qbw[0x60:], "MAUI")
	return qbw
}

func metadata(sizes [5]uint16) *bytes.Buffer {
	var qbb bytes.Buffer
	kinds := [...]uint16{0, 1, 5, 2, 4}
	fields := [...]uint16{1, 1, 1, 2, 1}
	for i, size := range sizes {
		qbb.Write(binary.LittleEndian.AppendUint16(nil, 0x8645))
		qbb.Write(binary.LittleEndian.AppendUint16(nil, kinds[i]))
		qbb.Write(binary.LittleEndian.AppendUint16(nil, size))
		qbb.Write(binary.LittleEndian.AppendUint16(nil, fields[i]))
		qbb.Write(bytes.Repeat([]byte{0xa5}, int(size)))
	}
	return &qbb
}

func legacyBackup(qbw []byte) []byte {
	qbb := metadata([5]uint16{6, 10, 1, 42, 4})
	appendCommand(qbb, 0xf077, uint16(len(qbw)), qbw)
	return qbb.Bytes()
}

func appendCommand(qbb *bytes.Buffer, tag, count uint16, literal []byte) {
	qbb.Write(binary.LittleEndian.AppendUint16(nil, tag))
	qbb.Write(binary.LittleEndian.AppendUint16(nil, count))
	qbb.Write(literal)
}

type readerFunc func([]byte) (int, error)

func (f readerFunc) Read(p []byte) (int, error) { return f(p) }

type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) { return f(p) }
