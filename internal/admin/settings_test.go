package admin_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/compdani/lineledger/internal/auth"
)

type settingsJSON struct {
	Registrations bool     `json:"registrations_enabled"`
	Maintenance   bool     `json:"maintenance_mode"`
	Disabled      []string `json:"disabled_sections"`
}

func TestSiteAdminDoesNotReadATenantWithoutMembership(t *testing.T) {
	env := newEnv(t)
	outsider, token := env.staff("Otto Outsider", "otto@example.test", true, true)
	env.acceptLegal(outsider)
	env.stepUp(outsider, token)
	env.expect(http.MethodGet, "/api/lineledger/admin/companies", "", token, http.StatusOK)
	env.expect(http.MethodGet, "/api/lineledger/admin/companies/"+env.company.Id, "", token, http.StatusOK)
	env.expect(http.MethodGet, "/api/lineledger/companies/acme/dashboard", "", token, http.StatusNotFound)
}

func TestAdminSettingsSaveReloadAndKillSwitchEffect(t *testing.T) {
	env := newEnv(t)
	dashboardPayload := env.expect(http.MethodGet, "/api/lineledger/admin/dashboard", "", env.adminTk, http.StatusOK)
	dashboard := decode[struct {
		Users            int `json:"users"`
		SiteAdmins       int `json:"site_admins"`
		Companies        int `json:"companies"`
		DeletedCompanies int `json:"deleted_companies"`
	}](t, dashboardPayload)
	if dashboard.Users == 0 || dashboard.SiteAdmins == 0 || dashboard.Companies != 1 || dashboard.DeletedCompanies != 0 {
		t.Fatalf("dashboard = %+v", dashboard)
	}

	// Save through HTTP, reload through HTTP.
	env.expect(http.MethodPut, "/api/lineledger/admin/settings",
		`{"registrations_enabled":false,"maintenance_mode":true,"disabled_sections":["payroll","settings","bogus"]}`,
		env.adminTk, http.StatusOK)
	payload := env.expect(http.MethodGet, "/api/lineledger/admin/settings", "", env.adminTk, http.StatusOK)
	saved := decode[settingsJSON](t, payload)
	if saved.Registrations || !saved.Maintenance || len(saved.Disabled) != 1 || saved.Disabled[0] != "payroll" {
		t.Fatalf("saved settings = %+v", saved)
	}
	if enabled, err := auth.RegistrationsEnabled(env.app); err != nil || enabled {
		t.Fatalf("registration switch was not persisted closed: enabled=%v err=%v", enabled, err)
	}

	// Maintenance mode blocks a normal staff member over HTTP and admits a site
	// admin, exactly like Laravel.
	env.expect(http.MethodGet, "/api/lineledger/companies/acme/dashboard", "", env.ownerTk, http.StatusServiceUnavailable)
	env.expect(http.MethodGet, "/api/lineledger/companies/acme/dashboard", "", env.adminTk, http.StatusOK)

	// A disabled section disappears from the tenant navigation served over HTTP.
	env.expect(http.MethodPut, "/api/lineledger/admin/settings",
		`{"registrations_enabled":false,"maintenance_mode":false,"disabled_sections":["payroll"]}`,
		env.adminTk, http.StatusOK)
	navigation := env.expect(http.MethodGet, "/api/lineledger/companies/acme/navigation", "", env.ownerTk, http.StatusOK)
	if strings.Contains(string(navigation), `"key":"payroll"`) {
		t.Fatalf("disabled payroll section is still in navigation: %s", navigation)
	}

	// The settings change is audited with the actor and never stores a secret.
	if env.count("security_events", "event = 'site_settings_updated'") != 2 {
		t.Fatal("site settings changes were not audited")
	}
	var metadata string
	_ = env.app.DB().NewQuery("SELECT metadata FROM security_events WHERE event = 'site_settings_updated' ORDER BY recorded_at DESC LIMIT 1").Row(&metadata)
	if metadata == "" || !strings.Contains(metadata, env.admin.Email()) {
		t.Fatalf("settings audit metadata = %q", metadata)
	}
}
