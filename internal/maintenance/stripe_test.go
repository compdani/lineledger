package maintenance

import (
	"strings"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/jobs"
	"github.com/compdani/lineledger/internal/stripe"
)

func TestStripeMailDeliversOwnerNoticeAndPaymentReceipt(t *testing.T) {
	app, messages, stop := recurringMailApp(t)
	defer stop()
	company, contact, _ := recurringMailRecords(t, app, true)
	owner := saveMaintenance(t, app, "users", map[string]any{
		"email": "stripe-owner@example.test", "name": "Owner", "password": "Example!12345", "active": true, "verified": true,
	})
	saveMaintenance(t, app, "company_members", map[string]any{
		"company": company.Id, "user": owner.Id, "role": "owner", "active": true,
	})
	account := saveMaintenance(t, app, "accounts", map[string]any{
		"public_id": 1250, "company": company.Id, "code": "1250", "name": "Stripe Clearing",
		"type": "asset", "subtype": "current_asset", "normal_balance": "debit", "is_active": true,
	})
	receipt := saveMaintenance(t, app, "customer_receipts", map[string]any{
		"company": company.Id, "contact": contact.Id, "public_id": 123, "receipt_no": "REC-STRIPE",
		"receipt_date": "2026-01-01", "status": "posted", "amount_cents": 10000, "deposit_to_account": account.Id,
		"stripe_payment_intent_id": "pi_offline",
	})

	company.Set("stripe_account_id", "acct_offline")
	company.Set("stripe_connected_at", time.Now().Add(-time.Hour))
	company.Set("stripe_disconnected_at", time.Now())
	if err := app.Save(company); err != nil {
		t.Fatal(err)
	}
	current := stripe.BrokenMail{Account: "acct_offline", Generation: company.GetString("stripe_connected_at")}
	for _, in := range []jobs.Intent{
		{CompanyID: company.Id, Kind: stripe.BrokenMailKind, DedupeKey: "broken:old", Payload: stripe.BrokenMail{Account: "acct_old", Generation: current.Generation}},
		{CompanyID: company.Id, Kind: stripe.BrokenMailKind, DedupeKey: "broken:current", Payload: current},
		{CompanyID: company.Id, Kind: stripe.ReceiptMailKind, DedupeKey: "receipt:stripe", Payload: stripe.ReceiptMail{ReceiptID: receipt.Id}},
	} {
		if _, err := jobs.Enqueue(app, jobs.Outbox, in); err != nil {
			t.Fatal(err)
		}
	}
	service := New(app, Settings{})
	if err := service.Bind(); err != nil {
		t.Fatal(err)
	}
	if err := app.OnServe().Trigger(&core.ServeEvent{App: app}); err != nil {
		t.Fatal(err)
	}
	var delivered strings.Builder
	for range 2 {
		select {
		case message := <-messages:
			delivered.WriteString(message + "\n")
		case <-time.After(10 * time.Second):
			t.Fatal("Stripe email did not reach the local SMTP relay")
		}
	}
	for _, fragment := range []string{
		owner.Email(), "reconnect Stripe", "/settings/companies/recurring-books",
		contact.GetString("email"), "100.00 USD", "REC-STRIPE", "/pay/recurring-books",
	} {
		if !strings.Contains(delivered.String(), fragment) {
			t.Errorf("Stripe email missing %q: %s", fragment, delivered.String())
		}
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		row, err := app.FindFirstRecordByFilter("ll_outbox", "dedupe_key = 'broken:old'")
		if err != nil {
			t.Fatal(err)
		}
		if row.GetString("state") == "cancelled" {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("old Stripe connection notice was not cancelled")
}
