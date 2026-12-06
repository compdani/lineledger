package companies

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/mail"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"

	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/audit"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/ledger"
)

// CollectionCompanyMembers is the membership collection that receives the
// creator as owner.
const CollectionCompanyMembers = "company_members"

// ErrCompanyChanged is returned when expected_updated does not match the stored
// company row. The web adapter maps it to a 409.
var ErrCompanyChanged = errors.New("the company changed since you opened it")

// ValidationError carries Laravel-style field errors for the web adapter.
type ValidationError struct {
	Fields map[string][]string
}

// Error reports the first message so the error is useful in logs and tests.
func (e *ValidationError) Error() string {
	if e == nil || len(e.Fields) == 0 {
		return "the given data was invalid"
	}
	for _, messages := range e.Fields {
		if len(messages) > 0 {
			return messages[0]
		}
	}
	return "the given data was invalid"
}

func (e *ValidationError) add(field, message string) {
	if e.Fields == nil {
		e.Fields = map[string][]string{}
	}
	e.Fields[field] = append(e.Fields[field], message)
}

// Service creates companies and reads or writes their onboarding settings.
type Service struct {
	app        core.App
	authorizer *access.Access
}

// New returns a company service. app and authorizer must be non-nil.
func New(app core.App, authorizer *access.Access) *Service {
	return &Service{app: app, authorizer: authorizer}
}

// CreateInput is the company creation command body.
type CreateInput struct {
	Name                      string    `json:"name"`
	Country                   string    `json:"country,omitempty"`
	Region                    string    `json:"region,omitempty"`
	CurrencyCode              string    `json:"currency_code,omitempty"`
	FiscalYearStartMonth      *int      `json:"fiscal_year_start_month,omitempty"`
	Timezone                  string    `json:"timezone,omitempty"`
	AccountingBasis           string    `json:"accounting_basis,omitempty"`
	StartMode                 string    `json:"start_mode,omitempty"`
	ImportMode                string    `json:"import_mode,omitempty"`
	StartDate                 string    `json:"start_date,omitempty"`
	Industry                  string    `json:"industry,omitempty"`
	ChartMode                 string    `json:"chart_mode,omitempty"`
	SourceCompanyID           string    `json:"source_company_id,omitempty"`
	SelectedAccounts          *[]string `json:"selected_accounts,omitempty"`
	ChargesTax                *bool     `json:"charges_tax,omitempty"`
	TaxNumber                 *string   `json:"tax_number,omitempty"`
	OrganizationType          *string   `json:"organization_type,omitempty"`
	ContributionMethod        *string   `json:"contribution_method,omitempty"`
	FeaturesEmployees         *bool     `json:"features_employees,omitempty"`
	FeaturesInventory         *bool     `json:"features_inventory,omitempty"`
	FeaturesFixedAssets       *bool     `json:"features_fixed_assets,omitempty"`
	FeaturesPayroll           *bool     `json:"features_payroll,omitempty"`
	FeaturesEstimates         *bool     `json:"features_estimates,omitempty"`
	FeaturesSalesOrders       *bool     `json:"features_sales_orders,omitempty"`
	FeaturesPurchaseOrders    *bool     `json:"features_purchase_orders,omitempty"`
	FeaturesRecurringInvoices *bool     `json:"features_recurring_invoices,omitempty"`
	FeaturesRecurringBills    *bool     `json:"features_recurring_bills,omitempty"`
	FeaturesClasses           *bool     `json:"features_classes,omitempty"`
	FeaturesLocations         *bool     `json:"features_locations,omitempty"`
	FeaturesBudgets           *bool     `json:"features_budgets,omitempty"`
	FeaturesMembership        *bool     `json:"features_membership,omitempty"`
	FeaturesFundraising       *bool     `json:"features_fundraising,omitempty"`
}

// CompanyView is the compact company projection returned to the setup screens.
type CompanyView struct {
	ID                   string          `json:"id"`
	Name                 string          `json:"name"`
	Slug                 string          `json:"slug"`
	Country              string          `json:"country"`
	Region               string          `json:"region"`
	CurrencyCode         string          `json:"currency_code"`
	FiscalYearStartMonth int             `json:"fiscal_year_start_month"`
	Timezone             string          `json:"timezone"`
	AccountingBasis      string          `json:"accounting_basis"`
	Industry             string          `json:"industry"`
	SetupCompletedAt     string          `json:"setup_completed_at"`
	Updated              string          `json:"updated"`
	Capabilities         map[string]bool `json:"capabilities"`
}

// CreatedCompany adds the post-create destination to the company projection.
type CreatedCompany struct {
	CompanyView
	Next string `json:"next"`
}

// Settings is the company settings screen projection.
type Settings struct {
	CompanyView
	LockDate                  string          `json:"lock_date"`
	LockMode                  string          `json:"lock_mode"`
	WarnDate                  string          `json:"warn_date"`
	AutoApplyCustomerCredits  bool            `json:"auto_apply_customer_credits"`
	WarnDuplicateBillNo       bool            `json:"warn_duplicate_bill_no"`
	RequireTwoFactor          bool            `json:"require_two_factor"`
	AgenticWrites             bool            `json:"agentic_writes"`
	OrganizationType          string          `json:"organization_type"`
	ContributionMethod        string          `json:"contribution_method"`
	FeaturesEmployees         bool            `json:"features_employees"`
	FeaturesInventory         bool            `json:"features_inventory"`
	FeaturesFixedAssets       bool            `json:"features_fixed_assets"`
	FeaturesPayroll           bool            `json:"features_payroll"`
	FeaturesEstimates         bool            `json:"features_estimates"`
	FeaturesSalesOrders       bool            `json:"features_sales_orders"`
	FeaturesPurchaseOrders    bool            `json:"features_purchase_orders"`
	FeaturesRecurringInvoices bool            `json:"features_recurring_invoices"`
	FeaturesRecurringBills    bool            `json:"features_recurring_bills"`
	FeaturesClasses           bool            `json:"features_classes"`
	FeaturesLocations         bool            `json:"features_locations"`
	FeaturesBudgets           bool            `json:"features_budgets"`
	FeaturesMembership        bool            `json:"features_membership"`
	FeaturesFundraising       bool            `json:"features_fundraising"`
	FeaturesFunds             bool            `json:"features_funds"`
	MCPWritesAvailable        bool            `json:"mcp_writes_available"`
	LegalName                 string          `json:"legal_name"`
	Phone                     string          `json:"phone"`
	Email                     string          `json:"email"`
	Website                   string          `json:"website"`
	AddressLine1              string          `json:"address_line1"`
	AddressCity               string          `json:"address_city"`
	ChequeOffsetX             *float64        `json:"cheque_offset_x"`
	ChequeOffsetY             *float64        `json:"cheque_offset_y"`
	Sections                  map[string]bool `json:"sections"`
	// CanWrite mirrors Gate::authorize('update', company): Owner and Admin
	// hold company:update; a custom Settings member views the page read-only.
	CanWrite bool `json:"can_write"`
	BrandingFields
}

// UpdateInput is a settings save. Omitted fields keep their stored value.
type UpdateInput struct {
	Name                      *string `json:"name"`
	Region                    *string `json:"region"`
	CurrencyCode              *string `json:"currency_code"`
	FiscalYearStartMonth      *int    `json:"fiscal_year_start_month"`
	Timezone                  *string `json:"timezone"`
	AccountingBasis           *string `json:"accounting_basis"`
	LockDate                  *string `json:"lock_date"`
	LockMode                  *string `json:"lock_mode"`
	WarnDate                  *string `json:"warn_date"`
	AutoApplyCustomerCredits  *bool   `json:"auto_apply_customer_credits"`
	WarnDuplicateBillNo       *bool   `json:"warn_duplicate_bill_no"`
	RequireTwoFactor          *bool   `json:"require_two_factor"`
	AgenticWrites             *bool   `json:"agentic_writes"`
	OrganizationType          *string `json:"organization_type"`
	ContributionMethod        *string `json:"contribution_method"`
	FeaturesEmployees         *bool   `json:"features_employees"`
	FeaturesInventory         *bool   `json:"features_inventory"`
	FeaturesFixedAssets       *bool   `json:"features_fixed_assets"`
	FeaturesPayroll           *bool   `json:"features_payroll"`
	FeaturesEstimates         *bool   `json:"features_estimates"`
	FeaturesSalesOrders       *bool   `json:"features_sales_orders"`
	FeaturesPurchaseOrders    *bool   `json:"features_purchase_orders"`
	FeaturesRecurringInvoices *bool   `json:"features_recurring_invoices"`
	FeaturesRecurringBills    *bool   `json:"features_recurring_bills"`
	FeaturesClasses           *bool   `json:"features_classes"`
	FeaturesLocations         *bool   `json:"features_locations"`
	FeaturesBudgets           *bool   `json:"features_budgets"`
	FeaturesMembership        *bool   `json:"features_membership"`
	FeaturesFundraising       *bool   `json:"features_fundraising"`
	FeaturesFunds             *bool   `json:"features_funds"`
	LegalName                 *string `json:"legal_name"`
	Phone                     *string `json:"phone"`
	Email                     *string `json:"email"`
	Website                   *string `json:"website"`
	AddressLine1              *string `json:"address_line1"`
	AddressCity               *string `json:"address_city"`

	ChequeOffsetX *float64 `json:"cheque_offset_x"`
	ChequeOffsetY *float64 `json:"cheque_offset_y"`

	ExpectedUpdated string `json:"expected_updated"`
}

// LeaseHook lets the staff adapter take and release the company edit lease in
// the same transaction as the write. It is nil for non-staff callers.
type LeaseHook func(txApp core.App, tenant *access.AuthorizedTenant, company *core.Record) (func(core.App) error, error)

// companySettingsReadAuthOptions mirrors the companies.edit page route:
// EnsureCompanyMembership plus the Settings section. Any staff member who can
// reach Settings may view it (Laravel renders "View :name" for a member who
// cannot update); the page never requires the Owner role.
var companySettingsReadAuthOptions = access.CompanyAuthOptions{
	AllowedAudiences: []access.ActorKind{access.ActorStaff},
	AllSections:      []auth.Section{auth.SectionSettings},
}

// companySettingsWriteAuthOptions mirrors Gate::authorize('update', company):
// Owner and Admin hold company:update. A custom Settings member reads only.
var companySettingsWriteAuthOptions = access.CompanyAuthOptions{
	AllowedAudiences:   []access.ActorKind{access.ActorStaff},
	AllSections:        []auth.Section{auth.SectionSettings},
	RequiredPermission: auth.PermUpdateCompany,
}

type normalizedCreate struct {
	Name               string
	Region             string
	CurrencyCode       string
	FiscalMonth        int
	Timezone           string
	Basis              string
	StartMode          string
	ImportMode         string
	StartDate          string
	Industry           string
	ChartMode          string
	SourceCompanyID    string
	SelectedAccounts   *[]string
	ChargesTax         bool
	TaxNumber          string
	OrganizationType   string
	ContributionMethod string
	Features           map[string]bool
}

// Create creates a US company, makes the creator owner, and seeds the Laravel
// US defaults in one transaction.
func (s *Service) Create(ctx context.Context, actor *access.Principal, input CreateInput) (CreatedCompany, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return CreatedCompany{}, access.ErrInvalidActor
	}
	if actor == nil || !actor.IsStaff() {
		return CreatedCompany{}, access.ErrAudienceForbidden
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return CreatedCompany{}, err
		}
	}
	norm, validation := normalizeCreate(input)
	if validation != nil {
		return CreatedCompany{}, validation
	}

	var created CreatedCompany
	for attempt := 0; attempt < 3; attempt++ {
		err := s.app.RunInTransaction(func(txApp core.App) error {
			if _, err := s.authorizer.AuthorizeStaffOnboarding(txApp, actor); err != nil {
				return err
			}
			slug, err := UniqueSlug(txApp, norm.Name, "")
			if err != nil {
				return err
			}
			company, err := saveCompany(txApp, norm, slug)
			if err != nil {
				return err
			}
			if err := addOwnerMember(txApp, company.Id, actor.ActorID); err != nil {
				return err
			}
			preview, err := chartPreviewForCreate(txApp, actor.ActorID, norm)
			if err != nil {
				return err
			}
			selected := preview
			if norm.StartMode != StartModeImport {
				var codes []string
				if norm.SelectedAccounts != nil {
					codes = *norm.SelectedAccounts
				}
				selected = SelectChartRows(preview, codes)
			}
			accountIDs, err := seedChart(txApp, company.Id, actor, SeedRows(selected), norm.ChartMode != ChartCopy)
			if err != nil {
				return err
			}
			if err := setDefaultInventoryAccounts(txApp, company, selected, accountIDs); err != nil {
				return err
			}
			if err := seedPaymentTerms(txApp, company.Id); err != nil {
				return err
			}
			if err := seedPaymentMethods(txApp, company.Id); err != nil {
				return err
			}
			taxPayableID := seedTaxPayableID(selected, accountIDs)
			if err := seedTax(txApp, company.Id, taxPayableID); err != nil {
				return err
			}
			if norm.TaxNumber != "" {
				if err := applyTaxNumber(txApp, company.Id, taxPayableID, norm.TaxNumber); err != nil {
					return err
				}
			}
			if err := setCurrentCompany(txApp, actor.ActorID, company.Id); err != nil {
				return err
			}
			if isNonprofitOrganizationType(norm.OrganizationType) {
				if err := hideNonProfitNavigation(txApp, actor.ActorID, company.Id); err != nil {
					return err
				}
			}
			created = CreatedCompany{
				CompanyView: companyView(company),
				Next:        createdDestination(norm, company.GetString("slug")),
			}
			return nil
		})
		if err == nil {
			return created, nil
		}
		if !isUniqueConstraint(err) || attempt == 2 {
			return CreatedCompany{}, err
		}
	}
	return CreatedCompany{}, errors.New("couldn't allocate a unique company slug")
}

// chartPreviewForCreate rebuilds the wizard chart inside the creation
// transaction, authorising the copy source against live memberships first.
func chartPreviewForCreate(txApp core.App, userID string, norm normalizedCreate) ([]ChartRow, error) {
	if norm.ChartMode == ChartCopy {
		if norm.SourceCompanyID == "" || !sourceAllowed(txApp, userID, norm.SourceCompanyID) {
			return nil, &ValidationError{Fields: map[string][]string{
				"source_company_id": {"Choose an organization you belong to."},
			}}
		}
		return CopyChart(txApp, norm.SourceCompanyID)
	}
	if norm.StartMode == StartModeImport {
		// The import replays QuickBooks transactions that may post to
		// inventory, COGS or tax, so it always receives the full posting core.
		return BuildChart(norm.Industry, norm.OrganizationType, true, nil), nil
	}
	features := map[string]bool{
		"inventory":          norm.Features[FeatureInventory],
		"employees":          norm.Features[FeatureEmployees],
		"fixed_assets":       norm.Features[FeatureFixedAssets],
		"sales_tax":          norm.ChargesTax,
		"recurring_invoices": norm.Features[FeatureRecurringInvoices],
	}
	return BuildChart(norm.Industry, norm.OrganizationType, norm.ChartMode == ChartMinimal, features), nil
}

// seedTaxPayableID resolves the first system tax-payable account, matching
// CompanyObserver::seedDefaultTaxAgencyAndCodes for copied and standard charts.
func seedTaxPayableID(rows []ChartRow, ids map[string]string) string {
	for _, row := range rows {
		if row.Subtype == "tax_payable" && row.IsSystem {
			return ids[row.Code]
		}
	}
	return ""
}

func applyTaxNumber(txApp core.App, companyID, payableAccountID, number string) error {
	if payableAccountID == "" {
		return nil
	}
	record, err := txApp.FindFirstRecordByFilter(
		access.CollectionTaxAgencies,
		"company = {:company} && liability_account = {:account}",
		dbx.Params{"company": companyID, "account": payableAccountID},
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	record.Set("registration_number", number)
	return txApp.Save(record)
}

func setCurrentCompany(txApp core.App, userID, companyID string) error {
	user, err := txApp.FindRecordById(auth.CollectionUsers, userID)
	if err != nil {
		return err
	}
	user.Set("current_company", companyID)
	return txApp.Save(user)
}

// hideNonProfitNavigation mirrors CreateCompany::hideNonProfitSalesNav: a new
// non-profit starts with its sales-oriented links hidden for the owner. The
// settings screen can restore them.
func hideNonProfitNavigation(txApp core.App, userID, companyID string) error {
	collection, err := txApp.FindCachedCollectionByNameOrId(auth.CollectionUserPreferences)
	if err != nil {
		return err
	}
	record := core.NewRecord(collection)
	record.Set("user", userID)
	record.Set("company", companyID)
	record.Set("pref_key", navHiddenPreferenceKey)
	record.Set("value", []string{
		"sales.customers",
		"sales.sales_receipts",
		"sales.credit_memos",
		"purchases.purchase_orders",
		"purchases.vendor_credits",
	})
	return txApp.Save(record)
}

func normalizeCreate(input CreateInput) (normalizedCreate, *ValidationError) {
	validation := &ValidationError{}
	out := normalizedCreate{}

	name := strings.TrimSpace(input.Name)
	switch {
	case name == "":
		validation.add("name", "The name field is required.")
	case utf8.RuneCountInString(name) > 255:
		validation.add("name", "The name field must not be greater than 255 characters.")
	case IsReservedCompanyName(name):
		validation.add("name", "This company name is reserved and cannot be used.")
	case Slugify(name) == "":
		validation.add("name", "The company name must contain at least one letter or number.")
	}
	out.Name = name

	if country := strings.ToUpper(strings.TrimSpace(input.Country)); country != "" && country != CountryUS {
		validation.add("country", "Only United States companies are supported.")
	}

	region, ok := NormalizeRegion(input.Region)
	if !ok {
		validation.add("region", "Select a valid US state.")
	}
	out.Region = region

	currency := strings.ToUpper(strings.TrimSpace(input.CurrencyCode))
	if currency == "" {
		currency = DefaultCurrency
	} else if !ledger.IsSelectableCurrency(currency) {
		validation.add("currency_code", "Select a supported two-decimal home currency.")
	}
	out.CurrencyCode = currency

	out.FiscalMonth = 1
	if input.FiscalYearStartMonth != nil {
		out.FiscalMonth = *input.FiscalYearStartMonth
	}
	if out.FiscalMonth < 1 || out.FiscalMonth > 12 {
		validation.add("fiscal_year_start_month", "The fiscal year start month must be between 1 and 12.")
	}

	out.Timezone = strings.TrimSpace(input.Timezone)
	if out.Timezone == "" {
		out.Timezone = DefaultTimezone(region)
	} else if _, err := time.LoadLocation(out.Timezone); err != nil {
		validation.add("timezone", "Select a valid timezone.")
	}

	out.Basis = strings.ToLower(strings.TrimSpace(input.AccountingBasis))
	if out.Basis == "" {
		out.Basis = BasisAccrual
	} else if out.Basis != BasisAccrual && out.Basis != BasisCash {
		validation.add("accounting_basis", "Select accrual or cash basis.")
	}

	out.StartMode = strings.ToLower(strings.TrimSpace(input.StartMode))
	if out.StartMode == "" {
		out.StartMode = StartModeFresh
	} else if out.StartMode != StartModeFresh && out.StartMode != StartModeImport {
		validation.add("start_mode", "Select start fresh or import from QuickBooks.")
	}

	if out.StartMode == StartModeImport {
		out.ImportMode = strings.ToLower(strings.TrimSpace(input.ImportMode))
		if out.ImportMode == "" {
			out.ImportMode = ImportModeOpeningBalance
		}
		if out.ImportMode != ImportModeOpeningBalance && out.ImportMode != ImportModeFullHistory {
			validation.add("import_mode", "Select opening balances or full transaction history.")
		}
	}

	out.StartDate = strings.TrimSpace(input.StartDate)
	if out.StartDate != "" {
		if _, err := ledger.ParseDateOnly(out.StartDate); err != nil {
			validation.add("start_date", "Enter a valid start date.")
		}
	} else if out.StartMode == StartModeFresh {
		location, err := time.LoadLocation(out.Timezone)
		if err != nil {
			location = time.UTC
		}
		out.StartDate = time.Now().In(location).Format(time.DateOnly)
	}

	out.Industry = strings.TrimSpace(strings.ToLower(input.Industry))
	if out.Industry == "" {
		out.Industry = "general"
	}
	if !slices.ContainsFunc(Industries, func(industry Industry) bool { return industry.Value == out.Industry }) {
		validation.add("industry", "Choose a listed industry.")
	}

	out.ChartMode = strings.TrimSpace(strings.ToLower(input.ChartMode))
	if out.ChartMode == "" {
		out.ChartMode = ChartStandard
	}
	if out.ChartMode != ChartStandard && out.ChartMode != ChartCopy && out.ChartMode != ChartMinimal {
		validation.add("chart_mode", "Choose a listed chart option.")
	}
	out.SourceCompanyID = strings.TrimSpace(input.SourceCompanyID)
	if out.ChartMode == ChartCopy && out.SourceCompanyID == "" {
		validation.add("source_company_id", "Choose an organization to copy accounts from.")
	}
	if out.ChartMode != ChartCopy {
		out.SourceCompanyID = ""
	}
	if input.SelectedAccounts != nil {
		selected := slices.Clone(*input.SelectedAccounts)
		out.SelectedAccounts = &selected
	}
	out.ChargesTax = true
	if input.ChargesTax != nil {
		out.ChargesTax = *input.ChargesTax
	}
	out.TaxNumber = strings.TrimSpace(pointerString(input.TaxNumber))
	if len([]rune(out.TaxNumber)) > 50 {
		validation.add("tax_number", "The tax number must not be greater than 50 characters.")
	}

	if len(validation.Fields) > 0 {
		return normalizedCreate{}, validation
	}

	out.OrganizationType = strings.TrimSpace(strings.ToLower(pointerString(input.OrganizationType)))
	if out.OrganizationType != "" && !slices.Contains(usOrganizationTypes, out.OrganizationType) {
		validation.add("organization_type", "Choose a listed organization type.")
	}
	contributionMethod := strings.TrimSpace(strings.ToLower(pointerString(input.ContributionMethod)))
	if contributionMethod != "" && contributionMethod != "deferral" && contributionMethod != "restricted_fund" {
		validation.add("contribution_method", "The contribution method is invalid for this company.")
	}
	if isNonprofitOrganizationType(out.OrganizationType) {
		if contributionMethod == "" {
			contributionMethod = "deferral"
		}
		out.ContributionMethod = contributionMethod
	}

	out.Features = DefaultModuleFeatures()
	for key, value := range map[string]*bool{
		FeatureEmployees:         input.FeaturesEmployees,
		FeatureInventory:         input.FeaturesInventory,
		FeatureFixedAssets:       input.FeaturesFixedAssets,
		FeaturePayroll:           input.FeaturesPayroll,
		FeatureEstimates:         input.FeaturesEstimates,
		FeatureSalesOrders:       input.FeaturesSalesOrders,
		FeaturePurchaseOrders:    input.FeaturesPurchaseOrders,
		FeatureRecurringInvoices: input.FeaturesRecurringInvoices,
		FeatureRecurringBills:    input.FeaturesRecurringBills,
		FeatureClasses:           input.FeaturesClasses,
		FeatureLocations:         input.FeaturesLocations,
		FeatureBudgets:           input.FeaturesBudgets,
		FeatureMembership:        input.FeaturesMembership,
		FeatureFundraising:       input.FeaturesFundraising,
	} {
		if value != nil {
			out.Features[key] = *value
		}
	}
	if len(validation.Fields) > 0 {
		return normalizedCreate{}, validation
	}
	return out, nil
}

func pointerString(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

func saveCompany(txApp core.App, norm normalizedCreate, slug string) (*core.Record, error) {
	collection, err := txApp.FindCollectionByNameOrId(auth.CollectionCompanies)
	if err != nil {
		return nil, fmt.Errorf("load companies collection: %w", err)
	}
	settings := map[string]any{
		"accounting_basis": norm.Basis,
		"onboarding": map[string]any{
			"enabled":   true,
			"completed": []any{},
			"dismissed": false,
		},
		"setup": map[string]any{
			"start_mode":  norm.StartMode,
			"start_date":  norm.StartDate,
			"charges_tax": norm.ChargesTax,
		},
	}
	if norm.StartMode == StartModeImport {
		settings["setup"].(map[string]any)["import_mode"] = norm.ImportMode
	}
	record := core.NewRecord(collection)
	record.Set("name", norm.Name)
	record.Set("slug", slug)
	record.Set("active", true)
	record.Set("address_country", CountryUS)
	record.Set("address_region", norm.Region)
	record.Set("currency_code", norm.CurrencyCode)
	record.Set("fiscal_year_start_month", norm.FiscalMonth)
	record.Set("lock_mode", "block")
	record.Set("inventory_costing_method", "weighted_average")
	record.Set("timezone", norm.Timezone)
	record.Set("industry", norm.Industry)
	if norm.TaxNumber != "" {
		record.Set("tax_number", norm.TaxNumber)
	}
	record.Set("organization_type", norm.OrganizationType)
	if norm.ContributionMethod != "" {
		record.Set("contribution_method", norm.ContributionMethod)
	}
	applyDefaultModuleFeatures(record)
	for key, value := range norm.Features {
		if record.Collection().Fields.GetByName(key) != nil {
			record.Set(key, value)
		}
	}
	record.Set("setup_completed_at", time.Now().UTC())
	record.Set("payroll_standard_annual_hours", 2080)
	record.Set("portal_team_calendar", true)
	// Laravel's companies.warn_duplicate_bill_no column defaults to true.
	record.Set("warn_duplicate_bill_no", true)
	record.Set("settings", settings)
	if err := txApp.Save(record); err != nil {
		return nil, fmt.Errorf("save company: %w", err)
	}
	return record, nil
}

func addOwnerMember(txApp core.App, companyID, userID string) error {
	collection, err := txApp.FindCollectionByNameOrId(CollectionCompanyMembers)
	if err != nil {
		return fmt.Errorf("load company members collection: %w", err)
	}
	record := core.NewRecord(collection)
	record.Set("company", companyID)
	record.Set("user", userID)
	record.Set("role", string(auth.RoleOwner))
	record.Set("active", true)
	if err := txApp.Save(record); err != nil {
		return fmt.Errorf("save owner membership: %w", err)
	}
	return nil
}

// setDefaultInventoryAccounts wires the system Inventory Asset and Cost of
// Goods Sold accounts onto the company, as CompanyObserver::setInventoryDefaults
// does after seeding. Posting resolves these columns, so leaving them null
// would make a freshly created company unable to post inventory.
func setDefaultInventoryAccounts(txApp core.App, company *core.Record, rows []ChartRow, ids map[string]string) error {
	var inventoryID, cogsID string
	for _, row := range rows {
		if !row.IsSystem {
			continue
		}
		switch row.Subtype {
		case "inventory":
			if inventoryID == "" {
				inventoryID = ids[row.Code]
			}
		case "cost_of_goods_sold":
			if cogsID == "" {
				cogsID = ids[row.Code]
			}
		}
	}
	if inventoryID == "" && cogsID == "" {
		return nil
	}
	if inventoryID != "" {
		company.Set("default_inventory_asset_account", inventoryID)
	}
	if cogsID != "" {
		company.Set("default_cogs_account", cogsID)
	}
	return txApp.Save(company)
}

func seedChart(txApp core.App, companyID string, actor *access.Principal, rows []AccountSeed, chartSeed bool) (map[string]string, error) {
	collection, err := txApp.FindCollectionByNameOrId(ledger.CollectionAccounts)
	if err != nil {
		return nil, fmt.Errorf("load accounts collection: %w", err)
	}
	ids := make(map[string]string, len(rows))
	for _, row := range rows {
		publicID, err := ledger.NextSequence(txApp, ledger.SequenceScopePublicAccounts)
		if err != nil {
			return nil, err
		}
		record := core.NewRecord(collection)
		record.Set("public_id", publicID)
		record.Set("company", companyID)
		record.Set("code", row.Code)
		record.Set("name", row.Name)
		record.Set("type", row.Type())
		record.Set("subtype", row.Subtype)
		record.Set("normal_balance", row.NormalBalance())
		record.Set("is_system", row.IsSystem)
		record.Set("is_active", true)
		if row.Description != "" {
			record.Set("description", row.Description)
		}
		if err := txApp.Save(record); err != nil {
			return nil, fmt.Errorf("seed account %s: %w", row.Code, err)
		}
		if err := audit.Append(txApp, audit.Event{
			CompanyID: companyID, ActorCollection: actor.Collection, ActorID: actor.ActorID,
			RequestDetails: actor.AuditRequest, Action: "account.created", ResourceType: "account",
			ResourceID: record.Id, Payload: map[string]any{"attributes": ledger.AuditModelAttributes(record), "chart_seed": chartSeed},
		}); err != nil {
			return nil, err
		}
		ids[row.Code] = record.Id
	}
	for _, row := range rows {
		if row.ParentCode == "" {
			continue
		}
		parentID, ok := ids[row.ParentCode]
		if !ok || parentID == ids[row.Code] {
			continue
		}
		record, err := txApp.FindFirstRecordByFilter(ledger.CollectionAccounts, "company = {:company} && id = {:id}",
			dbx.Params{"company": companyID, "id": ids[row.Code]})
		if err != nil {
			return nil, err
		}
		record.Set("parent", parentID)
		if err := txApp.Save(record); err != nil {
			return nil, fmt.Errorf("attach account %s parent: %w", row.Code, err)
		}
	}
	return ids, nil
}

func seedPaymentTerms(txApp core.App, companyID string) error {
	collection, err := txApp.FindCollectionByNameOrId(access.CollectionPaymentTerms)
	if err != nil {
		return fmt.Errorf("load payment terms collection: %w", err)
	}
	for _, seed := range PaymentTermSeeds() {
		publicID, err := ledger.NextSequence(txApp, "payment_terms.public_id")
		if err != nil {
			return err
		}
		record := core.NewRecord(collection)
		record.Set("public_id", publicID)
		record.Set("company", companyID)
		record.Set("name", seed.Name)
		record.Set("days", seed.Days)
		record.Set("is_active", true)
		if err := txApp.Save(record); err != nil {
			return fmt.Errorf("seed payment term %q: %w", seed.Name, err)
		}
	}
	return nil
}

func seedPaymentMethods(txApp core.App, companyID string) error {
	collection, err := txApp.FindCollectionByNameOrId(access.CollectionPaymentMethods)
	if err != nil {
		return fmt.Errorf("load payment methods collection: %w", err)
	}
	for _, seed := range PaymentMethodSeeds() {
		publicID, err := ledger.NextSequence(txApp, "payment_methods.public_id")
		if err != nil {
			return err
		}
		record := core.NewRecord(collection)
		record.Set("public_id", publicID)
		record.Set("company", companyID)
		record.Set("name", seed.Name)
		record.Set("is_cheque", seed.IsCheque)
		record.Set("is_card", seed.IsCard)
		record.Set("is_active", true)
		if err := txApp.Save(record); err != nil {
			return fmt.Errorf("seed payment method %q: %w", seed.Name, err)
		}
	}
	return nil
}

func seedTax(txApp core.App, companyID, taxPayableAccountID string) error {
	if taxPayableAccountID == "" {
		return nil
	}
	agencyCollection, err := txApp.FindCollectionByNameOrId(access.CollectionTaxAgencies)
	if err != nil {
		return fmt.Errorf("load tax agencies collection: %w", err)
	}
	codeCollection, err := txApp.FindCollectionByNameOrId(access.CollectionTaxCodes)
	if err != nil {
		return fmt.Errorf("load tax codes collection: %w", err)
	}
	var defaultAgencyID string
	for _, seed := range TaxAgencySeeds() {
		publicID, err := ledger.NextSequence(txApp, "tax_agencies.public_id")
		if err != nil {
			return err
		}
		record := core.NewRecord(agencyCollection)
		record.Set("public_id", publicID)
		record.Set("company", companyID)
		record.Set("name", seed.Name)
		record.Set("liability_account", taxPayableAccountID)
		record.Set("is_active", true)
		if err := txApp.Save(record); err != nil {
			return fmt.Errorf("seed tax agency %q: %w", seed.Name, err)
		}
		if defaultAgencyID == "" {
			defaultAgencyID = record.Id
		}
	}
	for _, seed := range TaxCodeSeeds() {
		publicID, err := ledger.NextSequence(txApp, "tax_codes.public_id")
		if err != nil {
			return err
		}
		record := core.NewRecord(codeCollection)
		record.Set("public_id", publicID)
		record.Set("company", companyID)
		record.Set("tax_agency", defaultAgencyID)
		record.Set("code", seed.Code)
		record.Set("name", seed.Name)
		record.Set("rate", taxRatePercent(seed.RateBasisPoints))
		record.Set("is_recoverable", seed.IsRecoverable)
		record.Set("applies_to", "both")
		record.Set("is_active", true)
		if err := txApp.Save(record); err != nil {
			return fmt.Errorf("seed tax code %q: %w", seed.Code, err)
		}
	}
	return nil
}

// taxRatePercent renders basis points at the PocketBase percentage scale:
// 1300 bp -> "13", 997.5 bp -> "9.975", 0 -> "0".
func taxRatePercent(basisPoints int64) string {
	whole := basisPoints / 100
	fraction := basisPoints % 100
	if fraction == 0 {
		return strconv.FormatInt(whole, 10)
	}
	text := fmt.Sprintf("%d.%02d", whole, fraction)
	return strings.TrimRight(text, "0")
}

func createdDestination(norm normalizedCreate, slug string) string {
	if norm.StartMode == StartModeImport {
		return "/" + slug + "/import-from-quickbooks?mode=" + norm.ImportMode
	}
	return "/" + slug + "/dashboard"
}

func companyView(record *core.Record) CompanyView {
	if record == nil {
		return CompanyView{Capabilities: map[string]bool{}}
	}
	settings := companySettings(record)
	basis, _ := settings["accounting_basis"].(string)
	if basis == "" {
		basis = BasisAccrual
	}
	country := strings.ToUpper(strings.TrimSpace(record.GetString("address_country")))
	if country == "" {
		country = CountryUS
	}
	setupCompleted := ""
	if value := record.GetDateTime("setup_completed_at"); !value.IsZero() {
		setupCompleted = value.Time().UTC().Format(time.RFC3339)
	}
	return CompanyView{
		ID:                   record.Id,
		Name:                 record.GetString("name"),
		Slug:                 record.GetString("slug"),
		Country:              country,
		Region:               strings.ToUpper(strings.TrimSpace(record.GetString("address_region"))),
		CurrencyCode:         strings.ToUpper(strings.TrimSpace(record.GetString("currency_code"))),
		FiscalYearStartMonth: record.GetInt("fiscal_year_start_month"),
		Timezone:             record.GetString("timezone"),
		AccountingBasis:      basis,
		Industry:             record.GetString("industry"),
		SetupCompletedAt:     setupCompleted,
		Updated:              record.GetString("updated"),
		Capabilities:         Capabilities(record),
	}
}

func companySettings(record *core.Record) map[string]any {
	settings := map[string]any{}
	if record == nil || record.Collection() == nil || record.Collection().Fields.GetByName("settings") == nil {
		return settings
	}
	if err := record.UnmarshalJSONField("settings", &settings); err != nil {
		return map[string]any{}
	}
	if settings == nil {
		settings = map[string]any{}
	}
	return settings
}

// GetSettings returns the owner-visible company settings snapshot.
func (s *Service) GetSettings(ctx context.Context, actor *access.Principal, slug string) (Settings, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return Settings{}, access.ErrInvalidActor
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return Settings{}, err
		}
	}
	var settings Settings
	err := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeCompanyBySlug(txApp, actor, slug, companySettingsReadAuthOptions)
		if err != nil {
			return err
		}
		settings = companySettingsView(txApp, tenant.Company)
		settings.CanWrite = tenant.Principal.HasPermission(auth.PermUpdateCompany)
		return nil
	})
	return settings, err
}

// UpdateSettings saves the company settings allowed by company:update. The lease hook, when
// present, is checked before the write and finished after it in the same
// transaction.
func (s *Service) UpdateSettings(ctx context.Context, actor *access.Principal, slug string, input UpdateInput, lease LeaseHook) (Settings, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return Settings{}, access.ErrInvalidActor
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return Settings{}, err
		}
	}
	var settings Settings
	err := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeCompanyBySlug(txApp, actor, slug, companySettingsWriteAuthOptions)
		if err != nil {
			return err
		}
		company := tenant.Company
		// Laravel lets an admin flip this. Here letting AI apps write to the
		// books stays the owner's choice (decided 2026-11-29).
		if input.AgenticWrites != nil && *input.AgenticWrites != CompanyMCPWritesEnabled(company) &&
			tenant.Principal.Role != auth.RoleOwner {
			return access.ErrPermissionDenied
		}
		var finish func(core.App) error
		if lease != nil {
			finish, err = lease(txApp, tenant, company)
			if err != nil {
				return err
			}
		}
		previousLock := strings.TrimSpace(company.GetString("lock_date"))
		previousMode := normalizedLockMode(company.GetString("lock_mode"))
		updated, err := applyCompanySettings(txApp, company, input)
		if err != nil {
			return err
		}
		if err := ensureModuleAccounts(txApp, updated, tenant.Principal); err != nil {
			return err
		}
		if err := txApp.Save(updated); err != nil {
			return fmt.Errorf("save company settings: %w", err)
		}
		lock := strings.TrimSpace(updated.GetString("lock_date"))
		mode := normalizedLockMode(updated.GetString("lock_mode"))
		if lock != previousLock || mode != previousMode {
			actorCollection := strings.TrimSpace(tenant.Principal.Collection)
			if actorCollection == "" {
				actorCollection = string(tenant.Principal.Kind)
			}
			if err := audit.Append(txApp, audit.Event{
				RequestDetails:  tenant.Principal.AuditRequest,
				CompanyID:       updated.Id,
				ActorCollection: actorCollection,
				ActorID:         tenant.Principal.ActorID,
				Action:          "period.lock_changed",
				ResourceType:    "company",
				ResourceID:      updated.Id,
				OccurredAt:      time.Now().UTC(),
				Payload: map[string]any{
					"from": previousLock, "to": lock,
					"mode_from": previousMode, "mode_to": mode,
				},
			}); err != nil {
				return fmt.Errorf("record period lock change: %w", err)
			}
		}
		if finish != nil {
			if err := finish(txApp); err != nil {
				return err
			}
		}
		settings = companySettingsView(txApp, updated)
		settings.CanWrite = tenant.Principal.HasPermission(auth.PermUpdateCompany)
		return nil
	})
	return settings, err
}

func applyCompanySettings(txApp core.App, company *core.Record, input UpdateInput) (*core.Record, error) {
	validation := &ValidationError{}
	expected := strings.TrimSpace(input.ExpectedUpdated)
	if expected == "" {
		validation.add("expected_updated", "The expected updated field is required.")
	} else if expected != company.GetString("updated") {
		return nil, ErrCompanyChanged
	}

	region := strings.ToUpper(strings.TrimSpace(company.GetString("address_region")))
	if input.Region != nil {
		normalized, ok := NormalizeRegion(*input.Region)
		if !ok {
			validation.add("region", "Select a valid US state.")
		}
		region = normalized
	}

	currency := strings.ToUpper(strings.TrimSpace(company.GetString("currency_code")))
	if input.CurrencyCode != nil {
		currency = strings.ToUpper(strings.TrimSpace(*input.CurrencyCode))
		if !ledger.IsSelectableCurrency(currency) {
			validation.add("currency_code", "Select a supported two-decimal home currency.")
		}
	}

	fiscalMonth := company.GetInt("fiscal_year_start_month")
	if input.FiscalYearStartMonth != nil {
		fiscalMonth = *input.FiscalYearStartMonth
	}
	if fiscalMonth < 1 || fiscalMonth > 12 {
		validation.add("fiscal_year_start_month", "The fiscal year start month must be between 1 and 12.")
	}

	timezone := strings.TrimSpace(company.GetString("timezone"))
	if input.Timezone != nil {
		timezone = strings.TrimSpace(*input.Timezone)
		if _, err := time.LoadLocation(timezone); err != nil {
			validation.add("timezone", "Select a valid timezone.")
		}
	}

	settings := companySettings(company)
	basis, _ := settings["accounting_basis"].(string)
	if basis == "" {
		basis = BasisAccrual
	}
	if input.AccountingBasis != nil {
		basis = strings.ToLower(strings.TrimSpace(*input.AccountingBasis))
		if basis != BasisAccrual && basis != BasisCash {
			validation.add("accounting_basis", "Select accrual or cash basis.")
		}
	}

	lockDate := strings.TrimSpace(company.GetString("lock_date"))
	if input.LockDate != nil {
		lockDate = strings.TrimSpace(*input.LockDate)
		if lockDate != "" {
			if _, err := ledger.ParseDateOnly(lockDate); err != nil {
				validation.add("lock_date", "Enter a valid lock date.")
			}
		}
	}
	lockMode := strings.TrimSpace(company.GetString("lock_mode"))
	if lockMode != "warn" {
		lockMode = "block"
	}
	if input.LockMode != nil {
		lockMode = strings.ToLower(strings.TrimSpace(*input.LockMode))
		if lockMode != "block" && lockMode != "warn" {
			validation.add("lock_mode", "Select block or warn.")
		}
	}
	warnDate := strings.TrimSpace(company.GetString("warn_date"))
	if input.WarnDate != nil {
		warnDate = strings.TrimSpace(*input.WarnDate)
		if warnDate != "" {
			if _, err := ledger.ParseDateOnly(warnDate); err != nil {
				validation.add("warn_date", "Enter a valid warning date.")
			}
		}
	}
	if lockDate != "" && warnDate != "" && warnDate < lockDate {
		validation.add("warn_date", "The warning date must be on or after the lock date.")
	}

	name := strings.TrimSpace(company.GetString("name"))
	nameChanged := false
	if input.Name != nil {
		name = strings.TrimSpace(*input.Name)
		switch {
		case name == "":
			validation.add("name", "The name field is required.")
		case utf8.RuneCountInString(name) > 255:
			validation.add("name", "The name field must not be greater than 255 characters.")
		case IsReservedCompanyName(name):
			validation.add("name", "This company name is reserved and cannot be used.")
		case Slugify(name) == "":
			validation.add("name", "The company name must contain at least one letter or number.")
		}
		nameChanged = name != strings.TrimSpace(company.GetString("name"))
	}

	if len(validation.Fields) > 0 {
		return nil, validation
	}

	if nameChanged {
		slug, err := UniqueSlug(txApp, name, company.Id)
		if err != nil {
			return nil, err
		}
		company.Set("name", name)
		company.Set("slug", slug)
	}
	company.Set("address_region", region)
	company.Set("currency_code", currency)
	company.Set("fiscal_year_start_month", fiscalMonth)
	company.Set("timezone", timezone)
	company.Set("lock_date", lockDate)
	company.Set("lock_mode", lockMode)
	company.Set("warn_date", warnDate)
	for field, value := range map[string]*bool{
		"auto_apply_customer_credits": input.AutoApplyCustomerCredits,
		"warn_duplicate_bill_no":      input.WarnDuplicateBillNo,
		"require_two_factor":          input.RequireTwoFactor,
	} {
		if value != nil {
			company.Set(field, *value)
		}
	}
	settings["accounting_basis"] = basis
	if input.AgenticWrites != nil {
		if *input.AgenticWrites && !MCPWritesOperatorEnabled() {
			validation.add("agentic_writes", "The site operator has not enabled AI assistant writes.")
			return nil, validation
		}
		mcp, _ := settings["mcp"].(map[string]any)
		if mcp == nil {
			mcp = make(map[string]any)
		}
		mcp["agentic_writes"] = *input.AgenticWrites
		settings["mcp"] = mcp
	}
	if err := applyDetails(company, settings, input); err != nil {
		return nil, err
	}
	company.Set("settings", settings)
	if err := applyModules(company, input); err != nil {
		return nil, err
	}
	return company, nil
}

// applyDetails saves the contact details of companies.edit, which print at the
// top of every document. The street and city live in settings, where the
// document renderer reads them.
func applyDetails(company *core.Record, settings map[string]any, input UpdateInput) error {
	validation := &ValidationError{Fields: map[string][]string{}}
	for _, field := range []struct {
		name   string
		value  *string
		limit  int
		nested bool
	}{
		{"legal_name", input.LegalName, 255, false}, {"phone", input.Phone, 50, false}, {"email", input.Email, 255, false},
		{"website", input.Website, 255, false}, {"address_line1", input.AddressLine1, 255, true}, {"address_city", input.AddressCity, 255, true},
	} {
		if field.value == nil {
			continue
		}
		value := strings.TrimSpace(*field.value)
		if len([]rune(value)) > field.limit {
			validation.add(field.name, fmt.Sprintf("This field must not be greater than %d characters.", field.limit))
			continue
		}
		if field.name == "email" && value != "" {
			if parsed, err := mail.ParseAddress(value); err != nil || parsed.Address != value {
				validation.add("email", "Enter a valid email address.")
			}
		}
		if field.name == "website" && value != "" {
			if parsed, err := url.Parse(value); err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
				validation.add("website", "Enter a valid URL.")
			}
		}
		if field.nested {
			settings[field.name] = value
		} else {
			company.Set(field.name, value)
		}
	}
	for _, offset := range []struct {
		name  string
		value *float64
	}{{"cheque_offset_x", input.ChequeOffsetX}, {"cheque_offset_y", input.ChequeOffsetY}} {
		if offset.value == nil {
			continue
		}
		if *offset.value < -999 || *offset.value > 999 {
			validation.add(offset.name, "The offset must be between -999 and 999.")
			continue
		}
		company.Set(offset.name, *offset.value)
	}
	if len(validation.Fields) > 0 {
		return validation
	}
	return nil
}

// applyModules saves the module switches of Laravel's companies.edit page. The
// organization type is set once, and the contribution method and funds apply
// to a company that was already a non-profit.
func applyModules(company *core.Record, input UpdateInput) error {
	validation := &ValidationError{Fields: map[string][]string{}}
	if input.OrganizationType != nil && *input.OrganizationType != company.GetString("organization_type") {
		switch {
		case company.GetString("organization_type") != "":
			validation.add("organization_type", "The organization type is set once and cannot be changed.")
		case !slices.Contains(usOrganizationTypes, *input.OrganizationType):
			validation.add("organization_type", "Choose a listed organization type.")
		}
	}
	nonprofit := slices.Contains([]string{"club", "non_profit", "charity"}, company.GetString("organization_type"))
	if input.ContributionMethod != nil && *input.ContributionMethod != company.GetString("contribution_method") {
		if !nonprofit || !slices.Contains([]string{"", "deferral", "restricted_fund"}, *input.ContributionMethod) {
			validation.add("contribution_method", "The contribution method is invalid for this company.")
		}
	}
	if input.FeaturesFunds != nil && *input.FeaturesFunds && !nonprofit {
		validation.add("features_funds", "Fund accounting needs a non-profit company.")
	}
	if len(validation.Fields) > 0 {
		return validation
	}
	if input.OrganizationType != nil {
		company.Set("organization_type", *input.OrganizationType)
	}
	if input.ContributionMethod != nil {
		company.Set("contribution_method", *input.ContributionMethod)
	}
	for field, value := range map[string]*bool{
		FeatureEmployees:         input.FeaturesEmployees,
		FeatureInventory:         input.FeaturesInventory,
		FeatureFixedAssets:       input.FeaturesFixedAssets,
		FeaturePayroll:           input.FeaturesPayroll,
		FeatureEstimates:         input.FeaturesEstimates,
		FeatureSalesOrders:       input.FeaturesSalesOrders,
		FeaturePurchaseOrders:    input.FeaturesPurchaseOrders,
		FeatureRecurringInvoices: input.FeaturesRecurringInvoices,
		FeatureRecurringBills:    input.FeaturesRecurringBills,
		FeatureClasses:           input.FeaturesClasses,
		FeatureLocations:         input.FeaturesLocations,
		FeatureBudgets:           input.FeaturesBudgets,
		FeatureMembership:        input.FeaturesMembership,
		FeatureFundraising:       input.FeaturesFundraising,
		FeatureFunds:             input.FeaturesFunds,
	} {
		if value != nil {
			company.Set(field, *value)
		}
	}
	return nil
}

func normalizedLockMode(raw string) string {
	if strings.TrimSpace(raw) == "warn" {
		return "warn"
	}
	return "block"
}

func companySettingsView(app core.App, company *core.Record) Settings {
	view := companyView(company)
	sections := map[string]bool{}
	for _, section := range []auth.Section{auth.SectionEmployees, auth.SectionInventory, auth.SectionFundraising} {
		enabled, err := access.SectionEnabled(app, company, section)
		sections[string(section)] = err == nil && enabled
	}
	return Settings{
		Sections:                  sections,
		LegalName:                 company.GetString("legal_name"),
		Phone:                     company.GetString("phone"),
		Email:                     company.GetString("email"),
		Website:                   company.GetString("website"),
		AddressLine1:              stringSetting(invoiceSettingsDocument(company), "address_line1"),
		AddressCity:               stringSetting(invoiceSettingsDocument(company), "address_city"),
		ChequeOffsetX:             optionalFloat(company, "cheque_offset_x"),
		ChequeOffsetY:             optionalFloat(company, "cheque_offset_y"),
		CompanyView:               view,
		LockDate:                  strings.TrimSpace(company.GetString("lock_date")),
		LockMode:                  normalizedLockMode(company.GetString("lock_mode")),
		WarnDate:                  strings.TrimSpace(company.GetString("warn_date")),
		AutoApplyCustomerCredits:  company.GetBool("auto_apply_customer_credits"),
		WarnDuplicateBillNo:       company.GetBool("warn_duplicate_bill_no"),
		RequireTwoFactor:          company.GetBool("require_two_factor"),
		BrandingFields:            brandingFields(company),
		AgenticWrites:             CompanyMCPWritesEnabled(company),
		OrganizationType:          company.GetString("organization_type"),
		ContributionMethod:        company.GetString("contribution_method"),
		FeaturesEmployees:         company.GetBool(FeatureEmployees),
		FeaturesInventory:         company.GetBool(FeatureInventory),
		FeaturesFixedAssets:       company.GetBool(FeatureFixedAssets),
		FeaturesPayroll:           company.GetBool(FeaturePayroll),
		FeaturesEstimates:         company.GetBool(FeatureEstimates),
		FeaturesSalesOrders:       company.GetBool(FeatureSalesOrders),
		FeaturesPurchaseOrders:    company.GetBool(FeaturePurchaseOrders),
		FeaturesRecurringInvoices: company.GetBool(FeatureRecurringInvoices),
		FeaturesRecurringBills:    company.GetBool(FeatureRecurringBills),
		FeaturesClasses:           company.GetBool(FeatureClasses),
		FeaturesLocations:         company.GetBool(FeatureLocations),
		FeaturesBudgets:           company.GetBool(FeatureBudgets),
		FeaturesMembership:        company.GetBool(FeatureMembership),
		FeaturesFundraising:       company.GetBool(FeatureFundraising),
		FeaturesFunds:             company.GetBool(FeatureFunds),
		MCPWritesAvailable:        MCPWritesOperatorEnabled(),
	}
}

func isUniqueConstraint(err error) bool {
	if err == nil {
		return false
	}
	text := strings.ToLower(err.Error())
	return strings.Contains(text, "unique constraint") ||
		strings.Contains(text, "unique constraint failed") ||
		strings.Contains(text, "duplicate")
}

func optionalFloat(record *core.Record, field string) *float64 {
	if record == nil || record.Collection() == nil || record.Collection().Fields.GetByName(field) == nil {
		return nil
	}
	value := record.GetFloat(field)
	return &value
}
