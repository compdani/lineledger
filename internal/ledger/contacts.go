package ledger

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"

	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/audit"
	"github.com/compdani/lineledger/internal/auth"
)

const (
	maxContactNameRunes    = 255
	maxContactPersonRunes  = 120
	maxContactEmailRunes   = 255
	maxContactPhoneRunes   = 64
	maxContactTaxRunes     = 64
	maxContactLineRunes    = 255
	maxContactCityRunes    = 120
	maxContactPostalRunes  = 40
	maxContactCountryRunes = 8

	// ContactPublicIDScope is the contacts.public_id sequence shared by directory
	// saves, merges, QuickBooks import, and the v1 customer, vendor, and
	// employee resources. Those writers must call NextSequence with this scope
	// so a seeded or imported contact cannot reuse an API id.
	ContactPublicIDScope = "contacts.public_id"
	contactPublicIDScope = ContactPublicIDScope

	auditActionContactCreated = "contact.created"
	auditActionContactUpdated = "contact.updated"
	auditActionContactMerged  = "contact.merged"
	auditResourceContact      = "contact"
)

// contactDirectoryAuthOptions is rechecked inside every contact write.
// auth.SectionContacts does not exist. Laravel gates the shared contact
// directory when the actor can reach customers, vendors, or employees
// (GlobalSearch / Section::forRouteName). Role-specific writes add those
// sections to AllSections so a customers clerk cannot rewrite a vendor.
var contactDirectoryAuthOptions = access.CompanyAuthOptions{
	AllowedAudiences: []access.ActorKind{
		access.ActorStaff,
		access.ActorAPIKey,
		access.ActorIntegration,
		access.ActorWorker,
	},
	AnySection: []auth.Section{
		auth.SectionCustomers,
		auth.SectionVendors,
		auth.SectionEmployees,
	},
}

// ContactInput is the transport-agnostic contact save command.
// ID 0 creates a contact. Any other ID replaces the mutable fields of that
// contact (full update, not a patch).
//
// Active is explicit: the zero value stores an inactive contact.
//
// ExpectedUpdated is the contact's native updated timestamp (ContactResult.Updated).
// Creates reject a non-empty value. Updates that change anything must echo the
// current timestamp. A request that already matches the stored contact succeeds
// without writing, including when ExpectedUpdated is stale or empty.
//
// CurrencyCode mirrors Laravel SaveContact: nil (omitted) preserves the stored
// currency on update and stores the home currency on create. A pointer to an
// empty string, or to the company's home currency, explicitly resets the
// contact to the home currency. A foreign code must be a supported two-decimal
// ISO 4217 currency enabled for the tenant. Laravel locks a contact's currency
// once it has invoices, bills, receipts, or bill payments on the books; an
// update that supplies a new code then keeps the stored one.
type ContactInput struct {
	// A pointer field that is absent is left as it is.
	ID                       int64   `json:"id"`
	ExpectedUpdated          string  `json:"expected_updated"`
	DisplayName              string  `json:"display_name"`
	CompanyName              string  `json:"company_name"`
	FirstName                string  `json:"first_name"`
	LastName                 string  `json:"last_name"`
	JobTitle                 *string `json:"job_title,omitempty"`
	Email                    string  `json:"email"`
	Phone                    string  `json:"phone"`
	Mobile                   *string `json:"mobile,omitempty"`
	AccountNo                *string `json:"account_no,omitempty"`
	TaxNumber                string  `json:"tax_number"`
	DefaultTermsID           *int64  `json:"default_terms_id,omitempty"`
	DefaultTaxCodeID         *int64  `json:"default_tax_code_id,omitempty"`
	PreferredPaymentMethodID *int64  `json:"preferred_payment_method_id,omitempty"`
	DefaultExpenseAccountID  *int64  `json:"default_expense_account_id,omitempty"`
	CreditLimitCents         *Cents  `json:"credit_limit_cents,omitempty"`
	Locale                   *string `json:"locale,omitempty"`
	ParentID                 *int64  `json:"parent_id,omitempty"`
	InvoiceEmailsEnabled     *bool   `json:"invoice_emails_enabled,omitempty"`
	ReminderEmailsEnabled    *bool   `json:"reminder_emails_enabled,omitempty"`
	IsCustomer               bool    `json:"is_customer"`
	IsVendor                 bool    `json:"is_vendor"`
	Track1099                *bool   `json:"track_1099,omitempty"`
	IsEmployee               bool    `json:"is_employee"`
	BillingLine1             string  `json:"billing_line1"`
	BillingLine2             string  `json:"billing_line2"`
	BillingCity              string  `json:"billing_city"`
	BillingRegion            string  `json:"billing_region"`
	BillingPostalCode        string  `json:"billing_postal_code"`
	BillingCountry           string  `json:"billing_country"`
	ShippingLine1            string  `json:"shipping_line1"`
	ShippingLine2            string  `json:"shipping_line2"`
	ShippingCity             string  `json:"shipping_city"`
	ShippingRegion           string  `json:"shipping_region"`
	ShippingPostalCode       string  `json:"shipping_postal_code"`
	ShippingCountry          string  `json:"shipping_country"`
	Notes                    string  `json:"notes"`
	Active                   bool    `json:"active"`
	CurrencyCode             *string `json:"currency_code,omitempty"`
	// OpeningBalanceCents posts the customer's opening Accounts-Receivable
	// balance through the same synthetic opening invoice the Opening Balances
	// workspace uses. It is accepted on create only; Laravel sets it once, then
	// edits it in the workspace.
	OpeningBalanceCents *Cents `json:"opening_balance_cents,omitempty"`
	OpeningBalanceDate  string `json:"opening_balance_date,omitempty"`
}

// ContactResult is the contact projection returned after a successful save.
// ID is the public numeric id. Updated is the native timestamp callers send
// back as ExpectedUpdated.
type ContactResult struct {
	ID                       int64  `json:"id"`
	DisplayName              string `json:"display_name"`
	CompanyName              string `json:"company_name"`
	FirstName                string `json:"first_name"`
	LastName                 string `json:"last_name"`
	JobTitle                 string `json:"job_title"`
	Email                    string `json:"email"`
	Phone                    string `json:"phone"`
	Mobile                   string `json:"mobile"`
	AccountNo                string `json:"account_no"`
	TaxNumber                string `json:"tax_number"`
	DefaultTermsID           int64  `json:"default_terms_id"`
	DefaultTaxCodeID         int64  `json:"default_tax_code_id"`
	PreferredPaymentMethodID int64  `json:"preferred_payment_method_id"`
	DefaultExpenseAccountID  int64  `json:"default_expense_account_id"`
	CreditLimitCents         *Cents `json:"credit_limit_cents,omitempty"`
	Locale                   string `json:"locale"`
	ParentID                 int64  `json:"parent_id"`
	InvoiceEmailsEnabled     bool   `json:"invoice_emails_enabled"`
	ReminderEmailsEnabled    bool   `json:"reminder_emails_enabled"`
	IsCustomer               bool   `json:"is_customer"`
	IsVendor                 bool   `json:"is_vendor"`
	Track1099                bool   `json:"track_1099"`
	IsEmployee               bool   `json:"is_employee"`
	BillingLine1             string `json:"billing_line1"`
	BillingLine2             string `json:"billing_line2"`
	BillingCity              string `json:"billing_city"`
	BillingRegion            string `json:"billing_region"`
	BillingPostalCode        string `json:"billing_postal_code"`
	BillingCountry           string `json:"billing_country"`
	ShippingLine1            string `json:"shipping_line1"`
	ShippingLine2            string `json:"shipping_line2"`
	ShippingCity             string `json:"shipping_city"`
	ShippingRegion           string `json:"shipping_region"`
	ShippingPostalCode       string `json:"shipping_postal_code"`
	ShippingCountry          string `json:"shipping_country"`
	Notes                    string `json:"notes"`
	Active                   bool   `json:"active"`
	CurrencyCode             string `json:"currency_code"`
	Updated                  string `json:"updated"`
	Created                  string `json:"created"`
}

// ContactMergeResult reports a completed contact merge. SourceID and Target.ID
// are public ids. MovedReferences counts rows repointed in each table.
type ContactMergeResult struct {
	SourceID        int64            `json:"source_id"`
	Target          ContactResult    `json:"target"`
	MovedReferences map[string]int64 `json:"moved_references"`
}

// Sentinel errors for contact saves and merges. Authorization errors from
// internal/access are returned unchanged.
var (
	ErrInvalidContact          = errors.New("invalid contact")
	ErrContactNotFound         = errors.New("contact not found")
	ErrContactConflict         = errors.New("contact conflict")
	ErrContactCurrencyMismatch = errors.New("contact currency mismatch")
)

type normalizedContact struct {
	id                       int64
	expectedUpdated          string
	displayName              string
	companyName              string
	firstName                string
	lastName                 string
	jobTitle                 *string
	email                    string
	phone                    string
	mobile                   *string
	accountNo                *string
	defaultTermsRecordID     *string
	defaultTaxRecordID       *string
	preferredPaymentRecordID *string
	defaultExpenseRecordID   *string
	creditLimitCents         *Cents
	locale                   *string
	parentRecordID           *string
	parentID                 int64
	invoiceEmailsEnabled     *bool
	reminderEmailsEnabled    *bool
	taxNumber                string
	isCustomer               bool
	isVendor                 bool
	track1099                *bool
	isEmployee               bool
	billingLine1             string
	billingLine2             string
	billingCity              string
	billingRegion            string
	billingPostalCode        string
	billingCountry           string
	shippingLine1            string
	shippingLine2            string
	shippingCity             string
	shippingRegion           string
	shippingPostalCode       string
	shippingCountry          string
	notes                    string
	active                   bool
	currencySet              bool
	currencyCode             string
}

// contactReferenceColumn is one same-company column repointed by MergeContact.
// deposits has no contact column; the relation lives on deposit_lines.
// cheques stores the payee on payee_contact, and cheque_lines.contact is separate.
type contactReferenceColumn struct {
	table  string
	column string
}

func contactReferenceColumns() []contactReferenceColumn {
	return []contactReferenceColumn{
		{"contacts", "parent"},
		{"journal_lines", "contact"},
		{"invoices", "contact"},
		{"invoices", "sales_rep"},
		{"estimates", "contact"},
		{"estimates", "sales_rep"},
		{"sales_orders", "contact"},
		{"sales_orders", "sales_rep"},
		{"credit_memos", "contact"},
		{"credit_memos", "sales_rep"},
		{"customer_receipts", "contact"},
		{"ll_stripe_checkouts", "contact"},
		{"sales_receipts", "contact"},
		{"deposit_lines", "contact"},
		{"donations", "contact"},
		{"grants", "funder_contact"},
		{"members", "contact"},
		{"bills", "contact"},
		{"vendor_credits", "contact"},
		{"bill_payments", "contact"},
		{"cheques", "payee_contact"},
		{"cheque_lines", "contact"},
		{"purchase_orders", "contact"},
		{"expenses", "payee_contact"},
		{"employee_payroll_profiles", "contact"},
		{"pay_run_items", "contact"},
		{"payroll_cheques", "payee_contact"},
		{"time_entries", "contact"},
		{"time_entries", "customer"},
		{"time_off_requests", "contact"},
		{"bank_statement_lines", "suggested_contact"},
		{"inbox_items", "suggested_contact"},
		{"bank_rules", "action_contact"},
	}
}

// SaveContact creates or fully updates one company contact.
//
// The tenant and contact-directory policy are authorized again inside the
// write transaction. Create allocates the public id from contacts.public_id.
// Display name is required, and the contact must hold at least one of the
// customer, vendor, or employee roles. The actor must hold the section for
// every role on the stored contact and on the submitted command.
func (s *Service) SaveContact(ctx context.Context, actor *access.Principal, companyID string, input ContactInput) (ContactResult, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return ContactResult{}, access.ErrInvalidActor
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return ContactResult{}, err
		}
	}

	var lastErr error
	for attempt := 0; attempt < maxTxRetryAttempts; attempt++ {
		if ctx != nil {
			if err := ctx.Err(); err != nil {
				return ContactResult{}, err
			}
		}

		var result ContactResult
		txErr := s.app.RunInTransaction(func(txApp core.App) error {
			var err error
			result, err = s.saveContactInTx(txApp, actor, companyID, input)
			return err
		})
		if txErr == nil {
			return result, nil
		}
		if isBusyError(txErr) || errors.Is(txErr, errRetryableTxRace) {
			lastErr = txErr
			backoff := time.Duration(attempt%5+1) * time.Millisecond
			if ctx != nil {
				timer := time.NewTimer(backoff)
				select {
				case <-ctx.Done():
					timer.Stop()
					return ContactResult{}, ctx.Err()
				case <-timer.C:
				}
			} else {
				time.Sleep(backoff)
			}
			continue
		}
		return ContactResult{}, txErr
	}
	return ContactResult{}, fmt.Errorf("contact save exhausted retries: %w", lastErr)
}

// MergeContact repoints one company's references from sourcePublicID to
// targetPublicID, unions role flags onto the target, fills the target's blank
// email, phone, tax number, and company name from the source, then soft-deletes
// the source. Both contacts must be active and not deleted. The actor must hold
// every section implied by either contact's roles.
func (s *Service) MergeContact(ctx context.Context, actor *access.Principal, companyID string, sourcePublicID, targetPublicID int64) (ContactMergeResult, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return ContactMergeResult{}, access.ErrInvalidActor
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return ContactMergeResult{}, err
		}
	}

	var lastErr error
	for attempt := 0; attempt < maxTxRetryAttempts; attempt++ {
		if ctx != nil {
			if err := ctx.Err(); err != nil {
				return ContactMergeResult{}, err
			}
		}

		var result ContactMergeResult
		txErr := s.app.RunInTransaction(func(txApp core.App) error {
			var err error
			result, err = s.mergeContactInTx(txApp, actor, companyID, sourcePublicID, targetPublicID)
			return err
		})
		if txErr == nil {
			return result, nil
		}
		if isBusyError(txErr) || errors.Is(txErr, errRetryableTxRace) {
			lastErr = txErr
			backoff := time.Duration(attempt%5+1) * time.Millisecond
			if ctx != nil {
				timer := time.NewTimer(backoff)
				select {
				case <-ctx.Done():
					timer.Stop()
					return ContactMergeResult{}, ctx.Err()
				case <-timer.C:
				}
			} else {
				time.Sleep(backoff)
			}
			continue
		}
		return ContactMergeResult{}, txErr
	}
	return ContactMergeResult{}, fmt.Errorf("contact merge exhausted retries: %w", lastErr)
}

func (s *Service) saveContactInTx(txApp core.App, actor *access.Principal, companyID string, input ContactInput) (ContactResult, error) {
	tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, contactDirectoryAuthOptions)
	if err != nil {
		return ContactResult{}, err
	}
	norm, err := normalizeContactInput(input)
	if err != nil {
		return ContactResult{}, err
	}
	if err := resolveContactProfileRelations(txApp, tenant.Company.Id, input, &norm); err != nil {
		return ContactResult{}, err
	}
	if !norm.isVendor || tenant.Company.GetString("address_country") != "US" {
		disabled := false
		norm.track1099 = &disabled
	}
	// Laravel normalizes the company's own currency (and blank input) to the
	// home currency before storing it.
	if norm.currencySet && isCompanyHomeCurrency(tenant.Company, norm.currencyCode) {
		norm.currencyCode = ""
	}
	if err := authorizeContactRoles(s.authorizer, txApp, actor, companyID, norm.isCustomer, norm.isVendor, norm.isEmployee); err != nil {
		return ContactResult{}, err
	}
	nowUTC := time.Now().UTC()

	if norm.id == 0 {
		if err := validateContactOpeningBalance(input, norm); err != nil {
			return ContactResult{}, err
		}
		if norm.currencySet {
			if err := validateContactCurrencyInTx(txApp, tenant.Company, norm.currencyCode); err != nil {
				return ContactResult{}, err
			}
		}
		return createContact(txApp, tenant, actor, norm, input, nowUTC)
	}

	if input.OpeningBalanceCents != nil && int64(*input.OpeningBalanceCents) != 0 {
		return ContactResult{}, fmt.Errorf("%w: an opening balance is set once, when the customer is created", ErrInvalidContact)
	}
	if strings.TrimSpace(input.OpeningBalanceDate) != "" {
		return ContactResult{}, fmt.Errorf("%w: an opening balance is set once, when the customer is created", ErrInvalidContact)
	}
	rec, err := findCompanyContact(txApp, companyID, norm.id, false)
	if err != nil {
		return ContactResult{}, err
	}
	if rec == nil {
		return ContactResult{}, fmt.Errorf("%w: contact %d", ErrContactNotFound, norm.id)
	}
	if err := authorizeContactRoles(
		s.authorizer, txApp, actor, companyID,
		norm.isCustomer || rec.GetBool("is_customer"),
		norm.isVendor || rec.GetBool("is_vendor"),
		norm.isEmployee || rec.GetBool("is_employee"),
	); err != nil {
		return ContactResult{}, err
	}
	if norm.currencySet {
		storedCurrency := normalizedContactCurrency(tenant.Company, rec)
		locked, err := contactCurrencyLocked(txApp, companyID, rec.Id)
		if err != nil {
			return ContactResult{}, err
		}
		switch {
		case locked:
			// Laravel's SaveContact only applies currency_code while
			// canChangeCurrency(); a locked contact keeps its stored code and
			// the rest of the update still succeeds.
			norm.currencySet = false
			norm.currencyCode = ""
		case norm.currencyCode != storedCurrency:
			if err := validateContactCurrencyInTx(txApp, tenant.Company, norm.currencyCode); err != nil {
				return ContactResult{}, err
			}
		}
	}
	if contactInputMatches(rec, norm) {
		return contactResult(txApp, rec)
	}
	if !accountUpdatedMatches(rec, norm.expectedUpdated) {
		return ContactResult{}, fmt.Errorf("%w: stale contact update", ErrContactConflict)
	}

	before := snapshotContact(rec)
	original := rec.Original()
	applyContactMutation(rec, norm)
	advanceAccountUpdated(rec)
	if err := txApp.Save(rec); err != nil {
		if isUniqueConstraintError(err) {
			return ContactResult{}, fmt.Errorf("%w: contact id update race: %w", errRetryableTxRace, err)
		}
		return ContactResult{}, fmt.Errorf("update contact: %w", err)
	}
	if err := writeContactAuditRow(txApp, companyID, actor, nowUTC, auditActionContactUpdated, rec.Id, map[string]any{
		"before":  before,
		"after":   snapshotContact(rec),
		"changes": AuditModelChanges(AuditModelAttributes(original), AuditModelAttributes(rec)),
	}); err != nil {
		return ContactResult{}, err
	}
	return contactResult(txApp, rec)
}

func createContact(
	txApp core.App,
	tenant *access.AuthorizedTenant,
	actor *access.Principal,
	norm normalizedContact,
	input ContactInput,
	nowUTC time.Time,
) (ContactResult, error) {
	companyID := tenant.Company.Id
	publicID, err := NextSequence(txApp, contactPublicIDScope)
	if err != nil {
		return ContactResult{}, err
	}
	col, err := txApp.FindCollectionByNameOrId(CollectionContacts)
	if err != nil {
		return ContactResult{}, fmt.Errorf("load %s collection: %w", CollectionContacts, err)
	}
	rec := core.NewRecord(col)
	rec.Set("public_id", publicID)
	rec.Set("company", companyID)
	applyContactMutation(rec, norm)
	if err := txApp.Save(rec); err != nil {
		if isUniqueConstraintError(err) {
			return ContactResult{}, fmt.Errorf("%w: contact id insert race: %w", errRetryableTxRace, err)
		}
		return ContactResult{}, fmt.Errorf("create contact: %w", err)
	}
	payload := map[string]any{"contact": snapshotContact(rec), "attributes": AuditModelAttributes(rec)}
	document, err := postContactOpeningBalance(txApp, tenant, rec, input)
	if err != nil {
		return ContactResult{}, err
	}
	if document != nil {
		payload["opening_balance"] = map[string]any{
			"document_type": "invoice",
			"document_id":   int64(document.GetFloat("public_id")),
			"amount_cents":  document.GetInt64("total_cents"),
			"date":          document.GetString("invoice_date"),
		}
	}
	if err := writeContactAuditRow(txApp, companyID, actor, nowUTC, auditActionContactCreated, rec.Id, payload); err != nil {
		return ContactResult{}, err
	}
	return contactResult(txApp, rec)
}

func validateContactOpeningBalance(input ContactInput, norm normalizedContact) error {
	if input.OpeningBalanceCents == nil {
		if strings.TrimSpace(input.OpeningBalanceDate) != "" {
			return fmt.Errorf("%w: enter an opening balance amount with its date", ErrInvalidContact)
		}
		return nil
	}
	amount := int64(*input.OpeningBalanceCents)
	if amount < 0 || amount > MaxSafeCents {
		return fmt.Errorf("%w: the opening balance must be zero or a positive amount", ErrInvalidContact)
	}
	if amount == 0 {
		return nil
	}
	if !norm.isCustomer {
		return fmt.Errorf("%w: only a customer can carry an opening receivable", ErrInvalidContact)
	}
	rawDate := strings.TrimSpace(input.OpeningBalanceDate)
	if rawDate == "" {
		return fmt.Errorf("%w: choose the date of the opening balance", ErrInvalidContact)
	}
	if _, err := ParseDateOnly(rawDate); err != nil {
		return fmt.Errorf("%w: enter a valid opening balance date", ErrInvalidContact)
	}
	return nil
}

func postContactOpeningBalance(txApp core.App, tenant *access.AuthorizedTenant, contact *core.Record, input ContactInput) (*core.Record, error) {
	if input.OpeningBalanceCents == nil || int64(*input.OpeningBalanceCents) <= 0 {
		return nil, nil
	}
	date := DateOnly(strings.TrimSpace(input.OpeningBalanceDate))
	state, err := openingBalanceState(txApp, tenant.Company.Id)
	if errors.Is(err, sql.ErrNoRows) {
		col, colErr := txApp.FindCollectionByNameOrId(access.CollectionOpeningBalanceStates)
		if colErr != nil {
			return nil, colErr
		}
		state = core.NewRecord(col)
		state.Set("company", tenant.Company.Id)
		state.Set("as_of_date", string(date))
		state.Set("created_by_user", staffUserID(tenant.Principal))
		state.Set("status", "active")
		if err := txApp.Save(state); err != nil {
			if isUniqueConstraintError(err) {
				return nil, fmt.Errorf("%w: %v", errRetryableTxRace, err)
			}
			return nil, err
		}
	} else if err != nil {
		return nil, err
	}
	if state.GetString("status") == "finalized" {
		return nil, fmt.Errorf("%w: opening balances are finalized", ErrInvalidContact)
	}
	if err := createOpeningContactDocument(context.Background(), txApp, tenant, state, openingInvoice, contact, date, int64(*input.OpeningBalanceCents), ""); err != nil {
		return nil, err
	}
	return txApp.FindFirstRecordByFilter(CollectionInvoices,
		"company = {:company} && contact = {:contact} && is_opening_balance = true && status != 'voided' && deleted_at = ''",
		dbx.Params{"company": tenant.Company.Id, "contact": contact.Id})
}

func (s *Service) mergeContactInTx(txApp core.App, actor *access.Principal, companyID string, sourcePublicID, targetPublicID int64) (ContactMergeResult, error) {
	tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, contactDirectoryAuthOptions)
	if err != nil {
		return ContactMergeResult{}, err
	}
	if sourcePublicID <= 0 || targetPublicID <= 0 || sourcePublicID > MaxSafeCents || targetPublicID > MaxSafeCents || sourcePublicID == targetPublicID {
		return ContactMergeResult{}, fmt.Errorf("%w: choose two different contacts to merge", ErrInvalidContact)
	}

	source, err := findCompanyContact(txApp, tenant.Company.Id, sourcePublicID, true)
	if err != nil {
		return ContactMergeResult{}, err
	}
	target, err := findCompanyContact(txApp, tenant.Company.Id, targetPublicID, true)
	if err != nil {
		return ContactMergeResult{}, err
	}
	if source == nil || target == nil {
		return ContactMergeResult{}, fmt.Errorf("%w: contact", ErrContactNotFound)
	}
	// Laravel MergeContacts refuses contacts that transact in different
	// currencies: moving both sets of references onto one contact would mix
	// currencies under a single vendor/customer default.
	if normalizedContactCurrency(tenant.Company, source) != normalizedContactCurrency(tenant.Company, target) {
		return ContactMergeResult{}, fmt.Errorf("%w: contacts must have the same currency to be merged", ErrContactCurrencyMismatch)
	}
	if err := authorizeContactRoles(
		s.authorizer, txApp, actor, companyID,
		source.GetBool("is_customer") || target.GetBool("is_customer"),
		source.GetBool("is_vendor") || target.GetBool("is_vendor"),
		source.GetBool("is_employee") || target.GetBool("is_employee"),
	); err != nil {
		return ContactMergeResult{}, err
	}

	if err := refuseContactMergeCollisions(txApp, tenant.Company.Id, source.Id, target.Id); err != nil {
		return ContactMergeResult{}, err
	}

	nowUTC := time.Now().UTC()
	moved := make(map[string]int64)
	for _, ref := range contactReferenceColumns() {
		n, err := repointContactColumn(txApp, ref, tenant.Company.Id, source.Id, target.Id)
		if err != nil {
			return ContactMergeResult{}, err
		}
		if n > 0 {
			moved[ref.table] += n
		}
	}

	if err := repointContactDocuments(txApp, tenant.Company.Id, sourcePublicID, targetPublicID, moved); err != nil {
		return ContactMergeResult{}, err
	}

	before := snapshotContact(target)
	if absorbContact(target, source) {
		advanceAccountUpdated(target)
		if err := txApp.Save(target); err != nil {
			return ContactMergeResult{}, fmt.Errorf("update merged contact: %w", err)
		}
	}
	source.Set("is_active", false)
	source.Set("deleted_at", nowUTC)
	advanceAccountUpdated(source)
	if err := txApp.Save(source); err != nil {
		return ContactMergeResult{}, fmt.Errorf("soft-delete merged contact: %w", err)
	}

	for _, ref := range contactReferenceColumns() {
		left, err := countContactColumn(txApp, ref, tenant.Company.Id, source.Id)
		if err != nil {
			return ContactMergeResult{}, err
		}
		if left > 0 {
			return ContactMergeResult{}, fmt.Errorf("contact merge left %d %s.%s references", left, ref.table, ref.column)
		}
	}

	result, err := contactResult(txApp, target)
	if err != nil {
		return ContactMergeResult{}, err
	}
	if err := writeContactAuditRow(txApp, tenant.Company.Id, actor, nowUTC, auditActionContactMerged, target.Id, map[string]any{
		"source_id": sourcePublicID,
		"target_id": targetPublicID,
		"before":    before,
		"after":     snapshotContact(target),
		"moved":     moved,
	}); err != nil {
		return ContactMergeResult{}, err
	}
	return ContactMergeResult{
		SourceID:        sourcePublicID,
		Target:          result,
		MovedReferences: moved,
	}, nil
}

func authorizeContactRoles(authorizer *access.Access, txApp core.App, actor *access.Principal, companyID string, customer, vendor, employee bool) error {
	sections := contactRoleSections(customer, vendor, employee)
	if len(sections) == 0 {
		return fmt.Errorf("%w: at least one contact role is required", ErrInvalidContact)
	}
	opts := contactDirectoryAuthOptions
	opts.AllSections = sections
	_, err := authorizer.AuthorizeInTx(txApp, actor, companyID, opts)
	return err
}

func contactRoleSections(customer, vendor, employee bool) []auth.Section {
	sections := make([]auth.Section, 0, 3)
	if customer {
		sections = append(sections, auth.SectionCustomers)
	}
	if vendor {
		sections = append(sections, auth.SectionVendors)
	}
	if employee {
		sections = append(sections, auth.SectionEmployees)
	}
	return sections
}

// validateContactCurrencyInTx mirrors the contact form's currency picker and
// the account request's enabled-currency rule, evaluated inside the live
// tenant transaction: the code must be a supported two-decimal ISO 4217
// currency and an exact, active, non-home company_currencies row must exist
// for this tenant. Empty (home) is always allowed.
func validateContactCurrencyInTx(txApp core.App, company *core.Record, code string) error {
	if code == "" {
		return nil
	}
	if company == nil {
		return fmt.Errorf("%w: currency %q cannot be resolved without a company", ErrInvalidContact, code)
	}
	if isCompanyHomeCurrency(company, code) {
		return nil
	}
	if !IsSelectableCurrency(code) {
		return fmt.Errorf("%w: currency %q is not supported", ErrInvalidContact, code)
	}
	rec, err := txApp.FindFirstRecordByFilter(
		CollectionCompanyCurrencies,
		"company = {:company} && currency_code = {:code} && is_active = true",
		dbx.Params{"company": company.Id, "code": code},
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("%w: currency %q is not enabled for this company", ErrInvalidContact, code)
		}
		return fmt.Errorf("lookup enabled currency %s: %w", code, err)
	}
	if rec.GetString("company") != company.Id || rec.GetBool("is_home") {
		return fmt.Errorf("%w: currency %q is not enabled for this company", ErrInvalidContact, code)
	}
	return nil
}

// normalizedContactCurrency returns the stored transacting currency, treating
// the company's home code as the empty home representation.
func normalizedContactCurrency(company *core.Record, rec *core.Record) string {
	if rec == nil {
		return ""
	}
	code := strings.ToUpper(strings.TrimSpace(rec.GetString("currency_code")))
	if code == "" || (company != nil && code == normalizedCompanyHomeCurrency(company)) {
		return ""
	}
	return code
}

// contactCurrencyLocked mirrors Laravel Contact::canChangeCurrency(): the
// currency is fixed once any invoice, bill, customer receipt, or bill payment
// references the contact. Soft-deleted rows do not count, matching Eloquent's
// SoftDeletes global scope.
func contactCurrencyLocked(txApp core.App, companyID, contactID string) (bool, error) {
	for _, table := range []string{
		CollectionInvoices,
		CollectionBills,
		CollectionCustomerReceipts,
		CollectionBillPayments,
	} {
		var count int64
		err := txApp.DB().NewQuery(fmt.Sprintf(
			"SELECT COUNT(*) FROM `%s` WHERE company = {:company} AND contact = {:contact} AND (deleted_at = '' OR deleted_at IS NULL)",
			table,
		)).Bind(dbx.Params{"company": companyID, "contact": contactID}).Row(&count)
		if err != nil {
			return false, fmt.Errorf("count %s contact references: %w", table, err)
		}
		if count > 0 {
			return true, nil
		}
	}
	return false, nil
}

func normalizeContactInput(input ContactInput) (normalizedContact, error) {
	if input.ID < 0 || input.ID > MaxSafeCents {
		return normalizedContact{}, fmt.Errorf("%w: contact id is out of range", ErrInvalidContact)
	}
	if input.ID == 0 && strings.TrimSpace(input.ExpectedUpdated) != "" {
		return normalizedContact{}, fmt.Errorf("%w: expected_updated must be empty when creating a contact", ErrInvalidContact)
	}

	norm := normalizedContact{
		id:                    input.ID,
		expectedUpdated:       strings.TrimSpace(input.ExpectedUpdated),
		displayName:           strings.TrimSpace(input.DisplayName),
		companyName:           strings.TrimSpace(input.CompanyName),
		firstName:             strings.TrimSpace(input.FirstName),
		lastName:              strings.TrimSpace(input.LastName),
		jobTitle:              trimmed(input.JobTitle),
		email:                 strings.TrimSpace(input.Email),
		phone:                 strings.TrimSpace(input.Phone),
		mobile:                trimmed(input.Mobile),
		accountNo:             trimmed(input.AccountNo),
		creditLimitCents:      input.CreditLimitCents,
		locale:                trimmed(input.Locale),
		parentID:              derefID(input.ParentID),
		invoiceEmailsEnabled:  input.InvoiceEmailsEnabled,
		reminderEmailsEnabled: input.ReminderEmailsEnabled,
		taxNumber:             strings.TrimSpace(input.TaxNumber),
		isCustomer:            input.IsCustomer,
		isVendor:              input.IsVendor,
		track1099:             input.Track1099,
		isEmployee:            input.IsEmployee,
		billingLine1:          strings.TrimSpace(input.BillingLine1),
		billingLine2:          strings.TrimSpace(input.BillingLine2),
		billingCity:           strings.TrimSpace(input.BillingCity),
		billingRegion:         strings.TrimSpace(input.BillingRegion),
		billingPostalCode:     strings.TrimSpace(input.BillingPostalCode),
		billingCountry:        strings.TrimSpace(input.BillingCountry),
		shippingLine1:         strings.TrimSpace(input.ShippingLine1),
		shippingLine2:         strings.TrimSpace(input.ShippingLine2),
		shippingCity:          strings.TrimSpace(input.ShippingCity),
		shippingRegion:        strings.TrimSpace(input.ShippingRegion),
		shippingPostalCode:    strings.TrimSpace(input.ShippingPostalCode),
		shippingCountry:       strings.TrimSpace(input.ShippingCountry),
		notes:                 strings.TrimSpace(input.Notes),
		active:                input.Active,
	}
	if input.CurrencyCode != nil {
		norm.currencySet = true
		norm.currencyCode = strings.ToUpper(strings.TrimSpace(*input.CurrencyCode))
		if norm.currencyCode != "" && !isoCurrencyCodePattern.MatchString(norm.currencyCode) {
			return normalizedContact{}, fmt.Errorf("%w: currency_code must be a three-letter currency code", ErrInvalidContact)
		}
	}
	if norm.displayName == "" {
		return normalizedContact{}, fmt.Errorf("%w: display name is required", ErrInvalidContact)
	}
	if !norm.isCustomer && !norm.isVendor && !norm.isEmployee {
		return normalizedContact{}, fmt.Errorf("%w: at least one contact role is required", ErrInvalidContact)
	}
	checks := []struct {
		value    string
		max      int
		label    string
		newlines bool
	}{
		{norm.displayName, maxContactNameRunes, "display name", false},
		{norm.companyName, maxContactNameRunes, "company name", false},
		{norm.firstName, maxContactPersonRunes, "first name", false},
		{norm.lastName, maxContactPersonRunes, "last name", false},
		{deref(norm.jobTitle), maxContactNameRunes, "job title", false},
		{norm.email, maxContactEmailRunes, "email", false},
		{norm.phone, maxContactPhoneRunes, "phone", false},
		{deref(norm.mobile), maxContactPhoneRunes, "mobile", false},
		{deref(norm.accountNo), 100, "account number", false},
		{deref(norm.locale), 8, "locale", false},
		{norm.taxNumber, maxContactTaxRunes, "tax number", false},
		{norm.billingLine1, maxContactLineRunes, "billing line 1", false},
		{norm.billingLine2, maxContactLineRunes, "billing line 2", false},
		{norm.billingCity, maxContactCityRunes, "billing city", false},
		{norm.billingRegion, maxContactCityRunes, "billing region", false},
		{norm.billingPostalCode, maxContactPostalRunes, "billing postal code", false},
		{norm.billingCountry, maxContactCountryRunes, "billing country", false},
		{norm.shippingLine1, maxContactLineRunes, "shipping line 1", false},
		{norm.shippingLine2, maxContactLineRunes, "shipping line 2", false},
		{norm.shippingCity, maxContactCityRunes, "shipping city", false},
		{norm.shippingRegion, maxContactCityRunes, "shipping region", false},
		{norm.shippingPostalCode, maxContactPostalRunes, "shipping postal code", false},
		{norm.shippingCountry, maxContactCountryRunes, "shipping country", false},
		{norm.notes, maxLongTextBytes, "notes", true},
		{norm.expectedUpdated, 64, "expected_updated", false},
	}
	for _, check := range checks {
		if err := validateContactText(check.value, check.max, check.label, check.newlines); err != nil {
			return normalizedContact{}, err
		}
	}
	if locale := deref(norm.locale); locale != "" && locale != "en" {
		return normalizedContact{}, fmt.Errorf("%w: locale must be en", ErrInvalidContact)
	}
	if norm.creditLimitCents != nil && (*norm.creditLimitCents < 0 || int64(*norm.creditLimitCents) > MaxSafeCents) {
		return normalizedContact{}, fmt.Errorf("%w: credit limit is out of range", ErrInvalidContact)
	}
	if norm.parentID < 0 || norm.parentID > MaxSafeCents {
		return normalizedContact{}, fmt.Errorf("%w: parent id is out of range", ErrInvalidContact)
	}
	if norm.id != 0 && norm.parentID == norm.id {
		return normalizedContact{}, fmt.Errorf("%w: a customer cannot be its own parent", ErrInvalidContact)
	}
	return norm, nil
}

func validateContactText(value string, max int, label string, allowNewlines bool) error {
	if value == "" {
		return nil
	}
	if utf8.RuneCountInString(value) > max || len(value) > max {
		return fmt.Errorf("%w: %s exceeds %d characters", ErrInvalidContact, label, max)
	}
	if strings.ContainsRune(value, '\x00') || (!allowNewlines && strings.ContainsAny(value, "\r\n")) {
		return fmt.Errorf("%w: %s contains control characters", ErrInvalidContact, label)
	}
	return nil
}

func findCompanyContact(txApp core.App, companyID string, publicID int64, activeOnly bool) (*core.Record, error) {
	rec, err := txApp.FindFirstRecordByFilter(
		CollectionContacts,
		"company = {:company} && public_id = {:public_id}",
		dbx.Params{"company": companyID, "public_id": publicID},
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("lookup contact %d: %w", publicID, err)
	}
	if rec == nil || rec.GetString("company") != companyID || contactDeleted(rec) {
		return nil, nil
	}
	if activeOnly && !rec.GetBool("is_active") {
		return nil, nil
	}
	return rec, nil
}

func contactDeleted(rec *core.Record) bool {
	if rec == nil {
		return true
	}
	return !rec.GetDateTime("deleted_at").IsZero()
}

// contactInputMatches reports whether saving would change nothing. It applies
// the save to a copy and compares every field, so a field added later cannot be
// forgotten here.
func contactInputMatches(rec *core.Record, norm normalizedContact) bool {
	after := rec.Clone()
	applyContactMutation(after, norm)
	for _, field := range rec.Collection().Fields {
		if fmt.Sprint(rec.Get(field.GetName())) != fmt.Sprint(after.Get(field.GetName())) {
			return false
		}
	}
	return true
}

// resolveContactProfileRelations validates every optional relation against the
// same company and stores the native record ids used by applyContactMutation.
// A soft-deleted or foreign row is invalid, never silently cleared.
func resolveContactProfileRelations(txApp core.App, companyID string, input ContactInput, norm *normalizedContact) error {
	resolve := func(collection string, id *int64, label string) (*string, error) {
		empty := ""
		if id == nil {
			return nil, nil
		}
		if *id == 0 {
			return &empty, nil
		}
		rec, err := txApp.FindFirstRecordByFilter(collection,
			"company = {:company} && public_id = {:id}",
			dbx.Params{"company": companyID, "id": *id})
		if err != nil || rec == nil || rec.Collection().Fields.GetByName("deleted_at") != nil && rec.GetString("deleted_at") != "" {
			return nil, fmt.Errorf("%w: %s was not found", ErrInvalidContact, label)
		}
		return &rec.Id, nil
	}
	var err error
	if norm.defaultTermsRecordID, err = resolve("payment_terms", input.DefaultTermsID, "default terms"); err != nil {
		return err
	}
	if norm.defaultTaxRecordID, err = resolve(CollectionTaxCodes, input.DefaultTaxCodeID, "default tax code"); err != nil {
		return err
	}
	if norm.preferredPaymentRecordID, err = resolve("payment_methods", input.PreferredPaymentMethodID, "preferred payment method"); err != nil {
		return err
	}
	if norm.defaultExpenseRecordID, err = resolve(CollectionAccounts, input.DefaultExpenseAccountID, "default expense account"); err != nil {
		return err
	}
	if input.ParentID != nil && *input.ParentID == 0 {
		none := ""
		norm.parentRecordID = &none
	}
	if input.ParentID != nil && *input.ParentID != 0 {
		parent, err := findCompanyContact(txApp, companyID, *input.ParentID, false)
		if err != nil {
			return err
		}
		if parent == nil || !parent.GetBool("is_customer") {
			return fmt.Errorf("%w: parent customer was not found", ErrInvalidContact)
		}
		// A customer cannot end up above itself.
		for up, steps := parent, 0; up != nil && input.ID != 0; steps++ {
			if up.GetInt64("public_id") == input.ID || steps > 100 {
				return fmt.Errorf("%w: a customer cannot be its own parent", ErrInvalidContact)
			}
			next := up.GetString("parent")
			if next == "" {
				break
			}
			if up, err = txApp.FindRecordById(CollectionContacts, next); err != nil {
				break
			}
		}
		norm.parentRecordID = &parent.Id
	}
	return nil
}

func applyContactMutation(rec *core.Record, norm normalizedContact) {
	rec.Set("display_name", norm.displayName)
	rec.Set("company_name", norm.companyName)
	rec.Set("first_name", norm.firstName)
	rec.Set("last_name", norm.lastName)
	if norm.jobTitle != nil {
		rec.Set("job_title", *norm.jobTitle)
	}
	rec.Set("email", norm.email)
	rec.Set("phone", norm.phone)
	if norm.mobile != nil {
		rec.Set("mobile", *norm.mobile)
	}
	if norm.accountNo != nil {
		rec.Set("account_no", *norm.accountNo)
	}
	if norm.locale != nil {
		rec.Set("locale", *norm.locale)
	}
	if norm.parentRecordID != nil {
		rec.Set("parent", *norm.parentRecordID)
	}
	if norm.defaultTermsRecordID != nil {
		rec.Set("default_terms", *norm.defaultTermsRecordID)
	}
	if norm.defaultTaxRecordID != nil {
		rec.Set("default_tax_code", *norm.defaultTaxRecordID)
	}
	if norm.preferredPaymentRecordID != nil {
		rec.Set("preferred_payment_method", *norm.preferredPaymentRecordID)
	}
	if norm.defaultExpenseRecordID != nil {
		rec.Set("default_expense_account", *norm.defaultExpenseRecordID)
	}
	if norm.creditLimitCents != nil {
		rec.Set("credit_limit_cents", int64(*norm.creditLimitCents))
	}
	if norm.invoiceEmailsEnabled != nil {
		rec.Set("invoice_emails_enabled", *norm.invoiceEmailsEnabled)
	}
	if norm.reminderEmailsEnabled != nil {
		rec.Set("reminder_emails_enabled", *norm.reminderEmailsEnabled)
	}
	rec.Set("tax_number", norm.taxNumber)
	rec.Set("is_customer", norm.isCustomer)
	rec.Set("is_vendor", norm.isVendor)
	if norm.track1099 != nil {
		rec.Set("track_1099", *norm.track1099)
	}
	rec.Set("is_employee", norm.isEmployee)
	rec.Set("billing_line1", norm.billingLine1)
	rec.Set("billing_line2", norm.billingLine2)
	rec.Set("billing_city", norm.billingCity)
	rec.Set("billing_region", norm.billingRegion)
	rec.Set("billing_postal_code", norm.billingPostalCode)
	rec.Set("billing_country", norm.billingCountry)
	rec.Set("shipping_line1", norm.shippingLine1)
	rec.Set("shipping_line2", norm.shippingLine2)
	rec.Set("shipping_city", norm.shippingCity)
	rec.Set("shipping_region", norm.shippingRegion)
	rec.Set("shipping_postal_code", norm.shippingPostalCode)
	rec.Set("shipping_country", norm.shippingCountry)
	rec.Set("notes", norm.notes)
	rec.Set("is_active", norm.active)
	if norm.currencySet {
		rec.Set("currency_code", norm.currencyCode)
	}
}

// absorbContact unions role flags onto target and copies email, phone,
// tax_number, and company_name only where the target is blank.
func absorbContact(target, source *core.Record) bool {
	changed := false
	for _, field := range []string{"email", "phone", "tax_number", "company_name"} {
		if strings.TrimSpace(target.GetString(field)) != "" {
			continue
		}
		value := strings.TrimSpace(source.GetString(field))
		if value == "" {
			continue
		}
		target.Set(field, value)
		changed = true
	}
	for _, field := range []string{"is_customer", "is_vendor", "is_employee", "is_donor", "is_member", "track_1099"} {
		if source.GetBool(field) && !target.GetBool(field) {
			target.Set(field, true)
			changed = true
		}
	}
	return changed
}

// refuseContactMergeCollisions mirrors MergeContacts: records that allow one
// row per contact cannot collapse onto the survivor.
func refuseContactMergeCollisions(txApp core.App, companyID, sourceID, targetID string) error {
	params := dbx.Params{"company": companyID, "source": sourceID, "target": targetID}
	for _, check := range []struct{ sql, message string }{
		{"SELECT COUNT(*) FROM pay_run_items a JOIN pay_run_items b ON b.pay_run = a.pay_run AND b.company = a.company WHERE a.company = {:company} AND a.contact = {:source} AND b.contact = {:target}",
			"these contacts both appear in the same pay run and cannot be merged"},
		{"SELECT COUNT(*) FROM employee_payroll_profiles a JOIN employee_payroll_profiles b ON b.company = a.company WHERE a.company = {:company} AND a.contact = {:source} AND b.contact = {:target}",
			"both contacts have employee payroll profiles and cannot be merged"},
		{"SELECT COUNT(*) FROM members a JOIN members b ON b.company = a.company WHERE a.company = {:company} AND a.contact = {:source} AND b.contact = {:target}",
			"both contacts have membership records and cannot be merged"},
	} {
		var n int
		if err := txApp.DB().NewQuery(check.sql).Bind(params).Row(&n); err != nil {
			return err
		}
		if n > 0 {
			return fmt.Errorf("%w: %s", ErrInvalidContact, check.message)
		}
	}
	return nil
}

// repointContactDocuments moves the contacts that recurring templates store by
// public id.
func repointContactDocuments(txApp core.App, companyID string, source, target int64, moved map[string]int64) error {
	for _, table := range []string{"recurring_documents", "recurring_journal_entries"} {
		schedules, err := txApp.FindRecordsByFilter(table, "company = {:company}", "", 0, 0, dbx.Params{"company": companyID})
		if err != nil {
			return err
		}
		for _, schedule := range schedules {
			decoder := json.NewDecoder(strings.NewReader(schedule.GetString("template")))
			decoder.UseNumber()
			var template map[string]any
			if err := decoder.Decode(&template); err != nil {
				return fmt.Errorf("read %s template: %w", table, err)
			}
			if !repointTemplateContact(template, strconv.FormatInt(source, 10), strconv.FormatInt(target, 10)) {
				continue
			}
			schedule.Set("template", template)
			if err := txApp.Save(schedule); err != nil {
				return fmt.Errorf("repoint %s template: %w", table, err)
			}
			moved[table]++
		}
	}
	return nil
}

func repointTemplateContact(node any, source, target string) bool {
	changed := false
	switch node := node.(type) {
	case map[string]any:
		for key, value := range node {
			if id, ok := value.(json.Number); ok && key == "contact_id" && id.String() == source {
				node[key] = json.Number(target)
				changed = true
			} else if repointTemplateContact(value, source, target) {
				changed = true
			}
		}
	case []any:
		for _, value := range node {
			if repointTemplateContact(value, source, target) {
				changed = true
			}
		}
	}
	return changed
}

func repointContactColumn(txApp core.App, ref contactReferenceColumn, companyID, sourceID, targetID string) (int64, error) {
	res, err := txApp.DB().NewQuery(fmt.Sprintf(
		"UPDATE `%s` SET `%s` = {:target} WHERE company = {:company} AND `%s` = {:source}",
		ref.table, ref.column, ref.column,
	)).Bind(dbx.Params{
		"target":  targetID,
		"company": companyID,
		"source":  sourceID,
	}).Execute()
	if err != nil {
		return 0, fmt.Errorf("repoint %s.%s: %w", ref.table, ref.column, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("count repointed %s.%s: %w", ref.table, ref.column, err)
	}
	return n, nil
}

func countContactColumn(txApp core.App, ref contactReferenceColumn, companyID, contactID string) (int64, error) {
	var n int64
	err := txApp.DB().NewQuery(fmt.Sprintf(
		"SELECT COUNT(*) FROM `%s` WHERE company = {:company} AND `%s` = {:contact}",
		ref.table, ref.column,
	)).Bind(dbx.Params{
		"company": companyID,
		"contact": contactID,
	}).Row(&n)
	if err != nil {
		return 0, fmt.Errorf("count %s.%s references: %w", ref.table, ref.column, err)
	}
	return n, nil
}

func trimmed(value *string) *string {
	if value == nil {
		return nil
	}
	text := strings.TrimSpace(*value)
	return &text
}

func deref(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

func derefID(value *int64) int64 {
	if value == nil {
		return 0
	}
	return *value
}

func contactCreditLimit(rec *core.Record) *Cents {
	if rec == nil || rec.Collection() == nil || rec.Collection().Fields.GetByName("credit_limit_cents") == nil {
		return nil
	}
	value := Cents(rec.GetInt64("credit_limit_cents"))
	return &value
}

func contactResult(txApp core.App, rec *core.Record) (ContactResult, error) {
	publicID, err := int64FromRecord(rec, "public_id")
	if err != nil {
		return ContactResult{}, fmt.Errorf("read contact public id: %w", err)
	}
	return ContactResult{
		ID:                       publicID,
		DisplayName:              rec.GetString("display_name"),
		CompanyName:              rec.GetString("company_name"),
		FirstName:                rec.GetString("first_name"),
		LastName:                 rec.GetString("last_name"),
		JobTitle:                 rec.GetString("job_title"),
		Email:                    rec.GetString("email"),
		Phone:                    rec.GetString("phone"),
		Mobile:                   rec.GetString("mobile"),
		AccountNo:                rec.GetString("account_no"),
		TaxNumber:                rec.GetString("tax_number"),
		DefaultTermsID:           lookupRecordPublicID(txApp, "payment_terms", rec.GetString("default_terms")),
		DefaultTaxCodeID:         lookupRecordPublicID(txApp, CollectionTaxCodes, rec.GetString("default_tax_code")),
		PreferredPaymentMethodID: lookupRecordPublicID(txApp, "payment_methods", rec.GetString("preferred_payment_method")),
		DefaultExpenseAccountID:  lookupRecordPublicID(txApp, CollectionAccounts, rec.GetString("default_expense_account")),
		CreditLimitCents:         contactCreditLimit(rec),
		Locale:                   rec.GetString("locale"),
		ParentID:                 lookupRecordPublicID(txApp, CollectionContacts, rec.GetString("parent")),
		InvoiceEmailsEnabled:     rec.GetBool("invoice_emails_enabled"),
		ReminderEmailsEnabled:    rec.GetBool("reminder_emails_enabled"),
		IsCustomer:               rec.GetBool("is_customer"),
		IsVendor:                 rec.GetBool("is_vendor"),
		Track1099:                rec.GetBool("track_1099"),
		IsEmployee:               rec.GetBool("is_employee"),
		BillingLine1:             rec.GetString("billing_line1"),
		BillingLine2:             rec.GetString("billing_line2"),
		BillingCity:              rec.GetString("billing_city"),
		BillingRegion:            rec.GetString("billing_region"),
		BillingPostalCode:        rec.GetString("billing_postal_code"),
		BillingCountry:           rec.GetString("billing_country"),
		ShippingLine1:            rec.GetString("shipping_line1"),
		ShippingLine2:            rec.GetString("shipping_line2"),
		ShippingCity:             rec.GetString("shipping_city"),
		ShippingRegion:           rec.GetString("shipping_region"),
		ShippingPostalCode:       rec.GetString("shipping_postal_code"),
		ShippingCountry:          rec.GetString("shipping_country"),
		Notes:                    rec.GetString("notes"),
		Active:                   rec.GetBool("is_active"),
		CurrencyCode:             strings.ToUpper(strings.TrimSpace(rec.GetString("currency_code"))),
		Updated:                  rec.GetDateTime("updated").String(),
		Created:                  rec.GetDateTime("created").String(),
	}, nil
}

func snapshotContact(rec *core.Record) map[string]any {
	publicID, _ := int64FromRecord(rec, "public_id")
	return map[string]any{
		"id":            publicID,
		"record_id":     rec.Id,
		"display_name":  rec.GetString("display_name"),
		"company_name":  rec.GetString("company_name"),
		"email":         rec.GetString("email"),
		"phone":         rec.GetString("phone"),
		"tax_number":    rec.GetString("tax_number"),
		"is_customer":   rec.GetBool("is_customer"),
		"is_vendor":     rec.GetBool("is_vendor"),
		"track_1099":    rec.GetBool("track_1099"),
		"is_employee":   rec.GetBool("is_employee"),
		"active":        rec.GetBool("is_active"),
		"currency_code": strings.ToUpper(strings.TrimSpace(rec.GetString("currency_code"))),
		"deleted":       contactDeleted(rec),
	}
}

func writeContactAuditRow(
	txApp core.App,
	companyID string,
	actor *access.Principal,
	nowUTC time.Time,
	action, resourceID string,
	payload map[string]any,
) error {
	if strings.TrimSpace(companyID) == "" || actor == nil {
		return fmt.Errorf("write contact audit row: missing tenant")
	}
	actorCollection := strings.TrimSpace(actor.Collection)
	if actorCollection == "" {
		actorCollection = string(actor.Kind)
	}
	if payload == nil {
		payload = map[string]any{}
	}
	if err := audit.Append(txApp, audit.Event{
		RequestDetails:  actor.AuditRequest,
		CompanyID:       companyID,
		ActorCollection: actorCollection,
		ActorID:         actor.ActorID,
		Action:          action,
		ResourceType:    auditResourceContact,
		ResourceID:      resourceID,
		OccurredAt:      nowUTC,
		Payload:         boundAuditPayload(payload),
	}); err != nil {
		return fmt.Errorf("save audit row %q: %w", action, err)
	}
	return nil
}
