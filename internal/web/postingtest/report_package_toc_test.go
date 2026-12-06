package postingtest

import (
	"bytes"
	"compress/zlib"
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/compdani/lineledger/internal/reporting"
)

// The list of contents names the page each report really starts on, also when
// the list itself needs more than one page.
func TestReportPackageContentsPageNumbers(t *testing.T) {
	for _, count := range []int{1, 20, 60} {
		for _, cover := range []bool{true, false} {
			pkg := reporting.ReportPackage{Company: "Acme", Title: "Package", Period: "P", ShowCover: cover, ShowTOC: true, Preliminary: "Before"}
			for i := range count {
				result := reporting.Result{Key: "reports.balance-sheet"}
				result.Parameters.AsOf = fmt.Sprintf("20%02d-01-31", 10+i)
				pkg.Reports = append(pkg.Reports, reporting.PackageReport{Label: fmt.Sprintf("Report<%d>", i), Result: result})
			}
			var pdf bytes.Buffer
			if err := reporting.PrintPackagePDF(&pdf, pkg); err != nil {
				t.Fatal(err)
			}
			// 60 entries of 9 mm need two pages of 216 mm; without a page break they
			// would be drawn below the edge of the first.
			lists := 0
			// One content stream per page, in page order, before the fonts.
			starts, page, contents := map[int]int{}, 0, ""
			for _, part := range bytes.Split(pdf.Bytes(), []byte(">>\nstream\n"))[1:] {
				reader, err := zlib.NewReader(bytes.NewReader(part))
				if err != nil {
					continue
				}
				content, _ := io.ReadAll(reader)
				stream := string(content)
				text := strings.ReplaceAll(stream, "\x00", "")
				if !strings.Contains(text, " Tf ") && !strings.Contains(text, " Tj ") {
					continue
				}
				page++
				if strings.Contains(text, "Report<") {
					contents += text
					lists++
				}
				for i := range count {
					if strings.Contains(text, fmt.Sprintf("20%02d-01-31", 10+i)) {
						starts[i] = page
					}
				}
			}
			if (lists > 1) != (count > 20) && count != 20 {
				t.Fatalf("%d reports listed on %d pages", count, lists)
			}
			for i := range count {
				at := strings.Index(contents, fmt.Sprintf("(Report<%d>)", i))
				if at < 0 || starts[i] == 0 {
					t.Fatalf("%d reports: report %d is missing (listed at %d, starts on %d)", count, i, at, starts[i])
				}
				row := contents[at+len(fmt.Sprintf("(Report<%d>)", i)):]
				open := strings.Index(row, "(")
				if got := row[open+1 : open+strings.Index(row[open:], ")")]; got != fmt.Sprint(starts[i]) {
					t.Fatalf("%d reports, cover %v: report %d listed on page %s, starts on %d", count, cover, i, got, starts[i])
				}
			}
		}
	}
}
