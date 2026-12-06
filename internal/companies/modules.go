package companies

import "ganigeorgiev.com/pocketbase/pocketbase/core"

// Module feature switches saved on companies, matching Laravel's
// companies.features_* columns and companies.edit module list.
const (
	FeatureEmployees         = "features_employees"
	FeatureInventory         = "features_inventory"
	FeatureFixedAssets       = "features_fixed_assets"
	FeatureEstimates         = "features_estimates"
	FeatureSalesOrders       = "features_sales_orders"
	FeaturePurchaseOrders    = "features_purchase_orders"
	FeatureRecurringInvoices = "features_recurring_invoices"
	FeatureRecurringBills    = "features_recurring_bills"
	FeatureClasses           = "features_classes"
	FeatureLocations         = "features_locations"
	FeatureBudgets           = "features_budgets"
	FeatureMembership        = "features_membership"
	FeatureFundraising       = "features_fundraising"
	FeatureFunds             = "features_funds"
	FeaturePayroll           = "features_payroll"
)

// ModuleFeatureKeys is the ordered switch list of Laravel's companies.edit
// Features section. Payroll is included because the US port ships the payroll
// module and gates its navigation and routes with the same switch.
var ModuleFeatureKeys = []string{
	FeatureEmployees,
	FeatureInventory,
	FeatureFixedAssets,
	FeatureEstimates,
	FeatureSalesOrders,
	FeaturePurchaseOrders,
	FeatureRecurringInvoices,
	FeatureRecurringBills,
	FeatureClasses,
	FeatureLocations,
	FeatureBudgets,
	FeatureMembership,
	FeatureFundraising,
	FeaturePayroll,
}

// defaultModuleFeatures are Laravel's migration defaults for a company created
// outside the setup wizard (the wizard asks and writes its own choices).
var defaultModuleFeatures = map[string]bool{
	FeatureEmployees:         true,
	FeatureInventory:         true,
	FeatureFixedAssets:       true,
	FeatureEstimates:         true,
	FeatureSalesOrders:       true,
	FeaturePurchaseOrders:    true,
	FeatureRecurringInvoices: true,
	FeatureRecurringBills:    true,
	FeatureClasses:           false,
	FeatureLocations:         false,
	FeatureBudgets:           true,
	FeatureMembership:        false,
	FeatureFundraising:       false,
	FeatureFunds:             false,
	FeaturePayroll:           true,
}

// DefaultModuleFeatures returns a copy of Laravel's migration defaults.
func DefaultModuleFeatures() map[string]bool {
	out := make(map[string]bool, len(defaultModuleFeatures))
	for key, value := range defaultModuleFeatures {
		out[key] = value
	}
	return out
}

// applyDefaultModuleFeatures writes Laravel's migration defaults onto a new
// company record. The wizard overrides the switches it asks about.
func applyDefaultModuleFeatures(record *core.Record) {
	for key, value := range defaultModuleFeatures {
		if record.Collection() == nil || record.Collection().Fields.GetByName(key) == nil {
			continue
		}
		record.Set(key, value)
	}
}

// usOrganizationTypes are OrganizationType options available in the US target:
// Laravel hides "charity" outside Canada because it is a CRA concept.
var usOrganizationTypes = []string{
	"sole_proprietorship",
	"partnership",
	"corporation",
	"club",
	"non_profit",
	"other",
}

func isNonprofitOrganizationType(value string) bool {
	return value == "club" || value == "non_profit" || value == "charity"
}
