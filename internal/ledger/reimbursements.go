package ledger

import (
	"context"
	"fmt"
	"time"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
)

// ReimbursementPaymentInput records the one payment the reimbursement screen
// makes: a home-currency payment applied in full or in part to one employee
// reimbursement. Laravel's bill-payments form saves and posts as one unit of
// work; this mirrors that so a refused post does not leave a draft behind.
type ReimbursementPaymentInput struct {
	PaymentDate        string `json:"payment_date"`
	PaidFromAccountID  int64  `json:"paid_from_account_id"`
	AmountCents        Cents  `json:"amount_cents"`
	PaymentMethodID    int64  `json:"payment_method_id,omitempty"`
	Reference          string `json:"reference"`
	Memo               string `json:"memo"`
	FundingAmountCents Cents  `json:"funding_amount_cents,omitempty"`
	CurrencyCode       string `json:"currency_code,omitempty"`
	FXRate             string `json:"fx_rate,omitempty"`
}

// PayReimbursement saves and posts a payment for one employee reimbursement.
// The caller holds the reimbursement's staff edit lease.
func (s *Service) PayReimbursement(ctx context.Context, actor *access.Principal, companyID string, billPublicID int64, input ReimbursementPaymentInput) (BillPaymentResult, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return BillPaymentResult{}, access.ErrInvalidActor
	}
	if input.AmountCents <= 0 || int64(input.AmountCents) > MaxSafeCents {
		return BillPaymentResult{}, fmt.Errorf("%w: payment amount must be positive", ErrInvalidDocument)
	}

	var out BillPaymentResult
	txErr := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, reimbursementPaymentAuthOptions)
		if err != nil {
			return err
		}
		bill, err := findCompanyRecordByPublicID(txApp, CollectionBills, tenant.Company.Id, billPublicID)
		if err != nil {
			return err
		}
		if isRecordSoftDeleted(bill) {
			return ErrDocumentNotFound
		}
		if bill.GetString("bill_type") != "employee_reimbursement" {
			return ErrDocumentNotFound
		}
		status := bill.GetString("status")
		if status != "posted" && status != "partial" {
			return fmt.Errorf("%w: only a posted reimbursement can be paid", ErrDocumentConflict)
		}
		open, _, err := billOpenBalanceCentsInTx(txApp, tenant.Company.Id, bill)
		if err != nil {
			return err
		}
		if int64(input.AmountCents) > open {
			return fmt.Errorf("%w: payment %d exceeds the reimbursement balance %d", ErrDocumentConflict, input.AmountCents, open)
		}
		paymentInput := BillPaymentInput{
			ContactID:          lookupRecordPublicID(txApp, CollectionContacts, bill.GetString("contact")),
			PaymentType:        "employee_reimbursement",
			PaymentDate:        input.PaymentDate,
			PaidFromAccountID:  input.PaidFromAccountID,
			AmountCents:        input.AmountCents,
			FundingAmountCents: input.FundingAmountCents,
			CurrencyCode:       input.CurrencyCode,
			FXRate:             input.FXRate,
			Reference:          input.Reference,
			Memo:               input.Memo,
			PaymentMethodID:    input.PaymentMethodID,
			Applications: []BillPaymentApplicationInput{{
				BillID:      billPublicID,
				AmountCents: input.AmountCents,
			}},
		}
		if paymentInput.ContactID == 0 {
			return fmt.Errorf("%w: reimbursement has no employee", ErrInvalidDocument)
		}
		rec, err := saveBillPaymentInTx(txApp, tenant, paymentInput)
		if err != nil {
			return err
		}
		if _, err := postBillPaymentInTx(ctx, txApp, tenant, rec, billPaymentPostOptions{nowUTC: time.Now().UTC()}); err != nil {
			return err
		}
		out, err = loadBillPaymentResultInTx(txApp, tenant.Company.Id, rec)
		return err
	})
	if txErr != nil {
		return BillPaymentResult{}, txErr
	}
	return out, nil
}

// CompanyHomeCurrency exposes the company's normalized home currency for the
// staff option projections.
func CompanyHomeCurrency(company *core.Record) string {
	return normalizedCompanyHomeCurrency(company)
}

// CompanyToday exposes the company's local calendar date for the staff forms.
func CompanyToday(company *core.Record) DateOnly {
	return companyToday(company, time.Now().UTC())
}
