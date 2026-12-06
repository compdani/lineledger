package mcp

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
)

// Every read tool, resource and gated prompt is exercised against a live
// membership whose sections change in place, so only the section gate differs
// between the allowed and refused calls.
func TestOAuthSectionGatePerToolResourceAndPrompt(t *testing.T) {
	o := newOAuthFixture(t)
	member := o.save("users", map[string]any{
		"name": "Section member", "email": "sections@example.test", "password": "Fixture!12345", "verified": true, "active": true,
	})
	login, membership := o.signIn(member, o.company.Id, auth.RoleCustom, []auth.Section{auth.SectionDocuments})
	path := QAPath + "/first"
	token := oauthToken(t, o.form("/oauth/token", o.exchangeForm(o.approve(login, o.authorization(path))), http.StatusOK), "access_token")
	setSections := func(sections ...auth.Section) {
		t.Helper()
		values := make([]string, len(sections))
		for i, section := range sections {
			values[i] = string(section)
		}
		membership.Set("sections", values)
		if err := o.app.Save(membership); err != nil {
			t.Fatal(err)
		}
	}
	denied := func(value toolResult) bool {
		return value.IsError && strings.Contains(value.Content[0].Text, "does not have permission")
	}
	read := readServer(access.New())
	for _, spec := range read.tools {
		t.Run(spec.Name, func(t *testing.T) {
			setSections(auth.SectionDocuments)
			if value := o.call(path, token, spec.Name, nil); !denied(value) {
				t.Fatalf("tool without its section was allowed: %+v", value)
			}
			setSections(spec.sections...)
			if value := o.call(path, token, spec.Name, nil); denied(value) {
				t.Fatalf("tool with its section was refused: %+v", value)
			}
		})
	}
	for _, spec := range read.resources {
		t.Run(spec.Name, func(t *testing.T) {
			setSections(auth.SectionDocuments)
			request := map[string]any{"uri": spec.URI}
			if reply := o.rpc(path, token, "resources/read", request); reply.Error == nil || reply.Error.Code != -32000 {
				t.Fatalf("resource without its section was allowed: %+v", reply)
			}
			setSections(spec.source.sections...)
			if reply := o.rpc(path, token, "resources/read", request); reply.Error != nil {
				t.Fatalf("resource with its section was refused: %+v", reply)
			}
		})
	}
	for _, spec := range read.prompts {
		t.Run(spec.Name, func(t *testing.T) {
			setSections(auth.SectionDocuments)
			request := map[string]any{"name": spec.Name}
			if len(spec.sections) > 0 {
				if reply := o.rpc(path, token, "prompts/get", request); reply.Error == nil || reply.Error.Code != -32000 {
					t.Fatalf("prompt without its section was allowed: %+v", reply)
				}
				setSections(spec.sections...)
			}
			if reply := o.rpc(path, token, "prompts/get", request); reply.Error != nil {
				t.Fatalf("prompt with its section was refused: %+v", reply)
			}
		})
	}
}

// Each OAuth state change is applied alone after a baseline request succeeds.
func TestOAuthLiveStateChangesAreIsolated(t *testing.T) {
	o := newOAuthFixture(t)
	readPath, writePath := QAPath+"/first", ActionsPath+"/first"
	login, membership := o.signIn(o.owner, o.company.Id, auth.RoleOwner, nil)
	issue := func(path string) string {
		t.Helper()
		return oauthToken(t, o.form("/oauth/token", o.exchangeForm(o.approve(login, o.authorization(path))), http.StatusOK), "access_token")
	}
	cases := []struct {
		name   string
		mutate func() func()
	}{
		{"revoked member", func() func() {
			membership.Set("active", false)
			if err := o.app.Save(membership); err != nil {
				t.Fatal(err)
			}
			return func() { membership.Set("active", true); _ = o.app.Save(membership) }
		}},
		{"suspended company", func() func() {
			o.company.Set("active", false)
			if err := o.app.Save(o.company); err != nil {
				t.Fatal(err)
			}
			return func() { o.company.Set("active", true); _ = o.app.Save(o.company) }
		}},
		{"disabled user", func() func() {
			o.owner.Set("active", false)
			if err := o.app.Save(o.owner); err != nil {
				t.Fatal(err)
			}
			return func() { o.owner.Set("active", true); _ = o.app.Save(o.owner) }
		}},
		{"revoked grant", func() func() {
			o.json(http.MethodDelete, "/api/lineledger/oauth/apps/"+o.client, login, nil, http.StatusNoContent)
			return func() {}
		}},
	}
	call := func(path, token, name string) int {
		t.Helper()
		body := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"` + name + `"}}`
		r := httptest.NewRequest(http.MethodPost, "https://books.test"+path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Accept", "application/json, text/event-stream")
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		o.handler.ServeHTTP(w, r)
		return w.Code
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			readToken := issue(readPath)
			o.request(http.MethodPost, readPath, readToken, `{"jsonrpc":"2.0","id":1,"method":"ping"}`, nil, http.StatusOK)
			writeToken := issue(writePath)
			o.request(http.MethodPost, readPath, readToken, `{"jsonrpc":"2.0","id":1,"method":"ping"}`, nil, http.StatusOK)
			o.request(http.MethodPost, writePath, writeToken, `{"jsonrpc":"2.0","id":1,"method":"ping"}`, nil, http.StatusOK)
			restore := test.mutate()
			defer restore()
			for _, spec := range readServer(access.New()).tools {
				if code := call(readPath, readToken, spec.Name); code != http.StatusUnauthorized {
					t.Fatalf("read tool %s got %d after %s", spec.Name, code, test.name)
				}
			}
			for _, spec := range actionServer(access.New()).tools {
				if code := call(writePath, writeToken, spec.Name); code != http.StatusUnauthorized {
					t.Fatalf("write tool %s got %d after %s", spec.Name, code, test.name)
				}
			}
		})
	}
}

// Every id-bearing propose argument, tested alone, must reject another
// company's numeric id without writing a proposal or a ledger row.
func TestWriteToolsRejectForeignIDsInEveryArgument(t *testing.T) {
	f := newTestMCP(t)
	t.Setenv("MCP_WRITE_ENABLED", "true")
	setCompanyWrites(t, f, true)
	key := f.credential(1, []string{"*"}, time.Time{}, time.Time{})
	actionAccounts(f, f.company.Id, 3001)
	other := f.save("companies", map[string]any{
		"name": "Foreign", "slug": "foreign", "active": true, "setup_completed_at": time.Now(),
		"currency_code": "USD", "fiscal_year_start_month": 1,
	})
	actionAccounts(f, other.Id, 5001)
	f.save("tax_codes", map[string]any{
		"company": other.Id, "public_id": 5001, "code": "FOREIGN", "name": "Foreign Tax",
		"rate": "5.000", "is_active": true, "applies_to": "both",
	})
	local := f.save("contacts", map[string]any{
		"company": f.company.Id, "public_id": 3001, "display_name": "Local Contact",
		"is_customer": true, "is_vendor": true, "is_active": true,
	})
	f.save("contacts", map[string]any{
		"company": other.Id, "public_id": 5001, "display_name": "Foreign Contact",
		"is_customer": true, "is_vendor": true, "is_active": true,
	})
	date := companyToday(f.company).Format(time.DateOnly)
	base := map[string]map[string]any{
		"propose-invoice-tool": {"contact_id": publicID(local), "invoice_date": date, "post": false,
			"lines": []map[string]any{{"account_id": 3002, "unit_price": 5}}},
		"propose-bill-tool": {"contact_id": publicID(local), "bill_date": date, "post": false,
			"lines": []map[string]any{{"account_id": 3003, "unit_price": 5}}},
		"propose-expense-tool": {"date": date, "expense_account_id": 3003, "paid_from_account_id": 3001, "amount": 5},
		"propose-journal-entry-tool": {"entry_date": date, "lines": []map[string]any{
			{"account_id": 3001, "debit": 5}, {"account_id": 3002, "credit": 5}}},
	}
	foreign := map[string][]func(map[string]any){
		"propose-invoice-tool": {
			func(args map[string]any) { args["contact_id"] = 5001 },
			func(args map[string]any) { args["lines"].([]map[string]any)[0]["account_id"] = 5002 },
			func(args map[string]any) { args["lines"].([]map[string]any)[0]["tax_code_id"] = 5001 },
		},
		"propose-bill-tool": {
			func(args map[string]any) { args["contact_id"] = 5001 },
			func(args map[string]any) { args["lines"].([]map[string]any)[0]["account_id"] = 5002 },
			func(args map[string]any) { args["lines"].([]map[string]any)[0]["tax_code_id"] = 5001 },
		},
		"propose-expense-tool": {
			func(args map[string]any) { args["expense_account_id"] = 5002 },
			func(args map[string]any) { args["paid_from_account_id"] = 5001 },
		},
		"propose-journal-entry-tool": {
			func(args map[string]any) { args["lines"].([]map[string]any)[0]["account_id"] = 5001 },
			func(args map[string]any) { args["lines"].([]map[string]any)[1]["account_id"] = 5002 },
		},
	}
	for tool, mutations := range foreign {
		t.Run(tool, func(t *testing.T) {
			for i, mutate := range mutations {
				args := cloneArgs(base[tool])
				mutate(args)
				before, _ := f.app.CountRecords(proposalsCollection, dbx.HashExp{"company": f.company.Id})
				value := f.call(ActionsPath, key, tool, args)
				after, _ := f.app.CountRecords(proposalsCollection, dbx.HashExp{"company": f.company.Id})
				if !value.IsError || after != before {
					t.Fatalf("foreign argument %d was accepted: %s", i, value.Content[0].Text)
				}
			}
		})
	}
}

func cloneArgs(source map[string]any) map[string]any {
	copy := make(map[string]any, len(source))
	for key, value := range source {
		if lines, ok := value.([]map[string]any); ok {
			cloned := make([]map[string]any, len(lines))
			for i, line := range lines {
				cloned[i] = make(map[string]any, len(line))
				for k, v := range line {
					cloned[i][k] = v
				}
			}
			copy[key] = cloned
			continue
		}
		copy[key] = value
	}
	return copy
}

// The issued credentials keep the stronger five-minute code and fifteen-minute
// access token instead of Laravel's ten-minute and fifteen-day values. Refresh
// stays at thirty days. Discovery describes the same endpoints and PKCE method.
func TestOAuthCredentialLifetimesAndDiscovery(t *testing.T) {
	o := newOAuthFixture(t)
	path := QAPath + "/first"
	login, _ := o.signIn(o.owner, o.company.Id, auth.RoleOwner, nil)
	before := time.Now().UTC()
	code := o.approve(login, o.authorization(path))
	o.form("/oauth/token", o.exchangeForm(code), http.StatusOK)
	for name, want := range map[string]time.Duration{
		"ll_oauth_auth_codes": 5 * time.Minute, "ll_oauth_access_tokens": 15 * time.Minute,
		"ll_oauth_refresh_tokens": 30 * 24 * time.Hour,
	} {
		records, err := o.app.FindAllRecords(name)
		if err != nil || len(records) != 1 {
			t.Fatalf("%s: %v (%d rows)", name, err, len(records))
		}
		got := records[0].GetDateTime("expires_at").Time().Sub(before)
		if got < want-time.Minute || got > want+time.Minute {
			t.Fatalf("%s lifetime = %v, want %v", name, got, want)
		}
	}
	meta := o.json(http.MethodGet, "/.well-known/oauth-authorization-server", "", nil, http.StatusOK)
	for key, want := range map[string]string{
		"issuer": "https://books.test", "authorization_endpoint": "https://books.test/oauth/authorize",
		"token_endpoint": "https://books.test/oauth/token", "registration_endpoint": "https://books.test/oauth/register",
	} {
		if meta[key] != want {
			t.Fatalf("%s = %v, want %s", key, meta[key], want)
		}
	}
	if methods, _ := meta["code_challenge_methods_supported"].([]any); len(methods) != 1 || methods[0] != "S256" {
		t.Fatalf("PKCE methods = %v", meta["code_challenge_methods_supported"])
	}
	resource := o.json(http.MethodGet, "/.well-known/oauth-protected-resource"+path, "", nil, http.StatusOK)
	if resource["resource"] != "https://books.test"+path {
		t.Fatalf("resource = %v", resource["resource"])
	}
}

func TestOAuthRegistrationAndRedirectRules(t *testing.T) {
	o := newOAuthFixture(t)
	// A callback on the issuer host is refused so a code cannot reach the site log.
	o.json(http.MethodPost, "/oauth/register", "", map[string]any{
		"redirect_uris": []string{"https://books.test/callback"},
	}, http.StatusBadRequest)
	// The default allow-list is not a wildcard.
	o.json(http.MethodPost, "/oauth/register", "", map[string]any{
		"redirect_uris": []string{"https://attacker.test/cb"},
	}, http.StatusBadRequest)
	query := url.Values{
		"client_id": {o.client}, "redirect_uri": {testCallback}, "response_type": {"code"},
		"code_challenge": {strings.Repeat("a", 43)}, "code_challenge_method": {"plain"},
		"resource": {"https://books.test" + QAPath + "/first"},
	}
	o.request(http.MethodGet, "/oauth/authorize?"+query.Encode(), "", "", nil, http.StatusBadRequest)
}

// The write server applies the same per-tool section gate after the operator
// and company opt-in.
func TestOAuthWriteToolSectionGatePerTool(t *testing.T) {
	t.Setenv("MCP_WRITE_ENABLED", "true")
	o := newOAuthFixture(t)
	setCompanyWrites(t, o.testMCP, true)
	member := o.save("users", map[string]any{
		"name": "Write member", "email": "writer@example.test", "password": "Fixture!12345", "verified": true, "active": true,
	})
	login, membership := o.signIn(member, o.company.Id, auth.RoleCustom, []auth.Section{auth.SectionAccounting})
	path := ActionsPath + "/first"
	token := oauthToken(t, o.form("/oauth/token", o.exchangeForm(o.approve(login, o.authorization(path))), http.StatusOK), "access_token")
	for _, spec := range actionServer(access.New()).tools {
		t.Run(spec.Name, func(t *testing.T) {
			membership.Set("sections", []string{string(auth.SectionDocuments)})
			if err := o.app.Save(membership); err != nil {
				t.Fatal(err)
			}
			value := o.call(path, token, spec.Name, nil)
			if len(spec.sections) > 0 {
				if !value.IsError || !strings.Contains(value.Content[0].Text, "does not have permission") {
					t.Fatalf("write tool without its section was allowed: %+v", value)
				}
				values := make([]string, len(spec.sections))
				for i, section := range spec.sections {
					values[i] = string(section)
				}
				membership.Set("sections", values)
				if err := o.app.Save(membership); err != nil {
					t.Fatal(err)
				}
			}
			value = o.call(path, token, spec.Name, nil)
			if value.IsError && strings.Contains(value.Content[0].Text, "does not have permission") {
				t.Fatalf("write tool with its section was refused: %+v", value)
			}
		})
	}
}
