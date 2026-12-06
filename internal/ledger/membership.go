package ledger

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
)

// MemberGraceDays is Member::GRACE_DAYS: the window after expiry during which a
// membership is Lapsed rather than fully Expired.
const MemberGraceDays = 30

// Laravel's lists.membership-levels route maps to the Lists section.
var membershipLevelAuthOptions = access.CompanyAuthOptions{
	AllowedAudiences: []access.ActorKind{
		access.ActorStaff,
		access.ActorAPIKey,
		access.ActorIntegration,
		access.ActorWorker,
	},
	AllSections: []auth.Section{auth.SectionLists},
}

// MembershipLevelInput is the settings dialog shape.
type MembershipLevelInput struct {
	ID               int64  `json:"id,omitempty"`
	Name             string `json:"name"`
	DefaultDuesCents Cents  `json:"default_dues_cents"`
	BillingFrequency string `json:"billing_frequency,omitempty"`
	RevenueAccountID int64  `json:"revenue_account_id,omitempty"`
	DefaultTermsID   int64  `json:"default_terms_id,omitempty"`
	DefaultTaxCodeID int64  `json:"default_tax_code_id,omitempty"`
	IsActive         *bool  `json:"is_active,omitempty"`
}

// MembershipLevelResult is the staff projection of one tier.
type MembershipLevelResult struct {
	ID                 int64  `json:"id"`
	RecordID           string `json:"record_id"`
	Name               string `json:"name"`
	DefaultDuesCents   Cents  `json:"default_dues_cents"`
	BillingFrequency   string `json:"billing_frequency"`
	RevenueAccountID   int64  `json:"revenue_account_id,omitempty"`
	RevenueAccountName string `json:"revenue_account_name,omitempty"`
	DefaultTermsID     int64  `json:"default_terms_id,omitempty"`
	DefaultTaxCodeID   int64  `json:"default_tax_code_id,omitempty"`
	IsActive           bool   `json:"is_active"`
	MemberCount        int64  `json:"member_count"`
	Created            string `json:"created,omitempty"`
	Updated            string `json:"updated,omitempty"`
}

// MemberInput is the member form shape. ContactMode mirrors the page's
// "new/existing contact" choice; the contact itself is created by the Vue form
// through the existing contact route and linked by ContactID here.
type MemberInput struct {
	ID                int64  `json:"id,omitempty"`
	ContactID         int64  `json:"contact_id"`
	MembershipLevelID int64  `json:"membership_level_id,omitempty"`
	JoinedOn          string `json:"joined_on,omitempty"`
	StartedOn         string `json:"started_on,omitempty"`
	ExpiresOn         string `json:"expires_on,omitempty"`
	DuesCents         *Cents `json:"dues_cents"`
	AutoRenew         bool   `json:"auto_renew"`
	Notes             string `json:"notes,omitempty"`
	IsActive          *bool  `json:"is_active,omitempty"`
}

// MemberInvoiceResult is one dues invoice on the member detail screen.
type MemberInvoiceResult struct {
	ID           int64  `json:"id"`
	InvoiceNo    string `json:"invoice_no"`
	InvoiceDate  string `json:"invoice_date"`
	Status       string `json:"status"`
	TotalCents   Cents  `json:"total_cents"`
	BalanceCents Cents  `json:"balance_cents"`
}

// MemberResult is the staff projection of one membership record.
type MemberResult struct {
	ID                  int64                 `json:"id"`
	RecordID            string                `json:"record_id"`
	ContactID           int64                 `json:"contact_id,omitempty"`
	ContactName         string                `json:"contact_name,omitempty"`
	MembershipLevelID   int64                 `json:"membership_level_id,omitempty"`
	LevelName           string                `json:"level_name,omitempty"`
	MemberNo            string                `json:"member_no"`
	JoinedOn            string                `json:"joined_on,omitempty"`
	StartedOn           string                `json:"started_on,omitempty"`
	ExpiresOn           string                `json:"expires_on,omitempty"`
	DuesCents           *Cents                `json:"dues_cents"`
	EffectiveDuesCents  Cents                 `json:"effective_dues_cents"`
	AutoRenew           bool                  `json:"auto_renew"`
	RecurringDocumentID string                `json:"recurring_document_id,omitempty"`
	NextRenewalDate     string                `json:"next_renewal_date,omitempty"`
	CancelledAt         string                `json:"cancelled_at,omitempty"`
	Notes               string                `json:"notes,omitempty"`
	IsActive            bool                  `json:"is_active"`
	EffectiveStatus     string                `json:"effective_status"`
	OpenDuesCents       Cents                 `json:"open_dues_cents"`
	Invoices            []MemberInvoiceResult `json:"invoices"`
	Created             string                `json:"created,omitempty"`
	Updated             string                `json:"updated,omitempty"`
}

// SaveMembershipLevel creates or updates a tier, matching
// App\Actions\MasterData\SaveMembershipLevel.
func (s *Service) SaveMembershipLevel(ctx context.Context, actor *access.Principal, companyID string, input MembershipLevelInput) (MembershipLevelResult, error) {
	var out MembershipLevelResult
	txErr := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, membershipLevelAuthOptions)
		if err != nil {
			return err
		}
		if !CompanyTracksMembership(tenant.Company) {
			return ErrMembershipFeatureOff
		}
		rec, err := saveMembershipLevelInTx(txApp, tenant, input)
		if err != nil {
			return err
		}
		out, err = loadMembershipLevelResultInTx(txApp, tenant.Company.Id, rec)
		return err
	})
	return out, txErr
}

func saveMembershipLevelInTx(txApp core.App, tenant *access.AuthorizedTenant, input MembershipLevelInput) (*core.Record, error) {
	if input.ID < 0 || input.ID > MaxSafeCents {
		return nil, fmt.Errorf("%w: membership level id is out of range", ErrInvalidDocument)
	}
	name := strings.TrimSpace(input.Name)
	if name == "" || len([]rune(name)) > 255 {
		return nil, fmt.Errorf("%w: enter a membership level name of up to 255 characters", ErrInvalidDocument)
	}
	frequency := strings.TrimSpace(input.BillingFrequency)
	if frequency == "" {
		frequency = "annual"
	}
	switch frequency {
	case "weekly", "monthly", "quarterly", "semi_annual", "annual":
	default:
		return nil, fmt.Errorf("%w: select a valid billing frequency", ErrInvalidDocument)
	}
	if input.DefaultDuesCents < 0 {
		return nil, fmt.Errorf("%w: the default dues cannot be negative", ErrInvalidDocument)
	}
	revenue, err := optionalCompanyAccount(txApp, tenant.Company.Id, input.RevenueAccountID)
	if err != nil {
		return nil, err
	}
	var termsID, taxID string
	if input.DefaultTermsID != 0 {
		rec, err := findCompanyRecordByPublicID(txApp, "payment_terms", tenant.Company.Id, input.DefaultTermsID)
		if err != nil {
			return nil, err
		}
		termsID = rec.Id
	}
	if input.DefaultTaxCodeID != 0 {
		rec, err := findCompanyRecordByPublicID(txApp, "tax_codes", tenant.Company.Id, input.DefaultTaxCodeID)
		if err != nil {
			return nil, err
		}
		taxID = rec.Id
	}

	var rec *core.Record
	if input.ID == 0 {
		col, err := txApp.FindCollectionByNameOrId(access.CollectionMembershipLevels)
		if err != nil {
			return nil, err
		}
		publicID, err := NextSequence(txApp, "membership_levels.public_id")
		if err != nil {
			return nil, err
		}
		rec = core.NewRecord(col)
		rec.Set("public_id", publicID)
		rec.Set("company", tenant.Company.Id)
	} else {
		rec, err = findCompanyRecordByPublicID(txApp, access.CollectionMembershipLevels, tenant.Company.Id, input.ID)
		if err != nil {
			return nil, err
		}
	}
	rec.Set("name", name)
	rec.Set("default_dues_cents", int64(input.DefaultDuesCents))
	rec.Set("billing_frequency", frequency)
	rec.Set("revenue_account", "")
	if revenue != nil {
		rec.Set("revenue_account", revenue.Id)
	}
	rec.Set("default_terms", termsID)
	rec.Set("default_tax_code", taxID)
	active := true
	if input.IsActive != nil {
		active = *input.IsActive
	}
	if input.ID != 0 {
		active = rec.GetBool("is_active")
		if input.IsActive != nil {
			active = *input.IsActive
		}
	}
	rec.Set("is_active", active)
	if err := txApp.Save(rec); err != nil {
		if isUniqueConstraintError(err) {
			return nil, fmt.Errorf("%w: this membership level name is already used", ErrDocumentConflict)
		}
		return nil, fmt.Errorf("save membership level: %w", err)
	}
	return rec, nil
}

// ReadMembershipLevel returns one tier.
func (s *Service) ReadMembershipLevel(ctx context.Context, actor *access.Principal, companyID string, publicID int64) (MembershipLevelResult, error) {
	var out MembershipLevelResult
	txErr := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, membershipLevelAuthOptions)
		if err != nil {
			return err
		}
		if !CompanyTracksMembership(tenant.Company) {
			return ErrMembershipFeatureOff
		}
		rec, err := findCompanyRecordByPublicID(txApp, access.CollectionMembershipLevels, tenant.Company.Id, publicID)
		if err != nil {
			return err
		}
		out, err = loadMembershipLevelResultInTx(txApp, tenant.Company.Id, rec)
		return err
	})
	return out, txErr
}

func loadMembershipLevelResultInTx(txApp core.App, companyID string, rec *core.Record) (MembershipLevelResult, error) {
	if rec.GetString("company") != companyID {
		return MembershipLevelResult{}, ErrMembershipNotFound
	}
	dues, err := CentsFromRecord(rec.GetFloat("default_dues_cents"))
	if err != nil {
		return MembershipLevelResult{}, err
	}
	out := MembershipLevelResult{
		ID:               int64(rec.GetFloat("public_id")),
		RecordID:         rec.Id,
		Name:             rec.GetString("name"),
		DefaultDuesCents: dues,
		BillingFrequency: rec.GetString("billing_frequency"),
		RevenueAccountID: lookupRecordPublicID(txApp, CollectionAccounts, rec.GetString("revenue_account")),
		DefaultTermsID:   lookupRecordPublicID(txApp, "payment_terms", rec.GetString("default_terms")),
		DefaultTaxCodeID: lookupRecordPublicID(txApp, "tax_codes", rec.GetString("default_tax_code")),
		IsActive:         rec.GetBool("is_active"),
		Created:          rec.GetString("created"),
		Updated:          rec.GetString("updated"),
	}
	if out.RevenueAccountID != 0 {
		out.RevenueAccountName = lookupRecordString(txApp, CollectionAccounts, rec.GetString("revenue_account"), "name")
	}
	if err := txApp.DB().NewQuery(`SELECT COUNT(*) FROM ` + access.CollectionMembers +
		` WHERE company = {:company} AND membership_level = {:level} AND deleted_at = ''`).
		Bind(dbx.Params{"company": companyID, "level": rec.Id}).Row(&out.MemberCount); err != nil {
		return MembershipLevelResult{}, err
	}
	return out, nil
}

// SaveMember creates or updates a membership, flags the contact as a member and
// customer, and keeps the auto-renew recurring invoice in step.
func (s *Service) SaveMember(ctx context.Context, actor *access.Principal, companyID string, input MemberInput) (MemberResult, error) {
	var out MemberResult
	txErr := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, membershipAuthOptions)
		if err != nil {
			return err
		}
		if !CompanyTracksMembership(tenant.Company) {
			return ErrMembershipFeatureOff
		}
		rec, err := saveMemberInTx(txApp, tenant, input)
		if err != nil {
			return err
		}
		out, err = loadMemberResultInTx(txApp, tenant, rec)
		return err
	})
	return out, txErr
}

func saveMemberInTx(txApp core.App, tenant *access.AuthorizedTenant, input MemberInput) (*core.Record, error) {
	if input.ID < 0 || input.ID > MaxSafeCents {
		return nil, fmt.Errorf("%w: member id is out of range", ErrInvalidDocument)
	}
	contact, err := findCompanyContactByPublicID(txApp, tenant.Company.Id, input.ContactID)
	if err != nil {
		return nil, err
	}
	var level *core.Record
	if input.MembershipLevelID != 0 {
		level, err = findCompanyRecordByPublicID(txApp, access.CollectionMembershipLevels, tenant.Company.Id, input.MembershipLevelID)
		if err != nil {
			return nil, err
		}
	}
	for _, date := range []string{input.JoinedOn, input.StartedOn, input.ExpiresOn} {
		if strings.TrimSpace(date) != "" {
			if _, err := ParseDateOnly(strings.TrimSpace(date)); err != nil {
				return nil, fmt.Errorf("%w: enter valid membership dates", ErrInvalidDocument)
			}
		}
	}
	if len([]rune(input.Notes)) > 2000 {
		return nil, fmt.Errorf("%w: notes exceed their length limit", ErrInvalidDocument)
	}
	if input.DuesCents != nil && *input.DuesCents < 0 {
		return nil, fmt.Errorf("%w: the dues override cannot be negative", ErrInvalidDocument)
	}

	var rec *core.Record
	if input.ID == 0 {
		// One membership per contact per company.
		existing, err := txApp.FindFirstRecordByFilter(access.CollectionMembers,
			"company = {:company} && contact = {:contact} && deleted_at = ''",
			dbx.Params{"company": tenant.Company.Id, "contact": contact.Id})
		if err == nil && existing != nil {
			return nil, fmt.Errorf("%w: this contact already has a membership", ErrDocumentConflict)
		}
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
		col, err := txApp.FindCollectionByNameOrId(access.CollectionMembers)
		if err != nil {
			return nil, err
		}
		publicID, err := NextSequence(txApp, "members.public_id")
		if err != nil {
			return nil, err
		}
		seq, err := NextSequence(txApp, "company:"+tenant.Company.Id+":member_no")
		if err != nil {
			return nil, err
		}
		rec = core.NewRecord(col)
		rec.Set("public_id", publicID)
		rec.Set("company", tenant.Company.Id)
		rec.Set("member_no", fmt.Sprintf("MEM-%06d", seq))
		rec.Set("is_active", true)
	} else {
		rec, err = findCompanyRecordByPublicID(txApp, access.CollectionMembers, tenant.Company.Id, input.ID)
		if err != nil {
			return nil, err
		}
	}
	rec.Set("contact", contact.Id)
	rec.Set("membership_level", "")
	if level != nil {
		rec.Set("membership_level", level.Id)
	}
	rec.Set("joined_on", strings.TrimSpace(input.JoinedOn))
	rec.Set("started_on", strings.TrimSpace(input.StartedOn))
	rec.Set("expires_on", strings.TrimSpace(input.ExpiresOn))
	rec.Set("notes", strings.TrimSpace(input.Notes))
	rec.Set("auto_renew", input.AutoRenew)
	if input.DuesCents != nil {
		rec.Set("dues_cents", int64(*input.DuesCents))
		rec.Set("has_dues_override", true)
	} else {
		rec.Set("dues_cents", int64(0))
		rec.Set("has_dues_override", false)
	}
	if input.IsActive != nil {
		rec.Set("is_active", *input.IsActive)
	} else if input.ID == 0 {
		rec.Set("is_active", true)
	}
	if err := txApp.Save(rec); err != nil {
		if isUniqueConstraintError(err) {
			return nil, fmt.Errorf("%w: this contact already has a membership", ErrDocumentConflict)
		}
		return nil, fmt.Errorf("save member: %w", err)
	}
	if !contact.GetBool("is_member") || !contact.GetBool("is_customer") {
		contact.Set("is_member", true)
		contact.Set("is_customer", true)
		if err := txApp.Save(contact); err != nil {
			return nil, err
		}
	}
	if err := syncMemberAutoRenew(txApp, tenant, rec, level); err != nil {
		return nil, err
	}
	return rec, nil
}

func syncMemberAutoRenew(txApp core.App, tenant *access.AuthorizedTenant, member *core.Record, level *core.Record) error {
	var existing *core.Record
	if id := member.GetString("recurring_document"); id != "" {
		var err error
		existing, err = txApp.FindRecordById("recurring_documents", id)
		if errors.Is(err, sql.ErrNoRows) {
			existing = nil
		} else if err != nil {
			return err
		} else if existing.GetString("company") != tenant.Company.Id {
			existing = nil
		}
	}
	effective, err := effectiveMemberDuesCents(txApp, member, level)
	if err != nil {
		return err
	}
	billable := member.GetBool("auto_renew") && member.GetBool("is_active") &&
		level != nil && level.GetString("revenue_account") != "" && effective > 0
	if !billable {
		if existing != nil && existing.GetBool("is_active") {
			existing.Set("is_active", false)
			existing.Set("next_run_date", "")
			existing.Set("paused_reason", "Membership auto-renew turned off.")
			if err := txApp.Save(existing); err != nil {
				return err
			}
		}
		return nil
	}

	startDate := member.GetString("expires_on")
	if startDate == "" {
		startDate = member.GetString("started_on")
	}
	if startDate == "" {
		startDate = string(companyToday(tenant.Company, time.Now().UTC()))
	}
	frequency := level.GetString("billing_frequency")
	if frequency == "" {
		frequency = "annual"
	}
	template := map[string]any{
		"contact_id": int64(lookupRecordPublicID(txApp, CollectionContacts, member.GetString("contact"))),
		"memo":       "Membership dues — " + level.GetString("name") + " (" + member.GetString("member_no") + ")",
		"lines": []map[string]any{{
			"account_id":       int64(lookupRecordPublicID(txApp, CollectionAccounts, level.GetString("revenue_account"))),
			"description":      "Membership dues: " + level.GetString("name"),
			"quantity":         "1",
			"unit_price_cents": int64(effective),
			"tax_code_id":      int64(lookupRecordPublicID(txApp, "tax_codes", level.GetString("default_tax_code"))),
		}},
	}
	encoded, err := json.Marshal(template)
	if err != nil {
		return err
	}
	var doc *core.Record
	if existing != nil {
		doc = existing
	} else {
		col, err := txApp.FindCollectionByNameOrId("recurring_documents")
		if err != nil {
			return err
		}
		doc = core.NewRecord(col)
		doc.Set("company", tenant.Company.Id)
		doc.Set("occurrences_generated", int64(0))
	}
	doc.Set("document_kind", "invoice")
	doc.Set("automation_mode", "draft")
	doc.Set("terms", level.GetString("default_terms"))
	doc.Set("name", "Membership renewal — "+level.GetString("name"))
	doc.Set("frequency", frequency)
	doc.Set("day_anchor", "day_of_month")
	doc.Set("day_of_month", int64(0))
	doc.Set("start_date", startDate)
	doc.Set("end_type", "never")
	doc.Set("end_date", "")
	doc.Set("max_occurrences", int64(0))
	doc.Set("template", json.RawMessage(encoded))
	doc.Set("is_active", true)
	doc.Set("paused_reason", "")
	// The run date follows the term until the first generation, then stays.
	if doc.GetString("next_run_date") == "" || doc.GetInt("occurrences_generated") == 0 {
		doc.Set("next_run_date", startDate)
	}
	if err := txApp.Save(doc); err != nil {
		return err
	}
	if member.GetString("recurring_document") != doc.Id {
		member.Set("recurring_document", doc.Id)
		if err := txApp.Save(member); err != nil {
			return err
		}
	}
	return nil
}

func effectiveMemberDuesCents(txApp core.App, member, level *core.Record) (Cents, error) {
	if member.GetBool("has_dues_override") {
		return CentsFromRecord(member.GetFloat("dues_cents"))
	}
	if level == nil && member.GetString("membership_level") != "" {
		var err error
		level, err = txApp.FindRecordById(access.CollectionMembershipLevels, member.GetString("membership_level"))
		if err != nil {
			return 0, err
		}
	}
	if level == nil {
		return 0, nil
	}
	return CentsFromRecord(level.GetFloat("default_dues_cents"))
}

// BillMemberDues creates a dues invoice through the existing invoice service
// and links it back to the member. It is left as a draft unless post is true.
func (s *Service) BillMemberDues(ctx context.Context, actor *access.Principal, companyID string, memberPublicID int64, post bool, billDate string) (InvoiceResult, error) {
	var out InvoiceResult
	txErr := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, membershipAuthOptions)
		if err != nil {
			return err
		}
		if !CompanyTracksMembership(tenant.Company) {
			return ErrMembershipFeatureOff
		}
		member, err := findCompanyRecordByPublicID(txApp, access.CollectionMembers, tenant.Company.Id, memberPublicID)
		if err != nil {
			return err
		}
		var level *core.Record
		if levelID := member.GetString("membership_level"); levelID != "" {
			level, err = txApp.FindRecordById(access.CollectionMembershipLevels, levelID)
			if err != nil {
				return err
			}
		}
		if level == nil {
			return fmt.Errorf("%w: a membership level is required to bill dues", ErrInvalidDocument)
		}
		if level.GetString("revenue_account") == "" {
			return fmt.Errorf("%w: membership level [%s] has no revenue account; set one before billing dues",
				ErrInvalidDocument, level.GetString("name"))
		}
		dues, err := effectiveMemberDuesCents(txApp, member, level)
		if err != nil {
			return err
		}
		if dues <= 0 {
			return fmt.Errorf("%w: the dues amount must be greater than zero", ErrInvalidDocument)
		}
		date := strings.TrimSpace(billDate)
		if date == "" {
			date = string(companyToday(tenant.Company, time.Now().UTC()))
		}
		if _, err := ParseDateOnly(date); err != nil {
			return fmt.Errorf("%w: enter a valid invoice date", ErrInvalidDocument)
		}
		txService := NewService(txApp, s.authorizer)
		invoice, err := txService.SaveInvoice(ctx, actor, tenant.Company.Id, InvoiceInput{
			ContactID:   int64(lookupRecordPublicID(txApp, CollectionContacts, member.GetString("contact"))),
			InvoiceDate: date,
			TermsID:     int64(lookupRecordPublicID(txApp, "payment_terms", level.GetString("default_terms"))),
			Memo:        "Membership dues — " + level.GetString("name") + " (" + member.GetString("member_no") + ")",
			Lines: []DocumentLineInput{{
				AccountID:      int64(lookupRecordPublicID(txApp, CollectionAccounts, level.GetString("revenue_account"))),
				Description:    "Membership dues: " + level.GetString("name"),
				Quantity:       "1",
				UnitPriceCents: dues,
				TaxCodeID:      int64(lookupRecordPublicID(txApp, "tax_codes", level.GetString("default_tax_code"))),
			}},
		})
		if err != nil {
			return err
		}
		invoiceRec, err := txApp.FindFirstRecordByFilter(CollectionInvoices,
			"company = {:company} && public_id = {:id}",
			dbx.Params{"company": tenant.Company.Id, "id": invoice.ID})
		if err != nil {
			return err
		}
		invoiceRec.Set("member", member.Id)
		if err := txApp.Save(invoiceRec); err != nil {
			return err
		}
		if post {
			if _, err := txService.PostInvoice(ctx, actor, tenant.Company.Id, invoice.ID); err != nil {
				return err
			}
			invoiceRec, err = txApp.FindFirstRecordByFilter(CollectionInvoices,
				"company = {:company} && public_id = {:id}",
				dbx.Params{"company": tenant.Company.Id, "id": invoice.ID})
			if err != nil {
				return err
			}
		}
		out, err = loadInvoiceResultInTx(txApp, tenant.Company.Id, invoiceRec)
		return err
	})
	return out, txErr
}

// RenewMember advances the term using the level's billing cadence, matching the
// member show page's Renew action.
func (s *Service) RenewMember(ctx context.Context, actor *access.Principal, companyID string, memberPublicID int64) (MemberResult, error) {
	var out MemberResult
	txErr := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, membershipAuthOptions)
		if err != nil {
			return err
		}
		if !CompanyTracksMembership(tenant.Company) {
			return ErrMembershipFeatureOff
		}
		member, err := findCompanyRecordByPublicID(txApp, access.CollectionMembers, tenant.Company.Id, memberPublicID)
		if err != nil {
			return err
		}
		var level *core.Record
		if levelID := member.GetString("membership_level"); levelID != "" {
			level, err = txApp.FindRecordById(access.CollectionMembershipLevels, levelID)
			if err != nil {
				return err
			}
		}
		frequency := "annual"
		if level != nil && level.GetString("billing_frequency") != "" {
			frequency = level.GetString("billing_frequency")
		}
		today, _ := time.Parse(time.DateOnly, string(companyToday(tenant.Company, time.Now().UTC())))
		base := today
		if expires := member.GetString("expires_on"); expires != "" {
			parsed, err := time.Parse(time.DateOnly, expires)
			if err != nil {
				return err
			}
			base = parsed
		}
		next := base.AddDate(0, 0, 7)
		if frequency != "weekly" {
			months := 12
			switch frequency {
			case "monthly":
				months = 1
			case "quarterly":
				months = 3
			case "semi_annual":
				months = 6
			}
			next = base.AddDate(0, months, 0)
		}
		member.Set("started_on", base.Format(time.DateOnly))
		member.Set("expires_on", next.Format(time.DateOnly))
		member.Set("cancelled_at", "")
		if err := txApp.Save(member); err != nil {
			return err
		}
		out, err = loadMemberResultInTx(txApp, tenant, member)
		return err
	})
	return out, txErr
}

// ReadMember returns one member and the open dues across their invoices.
func (s *Service) ReadMember(ctx context.Context, actor *access.Principal, companyID string, publicID int64) (MemberResult, error) {
	var out MemberResult
	txErr := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, membershipAuthOptions)
		if err != nil {
			return err
		}
		if !CompanyTracksMembership(tenant.Company) {
			return ErrMembershipFeatureOff
		}
		rec, err := findCompanyRecordByPublicID(txApp, access.CollectionMembers, tenant.Company.Id, publicID)
		if err != nil {
			return err
		}
		out, err = loadMemberResultInTx(txApp, tenant, rec)
		return err
	})
	return out, txErr
}

func loadMemberResultInTx(txApp core.App, tenant *access.AuthorizedTenant, rec *core.Record) (MemberResult, error) {
	if rec.GetString("company") != tenant.Company.Id {
		return MemberResult{}, ErrMembershipNotFound
	}
	var level *core.Record
	if levelID := rec.GetString("membership_level"); levelID != "" {
		var err error
		level, err = txApp.FindRecordById(access.CollectionMembershipLevels, levelID)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return MemberResult{}, err
		}
	}
	effective, err := effectiveMemberDuesCents(txApp, rec, level)
	if err != nil {
		return MemberResult{}, err
	}
	out := MemberResult{
		ID:                  int64(rec.GetFloat("public_id")),
		RecordID:            rec.Id,
		ContactID:           lookupRecordPublicID(txApp, CollectionContacts, rec.GetString("contact")),
		MembershipLevelID:   lookupRecordPublicID(txApp, access.CollectionMembershipLevels, rec.GetString("membership_level")),
		MemberNo:            rec.GetString("member_no"),
		JoinedOn:            rec.GetString("joined_on"),
		StartedOn:           rec.GetString("started_on"),
		ExpiresOn:           rec.GetString("expires_on"),
		EffectiveDuesCents:  effective,
		AutoRenew:           rec.GetBool("auto_renew"),
		RecurringDocumentID: rec.GetString("recurring_document"),
		Notes:               rec.GetString("notes"),
		IsActive:            rec.GetBool("is_active"),
		Created:             rec.GetString("created"),
		Updated:             rec.GetString("updated"),
	}
	if out.ContactID != 0 {
		out.ContactName = lookupRecordString(txApp, CollectionContacts, rec.GetString("contact"), "display_name")
	}
	if level != nil {
		out.LevelName = level.GetString("name")
	}
	if rec.GetBool("has_dues_override") {
		dues, err := CentsFromRecord(rec.GetFloat("dues_cents"))
		if err != nil {
			return MemberResult{}, err
		}
		out.DuesCents = &dues
	}
	if cancelled := rec.GetDateTime("cancelled_at"); !cancelled.IsZero() {
		out.CancelledAt = cancelled.Time().UTC().Format(time.RFC3339)
	}
	if docID := rec.GetString("recurring_document"); docID != "" {
		if doc, err := txApp.FindRecordById("recurring_documents", docID); err == nil && doc != nil {
			out.NextRenewalDate = doc.GetString("next_run_date")
		}
	}
	out.EffectiveStatus = MemberStatusLabel(MemberEffectiveStatus(rec.GetString("expires_on"), out.CancelledAt,
		companyToday(tenant.Company, time.Now().UTC())))
	open, err := memberOpenDuesCents(txApp, tenant.Company.Id, rec.Id)
	if err != nil {
		return MemberResult{}, err
	}
	out.OpenDuesCents = open
	out.Invoices = []MemberInvoiceResult{}
	invoices, err := txApp.FindRecordsByFilter(CollectionInvoices,
		"company = {:company} && member = {:member} && deleted_at = ''",
		"-invoice_date,-public_id", 100, 0,
		dbx.Params{"company": tenant.Company.Id, "member": rec.Id})
	if err != nil {
		return MemberResult{}, err
	}
	for _, invoice := range invoices {
		total, err := CentsFromRecord(invoice.GetFloat("total_cents"))
		if err != nil {
			return MemberResult{}, err
		}
		paid := invoice.GetInt64("amount_paid_cents") + invoice.GetInt64("reconciled_cents")
		balance := int64(total) - paid
		if balance < 0 {
			balance = 0
		}
		out.Invoices = append(out.Invoices, MemberInvoiceResult{
			ID:           int64(invoice.GetFloat("public_id")),
			InvoiceNo:    invoice.GetString("invoice_no"),
			InvoiceDate:  invoice.GetString("invoice_date"),
			Status:       invoice.GetString("status"),
			TotalCents:   total,
			BalanceCents: Cents(balance),
		})
	}
	return out, nil
}

// MemberStatusLabel renders the domain status with Laravel's badge label
// capitalisation ("Active", "Lapsed", "Expired", "Cancelled").
func MemberStatusLabel(status string) string {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "active":
		return "Active"
	case "lapsed":
		return "Lapsed"
	case "expired":
		return "Expired"
	case "cancelled":
		return "Cancelled"
	default:
		return status
	}
}

// MemberEffectiveStatus derives Active/Lapsed/Expired/Cancelled from the term
// dates and cancellation, in the company timezone.
func MemberEffectiveStatus(expiresOn, cancelledAt string, today DateOnly) string {
	if strings.TrimSpace(cancelledAt) != "" {
		return "cancelled"
	}
	if strings.TrimSpace(expiresOn) == "" {
		return "active"
	}
	if expiresOn >= string(today) {
		return "active"
	}
	parsed, err := time.Parse(time.DateOnly, expiresOn)
	if err != nil {
		return "expired"
	}
	grace := parsed.AddDate(0, 0, MemberGraceDays).Format(time.DateOnly)
	if grace >= string(today) {
		return "lapsed"
	}
	return "expired"
}

func memberOpenDuesCents(txApp core.App, companyID, memberRecordID string) (Cents, error) {
	var total int64
	err := txApp.DB().NewQuery(`
		SELECT COALESCE(SUM(total_cents - amount_paid_cents - reconciled_cents), 0)
		FROM ` + CollectionInvoices + `
		WHERE company = {:company} AND member = {:member} AND deleted_at = ''
		  AND status IN ('posted', 'partial')
		  AND total_cents - amount_paid_cents - reconciled_cents > 0`).
		Bind(dbx.Params{"company": companyID, "member": memberRecordID}).Row(&total)
	if err != nil {
		return 0, err
	}
	return Cents(total), nil
}

// MembershipOpenDuesCents exposes the member balance calculation to reports.
func MembershipOpenDuesCents(app core.App, companyID, memberRecordID string) (Cents, error) {
	return memberOpenDuesCents(app, companyID, memberRecordID)
}

// ListMembers returns the staff member list ordered by member number.
func (s *Service) ListMembers(ctx context.Context, actor *access.Principal, companyID, search string, showInactive bool) ([]MemberResult, error) {
	out := []MemberResult{}
	txErr := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, membershipAuthOptions)
		if err != nil {
			return err
		}
		if !CompanyTracksMembership(tenant.Company) {
			return ErrMembershipFeatureOff
		}
		filter := "company = {:company} && deleted_at = ''"
		params := dbx.Params{"company": tenant.Company.Id}
		if !showInactive {
			filter += " && is_active = true"
		}
		if search = strings.TrimSpace(search); search != "" {
			filter += " && (member_no ~ {:search} || contact.display_name ~ {:search})"
			params["search"] = search
		}
		records, err := txApp.FindRecordsByFilter(access.CollectionMembers, filter, "member_no", 0, 0, params)
		if err != nil {
			return err
		}
		for _, rec := range records {
			row, err := loadMemberResultInTx(txApp, tenant, rec)
			if err != nil {
				return err
			}
			out = append(out, row)
		}
		return nil
	})
	return out, txErr
}

// ListMembershipLevels returns every tier ordered by name.
func (s *Service) ListMembershipLevels(ctx context.Context, actor *access.Principal, companyID string) ([]MembershipLevelResult, error) {
	out := []MembershipLevelResult{}
	txErr := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, membershipLevelAuthOptions)
		if err != nil {
			return err
		}
		if !CompanyTracksMembership(tenant.Company) {
			return ErrMembershipFeatureOff
		}
		records, err := txApp.FindRecordsByFilter(access.CollectionMembershipLevels,
			"company = {:company}", "name", 0, 0, dbx.Params{"company": tenant.Company.Id})
		if err != nil {
			return err
		}
		for _, rec := range records {
			row, err := loadMembershipLevelResultInTx(txApp, tenant.Company.Id, rec)
			if err != nil {
				return err
			}
			out = append(out, row)
		}
		return nil
	})
	return out, txErr
}
