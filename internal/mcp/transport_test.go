package mcp

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/pocketbase/apis"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/pbtest"
	_ "github.com/compdani/lineledger/migrations"
)

type testMCP struct {
	t       *testing.T
	app     core.App
	handler http.Handler
	company *core.Record
	owner   *core.Record
}

func newTestMCP(t *testing.T) *testMCP {
	t.Helper()
	app := core.NewBaseApp(core.BaseAppConfig{DataDir: pbtest.Dir(t)})
	if err := app.Bootstrap(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = app.ClearBootstrap() })
	if err := app.RunAppMigrations(); err != nil {
		t.Fatal(err)
	}
	app.Settings().Meta.AppURL = "https://books.test"
	r, err := apis.NewRouter(app)
	if err != nil {
		t.Fatal(err)
	}
	RegisterRoutes(r, access.New())
	handler, err := r.BuildMux()
	if err != nil {
		t.Fatal(err)
	}
	f := &testMCP{t: t, app: app, handler: handler}
	f.company = f.save("companies", map[string]any{
		"name": "First Company", "slug": "first", "active": true, "setup_completed_at": time.Now().UTC(),
		"currency_code": "USD", "timezone": "America/Chicago", "fiscal_year_start_month": 1,
	})
	f.owner = f.save("users", map[string]any{
		"name": "Owner", "email": "owner@example.test", "password": "Fixture!12345", "verified": true, "active": true,
	})
	return f
}

func (f *testMCP) save(collection string, fields map[string]any) *core.Record {
	f.t.Helper()
	col, err := f.app.FindCollectionByNameOrId(collection)
	if err != nil {
		f.t.Fatal(err)
	}
	rec := core.NewRecord(col)
	for name, value := range fields {
		rec.Set(name, value)
	}
	if err := f.app.Save(rec); err != nil {
		f.t.Fatal(err)
	}
	return rec
}

func (f *testMCP) credential(seed byte, abilities []string, expiry, revoked time.Time) string {
	f.t.Helper()
	raw := make([]byte, 32)
	raw[0] = seed
	key := "ll_live_" + base64.RawURLEncoding.EncodeToString(raw)
	sum := sha256.Sum256([]byte(key))
	f.save("company_api_keys", map[string]any{
		"company": f.company.Id, "created_by": f.owner.Id, "label": "Connector",
		"token_hash": hex.EncodeToString(sum[:]), "last_four": key[len(key)-4:],
		"abilities": abilities, "expires_at": expiry, "revoked_at": revoked,
	})
	return key
}

func (f *testMCP) request(method, path, key, body string, change func(*http.Request), want int) *httptest.ResponseRecorder {
	f.t.Helper()
	r := httptest.NewRequest(method, "https://books.test"+path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Accept", "application/json, text/event-stream")
	if key != "" {
		r.Header.Set("Authorization", "Bearer "+key)
	}
	if change != nil {
		change(r)
	}
	w := httptest.NewRecorder()
	f.handler.ServeHTTP(w, r)
	if w.Code != want {
		f.t.Fatalf("%s %s: got status %d want %d (%s)", method, path, w.Code, want, w.Body.String())
	}
	return w
}

func TestAPIKeyTransports(t *testing.T) {
	f := newTestMCP(t)
	key := f.credential(1, []string{"*"}, time.Time{}, time.Time{})
	expired := f.credential(2, []string{"*"}, time.Now().Add(-time.Hour), time.Time{})
	revoked := f.credential(3, []string{"*"}, time.Time{}, time.Now())
	const initialize = `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`
	for path, name := range map[string]string{QAPath: "LineLedger Business Q&A", ActionsPath: "LineLedger Business Actions"} {
		t.Run(path, func(t *testing.T) {
			for _, method := range []string{http.MethodGet, http.MethodDelete, http.MethodPut} {
				w := f.request(method, path, key, "", nil, http.StatusMethodNotAllowed)
				if w.Header().Get("Allow") != "POST" {
					t.Fatal("missing Allow header")
				}
			}
			for _, denied := range []string{"", "invalid", expired, revoked} {
				w := f.request(http.MethodPost, path, denied, initialize, nil, http.StatusUnauthorized)
				if w.Header().Get("WWW-Authenticate") == "" {
					t.Fatal("missing auth challenge")
				}
			}
			w := f.request(http.MethodPost, path, key, initialize, nil, http.StatusOK)
			var response struct {
				Result struct {
					ProtocolVersion string                `json:"protocolVersion"`
					ServerInfo      struct{ Name string } `json:"serverInfo"`
				}
			}
			if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil ||
				response.Result.ProtocolVersion != "2025-06-18" || response.Result.ServerInfo.Name != name {
				t.Fatalf("unexpected initialize reply: %s", w.Body.String())
			}
			f.request(http.MethodPost, path, key, `{"jsonrpc":"2.0","method":"notifications/initialized"}`, nil, http.StatusAccepted)
		})
	}
}

func TestTransportRequestBoundary(t *testing.T) {
	f := newTestMCP(t)
	key := f.credential(1, []string{"*"}, time.Time{}, time.Time{})
	const ping = `{"jsonrpc":"2.0","id":1,"method":"ping"}`
	for _, change := range []func(*http.Request){
		func(r *http.Request) { r.Host = "attacker.test"; r.Header.Set("X-Forwarded-Host", "books.test") },
		func(r *http.Request) { r.Header.Set("Origin", "https://books.test.attacker.test") },
		func(r *http.Request) { r.Header.Set("Origin", "null") },
		func(r *http.Request) {
			r.Header.Add("Origin", "https://books.test")
			r.Header.Add("Origin", "https://books.test")
		},
	} {
		f.request(http.MethodPost, QAPath, key, ping, change, http.StatusForbidden)
	}
	f.request(http.MethodPost, QAPath, key, ping, func(r *http.Request) { r.Header.Set("Origin", "https://books.test") }, http.StatusOK)
	big := strings.Repeat(" ", maxBodyBytes+1)
	f.request(http.MethodPost, QAPath, key, big, nil, http.StatusRequestEntityTooLarge)
	f.request(http.MethodPost, QAPath, key, big, func(r *http.Request) { r.ContentLength = -1 }, http.StatusRequestEntityTooLarge)
	f.request(http.MethodPost, QAPath+"?access_token=invalid", key, ping, nil, http.StatusBadRequest)
	f.request(http.MethodPost, QAPath, key, ping, func(r *http.Request) { r.Header.Set("Content-Type", "text/plain") }, http.StatusUnsupportedMediaType)
	f.request(http.MethodPost, QAPath, key, `{"jsonrpc":"2.0","id":false,"method":"ping"}`, nil, http.StatusBadRequest)
}

func TestStatelessProtocolHeaders(t *testing.T) {
	f := newTestMCP(t)
	key := f.credential(1, []string{"*"}, time.Time{}, time.Time{})
	const call = `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"company-profile-tool","_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28"}}}`
	f.request(http.MethodPost, QAPath, key, call, func(r *http.Request) {
		r.Header.Set("MCP-Protocol-Version", latestVersion)
		r.Header.Set("Mcp-Method", "tools/call")
		r.Header.Set("Mcp-Name", "company-profile-tool")
	}, http.StatusOK)
	w := f.request(http.MethodPost, QAPath, key, call, func(r *http.Request) {
		r.Header.Set("MCP-Protocol-Version", latestVersion)
		r.Header.Set("Mcp-Method", "tools/call")
	}, http.StatusBadRequest)
	if !strings.Contains(w.Body.String(), `"code":-32020`) {
		t.Fatalf("unexpected reply: %s", w.Body.String())
	}
}
