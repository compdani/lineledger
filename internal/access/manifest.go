package access

import (
	"fmt"
	"slices"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/types"
	"github.com/compdani/lineledger/internal/auth"
)

// CollectionCompanyNavSummaries is the restricted read-only view projection
// exposed natively to eligible staff members for tenant navigation.
const CollectionCompanyNavSummaries = "company_nav_summaries"

// Phase 2 posting, Phase 5 QuickBooks wizard, and sub-ledger collections. All stay locked.
const (
	CollectionAccounts                = "accounts"
	CollectionAttachments             = "attachments"
	CollectionJournalEntries          = "journal_entries"
	CollectionJournalLines            = "journal_lines"
	CollectionJournalEntryTemplates   = "journal_entry_templates"
	CollectionJournalTemplateLines    = "journal_entry_template_lines"
	CollectionSequences               = "ll_sequences"
	CollectionCommandResults          = "ll_command_results"
	CollectionOutbox                  = "ll_outbox"
	CollectionDataMigrationRuns       = "data_migration_runs"
	CollectionQuickBooksUploads       = "ll_quickbooks_uploads"
	CollectionContacts                = "contacts"
	CollectionItemCategories          = "item_categories"
	CollectionItems                   = "items"
	CollectionInvoices                = "invoices"
	CollectionInvoiceLines            = "invoice_lines"
	CollectionInvoicePaymentRequests  = "invoice_payment_requests"
	CollectionCreditMemos             = "credit_memos"
	CollectionCreditMemoLines         = "credit_memo_lines"
	CollectionSalesReceipts           = "sales_receipts"
	CollectionSalesReceiptLines       = "sales_receipt_lines"
	CollectionCustomerReceipts        = "customer_receipts"
	CollectionReceiptApplications     = "receipt_applications"
	CollectionBills                   = "bills"
	CollectionBillLines               = "bill_lines"
	CollectionBillPayments            = "bill_payments"
	CollectionBillPaymentApplications = "bill_payment_applications"
	CollectionSalesOrders             = "sales_orders"
	CollectionSalesOrderLines         = "sales_order_lines"
	CollectionEstimates               = "estimates"
	CollectionEstimateLines           = "estimate_lines"
	CollectionPurchaseOrders          = "purchase_orders"
	CollectionPurchaseOrderLines      = "purchase_order_lines"
	CollectionVendorCredits           = "vendor_credits"
	CollectionVendorCreditLines       = "vendor_credit_lines"
	CollectionTransfers               = "transfers"
	CollectionOpeningBalanceStates    = "opening_balance_states"
	CollectionOpeningBalanceRows      = "opening_balance_rows"
	CollectionDeposits                = "deposits"
	CollectionDepositLines            = "deposit_lines"
	CollectionCheques                 = "cheques"
	CollectionChequeLines             = "cheque_lines"
	CollectionStockAdjustments        = "stock_adjustments"
	CollectionStockAdjustmentLines    = "stock_adjustment_lines"
	CollectionAssetCategories         = "asset_categories"
	CollectionAssets                  = "assets"
	CollectionJobs                    = "ll_jobs"
	CollectionStockLayers             = "stock_layers"
	CollectionStockMovements          = "stock_movements"
	CollectionTaxAgencies             = "tax_agencies"
	CollectionTaxCodes                = "tax_codes"
	CollectionTaxReturns              = "tax_returns"
	CollectionExchangeRates           = "exchange_rates"
	CollectionCompanyCurrencies       = "company_currencies"
	CollectionPaymentTerms            = "payment_terms"
	CollectionPaymentMethods          = "payment_methods"
	CollectionClassifications         = "classifications"
	CollectionLocations               = "locations"
	CollectionFunds                   = "funds"
	CollectionDonations               = "donations"
	CollectionGrants                  = "grants"
	CollectionGrantRecognitions       = "grant_recognitions"
	CollectionMembershipLevels        = "membership_levels"
	CollectionMembers                 = "members"
	CollectionBankReconciliations     = "bank_reconciliations"
	CollectionEmployeePayrollProfiles = "employee_payroll_profiles"
	CollectionPayRuns                 = "pay_runs"
	CollectionPayRunItems             = "pay_run_items"
	CollectionPayrollSchedules        = "payroll_schedules"
	CollectionTimeEntries             = "time_entries"
	CollectionTimeOffRequests         = "time_off_requests"
)

// AccessMode classifies how a PocketBase collection is exposed to non-superuser API callers.
type AccessMode string

const (
	// AccessLocked means every native CRUD rule is nil (superuser / server Go only).
	AccessLocked AccessMode = "locked"

	// AccessSelfAuth means an auth collection with self-only read rules and locked
	// update/delete/manage rules.
	AccessSelfAuth AccessMode = "self_auth"

	// AccessNativeReadOnly means a restricted view/projection with complete
	// declarative list/view rules and nil write rules.
	AccessNativeReadOnly AccessMode = "native_read_only"

	// AccessNativeSelfWrite means a self-owned collection with complete declarative
	// ownership/tenant/legal/setup/maintenance rules plus a strict Go body field
	// allowlist and server-managed keys.
	AccessNativeSelfWrite AccessMode = "native_self_write"
)

// CollectionPolicy documents and enforces the explicit native access contract
// for one PocketBase collection (migration plan item 13).
type CollectionPolicy struct {
	Name                       string
	Kind                       string // "auth", "base", or "view"
	Mode                       AccessMode
	AllowedAudiences           []ActorKind
	AllowRealtimeSubscriptions bool
	AllowNativeFileDownloads   bool
	AllowedCreateFields        []string
	AllowedUpdateFields        []string
	ServerManagedFields        []string
	ExpectedListRule           *string
	ExpectedViewRule           *string
	ExpectedCreateRule         *string
	ExpectedUpdateRule         *string
	ExpectedDeleteRule         *string
	Rationale                  string
}

// DeferredProjection documents a planned low-risk native read projection from
// migration plan item 13 whose underlying table does not yet exist in Phase 1.
type DeferredProjection struct {
	Collection string
	Phase      string
	Status     string
	Notes      string
}

// Declarative rules mirror migrations/baseline_collections.json so manifest
// validation catches drift.
const (
	ruleStaffEligible = "@request.auth.id != '' && " +
		"@request.auth.collectionName = 'users' && " +
		"@request.auth.verified = true && " +
		"@request.auth.active = true && " +
		"@request.auth.disabled_at = ''"

	ruleStaffLegal = "@collection.legal_acceptances:terms.user ?= @request.auth.id && " +
		"@collection.legal_acceptances:terms.document_key ?= 'terms' && " +
		"@collection.legal_acceptances:terms.version ?= '" + DefaultLegalTermsVersion + "' && " +
		"@collection.legal_acceptances:privacy.user ?= @request.auth.id && " +
		"@collection.legal_acceptances:privacy.document_key ?= 'privacy' && " +
		"@collection.legal_acceptances:privacy.version ?= '" + DefaultLegalPrivacyVersion + "'"

	ruleStaffMaintenance = "(@request.auth.site_admin = true || " +
		"(@collection.site_settings:maint.key ?= 'maintenance_mode' && " +
		"@collection.site_settings:maint.enabled ?= false))"

	ruleActiveMemberForID = "@collection.company_members.company ?= id && " +
		"@collection.company_members.user ?= @request.auth.id && " +
		"@collection.company_members.active ?= true && " +
		"@collection.company_members.revoked_at ?= ''"

	rulePrefCompanyScope = "(company = '' || (" +
		"company.active = true && " +
		"company.deleted_at = '' && " +
		"company.setup_completed_at != '' && " +
		"@collection.company_members.company ?= company && " +
		"@collection.company_members.user ?= @request.auth.id && " +
		"@collection.company_members.active ?= true && " +
		"@collection.company_members.revoked_at ?= ''" +
		"))"

	ruleSelfStaff = "id = @request.auth.id && @request.auth.collectionName = 'users' && @request.auth.verified = true && @request.auth.active = true && @request.auth.disabled_at = ''"

	ruleUsersCreate = "@request.auth.id = '' && " +
		"@collection.site_settings.key ?= 'registrations_enabled' && " +
		"@collection.site_settings.enabled ?= true && " +
		"@request.body.site_admin:isset = false && " +
		"@request.body.active:isset = false && " +
		"@request.body.verified:isset = false && " +
		"@request.body.disabled_at:isset = false && " +
		"@request.body.disabled_reason:isset = false"

	ruleSelfCustomerPortal = "id = @request.auth.id && @request.auth.collectionName = 'customer_portal_accounts' && @request.auth.verified = true && @request.auth.active = true && @request.auth.has_active_link = true"
	ruleSelfEmployeePortal = "id = @request.auth.id && @request.auth.collectionName = 'employee_portal_accounts' && @request.auth.verified = true && @request.auth.active = true && @request.auth.has_active_link = true"

	ruleCompanyNavSummariesRead = ruleStaffEligible + " && " +
		ruleStaffLegal + " && " +
		ruleStaffMaintenance + " && " +
		ruleActiveMemberForID

	ruleUserPreferencesReadDelete = "user = @request.auth.id && " +
		ruleStaffEligible + " && " +
		ruleStaffLegal + " && " +
		ruleStaffMaintenance + " && " +
		rulePrefCompanyScope

	ruleUserPreferencesCreate = ruleStaffEligible + " && " +
		ruleStaffLegal + " && " +
		ruleStaffMaintenance + " && " +
		rulePrefCompanyScope + " && " +
		"@request.body.id:isset = false && " +
		"@request.body.user:isset = false && " +
		"@request.body.created:isset = false && " +
		"@request.body.updated:isset = false"

	ruleUserPreferencesUpdate = "user = @request.auth.id && " +
		ruleStaffEligible + " && " +
		ruleStaffLegal + " && " +
		ruleStaffMaintenance + " && " +
		rulePrefCompanyScope + " && " +
		"@request.body.id:isset = false && " +
		"@request.body.user:isset = false && " +
		"@request.body.company:isset = false && " +
		"@request.body.pref_key:isset = false && " +
		"@request.body.created:isset = false && " +
		"@request.body.updated:isset = false"
)

// Manifest returns the explicit collection access policy manifest.
// Every non-system PocketBase collection MUST appear here; unknown collections fail
// ValidateSchema and realtime/file hooks closed. Phase 2 posting collections are locked.
func Manifest() []CollectionPolicy {
	return []CollectionPolicy{
		{
			Name:                       auth.CollectionUsers,
			Kind:                       core.CollectionTypeAuth,
			Mode:                       AccessSelfAuth,
			AllowedAudiences:           []ActorKind{ActorStaff},
			AllowRealtimeSubscriptions: false,
			AllowNativeFileDownloads:   false,
			ServerManagedFields:        []string{"site_admin", "active", "verified", "disabled_at", "disabled_by", "disabled_reason", "tokenKey"},
			ExpectedListRule:           types.Pointer(ruleSelfStaff),
			ExpectedViewRule:           types.Pointer(ruleSelfStaff),
			ExpectedCreateRule:         types.Pointer(ruleUsersCreate),
			ExpectedUpdateRule:         nil,
			ExpectedDeleteRule:         nil,
			Rationale:                  "Staff auth identity; self-read only when verified/active/not-disabled, signup closed by default, self update/delete/manage locked.",
		},
		{
			Name:                       auth.CollectionCustomerPortal,
			Kind:                       core.CollectionTypeAuth,
			Mode:                       AccessSelfAuth,
			AllowedAudiences:           []ActorKind{ActorCustomer},
			AllowRealtimeSubscriptions: false,
			AllowNativeFileDownloads:   false,
			ServerManagedFields:        []string{"active", "has_active_link", "verified", "tokenKey"},
			ExpectedListRule:           types.Pointer(ruleSelfCustomerPortal),
			ExpectedViewRule:           types.Pointer(ruleSelfCustomerPortal),
			ExpectedCreateRule:         nil,
			ExpectedUpdateRule:         nil,
			ExpectedDeleteRule:         nil,
			Rationale:                  "OTP-only customer portal identity; self-read gated on live active link, server-provisioned writes locked.",
		},
		{
			Name:                       auth.CollectionEmployeePortal,
			Kind:                       core.CollectionTypeAuth,
			Mode:                       AccessSelfAuth,
			AllowedAudiences:           []ActorKind{ActorEmployee},
			AllowRealtimeSubscriptions: false,
			AllowNativeFileDownloads:   false,
			ServerManagedFields:        []string{"active", "has_active_link", "verified", "tokenKey"},
			ExpectedListRule:           types.Pointer(ruleSelfEmployeePortal),
			ExpectedViewRule:           types.Pointer(ruleSelfEmployeePortal),
			ExpectedCreateRule:         nil,
			ExpectedUpdateRule:         nil,
			ExpectedDeleteRule:         nil,
			Rationale:                  "OTP-only employee portal identity; self-read gated on live active link, server-provisioned writes locked.",
		},
		{
			Name:                       auth.CollectionUserPreferences,
			Kind:                       core.CollectionTypeBase,
			Mode:                       AccessNativeSelfWrite,
			AllowedAudiences:           []ActorKind{ActorStaff},
			AllowRealtimeSubscriptions: false,
			AllowNativeFileDownloads:   false,
			AllowedCreateFields:        []string{"company", "pref_key", "value"},
			AllowedUpdateFields:        []string{"value"},
			ServerManagedFields:        []string{"id", "user", "created", "updated"},
			ExpectedListRule:           types.Pointer(ruleUserPreferencesReadDelete),
			ExpectedViewRule:           types.Pointer(ruleUserPreferencesReadDelete),
			ExpectedCreateRule:         types.Pointer(ruleUserPreferencesCreate),
			ExpectedUpdateRule:         types.Pointer(ruleUserPreferencesUpdate),
			ExpectedDeleteRule:         types.Pointer(ruleUserPreferencesReadDelete),
			Rationale:                  "Self-owned staff UI preferences with declarative ownership/tenant/legal/setup/maintenance rules, strict body allowlist, and server-managed user/tenant keys.",
		},
		{
			Name:                       CollectionCompanyNavSummaries,
			Kind:                       core.CollectionTypeView,
			Mode:                       AccessNativeReadOnly,
			AllowedAudiences:           []ActorKind{ActorStaff},
			AllowRealtimeSubscriptions: false,
			AllowNativeFileDownloads:   false,
			ExpectedListRule:           types.Pointer(ruleCompanyNavSummariesRead),
			ExpectedViewRule:           types.Pointer(ruleCompanyNavSummariesRead),
			ExpectedCreateRule:         nil,
			ExpectedUpdateRule:         nil,
			ExpectedDeleteRule:         nil,
			Rationale:                  "Restricted read-only company navigation projection (id, slug, name, currency_code, organization_type, setup_completed_at) gated on active verified staff, live membership, completed setup, current legal acceptances, and maintenance mode.",
		},
		{
			Name:                       auth.CollectionCompanies,
			Kind:                       core.CollectionTypeBase,
			Mode:                       AccessLocked,
			AllowRealtimeSubscriptions: false,
			AllowNativeFileDownloads:   false,
			Rationale:                  "Tenant root contains/will contain private tax, payroll, billing, and integration settings; keep base collection locked and expose only restricted views or Go routes.",
		},
		{
			Name:                       auth.CollectionCompanyMembers,
			Kind:                       core.CollectionTypeBase,
			Mode:                       AccessLocked,
			AllowRealtimeSubscriptions: false,
			AllowNativeFileDownloads:   false,
			Rationale:                  "Membership, roles, and section grants remain strictly server-controlled and locked (plan items 11 & 13).",
		},
		{
			Name:                       auth.CollectionSiteSettings,
			Kind:                       core.CollectionTypeBase,
			Mode:                       AccessLocked,
			AllowRealtimeSubscriptions: false,
			AllowNativeFileDownloads:   false,
			Rationale:                  "Platform configuration, registration gate, kill switches, and data version remain strictly locked.",
		},
		{
			Name:      auth.CollectionStaffAuthLimits,
			Kind:      core.CollectionTypeBase,
			Mode:      AccessLocked,
			Rationale: "Server-only expiring staff authentication limits.",
		},
		{
			Name:                       auth.CollectionChallengeReservations,
			Kind:                       core.CollectionTypeBase,
			Mode:                       AccessLocked,
			AllowRealtimeSubscriptions: false,
			AllowNativeFileDownloads:   false,
			Rationale:                  "Internal atomic single-use OTP/MFA challenge reservation store.",
		},
		{
			Name:                       auth.CollectionPortalPasswordSessions,
			Kind:                       core.CollectionTypeBase,
			Mode:                       AccessLocked,
			AllowRealtimeSubscriptions: false,
			AllowNativeFileDownloads:   false,
			Rationale:                  "Server-issued employee portal password session handles bound to one company; never exposed or natively writable.",
		},
		{
			Name:                       auth.CollectionStaffSessions,
			Kind:                       core.CollectionTypeBase,
			Mode:                       AccessLocked,
			AllowRealtimeSubscriptions: false,
			AllowNativeFileDownloads:   false,
			Rationale:                  "Server-only staff session registry keyed by a one-way token fingerprint; individual revocation is enforced on every request by the auth guard.",
		},
		{
			Name:                       auth.CollectionPortalContactLinks,
			Kind:                       core.CollectionTypeBase,
			Mode:                       AccessLocked,
			AllowRealtimeSubscriptions: false,
			AllowNativeFileDownloads:   false,
			Rationale:                  "Internal portal enrollment, contact mapping, and reconciliation state.",
		},
		{
			Name:                       auth.CollectionCompanyInvitations,
			Kind:                       core.CollectionTypeBase,
			Mode:                       AccessLocked,
			AllowRealtimeSubscriptions: false,
			AllowNativeFileDownloads:   false,
			Rationale:                  "Contains invitation token hashes and invited addresses; redeemed transactionally in Go only.",
		},
		{
			Name:                       auth.CollectionLegalAcceptances,
			Kind:                       core.CollectionTypeBase,
			Mode:                       AccessLocked,
			AllowRealtimeSubscriptions: false,
			AllowNativeFileDownloads:   false,
			Rationale:                  "Immutable legal acceptance audit trail with client IP/user-agent; server-controlled only.",
		},
		{
			Name:                       auth.CollectionSecurityEvents,
			Kind:                       core.CollectionTypeBase,
			Mode:                       AccessLocked,
			AllowRealtimeSubscriptions: false,
			AllowNativeFileDownloads:   false,
			Rationale:                  "Append-only security event log; strictly locked.",
		},
		{
			Name:                       auth.CollectionAuditRows,
			Kind:                       core.CollectionTypeBase,
			Mode:                       AccessLocked,
			AllowRealtimeSubscriptions: false,
			AllowNativeFileDownloads:   false,
			Rationale:                  "Append-only audit trail and request details stay locked.",
		},
		{
			Name:                       CollectionAccounts,
			Kind:                       core.CollectionTypeBase,
			Mode:                       AccessLocked,
			AllowRealtimeSubscriptions: false,
			AllowNativeFileDownloads:   false,
			Rationale:                  "Chart of accounts, balances, and hierarchy stay server-controlled. Native API rules remain nil.",
		},
		{
			Name:                       CollectionJournalEntries,
			Kind:                       core.CollectionTypeBase,
			Mode:                       AccessLocked,
			AllowRealtimeSubscriptions: false,
			AllowNativeFileDownloads:   false,
			Rationale:                  "Journal headers, posting state, and reversals stay server-controlled. Native API rules remain nil.",
		},
		{
			Name:                       CollectionJournalLines,
			Kind:                       core.CollectionTypeBase,
			Mode:                       AccessLocked,
			AllowRealtimeSubscriptions: false,
			AllowNativeFileDownloads:   false,
			Rationale:                  "Journal lines and cleared amounts stay server-controlled. Native API rules remain nil.",
		},
		{
			Name:                       CollectionSequences,
			Kind:                       core.CollectionTypeBase,
			Mode:                       AccessLocked,
			AllowRealtimeSubscriptions: false,
			AllowNativeFileDownloads:   false,
			Rationale:                  "Public-id sequence counters are strictly locked and updated only inside posting transactions.",
		},
		{
			Name:                       CollectionCommandResults,
			Kind:                       core.CollectionTypeBase,
			Mode:                       AccessLocked,
			AllowRealtimeSubscriptions: false,
			AllowNativeFileDownloads:   false,
			Rationale:                  "Idempotent command receipts contain request hashes and stored results. Strictly locked.",
		},
		{
			Name:                       CollectionOutbox,
			Kind:                       core.CollectionTypeBase,
			Mode:                       AccessLocked,
			AllowRealtimeSubscriptions: false,
			AllowNativeFileDownloads:   false,
			Rationale:                  "Transactional outbox intents stay strictly locked until a worker claims them in Go.",
		},
		{
			Name:                       CollectionDataMigrationRuns,
			Kind:                       core.CollectionTypeBase,
			Mode:                       AccessLocked,
			AllowRealtimeSubscriptions: false,
			AllowNativeFileDownloads:   false,
			Rationale:                  "QuickBooks migration run state, options, and step diagnostics are server-controlled and locked.",
		},
		{
			Name:                       CollectionQuickBooksUploads,
			Kind:                       core.CollectionTypeBase,
			Mode:                       AccessLocked,
			AllowRealtimeSubscriptions: false,
			AllowNativeFileDownloads:   false,
			Rationale:                  "Staged QuickBooks export files are protected, tenant-isolated, and accessed only through Go routes.",
		},
		lockedBasePolicy("ll_backup_operations", "Tenant backup and restore state, archive paths and download capabilities are served by staff routes."),
		lockedBasePolicy(CollectionAttachments, "Attachment metadata and protected file blobs are served only through section-checked staff routes."),
		lockedBasePolicy("document_folders", "Document repository folders and their per-folder viewer allow-lists stay server-controlled."),
		lockedBasePolicy("inbox_items", "Staged receipt/bill inbox items and OCR extracts stay server-controlled."),
		lockedBasePolicy("ll_inbound_email_receipts", "Inbound-mail replay receipts hold signature digests and counts; server-controlled only."),
		lockedBasePolicy("company_api_keys", "Tenant API key digests and grants stay server-controlled."),
		lockedBasePolicy("support_tickets", "Platform support tickets are owned by a user and visible only through the staff/site-admin Go routes."),
		lockedBasePolicy("support_ticket_messages", "Support message bodies are visible only through the staff/site-admin Go routes."),
		lockedBasePolicy("mcp_write_proposals", "MCP proposal payloads, token digests, and results stay server-controlled."),
		lockedBasePolicy("ll_oauth_clients", "MCP OAuth client registration and redirect metadata."),
		lockedBasePolicy("ll_oauth_auth_codes", "Hashed one-use MCP OAuth code sessions."),
		lockedBasePolicy("ll_oauth_access_tokens", "Hashed tenant-bound MCP OAuth access token sessions."),
		lockedBasePolicy("ll_oauth_refresh_tokens", "Hashed MCP OAuth refresh tokens and rotation state."),
		lockedBasePolicy("ll_oauth_pkce", "MCP OAuth authorization code and PKCE challenge bindings."),
		lockedBasePolicy("ll_oauth_consents", "Single-use MCP staff consent approvals."),
		lockedBasePolicy("ll_oauth_keys", "MCP OAuth server signing key."),
		lockedBasePolicy("ll_schedule_runs", "Schedule leases, outcomes, and retry state stay server-controlled."),
		lockedBasePolicy("edit_locks", "Edit leases and their tokens stay server-controlled."),
		lockedBasePolicy(CollectionContacts, "Tenant contacts and customer/vendor/employee flags stay server-controlled."),
		lockedBasePolicy("budgets", "Company budgets stay server-controlled."),
		lockedBasePolicy("budget_lines", "Company budget lines stay server-controlled."),
		lockedBasePolicy("memorized_report_groups", "Memorized report groups are private to the company member."),
		lockedBasePolicy("memorized_reports", "Memorized report settings are private to the company member."),
		lockedBasePolicy("report_email_schedules", "Scheduled reports contain private recipients and are managed only through staff routes."),
		lockedBasePolicy("report_favorites", "Report favorites are private to the company member."),
		lockedBasePolicy("report_packages", "Management report packages are private to the company member."),
		lockedBasePolicy("report_groups", "Combined report groups require authorization in every company."),
		lockedBasePolicy("report_sections", "Company report layout settings stay server-controlled."),
		lockedBasePolicy("daily_insights", "Daily insight copy and aggregate facts are generated server-side and read through the authorized staff route."),
		lockedBasePolicy(CollectionJournalEntryTemplates, "Journal entry templates stay server-controlled."),
		lockedBasePolicy(CollectionJournalTemplateLines, "Journal entry template lines stay server-controlled."),
		lockedBasePolicy(CollectionItemCategories, "Item categories stay locked until explicit read projections are added."),
		lockedBasePolicy(CollectionItems, "Catalog items, inventory quantities, and costs stay server-controlled."),
		lockedBasePolicy("item_components", "Bundle component definitions stay server-controlled."),
		lockedBasePolicy(CollectionInvoices, "Customer invoices stay server-controlled."),
		lockedBasePolicy("form_styles", "Sales form styles stay server-controlled."),
		lockedBasePolicy("invoice_templates", "Invoice templates stay server-controlled."),
		lockedBasePolicy("invoice_template_lines", "Invoice template lines stay server-controlled."),
		lockedBasePolicy("reminder_tiers", "Company payment reminder tiers stay server-controlled."),
		lockedBasePolicy("recurring_documents", "Recurring document templates stay server-controlled."),
		lockedBasePolicy("recurring_journal_entries", "Recurring journal templates stay server-controlled."),
		lockedBasePolicy("ll_recurring_occurrences", "Occurrence deduplication stays server-controlled."),
		lockedBasePolicy("currency_revaluations", "Period-end currency revaluation records stay server-controlled."),
		lockedBasePolicy(CollectionInvoiceLines, "Invoice lines stay server-controlled."),
		lockedBasePolicy(CollectionInvoicePaymentRequests, "Invoice milestone payment requests stay server-controlled over the invoice's single AR balance."),
		lockedBasePolicy(CollectionCreditMemos, "Credit memos stay server-controlled."),
		lockedBasePolicy(CollectionSalesReceipts, "Sales receipts use staff document actions."),
		lockedBasePolicy(CollectionSalesReceiptLines, "Sales receipt lines are written through the receipt service."),
		lockedBasePolicy(CollectionCreditMemoLines, "Credit memo lines stay server-controlled."),
		lockedBasePolicy(CollectionCustomerReceipts, "Customer receipts stay server-controlled."),
		lockedBasePolicy(CollectionReceiptApplications, "Receipt applications stay server-controlled."),
		lockedBasePolicy(CollectionBills, "Vendor bills stay server-controlled."),
		lockedBasePolicy(CollectionBillLines, "Bill lines stay server-controlled."),
		lockedBasePolicy(CollectionBillPayments, "Bill payments stay server-controlled."),
		lockedBasePolicy(CollectionBillPaymentApplications, "Bill payment applications stay server-controlled."),
		lockedBasePolicy(CollectionSalesOrders, "Sales orders stay server-controlled."),
		lockedBasePolicy(CollectionSalesOrderLines, "Sales order lines stay server-controlled."),
		lockedBasePolicy(CollectionEstimates, "Customer estimates stay server-controlled."),
		lockedBasePolicy(CollectionEstimateLines, "Estimate lines stay server-controlled."),
		lockedBasePolicy(CollectionPurchaseOrders, "Purchase orders stay server-controlled."),
		lockedBasePolicy(CollectionPurchaseOrderLines, "Purchase order lines stay server-controlled."),
		lockedBasePolicy(CollectionVendorCredits, "Vendor credits stay server-controlled."),
		lockedBasePolicy(CollectionVendorCreditLines, "Vendor credit lines stay server-controlled."),
		lockedBasePolicy(CollectionTransfers, "Account transfers stay server-controlled."),
		lockedBasePolicy(CollectionOpeningBalanceStates, "Opening balance workflow state stays server-controlled."),
		lockedBasePolicy(CollectionOpeningBalanceRows, "Opening balance targets stay server-controlled."),
		lockedBasePolicy(CollectionDeposits, "Bank deposits stay server-controlled."),
		lockedBasePolicy(CollectionDepositLines, "Deposit lines stay server-controlled."),
		lockedBasePolicy(CollectionCheques, "Cheques stay server-controlled."),
		lockedBasePolicy(CollectionChequeLines, "Cheque lines stay server-controlled."),
		lockedBasePolicy(CollectionStockAdjustments, "Stock adjustments stay server-controlled."),
		lockedBasePolicy(CollectionStockAdjustmentLines, "Stock adjustment lines stay server-controlled."),
		lockedBasePolicy(CollectionAssetCategories, "Fixed asset categories stay server-controlled."),
		lockedBasePolicy(CollectionAssets, "Fixed assets and their originating document stay server-controlled."),
		lockedBasePolicy("asset_depreciation_entries", "Asset depreciation journal links stay server-controlled."),
		lockedBasePolicy(CollectionJobs, "Durable background jobs and worker leases stay server-controlled."),
		lockedBasePolicy("ll_job_runs", "Durable attempt history stays server-controlled."),
		lockedBasePolicy("ll_stripe_oauth_states", "Stripe OAuth state is used only by the authenticated Connect callback."),
		lockedBasePolicy("ll_stripe_checkouts", "Stripe checkout snapshots and tenant bindings are server-managed."),
		lockedBasePolicy("ll_ingress_events", "Verified ingress receipts stay server-controlled."),
		lockedBasePolicy(CollectionStockLayers, "FIFO inventory cost layers stay server-controlled."),
		lockedBasePolicy(CollectionStockMovements, "Inventory movements, journal links, and notes stay server-controlled."),
		lockedBasePolicy(CollectionTaxAgencies, "Tax agencies stay server-controlled."),
		lockedBasePolicy(CollectionTaxCodes, "Tax codes stay server-controlled."),
		lockedBasePolicy(CollectionTaxReturns, "Tax returns and filed period snapshots stay server-controlled."),
		lockedBasePolicy("tax_return_payments", "Tax return payments stay server-controlled."),
		lockedBasePolicy(CollectionExchangeRates, "Shared rates and tenant overrides stay server-controlled."),
		lockedBasePolicy(CollectionCompanyCurrencies, "Enabled currencies and AR/AP control-account mappings stay server-controlled."),
		lockedBasePolicy(CollectionPaymentTerms, "Payment terms stay server-controlled until a restricted read projection exists."),
		lockedBasePolicy(CollectionPaymentMethods, "Payment methods stay server-controlled until a restricted read projection exists."),
		lockedBasePolicy(CollectionClassifications, "Reporting classes are edited through the authorized reference-list route."),
		lockedBasePolicy(CollectionLocations, "Reporting locations are edited through the authorized reference-list route."),
		lockedBasePolicy(CollectionFunds, "Reporting funds are edited through the authorized reference-list route."),
		lockedBasePolicy(CollectionDonations, "Donations and their restricted/deferred posting stay server-controlled."),
		lockedBasePolicy(CollectionGrants, "Grants, award postings and deferred recognition stay server-controlled."),
		lockedBasePolicy(CollectionGrantRecognitions, "Grant revenue recognition rows stay server-controlled."),
		lockedBasePolicy(CollectionMembershipLevels, "Membership levels are edited through the authorized staff route."),
		lockedBasePolicy(CollectionMembers, "Membership records, dues and auto-renew schedules stay server-controlled."),
		lockedBasePolicy(CollectionBankReconciliations, "Bank reconciliation records and journal links stay server-controlled."),
		lockedBasePolicy("bank_import_profiles", "Statement mapping profiles stay server-controlled."),
		lockedBasePolicy("bank_statement_imports", "Statement file uploads and import state stay server-controlled."),
		lockedBasePolicy("bank_statement_lines", "Parsed statement lines stay server-controlled."),
		lockedBasePolicy("bank_rules", "Bank rules stay server-controlled."),
		lockedBasePolicy("expenses", "Pay-now expenses are posted through authorized ledger commands."),
		lockedBasePolicy("expense_lines", "Expense categories and tax splits stay server-controlled."),
		lockedBasePolicy(CollectionEmployeePayrollProfiles, "Employee payroll profiles and encrypted tax IDs stay server-controlled."),
		lockedBasePolicy("time_off_policies", "Time-off policies stay server-controlled."),
		lockedBasePolicy("employee_time_off_policies", "Employee time-off assignments stay server-controlled."),
		lockedBasePolicy("employee_accrual_balances", "Payroll accrual balances stay server-controlled."),
		lockedBasePolicy(CollectionPayrollSchedules, "Pay schedules are edited through the authorized payroll route."),
		lockedBasePolicy(CollectionTimeEntries, "Time entries feed payroll and billing through authorized ledger commands."),
		lockedBasePolicy(CollectionTimeOffRequests, "Time-off requests and their approval trail stay server-controlled."),
		lockedBasePolicy(CollectionPayRuns, "Pay runs stay server-controlled."),
		lockedBasePolicy(CollectionPayRunItems, "Calculated pay run items, their wage and dimension snapshots, and deductions stay server-controlled."),
		lockedBasePolicy("payroll_cheques", "Payroll cheques are issued and voided through authorized ledger commands."),
		lockedBasePolicy("pay_run_line_accruals", "Per-run accrual snapshots stay server-controlled."),
		lockedBasePolicy("employee_recurring_items", "Employee recurring payroll setup stays server-controlled."),
	}
}

func lockedBasePolicy(name, rationale string) CollectionPolicy {
	return CollectionPolicy{
		Name:                       name,
		Kind:                       core.CollectionTypeBase,
		Mode:                       AccessLocked,
		AllowRealtimeSubscriptions: false,
		AllowNativeFileDownloads:   false,
		Rationale:                  rationale,
	}
}

// DeferredPhase2Projections records the low-risk reference lookups called out
// in migration plan item 13 whose collections are created in Phase 2 (items 20 & 25).
func DeferredPhase2Projections() []DeferredProjection {
	return []DeferredProjection{
		{Collection: CollectionPaymentTerms, Phase: "Phase 2 (items 20 & 25)", Status: "deferred", Notes: "The locked base table exists. A restricted tenant-scoped read projection for Lists, Customers and Vendors is pending."},
		{Collection: CollectionPaymentMethods, Phase: "Phase 2 (items 20 & 25)", Status: "deferred", Notes: "The locked base table exists. A restricted read projection excluding private processor configuration is pending."},
		{Collection: "item_categories", Phase: "Phase 2 (items 20 & 25)", Status: "delivered", Notes: "Tenant-scoped read and lease-guarded editor in the lists reference API; native collection rules stay locked."},
		{Collection: "classes", Phase: "Phase 2 (items 20 & 25)", Status: "deferred_until_schema", Notes: "Tenant-scoped classification lookup once master data schema lands."},
		{Collection: "locations", Phase: "Phase 2 (items 20 & 25)", Status: "deferred_until_schema", Notes: "Tenant-scoped location lookup once master data schema lands."},
	}
}

// PolicyForCollection looks up the explicit access manifest policy by collection name.
func PolicyForCollection(name string) (CollectionPolicy, bool) {
	for _, p := range Manifest() {
		if p.Name == name {
			return p, true
		}
	}
	return CollectionPolicy{}, false
}

// ValidateSchema checks that every non-system collection in app appears in the
// explicit access manifest with exact matching collection kind and API rules,
// and that native batch requests remain disabled. Fails closed if any unknown
// collection exists or any rule drifts.
func ValidateSchema(app core.App) error {
	if app == nil {
		return ErrInvalidActor
	}
	if app.Settings().Batch.Enabled {
		return fmt.Errorf("access manifest violation: native batch API must be disabled")
	}

	collections, err := app.FindAllCollections()
	if err != nil {
		return fmt.Errorf("load collections for manifest validation: %w", err)
	}

	manifest := Manifest()
	byName := make(map[string]CollectionPolicy, len(manifest))
	for _, p := range manifest {
		byName[p.Name] = p
	}

	seen := make(map[string]bool, len(manifest))
	for _, col := range collections {
		if col.System {
			continue
		}

		policy, ok := byName[col.Name]
		if !ok {
			return fmt.Errorf("access manifest violation: unmanifested collection %q", col.Name)
		}
		seen[col.Name] = true

		if col.Type != policy.Kind {
			return fmt.Errorf("access manifest violation: collection %q has type %q, want %q", col.Name, col.Type, policy.Kind)
		}

		if col.IsAuth() && col.ManageRule != nil {
			return fmt.Errorf("access manifest violation: auth collection %q ManageRule must be locked (nil)", col.Name)
		}

		if policy.Mode == AccessLocked {
			if col.ListRule != nil || col.ViewRule != nil || col.CreateRule != nil || col.UpdateRule != nil || col.DeleteRule != nil {
				return fmt.Errorf("access manifest violation: locked collection %q must keep all API rules nil", col.Name)
			}
			continue
		}

		if err := compareRule(col.Name, "ListRule", col.ListRule, policy.ExpectedListRule); err != nil {
			return err
		}
		if err := compareRule(col.Name, "ViewRule", col.ViewRule, policy.ExpectedViewRule); err != nil {
			return err
		}
		if err := compareRule(col.Name, "CreateRule", col.CreateRule, policy.ExpectedCreateRule); err != nil {
			return err
		}
		if err := compareRule(col.Name, "UpdateRule", col.UpdateRule, policy.ExpectedUpdateRule); err != nil {
			return err
		}
		if err := compareRule(col.Name, "DeleteRule", col.DeleteRule, policy.ExpectedDeleteRule); err != nil {
			return err
		}
	}

	for _, p := range manifest {
		if !seen[p.Name] {
			return fmt.Errorf("access manifest violation: expected collection %q not found in database", p.Name)
		}
	}

	return nil
}

func compareRule(collectionName, ruleName string, got, want *string) error {
	if got == nil && want == nil {
		return nil
	}
	if got == nil || want == nil || *got != *want {
		return fmt.Errorf("access manifest violation: %s.%s drifted (got=%v, want=%v)",
			collectionName, ruleName, formatRulePtr(got), formatRulePtr(want))
	}
	return nil
}

func formatRulePtr(p *string) string {
	if p == nil {
		return "<nil>"
	}
	return fmt.Sprintf("%q", *p)
}

func isFieldAllowed(field string, allowed []string) bool {
	return slices.Contains(allowed, field)
}
