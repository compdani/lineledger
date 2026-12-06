package reporting

import (
	"bytes"
	"compress/zlib"
	"fmt"
	"io"
	"regexp"
	"sort"
	"strings"
	"testing"
)

type chequeOp struct {
	x, y, size float64
	text       string
}

var chequeStreamOperation = regexp.MustCompile(`(?:/F\w+ ([\d.]+) Tf)|(?:BT (-?[\d.]+) (-?[\d.]+) Td \(((?:\\.|[^\\)])*)\) Tj ET)`)

// chequeTextOperations inflates fpdf's page streams and returns every text
// placement with its point coordinate, decoded back to ordinary text.
func chequeTextOperations(t *testing.T, pdf []byte) []chequeOp {
	t.Helper()
	var ops []chequeOp
	for _, chunk := range bytes.Split(pdf, []byte("\nstream\n"))[1:] {
		stream, _, _ := bytes.Cut(chunk, []byte("\nendstream"))
		z, err := zlib.NewReader(bytes.NewReader(stream))
		if err != nil {
			continue
		}
		data, err := io.ReadAll(z)
		_ = z.Close()
		if err != nil {
			t.Fatal(err)
		}
		size := 0.0
		for _, match := range chequeStreamOperation.FindAllSubmatch(data, -1) {
			if len(match[1]) > 0 {
				if _, err := fmt.Sscan(string(match[1]), &size); err != nil {
					t.Fatal(err)
				}
				continue
			}
			var x, y float64
			if _, err := fmt.Sscan(string(match[2]), &x); err != nil {
				t.Fatal(err)
			}
			if _, err := fmt.Sscan(string(match[3]), &y); err != nil {
				t.Fatal(err)
			}
			ops = append(ops, chequeOp{x: x, y: y, size: size, text: chequeUnescape(match[4])})
		}
	}
	return ops
}

func chequeUnescape(raw []byte) string {
	var out []byte
	for i := 0; i < len(raw); i++ {
		if raw[i] != '\\' || i+1 >= len(raw) {
			out = append(out, raw[i])
			continue
		}
		i++
		switch raw[i] {
		case 'n':
			out = append(out, '\n')
		case 'r':
			out = append(out, '\r')
		default:
			out = append(out, raw[i])
		}
	}
	return string(out)
}

func chequeOpSet(ops []chequeOp) map[string]bool {
	set := make(map[string]bool, len(ops))
	for _, op := range ops {
		set[fmt.Sprintf("%.2f %.2f %s", op.x, op.y, op.text)] = true
	}
	return set
}

func chequeFixture() DocumentPDF {
	doc := DocumentPDF{
		Title: "Cheque", Number: "29878", Company: "Juniper Co", Cheque: true,
		Recipient: "Estate of Joan Paddick", ChequeDate: "2026-09-15", Date: "9/15/2026",
		Address: []string{"12 Old Street", "Winnipeg, MB  R3C 1A1"},
		Notes:   []string{"Refund: excess funds from Trustage (preneed) policy"},
		Rows: [][]string{
			{"6100 \u00b7 Professional Fees", "trustage refund", "552.67"},
		},
	}
	doc.ChequeBankName = "Operating Bank"
	doc.AddTotal("Total", 55267)
	return doc
}

func TestChequePrintsEveryFieldAtIntuitCoordinates(t *testing.T) {
	doc := chequeFixture()
	var pdf bytes.Buffer
	if err := PrintDocumentPDF(&pdf, doc); err != nil {
		t.Fatal(err)
	}
	ops := chequeTextOperations(t, pdf.Bytes())
	got := chequeOpSet(ops)

	want := []string{
		// DATE label, the eight YYYYMMDD digits, then the legend.
		"463.02 709.26 DATE",
		"495.00 709.68 2",
		"506.14 709.68 0",
		"517.28 709.68 2",
		"528.43 709.68 6",
		"539.57 709.68 0",
		"550.71 709.68 9",
		"561.85 709.68 1",
		"572.99 709.68 5",
		"496.02 699.78 Y    Y    Y    Y    M    M    D    D",
		// PAY line, numeric amount, payee, address.
		"72.00 674.70 *****Five Hundred Fifty-Two and 67/100",
		"487.98 674.70 **552.67",
		"72.00 633.48 Estate of Joan Paddick",
		"72.00 624.48 12 Old Street",
		"72.00 615.48 Winnipeg, MB  R3C 1A1",
		// MEMO label and text.
		"19.98 583.26 MEMO",
		"72.00 583.26 Refund: excess funds from Trustage (preneed) policy",
	}
	for _, voucher := range []float64{0, 252} {
		payeeY := 792 - (283.32 + voucher)
		rowY := 792 - (301.32 + voucher)
		summaryY := 792 - (493.32 + voucher)
		want = append(want,
			fmt.Sprintf("60.00 %.2f Estate of Joan Paddick", payeeY),
			fmt.Sprintf("432.00 %.2f 9/15/2026", payeeY),
			fmt.Sprintf("43.98 %.2f 6100 \xb7 Professional Fees", rowY),
			fmt.Sprintf("234.00 %.2f trustage refund", rowY),
			fmt.Sprintf("537.36 %.2f 552.67", rowY),
			fmt.Sprintf("36.00 %.2f Operating Bank", summaryY),
			fmt.Sprintf("144.00 %.2f Refund: excess funds from Trustage (preneed) ", summaryY),
			fmt.Sprintf("537.36 %.2f 552.67", summaryY),
		)
	}
	for _, line := range want {
		if !got[line] {
			t.Errorf("missing cheque field %q", line)
		}
	}
	if len(got) != len(want) {
		keys := make([]string, 0, len(got))
		for key := range got {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		t.Fatalf("cheque has %d text operations, want %d:\n%s", len(got), len(want), strings.Join(keys, "\n"))
	}
}

func TestChequeEveryFieldMovesByTheCompanyCalibration(t *testing.T) {
	base := chequeFixture()
	var basePDF bytes.Buffer
	if err := PrintDocumentPDF(&basePDF, base); err != nil {
		t.Fatal(err)
	}
	baseSet := chequeOpSet(chequeTextOperations(t, basePDF.Bytes()))

	shifted := chequeFixture()
	shifted.ChequeOffsetX = 12
	shifted.ChequeOffsetY = 8
	var shiftedPDF bytes.Buffer
	if err := PrintDocumentPDF(&shiftedPDF, shifted); err != nil {
		t.Fatal(err)
	}
	shiftedSet := chequeOpSet(chequeTextOperations(t, shiftedPDF.Bytes()))
	if len(shiftedSet) != len(baseSet) {
		t.Fatalf("offset changed the field count: %d vs %d", len(shiftedSet), len(baseSet))
	}
	for line := range baseSet {
		op := parseChequeOpLine(t, line)
		want := fmt.Sprintf("%.2f %.2f %s", op.x+12, op.y-8, op.text)
		if !shiftedSet[want] {
			t.Errorf("calibrated cheque is missing %q (base %q)", want, line)
		}
	}
}

func TestChequeEveryFieldMovesByTheOperatorGlobalOffset(t *testing.T) {
	base := chequeFixture()
	var basePDF bytes.Buffer
	if err := PrintDocumentPDF(&basePDF, base); err != nil {
		t.Fatal(err)
	}
	baseSet := chequeOpSet(chequeTextOperations(t, basePDF.Bytes()))

	oldX, oldY := ChequeStockOffsetX, ChequeStockOffsetY
	ChequeStockOffsetX, ChequeStockOffsetY = -3, 4
	defer func() { ChequeStockOffsetX, ChequeStockOffsetY = oldX, oldY }()
	var shiftedPDF bytes.Buffer
	if err := PrintDocumentPDF(&shiftedPDF, base); err != nil {
		t.Fatal(err)
	}
	shiftedSet := chequeOpSet(chequeTextOperations(t, shiftedPDF.Bytes()))
	for line := range baseSet {
		op := parseChequeOpLine(t, line)
		want := fmt.Sprintf("%.2f %.2f %s", op.x-3, op.y-4, op.text)
		if !shiftedSet[want] {
			t.Errorf("globally offset cheque is missing %q (base %q)", want, line)
		}
	}
}

func parseChequeOpLine(t *testing.T, line string) chequeOp {
	t.Helper()
	var op chequeOp
	if _, err := fmt.Sscanf(line, "%f %f", &op.x, &op.y); err != nil {
		t.Fatalf("parse %q: %v", line, err)
	}
	parts := strings.SplitN(line, " ", 3)
	if len(parts) < 3 {
		t.Fatalf("parse %q", line)
	}
	op.text = parts[2]
	return op
}

func TestChequeUsesLaravelFontSizes(t *testing.T) {
	var pdf bytes.Buffer
	if err := PrintDocumentPDF(&pdf, chequeFixture()); err != nil {
		t.Fatal(err)
	}
	sizes := map[string]bool{}
	for _, chunk := range bytes.Split(pdf.Bytes(), []byte("\nstream\n"))[1:] {
		raw, _, _ := bytes.Cut(chunk, []byte("\nendstream"))
		z, err := zlib.NewReader(bytes.NewReader(raw))
		if err != nil {
			continue
		}
		data, _ := io.ReadAll(z)
		_ = z.Close()
		for _, match := range regexp.MustCompile(`/F\w+ ([\d.]+) Tf`).FindAllSubmatch(data, -1) {
			sizes[string(match[1])] = true
		}
	}
	for _, size := range []string{"10.02", "9.00", "7.98", "6.00"} {
		if !sizes[size] {
			t.Errorf("cheque never sets the %s pt face", size)
		}
	}
}

func TestChequeClipsStubColumnsWithoutAnEllipsis(t *testing.T) {
	doc := chequeFixture()
	doc.ChequeBankName = "Bank of Montreal Operating Chequing Main Branch"
	doc.Notes = []string{"Refund: excess funds from Trustage (preneed) policy"}
	var pdf bytes.Buffer
	if err := PrintDocumentPDF(&pdf, doc); err != nil {
		t.Fatal(err)
	}
	got := chequeOpSet(chequeTextOperations(t, pdf.Bytes()))
	for _, want := range []string{
		"36.00 298.68 Bank of Montreal Oper",
		"144.00 298.68 Refund: excess funds from Trustage (preneed) ",
	} {
		if !got[want] {
			t.Errorf("missing clipped field %q", want)
		}
	}
	for line := range got {
		op := parseChequeOpLine(t, line)
		if (op.x == 36 || op.x == 144) && (strings.Contains(op.text, "Chequing Main Branch") || strings.Contains(op.text, "(preneed) policy")) {
			t.Errorf("stub column overflowed: %q", line)
		}
	}
}

func TestChequeCanLeaveLabelsToPrePrintedStock(t *testing.T) {
	old := ChequeDrawStaticLabels
	ChequeDrawStaticLabels = false
	defer func() { ChequeDrawStaticLabels = old }()
	var pdf bytes.Buffer
	if err := PrintDocumentPDF(&pdf, chequeFixture()); err != nil {
		t.Fatal(err)
	}
	got := chequeOpSet(chequeTextOperations(t, pdf.Bytes()))
	for line := range got {
		text := parseChequeOpLine(t, line).text
		if text == "DATE" || text == "MEMO" || strings.HasPrefix(text, "Y    Y") {
			t.Errorf("pre-printed stock still draws label %q", text)
		}
	}
}

func TestChequeDateCombFollowsItsConfiguredOrder(t *testing.T) {
	old := ChequeDateCombFormat
	ChequeDateCombFormat = "dmY"
	defer func() { ChequeDateCombFormat = old }()
	var pdf bytes.Buffer
	if err := PrintDocumentPDF(&pdf, chequeFixture()); err != nil {
		t.Fatal(err)
	}
	got := chequeOpSet(chequeTextOperations(t, pdf.Bytes()))
	for _, want := range []string{
		"495.00 709.68 1",
		"506.14 709.68 5",
		"496.02 699.78 D    D    M    M    Y    Y    Y    Y",
	} {
		if !got[want] {
			t.Errorf("missing reconfigured comb field %q", want)
		}
	}
}

func TestChequeCapsTheAddressAtFourLines(t *testing.T) {
	doc := chequeFixture()
	doc.Address = []string{"Line 1", "Line 2", "Line 3", "Line 4", "Line 5"}
	var pdf bytes.Buffer
	if err := PrintDocumentPDF(&pdf, doc); err != nil {
		t.Fatal(err)
	}
	got := chequeOpSet(chequeTextOperations(t, pdf.Bytes()))
	for i, line := range doc.Address {
		want := fmt.Sprintf("72.00 %.2f %s", 624.48-float64(i)*9, line)
		if i < chequeAddressMaxLines && !got[want] {
			t.Errorf("missing address line %q", want)
		}
		if i >= chequeAddressMaxLines && got[want] {
			t.Errorf("address line past the cap printed: %q", want)
		}
	}
}

func TestChequeCapsVoucherDetailRowsAtTen(t *testing.T) {
	doc := chequeFixture()
	doc.Rows = nil
	for i := 0; i < 12; i++ {
		doc.Rows = append(doc.Rows, []string{fmt.Sprintf("Account %d", i), fmt.Sprintf("Row %d", i), "1.00"})
	}
	var pdf bytes.Buffer
	if err := PrintDocumentPDF(&pdf, doc); err != nil {
		t.Fatal(err)
	}
	got := chequeOpSet(chequeTextOperations(t, pdf.Bytes()))
	for i := 0; i < 12; i++ {
		y := 490.68 - float64(i)*18
		line := fmt.Sprintf("234.00 %.2f Row %d", y, i)
		if i < chequeVoucherMaxLines && !got[line] {
			t.Errorf("missing voucher row %q", line)
		}
		if i >= chequeVoucherMaxLines && got[line] {
			t.Errorf("voucher row past the cap printed: %q", line)
		}
	}
}

func TestChequeSetsEachBandInItsOwnFace(t *testing.T) {
	var pdf bytes.Buffer
	if err := PrintDocumentPDF(&pdf, chequeFixture()); err != nil {
		t.Fatal(err)
	}
	ops := chequeTextOperations(t, pdf.Bytes())
	expect := func(x, y float64, text string, size float64) {
		t.Helper()
		for _, op := range ops {
			if op.x == x && op.y == y && op.text == text {
				if op.size != size {
					t.Errorf("%q at %.2f %.2f is set in %.2f pt, want %.2f", text, x, y, op.size, size)
				}
				return
			}
		}
		t.Errorf("missing cheque field %q at %.2f %.2f", text, x, y)
	}
	expect(463.02, 709.26, "DATE", 7.98)
	expect(495, 709.68, "2", 10.02)
	expect(496.02, 699.78, "Y    Y    Y    Y    M    M    D    D", 6.00)
	expect(72, 674.70, "*****Five Hundred Fifty-Two and 67/100", 10.02)
	expect(72, 633.48, "Estate of Joan Paddick", 9.00)
	expect(72, 624.48, "12 Old Street", 9.00)
	expect(19.98, 583.26, "MEMO", 7.98)
	expect(72, 583.26, "Refund: excess funds from Trustage (preneed) policy", 7.98)
	expect(60, 508.68, "Estate of Joan Paddick", 10.02)
	expect(234, 490.68, "trustage refund", 10.02)
	expect(36, 298.68, "Operating Bank", 10.02)
	expect(144, 298.68, "Refund: excess funds from Trustage (preneed) ", 10.02)
}
