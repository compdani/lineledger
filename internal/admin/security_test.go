package admin_test

import (
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestAdminSecurityCrossTenantFiltersAndAnomalies(t *testing.T) {
	env := newEnv(t)
	beta := env.save("companies", map[string]any{
		"name": "Beta Co", "slug": "beta", "active": true, "currency_code": "USD",
		"timezone": "UTC", "fiscal_year_start_month": 1, "setup_completed_at": nowUTC(),
	})
	now := nowUTC()
	for _, row := range []struct {
		company  string
		event    string
		email    string
		ip       string
		recorded time.Time
	}{
		{env.company.Id, "login_failed", "alpha-user@example.com", "10.0.0.1", now},
		{beta.Id, "login_failed", "beta-user@example.com", "10.0.0.2", now},
	} {
		env.save("security_events", map[string]any{
			"recorded_at": row.recorded, "event": row.event, "company": row.company,
			"attempted_email": row.email, "ip_address": row.ip,
		})
	}
	for i := 0; i < 12; i++ {
		env.save("security_events", map[string]any{
			"recorded_at": now, "event": "login_failed", "company": beta.Id,
			"attempted_email": "attacker@example.com", "ip_address": "198.51.100.9",
		})
	}

	env.save("security_events", map[string]any{
		"recorded_at": now, "event": "login_lockout", "company": beta.Id,
		"attempted_email": "unexpected[link]", "ip_address": "198.51.100.10",
	})
	env.save("security_events", map[string]any{
		"recorded_at": now, "event": "company_member_role_changed", "company": beta.Id, "user": env.admin.Id,
		"metadata": map[string]string{"from_role": "custom", "to_role": "accountant",
			"target_user_id": env.owner.Id, "company_id": beta.Id},
	})

	payload := env.expect(http.MethodGet, "/api/lineledger/admin/security", "", env.adminTk, http.StatusOK)
	data := decode[adminSecurityJSON](t, payload)
	if !strings.Contains(string(payload), "alpha-user@example.com") || !strings.Contains(string(payload), "beta-user@example.com") {
		t.Fatalf("security log is not cross-tenant: %s", payload)
	}
	if data.Tiles["failed_logins_24h"] != 14 {
		t.Fatalf("failed-login tile = %d", data.Tiles["failed_logins_24h"])
	}
	if len(data.Anomalies) == 0 || !strings.Contains(strings.Join(data.Anomalies, "\n"), "198.51.100.9") {
		t.Fatalf("anomalies = %v", data.Anomalies)
	}

	for _, want := range []string{
		"Failed-login spike for attacker@example.com: 12 attempts from 1 IP address in window.",
		"Account lockout for unexpected?link? from 198.51.100.10.",
		"Privilege escalation: user " + env.owner.Id + " custom → accountant (company " + beta.Id + ").",
	} {
		if !slices.Contains(data.Anomalies, want) {
			t.Errorf("missing %q from anomalies %v", want, data.Anomalies)
		}
	}
	if !slices.Contains(data.Events, "api_key_rotated") || !slices.Contains(data.Events, "recovery_code_used") {
		t.Errorf("event options omit types without records: %v", data.Events)
	}

	payload = env.expect(http.MethodGet, "/api/lineledger/admin/security?event=login_lockout", "", env.adminTk, http.StatusOK)
	if strings.Contains(string(payload), "alpha-user@example.com") {
		t.Fatalf("event filter leaked a login_failed row: %s", payload)
	}
	payload = env.expect(http.MethodGet, "/api/lineledger/admin/security?company="+env.company.Id, "", env.adminTk, http.StatusOK)
	if strings.Contains(string(payload), "beta-user@example.com") {
		t.Fatalf("company filter leaked beta rows: %s", payload)
	}
	payload = env.expect(http.MethodGet, "/api/lineledger/admin/security?q=beta-user", "", env.adminTk, http.StatusOK)
	if !strings.Contains(string(payload), "beta-user@example.com") || strings.Contains(string(payload), "alpha-user@example.com") {
		t.Fatalf("search filter = %s", payload)
	}

	byActor := env.expect(http.MethodGet, "/api/lineledger/admin/security?event=company_member_role_changed&q="+env.admin.Email(), "", env.adminTk, http.StatusOK)
	if got := decode[adminSecurityJSON](t, byActor); len(got.Logs) != 0 {
		t.Fatalf("actor email unexpectedly matches an event with no attempted mailbox: %s", byActor)
	}

	// No token fingerprint or metadata is exposed by the page.
	if strings.Contains(string(payload), "token_fingerprint") || strings.Contains(string(payload), "metadata") {
		t.Fatalf("security page leaked metadata: %s", payload)
	}
}

type adminSecurityJSON struct {
	Tiles     map[string]int `json:"tiles"`
	Anomalies []string       `json:"anomalies"`
	Events    []string       `json:"events"`
	Logs      []struct {
		Event string `json:"event"`
	} `json:"logs"`
}
