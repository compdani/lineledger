package reporting

import (
	"context"
	"strconv"
	"strings"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/ledger"
)

func ContactList(receivable bool) Builder {
	return func(ctx context.Context, app core.App, tenant *access.AuthorizedTenant, p Parameters) ([]Table, error) {
		company := tenant.Company.Id
		controls, err := controlBalances(ctx, app, company, "9999-12-31", receivable)
		if err != nil {
			return nil, err
		}
		balances := make(map[int64]ledger.Cents, len(controls))
		for _, control := range controls {
			balances[control.ID] = control.Balance
		}
		role := "is_vendor"
		if receivable {
			role = "is_customer"
		}
		params := dbx.Params{"company": company}
		filter := "c.company = {:company} AND c.deleted_at = '' AND c." + role + " = TRUE"
		if !p.Inactive {
			filter += " AND c.is_active = TRUE"
		}
		if p.Search != "" {
			params["search"] = "%" + p.Search + "%"
			filter += " AND (c.display_name LIKE {:search} OR c.company_name LIKE {:search} OR c.email LIKE {:search})"
		}
		var contacts []struct {
			ID       int64  `db:"public_id"`
			Name     string `db:"display_name"`
			Company  string `db:"company_name"`
			Email    string `db:"email"`
			Phone    string `db:"phone"`
			Line1    string `db:"billing_line1"`
			Line2    string `db:"billing_line2"`
			City     string `db:"billing_city"`
			Region   string `db:"billing_region"`
			Postal   string `db:"billing_postal_code"`
			Country  string `db:"billing_country"`
			Terms    string `db:"terms"`
			Currency string `db:"currency_code"`
		}
		err = app.DB().NewQuery(`
			SELECT c.public_id, c.display_name, c.company_name, c.email, c.phone,
				c.billing_line1, c.billing_line2, c.billing_city, c.billing_region, c.billing_postal_code, c.billing_country,
				COALESCE(terms.name, '') AS terms, c.currency_code
			FROM contacts c
			LEFT JOIN payment_terms terms ON terms.id = c.default_terms AND terms.company = c.company
			WHERE ` + filter + ` ORDER BY c.display_name, c.public_id`).Bind(params).WithContext(ctx).All(&contacts)
		if err != nil {
			return nil, err
		}
		table := newTable("contacts", Column{"name", "Name", Text}, Column{"company", "Company", Text},
			Column{"email", "Email", Text}, Column{"phone", "Phone", Text}, Column{"address", "Billing Address", Text},
			Column{"terms", "Terms", Text}, Column{"currency", "Currency", Text}, Column{"balance", "Open Balance", Cents})
		var total ledger.Cents
		for _, contact := range contacts {
			var address []string
			for _, value := range []string{contact.Line1, contact.Line2, contact.City, contact.Region, contact.Postal, contact.Country} {
				if value != "" {
					address = append(address, value)
				}
			}
			currency := contact.Currency
			if currency == "" {
				currency = tenant.Company.GetString("currency_code")
			}
			balance := balances[contact.ID]
			total, err = total.Add(balance)
			if err != nil {
				return nil, err
			}
			table.Rows = append(table.Rows, Row{Values: map[string]any{
				"id": contact.ID, "name": contact.Name, "company": contact.Company, "email": contact.Email, "phone": contact.Phone,
				"address": strings.Join(address, ", "), "terms": contact.Terms, "currency": currency, "balance": balance,
			}, Drills: map[string]Drill{"name": companyDrill(tenant.Company.GetString("slug"), "/contacts/"+strconv.FormatInt(contact.ID, 10), nil)}})
		}
		sortReportRows(table.Rows, p.Sort, p.Direction, "name")
		table.Totals = map[string]any{"balance": total}
		return []Table{table}, nil
	}
}
