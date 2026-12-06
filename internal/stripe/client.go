// Package stripe integrates Stripe Connect Standard accounts with the portal.
package stripe

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	ClientID      string
	Secret        string
	WebhookSecret string
}

func EnvConfig() Config {
	return Config{
		ClientID:      strings.TrimSpace(os.Getenv("STRIPE_CLIENT_ID")),
		Secret:        strings.TrimSpace(os.Getenv("STRIPE_SECRET")),
		WebhookSecret: strings.TrimSpace(os.Getenv("STRIPE_WEBHOOK_SECRET")),
	}
}

type Provider interface {
	ExchangeCode(context.Context, string) (string, error)
	CreateCheckout(context.Context, CheckoutRequest) (CheckoutSession, error)
	RetrieveCheckout(context.Context, string, string) (CheckoutSession, error)
	RetrieveIntent(context.Context, string, string) (PaymentIntent, error)
}

type CheckoutRequest struct {
	Account, Attempt, Currency, ReturnURL string
	Amount                                int64
	ExpiresAt                             time.Time
}

type CheckoutSession struct {
	ID       string `json:"id"`
	URL      string `json:"url"`
	Intent   string `json:"payment_intent"`
	Status   string `json:"payment_status"`
	Amount   int64  `json:"amount_total"`
	Currency string `json:"currency"`
}

type PaymentIntent struct {
	ID             string `json:"id"`
	Status         string `json:"status"`
	Amount         int64  `json:"amount"`
	AmountReceived int64  `json:"amount_received"`
	Currency       string `json:"currency"`
	Metadata       struct {
		Attempt string `json:"lineledger_checkout"`
	} `json:"metadata"`
	LatestCharge *struct {
		BalanceTransaction *struct {
			Fee      int64  `json:"fee"`
			Currency string `json:"currency"`
		} `json:"balance_transaction"`
	} `json:"latest_charge"`
}

type Client struct {
	secret, apiURL, connectURL string
	http                       *http.Client
}

func NewClient(config Config) *Client {
	return &Client{
		secret:     config.Secret,
		apiURL:     "https://api.stripe.com",
		connectURL: "https://connect.stripe.com",
		http: &http.Client{
			Timeout:       12 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
}

var ErrRevoked = errors.New("Stripe connected-account access revoked")
var errIdempotencyInUse = errors.New("Stripe idempotent request is in progress")

func (c *Client) ExchangeCode(ctx context.Context, code string) (string, error) {
	var response struct {
		Account string `json:"stripe_user_id"`
	}
	err := c.request(ctx, http.MethodPost, c.connectURL+"/oauth/token", "", "", url.Values{
		"grant_type": {"authorization_code"},
		"code":       {code},
	}, &response)
	if err == nil && !validID(response.Account, "acct_") {
		err = errors.New("Stripe returned an invalid account ID")
	}
	return response.Account, err
}

func (c *Client) CreateCheckout(ctx context.Context, input CheckoutRequest) (CheckoutSession, error) {
	form := url.Values{
		"mode":                          {"payment"},
		"payment_method_types[]":        {"card"},
		"adaptive_pricing[enabled]":     {"false"},
		"locale":                        {"en"},
		"success_url":                   {input.ReturnURL},
		"cancel_url":                    {input.ReturnURL + "/pay"},
		"expires_at":                    {strconv.FormatInt(input.ExpiresAt.Unix(), 10)},
		"metadata[lineledger_checkout]": {input.Attempt},
		"payment_intent_data[metadata][lineledger_checkout]": {input.Attempt},
		"line_items[0][quantity]":                            {"1"},
		"line_items[0][price_data][currency]":                {strings.ToLower(input.Currency)},
		"line_items[0][price_data][unit_amount]":             {strconv.FormatInt(input.Amount, 10)},
		"line_items[0][price_data][product_data][name]":      {"Invoice balance"},
	}
	var response CheckoutSession
	var err error
	for attempt := 0; attempt < 3; attempt++ {
		err = c.request(ctx, http.MethodPost, c.apiURL+"/v1/checkout/sessions", input.Account, input.Attempt, form, &response)
		if !errors.Is(err, errIdempotencyInUse) || attempt == 2 {
			break
		}
		select {
		case <-ctx.Done():
			return CheckoutSession{}, ctx.Err()
		case <-time.After(time.Duration(attempt+1) * 200 * time.Millisecond):
		}
	}
	if err == nil {
		u, parseErr := url.Parse(response.URL)
		if parseErr != nil || u.Scheme != "https" || u.Host != "checkout.stripe.com" || u.User != nil ||
			!validID(response.ID, "cs_") || response.Amount != input.Amount || !strings.EqualFold(response.Currency, input.Currency) {
			err = errors.New("Stripe returned an invalid checkout session")
		}
	}
	return response, err
}

func (c *Client) RetrieveCheckout(ctx context.Context, account, id string) (CheckoutSession, error) {
	var result CheckoutSession
	if !validID(id, "cs_") {
		return result, errors.New("invalid Stripe checkout session ID")
	}
	err := c.request(ctx, http.MethodGet, c.apiURL+"/v1/checkout/sessions/"+id, account, "", nil, &result)
	return result, err
}

func (c *Client) RetrieveIntent(ctx context.Context, account, id string) (PaymentIntent, error) {
	var result PaymentIntent
	if !validID(id, "pi_") {
		return result, errors.New("invalid Stripe payment intent ID")
	}
	endpoint := c.apiURL + "/v1/payment_intents/" + id + "?expand%5B%5D=latest_charge.balance_transaction"
	err := c.request(ctx, http.MethodGet, endpoint, account, "", nil, &result)
	return result, err
}

func (c *Client) request(ctx context.Context, method, endpoint, account, key string, form url.Values, result any) error {
	if c.secret == "" {
		return errors.New("Stripe API is unconfigured")
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return errors.New("could not construct Stripe API request")
	}
	// Pinned so the account's own default version cannot change the responses.
	req.Header.Set("Stripe-Version", "2025-03-31.basil")
	req.SetBasicAuth(c.secret, "")
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if account != "" {
		req.Header.Set("Stripe-Account", account)
	}
	if key != "" {
		req.Header.Set("Idempotency-Key", key)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return errors.New("Stripe API request failed")
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, (1<<20)+1))
	if err != nil || len(body) > 1<<20 {
		return errors.New("could not read Stripe API response")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var failure struct {
			Error struct {
				Code string `json:"code"`
			} `json:"error"`
		}
		_ = json.Unmarshal(body, &failure)
		if key != "" && resp.StatusCode == http.StatusConflict && failure.Error.Code == "idempotency_key_in_use" {
			return errIdempotencyInUse
		}
		if account != "" && (resp.StatusCode == http.StatusForbidden || failure.Error.Code == "account_invalid") {
			return ErrRevoked
		}
		return errors.New("Stripe declined the API request")
	}
	if err := json.Unmarshal(body, result); err != nil {
		return errors.New("could not decode Stripe API response")
	}
	return nil
}

func validID(id, prefix string) bool {
	if !strings.HasPrefix(id, prefix) || len(id) <= len(prefix) || len(id) > 255 {
		return false
	}
	for _, c := range id[len(prefix):] {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c == '_') {
			return false
		}
	}
	return true
}
