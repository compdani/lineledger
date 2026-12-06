package maintenance

import (
	"context"
	"errors"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/jobs"
)

const (
	ReminderKind        = "reminders.send"
	ReminderCompanyKind = "reminders.send-for-company"
	ReminderEmailKind   = "invoice.reminder"
)

// ReminderEmail identifies the data the eventual sender must reload. It must
// recheck invoice balance and reminder consent before contacting the provider.
type ReminderEmail struct {
	InvoiceID string `json:"invoice_id"`
	TierID    string `json:"tier_id"`
	// BypassOptIn is set only by a human "send now" action from the reminders
	// worklist. The scheduled run leaves it false and never contacts a customer
	// who turned automated reminders off.
	BypassOptIn bool `json:"bypass_opt_in,omitempty"`
}

func (s *Service) fanOutReminders(ctx context.Context, lease *jobs.Lease) error {
	return fanOutCompanies(ctx, lease, ReminderCompanyKind, `
		SELECT DISTINCT c.id FROM companies c JOIN contacts contact ON contact.company = c.id
		WHERE c.active = 1 AND c.deleted_at = '' AND contact.deleted_at = ''
		  AND contact.reminder_emails_enabled = 1 AND contact.email != ''
		ORDER BY c.id
	`)
}

func (s *Service) remindersForCompany(ctx context.Context, lease *jobs.Lease) error {
	window, err := lease.Work().Window()
	if err != nil {
		return err
	}
	err = lease.TransactionAsWorker(func(tx core.App, actor *access.Principal) error {
		company, err := tx.FindRecordById("companies", actor.CompanyID)
		if err != nil {
			return err
		}
		return queueDueReminders(ctx, tx, company, window.Start)
	})
	if errors.Is(err, access.ErrAccessDenied) {
		return nil
	}
	return err
}

func queueDueReminders(ctx context.Context, tx core.App, company *core.Record, at time.Time) error {
	loc := time.UTC
	if zone := company.GetString("timezone"); zone != "" {
		var err error
		loc, err = time.LoadLocation(zone)
		if err != nil {
			return err
		}
	}
	params := dbx.Params{"company": company.Id, "today": at.In(loc).Format(time.DateOnly)}
	if err := ensureReminderTiers(tx, company.Id); err != nil {
		return err
	}
	var due []struct {
		InvoiceID string `db:"invoice_id"`
		TierID    string `db:"tier_id"`
	}
	err := tx.DB().NewQuery(`
		WITH choices AS (
			SELECT i.id AS invoice_id, (
				SELECT t.id FROM reminder_tiers t WHERE t.company = i.company AND t.is_active = 1
					AND DATE(i.due_date, printf('%+d days', t.offset_days)) <= {:today}
				ORDER BY t.offset_days DESC, t.tier_order, t.id LIMIT 1
			) AS tier_id
			FROM invoices i JOIN contacts c ON c.id = i.contact AND c.company = i.company
			WHERE i.company = {:company} AND i.deleted_at = '' AND i.reminders_muted = 0
				AND i.status IN ('posted', 'partial') AND i.total_cents > i.amount_paid_cents + i.reconciled_cents
				AND c.deleted_at = '' AND c.reminder_emails_enabled = 1 AND trim(c.email) != ''
		)
		SELECT invoice_id, tier_id FROM choices WHERE tier_id IS NOT NULL ORDER BY invoice_id
	`).WithContext(ctx).Bind(params).All(&due)
	if err != nil {
		return err
	}
	for _, item := range due {
		if err := ctx.Err(); err != nil {
			return err
		}
		if _, err := jobs.Enqueue(tx, jobs.Outbox, jobs.Intent{
			CompanyID: company.Id, Kind: ReminderEmailKind,
			DedupeKey: "invoice-reminder:" + item.InvoiceID + ":" + item.TierID,
			Payload:   ReminderEmail{InvoiceID: item.InvoiceID, TierID: item.TierID},
		}); err != nil {
			return err
		}
	}
	return nil
}

var defaultTiers = []struct {
	offset        int
	subject, body string
}{
	{-3, "Invoice :invoice is due soon", "This is a friendly reminder that invoice :invoice for :amount is due on :due."},
	{1, "Invoice :invoice is past due", "Invoice :invoice for :amount was due on :due. If you have already paid, please disregard this notice."},
	{7, "Second reminder: invoice :invoice", "Invoice :invoice for :amount is now overdue. We would appreciate payment at your earliest convenience."},
	{14, "Final notice: invoice :invoice", "Invoice :invoice for :amount remains unpaid and is significantly overdue. Please arrange payment promptly."},
}

// EnsureReminderTiers seeds a company's four default reminder tiers when it has
// none. The staff worklist calls it on load so the ladder exists before the
// first scheduled run, matching ReminderTier::ensureDefaultsFor.
func EnsureReminderTiers(tx core.App, companyID string) error {
	return ensureReminderTiers(tx, companyID)
}

func ensureReminderTiers(tx core.App, companyID string) error {
	var count int
	err := tx.DB().NewQuery("SELECT COUNT(*) FROM reminder_tiers WHERE company = {:company}").
		Bind(dbx.Params{"company": companyID}).Row(&count)
	if err != nil || count != 0 {
		return err
	}
	col, err := tx.FindCollectionByNameOrId("reminder_tiers")
	if err != nil {
		return err
	}
	for i, tier := range defaultTiers {
		record := core.NewRecord(col)
		record.Set("company", companyID)
		record.Set("offset_days", tier.offset)
		record.Set("tier_order", i)
		record.Set("subject", tier.subject)
		record.Set("body", tier.body)
		record.Set("is_active", true)
		if err := tx.Save(record); err != nil {
			return err
		}
	}
	return nil
}
