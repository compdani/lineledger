package maintenance

import (
	"context"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/jobs"
)

// TestIntegrityAlertRecipients locks Laravel's AlertRecipients order: the
// dedicated ledger-integrity address wins, a blank dedicated address falls
// back to the FX address, and with neither set every active verified site
// admin is told.
func TestIntegrityAlertRecipients(t *testing.T) {
	app := maintenanceApp(t)
	t.Setenv("LEDGER_INTEGRITY_ALERT_EMAIL", "")
	t.Setenv("EXCHANGE_RATE_HEALTH_ALERT_EMAIL", "")

	col, err := app.FindCollectionByNameOrId("users")
	if err != nil {
		t.Fatal(err)
	}
	admin := core.NewRecord(col)
	admin.Set("name", "Ops Admin")
	admin.Set("email", "admin@example.test")
	admin.Set("password", "Password!12345")
	admin.Set("site_admin", true)
	admin.Set("active", true)
	admin.Set("verified", true)
	if err := app.Save(admin); err != nil {
		t.Fatal(err)
	}

	// None of these three may be told.
	for name, fields := range map[string]map[string]any{
		"unverified": {"site_admin": true, "active": true, "verified": false},
		"inactive":   {"site_admin": true, "active": false, "verified": true},
		"ordinary":   {"site_admin": false, "active": true, "verified": true},
	} {
		user := core.NewRecord(col)
		user.Set("name", name)
		user.Set("email", name+"@example.test")
		user.Set("password", "Password!12345")
		for field, value := range fields {
			user.Set(field, value)
		}
		if err := app.Save(user); err != nil {
			t.Fatal(err)
		}
	}
	recipients, err := IntegrityAlertRecipients(app)
	if err != nil || len(recipients) != 1 || recipients[0] != "admin@example.test" {
		t.Fatalf("admin fallback = %v, err %v", recipients, err)
	}

	t.Setenv("EXCHANGE_RATE_HEALTH_ALERT_EMAIL", "fx@example.test")
	recipients, err = IntegrityAlertRecipients(app)
	if err != nil || len(recipients) != 1 || recipients[0] != "fx@example.test" {
		t.Fatalf("fx fallback = %v, err %v", recipients, err)
	}

	t.Setenv("LEDGER_INTEGRITY_ALERT_EMAIL", "ledger@example.test")
	recipients, err = IntegrityAlertRecipients(app)
	if err != nil || len(recipients) != 1 || recipients[0] != "ledger@example.test" {
		t.Fatalf("dedicated recipient = %v, err %v", recipients, err)
	}
}

// Each admin and each company gets its own message for the same night.
func TestIntegrityAlertGoesToEveryAdminAndCompany(t *testing.T) {
	app := maintenanceApp(t)
	t.Setenv("LEDGER_INTEGRITY_ALERT_EMAIL", "")
	t.Setenv("EXCHANGE_RATE_HEALTH_ALERT_EMAIL", "")
	siteAdmin(t, app, "one@example.test")
	siteAdmin(t, app, "two@example.test")
	col, err := app.FindCollectionByNameOrId("companies")
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, slug := range []string{"alert-one", "alert-two"} {
		company := core.NewRecord(col)
		for field, value := range map[string]any{"name": slug, "slug": slug, "active": true, "currency_code": "USD", "timezone": "UTC", "fiscal_year_start_month": 1} {
			company.Set(field, value)
		}
		if err := app.Save(company); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, company.Id)
	}
	for range 2 {
		for _, id := range ids {
			if _, err := QueueIntegrityAlert(context.Background(), app, id, "2026-11-29", []string{"x: y"}, time.Now()); err != nil {
				t.Fatal(err)
			}
		}
	}
	rows, err := app.FindAllRecords(string(jobs.Outbox))
	if err != nil || len(rows) != 4 {
		t.Fatalf("messages = %d, %v; want 2 admins x 2 companies", len(rows), err)
	}
	told := map[string]bool{}
	for _, row := range rows {
		told[row.GetString("company")+" "+row.GetString("payload")] = true
	}
	if len(told) != 4 {
		t.Fatalf("distinct messages = %d", len(told))
	}
}
