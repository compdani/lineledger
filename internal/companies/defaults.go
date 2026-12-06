// Package companies owns US company onboarding: slug generation, atomic
// company creation with the Laravel US defaults, and the company settings
// projection. The port is US-only, so every capability and default here is the
// AmericanDefaults set from app/Support/Defaults.
package companies

import (
	"strings"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
)

// CountryUS is the only company jurisdiction in the US-only port.
const CountryUS = "US"

// DefaultCurrency is the home currency for a US company.
const DefaultCurrency = "USD"

// Accounting bases persisted under settings.accounting_basis.
const (
	BasisAccrual = "accrual"
	BasisCash    = "cash"
)

// Start modes offered by the setup wizard.
const (
	StartModeFresh  = "fresh"
	StartModeImport = "import"
)

// QuickBooks import modes for the import branch.
const (
	ImportModeOpeningBalance = "opening_balance"
	ImportModeFullHistory    = "full_history"
)

// Capability is one jurisdiction-locked feature. The US port keeps only the two
// US reporting capabilities; Canadian, UK, and charity capabilities are retired.
type Capability string

const (
	CapabilityForm1099           Capability = "form_1099"
	CapabilityVendor1099Tracking Capability = "vendor_1099_tracking"
)

// InScopeCapabilities is the ordered set the API reports.
var InScopeCapabilities = []Capability{
	CapabilityForm1099,
	CapabilityVendor1099Tracking,
}

// Supports mirrors app/Support/Jurisdiction/JurisdictionProfile.php for the
// capabilities that remain in scope. A company outside the US supports neither.
func Supports(company *core.Record, capability Capability) bool {
	if company == nil {
		return false
	}
	country := strings.ToUpper(strings.TrimSpace(company.GetString("address_country")))
	// The port is US-only; an empty legacy country uses the same US fallback as
	// the company projection.
	if country != "" && country != CountryUS {
		return false
	}
	switch capability {
	case CapabilityForm1099, CapabilityVendor1099Tracking:
		return true
	default:
		return false
	}
}

// Capabilities returns the in-scope capability map for the company.
func Capabilities(company *core.Record) map[string]bool {
	out := make(map[string]bool, len(InScopeCapabilities))
	for _, capability := range InScopeCapabilities {
		out[string(capability)] = Supports(company, capability)
	}
	return out
}

// AccountSeed is one default chart row before it becomes an accounts record.
type AccountSeed struct {
	Code        string
	Name        string
	Subtype     string
	IsSystem    bool
	Description string
	ParentCode  string
}

// Type and NormalBalance derive the account type and normal balance from the
// subtype, exactly like AccountSubtype::type()->normalBalance() in Laravel.
func (seed AccountSeed) Type() string {
	switch seed.Subtype {
	case "bank", "accounts_receivable", "undeposited_funds", "inventory",
		"current_asset", "fixed_asset", "other_asset":
		return "asset"
	case "accounts_payable", "credit_card", "tax_payable", "current_liability",
		"long_term_liability", "other_liability":
		return "liability"
	case "equity", "retained_earnings", "unrestricted_net_assets",
		"restricted_net_assets", "endowment_net_assets":
		return "equity"
	case "income", "other_income":
		return "income"
	default:
		return "expense"
	}
}

// NormalBalance is debit for assets and expenses, credit for everything else.
func (seed AccountSeed) NormalBalance() string {
	switch seed.Type() {
	case "asset", "expense":
		return "debit"
	default:
		return "credit"
	}
}

// USChart is AmericanDefaults::accounts() in code order. The seeded rows carry
// no parent code in Laravel; the hierarchy pass still runs for parity.
func USChart() []AccountSeed {
	return []AccountSeed{
		{Code: "1000", Name: "Checking", Subtype: "bank"},
		{Code: "1010", Name: "Savings", Subtype: "bank"},
		{Code: "1100", Name: "Accounts Receivable", Subtype: "accounts_receivable", IsSystem: true},
		{Code: "1200", Name: "Undeposited Funds", Subtype: "undeposited_funds", IsSystem: true},
		{Code: "1300", Name: "Prepaid Expenses", Subtype: "current_asset"},
		{Code: "1400", Name: "Inventory Asset", Subtype: "inventory", IsSystem: true},
		{Code: "1500", Name: "Office Equipment", Subtype: "fixed_asset"},
		{Code: "1510", Name: "Accumulated Depreciation", Subtype: "fixed_asset"},

		{Code: "2000", Name: "Accounts Payable", Subtype: "accounts_payable", IsSystem: true},
		{Code: "2100", Name: "Credit Card", Subtype: "credit_card"},
		{Code: "2200", Name: "Sales Tax Payable", Subtype: "tax_payable", IsSystem: true},
		{Code: "2300", Name: "Employee Reimbursements Payable", Subtype: "current_liability", IsSystem: true},
		{Code: "2700", Name: "Bank Loan", Subtype: "long_term_liability",
			Description: "Principal owing on bank loans. For loan payments, split principal to this account and interest to an interest expense account."},

		{Code: "3000", Name: "Opening Balance Equity", Subtype: "equity"},
		{Code: "3100", Name: "Owner Contributions", Subtype: "equity"},
		{Code: "3200", Name: "Owner Draws", Subtype: "equity"},
		{Code: "3900", Name: "Retained Earnings", Subtype: "retained_earnings", IsSystem: true},

		{Code: "4000", Name: "Sales", Subtype: "income"},
		{Code: "4100", Name: "Services", Subtype: "income"},
		{Code: "4900", Name: "Other Income", Subtype: "other_income"},

		{Code: "5000", Name: "Cost of Goods Sold", Subtype: "cost_of_goods_sold", IsSystem: true},
		{Code: "6000", Name: "Advertising", Subtype: "expense"},
		{Code: "6010", Name: "Bank Charges", Subtype: "expense"},
		{Code: "6020", Name: "Insurance", Subtype: "expense"},
		{Code: "6030", Name: "Meals & Entertainment", Subtype: "expense"},
		{Code: "6040", Name: "Office Supplies", Subtype: "expense"},
		{Code: "6050", Name: "Professional Fees", Subtype: "expense"},
		{Code: "6060", Name: "Rent", Subtype: "expense"},
		{Code: "6070", Name: "Software & Subscriptions", Subtype: "expense"},
		{Code: "6080", Name: "Telephone & Internet", Subtype: "expense"},
		{Code: "6090", Name: "Travel", Subtype: "expense"},
		{Code: "6100", Name: "Utilities", Subtype: "expense"},
		{Code: "6900", Name: "Miscellaneous Expense", Subtype: "other_expense"},
	}
}

// USCoreChart is AmericanDefaults::coreAccounts(). The QuickBooks import branch
// seeds only this minimal posting core; the import brings its own operating
// accounts.
func USCoreChart() []AccountSeed {
	return []AccountSeed{
		{Code: "1000", Name: "Checking", Subtype: "bank"},
		{Code: "1100", Name: "Accounts Receivable", Subtype: "accounts_receivable", IsSystem: true},
		{Code: "1200", Name: "Undeposited Funds", Subtype: "undeposited_funds", IsSystem: true},
		{Code: "1400", Name: "Inventory Asset", Subtype: "inventory", IsSystem: true},
		{Code: "2000", Name: "Accounts Payable", Subtype: "accounts_payable", IsSystem: true},
		{Code: "2200", Name: "Sales Tax Payable", Subtype: "tax_payable", IsSystem: true},
		{Code: "2300", Name: "Employee Reimbursements Payable", Subtype: "current_liability", IsSystem: true},
		{Code: "3000", Name: "Opening Balance Equity", Subtype: "equity"},
		{Code: "3900", Name: "Retained Earnings", Subtype: "retained_earnings", IsSystem: true},
		{Code: "5000", Name: "Cost of Goods Sold", Subtype: "cost_of_goods_sold", IsSystem: true},
	}
}

// PaymentTermSeed is one default payment term.
type PaymentTermSeed struct {
	Name string
	Days int64
}

// PaymentTermSeeds is CompanyObserver::seedPaymentTerms().
func PaymentTermSeeds() []PaymentTermSeed {
	return []PaymentTermSeed{
		{Name: "Due on receipt", Days: 0},
		{Name: "Net 15", Days: 15},
		{Name: "Net 30", Days: 30},
		{Name: "Net 60", Days: 60},
	}
}

// PaymentMethodSeed is one default payment method.
type PaymentMethodSeed struct {
	Name     string
	IsCheque bool
	IsCard   bool
}

// PaymentMethodSeeds is AmericanDefaults::paymentMethods().
func PaymentMethodSeeds() []PaymentMethodSeed {
	return []PaymentMethodSeed{
		{Name: "Cash"},
		{Name: "Check", IsCheque: true},
		{Name: "ACH"},
		{Name: "Wire"},
		{Name: "Credit card", IsCard: true},
	}
}

// TaxAgencySeed is one default tax agency.
type TaxAgencySeed struct {
	Name string
}

// TaxAgencySeeds is AmericanDefaults::taxAgencies().
func TaxAgencySeeds() []TaxAgencySeed {
	return []TaxAgencySeed{{Name: "State Department of Revenue"}}
}

// TaxCodeSeed is one default tax code. Rate is the basis-point value Laravel
// stores; US defaults are zero-rate placeholders.
type TaxCodeSeed struct {
	Code            string
	Name            string
	RateBasisPoints int64
	IsRecoverable   bool
}

// TaxCodeSeeds is AmericanDefaults::taxCodes().
func TaxCodeSeeds() []TaxCodeSeed {
	return []TaxCodeSeed{
		{Code: "TAX", Name: "Sales Tax", RateBasisPoints: 0},
		{Code: "EX", Name: "Exempt", RateBasisPoints: 0},
	}
}

// RegionOption is one US state or territory code with its English name. The
// order matches Country::regions().
type RegionOption struct {
	Code string `json:"code"`
	Name string `json:"name"`
}

// USRegions is Country::regions() for the United States.
var USRegions = []RegionOption{
	{Code: "AL", Name: "Alabama"},
	{Code: "AK", Name: "Alaska"},
	{Code: "AZ", Name: "Arizona"},
	{Code: "AR", Name: "Arkansas"},
	{Code: "CA", Name: "California"},
	{Code: "CO", Name: "Colorado"},
	{Code: "CT", Name: "Connecticut"},
	{Code: "DE", Name: "Delaware"},
	{Code: "DC", Name: "District of Columbia"},
	{Code: "FL", Name: "Florida"},
	{Code: "GA", Name: "Georgia"},
	{Code: "HI", Name: "Hawaii"},
	{Code: "ID", Name: "Idaho"},
	{Code: "IL", Name: "Illinois"},
	{Code: "IN", Name: "Indiana"},
	{Code: "IA", Name: "Iowa"},
	{Code: "KS", Name: "Kansas"},
	{Code: "KY", Name: "Kentucky"},
	{Code: "LA", Name: "Louisiana"},
	{Code: "ME", Name: "Maine"},
	{Code: "MD", Name: "Maryland"},
	{Code: "MA", Name: "Massachusetts"},
	{Code: "MI", Name: "Michigan"},
	{Code: "MN", Name: "Minnesota"},
	{Code: "MS", Name: "Mississippi"},
	{Code: "MO", Name: "Missouri"},
	{Code: "MT", Name: "Montana"},
	{Code: "NE", Name: "Nebraska"},
	{Code: "NV", Name: "Nevada"},
	{Code: "NH", Name: "New Hampshire"},
	{Code: "NJ", Name: "New Jersey"},
	{Code: "NM", Name: "New Mexico"},
	{Code: "NY", Name: "New York"},
	{Code: "NC", Name: "North Carolina"},
	{Code: "ND", Name: "North Dakota"},
	{Code: "OH", Name: "Ohio"},
	{Code: "OK", Name: "Oklahoma"},
	{Code: "OR", Name: "Oregon"},
	{Code: "PA", Name: "Pennsylvania"},
	{Code: "RI", Name: "Rhode Island"},
	{Code: "SC", Name: "South Carolina"},
	{Code: "SD", Name: "South Dakota"},
	{Code: "TN", Name: "Tennessee"},
	{Code: "TX", Name: "Texas"},
	{Code: "UT", Name: "Utah"},
	{Code: "VT", Name: "Vermont"},
	{Code: "VA", Name: "Virginia"},
	{Code: "WA", Name: "Washington"},
	{Code: "WV", Name: "West Virginia"},
	{Code: "WI", Name: "Wisconsin"},
	{Code: "WY", Name: "Wyoming"},
}

var usRegionNames = func() map[string]string {
	names := make(map[string]string, len(USRegions))
	for _, region := range USRegions {
		names[region.Code] = region.Name
	}
	return names
}()

// NormalizeRegion upper-cases a US state code and reports whether it is valid.
func NormalizeRegion(value string) (string, bool) {
	code := strings.ToUpper(strings.TrimSpace(value))
	if code == "" {
		return "", true
	}
	_, ok := usRegionNames[code]
	return code, ok
}

// DefaultTimezone is Country::defaultTimezone() for the US. Arizona keeps its
// own no-DST zone; the remaining regions use the canonical US zone ids.
func DefaultTimezone(region string) string {
	switch strings.ToUpper(strings.TrimSpace(region)) {
	case "CA", "WA", "OR", "NV":
		return "America/Los_Angeles"
	case "AZ":
		return "America/Phoenix"
	case "CO", "UT", "NM", "MT", "WY", "ID":
		return "America/Denver"
	case "TX", "IL", "MN", "MO", "WI", "IA", "KS", "NE", "OK", "AR", "LA", "ND", "SD":
		return "America/Chicago"
	case "AK":
		return "America/Anchorage"
	case "HI":
		return "Pacific/Honolulu"
	default:
		return "America/New_York"
	}
}

// FiscalYearStartMonths is the label list for the settings picker.
var FiscalYearStartMonths = []string{
	"January", "February", "March", "April", "May", "June",
	"July", "August", "September", "October", "November", "December",
}

// TimezoneOption is one curated IANA timezone with its English label.
type TimezoneOption struct {
	Label string `json:"label"`
	Value string `json:"value"`
}

// Timezones is Company::timezoneOptions(), keeping the same order and labels.
var Timezones = []TimezoneOption{
	{Label: "Hawaii", Value: "Pacific/Honolulu"},
	{Label: "Alaska", Value: "America/Anchorage"},
	{Label: "Pacific Time (US)", Value: "America/Los_Angeles"},
	{Label: "British Columbia (no DST)", Value: "America/Vancouver"},
	{Label: "Yukon (no DST)", Value: "America/Whitehorse"},
	{Label: "Mountain Time (US & Canada)", Value: "America/Denver"},
	{Label: "Arizona (no DST)", Value: "America/Phoenix"},
	{Label: "Central Time (US & Canada)", Value: "America/Chicago"},
	{Label: "Mexico City", Value: "America/Mexico_City"},
	{Label: "Eastern Time (US & Canada)", Value: "America/New_York"},
	{Label: "Atlantic Time (Canada)", Value: "America/Halifax"},
	{Label: "Newfoundland (Canada)", Value: "America/St_Johns"},
	{Label: "São Paulo", Value: "America/Sao_Paulo"},
	{Label: "Buenos Aires", Value: "America/Argentina/Buenos_Aires"},
	{Label: "UTC", Value: "UTC"},
	{Label: "London, Dublin, Lisbon", Value: "Europe/London"},
	{Label: "Central European (Paris, Berlin, Madrid, Rome)", Value: "Europe/Paris"},
	{Label: "Eastern European (Athens, Helsinki)", Value: "Europe/Athens"},
	{Label: "Lagos, West Africa", Value: "Africa/Lagos"},
	{Label: "Cairo", Value: "Africa/Cairo"},
	{Label: "Johannesburg", Value: "Africa/Johannesburg"},
	{Label: "Moscow", Value: "Europe/Moscow"},
	{Label: "Dubai", Value: "Asia/Dubai"},
	{Label: "Karachi", Value: "Asia/Karachi"},
	{Label: "India (Mumbai, Delhi, Kolkata)", Value: "Asia/Kolkata"},
	{Label: "Dhaka", Value: "Asia/Dhaka"},
	{Label: "Bangkok, Jakarta", Value: "Asia/Bangkok"},
	{Label: "Singapore", Value: "Asia/Singapore"},
	{Label: "Hong Kong", Value: "Asia/Hong_Kong"},
	{Label: "China (Beijing, Shanghai)", Value: "Asia/Shanghai"},
	{Label: "Tokyo", Value: "Asia/Tokyo"},
	{Label: "Seoul", Value: "Asia/Seoul"},
	{Label: "Perth", Value: "Australia/Perth"},
	{Label: "Sydney, Melbourne", Value: "Australia/Sydney"},
	{Label: "Auckland", Value: "Pacific/Auckland"},
}
