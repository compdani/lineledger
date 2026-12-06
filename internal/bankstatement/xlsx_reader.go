package bankstatement

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"math"
	"path"
	"strconv"
	"strings"
	"time"
)

const (
	// xlsxDecompressFactor bounds inflated worksheet XML relative to the
	// compressed upload limit. A tiny zip that expands without bound is rejected.
	xlsxDecompressFactor = 8

	// xlsxDecompressCeiling is the hard cap on decompressed OOXML parts we read.
	xlsxDecompressCeiling int64 = 64 << 20
)

var oleCompoundMagic = []byte{0xD0, 0xCF, 0x11, 0xE0, 0xA1, 0xB1, 0x1A, 0xE1}

// readXLSXTabular decodes the first worksheet of an OOXML workbook into the
// same tabular rows CSV uses. maxDataRows > 0 stops after that many data rows
// and records that another row exists. maxDataRows == 0 enforces MaxRows.
func readXLSXTabular(r io.Reader, limits Limits, maxDataRows int) (tabularData, error) {
	limits = limits.effective()
	raw, err := readBounded(r, limits.MaxBytes)
	if err != nil {
		return tabularData{}, err
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return tabularData{}, fmt.Errorf("%w: empty workbook", ErrMalformedWorkbook)
	}
	if isOLECompound(raw) {
		// Legacy BIFF workbooks and password-protected OOXML packages are
		// both Compound File containers. The BIFF reader supports the first
		// and reports EncryptionInfo/EncryptedPackage as ErrEncryptedWorkbook;
		// no password is accepted because Laravel's OpenSpout reader has none.
		return readXLSTabular(raw, limits, maxDataRows)
	}

	pkg, err := openXLSXPackage(raw, xlsxDecompressionBudget(limits.MaxBytes))
	if err != nil {
		return tabularData{}, err
	}
	sheet, date1904, err := pkg.firstSheet()
	if err != nil {
		return tabularData{}, err
	}
	shared, err := pkg.sharedStrings()
	if err != nil {
		return tabularData{}, err
	}
	dateStyles, err := pkg.dateStyleFlags()
	if err != nil {
		return tabularData{}, err
	}
	return decodeFirstSheet(sheet, shared, dateStyles, date1904, limits, maxDataRows)
}

func xlsxDecompressionBudget(maxBytes int64) int64 {
	// Multiply only when the product cannot pass the ceiling, so a huge
	// MaxBytes cannot overflow. A limit already above the ceiling stays as-is
	// so the compressed upload can still be inflated up to its own size.
	if maxBytes > xlsxDecompressCeiling/xlsxDecompressFactor {
		if maxBytes > xlsxDecompressCeiling {
			return maxBytes
		}
		return xlsxDecompressCeiling
	}
	return maxBytes * xlsxDecompressFactor
}

func isOLECompound(raw []byte) bool {
	return len(raw) >= len(oleCompoundMagic) && bytes.Equal(raw[:len(oleCompoundMagic)], oleCompoundMagic)
}

type xlsxPackage struct {
	files  map[string]*zip.File
	budget int64
	used   int64
}

func openXLSXPackage(raw []byte, budget int64) (*xlsxPackage, error) {
	zr, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrMalformedWorkbook, err)
	}
	pkg := &xlsxPackage{
		files:  make(map[string]*zip.File, len(zr.File)),
		budget: budget,
	}
	for _, f := range zr.File {
		name := strings.ReplaceAll(f.Name, "\\", "/")
		name = strings.TrimPrefix(name, "/")
		name = path.Clean(name)
		if name == "." || strings.HasPrefix(name, "../") || strings.Contains(name, "..") {
			return nil, fmt.Errorf("%w: workbook entry %q escapes the package", ErrMalformedWorkbook, f.Name)
		}
		key := strings.ToLower(name)
		if _, exists := pkg.files[key]; !exists {
			pkg.files[key] = f
		}
	}
	if pkg.lookup("EncryptionInfo") != nil || pkg.lookup("EncryptedPackage") != nil {
		return nil, ErrEncryptedWorkbook
	}
	return pkg, nil
}

func (p *xlsxPackage) lookup(name string) *zip.File {
	name = strings.TrimPrefix(path.Clean(strings.ReplaceAll(name, "\\", "/")), "/")
	return p.files[strings.ToLower(name)]
}

func (p *xlsxPackage) remaining() int64 {
	if p.used >= p.budget {
		return 0
	}
	return p.budget - p.used
}

func (p *xlsxPackage) optional(name string) ([]byte, bool, error) {
	if p.lookup(name) == nil {
		return nil, false, nil
	}
	data, err := p.read(name)
	if err != nil {
		return nil, true, err
	}
	return data, true, nil
}

func (p *xlsxPackage) read(name string) ([]byte, error) {
	f := p.lookup(name)
	if f == nil {
		return nil, fmt.Errorf("%w: missing %s", ErrMalformedWorkbook, name)
	}
	if f.UncompressedSize64 > uint64(p.remaining()) {
		return nil, fmt.Errorf("%w: decompressed workbook exceeds %d bytes", ErrFileTooLarge, p.budget)
	}
	rc, err := f.Open()
	if err != nil {
		return nil, fmt.Errorf("%w: open %s: %v", ErrMalformedWorkbook, name, err)
	}
	defer rc.Close()

	limited := io.LimitReader(rc, p.remaining()+1)
	data, err := io.ReadAll(limited)
	if err != nil {
		return nil, fmt.Errorf("%w: read %s: %v", ErrMalformedWorkbook, name, err)
	}
	if int64(len(data)) > p.remaining() {
		return nil, fmt.Errorf("%w: decompressed workbook exceeds %d bytes", ErrFileTooLarge, p.budget)
	}
	p.used += int64(len(data))
	return data, nil
}

type sheetRef struct {
	RID string
}

func (p *xlsxPackage) firstSheet() ([]byte, bool, error) {
	wb, ok, err := p.optional("xl/workbook.xml")
	if err != nil {
		return nil, false, err
	}
	if !ok {
		sheet, found, sheetErr := p.optional("xl/worksheets/sheet1.xml")
		if sheetErr != nil {
			return nil, false, sheetErr
		}
		if !found {
			return nil, false, fmt.Errorf("%w: workbook has no worksheets", ErrMalformedWorkbook)
		}
		return sheet, false, nil
	}

	sheets, date1904, err := parseWorkbook(wb)
	if err != nil {
		return nil, false, err
	}
	if len(sheets) == 0 {
		return nil, false, fmt.Errorf("%w: workbook has no worksheets", ErrMalformedWorkbook)
	}
	rels, ok, err := p.optional("xl/_rels/workbook.xml.rels")
	if err != nil {
		return nil, false, err
	}
	if !ok {
		return nil, false, fmt.Errorf("%w: workbook relationships are missing", ErrMalformedWorkbook)
	}
	targets, err := parseWorkbookRels(rels)
	if err != nil {
		return nil, false, err
	}
	target, ok := targets[sheets[0].RID]
	if !ok || strings.TrimSpace(target) == "" {
		return nil, false, fmt.Errorf("%w: first sheet relationship %s is missing", ErrMalformedWorkbook, sheets[0].RID)
	}
	sheetPath, err := resolveSheetTarget(target)
	if err != nil {
		return nil, false, err
	}
	sheet, err := p.read(sheetPath)
	if err != nil {
		return nil, false, err
	}
	return sheet, date1904, nil
}

func (p *xlsxPackage) sharedStrings() ([]string, error) {
	data, ok, err := p.optional("xl/sharedStrings.xml")
	if err != nil || !ok {
		return nil, err
	}
	return parseSharedStrings(data)
}

func (p *xlsxPackage) dateStyleFlags() ([]bool, error) {
	data, ok, err := p.optional("xl/styles.xml")
	if err != nil || !ok {
		return nil, err
	}
	return parseDateStyleFlags(data)
}

func parseWorkbook(data []byte) ([]sheetRef, bool, error) {
	dec := newXMLDecoder(bytes.NewReader(data))
	var sheets []sheetRef
	date1904 := false
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, false, fmt.Errorf("%w: workbook: %v", ErrMalformedWorkbook, err)
		}
		start, ok := tok.(xml.StartElement)
		if !ok {
			continue
		}
		switch start.Name.Local {
		case "workbookPr":
			flag := strings.ToLower(strings.TrimSpace(attrValue(start.Attr, "date1904")))
			date1904 = flag == "1" || flag == "true"
		case "sheet":
			sheets = append(sheets, sheetRef{RID: attrValue(start.Attr, "id")})
		}
	}
	return sheets, date1904, nil
}

func parseWorkbookRels(data []byte) (map[string]string, error) {
	dec := newXMLDecoder(bytes.NewReader(data))
	targets := make(map[string]string)
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("%w: workbook relationships: %v", ErrMalformedWorkbook, err)
		}
		start, ok := tok.(xml.StartElement)
		if !ok || start.Name.Local != "Relationship" {
			continue
		}
		id := attrValue(start.Attr, "Id")
		target := attrValue(start.Attr, "Target")
		if id != "" && target != "" {
			targets[id] = target
		}
	}
	return targets, nil
}

func resolveSheetTarget(target string) (string, error) {
	target = strings.TrimSpace(target)
	target = strings.ReplaceAll(target, "\\", "/")
	if target == "" || strings.Contains(target, "..") || strings.Contains(target, "://") {
		return "", fmt.Errorf("%w: sheet path %q is not inside the package", ErrMalformedWorkbook, target)
	}
	if strings.HasPrefix(target, "/") {
		target = strings.TrimPrefix(target, "/")
	} else if !strings.HasPrefix(strings.ToLower(target), "xl/") {
		target = path.Join("xl", target)
	}
	target = path.Clean(target)
	if target == "." || strings.HasPrefix(target, "../") || strings.Contains(target, "..") {
		return "", fmt.Errorf("%w: sheet path escapes the package", ErrMalformedWorkbook)
	}
	return target, nil
}

func parseSharedStrings(data []byte) ([]string, error) {
	dec := newXMLDecoder(bytes.NewReader(data))
	var (
		out        []string
		current    strings.Builder
		inSI       bool
		inText     int
		inPhonetic int
	)
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("%w: shared strings: %v", ErrMalformedWorkbook, err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "si":
				inSI = true
				current.Reset()
			case "rPh":
				if inSI {
					inPhonetic++
				}
			case "t":
				if inSI && inPhonetic == 0 {
					inText++
				}
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "si":
				if inSI {
					out = append(out, current.String())
					inSI = false
				}
			case "rPh":
				if inPhonetic > 0 {
					inPhonetic--
				}
			case "t":
				if inText > 0 {
					inText--
				}
			}
		case xml.CharData:
			if inText > 0 {
				current.Write([]byte(t))
			}
		}
	}
	return out, nil
}

func parseDateStyleFlags(data []byte) ([]bool, error) {
	dec := newXMLDecoder(bytes.NewReader(data))
	formats := make(map[int]string)
	var flags []bool
	section := ""
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("%w: styles: %v", ErrMalformedWorkbook, err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "numFmts", "cellXfs", "cellStyleXfs":
				section = t.Name.Local
			case "numFmt":
				if section != "numFmts" {
					continue
				}
				id, err := strconv.Atoi(strings.TrimSpace(attrValue(t.Attr, "numFmtId")))
				if err != nil {
					continue
				}
				formats[id] = attrValue(t.Attr, "formatCode")
			case "xf":
				if section != "cellXfs" {
					continue
				}
				id, _ := strconv.Atoi(strings.TrimSpace(attrValue(t.Attr, "numFmtId")))
				flags = append(flags, isBuiltinDateFormat(id) || isDateFormatCode(formats[id]))
			}
		case xml.EndElement:
			if t.Name.Local == section {
				section = ""
			}
		}
	}
	return flags, nil
}

func isBuiltinDateFormat(id int) bool {
	switch id {
	case 14, 15, 16, 17, 18, 19, 20, 21, 22, 45, 46, 47:
		return true
	default:
		return false
	}
}

// isDateFormatCode reports whether an OOXML formatCode is a date or time
// format, ignoring quoted literals and bracketed color/locale prefixes.
func isDateFormatCode(code string) bool {
	if code == "" {
		return false
	}
	var b strings.Builder
	inQuote := false
	for i := 0; i < len(code); i++ {
		c := code[i]
		if c == '"' {
			inQuote = !inQuote
			continue
		}
		if inQuote {
			continue
		}
		if c == '[' {
			end := strings.IndexByte(code[i:], ']')
			if end < 0 {
				break
			}
			i += end
			continue
		}
		if c == '\\' && i+1 < len(code) {
			i++
			continue
		}
		b.WriteByte(c)
	}
	return strings.ContainsAny(strings.ToLower(b.String()), "ydhs")
}

type xmlRow struct {
	R string    `xml:"r,attr"`
	C []xmlCell `xml:"c"`
}

type xmlCell struct {
	R  string    `xml:"r,attr"`
	T  string    `xml:"t,attr"`
	S  string    `xml:"s,attr"`
	V  string    `xml:"v"`
	IS xmlInline `xml:"is"`
}

type xmlInline struct {
	Text []string `xml:"t"`
	Runs []struct {
		T string `xml:"t"`
	} `xml:"r"`
}

func decodeFirstSheet(data []byte, shared []string, dateStyles []bool, date1904 bool, limits Limits, maxDataRows int) (tabularData, error) {
	dec := newXMLDecoder(bytes.NewReader(data))
	b := newTabularBuilder(limits, maxDataRows)
	fallback := 0
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return tabularData{}, fmt.Errorf("%w: worksheet: %v", ErrMalformedWorkbook, err)
		}
		start, ok := tok.(xml.StartElement)
		if !ok || start.Name.Local != "row" {
			continue
		}
		var row xmlRow
		if err := dec.DecodeElement(&row, &start); err != nil {
			return tabularData{}, fmt.Errorf("%w: worksheet row: %v", ErrMalformedWorkbook, err)
		}
		fallback++
		rowNum := fallback
		if n, convErr := strconv.Atoi(strings.TrimSpace(row.R)); convErr == nil && n > 0 {
			rowNum = n
		}
		cells, err := materializeRow(row, rowNum, shared, dateStyles, date1904, limits)
		if err != nil {
			return tabularData{}, err
		}
		if err := b.push(rowNum, cells); err != nil {
			return tabularData{}, err
		}
		if b.stopped {
			break
		}
	}
	return b.result("utf-8", 0), nil
}

func materializeRow(row xmlRow, rowNum int, shared []string, dateStyles []bool, date1904 bool, limits Limits) ([]string, error) {
	type placed struct {
		col int
		val string
	}
	placedCells := make([]placed, 0, len(row.C))
	next := 1
	maxCol := 0
	for _, cell := range row.C {
		col := next
		if ref := strings.TrimSpace(cell.R); ref != "" {
			parsed, ok := cellColumn(ref)
			if !ok {
				return nil, fmt.Errorf("%w: invalid cell reference %q", ErrMalformedWorkbook, cell.R)
			}
			col = parsed
		}
		if col > limits.MaxColumns {
			return nil, fmt.Errorf("%w: row %d has %d columns (limit %d)", ErrTooManyColumns, rowNum, col, limits.MaxColumns)
		}
		val, err := stringifyXLSXCell(cell, shared, dateStyles, date1904)
		if err != nil {
			return nil, err
		}
		placedCells = append(placedCells, placed{col: col, val: val})
		if col > maxCol {
			maxCol = col
		}
		next = col + 1
	}
	out := make([]string, maxCol)
	for _, p := range placedCells {
		out[p.col-1] = p.val
	}
	return out, nil
}

func stringifyXLSXCell(cell xmlCell, shared []string, dateStyles []bool, date1904 bool) (string, error) {
	kind := strings.ToLower(strings.TrimSpace(cell.T))
	switch kind {
	case "s":
		idx, err := strconv.Atoi(strings.TrimSpace(cell.V))
		if err != nil || idx < 0 || idx >= len(shared) {
			return "", fmt.Errorf("%w: shared string index %q", ErrMalformedWorkbook, strings.TrimSpace(cell.V))
		}
		return shared[idx], nil
	case "inlinestr":
		return inlineText(cell.IS), nil
	case "b":
		v := strings.TrimSpace(cell.V)
		if v == "1" || strings.EqualFold(v, "true") {
			return "1", nil
		}
		return "", nil
	case "e":
		return "", nil
	case "str":
		return cell.V, nil
	case "d":
		return stringifyExcelDateText(cell.V), nil
	default:
		raw := strings.TrimSpace(cell.V)
		if raw == "" {
			return "", nil
		}
		if cellStyleIsDate(cell.S, dateStyles) {
			serial, err := strconv.ParseFloat(raw, 64)
			if err == nil {
				if iso, ok := excelSerialToISO(serial, date1904); ok {
					return iso, nil
				}
			}
		}
		rendered, err := stringifyExcelNumber(raw)
		if err != nil {
			return "", err
		}
		return rendered, nil
	}
}

func inlineText(in xmlInline) string {
	var b strings.Builder
	for _, t := range in.Text {
		b.WriteString(t)
	}
	for _, run := range in.Runs {
		b.WriteString(run.T)
	}
	return b.String()
}

func cellStyleIsDate(styleAttr string, dateStyles []bool) bool {
	styleAttr = strings.TrimSpace(styleAttr)
	idx := 0
	if styleAttr != "" {
		parsed, err := strconv.Atoi(styleAttr)
		if err != nil || parsed < 0 {
			return false
		}
		idx = parsed
	}
	return idx < len(dateStyles) && dateStyles[idx]
}

// stringifyExcelNumber matches RawTabularReader::stringifyCell for floats:
// integer-looking cells stay integers, other numbers keep four decimal places
// with trailing zeros removed.
func stringifyExcelNumber(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	f, err := strconv.ParseFloat(raw, 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
		return "", fmt.Errorf("%w: invalid numeric cell %q", ErrMalformedWorkbook, raw)
	}
	if !strings.ContainsAny(raw, ".eE") && f >= math.MinInt64 && f <= math.MaxInt64 && float64(int64(f)) == f {
		return strconv.FormatInt(int64(f), 10), nil
	}
	s := strconv.FormatFloat(f, 'f', 4, 64)
	s = strings.TrimRight(strings.TrimRight(s, "0"), ".")
	if s == "-0" || s == "" {
		return "0", nil
	}
	return s, nil
}

// excelSerialToISO converts an Excel date serial to YYYY-MM-DD.
// The 1900 date system counts days from 1899-12-30, which is correct for
// every real calendar day on or after 1900-03-01. The 1904 system counts
// days from 1904-01-01. Fractional time is discarded.
func excelSerialToISO(serial float64, date1904 bool) (string, bool) {
	if math.IsNaN(serial) || math.IsInf(serial, 0) || serial < 0 {
		return "", false
	}
	days := int(serial)
	var t time.Time
	if date1904 {
		t = time.Date(1904, 1, 1, 0, 0, 0, 0, time.UTC).AddDate(0, 0, days)
	} else {
		if days < 1 {
			return "", false
		}
		t = time.Date(1899, 12, 30, 0, 0, 0, 0, time.UTC).AddDate(0, 0, days)
	}
	if t.Year() < 1900 || t.Year() > 9999 {
		return "", false
	}
	return t.Format("2006-01-02"), true
}

func stringifyExcelDateText(value string) string {
	trimmed := trimASCII(value)
	if trimmed == "" {
		return ""
	}
	if len(trimmed) >= 10 {
		head := trimmed[:10]
		if _, ok := parseStrictISODate(head); ok && (len(trimmed) == 10 || trimmed[10] == 'T' || trimmed[10] == ' ') {
			return head
		}
	}
	if iso, ok := ParseDate(trimmed, "Y-m-d"); ok {
		return iso
	}
	return trimmed
}

func cellColumn(ref string) (int, bool) {
	n := 0
	i := 0
	for i < len(ref) {
		c := ref[i]
		if c >= 'a' && c <= 'z' {
			c -= 'a' - 'A'
		}
		if c < 'A' || c > 'Z' {
			break
		}
		n = n*26 + int(c-'A'+1)
		if n > 16384 {
			return 0, false
		}
		i++
	}
	if i == 0 || n <= 0 {
		return 0, false
	}
	return n, true
}

func attrValue(attrs []xml.Attr, local string) string {
	for _, a := range attrs {
		if a.Name.Local == local {
			return a.Value
		}
	}
	return ""
}

func newXMLDecoder(r io.Reader) *xml.Decoder {
	dec := xml.NewDecoder(r)
	dec.CharsetReader = func(charset string, input io.Reader) (io.Reader, error) {
		switch strings.ToLower(strings.TrimSpace(charset)) {
		case "", "utf-8", "utf8":
			return input, nil
		default:
			return nil, fmt.Errorf("%w: unsupported XML charset %s", ErrMalformedWorkbook, charset)
		}
	}
	return dec
}
