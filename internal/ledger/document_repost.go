package ledger

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
)

// repostSubledgerJournal rewrites an existing source journal in place.
// The entry number and id stay put. Lock date is checked on the original
// entry date and the new document date, a completed reconciliation blocks
// the rewrite, and a filed return blocks it when a journal or document line
// carries a tax code for that agency. Mirrors InvoicePoster::repost and the
// same shape on credit memos, receipts, bills, and bill payments.
func repostSubledgerJournal(
	txApp core.App,
	tenant *access.AuthorizedTenant,
	journalID string,
	newDate DateOnly,
	memo string,
	lines []subledgerJournalLine,
	extraTaxCodeIDs []string,
) error {
	entry, err := txApp.FindRecordById(CollectionJournalEntries, journalID)
	if err != nil {
		return fmt.Errorf("load journal %s to repost: %w", journalID, err)
	}
	oldDate, err := ParseDateOnly(entry.GetString("entry_date"))
	if err != nil {
		return err
	}
	existing, err := loadJournalLines(txApp, tenant.Company.Id, entry.Id)
	if err != nil {
		return err
	}
	codeIDs := append([]string{}, extraTaxCodeIDs...)
	for _, line := range existing {
		if id := strings.TrimSpace(line.GetString("tax_code")); id != "" {
			codeIDs = append(codeIDs, id)
		}
		if agency := line.GetString("tax_agency"); agency != "" {
			for _, date := range []DateOnly{oldDate, newDate} {
				covered, err := filedReturnCoversDate(txApp, tenant.Company.Id, agency, string(date))
				if err != nil {
					return err
				}
				if covered {
					return ErrTaxPeriodFiled
				}
			}
		}
	}
	for _, date := range []DateOnly{oldDate, newDate} {
		if err := ensureTaxCodeRecordsOpen(txApp, tenant.Company.Id, codeIDs, string(date)); err != nil {
			return err
		}
	}
	return rebuildSubledgerJournalInTx(txApp, tenant, journalID, newDate, memo, lines)
}

func ensureTaxCodeRecordsOpen(txApp core.App, companyID string, codeIDs []string, entryDate string) error {
	seenAgency := map[string]struct{}{}
	seenCode := map[string]struct{}{}
	for _, codeID := range codeIDs {
		codeID = strings.TrimSpace(codeID)
		if codeID == "" {
			continue
		}
		if _, ok := seenCode[codeID]; ok {
			continue
		}
		seenCode[codeID] = struct{}{}
		code, err := txApp.FindRecordById(CollectionTaxCodes, codeID)
		if err != nil || code.GetString("company") != companyID {
			continue
		}
		agencyID := strings.TrimSpace(code.GetString("tax_agency"))
		if agencyID == "" {
			continue
		}
		if _, ok := seenAgency[agencyID]; ok {
			continue
		}
		seenAgency[agencyID] = struct{}{}
		covered, err := filedReturnCoversDate(txApp, companyID, agencyID, entryDate)
		if err != nil {
			return err
		}
		if covered {
			return ErrTaxPeriodFiled
		}
	}
	return nil
}

func documentTaxCodeIDs(lines []*core.Record) []string {
	ids := make([]string, 0, len(lines)*2)
	for _, line := range lines {
		for _, field := range []string{"tax_code", "secondary_tax_code"} {
			if id := strings.TrimSpace(line.GetString(field)); id != "" {
				ids = append(ids, id)
			}
		}
	}
	return ids
}

func addDays(date DateOnly, days int) (DateOnly, error) {
	parsed, err := time.Parse(time.DateOnly, string(date))
	if err != nil {
		return "", err
	}
	return DateOnly(parsed.AddDate(0, 0, days).Format(time.DateOnly)), nil
}

// dueDateFromTerms mirrors PaymentTerm::dueDateFrom. An explicit due date wins.
// Otherwise the term's day count is added to the document date. No term keeps
// the document date.
func dueDateFromTerms(txApp core.App, companyID string, termsPublicID int64, docDate DateOnly, explicitDue string) (DateOnly, string, error) {
	explicit := strings.TrimSpace(explicitDue)
	if explicit != "" {
		due, err := ParseDateOnly(explicit)
		if err != nil || string(due) < string(docDate) {
			return "", "", fmt.Errorf("%w: due_date must be on or after the document date", ErrInvalidDocument)
		}
		termID, err := optionalTermsRecordID(txApp, companyID, termsPublicID)
		if err != nil {
			return "", "", err
		}
		return due, termID, nil
	}
	if termsPublicID == 0 {
		return docDate, "", nil
	}
	term, err := findCompanyRecordByPublicID(txApp, "payment_terms", companyID, termsPublicID)
	if err != nil {
		return "", "", fmt.Errorf("%w: terms_id %d was not found", ErrInvalidDocument, termsPublicID)
	}
	days := term.GetInt("days")
	due, err := addDays(docDate, days)
	if err != nil {
		return "", "", err
	}
	return due, term.Id, nil
}

func optionalTermsRecordID(txApp core.App, companyID string, publicID int64) (string, error) {
	if publicID == 0 {
		return "", nil
	}
	term, err := findCompanyRecordByPublicID(txApp, "payment_terms", companyID, publicID)
	if err != nil {
		return "", fmt.Errorf("%w: terms_id %d was not found", ErrInvalidDocument, publicID)
	}
	return term.Id, nil
}

func resolveSalesRepID(txApp core.App, companyID string, publicID int64) (string, error) {
	if publicID == 0 {
		return "", nil
	}
	rec, err := findCompanyContactByPublicID(txApp, companyID, publicID)
	if err != nil {
		return "", fmt.Errorf("%w: sales_rep_id %d was not found", ErrInvalidDocument, publicID)
	}
	if !rec.GetBool("is_employee") {
		return "", fmt.Errorf("%w: sales_rep_id must be an employee", ErrInvalidDocument)
	}
	return rec.Id, nil
}

func resolveItemRecordID(txApp core.App, companyID string, publicID int64) (string, error) {
	if publicID == 0 {
		return "", nil
	}
	rec, err := findCompanyRecordByPublicID(txApp, CollectionItems, companyID, publicID)
	if err != nil || isRecordSoftDeleted(rec) {
		return "", fmt.Errorf("%w: item_id %d was not found", ErrInvalidDocument, publicID)
	}
	return rec.Id, nil
}

func resolveTaxCodeRecord(txApp core.App, companyID string, publicID int64) (*core.Record, error) {
	if publicID == 0 {
		return nil, nil
	}
	rec, err := findCompanyRecordByPublicID(txApp, CollectionTaxCodes, companyID, publicID)
	if err != nil {
		return nil, fmt.Errorf("%w: tax_code_id %d was not found", ErrInvalidDocument, publicID)
	}
	return rec, nil
}

func liveInvoiceAppliedCents(txApp core.App, companyID, invoiceID string) (int64, error) {
	var paid int64
	err := txApp.DB().NewQuery(`
		SELECT COALESCE(SUM(ra.amount_cents), 0)
		FROM ` + CollectionReceiptApplications + ` ra
		INNER JOIN ` + CollectionCustomerReceipts + ` cr ON cr.id = ra.customer_receipt
		WHERE ra.company = {:company}
		  AND ra.invoice = {:inv}
		  AND cr.status = 'posted'
		  AND (cr.deleted_at = '' OR cr.deleted_at IS NULL)
	`).Bind(dbx.Params{"company": companyID, "inv": invoiceID}).Row(&paid)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return 0, err
	}
	return paid, nil
}

// salesDiscountsAccountInTx finds the "Sales Discounts" contra-revenue account
// Laravel's InvoicePoster uses, creating it at the first free 49xx code when the
// company does not have one yet. The created record joins the in-memory book so
// the posting can reference it in the same transaction.
func salesDiscountsAccountInTx(txApp core.App, book *accountBook, companyID string) (*core.Record, error) {
	for _, rec := range book.byID {
		if rec.GetString("company") == companyID && rec.GetString("name") == "Sales Discounts" && rec.GetString("subtype") == "income" {
			return rec, nil
		}
	}
	col, err := txApp.FindCollectionByNameOrId(CollectionAccounts)
	if err != nil {
		return nil, err
	}
	code := ""
	for candidate := 4990; candidate <= 4999; candidate++ {
		value := fmt.Sprintf("%d", candidate)
		if book.byCode[value] == nil {
			code = value
			break
		}
	}
	if code == "" {
		return nil, fmt.Errorf("%w: no free account code for Sales Discounts", ErrInvalidDocument)
	}
	publicID, err := NextSequence(txApp, SequenceScopePublicAccounts)
	if err != nil {
		return nil, err
	}
	rec := core.NewRecord(col)
	rec.Set("public_id", publicID)
	rec.Set("company", companyID)
	rec.Set("code", code)
	rec.Set("name", "Sales Discounts")
	rec.Set("type", "income")
	rec.Set("subtype", "income")
	rec.Set("normal_balance", "credit")
	rec.Set("is_active", true)
	rec.Set("is_system", false)
	rec.Set("balance_cents", int64(0))
	if err := txApp.Save(rec); err != nil {
		return nil, fmt.Errorf("create Sales Discounts account: %w", err)
	}
	book.byID[rec.Id] = rec
	book.byCode[code] = rec
	return rec, nil
}

func invoiceJournalLines(txApp core.App, book *accountBook, inv *core.Record, lineRecs []*core.Record) ([]subledgerJournalLine, error) {
	arAcc := book.systemBySubtype("accounts_receivable")
	if arAcc == nil {
		return nil, fmt.Errorf("%w: %s", ErrInvalidDocument, msgMissingSystemAR)
	}
	totalCents := int64(inv.GetFloat("total_cents"))
	if totalCents <= 0 {
		return nil, fmt.Errorf("%w: invoice total must be positive", ErrInvalidDocument)
	}
	if len(lineRecs) == 0 {
		return nil, fmt.Errorf("%w: invoice has no lines", ErrInvalidDocument)
	}
	contactID := inv.GetString("contact")
	number := inv.GetString("invoice_no")
	jLines := make([]subledgerJournalLine, 0, len(lineRecs)+3)
	jLines = append(jLines, subledgerJournalLine{
		account: arAcc,
		debit:   totalCents,
		memo:    "Invoice " + number,
		contact: contactID,
	})
	if discount := inv.GetInt64("document_discount_cents"); discount > 0 {
		discountAcc, err := salesDiscountsAccountInTx(txApp, book, inv.GetString("company"))
		if err != nil {
			return nil, err
		}
		jLines = append(jLines, subledgerJournalLine{
			account: discountAcc,
			debit:   discount,
			memo:    "Sales discount",
		})
	}
	for _, lr := range lineRecs {
		sub := int64(lr.GetFloat("line_subtotal_cents"))
		if sub == 0 {
			continue
		}
		acc := book.byID[lr.GetString("account")]
		if acc == nil {
			return nil, fmt.Errorf("%w: invoice line account missing", ErrInvalidDocument)
		}
		if sub > 0 {
			jLines = append(jLines, subledgerJournalLine{account: acc, credit: sub, memo: lr.GetString("description"), class: lr.GetString("class"), location: lr.GetString("location")})
		} else {
			jLines = append(jLines, subledgerJournalLine{account: acc, debit: -sub, memo: lr.GetString("description"), class: lr.GetString("class"), location: lr.GetString("location")})
		}
	}
	taxLegs, err := salesTaxLegs(txApp, book, lineRecs, false)
	if err != nil {
		return nil, err
	}
	jLines = append(jLines, taxLegs...)
	return jLines, nil
}

func creditMemoJournalLines(txApp core.App, book *accountBook, cm *core.Record, lineRecs []*core.Record) ([]subledgerJournalLine, error) {
	arAcc := book.systemBySubtype("accounts_receivable")
	if arAcc == nil {
		return nil, fmt.Errorf("%w: %s", ErrInvalidDocument, msgMissingSystemAR)
	}
	totalCents := int64(cm.GetFloat("total_cents"))
	if totalCents <= 0 {
		return nil, ErrCreditMemoTotal
	}
	jLines := make([]subledgerJournalLine, 0, len(lineRecs)+2)
	for _, lr := range lineRecs {
		sub := int64(lr.GetFloat("line_subtotal_cents"))
		if sub == 0 {
			continue
		}
		acc := book.byID[lr.GetString("account")]
		if acc == nil {
			return nil, fmt.Errorf("%w: credit memo line account missing", ErrInvalidDocument)
		}
		if sub > 0 {
			jLines = append(jLines, subledgerJournalLine{account: acc, debit: sub, memo: lr.GetString("description"), class: lr.GetString("class"), location: lr.GetString("location")})
		} else {
			jLines = append(jLines, subledgerJournalLine{account: acc, credit: -sub, memo: lr.GetString("description"), class: lr.GetString("class"), location: lr.GetString("location")})
		}
	}
	taxLegs, err := salesTaxLegs(txApp, book, lineRecs, true)
	if err != nil {
		return nil, err
	}
	jLines = append(jLines, taxLegs...)
	jLines = append(jLines, subledgerJournalLine{
		account: arAcc,
		credit:  totalCents,
		memo:    "Credit Memo " + cm.GetString("credit_memo_no"),
		contact: cm.GetString("contact"),
	})
	return jLines, nil
}

func receiptJournalLines(amount int64, deposit, ar *core.Record, contactID, bankMemo, memo string) ([]subledgerJournalLine, error) {
	if amount == 0 {
		return nil, fmt.Errorf("%w: receipt amount cannot be zero", ErrInvalidDocument)
	}
	if deposit == nil || ar == nil {
		return nil, fmt.Errorf("%w: receipt deposit or receivable account is missing", ErrInvalidDocument)
	}
	mag := amount
	if mag < 0 {
		mag = -mag
	}
	// A positive receipt debits the deposit account and credits AR. A refund
	// receipt stores a negative amount and flips both sides.
	if amount > 0 {
		return []subledgerJournalLine{
			{account: deposit, debit: mag, memo: bankMemo},
			{account: ar, credit: mag, memo: memo, contact: contactID},
		}, nil
	}
	return []subledgerJournalLine{
		{account: deposit, credit: mag, memo: bankMemo},
		{account: ar, debit: mag, memo: memo, contact: contactID},
	}, nil
}

func loadDocLineRecords(txApp core.App, companyID, collection, parentField, parentID string) ([]*core.Record, error) {
	return txApp.FindRecordsByFilter(
		collection,
		"company = {:company} && "+parentField+" = {:parent}",
		"line_order,public_id",
		0,
		0,
		dbx.Params{"company": companyID, "parent": parentID},
	)
}

// repostInvoiceRecordInTx rewrites the invoice journal after the header and
// lines have been saved. Applications stay; the total may not fall below them.
// Mirrors tests/Feature/Api/V1/InvoiceLifecycleTest.php
// "reposts a posted invoice in place via update".
func repostInvoiceRecordInTx(ctx context.Context, txApp core.App, tenant *access.AuthorizedTenant, inv *core.Record) error {
	if inv.GetString("status") == "voided" {
		return fmt.Errorf("%w: a voided invoice cannot be edited", ErrDocumentConflict)
	}
	journalID := strings.TrimSpace(inv.GetString("journal_entry"))
	if journalID == "" {
		return fmt.Errorf("%w: invoice has not been posted", ErrDocumentConflict)
	}
	invDate, err := ParseDateOnly(inv.GetString("invoice_date"))
	if err != nil {
		return fmt.Errorf("%w: invalid invoice_date", ErrInvalidDocument)
	}
	applied, err := liveInvoiceAppliedCents(txApp, tenant.Company.Id, inv.Id)
	if err != nil {
		return err
	}
	total := int64(inv.GetFloat("total_cents"))
	if total < applied {
		return fmt.Errorf("%w: Receipts have already applied %s to this invoice, so its total can't go below that. Reduce the amount applied on the receipt first, or issue a credit memo to give the difference back.", ErrInvalidDocument, formatCentsDecimal(applied))
	}
	lineRecs, err := loadDocLineRecords(txApp, tenant.Company.Id, CollectionInvoiceLines, "invoice", inv.Id)
	if err != nil {
		return err
	}
	book, err := loadAccountBook(ctx, txApp, tenant.Company.Id)
	if err != nil {
		return err
	}
	jLines, err := invoiceJournalLines(txApp, book, inv, lineRecs)
	if err != nil {
		return err
	}
	jLines, err = convertSalesPosting(txApp, tenant.Company, book, inv, invDate, jLines, 0)
	if err != nil {
		return err
	}
	before, err := journalAuditSnapshot(txApp, tenant.Company.Id, journalID)
	if err != nil {
		return err
	}
	if err := reverseSaleStock(txApp, tenant.Company, "invoice", inv.Id, ""); err != nil {
		return err
	}
	stockLines, err := saleStockJournalLines(txApp, book, tenant.Company, invDate, "invoice", inv.Id, "Invoice "+inv.GetString("invoice_no"), lineRecs)
	if err != nil {
		return err
	}
	jLines = append(jLines, stockLines...)
	if err := attachStockMovementJournal(txApp, tenant.Company.Id, "invoice", inv.Id, journalID); err != nil {
		return err
	}
	if err := repostSubledgerJournal(txApp, tenant, journalID, invDate, "Invoice "+inv.GetString("invoice_no"), jLines, documentTaxCodeIDs(lineRecs)); err != nil {
		return err
	}
	inv.Set("amount_paid_cents", applied)
	updateSettlementStatus(inv)
	if err := txApp.Save(inv); err != nil {
		return fmt.Errorf("save reposted invoice: %w", err)
	}
	after, err := journalAuditSnapshot(txApp, tenant.Company.Id, journalID)
	if err != nil {
		return err
	}
	return writeDocumentAuditRow(txApp, tenant, time.Now().UTC(), "invoice.reposted", "invoice", inv.Id, map[string]any{
		"journal_before": before,
		"journal_after":  after,
		"invoice_no":     inv.GetString("invoice_no"),
		"total_cents":    total,
		"journal_id":     lookupRecordPublicID(txApp, CollectionJournalEntries, journalID),
	})
}

// repostCreditMemoRecordInTx mirrors CreditMemoPoster::repost and
// tests/Feature/Api/V1/RefundCreditMemoTest.php
// "rejects an update that takes a refunded credit memo below its refunds".
func repostCreditMemoRecordInTx(ctx context.Context, txApp core.App, tenant *access.AuthorizedTenant, cm *core.Record) error {
	if cm.GetString("status") == "voided" {
		return fmt.Errorf("%w: a voided credit memo cannot be edited", ErrDocumentConflict)
	}
	journalID := strings.TrimSpace(cm.GetString("journal_entry"))
	if journalID == "" {
		return fmt.Errorf("%w: credit memo has not been posted", ErrDocumentConflict)
	}
	cmDate, err := ParseDateOnly(cm.GetString("credit_memo_date"))
	if err != nil {
		return fmt.Errorf("%w: invalid credit_memo_date", ErrInvalidDocument)
	}
	refunded, err := refundedCentsFor(txApp, tenant.Company.Id, "credit_memo", cm.Id)
	if err != nil {
		return err
	}
	total := int64(cm.GetFloat("total_cents"))
	if total < refunded {
		return fmt.Errorf("%w: %s of this credit memo has already been refunded, so its total can't go below that. Remove the refund first if the credit needs to be smaller.", ErrInvalidDocument, formatCentsDecimal(refunded))
	}
	lineRecs, err := loadDocLineRecords(txApp, tenant.Company.Id, CollectionCreditMemoLines, "credit_memo", cm.Id)
	if err != nil {
		return err
	}
	book, err := loadAccountBook(ctx, txApp, tenant.Company.Id)
	if err != nil {
		return err
	}
	jLines, err := creditMemoJournalLines(txApp, book, cm, lineRecs)
	if err != nil {
		return err
	}
	jLines, err = convertSalesPosting(txApp, tenant.Company, book, cm, cmDate, jLines, len(jLines)-1)
	if err != nil {
		return err
	}
	before, err := journalAuditSnapshot(txApp, tenant.Company.Id, journalID)
	if err != nil {
		return err
	}
	if err := reverseSaleStock(txApp, tenant.Company, "credit_memo", cm.Id, ""); err != nil {
		return err
	}
	stockLines, err := saleStockJournalLines(txApp, book, tenant.Company, cmDate, "credit_memo", cm.Id, "Credit memo "+cm.GetString("credit_memo_no"), lineRecs)
	if err != nil {
		return err
	}
	jLines = append(jLines, stockLines...)
	if err := attachStockMovementJournal(txApp, tenant.Company.Id, "credit_memo", cm.Id, journalID); err != nil {
		return err
	}
	if err := repostSubledgerJournal(txApp, tenant, journalID, cmDate, "Credit Memo "+cm.GetString("credit_memo_no"), jLines, documentTaxCodeIDs(lineRecs)); err != nil {
		return err
	}
	cm.Set("status", "posted")
	if err := txApp.Save(cm); err != nil {
		return err
	}
	after, err := journalAuditSnapshot(txApp, tenant.Company.Id, journalID)
	if err != nil {
		return err
	}
	return writeDocumentAuditRow(txApp, tenant, time.Now().UTC(), "credit_memo.reposted", "credit_memo", cm.Id, map[string]any{
		"journal_before": before,
		"journal_after":  after,
		"credit_memo_no": cm.GetString("credit_memo_no"),
		"total_cents":    total,
	})
}

func creditMemoHasLiveRefunds(txApp core.App, companyID, memoID string) (bool, error) {
	refunded, err := refundedCentsFor(txApp, companyID, "credit_memo", memoID)
	if err != nil {
		return false, err
	}
	return refunded > 0, nil
}

func receiptHasLiveRefunds(txApp core.App, companyID, receiptID string) (bool, error) {
	refunded, err := refundedCentsFor(txApp, companyID, "refunded_receipt", receiptID)
	if err != nil {
		return false, err
	}
	return refunded > 0, nil
}

// refundedCentsFor is the positive cents already refunded by non-void cheques
// (drafts included) and card refunds. Card receipts store a negative amount,
// so the card sum is subtracted. Mirrors TracksCustomerRefunds::refundedCents.
func refundedCentsFor(txApp core.App, companyID, column, sourceID string) (int64, error) {
	if column != "credit_memo" && column != "refunded_receipt" {
		return 0, fmt.Errorf("%w: unsupported refund link", ErrInvalidDocument)
	}
	var byCheque int64
	err := txApp.DB().NewQuery(`
		SELECT COALESCE(SUM(amount_cents), 0)
		FROM cheques
		WHERE company = {:company}
		  AND ` + column + ` = {:source}
		  AND status != 'voided'
		  AND (deleted_at = '' OR deleted_at IS NULL)
	`).Bind(dbx.Params{"company": companyID, "source": sourceID}).Row(&byCheque)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return 0, err
	}
	var byCard int64
	err = txApp.DB().NewQuery(`
		SELECT COALESCE(SUM(amount_cents), 0)
		FROM customer_receipts
		WHERE company = {:company}
		  AND ` + column + ` = {:source}
		  AND status != 'voided'
		  AND (deleted_at = '' OR deleted_at IS NULL)
	`).Bind(dbx.Params{"company": companyID, "source": sourceID}).Row(&byCard)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return 0, err
	}
	return byCheque - byCard, nil
}

// RefundedCentsForReceipt returns the positive cents already refunded from a
// customer payment by non-void cheques and card refunds.
func RefundedCentsForReceipt(app core.App, companyID, receiptRecordID string) (int64, error) {
	return refundedCentsFor(app, companyID, "refunded_receipt", receiptRecordID)
}

// RefundedCentsForCreditMemo returns the positive cents already refunded from a
// posted credit memo.
func RefundedCentsForCreditMemo(app core.App, companyID, creditMemoRecordID string) (int64, error) {
	return refundedCentsFor(app, companyID, "credit_memo", creditMemoRecordID)
}

// Refund is the read projection of one card receipt or cheque refund linked to
// a source record.
type Refund struct {
	Kind        string `json:"kind"`
	ID          int64  `json:"id"`
	RecordID    string `json:"record_id,omitempty"`
	Number      string `json:"number"`
	Date        string `json:"date"`
	AmountCents int64  `json:"amount_cents"`
	Status      string `json:"status"`
}

// RefundsForReceipt lists the live refunds that spend a payment's credit.
func RefundsForReceipt(app core.App, companyID, receiptRecordID string) ([]Refund, error) {
	return collectRefunds(app, companyID, "refunded_receipt", receiptRecordID)
}

// RefundsForCreditMemo lists the live refunds that spend a credit memo.
func RefundsForCreditMemo(app core.App, companyID, memoRecordID string) ([]Refund, error) {
	return collectRefunds(app, companyID, "credit_memo", memoRecordID)
}

func collectRefunds(app core.App, companyID, column, sourceRecordID string) ([]Refund, error) {
	type row struct {
		ID          int64  `db:"public_id"`
		RecordID    string `db:"record_id"`
		Number      string `db:"number"`
		Date        string `db:"date"`
		AmountCents int64  `db:"amount_cents"`
		Status      string `db:"status"`
		Kind        string `db:"kind"`
	}
	var rows []row
	query := `
		SELECT public_id, id AS record_id, cheque_no AS number, cheque_date AS date,
		       amount_cents, status, 'cheque' AS kind
		FROM cheques
		WHERE company = {:company} AND ` + column + ` = {:source}
		  AND status != 'voided' AND (deleted_at = '' OR deleted_at IS NULL)
		UNION ALL
		SELECT public_id, id AS record_id, receipt_no AS number, receipt_date AS date,
		       -amount_cents AS amount_cents, status, 'card' AS kind
		FROM customer_receipts
		WHERE company = {:company} AND ` + column + ` = {:source}
		  AND status != 'voided' AND (deleted_at = '' OR deleted_at IS NULL)
		ORDER BY date, public_id`
	if err := app.DB().NewQuery(query).Bind(dbx.Params{"company": companyID, "source": sourceRecordID}).All(&rows); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return []Refund{}, nil
		}
		return nil, err
	}
	out := make([]Refund, 0, len(rows))
	for _, r := range rows {
		out = append(out, Refund{
			Kind: r.Kind, ID: r.ID, RecordID: r.RecordID, Number: r.Number,
			Date: r.Date, AmountCents: r.AmountCents, Status: r.Status,
		})
	}
	return out, nil
}

func receiptAppliedCents(txApp core.App, companyID, receiptID string) (int64, error) {
	var applied int64
	err := txApp.DB().NewQuery(`
		SELECT COALESCE(SUM(amount_cents), 0)
		FROM ` + CollectionReceiptApplications + `
		WHERE company = {:company} AND customer_receipt = {:rec}
	`).Bind(dbx.Params{"company": companyID, "rec": receiptID}).Row(&applied)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return 0, err
	}
	return applied, nil
}

func receiptApplicationInvoiceIDs(txApp core.App, companyID, receiptID string) ([]string, error) {
	recs, err := txApp.FindRecordsByFilter(
		CollectionReceiptApplications,
		"company = {:company} && customer_receipt = {:rec}",
		"public_id",
		0,
		0,
		dbx.Params{"company": companyID, "rec": receiptID},
	)
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(recs))
	for _, rec := range recs {
		ids = append(ids, rec.GetString("invoice"))
	}
	return ids, nil
}

// ensureReceiptEditCoversRefunds mirrors ReceiptPoster::ensureAmountCoversRefunds.
func ensureReceiptEditCoversRefunds(txApp core.App, companyID string, rec *core.Record, amount, applied int64) error {
	if strings.TrimSpace(rec.GetString("refunded_receipt")) != "" || strings.TrimSpace(rec.GetString("credit_memo")) != "" {
		return nil
	}
	refunded, err := refundedCentsFor(txApp, companyID, "refunded_receipt", rec.Id)
	if err != nil {
		return err
	}
	if refunded <= 0 {
		return nil
	}
	if amount-applied < refunded {
		return fmt.Errorf("%w: %s of this payment has been refunded to the customer, so it must keep at least that much unapplied. Remove the refund first if the payment needs to change.", ErrInvalidDocument, formatCentsDecimal(refunded))
	}
	return nil
}

// repostCustomerReceiptRecordInTx rewrites the receipt journal and recomputes
// every invoice the receipt applies to now or applied to before the edit.
func repostCustomerReceiptRecordInTx(ctx context.Context, txApp core.App, tenant *access.AuthorizedTenant, rec *core.Record, previousInvoiceIDs []string) error {
	if rec.GetString("status") == "voided" {
		return fmt.Errorf("%w: a voided receipt cannot be edited", ErrDocumentConflict)
	}
	if strings.TrimSpace(rec.GetString("credit_memo")) != "" || strings.TrimSpace(rec.GetString("refunded_receipt")) != "" {
		return fmt.Errorf("%w: A refund can't be edited.", ErrDocumentConflict)
	}
	journalID := strings.TrimSpace(rec.GetString("journal_entry"))
	if journalID == "" {
		return fmt.Errorf("%w: receipt has not been posted", ErrDocumentConflict)
	}
	recDate, err := ParseDateOnly(rec.GetString("receipt_date"))
	if err != nil {
		return fmt.Errorf("%w: invalid receipt_date", ErrInvalidDocument)
	}
	amount := int64(rec.GetFloat("amount_cents"))
	if amount <= 0 {
		return fmt.Errorf("%w: receipt amount must be positive", ErrInvalidDocument)
	}
	applied, err := receiptAppliedCents(txApp, tenant.Company.Id, rec.Id)
	if err != nil {
		return err
	}
	if applied > amount {
		return fmt.Errorf("%w: receipt applications exceed receipt amount", ErrInvalidDocument)
	}
	currentNow, err := receiptApplicationInvoiceIDs(txApp, tenant.Company.Id, rec.Id)
	if err != nil {
		return err
	}
	for _, invoiceID := range currentNow {
		invoice, err := txApp.FindRecordById(CollectionInvoices, invoiceID)
		if err != nil {
			return err
		}
		if isRecordSoftDeleted(invoice) {
			return ErrDocumentNotFound
		}
		live, err := liveInvoiceAppliedCents(txApp, tenant.Company.Id, invoiceID)
		if err != nil {
			return err
		}
		if live+invoice.GetInt64("reconciled_cents") > invoice.GetInt64("total_cents") {
			return fmt.Errorf("%w: application exceeds the remaining balance on invoice %s", ErrDocumentConflict, invoice.GetString("invoice_no"))
		}
	}
	if err := ensureReceiptEditCoversRefunds(txApp, tenant.Company.Id, rec, amount, applied); err != nil {
		return err
	}
	book, err := loadAccountBook(ctx, txApp, tenant.Company.Id)
	if err != nil {
		return err
	}
	memo := "Customer Receipt " + rec.GetString("receipt_no")
	jLines, err := salesReceiptPosting(txApp, tenant.Company, book, rec, recDate)
	if err != nil {
		return err
	}
	before, err := journalAuditSnapshot(txApp, tenant.Company.Id, journalID)
	if err != nil {
		return err
	}
	if err := repostSubledgerJournal(txApp, tenant, journalID, recDate, memo, jLines, nil); err != nil {
		return err
	}
	current, err := receiptApplicationInvoiceIDs(txApp, tenant.Company.Id, rec.Id)
	if err != nil {
		return err
	}
	seen := map[string]struct{}{}
	for _, id := range append(previousInvoiceIDs, current...) {
		if id == "" {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		if err := recomputeInvoicePaymentStateInTx(txApp, tenant.Company.Id, id); err != nil {
			return err
		}
	}
	rec.Set("status", "posted")
	if err := txApp.Save(rec); err != nil {
		return err
	}
	after, err := journalAuditSnapshot(txApp, tenant.Company.Id, journalID)
	if err != nil {
		return err
	}
	return writeDocumentAuditRow(txApp, tenant, time.Now().UTC(), "customer_receipt.reposted", "customer_receipt", rec.Id, map[string]any{
		"journal_before": before,
		"journal_after":  after,
		"receipt_no":     rec.GetString("receipt_no"),
		"amount_cents":   amount,
	})
}

func recomputeTouchedBills(txApp core.App, companyID string, billIDs []string) error {
	seen := map[string]struct{}{}
	for _, id := range billIDs {
		if id == "" {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		if err := recomputeBillPaymentStateInTx(txApp, companyID, id); err != nil {
			return err
		}
	}
	return nil
}

func billPaymentApplicationBillIDs(txApp core.App, companyID, paymentID string) ([]string, error) {
	recs, err := txApp.FindRecordsByFilter(
		CollectionBillPaymentApplications,
		"company = {:company} && bill_payment = {:pay}",
		"public_id",
		0,
		0,
		dbx.Params{"company": companyID, "pay": paymentID},
	)
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(recs))
	for _, rec := range recs {
		ids = append(ids, rec.GetString("bill"))
	}
	return ids, nil
}

// journalAuditSnapshot captures a journal entry and its lines for an audit
// payload, the way Laravel's posters record journal_before / journal_after on
// a repost (AccountingAuditRecorder::snapshotJournalEntry).
func journalAuditSnapshot(txApp core.App, companyID, journalID string) (map[string]any, error) {
	entry, err := txApp.FindRecordById(CollectionJournalEntries, journalID)
	if err != nil {
		return nil, fmt.Errorf("load journal %s for audit: %w", journalID, err)
	}
	lines, err := loadJournalLines(txApp, companyID, entry.Id)
	if err != nil {
		return nil, err
	}
	accounts, err := loadExistingLineAccountsByRecordID(txApp, companyID, lines, false)
	if err != nil {
		return nil, err
	}
	return snapshotJournalEntry(entry, lines, accounts), nil
}
