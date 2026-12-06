package ledger

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/audit"
	"github.com/compdani/lineledger/internal/auth"
)

// Fundraising and membership source kinds recorded on journal entries.
const (
	DonationSourceKind = "donation"
	GrantSourceKind    = "grant"
)

var (
	// ErrFundraisingNotFound marks a missing or cross-company donation/grant.
	ErrFundraisingNotFound = errors.New("fundraising record not found")
	// ErrMembershipNotFound marks a missing or cross-company member.
	ErrMembershipNotFound = errors.New("member not found")
	// ErrFundraisingFeatureOff is returned when a company has not enabled the
	// fundraising module; Laravel's pages abort with 403 in that case.
	ErrFundraisingFeatureOff = errors.New("fundraising is not enabled for this company")
	// ErrMembershipFeatureOff is returned when a company has not enabled the
	// membership module, matching the pages' feature gate.
	ErrMembershipFeatureOff = errors.New("membership is not enabled for this company")
)

var (
	fundraisingAuthOptions = access.CompanyAuthOptions{
		AllowedAudiences: []access.ActorKind{
			access.ActorStaff,
			access.ActorAPIKey,
			access.ActorIntegration,
			access.ActorWorker,
		},
		AllSections: []auth.Section{auth.SectionFundraising},
	}
	membershipAuthOptions = access.CompanyAuthOptions{
		AllowedAudiences: []access.ActorKind{
			access.ActorStaff,
			access.ActorAPIKey,
			access.ActorIntegration,
			access.ActorWorker,
		},
		AllSections: []auth.Section{auth.SectionCustomers},
	}
)

// CompanyTracksFundraising mirrors Company::tracksFundraising().
func CompanyTracksFundraising(company *core.Record) bool {
	return company != nil && company.GetBool("features_fundraising")
}

// CompanyTracksMembership mirrors Company::tracksMembership().
func CompanyTracksMembership(company *core.Record) bool {
	return company != nil && company.GetBool("features_membership")
}

// CompanyTracksFunds mirrors Company::tracksFunds(): the restricted-fund method
// is selected and the funds feature is on.
func CompanyTracksFunds(company *core.Record) bool {
	return company != nil && company.GetBool("features_funds") &&
		company.GetString("contribution_method") == "restricted_fund"
}

// CompanyUsesRestrictedFundMethod mirrors Company::usesRestrictedFundMethod().
func CompanyUsesRestrictedFundMethod(company *core.Record) bool {
	return company != nil && company.GetString("contribution_method") == "restricted_fund"
}

// CompanyUsesDeferralMethod mirrors Company::usesDeferralMethod(): any
// non-profit entity that has not selected the restricted-fund method.
func CompanyUsesDeferralMethod(company *core.Record) bool {
	if company == nil || CompanyUsesRestrictedFundMethod(company) {
		return false
	}
	switch company.GetString("organization_type") {
	case "club", "non_profit", "charity":
		return true
	default:
		return false
	}
}

// DonationInput is the editable draft donation shape. Posted and void rows are
// immutable, like Laravel's SaveDonation action.
type DonationInput struct {
	ID                 int64  `json:"id,omitempty"`
	ContactID          int64  `json:"contact_id,omitempty"`
	GiftType           string `json:"gift_type"`
	DonationDate       string `json:"donation_date"`
	AmountCents        Cents  `json:"amount_cents"`
	IsRestricted       bool   `json:"is_restricted"`
	FundID             int64  `json:"fund_id,omitempty"`
	RestrictionNote    string `json:"restriction_note,omitempty"`
	DepositToAccountID int64  `json:"deposit_to_account_id,omitempty"`
	RevenueAccountID   int64  `json:"revenue_account_id,omitempty"`
	DeferredAccountID  int64  `json:"deferred_account_id,omitempty"`
	Notes              string `json:"notes,omitempty"`
}

// DonationResult is the staff projection of one donation.
type DonationResult struct {
	ID                 int64  `json:"id"`
	RecordID           string `json:"record_id"`
	ContactID          int64  `json:"contact_id,omitempty"`
	ContactName        string `json:"contact_name,omitempty"`
	DonationNo         string `json:"donation_no"`
	Status             string `json:"status"`
	GiftType           string `json:"gift_type"`
	DonationDate       string `json:"donation_date"`
	AmountCents        Cents  `json:"amount_cents"`
	CurrencyCode       string `json:"currency_code,omitempty"`
	IsRestricted       bool   `json:"is_restricted"`
	FundID             int64  `json:"fund_id,omitempty"`
	FundName           string `json:"fund_name,omitempty"`
	RestrictionNote    string `json:"restriction_note,omitempty"`
	DepositToAccountID int64  `json:"deposit_to_account_id,omitempty"`
	RevenueAccountID   int64  `json:"revenue_account_id,omitempty"`
	DeferredAccountID  int64  `json:"deferred_account_id,omitempty"`
	JournalEntryID     int64  `json:"journal_entry_id,omitempty"`
	Notes              string `json:"notes,omitempty"`
	PostedAt           string `json:"posted_at,omitempty"`
	VoidedAt           string `json:"voided_at,omitempty"`
	Created            string `json:"created,omitempty"`
	Updated            string `json:"updated,omitempty"`
}

// GrantInput is the editable draft grant shape.
type GrantInput struct {
	ID                 int64  `json:"id,omitempty"`
	FunderContactID    int64  `json:"funder_contact_id,omitempty"`
	Name               string `json:"name"`
	AwardAmountCents   Cents  `json:"award_amount_cents"`
	IsRestricted       *bool  `json:"is_restricted,omitempty"`
	FundID             int64  `json:"fund_id,omitempty"`
	PeriodStart        string `json:"period_start,omitempty"`
	PeriodEnd          string `json:"period_end,omitempty"`
	ReceivableOnAward  bool   `json:"receivable_on_award"`
	DepositToAccountID int64  `json:"deposit_to_account_id,omitempty"`
	DeferredAccountID  int64  `json:"deferred_account_id,omitempty"`
	RevenueAccountID   int64  `json:"revenue_account_id,omitempty"`
	RecognitionMethod  string `json:"recognition_method,omitempty"`
	Notes              string `json:"notes,omitempty"`
}

// GrantRecognitionResult is one recognition row on a grant.
type GrantRecognitionResult struct {
	ID              int64  `json:"id"`
	RecognitionDate string `json:"recognition_date"`
	AmountCents     Cents  `json:"amount_cents"`
	Memo            string `json:"memo,omitempty"`
	JournalEntryID  int64  `json:"journal_entry_id,omitempty"`
	VoidedAt        string `json:"voided_at,omitempty"`
}

// GrantResult is the staff projection of one grant.
type GrantResult struct {
	ID                    int64                    `json:"id"`
	RecordID              string                   `json:"record_id"`
	FunderContactID       int64                    `json:"funder_contact_id,omitempty"`
	FunderName            string                   `json:"funder_name,omitempty"`
	GrantNo               string                   `json:"grant_no"`
	Name                  string                   `json:"name"`
	Status                string                   `json:"status"`
	AwardAmountCents      Cents                    `json:"award_amount_cents"`
	CurrencyCode          string                   `json:"currency_code,omitempty"`
	IsRestricted          bool                     `json:"is_restricted"`
	FundID                int64                    `json:"fund_id,omitempty"`
	FundName              string                   `json:"fund_name,omitempty"`
	PeriodStart           string                   `json:"period_start,omitempty"`
	PeriodEnd             string                   `json:"period_end,omitempty"`
	ReceivableOnAward     bool                     `json:"receivable_on_award"`
	DepositToAccountID    int64                    `json:"deposit_to_account_id,omitempty"`
	DeferredAccountID     int64                    `json:"deferred_account_id,omitempty"`
	RevenueAccountID      int64                    `json:"revenue_account_id,omitempty"`
	RecognitionMethod     string                   `json:"recognition_method"`
	RecognizedToDateCents Cents                    `json:"recognized_to_date_cents"`
	DeferredBalanceCents  Cents                    `json:"deferred_balance_cents"`
	AwardJournalEntryID   int64                    `json:"award_journal_entry_id,omitempty"`
	Notes                 string                   `json:"notes,omitempty"`
	PostedAt              string                   `json:"posted_at,omitempty"`
	VoidedAt              string                   `json:"voided_at,omitempty"`
	Recognitions          []GrantRecognitionResult `json:"recognitions"`
	StraightLineCents     Cents                    `json:"straight_line_amount_cents"`
	Created               string                   `json:"created,omitempty"`
	Updated               string                   `json:"updated,omitempty"`
}

// SaveDonation creates or updates a draft donation, assigns DON-000001 on
// create, and flags the donor contact. Official receipts are out of scope.
func (s *Service) SaveDonation(ctx context.Context, actor *access.Principal, companyID string, input DonationInput) (DonationResult, error) {
	var out DonationResult
	txErr := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, fundraisingAuthOptions)
		if err != nil {
			return err
		}
		if !CompanyTracksFundraising(tenant.Company) {
			return ErrFundraisingFeatureOff
		}
		rec, err := saveDonationInTx(txApp, tenant, input)
		if err != nil {
			return err
		}
		out, err = loadDonationResultInTx(txApp, tenant.Company.Id, rec)
		return err
	})
	return out, txErr
}

func saveDonationInTx(txApp core.App, tenant *access.AuthorizedTenant, input DonationInput) (*core.Record, error) {
	if input.ID < 0 || input.ID > MaxSafeCents {
		return nil, fmt.Errorf("%w: donation id is out of range", ErrInvalidDocument)
	}
	gift := strings.TrimSpace(input.GiftType)
	if gift == "" {
		gift = "cash"
	}
	if gift != "cash" && gift != "in_kind" {
		return nil, fmt.Errorf("%w: gift type must be cash or in_kind", ErrInvalidDocument)
	}
	date, err := ParseDateOnly(strings.TrimSpace(input.DonationDate))
	if err != nil {
		return nil, fmt.Errorf("%w: enter a valid donation date", ErrInvalidDocument)
	}
	if input.AmountCents <= 0 || int64(input.AmountCents) > MaxSafeCents {
		return nil, fmt.Errorf("%w: a donation must have an amount greater than zero", ErrInvalidDocument)
	}
	if len([]rune(input.RestrictionNote)) > 1000 || len([]rune(input.Notes)) > 2000 {
		return nil, fmt.Errorf("%w: notes exceed their length limit", ErrInvalidDocument)
	}
	var contactRecordID string
	if input.ContactID != 0 {
		contact, err := findCompanyContactByPublicID(txApp, tenant.Company.Id, input.ContactID)
		if err != nil {
			return nil, err
		}
		contactRecordID = contact.Id
	}
	deposit, err := requireCompanyAccount(txApp, tenant.Company.Id, input.DepositToAccountID, "deposit-to account")
	if err != nil {
		return nil, err
	}
	var fund *core.Record
	if input.FundID != 0 {
		fund, err = findCompanyRecordByPublicID(txApp, CollectionFunds, tenant.Company.Id, input.FundID)
		if err != nil {
			return nil, err
		}
	}
	revenue, err := optionalCompanyAccount(txApp, tenant.Company.Id, input.RevenueAccountID)
	if err != nil {
		return nil, err
	}
	deferred, err := optionalCompanyAccount(txApp, tenant.Company.Id, input.DeferredAccountID)
	if err != nil {
		return nil, err
	}

	var rec *core.Record
	if input.ID == 0 {
		col, err := txApp.FindCollectionByNameOrId(access.CollectionDonations)
		if err != nil {
			return nil, err
		}
		publicID, err := NextSequence(txApp, "donations.public_id")
		if err != nil {
			return nil, err
		}
		seq, err := NextSequence(txApp, "company:"+tenant.Company.Id+":donation_no")
		if err != nil {
			return nil, err
		}
		rec = core.NewRecord(col)
		rec.Set("public_id", publicID)
		rec.Set("company", tenant.Company.Id)
		rec.Set("donation_no", fmt.Sprintf("DON-%06d", seq))
		rec.Set("status", "draft")
	} else {
		rec, err = findCompanyRecordByPublicID(txApp, access.CollectionDonations, tenant.Company.Id, input.ID)
		if err != nil {
			return nil, err
		}
		if rec.GetString("status") != "draft" {
			return nil, fmt.Errorf("%w: only draft donations can be edited", ErrDocumentConflict)
		}
	}
	rec.Set("contact", contactRecordID)
	rec.Set("gift_type", gift)
	rec.Set("donation_date", string(date))
	rec.Set("amount_cents", int64(input.AmountCents))
	rec.Set("is_restricted", input.IsRestricted)
	rec.Set("restriction_note", "")
	rec.Set("notes", strings.TrimSpace(input.Notes))
	rec.Set("deposit_to_account", deposit.Id)
	rec.Set("revenue_account", "")
	if revenue != nil {
		rec.Set("revenue_account", revenue.Id)
	}
	rec.Set("deferred_account", "")
	if deferred != nil {
		rec.Set("deferred_account", deferred.Id)
	}
	rec.Set("fund", "")
	if CompanyTracksFunds(tenant.Company) && fund != nil {
		rec.Set("fund", fund.Id)
	}
	if input.IsRestricted {
		rec.Set("restriction_note", strings.TrimSpace(input.RestrictionNote))
	}
	if err := txApp.Save(rec); err != nil {
		return nil, fmt.Errorf("save donation: %w", err)
	}
	if contactRecordID != "" {
		contact, err := txApp.FindRecordById(CollectionContacts, contactRecordID)
		if err != nil {
			return nil, err
		}
		if !contact.GetBool("is_donor") {
			contact.Set("is_donor", true)
			if err := txApp.Save(contact); err != nil {
				return nil, err
			}
		}
	}
	return rec, nil
}

// PostDonation posts the donation's cash-in entry. A restricted gift under the
// deferral method credits the deferred liability; otherwise it credits donation
// revenue (tagged with the fund under the restricted-fund method).
func (s *Service) PostDonation(ctx context.Context, actor *access.Principal, companyID string, publicID int64) (DonationResult, error) {
	var out DonationResult
	txErr := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, fundraisingAuthOptions)
		if err != nil {
			return err
		}
		if !CompanyTracksFundraising(tenant.Company) {
			return ErrFundraisingFeatureOff
		}
		rec, err := findCompanyRecordByPublicID(txApp, access.CollectionDonations, tenant.Company.Id, publicID)
		if err != nil {
			return err
		}
		if err := postDonationInTx(txApp, tenant, rec, time.Now().UTC()); err != nil {
			return err
		}
		out, err = loadDonationResultInTx(txApp, tenant.Company.Id, rec)
		return err
	})
	return out, txErr
}

func postDonationInTx(txApp core.App, tenant *access.AuthorizedTenant, rec *core.Record, nowUTC time.Time) error {
	if rec.GetString("company") != tenant.Company.Id {
		return ErrFundraisingNotFound
	}
	if rec.GetString("status") != "draft" || rec.GetString("journal_entry") != "" {
		return fmt.Errorf("%w: this donation is already posted or voided", ErrDocumentConflict)
	}
	date := DateOnly(rec.GetString("donation_date"))
	if err := enforceCompanyLockDate(tenant.Company, date); err != nil {
		return err
	}
	amount := rec.GetInt64("amount_cents")
	if amount <= 0 {
		return fmt.Errorf("%w: a donation must have an amount greater than zero", ErrInvalidDocument)
	}
	depositID := rec.GetString("deposit_to_account")
	if depositID == "" {
		return fmt.Errorf("%w: a deposit-to account is required to post a donation", ErrInvalidDocument)
	}
	deposit, err := companyAccountRecord(txApp, tenant.Company.Id, depositID)
	if err != nil {
		return err
	}
	credit, fundID, err := donationCreditLeg(txApp, tenant.Company, rec)
	if err != nil {
		return err
	}
	contact := rec.GetString("contact")
	blocked := rec.GetBool("is_restricted") && CompanyUsesDeferralMethod(tenant.Company)
	creditMemo := "Donation revenue"
	if rec.GetBool("is_restricted") {
		creditMemo = "Restricted donation"
	}
	entry, _, _, _, err := postSubledgerJournalWithSourceInTx(
		txApp, tenant, date, "Donation "+rec.GetString("donation_no"), DonationSourceKind, rec.Id,
		int64(rec.GetFloat("public_id")), true,
		[]subledgerJournalLine{
			{account: deposit, debit: amount, memo: "Donation received", contact: contact},
			{account: credit, credit: amount, memo: creditMemo, contact: contact, fund: fundID},
		},
		nowUTC,
	)
	if err != nil {
		return err
	}
	updates := map[string]any{
		"status":        "posted",
		"posted_at":     nowUTC,
		"journal_entry": entry.Id,
	}
	if rec.GetString("revenue_account") == "" && !blocked {
		updates["revenue_account"] = credit.Id
	}
	for key, value := range updates {
		rec.Set(key, value)
	}
	if tenant.Principal.Kind == access.ActorStaff {
		rec.Set("posted_by_user", tenant.Principal.ActorID)
	}
	if err := txApp.Save(rec); err != nil {
		return err
	}
	return writeDocumentAuditRow(txApp, tenant, nowUTC, "donation.posted", "donation", rec.Id, map[string]any{
		"donation_no":      rec.GetString("donation_no"),
		"amount_cents":     amount,
		"is_restricted":    rec.GetBool("is_restricted"),
		"journal_entry_id": lookupRecordPublicID(txApp, CollectionJournalEntries, entry.Id),
	})
}

func donationCreditLeg(txApp core.App, company *core.Record, rec *core.Record) (*core.Record, string, error) {
	if rec.GetBool("is_restricted") && CompanyUsesDeferralMethod(company) {
		if deferredID := rec.GetString("deferred_account"); deferredID != "" {
			acc, err := companyAccountRecord(txApp, company.Id, deferredID)
			return acc, "", err
		}
		acc, err := defaultDeferredAccount(txApp, company.Id)
		return acc, "", err
	}
	account, err := defaultDonationRevenueAccount(txApp, company.Id)
	if err != nil {
		return nil, "", err
	}
	if revenueID := rec.GetString("revenue_account"); revenueID != "" {
		account, err = companyAccountRecord(txApp, company.Id, revenueID)
		if err != nil {
			return nil, "", err
		}
	}
	fundID := ""
	if CompanyTracksFunds(company) {
		fundID = rec.GetString("fund")
	}
	return account, fundID, nil
}

// VoidDonation reverses the donation's journal on the company's current date
// (the paid subledger void rule) and marks the donation void.
func (s *Service) VoidDonation(ctx context.Context, actor *access.Principal, companyID string, publicID int64) (DonationResult, error) {
	var out DonationResult
	txErr := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, fundraisingAuthOptions)
		if err != nil {
			return err
		}
		if !CompanyTracksFundraising(tenant.Company) {
			return ErrFundraisingFeatureOff
		}
		rec, err := findCompanyRecordByPublicID(txApp, access.CollectionDonations, tenant.Company.Id, publicID)
		if err != nil {
			return err
		}
		if rec.GetString("status") == "void" {
			return fmt.Errorf("%w: this donation is already voided", ErrDocumentConflict)
		}
		journalID := rec.GetString("journal_entry")
		if journalID == "" {
			return fmt.Errorf("%w: a draft donation cannot be voided", ErrDocumentConflict)
		}
		now := time.Now().UTC()
		if _, err := voidSubledgerJournalInTx(txApp, tenant, journalID,
			"Void of donation "+rec.GetString("donation_no"), now); err != nil {
			return err
		}
		rec.Set("status", "void")
		rec.Set("voided_at", now)
		if tenant.Principal.Kind == access.ActorStaff {
			rec.Set("voided_by_user", tenant.Principal.ActorID)
		}
		if err := txApp.Save(rec); err != nil {
			return err
		}
		if err := writeDocumentAuditRow(txApp, tenant, now, "donation.voided", "donation", rec.Id, map[string]any{
			"donation_no":      rec.GetString("donation_no"),
			"journal_entry_id": lookupRecordPublicID(txApp, CollectionJournalEntries, journalID),
		}); err != nil {
			return err
		}
		out, err = loadDonationResultInTx(txApp, tenant.Company.Id, rec)
		return err
	})
	return out, txErr
}

// ReadDonation returns one donation for the staff detail screen.
func (s *Service) ReadDonation(ctx context.Context, actor *access.Principal, companyID string, publicID int64) (DonationResult, error) {
	var out DonationResult
	txErr := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, fundraisingAuthOptions)
		if err != nil {
			return err
		}
		if !CompanyTracksFundraising(tenant.Company) {
			return ErrFundraisingFeatureOff
		}
		rec, err := findCompanyRecordByPublicID(txApp, access.CollectionDonations, tenant.Company.Id, publicID)
		if err != nil {
			return err
		}
		out, err = loadDonationResultInTx(txApp, tenant.Company.Id, rec)
		return err
	})
	return out, txErr
}

func loadDonationResultInTx(txApp core.App, companyID string, rec *core.Record) (DonationResult, error) {
	if rec.GetString("company") != companyID {
		return DonationResult{}, ErrFundraisingNotFound
	}
	amount, err := CentsFromRecord(rec.GetFloat("amount_cents"))
	if err != nil {
		return DonationResult{}, err
	}
	out := DonationResult{
		ID:                 int64(rec.GetFloat("public_id")),
		RecordID:           rec.Id,
		ContactID:          lookupRecordPublicID(txApp, CollectionContacts, rec.GetString("contact")),
		DonationNo:         rec.GetString("donation_no"),
		Status:             rec.GetString("status"),
		GiftType:           rec.GetString("gift_type"),
		DonationDate:       rec.GetString("donation_date"),
		AmountCents:        amount,
		CurrencyCode:       rec.GetString("currency_code"),
		IsRestricted:       rec.GetBool("is_restricted"),
		FundID:             lookupRecordPublicID(txApp, CollectionFunds, rec.GetString("fund")),
		RestrictionNote:    rec.GetString("restriction_note"),
		DepositToAccountID: lookupRecordPublicID(txApp, CollectionAccounts, rec.GetString("deposit_to_account")),
		RevenueAccountID:   lookupRecordPublicID(txApp, CollectionAccounts, rec.GetString("revenue_account")),
		DeferredAccountID:  lookupRecordPublicID(txApp, CollectionAccounts, rec.GetString("deferred_account")),
		JournalEntryID:     lookupRecordPublicID(txApp, CollectionJournalEntries, rec.GetString("journal_entry")),
		Notes:              rec.GetString("notes"),
		Created:            rec.GetString("created"),
		Updated:            rec.GetString("updated"),
	}
	if out.ContactID != 0 {
		out.ContactName = lookupRecordString(txApp, CollectionContacts, rec.GetString("contact"), "display_name")
	}
	if out.FundID != 0 {
		out.FundName = lookupRecordString(txApp, CollectionFunds, rec.GetString("fund"), "name")
	}
	if posted := rec.GetDateTime("posted_at"); !posted.IsZero() {
		out.PostedAt = posted.Time().UTC().Format(time.RFC3339)
	}
	if voided := rec.GetDateTime("voided_at"); !voided.IsZero() {
		out.VoidedAt = voided.Time().UTC().Format(time.RFC3339)
	}
	return out, nil
}

// SaveGrant creates or updates a draft grant and flags the funder contact.
func (s *Service) SaveGrant(ctx context.Context, actor *access.Principal, companyID string, input GrantInput) (GrantResult, error) {
	var out GrantResult
	txErr := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, fundraisingAuthOptions)
		if err != nil {
			return err
		}
		if !CompanyTracksFundraising(tenant.Company) {
			return ErrFundraisingFeatureOff
		}
		rec, err := saveGrantInTx(txApp, tenant, input)
		if err != nil {
			return err
		}
		out, err = loadGrantResultInTx(txApp, tenant.Company.Id, rec)
		return err
	})
	return out, txErr
}

func saveGrantInTx(txApp core.App, tenant *access.AuthorizedTenant, input GrantInput) (*core.Record, error) {
	if input.ID < 0 || input.ID > MaxSafeCents {
		return nil, fmt.Errorf("%w: grant id is out of range", ErrInvalidDocument)
	}
	name := strings.TrimSpace(input.Name)
	if name == "" || len([]rune(name)) > 255 {
		return nil, fmt.Errorf("%w: enter a grant name of up to 255 characters", ErrInvalidDocument)
	}
	if input.AwardAmountCents <= 0 || int64(input.AwardAmountCents) > MaxSafeCents {
		return nil, fmt.Errorf("%w: an award must have an amount greater than zero", ErrInvalidDocument)
	}
	periodStart, periodEnd := strings.TrimSpace(input.PeriodStart), strings.TrimSpace(input.PeriodEnd)
	if periodStart != "" {
		if _, err := ParseDateOnly(periodStart); err != nil {
			return nil, fmt.Errorf("%w: enter a valid period start", ErrInvalidDocument)
		}
	}
	if periodEnd != "" {
		if _, err := ParseDateOnly(periodEnd); err != nil {
			return nil, fmt.Errorf("%w: enter a valid period end", ErrInvalidDocument)
		}
		if periodStart != "" && periodEnd < periodStart {
			return nil, fmt.Errorf("%w: the period end must be on or after the start", ErrInvalidDocument)
		}
	}
	method := strings.TrimSpace(input.RecognitionMethod)
	if method == "" {
		method = "manual"
	}
	if method != "manual" && method != "straight_line" {
		return nil, fmt.Errorf("%w: select a valid recognition method", ErrInvalidDocument)
	}
	if len([]rune(input.Notes)) > 2000 {
		return nil, fmt.Errorf("%w: notes exceed their length limit", ErrInvalidDocument)
	}
	var funderRecordID string
	if input.FunderContactID != 0 {
		contact, err := findCompanyContactByPublicID(txApp, tenant.Company.Id, input.FunderContactID)
		if err != nil {
			return nil, err
		}
		funderRecordID = contact.Id
	}
	var fund *core.Record
	var err error
	if input.FundID != 0 {
		fund, err = findCompanyRecordByPublicID(txApp, CollectionFunds, tenant.Company.Id, input.FundID)
		if err != nil {
			return nil, err
		}
	}
	deposit, err := optionalCompanyAccount(txApp, tenant.Company.Id, input.DepositToAccountID)
	if err != nil {
		return nil, err
	}
	deferred, err := optionalCompanyAccount(txApp, tenant.Company.Id, input.DeferredAccountID)
	if err != nil {
		return nil, err
	}
	revenue, err := optionalCompanyAccount(txApp, tenant.Company.Id, input.RevenueAccountID)
	if err != nil {
		return nil, err
	}

	var rec *core.Record
	if input.ID == 0 {
		col, err := txApp.FindCollectionByNameOrId(access.CollectionGrants)
		if err != nil {
			return nil, err
		}
		publicID, err := NextSequence(txApp, "grants.public_id")
		if err != nil {
			return nil, err
		}
		seq, err := NextSequence(txApp, "company:"+tenant.Company.Id+":grant_no")
		if err != nil {
			return nil, err
		}
		rec = core.NewRecord(col)
		rec.Set("public_id", publicID)
		rec.Set("company", tenant.Company.Id)
		rec.Set("grant_no", fmt.Sprintf("GR-%06d", seq))
		rec.Set("status", "draft")
		rec.Set("recognized_to_date_cents", int64(0))
	} else {
		rec, err = findCompanyRecordByPublicID(txApp, access.CollectionGrants, tenant.Company.Id, input.ID)
		if err != nil {
			return nil, err
		}
		if rec.GetString("status") != "draft" {
			return nil, fmt.Errorf("%w: only draft grants can be edited", ErrDocumentConflict)
		}
	}
	rec.Set("funder_contact", funderRecordID)
	rec.Set("name", name)
	rec.Set("award_amount_cents", int64(input.AwardAmountCents))
	restricted := true
	if input.IsRestricted != nil {
		restricted = *input.IsRestricted
	}
	rec.Set("is_restricted", restricted)
	rec.Set("period_start", periodStart)
	rec.Set("period_end", periodEnd)
	rec.Set("receivable_on_award", input.ReceivableOnAward)
	rec.Set("recognition_method", method)
	rec.Set("notes", strings.TrimSpace(input.Notes))
	rec.Set("deposit_to_account", "")
	if deposit != nil {
		rec.Set("deposit_to_account", deposit.Id)
	}
	rec.Set("deferred_account", "")
	if deferred != nil {
		rec.Set("deferred_account", deferred.Id)
	}
	rec.Set("revenue_account", "")
	if revenue != nil {
		rec.Set("revenue_account", revenue.Id)
	}
	rec.Set("fund", "")
	if CompanyTracksFunds(tenant.Company) && fund != nil {
		rec.Set("fund", fund.Id)
	}
	if err := txApp.Save(rec); err != nil {
		return nil, fmt.Errorf("save grant: %w", err)
	}
	if funderRecordID != "" {
		contact, err := txApp.FindRecordById(CollectionContacts, funderRecordID)
		if err != nil {
			return nil, err
		}
		if !contact.GetBool("is_donor") {
			contact.Set("is_donor", true)
			if err := txApp.Save(contact); err != nil {
				return nil, err
			}
		}
	}
	return rec, nil
}

// PostGrantAward books the award. Restricted grants under the deferral method
// credit the deferred liability; everything else credits grant revenue, and the
// restricted-fund method tags both legs with the fund.
func (s *Service) PostGrantAward(ctx context.Context, actor *access.Principal, companyID string, publicID int64) (GrantResult, error) {
	var out GrantResult
	txErr := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, fundraisingAuthOptions)
		if err != nil {
			return err
		}
		if !CompanyTracksFundraising(tenant.Company) {
			return ErrFundraisingFeatureOff
		}
		rec, err := findCompanyRecordByPublicID(txApp, access.CollectionGrants, tenant.Company.Id, publicID)
		if err != nil {
			return err
		}
		if err := postGrantAwardInTx(txApp, tenant, rec, time.Now().UTC()); err != nil {
			return err
		}
		out, err = loadGrantResultInTx(txApp, tenant.Company.Id, rec)
		return err
	})
	return out, txErr
}

func postGrantAwardInTx(txApp core.App, tenant *access.AuthorizedTenant, rec *core.Record, nowUTC time.Time) error {
	if rec.GetString("company") != tenant.Company.Id {
		return ErrFundraisingNotFound
	}
	if rec.GetString("status") != "draft" || rec.GetString("award_journal_entry") != "" {
		return fmt.Errorf("%w: this grant award is already posted or voided", ErrDocumentConflict)
	}
	entryDate := DateOnly(strings.TrimSpace(rec.GetString("period_start")))
	if entryDate == "" {
		entryDate = companyToday(tenant.Company, nowUTC)
	}
	if err := enforceCompanyLockDate(tenant.Company, entryDate); err != nil {
		return err
	}
	award := rec.GetInt64("award_amount_cents")
	if award <= 0 {
		return fmt.Errorf("%w: a grant award must be greater than zero", ErrInvalidDocument)
	}
	depositID := rec.GetString("deposit_to_account")
	if depositID == "" {
		return fmt.Errorf("%w: a deposit-to / receivable account is required to post a grant award", ErrInvalidDocument)
	}
	deposit, err := companyAccountRecord(txApp, tenant.Company.Id, depositID)
	if err != nil {
		return err
	}
	deferred := rec.GetBool("is_restricted") && CompanyUsesDeferralMethod(tenant.Company)
	var credit *core.Record
	if deferred {
		credit, err = grantDeferredAccount(txApp, tenant.Company, rec)
	} else {
		credit, err = grantRevenueAccount(txApp, tenant.Company, rec)
	}
	if err != nil {
		return err
	}
	fundID := ""
	if CompanyUsesRestrictedFundMethod(tenant.Company) {
		fundID = rec.GetString("fund")
	}
	contact := rec.GetString("funder_contact")
	creditMemo := "Grant revenue"
	if deferred {
		creditMemo = "Deferred grant"
	}
	entry, _, _, _, err := postSubledgerJournalWithSourceInTx(
		txApp, tenant, entryDate,
		"Grant award "+rec.GetString("grant_no")+" — "+rec.GetString("name"),
		GrantSourceKind, rec.Id, int64(rec.GetFloat("public_id")), true,
		[]subledgerJournalLine{
			{account: deposit, debit: award, memo: "Grant received", contact: contact, fund: fundID},
			{account: credit, credit: award, memo: creditMemo, contact: contact, fund: fundID},
		},
		nowUTC,
	)
	if err != nil {
		return err
	}
	recognized := award
	status := "completed"
	if deferred {
		recognized = 0
		status = "active"
	}
	rec.Set("status", status)
	rec.Set("recognized_to_date_cents", recognized)
	rec.Set("posted_at", nowUTC)
	rec.Set("award_journal_entry", entry.Id)
	if !deferred && rec.GetString("revenue_account") == "" {
		rec.Set("revenue_account", credit.Id)
	}
	if tenant.Principal.Kind == access.ActorStaff {
		rec.Set("posted_by_user", tenant.Principal.ActorID)
	}
	if err := txApp.Save(rec); err != nil {
		return err
	}
	return writeDocumentAuditRow(txApp, tenant, nowUTC, "grant.posted", "grant", rec.Id, map[string]any{
		"grant_no":           rec.GetString("grant_no"),
		"award_amount_cents": award,
		"deferred":           deferred,
		"journal_entry_id":   lookupRecordPublicID(txApp, CollectionJournalEntries, entry.Id),
	})
}

// RecognizeGrant releases a slice of a deferred grant into revenue.
func (s *Service) RecognizeGrant(ctx context.Context, actor *access.Principal, companyID string, publicID int64, amountCents Cents, date, memo string) (GrantResult, error) {
	var out GrantResult
	txErr := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, fundraisingAuthOptions)
		if err != nil {
			return err
		}
		if !CompanyTracksFundraising(tenant.Company) {
			return ErrFundraisingFeatureOff
		}
		rec, err := findCompanyRecordByPublicID(txApp, access.CollectionGrants, tenant.Company.Id, publicID)
		if err != nil {
			return err
		}
		if err := recognizeGrantInTx(txApp, tenant, rec, amountCents, date, memo, time.Now().UTC()); err != nil {
			return err
		}
		out, err = loadGrantResultInTx(txApp, tenant.Company.Id, rec)
		return err
	})
	return out, txErr
}

func recognizeGrantInTx(txApp core.App, tenant *access.AuthorizedTenant, rec *core.Record, amountCents Cents, date, memo string, nowUTC time.Time) error {
	if rec.GetString("company") != tenant.Company.Id {
		return ErrFundraisingNotFound
	}
	status := rec.GetString("status")
	if rec.GetString("award_journal_entry") == "" || status == "void" || status == "draft" {
		return fmt.Errorf("%w: only a posted, active grant can recognize revenue", ErrDocumentConflict)
	}
	if amountCents <= 0 || int64(amountCents) > MaxSafeCents {
		return fmt.Errorf("%w: the recognition amount must be greater than zero", ErrInvalidDocument)
	}
	recognized := rec.GetInt64("recognized_to_date_cents")
	award := rec.GetInt64("award_amount_cents")
	if recognized+int64(amountCents) > award {
		return fmt.Errorf("%w: recognition would exceed the grant award", ErrDocumentConflict)
	}
	recognitionDate := strings.TrimSpace(date)
	if recognitionDate == "" {
		recognitionDate = string(companyToday(tenant.Company, nowUTC))
	}
	parsed, err := ParseDateOnly(recognitionDate)
	if err != nil {
		return fmt.Errorf("%w: enter a valid recognition date", ErrInvalidDocument)
	}
	recognitionDate = string(parsed)
	if err := enforceCompanyLockDate(tenant.Company, parsed); err != nil {
		return err
	}
	deferred, err := grantDeferredAccount(txApp, tenant.Company, rec)
	if err != nil {
		return err
	}
	revenue, err := grantRevenueAccount(txApp, tenant.Company, rec)
	if err != nil {
		return err
	}
	fundID := ""
	if CompanyUsesRestrictedFundMethod(tenant.Company) {
		fundID = rec.GetString("fund")
	}
	entryMemo := strings.TrimSpace(memo)
	if entryMemo == "" {
		entryMemo = "Grant revenue recognized — " + rec.GetString("grant_no")
	}
	if len([]rune(entryMemo)) > 65535 {
		return fmt.Errorf("%w: the memo is too long", ErrInvalidDocument)
	}
	entry, _, _, _, err := postSubledgerJournalWithSourceInTx(
		txApp, tenant, parsed, entryMemo, GrantSourceKind, rec.Id,
		int64(rec.GetFloat("public_id")), true,
		[]subledgerJournalLine{
			{account: deferred, debit: int64(amountCents), memo: "Release deferred grant", fund: fundID},
			{account: revenue, credit: int64(amountCents), memo: "Grant revenue recognized", fund: fundID},
		},
		nowUTC,
	)
	if err != nil {
		return err
	}
	col, err := txApp.FindCollectionByNameOrId(access.CollectionGrantRecognitions)
	if err != nil {
		return err
	}
	publicID, err := NextSequence(txApp, "grant_recognitions.public_id")
	if err != nil {
		return err
	}
	row := core.NewRecord(col)
	row.Set("public_id", publicID)
	row.Set("company", tenant.Company.Id)
	row.Set("grant", rec.Id)
	row.Set("recognition_date", recognitionDate)
	row.Set("amount_cents", int64(amountCents))
	row.Set("memo", strings.TrimSpace(memo))
	row.Set("journal_entry", entry.Id)
	if err := txApp.Save(row); err != nil {
		return fmt.Errorf("save grant recognition: %w", err)
	}
	newTotal := recognized + int64(amountCents)
	newStatus := "active"
	if newTotal >= award {
		newStatus = "completed"
	}
	rec.Set("recognized_to_date_cents", newTotal)
	rec.Set("status", newStatus)
	if err := txApp.Save(rec); err != nil {
		return err
	}
	return writeDocumentAuditRow(txApp, tenant, nowUTC, "grant.recognized", "grant", rec.Id, map[string]any{
		"grant_no":                 rec.GetString("grant_no"),
		"amount_cents":             int64(amountCents),
		"recognized_to_date_cents": newTotal,
		"journal_entry_id":         lookupRecordPublicID(txApp, CollectionJournalEntries, entry.Id),
	})
}

// VoidGrant reverses the award and every live recognition on the company's
// current date, then marks the grant void.
func (s *Service) VoidGrant(ctx context.Context, actor *access.Principal, companyID string, publicID int64) (GrantResult, error) {
	var out GrantResult
	txErr := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, fundraisingAuthOptions)
		if err != nil {
			return err
		}
		if !CompanyTracksFundraising(tenant.Company) {
			return ErrFundraisingFeatureOff
		}
		rec, err := findCompanyRecordByPublicID(txApp, access.CollectionGrants, tenant.Company.Id, publicID)
		if err != nil {
			return err
		}
		if rec.GetString("status") == "void" {
			return fmt.Errorf("%w: this grant is already voided", ErrDocumentConflict)
		}
		awardID := rec.GetString("award_journal_entry")
		if awardID == "" {
			return fmt.Errorf("%w: a draft grant cannot be voided", ErrDocumentConflict)
		}
		now := time.Now().UTC()
		recognitions, err := txApp.FindRecordsByFilter(access.CollectionGrantRecognitions,
			"company = {:company} && grant = {:grant} && voided_at = ''",
			"public_id", 0, 0, dbx.Params{"company": tenant.Company.Id, "grant": rec.Id})
		if err != nil {
			return err
		}
		for _, recognition := range recognitions {
			if journalID := recognition.GetString("journal_entry"); journalID != "" {
				if _, err := voidSubledgerJournalInTx(txApp, tenant, journalID,
					"Void of grant recognition (grant "+rec.GetString("grant_no")+")", now); err != nil {
					return err
				}
			}
			recognition.Set("voided_at", now)
			if err := txApp.Save(recognition); err != nil {
				return err
			}
		}
		if _, err := voidSubledgerJournalInTx(txApp, tenant, awardID,
			"Void of grant award "+rec.GetString("grant_no"), now); err != nil {
			return err
		}
		rec.Set("status", "void")
		rec.Set("voided_at", now)
		if tenant.Principal.Kind == access.ActorStaff {
			rec.Set("voided_by_user", tenant.Principal.ActorID)
		}
		if err := txApp.Save(rec); err != nil {
			return err
		}
		if err := writeDocumentAuditRow(txApp, tenant, now, "grant.voided", "grant", rec.Id, map[string]any{
			"grant_no":         rec.GetString("grant_no"),
			"journal_entry_id": lookupRecordPublicID(txApp, CollectionJournalEntries, awardID),
		}); err != nil {
			return err
		}
		out, err = loadGrantResultInTx(txApp, tenant.Company.Id, rec)
		return err
	})
	return out, txErr
}

// ReadGrant returns one grant for the staff detail screen.
func (s *Service) ReadGrant(ctx context.Context, actor *access.Principal, companyID string, publicID int64) (GrantResult, error) {
	var out GrantResult
	txErr := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, fundraisingAuthOptions)
		if err != nil {
			return err
		}
		if !CompanyTracksFundraising(tenant.Company) {
			return ErrFundraisingFeatureOff
		}
		rec, err := findCompanyRecordByPublicID(txApp, access.CollectionGrants, tenant.Company.Id, publicID)
		if err != nil {
			return err
		}
		out, err = loadGrantResultInTx(txApp, tenant.Company.Id, rec)
		return err
	})
	return out, txErr
}

func loadGrantResultInTx(txApp core.App, companyID string, rec *core.Record) (GrantResult, error) {
	if rec.GetString("company") != companyID {
		return GrantResult{}, ErrFundraisingNotFound
	}
	award, err := CentsFromRecord(rec.GetFloat("award_amount_cents"))
	if err != nil {
		return GrantResult{}, err
	}
	recognized, err := CentsFromRecord(rec.GetFloat("recognized_to_date_cents"))
	if err != nil {
		return GrantResult{}, err
	}
	deferred := award - recognized
	if deferred < 0 {
		deferred = 0
	}
	out := GrantResult{
		ID:                    int64(rec.GetFloat("public_id")),
		RecordID:              rec.Id,
		FunderContactID:       lookupRecordPublicID(txApp, CollectionContacts, rec.GetString("funder_contact")),
		GrantNo:               rec.GetString("grant_no"),
		Name:                  rec.GetString("name"),
		Status:                rec.GetString("status"),
		AwardAmountCents:      award,
		CurrencyCode:          rec.GetString("currency_code"),
		IsRestricted:          rec.GetBool("is_restricted"),
		FundID:                lookupRecordPublicID(txApp, CollectionFunds, rec.GetString("fund")),
		PeriodStart:           rec.GetString("period_start"),
		PeriodEnd:             rec.GetString("period_end"),
		ReceivableOnAward:     rec.GetBool("receivable_on_award"),
		DepositToAccountID:    lookupRecordPublicID(txApp, CollectionAccounts, rec.GetString("deposit_to_account")),
		DeferredAccountID:     lookupRecordPublicID(txApp, CollectionAccounts, rec.GetString("deferred_account")),
		RevenueAccountID:      lookupRecordPublicID(txApp, CollectionAccounts, rec.GetString("revenue_account")),
		RecognitionMethod:     rec.GetString("recognition_method"),
		RecognizedToDateCents: recognized,
		DeferredBalanceCents:  deferred,
		AwardJournalEntryID:   lookupRecordPublicID(txApp, CollectionJournalEntries, rec.GetString("award_journal_entry")),
		Notes:                 rec.GetString("notes"),
		StraightLineCents:     straightLineGrantCents(rec.GetString("period_start"), rec.GetString("period_end"), award, deferred),
		Recognitions:          []GrantRecognitionResult{},
		Created:               rec.GetString("created"),
		Updated:               rec.GetString("updated"),
	}
	if out.FunderContactID != 0 {
		out.FunderName = lookupRecordString(txApp, CollectionContacts, rec.GetString("funder_contact"), "display_name")
	}
	if out.FundID != 0 {
		out.FundName = lookupRecordString(txApp, CollectionFunds, rec.GetString("fund"), "name")
	}
	if posted := rec.GetDateTime("posted_at"); !posted.IsZero() {
		out.PostedAt = posted.Time().UTC().Format(time.RFC3339)
	}
	if voided := rec.GetDateTime("voided_at"); !voided.IsZero() {
		out.VoidedAt = voided.Time().UTC().Format(time.RFC3339)
	}
	rows, err := txApp.FindRecordsByFilter(access.CollectionGrantRecognitions,
		"company = {:company} && grant = {:grant}", "public_id", 0, 0,
		dbx.Params{"company": companyID, "grant": rec.Id})
	if err != nil {
		return GrantResult{}, err
	}
	for _, row := range rows {
		amount, err := CentsFromRecord(row.GetFloat("amount_cents"))
		if err != nil {
			return GrantResult{}, err
		}
		item := GrantRecognitionResult{
			ID:              int64(row.GetFloat("public_id")),
			RecognitionDate: row.GetString("recognition_date"),
			AmountCents:     amount,
			Memo:            row.GetString("memo"),
			JournalEntryID:  lookupRecordPublicID(txApp, CollectionJournalEntries, row.GetString("journal_entry")),
		}
		if voided := row.GetDateTime("voided_at"); !voided.IsZero() {
			item.VoidedAt = voided.Time().UTC().Format(time.RFC3339)
		}
		out.Recognitions = append(out.Recognitions, item)
	}
	return out, nil
}

// straightLineGrantCents suggests one period's recognition: the award over the
// full months of the period, or the whole unrecognized balance without one.
func straightLineGrantCents(start, end string, award, deferred Cents) Cents {
	startDate, err := time.Parse(time.DateOnly, start)
	if err != nil {
		return deferred
	}
	endDate, err := time.Parse(time.DateOnly, end)
	if err != nil {
		return deferred
	}
	months := (endDate.Year()-startDate.Year())*12 + int(endDate.Month()-startDate.Month()) + 1
	if endDate.Day() < startDate.Day() {
		months--
	}
	return award / Cents(max(1, months))
}

// EnsureFundraisingAccounts mirrors App\Actions\Fundraising\EnsureFundraisingAccounts:
// it backfills the donation revenue, grant revenue and deferred-liability
// accounts by name keyword, preferring 4900/4910/2500 but stepping to the next
// free code. It is idempotent and returns the number of accounts created.
func EnsureFundraisingAccounts(txApp core.App, company *core.Record, actor *access.Principal) (int, error) {
	created := 0
	specs := []struct {
		subtype  string
		keywords []string
		code     string
		name     string
		acctType string
		normal   string
	}{
		{"income", []string{"donation", "contribution"}, "4900", "Donations & Contributions", "income", "credit"},
		{"income", []string{"grant"}, "4910", "Grant Revenue", "income", "credit"},
		{"current_liability", []string{"deferred"}, "2500", "Deferred / Restricted Grants", "liability", "credit"},
	}
	for _, spec := range specs {
		exists, err := fundraisingAccountExists(txApp, company.Id, spec.acctType, spec.keywords)
		if err != nil {
			return 0, err
		}
		if exists {
			continue
		}
		code, err := nextFreeAccountCode(txApp, company.Id, spec.code)
		if err != nil {
			return 0, err
		}
		if err := createFundraisingAccount(txApp, company, actor, code, spec.name, spec.acctType, spec.subtype, spec.normal); err != nil {
			return 0, err
		}
		created++
	}
	return created, nil
}

func fundraisingAccountExists(txApp core.App, companyID, accountType string, keywords []string) (bool, error) {
	query := "company = {:company} && type = {:type} && ("
	params := dbx.Params{"company": companyID, "type": accountType}
	for index, keyword := range keywords {
		if index > 0 {
			query += " || "
		}
		key := "kw" + strconv.Itoa(index)
		query += "name ~ {:" + key + "}"
		params[key] = keyword
	}
	query += ")"
	_, err := txApp.FindFirstRecordByFilter(CollectionAccounts, query, params)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

func nextFreeAccountCode(txApp core.App, companyID, preferred string) (string, error) {
	n, err := strconv.Atoi(preferred)
	if err != nil {
		return "", fmt.Errorf("invalid account code preference %q", preferred)
	}
	for attempts := 0; attempts < 1000; attempts++ {
		candidate := strconv.Itoa(n)
		_, err := txApp.FindFirstRecordByFilter(CollectionAccounts,
			"company = {:company} && code = {:code}", dbx.Params{"company": companyID, "code": candidate})
		if errors.Is(err, sql.ErrNoRows) {
			return candidate, nil
		}
		if err != nil {
			return "", err
		}
		n++
	}
	return "", fmt.Errorf("no free account code near %q", preferred)
}

func createFundraisingAccount(txApp core.App, company *core.Record, actor *access.Principal, code, name, accountType, subtype, normal string) error {
	publicID, err := NextSequence(txApp, SequenceScopePublicAccounts)
	if err != nil {
		return err
	}
	col, err := txApp.FindCollectionByNameOrId(CollectionAccounts)
	if err != nil {
		return err
	}
	rec := core.NewRecord(col)
	rec.Set("public_id", publicID)
	rec.Set("company", company.Id)
	rec.Set("code", code)
	rec.Set("name", name)
	rec.Set("type", accountType)
	rec.Set("subtype", subtype)
	rec.Set("normal_balance", normal)
	rec.Set("is_active", true)
	rec.Set("is_system", false)
	rec.Set("balance_cents", int64(0))
	if err := txApp.Save(rec); err != nil {
		return fmt.Errorf("create fundraising account %s: %w", code, err)
	}
	return audit.Append(txApp, audit.Event{
		CompanyID: company.Id, ActorCollection: actor.Collection, ActorID: actor.ActorID,
		RequestDetails: actor.AuditRequest, Action: "account.created", ResourceType: "account",
		ResourceID: rec.Id, Payload: map[string]any{"attributes": AuditModelAttributes(rec)},
	})
}

func defaultDonationRevenueAccount(txApp core.App, companyID string) (*core.Record, error) {
	rec, err := firstAccountByCode(txApp,
		"company = {:company} && type = 'income' && is_active = true && (name ~ 'donation' || name ~ 'contribution')",
		dbx.Params{"company": companyID})
	if err == nil && rec != nil {
		return rec, nil
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	rec, err = firstAccountByCode(txApp, "company = {:company} && type = 'income'", dbx.Params{"company": companyID})
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, fmt.Errorf("%w: no donation revenue account is available to post the donation", ErrInvalidDocument)
		}
		return nil, err
	}
	return rec, nil
}

func defaultGrantRevenueAccount(txApp core.App, companyID string) (*core.Record, error) {
	rec, err := firstAccountByCode(txApp,
		"company = {:company} && type = 'income' && is_active = true && name ~ 'grant'",
		dbx.Params{"company": companyID})
	if err == nil && rec != nil {
		return rec, nil
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	rec, err = firstAccountByCode(txApp, "company = {:company} && type = 'income'", dbx.Params{"company": companyID})
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, fmt.Errorf("%w: no grant revenue account is available to post the grant", ErrInvalidDocument)
		}
		return nil, err
	}
	return rec, nil
}

func defaultDeferredAccount(txApp core.App, companyID string) (*core.Record, error) {
	rec, err := firstAccountByCode(txApp,
		"company = {:company} && subtype = 'current_liability' && (name ~ 'deferred' || code = '2500')",
		dbx.Params{"company": companyID})
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, fmt.Errorf("%w: no deferred-contribution liability account is available; set one or run fundraising account setup", ErrInvalidDocument)
		}
		return nil, err
	}
	return rec, nil
}

func defaultGrantDeferredAccount(txApp core.App, companyID string) (*core.Record, error) {
	rec, err := firstAccountByCode(txApp,
		"company = {:company} && name ~ 'deferred'", dbx.Params{"company": companyID})
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, fmt.Errorf("%w: no deferred-contribution liability account is available", ErrInvalidDocument)
		}
		return nil, err
	}
	return rec, nil
}

// firstAccountByCode returns the lowest-coded account matching the filter,
// mirroring Laravel's orderBy('code')->first().
func firstAccountByCode(txApp core.App, filter string, params dbx.Params) (*core.Record, error) {
	records, err := txApp.FindRecordsByFilter(CollectionAccounts, filter, "code", 1, 0, params)
	if err != nil {
		return nil, err
	}
	if len(records) == 0 {
		return nil, sql.ErrNoRows
	}
	return records[0], nil
}

func grantDeferredAccount(txApp core.App, company *core.Record, rec *core.Record) (*core.Record, error) {
	if id := rec.GetString("deferred_account"); id != "" {
		return companyAccountRecord(txApp, company.Id, id)
	}
	return defaultGrantDeferredAccount(txApp, company.Id)
}

func grantRevenueAccount(txApp core.App, company *core.Record, rec *core.Record) (*core.Record, error) {
	if id := rec.GetString("revenue_account"); id != "" {
		return companyAccountRecord(txApp, company.Id, id)
	}
	return defaultGrantRevenueAccount(txApp, company.Id)
}

func companyAccountRecord(txApp core.App, companyID, recordID string) (*core.Record, error) {
	if strings.TrimSpace(recordID) == "" {
		return nil, fmt.Errorf("%w: an account is required", ErrInvalidDocument)
	}
	rec, err := txApp.FindRecordById(CollectionAccounts, recordID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrDocumentNotFound
		}
		return nil, err
	}
	if rec.GetString("company") != companyID {
		return nil, ErrDocumentNotFound
	}
	return rec, nil
}

func requireCompanyAccount(txApp core.App, companyID string, publicID int64, label string) (*core.Record, error) {
	if publicID == 0 {
		return nil, fmt.Errorf("%w: a %s is required", ErrInvalidDocument, label)
	}
	rec, err := findCompanyRecordByPublicID(txApp, CollectionAccounts, companyID, publicID)
	if err != nil {
		return nil, err
	}
	return rec, nil
}

func optionalCompanyAccount(txApp core.App, companyID string, publicID int64) (*core.Record, error) {
	if publicID == 0 {
		return nil, nil
	}
	return findCompanyRecordByPublicID(txApp, CollectionAccounts, companyID, publicID)
}

func lookupRecordString(txApp core.App, collection, recordID, field string) string {
	if recordID == "" {
		return ""
	}
	rec, err := txApp.FindRecordById(collection, recordID)
	if err != nil || rec == nil {
		return ""
	}
	return rec.GetString(field)
}

// GrantStraightLineCents exposes the recognition helper to the staff form's
// "recognize" modal and tests.
func GrantStraightLineCents(grant GrantResult) Cents {
	return straightLineGrantCents(grant.PeriodStart, grant.PeriodEnd, grant.AwardAmountCents, grant.DeferredBalanceCents)
}

// ListDonations returns the staff donation list, newest date first.
func (s *Service) ListDonations(ctx context.Context, actor *access.Principal, companyID, search, status string) ([]DonationResult, error) {
	out := []DonationResult{}
	txErr := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, fundraisingAuthOptions)
		if err != nil {
			return err
		}
		if !CompanyTracksFundraising(tenant.Company) {
			return ErrFundraisingFeatureOff
		}
		filter := "company = {:company} && deleted_at = ''"
		params := dbx.Params{"company": tenant.Company.Id}
		if status = strings.TrimSpace(status); status != "" && status != "all" {
			filter += " && status = {:status}"
			params["status"] = status
		}
		if search = strings.TrimSpace(search); search != "" {
			filter += " && (donation_no ~ {:search} || contact.display_name ~ {:search})"
			params["search"] = search
		}
		records, err := txApp.FindRecordsByFilter(access.CollectionDonations, filter, "-donation_date,-public_id", 0, 0, params)
		if err != nil {
			return err
		}
		for _, rec := range records {
			row, err := loadDonationResultInTx(txApp, tenant.Company.Id, rec)
			if err != nil {
				return err
			}
			out = append(out, row)
		}
		return nil
	})
	return out, txErr
}

// ListGrants returns every non-deleted grant, newest first.
func (s *Service) ListGrants(ctx context.Context, actor *access.Principal, companyID, search, status string) ([]GrantResult, error) {
	out := []GrantResult{}
	txErr := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, fundraisingAuthOptions)
		if err != nil {
			return err
		}
		if !CompanyTracksFundraising(tenant.Company) {
			return ErrFundraisingFeatureOff
		}
		filter := "company = {:company} && deleted_at = ''"
		params := dbx.Params{"company": tenant.Company.Id}
		if status = strings.TrimSpace(status); status != "" && status != "all" {
			filter += " && status = {:status}"
			params["status"] = status
		}
		if search = strings.TrimSpace(search); search != "" {
			filter += " && (grant_no ~ {:search} || name ~ {:search})"
			params["search"] = search
		}
		records, err := txApp.FindRecordsByFilter(access.CollectionGrants, filter, "-public_id", 0, 0, params)
		if err != nil {
			return err
		}
		for _, rec := range records {
			row, err := loadGrantResultInTx(txApp, tenant.Company.Id, rec)
			if err != nil {
				return err
			}
			out = append(out, row)
		}
		return nil
	})
	return out, txErr
}
