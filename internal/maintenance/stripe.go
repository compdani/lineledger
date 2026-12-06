package maintenance

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/jobs"
	"github.com/compdani/lineledger/internal/stripe"
)

func (s *Service) applyStripeEvent(ctx context.Context, lease *jobs.Lease) error {
	if s.Stripe == nil {
		return errors.New("Stripe event processing is unconfigured")
	}
	return s.Stripe.Apply(ctx, s.app, lease)
}

func (s *Service) sendStripeBroken(ctx context.Context, lease *jobs.Lease) error {
	work := lease.Work()
	var payload stripe.BrokenMail
	if err := json.Unmarshal(work.Payload, &payload); err != nil || payload.Account == "" {
		return jobs.ErrPermanent
	}
	type connectionOwner struct {
		Email, Slug, Name string
	}
	load := func(app core.App) (connectionOwner, error) {
		var owner connectionOwner
		err := app.DB().NewQuery(`
			SELECT u.email, c.slug, c.name FROM companies c
			JOIN company_members m ON m.company = c.id AND m.role = 'owner' AND m.active = 1 AND m.revoked_at = ''
			JOIN users u ON u.id = m.user AND u.active = 1
			WHERE c.id = {:company} AND c.active = 1 AND c.deleted_at = ''
				AND c.stripe_account_id = {:account} AND c.stripe_connected_at = {:generation}
				AND c.stripe_disconnected_at != '' AND trim(u.email) != ''
			ORDER BY m.created, m.id LIMIT 1
		`).Bind(dbx.Params{"company": work.CompanyID, "account": payload.Account, "generation": payload.Generation}).One(&owner)
		return owner, err
	}
	owner, err := load(s.app)
	if errors.Is(err, sql.ErrNoRows) {
		return jobs.ErrCancelled
	}
	if err != nil {
		return err
	}
	link := strings.TrimRight(s.app.Settings().Meta.AppURL, "/") + "/settings/companies/" + url.PathEscape(owner.Slug)
	return s.deliverMail(ctx, lease, mailDelivery{
		To:      []string{owner.Email},
		Subject: "Action needed: reconnect Stripe to keep accepting card payments",
		Text:    fmt.Sprintf("Card payments are paused.\n\n%s can no longer accept card payments in the customer portal. Reconnect Stripe to start accepting payments again.\n\n%s", owner.Name, link),
	}, func(tx core.App) (bool, error) {
		current, err := load(tx)
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		return current.Email == owner.Email, err
	})
}

func (s *Service) sendStripeReceipt(ctx context.Context, lease *jobs.Lease) error {
	work := lease.Work()
	var payload stripe.ReceiptMail
	if err := json.Unmarshal(work.Payload, &payload); err != nil || payload.ReceiptID == "" {
		return jobs.ErrPermanent
	}
	var receipt struct {
		Email, Slug, Brand, Number string
		Amount                     int64
	}
	err := s.app.DB().NewQuery(`
		SELECT trim(contact.email) AS email, c.slug, COALESCE(NULLIF(c.brand_name, ''), c.name) AS brand,
		       cr.receipt_no AS number, cr.amount_cents AS amount
		FROM customer_receipts cr
		JOIN companies c ON c.id = cr.company AND c.active = 1 AND c.deleted_at = ''
		JOIN contacts contact ON contact.id = cr.contact AND contact.company = cr.company AND contact.deleted_at = ''
		WHERE cr.company = {:company} AND cr.id = {:receipt} AND cr.status = 'posted'
		  AND cr.stripe_payment_intent_id != '' AND trim(contact.email) != ''
	`).Bind(dbx.Params{"company": work.CompanyID, "receipt": payload.ReceiptID}).One(&receipt)
	if errors.Is(err, sql.ErrNoRows) {
		return jobs.ErrCancelled
	}
	if err != nil {
		return err
	}
	return s.sendMail(ctx, lease, Alert{
		Recipient: receipt.Email,
		Subject:   "Payment received — " + receipt.Brand,
		Text: fmt.Sprintf("Thank you for your payment.\n\nWe have received your payment of %s USD.\nReceipt number: %s\n\n%s",
			centsForEmail(receipt.Amount), receipt.Number, s.customerPortalURL(receipt.Slug)),
	})
}
