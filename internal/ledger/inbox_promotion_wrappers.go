package ledger

import (
	"context"

	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
)

// inboxPromotionAuthOptions gates document-inbox promotion on the Inbox section,
// exactly as Laravel's inbox pages do. The write itself still runs through the
// normal bill/expense save and post primitives, so contact kinds, accounts, tax
// codes, currencies, foreign-currency guards and idempotency stay in force.
var inboxPromotionAuthOptions = access.CompanyAuthOptions{
	AllowedAudiences: []access.ActorKind{access.ActorStaff},
	AllSections:      []auth.Section{auth.SectionInbox},
}

// SaveInboxBill creates the draft vendor bill a reviewed inbox document becomes.
// The caller must pass an IdempotencyKey unique to the inbox item so a retry
// (including one after a crash between this call and the item stamp) replays the
// same bill instead of creating a second one.
func (s *Service) SaveInboxBill(ctx context.Context, actor *access.Principal, companyID string, input BillInput) (BillResult, error) {
	return s.saveBill(ctx, actor, companyID, input, inboxPromotionAuthOptions, "BILL", "", true)
}

// SaveInboxReimbursement creates the draft employee reimbursement a reviewed
// inbox document becomes. Laravel's inbox does not require the Employees section
// to file a reimbursement it has already reviewed, so the extra Employees check
// is skipped; the ledger service still proves the contact is an employee.
func (s *Service) SaveInboxReimbursement(ctx context.Context, actor *access.Principal, companyID string, input BillInput) (BillResult, error) {
	return s.saveBill(ctx, actor, companyID, input, inboxPromotionAuthOptions, "REIM", "employee_reimbursement", true)
}

// SaveInboxExpense creates the draft pay-now expense a reviewed inbox document
// becomes.
func (s *Service) SaveInboxExpense(ctx context.Context, actor *access.Principal, companyID string, input ExpenseInput) (ExpenseResult, error) {
	return s.saveExpense(ctx, actor, companyID, input, inboxPromotionAuthOptions)
}
