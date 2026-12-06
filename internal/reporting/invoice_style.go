package reporting

import (
	"strings"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
)

// ApplyInvoiceFormStyle applies the invoice's chosen form style, else the
// company's active default, to a document PDF. A company with no styles keeps
// its invoice-settings output.
func ApplyInvoiceFormStyle(app core.App, company, invoice *core.Record, doc *DocumentPDF) {
	var style *core.Record
	if id := strings.TrimSpace(invoice.GetString("form_style")); id != "" {
		if record, err := app.FindRecordById("form_styles", id); err == nil && record.GetString("company") == company.Id {
			style = record
		}
	}
	if style == nil {
		records, err := app.FindRecordsByFilter("form_styles",
			"company = {:company} && is_default = true && is_active = true", "name", 1, 0,
			dbx.Params{"company": company.Id})
		if err == nil && len(records) > 0 {
			style = records[0]
		}
	}
	if style == nil {
		return
	}
	doc.ApplyFormStyle(style.GetString("layout"), style.GetBool("show_logo"),
		style.GetString("accent_color"), style.GetString("footer_message"))
}
