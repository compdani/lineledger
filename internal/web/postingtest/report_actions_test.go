package postingtest

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/ledger"
	"github.com/compdani/lineledger/internal/reporting"
	"github.com/compdani/lineledger/internal/web"
)

func doReportAction(t *testing.T, env reportTest, method, path, body string, want int) []byte {
	t.Helper()
	res := reportActionRequest(env, method, path, body)
	if res.Code != want {
		t.Fatalf("%s %s: got %d want %d: %s", method, path, res.Code, want, res.Body)
	}
	return res.Body.Bytes()
}

func reportActionRequest(env reportTest, method, path, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, web.APIPrefix+"/companies/"+env.company.GetString("slug")+"/reports"+path, strings.NewReader(body))
	if env.token != "" {
		req.Header.Set("Authorization", "Bearer "+env.token)
	}
	req.Header.Set("Content-Type", "application/json")
	res := httptest.NewRecorder()
	env.handler.ServeHTTP(res, req)
	return res
}

func reportActionAccount(t *testing.T, env reportTest, id int64, code, kind, subtype, normal string) *core.Record {
	t.Helper()
	return saveJournalRouteRecord(t, env.app, ledger.CollectionAccounts, map[string]any{
		"company": env.company.Id, "public_id": id, "code": code, "name": code, "type": kind,
		"subtype": subtype, "normal_balance": normal, "is_active": true,
	})
}

func reportActionLine(t *testing.T, env reportTest, id int64, date string, posted, voided bool, account, contact string, debit, credit int64) *core.Record {
	t.Helper()
	entry := saveJournalRouteRecord(t, env.app, ledger.CollectionJournalEntries, map[string]any{
		"company": env.company.Id, "public_id": id, "entry_no": fmt.Sprintf("Fixture-%d", id),
		"entry_date": date, "memo": "Fixture", "is_posted": posted, "revision": 1,
	})
	if voided {
		entry.Set("voided_at", time.Now().UTC())
		if err := env.app.Save(entry); err != nil {
			t.Fatal(err)
		}
	}
	return saveJournalRouteRecord(t, env.app, ledger.CollectionJournalLines, map[string]any{
		"company": env.company.Id, "public_id": id, "journal_entry": entry.Id, "account": account,
		"contact": contact, "entry_date": date, "debit_cents": debit, "credit_cents": credit, "is_posted": posted,
	})
}

func reportActionContact(t *testing.T, env reportTest, id int64, name string, isCustomer bool) *core.Record {
	t.Helper()
	return saveJournalRouteRecord(t, env.app, ledger.CollectionContacts, map[string]any{
		"company": env.company.Id, "public_id": id, "display_name": name,
		"is_customer": isCustomer, "is_vendor": !isCustomer, "is_active": true,
	})
}

func TestUnattributedARAssignmentScope(t *testing.T) {
	env := newReportTest(t)
	other := env
	other.company = saveJournalRouteRecord(t, env.app, "companies", map[string]any{
		"name": "Other company", "slug": "other-action-company", "active": true, "currency_code": "USD", "fiscal_year_start_month": 1, "timezone": "UTC",
	})
	ar := reportActionAccount(t, env, 1, "1100", "asset", "accounts_receivable", "debit")
	bank := reportActionAccount(t, env, 2, "1000", "asset", "bank", "debit")
	otherAR := reportActionAccount(t, other, 3, "1100", "asset", "accounts_receivable", "debit")
	customer := reportActionContact(t, env, 1, "Local customer", true)
	vendor := reportActionContact(t, env, 2, "Local vendor", false)
	foreignCustomer := reportActionContact(t, other, 3, "Foreign customer", true)
	const date = "2025-12-31"
	eligible := reportActionLine(t, env, 1, date, true, false, ar.Id, "", 50000, 0)
	draft := reportActionLine(t, env, 2, date, false, false, ar.Id, "", 60000, 0)
	voided := reportActionLine(t, env, 3, date, true, true, ar.Id, "", 70000, 0)
	otherAccount := reportActionLine(t, env, 4, date, true, false, bank.Id, "", 80000, 0)
	alreadyAssigned := reportActionLine(t, env, 5, date, true, false, ar.Id, vendor.Id, 90000, 0)
	foreign := reportActionLine(t, other, 6, date, true, false, otherAR.Id, "", 120000, 0)
	// Split the header and line status checks to prove both are required.
	draftHeader := reportActionLine(t, env, 7, date, false, false, ar.Id, "", 130000, 0)
	draftHeader.Set("is_posted", true)
	unpostedLine := reportActionLine(t, env, 8, date, true, false, ar.Id, "", 140000, 0)
	unpostedLine.Set("is_posted", false)
	foreignAccount := reportActionLine(t, env, 9, date, true, false, otherAR.Id, "", 150000, 0)
	foreignHeader := reportActionLine(t, env, 10, date, true, false, ar.Id, "", 160000, 0)
	foreignHeader.Set("journal_entry", foreign.GetString("journal_entry"))
	env.company.Set("lock_date", date)
	for _, record := range []*core.Record{env.company, draftHeader, unpostedLine, foreignHeader} {
		if err := env.app.Save(record); err != nil {
			t.Fatal(err)
		}
	}
	const path = "/unattributed-ar/assign"
	const body = `{"customer_id":1,"line_ids":[1,2,3,4,5,6,7,8,9,10]}`
	env.member.Set("role", auth.RoleCustom)
	env.member.Set("sections", []string{string(auth.SectionAccounting)})
	if err := env.app.Save(env.member); err != nil {
		t.Fatal(err)
	}
	doReportAction(t, env, http.MethodPost, path, body, http.StatusForbidden)
	env.member.Set("sections", []string{string(auth.SectionReports)})
	if err := env.app.Save(env.member); err != nil {
		t.Fatal(err)
	}
	anonymous := env
	anonymous.token = ""
	doReportAction(t, anonymous, http.MethodPost, path, body, http.StatusUnauthorized)
	options := doReportAction(t, env, http.MethodGet, "/unattributed-ar/customers", "", http.StatusOK)
	if !strings.Contains(string(options), "Local customer") || strings.Contains(string(options), "Local vendor") || strings.Contains(string(options), "Foreign customer") {
		t.Fatalf("customer options = %s", options)
	}
	for _, invalid := range []*core.Record{vendor, foreignCustomer} {
		doReportAction(t, env, http.MethodPost, path, fmt.Sprintf(`{"customer_id":%d,"line_ids":[1]}`, invalid.GetInt64("public_id")), http.StatusBadRequest)
	}
	report := func(want int64) {
		t.Helper()
		result := decodeJSON[reporting.Result](t, doReportAction(t, env, http.MethodGet, "/unattributed-ar", "", http.StatusOK))
		if got := result.Tables[0].Totals["net"]; got != float64(want) {
			t.Fatalf("unattributed AR = %v, want %d", got, want)
		}
	}
	report(50000)
	result := decodeJSON[map[string]int64](t, doReportAction(t, env, http.MethodPost, path, body, http.StatusOK))
	if result["updated"] != 1 {
		t.Fatalf("assigned %d lines, want 1", result["updated"])
	}
	retry := decodeJSON[map[string]int64](t, doReportAction(t, env, http.MethodPost, path, body, http.StatusOK))
	if retry["updated"] != 0 {
		t.Fatalf("retry assigned %d lines", retry["updated"])
	}
	report(0)
	for _, before := range []*core.Record{eligible, draft, voided, otherAccount, alreadyAssigned, foreign, draftHeader, unpostedLine, foreignAccount, foreignHeader} {
		after, err := env.app.FindRecordById(ledger.CollectionJournalLines, before.Id)
		if err != nil {
			t.Fatal(err)
		}
		expected := before.FieldsData()
		if before.Id == eligible.Id {
			expected["contact"] = customer.Id
		}
		if fmt.Sprint(after.FieldsData()) != fmt.Sprint(expected) {
			t.Fatalf("unexpected journal line change: before=%v after=%v", expected, after.FieldsData())
		}
	}
}

func TestDeferredContributionRecognizesOnceAndUsesPostingGuards(t *testing.T) {
	env := newReportTest(t)
	other := env
	other.company = saveJournalRouteRecord(t, env.app, "companies", map[string]any{
		"name": "Other company", "slug": "other-action-company", "active": true, "currency_code": "USD", "fiscal_year_start_month": 1, "timezone": "UTC",
	})
	liability := reportActionAccount(t, env, 1, "2500", "liability", "other_liability", "credit")
	revenue := reportActionAccount(t, env, 2, "4100", "income", "income", "credit")
	foreignRevenue := reportActionAccount(t, other, 3, "4100", "income", "income", "credit")
	foreignLiability := reportActionAccount(t, other, 4, "2500", "liability", "other_liability", "credit")
	reportActionLine(t, env, 101, "2025-01-01", true, false, liability.Id, "", 0, 100000)
	reportActionLine(t, env, 102, "2025-03-01", true, false, liability.Id, "", 0, 50000)
	const path = "/statement-of-operations/recognize-deferred"
	input := ledger.DeferredContributionInput{LiabilityID: 1, RevenueID: 2, AmountCents: 40000, Date: "2025-02-01", IdempotencyKey: "same-submit"}
	post := func(candidate ledger.DeferredContributionInput, status int) []byte {
		t.Helper()
		payload, err := json.Marshal(candidate)
		if err != nil {
			t.Fatal(err)
		}
		return doReportAction(t, env, http.MethodPost, path, string(payload), status)
	}
	post(input, http.StatusForbidden)
	env.company.Set("organization_type", "non_profit")
	env.company.Set("contribution_method", "restricted_fund")
	if err := env.app.Save(env.company); err != nil {
		t.Fatal(err)
	}
	post(input, http.StatusForbidden)
	env.company.Set("contribution_method", "deferral")
	env.company.Set("lock_date", "2025-01-31")
	env.company.Set("warn_date", "2025-02-02")
	if err := env.app.Save(env.company); err != nil {
		t.Fatal(err)
	}
	env.member.Set("role", auth.RoleCustom)
	env.member.Set("sections", []string{string(auth.SectionAccounting)})
	if err := env.app.Save(env.member); err != nil {
		t.Fatal(err)
	}
	post(input, http.StatusForbidden)
	env.member.Set("sections", []string{string(auth.SectionReports)})
	if err := env.app.Save(env.member); err != nil {
		t.Fatal(err)
	}
	anonymous := env
	anonymous.token = ""
	doReportAction(t, anonymous, http.MethodPost, path, string(mustJSON(t, input)), http.StatusUnauthorized)
	options := doReportAction(t, env, http.MethodGet, path, "", http.StatusOK)
	if !strings.Contains(string(options), `"code":"2500"`) ||
		!strings.Contains(string(options), `"code":"4100"`) ||
		strings.Contains(string(options), fmt.Sprintf(`"id":%d`, foreignRevenue.GetInt64("public_id"))) ||
		strings.Contains(string(options), fmt.Sprintf(`"id":%d`, foreignLiability.GetInt64("public_id"))) {
		t.Fatalf("recognition options = %s", options)
	}
	for _, test := range []struct {
		change func(*ledger.DeferredContributionInput)
		status int
	}{
		{func(in *ledger.DeferredContributionInput) { in.AmountCents = 0 }, http.StatusBadRequest},
		{func(in *ledger.DeferredContributionInput) { in.AmountCents = 100001 }, http.StatusBadRequest},
		{func(in *ledger.DeferredContributionInput) { in.Date = "2025-01-31" }, http.StatusLocked},
		{func(in *ledger.DeferredContributionInput) { in.RevenueID = 1 }, http.StatusBadRequest},
		{func(in *ledger.DeferredContributionInput) { in.RevenueID = 3 }, http.StatusBadRequest},
		{func(in *ledger.DeferredContributionInput) { in.LiabilityID = 2 }, http.StatusBadRequest},
		{func(in *ledger.DeferredContributionInput) { in.LiabilityID = foreignLiability.GetInt64("public_id") }, http.StatusBadRequest},
		{func(in *ledger.DeferredContributionInput) { in.IdempotencyKey = "" }, http.StatusBadRequest},
	} {
		candidate := input
		test.change(&candidate)
		post(candidate, test.status)
	}
	post(input, http.StatusConflict)
	input.ConfirmWarnings = true
	payload, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	var responses [2]*httptest.ResponseRecorder
	var concurrent sync.WaitGroup
	for index := range responses {
		concurrent.Go(func() { responses[index] = reportActionRequest(env, http.MethodPost, path, string(payload)) })
	}
	concurrent.Wait()
	for _, response := range responses {
		if response.Code != http.StatusOK {
			t.Fatalf("double submit: %d %s", response.Code, response.Body)
		}
	}
	if !bytes.Equal(responses[0].Body.Bytes(), responses[1].Body.Bytes()) {
		t.Fatalf("double submit response differs: %s / %s", responses[0].Body, responses[1].Body)
	}
	conflict := input
	conflict.Memo = "different payload"
	post(conflict, http.StatusConflict)
	entries, err := env.app.FindRecordsByFilter(ledger.CollectionJournalEntries, "memo = 'Recognize deferred contribution'", "", 0, 0)
	if err != nil || len(entries) != 1 || !entries[0].GetBool("is_posted") || entries[0].GetString("company") != env.company.Id {
		t.Fatalf("recognition journal = %+v, %v", entries, err)
	}
	lines, err := env.app.FindRecordsByFilter(ledger.CollectionJournalLines, "entry_date = '2025-02-01'", "line_order", 0, 0)
	if err != nil || len(lines) != 2 || lines[0].GetString("account") != liability.Id || lines[1].GetString("account") != revenue.Id ||
		lines[0].GetInt64("debit_cents") != 40000 || lines[1].GetInt64("credit_cents") != 40000 {
		t.Fatalf("recognition legs = %+v, %v", lines, err)
	}
}
