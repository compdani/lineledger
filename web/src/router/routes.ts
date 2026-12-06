import type { RouteLocation, RouteRecordRaw } from 'vue-router'
import AgingReportView from '@/views/AgingReportView.vue'
import BankReconciliationsView from '@/views/BankReconciliationsView.vue'
import BankRulesView from '@/views/BankRulesView.vue'
import BankStatementImportsView from '@/views/BankStatementImportsView.vue'
import BudgetsView from '@/views/BudgetsView.vue'
import BankingView from '@/views/BankingView.vue'
import BillsView from '@/views/BillsView.vue'
import BillPaymentsView from '@/views/BillPaymentsView.vue'
import CustomerStatementView from '@/views/CustomerStatementView.vue'
import BankingReviewView from '@/views/BankingReviewView.vue'
import ChartOfAccountsView from '@/views/ChartOfAccountsView.vue'
import ChequesView from '@/views/ChequesView.vue'
import CreditMemosView from '@/views/CreditMemosView.vue'
import DepositsView from '@/views/DepositsView.vue'
import FinancialStatementsView from '@/views/FinancialStatementsView.vue'
import ExpensesView from '@/views/ExpensesView.vue'
import FixedAssetsView from '@/views/FixedAssetsView.vue'
import InvoiceSettingsView from '@/views/InvoiceSettingsView.vue'
import InventorySettingsView from '@/views/InventorySettingsView.vue'
import OtherNamesView from '@/views/OtherNamesView.vue'
import PayrollSettingsView from '@/views/PayrollSettingsView.vue'
import CompanyPickerView from '@/views/CompanyPickerView.vue'
import CompanySettingsView from '@/views/CompanySettingsView.vue'
import CompanySetupView from '@/views/CompanySetupView.vue'
import CurrencySettingsView from '@/views/CurrencySettingsView.vue'
import SettingsListsView from '@/views/SettingsListsView.vue'
import DocsView from '@/views/DocsView.vue'
import EstimatesView from '@/views/EstimatesView.vue'
import ContactsView from '@/views/ContactsView.vue'
import DonationsView from '@/views/DonationsView.vue'
import GrantsView from '@/views/GrantsView.vue'
import MembersView from '@/views/MembersView.vue'
import MembershipLevelsView from '@/views/MembershipLevelsView.vue'
import ConfirmEmailChangeView from '@/views/ConfirmEmailChangeView.vue'
import ConfirmPasswordResetView from '@/views/ConfirmPasswordResetView.vue'
import ConfirmVerificationView from '@/views/ConfirmVerificationView.vue'
import ForgotPasswordView from '@/views/ForgotPasswordView.vue'
import HomeRedirectView from '@/views/HomeRedirectView.vue'
import InvoicesView from '@/views/InvoicesView.vue'
import SalesReceiptsView from '@/views/SalesReceiptsView.vue'
import SalesOrdersView from '@/views/SalesOrdersView.vue'
import InventoryView from '@/views/InventoryView.vue'
import JournalEntriesView from '@/views/JournalEntriesView.vue'
import JournalEntryTemplatesView from '@/views/JournalEntryTemplatesView.vue'
import InvitationAcceptView from '@/views/InvitationAcceptView.vue'
import InsightsView from '@/views/InsightsView.vue'
import VerificationView from '@/views/VerificationView.vue'
import LegalAcceptanceView from '@/views/LegalAcceptanceView.vue'
import NotFoundView from '@/views/NotFoundView.vue'
import PayrollEmployeesView from '@/views/PayrollEmployeesView.vue'
import PayrollView from '@/views/PayrollView.vue'
import PayRunsView from '@/views/PayRunsView.vue'
import PaySchedulesView from '@/views/PaySchedulesView.vue'
import StaffCalendarView from '@/views/StaffCalendarView.vue'
import TimeEntriesView from '@/views/TimeEntriesView.vue'
import TimeOffPoliciesView from '@/views/TimeOffPoliciesView.vue'
import TimeOffRequestsView from '@/views/TimeOffRequestsView.vue'
import PurchaseOrdersView from '@/views/PurchaseOrdersView.vue'
import RegisterView from '@/views/RegisterView.vue'
import RemindersView from '@/views/RemindersView.vue'
import PortalView from '@/views/PortalView.vue'
import ProfileView from '@/views/ProfileView.vue'
import OpeningBalancesView from '@/views/OpeningBalancesView.vue'
import QuickBooksImportView from '@/views/QuickBooksImportView.vue'
import ReceiptsView from '@/views/ReceiptsView.vue'
import RecurringDocumentsView from '@/views/RecurringDocumentsView.vue'
import RecurringJournalsView from '@/views/RecurringJournalsView.vue'
import ReimbursementsView from '@/views/ReimbursementsView.vue'
import SessionErrorView from '@/views/SessionErrorView.vue'
import StaffLoginView from '@/views/StaffLoginView.vue'
import TaxReturnsView from '@/views/TaxReturnsView.vue'
import VendorCreditsView from '@/views/VendorCreditsView.vue'
import TransfersView from '@/views/TransfersView.vue'
import ReportCatalogView from '@/views/ReportCatalogView.vue'
import ReportGroupsView from '@/views/ReportGroupsView.vue'
import ReportViewer from '@/views/ReportViewer.vue'
import ReportPrintView from '@/views/ReportPrintView.vue'
import SavedReportsView from '@/views/SavedReportsView.vue'
import CombinedReportView from '@/views/CombinedReportView.vue'
import CombinedSectionsView from '@/views/CombinedSectionsView.vue'
import ManagementReportsView from '@/views/ManagementReportsView.vue'
import ReportSectionsView from '@/views/ReportSectionsView.vue'
import ItemHistoryView from '@/views/ItemHistoryView.vue'

export const routes: RouteRecordRaw[] = [
  {
    path: '/',
    name: 'home',
    component: HomeRedirectView,
    meta: { audience: 'staff', title: 'staffTitle' },
  },
  {
    path: '/login',
    name: 'staff-login',
    component: StaffLoginView,
    meta: { title: 'staffTitle' },
  },
  {
    path: '/forgot-password',
    name: 'forgot-password',
    component: ForgotPasswordView,
    meta: { title: 'resetTitle' },
  },
  {
    path: '/auth/confirm-verification',
    name: 'confirm-verification',
    component: ConfirmVerificationView,
    meta: { title: 'verifyTitle' },
  },
  {
    path: '/auth/confirm-password-reset',
    name: 'confirm-password-reset',
    component: ConfirmPasswordResetView,
    meta: { title: 'resetConfirmTitle' },
  },
  {
    path: '/auth/confirm-email-change',
    name: 'confirm-email-change',
    component: ConfirmEmailChangeView,
    meta: { title: 'emailChangeTitle' },
  },
  {
    path: '/register',
    name: 'staff-register',
    component: RegisterView,
    meta: { title: 'registrationTitle' },
  },
  {
    path: '/invitations/:token/accept',
    name: 'invitation-accept',
    component: InvitationAcceptView,
    meta: { title: 'invitationTitle' },
  },
  {
    path: '/verification',
    name: 'verification',
    component: VerificationView,
    meta: { title: 'verificationTitle' },
  },
  {
    path: '/legal/accept',
    name: 'legal-accept',
    component: LegalAcceptanceView,
    meta: { audience: 'staff', title: 'legalTitle' },
  },
  {
    path: '/companies',
    name: 'companies',
    component: CompanyPickerView,
    meta: { audience: 'staff', title: 'companiesTitle' },
  },
  {
    // Laravel's first-company welcome wizard. EnsureUserHasCompany sends a
    // staff user with no company here.
    path: '/welcome',
    name: 'welcome',
    component: CompanySetupView,
    meta: { audience: 'staff', title: 'companySetupTitle' },
  },
  {
    // Laravel's companies.setup route (add a company while already a member).
    path: '/companies/new',
    name: 'companies-new',
    component: CompanySetupView,
    meta: { audience: 'staff', title: 'companySetupTitle' },
  },
  {
    path: '/companies/restore',
    name: 'companies-restore',
    component: () => import('@/views/CompanyRestoreView.vue'),
    meta: { audience: 'staff', title: 'companiesRestoreTitle' },
  },
  {
    path: '/settings/companies/:company',
    name: 'companies-edit-legacy',
    redirect: (to) => ({
      name: 'settings-company',
      params: { company: to.params.company },
      query: to.query,
    }),
    meta: { audience: 'staff', title: 'companySettingsTitle' },
  },
  { path: '/settings', redirect: '/settings/profile' },
  {
    path: '/settings/companies',
    name: 'settings-companies',
    component: () => import('@/views/CompaniesView.vue'),
    meta: { audience: 'staff', title: 'companiesTitle' },
  },
  {
    path: '/settings/security',
    name: 'security-settings',
    component: () => import('@/views/SecuritySettingsView.vue'),
    meta: { audience: 'staff', title: 'settingsSecurity' },
  },
  {
    path: '/settings/security/authorized-apps',
    name: 'authorized-apps',
    component: () => import('@/views/AuthorizedAppsView.vue'),
    meta: { audience: 'staff', title: 'authorizedAppsTitle' },
  },
  {
    path: '/two-factor-confirm',
    name: 'two-factor-reconfirm',
    component: () => import('@/views/TwoFactorReconfirmView.vue'),
    meta: { audience: 'staff', title: 'settingsStepUpTitle' },
  },
  {
    path: '/settings/appearance',
    name: 'appearance-settings',
    component: () => import('@/views/AppearanceView.vue'),
    meta: { audience: 'staff', title: 'settingsAppearance' },
  },
  {
    path: '/settings/navigation',
    name: 'navigation-settings',
    component: () => import('@/views/NavigationSettingsView.vue'),
    meta: { audience: 'staff', title: 'settingsNavigation' },
  },
  {
    path: '/settings/inbox-email',
    name: 'settings-inbox-email',
    component: () => import('@/views/InboxEmailSettingsView.vue'),
    meta: { audience: 'staff', title: 'inboxEmailHeading' },
  },
  {
    path: '/settings/legal',
    name: 'legal-settings',
    component: () => import('@/views/LegalSettingsView.vue'),
    meta: { audience: 'staff', title: 'settingsLegal' },
  },
  {
    path: '/support',
    name: 'support',
    component: () => import('@/views/SupportView.vue'),
    meta: { audience: 'staff', title: 'supportTitle' },
  },
  {
    path: '/support/:id',
    name: 'support-ticket',
    component: () => import('@/views/SupportTicketView.vue'),
    meta: { audience: 'staff', title: 'supportTitle' },
  },
  {
    path: '/admin',
    name: 'admin-dashboard',
    component: () => import('@/admin/AdminDashboardView.vue'),
    meta: { audience: 'staff', title: 'adminOverview' },
  },
  {
    path: '/admin/security',
    name: 'admin-security',
    component: () => import('@/admin/AdminSecurityView.vue'),
    meta: { audience: 'staff', title: 'adminSecurity' },
  },
  {
    path: '/admin/settings',
    name: 'admin-settings',
    component: () => import('@/admin/AdminSettingsView.vue'),
    meta: { audience: 'staff', title: 'adminFeatureToggles' },
  },
  {
    path: '/admin/mail',
    name: 'admin-mail',
    component: () => import('@/admin/AdminMailView.vue'),
    meta: { audience: 'staff', title: 'adminMail' },
  },
  {
    path: '/admin/confirm-password',
    name: 'admin-confirm-password',
    component: () => import('@/admin/AdminConfirmPasswordView.vue'),
    meta: { audience: 'staff', title: 'confirmPassword' },
  },
  {
    path: '/admin/users',
    name: 'admin-users',
    component: () => import('@/admin/AdminUsersView.vue'),
    meta: { audience: 'staff', title: 'adminUsers' },
  },
  {
    path: '/admin/support',
    name: 'admin-support',
    component: () => import('@/admin/AdminSupportView.vue'),
    meta: { audience: 'staff', title: 'adminSupport' },
  },
  {
    path: '/admin/support/:id',
    name: 'admin-support-ticket',
    component: () => import('@/admin/AdminSupportTicketView.vue'),
    meta: { audience: 'staff', title: 'adminSupport' },
  },
  {
    path: '/admin/companies',
    name: 'admin-companies',
    component: () => import('@/admin/AdminCompaniesView.vue'),
    meta: { audience: 'staff', title: 'adminCompanies' },
  },
  {
    path: '/admin/companies/:id',
    name: 'admin-company',
    component: () => import('@/admin/AdminCompanyView.vue'),
    meta: { audience: 'staff', title: 'adminCompanies' },
  },
  {
    path: '/oauth/consent',
    name: 'oauth-consent',
    component: () => import('@/views/OAuthConsentView.vue'),
    meta: { audience: 'staff', title: 'oauthConsentTitle' },
  },
  {
    path: '/docs',
    redirect: '/docs/getting-started',
  },
  {
    path: '/docs/:slug',
    name: 'docs',
    component: DocsView,
    meta: { audience: 'staff', title: 'docsTitle' },
  },
  {
    path: '/settings/profile',
    name: 'profile',
    component: ProfileView,
    meta: { audience: 'staff', title: 'profileTitle' },
  },
  {
    path: '/:company/documents',
    name: 'documents',
    component: () => import('@/views/DocumentsView.vue'),
    meta: { audience: 'staff', title: 'documentsHeading' },
  },
  {
    path: '/:company/documents/attached',
    name: 'documents-attached',
    component: () => import('@/views/AttachmentIndexView.vue'),
    meta: { audience: 'staff', title: 'attachmentIndexHeading' },
  },
  {
    path: '/:company/documents/folders/:id',
    name: 'documents-folder',
    component: () => import('@/views/DocumentFolderView.vue'),
    meta: { audience: 'staff', title: 'documentsHeading' },
  },
  {
    path: '/:company/inbox',
    name: 'inbox',
    component: () => import('@/views/InboxView.vue'),
    meta: { audience: 'staff', title: 'inboxHeading' },
  },
  {
    path: '/:company/inbox/:id',
    name: 'inbox-item',
    component: () => import('@/views/InboxItemView.vue'),
    meta: { audience: 'staff', title: 'inboxReviewHeading' },
  },
  {
    path: '/:company/insights',
    name: 'insights',
    component: InsightsView,
    meta: { audience: 'staff', title: 'insightsTitle' },
  },
  {
    path: '/:company/dashboard',
    name: 'staff-home',
    component: () => import('@/views/StaffHomeView.vue'),
    meta: { audience: 'staff', title: 'dashboard' },
  },
  {
    path: '/:company/settings/backup-and-export',
    name: 'settings-backup',
    component: () => import('@/views/BackupExportView.vue'),
    meta: { audience: 'staff', title: 'settingsBackupTitle' },
  },
  {
    path: '/:company/settings/company',
    name: 'settings-company',
    component: CompanySettingsView,
    meta: { audience: 'staff', title: 'companySettingsTitle' },
  },
  {
    path: '/:company/settings/currencies',
    name: 'settings-currencies',
    component: CurrencySettingsView,
    meta: { audience: 'staff', title: 'currenciesTitle' },
  },
  {
    path: '/:company/settings/invoices',
    name: 'settings-invoices',
    component: InvoiceSettingsView,
    meta: { audience: 'staff', title: 'invoiceSettingsTitle' },
  },
  {
    path: '/:company/settings/inventory',
    name: 'settings-inventory',
    component: InventorySettingsView,
    meta: { audience: 'staff', title: 'inventorySettingsTitle' },
  },
  {
    path: '/:company/settings/lists/other-names',
    name: 'settings-other-names',
    component: OtherNamesView,
    meta: { audience: 'staff', title: 'otherNamesTitle' },
  },
  {
    path: '/:company/settings/payroll',
    name: 'settings-payroll',
    component: PayrollSettingsView,
    meta: { audience: 'staff', title: 'payrollSettingsTitle' },
  },
  {
    path: '/:company/settings/lists',
    name: 'settings-lists',
    component: SettingsListsView,
    meta: { audience: 'staff', title: 'listsTitle' },
  },
  {
    path: '/:company/settings/lists/membership-levels',
    name: 'settings-membership-levels',
    component: MembershipLevelsView,
    meta: { audience: 'staff', title: 'membershipLevelsTitle' },
  },
  {
    path: '/:company/settings/lists/form-styles',
    name: 'form-styles',
    component: () => import('@/views/FormStylesView.vue'),
    meta: { audience: 'staff', title: 'formStylesTitle' },
  },
  // Laravel exposes one settings route per list; the ported screen combines
  // them into tabs. Keep the old deep links working and select the tab.
  ...(['payment-terms', 'payment-methods', 'tax-codes', 'classifications', 'locations', 'funds', 'item-categories', 'asset-categories', 'items'] as const).map(
    (list) => ({
      path: `/:company/settings/lists/${list}`,
      redirect: (to: RouteLocation) => ({
        name: 'settings-lists',
        params: { company: to.params.company },
        query: { tab: list },
      }),
    }),
  ),
  {
    path: '/settings/report-groups',
    name: 'report-groups-index',
    component: ReportGroupsView,
    meta: { audience: 'staff', title: 'reportGroupsTitle' },
  },
  {
    path: '/settings/report-groups/:group/edit',
    name: 'report-groups-edit',
    component: ReportGroupsView,
    meta: { audience: 'staff', title: 'reportGroupEditTitle' },
  },
  ...[
    { path: 'income-statement', report: 'income-statement', name: 'combined-income-statement' },
    { path: 'balance-sheet', report: 'balance-sheet', name: 'combined-balance-sheet' },
    { path: 'cash-flow', report: 'cash-flow', name: 'combined-cash-flow' },
    { path: 'trial-balance', report: 'trial-balance', name: 'combined-trial-balance' },
  ].map(({ path, report, name }): RouteRecordRaw => ({
    path: `/:company/report-groups/:group/${path}`,
    name,
    component: CombinedReportView,
    props: { report },
    meta: { audience: 'staff', title: 'reportGroupsTitle' },
  })),
  ...[
    { path: 'income-statement', statement: 'income-statement', name: 'combined-income-statement-sections' },
    { path: 'balance-sheet', statement: 'balance-sheet', name: 'combined-balance-sheet-sections' },
    { path: 'cash-flow', statement: 'cash-flow', name: 'combined-cash-flow-sections' },
  ].map(({ path, statement, name }): RouteRecordRaw => ({
    path: `/:company/report-groups/:group/${path}/sections`,
    name,
    component: CombinedSectionsView,
    props: { statement },
    meta: { audience: 'staff', title: 'reportGroupsTitle' },
  })),
  {
    path: '/:company/customers/:id/statement',
    name: 'customer-statement-page',
    component: CustomerStatementView,
    meta: { audience: 'staff', title: 'statementTitle' },
  },
  {
    path: '/:company/customers',
    name: 'customers',
    component: ContactsView,
    props: { initialRole: 'customer' },
    meta: { audience: 'staff', title: 'customersTitle' },
  },
  {
    path: '/:company/vendors',
    name: 'vendors',
    component: ContactsView,
    props: { initialRole: 'vendor' },
    meta: { audience: 'staff', title: 'vendorsTitle' },
  },
  {
    path: '/:company/employees',
    name: 'employees',
    component: ContactsView,
    props: { initialRole: 'employee' },
    meta: { audience: 'staff', title: 'employeesTitle' },
  },
  {
    path: '/:company/contacts',
    alias: '/:company/contacts/:contact?',
    name: 'contacts',
    component: ContactsView,
    meta: { audience: 'staff', title: 'contactsTitle' },
  },
  ...['', 'trial-balance', 'receivables', 'payables', 'cheques', 'deposits'].map((step): RouteRecordRaw => ({
    path: `/:company/opening-balances${step ? '/' + step : ''}`,
    name: `opening-balances-${step}`,
    component: OpeningBalancesView,
    meta: { audience: 'staff', title: 'openingBalancesTitle' },
  })),
  {
    path: '/:company/import-from-quickbooks',
    name: 'quickbooks-import',
    component: QuickBooksImportView,
    meta: { audience: 'staff', title: 'quickbooksImportTitle' },
  },
  {
    path: '/:company/banking',
    name: 'banking',
    component: BankingView,
    meta: { audience: 'staff', title: 'bankingTitle' },
  },
  {
    path: '/:company/banking/review',
    name: 'banking-review',
    component: BankingReviewView,
    meta: { audience: 'staff', title: 'reviewTitle' },
  },
  {
    path: '/:company/banking/register',
    name: 'banking-register',
    component: BankingView,
    meta: { audience: 'staff', title: 'bankingTabRegister' },
  },
  {
    path: '/:company/transfers',
    name: 'banking-transfers',
    component: TransfersView,
    meta: { audience: 'staff', title: 'transfersTitle' },
  },
  {
    path: '/:company/transfers/create',
    name: 'banking-transfers-create',
    component: TransfersView,
    meta: { audience: 'staff', title: 'transfersTitle' },
  },
  {
    path: '/:company/transfers/:id',
    name: 'banking-transfers-show',
    component: TransfersView,
    meta: { audience: 'staff', title: 'transfersTitle' },
  },
  {
    path: '/:company/transfers/:id/edit',
    name: 'banking-transfers-edit',
    component: TransfersView,
    meta: { audience: 'staff', title: 'transfersTitle' },
  },
  {
    path: '/:company/cheques',
    name: 'cheques',
    component: ChequesView,
    meta: { audience: 'staff', title: 'chequesTitle' },
  },
  {
    path: '/:company/cheques/create',
    name: 'cheques-create',
    component: ChequesView,
    meta: { audience: 'staff', title: 'chequesCreateHeading' },
  },
  {
    path: '/:company/cheques/:id',
    name: 'cheques-show',
    component: ChequesView,
    meta: { audience: 'staff', title: 'chequesTitle' },
  },
  {
    path: '/:company/cheques/:id/edit',
    name: 'cheques-edit',
    component: ChequesView,
    meta: { audience: 'staff', title: 'chequesEditHeading' },
  },
  {
    path: '/:company/deposits',
    name: 'deposits',
    component: DepositsView,
    meta: { audience: 'staff', title: 'depositsTitle' },
  },
  {
    path: '/:company/deposits/create',
    name: 'deposits-create',
    component: DepositsView,
    meta: { audience: 'staff', title: 'depositsCreateHeading' },
  },
  {
    path: '/:company/deposits/:id',
    name: 'deposits-show',
    component: DepositsView,
    meta: { audience: 'staff', title: 'depositsTitle' },
  },
  {
    path: '/:company/deposits/:id/edit',
    name: 'deposits-edit',
    component: DepositsView,
    meta: { audience: 'staff', title: 'depositsEditHeading' },
  },
  {
    path: '/:company/banking/reconcile',
    name: 'banking-reconcile',
    component: BankReconciliationsView,
    meta: { audience: 'staff', title: 'reconcileTitle' },
  },
  {
    path: '/:company/banking/reconciliations/:id',
    name: 'banking-reconciliation-show',
    component: BankReconciliationsView,
    meta: { audience: 'staff', title: 'reconcileTitle' },
  },
  {
    path: '/:company/banking/rules',
    name: 'banking-rules',
    component: BankRulesView,
    meta: { audience: 'staff', title: 'bankRulesTitle' },
  },
  {
    path: '/:company/banking/imports',
    name: 'banking-statement-imports',
    component: BankStatementImportsView,
    meta: { audience: 'staff', title: 'statementImportTitle' },
  },
  {
    path: '/:company/banking/imports/:id',
    name: 'banking-statement-import',
    component: BankStatementImportsView,
    meta: { audience: 'staff', title: 'statementImportTitle' },
  },
  {
    path: '/:company/banking/import',
    name: 'banking-import-legacy',
    redirect: (to) => ({
      name: 'banking-statement-imports',
      params: { company: to.params.company },
      query: to.query,
    }),
    meta: { audience: 'staff', title: 'statementImportTitle' },
  },
  {
    path: '/:company/inventory',
    name: 'inventory',
    component: InventoryView,
    meta: { audience: 'staff', title: 'inventoryTitle' },
  },
  {
    path: '/:company/inventory/adjustments',
    name: 'inventory-adjustments',
    component: InventoryView,
    meta: { audience: 'staff', title: 'inventoryAdjustmentsHeading' },
  },
  {
    path: '/:company/inventory/items/:id',
    name: 'inventory-item-history',
    component: ItemHistoryView,
    meta: { audience: 'staff', title: 'inventoryTitle' },
  },
  {
    path: '/:company/accounting/accounts',
    name: 'accounting-accounts',
    component: ChartOfAccountsView,
    meta: { audience: 'staff', title: 'accountsTitle' },
  },
  {
    path: '/:company/accounting/journal-entries',
    alias: '/:company/accounting/journal-entries/:entry?',
    name: 'accounting-journals',
    component: JournalEntriesView,
    meta: { audience: 'staff', title: 'journalsTitle' },
  },
  {
    path: '/:company/journal-entry-templates',
    name: 'journal-entry-templates',
    component: JournalEntryTemplatesView,
    meta: { audience: 'staff', title: 'journalTemplatesTitle' },
  },
  {
    path: '/:company/journal-entry-templates/create',
    name: 'journal-entry-templates-create',
    component: JournalEntryTemplatesView,
    meta: { audience: 'staff', title: 'journalTemplatesTitle' },
  },
  {
    path: '/:company/journal-entry-templates/:id/edit',
    name: 'journal-entry-templates-edit',
    component: JournalEntryTemplatesView,
    meta: { audience: 'staff', title: 'journalTemplatesTitle' },
  },
  {
    path: '/:company/recurring-journal',
    name: 'recurring-journal',
    component: RecurringJournalsView,
    meta: { audience: 'staff', title: 'recurringJournalsTitle' },
  },
  {
    path: '/:company/recurring-journal/create',
    name: 'recurring-journal-create',
    component: RecurringJournalsView,
    meta: { audience: 'staff', title: 'recurringJournalsTitle' },
  },
  {
    path: '/:company/recurring-journal/:id/edit',
    name: 'recurring-journal-edit',
    component: RecurringJournalsView,
    meta: { audience: 'staff', title: 'recurringJournalsTitle' },
  },
  {
    path: '/:company/recurring-journal/:id',
    name: 'recurring-journal-show',
    component: RecurringJournalsView,
    meta: { audience: 'staff', title: 'recurringJournalsTitle' },
  },
  {
    path: '/:company/recurring',
    name: 'recurring',
    component: RecurringDocumentsView,
    meta: { audience: 'staff', title: 'recurringDocumentsTitle' },
  },
  {
    path: '/:company/recurring/create',
    name: 'recurring-create',
    component: RecurringDocumentsView,
    meta: { audience: 'staff', title: 'recurringDocumentsTitle' },
  },
  {
    path: '/:company/recurring/:id/edit',
    name: 'recurring-edit',
    component: RecurringDocumentsView,
    meta: { audience: 'staff', title: 'recurringDocumentsTitle' },
  },
  {
    path: '/:company/recurring/:id',
    name: 'recurring-show',
    component: RecurringDocumentsView,
    meta: { audience: 'staff', title: 'recurringDocumentsTitle' },
  },
  {
    path: '/:company/accounting/assets',
    name: 'accounting-assets',
    component: FixedAssetsView,
    meta: { audience: 'staff', title: 'assetsTitle' },
  },
  {
    path: '/:company/accounting/assets/create',
    name: 'accounting-assets-create',
    component: FixedAssetsView,
    meta: { audience: 'staff', title: 'assetsTitle' },
  },
  {
    path: '/:company/accounting/assets/:id',
    name: 'accounting-assets-show',
    component: FixedAssetsView,
    meta: { audience: 'staff', title: 'assetsTitle' },
  },
  {
    path: '/:company/accounting/assets/:id/edit',
    name: 'accounting-assets-edit',
    component: FixedAssetsView,
    meta: { audience: 'staff', title: 'assetsTitle' },
  },
  {
    path: '/:company/assets',
    redirect: (to) => ({ name: 'accounting-assets', params: { company: to.params.company }, query: to.query }),
    meta: { audience: 'staff', title: 'assetsTitle' },
  },
  {
    path: '/:company/assets/create',
    redirect: (to) => ({ name: 'accounting-assets-create', params: { company: to.params.company }, query: to.query }),
    meta: { audience: 'staff', title: 'assetsTitle' },
  },
  {
    path: '/:company/assets/:id',
    redirect: (to) => ({ name: 'accounting-assets-show', params: { company: to.params.company, id: to.params.id }, query: to.query }),
    meta: { audience: 'staff', title: 'assetsTitle' },
  },
  {
    path: '/:company/assets/:id/edit',
    redirect: (to) => ({ name: 'accounting-assets-edit', params: { company: to.params.company, id: to.params.id }, query: to.query }),
    meta: { audience: 'staff', title: 'assetsTitle' },
  },
  {
    path: '/:company/payroll',
    name: 'payroll',
    component: PayrollView,
    meta: { audience: 'staff', title: 'payrollTitle' },
  },
  {
    path: '/:company/payroll/employees',
    name: 'payroll-employees',
    component: PayrollEmployeesView,
    meta: { audience: 'staff', title: 'payrollEmployeesHeading' },
  },
  {
    path: '/:company/payroll/employees/:contact/setup',
    name: 'payroll-employee-setup',
    component: PayrollEmployeesView,
    meta: { audience: 'staff', title: 'payrollSetupHeading' },
  },
  {
    path: '/:company/payroll-schedules',
    name: 'payroll-schedules',
    component: PaySchedulesView,
    meta: { audience: 'staff', title: 'payrollSchedulesHeading' },
  },
  {
    path: '/:company/time-entries',
    name: 'time-entries',
    component: TimeEntriesView,
    meta: { audience: 'staff', title: 'timeEntriesHeading' },
  },
  {
    path: '/:company/time-off-policies',
    name: 'time-off-policies',
    component: TimeOffPoliciesView,
    meta: { audience: 'staff', title: 'timeOffPoliciesHeading' },
  },
  {
    path: '/:company/time-off-requests',
    name: 'time-off-requests',
    component: TimeOffRequestsView,
    meta: { audience: 'staff', title: 'timeOffRequestsHeading' },
  },
  {
    path: '/:company/payroll/staff-calendar',
    name: 'payroll-staff-calendar',
    component: StaffCalendarView,
    meta: { audience: 'staff', title: 'staffCalendarHeading' },
  },
  {
    path: '/:company/pay-runs',
    name: 'pay-runs',
    component: PayRunsView,
    meta: { audience: 'staff', title: 'payrollRunsHeading' },
  },
  {
    path: '/:company/pay-runs/create',
    name: 'pay-runs-create',
    component: PayRunsView,
    meta: { audience: 'staff', title: 'payrollFormHeading' },
  },
  {
    path: '/:company/pay-runs/:id',
    name: 'pay-runs-show',
    component: PayRunsView,
    meta: { audience: 'staff', title: 'payrollRunsHeading' },
  },
  {
    // Laravel edits a draft through the same form; the ported view reloads the
    // run lines and recalculates on save.
    path: '/:company/pay-runs/:id/edit',
    name: 'pay-runs-edit',
    component: PayRunsView,
    meta: { audience: 'staff', title: 'payrollRunsHeading' },
  },
  {
    path: '/:company/tax',
    name: 'tax-returns',
    component: TaxReturnsView,
    meta: { audience: 'staff', title: 'taxTitle' },
  },
  {
    path: '/:company/tax-returns/create',
    name: 'tax-returns-create',
    component: TaxReturnsView,
    meta: { audience: 'staff', title: 'taxTitle' },
  },
  {
    path: '/:company/tax-returns/:id',
    name: 'tax-returns-show',
    component: TaxReturnsView,
    meta: { audience: 'staff', title: 'taxTitle' },
  },
  {
    path: '/:company/tax-returns/:id/edit',
    name: 'tax-returns-edit',
    component: TaxReturnsView,
    meta: { audience: 'staff', title: 'taxTitle' },
  },
  {
    path: '/:company/tax-returns/:id/payments/create',
    name: 'tax-returns-payment-create',
    component: TaxReturnsView,
    meta: { audience: 'staff', title: 'taxTitle' },
  },
  {
    path: '/:company/tax-returns/:id/payments/:payment',
    name: 'tax-returns-payment-show',
    component: TaxReturnsView,
    meta: { audience: 'staff', title: 'taxTitle' },
  },
  {
    path: '/:company/reminders',
    name: 'reminders',
    component: RemindersView,
    meta: { audience: 'staff', title: 'remindersTitle' },
  },
  {
    path: '/:company/sales/invoices',
    name: 'sales-invoices',
    component: InvoicesView,
    meta: { audience: 'staff', title: 'invoicesTitle' },
  },
  {
    path: '/:company/sales/invoices/create',
    name: 'sales-invoices-create',
    component: InvoicesView,
    meta: { audience: 'staff', title: 'invoicesTitle' },
  },
  {
    path: '/:company/sales/invoices/:id',
    name: 'sales-invoices-show',
    component: InvoicesView,
    meta: { audience: 'staff', title: 'invoicesTitle' },
  },
  {
    path: '/:company/sales/invoices/:id/edit',
    name: 'sales-invoices-edit',
    component: InvoicesView,
    meta: { audience: 'staff', title: 'invoicesTitle' },
  },
  {
    path: '/:company/receipts',
    name: 'receipts',
    component: ReceiptsView,
    meta: { audience: 'staff', title: 'receiptsTitle' },
  },
  {
    path: '/:company/receipts/create',
    name: 'receipts-create',
    component: ReceiptsView,
    meta: { audience: 'staff', title: 'receiptsTitle' },
  },
  {
    path: '/:company/receipts/:id',
    name: 'receipts-show',
    component: ReceiptsView,
    meta: { audience: 'staff', title: 'receiptsTitle' },
  },
  {
    path: '/:company/receipts/:id/edit',
    name: 'receipts-edit',
    component: ReceiptsView,
    meta: { audience: 'staff', title: 'receiptsTitle' },
  },
  {
    path: '/:company/sales/receipts',
    name: 'sales-receipts-legacy',
    redirect: (to) => ({ name: 'receipts', params: { company: to.params.company }, query: to.query }),
    meta: { audience: 'staff', title: 'receiptsTitle' },
  },
  {
    path: '/:company/sales-receipts',
    name: 'sales-receipts',
    component: SalesReceiptsView,
    meta: { audience: 'staff', title: 'salesReceiptsTitle' },
  },
  {
    path: '/:company/sales-receipts/create',
    name: 'sales-receipts-create',
    component: SalesReceiptsView,
    meta: { audience: 'staff', title: 'salesReceiptsTitle' },
  },
  {
    path: '/:company/sales-receipts/:id',
    name: 'sales-receipts-show',
    component: SalesReceiptsView,
    meta: { audience: 'staff', title: 'salesReceiptsTitle' },
  },
  {
    path: '/:company/sales-receipts/:id/edit',
    name: 'sales-receipts-edit',
    component: SalesReceiptsView,
    meta: { audience: 'staff', title: 'salesReceiptsTitle' },
  },
  {
    path: '/:company/sales-orders',
    name: 'sales-orders',
    component: SalesOrdersView,
    meta: { audience: 'staff', title: 'salesOrdersTitle' },
  },
  {
    path: '/:company/sales-orders/create',
    name: 'sales-orders-create',
    component: SalesOrdersView,
    meta: { audience: 'staff', title: 'salesOrdersCreateHeading' },
  },
  {
    path: '/:company/sales-orders/:id',
    name: 'sales-orders-show',
    component: SalesOrdersView,
    meta: { audience: 'staff', title: 'salesOrdersTitle' },
  },
  {
    path: '/:company/sales-orders/:id/edit',
    name: 'sales-orders-edit',
    component: SalesOrdersView,
    meta: { audience: 'staff', title: 'salesOrdersEditHeading' },
  },
  {
    path: '/:company/sales/credit-memos',
    name: 'credit-memos',
    component: CreditMemosView,
    meta: { audience: 'staff', title: 'creditMemosTitle' },
  },
  {
    path: '/:company/sales/credit-memos/create',
    name: 'credit-memos-create',
    component: CreditMemosView,
    meta: { audience: 'staff', title: 'creditMemosTitle' },
  },
  {
    path: '/:company/sales/credit-memos/:id',
    name: 'credit-memos-show',
    component: CreditMemosView,
    meta: { audience: 'staff', title: 'creditMemosTitle' },
  },
  {
    path: '/:company/sales/credit-memos/:id/edit',
    name: 'credit-memos-edit',
    component: CreditMemosView,
    meta: { audience: 'staff', title: 'creditMemosTitle' },
  },
  {
    path: '/:company/donations',
    name: 'donations',
    component: DonationsView,
    meta: { audience: 'staff', title: 'donationsTitle' },
  },
  {
    path: '/:company/donations/create',
    name: 'donations-create',
    component: DonationsView,
    meta: { audience: 'staff', title: 'donationsCreateTitle' },
  },
  {
    path: '/:company/donations/:donation',
    name: 'donations-show',
    component: DonationsView,
    meta: { audience: 'staff', title: 'donationsTitle' },
  },
  {
    path: '/:company/donations/:donation/edit',
    name: 'donations-edit',
    component: DonationsView,
    meta: { audience: 'staff', title: 'donationsEditTitle' },
  },
  {
    path: '/:company/grants',
    name: 'grants',
    component: GrantsView,
    meta: { audience: 'staff', title: 'grantsTitle' },
  },
  {
    path: '/:company/grants/create',
    name: 'grants-create',
    component: GrantsView,
    meta: { audience: 'staff', title: 'grantsCreateTitle' },
  },
  {
    path: '/:company/grants/:grant',
    name: 'grants-show',
    component: GrantsView,
    meta: { audience: 'staff', title: 'grantsTitle' },
  },
  {
    path: '/:company/grants/:grant/edit',
    name: 'grants-edit',
    component: GrantsView,
    meta: { audience: 'staff', title: 'grantsEditTitle' },
  },
  {
    path: '/:company/members',
    name: 'members',
    component: MembersView,
    meta: { audience: 'staff', title: 'membersTitle' },
  },
  {
    path: '/:company/members/create',
    name: 'members-create',
    component: MembersView,
    meta: { audience: 'staff', title: 'membersCreateTitle' },
  },
  {
    path: '/:company/members/:member',
    name: 'members-show',
    component: MembersView,
    meta: { audience: 'staff', title: 'membersTitle' },
  },
  {
    path: '/:company/members/:member/edit',
    name: 'members-edit',
    component: MembersView,
    meta: { audience: 'staff', title: 'membersEditTitle' },
  },
  {
    // Laravel's estimates.* pages. The list, create, show, and edit URLs match
    // routes/web.php, so no redirect is needed.
    path: '/:company/estimates',
    name: 'estimates',
    component: EstimatesView,
    meta: { audience: 'staff', title: 'estimatesTitle' },
  },
  {
    path: '/:company/estimates/create',
    name: 'estimates-create',
    component: EstimatesView,
    meta: { audience: 'staff', title: 'estimatesCreateTitle' },
  },
  {
    path: '/:company/estimates/:id',
    name: 'estimates-show',
    component: EstimatesView,
    meta: { audience: 'staff', title: 'estimatesShowTitle' },
  },
  {
    path: '/:company/estimates/:id/edit',
    name: 'estimates-edit',
    component: EstimatesView,
    meta: { audience: 'staff', title: 'estimatesEditTitle' },
  },
  {
    path: '/:company/purchases/bills',
    name: 'purchases-bills',
    component: BillsView,
    meta: { audience: 'staff', title: 'billsTitle' },
  },
  {
    path: '/:company/purchases/bills/:id',
    name: 'purchases-bills-show',
    component: BillsView,
    meta: { audience: 'staff', title: 'billsTitle' },
  },
  {
    path: '/:company/purchases/bills/create',
    name: 'purchases-bills-create',
    component: BillsView,
    meta: { audience: 'staff', title: 'billsTitle' },
  },
  {
    path: '/:company/purchases/bills/:id/edit',
    name: 'purchases-bills-edit',
    component: BillsView,
    meta: { audience: 'staff', title: 'billsTitle' },
  },
  {
    path: '/:company/purchases/bill-payments',
    name: 'purchases-bill-payments',
    component: BillPaymentsView,
    meta: { audience: 'staff', title: 'billPaymentsTitle' },
  },
  {
    path: '/:company/purchases/bill-payments/create',
    name: 'purchases-bill-payments-create',
    component: BillPaymentsView,
    meta: { audience: 'staff', title: 'billPaymentsTitle' },
  },
  {
    path: '/:company/purchases/bill-payments/batch',
    name: 'purchases-bill-payments-batch',
    component: BillPaymentsView,
    meta: { audience: 'staff', title: 'billPaymentsTitle' },
  },
  {
    path: '/:company/purchases/bill-payments/:id',
    name: 'purchases-bill-payments-show',
    component: BillPaymentsView,
    meta: { audience: 'staff', title: 'billPaymentsTitle' },
  },
  {
    path: '/:company/purchases/bill-payments/:id/edit',
    name: 'purchases-bill-payments-edit',
    component: BillPaymentsView,
    meta: { audience: 'staff', title: 'billPaymentsTitle' },
  },
  {
    path: '/:company/bill-payments',
    name: 'bill-payments-legacy',
    redirect: (to) => ({ name: 'purchases-bill-payments', params: { company: to.params.company }, query: to.query }),
    meta: { audience: 'staff', title: 'billPaymentsTitle' },
  },
  {
    path: '/:company/bill-payments/create',
    redirect: (to) => ({ name: 'purchases-bill-payments-create', params: { company: to.params.company }, query: to.query }),
    meta: { audience: 'staff', title: 'billPaymentsTitle' },
  },
  {
    path: '/:company/bill-payments/batch',
    redirect: (to) => ({ name: 'purchases-bill-payments-batch', params: { company: to.params.company }, query: to.query }),
    meta: { audience: 'staff', title: 'billPaymentsTitle' },
  },
  {
    path: '/:company/bill-payments/:id',
    redirect: (to) => ({ name: 'purchases-bill-payments-show', params: { company: to.params.company, id: to.params.id }, query: to.query }),
    meta: { audience: 'staff', title: 'billPaymentsTitle' },
  },
  {
    path: '/:company/bill-payments/:id/edit',
    redirect: (to) => ({ name: 'purchases-bill-payments-edit', params: { company: to.params.company, id: to.params.id }, query: to.query }),
    meta: { audience: 'staff', title: 'billPaymentsTitle' },
  },
  {
    path: '/:company/purchase-orders',
    name: 'purchase-orders',
    component: PurchaseOrdersView,
    meta: { audience: 'staff', title: 'purchaseOrdersTitle' },
  },
  {
    path: '/:company/purchase-orders/create',
    name: 'purchase-orders-create',
    component: PurchaseOrdersView,
    meta: { audience: 'staff', title: 'purchaseOrdersTitle' },
  },
  {
    path: '/:company/purchase-orders/:id',
    name: 'purchase-orders-show',
    component: PurchaseOrdersView,
    meta: { audience: 'staff', title: 'purchaseOrdersTitle' },
  },
  {
    path: '/:company/purchase-orders/:id/edit',
    name: 'purchase-orders-edit',
    component: PurchaseOrdersView,
    meta: { audience: 'staff', title: 'purchaseOrdersTitle' },
  },
  {
    path: '/:company/reimbursements',
    name: 'reimbursements',
    component: ReimbursementsView,
    meta: { audience: 'staff', title: 'reimbursementsTitle' },
  },
  {
    path: '/:company/reimbursements/create',
    name: 'reimbursements-create',
    component: ReimbursementsView,
    meta: { audience: 'staff', title: 'reimbursementsTitle' },
  },
  {
    path: '/:company/reimbursements/:id',
    name: 'reimbursements-show',
    component: ReimbursementsView,
    meta: { audience: 'staff', title: 'reimbursementsTitle' },
  },
  {
    path: '/:company/reimbursements/:id/edit',
    name: 'reimbursements-edit',
    component: ReimbursementsView,
    meta: { audience: 'staff', title: 'reimbursementsTitle' },
  },
  {
    path: '/:company/vendor-credits',
    name: 'vendor-credits',
    component: VendorCreditsView,
    meta: { audience: 'staff', title: 'vendorCreditsTitle' },
  },
  {
    path: '/:company/vendor-credits/create',
    name: 'vendor-credits-create',
    component: VendorCreditsView,
    meta: { audience: 'staff', title: 'vendorCreditsTitle' },
  },
  {
    path: '/:company/vendor-credits/:id',
    name: 'vendor-credits-show',
    component: VendorCreditsView,
    meta: { audience: 'staff', title: 'vendorCreditsTitle' },
  },
  {
    path: '/:company/vendor-credits/:id/edit',
    name: 'vendor-credits-edit',
    component: VendorCreditsView,
    meta: { audience: 'staff', title: 'vendorCreditsTitle' },
  },
  {
    path: '/:company/invoice-templates',
    name: 'invoice-templates',
    component: () => import('@/views/InvoiceTemplatesView.vue'),
    meta: { audience: 'staff', title: 'invoiceTemplatesTitle' },
  },
  {
    path: '/:company/invoice-templates/create',
    name: 'invoice-templates-create',
    component: () => import('@/views/InvoiceTemplatesView.vue'),
    meta: { audience: 'staff', title: 'invoiceTemplatesTitle' },
  },
  {
    path: '/:company/invoice-templates/:id/edit',
    name: 'invoice-templates-edit',
    component: () => import('@/views/InvoiceTemplatesView.vue'),
    meta: { audience: 'staff', title: 'invoiceTemplatesTitle' },
  },
  {
    // Laravel URL; keeps bookmarks working.
    path: '/:company/invoices',
    name: 'sales-invoices-legacy',
    redirect: (to) => ({ name: 'sales-invoices', params: { company: to.params.company }, query: to.query }),
    meta: { audience: 'staff', title: 'invoicesTitle' },
  },
  {
    path: '/:company/invoices/create',
    redirect: (to) => ({ name: 'sales-invoices-create', params: { company: to.params.company }, query: to.query }),
    meta: { audience: 'staff', title: 'invoicesTitle' },
  },
  {
    path: '/:company/invoices/:id/edit',
    redirect: (to) => ({ name: 'sales-invoices-edit', params: { company: to.params.company, id: to.params.id }, query: to.query }),
    meta: { audience: 'staff', title: 'invoicesTitle' },
  },
  {
    path: '/:company/invoices/:id',
    redirect: (to) => ({ name: 'sales-invoices-show', params: { company: to.params.company, id: to.params.id }, query: to.query }),
    meta: { audience: 'staff', title: 'invoicesTitle' },
  },
  {
    // Laravel URL; keeps bookmarks working.
    path: '/:company/credit-memos',
    name: 'sales-credit-memos-legacy',
    redirect: (to) => ({ name: 'credit-memos', params: { company: to.params.company }, query: to.query }),
    meta: { audience: 'staff', title: 'creditMemosTitle' },
  },
  {
    path: '/:company/credit-memos/create',
    redirect: (to) => ({ name: 'credit-memos-create', params: { company: to.params.company }, query: to.query }),
    meta: { audience: 'staff', title: 'creditMemosTitle' },
  },
  {
    path: '/:company/credit-memos/:id/edit',
    redirect: (to) => ({ name: 'credit-memos-edit', params: { company: to.params.company, id: to.params.id }, query: to.query }),
    meta: { audience: 'staff', title: 'creditMemosTitle' },
  },
  {
    path: '/:company/credit-memos/:id',
    redirect: (to) => ({ name: 'credit-memos-show', params: { company: to.params.company, id: to.params.id }, query: to.query }),
    meta: { audience: 'staff', title: 'creditMemosTitle' },
  },
  {
    path: '/:company/bills/:id',
    redirect: (to) => ({ name: 'purchases-bills-show', params: { company: to.params.company, id: to.params.id }, query: to.query }),
    meta: { audience: 'staff', title: 'billsTitle' },
  },
  {
    path: '/:company/bills/create',
    redirect: (to) => ({ name: 'purchases-bills-create', params: { company: to.params.company }, query: to.query }),
    meta: { audience: 'staff', title: 'billsTitle' },
  },
  {
    path: '/:company/bills/:id/edit',
    redirect: (to) => ({ name: 'purchases-bills-edit', params: { company: to.params.company, id: to.params.id }, query: to.query }),
    meta: { audience: 'staff', title: 'billsTitle' },
  },
  {
    // Laravel URL; keeps bookmarks working.
    path: '/:company/bills',
    name: 'purchases-bills-legacy',
    redirect: (to) => ({ name: 'purchases-bills', params: { company: to.params.company }, query: to.query }),
    meta: { audience: 'staff', title: 'billsTitle' },
  },
  {
    path: '/:company/expenses/create',
    name: 'expenses-create',
    component: ExpensesView,
    meta: { audience: 'staff', title: 'expensesNewTitle' },
  },
  {
    path: '/:company/expenses/:id/edit',
    name: 'expenses-edit',
    component: ExpensesView,
    meta: { audience: 'staff', title: 'expensesEditTitle' },
  },
  {
    path: '/:company/expenses/:id',
    name: 'expenses-show',
    component: ExpensesView,
    meta: { audience: 'staff', title: 'expensesShowTitle' },
  },
  {
    path: '/:company/expenses',
    name: 'expenses',
    component: ExpensesView,
    meta: { audience: 'staff', title: 'expensesTitle' },
  },
  {
    path: '/:company/budgets',
    name: 'budgets',
    component: BudgetsView,
    meta: { audience: 'staff', title: 'budgetsTitle' },
  },
  {
    path: '/:company/budgets/create',
    name: 'budgets-create',
    component: BudgetsView,
    meta: { audience: 'staff', title: 'budgetsNewTitle' },
  },
  {
    path: '/:company/budgets/:budget/edit',
    name: 'budgets-edit',
    component: BudgetsView,
    meta: { audience: 'staff', title: 'budgetsEditTitle' },
  },
  {
    path: '/:company/reports',
    name: 'reports',
    component: ReportCatalogView,
    meta: { audience: 'staff', title: 'reportsTitle' },
  },
  {
    path: '/:company/reports/memorized',
    name: 'reports-memorized',
    component: SavedReportsView,
    meta: { audience: 'staff', title: 'reportsMemorizedTitle' },
  },
  {
    path: '/:company/reports/management',
    name: 'reports-management',
    component: ManagementReportsView,
    meta: { audience: 'staff', title: 'reportsManagementTitle' },
  },
  ...[
    { path: 'income-statement', statement: 'income-statement', name: 'report-sections-income' },
    { path: 'balance-sheet', statement: 'balance-sheet', name: 'report-sections-balance' },
    { path: 'cash-flow', statement: 'cash-flow', name: 'report-sections-cash' },
  ].map(({ path, statement, name }): RouteRecordRaw => ({
    path: `/:company/reports/${path}/sections`,
    name,
    component: ReportSectionsView,
    props: { statement },
    meta: { audience: 'staff', title: 'reportsTitle' },
  })),
  {
    path: '/:company/reports/aging',
    name: 'reports-aging',
    component: AgingReportView,
    meta: { audience: 'staff', title: 'agingTitle' },
  },
  {
    path: '/:company/reports/financial-statements',
    name: 'reports-statements',
    component: FinancialStatementsView,
    meta: { audience: 'staff', title: 'statementsTitle' },
  },
  {
    path: '/:company/reports/trial-balance',
    name: 'reports-trial-balance',
    component: ReportViewer,
    props: { report: 'trial-balance' },
    meta: { audience: 'staff', title: 'trialBalanceTitle' },
  },
  {
    path: '/:company/reports/print/:reportKey',
    name: 'report-print',
    component: ReportPrintView,
    meta: { audience: 'staff', title: 'reportsTitle' },
  },
  ...[
    { path: '/:company/reports/sales-by-rep/:id', report: 'sales-by-rep-detail', name: 'report-sales-rep-detail' },
    { path: '/:company/reports/contact-statement/:id', report: 'contact-statement', name: 'report-contact-statement' },
    { path: '/:company/inventory/items/:id/stock-history', report: 'stock-history', name: 'report-stock-history' },
    { path: '/:company/payroll/reports/register', report: 'payroll-register', name: 'report-payroll-register' },
  ].map(({ path, report, name }): RouteRecordRaw => ({
    path,
    name,
    component: ReportViewer,
    props: { report },
    meta: { audience: 'staff', title: 'reportsTitle' },
  })),
  {
    path: '/:company/reports/:report',
    name: 'report-viewer',
    component: ReportViewer,
    meta: { audience: 'staff', title: 'reportsTitle' },
  },
  {
    path: '/stripe/connect/callback',
    name: 'stripe-connect-callback',
    component: () => import('@/stripe/StripeCallback.vue'),
  },
  {
    path: '/pay/:company/pay',
    name: 'customer-pay',
    component: PortalView,
    props: { audience: 'customer', login: false, screen: 'pay' },
    meta: { portal: 'customer', title: 'customerPortal' },
  },
  {
    path: '/pay/:company/login',
    name: 'customer-login',
    component: PortalView,
    props: { audience: 'customer', login: true },
    meta: { portal: 'customer', title: 'customerPortal' },
  },
  {
    path: '/pay/:company',
    name: 'customer-home',
    component: PortalView,
    props: { audience: 'customer', login: false },
    meta: { portal: 'customer', title: 'customerPortal' },
  },
  {
    path: '/pay/:company/invoices/:invoice',
    name: 'customer-invoice',
    component: PortalView,
    props: { audience: 'customer', login: false, screen: 'invoice' },
    meta: { portal: 'customer', title: 'customerPortal' },
  },
  {
    path: '/pay/:company/statement',
    name: 'customer-statement',
    component: PortalView,
    props: { audience: 'customer', login: false, screen: 'statement' },
    meta: { portal: 'customer', title: 'customerPortal' },
  },
  {
    path: '/my-pay/:company/login',
    name: 'employee-login',
    component: PortalView,
    props: { audience: 'employee', login: true },
    meta: { portal: 'employee', title: 'employeePortal' },
  },
  {
    path: '/my-pay/:company',
    name: 'employee-home',
    component: PortalView,
    props: { audience: 'employee', login: false },
    meta: { portal: 'employee', title: 'employeePortal' },
  },
  {
    path: '/my-pay/:company/info',
    name: 'employee-info',
    component: PortalView,
    props: { audience: 'employee', login: false, screen: 'info' },
    meta: { portal: 'employee', title: 'employeePortal' },
  },
  {
    path: '/my-pay/:company/time',
    name: 'employee-time',
    component: PortalView,
    props: { audience: 'employee', login: false, screen: 'time' },
    meta: { portal: 'employee', title: 'employeePortal' },
  },
  {
    path: '/my-pay/:company/time-off',
    name: 'employee-time-off',
    component: PortalView,
    props: { audience: 'employee', login: false, screen: 'time-off' },
    meta: { portal: 'employee', title: 'employeePortal' },
  },
  {
    path: '/no-access',
    name: 'no-access',
    component: () => import('@/views/NoAccessView.vue'),
    meta: { title: 'sectionAccessTitle' },
  },
  {
    path: '/session-error',
    name: 'session-error',
    component: SessionErrorView,
    meta: { title: 'sessionErrorTitle' },
  },
  {
    path: '/:pathMatch(.*)*',
    name: 'not-found',
    component: NotFoundView,
    meta: { title: 'notFoundTitle' },
  },
]
