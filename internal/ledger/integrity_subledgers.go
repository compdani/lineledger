package ledger

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
)

const (
	IssueApplicationInvalid                IssueCode = "payment_application_invalid"
	IssueWorkLeaseInvalid                  IssueCode = "durable_work_lease_invalid"
	IssueDocumentReconciliationInvalid     IssueCode = "document_reconciliation_invalid"
	IssueDocumentReconciliationUnsupported IssueCode = "document_reconciliation_unsupported"
)

func subledgerIntegrityIssues(ctx context.Context, tx core.App, company string) ([]IntegrityIssue, error) {
	var issues []IntegrityIssue
	companyRecord, err := tx.FindRecordById("companies", company)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	for _, domain := range []reconciliationDomain{invoiceReconciliation, billReconciliation} {
		changes, err := domain.reconciliationDeltas(ctx, tx, companyRecord, "", 0, now, true)
		if err != nil {
			return nil, err
		}
		for _, change := range changes {
			document := change.document
			issues = append(issues, IntegrityIssue{
				Code:    IssueDocumentReconciliationUnsupported,
				Records: []RecordRef{{Collection: domain.collection, ID: document.Id, PublicID: document.GetInt64("public_id")}},
				Message: fmt.Sprintf("%s %d has %d reconciled cents unsupported by the control balance",
					domain.resource, document.GetInt64("public_id"), -change.cents),
			})
		}
		err = queryRows(ctx, tx, "SELECT id, public_id FROM "+domain.collection+`
			WHERE company = {:company} AND deleted_at = '' AND reconciled_cents != 0
			  AND status IN ('posted', 'partial', 'paid')
			  AND (reconciled_cents < 0 OR CAST(reconciled_cents AS INTEGER) != reconciled_cents
			    OR reconciled_cents + amount_paid_cents > total_cents)`, dbx.Params{"company": company}, func(rows *sql.Rows) error {
			record := RecordRef{Collection: domain.collection}
			if err := rows.Scan(&record.ID, &record.PublicID); err != nil {
				return err
			}
			issues = append(issues, IntegrityIssue{
				Code: IssueDocumentReconciliationInvalid, Records: []RecordRef{record},
				Message: fmt.Sprintf("%s %d has reconciliation outside its unsettled balance", domain.resource, record.PublicID),
			})
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	for _, domain := range []struct {
		links, source, sourceField, target, targetField string
	}{
		{CollectionReceiptApplications, CollectionCustomerReceipts, "customer_receipt", CollectionInvoices, "invoice"},
		{CollectionBillPaymentApplications, CollectionBillPayments, "bill_payment", CollectionBills, "bill"},
	} {
		query := fmt.Sprintf(`
			SELECT a.id, a.public_id
			FROM %[1]s a
			LEFT JOIN %[2]s src ON src.id = a.%[3]s AND src.company = a.company
			  AND (src.deleted_at = '' OR src.deleted_at IS NULL)
			LEFT JOIN %[4]s dest ON dest.id = a.%[5]s AND dest.company = a.company
			  AND (dest.deleted_at = '' OR dest.deleted_at IS NULL)
			WHERE a.company = {:company}
			  AND (src.id IS NULL OR dest.id IS NULL OR src.contact != dest.contact
			       OR a.amount_cents IS NULL OR CAST(a.amount_cents AS INTEGER) != a.amount_cents
			       OR a.amount_cents <= 0 OR a.amount_cents > {:max_safe})`,
			domain.links, domain.source, domain.sourceField, domain.target, domain.targetField)
		err := queryRows(ctx, tx, query, dbx.Params{"company": company, "max_safe": MaxSafeCents}, func(rows *sql.Rows) error {
			record := RecordRef{Collection: domain.links}
			if err := rows.Scan(&record.ID, &record.PublicID); err != nil {
				return err
			}
			issues = append(issues, IntegrityIssue{
				Code: IssueApplicationInvalid, Records: []RecordRef{record},
				Message: fmt.Sprintf("application %d has an invalid amount or crosses a contact or company boundary", record.PublicID),
			})
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	for _, queue := range []struct {
		table, state, active string
	}{{"ll_jobs", "status", "running"}, {"ll_outbox", "state", "leased"}} {
		query := fmt.Sprintf(`
			SELECT q.id
			FROM %[1]s q
			WHERE q.company = {:company} AND q.dedupe_hash != ''
			  AND (
			    (q.%[2]s = {:active} AND (q.lease_token = '' OR q.lease_deadline = '' OR NOT EXISTS (
			      SELECT 1 FROM ll_job_runs run
			      WHERE run.queue = {:queue} AND run.work_id = q.id AND run.lease_token = q.lease_token
			        AND run.kind = q.kind AND run.state = 'running' AND run.attempt = q.attempts
			    )))
			    OR (q.%[2]s != {:active} AND (q.lease_token != '' OR q.lease_deadline != '' OR EXISTS (
			      SELECT 1 FROM ll_job_runs run
			      WHERE run.queue = {:queue} AND run.work_id = q.id AND run.state = 'running'
			    )))
			  )`, queue.table, queue.state)
		err := queryRows(ctx, tx, query, dbx.Params{"company": company, "queue": queue.table, "active": queue.active}, func(rows *sql.Rows) error {
			record := RecordRef{Collection: queue.table}
			if err := rows.Scan(&record.ID); err != nil {
				return err
			}
			issues = append(issues, IntegrityIssue{
				Code: IssueWorkLeaseInvalid, Records: []RecordRef{record},
				Message: "durable work and attempt history disagree on the active lease",
			})
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	paymentIssues, err := paymentCacheIssues(ctx, tx, company)
	if err != nil {
		return nil, err
	}
	issues = append(issues, paymentIssues...)
	taxIssues, err := controlAccountTaxIssues(ctx, tx, company)
	if err != nil {
		return nil, err
	}
	issues = append(issues, taxIssues...)
	return issues, nil
}
