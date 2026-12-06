package companies

import "fmt"

// SelectOption is one value/label pair for the setup and settings pickers.
type SelectOption struct {
	Value string `json:"value"`
	Label string `json:"label"`
}

// CurrencyOption is one selectable home currency.
type CurrencyOption struct {
	Code  string `json:"code"`
	Name  string `json:"name"`
	Label string `json:"label"`
}

// SetupDefaults are the values the wizard pre-fills.
type SetupDefaults struct {
	Country              string          `json:"country"`
	CurrencyCode         string          `json:"currency_code"`
	FiscalYearStartMonth int             `json:"fiscal_year_start_month"`
	AccountingBasis      string          `json:"accounting_basis"`
	Timezone             string          `json:"timezone"`
	OrganizationType     string          `json:"organization_type"`
	ContributionMethod   string          `json:"contribution_method"`
	Industry             string          `json:"industry"`
	ChartMode            string          `json:"chart_mode"`
	ChargesTax           bool            `json:"charges_tax"`
	Features             map[string]bool `json:"features"`
}

// OrganizationTypeOption is one organization-type radio in the wizard.
type OrganizationTypeOption struct {
	Value       string `json:"value"`
	Label       string `json:"label"`
	Description string `json:"description"`
	Help        string `json:"help"`
}

// ModuleOption is one feature switch on the wizard's module step.
type ModuleOption struct {
	Key         string `json:"key"`
	Label       string `json:"label"`
	Description string `json:"description"`
	Default     bool   `json:"default"`
}

// SetupOptions is the US-only company creation picker payload.
type SetupOptions struct {
	Country               string                   `json:"country"`
	CountryLabel          string                   `json:"country_label"`
	Regions               []RegionOption           `json:"regions"`
	Currencies            []CurrencyOption         `json:"currencies"`
	FiscalYearStartMonths []SelectOption           `json:"fiscal_year_start_months"`
	Timezones             []TimezoneOption         `json:"timezones"`
	RegionTimezones       map[string]string        `json:"region_timezones"`
	AccountingBases       []SelectOption           `json:"accounting_bases"`
	OrganizationTypes     []OrganizationTypeOption `json:"organization_types"`
	Modules               []ModuleOption           `json:"modules"`
	Industries            []Industry               `json:"industries"`
	ChartModes            []ChartMode              `json:"chart_modes"`
	SourceCompanies       []SourceCompany          `json:"source_companies"`
	Sections              map[string]bool          `json:"sections"`
	Defaults              SetupDefaults            `json:"defaults"`
}

// currencyCatalog mirrors App\Support\Currency::selectable() order.
var currencyCatalog = []CurrencyOption{
	{Code: "CAD", Name: "Canadian Dollar"},
	{Code: "USD", Name: "US Dollar"},
	{Code: "EUR", Name: "Euro"},
	{Code: "GBP", Name: "British Pound"},
	{Code: "AUD", Name: "Australian Dollar"},
	{Code: "NZD", Name: "New Zealand Dollar"},
	{Code: "CHF", Name: "Swiss Franc"},
	{Code: "MXN", Name: "Mexican Peso"},
	{Code: "INR", Name: "Indian Rupee"},
	{Code: "SGD", Name: "Singapore Dollar"},
	{Code: "HKD", Name: "Hong Kong Dollar"},
	{Code: "CNY", Name: "Chinese Yuan"},
	{Code: "ZAR", Name: "South African Rand"},
	{Code: "BRL", Name: "Brazilian Real"},
	{Code: "SEK", Name: "Swedish Krona"},
	{Code: "NOK", Name: "Norwegian Krone"},
	{Code: "DKK", Name: "Danish Krone"},
}

// organizationTypeCatalog mirrors App\Enums\OrganizationType::options(US):
// charity is a CRA concept and is not offered outside Canada.
var organizationTypeCatalog = []OrganizationTypeOption{
	{"sole_proprietorship", "Sole proprietorship", "An unincorporated business with one owner.", "An unincorporated business owned and run by one person, with no legal separation between the owner and the business. The owner keeps all profits and is personally responsible for all debts and liabilities."},
	{"partnership", "Partnership", "An unincorporated business owned by two or more partners.", "An unincorporated business owned by two or more people who share ownership, profits, and liability. Each partner is typically personally responsible for the business's debts."},
	{"corporation", "Corporation", "A formal entity with one or more shareholders.", "A formal legal entity that's separate from its owners (shareholders). It can have one or more shareholders, exists independently of them, and generally limits owners' personal liability."},
	{"club", "Club / Association", "An unincorporated club or association funded mainly by member dues.", "An unincorporated group of members organized around a shared purpose or activity, funded mainly through member dues rather than commercial sales or profit."},
	{"non_profit", "Non-profit", "A not-for-profit organization.", "An organization that operates for a purpose other than generating profit for owners. Any surplus is reinvested into its mission rather than distributed to members."},
	{"other", "Other / None", "Anything else, or not sure yet.", "Anything else, or not sure yet — you can refine this later in settings."},
}

// setupModuleCatalog is the module step of Laravel's setup wizard for a US
// company: payroll is Canada-only and purchase orders are not asked there.
var setupModuleCatalog = []ModuleOption{
	{"features_estimates", "Estimates", "Send customer estimates and convert them to invoices.", false},
	{"features_sales_orders", "Sales orders", "Track customer sales orders and fulfill them with invoices.", false},
	{"features_recurring_invoices", "Recurring invoices", "Schedule recurring customer invoices.", false},
	{"features_inventory", "Inventory", "Track stock on hand, costing, and cost of goods sold.", false},
	{"features_employees", "Employees", "Track employees and reimbursements.", false},
	{"features_fixed_assets", "Fixed assets", "Track capital assets and depreciation.", false},
	{"features_recurring_bills", "Recurring bills", "Schedule recurring vendor bills.", false},
	{"features_membership", "Membership", "Track members and membership levels, and bill recurring dues as invoices.", false},
	{"features_fundraising", "Donations & grants", "Record donation and grant income, track restricted funding, and issue donation receipts.", false},
	{"features_budgets", "Budgets", "Plan account-level budgets and compare them against actuals.", false},
	{"features_locations", "Locations", "Tag transactions with a location to slice reports by site, branch, or property.", false},
	{"features_classes", "Classes", "Tag transactions with a class to slice reports by segment, department, or program.", false},
}

// Options returns the setup picker data. The caller is an authorized staff
// user with no company yet.
func Options() SetupOptions {
	currencies := make([]CurrencyOption, len(currencyCatalog))
	for i, currency := range currencyCatalog {
		currency.Label = fmt.Sprintf("%s — %s", currency.Code, currency.Name)
		currencies[i] = currency
	}
	months := make([]SelectOption, len(FiscalYearStartMonths))
	for i, label := range FiscalYearStartMonths {
		months[i] = SelectOption{Value: fmt.Sprintf("%d", i+1), Label: label}
	}
	regionTimezones := make(map[string]string, len(USRegions))
	for _, region := range USRegions {
		regionTimezones[region.Code] = DefaultTimezone(region.Code)
	}
	modules := make([]ModuleOption, len(setupModuleCatalog))
	copy(modules, setupModuleCatalog)
	features := make(map[string]bool, len(modules))
	for _, module := range modules {
		features[module.Key] = module.Default
	}
	return SetupOptions{
		Country:               CountryUS,
		CountryLabel:          "United States",
		Regions:               USRegions,
		Currencies:            currencies,
		FiscalYearStartMonths: months,
		Timezones:             Timezones,
		RegionTimezones:       regionTimezones,
		AccountingBases: []SelectOption{
			{Value: BasisAccrual, Label: "Accrual basis"},
			{Value: BasisCash, Label: "Cash basis"},
		},
		OrganizationTypes: organizationTypeCatalog,
		Modules:           modules,
		Industries:        Industries,
		ChartModes:        ChartModes,
		SourceCompanies:   []SourceCompany{},
		Defaults: SetupDefaults{
			Country:              CountryUS,
			CurrencyCode:         DefaultCurrency,
			FiscalYearStartMonth: 1,
			AccountingBasis:      BasisAccrual,
			Timezone:             DefaultTimezone(""),
			OrganizationType:     "sole_proprietorship",
			ContributionMethod:   "deferral",
			Industry:             "general",
			ChartMode:            ChartStandard,
			ChargesTax:           true,
			Features:             features,
		},
	}
}
