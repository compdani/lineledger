package web

import (
	"database/sql"
	"errors"
	"net/http"
	"strconv"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"

	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/ledger"
)

type formOption struct {
	table, columns, filter, order string
}

type formOptionPurpose struct {
	section auth.Section
	options map[string]formOption
}

const (
	accountFields         = "public_id AS id, code, name, type, subtype, is_active AS active"
	accountTaxField       = ", COALESCE((SELECT public_id FROM tax_codes WHERE tax_codes.id = accounts.default_tax_code AND tax_codes.company = {:company}), 0) AS default_tax_code_id"
	purchaseAccountFilter = "type IN ('expense', 'asset', 'liability')"
	itemAccountFilter     = "type IN ('asset', 'liability', 'income', 'expense') AND subtype NOT IN ('accounts_receivable', 'accounts_payable', 'undeposited_funds')"
	contactTaxField       = ", COALESCE((SELECT public_id FROM tax_codes WHERE tax_codes.id = contacts.default_tax_code AND tax_codes.company = {:company}), 0) AS default_tax_code_id"
	contactTermsField     = ", COALESCE((SELECT public_id FROM payment_terms WHERE payment_terms.id = contacts.default_terms AND payment_terms.company = {:company}), 0) AS default_terms_id"

	transferAccountFilter = "(subtype IN ('bank', 'credit_card') OR (use_in_transfers = 1 AND subtype NOT IN ('accounts_receivable', 'accounts_payable')))"
)

func formAccounts(fields, filter string) formOption {
	return formOption{"accounts", accountFields + fields, "deleted_at = '' AND is_active = 1 AND (" + filter + ")", "code"}
}

func formContacts(fields, filter string) formOption {
	return formOption{"contacts", "public_id AS id, display_name" + fields, "deleted_at = '' AND is_active = 1 AND (" + filter + ")", "display_name COLLATE NOCASE"}
}

func formTaxCodes(filter string, recoverable bool) formOption {
	fields := "public_id AS id, code, name, rate, applies_to, is_active"
	if recoverable {
		fields += ", is_recoverable"
	}
	return formOption{"tax_codes", fields, "is_active = 1 AND (" + filter + ")", "code"}
}

func formItems(account string) formOption {
	return formOption{"items", `public_id AS id, name, sku, description, is_active, default_price_cents,
		` + itemAccountField(account) + `,
		track_inventory,
		COALESCE((SELECT public_id FROM tax_codes WHERE tax_codes.id = items.default_tax_code AND tax_codes.company = {:company}), 0) AS default_tax_code_id,
		COALESCE((SELECT public_id FROM tax_codes WHERE tax_codes.id = items.default_secondary_tax_code AND tax_codes.company = {:company}), 0) AS default_secondary_tax_code_id`,
		"deleted_at = '' AND is_active = 1", "name COLLATE NOCASE"}
}

func itemAccountField(account string) string {
	field := func(name string) string {
		return "(SELECT public_id FROM accounts WHERE accounts.id = items." + name + "_account AND accounts.company = {:company}) AS " + name + "_account_id"
	}
	if account == "expense" {
		return field("expense") + ", " + field("income")
	}
	return field("income")
}

var (
	formClasses          = formOption{"classifications", "public_id AS id, name, is_active", "is_active = 1", "name COLLATE NOCASE"}
	formLocations        = formOption{"locations", "public_id AS id, name, is_active", "is_active = 1", "name COLLATE NOCASE"}
	formFunds            = formOption{"funds", "public_id AS id, name, is_active, is_default", "is_active = 1", "is_default DESC, name COLLATE NOCASE"}
	formTerms            = formOption{"payment_terms", "public_id AS id, name, days, is_active", "is_active = 1", "days, name COLLATE NOCASE"}
	formMethods          = formOption{"payment_methods", "public_id AS id, name, is_active", "is_active = 1", "name COLLATE NOCASE"}
	formPurchaseTax      = formTaxCodes("applies_to IN ('purchase_only', 'both')", true)
	formSalesTax         = formTaxCodes("applies_to IN ('sale_only', 'both')", false)
	formCurrencies       = formOption{"company_currencies", "currency_code AS code", "is_active = 1 AND is_home = 0", "currency_code"}
	formEmployeeContacts = formContacts(", is_employee, is_active AS active", "is_employee = 1")
)

func salesFormPurpose(salesOrder bool) formOptionPurpose {
	options := map[string]formOption{
		"accounts":  formAccounts(accountTaxField, itemAccountFilter),
		"items":     formItems("income"),
		"tax-codes": formSalesTax, "payment-terms": formTerms,
		"classifications": formClasses, "locations": formLocations,
	}
	if salesOrder {
		options["contacts"] = formContacts(contactTaxField+contactTermsField+", is_customer, is_employee, is_active AS active", "is_customer = 1 OR is_employee = 1")
	} else {
		options["contacts"] = formContacts(contactTaxField+contactTermsField, "is_customer = 1")
	}
	return formOptionPurpose{auth.SectionCustomers, options}
}

func purchaseFormPurpose(terms, payment bool) formOptionPurpose {
	options := map[string]formOption{
		"accounts": formAccounts(accountTaxField, purchaseAccountFilter),
		"items":    formItems("expense"), "tax-codes": formPurchaseTax,
		"classifications": formClasses, "locations": formLocations,
	}
	fields := contactTaxField
	if terms {
		fields += contactTermsField
	}
	if payment {
		fields += ", account_no"
	}
	options["contacts"] = formContacts(fields, "is_vendor = 1")

	if terms {
		options["payment-terms"] = formTerms
	}
	return formOptionPurpose{auth.SectionVendors, options}
}

var formOptionPurposes = map[string]formOptionPurpose{
	"bills":           purchaseFormPurpose(true, true),
	"purchase-orders": purchaseFormPurpose(true, false),
	"vendor-credits":  purchaseFormPurpose(false, false),
	"estimates":       salesFormPurpose(false),
	"sales-orders":    salesFormPurpose(true),
	"cheques": {auth.SectionBanking, map[string]formOption{
		"accounts":  formAccounts(accountTaxField, "1"),
		"contacts":  formContacts(", is_customer, is_vendor, is_employee, is_other_name", "is_customer = 1 OR is_vendor = 1 OR is_employee = 1 OR is_other_name = 1"),
		"tax-codes": formPurchaseTax, "classifications": formClasses, "locations": formLocations,
	}},
	"deposits": {auth.SectionBanking, map[string]formOption{
		"accounts":        formAccounts(", currency_code", "1"),
		"contacts":        formContacts("", "1"),
		"classifications": formClasses, "locations": formLocations,
	}},
	"transfers": {auth.SectionBanking, map[string]formOption{"accounts": formAccounts(", currency_code, use_in_transfers", transferAccountFilter)}},
	"banking":   {auth.SectionBanking, map[string]formOption{"accounts": formAccounts(", currency_code", "subtype IN ('bank', 'credit_card')")}},
	"pay-runs": {auth.SectionPayroll, map[string]formOption{
		"accounts": formAccounts("", "subtype = 'bank'"),
		"contacts": formEmployeeContacts,
	}},
	"payroll-employees": {auth.SectionPayroll, map[string]formOption{"contacts": formEmployeeContacts}},
	"budgets": {auth.SectionReports, map[string]formOption{
		"accounts":        formAccounts("", "type IN ('income', 'expense')"),
		"classifications": formClasses, "locations": formLocations,
	}},

	"inventory-settings": {auth.SectionSettings, map[string]formOption{"accounts": formAccounts("", "subtype IN ('inventory', 'cost_of_goods_sold', 'expense')")}},
	"inventory": {auth.SectionInventory, map[string]formOption{
		"accounts":        formAccounts("", "type = 'expense'"),
		"classifications": formClasses, "locations": formLocations,
	}},
	"expenses": {auth.SectionVendors, map[string]formOption{
		"classifications": formClasses, "locations": formLocations,
	}},
	"journal": {auth.SectionAccounting, map[string]formOption{
		"contacts":        formContacts(", is_customer, is_vendor", "is_customer = 1 OR is_vendor = 1"),
		"tax-codes":       formTaxCodes("1", true),
		"classifications": formClasses, "locations": formLocations, "funds": formFunds,
	}},
	"customers": {auth.SectionCustomers, map[string]formOption{
		"payment-terms": formTerms, "payment-methods": formMethods, "tax-codes": formSalesTax, "currencies": formCurrencies,
	}},
	"chart-of-accounts": {auth.SectionAccounting, map[string]formOption{"tax-codes": formTaxCodes("1", false)}},
	"vendors": {auth.SectionVendors, map[string]formOption{
		"payment-terms": formTerms, "tax-codes": formPurchaseTax, "currencies": formCurrencies,
		"accounts": formAccounts("", "type = 'expense'"),
	}},
}

type formDocument struct {
	table, lines, parent string
}

var formDocuments = map[string]formDocument{
	"pay-runs":        {ledger.CollectionPayRuns, "pay_run_items", "pay_run"},
	"bills":           {ledger.CollectionBills, ledger.CollectionBillLines, "bill"},
	"purchase-orders": {ledger.CollectionPurchaseOrders, ledger.CollectionPurchaseOrderLines, "purchase_order"},
	"vendor-credits":  {ledger.CollectionVendorCredits, ledger.CollectionVendorCreditLines, "vendor_credit"},
	"estimates":       {ledger.CollectionEstimates, ledger.CollectionEstimateLines, "estimate"},
	"sales-orders":    {ledger.CollectionSalesOrders, ledger.CollectionSalesOrderLines, "sales_order"},
	"cheques":         {ledger.CollectionCheques, ledger.CollectionChequeLines, "cheque"},
	"deposits":        {ledger.CollectionDeposits, ledger.CollectionDepositLines, "deposit"},
	"transfers":       {ledger.CollectionTransfers, "", ""},
}

func savedFormOptionFilter(e *core.RequestEvent, params dbx.Params, purpose, kind string) (string, error) {
	if purpose == "inventory-settings" && kind == "accounts" {
		return " OR id IN (SELECT default_inventory_asset_account FROM companies WHERE id = {:company} UNION SELECT default_cogs_account FROM companies WHERE id = {:company})", nil
	}
	rawID := e.Request.URL.Query().Get("editing_id")
	if rawID == "" {
		return "", nil
	}
	document, ok := formDocuments[purpose]
	id, err := positivePublicID(rawID)
	if err != nil || !ok {
		return "", e.NotFoundError("The edited document wasn't found.", nil)
	}
	filter := "company = {:company} && public_id = {:id}"
	if purpose == "bills" {
		filter += " && bill_type = 'vendor'"
	}
	collection, err := e.App.FindCollectionByNameOrId(document.table)
	if err != nil {
		return "", e.InternalServerError("Couldn't load the form options.", err)
	}
	if collection.Fields.GetByName("deleted_at") != nil {
		filter += " && deleted_at = ''"
	}
	parent, err := e.App.FindFirstRecordByFilter(document.table, filter, dbx.Params{"company": params["company"], "id": id})
	if errors.Is(err, sql.ErrNoRows) {
		return "", e.NotFoundError("The edited document wasn't found.", nil)
	}
	if err != nil {
		return "", e.InternalServerError("Couldn't load the edited document.", err)
	}
	var fields []string
	var lineFields []string
	switch kind {
	case "accounts":
		fields = []string{"bank_account", "from_account", "to_account"}
		lineFields = []string{"account"}
	case "tax-codes":
		lineFields = []string{"tax_code", "secondary_tax_code"}
	case "contacts":
		fields = []string{"contact", "payee_contact", "sales_rep"}
		lineFields = []string{"contact"}
	case "payment-terms":
		fields = []string{"terms"}
	case "items":
		lineFields = []string{"item"}
	case "classifications":
		lineFields = []string{"class"}
	case "locations":
		lineFields = []string{"location"}
	case "funds":
		lineFields = []string{"fund"}
	}
	var saved string
	for _, field := range fields {
		if relation := parent.GetString(field); relation != "" {
			params[field] = relation
			saved += " OR id = {:" + field + "}"
		}
	}
	if len(lineFields) > 0 && document.lines != "" {
		lines, err := e.App.FindCollectionByNameOrId(document.lines)
		if err != nil {
			return "", e.InternalServerError("Couldn't load the form options.", err)
		}
		params["parent"] = parent.Id
		for _, field := range lineFields {
			if lines.Fields.GetByName(field) != nil {
				saved += " OR id IN (SELECT " + field + " FROM " + document.lines + " WHERE company = {:company} AND " + document.parent + " = {:parent})"
			}
		}
	}
	return saved, nil
}

func listFormOptions(e *core.RequestEvent, policy *access.Access) error {
	name := e.Request.PathValue("purpose")
	switch name {
	case "bills", "budgets", "expenses", "inventory-settings":
		return e.NotFoundError("Use the form's options route.", nil)
	}
	purpose, ok := formOptionPurposes[name]
	if !ok {
		return e.NotFoundError("The requested form wasn't found.", nil)
	}
	tenant, err := authorizeSectionRoute(e, policy, purpose.section)
	if err != nil {
		return err
	}
	return respondFormOptions(e, tenant, name, e.Request.PathValue("kind"))
}

func respondFormOptions(e *core.RequestEvent, tenant *access.AuthorizedTenant, purpose, kind string) error {
	option, ok := formOptionPurposes[purpose].options[kind]
	if !ok {
		return e.NotFoundError("The requested options weren't found.", nil)
	}
	params := dbx.Params{"company": tenant.Company.Id}
	saved, err := savedFormOptionFilter(e, params, purpose, kind)
	if err != nil {
		return err
	}
	live := ""
	switch option.table {
	case "accounts", "items", "contacts":
		live = " AND deleted_at = ''"
	}
	orderTie := ", public_id"
	if kind == "currencies" {
		orderTie = ""
	}
	rows := make([]dbx.NullStringMap, 0)
	err = e.App.DB().NewQuery("SELECT " + option.columns + " FROM " + option.table +
		" WHERE company = {:company}" + live + " AND ((" + option.filter + ")" + saved + ") ORDER BY " + option.order + orderTie).
		Bind(params).WithContext(e.Request.Context()).All(&rows)
	if err != nil {
		return e.InternalServerError("Couldn't load the form options.", err)
	}
	items := make([]map[string]any, 0, len(rows))
	if kind == "currencies" {
		items = append(items, map[string]any{"code": ledger.CompanyHomeCurrency(tenant.Company)})
	}
	for _, row := range rows {
		item := make(map[string]any, len(row))
		for field, value := range row {
			switch field {
			case "id", "default_price_cents", "income_account_id", "expense_account_id", "default_terms_id", "default_tax_code_id", "default_secondary_tax_code_id", "days":
				if value.Valid {
					item[field], _ = strconv.ParseInt(value.String, 10, 64)
				}
			case "active", "is_active", "is_default", "is_customer", "is_vendor", "is_employee", "is_other_name", "is_recoverable", "use_in_transfers", "track_inventory":
				item[field] = value.String == "1" || value.String == "true"
			default:
				item[field] = value.String
			}
		}
		items = append(items, item)
	}
	return e.JSON(http.StatusOK, map[string]any{"kind": kind, "items": items})
}
