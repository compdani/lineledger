package reporting

import (
	"bytes"
	"fmt"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"os"
	"strconv"
	"strings"
	"time"

	"codeberg.org/go-pdf/fpdf"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/companies"
	"golang.org/x/image/font/gofont/gobold"
	"golang.org/x/image/font/gofont/goregular"
)

type DocumentColumn struct {
	Label   string
	Weight  float64
	Numeric bool
}

type documentText struct{ label, value string }

type DocumentPDF struct {
	Title, Number, Date, Currency, Company, RecipientLabel, Recipient string
	Address, CompanyAddress, ShipTo, Notes                            []string
	Columns                                                           []DocumentColumn
	Rows                                                              [][]string
	Cheque, HideZeroQuantity                                          bool
	details, totals                                                   []documentText
	aging                                                             []documentText
	summaryRows                                                       map[int]documentText
	lineKeys                                                          []string
	logo                                                              []byte
	showLogo                                                          bool
	layout                                                            string
	splitHeader                                                       bool
	printHeading, numberLabel                                         string
	stubSections                                                      []payStubSection
	preview                                                           bool
	chequeAmount                                                      int64
	totalCents                                                        int64
	footer, paymentInstructions                                       string
	accent                                                            string
	legalName, phone, email, website, taxNumber                       string
	showCompanyName, showLegalName, showCompanyAddress                bool
	showCompanyPhone, showCompanyEmail, showCompanyWebsite            bool
	showTaxNumber                                                     bool
	showItem, showQuantity, showUnit, showServiceDate, showTax        bool
	ChequeOffsetX, ChequeOffsetY                                      float64
	ChequeDate, ChequeBankName                                        string

	paymentSchedule     []documentScheduleRow
	showPaymentSchedule bool
}

// documentScheduleRow is one invoice milestone printed below the totals.
type documentScheduleRow struct {
	Label, Due, Amount, Status string
}

type documentPDFSettings struct {
	AddressLine1      string `json:"address_line1"`
	AddressLine2      string `json:"address_line2"`
	AddressCity       string `json:"address_city"`
	AddressPostalCode string `json:"address_postal_code"`
	InvoiceLayout     string `json:"invoice_layout"`
	InvoiceSettings   struct {
		ShowLogo            *bool               `json:"show_logo"`
		ShowCompanyName     *bool               `json:"show_company_name"`
		ShowLegalName       *bool               `json:"show_legal_name"`
		ShowCompanyAddress  *bool               `json:"show_company_address"`
		ShowCompanyPhone    *bool               `json:"show_company_phone"`
		ShowCompanyEmail    *bool               `json:"show_company_email"`
		ShowCompanyWebsite  *bool               `json:"show_company_website"`
		ShowTaxNumber       *bool               `json:"show_tax_number"`
		ShowItem            *bool               `json:"show_item_column"`
		ShowQuantity        *bool               `json:"show_qty_column"`
		ShowUnit            *bool               `json:"show_unit_column"`
		ShowTax             *bool               `json:"show_tax_column"`
		ShowServiceDate     bool                `json:"show_service_date_column"`
		HideZeroQuantity    bool                `json:"hide_zero_qty_lines"`
		Footer              string              `json:"footer_message"`
		PaymentInstructions string              `json:"payment_instructions"`
		ShowPaymentSchedule *bool               `json:"show_payment_schedule"`
		StatementColumns    map[string][]string `json:"statement_columns"`
	} `json:"invoice_settings"`
}

func loadDocumentPDFSettings(company *core.Record) documentPDFSettings {
	var settings documentPDFSettings
	_ = company.UnmarshalJSONField("settings", &settings)
	return settings
}

func NewDocumentPDF(company *core.Record, title, number string) DocumentPDF {
	settings := loadDocumentPDFSettings(company)
	view := settings.InvoiceSettings
	doc := DocumentPDF{
		Company: company.GetString("name"), Currency: company.GetString("currency_code"), Title: title, Number: number,
		CompanyAddress: documentAddressLines(settings.AddressLine1, settings.AddressLine2, settings.AddressCity,
			company.GetString("address_region"), settings.AddressPostalCode, company.GetString("address_country")),
		ChequeOffsetX: company.GetFloat("cheque_offset_x"), ChequeOffsetY: company.GetFloat("cheque_offset_y"),
		footer: view.Footer, showItem: defaultDocumentOption(view.ShowItem), showQuantity: defaultDocumentOption(view.ShowQuantity),
		showUnit: defaultDocumentOption(view.ShowUnit), showServiceDate: view.ShowServiceDate, showTax: view.ShowTax != nil && *view.ShowTax,
		legalName: company.GetString("legal_name"), phone: company.GetString("phone"), email: company.GetString("email"),
		website: company.GetString("website"), taxNumber: company.GetString("tax_number"),
		showCompanyName: defaultDocumentOption(view.ShowCompanyName), showLegalName: view.ShowLegalName != nil && *view.ShowLegalName,
		showCompanyAddress: defaultDocumentOption(view.ShowCompanyAddress), showCompanyPhone: defaultDocumentOption(view.ShowCompanyPhone),
		showCompanyEmail:   view.ShowCompanyEmail != nil && *view.ShowCompanyEmail,
		showCompanyWebsite: view.ShowCompanyWebsite != nil && *view.ShowCompanyWebsite,
		showTaxNumber:      defaultDocumentOption(view.ShowTaxNumber),
	}
	if title == "Invoice" {
		doc.layout = settings.InvoiceLayout
		doc.HideZeroQuantity = view.HideZeroQuantity
		doc.paymentInstructions = view.PaymentInstructions
		doc.showPaymentSchedule = defaultDocumentOption(view.ShowPaymentSchedule)
	}
	doc.showLogo = defaultDocumentOption(view.ShowLogo)
	return doc
}

// LoadLogo reads the company's document logo from protected storage at render
// time, falling back to the workspace logo when no document logo is set, like
// Laravel's Company::documentLogoDataUri. It does nothing when the invoice
// settings hide the logo.
func (doc *DocumentPDF) LoadLogo(app core.App, company *core.Record) {
	if !doc.showLogo || app == nil || company == nil {
		return
	}
	kind := companies.BrandingDocumentLogo
	if strings.TrimSpace(company.GetString(kind)) == "" {
		kind = companies.BrandingLogo
	}
	if data, _, err := companies.BrandingLogoBytes(app, company, kind); err == nil && len(data) > 0 {
		doc.logo = data
	}
}

func defaultDocumentOption(option *bool) bool { return option == nil || *option }

func (doc *DocumentPDF) AddDetail(label, value string) {
	if value = strings.TrimSpace(value); value != "" {
		doc.details = append(doc.details, documentText{label, value})
	}
}

func (doc *DocumentPDF) AddTotal(label string, cents int64) {
	if doc.Cheque && label == "Total" {
		doc.chequeAmount = cents
	}
	doc.totalCents = cents
	doc.totals = append(doc.totals, documentText{label, DocumentMoney(cents)})
}

// TotalCents is the most recent total AddTotal recorded, which is the balance
// an invoice or statement email quotes.
func (doc DocumentPDF) TotalCents() int64 { return doc.totalCents }

// ApplyFormStyle applies a sales-form template over the company print settings:
// its layout, logo visibility, accent colour and (when set) footer message.
// Laravel's InvoicePdfRenderer uses the same precedence.
func (doc *DocumentPDF) ApplyFormStyle(layout string, showLogo bool, accentColor, footerMessage string) {
	switch strings.TrimSpace(layout) {
	case "classic", "airy":
		doc.layout = strings.TrimSpace(layout)
	}
	doc.showLogo = showLogo
	accentColor = strings.TrimSpace(accentColor)
	if len(accentColor) == 7 && accentColor[0] == '#' {
		if _, err := strconv.ParseUint(accentColor[1:], 16, 32); err == nil {
			doc.accent = accentColor
		}
	}
	if footerMessage = strings.TrimSpace(footerMessage); footerMessage != "" {
		doc.footer = footerMessage
	}
}

// accentRGB returns the style accent as plain RGB triplets.
func (doc DocumentPDF) accentRGB() (int, int, int, bool) {
	if len(doc.accent) != 7 {
		return 0, 0, 0, false
	}
	value, err := strconv.ParseUint(doc.accent[1:], 16, 32)
	if err != nil {
		return 0, 0, 0, false
	}
	return int(value >> 16 & 0xff), int(value >> 8 & 0xff), int(value & 0xff), true
}

func (doc DocumentPDF) accentTint() (int, int, int, bool) {
	r, g, b, ok := doc.accentRGB()
	if !ok {
		return 0, 0, 0, false
	}
	tint := func(component int) int { return int(float64(component)*0.1 + 255*0.9 + 0.5) }
	return tint(r), tint(g), tint(b), true
}

func (doc *DocumentPDF) addSummaryRow(label, balance string) {
	if doc.summaryRows == nil {
		doc.summaryRows = make(map[int]documentText)
	}
	doc.summaryRows[len(doc.Rows)] = documentText{label, balance}
	doc.Rows = append(doc.Rows, nil)
}

func (doc *DocumentPDF) ConfigureLineColumns() {
	for _, column := range []struct {
		key    string
		column DocumentColumn
		show   bool
	}{
		{"item", DocumentColumn{"Item", 2, false}, doc.showItem},
		{"date", DocumentColumn{"Service Date", 2, false}, doc.showServiceDate},
		{"description", DocumentColumn{"Description", 5, false}, true},
		{"quantity", DocumentColumn{"Qty", 1.5, true}, doc.showQuantity},
		{"unit", DocumentColumn{"Unit Price", 2, true}, doc.showUnit},
		{"tax", DocumentColumn{"Tax", 1.5, false}, doc.showTax},
		{"amount", DocumentColumn{"Amount", 2, true}, true},
	} {
		if column.show {
			doc.Columns = append(doc.Columns, column.column)
			doc.lineKeys = append(doc.lineKeys, column.key)
		}
	}
}

func (doc *DocumentPDF) AddLine(values map[string]string) {
	row := make([]string, 0, len(doc.lineKeys))
	for _, key := range doc.lineKeys {
		row = append(row, values[key])
	}
	doc.Rows = append(doc.Rows, row)
}

func DocumentDate(date string) string {
	if date == "" {
		return ""
	}
	if parsed, err := time.Parse(time.DateOnly, date); err == nil {
		return parsed.Format("1/2/2006")
	}
	return date
}

func DocumentMoney(cents int64) string {
	sign := ""
	dollars, remainder := cents/100, cents%100
	if cents < 0 {
		sign = "-"
		dollars, remainder = -dollars, -remainder
	}
	whole := fmt.Sprint(dollars)
	for i := len(whole) - 3; i > 0; i -= 3 {
		whole = whole[:i] + "," + whole[i:]
	}
	return fmt.Sprintf("%s%s.%02d", sign, whole, remainder)
}

func documentCurrencySymbol(code string) string {
	code = strings.ToUpper(code)
	switch code {
	case "USD", "CAD", "AUD", "NZD", "MXN", "SGD", "HKD":
		return "$"
	case "EUR":
		return "€"
	case "GBP":
		return "£"
	case "JPY", "CNY":
		return "¥"
	case "INR":
		return "₹"
	case "ZAR":
		return "R"
	case "BRL":
		return "R$"
	case "SEK", "NOK", "DKK":
		return "kr"
	default:
		return code
	}
}

func DocumentQuantity(value string) string {
	if strings.Contains(value, ".") {
		return strings.TrimRight(strings.TrimRight(value, "0"), ".")
	}
	return value
}

func DocumentContact(contact *core.Record, prefix string) (string, []string) {
	if contact == nil {
		return "", nil
	}
	return contact.GetString("display_name"), DocumentAddress(contact, prefix)
}

func DocumentAddress(record *core.Record, prefix string) []string {
	if record == nil {
		return nil
	}
	return documentAddressLines(record.GetString(prefix+"_line1"), record.GetString(prefix+"_line2"),
		record.GetString(prefix+"_city"), record.GetString(prefix+"_region"), record.GetString(prefix+"_postal_code"), record.GetString(prefix+"_country"))
}

func documentAddressLines(line1, line2, city, region, postal, country string) []string {
	var lines []string
	if region != "" && city != "" {
		city += ","
	}
	local := strings.Join(strings.Fields(city+" "+region+" "+postal), " ")
	if country == "US" {
		country = ""
	}
	for _, value := range []string{line1, line2, local, country} {
		if value = strings.TrimSpace(value); value != "" {
			lines = append(lines, value)
		}
	}
	return lines
}

func PrintDocumentPDF(out io.Writer, doc DocumentPDF) error {
	if doc.Cheque {
		return printChequeVoucher(out, doc)
	}
	pdf := fpdf.New("P", "mm", "Letter", "")
	pdf.AddUTF8FontFromBytes("Go", "", goregular.TTF)
	pdf.AddUTF8FontFromBytes("Go", "B", gobold.TTF)
	pdf.SetMargins(12, 12, 12)
	pdf.SetAutoPageBreak(true, 12)
	pdf.SetTitle(strings.TrimSpace(doc.Title+" "+doc.Number), true)
	pageWidth, pageHeight := pdf.GetPageSize()
	width := pageWidth - 24
	footerReserve := 0.0
	if doc.layout == "airy" {
		pdf.SetFont("Go", "", 8)
		footerReserve = airyFooterHeight(pdf, width, doc.footer)
		if footerReserve > 0 {
			pdf.SetAutoPageBreak(true, 12+footerReserve)
			pdf.SetFooterFunc(func() {
				pdf.SetAutoPageBreak(false, 0)
				pdf.SetY(-12 - footerReserve)
				pdf.SetFont("Go", "", 8)
				pdf.SetTextColor(75, 85, 99)
				pdf.MultiCell(0, 4, doc.footer, "", "C", false)
				pdf.SetTextColor(17, 24, 39)
				pdf.SetAutoPageBreak(true, 12+footerReserve)
			})
		}
	}
	pdf.AddPage()
	pdf.SetTextColor(28, 40, 54)
	if doc.layout == "pay-statement" {
		printPayStub(pdf, width, pageHeight, doc)
		return pdf.Output(out)
	}
	headerTop := pdf.GetY()
	leftWidth := width
	if doc.splitHeader {
		leftWidth = width*.55 - 4
	}
	if len(doc.logo) != 0 {
		cfg, format, err := image.DecodeConfig(bytes.NewReader(doc.logo))
		if err == nil && (format == "png" || format == "jpeg") {
			img := fpdf.ImageOptions{ImageType: format}
			pdf.RegisterImageOptionsReader("company-logo", img, bytes.NewReader(doc.logo))
			if doc.layout != "airy" {
				imgWidth := min(50, 18*float64(cfg.Width)/float64(cfg.Height))
				imgHeight := imgWidth * float64(cfg.Height) / float64(cfg.Width)
				pdf.ImageOptions("company-logo", 12, pdf.GetY(), imgWidth, imgHeight, true, img, 0, "")
			}
		}
	}
	if doc.layout == "airy" {
		printAiryInvoice(pdf, doc, width, pageHeight, footerReserve)
		return pdf.Output(out)
	}
	if !doc.splitHeader {
		pdf.SetFont("Go", "B", 22)
		pdf.MultiCell(width, 11, strings.TrimSpace(doc.Title+" "+doc.Number), "", "L", false)
	}
	pdf.SetTextColor(28, 40, 54)
	pdf.SetFont("Go", "B", 11)
	if doc.showCompanyName {
		pdf.MultiCell(leftWidth, 5, doc.Company, "", "L", false)
	}
	pdf.SetFont("Go", "", 9)
	if doc.showLegalName && strings.TrimSpace(doc.legalName) != "" {
		pdf.MultiCell(leftWidth, 4, doc.legalName, "", "L", false)
	}
	if doc.showCompanyAddress {
		for _, line := range doc.CompanyAddress {
			pdf.MultiCell(leftWidth, 4, line, "", "L", false)
		}
	}
	for _, contact := range []struct {
		show  bool
		value string
	}{
		{doc.showCompanyPhone, doc.phone},
		{doc.showCompanyEmail, doc.email},
		{doc.showCompanyWebsite, doc.website},
	} {
		if contact.show && strings.TrimSpace(contact.value) != "" {
			pdf.MultiCell(leftWidth, 4, contact.value, "", "L", false)
		}
	}
	if doc.showTaxNumber && strings.TrimSpace(doc.taxNumber) != "" {
		pdf.MultiCell(leftWidth, 4, "Tax No. "+doc.taxNumber, "", "L", false)
	}
	if doc.splitHeader {
		companyBottom := pdf.GetY()
		rightX, rightWidth := 12+width*.55, width*.45
		heading := doc.printHeading
		if heading == "" {
			heading = strings.ToUpper(doc.Title)
		}
		pdf.SetXY(rightX, headerTop)
		pdf.SetFont("Go", "B", 19)
		if r, g, b, ok := doc.accentRGB(); ok {
			pdf.SetTextColor(r, g, b)
		}
		pdf.MultiCell(rightWidth, 8, heading, "", "L", false)
		pdf.SetTextColor(28, 40, 54)
		pdf.SetFont("Go", "", 9)
		metadata := make([]documentText, 0, len(doc.details)+2)
		if doc.Date != "" {
			metadata = append(metadata, documentText{"Date", doc.Date})
		}
		if doc.Number != "" {
			label := doc.numberLabel
			if label == "" {
				label = doc.Title + " #"
			}
			metadata = append(metadata, documentText{label, doc.Number})
		}
		metadata = append(metadata, doc.details...)
		labelWidth := rightWidth * .48
		for _, detail := range metadata {
			pdf.SetX(rightX)
			pdf.SetFillColor(243, 244, 246)
			if r, g, b, ok := doc.accentTint(); ok {
				pdf.SetFillColor(r, g, b)
			}
			pdf.CellFormat(labelWidth, 5, detail.label, "", 0, "L", true, 0, "")
			pdf.MultiCell(rightWidth-labelWidth, 5, detail.value, "", "L", false)
		}
		pdf.SetY(max(companyBottom, pdf.GetY()) + 7)
	} else {
		pdf.Ln(5)
		if doc.Date != "" {
			pdf.MultiCell(width, 5, "Date  "+doc.Date, "", "L", false)
		}
		for _, detail := range doc.details {
			pdf.MultiCell(width, 5, detail.label+"  "+detail.value, "", "L", false)
		}
		pdf.Ln(3)
	}
	printDocumentParties(pdf, width, doc)
	printDocumentTable(pdf, width, pageHeight-12, doc)
	pdf.Ln(4)
	printStatementAging(pdf, width, doc.aging)
	printDocumentTotals(pdf, width, doc)
	printPaymentSchedule(pdf, width, doc)
	for _, note := range doc.Notes {
		pdf.Ln(3)
		pdf.MultiCell(width, 5, note, "", "L", false)
	}
	for _, text := range []string{doc.paymentInstructions, doc.footer} {
		if text != "" {
			pdf.Ln(4)
			pdf.MultiCell(width, 5, text, "", "L", false)
		}
	}
	return pdf.Output(out)
}

func printDocumentParties(pdf *fpdf.Fpdf, width float64, doc DocumentPDF) {
	top, bottom := pdf.GetY(), pdf.GetY()
	for i, block := range []struct {
		label, name string
		lines       []string
	}{
		{doc.RecipientLabel, doc.Recipient, doc.Address},
		{"Ship To", "", doc.ShipTo},
	} {
		if block.name == "" && len(block.lines) == 0 {
			continue
		}
		x, boxWidth := 12.0, width
		if doc.splitHeader {
			boxWidth = width * .48
			x += float64(i) * width * .52
			pdf.SetXY(x, top)
		}
		pdf.SetFont("Go", "B", 10)
		pdf.MultiCell(boxWidth, 5, block.label, "", "L", false)
		pdf.SetFont("Go", "", 9)
		for _, line := range append([]string{block.name}, block.lines...) {
			if line != "" {
				pdf.SetX(x)
				pdf.MultiCell(boxWidth, 4.5, line, "", "L", false)
			}
		}
		bottom = max(bottom, pdf.GetY()+3)
		if !doc.splitHeader {
			pdf.Ln(3)
		}
	}
	pdf.SetY(bottom)
}

func printDocumentTotals(pdf *fpdf.Fpdf, width float64, doc DocumentPDF) {
	for index, total := range doc.totals {
		if total.label == "Total Due" && len(doc.aging) > 0 {
			continue // The statement presents this total in its aging table.
		}
		style := ""
		if index == len(doc.totals)-1 {
			style = "B"
			if r, g, b, ok := doc.accentRGB(); ok {
				pdf.SetDrawColor(r, g, b)
				pdf.SetLineWidth(0.5)
				pdf.Line(width*.72+1, pdf.GetY(), width-1, pdf.GetY())
			}
		}
		pdf.SetFont("Go", style, 10)
		pdf.CellFormat(width*.72, 6, total.label, "", 0, "R", false, 0, "")
		value := total.value
		if total.label == "Total" || total.label == "Balance Due" {
			value = documentCurrencySymbol(doc.Currency) + value
		}
		pdf.CellFormat(width*.28, 6, value, "", 1, "R", false, 0, "")
	}
	pdf.SetDrawColor(0, 0, 0)
	pdf.SetLineWidth(0.2)
}

func printStatementAging(pdf *fpdf.Fpdf, width float64, aging []documentText) {
	if len(aging) == 0 {
		return
	}
	_, height := pdf.GetPageSize()
	if pdf.GetY()+16 > height-12 {
		pdf.AddPage()
	}
	columnWidth := width / float64(len(aging))
	pdf.SetFillColor(232, 237, 244)
	pdf.SetFont("Go", "B", 8.5)
	for _, bucket := range aging {
		pdf.CellFormat(columnWidth, 6, bucket.label, "", 0, "R", true, 0, "")
	}
	pdf.Ln(6)
	pdf.SetFont("Go", "", 9)
	for _, bucket := range aging {
		pdf.CellFormat(columnWidth, 6, bucket.value, "", 0, "R", false, 0, "")
	}
	pdf.Ln(6)
}

func printDocumentTable(pdf *fpdf.Fpdf, width, bottom float64, doc DocumentPDF) {
	columns := doc.Columns
	if len(columns) == 0 || len(doc.Rows) == 0 {
		return
	}
	var totalWeight float64
	for _, column := range columns {
		totalWeight += column.Weight
	}
	widths, headers := make([]float64, len(columns)), make([]string, len(columns))
	for i, column := range columns {
		widths[i] = width * column.Weight / totalWeight
		headers[i] = column.Label
	}
	const lineHeight = 4.5
	wrap := func(cells []string) ([][]string, int) {
		wrapped, count := make([][]string, len(columns)), 1
		for i, cell := range cells {
			wrapped[i] = pdf.SplitText(cell, widths[i]-2)
			count = max(count, len(wrapped[i]))
		}
		return wrapped, count
	}
	draw := func(cells [][]string, row int, header bool) {
		for i, column := range columns {
			value, align := "", "L"
			if row < len(cells[i]) {
				value = cells[i][row]
			}
			if column.Numeric {
				align = "R"
			}
			pdf.CellFormat(widths[i], lineHeight, value, "", 0, align, header, 0, "")
		}
		pdf.Ln(lineHeight)
	}
	header := func() {
		pdf.SetFont("Go", "B", 8.5)
		if r, g, b, ok := doc.accentTint(); ok {
			pdf.SetFillColor(r, g, b)
		} else {
			pdf.SetFillColor(232, 237, 244)
		}
		wrapped, count := wrap(headers)
		if pdf.GetY()+lineHeight*float64(count+1) > bottom {
			pdf.AddPage()
		}
		for i := range count {
			draw(wrapped, i, true)
		}
		pdf.SetFont("Go", "", 9)
	}
	header()
	for index, row := range doc.Rows {
		if summary, ok := doc.summaryRows[index]; ok {
			if pdf.GetY()+lineHeight > bottom {
				pdf.AddPage()
				header()
			}
			amountWidth := widths[len(widths)-1]
			pdf.SetFont("Go", "B", 9)
			pdf.CellFormat(width-amountWidth, lineHeight, summary.label, "", 0, "L", false, 0, "")
			pdf.CellFormat(amountWidth, lineHeight, summary.value, "", 1, "R", false, 0, "")
			pdf.SetFont("Go", "", 9)
			continue
		}
		wrapped, count := wrap(row)
		for i := range count {
			if pdf.GetY()+lineHeight > bottom {
				pdf.AddPage()
				header()
			}
			draw(wrapped, i, false)
		}
	}
}

func chequeWords(cents int64) string {
	units := [...]string{"", "One", "Two", "Three", "Four", "Five", "Six", "Seven", "Eight", "Nine", "Ten", "Eleven", "Twelve", "Thirteen", "Fourteen", "Fifteen", "Sixteen", "Seventeen", "Eighteen", "Nineteen"}
	tens := [...]string{"", "", "Twenty", "Thirty", "Forty", "Fifty", "Sixty", "Seventy", "Eighty", "Ninety"}
	scales := [...]string{"", " Thousand", " Million", " Billion", " Trillion"}
	var words []string
	dollars := cents / 100
	for index := 0; dollars > 0; index++ {
		n := dollars % 1000
		dollars /= 1000
		if n == 0 {
			continue
		}
		var part []string
		if n >= 100 {
			part = append(part, units[n/100]+" Hundred")
			n %= 100
		}
		if n >= 20 {
			part = append(part, strings.TrimRight(tens[n/10]+"-"+units[n%10], "-"))
		} else if n != 0 {
			part = append(part, units[n])
		}
		words = append([]string{strings.Join(part, " ") + scales[index]}, words...)
	}
	if len(words) == 0 {
		words = append(words, "Zero")
	}
	return fmt.Sprintf("%s and %02d/100", strings.Join(words, " "), cents%100)
}

// Cheque stock geometry mirrors Laravel's app/Services/Printing/ChequePdfRenderer.php
// and config/cheque.php. Coordinates are points, top-left origin, and every
// y is a text baseline. The renderer places text with TCPDF's precise mode, so
// the numbers land on Intuit's pre-printed fields.
const (
	chequeDateDigitPitch     = 11.142
	chequeAmountRightEdge    = 568.0
	chequeVoucherBandPitch   = 252.0
	chequeVoucherLineHeight  = 18.0
	chequeVoucherMaxLines    = 10
	chequeAddressFontSize    = 9.0
	chequeAddressLineHeight  = 9.0
	chequeAddressMaxLines    = 4
	chequeFontBody           = 10.02
	chequeFontPayee          = 9.0
	chequeFontLabel          = 7.98
	chequeFontSubscript      = 6.0
	chequeDetailAccountWidth = 186.0
	chequeDetailDescWidth    = 266.0
	chequeSummaryAcctWidth   = 104.0
	chequeSummaryDescWidth   = 213.0
	chequeVoucherDescX       = 234.0
	chequeAmountWordStars    = 5
)

// ChequeStockOffsetX/Y are the operator's global printer drift in points,
// Laravel's config('cheque.offset_x'/'offset_y'). A company's own calibration
// replaces them, as it does in ChequePdfRenderer.
var (
	ChequeStockOffsetX = chequeEnvFloat("CHEQUE_OFFSET_X")
	ChequeStockOffsetY = chequeEnvFloat("CHEQUE_OFFSET_Y")

	// ChequeDrawStaticLabels is Laravel's config('cheque.draw_static_labels'):
	// false leaves DATE, MEMO and the date-comb legend to the pre-printed stock.
	ChequeDrawStaticLabels = chequeEnvBool("CHEQUE_DRAW_STATIC_LABELS", true)

	// ChequeDateCombFormat orders the eight comb digits using Y, m and d, like
	// Laravel's config('cheque.date_comb_format'). US stock reads YYYYMMDD.
	ChequeDateCombFormat = "Ymd"
)

type chequePoint struct{ x, y float64 }

var chequeFieldPoints = map[string]chequePoint{
	"cheque_date_first_digit":  {495.0, 82.32},
	"cheque_amount_words":      {72.0, 117.3},
	"cheque_amount_numeric":    {487.98, 117.3},
	"cheque_payee":             {72.0, 158.52},
	"cheque_payee_address":     {72.0, 167.52},
	"cheque_memo_label":        {19.98, 208.74},
	"cheque_memo":              {72.0, 208.74},
	"voucher_payee":            {60.0, 283.32},
	"voucher_date":             {432.0, 283.32},
	"voucher_detail_first_row": {43.98, 301.32},
	"voucher_summary_account":  {36.0, 493.32},
	"voucher_summary_desc":     {144.0, 493.32},
	"date_label_offset":        {-31.98, 0.42},
	"date_subscript_x_offset":  {1.02, 9.9},
}

func chequeEnvFloat(name string) float64 {
	value, err := strconv.ParseFloat(strings.TrimSpace(os.Getenv(name)), 64)
	if err != nil {
		return 0
	}
	return value
}

func chequeEnvBool(name string, fallback bool) bool {
	value := strings.ToLower(strings.TrimSpace(os.Getenv(name)))
	switch value {
	case "":
		return fallback
	case "0", "false", "no", "off":
		return false
	default:
		return true
	}
}

// chequeWinAnsi encodes text for the standard Helvetica font the cheque stock
// uses. TCPDF does the same transcode; the middle dot in an account label is
// the WinAnsi byte 0xB7, exactly as Intuit prints it.
func chequeWinAnsi(text string) string {
	var out strings.Builder
	for _, r := range text {
		switch r {
		case '·':
			out.WriteByte(0xB7)
		case '—':
			out.WriteByte(0x97)
		case '–':
			out.WriteByte(0x96)
		case '‘':
			out.WriteByte(0x91)
		case '’':
			out.WriteByte(0x92)
		case '“':
			out.WriteByte(0x93)
		case '”':
			out.WriteByte(0x94)
		case '…':
			out.WriteByte(0x85)
		case '€':
			out.WriteByte(0x80)
		case '×':
			out.WriteByte('x')
		case '÷':
			out.WriteByte('/')
		case '\t', '\n', '\r':
			out.WriteByte(' ')
		default:
			if r >= 32 && r <= 255 {
				out.WriteByte(byte(r))
			} else {
				out.WriteByte('?')
			}
		}
	}
	return out.String()
}

func chequeDate(iso string) (time.Time, bool) {
	parsed, err := time.Parse(time.DateOnly, strings.TrimSpace(iso))
	return parsed, err == nil
}

func chequeComb(date time.Time) string {
	format := ChequeDateCombFormat
	if strings.TrimSpace(format) == "" {
		format = "Ymd"
	}
	layout := strings.NewReplacer("Y", "2006", "m", "01", "d", "02").Replace(format)
	return date.Format(layout)
}

func chequeCombLegend() string {
	format := ChequeDateCombFormat
	if strings.TrimSpace(format) == "" {
		format = "Ymd"
	}
	var letters strings.Builder
	for _, r := range format {
		switch r {
		case 'Y':
			letters.WriteString("YYYY")
		case 'm':
			letters.WriteString("MM")
		case 'd':
			letters.WriteString("DD")
		default:
			letters.WriteRune(r)
		}
	}
	return strings.Join(strings.Split(letters.String(), ""), "    ")
}

type chequeVoucherLine struct{ account, description, amount string }

// chequeVoucherLines adapts the shared document rows to Laravel's three stub
// columns. A bill payment carries four columns (bill, date, memo, amount); a
// cheque and a payroll stub carry account, description, amount.
func chequeVoucherLines(doc DocumentPDF) []chequeVoucherLine {
	lines := make([]chequeVoucherLine, 0, len(doc.Rows))
	for _, row := range doc.Rows {
		switch len(row) {
		case 0:
			continue
		case 1:
			lines = append(lines, chequeVoucherLine{account: row[0]})
		case 2:
			lines = append(lines, chequeVoucherLine{account: row[0], description: row[1]})
		case 3:
			lines = append(lines, chequeVoucherLine{account: row[0], description: row[1], amount: row[2]})
		default:
			// Bill payment: Document, Date, Description, Amount Applied.
			lines = append(lines, chequeVoucherLine{account: row[0], description: row[2], amount: row[3]})
		}
	}
	return lines
}

func chequeBankName(doc DocumentPDF) string {
	if strings.TrimSpace(doc.ChequeBankName) != "" {
		return doc.ChequeBankName
	}
	for _, detail := range doc.details {
		if detail.label == "Bank Account" || detail.label == "Paid From" {
			return detail.value
		}
	}
	return ""
}

func chequeMemo(doc DocumentPDF) string {
	if len(doc.Notes) > 0 {
		return doc.Notes[0]
	}
	return ""
}

// printChequeVoucher renders Laravel's voucher cheque: cheque on top and two
// identical stubs 252 pt below, in points on Letter stock.
func printChequeVoucher(out io.Writer, doc DocumentPDF) error {
	pdf := fpdf.New("P", "pt", "Letter", "")
	pdf.SetMargins(0, 0, 0)
	pdf.SetAutoPageBreak(false, 0)
	pdf.SetTitle(strings.TrimSpace("Cheque "+doc.Number), true)
	pdf.AddPage()

	ox, oy := doc.ChequeOffsetX, doc.ChequeOffsetY
	if ox == 0 && oy == 0 {
		ox, oy = ChequeStockOffsetX, ChequeStockOffsetY
	}

	place := func(x, baseline float64, text string, alignRight bool, size float64) {
		text = chequeWinAnsi(text)
		if text == "" {
			return
		}
		pdf.SetFont("Helvetica", "", size)
		if alignRight {
			x -= pdf.GetStringWidth(text)
		}
		pdf.Text(x+ox, baseline+oy, text)
	}
	fit := func(text string, width, size float64) string {
		if text == "" || width <= 0 {
			return text
		}
		pdf.SetFont("Helvetica", "", size)
		if pdf.GetStringWidth(chequeWinAnsi(text)) <= width {
			return text
		}
		runes := []rune(text)
		for len(runes) > 0 && pdf.GetStringWidth(chequeWinAnsi(string(runes))) > width {
			runes = runes[:len(runes)-1]
		}
		return string(runes)
	}

	date, haveDate := chequeDate(doc.ChequeDate)
	if !haveDate {
		date, haveDate = chequeDate(doc.Date)
	}
	comb, slashed := doc.ChequeDate, doc.Date
	if haveDate {
		comb, slashed = chequeComb(date), date.Format("1/2/2006")
	}
	total := DocumentMoney(doc.chequeAmount)
	payee := doc.Recipient
	memo := chequeMemo(doc)
	bank := chequeBankName(doc)

	// ---------- CHEQUE BAND ----------
	if ChequeDrawStaticLabels {
		field := chequeFieldPoints["cheque_date_first_digit"]
		label := chequeFieldPoints["date_label_offset"]
		place(field.x+label.x, field.y+label.y, "DATE", false, chequeFontLabel)
	}
	if comb != "" {
		first := chequeFieldPoints["cheque_date_first_digit"]
		for i, digit := range comb {
			place(first.x+float64(i)*chequeDateDigitPitch, first.y, string(digit), false, chequeFontBody)
		}
	}
	if ChequeDrawStaticLabels {
		first := chequeFieldPoints["cheque_date_first_digit"]
		legend := chequeFieldPoints["date_subscript_x_offset"]
		place(first.x+legend.x, first.y+legend.y, chequeCombLegend(), false, chequeFontSubscript)
	}

	words := strings.Repeat("*", chequeAmountWordStars) + chequeWords(doc.chequeAmount)
	point := chequeFieldPoints["cheque_amount_words"]
	place(point.x, point.y, words, false, chequeFontBody)
	point = chequeFieldPoints["cheque_amount_numeric"]
	place(point.x, point.y, "**"+total, false, chequeFontBody)

	point = chequeFieldPoints["cheque_payee"]
	place(point.x, point.y, payee, false, chequeFontPayee)

	if len(doc.Address) > 0 {
		address := chequeFieldPoints["cheque_payee_address"]
		for i, line := range doc.Address {
			if i >= chequeAddressMaxLines {
				break
			}
			place(address.x, address.y+float64(i)*chequeAddressLineHeight, line, false, chequeAddressFontSize)
		}
	}

	if ChequeDrawStaticLabels {
		label := chequeFieldPoints["cheque_memo_label"]
		place(label.x, label.y, "MEMO", false, chequeFontLabel)
	}
	if memo != "" {
		point = chequeFieldPoints["cheque_memo"]
		place(point.x, point.y, memo, false, chequeFontLabel)
	}

	// ---------- VOUCHERS (band + band + 252) ----------
	lines := chequeVoucherLines(doc)
	for _, bandOffset := range []float64{0, chequeVoucherBandPitch} {
		point = chequeFieldPoints["voucher_payee"]
		place(point.x, point.y+bandOffset, payee, false, chequeFontBody)
		point = chequeFieldPoints["voucher_date"]
		place(point.x, point.y+bandOffset, slashed, false, chequeFontBody)

		row := chequeFieldPoints["voucher_detail_first_row"]
		descX := chequeVoucherDescX
		rendered := 0
		for _, line := range lines {
			if rendered >= chequeVoucherMaxLines {
				break
			}
			baseline := row.y + float64(rendered)*chequeVoucherLineHeight + bandOffset
			place(row.x, baseline, fit(line.account, chequeDetailAccountWidth, chequeFontBody), false, chequeFontBody)
			place(descX, baseline, fit(line.description, chequeDetailDescWidth, chequeFontBody), false, chequeFontBody)
			place(chequeAmountRightEdge, baseline, line.amount, true, chequeFontBody)
			rendered++
		}

		summary := chequeFieldPoints["voucher_summary_account"]
		place(summary.x, summary.y+bandOffset, fit(bank, chequeSummaryAcctWidth, chequeFontBody), false, chequeFontBody)
		summary = chequeFieldPoints["voucher_summary_desc"]
		place(summary.x, summary.y+bandOffset, fit(memo, chequeSummaryDescWidth, chequeFontBody), false, chequeFontBody)
		place(chequeAmountRightEdge, summary.y+bandOffset, total, true, chequeFontBody)
	}

	return pdf.Output(out)
}

// airyFooterHeight reserves the bottom page margin the footer prints in. The
// message wraps at the page width, so a long or multi-line footer reserves every
// line it will occupy and the line above it never runs into the footer.
func airyFooterHeight(pdf *fpdf.Fpdf, width float64, footer string) float64 {
	if strings.TrimSpace(footer) == "" {
		return 0
	}
	lines := pdf.SplitText(footer, width)
	if len(lines) == 0 {
		return 0
	}
	return float64(len(lines))*4 + 2
}

// printAiryInvoice ports Laravel's pdf/invoices/airy layout: sender top left
// and logo top right, a large INVOICE title, bill-to (and ship-to when the
// customer has one) beside the invoice meta, the shipping fields, a tinted
// ACTIVITY band, a dotted rule, then the customer message and payment
// instructions beside the balance due. The footer is fixed in the bottom page
// margin on every page, and the totals move to a fresh page as one block rather
// than splitting across pages.
func printAiryInvoice(pdf *fpdf.Fpdf, doc DocumentPDF, width, pageHeight, footerReserve float64) {
	pdf.SetSubject("Airy invoice layout", false)
	margin := 12.0
	bottom := pageHeight - margin - footerReserve
	accent := func() (int, int, int) {
		if r, g, b, ok := doc.accentRGB(); ok {
			return r, g, b
		}
		return 28, 40, 54
	}
	drawLogo := func() {
		if len(doc.logo) == 0 {
			return
		}
		cfg, format, err := image.DecodeConfig(bytes.NewReader(doc.logo))
		if err != nil || (format != "png" && format != "jpeg") {
			return
		}
		img := fpdf.ImageOptions{ImageType: format}
		imgWidth := min(50, 18*float64(cfg.Width)/float64(cfg.Height))
		imgHeight := imgWidth * float64(cfg.Height) / float64(cfg.Width)
		pdf.ImageOptions("company-logo", margin+width-imgWidth, margin, imgWidth, imgHeight, true, img, 0, "")
	}
	pdf.SetTextColor(17, 24, 39)
	pdf.SetFont("Go", "", 9)
	y := pdf.GetY()
	headerWidth := width * 0.56
	if doc.showCompanyName {
		pdf.SetFont("Go", "B", 11)
		pdf.MultiCell(headerWidth, 5, doc.Company, "", "L", false)
	}
	pdf.SetFont("Go", "", 9)
	if doc.showLegalName && strings.TrimSpace(doc.legalName) != "" {
		pdf.MultiCell(headerWidth, 4.5, doc.legalName, "", "L", false)
	}
	if doc.showCompanyAddress {
		for _, line := range doc.CompanyAddress {
			pdf.MultiCell(headerWidth, 4.5, line, "", "L", false)
		}
	}
	for _, contact := range []struct {
		show  bool
		value string
	}{
		{doc.showCompanyPhone, doc.phone},
		{doc.showCompanyEmail, doc.email},
		{doc.showCompanyWebsite, doc.website},
	} {
		if contact.show && strings.TrimSpace(contact.value) != "" {
			pdf.MultiCell(headerWidth, 4.5, contact.value, "", "L", false)
		}
	}
	drawLogo()
	if pdf.GetY() < y+20 {
		pdf.SetY(y + 20)
	}
	pdf.Ln(6)
	r, g, b := accent()
	pdf.SetTextColor(r, g, b)
	pdf.SetFont("Go", "B", 26)
	pdf.CellFormat(width, 14, strings.ToUpper(doc.Title), "", 1, "L", false, 0, "")
	pdf.SetTextColor(17, 24, 39)

	// Invoice-to, ship-to (when present), and the invoice meta beside them.
	partyY := pdf.GetY() + 2
	metaLabels := map[string]string{"Customer PO": "P.O. #", "Sales Rep": "Rep"}
	shippingLabels := map[string]bool{"Ship Date": true, "Ship Via": true, "FOB": true, "Tracking Number": true}
	var meta []documentText
	meta = append(meta, documentText{"Invoice no.", doc.Number})
	if doc.Date != "" {
		meta = append(meta, documentText{"Date", doc.Date})
	}
	for _, detail := range doc.details {
		if shippingLabels[detail.label] {
			continue
		}
		switch detail.label {
		case "Payment Method", "Deposit To", "Paid From", "Bank Account", "Vendor Reference", "Reference":
			continue
		}
		label := detail.label
		if mapped, ok := metaLabels[label]; ok {
			label = mapped
		}
		meta = append(meta, documentText{label, detail.value})
	}

	leftWidth, shipWidth, metaWidth := width*0.55, 0.0, width*0.45
	metaX := margin + width - metaWidth
	if len(doc.ShipTo) > 0 {
		leftWidth, shipWidth, metaWidth = width*0.3, width*0.3, width*0.4
		metaX = margin + width - metaWidth
	}

	pdf.SetXY(margin, partyY)
	pdf.SetFont("Go", "B", 8)
	pdf.CellFormat(leftWidth, 5, "INVOICE TO", "", 1, "L", false, 0, "")
	pdf.SetFont("Go", "", 9)
	for _, line := range append([]string{doc.Recipient}, doc.Address...) {
		if strings.TrimSpace(line) == "" {
			continue
		}
		pdf.SetX(margin)
		pdf.MultiCell(leftWidth, 4.5, line, "", "L", false)
	}
	leftEnd := pdf.GetY()

	shipEnd := leftEnd
	if shipWidth > 0 {
		shipX := margin + leftWidth + width*0.04
		pdf.SetXY(shipX, partyY)
		pdf.SetFont("Go", "B", 8)
		pdf.CellFormat(shipWidth, 5, "SHIP TO", "", 1, "L", false, 0, "")
		pdf.SetFont("Go", "", 9)
		for _, line := range doc.ShipTo {
			if strings.TrimSpace(line) == "" {
				continue
			}
			pdf.SetX(shipX)
			pdf.MultiCell(shipWidth, 4.5, line, "", "L", false)
		}
		shipEnd = pdf.GetY()
	}

	pdf.SetXY(metaX, partyY)
	for _, line := range meta {
		pdf.SetX(metaX)
		pdf.CellFormat(metaWidth, 4.5, line.label+"  "+line.value, "", 1, "R", false, 0, "")
	}
	metaEnd := pdf.GetY()
	pdf.SetY(max(leftEnd, max(shipEnd, metaEnd)))
	pdf.Ln(5)

	pdf.SetDrawColor(17, 24, 39)
	pdf.SetLineWidth(0.25)
	pdf.Line(margin, pdf.GetY(), margin+width, pdf.GetY())
	pdf.Ln(6)

	// Shipping fields print as their own band, exactly as the Airy view does.
	shippingDisplay := map[string]string{"FOB": "F.O.B.", "Tracking Number": "Tracking #"}
	var shipping []documentText
	for _, label := range []string{"Ship Date", "Ship Via", "FOB", "Tracking Number"} {
		for _, detail := range doc.details {
			if detail.label == label {
				shown := label
				if mapped, ok := shippingDisplay[label]; ok {
					shown = mapped
				}
				shipping = append(shipping, documentText{shown, detail.value})
				break
			}
		}
	}
	if len(shipping) > 0 {
		columnWidth := width / 4
		pdf.SetFont("Go", "B", 8)
		for _, field := range shipping {
			pdf.CellFormat(columnWidth, 5, field.label, "", 0, "L", false, 0, "")
		}
		pdf.Ln(5)
		pdf.SetFont("Go", "", 9)
		for _, field := range shipping {
			value := field.value
			if value == "" {
				value = "—"
			}
			pdf.CellFormat(columnWidth, 4.5, value, "", 0, "L", false, 0, "")
		}
		pdf.Ln(9)
	}

	// Activity band. The Airy design prints the item name inside the
	// descriptive column rather than as a separate Item column.
	table := doc
	table.Columns = append([]DocumentColumn(nil), doc.Columns...)
	table.Rows = append([][]string(nil), doc.Rows...)
	itemIndex, descriptionIndex := -1, -1
	for i, column := range table.Columns {
		switch column.Label {
		case "Item":
			itemIndex = i
		case "Description":
			descriptionIndex = i
		}
	}
	if itemIndex >= 0 && descriptionIndex >= 0 {
		for i, row := range table.Rows {
			if row == nil || itemIndex >= len(row) || descriptionIndex >= len(row) {
				continue
			}
			rowCopy := append([]string{}, row...)
			item, description := strings.TrimSpace(rowCopy[itemIndex]), rowCopy[descriptionIndex]
			if item != "" {
				if strings.TrimSpace(description) != "" {
					rowCopy[descriptionIndex] = item + "\n" + description
				} else {
					rowCopy[descriptionIndex] = item
				}
			}
			table.Rows[i] = append(append([]string{}, rowCopy[:itemIndex]...), rowCopy[itemIndex+1:]...)
		}
		table.Columns = append(append([]DocumentColumn{}, table.Columns[:itemIndex]...), table.Columns[itemIndex+1:]...)
	}
	for i := range table.Columns {
		if !table.Columns[i].Numeric {
			table.Columns[i].Label = "Activity"
			break
		}
	}
	printDocumentTable(pdf, width, bottom, table)
	pdf.Ln(2)

	totals := airyTotals(doc)
	leftHeight := airyLeftHeight(pdf, doc, width)
	totalsHeight := float64(len(totals))*5.5 + 2
	blockHeight := max(leftHeight, totalsHeight)
	if blockHeight > 0 && pdf.GetY()+5+blockHeight > bottom {
		pdf.AddPage()
		pdf.SetTextColor(17, 24, 39)
	}

	pdf.SetDrawColor(107, 114, 128)
	pdf.SetLineWidth(0.2)
	pdf.SetDashPattern([]float64{0.6, 1.2}, 0)
	pdf.Line(margin, pdf.GetY(), margin+width, pdf.GetY())
	pdf.SetDashPattern([]float64{}, 0)
	pdf.SetDrawColor(0, 0, 0)
	pdf.Ln(5)

	// Message and payment instructions on the left, totals on the right.
	bottomY := pdf.GetY()
	rightX := margin + width*0.52
	rightWidth := width * 0.48
	pdf.SetXY(margin, bottomY)
	for _, note := range doc.Notes {
		pdf.SetFont("Go", "", 8.5)
		pdf.MultiCell(width*0.48, 4, note, "", "L", false)
	}
	if doc.paymentInstructions != "" && doc.TotalCents() > 0 {
		pdf.SetFont("Go", "B", 8)
		pdf.MultiCell(width*0.48, 4.5, "HOW TO PAY", "", "L", false)
		pdf.SetFont("Go", "", 8.5)
		pdf.MultiCell(width*0.48, 4, doc.paymentInstructions, "", "L", false)
	}
	if doc.showTaxNumber && strings.TrimSpace(doc.taxNumber) != "" {
		pdf.SetFont("Go", "", 7)
		pdf.MultiCell(width*0.48, 4, "Tax No. "+doc.taxNumber, "", "L", false)
	}
	leftEnd = pdf.GetY()
	for index, total := range totals {
		pdf.SetXY(rightX, bottomY+float64(index)*5.5)
		pdf.SetFont("Go", "", 9)
		align := "R"
		labelWidth := rightWidth * 0.55
		valueWidth := rightWidth * 0.45
		if index == len(totals)-1 {
			pdf.SetFont("Go", "B", 11)
			pdf.SetTextColor(r, g, b)
			pdf.CellFormat(labelWidth, 7, strings.ToUpper(total.label), "", 0, "L", false, 0, "")
			pdf.CellFormat(valueWidth, 7, doc.Currency+" "+total.value, "", 1, align, false, 0, "")
			pdf.SetTextColor(17, 24, 39)
			continue
		}
		pdf.CellFormat(labelWidth, 5.5, total.label, "", 0, "L", false, 0, "")
		pdf.CellFormat(valueWidth, 5.5, total.value, "", 1, align, false, 0, "")
	}
	if pdf.GetY() < leftEnd {
		pdf.SetY(leftEnd)
	}
	if len(doc.paymentSchedule) > 0 {
		pdf.SetXY(margin, pdf.GetY()+4)
		printPaymentSchedule(pdf, width, doc)
	}
}

// printPaymentSchedule prints an invoice's deposit/progress milestones and
// their derived status when the invoice setting asks for the schedule.
func printPaymentSchedule(pdf *fpdf.Fpdf, width float64, doc DocumentPDF) {
	if !doc.showPaymentSchedule || len(doc.paymentSchedule) == 0 {
		return
	}
	pdf.Ln(4)
	pdf.SetFont("Go", "B", 9)
	pdf.SetFillColor(232, 237, 244)
	labelWidth, dueWidth, amountWidth, statusWidth := width*0.40, width*0.20, width*0.20, width*0.20
	pdf.CellFormat(labelWidth, 6, "Payment Schedule", "", 0, "L", true, 0, "")
	pdf.CellFormat(dueWidth, 6, "Due", "", 0, "L", true, 0, "")
	pdf.CellFormat(amountWidth, 6, "Amount", "", 0, "R", true, 0, "")
	pdf.CellFormat(statusWidth, 6, "Status", "", 0, "R", true, 0, "")
	pdf.Ln(6)
	pdf.SetFont("Go", "", 9)
	for _, row := range doc.paymentSchedule {
		pdf.CellFormat(labelWidth, 5, row.Label, "", 0, "L", false, 0, "")
		pdf.CellFormat(dueWidth, 5, row.Due, "", 0, "L", false, 0, "")
		pdf.CellFormat(amountWidth, 5, row.Amount, "", 0, "R", false, 0, "")
		pdf.CellFormat(statusWidth, 5, row.Status, "", 0, "R", false, 0, "")
		pdf.Ln(5)
	}
}

// airyLeftHeight estimates the message, payment instructions and tax-number
// block so it and the totals move to a new page together.
func airyLeftHeight(pdf *fpdf.Fpdf, doc DocumentPDF, width float64) float64 {
	height := 0.0
	pdf.SetFont("Go", "", 8.5)
	for _, note := range doc.Notes {
		height += float64(max(1, len(pdf.SplitText(note, width*0.48)))) * 4
	}
	if doc.paymentInstructions != "" && doc.TotalCents() > 0 {
		height += 4.5 + float64(max(1, len(pdf.SplitText(doc.paymentInstructions, width*0.48))))*4
	}
	if doc.showTaxNumber && strings.TrimSpace(doc.taxNumber) != "" {
		height += 4
	}
	return height
}

// airyTotals selects Laravel's Airy total rows: the subtotal and tax/discount
// breakdown only when there is one, the total then payments and credits, and
// always the balance due.
func airyTotals(doc DocumentPDF) []documentText {
	var subtotal, discount, total, paid, credits, balance *documentText
	var taxes []documentText
	for i := range doc.totals {
		row := doc.totals[i]
		switch row.label {
		case "Subtotal":
			subtotal = &row
		case "Discount":
			discount = &row
		case "Total":
			total = &row
		case "Amount Paid":
			paid = &row
		case "Reconciled":
			credits = &row
		case "Balance Due":
			balance = &row
		default:
			taxes = append(taxes, row)
		}
	}
	if balance == nil && len(doc.totals) > 0 {
		last := doc.totals[len(doc.totals)-1]
		balance = &last
	}
	var out []documentText
	negative := func(value string) string {
		if strings.HasPrefix(value, "-") {
			return value
		}
		return "-" + value
	}
	if subtotal != nil && (len(taxes) > 0 || discount != nil) {
		out = append(out, *subtotal)
	}
	if discount != nil {
		out = append(out, documentText{"Discount", negative(discount.value)})
	}
	out = append(out, taxes...)
	if total != nil && (len(taxes) > 0 || discount != nil || paid != nil || credits != nil) {
		out = append(out, *total)
	}
	if paid != nil {
		out = append(out, documentText{"Payment", negative(paid.value)})
	}
	if credits != nil {
		out = append(out, documentText{"Credits and adjustments", negative(credits.value)})
	}
	if balance != nil {
		out = append(out, *balance)
	}
	return out
}
