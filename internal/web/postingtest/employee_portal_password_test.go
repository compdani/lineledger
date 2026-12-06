package postingtest

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/security"

	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/ledger"
	"github.com/compdani/lineledger/internal/web"
)

// The employee portal password is per company enrollment. These tests drive the
// real HTTP mux through a live httptest server, so routing, JSON decoding,
// authorization, bcrypt work and rate limiting all run as in production.

const (
	portalPasswordGood      = "Employee-Pass-1!"
	portalPasswordOther     = "Other-Company-Pass-2!"
	portalPasswordGeneric   = `{"message":"These credentials do not match our records."}`
	portalPasswordCompany   = "portal-co"
	portalPasswordOtherName = "other-co"
)

type passwordPortalEnv struct {
	*employeePortalEnv
	server       *httptest.Server
	aliceAccount *core.Record
}

func newPasswordPortalEnv(t *testing.T) *passwordPortalEnv {
	t.Helper()
	env := newEmployeePortalEnv(t)

	settings := env.app.Settings()
	settings.TrustedProxy.Headers = []string{"X-Forwarded-For"}
	if err := env.app.Save(settings); err != nil {
		t.Fatalf("trust forwarded IP header: %v", err)
	}

	// The same mailbox is enrolled as an employee at the second company, so a
	// password session from one company has a live link it could try to use.
	aliceOther := saveJournalRouteRecord(t, env.app, "contacts", map[string]any{
		"company": env.otherCompany.Id, "public_id": 604, "display_name": "Alice Employee",
		"email": "alice@emp.test", "is_employee": true, "is_active": true,
	})
	saveJournalRouteRecord(t, env.app, "employee_payroll_profiles", map[string]any{
		"company": env.otherCompany.Id, "contact": aliceOther.Id, "public_id": 7604,
		"pay_frequency": "biweekly", "pay_type": "salary", "is_active": true,
	})
	if _, err := auth.EnrollPortalContact(env.app, auth.EnrollPortalContactInput{
		Audience:    auth.AudienceEmployee,
		CompanyID:   env.otherCompany.Id,
		ContactRef:  "604",
		Email:       "alice@emp.test",
		DisplayName: "Alice Employee",
		EnrolledBy:  env.staff.Id,
	}); err != nil {
		t.Fatalf("enroll alice at second company: %v", err)
	}

	account, err := env.app.FindFirstRecordByFilter(
		auth.CollectionEmployeePortal, "email = {:email}",
		dbx.Params{"email": "alice@emp.test"})
	if err != nil {
		t.Fatalf("find alice portal account: %v", err)
	}

	server := httptest.NewServer(env.mux)
	t.Cleanup(server.Close)

	return &passwordPortalEnv{employeePortalEnv: env, server: server, aliceAccount: account}
}

func (env *passwordPortalEnv) base(company string) string {
	return web.APIPrefix + "/portal/employee/" + company
}

func (env *passwordPortalEnv) do(t *testing.T, method, path, body, token, ip string) (int, []byte) {
	t.Helper()
	req, err := http.NewRequest(method, env.server.URL+path, bytes.NewBufferString(body))
	if err != nil {
		t.Fatal(err)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if ip != "" {
		req.Header.Set("X-Forwarded-For", ip)
	}
	res, err := env.server.Client().Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer res.Body.Close()
	var buf bytes.Buffer
	if _, err := buf.ReadFrom(res.Body); err != nil {
		t.Fatal(err)
	}
	return res.StatusCode, buf.Bytes()
}

func (env *passwordPortalEnv) login(t *testing.T, company, email, password, ip string) (int, []byte, map[string]any) {
	t.Helper()
	payload, _ := json.Marshal(map[string]string{"email": email, "password": password})
	status, body := env.do(t, http.MethodPost, env.base(company)+"/password-sign-in", string(payload), "", ip)
	out := map[string]any{}
	_ = json.Unmarshal(body, &out)
	return status, body, out
}

// statusOnly is the goroutine-safe form of login for the concurrency test: it
// never calls testing.T methods from a non-test goroutine.
func (env *passwordPortalEnv) statusOnly(path, body, ip string) int {
	req, err := http.NewRequest(http.MethodPost, env.server.URL+path, bytes.NewBufferString(body))
	if err != nil {
		return -1
	}
	req.Header.Set("Content-Type", "application/json")
	if ip != "" {
		req.Header.Set("X-Forwarded-For", ip)
	}
	res, err := env.server.Client().Do(req)
	if err != nil {
		return -1
	}
	_ = res.Body.Close()
	return res.StatusCode
}

func (env *passwordPortalEnv) setPassword(t *testing.T, company, token, current, next, ip string) (int, []byte, map[string]any) {
	t.Helper()
	payload, _ := json.Marshal(map[string]string{
		"current_password":      current,
		"password":              next,
		"password_confirmation": next,
	})
	status, body := env.do(t, http.MethodPut, env.base(company)+"/password", string(payload), token, ip)
	out := map[string]any{}
	_ = json.Unmarshal(body, &out)
	return status, body, out
}

func (env *passwordPortalEnv) mustSetInitialPassword(t *testing.T, company, token string) string {
	t.Helper()
	status, body, out := env.setPassword(t, company, token, "", portalPasswordGood, "10.10.10.1")
	if status != http.StatusOK {
		t.Fatalf("first password set: status=%d body=%s", status, body)
	}
	next, _ := out["token"].(string)
	if next == "" || out["has_password"] != true {
		t.Fatalf("first password set response = %s", body)
	}
	return next
}

func nativePortalToken(t *testing.T, account *core.Record) string {
	t.Helper()
	token, err := account.NewAuthToken()
	if err != nil {
		t.Fatal(err)
	}
	return token
}

// freshNativeToken reloads the account because a password change rotates its
// token key, which invalidates a previously loaded record.
func (env *passwordPortalEnv) freshNativeToken(t *testing.T) string {
	t.Helper()
	account, err := env.app.FindRecordById(auth.CollectionEmployeePortal, env.aliceAccount.Id)
	if err != nil {
		t.Fatal(err)
	}
	return nativePortalToken(t, account)
}

func portalLinkHash(t *testing.T, app core.App, companyID, contactRef string) string {
	t.Helper()
	link, err := app.FindFirstRecordByFilter(
		auth.CollectionPortalContactLinks,
		"audience = {:audience} && company = {:company} && contact_ref = {:contact} && status = {:status}",
		dbx.Params{
			"audience": string(auth.AudienceEmployee),
			"company":  companyID,
			"contact":  contactRef,
			"status":   auth.PortalLinkActive,
		})
	if err != nil {
		t.Fatalf("find portal link: %v", err)
	}
	return link.GetString(auth.PortalPasswordHashField)
}

func securityEventsFor(t *testing.T, app core.App, event string) []*core.Record {
	t.Helper()
	records, err := app.FindRecordsByFilter(
		auth.CollectionSecurityEvents, "event = {:event}", "-created", 0, 0,
		dbx.Params{"event": event})
	if err != nil {
		t.Fatalf("list security events: %v", err)
	}
	return records
}

func TestEmployeePortalPasswordIsPerCompanyAndCompanyBound(t *testing.T) {
	env := newPasswordPortalEnv(t)

	firstToken := env.mustSetInitialPassword(t, portalPasswordCompany, env.aliceToken)
	hash := portalLinkHash(t, env.app, env.company.Id, "601")
	if !strings.HasPrefix(hash, "$2") {
		t.Fatalf("stored hash is not bcrypt: %q", hash)
	}
	link, err := env.app.FindFirstRecordByFilter(
		auth.CollectionPortalContactLinks,
		"audience = {:audience} && company = {:company} && contact_ref = {:contact} && status = {:status}",
		dbx.Params{
			"audience": string(auth.AudienceEmployee),
			"company":  env.company.Id,
			"contact":  "601",
			"status":   auth.PortalLinkActive,
		})
	if err != nil {
		t.Fatal(err)
	}
	serialized, err := json.Marshal(link)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(serialized), "portal_password_hash") || strings.Contains(string(serialized), hash) {
		t.Fatalf("portal link serialization leaked the password hash: %s", serialized)
	}
	status, infoBody := env.do(t, http.MethodGet, env.base(portalPasswordCompany)+"/info", "", firstToken, "")
	if status != http.StatusOK || !strings.Contains(string(infoBody), `"has_password":true`) ||
		strings.Contains(string(infoBody), hash) || strings.Contains(string(infoBody), "portal_password") {
		t.Fatalf("info response: status=%d body=%s", status, infoBody)
	}
	if hash := portalLinkHash(t, env.app, env.otherCompany.Id, "604"); hash != "" {
		t.Fatalf("second company link started with a password: %q", hash)
	}

	// Setting the password signed out the emailed-code session it was set from.
	if status, body := env.do(t, http.MethodGet, env.base(portalPasswordCompany), "", env.aliceToken, ""); status != http.StatusUnauthorized {
		t.Fatalf("old emailed-code token: status=%d body=%s", status, body)
	}
	if status, body := env.do(t, http.MethodGet, env.base(portalPasswordCompany), "", firstToken, ""); status != http.StatusOK {
		t.Fatalf("returned session: status=%d body=%s", status, body)
	}

	// Case-insensitive mailbox, exact password.
	status, body, login := env.login(t, portalPasswordCompany, "ALICE@EMP.TEST", portalPasswordGood, "10.10.10.2")
	if status != http.StatusOK {
		t.Fatalf("password sign-in: status=%d body=%s", status, body)
	}
	passwordToken, _ := login["token"].(string)
	if passwordToken == "" {
		t.Fatalf("password sign-in response = %s", body)
	}
	if strings.Contains(string(body), "portal_password") || strings.Contains(string(body), "$2") {
		t.Fatalf("sign-in leaked a password field: %s", body)
	}

	// The same account has an active employee link at the second company; the
	// company-bound password session still cannot read it.
	if status, body := env.do(t, http.MethodGet, env.base(portalPasswordOtherName), "", passwordToken, ""); status != http.StatusNotFound {
		t.Fatalf("password session crossed companies: status=%d body=%s", status, body)
	}
	// The session bootstrap projection is bound too: only the issuing company is
	// listed for a password session. (The postingtest harness mounts the data
	// routes, not the access-policy /me route, so exercise the same projection
	// through the access service.)
	policy := access.New()
	sessionAccount, err := env.app.FindRecordById(auth.CollectionEmployeePortal, env.aliceAccount.Id)
	if err != nil {
		t.Fatal(err)
	}
	principal, err := policy.ResolvePrincipal(env.app, sessionAccount)
	if err != nil {
		t.Fatal(err)
	}
	principal.PasswordSessionCompanyID = env.company.Id
	companies, err := policy.AllowedCompanies(env.app, principal)
	if err != nil {
		t.Fatal(err)
	}
	if len(companies) != 1 || companies[0].Slug != portalPasswordCompany {
		t.Fatalf("password session companies = %#v", companies)
	}

	// An emailed-code session (a plain native token with no password claim) can
	// still open both companies, exactly as before.
	codeToken := env.freshNativeToken(t)
	if status, body := env.do(t, http.MethodGet, env.base(portalPasswordOtherName), "", codeToken, ""); status != http.StatusOK {
		t.Fatalf("emailed-code session at second company: status=%d body=%s", status, body)
	}

	// The second company enrollment has no password, so the first company's
	// password is refused there.
	if status, body, _ := env.login(t, portalPasswordOtherName, "alice@emp.test", portalPasswordGood, "10.10.10.3"); status != http.StatusUnauthorized || string(body) != portalPasswordGeneric {
		t.Fatalf("cross-company password sign-in: status=%d body=%s", status, body)
	}

	// Set a different password at the second company and prove its session is
	// bound back to the second company.
	otherToken := env.freshNativeToken(t)
	status, body, set := env.setPassword(t, portalPasswordOtherName, otherToken, "", portalPasswordOther, "10.10.10.4")
	if status != http.StatusOK {
		t.Fatalf("second company first set: status=%d body=%s", status, body)
	}
	otherSession, _ := set["token"].(string)
	status, body, _ = env.login(t, portalPasswordOtherName, "alice@emp.test", portalPasswordOther, "10.10.10.5")
	if status != http.StatusOK {
		t.Fatalf("second company sign-in: status=%d body=%s", status, body)
	}
	if status, body := env.do(t, http.MethodGet, env.base(portalPasswordCompany), "", otherSession, ""); status != http.StatusNotFound {
		t.Fatalf("second company password session crossed companies: status=%d body=%s", status, body)
	}

	// Both company passwords remain independent.
	if status, body, _ := env.login(t, portalPasswordCompany, "alice@emp.test", portalPasswordGood, "10.10.10.6"); status != http.StatusOK {
		t.Fatalf("first company password stopped working: status=%d body=%s", status, body)
	}
	if status, body, _ := env.login(t, portalPasswordCompany, "alice@emp.test", portalPasswordOther, "10.10.10.7"); status != http.StatusUnauthorized {
		t.Fatalf("second company password was accepted at first: status=%d body=%s", status, body)
	}
}

func TestEmployeePortalPasswordRefusalsAreIdentical(t *testing.T) {
	env := newPasswordPortalEnv(t)
	env.mustSetInitialPassword(t, portalPasswordCompany, env.aliceToken)

	// An eligible employee who never set a password.
	noPassword := saveJournalRouteRecord(t, env.app, "contacts", map[string]any{
		"company": env.company.Id, "public_id": 605, "display_name": "No Password",
		"email": "nopass@emp.test", "is_employee": true, "is_active": true,
	})
	saveJournalRouteRecord(t, env.app, "employee_payroll_profiles", map[string]any{
		"company": env.company.Id, "contact": noPassword.Id, "public_id": 7605,
		"pay_frequency": "biweekly", "pay_type": "salary", "is_active": true,
	})
	enrollPortalToken(t, env.app, auth.AudienceEmployee, env.company.Id, "605", "nopass@emp.test", "No Password", env.staff.Id)

	// An employee with a password whose account is later deactivated.
	inactive := saveJournalRouteRecord(t, env.app, "contacts", map[string]any{
		"company": env.company.Id, "public_id": 606, "display_name": "Inactive Employee",
		"email": "inactive@emp.test", "is_employee": true, "is_active": true,
	})
	saveJournalRouteRecord(t, env.app, "employee_payroll_profiles", map[string]any{
		"company": env.company.Id, "contact": inactive.Id, "public_id": 7606,
		"pay_frequency": "biweekly", "pay_type": "salary", "is_active": true,
	})
	inactiveToken := enrollPortalToken(t, env.app, auth.AudienceEmployee, env.company.Id, "606", "inactive@emp.test", "Inactive Employee", env.staff.Id)
	env.mustSetInitialPassword(t, portalPasswordCompany, inactiveToken)
	inactive.Set("is_active", false)
	if err := env.app.Save(inactive); err != nil {
		t.Fatal(err)
	}

	// A customer-only contact has no employee portal access.
	saveJournalRouteRecord(t, env.app, "contacts", map[string]any{
		"company": env.company.Id, "public_id": 607, "display_name": "Customer Only",
		"email": "customer@emp.test", "is_customer": true, "is_active": true,
	})

	// An employee of the other company is not an employee of this one.
	if status, body, _ := env.login(t, portalPasswordCompany, "carol@other.test", "whatever-123", "10.20.0.9"); status != http.StatusUnauthorized || string(body) != portalPasswordGeneric {
		t.Fatalf("other company employee: status=%d body=%s", status, body)
	}

	for index, attempt := range []struct {
		email    string
		password string
	}{
		{"alice@emp.test", "wrong-password"},
		{"stranger@nowhere.test", "whatever-123"},
		{"nopass@emp.test", "whatever-123"},
		{"inactive@emp.test", portalPasswordGood},
		{"customer@emp.test", "whatever-123"},
	} {
		ip := fmt.Sprintf("10.20.0.%d", index+1)
		status, body, _ := env.login(t, portalPasswordCompany, attempt.email, attempt.password, ip)
		if status != http.StatusUnauthorized || string(body) != portalPasswordGeneric {
			t.Fatalf("attempt %s: status=%d body=%s", attempt.email, status, body)
		}
	}

	// A missing password is a form error, not a credential response.
	status, body := env.do(t, http.MethodPost, env.base(portalPasswordCompany)+"/password-sign-in",
		`{"email":"alice@emp.test"}`, "", "10.20.1.1")
	var validation map[string]any
	_ = json.Unmarshal(body, &validation)
	if status != http.StatusUnprocessableEntity || validation["errors"] == nil {
		t.Fatalf("missing password: status=%d body=%s", status, body)
	}

	// An inactive company refuses with the same credential response even though
	// the mailbox, contact, payroll profile and link are otherwise live.
	status, body, set := env.setPassword(t, portalPasswordOtherName, env.freshNativeToken(t), "", portalPasswordOther, "10.20.1.2")
	if status != http.StatusOK {
		t.Fatalf("second company first set: status=%d body=%s", status, body)
	}
	_ = set
	company, err := env.app.FindRecordById(auth.CollectionCompanies, env.otherCompany.Id)
	if err != nil {
		t.Fatal(err)
	}
	company.Set("active", false)
	if err := env.app.Save(company); err != nil {
		t.Fatal(err)
	}
	if status, body, _ := env.login(t, portalPasswordOtherName, "alice@emp.test", portalPasswordOther, "10.20.1.3"); status != http.StatusUnauthorized || string(body) != portalPasswordGeneric {
		t.Fatalf("inactive company: status=%d body=%s", status, body)
	}

	// The refusals are recorded like other portal sign-ins, never with a secret.
	for _, event := range securityEventsFor(t, env.app, auth.EventPortalLoginDenied) {
		var metadata map[string]any
		if err := event.UnmarshalJSONField("metadata", &metadata); err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(metadata)
		if strings.Contains(string(raw), portalPasswordGood) || strings.Contains(string(raw), portalPasswordOther) || strings.Contains(string(raw), "$2") {
			t.Fatalf("failure event leaked a secret: %s", raw)
		}
	}
}

func TestEmployeePortalPasswordChangeRulesAndSessions(t *testing.T) {
	env := newPasswordPortalEnv(t)
	firstToken := env.mustSetInitialPassword(t, portalPasswordCompany, env.aliceToken)

	// First-time setup records the contact and the first-time flag, never the
	// password or its hash.
	events := securityEventsFor(t, env.app, auth.EventEmployeePortalPasswordChanged)
	if len(events) != 1 {
		t.Fatalf("password events = %d, want 1", len(events))
	}
	var firstMetadata map[string]any
	if err := events[0].UnmarshalJSONField("metadata", &firstMetadata); err != nil {
		t.Fatal(err)
	}
	metadata, _ := json.Marshal(firstMetadata)
	if !strings.Contains(string(metadata), `"contact_id":"601"`) ||
		!strings.Contains(string(metadata), `"first_time_setup":true`) ||
		strings.Contains(string(metadata), "$2") {
		t.Fatalf("first-time event metadata = %s", metadata)
	}

	// Changing it needs the current password.
	status, body, _ := env.setPassword(t, portalPasswordCompany, firstToken, "", "Employee-Pass-2!", "10.30.0.1")
	if status != http.StatusUnprocessableEntity || !strings.Contains(string(body), "The current password field is required.") {
		t.Fatalf("change without current: status=%d body=%s", status, body)
	}

	status, body, _ = env.setPassword(t, portalPasswordCompany, firstToken, "not-the-password", "Employee-Pass-2!", "10.30.0.2")
	if status != http.StatusUnprocessableEntity || !strings.Contains(string(body), "The provided password does not match your current password.") {
		t.Fatalf("change with wrong current: status=%d body=%s", status, body)
	}

	// The old password still works: a wrong current password changed nothing.
	if status, body, _ := env.login(t, portalPasswordCompany, "alice@emp.test", portalPasswordGood, "10.30.0.3"); status != http.StatusOK {
		t.Fatalf("old password after refused change: status=%d body=%s", status, body)
	}

	// Confirmation, policy and bcrypt's 72-byte limit are enforced.
	for index, attempt := range []struct {
		current string
		next    string
		want    string
	}{
		{portalPasswordGood, "short", "Use at least 12 characters"},
		{portalPasswordGood, strings.Repeat("A", 71) + "a1!", "at most 72 bytes"},
	} {
		status, body, _ := env.setPassword(t, portalPasswordCompany, firstToken, attempt.current, attempt.next, fmt.Sprintf("10.30.1.%d", index+1))
		if status != http.StatusUnprocessableEntity || !strings.Contains(string(body), attempt.want) {
			t.Fatalf("invalid new password %q: status=%d body=%s", attempt.want, status, body)
		}
	}

	payload, _ := json.Marshal(map[string]string{
		"current_password":      portalPasswordGood,
		"password":              "Employee-Pass-2!",
		"password_confirmation": "Employee-Pass-3!",
	})
	status, body = env.do(t, http.MethodPut, env.base(portalPasswordCompany)+"/password", string(payload), firstToken, "10.30.1.9")
	if status != http.StatusUnprocessableEntity || !strings.Contains(string(body), "The password field confirmation does not match.") {
		t.Fatalf("confirmation mismatch: status=%d body=%s", status, body)
	}

	// A correct change signs out the old sessions and returns a working one.
	status, body, changed := env.setPassword(t, portalPasswordCompany, firstToken, portalPasswordGood, "Employee-Pass-2!", "10.30.2.1")
	if status != http.StatusOK {
		t.Fatalf("change: status=%d body=%s", status, body)
	}
	newToken, _ := changed["token"].(string)
	if newToken == "" {
		t.Fatalf("change response = %s", body)
	}
	if status, body := env.do(t, http.MethodGet, env.base(portalPasswordCompany), "", firstToken, ""); status != http.StatusUnauthorized {
		t.Fatalf("old session after change: status=%d body=%s", status, body)
	}
	if status, body := env.do(t, http.MethodGet, env.base(portalPasswordCompany), "", newToken, ""); status != http.StatusOK {
		t.Fatalf("returned session after change: status=%d body=%s", status, body)
	}
	if status, body, _ := env.login(t, portalPasswordCompany, "alice@emp.test", portalPasswordGood, "10.30.2.2"); status != http.StatusUnauthorized {
		t.Fatalf("old password after change: status=%d body=%s", status, body)
	}
	if status, body, _ := env.login(t, portalPasswordCompany, "alice@emp.test", "Employee-Pass-2!", "10.30.2.3"); status != http.StatusOK {
		t.Fatalf("new password after change: status=%d body=%s", status, body)
	}

	events = securityEventsFor(t, env.app, auth.EventEmployeePortalPasswordChanged)
	if len(events) != 2 {
		t.Fatalf("password events after change = %d, want 2", len(events))
	}
	last := events[0]
	var lastMetadata map[string]any
	if err := last.UnmarshalJSONField("metadata", &lastMetadata); err != nil {
		t.Fatal(err)
	}
	metadata, _ = json.Marshal(lastMetadata)
	if !strings.Contains(string(metadata), `"first_time_setup":false`) ||
		!strings.Contains(string(metadata), `"contact_id":"601"`) ||
		strings.Contains(string(metadata), "$2") {
		t.Fatalf("change event metadata = %s", metadata)
	}

	// A signed-in emailed-code session cannot skip the current password.
	codeToken := env.freshNativeToken(t)
	status, body, _ = env.setPassword(t, portalPasswordCompany, codeToken, "", "Employee-Pass-9!", "10.30.2.4")
	if status != http.StatusUnprocessableEntity || !strings.Contains(string(body), "The current password field is required.") {
		t.Fatalf("code session skipped current password: status=%d body=%s", status, body)
	}
}

func TestEmployeePortalPasswordAttemptLimitIsAtomic(t *testing.T) {
	env := newPasswordPortalEnv(t)
	env.mustSetInitialPassword(t, portalPasswordCompany, env.aliceToken)

	const ip = "10.40.0.1"
	for i := 0; i < 5; i++ {
		if status, body, _ := env.login(t, portalPasswordCompany, "alice@emp.test", fmt.Sprintf("wrong-%d", i), ip); status != http.StatusUnauthorized {
			t.Fatalf("wrong attempt %d: status=%d body=%s", i+1, status, body)
		}
	}
	status, body, _ := env.login(t, portalPasswordCompany, "alice@emp.test", portalPasswordGood, ip)
	if status != http.StatusTooManyRequests || !strings.Contains(string(body), "Too many attempts") {
		t.Fatalf("sixth attempt with the right password: status=%d body=%s", status, body)
	}

	// A different mailbox has its own budget.
	if status, body, _ := env.login(t, portalPasswordCompany, "bob@emp.test", "whatever-123", ip); status != http.StatusUnauthorized {
		t.Fatalf("different mailbox: status=%d body=%s", status, body)
	}
	// A different client address has its own budget.
	if status, body, _ := env.login(t, portalPasswordCompany, "alice@emp.test", "wrong-again", "10.40.0.2"); status != http.StatusUnauthorized {
		t.Fatalf("different IP: status=%d body=%s", status, body)
	}

	// A successful sign-in clears the budget.
	const clearIP = "10.40.1.1"
	for i := 0; i < 4; i++ {
		if status, _, _ := env.login(t, portalPasswordCompany, "alice@emp.test", fmt.Sprintf("bad-%d", i), clearIP); status != http.StatusUnauthorized {
			t.Fatalf("pre-clear attempt %d was not 401", i+1)
		}
	}
	if status, body, _ := env.login(t, portalPasswordCompany, "alice@emp.test", portalPasswordGood, clearIP); status != http.StatusOK {
		t.Fatalf("successful attempt before budget exhausted: status=%d body=%s", status, body)
	}
	for i := 0; i < 5; i++ {
		if status, _, _ := env.login(t, portalPasswordCompany, "alice@emp.test", fmt.Sprintf("after-%d", i), clearIP); status != http.StatusUnauthorized {
			t.Fatalf("post-clear attempt %d was throttled too early", i+1)
		}
	}

	// Unknown addresses are counted too.
	const unknownIP = "10.40.2.1"
	for i := 0; i < 5; i++ {
		if status, _, _ := env.login(t, portalPasswordCompany, "nobody@nowhere.test", "whatever", unknownIP); status != http.StatusUnauthorized {
			t.Fatalf("unknown attempt %d was not 401", i+1)
		}
	}
	if status, body, _ := env.login(t, portalPasswordCompany, "nobody@nowhere.test", "whatever", unknownIP); status != http.StatusTooManyRequests {
		t.Fatalf("unknown address sixth attempt: status=%d body=%s", status, body)
	}

	// The change form shares the same five-per-fifteen-minute budget, keyed to
	// the signed-in mailbox and client address.
	const changeIP = "10.40.3.1"
	token := env.mustSetInitialPassword(t, portalPasswordOtherName, env.freshNativeToken(t))
	for i := 0; i < 5; i++ {
		status, body, _ := env.setPassword(t, portalPasswordOtherName, token, "wrong-current", "Employee-Pass-8!", changeIP)
		if status != http.StatusUnprocessableEntity {
			t.Fatalf("change attempt %d: status=%d body=%s", i+1, status, body)
		}
	}
	if status, body, _ := env.setPassword(t, portalPasswordOtherName, token, portalPasswordOther, "Employee-Pass-8!", changeIP); status != http.StatusTooManyRequests {
		t.Fatalf("sixth change attempt: status=%d body=%s", status, body)
	}
}

func TestEmployeePortalPasswordAttemptLimitConcurrent(t *testing.T) {
	env := newPasswordPortalEnv(t)
	env.mustSetInitialPassword(t, portalPasswordCompany, env.aliceToken)

	const (
		attempts = 20
		ip       = "10.50.0.1"
	)
	var (
		wg        sync.WaitGroup
		mu        sync.Mutex
		unauth    int
		throttled int
		other     []int
	)
	for i := 0; i < attempts; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			payload, _ := json.Marshal(map[string]string{
				"email": "alice@emp.test", "password": fmt.Sprintf("guess-%d", i),
			})
			status := env.statusOnly(env.base(portalPasswordCompany)+"/password-sign-in", string(payload), ip)
			mu.Lock()
			defer mu.Unlock()
			switch status {
			case http.StatusUnauthorized:
				unauth++
			case http.StatusTooManyRequests:
				throttled++
			default:
				other = append(other, status)
			}
		}(i)
	}
	wg.Wait()

	if len(other) > 0 || unauth > auth.PortalPasswordAttemptLimit || throttled < attempts-auth.PortalPasswordAttemptLimit {
		t.Fatalf("concurrent attempts: 401=%d 429=%d other=%v", unauth, throttled, other)
	}

	// Only the five admitted attempts may have reached the credential hash and
	// recorded a refusal. If the counter moved after the hash, all twenty would.
	denied := 0
	for _, event := range securityEventsFor(t, env.app, auth.EventPortalLoginDenied) {
		if event.GetString("attempted_email") == "alice@emp.test" {
			denied++
		}
	}
	if denied > auth.PortalPasswordAttemptLimit {
		t.Fatalf("refusal events = %d, want at most %d", denied, auth.PortalPasswordAttemptLimit)
	}
}

func TestEmployeePortalPasswordStopsOnLifecycleChanges(t *testing.T) {
	env := newPasswordPortalEnv(t)
	env.mustSetInitialPassword(t, portalPasswordCompany, env.aliceToken)

	alice, err := env.app.FindRecordById(access.CollectionContacts, env.alice.Id)
	if err != nil {
		t.Fatal(err)
	}

	// Deactivation and loss of the employee role both stop the password.
	alice.Set("is_active", false)
	if err := env.app.Save(alice); err != nil {
		t.Fatal(err)
	}
	if status, body, _ := env.login(t, portalPasswordCompany, "alice@emp.test", portalPasswordGood, "10.60.0.1"); status != http.StatusUnauthorized {
		t.Fatalf("inactive employee: status=%d body=%s", status, body)
	}
	alice.Set("is_active", true)
	alice.Set("is_employee", false)
	if err := env.app.Save(alice); err != nil {
		t.Fatal(err)
	}
	if status, body, _ := env.login(t, portalPasswordCompany, "alice@emp.test", portalPasswordGood, "10.60.0.2"); status != http.StatusUnauthorized {
		t.Fatalf("employee role removed: status=%d body=%s", status, body)
	}
	alice.Set("is_employee", true)
	if err := env.app.Save(alice); err != nil {
		t.Fatal(err)
	}
	if status, body, _ := env.login(t, portalPasswordCompany, "alice@emp.test", portalPasswordGood, "10.60.0.3"); status != http.StatusOK {
		t.Fatalf("reactivated employee: status=%d body=%s", status, body)
	}

	// A re-emailed contact no longer matches its old mailbox.
	alice.Set("email", "alice.new@emp.test")
	if err := env.app.Save(alice); err != nil {
		t.Fatal(err)
	}
	if status, body, _ := env.login(t, portalPasswordCompany, "alice@emp.test", portalPasswordGood, "10.60.0.4"); status != http.StatusUnauthorized {
		t.Fatalf("old mailbox after re-email: status=%d body=%s", status, body)
	}
	if status, body, _ := env.login(t, portalPasswordCompany, "alice.new@emp.test", portalPasswordGood, "10.60.0.5"); status != http.StatusUnauthorized {
		t.Fatalf("new mailbox before re-enrolment: status=%d body=%s", status, body)
	}

	// Re-enrolling the same contact under a different mailbox revokes the old
	// link and starts the new one without a password.
	if _, err := auth.EnrollPortalContact(env.app, auth.EnrollPortalContactInput{
		Audience:    auth.AudienceEmployee,
		CompanyID:   env.company.Id,
		ContactRef:  "601",
		Email:       "alice.new@emp.test",
		DisplayName: "Alice Employee",
		EnrolledBy:  env.staff.Id,
	}); err != nil {
		t.Fatalf("re-enroll alice: %v", err)
	}
	newAccount, err := env.app.FindFirstRecordByFilter(
		auth.CollectionEmployeePortal, "email = {:email}",
		dbx.Params{"email": "alice.new@emp.test"})
	if err != nil {
		t.Fatalf("find re-enrolled account: %v", err)
	}
	// Mark the new mailbox verified, as a completed emailed-code sign-in would.
	// The only remaining reason the old password fails is that the new
	// enrollment started without one.
	newAccount.SetVerified(true)
	if err := env.app.Save(newAccount); err != nil {
		t.Fatal(err)
	}
	if status, body, _ := env.login(t, portalPasswordCompany, "alice.new@emp.test", portalPasswordGood, "10.60.0.6"); status != http.StatusUnauthorized {
		t.Fatalf("re-enrolled mailbox kept old password: status=%d body=%s", status, body)
	}
	if hash := portalLinkHash(t, env.app, env.company.Id, "601"); hash != "" {
		t.Fatalf("re-enrolled link started with a password: %q", hash)
	}
	// Set a password on the re-enrolled mailbox, then revoke portal access.
	env.mustSetInitialPassword(t, portalPasswordCompany, nativePortalToken(t, newAccount))
	if status, body, _ := env.login(t, portalPasswordCompany, "alice.new@emp.test", portalPasswordGood, "10.60.0.7"); status != http.StatusOK {
		t.Fatalf("re-enrolled password sign-in: status=%d body=%s", status, body)
	}

	// Revoking portal access stops the password immediately.
	if err := auth.RevokePortalContactLink(env.app, auth.AudienceEmployee, env.company.Id, "601", env.staff.Id, "staff_revoked"); err != nil {
		t.Fatal(err)
	}
	if status, body, _ := env.login(t, portalPasswordCompany, "alice.new@emp.test", portalPasswordGood, "10.60.0.8"); status != http.StatusUnauthorized {
		t.Fatalf("revoked link: status=%d body=%s", status, body)
	}

	// A merge soft-deletes the source contact; the merged employee's password
	// also stops. The target is a customer without a payroll profile, so the
	// merge itself is allowed; the source still has its password and link.
	saveJournalRouteRecord(t, env.app, "contacts", map[string]any{
		"company": env.company.Id, "public_id": 608, "display_name": "Merged Target",
		"email": "merged.target@emp.test", "is_customer": true, "is_active": true,
	})
	source := saveJournalRouteRecord(t, env.app, "contacts", map[string]any{
		"company": env.company.Id, "public_id": 609, "display_name": "Merge Source",
		"email": "merge.source@emp.test", "is_employee": true, "is_active": true,
	})
	saveJournalRouteRecord(t, env.app, "employee_payroll_profiles", map[string]any{
		"company": env.company.Id, "contact": source.Id, "public_id": 7609,
		"pay_frequency": "biweekly", "pay_type": "salary", "is_active": true,
	})
	sourceToken := enrollPortalToken(t, env.app, auth.AudienceEmployee, env.company.Id, "609", "merge.source@emp.test", "Merge Source", env.staff.Id)
	env.mustSetInitialPassword(t, portalPasswordCompany, sourceToken)
	mergePolicy := access.New()
	mergeActor, err := mergePolicy.ResolvePrincipal(env.app, env.staff)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ledger.NewService(env.app, mergePolicy).MergeContact(
		context.Background(), mergeActor, env.company.Id, 609, 608); err != nil {
		t.Fatalf("merge contact: %v", err)
	}
	if status, body, _ := env.login(t, portalPasswordCompany, "merge.source@emp.test", portalPasswordGood, "10.60.0.8"); status != http.StatusUnauthorized {
		t.Fatalf("merged source password: status=%d body=%s", status, body)
	}
	if status, body, _ := env.login(t, portalPasswordCompany, "merged.target@emp.test", portalPasswordGood, "10.60.0.9"); status != http.StatusUnauthorized {
		t.Fatalf("merge target inherited a password: status=%d body=%s", status, body)
	}
}

// A refusal is in the security log, and it is written although nothing else is.
// The password is not compared while the database is locked for writing.
func TestEmployeePortalPasswordRefusalIsLoggedOutsideTheWriteLock(t *testing.T) {
	env := newPasswordPortalEnv(t)
	denied := func() int64 {
		t.Helper()
		n, err := env.app.CountRecords(auth.CollectionSecurityEvents, dbx.HashExp{"event": auth.EventPortalLoginDenied})
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	before := denied()
	for i, email := range []string{"alice@emp.test", "nobody@emp.test"} {
		status, _ := env.do(t, http.MethodPost, env.base(portalPasswordCompany)+"/password-sign-in",
			fmt.Sprintf(`{"email":%q,"password":"Wrong-Password-1!"}`, email), "", fmt.Sprintf("198.51.100.%d", i+1))
		if status != http.StatusUnauthorized || denied() != before+int64(i)+1 {
			t.Fatalf("status %d, %d refusals logged", status, denied()-before)
		}
	}

	// With the write lock held, a refusal still gets as far as writing its event.
	held, release := make(chan struct{}), make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- env.app.RunInTransaction(func(core.App) error { close(held); <-release; return nil })
	}()
	<-held
	compared := make(chan struct{})
	auth.SetPortalPasswordCompareHook(func() { close(compared) })
	defer auth.SetPortalPasswordCompareHook(nil)
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		env.do(t, http.MethodPost, env.base(portalPasswordCompany)+"/password-sign-in",
			`{"email":"alice@emp.test","password":"Wrong-Password-1!"}`, "", "198.51.100.9")
	}()
	select {
	case <-compared:
	case <-time.After(5 * time.Second):
		t.Error("the password was compared under the write lock")
	}
	close(release)
	<-finished
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

// A token whose session cannot be read is refused, not treated as unbound.
func TestPortalPasswordSessionFailsClosed(t *testing.T) {
	env := newPasswordPortalEnv(t)
	for _, raw := range []string{"", "not-a-token", "a.b.c"} {
		if _, err := auth.PortalPasswordSessionCompany(env.app, raw, env.aliceAccount.Id, time.Now()); err == nil {
			t.Fatalf("token %q was accepted as unbound", raw)
		}
	}
	token, err := auth.NewPortalPasswordSessionToken(env.app, env.aliceAccount, env.company.Id, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	claims, err := security.ParseUnverifiedJWT(token)
	if err != nil || claims[core.TokenClaimRefreshable] != false {
		t.Fatalf("claims = %v, %v", claims, err)
	}
	// Expired bindings are removed when the next session starts.
	if _, err := env.app.DB().NewQuery("UPDATE ll_portal_password_sessions SET expires_at = '2020-01-01 00:00:00.000Z'").Execute(); err != nil {
		t.Fatal(err)
	}
	if _, err := auth.NewPortalPasswordSessionToken(env.app, env.aliceAccount, env.company.Id, time.Now()); err != nil {
		t.Fatal(err)
	}
	if n, err := env.app.CountRecords(auth.CollectionPortalPasswordSessions); err != nil || n != 1 {
		t.Fatalf("%d sessions, %v", n, err)
	}
}

// Every refusal compares exactly one hash, so the answer time says nothing.
func TestEmployeePortalPasswordRefusalsHashOnce(t *testing.T) {
	env := newPasswordPortalEnv(t)
	for i, body := range []string{
		`{"email":"alice@emp.test","password":"Wrong-Password-1!"}`,
		`{"email":"nobody@emp.test","password":"Wrong-Password-1!"}`,
		`{"email":"bob@emp.test","password":"` + strings.Repeat("x", 90) + `"}`,
	} {
		var n atomic.Int32
		auth.SetPortalPasswordCompareHook(func() { n.Add(1) })
		status, _ := env.do(t, http.MethodPost, env.base(portalPasswordCompany)+"/password-sign-in", body, "", fmt.Sprintf("198.51.100.%d", 20+i))
		auth.SetPortalPasswordCompareHook(nil)
		if status != http.StatusUnauthorized || n.Load() != 1 {
			t.Fatalf("%s: status %d, %d comparisons", body, status, n.Load())
		}
	}
}

// Access is checked again after the comparison, and a revoked enrollment stops
// the password although the same mailbox is still enrolled elsewhere.
func TestEmployeePortalPasswordRechecksAfterComparing(t *testing.T) {
	env := newPasswordPortalEnv(t)
	hash, err := auth.HashPortalPassword(portalPasswordGood)
	if err != nil {
		t.Fatal(err)
	}
	link, err := env.app.FindFirstRecordByFilter(auth.CollectionPortalContactLinks,
		"company = {:c} && account_id = {:a} && status = 'active'", dbx.Params{"c": env.company.Id, "a": env.aliceAccount.Id})
	if err != nil {
		t.Fatal(err)
	}
	set := func(field, value string) {
		t.Helper()
		if _, err := env.app.DB().NewQuery("UPDATE portal_contact_links SET " + field + " = {:v} WHERE id = {:id}").
			Bind(dbx.Params{"v": value, "id": link.Id}).Execute(); err != nil {
			t.Fatal(err)
		}
	}
	signIn := func(ip string, want int) {
		t.Helper()
		if status, body := env.do(t, http.MethodPost, env.base(portalPasswordCompany)+"/password-sign-in",
			fmt.Sprintf(`{"email":"alice@emp.test","password":%q}`, portalPasswordGood), "", ip); status != want {
			t.Fatalf("status %d, want %d: %s", status, want, body)
		}
	}
	set(auth.PortalPasswordHashField, hash)
	signIn("198.51.100.30", http.StatusOK)

	auth.SetPortalPasswordCompareHook(func() { set(auth.PortalPasswordHashField, "changed-meanwhile") })
	signIn("198.51.100.31", http.StatusUnauthorized)
	auth.SetPortalPasswordCompareHook(nil)
	set(auth.PortalPasswordHashField, hash)
	signIn("198.51.100.32", http.StatusOK)

	set("status", auth.PortalLinkRevoked)
	signIn("198.51.100.33", http.StatusUnauthorized)
}

func TestPortalPasswordSessionBinding(t *testing.T) {
	env := newPasswordPortalEnv(t)
	issue := func() string {
		t.Helper()
		token, err := auth.NewPortalPasswordSessionToken(env.app, env.aliceAccount, env.company.Id, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		return token
	}
	token := issue()
	if got, err := auth.PortalPasswordSessionCompany(env.app, token, env.aliceAccount.Id, time.Now()); err != nil || got != env.company.Id {
		t.Fatalf("binding = %q, %v", got, err)
	}
	refused := func(name, account string, now time.Time) {
		t.Helper()
		if got, err := auth.PortalPasswordSessionCompany(env.app, token, account, now); err == nil {
			t.Fatalf("%s was accepted as %q", name, got)
		}
	}
	refused("another account", "anotheraccount0", time.Now())
	refused("an expired session", env.aliceAccount.Id, time.Now().AddDate(10, 0, 0))
	if err := auth.DeletePortalPasswordSessionsForAccount(env.app, env.aliceAccount.Id); err != nil {
		t.Fatal(err)
	}
	refused("a deleted session", env.aliceAccount.Id, time.Now())
}
