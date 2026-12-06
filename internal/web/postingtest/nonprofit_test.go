package postingtest

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/apis"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/editlock"
	"github.com/compdani/lineledger/internal/ledger"
	"github.com/compdani/lineledger/internal/web"
)

func nonprofitTestEnv(t *testing.T) (*bankRecTestEnv, http.Handler) {
	t.Helper()
	env := newBankRecTestEnv(t)
	env.company.Set("organization_type", "non_profit")
	env.company.Set("features_fundraising", true)
	env.company.Set("features_membership", true)
	env.company.Set("contribution_method", "deferral")
	if err := env.app.Save(env.company); err != nil {
		t.Fatal(err)
	}
	router, err := apis.NewRouter(env.app)
	if err != nil {
		t.Fatal(err)
	}
	web.RegisterFundraisingRoutes(router, env.policy, env.service)
	web.RegisterMembershipRoutes(router, env.policy, env.service)
	mux, err := router.BuildMux()
	if err != nil {
		t.Fatal(err)
	}
	return env, mux
}

func nonprofitAccounts(t *testing.T, env *bankRecTestEnv) (bank, donationRevenue, grantRevenue, deferred int64) {
	t.Helper()
	bank = env.insertAccount(env.company, 9601, "1000", "Chequing", "asset", "bank", "debit", "").GetInt64("public_id")
	ar := env.insertAccount(env.company, 9602, "1100", "Accounts Receivable", "asset", "accounts_receivable", "debit", "")
	ar.Set("is_system", true)
	if err := env.app.Save(ar); err != nil {
		t.Fatal(err)
	}
	donationRevenue = env.insertAccount(env.company, 9603, "4900", "Donations & Contributions", "income", "income", "credit", "").GetInt64("public_id")
	grantRevenue = env.insertAccount(env.company, 9604, "4910", "Grant Revenue", "income", "income", "credit", "").GetInt64("public_id")
	deferred = env.insertAccount(env.company, 9605, "2500", "Deferred / Restricted Grants", "liability", "current_liability", "credit", "").GetInt64("public_id")
	return bank, donationRevenue, grantRevenue, deferred
}

func nonprofitContact(t *testing.T, env *bankRecTestEnv, publicID int64, name string) int64 {
	t.Helper()
	rec := env.saveRecord(ledger.CollectionContacts, map[string]any{
		"public_id": publicID, "company": env.company.Id, "display_name": name,
		"is_customer": true, "is_active": true, "deleted_at": "",
	})
	return rec.GetInt64("public_id")
}

func doNonprofitJSON(t *testing.T, mux http.Handler, method, path, body, token string, lease *editlock.Result, want int) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if lease != nil {
		req.Header.Set("X-Edit-Lock-Token", lease.Token)
		req.Header.Set("X-Edit-Lock-Version", lease.Version)
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != want {
		t.Fatalf("%s %s: status=%d want %d; body=%s", method, path, rec.Code, want, rec.Body.String())
	}
	return rec
}

func acquireNonprofitLease(t *testing.T, env *bankRecTestEnv, resource, recordID, userID string) editlock.Result {
	t.Helper()
	lease, err := editlock.New(nil, nil).Acquire(env.app, userID, env.company.Id, resource, recordID, false)
	if err != nil || !lease.Acquired {
		t.Fatalf("acquire %s lease = %+v, err=%v", resource, lease, err)
	}
	return lease
}

func TestDonationRoutesSectionFeatureLeaseAndLifecycle(t *testing.T) {
	env, mux := nonprofitTestEnv(t)
	bank, revenue, _, deferred := nonprofitAccounts(t, env)
	donor := nonprofitContact(t, env, 9610, "Donor One")
	_ = donor

	fundraisingUser, fundraisingTok := env.createStaffMember(env.company, "Fay Fundraising", "fay@example.test", auth.RoleCustom, []string{string(auth.SectionFundraising)})
	_, reportsTok := env.createStaffMember(env.company, "Rita Reports", "rita@example.test", auth.RoleCustom, []string{string(auth.SectionReports)})
	_ = fundraisingUser

	const base = web.APIPrefix + "/companies/juniper-co/donations"
	options := doNonprofitJSON(t, mux, http.MethodGet, base+"/options", "", fundraisingTok, nil, http.StatusOK)
	if !strings.Contains(options.Body.String(), `"DON-000001"`) || !strings.Contains(options.Body.String(), "Donor One") {
		t.Fatalf("unexpected donation options: %s", options.Body)
	}
	doNonprofitJSON(t, mux, http.MethodGet, base+"/options", "", reportsTok, nil, http.StatusForbidden)
	doNonprofitJSON(t, mux, http.MethodGet, base, "", reportsTok, nil, http.StatusForbidden)
	doNonprofitJSON(t, mux, http.MethodGet, base, "", fundraisingTok, nil, http.StatusOK)

	body := `{"contact_id":9610,"gift_type":"cash","donation_date":"2026-03-01","amount_cents":20000,"deposit_to_account_id":` +
		strconv.FormatInt(bank, 10) + `,"revenue_account_id":` + strconv.FormatInt(revenue, 10) + `}`
	doNonprofitJSON(t, mux, http.MethodPost, base, body, reportsTok, nil, http.StatusForbidden)
	created := doNonprofitJSON(t, mux, http.MethodPost, base, body, fundraisingTok, nil, http.StatusCreated)
	var donation ledger.DonationResult
	if err := json.Unmarshal(created.Body.Bytes(), &donation); err != nil {
		t.Fatal(err)
	}
	if donation.DonationNo != "DON-000001" || donation.Status != "draft" || donation.AmountCents != 20000 {
		t.Fatalf("created donation = %+v", donation)
	}
	detail := base + "/" + strconv.FormatInt(donation.ID, 10)
	doNonprofitJSON(t, mux, http.MethodGet, detail, "", reportsTok, nil, http.StatusForbidden)
	doNonprofitJSON(t, mux, http.MethodGet, detail, "", fundraisingTok, nil, http.StatusOK)

	record, err := env.app.FindFirstRecordByFilter(access.CollectionDonations,
		"company = {:company} && public_id = {:id}",
		dbx.Params{"company": env.company.Id, "id": donation.ID})
	if err != nil {
		t.Fatal(err)
	}
	ownerLease := acquireNonprofitLease(t, env, editlock.ResourceDonations, record.Id, env.owner.Id)
	defer func() { _ = editlock.New(nil, nil).Release(env.app, env.owner.Id, ownerLease.Token) }()
	doNonprofitJSON(t, mux, http.MethodPost, detail+"/actions/post", "", fundraisingTok, nil, http.StatusLocked)
	posted := doNonprofitJSON(t, mux, http.MethodPost, detail+"/actions/post", "", env.ownerTok, &ownerLease, http.StatusOK)
	var postedDonation ledger.DonationResult
	if err := json.Unmarshal(posted.Body.Bytes(), &postedDonation); err != nil {
		t.Fatal(err)
	}
	if postedDonation.Status != "posted" || postedDonation.JournalEntryID == 0 {
		t.Fatalf("posted donation = %+v", postedDonation)
	}
	doNonprofitJSON(t, mux, http.MethodPost, detail+"/actions/post", "", env.ownerTok, &ownerLease, http.StatusConflict)
	editBody := strings.Replace(body, "2026-03-01", "2026-03-02", 1)
	doNonprofitJSON(t, mux, http.MethodPut, detail, editBody, env.ownerTok, &ownerLease, http.StatusConflict)

	// The reversal is dated on the company's current date, so the lock is
	// checked against today even though the donation itself is dated earlier.
	today := time.Now().UTC().Format(time.DateOnly)
	env.company.Set("lock_date", today)
	if err := env.app.Save(env.company); err != nil {
		t.Fatal(err)
	}
	doNonprofitJSON(t, mux, http.MethodPost, detail+"/actions/void", "", env.ownerTok, &ownerLease, http.StatusLocked)
	env.company.Set("lock_date", "")
	if err := env.app.Save(env.company); err != nil {
		t.Fatal(err)
	}
	voided := doNonprofitJSON(t, mux, http.MethodPost, detail+"/actions/void", "", env.ownerTok, &ownerLease, http.StatusOK)
	var voidDonation ledger.DonationResult
	if err := json.Unmarshal(voided.Body.Bytes(), &voidDonation); err != nil {
		t.Fatal(err)
	}
	if voidDonation.Status != "void" {
		t.Fatalf("voided donation = %+v", voidDonation)
	}

	// Cross-company and feature-off reads fail closed.
	other := env.saveRecord("companies", map[string]any{
		"name": "Second Co", "slug": "second-co", "active": true, "currency_code": "CAD",
		"timezone": "UTC", "fiscal_year_start_month": 1, "setup_completed_at": time.Now().UTC(),
		"organization_type": "non_profit", "features_fundraising": true,
	})
	_, otherTok := env.createStaffMember(other, "Otto Other", "otto@example.test", auth.RoleOwner, nil)
	doNonprofitJSON(t, mux, http.MethodGet, web.APIPrefix+"/companies/second-co/donations/"+strconv.FormatInt(donation.ID, 10), "", otherTok, nil, http.StatusNotFound)
	env.company.Set("features_fundraising", false)
	if err := env.app.Save(env.company); err != nil {
		t.Fatal(err)
	}
	doNonprofitJSON(t, mux, http.MethodGet, base, "", fundraisingTok, nil, http.StatusForbidden)
	_ = deferred
}

func TestGrantRoutesSectionFeatureAndLifecycle(t *testing.T) {
	env, mux := nonprofitTestEnv(t)
	bank, _, grantRevenue, deferred := nonprofitAccounts(t, env)
	_, fundraisingTok := env.createStaffMember(env.company, "Fay Fundraising", "fay2@example.test", auth.RoleCustom, []string{string(auth.SectionFundraising)})
	_, customersTok := env.createStaffMember(env.company, "Cara Customers", "cara@example.test", auth.RoleCustom, []string{string(auth.SectionCustomers)})

	const base = web.APIPrefix + "/companies/juniper-co/grants"
	doNonprofitJSON(t, mux, http.MethodGet, base+"/options", "", fundraisingTok, nil, http.StatusOK)
	doNonprofitJSON(t, mux, http.MethodGet, base, "", customersTok, nil, http.StatusForbidden)
	body := `{"name":"Operating Grant","award_amount_cents":120000,"is_restricted":true,"period_start":"2026-01-01","period_end":"2026-12-31","deposit_to_account_id":` +
		strconv.FormatInt(bank, 10) + `,"deferred_account_id":` + strconv.FormatInt(deferred, 10) +
		`,"revenue_account_id":` + strconv.FormatInt(grantRevenue, 10) + `}`
	created := doNonprofitJSON(t, mux, http.MethodPost, base, body, customersTok, nil, http.StatusForbidden)
	if created.Code != http.StatusForbidden {
		t.Fatalf("customers grant create = %d", created.Code)
	}
	created = doNonprofitJSON(t, mux, http.MethodPost, base, body, fundraisingTok, nil, http.StatusCreated)
	var grant ledger.GrantResult
	if err := json.Unmarshal(created.Body.Bytes(), &grant); err != nil {
		t.Fatal(err)
	}
	if grant.GrantNo != "GR-000001" || grant.Status != "draft" || grant.StraightLineCents != 10000 {
		t.Fatalf("created grant = %+v", grant)
	}
	detail := base + "/" + strconv.FormatInt(grant.ID, 10)
	record, err := env.app.FindFirstRecordByFilter(access.CollectionGrants,
		"company = {:company} && public_id = {:id}", dbx.Params{"company": env.company.Id, "id": grant.ID})
	if err != nil {
		t.Fatal(err)
	}
	lease := acquireNonprofitLease(t, env, editlock.ResourceGrants, record.Id, env.owner.Id)
	defer func() { _ = editlock.New(nil, nil).Release(env.app, env.owner.Id, lease.Token) }()
	posted := doNonprofitJSON(t, mux, http.MethodPost, detail+"/actions/post", "", env.ownerTok, &lease, http.StatusOK)
	var postedGrant ledger.GrantResult
	if err := json.Unmarshal(posted.Body.Bytes(), &postedGrant); err != nil {
		t.Fatal(err)
	}
	if postedGrant.Status != "active" || postedGrant.DeferredBalanceCents != 120000 {
		t.Fatalf("posted grant = %+v", postedGrant)
	}
	recognized := doNonprofitJSON(t, mux, http.MethodPost, detail+"/actions/recognize",
		`{"amount_cents":30000,"date":"2026-04-01"}`, env.ownerTok, &lease, http.StatusOK)
	var recognizedGrant ledger.GrantResult
	if err := json.Unmarshal(recognized.Body.Bytes(), &recognizedGrant); err != nil {
		t.Fatal(err)
	}
	if recognizedGrant.RecognizedToDateCents != 30000 || len(recognizedGrant.Recognitions) != 1 {
		t.Fatalf("recognized grant = %+v", recognizedGrant)
	}
	doNonprofitJSON(t, mux, http.MethodPost, detail+"/actions/recognize",
		`{"amount_cents":95000,"date":"2026-05-01"}`, env.ownerTok, &lease, http.StatusConflict)
	doNonprofitJSON(t, mux, http.MethodPut, detail, strings.Replace(body, "Operating Grant", "Renamed Grant", 1), env.ownerTok, &lease, http.StatusConflict)
	voided := doNonprofitJSON(t, mux, http.MethodPost, detail+"/actions/void", "", env.ownerTok, &lease, http.StatusOK)
	var voidGrant ledger.GrantResult
	if err := json.Unmarshal(voided.Body.Bytes(), &voidGrant); err != nil {
		t.Fatal(err)
	}
	if voidGrant.Status != "void" {
		t.Fatalf("voided grant = %+v", voidGrant)
	}

	other := env.saveRecord("companies", map[string]any{
		"name": "Second Co", "slug": "second-co", "active": true, "currency_code": "CAD",
		"timezone": "UTC", "fiscal_year_start_month": 1, "setup_completed_at": time.Now().UTC(),
		"organization_type": "non_profit", "features_fundraising": true,
	})
	_, otherTok := env.createStaffMember(other, "Otto Other", "otto2@example.test", auth.RoleOwner, nil)
	doNonprofitJSON(t, mux, http.MethodGet, web.APIPrefix+"/companies/second-co/grants/"+strconv.FormatInt(grant.ID, 10), "", otherTok, nil, http.StatusNotFound)
}

func TestMembershipRoutesSectionsFeatureAndLifecycle(t *testing.T) {
	env, mux := nonprofitTestEnv(t)
	_, revenue, _, _ := nonprofitAccounts(t, env)
	_, customersTok := env.createStaffMember(env.company, "Cara Customers", "cara3@example.test", auth.RoleCustom, []string{string(auth.SectionCustomers)})
	_, listsTok := env.createStaffMember(env.company, "Lena Lists", "lena@example.test", auth.RoleCustom, []string{string(auth.SectionLists)})
	_, fundraisingTok := env.createStaffMember(env.company, "Fay Fundraising", "fay3@example.test", auth.RoleCustom, []string{string(auth.SectionFundraising)})

	const levels = web.APIPrefix + "/companies/juniper-co/membership-levels"
	levelBody := `{"name":"Individual","default_dues_cents":10000,"billing_frequency":"annual","revenue_account_id":` + strconv.FormatInt(revenue, 10) + `}`
	doNonprofitJSON(t, mux, http.MethodPost, levels, levelBody, customersTok, nil, http.StatusForbidden)
	levelCreated := doNonprofitJSON(t, mux, http.MethodPost, levels, levelBody, listsTok, nil, http.StatusCreated)
	var level ledger.MembershipLevelResult
	if err := json.Unmarshal(levelCreated.Body.Bytes(), &level); err != nil {
		t.Fatal(err)
	}
	if level.Name != "Individual" || level.DefaultDuesCents != 10000 {
		t.Fatalf("level = %+v", level)
	}
	doNonprofitJSON(t, mux, http.MethodGet, levels, "", customersTok, nil, http.StatusForbidden)
	doNonprofitJSON(t, mux, http.MethodGet, levels, "", listsTok, nil, http.StatusOK)
	levelRecord, err := env.app.FindFirstRecordByFilter(access.CollectionMembershipLevels,
		"company = {:company} && public_id = {:id}", dbx.Params{"company": env.company.Id, "id": level.ID})
	if err != nil {
		t.Fatal(err)
	}
	levelLease := acquireNonprofitLease(t, env, editlock.ResourceMembershipLevels, levelRecord.Id, env.owner.Id)
	doNonprofitJSON(t, mux, http.MethodPut, levels+"/"+strconv.FormatInt(level.ID, 10),
		strings.Replace(levelBody, `"Individual"`, `"Family"`, 1), env.ownerTok, &levelLease, http.StatusOK)
	_ = editlock.New(nil, nil).Release(env.app, env.owner.Id, levelLease.Token)

	const members = web.APIPrefix + "/companies/juniper-co/membership-members"
	doNonprofitJSON(t, mux, http.MethodGet, members, "", fundraisingTok, nil, http.StatusForbidden)
	createBody := `{"new_contact":{"display_name":"New Member","email":"new@example.test","billing_country":"us","is_customer":true,"active":true},` +
		`"membership_level_id":` + strconv.FormatInt(level.ID, 10) + `,"joined_on":"2026-01-01","started_on":"2026-01-01","auto_renew":true}`
	memberCreated := doNonprofitJSON(t, mux, http.MethodPost, members, createBody, fundraisingTok, nil, http.StatusForbidden)
	_ = memberCreated
	memberCreated = doNonprofitJSON(t, mux, http.MethodPost, members, createBody, customersTok, nil, http.StatusCreated)
	var member ledger.MemberResult
	if err := json.Unmarshal(memberCreated.Body.Bytes(), &member); err != nil {
		t.Fatal(err)
	}
	if member.MemberNo != "MEM-000001" || member.EffectiveStatus != "Active" || member.RecurringDocumentID == "" {
		t.Fatalf("member = %+v", member)
	}
	contact, err := env.app.FindFirstRecordByFilter(ledger.CollectionContacts,
		"company = {:company} && display_name = 'New Member'", dbx.Params{"company": env.company.Id})
	if err != nil {
		t.Fatal(err)
	}
	if contact.GetString("billing_country") != "US" || !contact.GetBool("is_member") || !contact.GetBool("is_customer") {
		t.Fatalf("created contact flags/country = %+v", contact)
	}
	badCountry := strings.Replace(createBody, `"billing_country":"us"`, `"billing_country":"United States"`, 1)
	doNonprofitJSON(t, mux, http.MethodPost, members, badCountry, customersTok, nil, http.StatusBadRequest)
	duplicateBody := `{"contact_id":` + strconv.FormatInt(member.ContactID, 10) + `,"membership_level_id":` +
		strconv.FormatInt(level.ID, 10) + `,"joined_on":"2026-01-01"}`
	doNonprofitJSON(t, mux, http.MethodPost, members, duplicateBody, customersTok, nil, http.StatusConflict)

	memberDetail := members + "/" + strconv.FormatInt(member.ID, 10)
	doNonprofitJSON(t, mux, http.MethodGet, memberDetail, "", fundraisingTok, nil, http.StatusForbidden)
	doNonprofitJSON(t, mux, http.MethodGet, memberDetail, "", customersTok, nil, http.StatusOK)
	memberRecord, err := env.app.FindFirstRecordByFilter(access.CollectionMembers,
		"company = {:company} && public_id = {:id}", dbx.Params{"company": env.company.Id, "id": member.ID})
	if err != nil {
		t.Fatal(err)
	}
	memberLease := acquireNonprofitLease(t, env, editlock.ResourceMembers, memberRecord.Id, env.owner.Id)
	defer func() { _ = editlock.New(nil, nil).Release(env.app, env.owner.Id, memberLease.Token) }()

	// Laravel's edit form lets an existing member point at another contact,
	// subject to one membership per contact.
	freeContact := env.saveRecord(ledger.CollectionContacts, map[string]any{
		"public_id": 9911, "company": env.company.Id, "display_name": "Free Contact",
		"is_customer": true, "is_active": true,
	})
	repointBody := `{"contact_id":9911,"membership_level_id":` + strconv.FormatInt(level.ID, 10) +
		`,"joined_on":"2026-01-01","started_on":"2026-01-01"}`
	repointed := doNonprofitJSON(t, mux, http.MethodPut, memberDetail, repointBody, env.ownerTok, &memberLease, http.StatusOK)
	var repointedMember ledger.MemberResult
	if err := json.Unmarshal(repointed.Body.Bytes(), &repointedMember); err != nil {
		t.Fatal(err)
	}
	if repointedMember.ContactID != freeContact.GetInt64("public_id") {
		t.Fatalf("repointed member contact = %d, want %d", repointedMember.ContactID, freeContact.GetInt64("public_id"))
	}
	env.saveRecord(ledger.CollectionContacts, map[string]any{
		"public_id": 9912, "company": env.company.Id, "display_name": "Taken Contact",
		"is_customer": true, "is_active": true,
	})
	secondMemberBody := `{"contact_id":9912,"membership_level_id":` + strconv.FormatInt(level.ID, 10) +
		`,"joined_on":"2026-01-01","started_on":"2026-01-01"}`
	doNonprofitJSON(t, mux, http.MethodPost, members, secondMemberBody, customersTok, nil, http.StatusCreated)
	doNonprofitJSON(t, mux, http.MethodPut, memberDetail, secondMemberBody, env.ownerTok, &memberLease, http.StatusConflict)
	billed := doNonprofitJSON(t, mux, http.MethodPost, memberDetail+"/actions/bill-dues", "", env.ownerTok, &memberLease, http.StatusOK)
	var invoice ledger.InvoiceResult
	if err := json.Unmarshal(billed.Body.Bytes(), &invoice); err != nil {
		t.Fatal(err)
	}
	if invoice.Status != "draft" || invoice.TotalCents != 10000 {
		t.Fatalf("dues invoice = %+v", invoice)
	}
	show := doNonprofitJSON(t, mux, http.MethodGet, memberDetail, "", customersTok, nil, http.StatusOK)
	var refreshed ledger.MemberResult
	if err := json.Unmarshal(show.Body.Bytes(), &refreshed); err != nil {
		t.Fatal(err)
	}
	if refreshed.OpenDuesCents != 0 || len(refreshed.Invoices) != 1 {
		t.Fatalf("member after billing = %+v", refreshed)
	}
	renewed := doNonprofitJSON(t, mux, http.MethodPost, memberDetail+"/actions/renew", "", env.ownerTok, &memberLease, http.StatusOK)
	var renewedMember ledger.MemberResult
	if err := json.Unmarshal(renewed.Body.Bytes(), &renewedMember); err != nil {
		t.Fatal(err)
	}
	if renewedMember.ExpiresOn == "" || renewedMember.ExpiresOn == member.ExpiresOn {
		t.Fatalf("renewed member = %+v", renewedMember)
	}

	other := env.saveRecord("companies", map[string]any{
		"name": "Second Co", "slug": "second-co", "active": true, "currency_code": "CAD",
		"timezone": "UTC", "fiscal_year_start_month": 1, "setup_completed_at": time.Now().UTC(),
		"features_membership": true,
	})
	_, otherTok := env.createStaffMember(other, "Otto Other", "otto3@example.test", auth.RoleOwner, nil)
	doNonprofitJSON(t, mux, http.MethodGet, web.APIPrefix+"/companies/second-co/membership-members/"+strconv.FormatInt(member.ID, 10), "", otherTok, nil, http.StatusNotFound)
	doNonprofitJSON(t, mux, http.MethodGet, web.APIPrefix+"/companies/second-co/membership-levels/"+strconv.FormatInt(level.ID, 10), "", otherTok, nil, http.StatusNotFound)

	env.company.Set("features_membership", false)
	if err := env.app.Save(env.company); err != nil {
		t.Fatal(err)
	}
	doNonprofitJSON(t, mux, http.MethodGet, members, "", customersTok, nil, http.StatusForbidden)
	doNonprofitJSON(t, mux, http.MethodGet, levels, "", listsTok, nil, http.StatusForbidden)
}
