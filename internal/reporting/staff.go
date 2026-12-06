package reporting

import "github.com/compdani/lineledger/internal/access"

// StaffBuilders returns the report implementations shared by interactive and scheduled runs.
func StaffBuilders(policy *access.Access) map[string]Builder {
	builders := map[string]Builder{
		"reports.general-ledger":                     GeneralLedger,
		"reports.transactions":                       Transactions,
		"reports.sales-by-customer":                  SalesSummary("contact"),
		"reports.sales-by-customer-detail":           SalesCustomerDetail,
		"reports.sales-by-item":                      SalesSummary("item"),
		"reports.sales-by-rep":                       SalesSummary("sales_rep"),
		"reports.sales-by-rep-detail":                SalesRepDetail,
		"reports.purchases-by-vendor":                PurchaseSummary("contact"),
		"reports.purchases-by-item":                  PurchaseSummary("item"),
		"reports.open-purchase-orders":               OpenPurchaseOrders,
		"reports.income-statement":                   IncomeStatement,
		"reports.statement-of-operations":            StatementOfOperations,
		"reports.statement-of-changes-in-net-assets": NetAssetRollForward,
		"reports.profit-insights":                    ProfitInsights,
		"reports.cash-flow":                          CashFlow,
		"reports.cash-flow-forecast":                 CashFlowForecast,
		"reports.cash-on-hand":                       CashOnHand,
		"reports.budget-vs-actual":                   BudgetVsActual,
		"reports.budget-overview":                    BudgetOverview,
		"reports.budget-vs-actual-by-month":          BudgetVsActualByMonth,
		"reports.ar-aging":                           Aging(true),
		"reports.ap-aging":                           Aging(false),
		"reports.open-invoices":                      OpenDocuments(true),
		"reports.open-bills":                         OpenDocuments(false),
		"reports.unattributed-ar":                    UnattributedAR,
		"reports.vendor-activity":                    VendorActivity,
		"reports.form-1099":                          Form1099,
		"reports.contact-statement":                  ContactStatement,
		"reports.inventory-stock-status":             InventoryStockStatus,
		"reports.sales-tax":                          SalesTax,
		"reports.account-list":                       AccountList,
		"reports.audit-log":                          AuditLog,
		"reports.customer-contact-list":              ContactList(true),
		"reports.vendor-contact-list":                ContactList(false),
		"reports.donations-by-donor":                 DonationsByDonor,
		"reports.donations-by-fund":                  DonationsByFund,
		"reports.grants-summary":                     GrantsSummary,
		"reports.membership-roster":                  MembershipRoster,
		"reports.membership-revenue-by-level":        MembershipRevenueByLevel,
		"payroll.reports.register":                   PayrollRegister,
	}
	legacy := LegacyBuilders(policy)
	for key, builder := range legacy {
		builders[key] = builder
	}
	builders["reports.statement-of-financial-position"] = legacy["reports.balance-sheet"]
	return builders
}
