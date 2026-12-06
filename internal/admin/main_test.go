package admin_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/pocketbase/apis"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/admin"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/companies"
	"github.com/compdani/lineledger/internal/ledger"
	"github.com/compdani/lineledger/internal/pbtest"
	"github.com/compdani/lineledger/internal/web"
)

type testEnv struct {
	t       *testing.T
	app     core.App
	policy  *access.Access
	service *admin.Service
	mux     http.Handler
	server  *httptest.Server
	company *core.Record
	owner   *core.Record
	ownerTk string
	admin   *core.Record
	adminTk string
}

func newEnv(t *testing.T) *testEnv {
	return newEnvWithSupport(t, true)
}

func newEnvWithSupport(t *testing.T, supportEnabled bool) *testEnv {
	t.Helper()
	app := core.NewBaseApp(core.BaseAppConfig{DataDir: pbtest.Dir(t)})
	app.OnServe().Unbind("__pbCronStart__")
	if err := app.Bootstrap(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = app.ClearBootstrap() })
	app.Settings().Logs.MaxDays = 0
	app.Settings().Meta.AppURL = "https://books.test"
	app.Settings().Meta.SenderAddress = "sender@example.test"
	app.Settings().Meta.SenderName = "Books"
	if err := app.RunAppMigrations(); err != nil {
		t.Fatal(err)
	}
	policy := access.New()
	service := admin.New(app, policy, admin.Settings{SupportEnabled: &supportEnabled})
	router, err := apis.NewRouter(app)
	if err != nil {
		t.Fatal(err)
	}
	admin.RegisterRoutes(router, service)
	web.RegisterCompanyRoutes(router, policy, companies.New(app, policy))
	web.RegisterWorkspaceRoutes(router, policy, service.WorkspaceSupport)
	web.RegisterPayrollRoutes(router, policy, ledger.NewService(app, policy))
	mux, err := router.BuildMux()
	if err != nil {
		t.Fatal(err)
	}
	env := &testEnv{t: t, app: app, policy: policy, service: service, mux: mux}
	env.server = httptest.NewServer(mux)
	t.Cleanup(env.server.Close)
	env.company = env.save("companies", map[string]any{
		"name": "Acme Books", "slug": "acme", "active": true, "currency_code": "USD",
		"timezone": "UTC", "fiscal_year_start_month": 1, "setup_completed_at": time.Now().UTC(),
		"address_country": "US",
	})
	env.owner, env.ownerTk = env.staff("Olive Owner", "olive@example.test", false, true)
	env.member(env.company, env.owner, auth.RoleOwner, nil)
	env.owner.Set("current_company", env.company.Id)
	if err := env.app.Save(env.owner); err != nil {
		t.Fatal(err)
	}
	env.admin, env.adminTk = env.staff("Ada Admin", "ada@example.test", true, true)
	env.member(env.company, env.admin, auth.RoleOwner, nil)
	env.stepUp(env.admin, env.adminTk)
	return env
}

func (e *testEnv) save(collection string, fields map[string]any) *core.Record {
	e.t.Helper()
	col, err := e.app.FindCollectionByNameOrId(collection)
	if err != nil {
		e.t.Fatalf("find %s: %v", collection, err)
	}
	rec := core.NewRecord(col)
	for key, value := range fields {
		rec.Set(key, value)
	}
	if err := e.app.Save(rec); err != nil {
		e.t.Fatalf("save %s: %v", collection, err)
	}
	return rec
}

func (e *testEnv) staff(name, email string, admin, verified bool) (*core.Record, string) {
	e.t.Helper()
	rec := e.save("users", map[string]any{
		"name": name, "email": email, "password": "CorrectHorseBattery9!",
		"verified": verified, "active": true, "site_admin": admin,
	})
	token, err := rec.NewAuthToken()
	if err != nil {
		e.t.Fatal(err)
	}
	return rec, token
}

func (e *testEnv) member(company, user *core.Record, role auth.CompanyRole, sections []string) {
	e.t.Helper()
	fields := map[string]any{"company": company.Id, "user": user.Id, "role": string(role), "active": true}
	if len(sections) > 0 {
		fields["sections"] = sections
	}
	e.save("company_members", fields)
	e.acceptLegal(user)
}

func (e *testEnv) acceptLegal(user *core.Record) {
	e.t.Helper()
	for _, doc := range e.policy.Options().RequiredLegalDocs {
		e.save("legal_acceptances", map[string]any{
			"user": user.Id, "document_key": doc.Key, "version": doc.Version, "accepted_at": time.Now().UTC(),
		})
	}
}

func (e *testEnv) stepUp(user *core.Record, token string) {
	e.t.Helper()
	if err := auth.RecordStaffPasswordConfirmed(e.app, user, token); err != nil {
		e.t.Fatal(err)
	}
}

func (e *testEnv) do(method, path, body, token string) (int, []byte) {
	e.t.Helper()
	req, err := http.NewRequest(method, e.server.URL+path, strings.NewReader(body))
	if err != nil {
		e.t.Fatal(err)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	res, err := e.server.Client().Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer res.Body.Close()
	var buf bytes.Buffer
	_, _ = buf.ReadFrom(res.Body)
	return res.StatusCode, buf.Bytes()
}

func (e *testEnv) expect(method, path, body, token string, want int) []byte {
	e.t.Helper()
	status, payload := e.do(method, path, body, token)
	if status != want {
		e.t.Fatalf("%s %s = %d, want %d; body=%s", method, path, status, want, payload)
	}
	return payload
}

func decode[T any](t *testing.T, payload []byte) T {
	t.Helper()
	var out T
	if err := json.Unmarshal(payload, &out); err != nil {
		t.Fatalf("decode %s: %v", payload, err)
	}
	return out
}

func (e *testEnv) find(collection, id string) *core.Record {
	e.t.Helper()
	rec, err := e.app.FindRecordById(collection, id)
	if err != nil {
		e.t.Fatalf("find %s/%s: %v", collection, id, err)
	}
	return rec
}

func (e *testEnv) count(collection, filter string) int {
	e.t.Helper()
	var count int
	if err := e.app.DB().NewQuery("SELECT COUNT(*) FROM " + collection + " WHERE " + filter).Row(&count); err != nil {
		e.t.Fatal(err)
	}
	return count
}

func nowUTC() time.Time { return time.Now().UTC() }
