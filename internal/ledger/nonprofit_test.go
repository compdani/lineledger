package ledger_test

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"

	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/ledger"
	"github.com/compdani/lineledger/internal/maintenance"
)

type nonprofitEnv struct {
	*accountEnv
	svc          *ledger.Service
	bank         int64
	donationRev  int64
	grantRev     int64
	deferred     int64
	ar           int64
	customer     ledger.ContactResult
	otherCompany *core.Record
}

func newNonprofitEnv(t *testing.T) *nonprofitEnv {
	t.Helper()
	env := newAccountEnv(t)
	env.company.Set("organization_type", "non_profit")
	env.company.Set("features_fundraising", true)
	env.company.Set("features_membership", true)
	env.company.Set("features_funds", false)
	env.company.Set("contribution_method", "deferral")
	if err := env.app.Save(env.company); err != nil {
		t.Fatal(err)
	}
	svc := ledger.NewService(env.app, env.access)

	bank := env.insertAccount(t, env.company, 9901001, "1000", "Chequing", "asset", "bank", "debit", false)
	ar := env.insertAccount(t, env.company, 9901002, "1100", "Accounts Receivable", "asset", "accounts_receivable", "debit", false)
	ar.Set("is_system", true)
	env.save(ar, "system AR")
	donation := env.insertAccount(t, env.company, 9901003, "4900", "Donations & Contributions", "income", "income", "credit", false)
	grant := env.insertAccount(t, env.company, 9901004, "4910", "Grant Revenue", "income", "income", "credit", false)
	deferred := env.insertAccount(t, env.company, 9901005, "2500", "Deferred / Restricted Grants", "liability", "current_liability", "credit", false)
	env.insertAccount(t, env.company, 9901006, "6000", "Program Expense", "expense", "expense", "debit", false)

	customer, err := svc.SaveContact(context.Background(), env.actor, env.company.Id, ledger.ContactInput{
		DisplayName: "Nonprofit Test Contact", IsCustomer: true, Active: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	return &nonprofitEnv{
		accountEnv:  env,
		svc:         svc,
		bank:        accountPublicID(bank),
		donationRev: accountPublicID(donation),
		grantRev:    accountPublicID(grant),
		deferred:    accountPublicID(deferred),
		ar:          accountPublicID(ar),
		customer:    customer,
	}
}

func (e *nonprofitEnv) postDonation(t *testing.T, amount ledger.Cents, restricted bool, fund int64) ledger.DonationResult {
	t.Helper()
	input := ledger.DonationInput{
		ContactID:          e.customer.ID,
		GiftType:           "cash",
		DonationDate:       "2026-03-01",
		AmountCents:        amount,
		IsRestricted:       restricted,
		DepositToAccountID: e.bank,
		RevenueAccountID:   e.donationRev,
	}
	if restricted {
		input.DeferredAccountID = e.deferred
		input.FundID = fund
	}
	draft, err := e.svc.SaveDonation(context.Background(), e.actor, e.company.Id, input)
	if err != nil {
		t.Fatal(err)
	}
	posted, err := e.svc.PostDonation(context.Background(), e.actor, e.company.Id, draft.ID)
	if err != nil {
		t.Fatal(err)
	}
	return posted
}

func (e *nonprofitEnv) journalLinesFor(t *testing.T, journalPublicID int64) []*core.Record {
	t.Helper()
	entry, err := e.app.FindFirstRecordByFilter(ledger.CollectionJournalEntries,
		"company = {:company} && public_id = {:id}", dbx.Params{"company": e.company.Id, "id": journalPublicID})
	if err != nil {
		t.Fatal(err)
	}
	lines, err := e.app.FindRecordsByFilter(ledger.CollectionJournalLines,
		"journal_entry = {:entry}", "line_order", 0, 0, dbx.Params{"entry": entry.Id})
	if err != nil {
		t.Fatal(err)
	}
	return lines
}

// TestDonationSavePostRestrictedAndVoid mirrors DonationTest's draft/post,
// deferral-method restricted, and void cases.
func TestDonationSavePostRestrictedAndVoid(t *testing.T) {
	e := newNonprofitEnv(t)
	ctx := context.Background()

	draft, err := e.svc.SaveDonation(ctx, e.actor, e.company.Id, ledger.DonationInput{
		ContactID: e.customer.ID, GiftType: "cash", DonationDate: "2026-03-01",
		AmountCents: 20000, DepositToAccountID: e.bank, RevenueAccountID: e.donationRev,
	})
	if err != nil {
		t.Fatal(err)
	}
	if draft.DonationNo != "DON-000001" || draft.Status != "draft" || draft.JournalEntryID != 0 {
		t.Fatalf("draft = %+v", draft)
	}
	contact, err := e.app.FindRecordById(ledger.CollectionContacts, e.customerRecordID(t))
	if err != nil {
		t.Fatal(err)
	}
	if !contact.GetBool("is_donor") {
		t.Fatal("SaveDonation did not flag the contact as a donor")
	}

	posted, err := e.svc.PostDonation(ctx, e.actor, e.company.Id, draft.ID)
	if err != nil {
		t.Fatal(err)
	}
	if posted.Status != "posted" || posted.JournalEntryID == 0 || posted.PostedAt == "" {
		t.Fatalf("posted = %+v", posted)
	}
	lines := e.journalLinesFor(t, posted.JournalEntryID)
	if len(lines) != 2 {
		t.Fatalf("journal lines = %d, want 2", len(lines))
	}
	var debit, credit int64
	for _, line := range lines {
		debit += line.GetInt64("debit_cents")
		credit += line.GetInt64("credit_cents")
		if line.GetString("account") == e.accountRecordID(t, e.bank) && line.GetInt64("debit_cents") != 20000 {
			t.Fatalf("bank debit = %d", line.GetInt64("debit_cents"))
		}
	}
	if debit != 20000 || credit != 20000 {
		t.Fatalf("journal totals = %d/%d", debit, credit)
	}

	restricted := e.postDonation(t, 15000, true, 0)
	restrictedLines := e.journalLinesFor(t, restricted.JournalEntryID)
	var revenueCredited bool
	for _, line := range restrictedLines {
		if line.GetString("account") == e.accountRecordID(t, e.donationRev) {
			revenueCredited = true
		}
		if line.GetString("account") == e.accountRecordID(t, e.deferred) && line.GetInt64("credit_cents") != 15000 {
			t.Fatalf("deferred credit = %d", line.GetInt64("credit_cents"))
		}
	}
	if revenueCredited {
		t.Fatal("a deferral-method restricted donation credited donation revenue")
	}

	voided, err := e.svc.VoidDonation(ctx, e.actor, e.company.Id, posted.ID)
	if err != nil {
		t.Fatal(err)
	}
	if voided.Status != "void" || voided.VoidedAt == "" {
		t.Fatalf("voided = %+v", voided)
	}
	account, err := e.app.FindFirstRecordByFilter(ledger.CollectionAccounts,
		"company = {:company} && public_id = {:id}", dbx.Params{"company": e.company.Id, "id": e.donationRev})
	if err != nil {
		t.Fatal(err)
	}
	if balance := account.GetInt64("balance_cents"); balance != 0 {
		t.Fatalf("donation revenue balance = %d, want 0 after the unrestricted gift was voided", balance)
	}
	deferredAccount, err := e.app.FindFirstRecordByFilter(ledger.CollectionAccounts,
		"company = {:company} && public_id = {:id}", dbx.Params{"company": e.company.Id, "id": e.deferred})
	if err != nil {
		t.Fatal(err)
	}
	if balance := deferredAccount.GetInt64("balance_cents"); balance != 15000 {
		t.Fatalf("deferred balance = %d, want 15000", balance)
	}
	original, err := e.app.FindFirstRecordByFilter(ledger.CollectionJournalEntries,
		"company = {:company} && public_id = {:id}",
		dbx.Params{"company": e.company.Id, "id": posted.JournalEntryID})
	if err != nil {
		t.Fatal(err)
	}
	reversal, err := e.app.FindFirstRecordByFilter(ledger.CollectionJournalEntries,
		"company = {:company} && reverses_entry = {:original}",
		dbx.Params{"company": e.company.Id, "original": original.Id})
	if err != nil {
		t.Fatal(err)
	}
	if reversal.GetString("entry_date") != string(ledger.CompanyToday(e.company)) {
		t.Fatalf("reversal date = %q, want the company's current date", reversal.GetString("entry_date"))
	}

	if _, err := e.svc.PostDonation(ctx, e.actor, e.company.Id, posted.ID); !errors.Is(err, ledger.ErrDocumentConflict) {
		t.Fatalf("reposting a void donation: %v", err)
	}
	if _, err := e.svc.SaveDonation(ctx, e.actor, e.company.Id, ledger.DonationInput{
		ID: posted.ID, ContactID: e.customer.ID, GiftType: "cash", DonationDate: "2026-03-02",
		AmountCents: 1, DepositToAccountID: e.bank, RevenueAccountID: e.donationRev,
	}); !errors.Is(err, ledger.ErrDocumentConflict) {
		t.Fatalf("editing a void donation: %v", err)
	}
}

func (e *nonprofitEnv) customerRecordID(t *testing.T) string {
	t.Helper()
	rec, err := e.app.FindFirstRecordByFilter(ledger.CollectionContacts,
		"company = {:company} && public_id = {:id}", dbx.Params{"company": e.company.Id, "id": e.customer.ID})
	if err != nil {
		t.Fatal(err)
	}
	return rec.Id
}

func (e *nonprofitEnv) accountRecordID(t *testing.T, publicID int64) string {
	t.Helper()
	rec, err := e.app.FindFirstRecordByFilter(ledger.CollectionAccounts,
		"company = {:company} && public_id = {:id}", dbx.Params{"company": e.company.Id, "id": publicID})
	if err != nil {
		t.Fatal(err)
	}
	return rec.Id
}

// TestDonationRestrictedFundMethodCreditsFundTag mirrors the restricted-fund
// case in DonationTest.
func TestDonationRestrictedFundMethodCreditsFundTag(t *testing.T) {
	e := newNonprofitEnv(t)
	e.company.Set("contribution_method", "restricted_fund")
	e.company.Set("features_funds", true)
	if err := e.app.Save(e.company); err != nil {
		t.Fatal(err)
	}
	fund := core.NewRecord(e.collection(ledger.CollectionFunds))
	fund.Set("public_id", int64(1))
	fund.Set("company", e.company.Id)
	fund.Set("name", "Building Fund")
	fund.Set("fund_type", "restricted")
	fund.Set("is_active", true)
	e.save(fund, "fund")

	restricted := e.postDonation(t, 30000, true, 1)
	lines := e.journalLinesFor(t, restricted.JournalEntryID)
	var tagged bool
	for _, line := range lines {
		if line.GetString("account") == e.accountRecordID(t, e.donationRev) {
			if line.GetInt64("credit_cents") != 30000 || line.GetString("fund") != fund.Id || line.GetString("memo") != "Restricted donation" {
				t.Fatalf("revenue line = %d fund %q", line.GetInt64("credit_cents"), line.GetString("fund"))
			}
			tagged = true
		}
	}
	if !tagged {
		t.Fatal("restricted-fund donation did not credit revenue")
	}
}

func (e *nonprofitEnv) saveGrant(t *testing.T, award ledger.Cents) ledger.GrantResult {
	t.Helper()
	grant, err := e.svc.SaveGrant(context.Background(), e.actor, e.company.Id, ledger.GrantInput{
		Name: "Operating Grant", AwardAmountCents: award, IsRestricted: boolPtr(true),
		DepositToAccountID: e.bank, DeferredAccountID: e.deferred, RevenueAccountID: e.grantRev,
		PeriodStart: "2026-01-01", PeriodEnd: "2026-12-31",
	})
	if err != nil {
		t.Fatal(err)
	}
	return grant
}

// TestGrantAwardRecognitionVoidAndStraightLine mirrors GrantTest.
func TestGrantAwardRecognitionVoidAndStraightLine(t *testing.T) {
	e := newNonprofitEnv(t)
	ctx := context.Background()
	draft := e.saveGrant(t, 120000)
	if draft.GrantNo != "GR-000001" || draft.Status != "draft" || !draft.IsRestricted {
		t.Fatalf("draft = %+v", draft)
	}
	posted, err := e.svc.PostGrantAward(ctx, e.actor, e.company.Id, draft.ID)
	if err != nil {
		t.Fatal(err)
	}
	if posted.Status != "active" || posted.RecognizedToDateCents != 0 || posted.DeferredBalanceCents != 120000 {
		t.Fatalf("posted = %+v", posted)
	}
	entry := e.journalLinesFor(t, posted.AwardJournalEntryID)
	var deferredCredited bool
	for _, line := range entry {
		if line.GetString("account") == e.accountRecordID(t, e.deferred) && line.GetInt64("credit_cents") == 120000 {
			deferredCredited = true
		}
	}
	if !deferredCredited {
		t.Fatal("grant award did not credit the deferred liability")
	}
	if posted.StraightLineCents != 10000 {
		t.Fatalf("straight line = %d, want 10000", posted.StraightLineCents)
	}

	recognized, err := e.svc.RecognizeGrant(ctx, e.actor, e.company.Id, posted.ID, 30000, "2026-04-01", "")
	if err != nil {
		t.Fatal(err)
	}
	if recognized.RecognizedToDateCents != 30000 || recognized.DeferredBalanceCents != 90000 ||
		len(recognized.Recognitions) != 1 || recognized.Recognitions[0].JournalEntryID == 0 {
		t.Fatalf("recognized = %+v", recognized)
	}
	for _, period := range []struct {
		start, end string
		want       ledger.Cents
	}{{"2026-01-15", "2026-03-14", 60000}, {"2026-01-15", "2026-03-15", 40000}, {"", "", 90000}} {
		grant := recognized
		grant.PeriodStart, grant.PeriodEnd = period.start, period.end
		if got := ledger.GrantStraightLineCents(grant); got != period.want {
			t.Errorf("straight line %s to %s = %d, want %d", period.start, period.end, got, period.want)
		}
	}
	if _, err := e.svc.RecognizeGrant(ctx, e.actor, e.company.Id, posted.ID, 95000, "2026-05-01", ""); !errors.Is(err, ledger.ErrDocumentConflict) {
		t.Fatalf("over-recognition: %v", err)
	}
	completed, err := e.svc.RecognizeGrant(ctx, e.actor, e.company.Id, posted.ID, 90000, "2026-12-31", "")
	if err != nil {
		t.Fatal(err)
	}
	if completed.Status != "completed" || completed.DeferredBalanceCents != 0 {
		t.Fatalf("completed = %+v", completed)
	}

	voided, err := e.svc.VoidGrant(ctx, e.actor, e.company.Id, posted.ID)
	if err != nil {
		t.Fatal(err)
	}
	if voided.Status != "void" {
		t.Fatalf("voided = %+v", voided)
	}
	for _, accountID := range []int64{e.deferred, e.grantRev} {
		account, err := e.app.FindFirstRecordByFilter(ledger.CollectionAccounts,
			"company = {:company} && public_id = {:id}", dbx.Params{"company": e.company.Id, "id": accountID})
		if err != nil {
			t.Fatal(err)
		}
		if balance := account.GetInt64("balance_cents"); balance != 0 {
			t.Fatalf("account %d balance after void = %d", accountID, balance)
		}
	}
}

// TestGrantRestrictedFundMethodRecognizesImmediately mirrors GrantTest's
// restricted-fund award case.
func TestGrantRestrictedFundMethodRecognizesImmediately(t *testing.T) {
	e := newNonprofitEnv(t)
	e.company.Set("contribution_method", "restricted_fund")
	e.company.Set("features_funds", true)
	if err := e.app.Save(e.company); err != nil {
		t.Fatal(err)
	}
	fund := core.NewRecord(e.collection(ledger.CollectionFunds))
	fund.Set("public_id", int64(1))
	fund.Set("company", e.company.Id)
	fund.Set("name", "Program Fund")
	fund.Set("fund_type", "restricted")
	fund.Set("is_active", true)
	e.save(fund, "fund")

	grant, err := e.svc.SaveGrant(context.Background(), e.actor, e.company.Id, ledger.GrantInput{
		Name: "Program Grant", AwardAmountCents: 80000, FundID: 1,
		DepositToAccountID: e.bank, RevenueAccountID: e.grantRev,
	})
	if err != nil {
		t.Fatal(err)
	}
	posted, err := e.svc.PostGrantAward(context.Background(), e.actor, e.company.Id, grant.ID)
	if err != nil {
		t.Fatal(err)
	}
	if posted.Status != "completed" || posted.RecognizedToDateCents != 80000 {
		t.Fatalf("posted = %+v", posted)
	}
	lines := e.journalLinesFor(t, posted.AwardJournalEntryID)
	var tagged bool
	for _, line := range lines {
		if line.GetString("account") == e.accountRecordID(t, e.grantRev) {
			if line.GetInt64("credit_cents") != 80000 || line.GetString("fund") != fund.Id {
				t.Fatalf("grant revenue line = %d fund %q", line.GetInt64("credit_cents"), line.GetString("fund"))
			}
			tagged = true
		}
	}
	if !tagged {
		t.Fatal("restricted-fund grant did not credit revenue")
	}
}

// TestFundraisingFeatureGateEnforcedInService proves the feature toggle is
// checked by the service, not only by the new URL.
func TestFundraisingFeatureGateEnforcedInService(t *testing.T) {
	e := newNonprofitEnv(t)
	e.company.Set("features_fundraising", false)
	if err := e.app.Save(e.company); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.SaveDonation(context.Background(), e.actor, e.company.Id, ledger.DonationInput{
		GiftType: "cash", DonationDate: "2026-03-01", AmountCents: 100,
		DepositToAccountID: e.bank,
	}); !errors.Is(err, ledger.ErrFundraisingFeatureOff) {
		t.Fatalf("donation feature gate = %v", err)
	}
	if _, err := e.svc.SaveGrant(context.Background(), e.actor, e.company.Id, ledger.GrantInput{
		Name: "Blocked", AwardAmountCents: 100,
	}); !errors.Is(err, ledger.ErrFundraisingFeatureOff) {
		t.Fatalf("grant feature gate = %v", err)
	}
}

func (e *nonprofitEnv) saveLevel(t *testing.T, name string, dues ledger.Cents) ledger.MembershipLevelResult {
	t.Helper()
	level, err := e.svc.SaveMembershipLevel(context.Background(), e.actor, e.company.Id, ledger.MembershipLevelInput{
		Name: name, DefaultDuesCents: dues, BillingFrequency: "annual",
		RevenueAccountID: e.donationRev,
	})
	if err != nil {
		t.Fatal(err)
	}
	return level
}

func (e *nonprofitEnv) saveMember(t *testing.T, name string, level ledger.MembershipLevelResult, dues *ledger.Cents, autoRenew bool) ledger.MemberResult {
	t.Helper()
	contact, err := e.svc.SaveContact(context.Background(), e.actor, e.company.Id, ledger.ContactInput{
		DisplayName: name, IsCustomer: true, Active: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	member, err := e.svc.SaveMember(context.Background(), e.actor, e.company.Id, ledger.MemberInput{
		ContactID: contact.ID, MembershipLevelID: level.ID,
		JoinedOn: "2026-01-01", StartedOn: "2026-01-01", ExpiresOn: "2026-12-31",
		DuesCents: dues, AutoRenew: autoRenew,
	})
	if err != nil {
		t.Fatal(err)
	}
	return member
}

// TestMemberDuesAndStatus mirrors MembershipLevelTest, SaveMember, and
// MemberDuesTest.
func TestMemberDuesAndStatus(t *testing.T) {
	e := newNonprofitEnv(t)
	ctx := context.Background()
	level := e.saveLevel(t, "Individual", 12000)
	member := e.saveMember(t, "Member One", level, nil, false)
	if member.MemberNo != "MEM-000001" || member.EffectiveDuesCents != 12000 || member.EffectiveStatus != "Active" {
		t.Fatalf("member = %+v", member)
	}
	contact, err := e.app.FindFirstRecordByFilter(ledger.CollectionContacts,
		"company = {:company} && display_name = 'Member One'", dbx.Params{"company": e.company.Id})
	if err != nil {
		t.Fatal(err)
	}
	if !contact.GetBool("is_member") || !contact.GetBool("is_customer") {
		t.Fatal("member contact was not flagged as member and customer")
	}
	if _, err := e.svc.SaveMember(ctx, e.actor, e.company.Id, ledger.MemberInput{
		ContactID: member.ContactID, MembershipLevelID: level.ID,
	}); !errors.Is(err, ledger.ErrDocumentConflict) {
		t.Fatalf("second membership for a contact: %v", err)
	}

	override := ledger.Cents(5000)
	overridden := e.saveMember(t, "Member Two", level, &override, false)
	if overridden.EffectiveDuesCents != 5000 || overridden.DuesCents == nil {
		t.Fatalf("override = %+v", overridden)
	}

	invoice, err := e.svc.BillMemberDues(ctx, e.actor, e.company.Id, member.ID, false, "2026-03-01")
	if err != nil {
		t.Fatal(err)
	}
	if invoice.Status != "draft" || invoice.TotalCents != 12000 || len(invoice.Lines) != 1 {
		t.Fatalf("dues invoice = %+v", invoice)
	}
	posted, err := e.svc.PostInvoice(ctx, e.actor, e.company.Id, invoice.ID)
	if err != nil {
		t.Fatal(err)
	}
	if posted.JournalEntryID == 0 {
		t.Fatal("posted dues invoice has no journal")
	}
	lines := e.journalLinesFor(t, posted.JournalEntryID)
	var arDebit, revenueCredit int64
	for _, line := range lines {
		if line.GetString("account") == e.accountRecordID(t, e.ar) {
			arDebit = line.GetInt64("debit_cents")
		}
		if line.GetString("account") == e.accountRecordID(t, e.donationRev) {
			revenueCredit = line.GetInt64("credit_cents")
		}
	}
	if arDebit != 12000 || revenueCredit != 12000 {
		t.Fatalf("dues posting = AR %d revenue %d", arDebit, revenueCredit)
	}
	refreshed, err := e.svc.ReadMember(ctx, e.actor, e.company.Id, member.ID)
	if err != nil {
		t.Fatal(err)
	}
	if refreshed.OpenDuesCents != 12000 {
		t.Fatalf("open dues = %d, want 12000", refreshed.OpenDuesCents)
	}
}

// TestMemberAutoRenewSchedule mirrors MembershipAutoRenewTest.
func TestMemberAutoRenewSchedule(t *testing.T) {
	e := newNonprofitEnv(t)
	ctx := context.Background()
	level := e.saveLevel(t, "Individual", 10000)
	member := e.saveMember(t, "Auto Renew", level, nil, true)
	if member.RecurringDocumentID == "" {
		t.Fatal("auto-renew member has no recurring schedule")
	}
	if member.NextRenewalDate != "2026-12-31" {
		t.Fatalf("next renewal = %q", member.NextRenewalDate)
	}
	doc, err := e.app.FindRecordById("recurring_documents", member.RecurringDocumentID)
	if err != nil {
		t.Fatal(err)
	}
	if doc.GetString("document_kind") != "invoice" || !doc.GetBool("is_active") ||
		doc.GetString("frequency") != "annual" {
		t.Fatalf("schedule = %+v", doc)
	}

	// Before the first generation the renewal date follows the term, even when
	// the level has been deactivated since.
	levelRec, err := e.app.FindFirstRecordByData("membership_levels", "public_id", level.ID)
	if err != nil {
		t.Fatal(err)
	}
	levelRec.Set("is_active", false)
	if err := e.app.Save(levelRec); err != nil {
		t.Fatal(err)
	}
	for _, step := range []struct {
		expires, want string
		generated     int
	}{{"2027-02-28", "2027-02-28", 0}, {"2027-03-31", "2027-02-28", 1}} {
		if doc, err = e.app.FindRecordById("recurring_documents", doc.Id); err != nil {
			t.Fatal(err)
		}
		doc.Set("occurrences_generated", step.generated)
		if err := e.app.Save(doc); err != nil {
			t.Fatal(err)
		}
		moved, err := e.svc.SaveMember(ctx, e.actor, e.company.Id, ledger.MemberInput{
			ID: member.ID, ContactID: member.ContactID, MembershipLevelID: level.ID,
			StartedOn: "2026-01-01", ExpiresOn: step.expires, AutoRenew: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		if moved.NextRenewalDate != step.want {
			t.Fatalf("renewal after %s = %s, want %s", step.expires, moved.NextRenewalDate, step.want)
		}
	}

	// Turning auto-renew off pauses the schedule.
	paused, err := e.svc.SaveMember(ctx, e.actor, e.company.Id, ledger.MemberInput{
		ID: member.ID, ContactID: member.ContactID, MembershipLevelID: level.ID,
		StartedOn: "2026-01-01", ExpiresOn: "2026-12-31", AutoRenew: false,
	})
	if err != nil {
		t.Fatal(err)
	}
	doc, err = e.app.FindRecordById("recurring_documents", paused.RecurringDocumentID)
	if err != nil {
		t.Fatal(err)
	}
	if doc.GetBool("is_active") || doc.GetString("next_run_date") != "" || doc.GetString("paused_reason") == "" {
		t.Fatalf("paused schedule = %+v", doc)
	}

	// Re-enabling reactivates the same schedule.
	reenabled, err := e.svc.SaveMember(ctx, e.actor, e.company.Id, ledger.MemberInput{
		ID: member.ID, ContactID: member.ContactID, MembershipLevelID: level.ID,
		StartedOn: "2026-01-01", ExpiresOn: "2026-12-31", AutoRenew: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if reenabled.RecurringDocumentID != member.RecurringDocumentID {
		t.Fatalf("reactivated schedule id = %q, want %q", reenabled.RecurringDocumentID, member.RecurringDocumentID)
	}
	doc, err = e.app.FindRecordById("recurring_documents", reenabled.RecurringDocumentID)
	if err != nil {
		t.Fatal(err)
	}
	if !doc.GetBool("is_active") || doc.GetString("next_run_date") == "" || doc.GetString("paused_reason") != "" {
		t.Fatalf("reactivated schedule = %+v", doc)
	}
}

// TestMemberStatusDatesAndFeatureGate covers the derived status boundaries.
func TestMemberStatusDatesAndFeatureGate(t *testing.T) {
	today := ledger.DateOnly("2026-03-31")
	cases := []struct {
		expires, cancelled, want string
	}{
		{"2026-04-30", "", "active"},
		{"", "", "active"},
		{"2026-03-31", "", "active"},
		{"2026-03-20", "", "lapsed"},
		{"2026-02-01", "", "expired"},
		{"2026-04-30", "2026-03-01T00:00:00Z", "cancelled"},
	}
	for _, tc := range cases {
		if got := ledger.MemberEffectiveStatus(tc.expires, tc.cancelled, today); got != tc.want {
			t.Fatalf("status(%q,%q) = %q want %q", tc.expires, tc.cancelled, got, tc.want)
		}
	}

	e := newNonprofitEnv(t)
	e.company.Set("features_membership", false)
	if err := e.app.Save(e.company); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.SaveMembershipLevel(context.Background(), e.actor, e.company.Id, ledger.MembershipLevelInput{
		Name: "Blocked", BillingFrequency: "annual",
	}); !errors.Is(err, ledger.ErrMembershipFeatureOff) {
		t.Fatalf("membership feature gate = %v", err)
	}
}

// TestEnsureFundraisingAccountsBackfills mirrors EnsureFundraisingAccounts in
// DonationTest.
func TestEnsureFundraisingAccountsBackfills(t *testing.T) {
	e := newNonprofitEnv(t)
	// Remove the accounts the helper should recreate by renaming them.
	for _, publicID := range []int64{e.donationRev, e.grantRev, e.deferred} {
		rec, err := e.app.FindFirstRecordByFilter(ledger.CollectionAccounts,
			"company = {:company} && public_id = {:id}", dbx.Params{"company": e.company.Id, "id": publicID})
		if err != nil {
			t.Fatal(err)
		}
		rec.Set("name", "Renamed "+fmt.Sprint(publicID))
		if err := e.app.Save(rec); err != nil {
			t.Fatal(err)
		}
	}
	var created int
	err := e.app.RunInTransaction(func(tx core.App) error {
		var err error
		created, err = ledger.EnsureFundraisingAccounts(tx, e.company, e.actor)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if created < 3 {
		t.Fatalf("created = %d, want at least 3", created)
	}
	for _, name := range []string{"Donations & Contributions", "Grant Revenue", "Deferred / Restricted Grants"} {
		exists, err := e.app.FindFirstRecordByFilter(ledger.CollectionAccounts,
			"company = {:company} && name = {:name}", dbx.Params{"company": e.company.Id, "name": name})
		if err != nil || exists == nil {
			t.Fatalf("account %q missing: %v", name, err)
		}
	}
}

// TestAutoRenewScheduleGeneratesMemberInvoice proves the scheduled recurring
// engine stamps member_id on the generated dues invoice.
func TestAutoRenewScheduleGeneratesMemberInvoice(t *testing.T) {
	e := newNonprofitEnv(t)
	level := e.saveLevel(t, "Individual", 10000)
	member := e.saveMember(t, "Scheduled Renew", level, nil, true)
	generated, err := maintenance.GenerateRecurringOne(context.Background(), e.app, e.actor,
		"recurring_documents", member.RecurringDocumentID, time.Date(2027, 1, 15, 12, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	if generated.PublicID == 0 || generated.DocumentKind != "invoice" {
		t.Fatalf("generated = %+v", generated)
	}
	invoice, err := e.app.FindFirstRecordByFilter(ledger.CollectionInvoices,
		"company = {:company} && public_id = {:id}",
		dbx.Params{"company": e.company.Id, "id": generated.PublicID})
	if err != nil {
		t.Fatal(err)
	}
	expectedMember, err := e.app.FindFirstRecordByFilter(access.CollectionMembers,
		"company = {:company} && public_id = {:id}",
		dbx.Params{"company": e.company.Id, "id": member.ID})
	if err != nil {
		t.Fatal(err)
	}
	if invoice.GetString("member") != expectedMember.Id {
		t.Fatalf("generated invoice member = %q, want %q", invoice.GetString("member"), expectedMember.Id)
	}
}
