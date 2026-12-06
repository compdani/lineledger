package ledger

import (
	"context"
	"fmt"
	"slices"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
)

type reconciliationDomain struct {
	collection, resource, date, number, subtype, eligibility string
	normalSign                                               int64
}

var (
	invoiceReconciliation = reconciliationDomain{CollectionInvoices, "invoice", "invoice_date", "invoice_no", "accounts_receivable", "", 1}
	billReconciliation    = reconciliationDomain{CollectionBills, "bill", "bill_date", "bill_no", "accounts_payable", " && bill_type = 'vendor'", -1}
)

type ReconciliationResult struct {
	Documents int   `json:"documents"`
	Cents     int64 `json:"cents"`
}

func documentOpenCents(doc *core.Record) int64 {
	return doc.GetInt64("total_cents") - doc.GetInt64("amount_paid_cents") - doc.GetInt64("reconciled_cents")
}

func updateSettlementStatus(doc *core.Record) {
	switch {
	case documentOpenCents(doc) <= 0:
		doc.Set("status", "paid")
	case doc.GetInt64("amount_paid_cents")+doc.GetInt64("reconciled_cents") > 0:
		doc.Set("status", "partial")
	default:
		doc.Set("status", "posted")
	}
}

// ReconcileDocuments closes a selected invoice or vendor bill, or the company
// book in oldest-first order when publicID is zero.
func (s *Service) ReconcileDocuments(ctx context.Context, actor *access.Principal, companyID string, kind AgingKind, publicID int64) (ReconciliationResult, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return ReconciliationResult{}, access.ErrInvalidActor
	}
	var domain reconciliationDomain
	var options access.CompanyAuthOptions
	switch kind {
	case AgingReceivable:
		domain, options = invoiceReconciliation, salesARAuthOptions
	case AgingPayable:
		domain, options = billReconciliation, purchasingAPAuthOptions
	default:
		return ReconciliationResult{}, ErrInvalidCommand
	}
	if err := contextErr(ctx); err != nil {
		return ReconciliationResult{}, err
	}
	if publicID == 0 {
		options = access.CompanyAuthOptions{
			AllowedAudiences: []access.ActorKind{access.ActorStaff},
			AllSections:      []auth.Section{auth.SectionReports},
		}
	}
	var result ReconciliationResult
	err := s.app.RunInTransaction(func(tx core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(tx, actor, companyID, options)
		if err != nil {
			return err
		}
		var contact string
		if publicID != 0 {
			doc, err := findCompanyRecordByPublicID(tx, domain.collection, tenant.Company.Id, publicID)
			if err != nil {
				return err
			}
			contact = doc.GetString("contact")
			if contact == "" {
				return nil
			}
		}
		result, err = domain.reconcileInTx(ctx, tx, tenant, contact, publicID, time.Now().UTC(), false)
		return err
	})
	if err != nil {
		return ReconciliationResult{}, err
	}
	return result, nil
}

type documentReconciliationDelta struct {
	document *core.Record
	cents    int64
}

func (d reconciliationDomain) reconciliationDeltas(ctx context.Context, tx core.App, company *core.Record, contact string, documentID int64, now time.Time, release bool) ([]documentReconciliationDelta, error) {
	params := dbx.Params{"company": company.Id, "contact": contact, "as_of": string(companyToday(company, now))}
	statusFilter := "(status = 'posted' || status = 'partial')"
	if release {
		statusFilter = "(status = 'posted' || status = 'partial' || status = 'paid')"
	}
	filter := "company = {:company} && deleted_at = '' && contact != '' && " + statusFilter + d.eligibility
	if contact != "" {
		filter += " && contact = {:contact}"
	}
	docs, err := tx.FindRecordsByFilter(d.collection, filter, d.date+",public_id", 0, 0, params)
	if err != nil || len(docs) == 0 {
		return nil, err
	}
	if release && !slices.ContainsFunc(docs, func(doc *core.Record) bool { return doc.GetInt64("reconciled_cents") > 0 }) {
		return nil, nil
	}
	var controls int
	err = tx.DB().NewQuery("SELECT COUNT(*) FROM accounts WHERE company = {:company} AND subtype = {:subtype}").
		Bind(dbx.Params{"company": company.Id, "subtype": d.subtype}).WithContext(ctx).Row(&controls)
	if err != nil || controls == 0 {
		return nil, err
	}
	var balances []struct {
		Contact string `db:"contact"`
		Cents   int64  `db:"cents"`
	}
	params["subtype"] = d.subtype
	params["home"] = normalizedCompanyHomeCurrency(company)
	// Include both sides of a void. The original and reversing journal remain posted.
	err = tx.DB().NewQuery(`
		SELECT l.contact, SUM(CASE WHEN COALESCE(UPPER(c.currency_code), '') IN ('', {:home})
			THEN CAST(l.debit_cents AS INTEGER) - CAST(l.credit_cents AS INTEGER)
			ELSE CAST(l.foreign_debit_cents AS INTEGER) - CAST(l.foreign_credit_cents AS INTEGER) END) AS cents
		FROM journal_lines l
		JOIN journal_entries j ON j.id = l.journal_entry AND j.company = l.company
		JOIN accounts a ON a.id = l.account AND a.company = l.company
		JOIN contacts c ON c.id = l.contact AND c.company = l.company
		WHERE l.company = {:company} AND a.subtype = {:subtype} AND j.is_posted = 1
		  AND j.entry_date <= {:as_of} AND ({:contact} = '' OR l.contact = {:contact})
		GROUP BY l.contact`).Bind(params).WithContext(ctx).All(&balances)
	if err != nil {
		return nil, err
	}
	gl := make(map[string]int64, len(balances))
	for _, row := range balances {
		gl[row.Contact] = row.Cents * d.normalSign
	}
	open, settled := make(map[string]int64), make(map[string]int64)
	for _, doc := range docs {
		key := doc.GetString("contact")
		open[key] += documentOpenCents(doc)
		settled[key] += doc.GetInt64("reconciled_cents")
	}
	for key, amount := range open {
		if release {
			gross := amount + settled[key]
			open[key] = settled[key] - max(0, gross-gl[key])
		} else {
			open[key] = amount - gl[key]
		}
	}
	if release {
		slices.Reverse(docs)
	}
	var changes []documentReconciliationDelta
	for _, doc := range docs {
		if documentID != 0 && doc.GetInt64("public_id") != documentID {
			continue
		}
		key := doc.GetString("contact")
		limit := documentOpenCents(doc)
		if release {
			limit = doc.GetInt64("reconciled_cents")
		}
		amount := min(open[key], limit)
		if amount <= 0 {
			continue
		}
		delta := amount
		if release {
			delta = -amount
		}
		changes = append(changes, documentReconciliationDelta{document: doc, cents: delta})
		open[key] -= amount
	}
	return changes, nil
}

func (d reconciliationDomain) reconcileInTx(ctx context.Context, tx core.App, tenant *access.AuthorizedTenant, contact string, documentID int64, now time.Time, release bool) (ReconciliationResult, error) {
	changes, err := d.reconciliationDeltas(ctx, tx, tenant.Company, contact, documentID, now, release)
	if err != nil {
		return ReconciliationResult{}, err
	}
	var result ReconciliationResult
	for _, change := range changes {
		doc, delta := change.document, change.cents
		value := doc.GetInt64("reconciled_cents") + delta
		doc.Set("reconciled_cents", value)
		updateSettlementStatus(doc)
		if err := tx.Save(doc); err != nil {
			return ReconciliationResult{}, fmt.Errorf("update %s reconciliation: %w", d.resource, err)
		}
		if err := writeDocumentAuditRow(tx, tenant, now, d.resource+".reconciled", d.resource, doc.Id, map[string]any{
			d.number: doc.GetString(d.number), "reconciled_cents": delta, "reconciled_total_cents": value,
			"released": release, "new_status": doc.GetString("status"),
		}); err != nil {
			return ReconciliationResult{}, err
		}
		result.Documents++
		if delta < 0 {
			delta = -delta
		}
		result.Cents += delta
	}
	return result, nil
}

func (d reconciliationDomain) releaseInTx(ctx context.Context, tx core.App, tenant *access.AuthorizedTenant, contact string, now time.Time) error {
	if contact == "" {
		return nil
	}
	_, err := d.reconcileInTx(ctx, tx, tenant, contact, 0, now, true)
	return err
}

// releaseJournalReconciliation looks up the counterparty on control lines. The
// payee on the cheque header can differ from the contact on a journal line.
func releaseJournalReconciliation(ctx context.Context, tx core.App, tenant *access.AuthorizedTenant, journalID string, now time.Time) error {
	if journalID == "" {
		return nil
	}
	var contacts []struct {
		Contact string `db:"contact"`
		Subtype string `db:"subtype"`
	}
	if err := tx.DB().NewQuery(`
		SELECT DISTINCT l.contact, a.subtype
		FROM journal_lines l JOIN accounts a ON a.id = l.account AND a.company = l.company
		WHERE l.company = {:company} AND l.journal_entry = {:journal}
		  AND l.contact != '' AND a.subtype IN ('accounts_receivable', 'accounts_payable')
		ORDER BY a.subtype, l.contact`).Bind(dbx.Params{"company": tenant.Company.Id, "journal": journalID}).WithContext(ctx).All(&contacts); err != nil {
		return err
	}
	for _, row := range contacts {
		domain := invoiceReconciliation
		if row.Subtype == billReconciliation.subtype {
			domain = billReconciliation
		}
		if err := domain.releaseInTx(ctx, tx, tenant, row.Contact, now); err != nil {
			return err
		}
	}
	return nil
}
