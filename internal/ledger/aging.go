package ledger

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
)

// AgingKind selects AR ("receivable") or AP ("payable") aging.
type AgingKind string

const (
	AgingReceivable AgingKind = "receivable"
	AgingPayable    AgingKind = "payable"
)

// AgingRow is one contact's open balance split across standard aging buckets.
type AgingRow struct {
	ContactID    int64  `json:"contact_id"`
	Name         string `json:"name"`
	CurrentCents Cents  `json:"current_cents"`
	B1_30Cents   Cents  `json:"b1_30_cents"`
	B31_60Cents  Cents  `json:"b31_60_cents"`
	B61_90Cents  Cents  `json:"b61_90_cents"`
	B90PlusCents Cents  `json:"b90_plus_cents"`
	TotalCents   Cents  `json:"total_cents"`
}

// AgingTotals aggregates every aging bucket across all open contacts.
type AgingTotals struct {
	Current Cents `json:"current"`
	B1_30   Cents `json:"b1_30"`
	B31_60  Cents `json:"b31_60"`
	B61_90  Cents `json:"b61_90"`
	B90Plus Cents `json:"b90_plus"`
	Total   Cents `json:"total"`
}

// AgingReportResult is the AR or AP aging schedule as of an inclusive date.
type AgingReportResult struct {
	AsOf   string      `json:"as_of"`
	Kind   AgingKind   `json:"kind"`
	Rows   []AgingRow  `json:"rows"`
	Totals AgingTotals `json:"totals"`
}

// AgingReport computes AR or AP aging as of asOf from posted documents dated on
// or before asOf minus posted payment applications dated on or before asOf.
func (s *Service) AgingReport(ctx context.Context, actor *access.Principal, companyID, asOf string, kind AgingKind) (AgingReportResult, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return AgingReportResult{}, access.ErrInvalidActor
	}
	if kind != AgingReceivable && kind != AgingPayable {
		return AgingReportResult{}, fmt.Errorf("%w: aging kind must be receivable or payable", ErrInvalidCommand)
	}
	cutoff, err := ParseDateOnly(strings.TrimSpace(asOf))
	if err != nil {
		return AgingReportResult{}, err
	}
	cutoffTime, err := time.Parse("2006-01-02", string(cutoff))
	if err != nil {
		return AgingReportResult{}, ErrInvalidDate
	}

	var out AgingReportResult
	txErr := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, trialBalanceAuthOptions)
		if err != nil {
			return err
		}

		var query string
		if kind == AgingReceivable {
			query = `
				SELECT
					c.public_id AS contact_id,
					c.display_name AS name,
					inv.due_date AS due_date,
					inv.total_cents AS total_cents,
					inv.reconciled_cents AS reconciled_cents,
					inv.currency_code AS currency_code,
					inv.fx_rate AS fx_rate,
					COALESCE((
						SELECT SUM(ra.amount_cents)
						FROM ` + CollectionReceiptApplications + ` ra
						INNER JOIN ` + CollectionCustomerReceipts + ` cr ON cr.id = ra.customer_receipt
						WHERE ra.company = inv.company
						  AND ra.invoice = inv.id
						  AND cr.status = 'posted'
						  AND cr.receipt_date <= {:as_of}
					), 0) AS paid_cents
				FROM ` + CollectionInvoices + ` inv
				INNER JOIN ` + CollectionContacts + ` c ON c.id = inv.contact AND c.company = inv.company
				WHERE inv.company = {:company}
				  AND inv.status IN ('posted', 'partial', 'paid')
				  AND inv.invoice_date <= {:as_of}
				  AND inv.deleted_at = ''
			`
		} else {
			query = `
				SELECT
					c.public_id AS contact_id,
					c.display_name AS name,
					b.due_date AS due_date,
					b.total_cents AS total_cents,
					b.reconciled_cents AS reconciled_cents,
					b.currency_code AS currency_code,
					b.fx_rate AS fx_rate,
					COALESCE((
						SELECT SUM(bpa.amount_cents)
						FROM ` + CollectionBillPaymentApplications + ` bpa
						INNER JOIN ` + CollectionBillPayments + ` bp ON bp.id = bpa.bill_payment
						WHERE bpa.company = b.company
						  AND bpa.bill = b.id
						  AND bp.status = 'posted'
						  AND bp.payment_date <= {:as_of}
					), 0) AS paid_cents
				FROM ` + CollectionBills + ` b
				INNER JOIN ` + CollectionContacts + ` c ON c.id = b.contact AND c.company = b.company
				WHERE b.company = {:company}
				  AND b.status IN ('posted', 'partial', 'paid')
				  AND b.bill_date <= {:as_of}
				  AND b.deleted_at = ''
			`
		}

		var docs []struct {
			ContactID       int64  `db:"contact_id"`
			Name            string `db:"name"`
			DueDate         string `db:"due_date"`
			TotalCents      int64  `db:"total_cents"`
			ReconciledCents int64  `db:"reconciled_cents"`
			PaidCents       int64  `db:"paid_cents"`
			Currency        string `db:"currency_code"`
			FXRate          string `db:"fx_rate"`
		}
		if err := txApp.DB().NewQuery(query).Bind(dbx.Params{
			"company": tenant.Company.Id,
			"as_of":   string(cutoff),
		}).WithContext(ctx).All(&docs); err != nil {
			return fmt.Errorf("query %s aging: %w", kind, err)
		}

		byContact := make(map[int64]*AgingRow)
		var totals AgingTotals
		for _, doc := range docs {
			open := doc.TotalCents - doc.PaidCents - doc.ReconciledCents
			if open <= 0 {
				continue
			}
			amt, err := NewCents(open)
			if err != nil {
				return err
			}
			if !isCompanyHomeCurrency(tenant.Company, doc.Currency) {
				rate, ok := NormalizeFXRate(doc.FXRate)
				if !ok {
					return fmt.Errorf("%w: posted foreign %s document has no valid locked rate", ErrInvalidExchangeRate, kind)
				}
				amt, err = amt.MultiplyDecimal(rate, RoundHalfAwayFromZero)
				if err != nil {
					return err
				}
			}
			dueTime, err := time.Parse("2006-01-02", doc.DueDate)
			if err != nil {
				return fmt.Errorf("parse due_date %q: %w", doc.DueDate, err)
			}
			daysPastDue := int(cutoffTime.Sub(dueTime).Hours() / 24)
			row := byContact[doc.ContactID]
			if row == nil {
				row = &AgingRow{ContactID: doc.ContactID, Name: doc.Name}
				byContact[doc.ContactID] = row
			}
			switch {
			case daysPastDue <= 0:
				row.CurrentCents += amt
				totals.Current += amt
			case daysPastDue <= 30:
				row.B1_30Cents += amt
				totals.B1_30 += amt
			case daysPastDue <= 60:
				row.B31_60Cents += amt
				totals.B31_60 += amt
			case daysPastDue <= 90:
				row.B61_90Cents += amt
				totals.B61_90 += amt
			default:
				row.B90PlusCents += amt
				totals.B90Plus += amt
			}
			row.TotalCents += amt
			totals.Total += amt
		}

		rows := make([]AgingRow, 0, len(byContact))
		for _, row := range byContact {
			rows = append(rows, *row)
		}
		slices.SortFunc(rows, func(a, b AgingRow) int {
			if c := cmp.Compare(a.Name, b.Name); c != 0 {
				return c
			}
			return cmp.Compare(a.ContactID, b.ContactID)
		})

		out = AgingReportResult{
			AsOf:   string(cutoff),
			Kind:   kind,
			Rows:   rows,
			Totals: totals,
		}
		return nil
	})
	if txErr != nil {
		return AgingReportResult{}, txErr
	}
	return out, nil
}
