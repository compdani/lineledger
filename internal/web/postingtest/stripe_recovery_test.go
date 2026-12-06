package postingtest

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/compdani/lineledger/internal/stripe"
)

// Money taken by a checkout this server issued is recorded even when the
// company was suspended, or its Stripe account linked to another company since.
func TestStripePaymentSurvivesSuspensionAndRelinkedAccount(t *testing.T) {
	f := stripeFixture(t, stripeTestSecret)
	invoice := f.invoice(t, f.contact, 12401, 10000, "2026-02-01")
	attempt := f.checkout(t, 10000)
	f.settle(t, attempt, "usd", 10000, 290)
	f.company.Set("stripe_account_id", "")
	f.company.Set("active", false)
	if err := f.app.Save(f.company); err != nil {
		t.Fatal(err)
	}
	f.makeCompany(t, "relinked", "acct_linked")
	f.hook(t, stripeIntentEvent("evt_moved", "acct_linked", attempt, "usd", 10000))
	f.startWorker(t)
	f.waitJob(t, "evt_moved", "queued")
	stripeRows(t, f.app, "SELECT COUNT(*) FROM customer_receipts", nil, 0)
	f.company.Set("active", true)
	if err := f.app.Save(f.company); err != nil {
		t.Fatal(err)
	}
	f.retryEvent(t, "evt_moved")
	f.waitJob(t, "evt_moved", "completed")
	f.assertPayment(t, 10000, 290, map[string]int64{invoice.Id: 10000})
}

// An event for a suspended company stays on record and can be replayed.
func TestStripeSuspendedCompanyKeepsItsEvent(t *testing.T) {
	f := stripeFixture(t, stripeTestSecret)
	f.company.Set("active", false)
	if err := f.app.Save(f.company); err != nil {
		t.Fatal(err)
	}
	f.hook(t, stripeIntentEvent("evt_suspended", "acct_linked", "unknownattempt1", "usd", 10000))
	stripeRows(t, f.app, "SELECT COUNT(*) FROM ll_jobs WHERE company = {:company}", dbx.Params{"company": f.company.Id}, 1)
}

// Stripe may publish the fee after the payment. The fee journal must not be
// lost, and a fee that never arrives must not lose the payment.
func TestStripePaymentWaitsForItsFee(t *testing.T) {
	for name, arrives := range map[string]bool{"late": true, "never": false} {
		t.Run(name, func(t *testing.T) {
			f := stripeFixture(t, stripeTestSecret)
			invoice := f.invoice(t, f.contact, 12401, 10000, "2026-02-01")
			attempt := f.checkout(t, 10000)
			f.settle(t, attempt, "usd", 10000, 290)
			charge := f.provider.intent.LatestCharge
			f.provider.intent.LatestCharge = nil
			f.hook(t, stripeIntentEvent("evt_fee", "acct_linked", attempt, "usd", 10000))
			f.startWorker(t)
			f.waitJob(t, "evt_fee", "queued")
			stripeRows(t, f.app, "SELECT COUNT(*) FROM customer_receipts", nil, 0)
			fee := int64(0)
			if arrives {
				f.provider.mu.Lock()
				f.provider.intent.LatestCharge = charge
				f.provider.mu.Unlock()
				fee = 290
			} else if _, err := f.app.NonconcurrentDB().NewQuery("UPDATE ll_jobs SET attempts = 5 WHERE dedupe_key = 'stripe.event:evt_fee'").Execute(); err != nil {
				t.Fatal(err)
			}
			f.retryEvent(t, "evt_fee")
			f.waitJob(t, "evt_fee", "completed")
			f.assertPayment(t, 10000, fee, map[string]int64{invoice.Id: 10000})
		})
	}
}

// A merchant can copy our metadata onto another payment of the same account.
// Only the payment of the session this server created may post.
func TestStripeCopiedMetadataCannotPost(t *testing.T) {
	f := stripeFixture(t, stripeTestSecret)
	f.invoice(t, f.contact, 12401, 10000, "2026-02-01")
	attempt := f.checkout(t, 10000)
	f.settle(t, attempt, "usd", 10000, 290)
	f.provider.intent.ID = "pi_unrelated"
	f.hook(t, strings.Replace(stripeIntentEvent("evt_copied", "acct_linked", attempt, "usd", 10000), "pi_offline", "pi_unrelated", 1))
	f.startWorker(t)
	f.waitJob(t, "evt_copied", "failed")
	stripeRows(t, f.app, "SELECT COUNT(*) FROM customer_receipts", nil, 0)
}

// An invoice posted after the checkout is not part of what the customer paid.
func TestStripePaymentAppliesOnlyToItsCheckout(t *testing.T) {
	f := stripeFixture(t, stripeTestSecret)
	invoice := f.invoice(t, f.contact, 12401, 10000, "2026-02-01")
	attempt := f.checkout(t, 10000)
	f.settle(t, attempt, "usd", 10000, 290)
	later := f.invoice(t, f.contact, 12402, 10000, "2025-01-01")
	f.hook(t, stripeIntentEvent("evt_scope", "acct_linked", attempt, "usd", 10000))
	f.startWorker(t)
	f.waitJob(t, "evt_scope", "completed")
	f.assertPayment(t, 10000, 290, map[string]int64{invoice.Id: 10000})
	f.assertInvoice(t, later, "posted", 0)
}

// A connection replaced while Stripe creates the session gets no payment link.
func TestStripeCheckoutRefusedWhenReconnectedMeanwhile(t *testing.T) {
	f := stripeFixture(t, stripeTestSecret)
	f.invoice(t, f.contact, 12401, 10000, "2026-02-01")
	f.provider.onCreate = func() {
		f.company.Set("stripe_connected_at", time.Now())
		if err := f.app.Save(f.company); err != nil {
			t.Error(err)
		}
	}
	f.request(t, "POST", "/pay/stripe-co/pay", "{}", f.customerToken, 503)
	stripeRows(t, f.app, "SELECT COUNT(*) FROM ll_stripe_checkouts WHERE stripe_session_id != ''", nil, 0)
}

// A state is spent by its first use, even when Stripe then refuses the code.
func TestStripeStateIsSpentByAFailedExchange(t *testing.T) {
	f := stripeFixture(t, stripeTestSecret)
	policy := f.policy
	user, err := f.app.FindRecordById("users", f.staff.Id)
	if err != nil {
		t.Fatal(err)
	}
	principal, err := policy.ResolvePrincipal(f.app, user)
	if err != nil {
		t.Fatal(err)
	}
	tenant, err := policy.AuthorizeCompanyBySlug(f.app, principal, "stripe-co", stripe.OwnerOptions)
	if err != nil {
		t.Fatal(err)
	}
	location, err := f.service.BeginConnect(f.app, tenant)
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(location)
	state := u.Query().Get("state")
	f.provider.exchangeErr = errors.New("refused")
	if _, err := f.service.FinishConnect(context.Background(), f.app, principal, state, "ac_first", false); err == nil {
		t.Fatal("refused exchange succeeded")
	}
	f.provider.exchangeErr = nil
	if _, err := f.service.FinishConnect(context.Background(), f.app, principal, state, "ac_second", false); !errors.Is(err, stripe.ErrState) {
		t.Fatalf("reused state = %v", err)
	}
	if f.provider.exchanges != 1 {
		t.Fatalf("exchanges = %d", f.provider.exchanges)
	}
}
