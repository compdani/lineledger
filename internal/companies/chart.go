package companies

import (
	"context"
	"slices"
	"sort"
	"strings"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"

	"github.com/compdani/lineledger/internal/access"
)

// Chart modes offered by Laravel's setup wizard.
const (
	ChartStandard = "standard"
	ChartCopy     = "copy"
	ChartMinimal  = "minimal"
)

// Industry is the wizard's industry choice. The value is stored on the company;
// the recommended modules pre-seed the Features step and the operating accounts
// are layered onto the jurisdiction core.
type Industry struct {
	Value       string          `json:"value"`
	Label       string          `json:"label"`
	Description string          `json:"description"`
	Recommended map[string]bool `json:"recommended_features"`
}

// ChartMode is one wizard chart choice.
type ChartMode struct {
	Value string `json:"value"`
	Label string `json:"label"`
	Help  string `json:"help"`
}

// ChartRow is one account in the wizard preview. Type is derived from Subtype so
// the screen can group without duplicating Laravel's AccountSubtype maps.
type ChartRow struct {
	Code            string `json:"code"`
	Name            string `json:"name"`
	Subtype         string `json:"subtype"`
	Type            string `json:"type"`
	Description     string `json:"description,omitempty"`
	ParentCode      string `json:"parent_code,omitempty"`
	IsSystem        bool   `json:"is_system"`
	Locked          bool   `json:"locked"`
	DefaultSelected bool   `json:"default_selected"`
}

// SourceCompany is one organization the actor may copy a chart from.
type SourceCompany struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Slug string `json:"slug"`
}

// Industries mirrors app/Enums/Industry.php in enum order.
var Industries = []Industry{
	{Value: "general", Label: "General business", Description: "A balanced starter chart that fits most small businesses.", Recommended: recommendedFeatures()},
	{Value: "contractor", Label: "Contractor / Construction", Description: "Job costing with materials, subcontractors, labor, and retainage.", Recommended: recommendedFeatures("inventory", "fixed_assets", "estimates", "employees")},
	{Value: "non_profit", Label: "Non-profit", Description: "Donations, grants, program and fundraising tracking with net assets.", Recommended: recommendedFeatures("employees", "fixed_assets", "membership", "fundraising")},
	{Value: "manufacturing", Label: "Manufacturing", Description: "Raw materials, work in process, finished goods, and overhead.", Recommended: recommendedFeatures("inventory", "fixed_assets", "estimates", "employees")},
	{Value: "retail", Label: "Retail", Description: "Merchandise sales, cost of goods, shrinkage, and card fees.", Recommended: recommendedFeatures("inventory", "fixed_assets")},
	{Value: "professional_services", Label: "Professional services", Description: "Service fees, retainers, and reimbursable project costs.", Recommended: recommendedFeatures("employees", "estimates")},
	{Value: "health_wellness", Label: "Health & Wellness", Description: "Appointment fees, retail product, prepaid packages, gift cards, and tips.", Recommended: recommendedFeatures("recurring_invoices", "membership")},
	{Value: "restaurant", Label: "Restaurant / Food & Beverage", Description: "Food and beverage sales, tips, food cost, and kitchen supplies.", Recommended: recommendedFeatures("inventory", "fixed_assets", "employees")},
	{Value: "real_estate", Label: "Real estate / Property management", Description: "Commissions, rental income, security deposits, and trust funds held.", Recommended: recommendedFeatures("employees", "fixed_assets")},
	{Value: "freelancer", Label: "Freelancer / Creative", Description: "Service income, client deposits, software, and equipment for solo creatives.", Recommended: recommendedFeatures()},
}

// ChartModes mirrors the wizard's three choices.
var ChartModes = []ChartMode{
	{Value: ChartStandard, Label: "Standardized accounts", Help: "Layer the chosen industry's operating accounts onto the US core."},
	{Value: ChartCopy, Label: "Copy an existing organization", Help: "Copy the chart of an organization you belong to, then review and trim it."},
	{Value: ChartMinimal, Label: "Start minimal — I'll add my own", Help: "Seed only the required accounts so you can start clean and add the rest yourself."},
}

func recommendedFeatures(keys ...string) map[string]bool {
	out := map[string]bool{}
	for _, key := range []string{"inventory", "employees", "fixed_assets", "estimates", "sales_orders", "recurring_invoices", "recurring_bills", "classes", "locations", "budgets", "membership", "fundraising"} {
		out[key] = slices.Contains(keys, key)
	}
	return out
}

// IndustryByValue resolves the catalog entry, returning the General default for
// an unknown value exactly like Industry::tryFrom(...) ?? General.
func IndustryByValue(value string) Industry {
	value = strings.TrimSpace(strings.ToLower(value))
	for _, industry := range Industries {
		if industry.Value == value {
			return industry
		}
	}
	return Industries[0]
}

// BuildChart mirrors ChartTemplateBuilder::build for the US jurisdiction:
// feature-gated core accounts, the industry layer for standard charts, the
// fixed-asset gate, and the organization-type equity pass.
func BuildChart(industry string, orgType string, minimal bool, features map[string]bool) []ChartRow {
	industry = IndustryByValue(industry).Value
	rows := make([]ChartRow, 0, 40)
	for _, row := range usCoreAccounts {
		gate := featureGatedCore[row.Code]
		if gate != "" {
			if enabled, set := features[gate]; set && !enabled {
				continue
			}
		}
		row.Locked = true
		row.DefaultSelected = true
		rows = append(rows, row)
	}
	if !minimal {
		for _, row := range industryAccounts(industry) {
			row.DefaultSelected = true
			rows = append(rows, row)
		}
		rows = append(rows, ChartRow{
			Code: "2700", Name: "Bank Loan", Subtype: "long_term_liability",
			Description:     "Principal owing on bank loans. For loan payments, split principal to this account and interest to an interest expense account.",
			DefaultSelected: true,
		})
	}
	if enabled, set := features["fixed_assets"]; set && !enabled {
		filtered := rows[:0]
		for _, row := range rows {
			if row.Subtype != "fixed_asset" {
				filtered = append(filtered, row)
			}
		}
		rows = filtered
	}
	rows = applyOrganizationType(rows, orgType)
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].Code < rows[j].Code })
	assertUniqueChartCodes(rows)
	return rows
}

var featureGatedCore = map[string]string{
	"1400": "inventory",
	"5000": "inventory",
	"2200": "sales_tax",
	"2300": "employees",
}

var usCoreAccounts = []ChartRow{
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

// CopyChart returns the source company's live accounts in the preview shape.
// Soft-deleted accounts stay excluded, exactly like Laravel's Account query with
// only the tenant global scope removed.
func CopyChart(app core.App, companyID string) ([]ChartRow, error) {
	records, err := app.FindRecordsByFilter(
		"accounts",
		"company = {:company} && deleted_at = ''",
		"code",
		0,
		0,
		dbx.Params{"company": companyID},
	)
	if err != nil {
		return nil, err
	}
	codeByID := make(map[string]string, len(records))
	for _, record := range records {
		codeByID[record.Id] = record.GetString("code")
	}
	rows := make([]ChartRow, 0, len(records))
	for _, record := range records {
		parent := ""
		if parentID := record.GetString("parent"); parentID != "" {
			parent = codeByID[parentID]
		}
		rows = append(rows, ChartRow{
			Code:            record.GetString("code"),
			Name:            record.GetString("name"),
			Subtype:         record.GetString("subtype"),
			Type:            AccountSeed{Subtype: record.GetString("subtype")}.Type(),
			Description:     record.GetString("description"),
			ParentCode:      parent,
			IsSystem:        record.GetBool("is_system"),
			Locked:          record.GetBool("is_system"),
			DefaultSelected: true,
		})
	}
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].Code < rows[j].Code })
	return rows, nil
}

// SelectChartRows applies Laravel's syncSelectedAccounts + selectedCodes rules:
// system rows are always kept, and a nil selection means every row is selected.
func SelectChartRows(rows []ChartRow, selected []string) []ChartRow {
	chosen := make(map[string]bool, len(selected))
	for _, code := range selected {
		chosen[strings.TrimSpace(code)] = true
	}
	out := make([]ChartRow, 0, len(rows))
	for _, row := range rows {
		if row.Locked || selected == nil || chosen[row.Code] {
			out = append(out, row)
		}
	}
	return out
}

// SeedRows converts preview rows to the seeding shape, keeping the selected
// codes and the parent link by code.
func SeedRows(rows []ChartRow) []AccountSeed {
	out := make([]AccountSeed, 0, len(rows))
	for _, row := range rows {
		out = append(out, AccountSeed{
			Code: row.Code, Name: row.Name, Subtype: row.Subtype,
			IsSystem: row.IsSystem, Description: row.Description, ParentCode: row.ParentCode,
		})
	}
	return out
}

// SourceCompanies returns every organization the actor is a live member of, in
// Laravel's name order. Non-members never learn a company exists.
func (s *Service) SourceCompanies(ctx context.Context, actor *access.Principal) ([]SourceCompany, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return nil, access.ErrInvalidActor
	}
	if actor == nil || !actor.IsStaff() {
		return nil, access.ErrAudienceForbidden
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
	return sourceCompanies(s.app, actor.ActorID)
}

// PreviewChartInput is the wizard's chart-preview request. It is rebuilt on the
// server so a tampered preview can never seed an account the source does not
// have.
type PreviewChartInput struct {
	Industry         string          `json:"industry"`
	ChartMode        string          `json:"chart_mode"`
	OrganizationType string          `json:"organization_type"`
	SourceCompanyID  string          `json:"source_company_id"`
	ChargesTax       *bool           `json:"charges_tax"`
	Features         map[string]bool `json:"features"`
}

// PreviewChart returns the proposed chart for the current wizard answers.
func (s *Service) PreviewChart(ctx context.Context, actor *access.Principal, input PreviewChartInput) ([]ChartRow, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return nil, access.ErrInvalidActor
	}
	if actor == nil || !actor.IsStaff() {
		return nil, access.ErrAudienceForbidden
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
	if _, err := s.authorizer.AuthorizeStaffOnboarding(s.app, actor); err != nil {
		return nil, err
	}
	mode := strings.TrimSpace(strings.ToLower(input.ChartMode))
	if mode == "" {
		mode = ChartStandard
	}
	if mode != ChartStandard && mode != ChartCopy && mode != ChartMinimal {
		return nil, &ValidationError{Fields: map[string][]string{"chart_mode": {"Choose a listed chart option."}}}
	}
	chargesTax := true
	if input.ChargesTax != nil {
		chargesTax = *input.ChargesTax
	}
	features := cloneFeatureMap(input.Features)
	features["sales_tax"] = chargesTax
	if mode == ChartCopy {
		sourceID := strings.TrimSpace(input.SourceCompanyID)
		if sourceID == "" {
			return nil, &ValidationError{Fields: map[string][]string{"source_company_id": {"Choose an organization to copy accounts from."}}}
		}
		if !sourceAllowed(s.app, actor.ActorID, sourceID) {
			return nil, &ValidationError{Fields: map[string][]string{"source_company_id": {"Choose an organization you belong to."}}}
		}
		return CopyChart(s.app, sourceID)
	}
	return BuildChart(input.Industry, input.OrganizationType, mode == ChartMinimal, features), nil
}

func cloneFeatureMap(src map[string]bool) map[string]bool {
	out := make(map[string]bool, len(src)+1)
	for key, value := range src {
		out[key] = value
	}
	return out
}

func sourceCompanies(app core.App, userID string) ([]SourceCompany, error) {
	var rows []struct {
		ID   string `db:"id"`
		Name string `db:"name"`
		Slug string `db:"slug"`
	}
	err := app.DB().NewQuery(`
		SELECT c.id, c.name, c.slug
		FROM company_members m
		INNER JOIN companies c ON c.id = m.company
		WHERE m.user = {:user}
		  AND m.active = 1
		  AND m.revoked_at = ''
		  AND c.active = 1
		  AND c.deleted_at = ''
		ORDER BY LOWER(c.name) ASC, c.slug ASC, c.id ASC
	`).Bind(dbx.Params{"user": userID}).All(&rows)
	if err != nil {
		return nil, err
	}
	out := make([]SourceCompany, 0, len(rows))
	for _, row := range rows {
		out = append(out, SourceCompany{ID: row.ID, Name: row.Name, Slug: row.Slug})
	}
	return out, nil
}

func sourceAllowed(app core.App, userID, companyID string) bool {
	var exists int
	err := app.DB().NewQuery(`
		SELECT COUNT(*)
		FROM company_members m
		INNER JOIN companies c ON c.id = m.company
		WHERE m.user = {:user}
		  AND m.company = {:company}
		  AND m.active = 1
		  AND m.revoked_at = ''
		  AND c.active = 1
		  AND c.deleted_at = ''
	`).Bind(dbx.Params{"user": userID, "company": companyID}).Row(&exists)
	return err == nil && exists > 0
}

func applyOrganizationType(rows []ChartRow, orgType string) []ChartRow {
	orgType = strings.TrimSpace(strings.ToLower(orgType))
	if orgType != "club" && orgType != "non_profit" && orgType != "charity" {
		specs := map[string]struct{ name, subtype string }{}
		switch orgType {
		case "partnership":
			specs["3100"] = struct{ name, subtype string }{"Partner Contributions", "equity"}
			specs["3200"] = struct{ name, subtype string }{"Partner Draws", "equity"}
		case "corporation":
			specs["3100"] = struct{ name, subtype string }{"Common Stock", "equity"}
			specs["3200"] = struct{ name, subtype string }{"Shareholder Distributions", "equity"}
		default:
			specs["3100"] = struct{ name, subtype string }{"Owner Contributions", "equity"}
			specs["3200"] = struct{ name, subtype string }{"Owner Draws", "equity"}
		}
		for i := range rows {
			if spec, ok := specs[rows[i].Code]; ok {
				rows[i].Name = spec.name
				rows[i].Subtype = spec.subtype
			}
		}
		return rows
	}

	for i := range rows {
		switch rows[i].Code {
		case "3900":
			rows[i].Name = "Net Assets"
		case "3000":
			rows[i].Name = "Opening Balance Net Assets"
		}
	}
	if orgType == "club" {
		return upsertChartRows(rows, []ChartRow{
			{Code: "2510", Name: "Deferred Membership Dues", Subtype: "current_liability"},
			{Code: "3100", Name: "Unrestricted Net Assets", Subtype: "unrestricted_net_assets"},
			{Code: "4200", Name: "Membership Dues", Subtype: "income"},
		})
	}
	specs := []ChartRow{
		{Code: "2500", Name: "Deferred / Restricted Grants", Subtype: "current_liability"},
		{Code: "2510", Name: "Deferred Membership / Program Revenue", Subtype: "current_liability"},
		{Code: "3100", Name: "Unrestricted Net Assets", Subtype: "unrestricted_net_assets"},
		{Code: "3200", Name: "Restricted Net Assets", Subtype: "restricted_net_assets"},
	}
	if orgType == "charity" {
		specs = append(specs, ChartRow{Code: "3300", Name: "Endowment Net Assets", Subtype: "endowment_net_assets"})
	}
	return upsertChartRows(rows, specs)
}

func upsertChartRows(rows []ChartRow, specs []ChartRow) []ChartRow {
	index := make(map[string]int, len(rows))
	for i, row := range rows {
		index[row.Code] = i
	}
	for _, spec := range specs {
		if i, ok := index[spec.Code]; ok {
			rows[i].Name = spec.Name
			rows[i].Subtype = spec.Subtype
			rows[i].Type = AccountSeed{Subtype: spec.Subtype}.Type()
			continue
		}
		spec.DefaultSelected = true
		spec.Type = AccountSeed{Subtype: spec.Subtype}.Type()
		index[spec.Code] = len(rows)
		rows = append(rows, spec)
	}
	return rows
}

func assertUniqueChartCodes(rows []ChartRow) {
	seen := make(map[string]bool, len(rows))
	for _, row := range rows {
		if seen[row.Code] {
			panic("duplicate account code in chart template: " + row.Code)
		}
		seen[row.Code] = true
	}
}

func industryAccounts(industry string) []ChartRow {
	switch industry {
	case "contractor":
		return rows(
			r("1300", "Prepaid Expenses", "current_asset"), r("1600", "Construction Equipment", "fixed_asset"),
			r("1610", "Accumulated Depreciation — Equipment", "fixed_asset"), r("1700", "Vehicles", "fixed_asset"),
			r("1710", "Accumulated Depreciation — Vehicles", "fixed_asset"), r("2100", "Credit Card", "credit_card"),
			r("2400", "Customer Deposits & Retainage Held", "current_liability"), r("2410", "Subcontractor Holdbacks Payable", "current_liability"),
			r("3100", "Owner Contributions", "equity"), r("3200", "Owner Draws", "equity"),
			r("4000", "Construction Revenue", "income"), r("4100", "Service & Repair Income", "income"),
			r("4200", "Change Order Income", "income"), r("4900", "Other Income", "other_income"),
			r("5100", "Direct Materials", "cost_of_goods_sold"), r("5200", "Subcontractor Costs", "cost_of_goods_sold"),
			r("5300", "Direct Labour", "cost_of_goods_sold"), r("5400", "Equipment Rental", "cost_of_goods_sold"),
			r("5500", "Permits & Inspection Fees", "cost_of_goods_sold"), r("6000", "Advertising", "expense"),
			r("6010", "Bank Charges", "expense"), r("6020", "Insurance (Liability & Bonding)", "expense"),
			r("6060", "Rent", "expense"), r("6200", "Tools & Small Equipment", "expense"),
			r("6210", "Vehicle & Fuel", "expense"), r("6220", "Job Site Utilities", "expense"),
			r("6900", "Miscellaneous Expense", "other_expense"),
		)
	case "non_profit":
		return rows(
			r("1010", "Savings", "bank"), r("1300", "Prepaid Expenses", "current_asset"),
			r("1500", "Office Equipment", "fixed_asset"), r("1510", "Accumulated Depreciation", "fixed_asset"),
			r("2100", "Credit Card", "credit_card"), r("2500", "Deferred / Restricted Grants", "current_liability"),
			r("3100", "Unrestricted Net Assets", "equity"), r("3200", "Restricted Net Assets", "equity"),
			r("4000", "Donations & Contributions", "income"), r("4100", "Grant Revenue", "income"),
			r("4200", "Membership Dues", "income"), r("4300", "Fundraising Event Income", "income"),
			r("4400", "Program Service Fees", "income"), r("4900", "Investment & Other Income", "other_income"),
			r("6000", "Advertising & Outreach", "expense"), r("6020", "Insurance", "expense"),
			r("6050", "Professional Fees", "expense"), r("6060", "Rent", "expense"),
			r("6300", "Program Expenses", "expense"), r("6310", "Fundraising Expenses", "expense"),
			r("6320", "Grants & Assistance Paid", "expense"), r("6900", "Miscellaneous Expense", "other_expense"),
		)
	case "manufacturing":
		return rows(
			r("1300", "Prepaid Expenses", "current_asset"), r("1410", "Raw Materials Inventory", "inventory"),
			r("1420", "Work in Process Inventory", "inventory"), r("1430", "Finished Goods Inventory", "inventory"),
			r("1600", "Machinery & Equipment", "fixed_asset"), r("1610", "Accumulated Depreciation — Machinery", "fixed_asset"),
			r("2100", "Credit Card", "credit_card"), r("3100", "Owner / Shareholder Contributions", "equity"),
			r("3200", "Owner Draws / Dividends", "equity"), r("4000", "Product Sales", "income"),
			r("4100", "Contract Manufacturing Income", "income"), r("4900", "Other Income", "other_income"),
			r("5100", "Direct Materials Used", "cost_of_goods_sold"), r("5200", "Direct Labour", "cost_of_goods_sold"),
			r("5300", "Manufacturing Overhead Applied", "cost_of_goods_sold"), r("5400", "Freight In", "cost_of_goods_sold"),
			r("5500", "Inventory Adjustments", "cost_of_goods_sold"), r("6000", "Advertising", "expense"),
			r("6020", "Insurance", "expense"), r("6060", "Rent — Factory & Office", "expense"),
			r("6100", "Utilities", "expense"), r("6400", "Repairs & Maintenance", "expense"),
			r("6410", "Shipping & Distribution", "expense"), r("6900", "Miscellaneous Expense", "other_expense"),
		)
	case "retail":
		return rows(
			r("1010", "Savings", "bank"), r("1300", "Prepaid Expenses", "current_asset"),
			r("1500", "Store Fixtures & Equipment", "fixed_asset"), r("1510", "Accumulated Depreciation", "fixed_asset"),
			r("2100", "Credit Card", "credit_card"), r("2400", "Gift Cards Outstanding", "current_liability"),
			r("2410", "Customer Deposits", "current_liability"), r("3100", "Owner Contributions", "equity"),
			r("3200", "Owner Draws", "equity"), r("4000", "Merchandise Sales", "income"),
			r("4100", "Online Sales", "income"), r("4200", "Sales Discounts", "income"),
			r("4900", "Other Income", "other_income"), r("5100", "Cost of Merchandise Sold", "cost_of_goods_sold"),
			r("5200", "Freight In", "cost_of_goods_sold"), r("5300", "Inventory Shrinkage", "cost_of_goods_sold"),
			r("6000", "Advertising & Promotion", "expense"), r("6010", "Merchant / Card Processing Fees", "expense"),
			r("6020", "Insurance", "expense"), r("6060", "Rent", "expense"),
			r("6100", "Utilities", "expense"), r("6500", "Packaging & Supplies", "expense"),
			r("6900", "Miscellaneous Expense", "other_expense"),
		)
	case "professional_services":
		return rows(
			r("1010", "Savings", "bank"), r("1300", "Prepaid Expenses", "current_asset"),
			r("1500", "Office Equipment", "fixed_asset"), r("1510", "Accumulated Depreciation", "fixed_asset"),
			r("2100", "Credit Card", "credit_card"), r("2400", "Unearned / Retainer Revenue", "current_liability"),
			r("3100", "Owner / Partner Contributions", "equity"), r("3200", "Owner / Partner Draws", "equity"),
			r("4000", "Consulting & Service Fees", "income"), r("4100", "Reimbursable Expense Income", "income"),
			r("4900", "Other Income", "other_income"), r("5100", "Subcontractor & Direct Project Costs", "cost_of_goods_sold"),
			r("6000", "Advertising & Marketing", "expense"), r("6010", "Bank Charges", "expense"),
			r("6020", "Insurance (E&O / Liability)", "expense"), r("6040", "Office Supplies", "expense"),
			r("6050", "Professional Development & Dues", "expense"), r("6060", "Rent", "expense"),
			r("6070", "Software & Subscriptions", "expense"), r("6080", "Telephone & Internet", "expense"),
			r("6090", "Travel", "expense"), r("6900", "Miscellaneous Expense", "other_expense"),
		)
	case "health_wellness":
		return rows(
			r("1010", "Savings", "bank"), r("1300", "Prepaid Expenses", "current_asset"),
			r("1410", "Retail Product Inventory", "inventory"), r("1500", "Equipment & Fixtures", "fixed_asset"),
			r("1510", "Accumulated Depreciation", "fixed_asset"), r("2100", "Credit Card", "credit_card"),
			r("2400", "Prepaid Packages & Sessions", "current_liability"), r("2410", "Gift Cards Outstanding", "current_liability"),
			r("2420", "Tips Payable", "current_liability"), r("3100", "Owner Contributions", "equity"),
			r("3200", "Owner Draws", "equity"), r("4000", "Service & Treatment Fees", "income"),
			r("4100", "Class & Package Income", "income"), r("4200", "Retail Product Sales", "income"),
			r("4900", "Other Income", "other_income"), r("5100", "Cost of Products Sold", "cost_of_goods_sold"),
			r("6000", "Advertising & Marketing", "expense"), r("6010", "Merchant / Card Processing Fees", "expense"),
			r("6020", "Insurance (Professional Liability)", "expense"), r("6050", "Licensing & Continuing Education", "expense"),
			r("6060", "Rent", "expense"), r("6100", "Utilities", "expense"),
			r("6500", "Supplies & Consumables", "expense"), r("6900", "Miscellaneous Expense", "other_expense"),
		)
	case "restaurant":
		return rows(
			r("1010", "Savings", "bank"), r("1300", "Prepaid Expenses", "current_asset"),
			r("1410", "Food Inventory", "inventory"), r("1420", "Beverage Inventory", "inventory"),
			r("1500", "Kitchen Equipment & Fixtures", "fixed_asset"), r("1510", "Accumulated Depreciation", "fixed_asset"),
			r("2100", "Credit Card", "credit_card"), r("2400", "Gift Cards Outstanding", "current_liability"),
			r("2420", "Tips Payable", "current_liability"), r("3100", "Owner Contributions", "equity"),
			r("3200", "Owner Draws", "equity"), r("4000", "Food Sales", "income"),
			r("4100", "Beverage Sales", "income"), r("4200", "Catering & Events Income", "income"),
			r("4900", "Other Income", "other_income"), r("5100", "Cost of Food Sold", "cost_of_goods_sold"),
			r("5200", "Cost of Beverage Sold", "cost_of_goods_sold"), r("6000", "Advertising & Promotion", "expense"),
			r("6010", "Merchant / Card Processing Fees", "expense"), r("6020", "Insurance", "expense"),
			r("6060", "Rent", "expense"), r("6100", "Utilities", "expense"),
			r("6500", "Kitchen Supplies & Smallwares", "expense"), r("6510", "Cleaning & Sanitation", "expense"),
			r("6900", "Miscellaneous Expense", "other_expense"),
		)
	case "real_estate":
		return rows(
			r("1010", "Savings", "bank"), r("1300", "Prepaid Expenses", "current_asset"),
			r("1500", "Office Equipment", "fixed_asset"), r("1510", "Accumulated Depreciation", "fixed_asset"),
			r("1800", "Trust / Escrow Bank Account", "bank"), r("2100", "Credit Card", "credit_card"),
			r("2400", "Security Deposits Held", "current_liability"), r("2410", "Owner / Tenant Funds Held in Trust", "current_liability"),
			r("3100", "Owner / Partner Contributions", "equity"), r("3200", "Owner / Partner Draws", "equity"),
			r("4000", "Commission Income", "income"), r("4100", "Rental Income", "income"),
			r("4200", "Property Management Fees", "income"), r("4900", "Other Income", "other_income"),
			r("5100", "Agent Commission Splits", "cost_of_goods_sold"), r("6000", "Advertising & Listings", "expense"),
			r("6010", "Bank Charges", "expense"), r("6020", "Insurance", "expense"),
			r("6050", "Licensing & Dues", "expense"), r("6060", "Rent — Office", "expense"),
			r("6210", "Vehicle & Travel", "expense"), r("6400", "Repairs & Maintenance", "expense"),
			r("6900", "Miscellaneous Expense", "other_expense"),
		)
	case "freelancer":
		return rows(
			r("1010", "Savings", "bank"), r("1300", "Prepaid Expenses", "current_asset"),
			r("1500", "Equipment & Gear", "fixed_asset"), r("1510", "Accumulated Depreciation", "fixed_asset"),
			r("2100", "Credit Card", "credit_card"), r("2400", "Client Deposits / Unearned Income", "current_liability"),
			r("3100", "Owner Contributions", "equity"), r("3200", "Owner Draws", "equity"),
			r("4000", "Service Income", "income"), r("4100", "Project & Licensing Income", "income"),
			r("4900", "Other Income", "other_income"), r("6000", "Advertising & Marketing", "expense"),
			r("6010", "Bank & Payment Fees", "expense"), r("6040", "Office Supplies", "expense"),
			r("6050", "Professional Development & Dues", "expense"), r("6060", "Rent / Coworking", "expense"),
			r("6070", "Software & Subscriptions", "expense"), r("6080", "Telephone & Internet", "expense"),
			r("6090", "Travel", "expense"), r("6200", "Contract Labour & Outsourcing", "expense"),
			r("6900", "Miscellaneous Expense", "other_expense"),
		)
	default:
		return rows(
			r("1010", "Savings", "bank"), r("1300", "Prepaid Expenses", "current_asset"),
			r("1500", "Office Equipment", "fixed_asset"), r("1510", "Accumulated Depreciation", "fixed_asset"),
			r("2100", "Credit Card", "credit_card"), r("3100", "Owner Contributions", "equity"),
			r("3200", "Owner Draws", "equity"), r("4000", "Sales", "income"),
			r("4100", "Services", "income"), r("4900", "Other Income", "other_income"),
			r("6000", "Advertising", "expense"), r("6010", "Bank Charges", "expense"),
			r("6020", "Insurance", "expense"), r("6030", "Meals & Entertainment", "expense"),
			r("6040", "Office Supplies", "expense"), r("6050", "Professional Fees", "expense"),
			r("6060", "Rent", "expense"), r("6070", "Software & Subscriptions", "expense"),
			r("6080", "Telephone & Internet", "expense"), r("6090", "Travel", "expense"),
			r("6100", "Utilities", "expense"), r("6900", "Miscellaneous Expense", "other_expense"),
		)
	}
}

func r(code, name, subtype string) ChartRow {
	return ChartRow{
		Code: code, Name: name, Subtype: subtype,
		Type: AccountSeed{Subtype: subtype}.Type(),
	}
}

func rows(values ...ChartRow) []ChartRow { return values }
