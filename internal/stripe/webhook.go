package stripe

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/jobs"
	"github.com/compdani/lineledger/internal/ledger"
)

const (
	intentSucceeded     = "payment_intent.succeeded"
	sessionCompleted    = "checkout.session.completed"
	sessionPaid         = "checkout.session.async_payment_succeeded"
	accountDeauthorized = "account.application.deauthorized"

	// feeAttempts is how many tries a payment waits for its processing fee.
	feeAttempts = 6
)

var (
	ErrUnsigned            = errors.New("invalid Stripe webhook signature or event")
	ErrWebhookUnconfigured = errors.New("Stripe webhook signing secret is unconfigured")
)

type stripeEnvelope struct {
	ID      string `json:"id"`
	Type    string `json:"type"`
	Account string `json:"account"`
	Created int64  `json:"created"`
	Data    struct {
		Object json.RawMessage `json:"object"`
	} `json:"data"`
}

// receivedEvent keeps only the fields needed to verify and apply the effect.
// Stripe object JSON may carry client secrets and customer data.
type receivedEvent struct {
	Type, Account, Attempt, Intent, Session, Currency string
	Amount, Created                                   int64
	Generation, BodyHash                              string
}

func (s *Service) Receive(app core.App, body []byte, signature string, now time.Time) error {
	if s.config.WebhookSecret == "" {
		return ErrWebhookUnconfigured
	}
	if !verifySignature(s.config.WebhookSecret, signature, body, now) {
		return ErrUnsigned
	}
	var envelope stripeEnvelope
	if err := json.Unmarshal(body, &envelope); err != nil || !validID(envelope.ID, "evt_") || len(envelope.ID) > 200 ||
		envelope.Type == "" || len(envelope.Type) > 100 || (envelope.Account != "" && !validID(envelope.Account, "acct_")) {
		return ErrUnsigned
	}
	event := receivedEvent{Type: envelope.Type, Account: envelope.Account, Created: envelope.Created, BodyHash: hash(body)}
	if err := event.project(envelope.Data.Object); err != nil {
		return err
	}
	key := "stripe.event:" + envelope.ID
	return app.RunInTransaction(func(tx core.App) error {
		// A redelivery can arrive after a disconnect. The first verification
		// fixes the event's tenant and processing intent for its entire lifetime.
		_, err := tx.FindFirstRecordByFilter("ll_ingress_events", "dedupe_key = {:key}", dbx.Params{"key": key})
		if err == nil {
			return nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		var companyID string
		if event.Intent != "" && event.Attempt != "" {
			// A checkout this server issued for the signed account names the
			// tenant, whatever happened to the connection since: deauthorized,
			// replaced, or the account linked to another company.
			attempt, err := tx.FindFirstRecordByFilter(checkoutCollection,
				"id = {:id} && stripe_account_id = {:account} && stripe_session_id != ''",
				dbx.Params{"id": event.Attempt, "account": event.Account})
			if err == nil {
				companyID = attempt.GetString("company")
			} else if !errors.Is(err, sql.ErrNoRows) {
				return err
			}
		}
		if companyID == "" && event.Account != "" {
			// A suspended company keeps its event: the job fails visibly and
			// can be replayed, because a redelivery would be deduplicated.
			company, err := tx.FindFirstRecordByFilter(auth.CollectionCompanies, "stripe_account_id = {:account}",
				dbx.Params{"account": event.Account})
			if err == nil {
				companyID = company.Id
				event.Generation = company.GetString("stripe_connected_at")
			} else if !errors.Is(err, sql.ErrNoRows) {
				return err
			}
		}
		receipt, err := jobs.Receive(tx, jobs.Intent{CompanyID: companyID, Kind: "stripe.event", DedupeKey: key, Payload: event})
		if err != nil {
			return err
		}
		if companyID == "" || (event.Intent == "" && event.Type != accountDeauthorized) {
			return nil
		}
		_, err = jobs.Enqueue(tx, jobs.Job, jobs.Intent{
			CompanyID: companyID, Kind: ApplyKind, DedupeKey: key, Payload: receipt.ID, MaxAttempts: 20,
		})
		return err
	})
}

func verifySignature(secret, header string, body []byte, now time.Time) bool {
	var timestamp string
	var signatures []string
	for part := range strings.SplitSeq(header, ",") {
		key, value, ok := strings.Cut(strings.TrimSpace(part), "=")
		if !ok {
			continue
		}
		switch key {
		case "t":
			if timestamp != "" {
				return false
			}
			timestamp = value
		case "v1":
			signatures = append(signatures, value)
		}
	}
	seconds, err := strconv.ParseInt(timestamp, 10, 64)
	if err != nil || seconds < now.Unix()-300 || seconds > now.Unix()+300 {
		return false
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(timestamp + "."))
	mac.Write(body)
	expected := mac.Sum(nil)
	for _, encoded := range signatures {
		actual, err := hex.DecodeString(encoded)
		if err == nil && hmac.Equal(expected, actual) {
			return true
		}
	}
	return false
}

func (event *receivedEvent) project(object json.RawMessage) error {
	switch event.Type {
	case intentSucceeded:
		// Parse only the signed fields used to corroborate the live Intent.
		var intent struct {
			ID             string `json:"id"`
			Amount         int64  `json:"amount"`
			AmountReceived int64  `json:"amount_received"`
			Currency       string `json:"currency"`
			Metadata       struct {
				Attempt string `json:"lineledger_checkout"`
			} `json:"metadata"`
		}
		if err := json.Unmarshal(object, &intent); err != nil || !validID(intent.ID, "pi_") {
			return ErrUnsigned
		}
		event.Amount = intent.AmountReceived
		if event.Amount == 0 {
			event.Amount = intent.Amount
		}
		event.Intent, event.Attempt, event.Currency = intent.ID, intent.Metadata.Attempt, strings.ToUpper(intent.Currency)
	case sessionCompleted, sessionPaid:
		var session struct {
			ID       string `json:"id"`
			Intent   string `json:"payment_intent"`
			Status   string `json:"payment_status"`
			Amount   int64  `json:"amount_total"`
			Currency string `json:"currency"`
			Metadata struct {
				Attempt string `json:"lineledger_checkout"`
			} `json:"metadata"`
		}
		if err := json.Unmarshal(object, &session); err != nil || !validID(session.ID, "cs_") {
			return ErrUnsigned
		}
		event.Session = session.ID
		if session.Status == "paid" && validID(session.Intent, "pi_") {
			event.Intent, event.Attempt = session.Intent, session.Metadata.Attempt
			event.Amount, event.Currency = session.Amount, strings.ToUpper(session.Currency)
		}
	}
	if len(event.Attempt) > 64 || len(event.Currency) > 3 {
		return ErrUnsigned
	}
	return nil
}

func (s *Service) Apply(ctx context.Context, app core.App, lease *jobs.Lease) error {
	work := lease.Work()
	var receiptID string
	if err := json.Unmarshal(work.Payload, &receiptID); err != nil || receiptID == "" || work.CompanyID == "" {
		return jobs.ErrPermanent
	}
	row, err := app.FindFirstRecordByFilter("ll_ingress_events",
		"company = {:company} && id = {:id} && kind = 'stripe.event'",
		dbx.Params{"company": work.CompanyID, "id": receiptID})
	if err != nil {
		return err
	}
	var event receivedEvent
	if err := json.Unmarshal([]byte(row.GetString("payload")), &event); err != nil {
		return jobs.ErrPermanent
	}
	if event.Type == accountDeauthorized {
		return lease.Transaction(func(tx core.App) error {
			return applyDeauthorization(tx, work.CompanyID, event)
		})
	}
	if event.Attempt == "" {
		// Connect delivers all payments from an account, including unrelated
		// activity in the merchant's Stripe dashboard.
		return nil
	}

	attempt, err := findCheckout(app, work.CompanyID, event)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	exists, err := hasReceipt(app, work.CompanyID, event.Intent)
	if err != nil || exists {
		return err
	}
	sessionID := attempt.GetString("stripe_session_id")
	if sessionID == "" || (event.Session != "" && event.Session != sessionID) {
		return nil
	}
	session, err := s.provider.RetrieveCheckout(ctx, event.Account, sessionID)
	if err != nil {
		return err
	}
	if session.ID != sessionID {
		return jobs.ErrPermanent
	}
	// Stripe can publish the PaymentIntent event before Checkout reflects it.
	if session.Status != "paid" {
		return errors.New("Stripe checkout settlement is not yet visible")
	}
	if session.Intent != event.Intent || !strings.EqualFold(session.Currency, event.Currency) || session.Amount != attempt.GetInt64("amount_cents") ||
		(event.Session != "" && session.Amount != event.Amount) {
		return jobs.ErrPermanent
	}
	intent, err := s.provider.RetrieveIntent(ctx, event.Account, event.Intent)
	if err != nil {
		return err
	}
	currency := strings.ToUpper(intent.Currency)
	amount := intent.AmountReceived
	if amount == 0 {
		amount = intent.Amount
	}
	if intent.ID != event.Intent || intent.Status != "succeeded" || intent.Metadata.Attempt != event.Attempt ||
		currency != event.Currency || currency != "USD" || (event.Session == "" && amount != event.Amount) ||
		amount <= 0 || amount > session.Amount {
		return jobs.ErrPermanent
	}
	// Stripe can settle the fee after the event. Wait for it, then record the
	// payment without one rather than not at all.
	if (intent.LatestCharge == nil || intent.LatestCharge.BalanceTransaction == nil) && work.Attempt < feeAttempts {
		return errors.New("Stripe processing fee is not yet available")
	}
	var fee int64
	if charge := intent.LatestCharge; charge != nil && charge.BalanceTransaction != nil {
		fee = charge.BalanceTransaction.Fee
		if fee < 0 || (fee > 0 && !strings.EqualFold(charge.BalanceTransaction.Currency, currency)) {
			return jobs.ErrPermanent
		}
	}
	return lease.TransactionAsWorker(func(tx core.App, actor *access.Principal) error {
		attempt, err := findCheckout(tx, work.CompanyID, event)
		if err != nil {
			return err
		}
		if attempt.GetString("currency_code") != currency || attempt.GetString("stripe_session_id") != sessionID {
			return jobs.ErrPermanent
		}
		var invoiceIDs []string
		if err := json.Unmarshal([]byte(attempt.GetString("invoice_ids")), &invoiceIDs); err != nil || len(invoiceIDs) == 0 {
			return jobs.ErrPermanent
		}
		result, err := ledger.NewService(tx, s.policy).RecordStripePayment(ctx, actor, work.CompanyID, ledger.StripePayment{
			IntentID: intent.ID, ContactID: attempt.GetString("contact"), Currency: currency,
			InvoiceIDs: invoiceIDs, Amount: amount, Fee: fee,
		})
		if err != nil || result.RecordID == "" {
			return err
		}
		_, err = jobs.Enqueue(tx, jobs.Outbox, jobs.Intent{
			CompanyID: work.CompanyID, Kind: ReceiptMailKind, DedupeKey: "stripe.receipt:" + result.RecordID,
			Payload: ReceiptMail{ReceiptID: result.RecordID},
		})
		return err
	})
}

func findCheckout(app core.App, company string, event receivedEvent) (*core.Record, error) {
	return app.FindFirstRecordByFilter(checkoutCollection,
		"company = {:company} && stripe_account_id = {:account} && id = {:id}",
		dbx.Params{"company": company, "account": event.Account, "id": event.Attempt})
}

func hasReceipt(app core.App, company, intent string) (bool, error) {
	_, err := app.FindFirstRecordByFilter(ledger.CollectionCustomerReceipts, "company = {:company} && stripe_payment_intent_id = {:intent}",
		dbx.Params{"company": company, "intent": intent})
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

func applyDeauthorization(tx core.App, companyID string, event receivedEvent) error {
	company, err := tx.FindFirstRecordByFilter(auth.CollectionCompanies,
		"id = {:company} && stripe_account_id = {:account} && stripe_connected_at = {:generation}",
		dbx.Params{"company": companyID, "account": event.Account, "generation": event.Generation})
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	// The provider timestamp has second precision. Treat an event in the
	// connection's own second as ambiguous and preserve the newer link.
	if event.Created <= 0 || event.Created <= company.GetDateTime("stripe_connected_at").Time().Unix() {
		return nil
	}
	company.Set("stripe_account_id", "")
	company.Set("stripe_connected_at", "")
	return tx.Save(company)
}
