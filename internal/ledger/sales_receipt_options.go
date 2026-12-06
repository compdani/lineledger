package ledger

import (
	"context"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
)

type SalesReceiptAccountOption struct {
	ID      int64  `db:"public_id" json:"id"`
	Code    string `db:"code" json:"code"`
	Name    string `db:"name" json:"name"`
	Type    string `db:"type" json:"type"`
	Subtype string `db:"subtype" json:"subtype"`
	Active  bool   `db:"is_active" json:"active"`
}

type SalesReceiptContactOption struct {
	ID               int64  `db:"public_id" json:"id"`
	Name             string `db:"display_name" json:"display_name"`
	Active           bool   `db:"is_active" json:"active"`
	DefaultTaxCodeID int64  `db:"default_tax_code_id" json:"default_tax_code_id,omitempty"`
}

type SalesReceiptPaymentOption struct {
	ID     int64  `db:"public_id" json:"id"`
	Name   string `db:"name" json:"name"`
	Active bool   `db:"is_active" json:"is_active"`
}

type SalesReceiptTaxOption struct {
	ID        int64  `db:"public_id" json:"id"`
	Code      string `db:"code" json:"code"`
	Rate      string `db:"rate" json:"rate"`
	Active    bool   `db:"is_active" json:"is_active"`
	AppliesTo string `db:"applies_to" json:"applies_to"`
}

type SalesReceiptItemOption struct {
	ID                        int64  `db:"public_id" json:"id"`
	Name                      string `db:"name" json:"name"`
	Description               string `db:"description" json:"description"`
	IncomeAccountID           int64  `db:"income_account_id" json:"income_account_id"`
	DefaultPriceCents         Cents  `db:"default_price_cents" json:"default_price_cents"`
	DefaultTaxCodeID          int64  `db:"default_tax_code_id" json:"default_tax_code_id"`
	DefaultSecondaryTaxCodeID int64  `db:"default_secondary_tax_code_id" json:"default_secondary_tax_code_id"`
	Active                    bool   `db:"is_active" json:"active"`
}

type SalesReceiptBundleComponent struct {
	BundleID int64  `db:"bundle_id" json:"bundle_id"`
	ItemID   int64  `db:"item_id" json:"item_id"`
	Quantity string `db:"quantity" json:"quantity"`
}

type SalesReceiptOptions struct {
	BundleComponents []SalesReceiptBundleComponent `json:"bundle_components"`
	Accounts         []SalesReceiptAccountOption   `json:"accounts"`
	Customers        []SalesReceiptContactOption   `json:"customers"`
	PaymentMethods   []SalesReceiptPaymentOption   `json:"payment_methods"`
	TaxCodes         []SalesReceiptTaxOption       `json:"tax_codes"`
	Items            []SalesReceiptItemOption      `json:"items"`
	Classes          []SalesReceiptDimensionOption `json:"classes"`
	Locations        []SalesReceiptDimensionOption `json:"locations"`
	Funds            []SalesReceiptDimensionOption `json:"funds"`
	Today            DateOnly                      `json:"today"`
	NextNumber       string                        `json:"next_number"`
}

// SalesReceiptDimensionOption is one active reporting-dimension choice.
type SalesReceiptDimensionOption struct {
	ID   int64  `db:"id" json:"id"`
	Name string `db:"name" json:"name"`
}

// LoadSalesReceiptOptions projects the read-only choices available to staff
// who can sell for the already-authorized company.
func LoadSalesReceiptOptions(ctx context.Context, app core.App, company *core.Record) (SalesReceiptOptions, error) {
	options := SalesReceiptOptions{
		Accounts: []SalesReceiptAccountOption{}, Customers: []SalesReceiptContactOption{},
		PaymentMethods: []SalesReceiptPaymentOption{}, TaxCodes: []SalesReceiptTaxOption{},
		Items: []SalesReceiptItemOption{}, BundleComponents: []SalesReceiptBundleComponent{}, Today: companyToday(company, time.Now().UTC()),
	}
	for _, list := range []struct {
		target any
		query  string
	}{
		{&options.Accounts, `SELECT public_id, code, name, type, subtype, is_active FROM accounts
			WHERE company = {:company} AND deleted_at = '' AND (type = 'income' OR subtype IN ('bank', 'undeposited_funds')) ORDER BY code, public_id`},
		{&options.Customers, `SELECT c.public_id, c.display_name, c.is_active, COALESCE(t.public_id, 0) AS default_tax_code_id
			FROM contacts c LEFT JOIN tax_codes t ON t.id = c.default_tax_code AND t.company = c.company
				AND t.is_active AND t.applies_to IN ('', 'both', 'sale_only')
			WHERE c.company = {:company} AND c.deleted_at = '' AND c.is_customer = true ORDER BY c.display_name, c.public_id`},
		{&options.PaymentMethods, `SELECT public_id, name, is_active FROM payment_methods
			WHERE company = {:company} ORDER BY name, public_id`},
		{&options.TaxCodes, `SELECT public_id, code, rate, is_active, applies_to FROM tax_codes
			WHERE company = {:company} AND applies_to IN ('', 'both', 'sale_only') ORDER BY code, public_id`},
		{&options.BundleComponents, `SELECT bundle.public_id AS bundle_id, child.public_id AS item_id, c.quantity
			FROM item_components c
			JOIN items bundle ON bundle.id = c.item AND bundle.company = c.company AND bundle.deleted_at = ''
			JOIN items child ON child.id = c.component_item AND child.company = c.company AND child.deleted_at = ''
			WHERE c.company = {:company} ORDER BY bundle.public_id, c.line_order`},
		{&options.Items, `SELECT i.public_id, i.name, i.description, i.default_price_cents, i.is_active,
			COALESCE(a.public_id, 0) AS income_account_id, COALESCE(t.public_id, 0) AS default_tax_code_id,
			COALESCE(s.public_id, 0) AS default_secondary_tax_code_id
			FROM items i
			LEFT JOIN accounts a ON a.id = i.income_account AND a.company = i.company AND a.deleted_at = ''
			LEFT JOIN tax_codes t ON t.id = i.default_tax_code AND t.company = i.company AND t.is_active AND t.applies_to IN ('', 'both', 'sale_only')
			LEFT JOIN tax_codes s ON s.id = i.default_secondary_tax_code AND s.company = i.company AND s.is_active AND s.applies_to IN ('', 'both', 'sale_only')
			WHERE i.company = {:company} AND i.deleted_at = '' ORDER BY i.name, i.public_id`},
	} {
		if err := app.DB().NewQuery(list.query).Bind(dbx.Params{"company": company.Id}).WithContext(ctx).All(list.target); err != nil {
			return SalesReceiptOptions{}, err
		}
	}
	for _, dimension := range []struct {
		target     any
		collection string
	}{
		{&options.Classes, CollectionClassifications},
		{&options.Locations, CollectionLocations},
		{&options.Funds, CollectionFunds},
	} {
		if err := app.DB().NewQuery(
			"SELECT public_id AS id, name FROM " + dimension.collection +
				" WHERE company = {:company} AND is_active = TRUE ORDER BY name, public_id",
		).Bind(dbx.Params{"company": company.Id}).All(dimension.target); err != nil {
			return SalesReceiptOptions{}, err
		}
	}
	var err error
	options.NextNumber, err = nextSalesReceiptNumber(app, company.Id, true)
	return options, err
}
