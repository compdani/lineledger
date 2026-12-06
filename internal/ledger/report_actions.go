package ledger

import (
	"context"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
)

var reportActionAuth = access.CompanyAuthOptions{
	AllowedAudiences: []access.ActorKind{access.ActorStaff},
	AllSections:      []auth.Section{auth.SectionReports},
}

// AssignUnattributedAR changes only the attribution of eligible posted lines.
func (s *Service) AssignUnattributedAR(ctx context.Context, actor *access.Principal, companyID string, customerID int64, lineIDs []int64) (int64, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return 0, access.ErrInvalidActor
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
	}
	var count int64
	err := s.runV1Tx(ctx, func(tx core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(tx, actor, companyID, reportActionAuth)
		if err != nil {
			return err
		}
		if len(lineIDs) == 0 || len(lineIDs) > 500 {
			return fmt.Errorf("%w: select between 1 and 500 lines", ErrInvalidDocument)
		}
		contact, err := findCompanyContactByPublicID(tx, tenant.Company.Id, customerID)
		if err != nil || !contact.GetBool("is_customer") {
			return fmt.Errorf("%w: select a customer of this company", ErrInvalidDocument)
		}
		params := dbx.Params{"company": tenant.Company.Id, "customer": contact.Id}
		ids := make([]string, len(lineIDs))
		for i, id := range lineIDs {
			if id <= 0 {
				return fmt.Errorf("%w: invalid journal line ID", ErrInvalidDocument)
			}
			key := fmt.Sprintf("line%d", i)
			params[key] = id
			ids[i] = "{:" + key + "}"
		}
		result, err := tx.DB().NewQuery(`
			UPDATE journal_lines SET contact = {:customer}
			WHERE company = {:company} AND public_id IN (` + strings.Join(ids, ",") + `)
			  AND is_posted = TRUE AND contact = ''
			  AND account IN (SELECT id FROM accounts WHERE company = {:company} AND subtype = 'accounts_receivable')
			  AND journal_entry IN (SELECT id FROM journal_entries WHERE company = {:company} AND is_posted = TRUE AND voided_at = '')`).
			Bind(params).WithContext(ctx).Execute()
		if err != nil {
			return err
		}
		count, err = result.RowsAffected()
		return err
	})
	return count, err
}

type DeferredContributionInput struct {
	LiabilityID     int64  `json:"liability_id"`
	RevenueID       int64  `json:"revenue_id"`
	AmountCents     Cents  `json:"amount_cents"`
	Date            string `json:"date"`
	Memo            string `json:"memo"`
	IdempotencyKey  string `json:"idempotency_key"`
	ConfirmWarnings bool   `json:"confirm_warnings,omitempty"`
}

func CanRecognizeDeferredContribution(company *core.Record) bool {
	switch company.GetString("organization_type") {
	case "non_profit", "charity", "club":
		return company.GetString("contribution_method") != "restricted_fund"
	default:
		return false
	}
}

func (s *Service) RecognizeDeferredContribution(ctx context.Context, actor *access.Principal, companyID string, input DeferredContributionInput) (Result, error) {
	const operation = "reports.recognize-deferred"
	if s == nil || s.app == nil || s.authorizer == nil {
		return Result{}, access.ErrInvalidActor
	}
	var result Result
	err := s.runV1Tx(ctx, func(tx core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(tx, actor, companyID, reportActionAuth)
		if err != nil {
			return err
		}
		if !CanRecognizeDeferredContribution(tenant.Company) {
			return access.ErrSectionForbidden
		}
		if strings.TrimSpace(input.IdempotencyKey) == "" {
			return fmt.Errorf("%w: a request key is required", ErrInvalidCommand)
		}
		key, hash, replay, found, err := checkV1Idempotency[Result](tx, tenant, operation, input.IdempotencyKey, input)
		if err != nil || found {
			result = replay
			return err
		}
		if input.AmountCents <= 0 || utf8.RuneCountInString(input.Memo) > 255 {
			return fmt.Errorf("%w: enter a positive amount and a memo of at most 255 characters", ErrInvalidDocument)
		}
		if _, err := NewCents(int64(input.AmountCents)); err != nil {
			return err
		}
		date, err := parseRequiredDate(input.Date)
		if err != nil {
			return err
		}
		for _, choice := range []struct {
			id   int64
			kind string
		}{{input.LiabilityID, "liability"}, {input.RevenueID, "income"}} {
			account, err := findCompanyAccount(tx, tenant.Company.Id, choice.id)
			if err != nil || account == nil || account.GetString("type") != choice.kind {
				return fmt.Errorf("%w: account %d must be a %s account of this company", ErrInvalidDocument, choice.id, choice.kind)
			}
		}
		var balance Cents
		err = tx.DB().NewQuery(`
			SELECT COALESCE(SUM(CASE a.normal_balance WHEN 'debit'
				THEN CAST(l.debit_cents AS INTEGER) - CAST(l.credit_cents AS INTEGER)
				ELSE CAST(l.credit_cents AS INTEGER) - CAST(l.debit_cents AS INTEGER) END), 0)
			FROM journal_lines l
			JOIN journal_entries j ON j.id = l.journal_entry AND j.company = l.company
			JOIN accounts a ON a.id = l.account AND a.company = l.company
			WHERE l.company = {:company} AND a.public_id = {:account} AND l.is_posted = TRUE
			  AND j.is_posted = TRUE AND j.entry_date <= {:date}`).
			Bind(dbx.Params{"company": tenant.Company.Id, "account": input.LiabilityID, "date": string(date)}).
			WithContext(ctx).Row(&balance)
		if err != nil {
			return err
		}
		if input.AmountCents > balance {
			return fmt.Errorf("%w: cannot recognize more than the deferred balance available", ErrInvalidDocument)
		}
		memo := strings.TrimSpace(input.Memo)
		if memo == "" {
			memo = "Recognize deferred contribution"
		}
		now := time.Now().UTC()
		draft, err := s.handleCreateDraft(tx, tenant, Command{Action: ActionCreateDraft, Date: string(date), Memo: memo, Lines: []LineInput{
			{AccountID: input.LiabilityID, DebitCents: input.AmountCents},
			{AccountID: input.RevenueID, CreditCents: input.AmountCents},
		}}, now)
		if err != nil {
			return err
		}
		result, err = s.handlePost(tx, tenant, Command{Action: ActionPost, EntryID: draft.EntryID, Revision: draft.Revision, ConfirmWarnings: input.ConfirmWarnings}, now)
		if err != nil {
			return err
		}
		return saveV1Idempotency(tx, tenant, operation, key, hash, result)
	})
	if err != nil {
		return Result{}, err
	}
	return result, nil
}
