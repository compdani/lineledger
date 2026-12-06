package postingtest

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/router"
	"github.com/compdani/lineledger/internal/auth"
)

const deletePassword = `{"password":"Example!12345"}`

// Another owner or site admin counts only if they can sign in and still belong.
func TestProfileDeletionCountsOnlyPeopleWhoCanTakeOver(t *testing.T) {
	env := newPersonalEnv(t)
	save := func(record *core.Record, fields map[string]any) {
		t.Helper()
		for field, value := range fields {
			record.Set(field, value)
		}
		if err := env.app.Save(record); err != nil {
			t.Fatal(err)
		}
	}
	second, _ := env.addStaff(t, env.company.Id, "second@example.test", "owner", nil)
	member, err := env.app.FindFirstRecordByFilter("company_members", "company = {:c} && user = {:u}", dbx.Params{"c": env.company.Id, "u": second.Id})
	if err != nil {
		t.Fatal(err)
	}
	save(env.owner, map[string]any{"site_admin": true})
	third, _ := env.addStaff(t, env.company.Id, "third@example.test", "accountant", nil)
	save(third, map[string]any{"site_admin": true})
	refused := func(why string) {
		t.Helper()
		if err := auth.DeleteOwnStaffAccount(&core.RequestEvent{App: env.app, Event: router.Event{Request: newDeleteRequest(env.token, ""), Response: httptest.NewRecorder()}}, env.owner.Id, "Example!12345"); err == nil || !strings.Contains(err.Error(), env.company.GetString("name")) {
			t.Fatalf("%s: %v", why, err)
		}
	}
	live := map[string]any{"active": true, "verified": true, "disabled_at": ""}
	for why, fields := range map[string]map[string]any{
		"inactive owner": {"active": false}, "unverified owner": {"verified": false}, "disabled owner": {"disabled_at": time.Now().UTC()},
	} {
		save(second, fields)
		refused(why)
		save(second, live)
	}
	for why, fields := range map[string]map[string]any{"membership off": {"active": false}, "revoked": {"revoked_at": time.Now().UTC()}} {
		save(member, fields)
		refused(why)
		save(member, map[string]any{"active": true, "revoked_at": ""})
	}
	for why, fields := range map[string]map[string]any{
		"inactive admin": {"active": false}, "unverified admin": {"verified": false}, "disabled admin": {"disabled_at": time.Now().UTC()},
	} {
		save(third, fields)
		if err := auth.DeleteOwnStaffAccount(&core.RequestEvent{App: env.app, Event: router.Event{Request: newDeleteRequest(env.token, ""), Response: httptest.NewRecorder()}}, env.owner.Id, "Example!12345"); err == nil || !strings.Contains(err.Error(), "last active site administrator") {
			t.Fatalf("%s: %v", why, err)
		}
		save(third, live)
	}
}

func TestProfileDeletionIgnoresSoftDeletedCompanies(t *testing.T) {
	env := newPersonalEnv(t)
	env.stepUp(t)
	request := func() *httptest.ResponseRecorder {
		return serve(env.mux, newDeleteRequest(env.token, deletePassword))
	}
	if res := request(); res.Code != http.StatusConflict || !strings.Contains(res.Body.String(), "only active owner") {
		t.Fatalf("delete account while company is live = %d: %s", res.Code, res.Body)
	}
	env.company.Set("deleted_at", time.Now().UTC())
	if err := env.app.Save(env.company); err != nil {
		t.Fatal(err)
	}
	if res := request(); res.Code != http.StatusNoContent {
		t.Fatalf("delete account after company soft delete = %d: %s", res.Code, res.Body)
	}
	count, err := env.app.CountRecords("company_members", dbx.NewExp("company = {:c}", dbx.Params{"c": env.company.Id}))
	if err != nil || count != 0 {
		t.Fatalf("owner memberships after account deletion = %d, %v", count, err)
	}
}

func newDeleteRequest(token, body string) *http.Request {
	req := httptest.NewRequest(http.MethodDelete, deleteProfilePath, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	return req
}

func serve(handler http.Handler, req *http.Request) *httptest.ResponseRecorder {
	res := httptest.NewRecorder()
	handler.ServeHTTP(res, req)
	return res
}

func TestProfileDeletionKeepsRecordsThatNeedTheName(t *testing.T) {
	for _, kind := range []string{"restore", "reconciliation"} {
		env := newPersonalEnv(t)
		env.addStaff(t, env.company.Id, "other-owner@example.test", "owner", nil)
		if kind == "restore" {
			saveJournalRouteRecord(t, env.app, "ll_backup_operations", map[string]any{"company": env.company.Id, "requester": env.owner.Id, "kind": "restore", "state": "ready"})
		} else {
			bank := saveJournalRouteRecord(t, env.app, "accounts", map[string]any{"company": env.company.Id, "public_id": 81001, "code": "1999", "name": "Bank", "type": "asset", "subtype": "bank", "normal_balance": "debit", "is_active": true})
			saveJournalRouteRecord(t, env.app, "bank_reconciliations", map[string]any{"company": env.company.Id, "public_id": 81002, "account": bank.Id, "statement_date": "2026-05-31", "status": "completed", "completed_by_user": env.owner.Id})
		}
		if res := env.do(t, http.MethodDelete, deleteProfilePath, deletePassword, env.token, http.StatusConflict); !strings.Contains(res.Body.String(), "referenced by") {
			t.Fatalf("%s: %s", kind, res.Body)
		}
	}
}

func TestProfileDeletionRemovesPendingAppApprovalsAndLimitsGuesses(t *testing.T) {
	env := newPersonalEnv(t)
	other, _ := env.addStaff(t, env.company.Id, "other-owner@example.test", "owner", nil)
	client := saveJournalRouteRecord(t, env.app, "ll_oauth_clients", map[string]any{"name": "Tool", "redirect_uris": []string{"https://oauth.example.test/callback"}})
	for i, user := range []string{env.owner.Id, other.Id} {
		hash := strings.Repeat(fmt.Sprint(i+1), 64)
		for _, table := range []string{"ll_oauth_auth_codes", "ll_oauth_pkce", "ll_oauth_access_tokens", "ll_oauth_refresh_tokens"} {
			saveJournalRouteRecord(t, env.app, table, map[string]any{"client": client.Id, "signature_hash": hash, "grant_id": "g" + fmt.Sprint(i), "user_id": user, "session": map[string]string{"user": user}, "expires_at": time.Now().Add(time.Hour)})
		}
		saveJournalRouteRecord(t, env.app, "ll_oauth_consents", map[string]any{"nonce_hash": hash, "request_hash": hash, "user_id": user, "expires_at": time.Now().Add(time.Hour)})
	}
	env.do(t, http.MethodDelete, deleteProfilePath, deletePassword, env.token, http.StatusNoContent)
	for table, kept := range map[string]int64{"ll_oauth_auth_codes": 0, "ll_oauth_pkce": 0, "ll_oauth_consents": 0} {
		if count, err := env.app.CountRecords(table, dbx.HashExp{"user_id": env.owner.Id}); err != nil || count != kept {
			t.Fatalf("%s of the deleted user = %d, %v", table, count, err)
		}
		if count, err := env.app.CountRecords(table, dbx.HashExp{"user_id": other.Id}); err != nil || count != 1 {
			t.Fatalf("%s of the other user = %d, %v", table, count, err)
		}
	}
	for _, table := range []string{"ll_oauth_access_tokens", "ll_oauth_refresh_tokens"} {
		if count, err := env.app.CountRecords(table, dbx.HashExp{"user_id": env.owner.Id, "inactive": false}); err != nil || count != 0 {
			t.Fatalf("live %s of the deleted user = %d, %v", table, count, err)
		}
		if count, err := env.app.CountRecords(table, dbx.HashExp{"user_id": other.Id, "inactive": false}); err != nil || count != 1 {
			t.Fatalf("live %s of the other user = %d, %v", table, count, err)
		}
	}
	guesses := newPersonalEnv(t)
	codes := map[int]int{}
	for range 12 {
		req := newDeleteRequest(guesses.token, `{"password":"wrong-password"}`)
		codes[serve(guesses.mux, req).Code]++
	}
	if codes[http.StatusTooManyRequests] == 0 || codes[http.StatusUnprocessableEntity] == 0 {
		t.Fatalf("twelve wrong passwords = %v, want some refused by the limit", codes)
	}
	if res := serve(guesses.mux, newDeleteRequest(guesses.token, deletePassword)); res.Code != http.StatusTooManyRequests {
		t.Fatalf("the right password after the limit = %d", res.Code)
	}
}

func TestRestartingTipsNeedsCompanyUpdateAndTwoFactor(t *testing.T) {
	env := newPersonalEnv(t)
	env.stepUp(t)
	created := env.json(t, http.MethodPost, "/api/lineledger/companies", `{"name":"Tips","region":"WA","start_mode":"fresh"}`, env.token, http.StatusCreated)
	id, path := created["id"].(string), "/api/lineledger/companies/"+created["slug"].(string)+"/settings/restart-onboarding"
	record, err := env.app.FindRecordById("companies", id)
	if err != nil {
		t.Fatal(err)
	}
	body := fmt.Sprintf(`{"expected_updated":%q}`, record.GetString("updated"))
	_, reader := env.addStaff(t, id, "reader@example.test", "custom", []auth.Section{auth.SectionSettings})
	recordCompanyStepUp(t, env.app, reader)
	env.do(t, http.MethodPost, path, body, reader, http.StatusForbidden)
	env.do(t, http.MethodGet, "/api/lineledger/companies/"+created["slug"].(string)+"/settings", "", reader, http.StatusOK)
	_, admin := env.addStaff(t, id, "admin@example.test", "admin", nil)
	env.do(t, http.MethodPost, path, body, admin, http.StatusForbidden)
	recordCompanyStepUp(t, env.app, admin)
	env.do(t, http.MethodPost, path, body, admin, http.StatusOK)
}

// The General Fund belongs to a company that keeps restricted funds.
func TestModuleSaveSeedsTheGeneralFundOnceAndAuditsIt(t *testing.T) {
	env := newCompanyTestEnv(t)
	recordCompanyStepUp(t, env.app, env.token)
	for _, tc := range []struct {
		method string
		want   int64
	}{{"deferral", 0}, {"restricted_fund", 1}} {
		created := env.doJSON(t, http.MethodPost, "/api/lineledger/companies", fmt.Sprintf(`{"name":"Fund %s","region":"WA","start_mode":"fresh"}`, tc.method), http.StatusCreated)
		id := created["id"].(string)
		company, err := env.app.FindRecordById("companies", id)
		if err != nil {
			t.Fatal(err)
		}
		company.Set("organization_type", "non_profit")
		company.Set("contribution_method", tc.method)
		company.Set("features_funds", true)
		if err := env.app.Save(company); err != nil {
			t.Fatal(err)
		}
		for range 2 {
			company, _ = env.app.FindRecordById("companies", id)
			env.doJSON(t, http.MethodPut, "/api/lineledger/companies/"+created["slug"].(string)+"/settings", fmt.Sprintf(`{"features_estimates":true,"expected_updated":%q}`, company.GetString("updated")), http.StatusOK)
		}
		funds, err := env.app.CountRecords("funds", dbx.HashExp{"company": id, "is_default": true})
		audits, auditErr := env.app.CountRecords("ll_audit_rows", dbx.HashExp{"company": id, "action": "fund.created"})
		if err != nil || auditErr != nil || funds != tc.want || audits != tc.want {
			t.Fatalf("%s: funds %d, audit rows %d, %v %v; want %d", tc.method, funds, audits, err, auditErr, tc.want)
		}
	}
}
