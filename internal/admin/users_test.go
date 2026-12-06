package admin_test

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/auth"
)

func TestAdminUserLifecycleGuardsAndAudit(t *testing.T) {
	env := newEnv(t)
	target, _ := env.staff("Terry Target", "terry@example.test", false, true)

	// Edit name and email; the email change clears verification.
	payload := env.expect(http.MethodPut, "/api/lineledger/admin/users/"+target.Id,
		`{"name":"Terry Renamed","email":"terry.new@example.test"}`, env.adminTk, http.StatusOK)
	updated := decode[adminUserJSON](t, payload)
	if updated.Name != "Terry Renamed" || updated.Email != "terry.new@example.test" || updated.Verified {
		t.Fatalf("updated user = %+v", updated)
	}
	if env.count("security_events", "event = 'user_updated_by_admin' AND user = '"+target.Id+"'") != 1 {
		t.Fatal("profile edit did not write an attributed security event")
	}

	// Duplicate email is refused and leaves the target untouched.
	other, _ := env.staff("Other Person", "other@example.test", false, true)
	env.expect(http.MethodPut, "/api/lineledger/admin/users/"+target.Id,
		`{"name":"Terry","email":"`+other.Email()+`"}`, env.adminTk, http.StatusUnprocessableEntity)

	// Mark verified, then grant/revoke site admin.
	payload = env.expect(http.MethodPost, "/api/lineledger/admin/users/"+target.Id+"/verify-email", "", env.adminTk, http.StatusOK)
	if !decode[adminUserJSON](t, payload).Verified {
		t.Fatal("mark verified did not set verified")
	}
	env.expect(http.MethodPost, "/api/lineledger/admin/users/"+target.Id+"/site-admin", `{"site_admin":true}`, env.adminTk, http.StatusOK)
	if !env.find("users", target.Id).GetBool("site_admin") {
		t.Fatal("site admin was not granted")
	}
	env.expect(http.MethodPost, "/api/lineledger/admin/users/"+target.Id+"/site-admin", `{"site_admin":false}`, env.adminTk, http.StatusOK)
	if env.find("users", target.Id).GetBool("site_admin") {
		t.Fatal("site admin was not revoked")
	}

	// Granting is never accepted from an invitation/profile path; only this
	// route and the console command set the flag. The users API rules pin it.
	profileBody := `{"name":"Terry","email":"terry.new@example.test","site_admin":true}`
	env.expect(http.MethodPut, "/api/lineledger/admin/users/"+target.Id, profileBody, env.adminTk, http.StatusBadRequest)

	// Reset 2FA writes an attributed event.
	env.expect(http.MethodPost, "/api/lineledger/admin/users/"+target.Id+"/reset-two-factor", "", env.adminTk, http.StatusOK)
	if env.count("security_events", "event = 'user_updated_by_admin' AND user = '"+target.Id+"' AND metadata LIKE '%two_factor_reset%'") != 1 {
		t.Fatal("2FA reset was not audited")
	}
}

func TestAdminLastSiteAdminCannotLockEveryoneOut(t *testing.T) {
	env := newEnv(t)
	// The admin is the only usable site admin.
	env.expect(http.MethodPost, "/api/lineledger/admin/users/"+env.admin.Id+"/site-admin",
		`{"site_admin":false}`, env.adminTk, http.StatusUnprocessableEntity)
	env.expect(http.MethodPost, "/api/lineledger/admin/users/"+env.admin.Id+"/disable",
		`{"reason":"test"}`, env.adminTk, http.StatusUnprocessableEntity)
	env.expect(http.MethodPost, "/api/lineledger/admin/users/"+env.admin.Id+"/reset-two-factor",
		"", env.adminTk, http.StatusUnprocessableEntity)
	if !env.find("users", env.admin.Id).GetBool("site_admin") || !env.find("users", env.admin.Id).GetBool("active") {
		t.Fatal("the last site admin was changed")
	}
}

func TestAdminDisableRevokesCredentialsAndEnableDoesNotRestore(t *testing.T) {
	env := newEnv(t)
	target, _ := env.staff("Terry Target", "terry@example.test", false, true)
	env.member(env.company, target, auth.RoleAdmin, nil)

	key, err := env.app.FindCollectionByNameOrId("company_api_keys")
	if err != nil {
		t.Fatal(err)
	}
	keyRec := core.NewRecord(key)
	keyRec.Set("company", env.company.Id)
	keyRec.Set("created_by", target.Id)
	keyRec.Set("label", "target key")
	keyRec.Set("token_hash", strings.Repeat("a", 64))
	keyRec.Set("last_four", "AAAA")
	keyRec.Set("abilities", []string{"*"})
	if err := env.app.Save(keyRec); err != nil {
		t.Fatal(err)
	}
	client := env.save("ll_oauth_clients", map[string]any{"name": "MCP", "redirect_uris": []string{"https://client.example/cb"}})
	accessToken := env.save("ll_oauth_access_tokens", map[string]any{
		"signature_hash": strings.Repeat("b", 64), "client": client.Id, "grant_id": "grant-1",
		"user_id": target.Id, "session": map[string]any{"subject": target.Id},
		"expires_at": time.Now().Add(time.Hour).UTC(),
	})
	schedule := env.save("report_email_schedules", map[string]any{
		"company": env.company.Id, "user": target.Id, "report": "profit_loss", "group": "",
		"recipients": []string{"terry@example.test"}, "is_active": true, "frequency": "monthly",
		"day_anchor": "day_of_month", "end_type": "never", "revision": 1,
		"start_date": "2026-01-01", "next_run_date": "2026-02-01",
	})

	payload := env.expect(http.MethodPost, "/api/lineledger/admin/users/"+target.Id+"/disable",
		`{"reason":"Abuse report"}`, env.adminTk, http.StatusOK)
	disabled := decode[adminUserJSON](t, payload)
	if disabled.DisabledAt == "" || disabled.DisabledBy != env.admin.Email() || disabled.DisabledReason != "Abuse report" {
		t.Fatalf("disabled attribution = %+v", disabled)
	}
	live := env.find("users", target.Id)
	if live.GetBool("active") || live.GetDateTime("disabled_at").IsZero() {
		t.Fatal("disabled account is still active")
	}
	if env.find("company_api_keys", keyRec.Id).GetString("revoked_at") == "" {
		t.Fatal("API key was not revoked")
	}
	if !env.find("ll_oauth_access_tokens", accessToken.Id).GetBool("inactive") {
		t.Fatal("OAuth token was not inactivated")
	}
	if env.find("report_email_schedules", schedule.Id).GetBool("is_active") {
		t.Fatal("scheduled report was not paused")
	}
	if env.count("security_events", "event = 'user_disabled' AND user = '"+target.Id+"'") != 1 {
		t.Fatal("disable was not audited")
	}
	// Existing auth tokens stop working immediately.
	if status, _ := env.do(http.MethodGet, "/api/lineledger/me", "", mustToken(t, target)); status != http.StatusUnauthorized && status != http.StatusForbidden {
		t.Fatalf("disabled user's existing token status = %d", status)
	}

	env.expect(http.MethodPost, "/api/lineledger/admin/users/"+target.Id+"/enable", "", env.adminTk, http.StatusOK)
	if !env.find("users", target.Id).GetBool("active") {
		t.Fatal("enable did not reactivate the account")
	}
	if env.find("company_api_keys", keyRec.Id).GetString("revoked_at") == "" {
		t.Fatal("enable restored a revoked API key")
	}
	if !env.find("ll_oauth_access_tokens", accessToken.Id).GetBool("inactive") {
		t.Fatal("enable restored an OAuth token")
	}
}

type adminUserJSON struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	Email          string `json:"email"`
	SiteAdmin      bool   `json:"site_admin"`
	Verified       bool   `json:"verified"`
	Active         bool   `json:"active"`
	DisabledAt     string `json:"disabled_at"`
	DisabledBy     string `json:"disabled_by"`
	DisabledReason string `json:"disabled_reason"`
	Companies      int    `json:"companies"`
}

func mustToken(t *testing.T, record *core.Record) string {
	t.Helper()
	token, err := record.NewAuthToken()
	if err != nil {
		t.Fatal(err)
	}
	return token
}
