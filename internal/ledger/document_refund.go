package ledger

import (
	"context"
	"fmt"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
)

// CustomerRefundInput pays customer credit back to the customer.
// Method is "card" (a posted negative receipt) or "cheque" (a draft cheque).
// Source is a posted credit memo or a posted positive receipt. FromInvoiceID
// links the refund to the invoice it was issued from and does not change that
// invoice. Mirrors App\Actions\Sales\RecordCustomerRefund and
// tests/Feature/Api/V1/RefundInvoiceTest.php plus
// tests/Feature/Accounting/CreditMemoRefundTest.php.
type CustomerRefundInput struct {
	Method             string
	AmountCents        int64
	RefundDate         string
	DepositToAccountID int64
	BankAccountID      int64
	ChequeNo           string
	PaymentMethodID    int64
	Reference          string
	ReceiptNo          string
	Memo               string
	CreditMemoID       int64
	RefundedReceiptID  int64
	FromInvoiceID      int64
}

// CustomerRefundResult is the created card receipt or draft cheque.
type CustomerRefundResult struct {
	Kind     string
	Receipt  CustomerReceiptResult
	ChequeID int64
	ChequeNo string
}

// RefundCustomerCredit records one card or cheque refund inside a single
// transaction. The source's remaining credit is read after the write lock of
// that transaction, so a second refund of the same credit cannot both succeed.
func (s *Service) RefundCustomerCredit(ctx context.Context, actor *access.Principal, companyID string, input CustomerRefundInput) (CustomerRefundResult, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return CustomerRefundResult{}, access.ErrInvalidActor
	}
	method := strings.TrimSpace(input.Method)
	if method != "card" && method != "cheque" {
		return CustomerRefundResult{}, fmt.Errorf("%w: Choose to refund by cheque or by credit card.", ErrInvalidDocument)
	}
	if input.AmountCents <= 0 {
		return CustomerRefundResult{}, fmt.Errorf("%w: Refund amount must be greater than zero.", ErrInvalidDocument)
	}
	refundDate, err := ParseDateOnly(strings.TrimSpace(input.RefundDate))
	if err != nil {
		return CustomerRefundResult{}, fmt.Errorf("%w: Enter a valid refund date.", ErrInvalidDocument)
	}
	if input.CreditMemoID > 0 && input.RefundedReceiptID > 0 {
		return CustomerRefundResult{}, fmt.Errorf("%w: a refund has one source", ErrInvalidDocument)
	}
	if input.CreditMemoID < 1 && input.RefundedReceiptID < 1 {
		return CustomerRefundResult{}, fmt.Errorf("%w: refunded_receipt_id is required", ErrInvalidDocument)
	}

	var out CustomerRefundResult
	txErr := s.app.RunInTransaction(func(txApp core.App) error {
		authOpts := receiptAuthOptions
		if input.CreditMemoID > 0 {
			authOpts = creditMemoAuthOptions
		}
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, authOpts)
		if err != nil && input.FromInvoiceID > 0 && input.CreditMemoID == 0 {
			tenant, err = s.authorizer.AuthorizeInTx(txApp, actor, companyID, salesARAuthOptions)
		}
		if err != nil {
			return err
		}
		if err := enforceCompanyLockDate(tenant.Company, refundDate); err != nil {
			return err
		}
		var sourceContact string
		var sourceColumn string
		var sourceID string
		var currency string
		var remaining int64
		var defaultMemo string
		if input.CreditMemoID > 0 {
			memo, err := findCompanyRecordByPublicID(txApp, CollectionCreditMemos, tenant.Company.Id, input.CreditMemoID)
			if err != nil {
				return err
			}
			if memo.GetString("status") != "posted" {
				return fmt.Errorf("%w: Only a posted credit memo can be refunded.", ErrDocumentConflict)
			}
			refunded, err := refundedCentsFor(txApp, tenant.Company.Id, "credit_memo", memo.Id)
			if err != nil {
				return err
			}
			remaining = int64(memo.GetFloat("total_cents")) - refunded
			if remaining < 0 {
				remaining = 0
			}
			sourceContact = memo.GetString("contact")
			sourceColumn = "credit_memo"
			sourceID = memo.Id
			currency = effectiveBillCurrency(tenant.Company, memo)
			defaultMemo = "Refund of credit memo " + memo.GetString("credit_memo_no")
		} else {
			payment, err := findCompanyRecordByPublicID(txApp, CollectionCustomerReceipts, tenant.Company.Id, input.RefundedReceiptID)
			if err != nil {
				return err
			}
			if payment.GetString("status") != "posted" {
				return fmt.Errorf("%w: Only a posted payment can be refunded.", ErrInvalidDocument)
			}
			if strings.TrimSpace(payment.GetString("credit_memo")) != "" || strings.TrimSpace(payment.GetString("refunded_receipt")) != "" || int64(payment.GetFloat("amount_cents")) <= 0 {
				return fmt.Errorf("%w: A refund can't itself be refunded.", ErrInvalidDocument)
			}
			paidOn := payment.GetString("receipt_date")
			if string(refundDate) < paidOn {
				return fmt.Errorf("%w: A refund can't be dated before the payment it refunds (%s).", ErrInvalidDocument, paidOn)
			}
			applied, err := receiptAppliedCents(txApp, tenant.Company.Id, payment.Id)
			if err != nil {
				return err
			}
			refunded, err := refundedCentsFor(txApp, tenant.Company.Id, "refunded_receipt", payment.Id)
			if err != nil {
				return err
			}
			remaining = int64(payment.GetFloat("amount_cents")) - applied - refunded
			if remaining < 0 {
				remaining = 0
			}
			sourceContact = payment.GetString("contact")
			sourceColumn = "refunded_receipt"
			sourceID = payment.Id
			currency = effectiveBillCurrency(tenant.Company, payment)
			defaultMemo = "Refund of receipt " + payment.GetString("receipt_no")
		}
		if input.AmountCents > remaining {
			return fmt.Errorf("%w: Refund cannot exceed the remaining %s.", ErrInvalidDocument, formatCentsDecimal(remaining))
		}
		var fromInvoice string
		if input.FromInvoiceID > 0 {
			invoice, err := findCompanyRecordByPublicID(txApp, CollectionInvoices, tenant.Company.Id, input.FromInvoiceID)
			if err != nil {
				return fmt.Errorf("%w: from_invoice_id was not found", ErrInvalidDocument)
			}
			if effectiveBillCurrency(tenant.Company, invoice) != currency {
				return fmt.Errorf("%w: Refund source and invoice currency must match.", ErrInvalidDocument)
			}
			if invoice.GetString("contact") != sourceContact {
				return fmt.Errorf("%w: That payment belongs to a different customer than this invoice.", ErrInvalidDocument)
			}
			status := invoice.GetString("status")
			if status != "posted" && status != "partial" && status != "paid" {
				return fmt.Errorf("%w: Only a posted invoice can issue a refund.", ErrDocumentConflict)
			}
			fromInvoice = invoice.Id
		}
		memo := strings.TrimSpace(input.Memo)
		if memo == "" {
			memo = defaultMemo
		}
		if method == "cheque" {
			chequeID, chequeNo, err := createRefundChequeInTx(txApp, tenant, sourceContact, sourceColumn, sourceID, fromInvoice, currency, input, refundDate, memo)
			if err != nil {
				return err
			}
			out = CustomerRefundResult{Kind: "cheque", ChequeID: chequeID, ChequeNo: chequeNo}
			return nil
		}
		receipt, err := createCardRefundInTx(ctx, txApp, tenant, sourceContact, sourceColumn, sourceID, fromInvoice, currency, input, refundDate, memo)
		if err != nil {
			return err
		}
		out = CustomerRefundResult{Kind: "card", Receipt: receipt}
		return nil
	})
	if txErr != nil {
		return CustomerRefundResult{}, txErr
	}
	return out, nil
}

func createCardRefundInTx(
	ctx context.Context,
	txApp core.App,
	tenant *access.AuthorizedTenant,
	contactID, sourceColumn, sourceID, fromInvoice, currency string,
	input CustomerRefundInput,
	refundDate DateOnly,
	memo string,
) (CustomerReceiptResult, error) {
	deposit, err := findCompanyAccount(txApp, tenant.Company.Id, input.DepositToAccountID)
	if err != nil || deposit == nil || !deposit.GetBool("is_active") {
		return CustomerReceiptResult{}, fmt.Errorf("%w: Select an account to refund from.", ErrInvalidDocument)
	}
	subtype := deposit.GetString("subtype")
	if subtype != "undeposited_funds" && subtype != "bank" {
		return CustomerReceiptResult{}, fmt.Errorf("%w: Select an account to refund from.", ErrInvalidDocument)
	}
	home := normalizedCompanyHomeCurrency(tenant.Company)
	if accountCurrency := effectiveAccountCurrency(tenant.Company, deposit); accountCurrency != home && accountCurrency != currency {
		return CustomerReceiptResult{}, fmt.Errorf("%w: Select an account in %s or %s to refund from.", ErrInvalidDocument, currency, home)
	}
	col, err := txApp.FindCollectionByNameOrId(CollectionCustomerReceipts)
	if err != nil {
		return CustomerReceiptResult{}, err
	}
	pubID, err := NextSequence(txApp, "customer_receipts.public_id")
	if err != nil {
		return CustomerReceiptResult{}, err
	}
	recNo := strings.TrimSpace(input.ReceiptNo)
	if recNo == "" {
		seq, err := NextSequence(txApp, "company:"+tenant.Company.Id+":receipt_no")
		if err != nil {
			return CustomerReceiptResult{}, err
		}
		recNo = fmt.Sprintf("REC-%06d", seq)
	}
	rec := core.NewRecord(col)
	rec.Set("public_id", pubID)
	rec.Set("company", tenant.Company.Id)
	rec.Set("contact", contactID)
	rec.Set("receipt_no", recNo)
	rec.Set("receipt_date", string(refundDate))
	rec.Set("deposit_to_account", deposit.Id)
	rec.Set("reference", strings.TrimSpace(input.Reference))
	rec.Set("amount_cents", -input.AmountCents)
	if currency != home {
		rec.Set("currency_code", currency)
	}
	rec.Set("memo", memo)
	rec.Set("status", "draft")
	rec.Set(sourceColumn, sourceID)
	if fromInvoice != "" {
		rec.Set("from_invoice", fromInvoice)
	}
	if err := assignPaymentMethod(txApp, tenant.Company.Id, rec, input.PaymentMethodID); err != nil {
		return CustomerReceiptResult{}, err
	}
	if err := saveObservedDraft(txApp, tenant, rec, "customer_receipt"); err != nil {
		if isUniqueConstraintError(err) {
			return CustomerReceiptResult{}, fmt.Errorf("%w: receipt_no %q already exists", ErrDocumentConflict, recNo)
		}
		return CustomerReceiptResult{}, err
	}
	book, err := loadAccountBook(ctx, txApp, tenant.Company.Id)
	if err != nil {
		return CustomerReceiptResult{}, err
	}
	jLines, err := salesReceiptPosting(txApp, tenant.Company, book, rec, refundDate)
	if err != nil {
		return CustomerReceiptResult{}, err
	}
	nowUTC := time.Now().UTC()
	jeRec, journalPublicID, err := postSubledgerJournalInTx(txApp, tenant, refundDate, "Customer Receipt "+recNo, "customer_receipt", rec.Id, jLines, nowUTC)
	if err != nil {
		return CustomerReceiptResult{}, err
	}
	rec.Set("status", "posted")
	rec.Set("journal_entry", jeRec.Id)
	rec.Set("posted_at", nowUTC)
	if tenant.Principal.Kind == access.ActorStaff {
		rec.Set("posted_by_user", tenant.Principal.ActorID)
	}
	if err := txApp.Save(rec); err != nil {
		return CustomerReceiptResult{}, err
	}
	if err := writeSubledgerJournalPosted(txApp, tenant, nowUTC, jeRec); err != nil {
		return CustomerReceiptResult{}, err
	}
	if err := writeDocumentAuditRow(txApp, tenant, nowUTC, "customer_receipt.posted", "customer_receipt", rec.Id, map[string]any{
		"journal_id":   journalPublicID,
		"receipt_no":   recNo,
		"amount_cents": -input.AmountCents,
		"refund":       true,
	}); err != nil {
		return CustomerReceiptResult{}, err
	}
	return loadCustomerReceiptResultInTx(txApp, tenant.Company.Id, rec)
}

func createRefundChequeInTx(
	txApp core.App,
	tenant *access.AuthorizedTenant,
	contactID, sourceColumn, sourceID, fromInvoice, currency string,
	input CustomerRefundInput,
	refundDate DateOnly,
	memo string,
) (int64, string, error) {
	bank, err := findCompanyAccount(txApp, tenant.Company.Id, input.BankAccountID)
	if err != nil || bank == nil || bank.GetString("subtype") != "bank" || !bank.GetBool("is_active") {
		return 0, "", fmt.Errorf("%w: Select a bank account.", ErrInvalidDocument)
	}
	if effectiveAccountCurrency(tenant.Company, bank) != currency {
		return 0, "", fmt.Errorf("%w: Refund from a bank account in %s.", ErrInvalidDocument, currency)
	}
	book, err := loadAccountBook(context.Background(), txApp, tenant.Company.Id)
	if err != nil {
		return 0, "", err
	}
	arAcc, err := resolveReceivableControl(txApp, tenant.Company, book, currency)
	if err != nil {
		return 0, "", err
	}
	col, err := txApp.FindCollectionByNameOrId(CollectionCheques)
	if err != nil {
		return 0, "", err
	}
	pubID, err := NextSequence(txApp, "cheques.public_id")
	if err != nil {
		return 0, "", err
	}
	chqNo := strings.TrimSpace(input.ChequeNo)
	if chqNo == "" {
		chqNo, err = NextChequeNumber(txApp, tenant.Company.Id, bank.Id)
		if err != nil {
			return 0, "", err
		}
	}
	contact, err := txApp.FindFirstRecordByFilter(CollectionContacts,
		"company = {:company} && id = {:contact} && deleted_at = ''",
		dbx.Params{"company": tenant.Company.Id, "contact": contactID})
	if err != nil {
		return 0, "", err
	}
	rec := core.NewRecord(col)
	rec.Set("public_id", pubID)
	rec.Set("company", tenant.Company.Id)
	rec.Set("bank_account", bank.Id)
	rec.Set("cheque_no", chqNo)
	rec.Set("cheque_date", string(refundDate))
	rec.Set("payee_contact", contactID)
	rec.Set("payee_name", contact.GetString("display_name"))
	applyChequePayeeAddress(rec, V1ChequeAddress{}, contact)
	rec.Set("amount_cents", input.AmountCents)
	rec.Set("memo", memo)
	rec.Set("status", "draft")
	rec.Set(sourceColumn, sourceID)
	if fromInvoice != "" {
		rec.Set("from_invoice", fromInvoice)
	}
	if err := saveObservedDraft(txApp, tenant, rec, "cheque"); err != nil {
		return 0, "", err
	}
	lineCol, err := txApp.FindCollectionByNameOrId(CollectionChequeLines)
	if err != nil {
		return 0, "", err
	}
	linePub, err := NextSequence(txApp, "cheque_lines.public_id")
	if err != nil {
		return 0, "", err
	}
	line := core.NewRecord(lineCol)
	line.Set("public_id", linePub)
	line.Set("company", tenant.Company.Id)
	line.Set("cheque", rec.Id)
	line.Set("account", arAcc.Id)
	line.Set("contact", contactID)
	line.Set("description", memo)
	line.Set("amount_cents", input.AmountCents)
	line.Set("tax_cents", 0)
	if err := txApp.Save(line); err != nil {
		return 0, "", err
	}
	return pubID, chqNo, nil
}

// repostPostedBillInTx rewrites a posted bill's journal after its lines change.
// Payments are left in place and the status is recomputed against the new total.
func repostPostedBillInTx(ctx context.Context, txApp core.App, tenant *access.AuthorizedTenant, bill *core.Record) error {
	journalID := strings.TrimSpace(bill.GetString("journal_entry"))
	if journalID == "" {
		return nil
	}
	if bill.GetString("status") == "voided" {
		return fmt.Errorf("%w: a voided bill cannot be edited", ErrDocumentConflict)
	}
	billDate, err := ParseDateOnly(bill.GetString("bill_date"))
	if err != nil {
		return fmt.Errorf("%w: invalid bill_date", ErrInvalidDocument)
	}
	book, err := loadAccountBook(ctx, txApp, tenant.Company.Id)
	if err != nil {
		return err
	}
	lineRecs, err := loadDocLineRecords(txApp, tenant.Company.Id, CollectionBillLines, "bill", bill.Id)
	if err != nil {
		return err
	}
	plan, err := buildBillPostingPlanInTx(txApp, tenant.Company, book, bill, billDate, lineRecs)
	if err != nil {
		return err
	}
	before, err := journalAuditSnapshot(txApp, tenant.Company.Id, journalID)
	if err != nil {
		return err
	}
	if err := reverseBillStockInTx(txApp, tenant.Company, bill); err != nil {
		return err
	}
	if err := repostSubledgerJournal(txApp, tenant, journalID, billDate, "Bill "+bill.GetString("bill_no"), plan.jLines, documentTaxCodeIDs(lineRecs)); err != nil {
		return err
	}
	if err := stampBillJournalFXInTx(txApp, tenant.Company.Id, journalID, plan); err != nil {
		return err
	}
	if err := billStockReceiptsInTx(txApp, tenant.Company, book, bill, lineRecs, plan, journalID); err != nil {
		return err
	}
	if plan.isForeign {
		bill.Set("currency_code", plan.currencyCode)
		bill.Set("fx_rate", plan.fxRate)
		bill.Set("has_home_total_cents", true)
		bill.Set("home_total_cents", int64(plan.controlHome))
	}
	updateSettlementStatus(bill)
	if err := txApp.Save(bill); err != nil {
		return err
	}
	after, err := journalAuditSnapshot(txApp, tenant.Company.Id, journalID)
	if err != nil {
		return err
	}
	return writeDocumentAuditRow(txApp, tenant, time.Now().UTC(), "bill.reposted", "bill", bill.Id, map[string]any{
		"journal_before": before,
		"journal_after":  after,
		"bill_no":        bill.GetString("bill_no"),
		"total_cents":    bill.GetInt64("total_cents"),
	})
}

// repostPostedBillPaymentInTx rewrites a posted payment journal from the
// applications currently stored and recomputes each touched bill from the live
// application ledger. It does not add the application on top of amount_paid.
func repostPostedBillPaymentInTx(ctx context.Context, txApp core.App, tenant *access.AuthorizedTenant, rec *core.Record, alsoBills []string) error {
	journalID := strings.TrimSpace(rec.GetString("journal_entry"))
	if journalID == "" {
		return nil
	}
	if rec.GetString("status") == "voided" {
		return fmt.Errorf("%w: a voided payment cannot be edited", ErrDocumentConflict)
	}
	payDate, err := ParseDateOnly(rec.GetString("payment_date"))
	if err != nil {
		return fmt.Errorf("%w: invalid payment_date", ErrInvalidDocument)
	}
	amount := int64(rec.GetFloat("amount_cents"))
	if amount <= 0 {
		return fmt.Errorf("%w: payment amount must be positive", ErrInvalidDocument)
	}
	book, err := loadAccountBook(ctx, txApp, tenant.Company.Id)
	if err != nil {
		return err
	}
	contact, err := txApp.FindRecordById(CollectionContacts, rec.GetString("contact"))
	if err != nil {
		return err
	}
	paidFrom, err := txApp.FindRecordById(CollectionAccounts, rec.GetString("paid_from_account"))
	if err != nil {
		return err
	}
	payType := normalizedBillType(rec.GetString("payment_type"))
	home := normalizedCompanyHomeCurrency(tenant.Company)
	rawPay := strings.ToUpper(strings.TrimSpace(rec.GetString("currency_code")))
	isForeign := rawPay != "" && rawPay != home
	apps, err := txApp.FindRecordsByFilter(
		CollectionBillPaymentApplications,
		"company = {:company} && bill_payment = {:pay}",
		"public_id",
		0,
		0,
		dbx.Params{"company": tenant.Company.Id, "pay": rec.Id},
	)
	if err != nil {
		return err
	}
	var applied int64
	resolved := make([]billPaymentResolvedApp, 0, len(apps))
	billIDs := append([]string{}, alsoBills...)
	for _, appRec := range apps {
		amt := int64(appRec.GetFloat("amount_cents"))
		applied += amt
		billRec, err := txApp.FindRecordById(CollectionBills, appRec.GetString("bill"))
		if err != nil {
			return err
		}
		if isRecordSoftDeleted(billRec) {
			return ErrDocumentNotFound
		}
		billIDs = append(billIDs, billRec.Id)
		fx := ""
		if isForeign {
			fx, err = validateForeignBillForPayment(txApp, tenant.Company, billRec, rawPay)
			if err != nil {
				return err
			}
		}
		resolved = append(resolved, billPaymentResolvedApp{
			billRec:     billRec,
			billPubID:   int64(billRec.GetFloat("public_id")),
			amountCents: Cents(amt),
			billFXRate:  fx,
			total:       int64(billRec.GetFloat("total_cents")),
		})
	}
	if applied > amount {
		return fmt.Errorf("%w: bill payment applications exceed payment amount", ErrInvalidDocument)
	}
	plan, err := buildBillPaymentPostingPlanInTx(txApp, tenant.Company, book, rec, contact, paidFrom, payType, payDate, Cents(amount), resolved)
	if err != nil {
		return err
	}
	before, err := journalAuditSnapshot(txApp, tenant.Company.Id, journalID)
	if err != nil {
		return err
	}
	if err := repostSubledgerJournal(txApp, tenant, journalID, payDate, plan.entryMemo, plan.jLines, nil); err != nil {
		return err
	}
	created, err := loadJournalLines(txApp, tenant.Company.Id, journalID)
	if err != nil {
		return err
	}
	if err := stampBillPaymentJournalFXInTx(txApp, created, plan); err != nil {
		return err
	}
	if plan.isForeign {
		rec.Set("currency_code", plan.currencyCode)
		rec.Set("fx_rate", plan.fxRate)
		rec.Set("has_home_amount_cents", true)
		rec.Set("home_amount_cents", int64(plan.bankHome))
	}
	rec.Set("status", "posted")
	if err := txApp.Save(rec); err != nil {
		return err
	}
	if err := recomputeTouchedBills(txApp, tenant.Company.Id, billIDs); err != nil {
		return err
	}
	after, err := journalAuditSnapshot(txApp, tenant.Company.Id, journalID)
	if err != nil {
		return err
	}
	return writeDocumentAuditRow(txApp, tenant, time.Now().UTC(), "bill_payment.reposted", "bill_payment", rec.Id, map[string]any{
		"journal_before": before,
		"journal_after":  after,
		"payment_no":     rec.GetString("payment_no"),
		"amount_cents":   amount,
	})
}

func paymentAppliedToBill(txApp core.App, paymentID, billID string) (int64, error) {
	var own int64
	err := txApp.DB().NewQuery(`
		SELECT COALESCE(SUM(amount_cents), 0)
		FROM ` + CollectionBillPaymentApplications + `
		WHERE bill_payment = {:pay} AND bill = {:bill}
	`).Bind(dbx.Params{"pay": paymentID, "bill": billID}).Row(&own)
	return own, err
}
