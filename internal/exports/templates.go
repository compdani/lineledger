// Package exports owns the downloadable CSV shapes the app offers. The setup,
// accounts, lists and migration screens all download blank import templates;
// Laravel builds them from the same importer column definitions it validates
// against, so the headers here are byte-for-byte the ones the importers accept.
package exports

import (
	"strings"

	"github.com/compdani/lineledger/internal/quickbooks"
)

// Template is one CSV download.
type Template struct {
	Filename    string
	ContentType string
	Body        []byte
}

// ChartOfAccountsTemplate is ChartOfAccountsTemplateController: the blank
// chart import template with Laravel's two example rows.
func ChartOfAccountsTemplate() Template {
	return Template{
		Filename:    "chart-of-accounts-import-template.csv",
		ContentType: "text/csv; charset=UTF-8",
		Body: csvBytes(
			[]string{"code", "name", "subtype", "parent_code", "description"},
			[][]string{
				{"6110", "Vehicle Expenses", "expense", "", ""},
				{"4200", "Consulting Revenue", "income", "", ""},
			},
		),
	}
}

// ListTemplates are the settings-list imports Laravel exposes.
var ListTemplates = []string{"items", "item-categories"}

// ListTemplate is ListImportTemplateController.
func ListTemplate(list string) (Template, bool) {
	switch list {
	case "items":
		return Template{
			Filename:    "items-import-template.csv",
			ContentType: "text/csv; charset=UTF-8",
			Body: csvBytes(
				[]string{
					"sku", "name", "description", "type", "item_category",
					"is_inventory", "income_account_code", "expense_account_code",
					"inventory_asset_account_code", "cogs_account_code",
					"default_price", "default_tax_code", "reorder_point",
				},
				[][]string{
					{"WIDGET-001", "Widget", "Standard widget", "inventory", "Hardware", "yes", "4000", "", "1400", "5000", "49.99", "TAX", "10"},
					{"SVC-CONSULT", "Consulting hour", "Hourly consulting", "service", "Services", "no", "4100", "", "", "", "150.00", "", ""},
				},
			),
		}, true
	case "item-categories":
		return Template{
			Filename:    "item-categories-import-template.csv",
			ContentType: "text/csv; charset=UTF-8",
			Body: csvBytes(
				[]string{"name", "parent_name", "is_active"},
				[][]string{
					{"Caskets", "", "yes"},
					{"Wood Caskets", "Caskets", "yes"},
				},
			),
		}, true
	default:
		return Template{}, false
	}
}

// MigrationTemplate is MigrationTemplateController. The QuickBooks step files
// are the checked-in copies of the importer templates.
func MigrationTemplate(step string) (Template, bool) {
	filename, content, ok := quickbooks.DownloadTemplate(step)
	if !ok {
		return Template{}, false
	}
	return Template{Filename: filename, ContentType: "text/csv; charset=UTF-8", Body: content}, true
}

// MigrationSteps is the controller's step allowlist, in route order.
var MigrationSteps = []string{
	"chart_of_accounts",
	"customers",
	"vendors",
	"items",
	"open_invoices",
	"open_bills",
	"general_ledger",
	"inventory_opening_balance",
	"fixed_assets",
	"trial_balance",
}

// csvBytes renders rows the way PHP's fputcsv does: field-quote only when a
// cell contains the delimiter, an enclosure, a backslash, whitespace or a line
// break, double any enclosure, and finish every record with a line feed.
func csvBytes(headers []string, rows [][]string) []byte {
	var out strings.Builder
	writeCSVRow(&out, headers)
	for _, row := range rows {
		writeCSVRow(&out, row)
	}
	return []byte(out.String())
}

func writeCSVRow(out *strings.Builder, row []string) {
	for i, field := range row {
		if i > 0 {
			out.WriteByte(',')
		}
		out.WriteString(csvField(field))
	}
	out.WriteByte('\n')
}

func csvField(value string) string {
	if value == "" {
		return ""
	}
	if !strings.ContainsAny(value, ",\"\\ \n\r\t") {
		return value
	}
	return `"` + strings.ReplaceAll(value, `"`, `""`) + `"`
}
