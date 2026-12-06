package stripe

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestStripeClientOAuthCheckoutAndExpandedFee(t *testing.T) {
	expiry := time.Now().Add(2 * time.Hour).Truncate(time.Second)
	var checkoutRequests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key, password, ok := r.BasicAuth()
		if !ok || key != "sk_offline" || password != "" {
			t.Errorf("missing platform authentication")
		}
		w.Header().Set("Content-Type", "application/json")
		if err := r.ParseForm(); err != nil {
			t.Errorf("parse Stripe API request: %v", err)
		}
		switch r.Method + " " + r.URL.Path {
		case "POST /oauth/token":
			if r.Form.Get("code") != "ac_offline" || r.Form.Get("grant_type") != "authorization_code" || r.Header.Get("Stripe-Account") != "" {
				t.Errorf("bad OAuth request: %v", r.Form)
			}
			fmt.Fprint(w, `{"stripe_user_id":"acct_offline","access_token":"discard-me","refresh_token":"discard-me"}`)
		case "POST /v1/checkout/sessions":
			for key, want := range map[string]string{
				"mode":                          "payment",
				"payment_method_types[]":        "card",
				"adaptive_pricing[enabled]":     "false",
				"locale":                        "en",
				"success_url":                   "https://books.test/pay/ledger",
				"cancel_url":                    "https://books.test/pay/ledger/pay",
				"metadata[lineledger_checkout]": "attempt",
				"payment_intent_data[metadata][lineledger_checkout]": "attempt",
				"line_items[0][price_data][unit_amount]":             "10000",
				"line_items[0][price_data][currency]":                "usd",
				"expires_at":                                         strconv.FormatInt(expiry.Unix(), 10),
			} {
				if got := r.Form.Get(key); got != want {
					t.Errorf("Checkout %s = %q, want %q", key, got, want)
				}
			}
			if r.Header.Get("Idempotency-Key") != "attempt" || r.Header.Get("Stripe-Account") != "acct_offline" {
				t.Errorf("missing Stripe account or Idempotency-Key")
			}
			if checkoutRequests.Add(1) == 1 {
				w.WriteHeader(http.StatusConflict)
				fmt.Fprint(w, `{"error":{"code":"idempotency_key_in_use"}}`)
				return
			}
			fmt.Fprint(w, `{"id":"cs_offline","url":"https://checkout.stripe.com/c/pay/cs_offline","currency":"usd","amount_total":10000}`)
		case "GET /v1/checkout/sessions/cs_offline":
			if r.Header.Get("Stripe-Account") != "acct_offline" {
				t.Errorf("session lookup missing Stripe account")
			}
			fmt.Fprint(w, `{"id":"cs_offline","payment_status":"paid","payment_intent":"pi_offline","currency":"usd","amount_total":10000}`)
		case "GET /v1/payment_intents/pi_offline":
			if r.Header.Get("Stripe-Account") != "acct_offline" || r.Form.Get("expand[]") != "latest_charge.balance_transaction" {
				t.Errorf("intent lookup missing account or fee expansion")
			}
			fmt.Fprint(w, `{"id":"pi_offline","status":"succeeded","amount_received":10000,"currency":"usd","latest_charge":{"balance_transaction":{"fee":290,"currency":"usd"}}}`)
		default:
			t.Errorf("unexpected provider request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	client := NewClient(Config{Secret: "sk_offline"})
	client.apiURL, client.connectURL = server.URL, server.URL
	account, err := client.ExchangeCode(t.Context(), "ac_offline")
	if err != nil || account != "acct_offline" {
		t.Fatalf("exchange = %s, %v", account, err)
	}
	checkout, err := client.CreateCheckout(t.Context(), CheckoutRequest{
		Account: account, Attempt: "attempt", Currency: "USD", Amount: 10000, ExpiresAt: expiry, ReturnURL: "https://books.test/pay/ledger",
	})
	if err != nil || checkout.ID != "cs_offline" || checkoutRequests.Load() != 2 {
		t.Fatalf("Checkout = %+v, %v, requests=%d", checkout, err, checkoutRequests.Load())
	}
	session, err := client.RetrieveCheckout(t.Context(), account, checkout.ID)
	if err != nil || session.Status != "paid" || session.Intent != "pi_offline" {
		t.Fatalf("session = %+v, %v", session, err)
	}
	intent, err := client.RetrieveIntent(t.Context(), account, session.Intent)
	if err != nil || intent.LatestCharge == nil || intent.LatestCharge.BalanceTransaction == nil || intent.LatestCharge.BalanceTransaction.Fee != 290 {
		t.Fatalf("intent = %+v, %v", intent, err)
	}
}

func TestStripeClientSanitizesProviderErrors(t *testing.T) {
	for _, tc := range []struct {
		name      string
		status    int
		errorCode string
		revoked   bool
	}{
		{"permission", 403, "permission", true},
		{"invalid account", 400, "account_invalid", true},
		{"transient", 500, "outage", false},
		{"redirect", 307, "redirect", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var requests atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				w.Header().Set("Location", "/redirected")
				w.WriteHeader(tc.status)
				fmt.Fprintf(w, `{"error":{"code":%q,"message":"sensitive-provider-output"}}`, tc.errorCode)
			}))
			defer server.Close()
			client := NewClient(Config{Secret: "sk_offline"})
			client.apiURL = server.URL
			_, err := client.RetrieveIntent(t.Context(), "acct_offline", "pi_offline")
			if err == nil || errors.Is(err, ErrRevoked) != tc.revoked || strings.Contains(err.Error(), "sensitive-provider-output") || requests.Load() != 1 {
				t.Fatalf("error = %v, requests=%d", err, requests.Load())
			}
		})
	}
}
