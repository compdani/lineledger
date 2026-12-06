package web

import (
	"context"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/reporting"
)

// Reuse the existing option scopes without exposing the form-only fields
// (defaults, contact details, item prices) to a reader of reports.
func reportFilterOptions(ctx context.Context, app core.App, company, key string, parameters []string) (map[string][]reporting.FilterOption, error) {
	options := make(map[string][]reporting.FilterOption)
	for _, parameter := range parameters {
		var spec formOption
		switch parameter {
		case "class":
			spec = formClasses
		case "location":
			spec = formLocations
		case "fund":
			spec = formFunds
		case "account":
			spec = formAccounts("", "1 = 1")
			spec.columns = "code || ' — ' || name"
		case "contact":
			filter := "1 = 1"
			switch key {
			case "reports.ar-aging", "reports.sales-by-customer":
				filter = "is_customer = 1"
			case "reports.ap-aging", "reports.purchases-by-vendor", "reports.vendor-activity":
				filter = "is_vendor = 1"
			case "reports.contact-statement":
				filter = "is_customer = 1 OR is_vendor = 1"
			}
			spec = formContacts("", filter)
			spec.columns = "display_name"
		case "item":
			// Inventory stock history has a fixed item on its regular route.
			spec = formItems("income")
			spec.columns = "name"
		case "budget":
			spec = formOption{"budgets", "name || ' (' || fiscal_year || ')'", "deleted_at = ''", "fiscal_year DESC, name COLLATE NOCASE"}
		case "agency":
			spec = formOption{"tax_agencies", "name", "1 = 1", "name COLLATE NOCASE"}
		default:
			continue
		}
		label := spec.columns
		if parameter == "class" || parameter == "location" || parameter == "fund" {
			label = "name"
		}
		rows := []reporting.FilterOption{}
		err := app.DB().NewQuery("SELECT public_id AS id, " + label + " AS label FROM " + spec.table +
			" WHERE company = {:company} AND " + spec.filter + " ORDER BY " + spec.order + ", public_id").
			Bind(dbx.Params{"company": company}).WithContext(ctx).All(&rows)
		if err != nil {
			return nil, err
		}
		options[parameter] = rows
	}
	return options, nil
}
