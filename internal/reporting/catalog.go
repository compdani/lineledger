package reporting

import (
	_ "embed"
	"encoding/json"
	"slices"
	"strings"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/ledger"
)

//go:generate sh -c "php ../../migration/oracles/bin/export-report-catalog.php > catalog.json"
//go:embed catalog.json
var catalogJSON []byte

type Definition struct {
	Key           string   `json:"key"`
	Label         string   `json:"label"`
	Description   string   `json:"description"`
	Icon          string   `json:"icon"`
	Route         string   `json:"route"`
	CompanyScoped bool     `json:"companyScoped"`
	Path          string   `json:"path"`
	URL           string   `json:"url,omitempty"`
	Parameters    []string `json:"parameters,omitempty"`
	Available     bool     `json:"available"`
	Printable     bool     `json:"printable"`
}

type Category struct {
	Label   string       `json:"label"`
	Reports []Definition `json:"reports"`
}

type FilterOption struct {
	ID    int64  `json:"id" db:"id"`
	Label string `json:"label" db:"label"`
}

type ViewDefinition struct {
	Label             string                    `json:"label"`
	Parameters        []string                  `json:"parameters"`
	Printable         bool                      `json:"printable"`
	FilterOptions     map[string][]FilterOption `json:"filter_options,omitempty"`
	RecognizeDeferred bool                      `json:"recognize_deferred,omitempty"`
}

func DescribeView(key string, company *core.Record) ViewDefinition {
	label := Label(key)
	switch key {
	case "reports.transactions":
		label = "Transactions"
	case "reports.sales-by-rep-detail":
		label = "Sales by Rep Detail"
	case "reports.contact-statement":
		label = "Contact Statement"
	case "reports.inventory-movement":
		label = "Inventory Stock History"
	}
	parameters := append([]string{}, reportParameters(key)...)
	if usesStatementNumberFormat(key) {
		parameters = append(parameters, "neg", "units")
	}
	parameters = slices.DeleteFunc(parameters, func(name string) bool {
		switch name {
		case "class":
			return !company.GetBool("features_classes")
		case "location":
			return !company.GetBool("features_locations")
		case "fund":
			return !tracksFunds(company)
		default:
			return false
		}
	})
	return ViewDefinition{Label: label, Parameters: parameters, Printable: PagePrintable(key),
		RecognizeDeferred: key == "reports.statement-of-operations" && ledger.CanRecognizeDeferredContribution(company)}
}

var catalog = loadCatalog()

func loadCatalog() []Category {
	var categories []Category
	if err := json.Unmarshal(catalogJSON, &categories); err != nil {
		panic(err)
	}
	return categories
}

// Catalog mirrors Laravel's company and user visibility rules. The caller
// supplies the current authorized tenant and determines which APIs are mounted.
func Catalog(app core.App, tenant *access.AuthorizedTenant, apiPrefix string, available func(string) bool) ([]Category, error) {
	result := make([]Category, 0, len(catalog))
	disabled, err := access.DisabledSections(app)
	if err != nil {
		return nil, err
	}
	payroll := tenant.Principal.CanAccessSection(auth.SectionPayroll)
	for _, section := range disabled {
		if section == auth.SectionPayroll {
			payroll = false
			break
		}
	}
	for _, category := range catalog {
		visible := Category{Label: category.Label}
		for _, definition := range category.Reports {
			if !visibleReport(tenant, definition.Key, payroll) {
				continue
			}
			definition.URL = apiPrefix + definition.Path
			if definition.CompanyScoped {
				definition.URL = apiPrefix + "/companies/" + tenant.Company.GetString("slug") + definition.Path
			}
			definition.Parameters = reportParameters(definition.Key)
			definition.Available = available(definition.Key)
			definition.Printable = Printable(definition.Key)
			visible.Reports = append(visible.Reports, definition)
		}
		if len(visible.Reports) != 0 {
			result = append(result, visible)
		}
	}
	return result, nil
}

func visibleReport(tenant *access.AuthorizedTenant, key string, payroll bool) bool {
	company := tenant.Company
	switch key {
	case "reports.audit-log":
		return tenant.Principal.Role == auth.RoleOwner
	case "reports.form-1099":
		return company.GetString("address_country") == "US"
	case "reports.inventory-stock-status", "reports.inventory-valuation":
		return company.Collection().Fields.GetByName("features_inventory") == nil || company.GetBool("features_inventory")
	case "reports.open-purchase-orders":
		return company.GetBool("features_purchase_orders")
	case "reports.statement-of-financial-position", "reports.statement-of-operations", "reports.statement-of-changes-in-net-assets":
		return isNonprofit(company)
	case "reports.membership-roster", "reports.membership-revenue-by-level":
		return company.GetBool("features_membership")
	case "reports.donations-by-donor", "reports.grants-summary":
		return company.GetBool("features_fundraising")
	case "reports.donations-by-fund":
		return company.GetBool("features_fundraising") && tracksFunds(company)
	default:
		if strings.HasPrefix(key, "payroll.reports.") {
			return payroll && (company.Collection().Fields.GetByName("features_payroll") == nil ||
				company.GetBool("features_payroll") || !company.GetDateTime("payroll_admin_enabled_at").IsZero())
		}
		return true
	}
}

func isNonprofit(company *core.Record) bool {
	switch company.GetString("organization_type") {
	case "non_profit", "charity", "club":
		return true
	default:
		return false
	}
}

func tracksFunds(company *core.Record) bool {
	return company.GetBool("features_funds") && company.GetString("contribution_method") == "restricted_fund"
}

func reportParameters(key string) []string {
	switch key {
	case "payroll.reports.register":
		return []string{"from", "to"}
	case "reports.income-statement":
		return []string{"start", "end", "range", "compare", "basis", "class", "location", "fund"}
	case "reports.statement-of-operations":
		return []string{"start", "end", "range", "compare", "class", "location", "fund"}
	case "reports.cash-flow":
		return []string{"start", "end", "range", "compare"}
	case "reports.cash-flow-forecast":
		return []string{"as_of", "granularity", "floor", "doubtfulDays"}
	case "reports.profit-insights":
		return []string{"start", "end", "range", "compare", "class", "location"}
	case "reports.balance-sheet", "reports.statement-of-financial-position":
		return []string{"as_of", "period", "compare"}
	case "reports.trial-balance":
		return []string{"as_of", "period", "type", "balance_type"}
	case "reports.general-ledger":
		return []string{"start", "end", "account", "class", "location", "page", "per"}
	case "reports.transactions":
		return []string{"start", "end", "range", "account", "contact", "class", "location", "fund", "group", "source", "page"}
	case "reports.sales-by-customer", "reports.purchases-by-vendor":
		return []string{"start", "end", "range", "compare", "class", "location", "contact"}
	case "reports.sales-by-item", "reports.purchases-by-item", "reports.sales-by-rep":
		return []string{"start", "end", "range", "compare", "class", "location"}
	case "reports.sales-by-rep-detail":
		return []string{"start", "end", "range", "compare", "class", "location", "view"}
	case "reports.budget-vs-actual":
		return []string{"start", "end", "range", "budget", "class", "location"}
	case "reports.budget-overview":
		return []string{"budget"}
	case "reports.budget-vs-actual-by-month":
		return []string{"budget", "metric"}
	case "reports.cash-on-hand":
		return []string{"as_of", "period"}
	case "reports.account-list":
		return []string{"as_of", "period", "inactive", "sort", "dir"}
	case "reports.audit-log":
		return []string{"start", "end", "view", "action", "event", "q", "page"}
	case "reports.customer-contact-list", "reports.vendor-contact-list":
		return []string{"inactive", "sort", "dir", "q"}
	case "reports.ar-aging", "reports.ap-aging":
		return []string{"as_of", "period", "view", "sort", "dir", "open_only", "contact"}
	case "reports.open-invoices", "reports.open-bills":
		return []string{"as_of", "period", "sort", "dir"}
	case "reports.sales-by-customer-detail", "reports.statement-of-changes-in-net-assets":
		return []string{"start", "end", "range"}
	case "reports.donations-by-donor", "reports.donations-by-fund", "reports.membership-revenue-by-level":
		return []string{"start", "end", "range"}
	case "reports.membership-roster":
		return []string{"active"}
	case "reports.vendor-activity":
		return []string{"start", "end", "range", "contact", "page"}
	case "reports.unattributed-ar":
		return []string{"q"}
	case "reports.sales-tax":
		return []string{"start", "end", "agency", "bucket"}
	case "reports.inventory-valuation":
		return []string{"as_of"}
	case "reports.inventory-movement":
		return []string{"item", "from", "through"}
	case "reports.contact-statement":
		return []string{"start", "end", "contact", "kind"}
	case "reports.form-1099":
		return []string{"year", "all"}
	default:
		return nil
	}
}
