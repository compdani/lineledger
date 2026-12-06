package postingtest

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/compdani/lineledger/internal/auth"
)

func TestCompanySettingsRoutesRequireTwoFactorAfterMembership(t *testing.T) {
	env := newPersonalEnv(t)
	base := "/api/lineledger/companies/cedar-ridge-books"

	// A non-member learns nothing: uniform not-found before the step-up gate.
	outsider := saveJournalRouteRecord(t, env.app, "users", map[string]any{
		"name": "Outsider", "email": "outsider@example.test", "password": "Example!12345",
		"verified": true, "active": true,
	})
	for _, doc := range env.policy.Options().RequiredLegalDocs {
		saveJournalRouteRecord(t, env.app, "legal_acceptances", map[string]any{
			"user": outsider.Id, "document_key": doc.Key, "version": doc.Version,
			"accepted_at": time.Now().UTC(),
		})
	}
	outsiderToken, err := outsider.NewAuthToken()
	if err != nil {
		t.Fatal(err)
	}
	env.do(t, http.MethodGet, base+"/settings", "", outsiderToken, http.StatusNotFound)
	env.do(t, http.MethodGet, base+"/members", "", outsiderToken, http.StatusNotFound)

	// Every route of the page refuses a member whose step-up window has not
	// been passed. Writes are refused before their bodies are parsed.
	for _, request := range []struct {
		method, path, body string
	}{
		{http.MethodGet, base + "/settings", ""},
		{http.MethodPut, base + "/settings", `{"name":"Changed"}`},
		{http.MethodGet, base + "/members", ""},
		{http.MethodPut, base + "/members/anyone", `{"role":"admin"}`},
		{http.MethodGet, base + "/invitations", ""},
		{http.MethodPost, base + "/invitations", `{"email":"new@example.test","role":"admin"}`},
		{http.MethodGet, base + "/branding", ""},
		{http.MethodPut, base + "/branding", `{"brand_name":"Changed"}`},
		{http.MethodDelete, base + "/branding/logo/logo", ""},
		{http.MethodPost, base + "/branding/logo/logo", ""},
		{http.MethodDelete, base + "/members/anyone", ""},
		{http.MethodPost, base + "/invitations/anything/resend", ""},
		{http.MethodDelete, base + "/invitations/anything", ""},
		{http.MethodDelete, base, `{"name":"Cedar Ridge Books"}`},
	} {
		res := env.do(t, request.method, request.path, request.body, env.token, http.StatusForbidden)
		var payload map[string]any
		if err := json.Unmarshal(res.Body.Bytes(), &payload); err != nil || payload["code"] != "recent_auth_required" {
			t.Fatalf("%s %s step-up response = %s", request.method, request.path, res.Body)
		}
	}

	// After the fresh step-up the same reads pass.
	if err := auth.RecordStaffTwoFactorConfirmed(env.app, env.owner, env.token, time.Now()); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/settings", "/members", "/invitations", "/branding"} {
		env.do(t, http.MethodGet, base+path, "", env.token, http.StatusOK)
	}

	// The window expires: an old confirmation is not accepted again.
	expired := saveJournalRouteRecord(t, env.app, "users", map[string]any{
		"name": "Expired Owner", "email": "expired@example.test", "password": "Example!12345",
		"verified": true, "active": true,
	})
	for _, doc := range env.policy.Options().RequiredLegalDocs {
		saveJournalRouteRecord(t, env.app, "legal_acceptances", map[string]any{
			"user": expired.Id, "document_key": doc.Key, "version": doc.Version,
			"accepted_at": time.Now().UTC(),
		})
	}
	saveJournalRouteRecord(t, env.app, "company_members", map[string]any{
		"company": env.company.Id, "user": expired.Id, "role": string(auth.RoleOwner), "active": true,
	})
	expiredToken, err := expired.NewAuthToken()
	if err != nil {
		t.Fatal(err)
	}
	if err := auth.RecordStaffTwoFactorConfirmed(env.app, expired, expiredToken, time.Now().Add(-auth.TwoFactorConfirmWindow-time.Minute)); err != nil {
		t.Fatal(err)
	}
	env.do(t, http.MethodGet, base+"/settings", "", expiredToken, http.StatusForbidden)

	// An API key and MCP never use the staff settings route; neither can an
	// emailed code replace the password step-up for privileged staff commands.
	if _, err := auth.RequirePrivilegedStaff(env.app, env.token, time.Now()); err == nil {
		t.Fatal("a two-factor step-up satisfied the password-only privileged gate")
	}
}
