package companies

import (
	"context"
	"encoding/json"
	"fmt"
	"net/mail"
	"strings"
	"unicode/utf8"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"

	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
)

// InvoiceSettingsReadAuthOptions mirrors the settings.invoices page: any
// staff member with the Settings section may open it.
var invoiceSettingsReadAuthOptions = access.CompanyAuthOptions{
	AllowedAudiences: []access.ActorKind{access.ActorStaff},
	AllSections:      []auth.Section{auth.SectionSettings},
}

// InvoiceSettingsWriteAuthOptions mirrors Gate::authorize('update', company):
// Owner and Admin hold company:update; the page route itself only requires
// Settings.
var invoiceSettingsWriteAuthOptions = access.CompanyAuthOptions{
	AllowedAudiences:   []access.ActorKind{access.ActorStaff},
	AllSections:        []auth.Section{auth.SectionSettings},
	RequiredPermission: auth.PermUpdateCompany,
}

// OptionalInt64 distinguishes an omitted JSON field from an explicit null, so
// clearing the default sales account is not mistaken for a partial save.
type OptionalInt64 struct {
	Set   bool
	Value *int64
}

func (o *OptionalInt64) UnmarshalJSON(data []byte) error {
	o.Set = true
	if string(data) == "null" {
		o.Value = nil
		return nil
	}
	var value int64
	if err := json.Unmarshal(data, &value); err != nil {
		return err
	}
	o.Value = &value
	return nil
}

// InvoiceSettingsInput is the settings.invoices save body. Nil fields keep
// their stored value, so a partial API save never drops a sibling setting.
type InvoiceSettingsInput struct {
	DefaultSalesAccountID OptionalInt64       `json:"default_sales_account_id"`
	ShowLogo              *bool               `json:"show_logo"`
	ShowCompanyInfo       *bool               `json:"show_company_info"`
	ShowCompanyName       *bool               `json:"show_company_name"`
	ShowLegalName         *bool               `json:"show_legal_name"`
	ShowCompanyAddress    *bool               `json:"show_company_address"`
	ShowCompanyPhone      *bool               `json:"show_company_phone"`
	ShowCompanyEmail      *bool               `json:"show_company_email"`
	ShowCompanyWebsite    *bool               `json:"show_company_website"`
	ShowTaxNumber         *bool               `json:"show_tax_number"`
	ShowItemColumn        *bool               `json:"show_item_column"`
	ShowQtyColumn         *bool               `json:"show_qty_column"`
	ShowTaxColumn         *bool               `json:"show_tax_column"`
	ShowTerms             *bool               `json:"show_terms"`
	ShowTemplate          *bool               `json:"show_template"`
	ShowSalesRep          *bool               `json:"show_sales_rep"`
	ShowCustomerPO        *bool               `json:"show_customer_po"`
	ShowShipDate          *bool               `json:"show_ship_date"`
	ShowShipVia           *bool               `json:"show_ship_via"`
	ShowFOB               *bool               `json:"show_fob"`
	ShowTrackingNo        *bool               `json:"show_tracking_no"`
	ShowMemo              *bool               `json:"show_memo"`
	ShowCustomerMessage   *bool               `json:"show_customer_message"`
	ShowServiceDateColumn *bool               `json:"show_service_date_column"`
	HideZeroQtyLines      *bool               `json:"hide_zero_qty_lines"`
	ShowAccountColumn     *bool               `json:"show_account_column"`
	ShowUnitColumn        *bool               `json:"show_unit_column"`
	ShowDiscountColumn    *bool               `json:"show_discount_column"`
	ShowMarkupColumn      *bool               `json:"show_markup_column"`
	ShowClassColumn       *bool               `json:"show_class_column"`
	ShowLocationColumn    *bool               `json:"show_location_column"`
	ShowDocumentDiscount  *bool               `json:"show_document_discount"`
	ShowPaymentSchedule   *bool               `json:"show_payment_schedule"`
	EmailCCSelf           *bool               `json:"email_cc_self"`
	FooterMessage         *string             `json:"footer_message"`
	EmailFromAddress      *string             `json:"email_from_address"`
	EmailFromName         *string             `json:"email_from_name"`
	EmailDefaultMessage   *string             `json:"email_default_message"`
	PaymentInstructions   *string             `json:"payment_instructions"`
	TaxNumber             *string             `json:"tax_number"`
	StatementColumns      map[string][]string `json:"statement_columns"`
	ExpectedUpdated       string              `json:"expected_updated"`
}

// InvoiceSalesAccount is one active income account offered as the default.
type InvoiceSalesAccount struct {
	ID   int64  `json:"id"`
	Code string `json:"code"`
	Name string `json:"name"`
}

// InvoiceSettings is the settings.invoices projection. Field names are the
// keys stored under companies.settings.invoice_settings.
type InvoiceSettings struct {
	CompanyID string `json:"company_id"`
	Updated   string `json:"updated"`
	CanEdit   bool   `json:"can_edit"`

	DefaultSalesAccountID *int64                `json:"default_sales_account_id"`
	ShowLogo              bool                  `json:"show_logo"`
	ShowCompanyInfo       bool                  `json:"show_company_info"`
	ShowCompanyName       bool                  `json:"show_company_name"`
	ShowLegalName         bool                  `json:"show_legal_name"`
	ShowCompanyAddress    bool                  `json:"show_company_address"`
	ShowCompanyPhone      bool                  `json:"show_company_phone"`
	ShowCompanyEmail      bool                  `json:"show_company_email"`
	ShowCompanyWebsite    bool                  `json:"show_company_website"`
	ShowTaxNumber         bool                  `json:"show_tax_number"`
	ShowItemColumn        bool                  `json:"show_item_column"`
	ShowQtyColumn         bool                  `json:"show_qty_column"`
	ShowTaxColumn         bool                  `json:"show_tax_column"`
	ShowTerms             bool                  `json:"show_terms"`
	ShowTemplate          bool                  `json:"show_template"`
	ShowSalesRep          bool                  `json:"show_sales_rep"`
	ShowCustomerPO        bool                  `json:"show_customer_po"`
	ShowShipDate          bool                  `json:"show_ship_date"`
	ShowShipVia           bool                  `json:"show_ship_via"`
	ShowFOB               bool                  `json:"show_fob"`
	ShowTrackingNo        bool                  `json:"show_tracking_no"`
	ShowMemo              bool                  `json:"show_memo"`
	ShowCustomerMessage   bool                  `json:"show_customer_message"`
	ShowServiceDateColumn bool                  `json:"show_service_date_column"`
	HideZeroQtyLines      bool                  `json:"hide_zero_qty_lines"`
	ShowAccountColumn     bool                  `json:"show_account_column"`
	ShowUnitColumn        bool                  `json:"show_unit_column"`
	ShowDiscountColumn    bool                  `json:"show_discount_column"`
	ShowMarkupColumn      bool                  `json:"show_markup_column"`
	ShowClassColumn       bool                  `json:"show_class_column"`
	ShowLocationColumn    bool                  `json:"show_location_column"`
	ShowDocumentDiscount  bool                  `json:"show_document_discount"`
	ShowPaymentSchedule   bool                  `json:"show_payment_schedule"`
	EmailCCSelf           bool                  `json:"email_cc_self"`
	FooterMessage         string                `json:"footer_message"`
	EmailFromAddress      string                `json:"email_from_address"`
	EmailFromName         string                `json:"email_from_name"`
	EmailDefaultMessage   string                `json:"email_default_message"`
	PaymentInstructions   string                `json:"payment_instructions"`
	TaxNumber             string                `json:"tax_number"`
	StatementColumns      map[string][]string   `json:"statement_columns"`
	SalesAccounts         []InvoiceSalesAccount `json:"sales_accounts"`
}

// invoiceSettingsDefaults mirrors InvoiceSetting::defaults().
var invoiceSettingsDefaults = map[string]any{
	"default_sales_account_id": nil,
	"show_logo":                true,
	"show_company_info":        true,
	"show_company_name":        true,
	"show_legal_name":          false,
	"show_company_address":     true,
	"show_company_phone":       true,
	"show_company_email":       false,
	"show_company_website":     false,
	"show_tax_number":          true,
	"show_item_column":         true,
	"show_qty_column":          true,
	"show_tax_column":          false,
	"show_terms":               false,
	"show_template":            true,
	"show_sales_rep":           true,
	"show_customer_po":         false,
	"show_ship_date":           false,
	"show_ship_via":            false,
	"show_fob":                 false,
	"show_tracking_no":         false,
	"show_memo":                true,
	"show_customer_message":    true,
	"show_service_date_column": false,
	"hide_zero_qty_lines":      false,
	"show_account_column":      true,
	"show_unit_column":         true,
	"show_discount_column":     false,
	"show_markup_column":       false,
	"show_class_column":        true,
	"show_location_column":     true,
	"show_document_discount":   false,
	"show_payment_schedule":    true,
	"footer_message":           nil,
	"email_from_address":       nil,
	"email_from_name":          nil,
	"email_default_message":    nil,
	"email_cc_self":            false,
	"payment_instructions":     nil,
	"statement_columns":        nil,
}

// GetInvoiceSettings returns the stored invoice settings merged over Laravel's
// defaults, plus the active income accounts the default-sales picker offers.
func (s *Service) GetInvoiceSettings(ctx context.Context, actor *access.Principal, slug string) (InvoiceSettings, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return InvoiceSettings{}, access.ErrInvalidActor
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return InvoiceSettings{}, err
		}
	}
	var settings InvoiceSettings
	err := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeCompanyBySlug(txApp, actor, slug, invoiceSettingsReadAuthOptions)
		if err != nil {
			return err
		}
		settings, err = invoiceSettingsView(txApp, tenant.Company)
		if err == nil {
			settings.CanEdit = tenant.Principal.HasPermission(auth.PermUpdateCompany)
		}
		return err
	})
	return settings, err
}

// UpdateInvoiceSettings merges the supplied keys into
// companies.settings.invoice_settings and saves the company tax number. Other
// settings keys are left untouched.
func (s *Service) UpdateInvoiceSettings(ctx context.Context, actor *access.Principal, slug string, input InvoiceSettingsInput, lease LeaseHook) (InvoiceSettings, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return InvoiceSettings{}, access.ErrInvalidActor
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return InvoiceSettings{}, err
		}
	}

	var settings InvoiceSettings
	err := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeCompanyBySlug(txApp, actor, slug, invoiceSettingsWriteAuthOptions)
		if err != nil {
			return err
		}
		company := tenant.Company
		var finish func(core.App) error
		if lease != nil {
			finish, err = lease(txApp, tenant, company)
			if err != nil {
				return err
			}
		}

		validation := s.validateInvoiceSettings(txApp, company, input)
		if len(validation.Fields) > 0 {
			return validation
		}
		if expected := strings.TrimSpace(input.ExpectedUpdated); expected != "" && expected != company.GetString("updated") {
			return ErrCompanyChanged
		}

		document := invoiceSettingsDocument(company)
		stored, _ := document["invoice_settings"].(map[string]any)
		merged := mergeInvoiceSettings(stored, input)
		document["invoice_settings"] = merged
		company.Set("settings", document)

		if input.TaxNumber != nil {
			taxNumber := strings.TrimSpace(*input.TaxNumber)
			if taxNumber == "" {
				company.Set("tax_number", nil)
			} else {
				company.Set("tax_number", taxNumber)
			}
		}
		if err := txApp.Save(company); err != nil {
			return fmt.Errorf("save invoice settings: %w", err)
		}
		if finish != nil {
			if err := finish(txApp); err != nil {
				return err
			}
		}
		settings, err = invoiceSettingsView(txApp, company)
		if err == nil {
			settings.CanEdit = tenant.Principal.HasPermission(auth.PermUpdateCompany)
		}
		return err
	})
	return settings, err
}

func (s *Service) validateInvoiceSettings(txApp core.App, company *core.Record, input InvoiceSettingsInput) *ValidationError {
	validation := &ValidationError{Fields: map[string][]string{}}
	if input.DefaultSalesAccountID.Set && input.DefaultSalesAccountID.Value != nil && *input.DefaultSalesAccountID.Value != 0 {
		account, err := txApp.FindFirstRecordByFilter("accounts",
			"company = {:company} && public_id = {:id} && type = 'income' && is_active = true && deleted_at = ''",
			dbx.Params{"company": company.Id, "id": *input.DefaultSalesAccountID.Value})
		if err != nil || account.Id == "" {
			validation.add("default_sales_account_id", "The selected default sales account id is invalid.")
		}
	}
	for field, value := range map[string]*string{
		"footer_message":        input.FooterMessage,
		"email_from_address":    input.EmailFromAddress,
		"email_from_name":       input.EmailFromName,
		"email_default_message": input.EmailDefaultMessage,
		"payment_instructions":  input.PaymentInstructions,
	} {
		if value == nil {
			continue
		}
		limit := 1000
		switch field {
		case "email_from_address", "email_from_name":
			limit = 255
		case "email_default_message", "payment_instructions":
			limit = 2000
		}
		if utf8.RuneCountInString(*value) > limit {
			validation.add(field, fmt.Sprintf("The %s field must not be greater than %d characters.", field, limit))
		}
	}
	if input.EmailFromAddress != nil {
		address := strings.TrimSpace(*input.EmailFromAddress)
		if address != "" {
			parsed, err := mail.ParseAddress(address)
			if err != nil || parsed.Address != address {
				validation.add("email_from_address", "Enter a valid email address.")
			}
		}
	}
	if input.TaxNumber != nil && utf8.RuneCountInString(strings.TrimSpace(*input.TaxNumber)) > 50 {
		validation.add("tax_number", "The tax number field must not be greater than 50 characters.")
	}
	return validation
}

// Optional customer-statement columns, mirroring App\Support\Reporting\
// StatementColumns. Fixed columns are never stored; an unknown key is dropped.
var statementColumnKeys = map[string][]string{
	"open-invoices": {"po", "memo", "terms", "due_date", "days_past_due", "original", "paid"},
	"activity":      {"type", "po", "memo"},
}

func sanitizeStatementColumns(raw map[string][]string) map[string][]string {
	out := make(map[string][]string, len(statementColumnKeys))
	for kind, allowed := range statementColumnKeys {
		keys, present := raw[kind]
		if !present {
			continue
		}
		seen := make(map[string]bool, len(keys))
		clean := make([]string, 0, len(keys))
		for _, key := range allowed {
			for _, requested := range keys {
				if requested == key && !seen[key] {
					seen[key] = true
					clean = append(clean, key)
				}
			}
		}
		out[kind] = clean
	}
	return out
}

func statementColumnsSetting(merged map[string]any) map[string][]string {
	if typed, ok := merged["statement_columns"].(map[string][]string); ok {
		return sanitizeStatementColumns(typed)
	}
	raw, ok := merged["statement_columns"].(map[string]any)
	if !ok {
		return nil
	}
	values := make(map[string][]string, len(raw))
	for kind, value := range raw {
		list, ok := value.([]any)
		if !ok {
			if stringsList, ok := value.([]string); ok {
				values[kind] = stringsList
			}
			continue
		}
		for _, item := range list {
			if text, ok := item.(string); ok {
				values[kind] = append(values[kind], text)
			}
		}
	}
	return sanitizeStatementColumns(values)
}

func invoiceSettingsDocument(company *core.Record) map[string]any {
	document := map[string]any{}
	if company == nil || company.Collection() == nil || company.Collection().Fields.GetByName("settings") == nil {
		return document
	}
	if err := company.UnmarshalJSONField("settings", &document); err != nil || document == nil {
		return map[string]any{}
	}
	return document
}

func mergeInvoiceSettings(stored map[string]any, input InvoiceSettingsInput) map[string]any {
	merged := make(map[string]any, len(invoiceSettingsDefaults)+len(stored))
	for key, value := range invoiceSettingsDefaults {
		merged[key] = value
	}
	for key, value := range stored {
		merged[key] = value
	}
	for key, value := range invoiceSettingsBoolInput(input) {
		if value != nil {
			merged[key] = *value
		}
	}
	for key, value := range map[string]*string{
		"footer_message":        input.FooterMessage,
		"email_from_address":    input.EmailFromAddress,
		"email_from_name":       input.EmailFromName,
		"email_default_message": input.EmailDefaultMessage,
		"payment_instructions":  input.PaymentInstructions,
	} {
		if value == nil {
			continue
		}
		if trimmed := strings.TrimSpace(*value); trimmed != "" {
			merged[key] = trimmed
		} else {
			merged[key] = nil
		}
	}
	if input.DefaultSalesAccountID.Set {
		if input.DefaultSalesAccountID.Value == nil || *input.DefaultSalesAccountID.Value == 0 {
			merged["default_sales_account_id"] = nil
		} else {
			merged["default_sales_account_id"] = *input.DefaultSalesAccountID.Value
		}
	}
	if input.StatementColumns != nil {
		merged["statement_columns"] = sanitizeStatementColumns(input.StatementColumns)
	}
	return merged
}

func invoiceSettingsBoolInput(input InvoiceSettingsInput) map[string]*bool {
	return map[string]*bool{
		"show_logo":                input.ShowLogo,
		"show_company_info":        input.ShowCompanyInfo,
		"show_company_name":        input.ShowCompanyName,
		"show_legal_name":          input.ShowLegalName,
		"show_company_address":     input.ShowCompanyAddress,
		"show_company_phone":       input.ShowCompanyPhone,
		"show_company_email":       input.ShowCompanyEmail,
		"show_company_website":     input.ShowCompanyWebsite,
		"show_tax_number":          input.ShowTaxNumber,
		"show_item_column":         input.ShowItemColumn,
		"show_qty_column":          input.ShowQtyColumn,
		"show_tax_column":          input.ShowTaxColumn,
		"show_terms":               input.ShowTerms,
		"show_template":            input.ShowTemplate,
		"show_sales_rep":           input.ShowSalesRep,
		"show_customer_po":         input.ShowCustomerPO,
		"show_ship_date":           input.ShowShipDate,
		"show_ship_via":            input.ShowShipVia,
		"show_fob":                 input.ShowFOB,
		"show_tracking_no":         input.ShowTrackingNo,
		"show_memo":                input.ShowMemo,
		"show_customer_message":    input.ShowCustomerMessage,
		"show_service_date_column": input.ShowServiceDateColumn,
		"hide_zero_qty_lines":      input.HideZeroQtyLines,
		"show_account_column":      input.ShowAccountColumn,
		"show_unit_column":         input.ShowUnitColumn,
		"show_discount_column":     input.ShowDiscountColumn,
		"show_markup_column":       input.ShowMarkupColumn,
		"show_class_column":        input.ShowClassColumn,
		"show_location_column":     input.ShowLocationColumn,
		"show_document_discount":   input.ShowDocumentDiscount,
		"show_payment_schedule":    input.ShowPaymentSchedule,
		"email_cc_self":            input.EmailCCSelf,
	}
}

func invoiceSettingsView(app core.App, company *core.Record) (InvoiceSettings, error) {
	document := invoiceSettingsDocument(company)
	stored, _ := document["invoice_settings"].(map[string]any)
	merged := make(map[string]any, len(invoiceSettingsDefaults)+len(stored))
	for key, value := range invoiceSettingsDefaults {
		merged[key] = value
	}
	for key, value := range stored {
		merged[key] = value
	}

	view := InvoiceSettings{
		CompanyID:             company.Id,
		Updated:               company.GetString("updated"),
		DefaultSalesAccountID: int64Pointer(merged["default_sales_account_id"]),
		ShowLogo:              boolSetting(merged, "show_logo"),
		ShowCompanyInfo:       boolSetting(merged, "show_company_info"),
		ShowCompanyName:       boolSetting(merged, "show_company_name"),
		ShowLegalName:         boolSetting(merged, "show_legal_name"),
		ShowCompanyAddress:    boolSetting(merged, "show_company_address"),
		ShowCompanyPhone:      boolSetting(merged, "show_company_phone"),
		ShowCompanyEmail:      boolSetting(merged, "show_company_email"),
		ShowCompanyWebsite:    boolSetting(merged, "show_company_website"),
		ShowTaxNumber:         boolSetting(merged, "show_tax_number"),
		ShowItemColumn:        boolSetting(merged, "show_item_column"),
		ShowQtyColumn:         boolSetting(merged, "show_qty_column"),
		ShowTaxColumn:         boolSetting(merged, "show_tax_column"),
		ShowTerms:             boolSetting(merged, "show_terms"),
		ShowTemplate:          boolSetting(merged, "show_template"),
		ShowSalesRep:          boolSetting(merged, "show_sales_rep"),
		ShowCustomerPO:        boolSetting(merged, "show_customer_po"),
		ShowShipDate:          boolSetting(merged, "show_ship_date"),
		ShowShipVia:           boolSetting(merged, "show_ship_via"),
		ShowFOB:               boolSetting(merged, "show_fob"),
		ShowTrackingNo:        boolSetting(merged, "show_tracking_no"),
		ShowMemo:              boolSetting(merged, "show_memo"),
		ShowCustomerMessage:   boolSetting(merged, "show_customer_message"),
		ShowServiceDateColumn: boolSetting(merged, "show_service_date_column"),
		HideZeroQtyLines:      boolSetting(merged, "hide_zero_qty_lines"),
		ShowAccountColumn:     boolSetting(merged, "show_account_column"),
		ShowUnitColumn:        boolSetting(merged, "show_unit_column"),
		ShowDiscountColumn:    boolSetting(merged, "show_discount_column"),
		ShowMarkupColumn:      boolSetting(merged, "show_markup_column"),
		ShowClassColumn:       boolSetting(merged, "show_class_column"),
		ShowLocationColumn:    boolSetting(merged, "show_location_column"),
		ShowDocumentDiscount:  boolSetting(merged, "show_document_discount"),
		ShowPaymentSchedule:   boolSetting(merged, "show_payment_schedule"),
		EmailCCSelf:           boolSetting(merged, "email_cc_self"),
		FooterMessage:         stringSetting(merged, "footer_message"),
		EmailFromAddress:      stringSetting(merged, "email_from_address"),
		EmailFromName:         stringSetting(merged, "email_from_name"),
		EmailDefaultMessage:   stringSetting(merged, "email_default_message"),
		PaymentInstructions:   stringSetting(merged, "payment_instructions"),
		TaxNumber:             company.GetString("tax_number"),
		StatementColumns:      statementColumnsSetting(merged),
		SalesAccounts:         []InvoiceSalesAccount{},
	}
	accounts, err := app.FindRecordsByFilter("accounts",
		"company = {:company} && type = 'income' && is_active = true && deleted_at = ''",
		"code", 1000, 0, dbx.Params{"company": company.Id})
	if err != nil {
		return InvoiceSettings{}, err
	}
	for _, account := range accounts {
		view.SalesAccounts = append(view.SalesAccounts, InvoiceSalesAccount{
			ID:   int64(account.GetFloat("public_id")),
			Code: account.GetString("code"),
			Name: account.GetString("name"),
		})
	}
	return view, nil
}

func boolSetting(settings map[string]any, key string) bool {
	value, ok := settings[key]
	if !ok || value == nil {
		if fallback, ok := invoiceSettingsDefaults[key].(bool); ok {
			return fallback
		}
		return false
	}
	switch typed := value.(type) {
	case bool:
		return typed
	case float64:
		return typed != 0
	default:
		return false
	}
}

func stringSetting(settings map[string]any, key string) string {
	value, ok := settings[key]
	if !ok || value == nil {
		return ""
	}
	if text, ok := value.(string); ok {
		return strings.TrimSpace(text)
	}
	return ""
}

func int64Pointer(value any) *int64 {
	switch typed := value.(type) {
	case float64:
		if typed <= 0 {
			return nil
		}
		id := int64(typed)
		return &id
	case int64:
		if typed <= 0 {
			return nil
		}
		id := typed
		return &id
	default:
		return nil
	}
}
