package bankstatement

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
	"math"
	"sort"
	"strconv"
	"strings"

	"github.com/richardlehane/mscfb"
)

// Legacy BIFF8 (.xls) reader.
//
// A pre-2007 Excel workbook is an OLE Compound File Binary container holding a
// "Workbook" stream of BIFF records. The OOXML reader in xlsx_reader.go handles
// the ZIP-based package; this reader handles the binary container with the same
// first-worksheet, header-normalization and ColumnMapping path as CSV/XLSX.
//
// The implementation deliberately covers the BIFF8 subset a bank export uses:
// worksheet cell records (LABELSST, LABEL, RSTRING, NUMBER, RK, MULRK, FORMULA
// with a cached result, BOOLERR), the shared string table with CONTINUE
// records, XF number formats for date cells, and the workbook date system.
// BIFF5 and older workbooks are refused with ErrLegacyXLS; encrypted workbooks
// (FILEPASS or an EncryptionInfo/EncryptedPackage container) with
// ErrEncryptedWorkbook.

const (
	biffRecordBOF        = 0x0809
	biffRecordEOF        = 0x000A
	biffRecordFILEPASS   = 0x002F
	biffRecordBOUNDSHEET = 0x0085
	biffRecordDATEMODE   = 0x0022
	biffRecordSST        = 0x00FC
	biffRecordCONTINUE   = 0x003C
	biffRecordFORMAT     = 0x041E
	biffRecordXF         = 0x00E0
	biffRecordLABELSST   = 0x00FD
	biffRecordLABEL      = 0x0204
	biffRecordRSTRING    = 0x00D6
	biffRecordNUMBER     = 0x0203
	biffRecordRK         = 0x027E
	biffRecordMULRK      = 0x00BD
	biffRecordFORMULA    = 0x0006
	biffRecordSTRING     = 0x0207
	biffRecordBOOLERR    = 0x0205
)

const biff8Version = 0x0600

type biffRecord struct {
	id   uint16
	data []byte
}

type biffCursor struct {
	data []byte
	off  int
}

func (c *biffCursor) remaining() int { return len(c.data) - c.off }

func (c *biffCursor) readRecord() (biffRecord, error) {
	if c.remaining() < 4 {
		return biffRecord{}, io.ErrUnexpectedEOF
	}
	id := binary.LittleEndian.Uint16(c.data[c.off:])
	size := int(binary.LittleEndian.Uint16(c.data[c.off+2:]))
	c.off += 4
	if size > c.remaining() {
		return biffRecord{}, io.ErrUnexpectedEOF
	}
	rec := biffRecord{id: id, data: c.data[c.off : c.off+size]}
	c.off += size
	return rec, nil
}

// readXLSTabular decodes the first worksheet of a BIFF8 (.xls) workbook into
// the same tabular rows CSV and XLSX use.
func readXLSTabular(raw []byte, limits Limits, maxDataRows int) (tabularData, error) {
	limits = limits.effective()
	stream, err := openXLSWorkbookStream(raw, limits)
	if err != nil {
		return tabularData{}, err
	}
	book, err := readBIFFGlobals(stream, limits)
	if err != nil {
		return tabularData{}, err
	}
	rows, err := readBIFFSheet(book, limits)
	if err != nil {
		return tabularData{}, err
	}
	return tabularFromRows(rows, maxDataRows, limits, "utf-8")
}

func openXLSWorkbookStream(raw []byte, limits Limits) ([]byte, error) {
	doc, err := mscfb.New(bytes.NewReader(raw))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrMalformedWorkbook, err)
	}

	var workbook *mscfb.File
	encrypted := false
	for {
		entry, nextErr := doc.Next()
		if nextErr == io.EOF {
			break
		}
		if nextErr != nil {
			return nil, fmt.Errorf("%w: %v", ErrMalformedWorkbook, nextErr)
		}
		switch strings.ToLower(strings.TrimSpace(entry.Name)) {
		case "workbook", "book":
			if workbook == nil && entry.Size > 0 {
				workbook = entry
			}
		case "encryptioninfo", "encryptedpackage":
			encrypted = true
		}
	}
	if encrypted {
		return nil, ErrEncryptedWorkbook
	}
	if workbook == nil {
		return nil, fmt.Errorf("%w: workbook stream is missing", ErrMalformedWorkbook)
	}
	if workbook.Size > limits.MaxBytes {
		return nil, fmt.Errorf("%w: workbook stream exceeds %d bytes", ErrFileTooLarge, limits.MaxBytes)
	}

	stream := make([]byte, workbook.Size)
	if _, err := io.ReadFull(workbook, stream); err != nil {
		return nil, fmt.Errorf("%w: read workbook stream: %v", ErrMalformedWorkbook, err)
	}
	return stream, nil
}

type biffWorkbook struct {
	sheet      []byte
	shared     []string
	date1904   bool
	dateStyles map[int]bool
}

// readBIFFGlobals parses the workbook globals substream: BOF through the first
// EOF. It collects the first worksheet offset, the date system, the shared
// string table, and the format/date flags indexed by XF record position.
func readBIFFGlobals(stream []byte, limits Limits) (biffWorkbook, error) {
	cur := biffCursor{data: stream}
	first, err := cur.readRecord()
	if err != nil {
		return biffWorkbook{}, fmt.Errorf("%w: workbook header", ErrMalformedWorkbook)
	}
	if first.id != biffRecordBOF || len(first.data) < 4 {
		return biffWorkbook{}, fmt.Errorf("%w: workbook does not start with a BIFF record", ErrMalformedWorkbook)
	}
	version := binary.LittleEndian.Uint16(first.data[0:2])
	if version < biff8Version {
		return biffWorkbook{}, ErrLegacyXLS
	}

	book := biffWorkbook{dateStyles: make(map[int]bool)}
	customFormats := make(map[int]string)
	var xfFormats []int
	var sheetOffset uint32
	var sheetFound bool
	var sstParts [][]byte

	for {
		rec, readErr := cur.readRecord()
		if readErr == io.EOF {
			return biffWorkbook{}, fmt.Errorf("%w: workbook globals end unexpectedly", ErrMalformedWorkbook)
		}
		if readErr != nil {
			return biffWorkbook{}, fmt.Errorf("%w: workbook globals: %v", ErrMalformedWorkbook, readErr)
		}
		switch rec.id {
		case biffRecordEOF:
			if !sheetFound {
				return biffWorkbook{}, fmt.Errorf("%w: workbook has no worksheets", ErrMalformedWorkbook)
			}
			if int64(sheetOffset) >= int64(len(stream)) {
				return biffWorkbook{}, fmt.Errorf("%w: worksheet offset is outside the workbook stream", ErrMalformedWorkbook)
			}
			book.sheet = stream[sheetOffset:]
			for idx, ifmt := range xfFormats {
				book.dateStyles[idx] = isBuiltinDateFormat(ifmt) || isDateFormatCode(customFormats[ifmt])
			}
			if len(sstParts) > 0 {
				shared, sstErr := parseBIFFSharedStrings(sstParts, limits)
				if sstErr != nil {
					return biffWorkbook{}, sstErr
				}
				book.shared = shared
			}
			return book, nil
		case biffRecordFILEPASS:
			return biffWorkbook{}, ErrEncryptedWorkbook
		case biffRecordDATEMODE:
			if len(rec.data) >= 2 {
				book.date1904 = binary.LittleEndian.Uint16(rec.data) == 1
			}
		case biffRecordBOUNDSHEET:
			if sheetFound || len(rec.data) < 6 {
				continue
			}
			// Only worksheet-type sheets (byte 5 == 0) are importable. Charts
			// and macro sheets are skipped without consuming the first slot.
			if rec.data[5] != 0 {
				continue
			}
			sheetOffset = binary.LittleEndian.Uint32(rec.data[0:4])
			sheetFound = true
		case biffRecordFORMAT:
			if len(rec.data) < 6 {
				continue
			}
			ifmt := int(binary.LittleEndian.Uint16(rec.data[0:2]))
			code, ok := parseSingleBIFFString(rec.data[2:])
			if ok {
				customFormats[ifmt] = code
			}
		case biffRecordXF:
			if len(rec.data) < 4 {
				continue
			}
			xfFormats = append(xfFormats, int(binary.LittleEndian.Uint16(rec.data[2:4])))
		case biffRecordSST:
			sstParts = [][]byte{rec.data}
			for {
				next, peekErr := cur.readRecord()
				if peekErr != nil {
					break
				}
				if next.id != biffRecordCONTINUE {
					cur.off -= 4 + len(next.data)
					break
				}
				sstParts = append(sstParts, next.data)
			}
		}
	}
}

// readBIFFSheet parses one worksheet substream into ordered rows of cell text.
func readBIFFSheet(book biffWorkbook, limits Limits) ([][]string, error) {
	cur := biffCursor{data: book.sheet}
	first, err := cur.readRecord()
	if err != nil || first.id != biffRecordBOF {
		return nil, fmt.Errorf("%w: worksheet header is missing", ErrMalformedWorkbook)
	}

	cells := make(map[int]map[int]string)
	maxCols := make(map[int]int)
	pendingFormula := -1
	pendingRow, pendingCol := 0, 0

	put := func(row, col int, value string) error {
		if row < 0 || col < 0 {
			return fmt.Errorf("%w: invalid cell position", ErrMalformedWorkbook)
		}
		if col+1 > limits.MaxColumns {
			return fmt.Errorf("%w: row %d has %d columns (limit %d)", ErrTooManyColumns, row+1, col+1, limits.MaxColumns)
		}
		if len(value) > limits.MaxCellBytes {
			return fmt.Errorf("%w: row %d column %d exceeds %d bytes", ErrFieldTooLarge, row+1, col+1, limits.MaxCellBytes)
		}
		if cells[row] == nil {
			cells[row] = make(map[int]string)
		}
		cells[row][col] = value
		if col+1 > maxCols[row] {
			maxCols[row] = col + 1
		}
		return nil
	}

	for {
		rec, readErr := cur.readRecord()
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return nil, fmt.Errorf("%w: worksheet: %v", ErrMalformedWorkbook, readErr)
		}
		if rec.id == biffRecordEOF {
			break
		}

		if pendingFormula >= 0 {
			row, col := pendingRow, pendingCol
			pendingFormula = -1
			if rec.id == biffRecordSTRING {
				value, _ := parseSingleBIFFString(rec.data)
				if err := put(row, col, value); err != nil {
					return nil, err
				}
				continue
			}
			// No STRING record followed: the cached special result was empty.
			if err := put(row, col, ""); err != nil {
				return nil, err
			}
		}

		switch rec.id {
		case biffRecordLABELSST:
			row, col, _, err := readBiffCellHeader(rec.data)
			if err != nil || len(rec.data) < 10 {
				return nil, fmt.Errorf("%w: invalid shared string cell", ErrMalformedWorkbook)
			}
			sst := int(binary.LittleEndian.Uint32(rec.data[6:10]))
			if sst < 0 || sst >= len(book.shared) {
				return nil, fmt.Errorf("%w: shared string index %d", ErrMalformedWorkbook, sst)
			}
			if err := put(row, col, book.shared[sst]); err != nil {
				return nil, err
			}
		case biffRecordLABEL, biffRecordRSTRING:
			row, col, _, err := readBiffCellHeader(rec.data)
			if err != nil {
				return nil, err
			}
			value, ok := parseSingleBIFFString(rec.data[6:])
			if !ok {
				return nil, fmt.Errorf("%w: invalid text cell", ErrMalformedWorkbook)
			}
			if err := put(row, col, value); err != nil {
				return nil, err
			}
		case biffRecordNUMBER:
			row, col, xf, err := readBiffCellHeader(rec.data)
			if err != nil || len(rec.data) < 14 {
				return nil, fmt.Errorf("%w: invalid number cell", ErrMalformedWorkbook)
			}
			value, numErr := biffNumericText(math.Float64frombits(binary.LittleEndian.Uint64(rec.data[6:14])), xf, book)
			if numErr != nil {
				return nil, numErr
			}
			if err := put(row, col, value); err != nil {
				return nil, err
			}
		case biffRecordRK:
			row, col, xf, err := readBiffCellHeader(rec.data)
			if err != nil || len(rec.data) < 10 {
				return nil, fmt.Errorf("%w: invalid RK cell", ErrMalformedWorkbook)
			}
			value, numErr := biffNumericText(decodeRK(binary.LittleEndian.Uint32(rec.data[6:10])), xf, book)
			if numErr != nil {
				return nil, numErr
			}
			if err := put(row, col, value); err != nil {
				return nil, err
			}
		case biffRecordMULRK:
			if len(rec.data) < 8 {
				return nil, fmt.Errorf("%w: invalid MULRK cell", ErrMalformedWorkbook)
			}
			row := int(binary.LittleEndian.Uint16(rec.data[0:2]))
			colFirst := int(binary.LittleEndian.Uint16(rec.data[2:4]))
			colLast := int(binary.LittleEndian.Uint16(rec.data[len(rec.data)-2:]))
			if colLast < colFirst || len(rec.data) != 4+6*(colLast-colFirst+1)+2 {
				return nil, fmt.Errorf("%w: invalid MULRK range", ErrMalformedWorkbook)
			}
			pos := 4
			for col := colFirst; col <= colLast; col++ {
				xf := int(binary.LittleEndian.Uint16(rec.data[pos : pos+2]))
				rk := binary.LittleEndian.Uint32(rec.data[pos+2 : pos+6])
				pos += 6
				value, numErr := biffNumericText(decodeRK(rk), xf, book)
				if numErr != nil {
					return nil, numErr
				}
				if err := put(row, col, value); err != nil {
					return nil, err
				}
			}
		case biffRecordBOOLERR:
			row, col, _, err := readBiffCellHeader(rec.data)
			if err != nil || len(rec.data) < 8 {
				return nil, fmt.Errorf("%w: invalid boolean cell", ErrMalformedWorkbook)
			}
			value := ""
			if rec.data[7] == 0 && rec.data[6] != 0 {
				value = "1"
			}
			if err := put(row, col, value); err != nil {
				return nil, err
			}
		case biffRecordFORMULA:
			if len(rec.data) < 14 {
				return nil, fmt.Errorf("%w: invalid formula cell", ErrMalformedWorkbook)
			}
			row := int(binary.LittleEndian.Uint16(rec.data[0:2]))
			col := int(binary.LittleEndian.Uint16(rec.data[2:4]))
			xf := int(binary.LittleEndian.Uint16(rec.data[4:6]))
			result := rec.data[6:14]
			if binary.LittleEndian.Uint16(result[6:8]) == 0xFFFF {
				switch result[0] {
				case 0: // string result follows in a STRING record
					pendingFormula = row
					pendingRow, pendingCol = row, col
					continue
				case 1: // boolean
					if result[2] != 0 {
						if err := put(row, col, "1"); err != nil {
							return nil, err
						}
					}
				case 2, 3: // error / empty
					if err := put(row, col, ""); err != nil {
						return nil, err
					}
				}
				continue
			}
			value, numErr := biffNumericText(math.Float64frombits(binary.LittleEndian.Uint64(result)), xf, book)
			if numErr != nil {
				return nil, numErr
			}
			if err := put(row, col, value); err != nil {
				return nil, err
			}
		}
	}

	if pendingFormula >= 0 {
		if err := put(pendingRow, pendingCol, ""); err != nil {
			return nil, err
		}
	}

	rowNums := make([]int, 0, len(cells))
	for row := range cells {
		rowNums = append(rowNums, row)
	}
	sort.Ints(rowNums)

	rows := make([][]string, 0, len(rowNums))
	for _, row := range rowNums {
		width := maxCols[row]
		vals := make([]string, width)
		for col, value := range cells[row] {
			if col < width {
				vals[col] = value
			}
		}
		rows = append(rows, vals)
	}
	return rows, nil
}

func readBiffCellHeader(data []byte) (row, col, xf int, err error) {
	if len(data) < 6 {
		return 0, 0, 0, fmt.Errorf("%w: invalid cell record", ErrMalformedWorkbook)
	}
	return int(binary.LittleEndian.Uint16(data[0:2])),
		int(binary.LittleEndian.Uint16(data[2:4])),
		int(binary.LittleEndian.Uint16(data[4:6])),
		nil
}

func biffNumericText(value float64, xf int, book biffWorkbook) (string, error) {
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return "", fmt.Errorf("%w: invalid numeric cell", ErrMalformedWorkbook)
	}
	if book.dateStyles[xf] {
		if iso, ok := excelSerialToISO(value, book.date1904); ok {
			return iso, nil
		}
	}
	raw := strconv.FormatFloat(value, 'g', -1, 64)
	return stringifyExcelNumber(raw)
}

// decodeRK decodes BIFF's RK compressed number: bit 1 marks a 30-bit signed
// integer, bit 0 marks a division by 100.
func decodeRK(rk uint32) float64 {
	var value float64
	if rk&0x02 != 0 {
		value = float64(int32(rk) >> 2)
	} else {
		value = math.Float64frombits(uint64(rk&0xFFFFFFFC) << 32)
	}
	if rk&0x01 != 0 {
		value /= 100
	}
	return value
}

// parseSingleBIFFString reads a BIFF8 XLUnicodeString from b (uint16 length,
// option flags, characters) and ignores rich-text/ext data.
func parseSingleBIFFString(b []byte) (string, bool) {
	if len(b) < 3 {
		return "", false
	}
	cch := int(binary.LittleEndian.Uint16(b[0:2]))
	flags := b[2]
	high := flags&0x01 != 0
	charsLen := cch
	if high {
		charsLen *= 2
	}
	if charsLen < 0 || charsLen > len(b)-3 {
		return "", false
	}
	return decodeBIFFChars(b[3:3+charsLen], high), true
}

func decodeBIFFChars(b []byte, high bool) string {
	if !high {
		runes := make([]rune, len(b))
		for i, c := range b {
			runes[i] = rune(c)
		}
		return string(runes)
	}
	units := make([]uint16, 0, len(b)/2)
	for i := 0; i+1 < len(b); i += 2 {
		units = append(units, binary.LittleEndian.Uint16(b[i:i+2]))
	}
	return string(utf16DecodeUnits(units))
}

// utf16DecodeUnits decodes UTF-16 code units, replacing an unpaired surrogate
// with the replacement character rather than failing the whole workbook.
func utf16DecodeUnits(units []uint16) []rune {
	runes := make([]rune, 0, len(units))
	for i := 0; i < len(units); i++ {
		u := units[i]
		if u >= 0xD800 && u <= 0xDBFF && i+1 < len(units) {
			next := units[i+1]
			if next >= 0xDC00 && next <= 0xDFFF {
				runes = append(runes, 0x10000+rune(u-0xD800)<<10+rune(next-0xDC00))
				i++
				continue
			}
		}
		if u >= 0xD800 && u <= 0xDFFF {
			runes = append(runes, 0xFFFD)
			continue
		}
		runes = append(runes, rune(u))
	}
	return runes
}

// sstCursor reads the shared string table across its SST and CONTINUE records.
// When a string's characters are split across records, the first byte of the
// CONTINUE record is a new option-flags byte.
type sstCursor struct {
	parts [][]byte
	part  int
	off   int
}

func (c *sstCursor) atEnd() bool {
	for c.part < len(c.parts) && c.off >= len(c.parts[c.part]) {
		c.part++
		c.off = 0
	}
	return c.part >= len(c.parts)
}

func (c *sstCursor) readRawByte() (byte, bool) {
	if c.atEnd() {
		return 0, false
	}
	b := c.parts[c.part][c.off]
	c.off++
	return b, true
}

func (c *sstCursor) readRaw(n int) ([]byte, bool) {
	out := make([]byte, 0, n)
	for len(out) < n {
		if c.atEnd() {
			return nil, false
		}
		remaining := len(c.parts[c.part]) - c.off
		take := n - len(out)
		if take > remaining {
			take = remaining
		}
		out = append(out, c.parts[c.part][c.off:c.off+take]...)
		c.off += take
	}
	return out, true
}

func (c *sstCursor) readUint16() (uint16, bool) {
	b, ok := c.readRaw(2)
	if !ok {
		return 0, false
	}
	return binary.LittleEndian.Uint16(b), true
}

func (c *sstCursor) readUint32() (uint32, bool) {
	b, ok := c.readRaw(4)
	if !ok {
		return 0, false
	}
	return binary.LittleEndian.Uint32(b), true
}

// readChars reads cch characters, switching the compression flag at each
// CONTINUE boundary.
func (c *sstCursor) readChars(cch int, high bool) (string, bool) {
	var runes []rune
	for len(runes) < cch {
		if c.atEnd() {
			return "", false
		}
		if c.off >= len(c.parts[c.part]) {
			continue
		}
		// Only a boundary between records carries an option-flags byte.
		if c.off == 0 && c.part > 0 {
			flag := c.parts[c.part][c.off]
			c.off++
			high = flag&0x01 != 0
			continue
		}
		remainingChars := cch - len(runes)
		if high {
			unitBytes := 2
			if remainingChars*unitBytes > len(c.parts[c.part])-c.off {
				return "", false
			}
			for i := 0; i < remainingChars; i++ {
				pos := c.off + i*2
				units := []uint16{binary.LittleEndian.Uint16(c.parts[c.part][pos : pos+2])}
				runes = append(runes, utf16DecodeUnits(units)...)
			}
			c.off += remainingChars * unitBytes
		} else {
			take := remainingChars
			if take > len(c.parts[c.part])-c.off {
				take = len(c.parts[c.part]) - c.off
			}
			for i := 0; i < take; i++ {
				runes = append(runes, rune(c.parts[c.part][c.off+i]))
			}
			c.off += take
		}
	}
	return string(runes), true
}

func parseBIFFSharedStrings(parts [][]byte, limits Limits) ([]string, error) {
	if len(parts) == 0 || len(parts[0]) < 8 {
		return nil, nil
	}
	cur := &sstCursor{parts: parts}
	if _, ok := cur.readUint32(); !ok { // total string count
		return nil, fmt.Errorf("%w: invalid shared string table", ErrMalformedWorkbook)
	}
	unique, ok := cur.readUint32()
	if !ok {
		return nil, fmt.Errorf("%w: invalid shared string table", ErrMalformedWorkbook)
	}
	if unique > uint32(limits.MaxRows*limits.MaxColumns) {
		return nil, fmt.Errorf("%w: shared string table is too large", ErrFileTooLarge)
	}

	out := make([]string, 0, unique)
	for i := uint32(0); i < unique; i++ {
		cch, ok := cur.readUint16()
		if !ok {
			return nil, fmt.Errorf("%w: truncated shared string table", ErrMalformedWorkbook)
		}
		flags, ok := cur.readRawByte()
		if !ok {
			return nil, fmt.Errorf("%w: truncated shared string table", ErrMalformedWorkbook)
		}
		high := flags&0x01 != 0
		richRuns := 0
		extBytes := 0
		if flags&0x08 != 0 {
			runs, runOK := cur.readUint16()
			if !runOK {
				return nil, fmt.Errorf("%w: truncated shared string table", ErrMalformedWorkbook)
			}
			richRuns = int(runs)
		}
		if flags&0x04 != 0 {
			ext, extOK := cur.readUint32()
			if !extOK {
				return nil, fmt.Errorf("%w: truncated shared string table", ErrMalformedWorkbook)
			}
			extBytes = int(ext)
		}
		value, charsOK := cur.readChars(int(cch), high)
		if !charsOK {
			return nil, fmt.Errorf("%w: truncated shared string", ErrMalformedWorkbook)
		}
		if richRuns > 0 {
			if _, skipOK := cur.readRaw(richRuns * 4); !skipOK {
				return nil, fmt.Errorf("%w: truncated shared string runs", ErrMalformedWorkbook)
			}
		}
		if extBytes > 0 {
			if _, skipOK := cur.readRaw(extBytes); !skipOK {
				return nil, fmt.Errorf("%w: truncated shared string metadata", ErrMalformedWorkbook)
			}
		}
		out = append(out, value)
	}
	return out, nil
}
