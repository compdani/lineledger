package stripe

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/url"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/types"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/jobs"
	"github.com/compdani/lineledger/internal/ledger"
)

const (
	stateCollection    = "ll_stripe_oauth_states"
	checkoutCollection = "ll_stripe_checkouts"
	BrokenMailKind     = "stripe.connection-broken.email"
	ReceiptMailKind    = "stripe.receipt.email"
	ApplyKind          = "stripe.event.apply"
)

var (
	ErrUnavailable = errors.New("online card payments are unavailable")
	ErrNoBalance   = errors.New("no eligible invoice balance")
	ErrState       = errors.New("invalid or expired Stripe connection state")
)

var OwnerOptions = access.CompanyAuthOptions{
	MinRole:     auth.RoleOwner,
	AllSections: []auth.Section{auth.SectionSettings},
}

type Service struct {
	config   Config
	provider Provider
	policy   *access.Access
}

func New(config Config, provider Provider, policy *access.Access) *Service {
	if provider == nil {
		provider = NewClient(config)
	}
	return &Service{config: config, provider: provider, policy: policy}
}

func (s *Service) Configured() bool {
	return s != nil && s.config.ClientID != "" && s.config.Secret != "" && s.config.WebhookSecret != ""
}

func (s *Service) PaymentsEnabled(app core.App, company *core.Record) bool {
	_, err := canonicalURL(app, "/")
	return err == nil && s.Configured() && auth.IsCompanyActive(company) && company.GetString("currency_code") == "USD" &&
		validID(company.GetString("stripe_account_id"), "acct_") && company.GetDateTime("stripe_disconnected_at").IsZero()
}

func (s *Service) BeginConnect(app core.App, tenant *access.AuthorizedTenant) (string, error) {
	redirect, err := canonicalURL(app, "/stripe/connect/callback")
	if err != nil || !s.Configured() {
		return "", ErrUnavailable
	}
	state := rand.Text()
	now := time.Now()
	err = app.RunInTransaction(func(tx core.App) error {
		if _, err := s.policy.AuthorizeInTx(tx, tenant.Principal, tenant.Company.Id, OwnerOptions); err != nil {
			return err
		}
		if _, err := tx.DB().NewQuery("DELETE FROM " + stateCollection + " WHERE company = {:company} AND expires_at <= {:now}").
			Bind(dbx.Params{"company": tenant.Company.Id, "now": now.UTC().Format(types.DefaultDateLayout)}).Execute(); err != nil {
			return err
		}
		col, err := tx.FindCollectionByNameOrId(stateCollection)
		if err != nil {
			return err
		}
		row := core.NewRecord(col)
		row.Set("company", tenant.Company.Id)
		row.Set("user", tenant.Principal.ActorID)
		row.Set("state_hash", hash([]byte(state)))
		row.Set("expires_at", now.Add(10*time.Minute))
		return tx.Save(row)
	})
	if err != nil {
		return "", err
	}
	query := url.Values{
		"response_type": {"code"}, "client_id": {s.config.ClientID}, "scope": {"read_write"},
		"redirect_uri": {redirect}, "state": {state},
	}
	return "https://connect.stripe.com/oauth/authorize?" + query.Encode(), nil
}

func (s *Service) FinishConnect(ctx context.Context, app core.App, actor *access.Principal, state, code string, cancelled bool) (string, error) {
	if !s.Configured() || !actor.IsStaff() || (len(state) < 26 || len(state) > 128) || (!cancelled && (code == "" || len(code) > 512)) {
		return "", ErrState
	}
	var stateID, companyID string
	err := app.RunInTransaction(func(tx core.App) error {
		// State is an unguessable lookup capability. Its hash alone carries
		// no authority without the same authenticated owner and live permission.
		row, err := tx.FindFirstRecordByFilter(stateCollection, "state_hash = {:hash} && user = {:user}",
			dbx.Params{"hash": hash([]byte(state)), "user": actor.ActorID})
		if errors.Is(err, sql.ErrNoRows) {
			return ErrState
		}
		if err != nil {
			return err
		}
		if row.GetBool("consumed") || !row.GetDateTime("expires_at").Time().After(time.Now()) {
			return ErrState
		}
		companyID, stateID = row.GetString("company"), row.Id
		if _, err := s.policy.AuthorizeInTx(tx, actor, companyID, OwnerOptions); err != nil {
			return err
		}
		if cancelled {
			return tx.Delete(row)
		}
		row.Set("consumed", true)
		return tx.Save(row)
	})
	if err != nil || cancelled {
		return "", err
	}
	account, err := s.provider.ExchangeCode(ctx, code)
	if err != nil {
		return "", err
	}
	if !validID(account, "acct_") {
		return "", ErrUnavailable
	}
	var slug string
	err = app.RunInTransaction(func(tx core.App) error {
		tenant, err := s.policy.AuthorizeInTx(tx, actor, companyID, OwnerOptions)
		if err != nil {
			return err
		}
		_, err = tx.FindFirstRecordByFilter(stateCollection, "company = {:company} && id = {:id} && consumed = true",
			dbx.Params{"company": companyID, "id": stateID})
		if errors.Is(err, sql.ErrNoRows) {
			return ErrState
		}
		if err != nil {
			return err
		}
		tenant.Company.Set("stripe_account_id", account)
		tenant.Company.Set("stripe_connected_at", time.Now().UTC())
		tenant.Company.Set("stripe_disconnected_at", "")
		if err := tx.Save(tenant.Company); err != nil {
			return err
		}
		if err := ledger.EnsureStripeAccounts(tx, tenant); err != nil {
			return err
		}
		slug = tenant.Company.GetString("slug")
		return clearStates(tx, companyID)
	})
	return slug, err
}

func (s *Service) Disconnect(app core.App, tenant *access.AuthorizedTenant) error {
	return app.RunInTransaction(func(tx core.App) error {
		current, err := s.policy.AuthorizeInTx(tx, tenant.Principal, tenant.Company.Id, OwnerOptions)
		if err != nil {
			return err
		}
		current.Company.Set("stripe_account_id", "")
		current.Company.Set("stripe_connected_at", "")
		current.Company.Set("stripe_disconnected_at", "")
		if err := tx.Save(current.Company); err != nil {
			return err
		}
		return clearStates(tx, current.Company.Id)
	})
}

func clearStates(tx core.App, company string) error {
	_, err := tx.DB().NewQuery("DELETE FROM " + stateCollection + " WHERE company = {:company}").
		Bind(dbx.Params{"company": company}).Execute()
	return err
}

// ContactResolver resolves the authenticated portal link on the transaction's
// tenant snapshot using the same policy as the other customer portal routes.
type ContactResolver func(core.App, *access.AuthorizedTenant) (*core.Record, error)

func (s *Service) Checkout(ctx context.Context, app core.App, tenant *access.AuthorizedTenant, resolve ContactResolver) (string, error) {
	var request CheckoutRequest
	var generation string
	err := app.RunInTransaction(func(tx core.App) error {
		current, err := s.policy.AuthorizeInTx(tx, tenant.Principal, tenant.Company.Id,
			access.CompanyAuthOptions{AllowedAudiences: []access.ActorKind{access.ActorCustomer}})
		if err != nil {
			return err
		}
		if !s.PaymentsEnabled(tx, current.Company) {
			return ErrUnavailable
		}
		contact, err := resolve(tx, current)
		if err != nil {
			return err
		}
		if contact.GetString("company") != current.Company.Id || !contact.GetBool("is_active") || !contact.GetBool("is_customer") {
			return access.ErrAccessDenied
		}
		generation = current.Company.GetString("stripe_connected_at")
		request, err = makeCheckout(tx, current.Company, contact, generation)
		return err
	})
	if err != nil {
		return "", err
	}
	session, err := s.provider.CreateCheckout(ctx, request)
	if errors.Is(err, ErrRevoked) {
		if flagErr := flagBroken(app, tenant.Company.Id, request.Account, generation); flagErr != nil {
			return "", flagErr
		}
		return "", ErrUnavailable
	}
	if err != nil {
		return "", err
	}
	if !validID(session.ID, "cs_") {
		return "", ErrUnavailable
	}
	err = app.RunInTransaction(func(tx core.App) error {
		// A disconnect or replacement while Stripe created the session
		// must not hand the browser a URL for an old connection.
		current, err := s.policy.AuthorizeInTx(tx, tenant.Principal, tenant.Company.Id,
			access.CompanyAuthOptions{AllowedAudiences: []access.ActorKind{access.ActorCustomer}})
		if err != nil {
			return err
		}
		if !s.PaymentsEnabled(tx, current.Company) || current.Company.GetString("stripe_connected_at") != generation ||
			current.Company.GetString("stripe_account_id") != request.Account {
			return ErrUnavailable
		}
		contact, err := resolve(tx, current)
		if err != nil {
			return err
		}
		attempt, err := tx.FindFirstRecordByFilter(checkoutCollection,
			"company = {:company} && contact = {:contact} && id = {:id}",
			dbx.Params{"company": current.Company.Id, "contact": contact.Id, "id": request.Attempt})
		if err != nil {
			return err
		}
		if stored := attempt.GetString("stripe_session_id"); stored != "" {
			if stored != session.ID {
				return ErrUnavailable
			}
			return nil
		}
		attempt.Set("stripe_session_id", session.ID)
		return tx.Save(attempt)
	})
	if err != nil {
		return "", err
	}
	return session.URL, nil
}

func makeCheckout(tx core.App, company, contact *core.Record, generation string) (CheckoutRequest, error) {
	returnURL, err := canonicalURL(tx, "/pay/"+url.PathEscape(company.GetString("slug")))
	if err != nil {
		return CheckoutRequest{}, ErrUnavailable
	}
	request := CheckoutRequest{Account: company.GetString("stripe_account_id"), Currency: "USD", ReturnURL: returnURL}
	invoices, err := tx.FindRecordsByFilter(ledger.CollectionInvoices,
		"company = {:company} && contact = {:contact} && deleted_at = '' && (status = 'posted' || status = 'partial')",
		"due_date,invoice_date,public_id", 0, 0, dbx.Params{"company": company.Id, "contact": contact.Id})
	if err != nil {
		return request, err
	}
	type balance struct {
		ID    string
		Cents int64
	}
	var balances []balance
	var invoiceIDs []string
	for _, invoice := range invoices {
		currency := invoice.GetString("currency_code")
		if currency != "" && currency != request.Currency {
			continue
		}
		due := invoice.GetInt64("total_cents") - invoice.GetInt64("amount_paid_cents") - invoice.GetInt64("reconciled_cents")
		if due <= 0 {
			continue
		}
		if due > ledger.MaxSafeCents-request.Amount || len(invoiceIDs) == 1000 {
			return request, ErrUnavailable
		}
		request.Amount += due
		balances = append(balances, balance{invoice.Id, due})
		invoiceIDs = append(invoiceIDs, invoice.Id)
	}
	if request.Amount == 0 {
		return request, ErrNoBalance
	}
	snapshot, err := json.Marshal([]any{request.Account, generation, request.Currency, request.ReturnURL, balances})
	if err != nil {
		return request, err
	}
	snapshotHash := hash(snapshot)
	now := time.Now().UTC()
	existing, err := tx.FindFirstRecordByFilter(checkoutCollection,
		"company = {:company} && contact = {:contact} && snapshot_hash = {:hash} && expires_at > {:now} && (stripe_session_id != '' || expires_at > {:min})",
		dbx.Params{"company": company.Id, "contact": contact.Id, "hash": snapshotHash, "now": now.Format(types.DefaultDateLayout), "min": now.Add(31 * time.Minute).Format(types.DefaultDateLayout)})
	if err == nil {
		request.Attempt = existing.Id
		request.ExpiresAt = existing.GetDateTime("expires_at").Time()
		return request, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return request, err
	}
	col, err := tx.FindCollectionByNameOrId(checkoutCollection)
	if err != nil {
		return request, err
	}
	row := core.NewRecord(col)
	request.ExpiresAt = now.Add(2 * time.Hour).Truncate(time.Second)
	row.Set("company", company.Id)
	row.Set("contact", contact.Id)
	row.Set("stripe_account_id", request.Account)
	row.Set("snapshot_hash", snapshotHash)
	row.Set("currency_code", request.Currency)
	row.Set("amount_cents", request.Amount)
	row.Set("invoice_ids", invoiceIDs)
	row.Set("expires_at", request.ExpiresAt)
	if err := tx.Save(row); err != nil {
		return request, err
	}
	request.Attempt = row.Id
	return request, nil
}

func flagBroken(app core.App, company, account, generation string) error {
	return app.RunInTransaction(func(tx core.App) error {
		current, err := tx.FindFirstRecordByFilter(auth.CollectionCompanies,
			"id = {:company} && stripe_account_id = {:account} && stripe_connected_at = {:generation} && stripe_disconnected_at = ''",
			dbx.Params{"company": company, "account": account, "generation": generation})
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		now := time.Now().UTC()
		current.Set("stripe_disconnected_at", now)
		if err := tx.Save(current); err != nil {
			return err
		}
		_, err = jobs.Enqueue(tx, jobs.Outbox, jobs.Intent{
			CompanyID: company, Kind: BrokenMailKind, DedupeKey: "stripe.broken:" + company + ":" + generation,
			Payload: BrokenMail{Account: account, Generation: generation},
		})
		return err
	})
}

type BrokenMail struct {
	Account, Generation string
}

type ReceiptMail struct {
	ReceiptID string
}

func hash(value []byte) string {
	sum := sha256.Sum256(value)
	return hex.EncodeToString(sum[:])
}

func canonicalURL(app core.App, path string) (string, error) {
	base, err := url.Parse(strings.TrimSpace(app.Settings().Meta.AppURL))
	if err != nil || base == nil || base.Host == "" || base.User != nil ||
		(base.Scheme != "https" && !(base.Scheme == "http" && (base.Hostname() == "localhost" || base.Hostname() == "127.0.0.1"))) {
		return "", ErrUnavailable
	}
	return (&url.URL{Scheme: base.Scheme, Host: base.Host}).String() + path, nil
}
