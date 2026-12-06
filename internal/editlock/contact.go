package editlock

import (
	"errors"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
)

// ContactNoun applies EditLockables precedence: employee, then customer, then
// vendor. A contact with none of those roles stays a contact.
func ContactNoun(rec *core.Record) string {
	if rec == nil {
		return "contact"
	}
	switch {
	case rec.GetBool("is_employee"):
		return "employee"
	case rec.GetBool("is_customer"):
		return "customer"
	case rec.GetBool("is_vendor"):
		return "vendor"
	default:
		return "contact"
	}
}

func recordNoun(app core.App, resource, recordID string) string {
	if resource != ResourceContacts {
		return Noun(resource)
	}
	if app == nil || recordID == "" {
		return "contact"
	}
	rec, err := app.FindRecordById(ResourceContacts, recordID)
	if err != nil || rec == nil {
		return "contact"
	}
	return ContactNoun(rec)
}

func contactRoleSections(rec *core.Record) []auth.Section {
	if rec == nil {
		return nil
	}
	var sections []auth.Section
	if rec.GetBool("is_employee") {
		sections = append(sections, auth.SectionEmployees)
	}
	if rec.GetBool("is_customer") {
		sections = append(sections, auth.SectionCustomers)
	}
	if rec.GetBool("is_vendor") {
		sections = append(sections, auth.SectionVendors)
	}
	if rec.GetBool("is_other_name") {
		sections = append(sections, auth.SectionLists, auth.SectionSettings)
	}
	return sections
}

// authorizeHeldRecord lets a staff member lock a contact only when one of the
// contact's real roles is a section they hold and the company still has that
// section enabled. A missing role match is the same not-found error as a
// foreign id, so the response does not reveal the other role.
func (m *Manager) authorizeHeldRecord(app core.App, tenant *access.AuthorizedTenant, resource, recordID string) error {
	switch resource {
	case ResourceContacts:
		if tenant == nil || tenant.Membership == nil {
			return access.ErrCrossTenantRecord
		}
		return contactRolePermitted(app, tenant.Company.Id, tenant.Membership, recordID)
	case ResourceRecurringDocuments:
		if tenant == nil || tenant.Membership == nil {
			return access.ErrCrossTenantRecord
		}
		return authorizeRecurringDocumentRecord(app, tenant.Company.Id, tenant.Membership, recordID)
	case ResourceBills, ResourceBillPayments:
		if tenant == nil || tenant.Membership == nil {
			return access.ErrCrossTenantRecord
		}
		return billResourceSectionPermitted(app, tenant.Company.Id, tenant.Membership, resource, recordID)
	default:
		return nil
	}
}

// billResourceSectionPermitted narrows the bills / bill_payments leases to the
// section the particular record belongs to: reimbursements need Employees;
// vendor bills and every bill payment need Vendors, like Laravel's routes.
func billResourceSectionPermitted(app core.App, companyID string, membership *core.Record, resource, recordID string) error {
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
	section := auth.SectionVendors
	if resource == ResourceBills && rec.GetString("bill_type") == "employee_reimbursement" {
		section = auth.SectionEmployees
	}
	if !auth.CanAccessSection(membership, section) {
		return access.ErrCrossTenantRecord
	}
	company, err := app.FindRecordById(auth.CollectionCompanies, companyID)
	if err != nil {
		if errors.Is(err, sqlErrNoRows) {
			return access.ErrCrossTenantRecord
		}
		return err
	}
	enabled, err := access.SectionEnabled(app, company, section)
	if err != nil {
		return err
	}
	if !enabled {
		return access.ErrSectionDisabled
	}
	return nil
}

func contactRolePermitted(app core.App, companyID string, membership *core.Record, recordID string) error {
	rec, err := app.FindRecordById(ResourceContacts, recordID)
	if err != nil {
		if errors.Is(err, sqlErrNoRows) {
			return access.ErrCrossTenantRecord
		}
		return err
	}
	if rec.GetString("company") != companyID || rec.GetString("deleted_at") != "" {
		return access.ErrCrossTenantRecord
	}
	company, err := app.FindRecordById(auth.CollectionCompanies, companyID)
	if err != nil {
		if errors.Is(err, sqlErrNoRows) {
			return access.ErrCrossTenantRecord
		}
		return err
	}
	matchedDisabled := false
	for _, section := range contactRoleSections(rec) {
		if !auth.CanAccessSection(membership, section) {
			continue
		}
		enabled, err := access.SectionEnabled(app, company, section)
		if err != nil {
			return err
		}
		if enabled {
			return nil
		}
		matchedDisabled = true
	}
	if matchedDisabled {
		return access.ErrSectionDisabled
	}
	return access.ErrCrossTenantRecord
}
