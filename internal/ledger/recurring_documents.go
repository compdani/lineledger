package ledger

import (
	"context"

	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
)

// recurringDocumentLedgerAuthOptions matches Laravel's shared recurring page:
// Customers OR Vendors may save and generate either document kind. Ordinary
// invoice and bill routes keep their own single-section scopes.
var recurringDocumentLedgerAuthOptions = access.CompanyAuthOptions{
	AllowedAudiences: []access.ActorKind{access.ActorStaff},
	AnySection:       []auth.Section{auth.SectionCustomers, auth.SectionVendors},
}

// recurringAuthOptions keeps the scheduled worker and API-key callers on the
// document's ordinary machine scope; only an interactive staff member gets the
// either-section recurring scope Laravel's page grants.
func recurringAuthOptions(actor *access.Principal, machine access.CompanyAuthOptions) access.CompanyAuthOptions {
	if actor != nil && actor.Kind == access.ActorStaff {
		return recurringDocumentLedgerAuthOptions
	}
	return machine
}

// SaveRecurringInvoice is SaveInvoice for a recurring schedule's generated
// draft, reachable by either recurring section.
func (s *Service) SaveRecurringInvoice(ctx context.Context, actor *access.Principal, companyID string, input InvoiceInput) (InvoiceResult, error) {
	return s.saveInvoiceWithOptions(ctx, actor, companyID, input, recurringAuthOptions(actor, salesARAuthOptions))
}

// PostRecurringInvoice is PostInvoice for a generated recurring invoice whose
// automation mode posts it.
func (s *Service) PostRecurringInvoice(ctx context.Context, actor *access.Principal, companyID string, invoicePublicID int64) (InvoiceResult, error) {
	return s.postInvoiceWithOptions(ctx, actor, companyID, invoicePublicID, recurringAuthOptions(actor, salesARAuthOptions))
}

// SaveRecurringBill is SaveBill for a recurring schedule's generated draft.
func (s *Service) SaveRecurringBill(ctx context.Context, actor *access.Principal, companyID string, input BillInput) (BillResult, error) {
	return s.saveBill(ctx, actor, companyID, input, recurringAuthOptions(actor, purchasingAPAuthOptions), "BILL", "", false)
}

// PostRecurringBill is PostBill for a generated recurring bill.
func (s *Service) PostRecurringBill(ctx context.Context, actor *access.Principal, companyID string, billPublicID int64) (BillResult, error) {
	return s.postBill(ctx, actor, companyID, billPublicID, recurringAuthOptions(actor, purchasingAPAuthOptions), "")
}
