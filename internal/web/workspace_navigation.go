package web

import (
	"encoding/base64"
	"strings"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/companies"
	"github.com/compdani/lineledger/internal/reporting"
)

func workspaceNavigation(workspace *workspaceAccess, groups []navigationGroup, available func(string) bool) navigationResponse {
	company := workspace.tenant.Company
	response := navigationResponse{
		Groups: groups, CompanyDisplayName: company.GetString("brand_name"),
		CompanyInitials: company.GetString("brand_initials"), CompanyTextColor: company.GetString("brand_text_color"),
		CompanyBackground: company.GetString("brand_background_color"),
	}
	if response.CompanyDisplayName == "" {
		response.CompanyDisplayName = company.GetString("name")
	}
	if company.GetString(companies.BrandingLogo) != "" {
		data, mime, err := companies.BrandingLogoBytes(workspace.app, company, companies.BrandingLogo)
		if err == nil && strings.HasPrefix(mime, "image/") {
			response.CompanyLogoURL = "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(data)
		}
	}
	for i := range response.Groups {
		group := &response.Groups[i]
		for j := range group.Items {
			item := &group.Items[j]
			item.Icon = navigationIcons[item.Key]
		}
		if group.Key == "reports" {
			group.Items = append(group.Items, navigationFavorites(workspace, available)...)
		}
	}
	return response
}

func navigationFavorites(workspace *workspaceAccess, available func(string) bool) []navigationItem {
	company := workspace.tenant.Company
	records, err := workspace.app.FindRecordsByFilter(reportFavorites,
		"company = {:company} && user = {:user}", "report_key,id", 0, 0,
		dbx.Params{"company": company.Id, "user": workspace.tenant.Principal.ActorID})
	if err != nil || len(records) == 0 {
		return nil
	}
	categories, err := reporting.Catalog(workspace.app, workspace.tenant, APIPrefix, available)
	if err != nil {
		return nil
	}
	visible := make(map[string]reporting.Definition)
	for _, category := range categories {
		for _, report := range category.Reports {
			if report.Available && report.CompanyScoped && strings.HasPrefix(report.Path, "/reports/") {
				visible[report.Key] = report
			}
			if report.Key == "payroll.reports.register" && workspace.can(auth.SectionPayroll) {
				report.Path = "/payroll/reports/register"
				visible[report.Key] = report
			}
		}
	}
	favorites := make([]navigationItem, 0, len(records))
	for _, record := range records {
		if report, ok := visible[record.GetString("report_key")]; ok {
			favorites = append(favorites, navigationItem{Key: "favorite." + report.Key, Label: report.Label,
				Icon: report.Icon, Path: "/" + company.GetString("slug") + report.Path})
		}
	}
	return favorites
}

// Keys stay stable for users who already saved navigation preferences.
var navigationIcons = map[string]string{
	"banking.register": "building-library", "banking.cheques": "check",
	"banking.deposits": "banknotes", "banking.transfers": "arrows-right-left",
	"fundraising.donations": "gift", "fundraising.grants": "banknotes",
	"sales.customers": "users", "sales.members": "identification", "sales.estimates": "clipboard-document-list",
	"sales.invoice_templates": "document-duplicate", "sales.sales_orders": "clipboard-document-check", "sales.invoices": "document-text",
	"sales.sales_receipts": "currency-dollar", "sales.credit_memos": "receipt-refund", "sales.receipts": "banknotes",
	"sales.recurring_invoices": "arrow-path",
	"purchases.vendors":        "building-storefront", "purchases.purchase_orders": "clipboard-document-check", "purchases.bills": "document-text",
	"purchases.bill_payments": "credit-card", "purchases.vendor_credits": "receipt-refund", "purchases.expenses": "banknotes", "purchases.recurring_bills": "arrow-path",
	"inventory.stock_on_hand": "archive-box", "inventory.adjustments": "adjustments-horizontal", "employees.employees": "identification", "employees.reimbursements": "receipt-percent",
	"payroll.staff_calendar": "calendar-days", "payroll.overview": "banknotes", "payroll.employee_setup": "identification", "payroll.pay_runs": "calendar-days", "payroll.register": "clipboard-document-check",
	"accounting.chart_of_accounts": "book-open", "accounting.journal": "document-text", "accounting.journal_templates": "document-duplicate",
	"accounting.recurring_entries": "arrow-path", "accounting.fixed_assets": "cube", "accounting.opening_balances": "scale",
	"reports.all_reports": "chart-bar", "reports.budgets": "calculator",
	"documents.repository": "folder", "documents.attachments": "paper-clip", "documents.inbox": "inbox-arrow-down",
}
