package mcp

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
)

const testCallback = "https://claude.ai/oauth/lineledger/callback"
const verifier = "abcdefghijk-ABCDEFGHIJKLMNOPQRSTUVWXYZ_0123456789"

type oauthFixture struct {
	*testMCP
	client string
}

func newOAuthFixture(t *testing.T) *oauthFixture {
	t.Helper()
	f := newTestMCP(t)
	o := &oauthFixture{testMCP: f}
	registered := o.json(http.MethodPost, "/oauth/register", "", map[string]any{
		"client_name": "Client App", "redirect_uris": []string{testCallback}, "token_endpoint_auth_method": "none",
	}, http.StatusCreated)
	o.client, _ = registered["client_id"].(string)
	if o.client == "" {
		t.Fatal("missing dynamic client ID")
	}
	return o
}

func (o *oauthFixture) json(method, path, key string, body map[string]any, want int) map[string]any {
	o.t.Helper()
	payload, err := json.Marshal(body)
	if err != nil {
		o.t.Fatal(err)
	}
	w := o.request(method, path, key, string(payload), nil, want)
	if w.Body.Len() == 0 {
		return nil
	}
	var reply map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &reply); err != nil {
		o.t.Fatal(err)
	}
	return reply
}

func (o *oauthFixture) form(path string, form url.Values, want int) map[string]any {
	o.t.Helper()
	w := o.request(http.MethodPost, path, "", form.Encode(), func(req *http.Request) {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}, want)
	if w.Body.Len() == 0 {
		return nil
	}
	var reply map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &reply); err != nil {
		o.t.Fatal(err)
	}
	return reply
}

func (o *oauthFixture) signIn(user *core.Record, company string, role auth.CompanyRole, sections []auth.Section) (string, *core.Record) {
	o.t.Helper()
	for _, doc := range access.New().Options().RequiredLegalDocs {
		_, err := o.app.FindFirstRecordByFilter("legal_acceptances", "user = {:user} && document_key = {:key}",
			map[string]any{"user": user.Id, "key": doc.Key})
		if err != nil {
			o.save("legal_acceptances", map[string]any{
				"user": user.Id, "document_key": doc.Key, "version": doc.Version, "accepted_at": time.Now().UTC(),
			})
		}
	}
	membership := o.save("company_members", map[string]any{
		"company": company, "user": user.Id, "active": true, "role": string(role), "sections": sections,
	})
	token, err := user.NewAuthToken()
	if err != nil {
		o.t.Fatal(err)
	}
	return token, membership
}

func (o *oauthFixture) authorization(path string) url.Values {
	sum := sha256.Sum256([]byte(verifier))
	return url.Values{
		"client_id": {o.client}, "redirect_uri": {testCallback}, "response_type": {"code"}, "state": {"test-state-at-least-eight"},
		"code_challenge": {base64.RawURLEncoding.EncodeToString(sum[:])}, "code_challenge_method": {"S256"},
		"resource": {"https://books.test" + path},
	}
}

func (o *oauthFixture) approve(user string, query url.Values) string {
	o.t.Helper()
	w := o.request(http.MethodGet, "/oauth/authorize?"+query.Encode(), "", "", nil, http.StatusSeeOther)
	consent, err := url.Parse(w.Header().Get("Location"))
	if err != nil || consent.Path != "/oauth/consent" || consent.Fragment == "" {
		o.t.Fatal("missing OAuth consent redirect")
	}
	rawQuery, err := base64.RawURLEncoding.DecodeString(consent.Fragment)
	if err != nil {
		o.t.Fatal("invalid OAuth consent data")
	}
	base := map[string]any{"request": string(rawQuery)}
	preview := o.json(http.MethodPost, "/api/lineledger/oauth/consent", user, base, http.StatusOK)
	if preview["client"] != "Client App" || preview["company"] != "First Company" ||
		preview["redirect_uri"] != testCallback || preview["consent_token"] == nil || len(preview["scopes"].([]any)) != 1 {
		o.t.Fatalf("unexpected consent details")
	}
	base["decision"], base["consent_token"] = "allow", preview["consent_token"]
	record, err := o.app.FindAuthRecordByToken(user, core.TokenTypeAuth)
	if err != nil {
		o.t.Fatal(err)
	}
	if err := auth.ConfirmStaffPassword(o.app, record, "Fixture!12345", user); err != nil {
		o.t.Fatal(err)
	}
	confirmed := o.json(http.MethodPost, "/api/lineledger/oauth/consent", user, base, http.StatusOK)
	callback, err := url.Parse(confirmed["redirect"].(string))
	if err != nil || callback.Query().Get("state") != query.Get("state") || callback.Query().Get("code") == "" {
		o.t.Fatal("invalid OAuth callback")
	}
	o.json(http.MethodPost, "/api/lineledger/oauth/consent", user, base, http.StatusBadRequest)
	return callback.Query().Get("code")
}

func (o *oauthFixture) exchangeForm(code string) url.Values {
	return url.Values{
		"client_id": {o.client}, "grant_type": {"authorization_code"}, "redirect_uri": {testCallback},
		"code": {code}, "code_verifier": {verifier},
	}
}

func oauthToken(t *testing.T, reply map[string]any, field string) string {
	t.Helper()
	value, _ := reply[field].(string)
	if value == "" {
		t.Fatalf("no %s returned", field)
	}
	return value
}

func TestOAuthDiscoveryPKCEAndCodeReplay(t *testing.T) {
	o := newOAuthFixture(t)
	path := QAPath + "/first"
	metadataPath := "/.well-known/oauth-protected-resource" + path
	status := o.request(http.MethodPost, path, "", "", nil, http.StatusUnauthorized)
	if !strings.Contains(status.Header().Get("WWW-Authenticate"), "https://books.test"+metadataPath) {
		t.Fatal("missing resource discovery challenge")
	}
	if v := o.json(http.MethodGet, metadataPath, "", nil, http.StatusOK); v["resource"] != "https://books.test"+path {
		t.Fatal("wrong protected resource")
	}
	if v := o.json(http.MethodGet, "/.well-known/oauth-authorization-server", "", nil, http.StatusOK); v["token_endpoint"] != "https://books.test/oauth/token" {
		t.Fatal("wrong issuer metadata")
	}
	o.json(http.MethodPost, "/oauth/register", "", map[string]any{"redirect_uris": []string{"https://claude.ai.attacker.test/cb"}}, http.StatusBadRequest)
	o.json(http.MethodPost, "/oauth/register", "", map[string]any{"redirect_uris": []string{"https://attacker.test@claude.ai/cb"}}, http.StatusBadRequest)
	for key, value := range map[string]string{
		"code_challenge": "", "code_challenge_method": "plain", "redirect_uri": testCallback + "/other",
		"resource": "https://books.test.evil.test/mcp/business/first",
	} {
		query := o.authorization(path)
		query.Set(key, value)
		o.request(http.MethodGet, "/oauth/authorize?"+query.Encode(), "", "", nil, http.StatusBadRequest)
	}
	login, _ := o.signIn(o.owner, o.company.Id, auth.RoleOwner, nil)
	code := o.approve(login, o.authorization(path))
	for key, value := range map[string]string{
		"code_verifier": strings.Repeat("x", 43), "redirect_uri": testCallback + "?wrong=1", "resource": "https://books.test" + QAPath + "/foreign",
	} {
		form := o.exchangeForm(code)
		form.Set(key, value)
		o.form("/oauth/token", form, http.StatusBadRequest)
	}
	missing := o.exchangeForm(code)
	missing.Del("code_verifier")
	o.form("/oauth/token", missing, http.StatusBadRequest)
	reply := o.form("/oauth/token", o.exchangeForm(code), http.StatusOK)
	token := oauthToken(t, reply, "access_token")
	refresh := oauthToken(t, reply, "refresh_token")
	for name, plaintext := range map[string]string{"ll_oauth_auth_codes": code, "ll_oauth_access_tokens": token, "ll_oauth_refresh_tokens": refresh} {
		rows, err := o.app.FindAllRecords(name)
		if err != nil || len(rows) != 1 {
			t.Fatalf("missing hashed credential in %s", name)
		}
		if len(rows[0].GetString("signature_hash")) != 64 || strings.Contains(rows[0].GetString("session"), plaintext) {
			t.Fatalf("unsafe persistence in %s", name)
		}
	}
	// A replay without the verifier is refused and leaves the grant alone.
	stolen := o.exchangeForm(code)
	stolen.Set("code_verifier", strings.Repeat("x", 43))
	o.form("/oauth/token", stolen, http.StatusBadRequest)
	success := o.call(path, token, "company-profile-tool", nil)
	if success.IsError || !strings.Contains(success.Content[0].Text, "First Company") {
		t.Fatalf("OAuth read tool failed: %+v", success)
	}
	for _, endpoint := range []string{QAPath + "/foreign", ActionsPath + "/first", QAPath} {
		o.request(http.MethodPost, endpoint, token, `{"jsonrpc":"2.0","id":1,"method":"ping"}`, nil, http.StatusUnauthorized)
	}
	o.request(http.MethodGet, path, token, "", nil, http.StatusMethodNotAllowed)
	o.request(http.MethodDelete, ActionsPath+"/first", token, "", nil, http.StatusMethodNotAllowed)

	// A replay that proves the verifier ends the grant the code issued.
	const ping = `{"jsonrpc":"2.0","id":1,"method":"ping"}`
	if pong := o.request(http.MethodPost, path, token, ping, nil, http.StatusOK); !strings.Contains(pong.Body.String(), `"result":{}`) {
		t.Fatalf("ping reply has no result: %s", pong.Body)
	}
	o.form("/oauth/token", o.exchangeForm(code), http.StatusBadRequest)
	o.request(http.MethodPost, path, token, ping, nil, http.StatusUnauthorized)
	o.form("/oauth/token", url.Values{"grant_type": {"refresh_token"}, "client_id": {o.client}, "refresh_token": {refresh}}, http.StatusBadRequest)
}

// Approving an app needs a password confirmed with this same token, like
// issuing an API key. Denying doesn't, and a refusal doesn't spend the consent.
func TestOAuthApprovalRequiresPasswordConfirmation(t *testing.T) {
	o := newOAuthFixture(t)
	login, _ := o.signIn(o.owner, o.company.Id, auth.RoleOwner, nil)
	const consentPath = "/api/lineledger/oauth/consent"
	start := func() map[string]any {
		w := o.request(http.MethodGet, "/oauth/authorize?"+o.authorization(QAPath+"/first").Encode(), "", "", nil, http.StatusSeeOther)
		location, err := url.Parse(w.Header().Get("Location"))
		if err != nil {
			t.Fatal(err)
		}
		query, err := base64.RawURLEncoding.DecodeString(location.Fragment)
		if err != nil {
			t.Fatal(err)
		}
		body := map[string]any{"request": string(query)}
		body["consent_token"] = o.json(http.MethodPost, consentPath, login, body, http.StatusOK)["consent_token"]
		return body
	}
	refused := func(body map[string]any) {
		t.Helper()
		if reply := o.json(http.MethodPost, consentPath, login, body, http.StatusForbidden); reply["error"] != "password_required" {
			t.Fatalf("refusal = %v", reply)
		}
		for _, name := range []string{"ll_oauth_auth_codes", "ll_oauth_pkce"} {
			if rows, err := o.app.FindAllRecords(name); err != nil || len(rows) != 0 {
				t.Fatalf("refused approval wrote %d rows to %s: %v", len(rows), name, err)
			}
		}
	}
	denied := start()
	denied["decision"] = "deny"
	if reply := o.json(http.MethodPost, consentPath, login, denied, http.StatusOK); !strings.Contains(reply["redirect"].(string), "access_denied") {
		t.Fatalf("deny = %v", reply)
	}

	body := start()
	body["decision"] = "allow"
	refused(body)
	if err := auth.ConfirmStaffPassword(o.app, o.owner, "wrong", login); err == nil {
		t.Fatal("wrong password was confirmed")
	}
	refused(body)
	// A confirmation made in another session doesn't count for this one.
	if err := auth.ConfirmStaffPassword(o.app, o.owner, "Fixture!12345", "another-session-token"); err != nil {
		t.Fatal(err)
	}
	refused(body)
	if err := auth.ConfirmStaffPassword(o.app, o.owner, "Fixture!12345", login); err != nil {
		t.Fatal(err)
	}
	reply := o.json(http.MethodPost, consentPath, login, body, http.StatusOK)
	if callback, err := url.Parse(reply["redirect"].(string)); err != nil || callback.Query().Get("code") == "" {
		t.Fatalf("approval after confirmation = %v", reply)
	}
}

func TestOAuthRefreshReuseRevocationAndLiveTenant(t *testing.T) {
	o := newOAuthFixture(t)
	path := QAPath + "/first"
	login, membership := o.signIn(o.owner, o.company.Id, auth.RoleOwner, nil)
	issue := func() (string, string) {
		code := o.approve(login, o.authorization(path))
		res := o.form("/oauth/token", o.exchangeForm(code), http.StatusOK)
		return oauthToken(t, res, "access_token"), oauthToken(t, res, "refresh_token")
	}
	const ping = `{"jsonrpc":"2.0","id":1,"method":"ping"}`
	first, refresh := issue()
	refreshForm := url.Values{"grant_type": {"refresh_token"}, "client_id": {o.client}, "refresh_token": {refresh}}
	res := o.form("/oauth/token", refreshForm, http.StatusOK)
	second, next := oauthToken(t, res, "access_token"), oauthToken(t, res, "refresh_token")
	o.request(http.MethodPost, path, first, ping, nil, http.StatusUnauthorized)
	o.request(http.MethodPost, path, second, ping, nil, http.StatusOK)
	o.form("/oauth/token", refreshForm, http.StatusBadRequest)
	o.request(http.MethodPost, path, second, ping, nil, http.StatusUnauthorized)
	refreshForm.Set("refresh_token", next)
	o.form("/oauth/token", refreshForm, http.StatusBadRequest)

	accessToken, _ := issue()
	info := o.json(http.MethodGet, "/api/lineledger/oauth/apps", login, nil, http.StatusOK)
	if apps := info["apps"].([]any); len(apps) != 1 || apps[0].(map[string]any)["client_id"] != o.client {
		t.Fatal("authorized app is missing")
	}
	o.json(http.MethodDelete, "/api/lineledger/oauth/apps/"+o.client, login, nil, http.StatusNoContent)
	o.request(http.MethodPost, path, accessToken, ping, nil, http.StatusUnauthorized)
	accessToken, refresh = issue()
	stored, err := o.app.FindFirstRecordByFilter("ll_oauth_access_tokens", "inactive = false", nil)
	if err != nil {
		t.Fatal(err)
	}
	stored.Set("expires_at", time.Now().UTC().Add(-time.Minute))
	if err := o.app.Save(stored); err != nil {
		t.Fatal(err)
	}
	o.request(http.MethodPost, path, accessToken, ping, nil, http.StatusUnauthorized)
	accessToken, refresh = issue()
	o.form("/oauth/revoke", url.Values{"token": {refresh}, "client_id": {o.client}}, http.StatusOK)
	o.request(http.MethodPost, path, accessToken, ping, nil, http.StatusUnauthorized)

	save := func(rec *core.Record) {
		t.Helper()
		if err := o.app.Save(rec); err != nil {
			t.Fatal(err)
		}
	}
	t.Run("membership revoked", func(t *testing.T) {
		accessToken, _ = issue()
		membership.Set("active", false)
		save(membership)
		o.request(http.MethodPost, path, accessToken, ping, nil, http.StatusUnauthorized)
		membership.Set("active", true)
		save(membership)
	})
	t.Run("role changed", func(t *testing.T) {
		accessToken, _ = issue()
		membership.Set("role", string(auth.RoleAdmin))
		save(membership)
		o.request(http.MethodPost, path, accessToken, ping, nil, http.StatusUnauthorized)
		membership.Set("role", string(auth.RoleOwner))
		save(membership)
	})
	t.Run("user disabled", func(t *testing.T) {
		accessToken, _ = issue()
		o.owner.Set("active", false)
		save(o.owner)
		o.request(http.MethodPost, path, accessToken, ping, nil, http.StatusUnauthorized)
		o.owner.Set("active", true)
		save(o.owner)
		login, _ = o.owner.NewAuthToken()
	})
	t.Run("token key rotated", func(t *testing.T) {
		accessToken, _ = issue()
		o.owner.RefreshTokenKey()
		save(o.owner)
		o.request(http.MethodPost, path, accessToken, ping, nil, http.StatusUnauthorized)
	})
}

func TestOAuthSectionsAndProposalActor(t *testing.T) {
	o := newOAuthFixture(t)
	reader := o.save("users", map[string]any{
		"name": "Restricted", "email": "restricted@example.test", "password": "Fixture!12345", "verified": true, "active": true,
	})
	readerLogin, membership := o.signIn(reader, o.company.Id, auth.RoleCustom, []auth.Section{auth.SectionDocuments})
	readPath := QAPath + "/first"
	r := o.form("/oauth/token", o.exchangeForm(o.approve(readerLogin, o.authorization(readPath))), http.StatusOK)
	readToken := oauthToken(t, r, "access_token")
	for _, spec := range readServer(access.New()).tools {
		result := o.call(readPath, readToken, spec.Name, nil)
		if !result.IsError || !strings.Contains(result.Content[0].Text, "does not have permission") {
			t.Fatalf("section gate failed for %s", spec.Name)
		}
	}
	reportPrompt := o.rpc(readPath, readToken, "prompts/get", map[string]any{"name": "year-end-tax-prep-checklist-prompt"})
	if reportPrompt.Error == nil || reportPrompt.Error.Code != -32000 {
		t.Fatal("year-end prompt reports gate failed")
	}
	for _, spec := range readServer(access.New()).resources {
		res := o.rpc(readPath, readToken, "resources/read", map[string]any{"uri": spec.URI})
		if res.Error == nil || res.Error.Code != -32000 {
			t.Fatalf("resource section gate failed for %s", spec.Name)
		}
	}
	membership.Set("sections", []string{string(auth.SectionReports)})
	if err := o.app.Save(membership); err != nil {
		t.Fatal(err)
	}
	if result := o.call(readPath, readToken, "trial-balance-tool", nil); result.IsError {
		t.Fatal("live granted section did not allow trial balance")
	}

	t.Setenv("MCP_WRITE_ENABLED", "true")
	setCompanyWrites(t, o.testMCP, true)
	actionAccounts(o.testMCP, o.company.Id, 3001)
	ownerLogin, _ := o.signIn(o.owner, o.company.Id, auth.RoleOwner, nil)
	membership.Set("sections", []string{string(auth.SectionAccounting)})
	if err := o.app.Save(membership); err != nil {
		t.Fatal(err)
	}
	writePath := ActionsPath + "/first"
	owner := o.form("/oauth/token", o.exchangeForm(o.approve(ownerLogin, o.authorization(writePath))), http.StatusOK)
	other := o.form("/oauth/token", o.exchangeForm(o.approve(readerLogin, o.authorization(writePath))), http.StatusOK)
	ownerToken, otherToken := oauthToken(t, owner, "access_token"), oauthToken(t, other, "access_token")
	proposal := o.call(writePath, ownerToken, "propose-journal-entry-tool", map[string]any{
		"entry_date": companyToday(o.company).Format(time.DateOnly),
		"lines":      []map[string]any{{"account_id": 3001, "debit": 1}, {"account_id": 3002, "credit": 1}},
	})
	value := proposedToken(t, proposal)
	args := map[string]any{"token": value}
	anotherGrant := o.form("/oauth/token", o.exchangeForm(o.approve(ownerLogin, o.authorization(writePath))), http.StatusOK)
	assertActionError(t, o.call(writePath, oauthToken(t, anotherGrant, "access_token"), "confirm-proposal-tool", args), "No proposal was found")
	assertActionError(t, o.call(writePath, otherToken, "confirm-proposal-tool", args), "No proposal was found")
	if out := o.call(writePath, ownerToken, "confirm-proposal-tool", args); out.IsError {
		t.Fatalf("authorized OAuth proposal failed: %+v", out)
	}
}
