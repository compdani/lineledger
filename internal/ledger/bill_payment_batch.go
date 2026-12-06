package ledger

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
)

// BillPaymentBatchRow applies part of one supplier payment to one open bill.
type BillPaymentBatchRow struct {
	BillID      int64 `json:"bill_id"`
	AmountCents Cents `json:"amount_cents"`
}

// BillPaymentBatchInput pays open vendor bills across several suppliers. One
// posted bill payment is created per supplier, matching Laravel's batch page.
type BillPaymentBatchInput struct {
	PaymentDate       string                `json:"payment_date"`
	PaidFromAccountID int64                 `json:"paid_from_account_id"`
	PaymentMethodID   int64                 `json:"payment_method_id"`
	Memo              string                `json:"memo"`
	Rows              []BillPaymentBatchRow `json:"rows"`
}

// SaveBillPaymentBatch creates and posts one payment per supplier in a single
// transaction, so a locked period or stale bill balance rolls the whole batch
// back rather than leaving half the suppliers paid.
func (s *Service) SaveBillPaymentBatch(ctx context.Context, actor *access.Principal, companyID string, input BillPaymentBatchInput) ([]BillPaymentResult, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return nil, access.ErrInvalidActor
	}
	if len(input.Rows) == 0 {
		return nil, fmt.Errorf("%w: enter an amount to apply to at least one bill", ErrInvalidDocument)
	}
	paymentDate, err := ParseDateOnly(strings.TrimSpace(input.PaymentDate))
	if err != nil {
		return nil, fmt.Errorf("%w: invalid payment_date", ErrInvalidDocument)
	}
	output := make([]BillPaymentResult, 0)
	txErr := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, billPaymentAuthOptions)
		if err != nil {
			return err
		}
		byContact := map[string][]BillPaymentApplicationInput{}
		for _, row := range input.Rows {
			if row.BillID <= 0 || row.AmountCents <= 0 {
				continue
			}
			bill, err := findCompanyRecordByPublicID(txApp, CollectionBills, tenant.Company.Id, row.BillID)
			if err != nil || isRecordSoftDeleted(bill) {
				return fmt.Errorf("%w: bill %d was not found", ErrInvalidDocument, row.BillID)
			}
			if bill.GetString("bill_type") != "vendor" {
				return fmt.Errorf("%w: bill %d is not a vendor bill", ErrInvalidDocument, row.BillID)
			}
			contactID := bill.GetString("contact")
			if contactID == "" {
				return fmt.Errorf("%w: bill %d has no supplier", ErrInvalidDocument, row.BillID)
			}
			byContact[contactID] = append(byContact[contactID], BillPaymentApplicationInput{
				BillID:      row.BillID,
				AmountCents: row.AmountCents,
			})
		}
		if len(byContact) == 0 {
			return fmt.Errorf("%w: enter an amount to apply to at least one bill", ErrInvalidDocument)
		}
		type contactBatch struct {
			record       *core.Record
			applications []BillPaymentApplicationInput
		}
		batches := make([]contactBatch, 0, len(byContact))
		for contactRecordID, applications := range byContact {
			contact, err := txApp.FindRecordById(CollectionContacts, contactRecordID)
			if err != nil {
				return err
			}
			batches = append(batches, contactBatch{record: contact, applications: applications})
		}
		sort.Slice(batches, func(i, j int) bool {
			return batches[i].record.GetString("display_name") < batches[j].record.GetString("display_name")
		})
		for _, batch := range batches {
			applications := batch.applications
			var total Cents
			for _, application := range applications {
				total, err = total.Add(application.AmountCents)
				if err != nil {
					return err
				}
			}
			rec, err := saveBillPaymentInTx(txApp, tenant, BillPaymentInput{
				ContactID:         batch.record.GetInt64("public_id"),
				PaymentType:       "vendor",
				PaymentDate:       string(paymentDate),
				PaidFromAccountID: input.PaidFromAccountID,
				PaymentMethodID:   input.PaymentMethodID,
				Memo:              input.Memo,
				AmountCents:       total,
				Applications:      applications,
			})
			if err != nil {
				return err
			}
			if _, err := postBillPaymentInTx(ctx, txApp, tenant, rec, billPaymentPostOptions{nowUTC: time.Now().UTC()}); err != nil {
				return err
			}
			result, err := loadBillPaymentResultInTx(txApp, tenant.Company.Id, rec)
			if err != nil {
				return err
			}
			output = append(output, result)
		}
		return nil
	})
	if txErr != nil {
		return nil, txErr
	}
	return output, nil
}
