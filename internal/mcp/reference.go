package mcp

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/reporting"
)

func companyProfile(_ context.Context, _ core.App, tenant *access.AuthorizedTenant, _ arguments) (string, error) {
	c := tenant.Company
	today := companyToday(c)
	start := fiscalYearStart(c, today)
	end := start.AddDate(1, 0, -1)
	name := c.GetString("name")
	out := []string{"Company profile for " + name, "", "Identity", "  Name: " + name}
	if legalName := c.GetString("legal_name"); legalName != "" {
		out = append(out, "  Legal name: "+legalName)
	}
	var settings map[string]any
	_ = c.UnmarshalJSONField("settings", &settings)
	value := func(key string) string {
		if field := c.GetString(key); field != "" {
			return field
		}
		field, _ := settings[key].(string)
		return field
	}
	out = append(out,
		"  Organization type: "+display(title(value("organization_type")), "Not specified"),
		"  Legal structure: "+display(title(value("legal_structure")), "—"),
		"  Industry: "+display(title(value("industry")), "—"),
		"", "Location", "  Country: United States",
		"  State: "+display(c.GetString("address_region"), "—"))
	var address []string
	for _, key := range []string{"address_line1", "address_line2", "address_city", "address_postal_code"} {
		if field := value(key); field != "" {
			address = append(address, field)
		}
	}
	out = append(out,
		"  Address: "+display(strings.Join(address, ", "), "—"),
		"  Timezone: "+display(c.GetString("timezone"), "UTC"),
		"", "Currency & accounting", "  Home currency: "+c.GetString("currency_code"),
		"  Multi-currency: "+enabledLabel(c.GetBool("multicurrency_enabled")),
		"  Inventory costing: "+inventoryCostingLabel(value("inventory_costing_method")),
		"", "Fiscal year", fmt.Sprintf("  Starts: %s (month %d)", start.Month(), start.Month()),
		"  Current fiscal year: "+formattedDate(start)+" – "+formattedDate(end),
		"  Today (company time): "+formattedDate(today))
	if lock := c.GetString("lock_date"); lock != "" {
		out = append(out, "  Books locked on/before: "+lock)
	}
	out = append(out, "", "Tax & filing", "  Tax/registration number: "+display(value("tax_number"), "—"))
	if number := value("charity_registration_number"); number != "" {
		out = append(out, "  Charity registration number: "+number)
	}
	switch value("organization_type") {
	case "club", "non_profit", "charity":
		label := "Deferral (default)"
		switch value("contribution_method") {
		case "deferral":
			label = "Deferral method"
		case "restricted_fund":
			label = "Restricted fund method"
		}
		out = append(out, "  Contribution method: "+label)
	}
	out = append(out, "  CRA filing: none (non-Canadian, or an organization type with no CRA return).")
	var enabled []string
	for _, feature := range []string{"employees", "payroll", "inventory", "fixed_assets", "estimates", "sales_orders", "purchase_orders",
		"recurring_invoices", "recurring_bills", "classes", "locations", "funds", "budgets", "membership", "fundraising"} {
		if stored, _ := settings["features_"+feature].(bool); c.GetBool("features_"+feature) || stored {
			enabled = append(enabled, title(feature))
		}
	}
	return lines(append(out, "", "Enabled features: "+display(strings.Join(enabled, ", "), "none")))
}

func enabledLabel(value bool) string {
	if value {
		return "Enabled"
	}
	return "Disabled"
}

func inventoryCostingLabel(value string) string {
	switch value {
	case "", "fifo":
		return "FIFO"
	case "weighted_average":
		return "Weighted average"
	default:
		return title(value)
	}
}

func chartOfAccounts(ctx context.Context, app core.App, tenant *access.AuthorizedTenant, _ arguments) (string, error) {
	accounts, err := records(app, tenant, "accounts", "", "code,public_id", 0, nil)
	if err != nil {
		return "", err
	}
	name := tenant.Company.GetString("name")
	if len(accounts) == 0 {
		return name + " has no chart of accounts.", nil
	}
	today := companyToday(tenant.Company)
	tables, err := reporting.AccountList(ctx, app, tenant, reporting.Parameters{
		Period: reporting.Period{AsOf: today.Format("2006-01-02")}, Inactive: true,
	})
	if err != nil {
		return "", err
	}
	balances := make(map[int64]map[string]any, len(tables[0].Rows))
	for _, row := range tables[0].Rows {
		if id, ok := row.Values["id"].(int64); ok {
			balances[id] = row.Values
		}
	}
	out := []string{fmt.Sprintf("Chart of accounts for %s (balances as of %s, in %s):", name, formattedDate(today), tenant.Company.GetString("currency_code")),
		"Each line reads: code  name  (subtype, flags, API id)  balance. " + idNote("account_id")}
	for _, kind := range []string{"asset", "liability", "equity", "income", "expense"} {
		heading := false
		for _, a := range accounts {
			if a.GetString("type") != kind {
				continue
			}
			if !heading {
				out = append(out, "", title(kind))
				heading = true
			}
			meta := []string{title(a.GetString("subtype"))}
			if a.GetBool("is_system") {
				meta = append(meta, "system")
			}
			if !a.GetBool("is_active") {
				meta = append(meta, "inactive")
			}
			meta = append(meta, "API id "+recordID(a))
			value := balances[int64(a.GetInt("public_id"))]
			out = append(out, fmt.Sprintf("  %s  %s  (%s)  %s", a.GetString("code"), a.GetString("name"),
				strings.Join(meta, ", "), money(tenant.Company, amount(value, "balance"))))
		}
	}
	return lines(out)
}

func itemsCatalog(_ context.Context, app core.App, tenant *access.AuthorizedTenant, _ arguments) (string, error) {
	items, err := records(app, tenant, "items", "", "name,public_id", 0, nil)
	if err != nil {
		return "", err
	}
	name := tenant.Company.GetString("name")
	if len(items) == 0 {
		return name + " has no items.", nil
	}
	out := []string{fmt.Sprintf("Items / products for %s (%d):", name, len(items)), idNote("item_id"), ""}
	for _, item := range items {
		label := item.GetString("name")
		if sku := item.GetString("sku"); sku != "" {
			label += " [" + sku + "]"
		}
		label += ": " + money(tenant.Company, recordCents(item, "default_price_cents"))
		if !item.GetBool("is_active") {
			label += " (inactive)"
		}
		if item.GetBool("track_inventory") {
			label += " — inventory-tracked, " + display(item.GetString("qty_on_hand"), "0") + " on hand"
		}
		out = append(out, "• "+label+" (API id "+recordID(item)+")")
	}
	return lines(out)
}

func contactsDirectory(_ context.Context, app core.App, tenant *access.AuthorizedTenant, _ arguments) (string, error) {
	contacts, err := records(app, tenant, "contacts", "is_customer = true || is_vendor = true", "display_name,public_id", 0, nil)
	if err != nil {
		return "", err
	}
	name := tenant.Company.GetString("name")
	if len(contacts) == 0 {
		return name + " has no customers or vendors yet.", nil
	}
	out := []string{fmt.Sprintf("Customers & vendors for %s (%d):", name, len(contacts)), idNote("contact_id"), ""}
	for _, contact := range contacts {
		label := contact.GetString("display_name") + " — " + contactRoles(contact)
		if email := contact.GetString("email"); email != "" {
			label += " <" + email + ">"
		}
		if !contact.GetBool("is_active") {
			label += " (inactive)"
		}
		out = append(out, "• "+label+" (API id "+recordID(contact)+")")
	}
	return lines(append(out, "", "Use the find-contact tool for a single contact's AR/AP balance and recent activity."))
}

func contactRoles(contact *core.Record) string {
	var roles []string
	if contact.GetBool("is_customer") {
		roles = append(roles, "Customer")
	}
	if contact.GetBool("is_vendor") {
		roles = append(roles, "Vendor")
	}
	if contact.GetBool("is_other_name") {
		roles = append(roles, "Other name")
	}
	return strings.Join(roles, " & ")
}

func paymentMethods(_ context.Context, app core.App, tenant *access.AuthorizedTenant, _ arguments) (string, error) {
	methods, err := records(app, tenant, "payment_methods", "", "name,public_id", 0, nil)
	if err != nil {
		return "", err
	}
	name := tenant.Company.GetString("name")
	if len(methods) == 0 {
		return name + " has no payment methods configured.", nil
	}
	out := []string{fmt.Sprintf("Payment methods for %s (%d):", name, len(methods)), idNote("payment_method_id"), ""}
	for _, method := range methods {
		var flags []string
		if method.GetBool("is_cheque") {
			flags = append(flags, "check")
		}
		if !method.GetBool("is_active") {
			flags = append(flags, "inactive")
		}
		flags = append(flags, "API id "+recordID(method))
		out = append(out, "• "+method.GetString("name")+" ("+strings.Join(flags, ", ")+")")
	}
	return lines(out)
}

func taxCodes(_ context.Context, app core.App, tenant *access.AuthorizedTenant, _ arguments) (string, error) {
	agencies, err := records(app, tenant, "tax_agencies", "", "name,public_id", 0, nil)
	if err != nil {
		return "", err
	}
	name := tenant.Company.GetString("name")
	if len(agencies) == 0 {
		return "No tax agencies or sales tax codes are configured for " + name + ".", nil
	}
	codes, err := records(app, tenant, "tax_codes", "", "code,public_id", 0, nil)
	if err != nil {
		return "", err
	}
	byAgency := make(map[string][]*core.Record, len(agencies))
	for _, code := range codes {
		id := code.GetString("tax_agency")
		byAgency[id] = append(byAgency[id], code)
	}
	out := []string{"Sales tax codes for " + name + ":", idNote("tax_code_id"),
		"Agency lines carry their own id instead — that one is the `agency_id`."}
	for _, agency := range agencies {
		label := agency.GetString("name")
		if reg := agency.GetString("registration_number"); reg != "" {
			label += " (reg. " + reg + ")"
		}
		if !agency.GetBool("is_active") {
			label += " [inactive]"
		}
		out = append(out, "", label+" (API id "+recordID(agency)+")")
		if len(byAgency[agency.Id]) == 0 {
			out = append(out, "  (no tax codes)")
		}
		for _, code := range byAgency[agency.Id] {
			rate, err := strconv.ParseFloat(code.GetString("rate"), 64)
			if err != nil {
				return "", err
			}
			percent := reporting.DocumentQuantity(fmt.Sprintf("%.3f", rate))
			applicability := map[string]string{
				"sale_only": "sales", "purchase_only": "purchases", "both": "sales & purchases",
			}
			flags := []string{display(applicability[code.GetString("applies_to")], "unspecified"), "non-recoverable"}
			if code.GetBool("is_recoverable") {
				flags[1] = "recoverable"
			}
			if !code.GetBool("is_active") {
				flags = append(flags, "inactive")
			}
			flags = append(flags, "API id "+recordID(code))
			out = append(out, fmt.Sprintf("  - %s %s: %s%% (%s)", code.GetString("code"), code.GetString("name"), percent, strings.Join(flags, ", ")))
		}
	}
	return lines(out)
}

func title(value string) string {
	words := strings.Fields(english(value))
	for i, word := range words {
		words[i] = strings.ToUpper(word[:1]) + word[1:]
	}
	return strings.Join(words, " ")
}

func sortedRows(rows []reporting.Row, field string) []reporting.Row {
	sort.SliceStable(rows, func(i, j int) bool {
		return amount(rows[i].Values, field) > amount(rows[j].Values, field)
	})
	return rows
}
