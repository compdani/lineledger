// Package backup extracts the observed legacy binary QuickBooks backup profile
// and checks the recovered QBW header and length.
package backup

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
)

const (
	legacySignature   = "\x45\x86\x00\x00\x06\x00"
	compoundSignature = "\xd0\xcf\x11\xe0\xa1\xb1\x1a\xe1"
	headerMagic       = 0x8645
	literalTag        = 0xf077
	zeroRunTag        = 0xf0f0
	ffRunTag          = 0xf0ff
)

var (
	ErrUnrecognizedBackup = errors.New("unrecognized QuickBooks backup signature")
	ErrUnsupportedBackup  = errors.New("unsupported QuickBooks backup format")
	ErrUnsupportedQBW     = errors.New("unsupported embedded QBW format")
	ErrCorrupt            = errors.New("malformed or truncated QuickBooks backup or QBW")
	ErrInvalidLimits      = errors.New("backup byte limits must be positive")
	ErrCompressedLimit    = errors.New("compressed backup exceeds byte limit")
	ErrExpandedLimit      = errors.New("expanded backup exceeds byte limit")
)

// Limits caps compressed source bytes and expanded destination bytes. Both
// limits are inclusive and must be positive.
type Limits struct {
	MaxCompressedBytes int64
	MaxExpandedBytes   int64
}

// Result describes a complete extraction with a validated legacy QBW header.
type Result struct {
	CompressedBytes int64
	ExpandedBytes   int64
}

// ExtractLegacy expands the observed legacy QBB profile from src into dst.
// Success requires exact source EOF and a matching legacy QBW prefix and size.
// The run-byte values follow the provisional interpretation of the sample.
// Source reads are capped at MaxCompressedBytes plus at most one byte to
// distinguish EOF from an oversized source. Cancellation is checked between
// operations. The caller must arrange cancellation of any blocking I/O.
//
// The caller owns both streams. Use a fresh, private staging destination and
// discard its contents on any error, including cancellation. ExtractLegacy
// does not close, reset, or remove either stream. It returns a zero Result on
// error. Context errors and I/O failures such as short writes remain available
// through errors.Is.
func ExtractLegacy(ctx context.Context, src io.Reader, dst io.Writer, limits Limits) (Result, error) {
	if limits.MaxCompressedBytes <= 0 || limits.MaxExpandedBytes <= 0 {
		return Result{}, ErrInvalidLimits
	}
	bounded := &compressedReader{ctx: ctx, src: src, remaining: limits.MaxCompressedBytes}
	source := bufio.NewReaderSize(bounded, 32*1024)
	if err := checkSignature(source); err != nil {
		return Result{}, err
	}

	var scratch [8 * 1024]byte
	if err := readMetadata(source, scratch[:]); err != nil {
		return Result{}, err
	}
	expanded, err := expandQBW(ctx, source, dst, limits.MaxExpandedBytes, scratch[:])
	if err != nil {
		return Result{}, err
	}
	return Result{
		CompressedBytes: limits.MaxCompressedBytes - bounded.remaining,
		ExpandedBytes:   expanded,
	}, nil
}

func checkSignature(src *bufio.Reader) error {
	leading, err := src.Peek(len(legacySignature))
	if err != nil {
		if err == io.EOF {
			if len(leading) > 0 && (string(leading) == legacySignature[:len(leading)] ||
				string(leading) == compoundSignature[:len(leading)]) {
				return fmt.Errorf("backup signature: %w", ErrCorrupt)
			}
			return ErrUnrecognizedBackup
		}
		return fmt.Errorf("read backup signature: %w", err)
	}
	switch string(leading) {
	case legacySignature:
		return nil
	case compoundSignature[:len(legacySignature)]:
		leading, err = src.Peek(len(compoundSignature))
		if err != nil {
			if err == io.EOF && string(leading) != compoundSignature[:len(leading)] {
				return ErrUnrecognizedBackup
			}
			return fmt.Errorf("compound-file signature: %w", recordError(err))
		}
		if string(leading) == compoundSignature {
			return fmt.Errorf("compound-file container: %w", ErrUnsupportedBackup)
		}
	}
	return ErrUnrecognizedBackup
}

func readMetadata(src *bufio.Reader, scratch []byte) error {
	// The supported metadata sequence comes from a single observed profile.
	// Advance by each record's declared size and treat its contents as opaque.
	profile := [...]struct{ kind, field uint16 }{{0, 1}, {1, 1}, {5, 1}, {2, 2}, {4, 1}}
	var header [8]byte
	for i, expected := range profile {
		if _, err := io.ReadFull(src, header[:]); err != nil {
			return fmt.Errorf("metadata record %d header: %w", i+1, recordError(err))
		}
		if binary.LittleEndian.Uint16(header[:2]) != headerMagic {
			return fmt.Errorf("metadata record %d magic: %w", i+1, ErrCorrupt)
		}
		kind := binary.LittleEndian.Uint16(header[2:4])
		size := int(binary.LittleEndian.Uint16(header[4:6]))
		field := binary.LittleEndian.Uint16(header[6:8])
		if kind != expected.kind || field != expected.field {
			return fmt.Errorf("metadata record %d kind %d, field %d: %w", i+1, kind, field, ErrUnsupportedBackup)
		}
		for size > 0 {
			chunk := min(size, len(scratch))
			if _, err := io.ReadFull(src, scratch[:chunk]); err != nil {
				return fmt.Errorf("metadata record %d payload: %w", i+1, recordError(err))
			}
			size -= chunk
		}
	}
	return nil
}

func expandQBW(ctx context.Context, src *bufio.Reader, dst io.Writer, limit int64, scratch []byte) (int64, error) {
	var prefix [QBWPrefixSize]byte
	var prefixBytes int
	var expanded int64
	var header [4]byte
	for {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		_, err := io.ReadFull(src, header[:])
		if err == io.EOF {
			break
		}
		if err != nil {
			return 0, fmt.Errorf("command header at expanded offset %d: %w", expanded, recordError(err))
		}
		tag := binary.LittleEndian.Uint16(header[:2])
		count := int(binary.LittleEndian.Uint16(header[2:]))
		if count == 0 {
			return 0, fmt.Errorf("zero-length command at expanded offset %d: %w", expanded, ErrCorrupt)
		}
		switch tag {
		case literalTag:
		case zeroRunTag:
			clear(scratch[:min(count, len(scratch))])
		case ffRunTag:
			for i := range scratch[:min(count, len(scratch))] {
				scratch[i] = 0xff
			}
		default:
			return 0, fmt.Errorf("command tag 0x%04x at expanded offset %d: %w", tag, expanded, ErrUnsupportedBackup)
		}
		if int64(count) > limit-expanded {
			return 0, fmt.Errorf("command at expanded offset %d: %w", expanded, ErrExpandedLimit)
		}
		for count > 0 {
			chunk := scratch[:min(count, len(scratch))]
			if tag == literalTag {
				if _, err := io.ReadFull(src, chunk); err != nil {
					return 0, fmt.Errorf("literal at expanded offset %d: %w", expanded, recordError(err))
				}
			}
			if err := ctx.Err(); err != nil {
				return 0, err
			}
			prefixBytes += copy(prefix[prefixBytes:], chunk)
			n, err := dst.Write(chunk)
			if err == nil && n != len(chunk) {
				err = io.ErrShortWrite
			}
			if err != nil {
				return 0, fmt.Errorf("write QBW at expanded offset %d: %w", expanded, err)
			}
			expanded += int64(n)
			count -= n
		}
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if err := ValidateQBW(prefix[:prefixBytes], expanded); err != nil {
		return 0, err
	}
	return expanded, nil
}

func recordError(err error) error {
	if err == io.EOF || err == io.ErrUnexpectedEOF {
		return ErrCorrupt
	}
	return err
}

type compressedReader struct {
	ctx       context.Context
	src       io.Reader
	remaining int64
}

func (r *compressedReader) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	// At the limit, request one byte to verify EOF without admitting that byte
	// into the parser. Recheck cancellation if a reader temporarily stalls.
	probe := r.remaining == 0
	p = p[:min(int64(len(p)), max(1, r.remaining))]
	for range 100 {
		if err := r.ctx.Err(); err != nil {
			return 0, err
		}
		n, err := r.src.Read(p)
		if canceled := r.ctx.Err(); canceled != nil {
			return 0, canceled
		}
		if probe && n > 0 {
			return 0, ErrCompressedLimit
		}
		r.remaining -= int64(n)
		if n > 0 || err != nil {
			return n, err
		}
	}
	return 0, io.ErrNoProgress
}

// Format describes the outer backup signature independently of payload support.
type Format string

const (
	FormatUnknown  Format = "unknown"
	FormatLegacy   Format = "legacy_binary_qbb"
	FormatCompound Format = "compound_file"
)

// DetectFormat identifies a complete signature from the first eight bytes.
func DetectFormat(prefix []byte) Format {
	if len(prefix) >= len(legacySignature) && string(prefix[:len(legacySignature)]) == legacySignature {
		return FormatLegacy
	}
	if len(prefix) >= len(compoundSignature) && string(prefix[:len(compoundSignature)]) == compoundSignature {
		return FormatCompound
	}
	return FormatUnknown
}
