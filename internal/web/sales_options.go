package web

import (
	"database/sql"
	"errors"
	"fmt"
	"net/http"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/router"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/ledger"
	"github.com/compdani/lineledger/internal/salesmail"
)

type salesOption struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

type salesAccountOption struct {
	ID               int64  `json:"id"`
	Code             string `json:"code"`
	Name             string `json:"name"`
	Type             string `json:"type"`
	Subtype          string `json:"subtype"`
	Active           bool   `json:"active"`
	DefaultTaxCodeID int64  `json:"default_tax_code_id,omitempty"`
}

type salesCustomerOption struct {
	ID                       int64  `json:"id"`
	DisplayName              string `json:"display_name"`
	Active                   bool   `json:"active"`
	DefaultTaxCodeID         int64  `json:"default_tax_code_id,omitempty"`
	DefaultTermsID           int64  `json:"default_terms_id,omitempty"`
	PreferredPaymentMethodID int64  `json:"preferred_payment_method_id,omitempty"`
}

type salesItemOption struct {
	ID                        int64  `json:"id"`
	Name                      string `json:"name"`
	Description               string `json:"description"`
	SKU                       string `json:"sku"`
	Active                    bool   `json:"active"`
	TrackInventory            bool   `json:"track_inventory"`
	IncomeAccountID           int64  `json:"income_account_id"`
	DefaultPriceCents         int64  `json:"default_price_cents"`
	DefaultTaxCodeID          int64  `json:"default_tax_code_id,omitempty"`
	DefaultSecondaryTaxCodeID int64  `json:"default_secondary_tax_code_id,omitempty"`
}

type salesTermOption struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
	Days int64  `json:"days"`
}

type salesTaxCodeOption struct {
	ID      int64  `json:"id"`
	Code    string `json:"code"`
	Rate    string `json:"rate"`
	Active  bool   `json:"is_active"`
	Applies string `json:"applies_to"`
	Agency  string `json:"agency,omitempty"`
}

type salesFormStyleOption struct {
	ID            int64  `json:"id"`
	Name          string `json:"name"`
	Layout        string `json:"layout"`
	ShowLogo      bool   `json:"show_logo"`
	AccentColor   string `json:"accent_color,omitempty"`
	FooterMessage string `json:"footer_message,omitempty"`
	IsDefault     bool   `json:"is_default"`
}

type salesOptions struct {
	Today                string                         `json:"today"`
	ShowTemplate         bool                           `json:"show_template"`
	EmailCcSelf          bool                           `json:"email_cc_self"`
	EmailDefaultMessage  string                         `json:"email_default_message"`
	DefaultFormStyleID   int64                          `json:"default_form_style_id,omitempty"`
	FormStyles           []salesFormStyleOption         `json:"form_styles"`
	InvoiceTemplates     []ledger.InvoiceTemplateResult `json:"invoice_templates"`
	NextInvoiceNumber    string                         `json:"next_invoice_number,omitempty"`
	NextCreditMemoNumber string                         `json:"next_credit_memo_number,omitempty"`
	NextReceiptNumber    string                         `json:"next_receipt_number,omitempty"`
	CompanyCurrency      string                         `json:"company_currency_code"`
	Customers            []salesCustomerOption          `json:"customers"`
	Accounts             []salesAccountOption           `json:"accounts"`
	Items                []salesItemOption              `json:"items"`
	TaxCodes             []salesTaxCodeOption           `json:"tax_codes"`
	Terms                []salesTermOption              `json:"terms"`
	SalesReps            []salesOption                  `json:"sales_reps"`
	PaymentMethods       []salesOption                  `json:"payment_methods"`
	DepositAccounts      []salesAccountOption           `json:"deposit_accounts"`
	Classes              []salesOption                  `json:"classes"`
	Locations            []salesOption                  `json:"locations"`
	Funds                []salesOption                  `json:"funds"`
}

// RegisterSalesDocumentOptionsRoutes mounts the option lists the staff
// invoice, credit-memo and receipt forms load under the Customers section.
// They exist because a Customers-only member cannot read the Lists-section
// reference endpoints that own payment terms and methods.
func RegisterSalesDocumentOptionsRoutes(r *router.Router[*core.RequestEvent], policy *access.Access) {
	base := APIPrefix + "/companies/{slug}"
	for _, screen := range []string{"invoices", "credit-memos", "customer-receipts"} {
		r.GET(base+"/"+screen+"/options", func(e *core.RequestEvent) error {
			tenant, err := authorizeSectionRoute(e, policy, auth.SectionCustomers)
			if err != nil {
				return err
			}
			options, err := loadSalesOptions(e.App, tenant, screen)
			if err != nil {
				return e.InternalServerError("Couldn't load document options.", err)
			}
			return e.JSON(http.StatusOK, options)
		})
	}
}

// invoiceTemplatePickerVisible reads the settings invoice_settings.show_template
// toggle (Laravel defaults it on).
func invoiceTemplatePickerVisible(company *core.Record) bool {
	var settings struct {
		InvoiceSettings struct {
			ShowTemplate *bool `json:"show_template"`
		} `json:"invoice_settings"`
	}
	_ = company.UnmarshalJSONField("settings", &settings)
	return settings.InvoiceSettings.ShowTemplate == nil || *settings.InvoiceSettings.ShowTemplate
}

func isSQLNoRows(err error) bool { return errors.Is(err, sql.ErrNoRows) }

func loadSalesOptions(app core.App, tenant *access.AuthorizedTenant, screen string) (salesOptions, error) {
	options := salesOptions{
		Today:            string(ledger.CompanyToday(tenant.Company)),
		CompanyCurrency:  ledger.CompanyHomeCurrency(tenant.Company),
		Customers:        []salesCustomerOption{},
		Accounts:         []salesAccountOption{},
		Items:            []salesItemOption{},
		TaxCodes:         []salesTaxCodeOption{},
		Terms:            []salesTermOption{},
		SalesReps:        []salesOption{},
		PaymentMethods:   []salesOption{},
		DepositAccounts:  []salesAccountOption{},
		Classes:          []salesOption{},
		Locations:        []salesOption{},
		Funds:            []salesOption{},
		FormStyles:       []salesFormStyleOption{},
		InvoiceTemplates: []ledger.InvoiceTemplateResult{},
		ShowTemplate:     true,
	}
	switch screen {
	case "invoices":
		settings := salesmail.InvoiceSettings(tenant.Company)
		options.EmailDefaultMessage = settings.DefaultMessage()
		options.EmailCcSelf = settings.EmailCcSelf
		next, err := ledger.PeekSequence(app, "company:"+tenant.Company.Id+":invoice_no")
		if err != nil {
			return options, err
		}
		options.NextInvoiceNumber = fmt.Sprintf("INV-%06d", next)
		options.ShowTemplate = invoiceTemplatePickerVisible(tenant.Company)
		styles, err := app.FindRecordsByFilter("form_styles", "company = {:company} && is_active = true", "name", 0, 0,
			dbx.Params{"company": tenant.Company.Id})
		if err != nil && !isSQLNoRows(err) {
			return options, err
		}
		for _, style := range styles {
			layout := style.GetString("layout")
			if layout == "" {
				layout = "classic"
			}
			row := salesFormStyleOption{
				ID: int64(style.GetFloat("public_id")), Name: style.GetString("name"), Layout: layout,
				ShowLogo: style.GetBool("show_logo"), AccentColor: style.GetString("accent_color"),
				FooterMessage: style.GetString("footer_message"), IsDefault: style.GetBool("is_default"),
			}
			options.FormStyles = append(options.FormStyles, row)
			if row.IsDefault {
				options.DefaultFormStyleID = row.ID
			}
		}
		templates, err := app.FindRecordsByFilter(ledger.CollectionInvoiceTemplates,
			"company = {:company} && deleted_at = '' && is_active = true", "name", 0, 0,
			dbx.Params{"company": tenant.Company.Id})
		if err != nil && !isSQLNoRows(err) {
			return options, err
		}
		for _, template := range templates {
			result, err := ledger.ReadInvoiceTemplateRecord(app, tenant.Company.Id, template)
			if err != nil {
				return options, err
			}
			options.InvoiceTemplates = append(options.InvoiceTemplates, result)
		}
	case "credit-memos":
		next, err := ledger.PeekSequence(app, "company:"+tenant.Company.Id+":credit_memo_no")
		if err != nil {
			return options, err
		}
		options.NextCreditMemoNumber = fmt.Sprintf("CM-%06d", next)
	case "customer-receipts":
		next, err := ledger.PeekSequence(app, "company:"+tenant.Company.Id+":receipt_no")
		if err != nil {
			return options, err
		}
		options.NextReceiptNumber = fmt.Sprintf("REC-%06d", next)
	}

	customers, err := app.FindRecordsByFilter(ledger.CollectionContacts,
		"company = {:company} && deleted_at = '' && is_customer = true && is_active = true",
		"display_name", 0, 0, dbx.Params{"company": tenant.Company.Id})
	if err != nil {
		return options, err
	}
	for _, customer := range customers {
		options.Customers = append(options.Customers, salesCustomerOption{
			ID:                       int64(customer.GetFloat("public_id")),
			DisplayName:              customer.GetString("display_name"),
			Active:                   customer.GetBool("is_active"),
			DefaultTaxCodeID:         lookupCompanyRelationPublicID(app, tenant.Company.Id, "tax_codes", customer.GetString("default_tax_code")),
			DefaultTermsID:           lookupCompanyRelationPublicID(app, tenant.Company.Id, "payment_terms", customer.GetString("default_terms")),
			PreferredPaymentMethodID: lookupCompanyRelationPublicID(app, tenant.Company.Id, "payment_methods", customer.GetString("preferred_payment_method")),
		})
	}

	accounts, err := app.FindRecordsByFilter(ledger.CollectionAccounts,
		"company = {:company} && deleted_at = ''", "code", 0, 0, dbx.Params{"company": tenant.Company.Id})
	if err != nil {
		return options, err
	}
	for _, account := range accounts {
		row := salesAccountOption{
			ID:               int64(account.GetFloat("public_id")),
			Code:             account.GetString("code"),
			Name:             account.GetString("name"),
			Type:             account.GetString("type"),
			Subtype:          account.GetString("subtype"),
			Active:           account.GetBool("is_active"),
			DefaultTaxCodeID: lookupCompanyRelationPublicID(app, tenant.Company.Id, "tax_codes", account.GetString("default_tax_code")),
		}
		options.Accounts = append(options.Accounts, row)
		if account.GetBool("is_active") && (row.Subtype == "bank" || row.Subtype == "undeposited_funds") {
			options.DepositAccounts = append(options.DepositAccounts, row)
		}
	}

	items, err := app.FindRecordsByFilter(ledger.CollectionItems,
		"company = {:company} && deleted_at = ''", "name", 0, 0, dbx.Params{"company": tenant.Company.Id})
	if err != nil {
		return options, err
	}
	for _, item := range items {
		options.Items = append(options.Items, salesItemOption{
			ID:                        int64(item.GetFloat("public_id")),
			Name:                      item.GetString("name"),
			Description:               item.GetString("description"),
			SKU:                       item.GetString("sku"),
			Active:                    item.GetBool("is_active"),
			TrackInventory:            item.GetBool("track_inventory"),
			IncomeAccountID:           lookupCompanyRelationPublicID(app, tenant.Company.Id, ledger.CollectionAccounts, item.GetString("income_account")),
			DefaultPriceCents:         item.GetInt64("default_price_cents"),
			DefaultTaxCodeID:          lookupCompanyRelationPublicID(app, tenant.Company.Id, "tax_codes", item.GetString("default_tax_code")),
			DefaultSecondaryTaxCodeID: lookupCompanyRelationPublicID(app, tenant.Company.Id, "tax_codes", item.GetString("default_secondary_tax_code")),
		})
	}

	taxes, err := app.FindRecordsByFilter("tax_codes",
		"company = {:company} && is_active = true && (applies_to = '' || applies_to = 'both' || applies_to = 'sale_only')",
		"code", 0, 0, dbx.Params{"company": tenant.Company.Id})
	if err != nil {
		return options, err
	}
	for _, code := range taxes {
		row := salesTaxCodeOption{
			ID:      int64(code.GetFloat("public_id")),
			Code:    code.GetString("code"),
			Rate:    code.GetString("rate"),
			Active:  code.GetBool("is_active"),
			Applies: code.GetString("applies_to"),
		}
		if agencyID := code.GetString("agency"); agencyID != "" {
			if agency, err := app.FindRecordById("tax_agencies", agencyID); err == nil && agency.GetString("company") == tenant.Company.Id {
				row.Agency = agency.GetString("name")
			}
		}
		options.TaxCodes = append(options.TaxCodes, row)
	}

	terms, err := app.FindRecordsByFilter("payment_terms",
		"company = {:company} && is_active = true", "days", 0, 0, dbx.Params{"company": tenant.Company.Id})
	if err != nil {
		return options, err
	}
	for _, term := range terms {
		options.Terms = append(options.Terms, salesTermOption{
			ID: int64(term.GetFloat("public_id")), Name: term.GetString("name"), Days: term.GetInt64("days"),
		})
	}

	reps, err := app.FindRecordsByFilter(ledger.CollectionContacts,
		"company = {:company} && deleted_at = '' && is_employee = true && is_active = true",
		"display_name", 0, 0, dbx.Params{"company": tenant.Company.Id})
	if err != nil {
		return options, err
	}
	for _, rep := range reps {
		options.SalesReps = append(options.SalesReps, salesOption{ID: int64(rep.GetFloat("public_id")), Name: rep.GetString("display_name")})
	}

	methods, err := app.FindRecordsByFilter("payment_methods",
		"company = {:company} && is_active = true", "name", 0, 0, dbx.Params{"company": tenant.Company.Id})
	if err != nil {
		return options, err
	}
	for _, method := range methods {
		options.PaymentMethods = append(options.PaymentMethods, salesOption{ID: int64(method.GetFloat("public_id")), Name: method.GetString("name")})
	}

	for _, list := range []struct {
		collection string
		target     *[]salesOption
	}{
		{ledger.CollectionClassifications, &options.Classes},
		{ledger.CollectionLocations, &options.Locations},
		{ledger.CollectionFunds, &options.Funds},
	} {
		records, err := app.FindRecordsByFilter(list.collection,
			"company = {:company} && is_active = true", "name", 0, 0, dbx.Params{"company": tenant.Company.Id})
		if err != nil {
			return options, err
		}
		for _, record := range records {
			*list.target = append(*list.target, salesOption{ID: int64(record.GetFloat("public_id")), Name: record.GetString("name")})
		}
	}
	return options, nil
}
