package ledger

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
)

type stripeAccounts struct {
	clearing, fees, method int64
}

// EnsureStripeAccounts creates the Stripe clearing and fees accounts and card
// method on demand. The caller owns the transaction and authorizes the tenant.
func EnsureStripeAccounts(tx core.App, tenant *access.AuthorizedTenant) error {
	_, err := ensureStripeAccounts(tx, tenant)
	return err
}

func ensureStripeAccounts(tx core.App, tenant *access.AuthorizedTenant) (stripeAccounts, error) {
	var result stripeAccounts
	for _, spec := range []struct {
		name, subtype string
		start         int
		id            *int64
	}{
		{"Stripe Clearing", "current_asset", 1250, &result.clearing},
		{"Merchant Processing Fees", "expense", 6015, &result.fees},
	} {
		existing, err := tx.FindFirstRecordByFilter(CollectionAccounts, "company = {:company} && name = {:name}",
			dbx.Params{"company": tenant.Company.Id, "name": spec.name})
		if err == nil {
			*spec.id = existing.GetInt64("public_id")
			continue
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return result, err
		}
		for code := spec.start; ; code++ {
			codeText := strconv.Itoa(code)
			taken, err := accountCodeTaken(tx, tenant.Company.Id, codeText, "")
			if err != nil {
				return result, err
			}
			if taken {
				continue
			}
			norm, err := normalizeAccountInput(AccountInput{Code: codeText, Name: spec.name, Subtype: spec.subtype, Active: true})
			if err != nil {
				return result, err
			}
			account, err := createAccount(tx, tenant, norm, time.Now().UTC())
			if err != nil {
				return result, err
			}
			*spec.id = account.ID
			break
		}
	}
	const methodName = "Card (Stripe)"
	method, err := tx.FindFirstRecordByFilter("payment_methods", "company = {:company} && name = {:name}",
		dbx.Params{"company": tenant.Company.Id, "name": methodName})
	if errors.Is(err, sql.ErrNoRows) {
		collection, err := tx.FindCollectionByNameOrId("payment_methods")
		if err != nil {
			return result, err
		}
		id, err := NextSequence(tx, "payment_methods.public_id")
		if err != nil {
			return result, err
		}
		method = core.NewRecord(collection)
		method.Set("company", tenant.Company.Id)
		method.Set("public_id", id)
		method.Set("name", methodName)
		method.Set("is_card", true)
		method.Set("is_active", true)
		if err := tx.Save(method); err != nil {
			return result, err
		}
	} else if err != nil {
		return result, err
	}
	result.method = method.GetInt64("public_id")
	return result, nil
}

type StripePayment struct {
	IntentID, ContactID, Currency string
	InvoiceIDs                    []string
	Amount, Fee                   int64
}

// RecordStripePayment posts the receipt and a separate fee journal using the
// ordinary ledger commands. The caller supplies a fenced worker transaction.
func (s *Service) RecordStripePayment(ctx context.Context, actor *access.Principal, companyID string, payment StripePayment) (CustomerReceiptResult, error) {
	var result CustomerReceiptResult
	if !actor.IsVerified() || actor.Kind != access.ActorWorker || !actor.MatchesCompany(companyID) {
		return result, access.ErrAccessDenied
	}
	err := s.app.RunInTransaction(func(tx core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(tx, actor, companyID, receiptAuthOptions)
		if err != nil {
			return err
		}
		_, err = tx.FindFirstRecordByFilter(CollectionCustomerReceipts, "company = {:company} && stripe_payment_intent_id = {:intent}",
			dbx.Params{"company": companyID, "intent": payment.IntentID})
		if err == nil {
			return nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if payment.IntentID == "" || payment.Amount <= 0 || payment.Amount > MaxSafeCents ||
			payment.Fee < 0 || payment.Fee > MaxSafeCents || payment.Currency != CompanyHomeCurrency(tenant.Company) {
			return fmt.Errorf("%w: invalid Stripe receipt amount, fee, or currency", ErrInvalidDocument)
		}
		contact, err := tx.FindFirstRecordByFilter(CollectionContacts, "company = {:company} && id = {:contact} && deleted_at = ''",
			dbx.Params{"company": companyID, "contact": payment.ContactID})
		if err != nil {
			return err
		}
		date := companyToday(tenant.Company, time.Now())
		if err := enforceCompanyLockDate(tenant.Company, date); err != nil {
			return err
		}
		accounts, err := ensureStripeAccounts(tx, tenant)
		if err != nil {
			return err
		}
		applications, err := stripeApplications(tx, tenant.Company, contact.Id, payment)
		if err != nil {
			return err
		}

		commands := NewService(tx, s.authorizer)
		draft, err := commands.SaveCustomerReceipt(ctx, actor, companyID, CustomerReceiptInput{
			ContactID: contact.GetInt64("public_id"), ReceiptDate: string(date), DepositToAccountID: accounts.clearing,
			PaymentMethodID: accounts.method, Reference: payment.IntentID, AmountCents: Cents(payment.Amount),
			CurrencyCode: payment.Currency, Memo: "Online card payment", Applications: applications,
		})
		if err != nil {
			return err
		}
		receipt, err := findCompanyRecordByPublicID(tx, CollectionCustomerReceipts, companyID, draft.ID)
		if err != nil {
			return err
		}
		receipt.Set("stripe_payment_intent_id", payment.IntentID)
		receipt.Set("stripe_fee_cents", payment.Fee)
		if err := saveObservedDraft(tx, tenant, receipt, "customer_receipt"); err != nil {
			return err
		}
		result, err = commands.PostCustomerReceipt(ctx, actor, companyID, draft.ID)
		if err != nil || payment.Fee == 0 {
			return err
		}
		_, err = commands.V1CreateJournalEntry(ctx, actor, companyID, V1JournalSaveInput{
			EntryDate: string(date), Memo: "Stripe processing fee (" + payment.IntentID + ")", Post: true,
			Lines: []V1JournalLineInput{
				{AccountID: accounts.fees, DebitCents: Cents(payment.Fee)},
				{AccountID: accounts.clearing, CreditCents: Cents(payment.Fee)},
			},
		})
		return err
	})
	return result, err
}

func stripeApplications(tx core.App, company *core.Record, contactID string, payment StripePayment) ([]ReceiptApplicationInput, error) {
	invoices, err := tx.FindRecordsByFilter(CollectionInvoices,
		"company = {:company} && contact = {:contact} && deleted_at = '' && (status = 'posted' || status = 'partial')",
		"due_date,invoice_date,public_id", 0, 0, dbx.Params{"company": company.Id, "contact": contactID})
	if err != nil {
		return nil, err
	}
	// Laravel caps applications against both the invoice cache and live
	// posted applications so a stale cache cannot over-allocate a payment.
	var paidRows []struct {
		Invoice string
		Cents   int64
	}
	err = tx.DB().NewQuery(`
		SELECT ra.invoice, SUM(ra.amount_cents) AS cents
		FROM receipt_applications ra
		JOIN customer_receipts cr ON cr.id = ra.customer_receipt AND cr.company = ra.company
		JOIN invoices i ON i.id = ra.invoice AND i.company = ra.company
		WHERE ra.company = {:company} AND i.contact = {:contact} AND i.deleted_at = ''
		  AND i.status IN ('posted', 'partial') AND cr.status = 'posted' AND cr.deleted_at = ''
		GROUP BY ra.invoice
	`).Bind(dbx.Params{"company": company.Id, "contact": contactID}).All(&paidRows)
	if err != nil {
		return nil, err
	}
	livePaid := make(map[string]int64, len(paidRows))
	for _, row := range paidRows {
		livePaid[row.Invoice] = row.Cents
	}

	wanted := make(map[string]bool, len(payment.InvoiceIDs))
	for _, id := range payment.InvoiceIDs {
		wanted[id] = true
	}
	var apps []ReceiptApplicationInput
	remaining := payment.Amount
	for _, invoice := range invoices {
		if remaining <= 0 {
			break
		}
		if !wanted[invoice.Id] || effectiveBillCurrency(company, invoice) != payment.Currency {
			continue
		}
		paid := max(invoice.GetInt64("amount_paid_cents"), livePaid[invoice.Id])
		open := invoice.GetInt64("total_cents") - invoice.GetInt64("reconciled_cents") - paid
		amount := min(remaining, open)
		if amount > 0 {
			apps = append(apps, ReceiptApplicationInput{InvoiceID: invoice.GetInt64("public_id"), AmountCents: Cents(amount)})
			remaining -= amount
		}
	}
	return apps, nil
}
