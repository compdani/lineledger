package reporting

import (
	"fmt"
	"strings"
	"time"

	"codeberg.org/go-pdf/fpdf"

	"ganigeorgiev.com/pocketbase/pocketbase/core"

	"github.com/compdani/lineledger/internal/ledger"
)

type payStubSection struct {
	title string
	rows  [][]string
}

// EmployeePayStubDocument builds the shared staff and employee portal PDF.
func EmployeePayStubDocument(_ core.App, company *core.Record, stub ledger.EmployeePayStub) (DocumentPDF, string) {
	doc := NewDocumentPDF(company, "Pay Statement", stub.PayRunNo)
	doc.layout = "pay-statement"
	doc.preview = stub.Status != "posted" && stub.Status != "paid"
	doc.Date = payStubDate(stub.PayDate, "Jan 2, 2006")
	doc.Recipient = stub.EmployeeName
	doc.AddDetail("Employee #", stub.EmployeeNo)
	doc.AddDetail("Job title", stub.JobTitle)
	doc.AddDetail("Period", payStubDate(stub.PeriodStart, "Jan 2")+" – "+payStubDate(stub.PeriodEnd, "Jan 2, 2006"))
	doc.AddDetail("Hours", DocumentQuantity(stub.Hours))
	if stub.HourlyRateCents > 0 {
		doc.AddDetail("Rate", money(stub.HourlyRateCents)+"/hr")
	}

	makeRow := func(label string, current, ytd int64) []string {
		return []string{label, money(current), money(ytd)}
	}
	lineRows := func(items []ledger.EmployeePayStubLine) [][]string {
		var rows [][]string
		for _, row := range items {
			name := row.Name
			if row.TaxableBenefit {
				name += " (taxable benefit)"
			}
			values := makeRow(name, row.CurrentCents, row.YTDCents)
			if row.CurrentCents == 0 && row.CurrentHundredths != 0 {
				values[1] = payStubHours(row.CurrentHundredths)
			}
			if row.YTDCents == 0 && row.YTDHundredths != 0 {
				values[2] = payStubHours(row.YTDHundredths)
			}
			rows = append(rows, values)
		}
		return rows
	}
	earnings := append(lineRows(stub.Lines.Earnings), makeRow("Gross earnings", stub.GrossCents, stub.YTDGrossCents))
	doc.stubSections = append(doc.stubSections, payStubSection{"Earnings", earnings})

	benefits := lineRows(stub.Lines.Benefits)
	if stub.VacationAccruedCents != 0 {
		benefits = append(benefits, []string{"Vacation accrued", money(stub.VacationAccruedCents), ""})
	}
	benefits = append(benefits, lineRows(stub.Lines.Accruals)...)
	if len(benefits) > 0 {
		doc.stubSections = append(doc.stubSections, payStubSection{"Employer-paid benefits & accruals", benefits})
	}
	deductions := append(lineRows(stub.Lines.Deductions), makeRow("Total deductions", stub.EmployeeDeductionsCents, stub.YTDDeductionsCents))
	doc.stubSections = append(doc.stubSections,
		payStubSection{"Deductions", deductions},
		payStubSection{"", [][]string{
			makeRow("Gross", stub.GrossCents, stub.YTDGrossCents),
			makeRow("Deductions", stub.EmployeeDeductionsCents, stub.YTDDeductionsCents),
			makeRow("Net pay", stub.NetPayCents, stub.YTDNetCents),
		}},
	)
	filename := "pay-statement-" + documentFilenameCharacters(stub.PayRunNo) + "-" + fmt.Sprint(stub.ID)
	return doc, filename
}

func payStubDate(date, layout string) string {
	if parsed, err := time.Parse(time.DateOnly, date); err == nil {
		return parsed.Format(layout)
	}
	return date
}

func printPayStub(pdf *fpdf.Fpdf, width, pageHeight float64, doc DocumentPDF) {
	top := pdf.GetY()
	pdf.SetFont("Go", "B", 16)
	pdf.MultiCell(width*.7, 7, doc.Title, "", "L", false)
	pdf.SetFont("Go", "", 10)
	pdf.SetTextColor(102, 102, 102)
	company := doc.Company
	if len(doc.CompanyAddress) > 0 {
		company += " · " + strings.Join(doc.CompanyAddress, ", ")
	}
	pdf.MultiCell(width*.7, 5, company, "", "L", false)
	headerBottom := pdf.GetY()
	if doc.preview {
		pdf.SetXY(12+width*.7, top)
		pdf.SetTextColor(180, 83, 9)
		pdf.MultiCell(width*.3, 5, "PREVIEW — not yet posted", "", "R", false)
		headerBottom = max(headerBottom, pdf.GetY())
	}

	pdf.SetY(headerBottom + 4)
	pdf.SetTextColor(31, 41, 55)
	pdf.SetFont("Go", "B", 11)
	pdf.MultiCell(width*.55, 5, doc.Recipient, "", "L", false)
	pdf.SetFont("Go", "", 9)
	for _, field := range doc.details {
		if field.label == "Employee #" || field.label == "Job title" {
			pdf.MultiCell(width*.55, 4, field.label+" "+field.value, "", "L", false)
		}
	}
	leftBottom := pdf.GetY()
	rightX, rightWidth := 12+width*.55, width*.45
	pdf.SetXY(rightX, headerBottom+4)
	for _, field := range append([]documentText{{"Pay date", doc.Date}, {"Run", doc.Number}}, doc.details...) {
		if field.label != "Employee #" && field.label != "Job title" {
			pdf.SetX(rightX)
			pdf.MultiCell(rightWidth, 4, field.label+" "+field.value, "", "R", false)
		}
	}
	pdf.SetY(max(leftBottom, pdf.GetY()) + 4)
	doc.Columns = []DocumentColumn{{"Description", 6, false}, {"Current", 2, true}, {"YTD", 2, true}}
	bottom := pageHeight - 12
	for _, section := range doc.stubSections {
		if pdf.GetY()+18 > bottom {
			pdf.AddPage()
		}
		if section.title != "" {
			pdf.SetFont("Go", "B", 12)
			pdf.MultiCell(width, 6, section.title, "", "L", false)
		} else {
			doc.Columns[0].Label = ""
		}
		doc.Rows = section.rows
		printDocumentTable(pdf, width, bottom, doc)
		pdf.Ln(4)
	}
	pdf.SetFont("Go", "", 9)
	pdf.SetTextColor(102, 102, 102)
	pdf.MultiCell(width, 4, "Generated by LineLedger.", "", "L", false)
	if doc.preview {
		pdf.MultiCell(width, 4, "This is a preview of a pay run that has not been posted; figures may change.", "", "L", false)
	}
}

func payStubHours(hundredths int64) string {
	return fmt.Sprintf("%.2f hrs", float64(hundredths)/100)
}

func money(cents int64) string {
	return pdfReportMoney(exportAmount(cents), Parameters{}, "$")
}

// documentFilenameCharacters mirrors Laravel's
// preg_replace('/[^A-Za-z0-9_-]/', ”, ...) filename scrub.
func documentFilenameCharacters(value string) string {
	var out strings.Builder
	for _, char := range value {
		if char >= 'A' && char <= 'Z' || char >= 'a' && char <= 'z' || char >= '0' && char <= '9' || char == '_' || char == '-' {
			out.WriteRune(char)
		}
	}
	return out.String()
}
