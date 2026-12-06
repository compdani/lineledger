package postingtest

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/apis"
	"ganigeorgiev.com/pocketbase/pocketbase/core"

	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/jobs"
	"github.com/compdani/lineledger/internal/ledger"
	"github.com/compdani/lineledger/internal/stripe"
	"github.com/compdani/lineledger/internal/web"
)

const stripeTestSecret = "whsec_offline"

type stripeTestProvider struct {
	mu                sync.Mutex
	exchanges         int
	createErr         error
	exchangeErr       error
	onCreate          func()
	lastCheckout      stripe.CheckoutRequest
	keys              map[string]bool
	intent            stripe.PaymentIntent
	session           stripe.CheckoutSession
	requestedAccounts []string
}

func (p *stripeTestProvider) ExchangeCode(_ context.Context, _ string) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.exchanges++
	return "acct_linked", p.exchangeErr
}

func (p *stripeTestProvider) CreateCheckout(_ context.Context, input stripe.CheckoutRequest) (stripe.CheckoutSession, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.lastCheckout = input
	if p.onCreate != nil {
		p.onCreate()
	}
	p.keys[input.Attempt] = true
	return stripe.CheckoutSession{
		ID: "cs_" + input.Attempt, URL: "https://checkout.stripe.com/c/pay/" + input.Attempt,
		Amount: input.Amount, Currency: input.Currency,
	}, p.createErr
}

func (p *stripeTestProvider) RetrieveCheckout(_ context.Context, account, _ string) (stripe.CheckoutSession, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.requestedAccounts = append(p.requestedAccounts, account)
	return p.session, nil
}

func (p *stripeTestProvider) RetrieveIntent(_ context.Context, account, _ string) (stripe.PaymentIntent, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.requestedAccounts = append(p.requestedAccounts, account)
	return p.intent, nil
}

type stripeTestEnv struct {
	*portalTestEnv
	service          *stripe.Service
	provider         *stripeTestProvider
	policy           *access.Access
	company, contact *core.Record
	customerToken    string
}

func stripeFixture(t *testing.T, signingSecret string) *stripeTestEnv {
	t.Helper()
	base := newPortalTestEnv(t)
	policy := access.New()
	provider := &stripeTestProvider{keys: make(map[string]bool)}
	service := stripe.New(stripe.Config{ClientID: "ca_offline", Secret: "sk_offline", WebhookSecret: signingSecret}, provider, policy)
	f := &stripeTestEnv{portalTestEnv: base, service: service, provider: provider, policy: policy}
	f.company = f.makeCompany(t, "stripe-co", "acct_linked")
	f.contact, f.customerToken = f.makeCustomer(t, f.company, 12101)
	f.bindRouter(t)
	return f
}

func (f *stripeTestEnv) bindRouter(t *testing.T) {
	t.Helper()
	router, err := apis.NewRouter(f.app)
	if err != nil {
		t.Fatal(err)
	}
	journals := ledger.NewService(f.app, f.policy)
	web.RegisterTaxAndPortalRoutes(router, f.policy, journals, f.service)
	stripeConnect := web.RegisterStripeRoutes(router, f.policy, f.service)
	web.RegisterSubledgerDocumentRoutes(router, f.policy, journals)
	if err := web.RegisterSPA(router, fstest.MapFS{"index.html": {Data: []byte("<html>Stripe SPA</html>")}}, stripeConnect); err != nil {
		t.Fatal(err)
	}
	f.mux, err = router.BuildMux()
	if err != nil {
		t.Fatal(err)
	}
}

func (f *stripeTestEnv) makeCompany(t *testing.T, slug, account string) *core.Record {
	t.Helper()
	company := saveJournalRouteRecord(t, f.app, "companies", map[string]any{
		"name": slug, "slug": slug, "currency_code": "USD", "timezone": "UTC", "fiscal_year_start_month": 1,
		"active": true, "setup_completed_at": time.Now(), "stripe_account_id": account,
		"stripe_connected_at": time.Now().Add(-time.Hour),
	})
	saveJournalRouteRecord(t, f.app, "company_members", map[string]any{
		"company": company.Id, "user": f.staff.Id, "role": string(auth.RoleOwner), "active": true,
	})
	saveJournalRouteRecord(t, f.app, "accounts", map[string]any{
		"company": company.Id, "public_id": int64(12200 + len(slug)), "code": "1200", "name": "Accounts Receivable",
		"type": "asset", "subtype": "accounts_receivable", "normal_balance": "debit", "is_active": true, "is_system": true,
	})
	return company
}

func (f *stripeTestEnv) makeCustomer(t *testing.T, company *core.Record, publicID int) (*core.Record, string) {
	t.Helper()
	email := fmt.Sprintf("stripe-%d@example.test", publicID)
	contact := saveJournalRouteRecord(t, f.app, "contacts", map[string]any{
		"company": company.Id, "public_id": publicID, "display_name": "Stripe customer", "email": email,
		"is_customer": true, "is_active": true,
	})
	token := enrollPortalToken(t, f.app, auth.AudienceCustomer, company.Id, fmt.Sprint(publicID), email, "Stripe customer", f.staff.Id)
	return contact, token
}

func (f *stripeTestEnv) invoice(t *testing.T, contact *core.Record, publicID, cents int, due string) *core.Record {
	t.Helper()
	return saveJournalRouteRecord(t, f.app, "invoices", map[string]any{
		"company": contact.GetString("company"), "contact": contact.Id, "public_id": publicID,
		"invoice_no": fmt.Sprintf("INV-%d", publicID), "invoice_date": "2026-01-01", "due_date": due,
		"total_cents": cents, "subtotal_cents": cents, "status": "posted",
	})
}

func (f *stripeTestEnv) checkout(t *testing.T, amount int64) string {
	t.Helper()
	f.request(t, "POST", "/pay/stripe-co/pay", "{}", f.customerToken, 200)
	f.provider.mu.Lock()
	defer f.provider.mu.Unlock()
	checkout := f.provider.lastCheckout
	if checkout.Attempt == "" || checkout.Account != "acct_linked" || checkout.Amount != amount ||
		checkout.Currency != "USD" || checkout.ReturnURL != "https://books.test/pay/stripe-co" {
		t.Fatalf("bad server checkout: %+v", checkout)
	}
	return checkout.Attempt
}

func (f *stripeTestEnv) settle(t *testing.T, attempt, currency string, captured, fee int64) {
	t.Helper()
	f.provider.mu.Lock()
	defer f.provider.mu.Unlock()
	input := fmt.Sprintf(`{"id":"pi_offline","amount_received":%d,"currency":%q,"status":"succeeded","metadata":{"lineledger_checkout":%q},"latest_charge":{"balance_transaction":{"fee":%d,"currency":%q}}}`,
		captured, currency, attempt, fee, currency)
	if err := json.Unmarshal([]byte(input), &f.provider.intent); err != nil {
		t.Fatal(err)
	}
	f.provider.session = stripe.CheckoutSession{
		ID: "cs_" + attempt, Intent: "pi_offline", Status: "paid", Currency: currency, Amount: f.provider.lastCheckout.Amount,
	}
}

func stripeSign(secret string, at time.Time, body string) string {
	ts := at.Unix()
	mac := hmac.New(sha256.New, []byte(secret))
	fmt.Fprintf(mac, "%d.%s", ts, body)
	return fmt.Sprintf("t=%d,v1=%x", ts, mac.Sum(nil))
}

func (f *stripeTestEnv) deliver(body, signature string) int {
	request := httptest.NewRequest("POST", "/stripe/webhook", strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Stripe-Signature", signature)
	response := httptest.NewRecorder()
	f.mux.ServeHTTP(response, request)
	return response.Code
}

func (f *stripeTestEnv) hook(t *testing.T, body string) {
	t.Helper()
	if got := f.deliver(body, stripeSign(stripeTestSecret, time.Now(), body)); got != 200 {
		t.Fatalf("Stripe webhook status = %d, want 200", got)
	}
}

func stripeIntentEvent(event, account, attempt, currency string, amount int) string {
	return fmt.Sprintf(`{"id":%q,"account":%q,"type":"payment_intent.succeeded","data":{"object":{"id":"pi_offline","client_secret":"never-store-this", "amount_received":%d,"currency":%q,"metadata":{"lineledger_checkout":%q}}}}`,
		event, account, amount, currency, attempt)
}

func stripeSessionEvent(event, account, attempt, currency string, amount int) string {
	return fmt.Sprintf(`{"id":%q,"account":%q,"type":"checkout.session.completed","data":{"object":{"id":%q,"payment_intent":"pi_offline","payment_status":"paid","amount_total":%d,"currency":%q,"metadata":{"lineledger_checkout":%q}}}}`,
		event, account, "cs_"+attempt, amount, currency, attempt)
}

func (f *stripeTestEnv) startWorker(t *testing.T) {
	t.Helper()
	if err := jobs.Bind(f.app, 2, jobs.Handler{Queue: jobs.Job, Kind: stripe.ApplyKind, Run: func(ctx context.Context, lease *jobs.Lease) error {
		err := f.service.Apply(ctx, f.app, lease)
		if err != nil {
			t.Logf("Stripe apply: %v", err)
		}
		return err
	}}); err != nil {
		t.Fatal(err)
	}
	router, err := apis.NewRouter(f.app)
	if err != nil {
		t.Fatal(err)
	}
	// The test drives the job queue itself. PocketBase's own Cron.Start and
	// Cron.Stop race during app cleanup, which -race reports.
	f.app.OnServe().Unbind("__pbCronStart__")
	if err := f.app.OnServe().Trigger(&core.ServeEvent{App: f.app, Router: router}); err != nil {
		t.Fatal(err)
	}
}

func (f *stripeTestEnv) waitJob(t *testing.T, event, state string) {
	t.Helper()
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		job, err := f.app.FindFirstRecordByFilter("ll_jobs", "dedupe_key = {:key}", dbx.Params{"key": "stripe.event:" + event})
		if err != nil {
			t.Fatal(err)
		}
		if job.GetString("status") == state && job.GetInt("attempts") > 0 {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("job %s did not reach %s", event, state)
}

func stripeRows(t *testing.T, app core.App, query string, params dbx.Params, want int) {
	t.Helper()
	var count int
	if err := app.DB().NewQuery(query).Bind(params).Row(&count); err != nil || count != want {
		t.Fatalf("%s = %d (%v), want %d", query, count, err, want)
	}
}

func TestStripeWebhookSignaturesAndBoundedBody(t *testing.T) {
	f := stripeFixture(t, stripeTestSecret)
	now := time.Now()
	body := "{ \"id\": \"evt_signature\", \"type\": \"ignored.test\" }\n"
	valid := stripeSign(stripeTestSecret, now, body)
	for _, tc := range []struct{ name, input, header string }{
		{"missing", body, ""},
		{"bad", body, fmt.Sprintf("t=%d,v1=bad", now.Unix())},
		{"wrong secret", body, stripeSign("whsec_wrong", now, body)},
		{"stale", body, stripeSign(stripeTestSecret, now.Add(-301*time.Second), body)},
		{"future", body, stripeSign(stripeTestSecret, now.Add(301*time.Second), body)},
		{"tampered", strings.TrimSpace(body), valid},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := f.deliver(tc.input, tc.header); got != 400 {
				t.Fatalf("status = %d, want 400", got)
			}
		})
	}
	stripeRows(t, f.app, "SELECT COUNT(*) FROM ll_ingress_events", nil, 0)
	if got := f.deliver(strings.Repeat(" ", (1<<20)+1), valid); got != 413 {
		t.Fatalf("oversized webhook status = %d", got)
	}
	if got := f.deliver(body, valid+",v1=invalid"); got != 200 {
		t.Fatalf("valid webhook status = %d", got)
	}
	stripeRows(t, f.app, "SELECT COUNT(*) FROM ll_ingress_events WHERE company = ''", nil, 1)

	unconfigured := stripeFixture(t, "")
	if got := unconfigured.deliver(body, stripeSign("", now, body)); got != 500 {
		t.Fatalf("missing signing secret status = %d, want 500", got)
	}
	stripeRows(t, unconfigured.app, "SELECT COUNT(*) FROM ll_ingress_events", nil, 0)
}

func TestStripeConnectOwnerTenantStateAndReconnect(t *testing.T) {
	f := stripeFixture(t, stripeTestSecret)
	const connect, disconnect, callback = "/stripe-co/settings/stripe/connect", "/stripe-co/settings/stripe/disconnect", "/stripe/connect/callback"
	stripeStaff := func(role auth.CompanyRole) string {
		user := saveJournalRouteRecord(t, f.app, "users", map[string]any{
			"name": "Stripe staff", "email": string(role) + "@stripe.example.test", "password": "Example!12345", "verified": true, "active": true,
		})
		for _, doc := range f.policy.Options().RequiredLegalDocs {
			saveJournalRouteRecord(t, f.app, "legal_acceptances", map[string]any{
				"user": user.Id, "document_key": doc.Key, "version": doc.Version, "accepted_at": time.Now(),
			})
		}
		saveJournalRouteRecord(t, f.app, "company_members", map[string]any{
			"company": f.company.Id, "user": user.Id, "role": string(role), "active": true,
		})
		token, err := user.NewAuthToken()
		if err != nil {
			t.Fatal(err)
		}
		return token
	}
	f.request(t, "GET", connect, "", "", 401)
	f.request(t, "GET", connect, "", f.customerToken, 403)
	for _, role := range []auth.CompanyRole{auth.RoleAccountant, auth.RoleAdmin, auth.RoleCustom} {
		token := stripeStaff(role)
		f.request(t, "GET", connect, "", token, 403)
		f.request(t, "DELETE", disconnect, "", token, 403)
	}
	secondOwner := stripeStaff(auth.RoleOwner)
	f.request(t, "GET", "/someone-else/settings/stripe/connect", "", f.token, 404)
	f.request(t, "HEAD", connect, "", f.token, 200)
	stripeRows(t, f.app, "SELECT COUNT(*) FROM ll_stripe_oauth_states", nil, 0)
	begin := func(path string) string {
		t.Helper()
		result := f.jsonRequest(t, "GET", path, "", f.token, 200)
		u, err := url.Parse(result["url"].(string))
		if err != nil || u.Host != "connect.stripe.com" || u.Query().Get("scope") != "read_write" ||
			u.Query().Get("redirect_uri") != "https://books.test/stripe/connect/callback" {
			t.Fatalf("bad OAuth redirect %v, %v", u, err)
		}
		return u.Query().Get("state")
	}
	state := begin(connect)
	stateRow, err := f.app.FindFirstRecordByFilter("ll_stripe_oauth_states", "company = {:company}", dbx.Params{"company": f.company.Id})
	if err != nil || len(state) < 26 || stateRow.GetString("state_hash") == state {
		t.Fatalf("state not hashed: %v", err)
	}
	body := fmt.Sprintf(`{"state":%q,"code":"offline-code","cancelled":false}`, state)
	redirect := f.request(t, "GET", callback+"?state="+state+"&code=offline-code", "", "", 303)
	if location := redirect.Header().Get("Location"); !strings.HasPrefix(location, callback+"#") || strings.Contains(location, "?") {
		t.Fatalf("OAuth response not moved out of query: %s", location)
	}
	f.request(t, "GET", callback, "", "", 200)
	f.request(t, "POST", callback, body, "", 401)
	f.request(t, "POST", callback, body, secondOwner, 403)
	f.request(t, "POST", callback, body, f.token, 200)
	f.request(t, "POST", callback, body, f.token, 403)
	if f.provider.exchanges != 1 {
		t.Fatalf("Stripe received %d exchanges for one state", f.provider.exchanges)
	}
	companyFilter := dbx.Params{"company": f.company.Id}
	stripeRows(t, f.app, "SELECT COUNT(*) FROM accounts WHERE company = {:company} AND name IN ('Stripe Clearing','Merchant Processing Fees')", companyFilter, 2)
	stripeRows(t, f.app, "SELECT COUNT(*) FROM payment_methods WHERE company = {:company} AND name = 'Card (Stripe)'", companyFilter, 1)

	other := f.makeCompany(t, "another-stripe-co", "")
	otherState := begin("/another-stripe-co/settings/stripe/connect")
	f.request(t, "POST", callback, fmt.Sprintf(`{"state":%q,"code":"duplicate"}`, otherState), f.token, 502)
	stripeRows(t, f.app, "SELECT COUNT(*) FROM companies WHERE id = {:company} AND stripe_account_id = ''", dbx.Params{"company": other.Id}, 1)
	pending := begin(connect)
	f.request(t, "DELETE", disconnect, "", f.token, 204)
	f.request(t, "POST", callback, fmt.Sprintf(`{"state":%q,"code":"stale"}`, pending), f.token, 403)
	stripeRows(t, f.app, "SELECT COUNT(*) FROM companies WHERE id = {:company} AND stripe_account_id = '' AND stripe_disconnected_at = ''", companyFilter, 1)
	f.request(t, "POST", callback, fmt.Sprintf(`{"state":%q,"code":"reconnect"}`, begin(connect)), f.token, 200)
	stripeRows(t, f.app, "SELECT COUNT(*) FROM companies WHERE id = {:company} AND stripe_account_id = 'acct_linked'", companyFilter, 1)
	stripeRows(t, f.app, "SELECT COUNT(*) FROM accounts WHERE company = {:company} AND name IN ('Stripe Clearing','Merchant Processing Fees')", companyFilter, 2)
}

func TestStripePortalPayTenantBalanceAndBrokenConnection(t *testing.T) {
	f := stripeFixture(t, stripeTestSecret)
	otherCompany := f.makeCompany(t, "isolated-stripe", "acct_other")
	otherContact, otherContactToken := f.makeCustomer(t, f.company, 12102)
	_, otherCompanyToken := f.makeCustomer(t, otherCompany, 12103)
	f.invoice(t, f.contact, 12401, 10000, "2026-02-01")
	f.invoice(t, otherContact, 12402, 95000, "2026-02-01")
	foreign := f.invoice(t, f.contact, 12403, 25000, "2026-02-01")
	foreign.Set("currency_code", "EUR")
	if err := f.app.Save(foreign); err != nil {
		t.Fatal(err)
	}
	const path = "/pay/stripe-co/pay"
	const list = web.APIPrefix + "/portal/customer/stripe-co/invoices"
	f.request(t, "GET", path, "", "", 200) // SPA shell, authenticated data and POST below.
	f.request(t, "POST", path, "{}", "", 401)
	f.request(t, "POST", path, "{}", f.token, 403)
	f.request(t, "POST", path, "{}", otherCompanyToken, 404)
	f.request(t, "POST", path, `{"invoice_id":12402,"amount_cents":1}`, f.customerToken, 400)
	f.request(t, "GET", list+"/12402", "", f.customerToken, 404)
	f.request(t, "GET", list+"/12401", "", otherContactToken, 404)
	data := f.jsonRequest(t, "GET", list, "", f.customerToken, 200)
	if data["payments_enabled"] != true || data["payable_cents"] != float64(10000) {
		t.Fatalf("portal payment eligibility: %#v", data)
	}

	const requests = 8
	statuses := make(chan int, requests)
	var parallel sync.WaitGroup
	for range requests {
		parallel.Go(func() {
			req := httptest.NewRequest("POST", path, strings.NewReader("{}"))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Authorization", "Bearer "+f.customerToken)
			res := httptest.NewRecorder()
			f.mux.ServeHTTP(res, req)
			statuses <- res.Code
		})
	}
	parallel.Wait()
	close(statuses)
	for status := range statuses {
		if status != 200 {
			t.Fatalf("concurrent checkout status = %d", status)
		}
	}
	f.checkout(t, 10000)
	if len(f.provider.keys) != 1 {
		t.Fatalf("double submits created %d idempotency keys", len(f.provider.keys))
	}
	stripeRows(t, f.app, "SELECT COUNT(*) FROM ll_stripe_checkouts WHERE company = {:company} AND stripe_session_id != ''",
		dbx.Params{"company": f.company.Id}, 1)

	f.provider.createErr = fmt.Errorf("transient fake error")
	f.request(t, "POST", path, "{}", f.customerToken, 502)
	if f.jsonRequest(t, "GET", list, "", f.customerToken, 200)["payments_enabled"] != true {
		t.Fatal("transient Stripe error disabled payments")
	}
	f.provider.createErr = stripe.ErrRevoked
	f.request(t, "POST", path, "{}", f.customerToken, 503)
	f.request(t, "POST", path, "{}", f.customerToken, 503)
	if f.jsonRequest(t, "GET", list, "", f.customerToken, 200)["payments_enabled"] != false {
		t.Fatal("revoked Stripe connection still enables payments")
	}
	status := f.jsonRequest(t, "GET", web.APIPrefix+"/companies/stripe-co/stripe", "", f.token, 200)
	if status["needs_attention"] != true {
		t.Fatalf("staff Stripe status: %v", status)
	}
	stripeRows(t, f.app, "SELECT COUNT(*) FROM ll_outbox WHERE company = {:company} AND kind = 'stripe.connection-broken.email'",
		dbx.Params{"company": f.company.Id}, 1)

	begin := f.jsonRequest(t, "GET", "/stripe-co/settings/stripe/connect", "", f.token, 200)
	authURL, err := url.Parse(begin["url"].(string))
	if err != nil {
		t.Fatal(err)
	}
	f.request(t, "POST", "/stripe/connect/callback", fmt.Sprintf(`{"state":%q,"code":"reconnect"}`, authURL.Query().Get("state")), f.token, 200)
	if f.jsonRequest(t, "GET", list, "", f.customerToken, 200)["payments_enabled"] != true {
		t.Fatal("reconnect did not resume payments")
	}
	f.request(t, "DELETE", "/stripe-co/settings/stripe/disconnect", "", f.token, 204)
	if f.jsonRequest(t, "GET", list, "", f.customerToken, 200)["payments_enabled"] != false {
		t.Fatal("disconnect did not disable payments")
	}
}

func TestStripeWebhookDoesNotAcknowledgeFailedEnqueue(t *testing.T) {
	f := stripeFixture(t, stripeTestSecret)
	f.invoice(t, f.contact, 12401, 10000, "2026-02-01")
	attempt := f.checkout(t, 10000)
	body := stripeIntentEvent("evt_enqueue_failure", "acct_linked", attempt, "usd", 10000)
	if _, err := f.app.DB().NewQuery(`
		CREATE TRIGGER fail_stripe_enqueue BEFORE INSERT ON ll_jobs
		WHEN NEW.kind = 'stripe.event.apply'
		BEGIN SELECT RAISE(ABORT, 'injected queue failure'); END
	`).Execute(); err != nil {
		t.Fatal(err)
	}
	if got := f.deliver(body, stripeSign(stripeTestSecret, time.Now(), body)); got != 500 {
		t.Fatalf("failed transaction status = %d, want 500", got)
	}
	stripeRows(t, f.app, "SELECT COUNT(*) FROM ll_ingress_events", nil, 0)
	if _, err := f.app.DB().NewQuery("DROP TRIGGER fail_stripe_enqueue").Execute(); err != nil {
		t.Fatal(err)
	}
	f.hook(t, body)
	stripeRows(t, f.app, "SELECT COUNT(*) FROM ll_ingress_events", nil, 1)
	stripeRows(t, f.app, "SELECT COUNT(*) FROM ll_jobs WHERE kind = 'stripe.event.apply'", nil, 1)
}

func TestStripeWebhookDurableThenCrashAndConcurrentReplay(t *testing.T) {
	f := stripeFixture(t, stripeTestSecret)
	invoice := f.invoice(t, f.contact, 12401, 10000, "2026-02-01")
	attempt := f.checkout(t, 10000)
	f.settle(t, attempt, "usd", 10000, 290)
	intent := stripeIntentEvent("evt_payment", "acct_linked", attempt, "usd", 10000)
	session := stripeSessionEvent("evt_checkout", "acct_linked", attempt, "usd", 10000)

	// Stripe retries one event ID in parallel. A second event type for the
	// same PaymentIntent can be claimed by another worker at the same time.
	const n = 12
	statuses := make(chan int, n)
	var parallel sync.WaitGroup
	for range n {
		parallel.Go(func() {
			statuses <- f.deliver(intent, stripeSign(stripeTestSecret, time.Now(), intent))
		})
	}
	parallel.Wait()
	close(statuses)
	for status := range statuses {
		if status != 200 {
			t.Fatalf("concurrent webhook status = %d", status)
		}
	}
	f.hook(t, session)
	stripeRows(t, f.app, "SELECT COUNT(*) FROM ll_ingress_events WHERE company = {:company} AND payload NOT LIKE '%never-store-this%'", dbx.Params{"company": f.company.Id}, 2)
	stripeRows(t, f.app, "SELECT COUNT(*) FROM ll_jobs WHERE kind = 'stripe.event.apply' AND status = 'queued'", nil, 2)
	stripeRows(t, f.app, "SELECT COUNT(*) FROM customer_receipts", nil, 0)

	dir := f.app.DataDir()
	if err := f.app.ClearBootstrap(); err != nil {
		t.Fatal(err)
	}
	f.app = core.NewBaseApp(core.BaseAppConfig{DataDir: dir})
	if err := f.app.Bootstrap(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.app.ClearBootstrap() })
	f.bindRouter(t)
	f.startWorker(t)
	f.waitJob(t, "evt_payment", "completed")
	f.waitJob(t, "evt_checkout", "completed")
	f.hook(t, intent)
	f.hook(t, session)
	f.assertPayment(t, 10000, 290, map[string]int64{invoice.Id: 10000})
	f.assertInvoice(t, invoice, "paid", 10000)
}

func TestStripeWebhookVerifiesAccountAndKnownSession(t *testing.T) {
	f := stripeFixture(t, stripeTestSecret)
	other := f.makeCompany(t, "isolated-stripe", "acct_other")
	otherContact, _ := f.makeCustomer(t, other, 12102)
	otherInvoice := f.invoice(t, otherContact, 12402, 90000, "2026-02-01")
	invoice := f.invoice(t, f.contact, 12401, 10000, "2026-02-01")
	attempt := f.checkout(t, 10000)
	f.settle(t, attempt, "usd", 10000, 290)

	// Signed Stripe envelopes do not make merchant-controlled metadata
	// trustworthy. The same attempt from another account cannot post.
	f.hook(t, stripeIntentEvent("evt_cross", "acct_other", attempt, "usd", 10000))
	f.hook(t, stripeIntentEvent("evt_platform", "", attempt, "usd", 10000))
	f.hook(t, stripeIntentEvent("evt_unlinked", "acct_unknown", attempt, "usd", 10000))
	wrongSession := strings.Replace(stripeSessionEvent("evt_wrong_session", "acct_linked", attempt, "usd", 10000), "cs_"+attempt, "cs_foreign", 1)
	f.hook(t, wrongSession)
	f.startWorker(t)
	f.waitJob(t, "evt_wrong_session", "completed")
	stripeRows(t, f.app, "SELECT COUNT(*) FROM ll_ingress_events WHERE company = ''", nil, 2)
	stripeRows(t, f.app, "SELECT COUNT(*) FROM customer_receipts", nil, 0)
	f.provider.mu.Lock()
	calls := len(f.provider.requestedAccounts)
	f.provider.mu.Unlock()
	if calls != 0 {
		t.Fatalf("mismatched account/session triggered %d provider lookups", calls)
	}
	f.waitJob(t, "evt_cross", "completed")

	// A merchant can copy the attempt metadata to a different Intent on
	// the same Stripe account. Its provider Session must still match.
	wrongIntent := strings.Replace(stripeIntentEvent("evt_wrong_intent", "acct_linked", attempt, "usd", 10000), "pi_offline", "pi_unrelated", 1)
	f.hook(t, wrongIntent)
	f.waitJob(t, "evt_wrong_intent", "failed")
	stripeRows(t, f.app, "SELECT COUNT(*) FROM customer_receipts", nil, 0)
	f.hook(t, stripeSessionEvent("evt_valid", "acct_linked", attempt, "usd", 10000))
	f.waitJob(t, "evt_valid", "completed")
	f.assertPayment(t, 10000, 290, map[string]int64{invoice.Id: 10000})
	f.assertInvoice(t, otherInvoice, "posted", 0)
	stripeRows(t, f.app, "SELECT COUNT(*) FROM journal_lines WHERE company = {:company}", dbx.Params{"company": other.Id}, 0)
	f.provider.mu.Lock()
	defer f.provider.mu.Unlock()
	for _, account := range f.provider.requestedAccounts {
		if account != "acct_linked" {
			t.Fatalf("provider lookup used %s", account)
		}
	}
}

func TestStripePaymentIntentCanArriveBeforeSessionSettles(t *testing.T) {
	f := stripeFixture(t, stripeTestSecret)
	invoice := f.invoice(t, f.contact, 12401, 10000, "2026-02-01")
	attempt := f.checkout(t, 10000)
	f.settle(t, attempt, "usd", 10000, 290)
	f.provider.session.Status, f.provider.session.Intent = "unpaid", ""
	f.hook(t, stripeIntentEvent("evt_intent_first", "acct_linked", attempt, "usd", 10000))
	f.startWorker(t)
	f.waitJob(t, "evt_intent_first", "queued")
	stripeRows(t, f.app, "SELECT COUNT(*) FROM customer_receipts", nil, 0)

	f.settle(t, attempt, "usd", 10000, 290)
	f.hook(t, stripeSessionEvent("evt_session_second", "acct_linked", attempt, "usd", 10000))
	f.waitJob(t, "evt_session_second", "completed")
	f.retryEvent(t, "evt_intent_first")
	f.waitJob(t, "evt_intent_first", "completed")
	f.assertPayment(t, 10000, 290, map[string]int64{invoice.Id: 10000})
}

func TestStripeWebhookOutOfOrderDeauthorization(t *testing.T) {
	f := stripeFixture(t, stripeTestSecret)
	invoice := f.invoice(t, f.contact, 12401, 10000, "2026-02-01")
	attempt := f.checkout(t, 10000)
	f.settle(t, attempt, "usd", 10000, 290)
	deauth := func(id string, created time.Time) string {
		return fmt.Sprintf(`{"id":%q,"account":"acct_linked","created":%d,"type":"account.application.deauthorized","data":{"object":{}}}`, id, created.Unix())
	}
	f.hook(t, deauth("evt_deauth_old", time.Now().Add(-2*time.Hour)))
	f.startWorker(t)
	f.waitJob(t, "evt_deauth_old", "completed")
	stripeRows(t, f.app, "SELECT COUNT(*) FROM companies WHERE id = {:company} AND stripe_account_id = 'acct_linked'", dbx.Params{"company": f.company.Id}, 1)
	f.hook(t, deauth("evt_deauth", time.Now()))
	f.waitJob(t, "evt_deauth", "completed")
	stripeRows(t, f.app, "SELECT COUNT(*) FROM companies WHERE id = {:company} AND stripe_account_id = ''", dbx.Params{"company": f.company.Id}, 1)
	f.hook(t, stripeIntentEvent("evt_late_payment", "acct_linked", attempt, "usd", 10000))
	f.waitJob(t, "evt_late_payment", "completed")
	f.assertPayment(t, 10000, 290, map[string]int64{invoice.Id: 10000})
}

func TestStripePaymentPostingOutcomes(t *testing.T) {
	for _, tc := range []struct {
		name, providerCurrency, invoiceStatus, wantStatus      string
		capture, fee, alreadyPaid, livePaid, wantPaid, applied int64
		lock                                                   bool
	}{
		{name: "partial capture applied FIFO", capture: 7200, fee: 210, wantPaid: 1200, applied: 1200, wantStatus: "partial"},
		{name: "overpayment stays on account", capture: 10000, fee: 290, alreadyPaid: 3000, wantPaid: 4000, applied: 1000, wantStatus: "paid"},
		{name: "live applications cap a stale invoice cache", capture: 10000, fee: 290, alreadyPaid: 1000, livePaid: 3000, wantPaid: 2000, applied: 1000, wantStatus: "partial"},
		{name: "already paid stays on account", capture: 10000, fee: 290, invoiceStatus: "paid", alreadyPaid: 4000, wantPaid: 4000, wantStatus: "paid"},
		{name: "voided stays on account", capture: 10000, fee: 0, invoiceStatus: "voided", wantStatus: "voided"},
		{name: "mismatched Stripe currency blocked", capture: 10000, fee: 290, providerCurrency: "eur", wantStatus: "posted"},
		{name: "period lock defers atomic settlement", capture: 10000, fee: 290, lock: true, wantPaid: 4000, applied: 4000, wantStatus: "paid"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := stripeFixture(t, stripeTestSecret)
			// Insert in reverse due-date order to exercise FIFO rather than insertion order.
			later := f.invoice(t, f.contact, 12402, 4000, "2026-03-01")
			earlier := f.invoice(t, f.contact, 12401, 6000, "2026-02-01")
			attempt := f.checkout(t, 10000)
			if tc.invoiceStatus != "" {
				later.Set("status", tc.invoiceStatus)
			}
			later.Set("amount_paid_cents", tc.alreadyPaid)
			if err := f.app.Save(later); err != nil {
				t.Fatal(err)
			}
			if tc.livePaid > 0 {
				bank := saveJournalRouteRecord(t, f.app, "accounts", map[string]any{
					"company": f.company.Id, "public_id": 12501, "code": "1000", "name": "Bank",
					"type": "asset", "subtype": "bank", "normal_balance": "debit", "is_active": true,
				})
				prior := saveJournalRouteRecord(t, f.app, "customer_receipts", map[string]any{
					"company": f.company.Id, "contact": f.contact.Id, "public_id": 12502, "receipt_no": "REC-PRIOR",
					"receipt_date": "2026-02-01", "status": "posted", "amount_cents": tc.livePaid, "deposit_to_account": bank.Id,
				})
				saveJournalRouteRecord(t, f.app, "receipt_applications", map[string]any{
					"company": f.company.Id, "invoice": later.Id, "customer_receipt": prior.Id,
					"public_id": 12503, "amount_cents": tc.livePaid,
				})
			}
			currency := tc.providerCurrency
			if currency == "" {
				currency = "usd"
			}
			f.settle(t, attempt, currency, tc.capture, tc.fee)
			if tc.lock {
				f.company.Set("lock_date", "2099-01-01")
				if err := f.app.Save(f.company); err != nil {
					t.Fatal(err)
				}
			}
			f.hook(t, stripeIntentEvent("evt_outcome", "acct_linked", attempt, currency, int(tc.capture)))
			f.startWorker(t)
			if tc.providerCurrency != "" {
				f.waitJob(t, "evt_outcome", "failed")
				f.assertInvoice(t, later, tc.wantStatus, 0)
				stripeRows(t, f.app, "SELECT COUNT(*) FROM journal_lines", nil, 0)
				stripeRows(t, f.app, "SELECT COUNT(*) FROM customer_receipts", nil, 0)
				return
			}
			if tc.lock {
				f.waitJob(t, "evt_outcome", "queued")
				stripeRows(t, f.app, "SELECT COUNT(*) FROM customer_receipts", nil, 0)
				stripeRows(t, f.app, "SELECT COUNT(*) FROM journal_lines", nil, 0)
				f.assertInvoice(t, earlier, "posted", 0)
				f.company.Set("lock_date", "")
				if err := f.app.Save(f.company); err != nil {
					t.Fatal(err)
				}
				f.retryEvent(t, "evt_outcome")
			}
			f.waitJob(t, "evt_outcome", "completed")
			applications := map[string]int64{earlier.Id: 6000}
			if tc.applied > 0 {
				applications[later.Id] = tc.applied
			}
			f.assertPayment(t, tc.capture, tc.fee, applications)
			updates := observedRouteAudits(t, f.app, f.company.Id, "customer_receipt.updated")
			if tc.fee == 0 {
				if len(updates) != 0 {
					t.Fatalf("payment intent alone generated %d observer rows", len(updates))
				}
			} else {
				if len(updates) != 1 {
					t.Fatalf("receipt fee updates = %d", len(updates))
				}
				changes := updates[0].payload(t).Changes
				if diff := changes["stripe_fee_cents"]; len(changes) != 1 || diff.From != float64(0) || diff.To != float64(tc.fee) {
					t.Fatalf("receipt fee changes = %+v", changes)
				}
			}

			f.assertInvoice(t, earlier, "paid", 6000)
			f.assertInvoice(t, later, tc.wantStatus, tc.wantPaid)
			if tc.name == "overpayment stays on account" {
				f.assertStripeRefundProjections(t, later)
			}
		})
	}
}

func (f *stripeTestEnv) retryEvent(t *testing.T, event string) {
	t.Helper()
	job, err := f.app.FindFirstRecordByFilter("ll_jobs", "dedupe_key = {:key}", dbx.Params{"key": "stripe.event:" + event})
	if err != nil {
		t.Fatal(err)
	}
	job.Set("available_at", time.Now().Add(-time.Second))
	if err := f.app.Save(job); err != nil {
		t.Fatal(err)
	}
}

func (f *stripeTestEnv) assertStripeRefundProjections(t *testing.T, invoice *core.Record) {
	t.Helper()
	company := dbx.Params{"company": f.company.Id}
	receipt, err := f.app.FindFirstRecordByFilter("customer_receipts", "company = {:company} && stripe_payment_intent_id = 'pi_offline'", company)
	if err != nil {
		t.Fatal(err)
	}
	const base = web.APIPrefix + "/companies/stripe-co"
	receiptData := f.jsonRequest(t, "GET", base+"/customer-receipts/"+receipt.GetString("public_id"), "", f.token, 200)
	invoiceData := f.jsonRequest(t, "GET", base+"/invoices/"+invoice.GetString("public_id"), "", f.token, 200)
	sources := invoiceData["overpayments"].([]any)
	if receiptData["stripe_source"] != true || len(sources) != 1 || sources[0].(map[string]any)["stripe_source"] != true {
		t.Fatalf("Stripe refund source projection: receipt=%v invoice=%v", receiptData["stripe_source"], sources)
	}

	clearing, err := f.app.FindRecordById("accounts", receipt.GetString("deposit_to_account"))
	if err != nil {
		t.Fatal(err)
	}
	body := `{"contact_id":12101,"receipt_date":"2026-02-01","amount_cents":3000,"deposit_to_account_id":` +
		strconv.FormatInt(clearing.GetInt64("public_id"), 10) + "}"
	f.request(t, "POST", base+"/customer-receipts", body, f.token, 400)
}

func (f *stripeTestEnv) assertInvoice(t *testing.T, invoice *core.Record, status string, paid int64) {
	t.Helper()
	row, err := f.app.FindRecordById("invoices", invoice.Id)
	if err != nil || row.GetString("status") != status || row.GetInt64("amount_paid_cents") != paid {
		t.Fatalf("invoice %s not %s/%d: %v %+v", invoice.Id, status, paid, err, row)
	}
}

func (f *stripeTestEnv) assertPayment(t *testing.T, amount, fee int64, applications map[string]int64) {
	t.Helper()
	company := dbx.Params{"company": f.company.Id}
	receipt, err := f.app.FindFirstRecordByFilter("customer_receipts", "company = {:company} && stripe_payment_intent_id = 'pi_offline'", company)
	if err != nil || receipt.GetString("status") != "posted" || receipt.GetInt64("amount_cents") != amount ||
		receipt.GetInt64("stripe_fee_cents") != fee || receipt.GetString("contact") != f.contact.Id {
		t.Fatalf("unexpected receipt: %v %+v", err, receipt)
	}
	stripeRows(t, f.app, "SELECT COUNT(*) FROM customer_receipts WHERE company = {:company} AND stripe_payment_intent_id != ''", company, 1)
	stripeRows(t, f.app, "SELECT COUNT(*) FROM ll_outbox WHERE company = {:company} AND kind = 'stripe.receipt.email'", company, 1)
	stripeRows(t, f.app, "SELECT COUNT(*) FROM ll_audit_rows WHERE company = {:company} AND action = 'customer_receipt.posted'", company, 1)
	stripeRows(t, f.app, "SELECT COUNT(*) FROM receipt_applications WHERE company = {:company} AND customer_receipt = {:receipt}",
		dbx.Params{"company": f.company.Id, "receipt": receipt.Id}, len(applications))
	for invoice, applied := range applications {
		stripeRows(t, f.app, "SELECT COUNT(*) FROM receipt_applications WHERE company = {:company} AND customer_receipt = {:receipt} AND invoice = {:invoice} AND amount_cents = {:amount}",
			dbx.Params{"company": f.company.Id, "receipt": receipt.Id, "invoice": invoice, "amount": applied}, 1)
	}
	type line struct {
		Account       string
		Memo          string
		Debit, Credit int64
	}
	var lines []line
	err = f.app.DB().NewQuery(`
		SELECT a.name AS account, j.memo, l.debit_cents AS debit, l.credit_cents AS credit
		FROM journal_lines l JOIN accounts a ON a.id = l.account AND a.company = l.company
		JOIN journal_entries j ON j.id = l.journal_entry AND j.company = l.company
		WHERE l.company = {:company} AND l.is_posted = 1
		ORDER BY j.public_id, l.line_order
	`).Bind(company).All(&lines)
	want := []line{
		{"Stripe Clearing", "Customer Receipt " + receipt.GetString("receipt_no"), amount, 0},
		{"Accounts Receivable", "Customer Receipt " + receipt.GetString("receipt_no"), 0, amount},
	}
	postedJournals := 1
	if fee > 0 {
		postedJournals++
		want = append(want, line{"Merchant Processing Fees", "Stripe processing fee (pi_offline)", fee, 0},
			line{"Stripe Clearing", "Stripe processing fee (pi_offline)", 0, fee})
	}
	stripeRows(t, f.app, "SELECT COUNT(*) FROM ll_audit_rows WHERE company = {:company} AND action = 'journal_entry.posted'", company, postedJournals)
	if err != nil || fmt.Sprint(lines) != fmt.Sprint(want) {
		t.Fatalf("accounting lines = %+v (%v), want %+v", lines, err, want)
	}
	stripeRows(t, f.app, "SELECT COUNT(*) FROM accounts WHERE company = {:company} AND name = 'Stripe Clearing' AND balance_cents = {:net}",
		dbx.Params{"company": f.company.Id, "net": amount - fee}, 1)
}
