package postingtest

import (
	"context"
	"encoding/json"
	"net/url"
	"testing"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/ledger"
)

func boolPtr(value bool) *bool { return &value }

type nonprofitGolden struct {
	Evidence struct {
		Nonprofit struct {
			Range struct {
				Start string `json:"start"`
				End   string `json:"end"`
			} `json:"range"`
			DonationsByDonor []struct {
				Donor      string `json:"donor"`
				Count      int64  `json:"count"`
				TotalCents int64  `json:"total_cents"`
			} `json:"donations_by_donor"`
			DonationsByFund []struct {
				Fund       string `json:"fund"`
				TotalCents int64  `json:"total_cents"`
			} `json:"donations_by_fund"`
			GrantsSummary []struct {
				GrantNo         string `json:"grant_no"`
				Name            string `json:"name"`
				Funder          string `json:"funder"`
				AwardCents      int64  `json:"award_cents"`
				RecognizedCents int64  `json:"recognized_cents"`
				DeferredCents   int64  `json:"deferred_cents"`
				Status          string `json:"status"`
			} `json:"grants_summary"`
			MembershipRoster []struct {
				MemberNo string `json:"member_no"`
				Name     string `json:"name"`
				Level    string `json:"level"`
				Status   string `json:"status"`
				Joined   string `json:"joined"`
				Expires  string `json:"expires"`
				OpenDues int64  `json:"open_dues"`
			} `json:"membership_roster"`
			MembershipRevenue []struct {
				Level      string `json:"level"`
				Count      int64  `json:"count"`
				TotalCents int64  `json:"total_cents"`
			} `json:"membership_revenue_by_level"`
		} `json:"nonprofit_reports"`
	} `json:"evidence"`
}

func readNonprofitGolden(t *testing.T) nonprofitGolden {
	t.Helper()
	var golden nonprofitGolden
	readReportOracle(t, "staff-reports", &golden)
	return golden
}

func reportPrincipal(t *testing.T, env reportTest) (*access.Principal, *ledger.Service) {
	t.Helper()
	member, err := env.app.FindRecordById("company_members", env.member.Id)
	if err != nil {
		t.Fatal(err)
	}
	staff, err := env.app.FindRecordById("users", member.GetString("user"))
	if err != nil {
		t.Fatal(err)
	}
	policy := access.New()
	actor, err := policy.ResolvePrincipal(env.app, staff)
	if err != nil {
		t.Fatal(err)
	}
	return actor, ledger.NewService(env.app, policy)
}

func setReportCompanyFeatures(t *testing.T, env reportTest, fields map[string]any) {
	t.Helper()
	for key, value := range fields {
		env.company.Set(key, value)
	}
	if err := env.app.Save(env.company); err != nil {
		t.Fatal(err)
	}
}

func reportAccount(t *testing.T, app core.App, company *core.Record, publicID int64, code, name, accountType, subtype, normal string, system bool) int64 {
	t.Helper()
	record := saveJournalRouteRecord(t, app, ledger.CollectionAccounts, map[string]any{
		"public_id": publicID, "company": company.Id, "code": code, "name": name,
		"type": accountType, "subtype": subtype, "normal_balance": normal,
		"is_active": true, "is_system": system, "balance_cents": 0,
	})
	return record.GetInt64("public_id")
}

func reportContact(t *testing.T, app core.App, company *core.Record, publicID int64, name string, donor bool) int64 {
	t.Helper()
	record := saveJournalRouteRecord(t, app, ledger.CollectionContacts, map[string]any{
		"public_id": publicID, "company": company.Id, "display_name": name,
		"is_donor": donor, "is_customer": true, "is_active": true, "deleted_at": "",
	})
	return record.GetInt64("public_id")
}

func reportSeededFundraising(t *testing.T) (reportTest, *access.Principal, *ledger.Service, int64, int64, int64, int64) {
	t.Helper()
	env := newReportTest(t)
	setReportCompanyFeatures(t, env, map[string]any{
		"organization_type": "non_profit", "features_fundraising": true,
		"contribution_method": "deferral",
	})
	actor, service := reportPrincipal(t, env)
	bank := reportAccount(t, env.app, env.company, 9001, "1000", "Chequing", "asset", "bank", "debit", false)
	reportAccount(t, env.app, env.company, 9002, "1100", "Accounts Receivable", "asset", "accounts_receivable", "debit", true)
	donationRevenue := reportAccount(t, env.app, env.company, 9003, "4900", "Donations & Contributions", "income", "income", "credit", false)
	grantRevenue := reportAccount(t, env.app, env.company, 9004, "4910", "Grant Revenue", "income", "income", "credit", false)
	deferred := reportAccount(t, env.app, env.company, 9005, "2500", "Deferred / Restricted Grants", "liability", "current_liability", "credit", false)
	return env, actor, service, bank, donationRevenue, grantRevenue, deferred
}

func postReportDonation(t *testing.T, env reportTest, service *ledger.Service, actor *access.Principal, contactID, bank, revenue int64, cents ledger.Cents, date string) {
	t.Helper()
	draft, err := service.SaveDonation(context.Background(), actor, env.company.Id, ledger.DonationInput{
		ContactID: contactID, GiftType: "cash", DonationDate: date, AmountCents: cents,
		DepositToAccountID: bank, RevenueAccountID: revenue,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.PostDonation(context.Background(), actor, env.company.Id, draft.ID); err != nil {
		t.Fatal(err)
	}
}

func reportRows(t *testing.T, body []byte) []map[string]any {
	t.Helper()
	var result struct {
		Tables []struct {
			Rows []struct {
				Values map[string]any `json:"values"`
			} `json:"rows"`
		} `json:"tables"`
	}
	if err := json.Unmarshal(body, &result); err != nil {
		t.Fatal(err)
	}
	if len(result.Tables) != 1 {
		t.Fatalf("report tables = %d, want 1: %s", len(result.Tables), body)
	}
	rows := make([]map[string]any, 0, len(result.Tables[0].Rows))
	for _, row := range result.Tables[0].Rows {
		rows = append(rows, row.Values)
	}
	return rows
}

func rowMoney(t *testing.T, row map[string]any, key string) int64 {
	t.Helper()
	value, ok := row[key].(float64)
	if !ok {
		t.Fatalf("row[%s] = %#v", key, row[key])
	}
	return int64(value)
}

// TestStaffDonationsAndGrantsReportsMatchLaravel mirrors
// FundraisingReportCalculator::donationsByDonor and grantsSummary against the
// staff-reports oracle.
func TestStaffDonationsAndGrantsReportsMatchLaravel(t *testing.T) {
	golden := readNonprofitGolden(t).Evidence.Nonprofit
	env, actor, service, bank, donationRevenue, grantRevenue, deferred := reportSeededFundraising(t)
	alice := reportContact(t, env.app, env.company, 9101, "Oracle Donor Alice", true)
	bob := reportContact(t, env.app, env.company, 9102, "Oracle Donor Bob", true)
	postReportDonation(t, env, service, actor, alice, bank, donationRevenue, 10000, "2025-03-01")
	postReportDonation(t, env, service, actor, alice, bank, donationRevenue, 5000, "2025-04-01")
	postReportDonation(t, env, service, actor, bob, bank, donationRevenue, 20000, "2025-05-01")
	postReportDonation(t, env, service, actor, 0, bank, donationRevenue, 2000, "2025-06-01")

	operating, err := service.SaveGrant(context.Background(), actor, env.company.Id, ledger.GrantInput{
		Name: "Oracle Operating Grant", AwardAmountCents: 100000, IsRestricted: boolPtr(true),
		DepositToAccountID: bank, DeferredAccountID: deferred, RevenueAccountID: grantRevenue,
		PeriodStart: "2025-01-01", PeriodEnd: "2025-12-31",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.PostGrantAward(context.Background(), actor, env.company.Id, operating.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := service.RecognizeGrant(context.Background(), actor, env.company.Id, operating.ID, 30000, "2025-04-01", ""); err != nil {
		t.Fatal(err)
	}
	completed, err := service.SaveGrant(context.Background(), actor, env.company.Id, ledger.GrantInput{
		Name: "Oracle Completed Grant", AwardAmountCents: 40000, IsRestricted: boolPtr(true),
		DepositToAccountID: bank, DeferredAccountID: deferred, RevenueAccountID: grantRevenue,
		PeriodStart: "2025-01-01", PeriodEnd: "2025-06-30",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.PostGrantAward(context.Background(), actor, env.company.Id, completed.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := service.RecognizeGrant(context.Background(), actor, env.company.Id, completed.ID, 40000, "2025-06-30", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := service.SaveGrant(context.Background(), actor, env.company.Id, ledger.GrantInput{
		Name: "Oracle Draft Grant", AwardAmountCents: 5000, IsRestricted: boolPtr(true),
		DepositToAccountID: bank, DeferredAccountID: deferred, RevenueAccountID: grantRevenue,
	}); err != nil {
		t.Fatal(err)
	}

	query := url.Values{"start": {golden.Range.Start}, "end": {golden.Range.End}}
	body := env.get(t, "/view/reports.donations-by-donor?"+query.Encode(), 200)
	rows := reportRows(t, body)
	if len(rows) != len(golden.DonationsByDonor) {
		t.Fatalf("donation donor rows = %d, want %d: %s", len(rows), len(golden.DonationsByDonor), body)
	}
	for index, want := range golden.DonationsByDonor {
		row := rows[index]
		if row["donor"] != want.Donor || rowMoney(t, row, "count") != want.Count || rowMoney(t, row, "total_cents") != want.TotalCents {
			t.Fatalf("donation row %d = %#v, want %+v", index, row, want)
		}
	}

	body = env.get(t, "/view/reports.grants-summary", 200)
	rows = reportRows(t, body)
	if len(rows) != len(golden.GrantsSummary) {
		t.Fatalf("grant rows = %d, want %d: %s", len(rows), len(golden.GrantsSummary), body)
	}
	for index, want := range golden.GrantsSummary {
		row := rows[index]
		if row["grant_no"] != want.GrantNo || row["name"] != want.Name || row["funder"] != want.Funder ||
			row["status"] != want.Status || rowMoney(t, row, "award_cents") != want.AwardCents ||
			rowMoney(t, row, "recognized_cents") != want.RecognizedCents ||
			rowMoney(t, row, "deferred_cents") != want.DeferredCents {
			t.Fatalf("grant row %d = %#v, want %+v", index, row, want)
		}
	}

	// Suppressing the feature hides the report and refuses its data server-side.
	setReportCompanyFeatures(t, env, map[string]any{"features_fundraising": false})
	env.get(t, "/view/reports.donations-by-donor", 403)
	env.get(t, "/view/reports.grants-summary", 403)
}

// TestStaffDonationsByFundMatchesLaravel covers the restricted-fund method
// grouping, including two donations into the same fund.
func TestStaffDonationsByFundMatchesLaravel(t *testing.T) {
	golden := readNonprofitGolden(t).Evidence.Nonprofit
	env := newReportTest(t)
	setReportCompanyFeatures(t, env, map[string]any{
		"organization_type": "non_profit", "features_fundraising": true,
		"features_funds": true, "contribution_method": "restricted_fund",
	})
	actor, service := reportPrincipal(t, env)
	bank := reportAccount(t, env.app, env.company, 9201, "1000", "Chequing", "asset", "bank", "debit", false)
	revenue := reportAccount(t, env.app, env.company, 9202, "4900", "Donations & Contributions", "income", "income", "credit", false)
	building := saveJournalRouteRecord(t, env.app, ledger.CollectionFunds, map[string]any{
		"public_id": 9301, "company": env.company.Id, "name": "Oracle Building Fund",
		"fund_type": "restricted", "is_active": true,
	})
	program := saveJournalRouteRecord(t, env.app, ledger.CollectionFunds, map[string]any{
		"public_id": 9302, "company": env.company.Id, "name": "Oracle Program Fund",
		"fund_type": "restricted", "is_active": true,
	})
	post := func(cents ledger.Cents, fund *core.Record, date string) {
		draft, err := service.SaveDonation(context.Background(), actor, env.company.Id, ledger.DonationInput{
			GiftType: "cash", DonationDate: date, AmountCents: cents, IsRestricted: true,
			DepositToAccountID: bank, RevenueAccountID: revenue,
			FundID: fund.GetInt64("public_id"),
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := service.PostDonation(context.Background(), actor, env.company.Id, draft.ID); err != nil {
			t.Fatal(err)
		}
	}
	post(30000, building, "2025-03-01")
	post(12000, program, "2025-04-01")
	post(8000, building, "2025-05-01")

	query := url.Values{"start": {golden.Range.Start}, "end": {golden.Range.End}}
	rows := reportRows(t, env.get(t, "/view/reports.donations-by-fund?"+query.Encode(), 200))
	if len(rows) != len(golden.DonationsByFund) {
		t.Fatalf("fund rows = %d, want %d", len(rows), len(golden.DonationsByFund))
	}
	for index, want := range golden.DonationsByFund {
		if rows[index]["fund"] != want.Fund || rowMoney(t, rows[index], "total_cents") != want.TotalCents {
			t.Fatalf("fund row %d = %#v, want %+v", index, rows[index], want)
		}
	}
	setReportCompanyFeatures(t, env, map[string]any{"features_funds": false})
	env.get(t, "/view/reports.donations-by-fund", 403)
}

// TestStaffMembershipReportsMatchLaravel covers the roster and dues revenue by
// level against the same oracle.
func TestStaffMembershipReportsMatchLaravel(t *testing.T) {
	golden := readNonprofitGolden(t).Evidence.Nonprofit
	env := newReportTest(t)
	setReportCompanyFeatures(t, env, map[string]any{
		"organization_type": "non_profit", "features_membership": true,
	})
	actor, service := reportPrincipal(t, env)
	reportAccount(t, env.app, env.company, 9401, "1100", "Accounts Receivable", "asset", "accounts_receivable", "debit", true)
	income := reportAccount(t, env.app, env.company, 9402, "4000", "Membership Dues", "income", "income", "credit", false)
	individual, err := service.SaveMembershipLevel(context.Background(), actor, env.company.Id, ledger.MembershipLevelInput{
		Name: "Oracle Individual", DefaultDuesCents: 10000, BillingFrequency: "annual", RevenueAccountID: income,
	})
	if err != nil {
		t.Fatal(err)
	}
	family, err := service.SaveMembershipLevel(context.Background(), actor, env.company.Id, ledger.MembershipLevelInput{
		Name: "Oracle Family", DefaultDuesCents: 25000, BillingFrequency: "annual", RevenueAccountID: income,
	})
	if err != nil {
		t.Fatal(err)
	}
	carolContact := reportContact(t, env.app, env.company, 9501, "Oracle Member Carol", false)
	danaContact := reportContact(t, env.app, env.company, 9502, "Oracle Member Dana", false)
	carol, err := service.SaveMember(context.Background(), actor, env.company.Id, ledger.MemberInput{
		ContactID: carolContact, MembershipLevelID: individual.ID,
		JoinedOn: "2025-01-01", StartedOn: "2025-01-01", AutoRenew: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	dana, err := service.SaveMember(context.Background(), actor, env.company.Id, ledger.MemberInput{
		ContactID: danaContact, MembershipLevelID: family.ID,
		JoinedOn: "2025-02-01", StartedOn: "2025-02-01",
	})
	if err != nil {
		t.Fatal(err)
	}
	if carol.MemberNo != "MEM-000001" || dana.MemberNo != "MEM-000002" {
		t.Fatalf("member numbers = %q, %q", carol.MemberNo, dana.MemberNo)
	}
	if _, err := service.BillMemberDues(context.Background(), actor, env.company.Id, carol.ID, true, "2025-03-01"); err != nil {
		t.Fatal(err)
	}
	if _, err := service.BillMemberDues(context.Background(), actor, env.company.Id, dana.ID, true, "2025-04-01"); err != nil {
		t.Fatal(err)
	}

	rows := reportRows(t, env.get(t, "/view/reports.membership-roster?active=1", 200))
	if len(rows) != len(golden.MembershipRoster) {
		t.Fatalf("roster rows = %d, want %d", len(rows), len(golden.MembershipRoster))
	}
	for index, want := range golden.MembershipRoster {
		row := rows[index]
		if row["member_no"] != want.MemberNo || row["name"] != want.Name || row["level"] != want.Level ||
			row["status"] != want.Status || row["joined"] != want.Joined || row["expires"] != want.Expires ||
			rowMoney(t, row, "open_dues") != want.OpenDues {
			t.Fatalf("roster row %d = %#v, want %+v", index, row, want)
		}
	}

	printed := env.get(t, "/print/reports.membership-roster", 200)
	if len(printed) < 4 || string(printed[:4]) != "%PDF" {
		t.Fatalf("membership roster print is not a PDF")
	}

	query := url.Values{"start": {golden.Range.Start}, "end": {golden.Range.End}}
	rows = reportRows(t, env.get(t, "/view/reports.membership-revenue-by-level?"+query.Encode(), 200))
	if len(rows) != len(golden.MembershipRevenue) {
		t.Fatalf("revenue rows = %d, want %d", len(rows), len(golden.MembershipRevenue))
	}
	for index, want := range golden.MembershipRevenue {
		if rows[index]["level"] != want.Level || rowMoney(t, rows[index], "count") != want.Count ||
			rowMoney(t, rows[index], "total_cents") != want.TotalCents {
			t.Fatalf("revenue row %d = %#v, want %+v", index, rows[index], want)
		}
	}

	setReportCompanyFeatures(t, env, map[string]any{"features_membership": false})
	env.get(t, "/view/reports.membership-roster", 403)
	env.get(t, "/view/reports.membership-revenue-by-level", 403)
}
