package ledger

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"

	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/audit"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/editlock"
)

// ErrEmployeeInfoStale refuses a portal address save when staff opened or
// changed the contact after the employee loaded the page.
var ErrEmployeeInfoStale = errors.New("the contact changed since the page was loaded")

// EmployeePortalAuthOptions authorizes an employee self-service request. The
// employee account is a separate auth collection (never a staff user), the
// company must be active, and Payroll must be enabled platform-wide. The
// contact and payroll-profile checks that bind the session to one employee of
// one company live in employeePortalIdentity.
var EmployeePortalAuthOptions = access.CompanyAuthOptions{
	AllowedAudiences: []access.ActorKind{access.ActorEmployee},
	AllSections:      []auth.Section{auth.SectionPayroll},
}

// employeePortalIdentity reloads the live contact and payroll profile behind an
// authorized employee session. Every portal request runs this inside its
// transaction, so a deactivated, soft-deleted, merged or re-emailed contact
// stops immediately even while its PocketBase token is still valid.
func (s *Service) employeePortalIdentity(txApp core.App, tenant *access.AuthorizedTenant) (*core.Record, *core.Record, error) {
	if tenant == nil || tenant.Company == nil || tenant.PortalLink == nil || tenant.Principal == nil {
		return nil, nil, access.ErrAccessDenied
	}
	ref := strings.TrimSpace(tenant.PortalLink.GetString("contact_ref"))
	if ref == "" {
		ref = strings.TrimSpace(tenant.PortalLink.GetString("contact_record_id"))
	}
	if ref == "" {
		if id := int64(tenant.PortalLink.GetFloat("contact_id")); id > 0 {
			ref = strconv.FormatInt(id, 10)
		}
	}
	if ref == "" {
		return nil, nil, access.ErrAccessDenied
	}

	var contact *core.Record
	if rec, err := txApp.FindRecordById(access.CollectionContacts, ref); err == nil && rec != nil {
		contact = rec
	} else {
		publicID, parseErr := strconv.ParseInt(ref, 10, 64)
		if parseErr != nil || publicID < 1 {
			return nil, nil, access.ErrAccessDenied
		}
		rec, findErr := txApp.FindFirstRecordByFilter(
			access.CollectionContacts,
			"company = {:company} && public_id = {:id} && deleted_at = ''",
			dbx.Params{"company": tenant.Company.Id, "id": publicID},
		)
		if findErr != nil {
			if errors.Is(findErr, sql.ErrNoRows) {
				return nil, nil, access.ErrAccessDenied
			}
			return nil, nil, findErr
		}
		contact = rec
	}
	if contact == nil || contact.GetString("company") != tenant.Company.Id || !contact.GetDateTime("deleted_at").IsZero() {
		return nil, nil, access.ErrAccessDenied
	}
	if !contact.GetBool("is_employee") || !contact.GetBool("is_active") {
		return nil, nil, access.ErrAccessDenied
	}

	// The portal account's mailbox must still be the contact's mailbox. A
	// contact whose email changed loses the old mailbox's access until staff
	// enroll the new address; this is stricter than Laravel, which leaves an
	// already-signed-in session alive.
	account, err := txApp.FindRecordById(auth.CollectionEmployeePortal, tenant.Principal.ActorID)
	if err != nil || account == nil {
		return nil, nil, access.ErrAccessDenied
	}
	contactEmail := auth.NormalizeEmail(contact.GetString("email"))
	if contactEmail == "" || contactEmail != auth.NormalizeEmail(account.Email()) {
		return nil, nil, access.ErrAccessDenied
	}

	profile, err := txApp.FindFirstRecordByFilter(
		access.CollectionEmployeePayrollProfiles,
		"company = {:company} && contact = {:contact}",
		dbx.Params{"company": tenant.Company.Id, "contact": contact.Id},
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil, access.ErrAccessDenied
		}
		return nil, nil, err
	}
	if profile == nil || !profile.GetBool("is_active") {
		return nil, nil, access.ErrAccessDenied
	}
	return contact, profile, nil
}

// authorizeEmployeePortal is the shared transactional entry point. It
// re-authorizes the PocketBase account and then rechecks the contact, profile
// and mailbox binding.
func (s *Service) authorizeEmployeePortal(txApp core.App, principal *access.Principal, companyID string) (*access.AuthorizedTenant, *core.Record, *core.Record, error) {
	tenant, err := s.authorizer.AuthorizeInTx(txApp, principal, companyID, EmployeePortalAuthOptions)
	if err != nil {
		return nil, nil, nil, err
	}
	contact, profile, err := s.employeePortalIdentity(txApp, tenant)
	if err != nil {
		return nil, nil, nil, err
	}
	return tenant, contact, profile, nil
}

// EmployeeInfoResult is the employee's own editable profile. It never carries
// the encrypted tax identifier, a bank account or a payroll amount.
type EmployeeInfoResult struct {
	Name           string `json:"name"`
	Email          string `json:"email"`
	EmployeeNo     string `json:"employee_no"`
	JobTitle       string `json:"job_title"`
	BillingLine1   string `json:"billing_line1"`
	BillingLine2   string `json:"billing_line2"`
	BillingCity    string `json:"billing_city"`
	BillingRegion  string `json:"billing_region"`
	BillingPostal  string `json:"billing_postal_code"`
	BillingCountry string `json:"billing_country"`
	// HasPassword reports whether this company enrollment has a portal password.
	// The hash itself is never serialized.
	HasPassword bool `json:"has_password"`
	// Version is the contact's edit version when this was read. A save sends it
	// back, so a staff edit made in between is not overwritten.
	Version string `json:"version"`
}

// EmployeeInfoInput is the exact whitelist Laravel's UpdateOwnEmployeeInfo
// accepts on the Contact. Pay, tax, role, approver and status are absent by
// construction; the strict JSON decoder refuses any other key.
type EmployeeInfoInput struct {
	BillingLine1   *string `json:"billing_line1"`
	BillingLine2   *string `json:"billing_line2"`
	BillingCity    *string `json:"billing_city"`
	BillingRegion  *string `json:"billing_region"`
	BillingPostal  *string `json:"billing_postal_code"`
	BillingCountry *string `json:"billing_country"`
	Version        string  `json:"version"`
}

func employeeInfoResult(contact, profile, link *core.Record) EmployeeInfoResult {
	return EmployeeInfoResult{
		Name:           contact.GetString("display_name"),
		Email:          contact.GetString("email"),
		EmployeeNo:     profile.GetString("employee_id"),
		JobTitle:       profile.GetString("job_title"),
		BillingLine1:   contact.GetString("billing_line1"),
		BillingLine2:   contact.GetString("billing_line2"),
		BillingCity:    contact.GetString("billing_city"),
		BillingRegion:  contact.GetString("billing_region"),
		BillingPostal:  contact.GetString("billing_postal_code"),
		BillingCountry: contact.GetString("billing_country"),
		HasPassword:    auth.PortalPasswordHashSet(link),
	}
}

// EmployeeInfo returns the signed-in employee's own contact and non-secret
// payroll-profile projection.
func (s *Service) EmployeeInfo(ctx context.Context, actor *access.Principal, companyID string) (EmployeeInfoResult, error) {
	var out EmployeeInfoResult
	err := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, contact, profile, err := s.authorizeEmployeePortal(txApp, actor, companyID)
		if err != nil {
			return err
		}
		out = employeeInfoResult(contact, profile, tenant.PortalLink)
		out.Version, err = editlock.New(nil, nil).CurrentVersion(txApp, tenant.Company.Id, editlock.ResourceContacts, contact.Id)
		return err
	})
	return out, err
}

// UpdateOwnEmployeeInfo applies only the Contact address fields Laravel's
// portal action allows. The accounting row contains the changes and the
// security event carries only the changed field names.
func (s *Service) UpdateOwnEmployeeInfo(ctx context.Context, actor *access.Principal, companyID string, input EmployeeInfoInput, ip, userAgent string) (EmployeeInfoResult, error) {
	var out EmployeeInfoResult
	txErr := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, contact, profile, err := s.authorizeEmployeePortal(txApp, actor, companyID)
		if err != nil {
			return err
		}
		locks := editlock.New(nil, nil)
		version, err := locks.CurrentVersion(txApp, tenant.Company.Id, editlock.ResourceContacts, contact.Id)
		if err != nil {
			return err
		}
		if version != input.Version {
			return ErrEmployeeInfoStale
		}
		fields := []struct {
			name  string
			value *string
			max   int
		}{
			{"billing_line1", input.BillingLine1, 255},
			{"billing_line2", input.BillingLine2, 255},
			{"billing_city", input.BillingCity, 120},
			{"billing_region", input.BillingRegion, 120},
			{"billing_postal_code", input.BillingPostal, 20},
			{"billing_country", input.BillingCountry, 2},
		}
		changed := make([]string, 0, len(fields))
		for _, field := range fields {
			if field.value == nil {
				continue
			}
			value := strings.TrimSpace(*field.value)
			if utf8.RuneCountInString(value) > field.max {
				return fmt.Errorf("%w: %s is too long", ErrInvalidDocument, field.name)
			}
			if contact.GetString(field.name) != value {
				contact.Set(field.name, value)
				changed = append(changed, field.name)
			}
		}
		if len(changed) == 0 {
			out = employeeInfoResult(contact, profile, tenant.PortalLink)
			out.Version = version
			return nil
		}
		// A staff member editing this contact holds the lease, which refuses the save.
		if err := locks.GuardMachineWrite(txApp, tenant.Company.Id, editlock.ResourceContacts, contact.Id, func() error {
			return saveObservedDraft(txApp, tenant, contact, "contact")
		}); err != nil {
			return err
		}
		if err := auth.RecordEmployeePortalInfoUpdated(txApp, tenant.Company.Id, actor.ActorID, contact.GetString("email"), strconv.FormatInt(int64(contact.GetFloat("public_id")), 10), changed, ip, userAgent); err != nil {
			return err
		}
		out = employeeInfoResult(contact, profile, tenant.PortalLink)
		out.Version, err = locks.CurrentVersion(txApp, tenant.Company.Id, editlock.ResourceContacts, contact.Id)
		return err
	})
	if txErr != nil {
		return EmployeeInfoResult{}, txErr
	}
	return out, nil
}

// EmployeeTimePage is the employee's own timesheet projection.
type EmployeeTimePage struct {
	Entries     []TimeEntryResult `json:"entries"`
	PayCodes    map[string]string `json:"pay_codes"`
	Customers   []PayrollOption   `json:"customers"`
	Items       []PayrollOption   `json:"items"`
	Classes     []PayrollOption   `json:"classes"`
	Today       string            `json:"today"`
	LockDate    string            `json:"lock_date"`
	CanCreate   bool              `json:"can_create"`
	MaxHours    int               `json:"max_hours"`
	PayCodeList []EmployeePayCode `json:"pay_code_list"`
}

// EmployeePayCode keeps a stable display order for the pay-type picker.
type EmployeePayCode struct {
	Code  string `json:"code"`
	Label string `json:"label"`
}

// OwnTimeEntryInput is the employee-portal write payload. It deliberately has
// no contact, status, rate or location field, so a caller cannot choose whose
// time they log, approve it, or price it.
type OwnTimeEntryInput struct {
	DateWorked  string `json:"date_worked"`
	Hours       string `json:"hours"`
	PayCode     string `json:"pay_code"`
	Description string `json:"description"`
	Billable    bool   `json:"billable"`
	CustomerID  int64  `json:"customer_id"`
	ItemID      int64  `json:"item_id"`
	ClassID     int64  `json:"class_id"`
}

// EmployeeTimePage returns the employee's complete own-entry list plus the
// pickers and pay types Laravel's portal form offers.
func (s *Service) EmployeeTimePage(ctx context.Context, actor *access.Principal, companyID string) (EmployeeTimePage, error) {
	var out EmployeeTimePage
	err := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, contact, profile, err := s.authorizeEmployeePortal(txApp, actor, companyID)
		if err != nil {
			return err
		}
		entries, err := txApp.FindRecordsByFilter(
			CollectionTimeEntries,
			"company = {:company} && contact = {:contact}",
			"-date_worked,-public_id", 0, 0,
			dbx.Params{"company": tenant.Company.Id, "contact": contact.Id},
		)
		if err != nil {
			return err
		}
		out.Entries = make([]TimeEntryResult, 0, len(entries))
		for _, rec := range entries {
			result, err := timeEntryResult(txApp, tenant.Company.Id, rec)
			if err != nil {
				return err
			}
			out.Entries = append(out.Entries, sanitizeOwnTimeEntry(result))
		}
		options, list, err := employeePayCodeOptions(txApp, tenant.Company.Id, profile)
		if err != nil {
			return err
		}
		out.PayCodes = options
		out.PayCodeList = list
		out.Customers, err = payrollOptionRecords(txApp, access.CollectionContacts,
			"company = {:company} && is_customer = true && is_active = true && deleted_at = ''", tenant.Company.Id, "display_name", false)
		if err != nil {
			return err
		}
		out.Items, err = payrollOptionRecords(txApp, access.CollectionItems,
			"company = {:company} && is_active = true && deleted_at = ''", tenant.Company.Id, "name", false)
		if err != nil {
			return err
		}
		out.Classes, err = payrollOptionRecords(txApp, access.CollectionClassifications,
			"company = {:company} && is_active = true", tenant.Company.Id, "name", false)
		if err != nil {
			return err
		}
		out.Today = string(CompanyToday(tenant.Company))
		out.LockDate = strings.TrimSpace(tenant.Company.GetString("lock_date"))
		out.CanCreate = true
		out.MaxHours = 24
		return nil
	})
	return out, err
}

// employeePayCodeOptions builds the portal-only pay-code subset: fixed wage
// codes, banked overtime only when this profile may bank, and the assigned or
// company-default time-off policies.
func employeePayCodeOptions(txApp core.App, companyID string, profile *core.Record) (map[string]string, []EmployeePayCode, error) {
	options := map[string]string{}
	list := make([]EmployeePayCode, 0, 8)
	add := func(code, label string) {
		if _, exists := options[code]; exists {
			return
		}
		options[code] = label
		list = append(list, EmployeePayCode{Code: code, Label: label})
	}
	for _, option := range timeEntryWagePayCodeLabels {
		add(option.code, option.label)
	}
	if profile.GetBool("banked_overtime_enabled") && strings.TrimSpace(profile.GetString("banked_overtime_agreement_date")) != "" {
		add(timeEntryPayCodeBankedOvertime, "Overtime (bank the hours)")
	}
	policies, err := employeeAvailablePolicies(txApp, companyID, profile)
	if err != nil {
		return nil, nil, err
	}
	for _, policy := range policies {
		add(policy.GetString("code"), policy.GetString("name"))
	}
	return options, list, nil
}

func employeeAvailablePolicies(txApp core.App, companyID string, profile *core.Record) ([]*core.Record, error) {
	if profile == nil {
		return nil, nil
	}
	defaults, err := txApp.FindRecordsByFilter(
		timeOffPoliciesCollection,
		"company = {:company} && is_active = true && is_default = true",
		"name,id", 0, 0,
		dbx.Params{"company": companyID},
	)
	if err != nil {
		return nil, err
	}
	assigned := make([]*core.Record, 0, len(defaults))
	assignments, err := txApp.FindRecordsByFilter(
		employeeTimeOffPoliciesCollection,
		"company = {:company} && profile = {:profile} && is_active = true",
		"", 0, 0,
		dbx.Params{"company": companyID, "profile": profile.Id},
	)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	for _, policy := range defaults {
		seen[policy.Id] = true
		assigned = append(assigned, policy)
	}
	for _, assignment := range assignments {
		policyID := assignment.GetString("policy")
		if seen[policyID] {
			continue
		}
		policy, err := txApp.FindRecordById(timeOffPoliciesCollection, policyID)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				continue
			}
			return nil, err
		}
		if policy.GetString("company") != companyID || !policy.GetBool("is_active") {
			continue
		}
		seen[policyID] = true
		assigned = append(assigned, policy)
	}
	sort.Slice(assigned, func(i, j int) bool {
		if assigned[i].GetString("name") == assigned[j].GetString("name") {
			return assigned[i].GetString("code") < assigned[j].GetString("code")
		}
		return assigned[i].GetString("name") < assigned[j].GetString("name")
	})
	return assigned, nil
}

// SaveOwnTimeEntry creates or edits only the signed-in employee's own entry,
// forces Pending and never stores a billable rate. The entry may be changed only
// while it is still Pending and consumed by neither a pay run nor an invoice.
func (s *Service) SaveOwnTimeEntry(ctx context.Context, actor *access.Principal, companyID string, input OwnTimeEntryInput, entryPublicID int64) (TimeEntryResult, error) {
	dateWorked, err := ParseDateOnly(strings.TrimSpace(input.DateWorked))
	if err != nil {
		return TimeEntryResult{}, fmt.Errorf("%w: invalid date_worked", ErrInvalidDocument)
	}
	hours, err := parseTimeEntryHours(input.Hours)
	if err != nil {
		return TimeEntryResult{}, err
	}
	if utf8.RuneCountInString(input.Description) > 1000 {
		return TimeEntryResult{}, fmt.Errorf("%w: description must be at most 1000 characters", ErrInvalidDocument)
	}

	var out TimeEntryResult
	txErr := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, contact, profile, err := s.authorizeEmployeePortal(txApp, actor, companyID)
		if err != nil {
			return err
		}
		// Laravel does not check the company lock date on time entries. The
		// portal refuses a new or edited day inside the closed period.
		if err := enforceCompanyLockDate(tenant.Company, dateWorked); err != nil {
			return err
		}
		options, _, err := employeePayCodeOptions(txApp, tenant.Company.Id, profile)
		if err != nil {
			return err
		}
		payCode := strings.ToLower(strings.TrimSpace(input.PayCode))
		if payCode == "" {
			payCode = timeEntryPayCodeRegular
		}
		if _, ok := options[payCode]; !ok {
			return fmt.Errorf("%w: unknown pay type", ErrInvalidDocument)
		}
		if !isTimeEntryWageCode(payCode) {
			// Materialize the assignment for a company-default policy.
			policy, err := txApp.FindFirstRecordByFilter(timeOffPoliciesCollection,
				"company = {:company} && code = {:code} && is_active = true",
				dbx.Params{"company": tenant.Company.Id, "code": payCode})
			if err == nil && policy != nil {
				if err := ensureTimeOffPolicyAssigned(txApp, tenant.Company.Id, profile, policy); err != nil {
					return err
				}
			} else if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
		}

		var customer, item, class *core.Record
		if input.Billable && input.CustomerID > 0 {
			customer, err = findCompanyContactByPublicID(txApp, tenant.Company.Id, input.CustomerID)
			if err != nil {
				return err
			}
			if !customer.GetBool("is_customer") || !customer.GetBool("is_active") {
				return fmt.Errorf("%w: pick an active customer", ErrInvalidDocument)
			}
		}
		if input.Billable && input.ItemID > 0 {
			item, err = findCompanyRecordByPublicID(txApp, access.CollectionItems, tenant.Company.Id, input.ItemID)
			if err != nil {
				return err
			}
			if !item.GetBool("is_active") {
				return fmt.Errorf("%w: pick an active service item", ErrInvalidDocument)
			}
		}
		if input.ClassID > 0 {
			class, err = findCompanyRecordByPublicID(txApp, access.CollectionClassifications, tenant.Company.Id, input.ClassID)
			if err != nil {
				return err
			}
			if !class.GetBool("is_active") {
				return fmt.Errorf("%w: pick an active class", ErrInvalidDocument)
			}
		}

		var rec *core.Record
		isNew := entryPublicID == 0
		if isNew {
			col, err := txApp.FindCollectionByNameOrId(CollectionTimeEntries)
			if err != nil {
				return err
			}
			publicID, err := NextSequence(txApp, "time_entries.public_id")
			if err != nil {
				return err
			}
			rec = core.NewRecord(col)
			rec.Set("public_id", publicID)
			rec.Set("company", tenant.Company.Id)
		} else {
			rec, err = findOwnTimeEntry(txApp, tenant.Company.Id, contact.Id, entryPublicID)
			if err != nil {
				return err
			}
			if err := assertOwnEditable(rec); err != nil {
				return err
			}
		}

		before := timeEntryAuditSnapshot(txApp, tenant.Company.Id, rec, isNew)
		rec.Set("contact", contact.Id)
		rec.Set("date_worked", string(dateWorked))
		rec.Set("hours", hours)
		rec.Set("pay_code", payCode)
		rec.Set("description", strings.TrimSpace(input.Description))
		rec.Set("billable", input.Billable)
		rec.Set("customer", relationID(customer))
		rec.Set("item", relationID(item))
		// A portal employee never sets the billing rate. Laravel's action also
		// leaves an existing staff-set rate untouched rather than clearing it.
		rec.Set("class", relationID(class))
		rec.Set("status", "pending")
		if err := txApp.Save(rec); err != nil {
			return err
		}

		actorPayload := map[string]any{
			"contact_id": int64(contact.GetFloat("public_id")),
			"name":       contact.GetString("display_name"),
		}
		nowUTC := time.Now().UTC()
		if isNew {
			if err := writeDocumentAuditRow(txApp, tenant, nowUTC, auditActionTimeEntryCreated, auditResourceTimeEntry, rec.Id, map[string]any{
				"attributes": timeEntryAuditSnapshot(txApp, tenant.Company.Id, rec, false),
				"actor":      actorPayload,
			}); err != nil {
				return err
			}
		} else {
			after := timeEntryAuditSnapshot(txApp, tenant.Company.Id, rec, false)
			if changes := timeEntryAuditChanges(before, after); len(changes) > 0 {
				if err := writeDocumentAuditRow(txApp, tenant, nowUTC, auditActionTimeEntryUpdated, auditResourceTimeEntry, rec.Id, map[string]any{
					"changes": changes,
					"actor":   actorPayload,
				}); err != nil {
					return err
				}
			}
		}
		out, err = timeEntryResult(txApp, tenant.Company.Id, rec)
		out = sanitizeOwnTimeEntry(out)
		return err
	})
	if txErr != nil {
		return TimeEntryResult{}, txErr
	}
	return out, nil
}

// DeleteOwnTimeEntry removes one of the signed-in employee's own still-pending,
// unconsumed entries and appends the audit snapshot first.
func (s *Service) DeleteOwnTimeEntry(ctx context.Context, actor *access.Principal, companyID string, entryPublicID int64) error {
	return s.app.RunInTransaction(func(txApp core.App) error {
		tenant, contact, _, err := s.authorizeEmployeePortal(txApp, actor, companyID)
		if err != nil {
			return err
		}
		rec, err := findOwnTimeEntry(txApp, tenant.Company.Id, contact.Id, entryPublicID)
		if err != nil {
			return err
		}
		if err := assertOwnEditable(rec); err != nil {
			return err
		}
		if err := writeDocumentAuditRow(txApp, tenant, time.Now().UTC(), auditActionTimeEntryDeleted, auditResourceTimeEntry, rec.Id, map[string]any{
			"attributes": timeEntryAuditSnapshot(txApp, tenant.Company.Id, rec, false),
			"actor": map[string]any{
				"contact_id": int64(contact.GetFloat("public_id")),
				"name":       contact.GetString("display_name"),
			},
		}); err != nil {
			return err
		}
		return txApp.Delete(rec)
	})
}

// sanitizeOwnTimeEntry keeps the billing rate and location out of the portal
// projection; Laravel's portal view does not show either.
func sanitizeOwnTimeEntry(entry TimeEntryResult) TimeEntryResult {
	entry.BillableRateCents = nil
	entry.LocationID = nil
	return entry
}

func findOwnTimeEntry(txApp core.App, companyID, contactRecordID string, publicID int64) (*core.Record, error) {
	rec, err := txApp.FindFirstRecordByFilter(
		CollectionTimeEntries,
		"company = {:company} && contact = {:contact} && public_id = {:id}",
		dbx.Params{"company": companyID, "contact": contactRecordID, "id": publicID},
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrDocumentNotFound
		}
		return nil, err
	}
	return rec, nil
}

func assertOwnEditable(entry *core.Record) error {
	if entry.GetString("status") != "pending" || entry.GetString("pay_run") != "" || entry.GetString("invoice") != "" {
		return fmt.Errorf("%w: this entry can no longer be changed", ErrDocumentConflict)
	}
	return nil
}

// OwnTimeEntryHistory returns the newest audit rows for one of the caller's own
// entries. A public id from another employee is a 404, never a history leak.
func (s *Service) OwnTimeEntryHistory(ctx context.Context, actor *access.Principal, companyID string, entryPublicID int64) ([]TimeEntryHistoryItem, error) {
	var out []TimeEntryHistoryItem
	err := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, contact, _, err := s.authorizeEmployeePortal(txApp, actor, companyID)
		if err != nil {
			return err
		}
		entry, err := findOwnTimeEntry(txApp, tenant.Company.Id, contact.Id, entryPublicID)
		if err != nil {
			return err
		}
		records, err := txApp.FindRecordsByFilter(audit.CollectionAuditRows,
			"company = {:company} && resource_type = 'time_entry' && resource_id = {:entry}",
			"-sequence", 20, 0,
			dbx.Params{"company": tenant.Company.Id, "entry": entry.Id})
		if err != nil {
			return err
		}
		out = make([]TimeEntryHistoryItem, 0, len(records))
		for _, record := range records {
			payload := map[string]any{}
			if raw := strings.TrimSpace(record.GetString("payload")); raw != "" {
				_ = json.Unmarshal([]byte(raw), &payload)
			}
			out = append(out, TimeEntryHistoryItem{
				Sequence: record.GetInt64("sequence"),
				Action:   record.GetString("action"),
				Label:    timeEntryHistoryLabel(record.GetString("action")),
				Actor:    timeEntryHistoryActor(txApp, record.GetString("actor_collection"), record.GetString("actor_id"), payload),
				Recorded: formatAuditTime(record.GetDateTime("occurred_at").Time(), tenant.Company),
				Payload:  payload,
			})
		}
		return nil
	})
	return out, err
}

// EmployeePayStub is the portal pay-statement projection shared by the
// dashboard, the employee PDF and the staff preview.
type EmployeePayStub struct {
	ID                         int64  `json:"id"`
	PayRunID                   int64  `json:"pay_run_id"`
	PayRunNo                   string `json:"pay_run_no"`
	PayFrequency               string `json:"pay_frequency"`
	PeriodStart                string `json:"period_start"`
	PeriodEnd                  string `json:"period_end"`
	PayDate                    string `json:"pay_date"`
	Status                     string `json:"status"`
	EmployeeName               string `json:"employee_name"`
	EmployeeNo                 string `json:"employee_no"`
	JobTitle                   string `json:"job_title"`
	Hours                      string `json:"hours"`
	HourlyRateCents            int64  `json:"hourly_rate_cents"`
	RegularPayCents            int64  `json:"regular_pay_cents"`
	VacationPayCents           int64  `json:"vacation_pay_cents"`
	VacationAccruedCents       int64  `json:"vacation_accrued_cents"`
	GrossCents                 int64  `json:"gross_cents"`
	TaxWithheldCents           int64  `json:"tax_withheld_cents"`
	EmployeeDeductionsCents    int64  `json:"employee_deductions_cents"`
	EmployerContributionsCents int64  `json:"employer_contributions_cents"`
	NetPayCents                int64  `json:"net_pay_cents"`
	YTDPriorGrossCents         int64  `json:"ytd_prior_gross_cents"`
	YTDPriorDeductionsCents    int64  `json:"ytd_prior_deductions_cents"`
	YTDPriorNetCents           int64  `json:"ytd_prior_net_cents"`
	YTDGrossCents              int64  `json:"ytd_gross_cents"`
	YTDDeductionsCents         int64  `json:"ytd_deductions_cents"`
	YTDNetCents                int64  `json:"ytd_net_cents"`
	// Lines is filled when one statement is loaded, not in lists.
	Lines EmployeePayStubLines `json:"-"`
}

// EmployeeBalance is one accrual balance on the portal dashboard.
type EmployeeBalance struct {
	Code         string  `json:"code"`
	Name         string  `json:"name"`
	Unit         string  `json:"unit"`
	Balance      float64 `json:"balance"`
	BalanceCents int64   `json:"balance_cents"`
	BalanceHours float64 `json:"balance_hours"`
}

// EmployeePortalCompany is the small company card on the portal page.
type EmployeePortalCompany struct {
	Name         string `json:"name"`
	Slug         string `json:"slug"`
	CurrencyCode string `json:"currency_code"`
}

// EmployeePortalDashboard is the employee's own home-page projection.
type EmployeePortalDashboard struct {
	Company      EmployeePortalCompany `json:"company"`
	EmployeeName string                `json:"employee_name"`
	EmployeeNo   string                `json:"employee_no"`
	JobTitle     string                `json:"job_title"`
	Email        string                `json:"email"`
	Today        string                `json:"today"`
	PayStubs     []EmployeePayStub     `json:"pay_stubs"`
	YTD          *EmployeePayStub      `json:"ytd,omitempty"`
	Balances     []EmployeeBalance     `json:"balances"`
	TeamCalendar bool                  `json:"team_calendar"`
}

// EmployeeDashboard returns only the signed-in employee's posted statements,
// balances and the latest year-to-date totals.
func (s *Service) EmployeeDashboard(ctx context.Context, actor *access.Principal, companyID string) (EmployeePortalDashboard, error) {
	var out EmployeePortalDashboard
	err := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, contact, profile, err := s.authorizeEmployeePortal(txApp, actor, companyID)
		if err != nil {
			return err
		}
		stubs, err := employeePayStubRecords(txApp, tenant.Company.Id, contact.Id, false)
		if err != nil {
			return err
		}
		out = EmployeePortalDashboard{
			Company: EmployeePortalCompany{
				Name:         tenant.Company.GetString("name"),
				Slug:         tenant.Company.GetString("slug"),
				CurrencyCode: tenant.Company.GetString("currency_code"),
			},
			EmployeeName: contact.GetString("display_name"),
			EmployeeNo:   profile.GetString("employee_id"),
			JobTitle:     profile.GetString("job_title"),
			Email:        contact.GetString("email"),
			Today:        string(CompanyToday(tenant.Company)),
			PayStubs:     stubs,
			Balances:     employeeBalances(txApp, tenant.Company.Id, profile),
			TeamCalendar: tenant.Company.GetBool("portal_team_calendar"),
		}
		if len(stubs) > 0 {
			latest := stubs[0]
			out.YTD = &latest
		}
		return nil
	})
	return out, err
}

// EmployeePayStubs lists the signed-in employee's own posted statements.
func (s *Service) EmployeePayStubs(ctx context.Context, actor *access.Principal, companyID string) ([]EmployeePayStub, error) {
	var out []EmployeePayStub
	err := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, contact, _, err := s.authorizeEmployeePortal(txApp, actor, companyID)
		if err != nil {
			return err
		}
		out, err = employeePayStubRecords(txApp, tenant.Company.Id, contact.Id, false)
		return err
	})
	return out, err
}

// EmployeePayStub loads one posted statement owned by the signed-in employee.
// Any other employee, company, draft or voided run is ErrDocumentNotFound.
func (s *Service) EmployeePayStub(ctx context.Context, actor *access.Principal, companyID string, publicID int64) (EmployeePayStub, error) {
	var out EmployeePayStub
	err := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, contact, _, err := s.authorizeEmployeePortal(txApp, actor, companyID)
		if err != nil {
			return err
		}
		out, err = employeePayStubByID(txApp, tenant.Company.Id, contact.Id, publicID, false)
		return err
	})
	return out, err
}

// StaffPayStub loads one statement for the Payroll-section preview. Laravel's
// PrintPayStubController hides only a draft; a calculated run is previewable.
func (s *Service) StaffPayStub(ctx context.Context, actor *access.Principal, companyID string, publicID int64) (EmployeePayStub, error) {
	var out EmployeePayStub
	err := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, payrollReadOptions)
		if err != nil {
			return err
		}
		out, err = employeePayStubByID(txApp, tenant.Company.Id, "", publicID, true)
		return err
	})
	return out, err
}

func employeePayStubRecords(txApp core.App, companyID, contactRecordID string, staff bool) ([]EmployeePayStub, error) {
	records, err := txApp.FindRecordsByFilter(
		CollectionPayRunItems,
		"company = {:company} && contact = {:contact}",
		"public_id", 0, 0,
		dbx.Params{"company": companyID, "contact": contactRecordID},
	)
	if err != nil {
		return nil, err
	}
	items := make([]EmployeePayStub, 0, len(records))
	for _, record := range records {
		stub, err := employeePayStubProjection(txApp, companyID, record)
		if err != nil {
			return nil, err
		}
		allowed := stub.Status == "posted" || stub.Status == "paid" || (staff && stub.Status == "calculated")
		if !allowed {
			continue
		}
		items = append(items, stub)
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].PayDate == items[j].PayDate {
			return items[i].ID > items[j].ID
		}
		return items[i].PayDate > items[j].PayDate
	})
	return items, nil
}

func employeePayStubByID(txApp core.App, companyID, contactRecordID string, publicID int64, staff bool) (EmployeePayStub, error) {
	if publicID < 1 {
		return EmployeePayStub{}, ErrDocumentNotFound
	}
	record, err := findCompanyRecordByPublicID(txApp, CollectionPayRunItems, companyID, publicID)
	if err != nil {
		return EmployeePayStub{}, err
	}
	if !staff && record.GetString("contact") != contactRecordID {
		return EmployeePayStub{}, ErrDocumentNotFound
	}
	stub, err := employeePayStubProjection(txApp, companyID, record)
	if err != nil {
		return EmployeePayStub{}, err
	}
	allowed := stub.Status == "posted" || stub.Status == "paid" || (staff && stub.Status == "calculated")
	if !allowed {
		return EmployeePayStub{}, ErrDocumentNotFound
	}
	run, err := txApp.FindRecordById(CollectionPayRuns, record.GetString("pay_run"))
	if err != nil {
		return EmployeePayStub{}, err
	}
	stub.Lines, err = employeePayStubLines(txApp, companyID, record, run)
	return stub, err
}

func employeePayStubProjection(txApp core.App, companyID string, record *core.Record) (EmployeePayStub, error) {
	run, err := txApp.FindRecordById(CollectionPayRuns, record.GetString("pay_run"))
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return EmployeePayStub{}, ErrDocumentNotFound
		}
		return EmployeePayStub{}, err
	}
	if run.GetString("company") != companyID {
		return EmployeePayStub{}, ErrDocumentNotFound
	}
	contact, err := txApp.FindRecordById(access.CollectionContacts, record.GetString("contact"))
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return EmployeePayStub{}, ErrDocumentNotFound
		}
		return EmployeePayStub{}, err
	}
	if contact.GetString("company") != companyID || !contact.GetDateTime("deleted_at").IsZero() {
		return EmployeePayStub{}, ErrDocumentNotFound
	}
	profile, _ := txApp.FindFirstRecordByFilter(
		access.CollectionEmployeePayrollProfiles,
		"company = {:company} && contact = {:contact}",
		dbx.Params{"company": companyID, "contact": contact.Id},
	)
	employeeNo, jobTitle := "", ""
	if profile != nil {
		employeeNo = profile.GetString("employee_id")
		jobTitle = profile.GetString("job_title")
	}

	stub := EmployeePayStub{
		ID:                         record.GetInt64("public_id"),
		PayRunID:                   run.GetInt64("public_id"),
		PayRunNo:                   run.GetString("pay_run_no"),
		PayFrequency:               run.GetString("pay_frequency"),
		PeriodStart:                run.GetString("period_start"),
		PeriodEnd:                  run.GetString("period_end"),
		PayDate:                    run.GetString("pay_date"),
		Status:                     run.GetString("status"),
		EmployeeName:               contact.GetString("display_name"),
		EmployeeNo:                 employeeNo,
		JobTitle:                   jobTitle,
		Hours:                      record.GetString("hours"),
		HourlyRateCents:            record.GetInt64("effective_hourly_rate_cents"),
		RegularPayCents:            record.GetInt64("regular_pay_cents"),
		VacationPayCents:           record.GetInt64("vacation_pay_cents"),
		VacationAccruedCents:       record.GetInt64("vacation_accrued_cents"),
		GrossCents:                 record.GetInt64("gross_cents"),
		TaxWithheldCents:           record.GetInt64("tax_withheld_cents"),
		EmployeeDeductionsCents:    record.GetInt64("employee_deductions_cents"),
		EmployerContributionsCents: record.GetInt64("employer_contributions_cents"),
		NetPayCents:                record.GetInt64("net_pay_cents"),
	}
	if err := employeePayStubYTD(txApp, companyID, contact.Id, run, &stub); err != nil {
		return EmployeePayStub{}, err
	}
	return stub, nil
}

func employeePayStubYTD(txApp core.App, companyID, contactRecordID string, run *core.Record, stub *EmployeePayStub) error {
	payDate := strings.TrimSpace(run.GetString("pay_date"))
	if len(payDate) < 4 {
		return nil
	}
	var prior struct {
		Gross      int64 `db:"gross"`
		Deductions int64 `db:"deductions"`
		Net        int64 `db:"net"`
	}
	err := txApp.DB().NewQuery(`
		SELECT COALESCE(SUM(i.gross_cents), 0) AS gross,
			COALESCE(SUM(i.employee_deductions_cents), 0) AS deductions,
			COALESCE(SUM(i.net_pay_cents), 0) AS net
		FROM pay_run_items i
		JOIN pay_runs r ON r.id = i.pay_run AND r.company = i.company
		WHERE i.company = {:company}
		  AND i.contact = {:contact}
		  AND r.status IN ('posted', 'paid')
		  AND substr(r.pay_date, 1, 4) = {:year}
		  AND r.id != {:run}
	`).Bind(dbx.Params{
		"company": companyID,
		"contact": contactRecordID,
		"year":    payDate[:4],
		"run":     run.Id,
	}).One(&prior)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	stub.YTDPriorGrossCents = prior.Gross
	stub.YTDPriorDeductionsCents = prior.Deductions
	stub.YTDPriorNetCents = prior.Net
	stub.YTDGrossCents = prior.Gross + stub.GrossCents
	stub.YTDDeductionsCents = prior.Deductions + stub.EmployeeDeductionsCents
	stub.YTDNetCents = prior.Net + stub.NetPayCents
	return nil
}

func employeeBalances(txApp core.App, companyID string, profile *core.Record) []EmployeeBalance {
	if profile == nil {
		return []EmployeeBalance{}
	}
	records, err := txApp.FindRecordsByFilter(
		"employee_accrual_balances",
		"company = {:company} && profile = {:profile}",
		"name,code", 0, 0,
		dbx.Params{"company": companyID, "profile": profile.Id},
	)
	if err != nil {
		return []EmployeeBalance{}
	}
	out := make([]EmployeeBalance, 0, len(records))
	for _, record := range records {
		unit := "hours"
		policy, policyErr := txApp.FindFirstRecordByFilter(timeOffPoliciesCollection,
			"company = {:company} && code = {:code}",
			dbx.Params{"company": companyID, "code": record.GetString("code")})
		if policyErr == nil && policy != nil {
			if value := strings.TrimSpace(policy.GetString("unit")); value != "" {
				unit = value
			}
		}
		balanceHours := float64(record.GetInt64("balance_hundredths")) / 100
		balanceCents := record.GetInt64("balance_cents")
		balance := balanceHours
		if unit == "dollars" {
			balance = float64(balanceCents) / 100
		}
		out = append(out, EmployeeBalance{
			Code:         record.GetString("code"),
			Name:         record.GetString("name"),
			Unit:         unit,
			Balance:      balance,
			BalanceCents: balanceCents,
			BalanceHours: balanceHours,
		})
	}
	return out
}

// EmployeePortalCandidate is one contact eligible for the staff "Send portal
// invite" action. Laravel requires an active employee with an email and an
// active payroll profile.
func EmployeePortalEligible(contact, profile *core.Record) bool {
	if contact == nil || profile == nil {
		return false
	}
	return contact.GetBool("is_employee") && contact.GetBool("is_active") &&
		contact.GetDateTime("deleted_at").IsZero() &&
		strings.TrimSpace(contact.GetString("email")) != "" &&
		profile.GetBool("is_active")
}
