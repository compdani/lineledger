package backup

import (
	"context"
	"fmt"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/ledger"
)

// Check the control leg on each posted document's current journal. Unapplied
// receipts, manual control adjustments and revaluations are independent ledger
// transactions. The ledger integrity check additionally validates applications
// and the supported reconciled portion of each document.
// checkDocumentControls is the AR/AP control and settlement half of the
// restore validation, split so a paid-cache refusal can report this specific
// reason before the generic kernel message.
func checkDocumentControls(ctx context.Context, tx core.App, company string) error {
	for _, d := range []struct {
		table, subtype, amount, normal, filter string
	}{
		{"invoices", "accounts_receivable", "CASE WHEN d.home_total_cents != 0 THEN d.home_total_cents ELSE d.total_cents END",
			"l.debit_cents-l.credit_cents", ""},
		{"bills", "accounts_payable", "CASE WHEN d.has_home_total_cents THEN d.home_total_cents ELSE d.total_cents END",
			"l.credit_cents-l.debit_cents", "AND d.bill_type = 'vendor'"},
	} {
		query := fmt.Sprintf(`
			SELECT COUNT(*) FROM %s d
			WHERE d.company = {:company} AND d.deleted_at = ''
			  AND d.status IN ('posted', 'partial', 'paid') %s
			  AND (NOT EXISTS (SELECT 1 FROM journal_entries j WHERE j.id = d.journal_entry AND j.company = d.company AND j.is_posted)
			    OR %s != COALESCE((
			        SELECT SUM(%s) FROM journal_lines l JOIN accounts a ON a.id = l.account AND a.company = l.company
			        WHERE l.company = d.company AND l.journal_entry = d.journal_entry AND a.subtype = {:subtype}
			          AND (l.contact = d.contact OR d.is_opening_balance)
			    ), 0))`, d.table, d.filter, d.amount, d.normal)
		var violations int
		if err := tx.DB().NewQuery(query).Bind(dbx.Params{"company": company, "subtype": d.subtype}).WithContext(ctx).Row(&violations); err != nil {
			return err
		}
		if violations != 0 {
			return fmt.Errorf("backup %s do not reconcile to their control-account postings", d.table)
		}
	}
	return checkSettlements(ctx, tx, company)
}

func checkControls(ctx context.Context, tx core.App, company string) error {
	if err := checkDocumentControls(ctx, tx, company); err != nil {
		return err
	}

	rec, err := tx.FindRecordById("companies", company)
	if err != nil {
		return err
	}
	if !rec.GetBool("features_inventory") {
		return nil
	}
	var difference int64
	err = tx.DB().NewQuery(`
	SELECT
	  COALESCE((SELECT SUM(CAST(value_cents AS INTEGER)) FROM stock_movements
	    WHERE company = {:company} AND movement_date <= {:day}),0) -
	  COALESCE((SELECT SUM(CAST(l.debit_cents AS INTEGER)-CAST(l.credit_cents AS INTEGER))
	    FROM journal_lines l JOIN journal_entries j ON j.id=l.journal_entry AND j.company=l.company
	      JOIN accounts a ON a.id=l.account AND a.company=l.company
	    WHERE l.company = {:company} AND j.is_posted AND j.entry_date <= {:day}
	      AND a.subtype = 'inventory'),0)
	`).Bind(dbx.Params{"company": company, "day": string(ledger.CompanyToday(rec))}).WithContext(ctx).Row(&difference)
	if err != nil {
		return err
	}
	if difference != 0 {
		return fmt.Errorf("backup stock movements do not reconcile to the inventory control account")
	}
	return nil
}

func checkSettlements(ctx context.Context, tx core.App, company string) error {
	for _, d := range []struct {
		documents, applications, documentKey, payments, paymentKey string
	}{
		{"invoices", "receipt_applications", "invoice", "customer_receipts", "customer_receipt"},
		{"bills", "bill_payment_applications", "bill", "bill_payments", "bill_payment"},
	} {
		query := fmt.Sprintf(`
			WITH settlements AS (
			  SELECT x.%s AS document_id, SUM(x.amount_cents) AS applied
			  FROM %s x
			  JOIN %s p ON p.id=x.%s AND p.company=x.company
			  WHERE x.company={:company} AND p.status='posted' AND p.deleted_at=''
			  GROUP BY x.%s
			)
			SELECT EXISTS (
			  SELECT 1 FROM %s d LEFT JOIN settlements s ON s.document_id=d.id
			  WHERE d.company={:company} AND d.deleted_at='' AND d.status IN ('posted','partial','paid')
			    AND (COALESCE(s.applied,0) != d.amount_paid_cents
			      OR d.amount_paid_cents+d.reconciled_cents > d.total_cents)
			)`, d.documentKey, d.applications, d.payments, d.paymentKey, d.documentKey, d.documents)
		var mismatch bool
		if err := tx.DB().NewQuery(query).Bind(dbx.Params{"company": company}).WithContext(ctx).Row(&mismatch); err != nil {
			return err
		}
		if mismatch {
			return fmt.Errorf("backup %s settlement does not reconcile to posted applications", d.documents)
		}
	}
	return nil
}
