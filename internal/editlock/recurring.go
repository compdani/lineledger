package editlock

import (
	"errors"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
)

// authorizeRecurringDocumentRecord checks the record's company. Customers or
// Vendors opens either document kind, as on Laravel's shared recurring page,
// and both sections must be enabled.
func authorizeRecurringDocumentRecord(app core.App, companyID string, membership *core.Record, recordID string) error {
	if !recurringDocumentSectionPermitted(app, companyID, membership, recordID) {
		return access.ErrCrossTenantRecord
	}
	company, err := app.FindRecordById(auth.CollectionCompanies, companyID)
	if err != nil {
		if errors.Is(err, sqlErrNoRows) {
			return access.ErrCrossTenantRecord
		}
		return err
	}
	for _, section := range []auth.Section{auth.SectionCustomers, auth.SectionVendors} {
		enabled, err := access.SectionEnabled(app, company, section)
		if err != nil {
			return err
		}
		if !enabled {
			return access.ErrSectionDisabled
		}
	}
	return nil
}

// recurringDocumentSectionPermitted is also the heartbeat check: a lease ends
// for a member who lost both sections.
func recurringDocumentSectionPermitted(app core.App, companyID string, membership *core.Record, recordID string) bool {
	rec, err := app.FindRecordById(ResourceRecurringDocuments, recordID)
	if err != nil || rec.GetString("company") != companyID || rec.GetString("deleted_at") != "" {
		return false
	}
	return auth.CanAccessSection(membership, auth.SectionCustomers) || auth.CanAccessSection(membership, auth.SectionVendors)
}
