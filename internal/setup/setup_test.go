package setup_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"ganigeorgiev.com/pocketbase/pocketbase/apis"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/ops"
	"github.com/compdani/lineledger/internal/pbtest"
	"github.com/compdani/lineledger/internal/setup"
	_ "github.com/compdani/lineledger/migrations"
)

type env struct {
	t      *testing.T
	app    core.App
	server *httptest.Server
	super  string
	staff  string
}

func newEnv(t *testing.T, vars map[string]string) *env {
	t.Helper()
	app := core.NewBaseApp(core.BaseAppConfig{DataDir: pbtest.Dir(t)})
	app.OnServe().Unbind("__pbCronStart__")
	if err := app.Bootstrap(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = app.ClearBootstrap() })
	app.Settings().Logs.MaxDays = 0
	if err := app.RunAppMigrations(); err != nil {
		t.Fatal(err)
	}
	setup.Register(app, func(name string) (string, bool) {
		value, ok := vars[name]
		return value, ok
	})
	router, err := apis.NewRouter(app)
	if err != nil {
		t.Fatal(err)
	}
	var mux http.Handler
	if err := app.OnServe().Trigger(&core.ServeEvent{App: app, Router: router}, func(e *core.ServeEvent) error {
		built, err := e.Router.BuildMux()
		mux = built
		return err
	}); err != nil {
		t.Fatal(err)
	}
	e := &env{t: t, app: app, server: httptest.NewServer(mux)}
	t.Cleanup(e.server.Close)

	supers, _ := app.FindCollectionByNameOrId(core.CollectionNameSuperusers)
	super := core.NewRecord(supers)
	super.SetEmail("root@example.test")
	super.SetPassword("RootPassword123!")
	if err := app.Save(super); err != nil {
		t.Fatal(err)
	}
	e.super, _ = super.NewAuthToken()

	users, _ := app.FindCollectionByNameOrId("users")
	staff := core.NewRecord(users)
	staff.SetEmail("staff@example.test")
	staff.SetPassword("CorrectHorseBattery9!")
	staff.Set("name", "Staff")
	staff.Set("verified", true)
	staff.Set("active", true)
	if err := app.Save(staff); err != nil {
		t.Fatal(err)
	}
	e.staff, _ = staff.NewAuthToken()
	return e
}

func (e *env) do(method, path string, body any, token string) (int, map[string]any) {
	e.t.Helper()
	var reader *bytes.Reader
	if body != nil {
		raw, _ := json.Marshal(body)
		reader = bytes.NewReader(raw)
	} else {
		reader = bytes.NewReader(nil)
	}
	req, _ := http.NewRequest(method, e.server.URL+path, reader)
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", token)
	}
	res, err := e.server.Client().Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer res.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(res.Body).Decode(&out)
	return res.StatusCode, out
}

func settingsBody(state map[string]any) map[string]any {
	settings := state["settings"].(map[string]any)
	smtp := settings["smtp"].(map[string]any)
	delete(smtp, "hasPassword")
	return settings
}

func TestSetupIsForSuperusersOnly(t *testing.T) {
	e := newEnv(t, nil)
	if status, _ := e.do(http.MethodGet, setup.APIPath, nil, ""); status != http.StatusUnauthorized {
		t.Fatalf("anonymous setup = %d", status)
	}
	if status, _ := e.do(http.MethodGet, setup.APIPath, nil, e.staff); status != http.StatusForbidden {
		t.Fatalf("staff setup = %d", status)
	}
	if status, _ := e.do(http.MethodPost, setup.APIPath+"/site-admin",
		map[string]any{"name": "X", "email": "x@example.test", "password": "CorrectHorseBattery9!"}, e.staff); status != http.StatusForbidden {
		t.Fatalf("staff created a site admin: %d", status)
	}
	res, err := e.server.Client().Get(e.server.URL + "/_/extensions.js")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var script bytes.Buffer
	_, _ = script.ReadFrom(res.Body)
	if res.StatusCode != http.StatusOK || !strings.Contains(script.String(), "juniper-setup") {
		t.Fatalf("dashboard extension script = %d", res.StatusCode)
	}
}

func TestSetupSavesSMTPAndTheEnvironmentWins(t *testing.T) {
	e := newEnv(t, map[string]string{ops.EnvSMTPPort: "2525"})
	status, state := e.do(http.MethodGet, setup.APIPath, nil, e.super)
	if status != http.StatusOK {
		t.Fatalf("get setup = %d %v", status, state)
	}
	if state["locked"].(map[string]any)["smtp.port"] != ops.EnvSMTPPort {
		t.Fatalf("locked = %v", state["locked"])
	}
	body := settingsBody(state)
	body["publicUrl"] = "http://127.0.0.1:8090"
	body["appName"] = "Juniper Tally"
	body["senderName"] = "Books"
	body["senderAddress"] = "books@example.test"
	body["superuserIps"] = []string{}
	smtp := body["smtp"].(map[string]any)
	smtp["enabled"] = true
	smtp["host"] = "smtp.example.test"
	smtp["port"] = 587
	smtp["username"] = "mailer"
	smtp["password"] = "relay-secret"
	status, state = e.do(http.MethodPut, setup.APIPath, body, e.super)
	if status != http.StatusOK {
		t.Fatalf("save setup = %d %v", status, state)
	}
	got := e.app.Settings().SMTP
	if !got.Enabled || got.Host != "smtp.example.test" || got.Port != 2525 || got.Password != "relay-secret" {
		t.Fatalf("saved SMTP = %+v", got)
	}
	if strings.Contains(state["report"].(string), "relay-secret") {
		t.Fatal("the report shows the SMTP password")
	}
	if s := state["settings"].(map[string]any)["smtp"].(map[string]any); s["password"] != nil || s["hasPassword"] != true {
		t.Fatalf("setup state exposes or loses the password: %v", s)
	}

	// A blank password keeps the saved one.
	body = settingsBody(state)
	body["smtp"].(map[string]any)["password"] = ""
	if status, state = e.do(http.MethodPut, setup.APIPath, body, e.super); status != http.StatusOK {
		t.Fatalf("resave = %d %v", status, state)
	}
	if e.app.Settings().SMTP.Password != "relay-secret" {
		t.Fatal("a blank password cleared the saved one")
	}

	// An allowlist without the caller's address would lock them out.
	body["superuserIps"] = []string{"203.0.113.9"}
	if status, _ := e.do(http.MethodPut, setup.APIPath, body, e.super); status != http.StatusBadRequest {
		t.Fatalf("lockout allowlist = %d", status)
	}
	if len(e.app.Settings().SuperuserIPs) != 0 {
		t.Fatal("lockout allowlist was saved")
	}
}

func TestSetupCreatesTheFirstSiteAdminOnce(t *testing.T) {
	e := newEnv(t, nil)
	admin := map[string]any{"name": "Ada Admin", "email": "ada@example.test", "password": "CorrectHorseBattery9!"}
	if status, out := e.do(http.MethodPost, setup.APIPath+"/site-admin", admin, e.super); status != http.StatusCreated {
		t.Fatalf("create site admin = %d %v", status, out)
	}
	user, err := e.app.FindAuthRecordByEmail("users", "ada@example.test")
	if err != nil || !user.GetBool("site_admin") || !user.Verified() || !user.ValidatePassword("CorrectHorseBattery9!") {
		t.Fatalf("site admin = %v, %v", user, err)
	}
	admin["email"] = "second@example.test"
	if status, _ := e.do(http.MethodPost, setup.APIPath+"/site-admin", admin, e.super); status != http.StatusBadRequest {
		t.Fatalf("second site admin = %d", status)
	}
	if _, state := e.do(http.MethodGet, setup.APIPath, nil, e.super); state["siteAdmin"].(map[string]any)["exists"] != true {
		t.Fatalf("site admin state = %v", state["siteAdmin"])
	}
}

func TestSetupSignInOptionsKeepSelfRegistrationOff(t *testing.T) {
	e := newEnv(t, nil)
	options := map[string]any{"passkeys": true, "oauth2Server": true}
	if status, _ := e.do(http.MethodPut, setup.APIPath+"/sign-in", options, e.super); status != http.StatusBadRequest {
		t.Fatalf("server on with no apps = %d", status)
	}
	users, _ := e.app.FindCollectionByNameOrId("users")
	users.OAuth2Server.Clients = []core.OAuth2ServerClient{{
		Id: "crm-app", Name: "CRM", Public: true, RedirectURIs: []string{"https://crm.example.test/callback"},
	}}
	if err := e.app.Save(users); err != nil {
		t.Fatal(err)
	}
	status, state := e.do(http.MethodPut, setup.APIPath+"/sign-in", options, e.super)
	if status != http.StatusOK {
		t.Fatalf("save sign-in = %d %v", status, state)
	}
	users, _ = e.app.FindCollectionByNameOrId("users")
	if !users.Passkey.Enabled || !users.OAuth2Server.Enabled || users.OAuth2Server.Registration.Enabled || users.OAuth2Server.RootDiscovery {
		t.Fatalf("sign-in options = passkey %v server %+v", users.Passkey.Enabled, users.OAuth2Server)
	}
}
