package admin_test

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/compdani/lineledger/internal/admin"
	"github.com/compdani/lineledger/internal/apiv1"
)

// TestAdminRouteTableIsExhaustivelyRefused pins the complete admin surface. A
// new admin route changes the registered table and fails until it is listed
// here, and every listed route is exercised with every non-admin credential.
func TestAdminRouteTableIsExhaustivelyRefused(t *testing.T) {
	expected := []admin.RouteSpec{
		{Method: "GET", Path: "/api/lineledger/admin/dashboard"},
		{Method: "GET", Path: "/api/lineledger/admin/users"},
		{Method: "PUT", Path: "/api/lineledger/admin/users/{id}"},
		{Method: "POST", Path: "/api/lineledger/admin/users/{id}/site-admin"},
		{Method: "POST", Path: "/api/lineledger/admin/users/{id}/verify-email"},
		{Method: "POST", Path: "/api/lineledger/admin/users/{id}/resend-verification"},
		{Method: "POST", Path: "/api/lineledger/admin/users/{id}/password-reset"},
		{Method: "POST", Path: "/api/lineledger/admin/users/{id}/reset-two-factor"},
		{Method: "POST", Path: "/api/lineledger/admin/users/{id}/disable"},
		{Method: "POST", Path: "/api/lineledger/admin/users/{id}/enable"},
		{Method: "GET", Path: "/api/lineledger/admin/security"},
		{Method: "GET", Path: "/api/lineledger/admin/settings"},
		{Method: "PUT", Path: "/api/lineledger/admin/settings"},
		{Method: "GET", Path: "/api/lineledger/admin/mail"},
		{Method: "PUT", Path: "/api/lineledger/admin/mail"},
		{Method: "POST", Path: "/api/lineledger/admin/mail/test"},
		{Method: "DELETE", Path: "/api/lineledger/admin/mail"},
		{Method: "GET", Path: "/api/lineledger/admin/companies"},
		{Method: "GET", Path: "/api/lineledger/admin/companies/{id}"},
		{Method: "POST", Path: "/api/lineledger/admin/companies/{id}/delete"},
		{Method: "POST", Path: "/api/lineledger/admin/companies/{id}/restore"},
		{Method: "POST", Path: "/api/lineledger/admin/companies/{id}/purge"},
		{Method: "POST", Path: "/api/lineledger/admin/companies/{id}/wipe"},
		{Method: "POST", Path: "/api/lineledger/admin/companies/{id}/payroll-override"},
		{Method: "GET", Path: "/api/lineledger/admin/support"},
		{Method: "GET", Path: "/api/lineledger/admin/support/{id}"},
		{Method: "POST", Path: "/api/lineledger/admin/support/{id}/reply"},
		{Method: "POST", Path: "/api/lineledger/admin/support/{id}/resolve"},
	}
	actual := admin.RegisteredAdminRoutes()
	if !slices.Equal(actual, expected) {
		t.Fatalf("admin routes changed; list every new route in this test.\nactual: %v\nexpected: %v", actual, expected)
	}

	env := newEnv(t)
	staff, staffTk := env.staff("Sam Staff", "sam@example.test", false, true)
	env.acceptLegal(staff)

	unverified, unverifiedTk := env.staff("Una Verified", "unverified@example.test", true, false)
	_ = unverified
	disabled, disabledTk := env.staff("Dis Site Admin", "disabled-admin@example.test", true, true)
	disabled.Set("active", false)
	disabled.Set("disabled_at", time.Now().UTC())
	if err := env.app.Save(disabled); err != nil {
		t.Fatal(err)
	}

	manager, err := env.policy.ResolvePrincipal(env.app, env.owner)
	if err != nil {
		t.Fatal(err)
	}
	_, apiKey, err := apiv1.NewKeys(env.policy).Issue(env.app, manager, "acme", apiv1.KeyInput{Label: "admin probe", Abilities: []string{"*"}})
	if err != nil {
		t.Fatal(err)
	}
	portal := env.save("customer_portal_accounts", map[string]any{
		"name": "Portal Customer", "email": "portal@example.test", "active": true,
		"has_active_link": true, "verified": true, "password": "CorrectHorseBattery9!",
	})
	portalTk, err := portal.NewAuthToken()
	if err != nil {
		t.Fatal(err)
	}
	employee := env.save("employee_portal_accounts", map[string]any{
		"name": "Portal Employee", "email": "employee@example.test", "active": true,
		"has_active_link": true, "verified": true, "password": "CorrectHorseBattery9!",
	})
	employeeTk, err := employee.NewAuthToken()
	if err != nil {
		t.Fatal(err)
	}
	// A second site admin has no step-up confirmation: step-up is bound to the
	// token, not merely to the site-admin flag.
	_, noStepUpTk := env.staff("Nora NoStep", "nostep@example.test", true, true)

	credentials := []struct {
		name  string
		token string
		want  []int
	}{
		{"anonymous", "", []int{http.StatusUnauthorized}},
		{"staff", staffTk, []int{http.StatusNotFound}},
		{"company owner", env.ownerTk, []int{http.StatusNotFound}},
		{"api key", apiKey, []int{http.StatusUnauthorized, http.StatusForbidden}},
		{"oauth opaque token", "opaqueAccessToken.signature", []int{http.StatusUnauthorized, http.StatusForbidden}},
		{"customer portal", portalTk, []int{http.StatusUnauthorized, http.StatusForbidden}},
		{"employee portal", employeeTk, []int{http.StatusUnauthorized, http.StatusForbidden}},
		{"unverified site admin", unverifiedTk, []int{http.StatusUnauthorized, http.StatusForbidden}},
		{"disabled site admin", disabledTk, []int{http.StatusUnauthorized, http.StatusForbidden}},
	}

	for _, route := range actual {
		id := env.admin.Id
		if strings.Contains(route.Path, "/companies/") {
			id = env.company.Id
		}
		path := strings.ReplaceAll(route.Path, "{id}", id)
		body := "{}"
		if route.Method == http.MethodGet || route.Method == http.MethodDelete {
			body = ""
		}
		for _, credential := range credentials {
			t.Run(route.Method+" "+route.Path+" refuses "+credential.name, func(t *testing.T) {
				status, payload := env.do(route.Method, path, body, credential.token)
				if !slices.Contains(credential.want, status) {
					t.Fatalf("status = %d, want one of %v; body=%s", status, credential.want, payload)
				}
			})
		}
		t.Run(route.Method+" "+route.Path+" requires step-up", func(t *testing.T) {
			status, payload := env.do(route.Method, path, body, noStepUpTk)
			if status != http.StatusForbidden {
				t.Fatalf("status = %d, want 403; body=%s", status, payload)
			}
			var failure struct {
				Message string `json:"message"`
			}
			if err := json.Unmarshal(payload, &failure); err != nil || !strings.Contains(failure.Message, "Confirm your identity") {
				t.Fatalf("step-up response = %s", payload)
			}
		})
	}
}

// TestUnverifiedAndDisabledAdminAreRefusedFromTheSettingsEndpoint proves the
// two admin eligibility states against a normal request shape as well.
func TestUnverifiedAndDisabledAdminAreRefused(t *testing.T) {
	env := newEnv(t)
	unverified, unverifiedTk := env.staff("Una Verified", "una@example.test", true, false)
	env.stepUp(unverified, unverifiedTk)
	if status, _ := env.do(http.MethodGet, "/api/lineledger/admin/settings", "", unverifiedTk); status != http.StatusUnauthorized && status != http.StatusForbidden {
		t.Fatalf("unverified admin status = %d", status)
	}
	disabled, disabledTk := env.staff("Dis Admin", "dis@example.test", true, true)
	env.stepUp(disabled, disabledTk)
	disabled.Set("disabled_at", time.Now().UTC())
	disabled.Set("active", false)
	if err := env.app.Save(disabled); err != nil {
		t.Fatal(err)
	}
	if status, _ := env.do(http.MethodGet, "/api/lineledger/admin/settings", "", disabledTk); status != http.StatusUnauthorized && status != http.StatusForbidden {
		t.Fatalf("disabled admin status = %d", status)
	}
}
