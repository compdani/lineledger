package ledger

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
)

const (
	IssuePaymentCacheMismatch IssueCode = "payment_cache_mismatch"
	IssuePaymentOverApplied   IssueCode = "payment_over_applied"
	IssueReceiptOverRefunded  IssueCode = "receipt_over_refunded"
	IssueControlAccountTax    IssueCode = "control_account_tax"
	IssueAuditHashChain       IssueCode = "audit_hash_chain_invalid"
)

// paymentCacheMismatch is one document whose cached paid amount disagrees with
// the live posted applications. Expected is capped at the document total, as
// Laravel's recompute helpers do.
type paymentCacheMismatch struct {
	Collection string
	ID         string
	PublicID   int64
	Number     string
	Status     string
	Total      int64
	Cached     int64
	Live       int64
}

func paymentCacheIssues(ctx context.Context, tx core.App, company string) ([]IntegrityIssue, error) {
	var issues []IntegrityIssue
	for _, domain := range []struct {
		collection, number, date, sourceTable, sourceField, linkTable, linkField string
	}{
		{"invoices", "invoice_no", "invoice_date", "customer_receipts", "customer_receipt", CollectionReceiptApplications, "invoice"},
		{"bills", "bill_no", "bill_date", "bill_payments", "bill_payment", CollectionBillPaymentApplications, "bill"},
	} {
		query := fmt.Sprintf(`
			SELECT d.id, d.public_id, d.%[2]s, d.status, d.total_cents, d.amount_paid_cents,
			       COALESCE((
			         SELECT SUM(CAST(a.amount_cents AS INTEGER))
			         FROM %[6]s a
			         JOIN %[4]s src ON src.id = a.%[5]s AND src.company = a.company
			         WHERE a.company = d.company AND a.%[7]s = d.id
			           AND src.status = 'posted' AND COALESCE(src.deleted_at, '') = ''
			       ), 0) AS live
			FROM %[1]s d
			WHERE d.company = {:company} AND COALESCE(d.deleted_at, '') = ''
			  AND d.status IN ('posted', 'partial', 'paid')
			ORDER BY d.public_id`, domain.collection, domain.number, domain.date, domain.sourceTable,
			domain.sourceField, domain.linkTable, domain.linkField)
		err := queryRows(ctx, tx, query, dbx.Params{"company": company}, func(rows *sql.Rows) error {
			var row paymentCacheMismatch
			if err := rows.Scan(&row.ID, &row.PublicID, &row.Number, &row.Status, &row.Total, &row.Cached, &row.Live); err != nil {
				return err
			}
			expected := int64(0)
			if row.Live > 0 {
				expected = row.Live
			}
			if expected > row.Total {
				expected = row.Total
			}
			record := RecordRef{Collection: domain.collection, ID: row.ID, PublicID: row.PublicID}
			if row.Live > row.Total {
				issues = append(issues, IntegrityIssue{
					Code: IssuePaymentOverApplied, Records: []RecordRef{record},
					Message: fmt.Sprintf("%s %s has %d applied against a total of %d — an over-application that only editing the payment can resolve",
						strings.TrimSuffix(domain.collection, "s"), row.Number, row.Live, row.Total),
					ActualCents: int64Ptr(row.Live), ExpectedCents: int64Ptr(row.Total),
				})
			}
			if row.Cached != expected {
				issues = append(issues, IntegrityIssue{
					Code: IssuePaymentCacheMismatch, Records: []RecordRef{record},
					Message: fmt.Sprintf("%s %s paid cache is %d but its live applications sum to %d (capped at the %d total: %d)",
						strings.TrimSuffix(domain.collection, "s"), row.Number, row.Cached, row.Live, row.Total, expected),
					ActualCents: int64Ptr(row.Cached), ExpectedCents: int64Ptr(expected),
				})
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	err := queryRows(ctx, tx, `
		SELECT r.id, r.public_id, r.receipt_no,
		       r.amount_cents, COALESCE(a.applied, 0) AS applied,
		       COALESCE(rc.refunded, 0) + COALESCE(rq.refunded, 0) AS refunded
		FROM customer_receipts r
		LEFT JOIN (
			SELECT customer_receipt, SUM(CAST(amount_cents AS INTEGER)) AS applied
			FROM receipt_applications GROUP BY customer_receipt
		) a ON a.customer_receipt = r.id
		LEFT JOIN (
			SELECT refunded_receipt, SUM(-CAST(amount_cents AS INTEGER)) AS refunded
			FROM customer_receipts
			WHERE company = {:company} AND refunded_receipt != ''
			  AND status != 'voided' AND COALESCE(deleted_at, '') = ''
			GROUP BY refunded_receipt
		) rc ON rc.refunded_receipt = r.id
		LEFT JOIN (
			SELECT refunded_receipt, SUM(CAST(amount_cents AS INTEGER)) AS refunded
			FROM cheques
			WHERE company = {:company} AND refunded_receipt != ''
			  AND status != 'voided' AND COALESCE(deleted_at, '') = ''
			GROUP BY refunded_receipt
		) rq ON rq.refunded_receipt = r.id
		WHERE r.company = {:company} AND COALESCE(r.deleted_at, '') = ''
		  AND r.status != 'voided'
		  AND (rc.refunded IS NOT NULL OR rq.refunded IS NOT NULL)
		  AND COALESCE(a.applied, 0) + COALESCE(rc.refunded, 0) + COALESCE(rq.refunded, 0) > r.amount_cents
		ORDER BY r.public_id`, dbx.Params{"company": company}, func(rows *sql.Rows) error {
		var id, number string
		var publicID, amount, applied, refunded int64
		if err := rows.Scan(&id, &publicID, &number, &amount, &applied, &refunded); err != nil {
			return err
		}
		issues = append(issues, IntegrityIssue{
			Code: IssueReceiptOverRefunded,
			Records: []RecordRef{{
				Collection: CollectionCustomerReceipts, ID: id, PublicID: publicID,
			}},
			Message: fmt.Sprintf("receipt %s has %d applied and %d refunded against an amount of %d — more refunded than it left unapplied. Remove a refund or an application to resolve it",
				number, applied, refunded, amount),
			ActualCents: int64Ptr(applied + refunded), ExpectedCents: int64Ptr(amount),
		})
		return nil
	})
	if err != nil {
		return nil, err
	}
	return issues, nil
}

// controlAccountTaxIssues is Laravel's checkControlAccountTax: a live cheque
// line that carries sales tax on an AR/AP control account double-counts the tax
// already inside that balance. Report only; saving the cheque again strips it.
func controlAccountTaxIssues(ctx context.Context, tx core.App, company string) ([]IntegrityIssue, error) {
	var issues []IntegrityIssue
	err := queryRows(ctx, tx, `
		SELECT DISTINCT c.id, c.public_id, c.cheque_no
		FROM cheque_lines cl
		JOIN cheques c ON c.id = cl.cheque AND c.company = cl.company
		JOIN accounts a ON a.id = cl.account AND a.company = cl.company
		WHERE c.company = {:company} AND COALESCE(c.deleted_at, '') = ''
		  AND c.journal_entry != '' AND c.status != 'voided'
		  AND a.subtype IN ('accounts_receivable', 'accounts_payable')
		  AND (cl.tax_cents != 0 OR cl.secondary_tax_cents != 0)
		ORDER BY c.public_id`, dbx.Params{"company": company}, func(rows *sql.Rows) error {
		var id, number string
		var publicID int64
		if err := rows.Scan(&id, &publicID, &number); err != nil {
			return err
		}
		issues = append(issues, IntegrityIssue{
			Code:    IssueControlAccountTax,
			Records: []RecordRef{{Collection: CollectionCheques, ID: id, PublicID: publicID}},
			Message: fmt.Sprintf("Cheque %s (id %d) carries sales tax on an Accounts Receivable / Payable line, which double-counts the tax already in that balance. Open it and save it to strip the tax and repost", number, publicID),
		})
		return nil
	})
	return issues, err
}

// RepairPaidCache stores the live paid amount and the status that follows from
// it, by the same rule postings use.
func RepairPaidCache(tx core.App, document *core.Record, paid int64) error {
	document.Set("amount_paid_cents", paid)
	updateSettlementStatus(document)
	return tx.Save(document)
}
