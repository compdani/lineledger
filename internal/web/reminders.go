package web

import (
	"cmp"
	"errors"
	"net/http"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/router"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/editlock"
	"github.com/compdani/lineledger/internal/jobs"
	"github.com/compdani/lineledger/internal/maintenance"
)

const remindersBasePath = APIPrefix + "/companies/{slug}/reminders"

// RegisterReminderRoutes mounts the staff payment-reminder worklist and its
// manual actions. The worklist uses the same active tiers, invoice eligibility
// and durable outbox history as the scheduled dunning run; "send now" enqueues
// the existing reminder email intent rather than sending inline.
func RegisterReminderRoutes(r *router.Router[*core.RequestEvent], policy *access.Access) {
	r.GET(remindersBasePath, func(e *core.RequestEvent) error {
		return listReminders(e, policy)
	})
	r.POST(remindersBasePath+"/{invoice}/send", func(e *core.RequestEvent) error {
		return sendReminderNow(e, policy)
	})
	r.POST(remindersBasePath+"/{invoice}/snooze", func(e *core.RequestEvent) error {
		return snoozeReminder(e, policy)
	})
	r.POST(remindersBasePath+"/contacts/{contact}/disable", func(e *core.RequestEvent) error {
		return disableContactReminders(e, policy)
	})
}

type reminderRow struct {
	InvoiceRecordID string `db:"invoice_id"`
	InvoicePublicID int64  `db:"invoice_public"`
	InvoiceNo       string `db:"invoice_no"`
	ContactID       int64  `db:"contact_id"`
	ContactName     string `db:"contact_name"`
	Email           string `db:"email"`
	ReminderEmails  bool   `db:"reminder_emails_enabled"`
	DueDate         string `db:"due_date"`
	CurrencyCode    string `db:"currency_code"`
	BalanceCents    int64  `db:"balance_cents"`
	TierID          string `db:"tier_id"`
	TierOffsetDays  int    `db:"offset_days"`
	TierOrder       int    `db:"tier_order"`
	Subject         string `db:"subject"`
	Body            string `db:"body"`
	LastReminderAt  string `db:"last_reminder_at"`
}

type reminderItem struct {
	InvoiceID      int64  `json:"invoice_id"`
	InvoiceNo      string `json:"invoice_no"`
	ContactID      int64  `json:"contact_id"`
	ContactName    string `json:"contact_name"`
	Email          string `json:"email"`
	ReminderEmails bool   `json:"reminder_emails_enabled"`
	DueDate        string `json:"due_date"`
	BalanceCents   int64  `json:"balance_cents"`
	DaysOverdue    int    `json:"days_overdue"`
	TierID         string `json:"tier_id"`
	TierOffsetDays int    `json:"tier_offset_days"`
	Subject        string `json:"subject"`
	Body           string `json:"body"`
	LastReminderAt string `json:"last_reminder_at,omitempty"`
}

type reminderListResponse struct {
	AsOf         string         `json:"as_of"`
	CurrencyCode string         `json:"currency_code"`
	ShowOptedOut bool           `json:"show_opted_out"`
	Items        []reminderItem `json:"items"`
}

func listReminders(e *core.RequestEvent, policy *access.Access) error {
	tenant, err := authorizeSectionRoute(e, policy, auth.SectionCustomers)
	if err != nil {
		return err
	}
	showOptedOut := strings.EqualFold(strings.TrimSpace(e.Request.URL.Query().Get("show_opted_out")), "true")
	if err := maintenance.EnsureReminderTiers(e.App, tenant.Company.Id); err != nil {
		return e.InternalServerError("Couldn't load payment reminders.", err)
	}
	today := workspaceToday(tenant.Company)
	rows, err := loadDueReminders(e, tenant.Company.Id, today, showOptedOut)
	if err != nil {
		return e.InternalServerError("Couldn't load payment reminders.", err)
	}
	asOf := today.Format(time.DateOnly)
	items := make([]reminderItem, 0, len(rows))
	brand := portalCompanyBrand(tenant.Company)
	currency := tenant.Company.GetString("currency_code")
	for _, row := range rows {
		due, _ := time.Parse(time.DateOnly, row.DueDate)
		days := int(today.Unix()/86400 - due.Unix()/86400)
		render := maintenance.ReminderPlaceholders(row.InvoiceNo, row.BalanceCents, cmp.Or(row.CurrencyCode, currency), row.DueDate, brand)
		items = append(items, reminderItem{
			InvoiceID: row.InvoicePublicID, InvoiceNo: row.InvoiceNo, ContactID: row.ContactID,
			ContactName: row.ContactName, Email: row.Email, ReminderEmails: row.ReminderEmails,
			DueDate: row.DueDate, BalanceCents: row.BalanceCents, DaysOverdue: days,
			TierID: row.TierID, TierOffsetDays: row.TierOffsetDays, Subject: render.Replace(row.Subject), Body: render.Replace(row.Body),
			LastReminderAt: row.LastReminderAt,
		})
	}
	return e.JSON(http.StatusOK, reminderListResponse{
		AsOf: asOf, CurrencyCode: tenant.Company.GetString("currency_code"),
		ShowOptedOut: showOptedOut, Items: items,
	})
}

func loadDueReminders(e *core.RequestEvent, companyID string, today time.Time, includeOptedOut bool) ([]reminderRow, error) {
	var rows []reminderRow
	include := 0
	if includeOptedOut {
		include = 1
	}
	err := e.App.DB().NewQuery(reminderDueQuery).Bind(dbx.Params{
		"company": companyID,
		"today":   today.Format(time.DateOnly),
		"kind":    maintenance.ReminderEmailKind,
		"include": include,
	}).WithContext(e.Request.Context()).All(&rows)
	return rows, err
}

// reminderDueQuery mirrors queueDueReminders: for each open invoice it picks
// the single highest active tier whose fire date has arrived, then hides the
// invoice when the durable outbox already holds that (invoice, tier) reminder.
const reminderDueQuery = `
	WITH due AS (
		SELECT i.id AS invoice_id, i.public_id AS invoice_public, i.invoice_no, i.due_date, COALESCE(i.currency_code, '') AS currency_code,
			CAST(i.total_cents AS INTEGER) - CAST(i.amount_paid_cents AS INTEGER)
				- COALESCE(CAST(i.reconciled_cents AS INTEGER), 0) AS balance_cents,
			c.public_id AS contact_id, c.display_name AS contact_name, COALESCE(c.email, '') AS email,
			c.reminder_emails_enabled,
			(
				SELECT t.id FROM reminder_tiers t
				WHERE t.company = i.company AND t.is_active = 1
				  AND DATE(i.due_date, printf('%+d days', t.offset_days)) <= {:today}
				ORDER BY t.offset_days DESC, t.tier_order, t.id LIMIT 1
			) AS tier_id
		FROM invoices i JOIN contacts c ON c.id = i.contact AND c.company = i.company
		WHERE i.company = {:company} AND i.deleted_at = ''
		  AND i.reminders_muted = 0
		  AND i.status IN ('posted', 'partial')
		  AND CAST(i.total_cents AS INTEGER) > CAST(i.amount_paid_cents AS INTEGER) + COALESCE(CAST(i.reconciled_cents AS INTEGER), 0)
		  AND c.deleted_at = '' AND trim(c.email) != ''
		  AND ({:include} = 1 OR c.reminder_emails_enabled = 1)
	)
	SELECT due.invoice_id, due.invoice_no, due.invoice_public, due.contact_id, due.contact_name, due.email,
		due.reminder_emails_enabled, due.due_date, due.currency_code, due.balance_cents, due.tier_id,
		t.offset_days, t.tier_order, t.subject, t.body,
		COALESCE((
			SELECT MAX(COALESCE(o.terminal_at, o.updated)) FROM ll_outbox o
			WHERE o.company = {:company} AND o.kind = {:kind}
			  AND o.dedupe_key LIKE 'invoice-reminder:' || due.invoice_id || ':%'
		), '') AS last_reminder_at
	FROM due JOIN reminder_tiers t ON t.id = due.tier_id
	WHERE due.tier_id IS NOT NULL
	  AND NOT EXISTS (
		SELECT 1 FROM ll_outbox o
		WHERE o.company = {:company} AND o.kind = {:kind}
		  AND o.dedupe_key = 'invoice-reminder:' || due.invoice_id || ':' || due.tier_id
	  )
	ORDER BY due.due_date, due.invoice_no
`

func sendReminderNow(e *core.RequestEvent, policy *access.Access) error {
	tenant, err := authorizeSectionRoute(e, policy, auth.SectionCustomers)
	if err != nil {
		return err
	}
	publicID, err := positivePublicID(e.Request.PathValue("invoice"))
	if err != nil {
		return e.NotFoundError("The requested invoice wasn't found.", nil)
	}
	invoice, err := e.App.FindFirstRecordByFilter("invoices",
		"company = {:company} && public_id = {:id} && deleted_at = ''",
		dbx.Params{"company": tenant.Company.Id, "id": publicID})
	if err != nil {
		return e.NotFoundError("The requested invoice wasn't found.", nil)
	}
	today := workspaceToday(tenant.Company)
	rows, err := loadDueReminders(e, tenant.Company.Id, today, true)
	if err != nil {
		return e.InternalServerError("Couldn't load payment reminders.", err)
	}
	tierID := ""
	for _, row := range rows {
		if row.InvoicePublicID == publicID {
			tierID = row.TierID
			break
		}
	}
	if tierID == "" {
		return e.BadRequestError("No reminder is due for this invoice.", nil)
	}
	receipt, err := jobs.Enqueue(e.App, jobs.Outbox, jobs.Intent{
		CompanyID: tenant.Company.Id,
		Kind:      maintenance.ReminderEmailKind,
		DedupeKey: "invoice-reminder:" + invoice.Id + ":" + tierID,
		Payload: maintenance.ReminderEmail{
			InvoiceID:   invoice.Id,
			TierID:      tierID,
			BypassOptIn: true,
		},
	})
	if errors.Is(err, jobs.ErrDedupeConflict) {
		return e.JSON(http.StatusOK, map[string]any{
			"invoice_id": publicID,
			"tier_id":    tierID,
			"queued":     false,
			"reason":     "already_queued",
		})
	}
	if err != nil {
		return e.InternalServerError("Couldn't queue the reminder.", err)
	}
	return e.JSON(http.StatusOK, map[string]any{
		"invoice_id": publicID,
		"tier_id":    tierID,
		"queued":     receipt.Created,
		"reason":     map[bool]string{true: "queued", false: "already_queued"}[receipt.Created],
	})
}

func snoozeReminder(e *core.RequestEvent, policy *access.Access) error {
	tenant, err := authorizeSectionRoute(e, policy, auth.SectionCustomers)
	if err != nil {
		return err
	}
	publicID, err := positivePublicID(e.Request.PathValue("invoice"))
	if err != nil {
		return e.NotFoundError("The requested invoice wasn't found.", nil)
	}
	invoice, err := e.App.FindFirstRecordByFilter("invoices",
		"company = {:company} && public_id = {:id} && deleted_at = ''",
		dbx.Params{"company": tenant.Company.Id, "id": publicID})
	if err != nil {
		return e.NotFoundError("The requested invoice wasn't found.", nil)
	}
	invoice.Set("reminders_muted", true)
	if err := e.App.Save(invoice); err != nil {
		return e.InternalServerError("Couldn't turn reminders off for this invoice.", err)
	}
	return e.JSON(http.StatusOK, map[string]any{"invoice_id": publicID, "reminders_muted": true})
}

func disableContactReminders(e *core.RequestEvent, policy *access.Access) error {
	tenant, err := authorizeSectionRoute(e, policy, auth.SectionCustomers)
	if err != nil {
		return err
	}
	publicID, err := positivePublicID(e.Request.PathValue("contact"))
	if err != nil {
		return e.NotFoundError("The requested contact wasn't found.", nil)
	}
	// The contact form writes the same flag, so refuse while someone else has it
	// open (EditLockManager::guardWrite in the Laravel worklist).
	err = e.App.RunInTransaction(func(tx core.App) error {
		contact, err := tx.FindFirstRecordByFilter("contacts",
			"company = {:company} && public_id = {:id} && deleted_at = ''",
			dbx.Params{"company": tenant.Company.Id, "id": publicID})
		if err != nil {
			return err
		}
		finish, err := beginStaffActionLease(e, tx, tenant, editlock.ResourceContacts, contact.Id)
		if err != nil {
			return err
		}
		contact.Set("reminder_emails_enabled", false)
		if err := tx.Save(contact); err != nil {
			return err
		}
		if finish != nil {
			return finish(tx)
		}
		return nil
	})
	if err != nil {
		return staffActionLeaseError(e, err)
	}
	return e.JSON(http.StatusOK, map[string]any{"contact_id": publicID, "reminder_emails_enabled": false})
}
