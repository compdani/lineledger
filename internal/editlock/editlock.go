// Package editlock is the edit-lease foundation for current Go accounts,
// journal entries, asset categories, lists master data, contacts, deposits,
// cheques, items, fixed assets, pay-now expenses, invoices, credit memos,
// customer receipts, sales orders, bills, bill payments, and transfers.
//
// edit_locks is a locked PocketBase collection: its API rules stay nil, and
// this package checks live company membership inside staff lease writes.
// GuardMachineWrite is the machine-write guard. Callers pass the transaction
// app they already opened and wire the guard only after the lease behavior
// is validated.
package editlock

import (
	"errors"
	"fmt"
	"math"
	"os"
	"strconv"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/security"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
)

const (
	// Collection is the locked lease collection.
	Collection = "edit_locks"

	// Resource names are PocketBase collection names. The v1 path and ability
	// use the dashed API resource name; the collection name is the lock key.
	ResourceAccounts        = "accounts"
	ResourceJournalEntries  = "journal_entries"
	ResourceAssetCategories = "asset_categories"
	ResourcePaymentTerms    = "payment_terms"
	ResourcePaymentMethods  = "payment_methods"
	ResourceTaxAgencies     = "tax_agencies"
	ResourceTaxCodes        = "tax_codes"
	// ResourceClassifications, ResourceLocations and ResourceFunds are the
	// shared reference-list leases. The Vue settings tabs take them; there is
	// no REST v1 route or machine write scope.
	ResourceClassifications = "classifications"
	ResourceLocations       = "locations"
	ResourceFunds           = "funds"
	// ResourceContacts is the shared Contact lease. Customers, vendors, and
	// employees are role views of one row, so they take and block one lock.
	ResourceContacts       = "contacts"
	ResourceDeposits       = "deposits"
	ResourceCheques        = "cheques"
	ResourceItems          = "items"
	ResourceItemCategories = "item_categories"
	// ResourceAssets is the fixed-asset record lease. The v1 AssetController
	// update and destroy routes take it; create does not.
	ResourceAssets = "assets"
	// ResourceExpenses is the pay-now expense lease. Staff purchasing forms
	// take it. There is no v1 expense route, so it has no machine write scope.
	ResourceExpenses = "expenses"
	// ResourceInvoices is the customer-invoice lease. REST v1 update, post,
	// and delete take it. Create does not.
	ResourceInvoices = "invoices"
	// ResourceCreditMemos is the customer credit-memo lease. REST v1 update,
	// post, and delete take it. Create does not.
	ResourceCreditMemos   = "credit_memos"
	ResourceSalesReceipts = "sales_receipts"
	// ResourceCustomerReceipts is the customer-receipt lease. REST v1 update,
	// post, and delete take it. Create does not.
	ResourceCustomerReceipts = "customer_receipts"
	// ResourceSalesOrders is the sales-order lease. REST v1 update, fulfill,
	// cancel, and delete take it. Create does not.
	ResourceSalesOrders = "sales_orders"
	// ResourceEstimates is the customer-estimate (quote) lease. Staff update,
	// status changes, conversion, and delete take it. Create does not.
	ResourceEstimates = "estimates"
	// ResourceBills is the vendor-bill lease. REST v1 update, post, and delete
	// take it. Create does not.
	ResourceBills = "bills"
	// ResourceBillPayments is the bill-payment lease. REST v1 update, post,
	// and delete take it. Create does not.
	ResourceBillPayments = "bill_payments"
	// ResourcePurchaseOrders is the purchase-order lease. Staff save, receive,
	// cancel, and delete take it. Create does not.
	ResourcePurchaseOrders = "purchase_orders"
	// ResourceVendorCredits is the vendor-credit lease. Staff save, post, void,
	// and delete take it. Create does not.
	ResourceVendorCredits = "vendor_credits"
	// ResourceTransfers is the bank-transfer lease. REST v1 update, post, and
	// delete take it. Create does not.
	ResourceTransfers        = "transfers"
	ResourceJournalTemplates = "journal_entry_templates"
	ResourceTaxReturns       = "tax_returns"
	// ResourceRecurringJournals is the recurring journal-entry schedule lease.
	// The staff editor, show actions, and delete take it.
	ResourceRecurringJournals = "recurring_journal_entries"
	// ResourceRecurringDocuments is the recurring invoice/bill schedule lease.
	// Invoice schedules need the customers section and bill schedules need
	// vendors, so the lease narrows by the stored document_kind.
	ResourceRecurringDocuments = "recurring_documents"
	// ResourceCompanies is the company settings lease. The locked record is the
	// company row itself, so its record id is also the tenant id.
	ResourceCompanies = "companies"
	// ResourceBudgets is the account-budget editor lease. The staff form takes
	// it on update, and the index delete takes it before soft-deleting.
	ResourceBudgets = "budgets"
	// ResourceDonations, ResourceGrants and ResourceMembers are the nonprofit
	// records. Donations and grants open from Fundraising, members from
	// Customers, matching their routes.
	ResourceDonations = "donations"
	ResourceGrants    = "grants"
	ResourceMembers   = "members"
	// ResourceMembershipLevels is the settings-list membership tier lease.
	ResourceMembershipLevels = "membership_levels"
	// ResourceFormStyles is the settings-list form-style lease. The settings
	// dialog takes it on edit and the save checks it.
	ResourceFormStyles = "form_styles"
	// ResourceInvoiceTemplates is the invoice-template editor lease. The form
	// takes it on edit; the index delete verifies and releases it.
	ResourceInvoiceTemplates = "invoice_templates"
	// ResourcePayrollSchedules and ResourceTimeOffPolicies are the payroll
	// settings leases. Laravel lists PayrollSchedule and TimeOffPolicy in
	// EditLockables; time entries and time-off requests are not lockable.
	ResourcePayrollSchedules = "payroll_schedules"
	ResourceTimeOffPolicies  = "time_off_policies"
	// ResourceBankStatementImports is the For Review write lease. Every review
	// action (record, split, bulk, exclude, transfer pairing) takes the import
	// that owns the line.
	ResourceBankStatementImports = "bank_statement_imports"
	// ResourceTaxReturnPayments is the tax payment save/post/void lease.
	ResourceTaxReturnPayments = "tax_return_payments"

	// Staff routes live under the authorized app namespace. Heartbeat and
	// release are addressed by the lease token and do not include a company
	// slug, so a keeper ping cannot switch the caller's current company.
	AcquirePath   = "/api/lineledger/companies/{slug}/edit-locks"
	HeartbeatPath = "/api/lineledger/edit-locks/heartbeat"
	ReleasePath   = "/api/lineledger/edit-locks/release"

	StateHeld      = "held"
	StateIdle      = "idle"
	StateHeldBy    = "held_by"
	StateElsewhere = "elsewhere"
	StateChanged   = "changed"

	StatusHeld    = "held"
	StatusIdle    = "idle"
	StatusExpired = "expired"
	StatusLost    = "lost"

	tokenLength   = 40
	versionLength = 20
)

// SupportedResources is the explicit allowlist, in collection order.
func SupportedResources() []string {
	return []string{
		ResourceAccounts,
		ResourceJournalEntries,
		ResourceAssetCategories,
		ResourcePaymentTerms,
		ResourcePaymentMethods,
		ResourceTaxAgencies,
		ResourceTaxCodes,
		ResourceContacts,
		ResourceDeposits,
		ResourceCheques,
		ResourceItems,
		ResourceAssets,
		ResourceExpenses,
		ResourceJournalTemplates,
		ResourceTaxReturns,
		ResourceSalesReceipts,
		ResourceInvoices,
		ResourceCreditMemos,
		ResourceCustomerReceipts,
		ResourceSalesOrders,
		ResourceBills,
		ResourceBillPayments,
		ResourceTransfers,
		ResourceRecurringJournals,
		ResourceRecurringDocuments,
		ResourceCompanies,
		ResourcePurchaseOrders,
		ResourceVendorCredits,
		ResourceClassifications,
		ResourceLocations,
		ResourceFunds,
		ResourceEstimates,
		ResourceBudgets,
		ResourceFormStyles,
		ResourceInvoiceTemplates,
		ResourceDonations,
		ResourceGrants,
		ResourceMembers,
		ResourceMembershipLevels,
		ResourcePayrollSchedules,
		ResourceTimeOffPolicies,
		ResourceBankStatementImports,
		ResourceTaxReturnPayments,
		ResourceItemCategories,
	}
}

// Supports reports whether resource is in SupportedResources.
func Supports(resource string) bool {
	switch resource {
	case ResourceAccounts, ResourceJournalEntries, ResourceAssetCategories,
		ResourcePaymentTerms, ResourcePaymentMethods, ResourceTaxAgencies, ResourceTaxCodes,
		ResourceContacts, ResourceDeposits, ResourceCheques, ResourceItems, ResourceItemCategories, ResourceAssets,
		ResourceExpenses, ResourceInvoices, ResourceCreditMemos, ResourceSalesReceipts,
		ResourceCustomerReceipts, ResourceSalesOrders, ResourceBills,
		ResourceBillPayments, ResourceTransfers, ResourceJournalTemplates, ResourceTaxReturns,
		ResourceRecurringJournals, ResourceRecurringDocuments, ResourceCompanies,
		ResourcePurchaseOrders, ResourceVendorCredits, ResourceEstimates, ResourceBudgets,
		ResourceClassifications, ResourceLocations, ResourceFunds,
		ResourceFormStyles, ResourceInvoiceTemplates,
		ResourceDonations, ResourceGrants, ResourceMembers, ResourceMembershipLevels,
		ResourcePayrollSchedules, ResourceTimeOffPolicies,
		ResourceBankStatementImports, ResourceTaxReturnPayments:
		return true
	default:
		return false
	}
}

// Noun is the English record name used in lock messages. The names match
// EditLockables so staff and machine messages call a record the same thing.
func Noun(resource string) string {
	switch resource {
	case ResourceAccounts:
		return "account"
	case ResourceJournalEntries:
		return "journal entry"
	case ResourceJournalTemplates:
		return "journal entry template"
	case ResourceTaxReturns:
		return "tax return"
	case ResourceAssetCategories:
		return "asset category"
	case ResourcePaymentTerms:
		return "payment term"
	case ResourcePaymentMethods:
		return "payment method"
	case ResourceTaxAgencies:
		return "tax agency"
	case ResourceTaxCodes:
		return "tax code"
	case ResourceClassifications:
		return "class"
	case ResourceLocations:
		return "location"
	case ResourceFunds:
		return "fund"
	case ResourceContacts:
		return "contact"
	case ResourceDeposits:
		return "deposit"
	case ResourceCheques:
		return "cheque"
	case ResourceItems:
		return "item"
	case ResourceItemCategories:
		return "item category"
	case ResourceAssets:
		return "asset"
	case ResourceExpenses:
		return "expense"
	case ResourceInvoices:
		return "invoice"
	case ResourceCreditMemos:
		return "credit memo"
	case ResourceSalesReceipts:
		return "sales receipt"
	case ResourceCustomerReceipts:
		return "receipt"
	case ResourceSalesOrders:
		return "sales order"
	case ResourceEstimates:
		return "estimate"
	case ResourcePurchaseOrders:
		return "purchase order"
	case ResourceVendorCredits:
		return "vendor credit"
	case ResourceBills:
		return "bill"
	case ResourceBillPayments:
		return "bill payment"
	case ResourceTransfers:
		return "transfer"
	case ResourceRecurringJournals:
		return "recurring journal schedule"
	case ResourceRecurringDocuments:
		return "recurring document schedule"
	case ResourceCompanies:
		return "company"
	case ResourceBudgets:
		return "budget"
	case ResourceFormStyles:
		return "form style"
	case ResourceInvoiceTemplates:
		return "invoice template"
	case ResourceDonations:
		return "donation"
	case ResourceGrants:
		return "grant"
	case ResourceMembers:
		return "member"
	case ResourceMembershipLevels:
		return "membership level"
	case ResourcePayrollSchedules:
		return "payroll schedule"
	case ResourceTimeOffPolicies:
		return "time-off policy"
	case ResourceBankStatementImports:
		return "statement import"
	case ResourceTaxReturnPayments:
		return "tax payment"
	default:
		return "record"
	}
}

// RequiredWriteScope is the API ability a machine caller must already hold
// before GuardMachineWrite. This package does not read the key.
// Master-data resources match the ApiResource cases for their v1 URI segments.
// Contact routes use the write ability for their own role.
func RequiredWriteScope(resource string) (string, bool) {
	switch resource {
	case ResourceAccounts:
		return "accounts:write", true
	case ResourceJournalEntries:
		return "journal-entries:write", true
	case ResourceAssetCategories:
		return "asset-categories:write", true
	case ResourcePaymentTerms:
		return "payment-terms:write", true
	case ResourcePaymentMethods:
		return "payment-methods:write", true
	case ResourceTaxAgencies:
		return "tax-agencies:write", true
	case ResourceTaxCodes:
		return "tax-codes:write", true
	case ResourceDeposits:
		return "deposits:write", true
	case ResourceCheques:
		return "cheques:write", true
	case ResourceItems:
		return "items:write", true
	case ResourceItemCategories:
		return "", false
	case ResourceAssets:
		return "assets:write", true
	case ResourceInvoices:
		return "invoices:write", true
	case ResourceCreditMemos:
		return "credit-memos:write", true
	case ResourceCustomerReceipts:
		return "receipts:write", true
	case ResourceSalesOrders:
		return "sales-orders:write", true
	case ResourcePurchaseOrders:
		return "purchase-orders:write", true
	case ResourceVendorCredits:
		return "vendor-credits:write", true
	case ResourceBills:
		return "bills:write", true
	case ResourceBillPayments:
		return "bill-payments:write", true
	case ResourceTransfers:
		return "transfers:write", true
	case ResourceTaxReturns:
		return "tax-returns:write", true
	default:
		return "", false
	}
}

// RequiredStaffSection is the company section that may open the record in the
// web app. Accounts, journals, and fixed assets are accounting routes. Asset
// categories and the master-data lists are edited from lists.* routes, which
// Section::forRouteName maps to lists. Items use that same lists dialog.
// Contacts, deposits, and cheques have no single section;
// RequiredStaffSections returns every section that can open them. A deposit
// or cheque is edited from banking and from opening balances.
func RequiredStaffSection(resource string) (auth.Section, bool) {
	sections, ok := RequiredStaffSections(resource)
	if !ok || len(sections) != 1 {
		return "", false
	}
	return sections[0], true
}

// RequiredStaffSections is every company section that can open this resource.
// A single-section resource is required in full. Contacts accept any one of
// the three role sections, then the contact's own flags narrow that grant.
// Deposits and cheques accept banking or accounting. Those records are
// opened from the banking forms and from opening balances. Expenses accept
// the purchasing section only (auth.SectionVendors). Invoices accept the
// customers section, matching the invoices.* and credit-memos.* routes.
// Receipts and sales orders use that same customers section. Bills and bill
// payments use vendors. Transfers use banking.
func RequiredStaffSections(resource string) ([]auth.Section, bool) {
	switch resource {
	case ResourceAccounts, ResourceJournalEntries, ResourceAssets, ResourceJournalTemplates:
		return []auth.Section{auth.SectionAccounting}, true
	case ResourceExpenses:
		return []auth.Section{auth.SectionVendors}, true
	case ResourceInvoices, ResourceCreditMemos, ResourceCustomerReceipts, ResourceSalesOrders, ResourceSalesReceipts, ResourceEstimates:
		return []auth.Section{auth.SectionCustomers}, true
	case ResourceBills, ResourceBillPayments:
		// Both collections hold vendor and employee-reimbursement rows. The
		// lease authorization narrows the record to Vendors or Employees.
		return []auth.Section{auth.SectionVendors, auth.SectionEmployees}, true
	case ResourceTransfers:
		return []auth.Section{auth.SectionBanking}, true
	case ResourceRecurringJournals:
		return []auth.Section{auth.SectionAccounting}, true
	case ResourceRecurringDocuments:
		// Either section opens both kinds, as on Laravel's shared page.
		return []auth.Section{auth.SectionCustomers, auth.SectionVendors}, true
	case ResourceAssetCategories, ResourcePaymentTerms, ResourcePaymentMethods,
		ResourceTaxAgencies, ResourceTaxCodes, ResourceItems, ResourceItemCategories,
		ResourceClassifications, ResourceLocations, ResourceFunds,
		ResourceFormStyles:
		return []auth.Section{auth.SectionLists}, true
	case ResourceInvoiceTemplates:
		return []auth.Section{auth.SectionCustomers}, true
	case ResourceDonations, ResourceGrants:
		return []auth.Section{auth.SectionFundraising}, true
	case ResourceMembers:
		return []auth.Section{auth.SectionCustomers}, true
	case ResourceMembershipLevels:
		return []auth.Section{auth.SectionLists}, true
	case ResourcePayrollSchedules, ResourceTimeOffPolicies:
		return []auth.Section{auth.SectionPayroll}, true
	case ResourceBankStatementImports:
		return []auth.Section{auth.SectionBanking}, true
	case ResourceTaxReturns, ResourceTaxReturnPayments:
		return []auth.Section{auth.SectionReports}, true
	case ResourceCompanies:
		return []auth.Section{auth.SectionSettings}, true
	case ResourceBudgets:
		return []auth.Section{auth.SectionReports}, true
	case ResourceContacts:
		return []auth.Section{auth.SectionCustomers, auth.SectionVendors, auth.SectionEmployees, auth.SectionLists, auth.SectionSettings}, true
	case ResourceDeposits, ResourceCheques:
		return []auth.Section{auth.SectionBanking, auth.SectionAccounting}, true
	default:
		return nil, false
	}
}

// Config mirrors config/edit_locks.php. Durations below the PHP minimums are
// raised when a lease is issued.
type Config struct {
	Enabled    bool
	TTL        time.Duration
	Heartbeat  time.Duration
	Idle       time.Duration
	PruneAfter time.Duration
}

// LoadConfig reads EDIT_LOCKS_* from the environment. Unset matches the PHP defaults.
func LoadConfig() Config {
	return Config{
		Enabled:    envBool("EDIT_LOCKS_ENABLED", true),
		TTL:        time.Duration(envInt("EDIT_LOCKS_TTL_SECONDS", 120)) * time.Second,
		Heartbeat:  time.Duration(envInt("EDIT_LOCKS_HEARTBEAT_SECONDS", 30)) * time.Second,
		Idle:       time.Duration(envInt("EDIT_LOCKS_IDLE_MINUTES", 15)) * time.Minute,
		PruneAfter: time.Duration(envInt("EDIT_LOCKS_PRUNE_AFTER_DAYS", 7)) * 24 * time.Hour,
	}
}

// Errors returned to callers besides access and lease conflicts.
var (
	ErrInvalidApp          = errors.New("edit lock requires a PocketBase app")
	ErrUnsupportedResource = errors.New("edit lock resource is not supported")
	ErrTakeoverForbidden   = errors.New("Only an owner or admin can take over editing.")
	errMissingWrite        = errors.New("edit lock write is missing")
)

// Locked refuses a machine write while a member holds the lease.
// Error names the holder. ClientSafeMessage does not.
type Locked struct {
	Resource          string
	Noun              string
	HolderUserID      string
	HolderName        string
	RetryAfterSeconds int
	ExpiresAtMs       int64
}

func (e *Locked) Error() string {
	return fmt.Sprintf("%s is editing this %s. Try again when they're done.", e.holderName(), e.noun())
}

// ClientSafeMessage is the API body. It names the record kind and never the holder.
func (e *Locked) ClientSafeMessage() string {
	return fmt.Sprintf("This %s is being edited by someone else in LineLedger. Try again shortly.", e.noun())
}

func (e *Locked) holderName() string {
	if e == nil || e.HolderName == "" {
		return "Someone"
	}
	return e.HolderName
}

func (e *Locked) noun() string {
	if e != nil && e.Noun != "" {
		return e.Noun
	}
	if e == nil {
		return "record"
	}
	return Noun(e.Resource)
}

// IsLocked reports whether err is a lease refusal.
func IsLocked(err error) bool {
	var locked *Locked
	return errors.As(err, &locked) && locked != nil
}

// Lost is a holder whose token and version can no longer save.
type Lost struct {
	State      string
	Noun       string
	HolderName string
	Message    string
}

func (e *Lost) Error() string {
	if e == nil {
		return ""
	}
	return e.Message
}

// Result is the outcome of Acquire.
type Result struct {
	Acquired     bool
	Disabled     bool
	Token        string
	Version      string
	ChangedAtMs  int64
	HasChangedAt bool
	Noun         string
	Holder       *Holder
}

// Holder is the member who currently has the lease.
type Holder struct {
	UserID         string
	Name           string
	AcquiredAtMs   int64
	LastActiveAtMs int64
	ExpiresAtMs    int64
}

// Heartbeat is the keeper poll result. Status is held, idle, expired, or lost.
type Heartbeat struct {
	Status  string `json:"status"`
	Version string `json:"version,omitempty"`
}

// Manager issues and checks leases. A nil clock uses time.Now.
type Manager struct {
	cfg    Config
	policy *access.Access
	clock  func() time.Time
}

// New builds a manager. A nil policy uses access.New, and a nil config uses LoadConfig.
func New(policy *access.Access, cfg *Config) *Manager {
	if policy == nil {
		policy = access.New()
	}
	loaded := LoadConfig()
	if cfg != nil {
		loaded = *cfg
	}
	return &Manager{cfg: loaded, policy: policy}
}

// SetClock replaces the clock used for expiry. Nil restores time.Now.
func (m *Manager) SetClock(now func() time.Time) {
	if m == nil {
		return
	}
	m.clock = now
}

// GuardMachineWrite is the package guard with default config and time.Now.
// txApp is the caller's existing transaction app; this function does not start
// one. recordID is the PocketBase record id, not the public numeric id.
//
// A live lease returns *Locked and does not call write. Otherwise write runs,
// and the conflict version is replaced on txApp whether write returns an
// error or not. That version update commits only when txApp's transaction
// commits.
func GuardMachineWrite(txApp core.App, companyID, resource, recordID string, write func() error) error {
	return New(nil, nil).GuardMachineWrite(txApp, companyID, resource, recordID, write)
}

// GuardMachineWrite is the manager guard. See the package function for the
// transaction and record-id rules. An empty actor is implied: any live holder
// refuses the write, including the member who holds the lease.
func (m *Manager) GuardMachineWrite(txApp core.App, companyID, resource, recordID string, write func() error) error {
	if txApp == nil {
		return ErrInvalidApp
	}
	if m == nil || !m.enabled() {
		if write == nil {
			return errMissingWrite
		}
		return write()
	}
	if err := m.requireRecord(txApp, companyID, resource, recordID); err != nil {
		return err
	}
	if err := m.refuseIfHeld(txApp, companyID, resource, recordID); err != nil {
		return err
	}
	if write == nil {
		return errMissingWrite
	}
	writeErr := write()
	if touchErr := m.touch(txApp, companyID, resource, recordID); touchErr != nil {
		if writeErr != nil {
			return fmt.Errorf("%w (edit lock version update: %v)", writeErr, touchErr)
		}
		return touchErr
	}
	return writeErr
}

// Touch replaces the conflict version for a derived write. It does not refuse
// a live holder. On a rolled-back transaction the caller can invoke Touch on
// the root app so the version still moves.
func (m *Manager) Touch(app core.App, companyID, resource, recordID string) error {
	if app == nil {
		return ErrInvalidApp
	}
	if m == nil || !m.enabled() {
		return nil
	}
	if err := m.requireRecord(app, companyID, resource, recordID); err != nil {
		return err
	}
	return m.touch(app, companyID, resource, recordID)
}

// CurrentVersion is the conflict version stored for the record, or empty when
// nobody has opened or written it yet.
func (m *Manager) CurrentVersion(app core.App, companyID, resource, recordID string) (string, error) {
	if app == nil {
		return "", ErrInvalidApp
	}
	if err := m.requireRecord(app, companyID, resource, recordID); err != nil {
		return "", err
	}
	row, err := findLock(app, companyID, resource, recordID)
	if err != nil || row == nil {
		return "", err
	}
	return row.GetString("version"), nil
}

func (m *Manager) enabled() bool {
	return m != nil && m.cfg.Enabled
}

func (m *Manager) now() time.Time {
	if m != nil && m.clock != nil {
		return m.clock()
	}
	return time.Now()
}

func (m *Manager) nowMs() int64 {
	return m.now().UnixMilli()
}

func (m *Manager) ttlMs() int64 {
	d := time.Duration(0)
	if m != nil {
		d = m.cfg.TTL
	}
	if d < time.Second {
		d = 120 * time.Second
	}
	return d.Milliseconds()
}

func (m *Manager) idleMs() int64 {
	d := time.Duration(0)
	if m != nil {
		d = m.cfg.Idle
	}
	if d < time.Minute {
		d = 15 * time.Minute
	}
	return d.Milliseconds()
}

func (m *Manager) requireRecord(app core.App, companyID, resource, recordID string) error {
	if !Supports(resource) {
		return ErrUnsupportedResource
	}
	if strings.TrimSpace(companyID) == "" || strings.TrimSpace(recordID) == "" {
		return access.ErrCrossTenantRecord
	}
	if resource == ResourceCompanies {
		// The company row is its own tenant. Only the tenant itself may be
		// locked, and a soft-deleted company is not editable.
		if recordID != companyID {
			return access.ErrCrossTenantRecord
		}
		rec, err := app.FindRecordById(resource, recordID)
		if err != nil {
			if errors.Is(err, sqlErrNoRows) {
				return access.ErrCrossTenantRecord
			}
			return err
		}
		if rec.GetString("deleted_at") != "" {
			return access.ErrCrossTenantRecord
		}
		return nil
	}
	rec, err := app.FindRecordById(resource, recordID)
	if err != nil {
		if errors.Is(err, sqlErrNoRows) {
			return access.ErrCrossTenantRecord
		}
		return err
	}
	if rec.GetString("company") != companyID || rec.GetString("deleted_at") != "" {
		return access.ErrCrossTenantRecord
	}
	return nil
}

func (m *Manager) refuseIfHeld(app core.App, companyID, resource, recordID string) error {
	row, err := findLock(app, companyID, resource, recordID)
	if err != nil || row == nil || !m.rowHeld(app, row, m.nowMs()) {
		return err
	}
	return m.lockedFrom(app, resource, row)
}

func (m *Manager) lockedFrom(app core.App, resource string, row *core.Record) *Locked {
	now := m.nowMs()
	name, userID := holderName(app, row)
	recordID := ""
	if row != nil {
		recordID = row.GetString("record_id")
	}
	return &Locked{
		Resource:          resource,
		Noun:              recordNoun(app, resource, recordID),
		HolderUserID:      userID,
		HolderName:        name,
		RetryAfterSeconds: retryAfter(millis(row, "expires_at_ms"), now),
		ExpiresAtMs:       millis(row, "expires_at_ms"),
	}
}

func (m *Manager) rowHeld(app core.App, row *core.Record, now int64) bool {
	if row == nil {
		return false
	}
	holder := row.GetString("holder")
	if holder == "" || millis(row, "expires_at_ms") <= now {
		return false
	}
	user, err := app.FindRecordById(auth.CollectionUsers, holder)
	return err == nil && user != nil
}

func (m *Manager) touch(app core.App, companyID, resource, recordID string) error {
	if err := m.touchOnce(app, companyID, resource, recordID); err != nil {
		if isUnique(err) {
			return m.touchOnce(app, companyID, resource, recordID)
		}
		return err
	}
	return nil
}

func (m *Manager) touchOnce(app core.App, companyID, resource, recordID string) error {
	now := m.nowMs()
	version := security.RandomString(versionLength)
	n, err := exec(app, `
		UPDATE `+"`"+Collection+"`"+`
		SET `+"`version`"+` = {:version},
		    `+"`changed_at_ms`"+` = {:now}
		WHERE `+"`company`"+` = {:company}
		  AND `+"`resource`"+` = {:resource}
		  AND `+"`record_id`"+` = {:record}`, dbParams(companyID, resource, recordID, map[string]any{
		"version": version,
		"now":     now,
	}))
	if err != nil || n > 0 {
		return err
	}
	col, err := app.FindCollectionByNameOrId(Collection)
	if err != nil {
		return err
	}
	rec := core.NewRecord(col)
	rec.Set("company", companyID)
	rec.Set("resource", resource)
	rec.Set("record_id", recordID)
	rec.Set("version", version)
	rec.Set("changed_at_ms", now)
	return app.Save(rec)
}

func holderName(app core.App, row *core.Record) (string, string) {
	if row == nil {
		return "Someone", ""
	}
	id := row.GetString("holder")
	if id == "" {
		return "Someone", ""
	}
	user, err := app.FindRecordById(auth.CollectionUsers, id)
	if err != nil || user.GetString("name") == "" {
		return "Someone", id
	}
	return user.GetString("name"), id
}

func retryAfter(expires, now int64) int {
	if expires <= now {
		return 1
	}
	seconds := int(math.Ceil(float64(expires-now) / 1000))
	if seconds < 1 {
		return 1
	}
	return seconds
}

func millis(rec *core.Record, name string) int64 {
	if rec == nil {
		return 0
	}
	return int64(math.Round(rec.GetFloat(name)))
}

func envBool(key string, fallback bool) bool {
	raw, ok := os.LookupEnv(key)
	if !ok || strings.TrimSpace(raw) == "" {
		return fallback
	}
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "1", "true", "yes", "on":
		return true
	case "0", "false", "no", "off":
		return false
	default:
		return fallback
	}
}

func envInt(key string, fallback int) int {
	raw, ok := os.LookupEnv(key)
	if !ok || strings.TrimSpace(raw) == "" {
		return fallback
	}
	n, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil {
		return fallback
	}
	return n
}
