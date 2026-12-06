package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/ledger"
	"github.com/compdani/lineledger/internal/reporting"
	"golang.org/x/text/currency"
	"golang.org/x/text/language"
	"golang.org/x/text/message"
)

var errInvalidArguments = errors.New("Invalid tool arguments.")

type toolHandler func(context.Context, core.App, *access.AuthorizedTenant, arguments) (string, error)

type field struct {
	name, kind, description string
}

var periodFields = []field{
	{"period", "string", "Named reporting window: this_month, last_month, this_quarter, last_quarter, this_year, last_year, or ytd (default)."},
	{"start", "string", "Explicit start date (YYYY-MM-DD). Use with end."},
	{"end", "string", "Explicit end date (YYYY-MM-DD). Use with start."},
}
var asOfField = field{"as_of", "string", "As-of date (YYYY-MM-DD). Defaults to today in the company timezone."}
var limitField = field{"limit", "integer", "Maximum rows to show, from 1 to 100. Defaults to 25."}

func readServer(policy *access.Access) server {
	tools := []tool{
		readTool("financial-summary", "Financial summary", "Summarize the company's profit, cash, receivables and payables.", "accounting:read", financialSummary(policy), periodFields...),
		readTool("profit-and-loss", "Profit and loss", "Show income and expenses by account.", "accounting:read", profitAndLoss(policy), periodFields...),
		readTool("balance-sheet", "Balance Sheet", "Show the company's assets, liabilities and equity.", "accounting:read", balanceSheet(policy), asOfField),
		readTool("cash-flow", "Statement of Cash Flows", "Show operating, investing and financing cash flows.", "accounting:read", cashFlow, periodFields...),
		readTool("trial-balance", "Trial balance", "Show fiscal-year trial balance with total debits and credits.", "accounting:read", trialBalance(policy), asOfField),
		readTool("accounts-receivable", "Accounts receivable", "List customers with outstanding receivables.", "sales:read", receivablesPayables(true), limitField),
		readTool("accounts-payable", "Accounts payable", "List vendors with outstanding payables.", "purchases:read", receivablesPayables(false), limitField),
		readTool("account-balance", "Account Balance & Activity", "Look up an account and list its latest ledger activity.", "accounting:read", accountBalance,
			append(slices.Clone(periodFields), field{"account", "string", "Partial account name or exact account code."})...),
		readTool("sales-report", "Sales report", "Rank sales by customer, item or sales rep.", "sales:read", salesReport,
			append(slices.Clone(periodFields), field{"group_by", "string", "Group by customer (default), item or rep."}, field{"limit", "integer", "Maximum rows to show. Defaults to 10."})...),
		readTool("inventory-status", "Inventory status", "Show on-hand quantities and flag items at or below reorder point.", "inventory:read", inventoryStatus,
			field{"low_only", "boolean", "Show only items at or below reorder point."}),
		readTool("find-contact", "Find Contact", "Look up a contact and summarize recent activity.", "sales:read|purchases:read", findContact,
			field{"name", "string", "Partial display or company name."}),
		readTool("list-invoices", "List invoices", "List recent invoices matching the supplied filters.", "sales:read", listInvoices,
			field{"status", "string", "draft, posted, partial, paid or void."}, field{"customer", "string", "Partial customer display name."},
			field{"rep", "string", "Partial sales rep display name."}, periodFields[1], periodFields[2], limitField),
		readTool("sales-tax", "Sales Tax Summary", "Show collected, paid and net sales tax by agency.", "tax:read", salesTax, periodFields...),
		readTool("form1099", "Form 1099 Vendor Totals (US)", "Show reportable 1099-NEC vendor payments.", "purchases:read", form1099,
			field{"year", "integer", "Calendar year. Defaults to the company's current year."}),
		readTool("company-profile", "Company profile", "Read the company's US profile, accounting settings and fiscal calendar.", "accounting:read", companyProfile),
		readTool("chart-of-accounts", "Chart of accounts", "List accounts, API IDs and balances.", "accounting:read", chartOfAccounts),
		readTool("items-catalog", "Items catalog", "List items, API IDs, prices and inventory quantities.", "inventory:read", itemsCatalog),
		readTool("tax-codes", "Tax codes & agencies", "List sales tax codes, agencies and API IDs.", "tax:read", taxCodes),
		readTool("contacts-directory", "Contacts directory", "List customers, vendors and their API IDs.", "sales:read|purchases:read", contactsDirectory),
		readTool("payment-methods", "Payment methods", "List payment methods and API IDs.", "settings:read", paymentMethods),
	}
	sections := map[string][]auth.Section{
		"account-balance-tool":    {auth.SectionAccounting},
		"chart-of-accounts-tool":  {auth.SectionAccounting},
		"company-profile-tool":    {auth.SectionSettings},
		"contacts-directory-tool": {auth.SectionCustomers, auth.SectionVendors},
		"find-contact-tool":       {auth.SectionCustomers, auth.SectionVendors},
		"inventory-status-tool":   {auth.SectionInventory},
		"items-catalog-tool":      {auth.SectionLists, auth.SectionInventory},
		"list-invoices-tool":      {auth.SectionCustomers},
		"payment-methods-tool":    {auth.SectionLists},
		"tax-codes-tool":          {auth.SectionLists, auth.SectionReports},
	}
	for i := range tools {
		tools[i].sections = sections[tools[i].Name]
		if len(tools[i].sections) == 0 {
			tools[i].sections = []auth.Section{auth.SectionReports}
		}
	}
	return server{
		name:         "LineLedger Business Q&A",
		instructions: "Use these read-only tools to answer financial questions about the connected company. Prefer a named period for relative reporting windows. Use the API IDs shown in reference listings in request payloads.",
		tools:        tools,
		policy:       policy,
		resources:    businessResources(tools),
		prompts:      businessPrompts(),
	}
}

func readTool(name, title, description, abilities string, run toolHandler, fields ...field) tool {
	properties := make(map[string]any, len(fields))
	for _, f := range fields {
		properties[f.name] = map[string]string{"type": f.kind, "description": f.description}
	}
	return tool{
		Name: name + "-tool", Title: title, Description: description,
		InputSchema: map[string]any{"type": "object", "properties": properties},
		abilities:   strings.Split(abilities, "|"), run: run,
	}
}

func (a arguments) text(key string) string {
	var s string
	_ = json.Unmarshal(a[key], &s)
	return strings.TrimSpace(s)
}

func (a arguments) number(key string, fallback int) int {
	value := fallback
	_ = json.Unmarshal(a[key], &value)
	return value
}

func (a arguments) boolean(key string) bool {
	var value bool
	_ = json.Unmarshal(a[key], &value)
	return value
}

func companyToday(company *core.Record) time.Time {
	location, err := time.LoadLocation(company.GetString("timezone"))
	if err != nil {
		location = time.UTC
	}
	now := time.Now().In(location)
	return time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
}

func fiscalYearStart(company *core.Record, date time.Time) time.Time {
	month := min(12, max(1, company.GetInt("fiscal_year_start_month")))
	year := date.Year()
	if int(date.Month()) < month {
		year--
	}
	return time.Date(year, time.Month(month), 1, 0, 0, 0, 0, time.UTC)
}

func formattedDate(date time.Time) string {
	return date.Format("Jan 2, 2006")
}

func asOf(company *core.Record, args arguments) (string, error) {
	if date := args.text("as_of"); date != "" {
		if _, err := ledger.ParseDateOnly(date); err != nil {
			return "", errInvalidArguments
		}
		return date, nil
	}
	return companyToday(company).Format(time.DateOnly), nil
}

func reportPeriod(company *core.Record, args arguments) (reporting.Period, string, error) {
	start, end := args.text("start"), args.text("end")
	if start != "" && end != "" {
		from, fromErr := time.Parse(time.DateOnly, start)
		to, toErr := time.Parse(time.DateOnly, end)
		if fromErr != nil || toErr != nil || from.After(to) {
			return reporting.Period{}, "", errInvalidArguments
		}
		return reporting.Period{Start: start, End: end}, formattedDate(from) + " – " + formattedDate(to), nil
	}
	today := companyToday(company)
	from, to, label := fiscalYearStart(company, today), today, "Fiscal year to date"
	month := time.Date(today.Year(), today.Month(), 1, 0, 0, 0, 0, time.UTC)
	quarter := month.AddDate(0, -(int(month.Month())-1)%3, 0)
	switch args.text("period") {
	case "this_month":
		from, label = month, "This month"
	case "last_month":
		from, to, label = month.AddDate(0, -1, 0), month.AddDate(0, 0, -1), "Last month"
	case "this_quarter":
		from, label = quarter, "This quarter"
	case "last_quarter":
		from, to, label = quarter.AddDate(0, -3, 0), quarter.AddDate(0, 0, -1), "Last quarter"
	case "this_year":
		label = "This fiscal year"
	case "last_year":
		from, to, label = from.AddDate(-1, 0, 0), from.AddDate(0, 0, -1), "Last fiscal year"
	}
	return reporting.Period{Start: from.Format(time.DateOnly), End: to.Format(time.DateOnly)}, label, nil
}

func records(app core.App, tenant *access.AuthorizedTenant, collection, extra, order string, limit int, bind dbx.Params) ([]*core.Record, error) {
	col, err := app.FindCollectionByNameOrId(collection)
	if err != nil {
		return nil, err
	}
	filter := "company = {:company}"
	if col.Fields.GetByName("deleted_at") != nil {
		filter += " && deleted_at = ''"
	}
	if extra != "" {
		filter += " && (" + extra + ")"
	}
	if bind == nil {
		bind = dbx.Params{}
	}
	bind["company"] = tenant.Company.Id
	return app.FindRecordsByFilter(collection, filter, order, limit, 0, bind)
}

func money(company *core.Record, cents ledger.Cents) string {
	return moneyInCurrency(company.GetString("currency_code"), cents)
}

var moneyPrinter = message.NewPrinter(language.AmericanEnglish)

func moneyInCurrency(code string, cents ledger.Cents) string {
	if code == "" {
		code = "USD"
	}
	unit, err := currency.ParseISO(code)
	prefix, places := code, 2
	if err == nil {
		prefix = moneyPrinter.Sprintf("%v", currency.Symbol(unit))
		places, _ = currency.Standard.Rounding(unit)
	}
	if prefix == code {
		prefix += "\u00a0"
	}
	value := int64(cents)
	// Round with integer arithmetic for currencies with fewer minor units.
	unitCents := int64(1)
	for i := places; i < 2; i++ {
		unitCents *= 10
	}
	if unitCents > 1 {
		if value < 0 {
			value -= unitCents / 2
		} else {
			value += unitCents / 2
		}
		value = value / unitCents * unitCents
	}
	formatted := reporting.DocumentMoney(value)
	if places == 0 {
		formatted = formatted[:len(formatted)-3]
	} else if places == 1 {
		formatted = formatted[:len(formatted)-1]
	} else if places > 2 {
		formatted += strings.Repeat("0", places-2)
	}
	if cents < 0 {
		return "-" + prefix + strings.TrimPrefix(formatted, "-")
	}
	return prefix + formatted
}

func amount(values map[string]any, field string) ledger.Cents {
	value, _ := values[field].(ledger.Cents)
	return value
}

func recordCents(rec *core.Record, key string) ledger.Cents {
	n, _ := strconv.ParseInt(rec.GetString(key), 10, 64)
	return ledger.Cents(n)
}

func recordID(rec *core.Record) string {
	return rec.GetString("public_id")
}

func display(value, fallback string) string {
	if value == "" {
		return fallback
	}
	return value
}

func english(value string) string {
	return strings.ReplaceAll(value, "_", " ")
}

func lines(result []string) (string, error) {
	return strings.Join(result, "\n"), nil
}

func idNote(id string) string {
	return fmt.Sprintf("The API id is the numeric `%s` to use in /api/v1 payloads.", id)
}
