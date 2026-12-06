package mcp

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/ledger"
	"github.com/compdani/lineledger/internal/reporting"
)

func salesReport(ctx context.Context, app core.App, tenant *access.AuthorizedTenant, args arguments) (string, error) {
	period, label, err := reportPeriod(tenant.Company, args)
	if err != nil {
		return "", err
	}
	group, dimension, unassigned := "contact", "customer", "Unassigned customer"
	switch strings.ToLower(args.text("group_by")) {
	case "item":
		group, dimension, unassigned = "item", "item", "Unassigned item"
	case "rep":
		group, dimension, unassigned = "sales_rep", "sales rep", "Unassigned sales rep"
	}
	tables, err := reporting.SalesSummary(group)(ctx, app, tenant, reporting.Parameters{Period: period})
	if err != nil {
		return "", err
	}
	table := tables[0]
	out := []string{fmt.Sprintf("Sales by %s for %s.", dimension, label),
		"Total sales: " + money(tenant.Company, amount(table.Totals, "amount_cents")) + "."}
	if len(table.Rows) == 0 {
		return lines(append(out, "No sales were recorded in this period."))
	}
	limit := args.number("limit", 10)
	if limit < 1 {
		limit = 10
	}
	limit = min(limit, len(table.Rows))
	if limit != 1 {
		dimension += "s"
	}
	out = append(out, fmt.Sprintf("Top %d %s by revenue:", limit, dimension))
	for i, row := range sortedRows(table.Rows, "amount_cents")[:limit] {
		name, _ := row.Values["label"].(string)
		qty, _ := row.Values["qty"].(float64)
		out = append(out, fmt.Sprintf("%d. %s: %s (qty %s)", i+1, display(name, unassigned),
			money(tenant.Company, amount(row.Values, "amount_cents")), reporting.DocumentQuantity(fmt.Sprintf("%.2f", qty))))
	}
	return lines(out)
}

func inventoryStatus(ctx context.Context, app core.App, tenant *access.AuthorizedTenant, args arguments) (string, error) {
	tables, err := reporting.InventoryStockStatus(ctx, app, tenant, reporting.Parameters{})
	if err != nil {
		return "", err
	}
	name := tenant.Company.GetString("name")
	lowOnly := args.boolean("low_only")
	rows := tables[0].Rows
	lowCount := 0
	var items []string
	for _, row := range rows {
		value := row.Values
		below, _ := value["below_reorder"].(bool)
		flag := ""
		if below {
			lowCount++
			flag = " — REORDER"
		} else if lowOnly {
			continue
		}
		item := fmt.Sprint(value["name"])
		if sku, ok := value["sku"].(string); ok && sku != "" {
			item += " [" + sku + "]"
		}
		reorder := "no reorder point"
		if point := value["reorder_point"]; point != nil {
			reorder = fmt.Sprint("reorder at ", point)
		}
		items = append(items, fmt.Sprintf("• %s: %v on hand, %s, unit cost %s%s", item, value["qty_on_hand"], reorder,
			money(tenant.Company, amount(value, "unit_cost_cents")), flag))
	}
	if len(items) == 0 {
		if lowOnly {
			return "No inventory-tracked items are at or below their reorder point for " + name + ".", nil
		}
		return name + " has no inventory-tracked items.", nil
	}
	heading := fmt.Sprintf("Inventory status for %s (%d of %d item(s) at or below reorder point):", name, lowCount, len(rows))
	if lowOnly {
		heading = fmt.Sprintf("Inventory items at or below their reorder point for %s (%d):", name, lowCount)
	}
	out := append([]string{heading, ""}, items...)
	if lowCount == 0 {
		out = append(out, "", "All items are above their reorder point.")
	}
	return lines(out)
}

func salesTax(ctx context.Context, app core.App, tenant *access.AuthorizedTenant, args arguments) (string, error) {
	c := tenant.Company
	period, label, err := reportPeriod(c, args)
	if err != nil {
		return "", err
	}
	tables, err := reporting.SalesTax(ctx, app, tenant, reporting.Parameters{Period: period})
	if err != nil {
		return "", err
	}
	table := tables[0]
	if len(table.Rows) == 0 {
		return "No tax agencies are configured for " + c.GetString("name") + ".", nil
	}
	out := []string{"Company: " + c.GetString("name"), "Period: " + label, "Sales tax by agency (collected / paid / net owed):", ""}
	for _, row := range table.Rows {
		v := row.Values
		out = append(out, fmt.Sprintf("- %s: collected %s, paid %s, net owed %s", v["agency"], money(c, amount(v, "collected")),
			money(c, amount(v, "paid")), money(c, amount(v, "net"))))
	}
	return lines(append(out, "", "Total collected: "+money(c, amount(table.Totals, "collected")),
		"Total paid: "+money(c, amount(table.Totals, "paid")), "Total net owed: "+money(c, amount(table.Totals, "net"))))
}

func form1099(ctx context.Context, app core.App, tenant *access.AuthorizedTenant, args arguments) (string, error) {
	c := tenant.Company
	switch c.GetString("address_country") {
	case "", "US", "USA":
	default:
		return "Form 1099 reporting applies only to US-based companies. This company is not based in the United States, so no 1099 vendor totals are available.", nil
	}
	year := args.number("year", companyToday(c).Year())
	if year < 1 || year > 9999 {
		return "", errInvalidArguments
	}
	start := time.Date(year, time.January, 1, 0, 0, 0, 0, time.UTC)
	end := start.AddDate(1, 0, -1)
	rows, err := reporting.Form1099Calculator(ctx, app, c.Id, start, end)
	if err != nil {
		return "", err
	}
	if len(rows) == 0 {
		return fmt.Sprintf("No vendors are flagged for 1099 tracking, so there are no Form 1099 totals to report for %d.", year), nil
	}
	threshold, published := reporting.Form1099Threshold(year)
	out := []string{fmt.Sprintf("Form 1099-NEC (Box 1) vendor totals for %d (reporting threshold $%s):", year,
		reporting.DocumentMoney(int64(threshold)))}
	if !published {
		out = append(out, fmt.Sprintf("Note: the IRS has not published the %d threshold yet, so this uses the latest published figure.", year))
	}
	out = append(out, "Card and payment-app payments are left out: the card company or app reports them on Form 1099-K.")
	for _, row := range rows {
		marker := "below threshold"
		if row.Meets {
			marker = "meets threshold"
		}
		out = append(out, fmt.Sprintf("- %s: %s (%s)", display(row.Name, "Unnamed vendor"), money(c, row.Total), marker))
	}
	return lines(out)
}

func findContact(ctx context.Context, app core.App, tenant *access.AuthorizedTenant, args arguments) (string, error) {
	name := args.text("name")
	if name == "" {
		return "Please provide a contact name to search for.", errInvalidArguments
	}
	var contacts []*core.Record
	err := app.RecordQuery("contacts").WithContext(ctx).AndWhere(dbx.NewExp(`
		company = {:company} AND COALESCE(deleted_at, '') = '' AND
		(instr(lower(display_name), lower({:query})) > 0 OR instr(lower(company_name), lower({:query})) > 0)
	`, dbx.Params{"company": tenant.Company.Id, "query": name})).OrderBy("display_name", "public_id").Limit(25).All(&contacts)
	if err != nil {
		return "", err
	}
	if len(contacts) == 0 {
		return fmt.Sprintf("No customer or vendor matched %q.", name), nil
	}
	if len(contacts) > 1 {
		out := []string{fmt.Sprintf("Multiple contacts match %q. Please be more specific:", name)}
		for _, contact := range contacts {
			out = append(out, "- "+contactLabel(contact))
		}
		return lines(out)
	}
	c := tenant.Company
	contact := contacts[0]
	period, label, err := reportPeriod(c, args)
	if err != nil {
		return "", err
	}
	out := []string{contactLabel(contact)}
	for _, section := range []struct {
		kind, flag, heading string
	}{
		{"ar", "is_customer", "Receivable"}, {"ap", "is_vendor", "Payable"},
	} {
		isAR := section.kind == "ar"
		balance, err := agingTotalsForContact(ctx, app, tenant, contact, isAR)
		if err != nil {
			return "", err
		}
		out = append(out, strings.ToUpper(section.kind)+" balance: "+money(c, balance))
	}
	for _, section := range []struct {
		kind, flag, heading string
	}{
		{"ar", "is_customer", "Receivable"}, {"ap", "is_vendor", "Payable"},
	} {
		if !contact.GetBool(section.flag) {
			continue
		}
		tables, err := reporting.ContactStatement(ctx, app, tenant, reporting.Parameters{
			Period: period, Contact: int64(contact.GetInt("public_id")), Kind: section.kind,
		})
		if err != nil {
			return "", err
		}
		table := tables[0]
		out = append(out, section.heading+" statement ("+label+")",
			"Opening: "+money(c, amount(table.Totals, "opening"))+" | Closing: "+money(c, amount(table.Totals, "closing")))
		if len(table.Rows) == 0 {
			out = append(out, "No activity in this period.")
			continue
		}
		out = append(out, "Recent activity:")
		for _, row := range table.Rows[max(0, len(table.Rows)-5):] {
			net, err := amount(row.Values, "debit").Sub(amount(row.Values, "credit"))
			if err != nil {
				return "", err
			}
			out = append(out, fmt.Sprintf("- %s %s %s: %s", row.Values["date"], row.Values["type"], row.Values["doc_no"], money(c, net)))
		}
	}
	return lines(out)
}

func contactLabel(contact *core.Record) string {
	name := contact.GetString("display_name")
	if role := contactRoles(contact); role != "" {
		name += " (" + role + ")"
	}
	return name
}

func agingTotalsForContact(ctx context.Context, app core.App, tenant *access.AuthorizedTenant, contact *core.Record, receivable bool) (ledger.Cents, error) {
	tables, err := reporting.Aging(receivable)(ctx, app, tenant, reporting.Parameters{
		Period:  reporting.Period{AsOf: companyToday(tenant.Company).Format(time.DateOnly)},
		Contact: int64(contact.GetInt("public_id")),
	})
	if err != nil {
		return 0, err
	}
	return amount(tables[0].Totals, "total"), nil
}

func listInvoices(ctx context.Context, app core.App, tenant *access.AuthorizedTenant, args arguments) (string, error) {
	status := args.text("status")
	statuses := []string{"draft", "posted", "partial", "paid", "void"}
	if status != "" && !slices.Contains(statuses, status) {
		return fmt.Sprintf("Unknown invoice status %q. Valid statuses are: %s.", status, strings.Join(statuses, ", ")), nil
	}
	if status == "void" {
		status = "voided"
	}
	bind := dbx.Params{"company": tenant.Company.Id, "status": status, "customer": args.text("customer"), "rep": args.text("rep"),
		"limit": min(100, max(1, args.number("limit", 25)))}
	for _, key := range []string{"start", "end"} {
		value := args.text(key)
		if value != "" {
			if _, err := ledger.ParseDateOnly(value); err != nil {
				return "", errInvalidArguments
			}
		}
		bind[key] = value
	}
	var invoices []struct {
		Number   string       `db:"invoice_no"`
		Customer string       `db:"customer"`
		Rep      string       `db:"rep"`
		Date     string       `db:"invoice_date"`
		Status   string       `db:"status"`
		Total    ledger.Cents `db:"total_cents"`
	}
	err := app.DB().NewQuery(`
		SELECT i.invoice_no, i.invoice_date, i.status, i.total_cents,
			COALESCE(c.display_name, '') AS customer, COALESCE(r.display_name, '') AS rep
		FROM invoices i
		LEFT JOIN contacts c ON c.id = i.contact AND c.company = i.company AND c.deleted_at = ''
		LEFT JOIN contacts r ON r.id = i.sales_rep AND r.company = i.company AND r.deleted_at = ''
		WHERE i.company = {:company} AND i.deleted_at = ''
			AND ({:status} = '' OR i.status = {:status})
			AND ({:customer} = '' OR instr(lower(c.display_name), lower({:customer})) > 0)
			AND ({:rep} = '' OR instr(lower(r.display_name), lower({:rep})) > 0)
			AND ({:start} = '' OR i.invoice_date >= {:start})
			AND ({:end} = '' OR i.invoice_date <= {:end})
		ORDER BY i.invoice_date DESC, i.public_id DESC
		LIMIT {:limit}
	`).WithContext(ctx).Bind(bind).All(&invoices)
	if err != nil {
		return "", err
	}
	if len(invoices) == 0 {
		return "No invoices matched the given criteria.", nil
	}
	label := "invoices"
	if len(invoices) == 1 {
		label = "invoice"
	}
	out := []string{fmt.Sprintf("Found %d %s (most recent first). All amounts are in the company's home currency.", len(invoices), label), ""}
	for _, invoice := range invoices {
		out = append(out, fmt.Sprintf("- %s | %s | %s | %s | %s | rep: %s", invoice.Number, display(invoice.Customer, "Unknown customer"),
			invoice.Date, title(invoice.Status), money(tenant.Company, invoice.Total), display(invoice.Rep, "no rep")))
	}
	return lines(out)
}
