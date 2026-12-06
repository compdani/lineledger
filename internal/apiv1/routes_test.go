package apiv1

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/apis"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/editlock"
	"github.com/compdani/lineledger/internal/ledger"
	"github.com/compdani/lineledger/internal/pbtest"
	_ "github.com/compdani/lineledger/migrations"
)

const accountsURL = "/api/v1/accounts"

type apiTest struct {
	t       *testing.T
	app     core.App
	router  http.Handler
	company *core.Record
	owner   *core.Record
	token   string
	path    string
}

func newAPITest(t *testing.T) *apiTest {
	t.Helper()
	app := core.NewBaseApp(core.BaseAppConfig{DataDir: pbtest.Dir(t)})
	if err := app.Bootstrap(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = app.ClearBootstrap() })
	app.Settings().Logs.MaxDays = 0
	if err := app.RunAppMigrations(); err != nil {
		t.Fatal(err)
	}
	policy := access.New()
	r, err := apis.NewRouter(app)
	if err != nil {
		t.Fatal(err)
	}
	RegisterRoutes(r, policy)
	editlock.Mount(r, editlock.New(policy, nil))
	mux, err := r.BuildMux()
	if err != nil {
		t.Fatal(err)
	}
	test := &apiTest{t: t, app: app, router: mux}
	test.company = test.createCompany("first")
	test.owner, test.token = test.createMember(test.company.Id, "owner", auth.RoleOwner, policy)
	test.path = "/api/lineledger/companies/first/api-keys"
	return test
}

func (a *apiTest) createCompany(slug string) *core.Record {
	return a.save("companies", map[string]any{
		"name": slug, "slug": slug, "active": true, "setup_completed_at": time.Now().UTC(),
		"currency_code": "CAD", "timezone": "UTC", "fiscal_year_start_month": 1,
	})
}

func (a *apiTest) createMember(companyID, name string, role auth.CompanyRole, policy *access.Access) (*core.Record, string) {
	a.t.Helper()
	user := a.save("users", map[string]any{
		"name": name, "email": name + "@example.test", "password": "Fixture!12345", "verified": true, "active": true,
	})
	a.save("company_members", map[string]any{
		"company": companyID, "user": user.Id, "role": string(role), "active": true,
	})
	for _, doc := range policy.Options().RequiredLegalDocs {
		a.save("legal_acceptances", map[string]any{
			"user": user.Id, "document_key": doc.Key, "version": doc.Version, "accepted_at": time.Now().UTC(),
		})
	}
	token, err := user.NewAuthToken()
	if err != nil {
		a.t.Fatal(err)
	}
	return user, token
}

func (a *apiTest) save(collection string, fields map[string]any) *core.Record {
	a.t.Helper()
	col, err := a.app.FindCollectionByNameOrId(collection)
	if err != nil {
		a.t.Fatal(err)
	}
	rec := core.NewRecord(col)
	for name, value := range fields {
		rec.Set(name, value)
	}
	if err := a.app.Save(rec); err != nil {
		a.t.Fatalf("save %s: %v", collection, err)
	}
	return rec
}

func (a *apiTest) request(method, path, bearer, header, body string, want int) *httptest.ResponseRecorder {
	a.t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	req.Header.Set("X-Api-Key", header)
	req.Header.Set("Content-Type", "application/json")
	res := httptest.NewRecorder()
	a.router.ServeHTTP(res, req)
	if res.Code != want {
		a.t.Fatalf("%s %s returned status %d, want %d", method, path, res.Code, want)
	}
	return res
}

type issuedKey struct {
	KeyMetadata
	Plaintext string `json:"plaintext"`
}

func (a *apiTest) issue(path, token, abilities string) issuedKey {
	a.t.Helper()
	a.confirmPassword(token)
	res := a.request(http.MethodPost, path, token, "", `{"label":"Fixture","abilities":`+abilities+`}`, 201)
	if res.Header().Get("Cache-Control") != "no-store" {
		a.t.Fatal("key response is cacheable")
	}
	return readData[issuedKey](a.t, res)
}

func readData[T any](t *testing.T, res *httptest.ResponseRecorder) T {
	t.Helper()
	var response struct {
		Data T `json:"data"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	return response.Data
}

func TestKeysAreScopedHashedAndLive(t *testing.T) {
	a := newAPITest(t)
	col, err := a.app.FindCollectionByNameOrId(CollectionAPIKeys)
	if err != nil {
		t.Fatal(err)
	}
	if col.ListRule != nil || col.ViewRule != nil || col.CreateRule != nil || col.UpdateRule != nil || col.DeleteRule != nil {
		t.Fatal("key collection exposes native access rules")
	}
	other := a.createCompany("second")
	_, otherToken := a.createMember(other.Id, "second-admin", auth.RoleAdmin, access.New())
	_, accountantToken := a.createMember(a.company.Id, "accountant", auth.RoleAccountant, access.New())
	body := `{"label":"Fixture","abilities":["accounts:read"]}`
	a.request(http.MethodPost, a.path, "", "", body, 401)
	// Without a password confirmation the key routes refuse outright.
	a.request(http.MethodPost, a.path, a.token, "", body, 403)
	a.confirmPassword(a.token)
	a.confirmPassword(accountantToken)
	a.confirmPassword(otherToken)
	a.request(http.MethodPost, a.path, accountantToken, "", body, 403)
	a.request(http.MethodPost, a.path, otherToken, "", body, 404)
	a.request(http.MethodPost, a.path, a.token, "", `{"label":"Fixture","abilities":[]}`, 422)
	a.request(http.MethodPost, a.path, a.token, "", `{"label":"Fixture","abilities":["bogus:read"]}`, 422)
	a.request(http.MethodPost, a.path, a.token, "", `{"label":"Fixture","abilities":["*"],"expires_at":"2000-01-01T00:00:00Z"}`, 422)

	key := a.issue(a.path, a.token, `["accounting:write"]`)
	record, err := a.app.FindRecordById(CollectionAPIKeys, key.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(key.Plaintext, keyPrefix) || record.GetString("token_hash") != digest(key.Plaintext) ||
		record.GetString("company") != a.company.Id || record.GetString("created_by") != a.owner.Id ||
		key.LastFour != key.Plaintext[len(key.Plaintext)-4:] {
		t.Fatal("key storage or issuance did not match its metadata")
	}
	list := a.request(http.MethodGet, a.path, a.token, "", "", 200)
	if strings.Contains(list.Body.String(), key.Plaintext) || strings.Contains(list.Body.String(), digest(key.Plaintext)) {
		t.Fatal("listing disclosed credential material")
	}
	a.request(http.MethodGet, "/api/collections/"+CollectionAPIKeys+"/records", a.token, "", "", 403)
	a.request(http.MethodGet, "/api/collections/"+CollectionAPIKeys+"/records/"+key.ID, a.token, "", "", 403)
	a.request(http.MethodGet, accountsURL, a.token, key.Plaintext, "", 401)
	a.request(http.MethodGet, a.path, key.Plaintext, "", "", 401)
	a.request(http.MethodGet, accountsURL, "", "", "", 401)
	a.request(http.MethodGet, accountsURL, "", key.Plaintext, "", 200)
	record, err = a.app.FindRecordById(CollectionAPIKeys, key.ID)
	if err != nil || record.GetDateTime("last_used_at").IsZero() {
		t.Fatal("key usage was not recorded")
	}
	keys := NewKeys(access.New())
	p, err := keys.AuthenticateAPIKey(context.Background(), a.app, key.Plaintext)
	if err != nil || p.Kind != access.ActorAPIKey || p.ActorID != key.ID || !p.MatchesCompany(a.company.Id) ||
		!p.HasScope("accounts:read") || !p.HasScope("accounts:write") || p.HasScope("invoices:read") {
		t.Fatal("invalid machine principal")
	}

	secondPath := "/api/lineledger/companies/second/api-keys"
	a.request(http.MethodDelete, secondPath+"/"+key.ID, otherToken, "", "", 404)
	a.request(http.MethodDelete, a.path+"/"+key.ID, a.token, "", "", 204)
	a.request(http.MethodDelete, a.path+"/"+key.ID, a.token, "", "", 204)
	a.request(http.MethodGet, accountsURL, key.Plaintext, "", "", 401)

	expiring := a.issue(secondPath, otherToken, `["*"]`)
	rec, err := a.app.FindRecordById(CollectionAPIKeys, expiring.ID)
	if err != nil {
		t.Fatal(err)
	}
	rec.Set("expires_at", time.Now().Add(-time.Second))
	if err := a.app.Save(rec); err != nil {
		t.Fatal(err)
	}
	a.request(http.MethodGet, accountsURL, expiring.Plaintext, "", "", 401)
	corrupt := a.issue(secondPath, otherToken, `["accounts:read"]`)
	rec, err = a.app.FindRecordById(CollectionAPIKeys, corrupt.ID)
	if err != nil {
		t.Fatal(err)
	}
	rec.Set("abilities", []any{"*", 1})
	if err := a.app.Save(rec); err != nil {
		t.Fatal(err)
	}
	a.request(http.MethodGet, accountsURL, corrupt.Plaintext, "", "", 401)
	inactiveTenant := a.issue(secondPath, otherToken, `["accounts:read"]`)
	other.Set("active", false)
	if err := a.app.Save(other); err != nil {
		t.Fatal(err)
	}
	a.request(http.MethodGet, accountsURL, inactiveTenant.Plaintext, "", "", 401)
	assertAudit(t, a.app, a.company.Id, "api_key.created", a.owner.Id, "users", key.Plaintext, digest(key.Plaintext))
	assertAudit(t, a.app, a.company.Id, "api_key.revoked", a.owner.Id, "users", key.Plaintext, digest(key.Plaintext))
}

func TestAccountsCRUDResolvesTenantIDsAndAuditsMachine(t *testing.T) {
	a := newAPITest(t)
	other := a.createCompany("second")
	_, otherToken := a.createMember(other.Id, "second-admin", auth.RoleAdmin, access.New())
	writer := a.issue(a.path, a.token, `["accounts:write"]`)
	reader := a.issue(a.path, a.token, `["accounting:read"]`)
	foreign := a.issue("/api/lineledger/companies/second/api-keys", otherToken, `["accounts:write"]`)
	body := `{"code":"4100","name":"Consulting","subtype":"income"}`
	a.request(http.MethodPost, accountsURL, reader.Plaintext, "", body, 403)
	parent := readData[accountResource](t, a.request(http.MethodPost, accountsURL, writer.Plaintext, "", body, 201))
	if parent.ID <= 0 || !parent.IsActive || parent.IsSystem || parent.CreatedAt == nil || parent.ParentID != nil ||
		parent.BalanceCents != 0 || parent.Type != "income" || parent.NormalBalance != "credit" {
		t.Fatalf("unexpected account response: %+v", parent)
	}
	childBody := fmt.Sprintf(`{"code":"4101","name":"Consulting Child","subtype":"income","parent_id":%d,"is_active":false}`, parent.ID)
	child := readData[accountResource](t, a.request(http.MethodPost, accountsURL, writer.Plaintext, "", childBody, 201))
	if child.ParentID == nil || *child.ParentID != parent.ID || child.IsActive {
		t.Fatal("parent or active field was not persisted")
	}
	parentPath := fmt.Sprintf("%s/%d", accountsURL, parent.ID)
	childPath := fmt.Sprintf("%s/%d", accountsURL, child.ID)
	a.request(http.MethodPost, accountsURL, writer.Plaintext, "", body, 422)
	a.request(http.MethodGet, parentPath, foreign.Plaintext, "", "", 404)
	a.request(http.MethodPut, parentPath, foreign.Plaintext, "", body, 404)
	a.request(http.MethodDelete, parentPath, foreign.Plaintext, "", "", 404)
	a.request(http.MethodPost, accountsURL, foreign.Plaintext, "", childBody, 422)
	a.request(http.MethodPost, accountsURL, writer.Plaintext, "", strings.Replace(childBody, "income", "bank", 1), 422)
	a.request(http.MethodPost, accountsURL, writer.Plaintext, "", strings.Replace(childBody, fmt.Sprintf(`"parent_id":%d`, parent.ID), `"parent_id":9007199254740993`, 1), 422)
	a.request(http.MethodPost, accountsURL, writer.Plaintext, "", strings.Replace(childBody, fmt.Sprintf(`"parent_id":%d`, parent.ID), `"parent_id":1.25`, 1), 422)

	updated := readData[accountResource](t, a.request(http.MethodPatch, childPath, writer.Plaintext, "",
		`{"code":"4101","name":"Consulting Renamed","subtype":"income"}`, 200))
	if updated.Name != "Consulting Renamed" || updated.ParentID != nil || updated.IsActive {
		t.Fatalf("unexpected update: %+v", updated)
	}

	// Exercise the largest exactly supported balance through the v1 SQL/JSON projection.
	rec, err := accountRecord(a.app, a.company.Id, parent.ID)
	if err != nil {
		t.Fatal(err)
	}
	rec.Set("balance_cents", ledger.MaxSafeCents)
	if err := a.app.Save(rec); err != nil {
		t.Fatal(err)
	}
	got := readData[accountResource](t, a.request(http.MethodGet, parentPath, reader.Plaintext, "", "", 200))
	if got.BalanceCents != ledger.MaxSafeCents {
		t.Fatal("balance lost precision")
	}
	res := a.request(http.MethodGet, accountsURL+"?per_page=1&search=Consulting&sort=id&direction=desc", reader.Plaintext, "", "", 200)
	var list struct {
		Data  []accountResource `json:"data"`
		Links pageLinks         `json:"links"`
		Meta  pageMeta          `json:"meta"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Data) != 1 || list.Data[0].ID != child.ID || list.Meta.Total != 2 || list.Meta.LastPage != 2 ||
		list.Links.Next == nil || !strings.Contains(*list.Links.Next, "page=2") {
		t.Fatalf("unexpected list: %+v", list)
	}
	entry := a.save("journal_entries", map[string]any{
		"company": a.company.Id, "public_id": 1, "entry_no": "JE-001", "entry_date": "2026-06-01", "revision": 1,
	})
	a.save("journal_lines", map[string]any{
		"company": a.company.Id, "public_id": 1, "journal_entry": entry.Id, "account": rec.Id, "debit_cents": 99,
	})
	a.request(http.MethodDelete, parentPath, writer.Plaintext, "", "", 409)
	a.request(http.MethodPatch, parentPath, writer.Plaintext, "", `{"code":"4100","name":"Consulting","subtype":"bank"}`, 422)
	asset := readData[accountResource](t, a.request(http.MethodPost, accountsURL, writer.Plaintext, "",
		`{"code":"1800","name":"Equipment","subtype":"fixed_asset","cash_flow_activity":"operating"}`, 201))
	if asset.CashFlowActivity == nil || *asset.CashFlowActivity != "operating" {
		t.Fatal("cash flow activity was not saved")
	}
	assetPath := fmt.Sprintf("%s/%d", accountsURL, asset.ID)
	asset = readData[accountResource](t, a.request(http.MethodPut, assetPath, writer.Plaintext, "",
		`{"code":"1800","name":"Equipment","subtype":"fixed_asset","cash_flow_activity":null}`, 200))
	if asset.CashFlowActivity != nil {
		t.Fatal("cash flow activity was not cleared")
	}
	a.request(http.MethodDelete, childPath, writer.Plaintext, "", "", 204)
	a.request(http.MethodGet, childPath, reader.Plaintext, "", "", 404)
	assertAudit(t, a.app, a.company.Id, "account.created", writer.ID, "key", writer.Plaintext, digest(writer.Plaintext))
	assertAudit(t, a.app, a.company.Id, "account.updated", writer.ID, "key", writer.Plaintext, digest(writer.Plaintext))
	assertAudit(t, a.app, a.company.Id, "account.deleted", writer.ID, "key", writer.Plaintext, digest(writer.Plaintext))
}

func TestV1RateLimits(t *testing.T) {
	a := newAPITest(t)
	for i := 0; i < 60; i++ {
		a.request(http.MethodGet, accountsURL, "bogus-key", "", "", 401)
	}
	res := a.request(http.MethodGet, accountsURL, "bogus-key", "", "", 429)
	if res.Header().Get("Retry-After") == "" {
		t.Fatal("missing Retry-After")
	}
	for i := 0; i < 59; i++ {
		a.request(http.MethodGet, accountsURL, fmt.Sprintf("bogus-key-%d", i), "", "", 401)
	}
	a.request(http.MethodGet, accountsURL, "another-bogus-key", "", "", 429)
}

func assertAudit(t *testing.T, app core.App, companyID, action, actorID, actorCollection, raw, hash string) {
	t.Helper()
	rows, err := app.FindRecordsByFilter("ll_audit_rows", "company = {:company} && action = {:action}", "", 0, 0,
		dbx.Params{"company": companyID, "action": action})
	if err != nil || len(rows) == 0 {
		t.Fatalf("audit rows for %s missing: %v", action, err)
	}
	for _, row := range rows {
		text := row.GetString("payload") + row.GetString("hash_input")
		if row.GetString("actor_id") != actorID || row.GetString("actor_collection") != actorCollection ||
			strings.Contains(text, raw) || strings.Contains(text, hash) {
			t.Fatalf("unexpected audit content for %s", action)
		}
	}
}

func TestAccountMachineWritesRespectStaffLease(t *testing.T) {
	a := newAPITest(t)
	writer := a.issue(a.path, a.token, `["accounts:read","accounts:write"]`)
	other := a.createCompany("second")
	_, otherToken := a.createMember(other.Id, "second-owner", auth.RoleOwner, access.New())
	foreign := a.issue("/api/lineledger/companies/second/api-keys", otherToken, `["accounts:write"]`)

	const original = `{"code":"4100","name":"Consulting","subtype":"income"}`
	const renamed = `{"code":"4100","name":"Renamed","subtype":"income"}`
	account := readData[accountResource](t, a.request(http.MethodPost, accountsURL, writer.Plaintext, "", original, 201))
	record, err := accountRecord(a.app, a.company.Id, account.ID)
	if err != nil {
		t.Fatal(err)
	}
	path := fmt.Sprintf("%s/%d", accountsURL, account.ID)
	leaseResponse := a.request(http.MethodPost, "/api/lineledger/companies/first/edit-locks", a.token, "",
		fmt.Sprintf(`{"resource":"accounts","record_id":%q}`, record.Id), 200)
	var lease struct {
		Acquired bool   `json:"acquired"`
		Token    string `json:"token"`
	}
	if err := json.Unmarshal(leaseResponse.Body.Bytes(), &lease); err != nil || !lease.Acquired || lease.Token == "" {
		t.Fatal("staff could not acquire an account lease")
	}

	for _, method := range []string{http.MethodPut, http.MethodPatch, http.MethodDelete} {
		locked := a.request(method, path, writer.Plaintext, "", renamed, http.StatusLocked)
		if locked.Header().Get("Retry-After") == "" || strings.Contains(locked.Body.String(), lease.Token) ||
			strings.Contains(locked.Body.String(), a.owner.GetString("name")) {
			t.Fatal("machine lock response omitted the retry interval or disclosed staff details")
		}
		a.request(method, path, foreign.Plaintext, "", renamed, http.StatusNotFound)
	}
	current := readData[accountResource](t, a.request(http.MethodGet, path, writer.Plaintext, "", "", 200))
	if current.Name != account.Name {
		t.Fatal("a rejected machine request changed the account")
	}
	a.request(http.MethodPost, "/api/lineledger/edit-locks/release", a.token, "",
		fmt.Sprintf(`{"token":%q}`, lease.Token), 204)
	current = readData[accountResource](t, a.request(http.MethodPatch, path, writer.Plaintext, "", renamed, 200))
	if current.Name != "Renamed" {
		t.Fatal("machine write did not succeed after lease release")
	}
}

// confirmPassword records the password confirmation that API key issuance
// requires (Laravel's password.confirm), bound to this token.
func (a *apiTest) confirmPassword(token string) {
	a.t.Helper()
	user, err := a.app.FindAuthRecordByToken(token, core.TokenTypeAuth)
	if err != nil {
		a.t.Fatalf("resolve token owner: %v", err)
	}
	if err := auth.ConfirmStaffPassword(a.app, user, "Fixture!12345", token); err != nil {
		a.t.Fatalf("confirm password: %v", err)
	}
}

func TestAccountingAuditRecordsAuthenticatedAPIKey(t *testing.T) {
	a := newAPITest(t)
	key := a.issue(a.path, a.token, `["accounts:write"]`)
	req := httptest.NewRequest(http.MethodPost, accountsURL, strings.NewReader(`{"code":"1800","name":"Equipment","subtype":"fixed_asset"}`))
	req.RemoteAddr = "192.0.2.43:5250"
	req.Header.Set("Authorization", "Bearer "+key.Plaintext)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "API accounting fixture")
	result := httptest.NewRecorder()
	a.router.ServeHTTP(result, req)
	if result.Code != http.StatusCreated {
		t.Fatalf("create account = %d: %s", result.Code, result.Body)
	}
	row, err := a.app.FindFirstRecordByFilter("ll_audit_rows", "company = {:company} && action = 'account.created'",
		dbx.Params{"company": a.company.Id})
	if err != nil {
		t.Fatal(err)
	}
	if row.GetString("api_key_id") != key.ID || row.GetString("actor_ip") != "192.0.2.43" ||
		row.GetString("actor_user_agent") != "API accounting fixture" || strings.Contains(row.GetString("hash_input"), key.Plaintext) {
		t.Fatalf("API audit attribution mismatch: IP = %q, API key = %q, UA = %q",
			row.GetString("actor_ip"), row.GetString("api_key_id"), row.GetString("actor_user_agent"))
	}
}
