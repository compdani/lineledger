package reporting

import (
	"bytes"
	"fmt"
	"image"
	"io"
	"strconv"
	"strings"
	"time"

	"codeberg.org/go-pdf/fpdf"
	"golang.org/x/image/font/gofont/gobold"
	"golang.org/x/image/font/gofont/goitalic"
	"golang.org/x/image/font/gofont/goregular"
)

// Printable mirrors Laravel's PDF allowlist. Availability and permissions
// must also be checked by the report engine.
func Printable(key string) bool {
	switch key {
	case "reports.income-statement", "reports.balance-sheet", "reports.cash-flow",
		"reports.trial-balance", "reports.ar-aging", "reports.ap-aging",
		"reports.transactions", "reports.account-list", "reports.cash-on-hand",
		"reports.customer-contact-list", "reports.vendor-contact-list", "reports.membership-roster":
		return true
	default:
		return false
	}
}

// PagePrintable includes the standalone exportPdf actions on the US reports.
func PagePrintable(key string) bool {
	switch key {
	case "reports.sales-by-customer", "reports.sales-by-item", "reports.sales-by-rep",
		"reports.purchases-by-vendor", "reports.purchases-by-item", "reports.open-invoices",
		"reports.open-bills", "reports.sales-tax", "reports.form-1099",
		"reports.contact-statement", "reports.vendor-activity", "reports.statement-of-operations",
		"reports.statement-of-financial-position", "reports.statement-of-changes-in-net-assets",
		"payroll.reports.register":
		return true
	default:
		return Printable(key)
	}
}

func Label(key string) string {
	if label, ok := combinedLabels[key]; ok {
		return label
	}
	for _, category := range catalog {
		for _, report := range category.Reports {
			if report.Key == key {
				return report.Label
			}
		}
	}
	return key
}

var combinedLabels = map[string]string{
	"report-groups.income-statement": "Combined Income Statement",
	"report-groups.balance-sheet":    "Combined Balance Sheet",
	"report-groups.cash-flow":        "Combined Cash Flow Statement",
	"report-groups.trial-balance":    "Combined Trial Balance",
}

// PackageReport is one rendered report inside a management package.
type PackageReport struct {
	Label  string
	Result Result
}

// ReportPackage is the input of the management-package PDF. It mirrors the
// cover, preliminary notes, table of contents, reports and end notes Laravel's
// ManagementReportBuilder merges, using this package's single PDF renderer
// rather than a second one.
type ReportPackage struct {
	Company     string
	Title       string
	Subtitle    string
	Period      string
	Comparison  string
	ShowCover   bool
	ShowTOC     bool
	Preliminary string
	EndNotes    string
	Logo        []byte
	LogoHeight  float64
	Reports     []PackageReport
}

func PrintPDF(out io.Writer, company string, report Result) error {
	return PrintPDFAt(out, company, report, time.Time{})
}

// PrintPDFAt is PrintPDF with fixed PDF creation and modification times, for
// verification artifacts that must come out the same on every run.
func PrintPDFAt(out io.Writer, company string, report Result, created time.Time) error {
	pdf, width := newReportPDF()
	pdf.SetTitle(reportTitle(report), true)
	if !created.IsZero() {
		pdf.SetCreationDate(created)
		pdf.SetModificationDate(created)
		report.generated = created
	}
	pdf.SetHeaderFunc(reportHeader(pdf, width, company, report))
	pdf.AddPage()
	if err := renderReportTables(pdf, width, report); err != nil {
		return err
	}
	if report.Key == "reports.form-1099" {
		pdf.SetAutoPageBreak(true, 10)
		pdf.SetFont("Go", "", 8)
		pdf.SetTextColor(107, 114, 128)
		pdf.MultiCell(width, 4, "Includes posted bill payments, checks and pay-now expenses to 1099-tracked vendors during the calendar year. Excludes payments made by credit card or payment app. 1099-NEC Box 1 (nonemployee compensation).", "", "L", false)
	}
	return pdf.Output(out)
}

// PrintPackagePDF builds a management report package with a cover page, an
// optional preliminary page, a table of contents with page numbers, each
// selected report and optional end notes. Page numbers require the report
// pages to be laid out before the table of contents is written, so the layout
// runs twice: once to learn where every report starts and once to produce the
// final document.
func PrintPackagePDF(out io.Writer, pkg ReportPackage) error {
	var entries []tocEntry
	if pkg.ShowTOC {
		for _, report := range pkg.Reports {
			entries = append(entries, tocEntry{Label: report.Label})
		}
		// The first layout holds the same list, so the list takes the same pages.
		starts, err := packageLayout(pkg, entries)
		if err != nil {
			return err
		}
		for i := range entries {
			entries[i].Page = starts[i]
		}
	}
	return packageLayoutOutput(out, pkg, entries)
}

type tocEntry struct {
	Label string
	Page  int
}

func packageLayout(pkg ReportPackage, entries []tocEntry) ([]int, error) {
	pdf, width := newReportPDF()
	starts := make([]int, 0, len(pkg.Reports))
	if err := writePackageBody(pdf, width, pkg, entries, &starts); err != nil {
		return nil, err
	}
	var discard discardWriter
	if err := pdf.Output(&discard); err != nil {
		return nil, err
	}
	return starts, nil
}

func packageLayoutOutput(out io.Writer, pkg ReportPackage, entries []tocEntry) error {
	pdf, width := newReportPDF()
	if err := writePackageBody(pdf, width, pkg, entries, nil); err != nil {
		return err
	}
	return pdf.Output(out)
}

type discardWriter struct{}

func (*discardWriter) Write(p []byte) (int, error) { return len(p), nil }

func writePackageBody(pdf *fpdf.Fpdf, width float64, pkg ReportPackage, entries []tocEntry, starts *[]int) error {
	pdf.SetTitle(pkg.Title, true)
	if pkg.ShowCover {
		writeCover(pdf, width, pkg)
	}
	if strings.TrimSpace(pkg.Preliminary) != "" {
		writeNotes(pdf, width, "Preliminary Notes", pkg.Preliminary)
	}
	if len(entries) > 0 {
		writeTOC(pdf, width, pkg.Company, entries)
	}
	for _, report := range pkg.Reports {
		if starts != nil {
			*starts = append(*starts, pdf.PageCount()+1)
		}
		pdf.SetHeaderFunc(reportHeader(pdf, width, pkg.Company, report.Result))
		pdf.AddPage()
		if err := renderReportTables(pdf, width, report.Result); err != nil {
			return err
		}
	}
	if strings.TrimSpace(pkg.EndNotes) != "" {
		writeNotes(pdf, width, "End Notes", pkg.EndNotes)
	}
	if pdf.PageCount() == 0 {
		pdf.SetHeaderFunc(func() {})
		pdf.AddPage()
	}
	return nil
}

func writeCover(pdf *fpdf.Fpdf, width float64, pkg ReportPackage) {
	pdf.SetHeaderFunc(func() {})
	pdf.AddPage()
	pdf.SetAutoPageBreak(true, 15)
	defer pdf.SetAutoPageBreak(false, 0)
	_, pageHeight := pdf.GetPageSize()
	top := pageHeight * 0.32
	pdf.SetY(top)
	if len(pkg.Logo) > 0 {
		cfg, format, err := image.DecodeConfig(bytes.NewReader(pkg.Logo))
		if err == nil && cfg.Width > 0 && cfg.Height > 0 {
			height := pkg.LogoHeight
			if height <= 0 {
				height = 24
			}
			logoWidth := height * float64(cfg.Width) / float64(cfg.Height)
			if logoWidth > width*0.5 {
				logoWidth = width * 0.5
				height = logoWidth * float64(cfg.Height) / float64(cfg.Width)
			}
			if pdf.RegisterImageOptionsReader("package-logo", fpdf.ImageOptions{ImageType: format}, bytes.NewReader(pkg.Logo)) != nil {
				pdf.ImageOptions("package-logo", width/2+11-logoWidth/2, pdf.GetY(), logoWidth, height, false, fpdf.ImageOptions{ImageType: format}, 0, "")
				pdf.Ln(height + 12)
			}
		}
	}
	pdf.SetFont("Go", "B", 12)
	pdf.SetTextColor(107, 114, 128)
	pdf.CellFormat(width, 8, strings.ToUpper(pkg.Company), "", 1, "C", false, 0, "")
	pdf.SetTextColor(31, 41, 55)
	pdf.SetFont("Go", "B", 26)
	pdf.MultiCell(width, 12, pkg.Title, "", "C", false)
	if strings.TrimSpace(pkg.Subtitle) != "" {
		pdf.SetFont("Go", "", 14)
		pdf.SetTextColor(75, 85, 99)
		pdf.MultiCell(width, 8, pkg.Subtitle, "", "C", false)
	}
	pdf.Ln(6)
	pdf.SetDrawColor(209, 213, 219)
	pdf.SetLineWidth(0.6)
	pdf.Line(width/2+11-21, pdf.GetY(), width/2+11+21, pdf.GetY())
	pdf.Ln(10)
	pdf.SetFont("Go", "", 12)
	pdf.SetTextColor(55, 65, 81)
	pdf.CellFormat(width, 7, pkg.Period, "", 1, "C", false, 0, "")
	if strings.TrimSpace(pkg.Comparison) != "" {
		pdf.SetFont("Go", "", 10)
		pdf.SetTextColor(107, 114, 128)
		pdf.CellFormat(width, 7, "Compared to "+pkg.Comparison, "", 1, "C", false, 0, "")
	}
}

func writeNotes(pdf *fpdf.Fpdf, width float64, heading, text string) {
	pdf.SetHeaderFunc(func() {})
	pdf.AddPage()
	pdf.SetAutoPageBreak(true, 15)
	defer pdf.SetAutoPageBreak(false, 0)
	pdf.SetFont("Go", "B", 16)
	pdf.CellFormat(width, 10, heading, "", 1, "", false, 0, "")
	pdf.SetFont("Go", "", 11)
	pdf.MultiCell(width, 6, text, "", "", false)
}

func writeTOC(pdf *fpdf.Fpdf, width float64, company string, entries []tocEntry) {
	pdf.SetHeaderFunc(func() {})
	pdf.AddPage()
	pdf.SetAutoPageBreak(true, 15)
	defer pdf.SetAutoPageBreak(false, 0)
	pdf.SetFont("Go", "B", 18)
	pdf.CellFormat(width, 12, "Table of Contents", "", 1, "", false, 0, "")
	pdf.SetFont("Go", "", 10)
	pdf.SetTextColor(75, 85, 99)
	pdf.CellFormat(width, 6, company, "", 1, "", false, 0, "")
	pdf.SetTextColor(31, 41, 55)
	pdf.Ln(4)
	for i, entry := range entries {
		pdf.SetFont("Go", "", 11)
		pdf.CellFormat(10, 8, fmt.Sprintf("%d.", i+1), "", 0, "", false, 0, "")
		pdf.CellFormat(width-25, 8, entry.Label, "", 0, "", false, 0, "")
		pdf.CellFormat(15, 8, fmt.Sprint(entry.Page), "", 1, "R", false, 0, "")
		pdf.SetDrawColor(229, 231, 235)
		pdf.Line(11, pdf.GetY(), 11+width, pdf.GetY())
		pdf.Ln(1)
	}
}

func newReportPDF() (*fpdf.Fpdf, float64) {
	pdf := fpdf.New("P", "mm", "Letter", "")
	pdf.AddUTF8FontFromBytes("Go", "", goregular.TTF)
	pdf.AddUTF8FontFromBytes("Go", "B", gobold.TTF)
	pdf.AddUTF8FontFromBytes("Go", "I", goitalic.TTF)
	pdf.SetMargins(11, 10, 11)
	pdf.SetAutoPageBreak(false, 0)
	pageWidth, _ := pdf.GetPageSize()
	return pdf, pageWidth - 22
}

func reportTitle(report Result) string {
	switch report.Key {
	case "bank-reconciliation":
		return "Bank Reconciliation"
	case "reports.ar-aging", "reports.ap-aging":
		title := "AR Aging"
		if report.Key == "reports.ap-aging" {
			title = "AP Aging"
		}
		if report.Parameters.View == "detail" {
			title += " Detail"
		}
		return title
	case "reports.form-1099":
		return "1099 Summary"
	case "reports.contact-statement":
		return "Contact Statement"
	case "reports.transactions":
		return "Transactions"
	case "reports.sales-tax":
		if isSalesTaxPrintDetail(report) {
			if report.Parameters.Bucket == "collected" {
				return "Sales Tax — Tax collected"
			}
			return "Sales Tax — Tax paid"
		}
	case "payroll.reports.register":
		return "Payroll Register"
	}
	return Label(report.Key)
}

func reportHeader(pdf *fpdf.Fpdf, width float64, company string, report Result) func() {
	generated := reportGeneratedLabel(report, time.Now())
	return func() {
		pdf.SetTextColor(31, 41, 55)
		pdf.SetFont("Go", "B", 18)
		title := reportTitle(report)
		period := printPeriod(report)
		subtitle := company
		if strings.HasPrefix(report.Key, "report-groups.") && report.Currency != "" {
			subtitle += " · " + report.Currency
		}
		if report.Key == "payroll.reports.register" {
			title, subtitle = company, title
		}
		if period != "" && report.Key != "reports.form-1099" {
			subtitle += " · " + period
		}
		pdf.MultiCell(width*.72, 8, title, "", "L", false)
		pdf.SetFont("Go", "", 11)
		pdf.SetTextColor(75, 85, 99)
		pdf.MultiCell(width*.72, 5, subtitle, "", "L", false)
		pdf.SetFont("Go", "", 9)
		pdf.SetTextColor(107, 114, 128)
		if report.Key == "reports.contact-statement" && len(report.Tables) > 0 {
			pdf.MultiCell(width*.72, 4, report.Tables[0].Label, "", "L", false)
		}
		for _, line := range report.PrintMeta {
			pdf.MultiCell(width*.72, 4, line, "", "L", false)
		}
		if report.Key == "reports.form-1099" {
			pdf.MultiCell(width*.72, 5, period, "", "L", false)
			if len(report.Tables) > 0 {
				threshold := reportAmount(report.Tables[0].Totals["threshold_cents"])
				pdf.MultiCell(width*.72, 5, "Reporting threshold: $"+DocumentMoney(int64(threshold)), "", "L", false)
			}
		}
		if report.Key != "payroll.reports.register" {
			x, y := pdf.GetXY()
			pdf.SetXY(11+width*.72, 10)
			pdf.MultiCell(width*.28, 4, "Generated\n"+generated, "", "R", false)
			pdf.SetXY(x, y)
		}
		pdf.Ln(3)
	}
}

func reportGeneratedLabel(report Result, now time.Time) string {
	generated := report.generated
	if generated.IsZero() {
		// Unbound Laravel reports (including report groups) use the app
		// timezone from config/app.php, regardless of the host timezone.
		generated = now.UTC()
	}
	return generated.Format("2006-01-02 15:04")
}

func renderReportTables(pdf *fpdf.Fpdf, width float64, report Result) error {
	_, pageHeight := pdf.GetPageSize()
	for _, table := range reportPrintTables(report) {
		if len(table.Columns) == 0 {
			continue
		}
		renderReportTable(pdf, width, pageHeight-10, report, table)
		pdf.Ln(4)
	}
	return pdf.Error()
}

func renderReportTable(pdf *fpdf.Fpdf, width, bottom float64, report Result, table Table) {
	widths := reportColumnWidths(width, report.Key, table.Columns)
	combinedStatement := strings.HasPrefix(report.Key, "report-groups.") && report.Key != "report-groups.trial-balance"
	lineHeight, fontSize := 4.2, 9.5
	if len(table.Columns) >= 8 {
		lineHeight, fontSize = 3.8, 8
	}
	headers := make([]string, len(table.Columns))
	showHeader := false
	for i, column := range table.Columns {
		headers[i] = strings.ToUpper(column.Label)
		showHeader = showHeader || headers[i] != ""
	}
	spansColumns := func(style string) bool {
		switch style {
		case "section", "subsection", "empty", "group", "warning":
			return true
		}
		return false
	}
	indent := func(style string) float64 {
		if combinedStatement {
			switch style {
			case "subsection", "detail", "italic":
				return 3
			case "nested":
				return 7
			}
		}
		return 0
	}
	draw := func(lines [][]string, start, count int, style string, negative []bool) {
		pdf.SetTextColor(31, 41, 55)
		x, y := pdf.GetXY()
		switch style {
		case "heading":
			pdf.SetFillColor(243, 244, 246)
		case "section":
			pdf.SetFillColor(238, 242, 255)
		default:
			pdf.SetFillColor(249, 250, 251)
		}
		if style == "heading" || style == "section" || style == "total" || style == "subtotal" || style == "footer" {
			pdf.Rect(x, y, width, float64(count)*lineHeight, "F")
		}
		if spansColumns(style) {
			switch style {
			case "subsection", "group", "empty":
				pdf.SetTextColor(75, 85, 99)
			case "warning":
				pdf.SetTextColor(185, 28, 28)
			}
			for line := start; line < start+count; line++ {
				pdf.SetX(x + indent(style))
				pdf.CellFormat(width-indent(style), lineHeight, lines[0][line], "", 1, "L", false, 0, "")
			}
		} else {
			for line := start; line < start+count; line++ {
				for i, column := range lines {
					value, align := "", "L"
					if reportNumeric(table.Columns[i]) || combinedStatement && i == 0 &&
						(style == "subtotal" || style == "total" || style == "footer") {
						align = "R"
					}
					if line < len(column) {
						value = column[line]
					}
					if len(negative) > i && negative[i] {
						pdf.SetTextColor(185, 28, 28)
					} else if table.Columns[i].Key == "prior" {
						pdf.SetTextColor(107, 114, 128)
					} else {
						pdf.SetTextColor(31, 41, 55)
					}
					pointSize, _ := pdf.GetFontSize()
					if style != "heading" && reportNumeric(table.Columns[i]) {
						available := widths[i] - 2*pdf.GetCellMargin()
						if textWidth := pdf.GetStringWidth(value); textWidth > available && available > 0 {
							pdf.SetFontSize(pointSize * available / textWidth)
						}
					}
					cellWidth := widths[i]
					if i == 0 {
						pdf.SetX(x + indent(style))
						cellWidth -= indent(style)
					}
					pdf.CellFormat(cellWidth, lineHeight, value, "", 0, align, false, 0, "")
					pdf.SetFontSize(pointSize)
				}
				pdf.Ln(lineHeight)
			}
		}
		pdf.SetDrawColor(229, 231, 235)
		pdf.SetLineWidth(.2)
		pdf.Line(x, pdf.GetY(), x+width, pdf.GetY())
	}
	wrap := func(values []string, style string) ([][]string, int) {
		lines := make([][]string, len(widths))
		height := 1
		for i, value := range values {
			columnWidth := widths[i]
			if spansColumns(style) {
				if i > 0 {
					break
				}
				columnWidth = width
			}
			if i == 0 {
				columnWidth -= indent(style)
			}
			if style != "heading" && reportNumeric(table.Columns[i]) {
				// An amount has to remain readable as one complete number.
				lines[i] = []string{value}
			} else {
				lines[i] = pdf.SplitText(value, columnWidth)
			}
			height = max(height, len(lines[i]))
		}
		if len(lines[0]) == 0 && spansColumns(style) {
			lines[0] = []string{""}
		}
		return lines, height
	}
	pdf.SetFont("Go", "B", fontSize)
	headerLines, headerHeight := wrap(headers, "heading")
	drawHeader := func() {
		pdf.SetFont("Go", "B", fontSize)
		if table.Label != "" {
			pdf.SetTextColor(31, 41, 55)
			pdf.CellFormat(width, 6, table.Label, "", 1, "L", false, 0, "")
		}
		if showHeader {
			draw(headerLines, 0, headerHeight, "heading", nil)
		}
	}
	if pdf.GetY()+6+float64(headerHeight+2)*lineHeight > bottom {
		pdf.AddPage()
	}
	drawHeader()
	drawRow := func(values map[string]any, style string) {
		valuesText := make([]string, len(table.Columns))
		negatives := make([]bool, len(table.Columns))
		symbol := ""
		if report.Key == "payroll.reports.register" {
			symbol = "$"
		}
		font := ""
		switch style {
		case "total", "subtotal", "section", "subsection", "footer":
			font = "B"
		case "group", "italic":
			font = "I"
		}
		for i, column := range table.Columns {
			value := exportCell(column.Type, values[column.Key])
			switch v := value.(type) {
			case nil:
			case exportAmount:
				hideZero := (column.Key == "debit" || column.Key == "credit") &&
					(report.Key == "reports.transactions" || report.Key == "reports.contact-statement")
				if v == 0 && style != "total" && style != "subtotal" && (strings.HasSuffix(report.Key, "trial-balance") || hideZero) {
					continue
				}
				valuesText[i] = pdfReportMoney(v, report.Parameters, symbol)
				negatives[i] = v < 0 && column.Key != "prior" &&
					(report.Parameters.NegativeStyle == "red" ||
						report.Key == "report-groups.cash-flow" && (style == "detail" || style == "nested" || style == "total") ||
						report.Key == "report-groups.income-statement" && style == "total")
			case bool:
				if v {
					valuesText[i] = "Yes"
				} else {
					valuesText[i] = "No"
				}
			case float64:
				valuesText[i] = strconv.FormatFloat(v, 'f', -1, 64)
				if strings.HasSuffix(column.Key, "_pct") {
					valuesText[i] = fmt.Sprintf("%.1f%%", v)
				}
			default:
				valuesText[i] = fmt.Sprint(v)
				if column.Key == "status" || column.Key == "type" && strings.HasSuffix(report.Key, "trial-balance") {
					valuesText[i] = metricLabel(valuesText[i])
				}
			}
		}
		if style == "section" {
			valuesText[0] = strings.ToUpper(valuesText[0])
		} else if !combinedStatement {
			switch style {
			case "subsection", "detail":
				valuesText[0] = "  " + valuesText[0]
			case "subtotal", "nested":
				valuesText[0] = "     " + valuesText[0]
			}
		}
		pdf.SetFont("Go", font, fontSize)
		lines, height := wrap(valuesText, style)
		for start := 0; start < height; {
			fit := int((bottom - pdf.GetY()) / lineHeight)
			// Keep section headings and their first line on the same page.
			minFit := 1
			if style == "section" || style == "subsection" || style == "group" {
				minFit = height + 1
			}
			if fit < minFit || (start == 0 && height > fit && float64(height)*lineHeight < bottom-50) {
				pdf.AddPage()
				drawHeader()
				pdf.SetFont("Go", font, fontSize)
				fit = int((bottom - pdf.GetY()) / lineHeight)
			}
			count := min(height-start, fit)
			draw(lines, start, count, style, negatives)
			start += count
		}
	}
	for _, row := range table.Rows {
		drawRow(row.Values, row.pdfStyle)
	}
	if len(table.Rows) == 0 && report.Key != "payroll.reports.register" {
		message := "No matching records."
		switch report.Key {
		case "reports.trial-balance":
			message = "No activity through this date."
		case "reports.ar-aging", "reports.open-invoices":
			message = "No open invoices as of this date."
		case "reports.ap-aging", "reports.open-bills":
			message = "No open bills as of this date."
		case "reports.form-1099":
			message = fmt.Sprintf("No 1099-tracked vendors with payments in %d.", report.Parameters.Year)
		case "reports.transactions":
			message = "No transactions match these filters."
		case "bank-reconciliation":
			message = "Nothing cleared on this side."
		}
		drawRow(map[string]any{table.Columns[0].Key: message}, "empty")
	}
	for _, col := range table.Columns {
		if table.Totals[col.Key] != nil {
			if len(table.Rows) > 0 || report.Key != "reports.ar-aging" && report.Key != "reports.ap-aging" {
				totals := make(map[string]any, len(table.Totals)+1)
				for k, v := range table.Totals {
					totals[k] = v
				}
				if totals[table.Columns[0].Key] == nil {
					totals[table.Columns[0].Key] = "Totals"
				}
				drawRow(totals, "total")
			}
			break
		}
	}
}

func reportNumeric(column Column) bool {
	return column.Type == Cents || column.Type == Integer || column.Type == Decimal
}

func reportColumnWidths(width float64, key string, columns []Column) []float64 {
	weights := make([]float64, len(columns))
	total := 0.0
	for i, col := range columns {
		weight := 1.15
		switch {
		case col.Key == "name" && (key == "reports.ar-aging" || key == "reports.ap-aging"):
			weight = 4
		case col.Key == "name" || col.Key == "label" || col.Key == "memo" || col.Key == "document" || col.Key == "account":
			weight = 2.15
		case col.Type == Date:
			weight = 1.48
		case col.Type == Cents:
			weight = 1.18
		case col.Key == "days_overdue":
			weight = 1.16
		case col.Type == Integer || col.Key == "code":
			weight = .75
		}
		weights[i], total = weight, total+weight
	}
	for i := range weights {
		weights[i] *= width / total
	}
	return weights
}

func printPeriod(report Result) string {
	p := report.Parameters
	period := ""
	switch {
	case p.AsOf != "":
		period = p.AsOf
		if report.Key != "bank-reconciliation" {
			period = "as of " + period
		}
	case report.Key == "reports.form-1099" && p.Year != 0:
		return "Calendar year: " + strconv.Itoa(p.Year)
	case p.Start != "":
		separator := " to "
		if report.Key == "payroll.reports.register" {
			separator = " – "
		}
		period = p.Start + separator + p.End
	}
	if p.Prior != nil {
		comparison := p.Prior.AsOf
		if comparison == "" {
			comparison = p.Prior.Start + " to " + p.Prior.End
		}
		period += " · compared to " + comparison
	}
	if p.NumberUnits == "thousands" {
		period += " · $ in thousands"
	}
	return strings.TrimPrefix(period, " · ")
}

func isSalesTaxPrintDetail(report Result) bool {
	return report.Parameters.Agency != 0 && report.Parameters.Bucket != "" &&
		len(report.Tables) == 1 && report.Tables[0].Key == "lines"
}
