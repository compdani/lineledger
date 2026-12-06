package postingtest

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/pocketbase/core"

	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/editlock"
	"github.com/compdani/lineledger/internal/reporting"
)

// Covers tests/Feature/Companies/CompanyMemberTest.php,
// tests/Feature/Companies/CompanyInvitationTest.php, the invitation cases in
// tests/Feature/Audit/MembershipSecurityLogTest.php, and
// tests/Feature/Companies/MemberSectionAccessTest.php.
func TestStaffCompanyMembersInvitationsAndBranding(t *testing.T) {
	env := newCompanyTestEnv(t)
	recordCompanyStepUp(t, env.app, env.token)

	created := env.doJSON(t, http.MethodPost, "/api/lineledger/companies",
		`{"name":"Cedar Ridge Trading","region":"WA","start_mode":"fresh"}`, http.StatusCreated)
	companyID := created["id"].(string)
	slug := created["slug"].(string)
	base := "/api/lineledger/companies/" + slug

	member, memberToken := env.addCompanyStaff(t, companyID, "Morgan Member", "morgan@example.test", auth.RoleAccountant, nil)
	_, adminToken := env.addCompanyStaff(t, companyID, "Ada Admin", "ada@example.test", auth.RoleAdmin, nil)

	// Owner sees both members with their effective sections.
	members := env.doJSON(t, http.MethodGet, base+"/members", "", http.StatusOK)
	if got := len(members["members"].([]any)); got != 3 {
		t.Fatalf("members = %d, want owner + admin + member: %#v", got, members)
	}
	memberView := findMember(t, members, member.Id)
	if memberView["role"] != "accountant" || memberView["is_owner"] != false {
		t.Fatalf("member view = %#v", memberView)
	}
	sections, _ := memberView["sections"].([]any)
	if !containsString(sections, "reports") || containsString(sections, "settings") {
		t.Fatalf("accountant effective sections = %v", sections)
	}

	lease := env.companyLease(t, companyID)
	// Owner changes the member to custom banking access.
	updated := env.doJSONToken(t, http.MethodPut, base+"/members/"+member.Id,
		`{"role":"custom","sections":["banking"]}`, env.token, lease, http.StatusOK)
	if updated["role"] != "custom" || !containsString(updated["custom_sections"].([]any), "banking") {
		t.Fatalf("updated member = %#v", updated)
	}
	if containsString(updated["sections"].([]any), "reports") {
		t.Fatalf("custom sections must replace the preset list: %#v", updated)
	}

	// A downgrade rotates the member's token; the replacement token still sees
	// the narrower section grant immediately.
	liveMember, loadErr := env.app.FindRecordById("users", member.Id)
	if loadErr != nil {
		t.Fatal(loadErr)
	}
	newMemberToken, tokenErr := liveMember.NewAuthToken()
	if tokenErr != nil {
		t.Fatal(tokenErr)
	}
	memberToken = newMemberToken
	if status, _ := env.getAccounts(t, slug, memberToken); status != http.StatusForbidden && status != http.StatusNotFound {
		t.Fatalf("custom banking member reached accounting: %d", status)
	}

	// Admins cannot manage members, and nobody can modify themselves.
	env.doJSONTokenStatus(t, http.MethodPut, base+"/members/"+member.Id,
		`{"role":"admin"}`, adminToken, editlock.Result{}, http.StatusForbidden)
	env.doJSONTokenStatus(t, http.MethodDelete, base+"/members/"+member.Id, "", adminToken, editlock.Result{}, http.StatusForbidden)
	env.doJSONTokenStatus(t, http.MethodPut, base+"/members/"+env.staff.Id,
		`{"role":"admin"}`, env.token, lease, http.StatusForbidden)

	// Cross-company member ids are 404.
	otherCompany := env.saveCompany(t, "Other Works", "other-works")
	otherUser, _ := env.addCompanyStaff(t, otherCompany.Id, "Other Member", "other.member@example.test", auth.RoleAccountant, nil)
	env.doJSONTokenStatus(t, http.MethodPut, base+"/members/"+otherUser.Id,
		`{"role":"admin"}`, env.token, lease, http.StatusNotFound)

	// A live member reaches the chart through their granted section.
	accountMember, accountToken := env.addCompanyStaff(t, companyID, "Accountant Two", "accountant.two@example.test",
		auth.RoleAccountant, nil)
	if status, _ := env.getAccounts(t, slug, accountToken); status != http.StatusOK {
		t.Fatalf("accountant chart access = %d", status)
	}

	// Removing a member revokes the live token on the next request.
	env.doJSONTokenStatus(t, http.MethodDelete, base+"/members/"+accountMember.Id, "", env.token, lease, http.StatusNoContent)
	if status, _ := env.getAccounts(t, slug, accountToken); status != http.StatusUnauthorized {
		t.Fatalf("removed member token status = %d, want 401", status)
	}

	// Deactivating a membership row directly stops the same token on the next
	// request even before the token key is rotated.
	deactivated, deactivatedToken := env.addCompanyStaff(t, companyID, "Deactivated Member", "deactivated@example.test",
		auth.RoleAccountant, nil)
	if status, _ := env.getAccounts(t, slug, deactivatedToken); status != http.StatusOK {
		t.Fatalf("deactivated member setup access = %d", status)
	}
	deactivatedMembership, err := env.app.FindFirstRecordByFilter("company_members",
		"company = {:company} && user = {:user}", map[string]any{"company": companyID, "user": deactivated.Id})
	if err != nil {
		t.Fatal(err)
	}
	deactivatedMembership.Set("active", false)
	deactivatedMembership.Set("revoked_at", time.Now().UTC())
	if err := env.app.Save(deactivatedMembership); err != nil {
		t.Fatal(err)
	}
	if status, _ := env.getAccounts(t, slug, deactivatedToken); status != http.StatusNotFound {
		t.Fatalf("revoked membership access = %d, want 404", status)
	}

	// Invitations: create, list, resend and revoke.
	invitation := env.doJSONToken(t, http.MethodPost, base+"/invitations",
		`{"email":"new.hire@example.test","role":"custom","sections":["reports"]}`, env.token, lease, http.StatusCreated)
	if invitation["email"] != "new.hire@example.test" || invitation["role"] != "custom" ||
		invitation["status"] != "pending" || invitation["email_sent"] != false {
		t.Fatalf("created invitation = %#v", invitation)
	}
	invitationID := invitation["id"].(string)
	list := env.doJSON(t, http.MethodGet, base+"/invitations", "", http.StatusOK)
	if len(list["invitations"].([]any)) != 1 {
		t.Fatalf("invitations = %#v", list)
	}
	resend := env.doJSONToken(t, http.MethodPost, base+"/invitations/"+invitationID+"/resend", "", env.token, lease, http.StatusOK)
	if resend["id"] != invitationID || resend["status"] != "pending" {
		t.Fatalf("resend = %#v", resend)
	}

	// A second company cannot address this invitation.
	otherOwner, otherOwnerToken := env.addCompanyStaff(t, otherCompany.Id, "Other Owner", "other.owner@example.test", auth.RoleOwner, nil)
	recordCompanyStepUp(t, env.app, otherOwnerToken)
	env.doJSONTokenStatus(t, http.MethodDelete, "/api/lineledger/companies/other-works/invitations/"+invitationID, "", otherOwnerToken,
		env.companyLeaseFor(t, otherOwner.Id, otherCompany.Id), http.StatusNotFound)
	env.doJSONTokenStatus(t, http.MethodDelete, base+"/invitations/"+invitationID, "", env.token, lease, http.StatusNoContent)
	list = env.doJSON(t, http.MethodGet, base+"/invitations", "", http.StatusOK)
	if len(list["invitations"].([]any)) != 0 {
		t.Fatalf("invitations after revoke = %#v", list)
	}

	// Public invitation acceptance: existing user, single use, expired refusal.
	outsideUser, outsideToken := env.addCompanyStaff(t, otherCompany.Id, "Outside User", "outside@example.test", auth.RoleAccountant, nil)
	direct, err := auth.CreateInvitation(env.app, auth.CreateInvitationInput{
		CompanyID: companyID, Email: outsideUser.Email(), Role: auth.RoleAccountant, InvitedBy: env.staff.Id,
	})
	if err != nil {
		t.Fatal(err)
	}
	preview := env.doPublicJSON(t, http.MethodGet, "/api/lineledger/invitations/"+direct.PlainToken, "", nil, http.StatusOK)
	if preview["company_slug"] != slug || preview["email"] != outsideUser.Email() || preview["status"] != "pending" {
		t.Fatalf("preview = %#v", preview)
	}
	accepted := env.doPublicJSON(t, http.MethodPost, "/api/lineledger/invitations/"+direct.PlainToken+"/accept", "",
		&outsideToken, http.StatusOK)
	if accepted["company_slug"] != slug {
		t.Fatalf("accept = %#v", accepted)
	}
	env.doPublicJSON(t, http.MethodPost, "/api/lineledger/invitations/"+direct.PlainToken+"/accept", "",
		&outsideToken, http.StatusUnprocessableEntity)

	expiredUser, expiredToken := env.addCompanyStaff(t, otherCompany.Id, "Expired User", "expired@example.test", auth.RoleAccountant, nil)
	expired, err := auth.CreateInvitation(env.app, auth.CreateInvitationInput{
		CompanyID: companyID, Email: expiredUser.Email(), Role: auth.RoleAccountant, InvitedBy: env.staff.Id,
	})
	if err != nil {
		t.Fatal(err)
	}
	expired.Record.Set("expires_at", time.Now().UTC().Add(-time.Minute))
	if err := env.app.Save(expired.Record); err != nil {
		t.Fatal(err)
	}
	env.doPublicJSON(t, http.MethodPost, "/api/lineledger/invitations/"+expired.PlainToken+"/accept", "",
		&expiredToken, http.StatusUnprocessableEntity)

	// Invitation-link registration is gated by the registrations setting and
	// legal acceptance, then creates a verified member in one transaction.
	registration, err := auth.CreateInvitation(env.app, auth.CreateInvitationInput{
		CompanyID: companyID, Email: "brand.new@example.test", Role: auth.RoleCustom,
		Sections: []auth.Section{auth.SectionCustomers}, InvitedBy: env.staff.Id,
	})
	if err != nil {
		t.Fatal(err)
	}
	registerBody := `{"name":"Brand New","email":"brand.new@example.test","password":"CorrectHorseBattery9!","password_confirm":"CorrectHorseBattery9!","terms":true}`
	env.doPublicJSON(t, http.MethodPost, "/api/lineledger/invitations/"+registration.PlainToken+"/register", registerBody, nil, http.StatusForbidden)
	if err := auth.SetRegistrationsEnabled(env.app, true); err != nil {
		t.Fatal(err)
	}
	env.doPublicJSON(t, http.MethodPost, "/api/lineledger/invitations/"+registration.PlainToken+"/register",
		`{"name":"Brand New","email":"brand.new@example.test","password":"CorrectHorseBattery9!","password_confirm":"CorrectHorseBattery9!","terms":false}`,
		nil, http.StatusUnprocessableEntity)
	registered := env.doPublicJSON(t, http.MethodPost, "/api/lineledger/invitations/"+registration.PlainToken+"/register",
		registerBody, nil, http.StatusCreated)
	if registered["company_slug"] != slug {
		t.Fatalf("registration = %#v", registered)
	}
	newUser, err := env.app.FindAuthRecordByEmail("users", "brand.new@example.test")
	if err != nil || !newUser.Verified() {
		t.Fatalf("registered user verified=%v err=%v", newUser, err)
	}
	if _, err := auth.FindActiveMembership(env.app, companyID, newUser.Id); err != nil {
		t.Fatalf("registered user membership: %v", err)
	}

	// Branding: colors, initials and both protected logo uploads. The document
	// logo is read from its protected file when a PDF is rendered.
	branding := env.doJSONToken(t, http.MethodPut, base+"/branding", `{
		"brand_name":"Cedar Ridge","brand_initials":"cr","brand_text_color":"#fefefe",
		"brand_background_color":"#123456","document_logo_max_height":72,"expected_updated":"`+created["updated"].(string)+`"
	}`, env.token, env.companyLease(t, companyID), http.StatusOK)
	fields := branding["branding"].(map[string]any)
	if fields["brand_name"] != "Cedar Ridge" || fields["brand_initials"] != "CR" ||
		fields["brand_text_color"] != "#fefefe" || fields["document_logo_max_height"] != float64(72) {
		t.Fatalf("branding = %#v", branding)
	}

	png := []byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, 0x00, 0x00, 0x00, 0x0d, 0x49, 0x48, 0x44, 0x52,
		0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x01, 0x08, 0x06, 0x00, 0x00, 0x00, 0x1f, 0x15, 0xc4, 0x89,
		0x00, 0x00, 0x00, 0x0a, 0x49, 0x44, 0x41, 0x54, 0x78, 0x9c, 0x63, 0x00, 0x01, 0x00, 0x00, 0x05, 0x00,
		0x01, 0x0d, 0x0a, 0x2d, 0xb4, 0x00, 0x00, 0x00, 0x00, 0x49, 0x45, 0x4e, 0x44, 0xae, 0x42, 0x60, 0x82}
	upload := env.uploadBrandingLogo(t, base+"/branding/logo/document_logo", "mark.png", png, env.token,
		env.companyLease(t, companyID), http.StatusOK)
	uploadFields := upload["branding"].(map[string]any)
	if uploadFields["document_logo_url"] == "" || uploadFields["document_logo_url"] == nil {
		t.Fatalf("document logo url missing: %#v", upload)
	}

	env.doToken(t, http.MethodGet, base+"/branding/logo/document_logo", "", "", nil, http.StatusUnauthorized)
	logoRes := env.doToken(t, http.MethodGet, base+"/branding/logo/document_logo", "", env.token, nil, http.StatusOK)
	if !bytes.Equal(logoRes.Body.Bytes(), png) {
		t.Fatalf("document logo bytes differ: %d", logoRes.Body.Len())
	}
	if got := logoRes.Header().Get("Content-Type"); got != "image/png" {
		t.Fatalf("document logo content type = %q", got)
	}

	company, err := env.app.FindRecordById("companies", companyID)
	if err != nil {
		t.Fatal(err)
	}
	// Like Company::documentLogoDataUri, the logo stays in its protected file
	// and is read when a PDF is rendered; nothing is copied into settings.
	settings := map[string]any{}
	if err := company.UnmarshalJSONField("settings", &settings); err != nil {
		t.Fatal(err)
	}
	if _, found := settings["document_logo"]; found {
		t.Fatalf("settings must not carry a copy of the logo: %#v", settings)
	}

	var pdf bytes.Buffer
	doc := reporting.NewDocumentPDF(company, "Invoice", "INV-1")
	doc.LoadLogo(env.app, company)
	if err := reporting.PrintDocumentPDF(&pdf, doc); err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(pdf.Bytes(), []byte("/Subtype /Image")) {
		t.Fatal("invoice PDF did not embed the uploaded document logo")
	}

	// Deleting the document logo clears the protected file; with no workspace
	// logo either, PDFs render without an image.
	env.doJSONToken(t, http.MethodDelete, base+"/branding/logo/document_logo", "", env.token,
		env.companyLease(t, companyID), http.StatusOK)
	env.doToken(t, http.MethodGet, base+"/branding/logo/document_logo", "", env.token, nil, http.StatusNotFound)
	company, err = env.app.FindRecordById("companies", companyID)
	if err != nil {
		t.Fatal(err)
	}
	pdf.Reset()
	doc = reporting.NewDocumentPDF(company, "Invoice", "INV-1")
	doc.LoadLogo(env.app, company)
	if err := reporting.PrintDocumentPDF(&pdf, doc); err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(pdf.Bytes(), []byte("/Subtype /Image")) {
		t.Fatal("invoice PDF still embeds a deleted logo")
	}
}

func (env *companyTestEnv) addCompanyStaff(t *testing.T, companyID, name, email string, role auth.CompanyRole, sections []string) (*core.Record, string) {
	t.Helper()
	user := saveJournalRouteRecord(t, env.app, "users", map[string]any{
		"name": name, "email": email, "password": "Example!12345", "verified": true, "active": true,
	})
	fields := map[string]any{"company": companyID, "user": user.Id, "role": string(role), "active": true}
	if len(sections) > 0 {
		fields["sections"] = sections
	}
	saveJournalRouteRecord(t, env.app, "company_members", fields)
	for _, doc := range access.New().Options().RequiredLegalDocs {
		saveJournalRouteRecord(t, env.app, "legal_acceptances", map[string]any{
			"user": user.Id, "document_key": doc.Key, "version": doc.Version, "accepted_at": time.Now().UTC(),
		})
	}
	token, err := user.NewAuthToken()
	if err != nil {
		t.Fatal(err)
	}
	return user, token
}

func (env *companyTestEnv) saveCompany(t *testing.T, name, slug string) *core.Record {
	t.Helper()
	return saveJournalRouteRecord(t, env.app, "companies", map[string]any{
		"name": name, "slug": slug, "active": true, "currency_code": "USD",
		"timezone": "UTC", "fiscal_year_start_month": 1, "setup_completed_at": time.Now().UTC(),
	})
}

func (env *companyTestEnv) companyLease(t *testing.T, companyID string) editlock.Result {
	t.Helper()
	return env.companyLeaseFor(t, env.staff.Id, companyID)
}

func (env *companyTestEnv) companyLeaseFor(t *testing.T, userID, companyID string) editlock.Result {
	t.Helper()
	manager := editlock.New(nil, nil)
	held, err := manager.Acquire(env.app, userID, companyID, editlock.ResourceCompanies, companyID, false)
	if err != nil || !held.Acquired {
		t.Fatalf("acquire company lease: %#v %v", held, err)
	}
	return held
}

func (env *companyTestEnv) doJSONToken(t *testing.T, method, path, body, token string, lease editlock.Result, want int) map[string]any {
	t.Helper()
	res := env.doToken(t, method, path, body, token, &lease, want)
	if res.Body.Len() == 0 {
		return map[string]any{}
	}
	var payload map[string]any
	if err := json.Unmarshal(res.Body.Bytes(), &payload); err != nil {
		t.Fatalf("%s %s: invalid JSON: %v: %s", method, path, err, res.Body)
	}
	return payload
}

func (env *companyTestEnv) doJSONTokenStatus(t *testing.T, method, path, body, token string, lease editlock.Result, want int) {
	t.Helper()
	env.doToken(t, method, path, body, token, &lease, want)
}

func (env *companyTestEnv) doPublicJSON(t *testing.T, method, path, body string, token *string, want int) map[string]any {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != nil && *token != "" {
		req.Header.Set("Authorization", "Bearer "+*token)
	}
	res := httptest.NewRecorder()
	env.mux.ServeHTTP(res, req)
	if res.Code != want {
		t.Fatalf("%s %s: got %d want %d: %s", method, path, res.Code, want, res.Body)
	}
	if res.Body.Len() == 0 {
		return map[string]any{}
	}
	var payload map[string]any
	if err := json.Unmarshal(res.Body.Bytes(), &payload); err != nil {
		t.Fatalf("%s %s: invalid JSON: %v: %s", method, path, err, res.Body)
	}
	return payload
}

func (env *companyTestEnv) doToken(t *testing.T, method, path, body, token string, lease *editlock.Result, want int) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if lease != nil {
		req.Header.Set("X-Edit-Lock-Token", lease.Token)
		req.Header.Set("X-Edit-Lock-Version", lease.Version)
	}
	res := httptest.NewRecorder()
	env.mux.ServeHTTP(res, req)
	if res.Code != want {
		t.Fatalf("%s %s: got %d want %d: %s", method, path, res.Code, want, res.Body)
	}
	return res
}

func (env *companyTestEnv) uploadBrandingLogo(t *testing.T, path, filename string, data []byte, token string, lease editlock.Result, want int) map[string]any {
	t.Helper()
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	part, err := writer.CreateFormFile("file", filename)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, path, &body)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("X-Edit-Lock-Token", lease.Token)
	req.Header.Set("X-Edit-Lock-Version", lease.Version)
	res := httptest.NewRecorder()
	env.mux.ServeHTTP(res, req)
	if res.Code != want {
		t.Fatalf("%s %s: got %d want %d: %s", http.MethodPost, path, res.Code, want, res.Body)
	}
	var payload map[string]any
	if err := json.Unmarshal(res.Body.Bytes(), &payload); err != nil {
		t.Fatalf("upload logo: invalid JSON: %v: %s", err, res.Body)
	}
	return payload
}

func (env *companyTestEnv) getAccounts(t *testing.T, slug, token string) (int, string) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/api/lineledger/companies/"+slug+"/accounts", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	res := httptest.NewRecorder()
	env.mux.ServeHTTP(res, req)
	return res.Code, res.Body.String()
}

func findMember(t *testing.T, payload map[string]any, userID string) map[string]any {
	t.Helper()
	for _, raw := range payload["members"].([]any) {
		member := raw.(map[string]any)
		if member["user_id"] == userID {
			return member
		}
	}
	t.Fatalf("member %s not found in %#v", userID, payload)
	return nil
}

func containsString(values []any, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}
