package postingtest

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/apis"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/documents"
	"github.com/compdani/lineledger/internal/ledger"
	"github.com/compdani/lineledger/internal/web"
	_ "github.com/compdani/lineledger/migrations"
)

type documentsInboxEnv struct {
	t        *testing.T
	app      core.App
	policy   *access.Access
	ledger   *ledger.Service
	docs     *documents.Service
	mux      http.Handler
	company  *core.Record
	owner    *core.Record
	ownerTok string
}

func newDocumentsInboxEnv(t *testing.T) *documentsInboxEnv {
	t.Helper()
	return newDocumentsInboxEnvWithConfig(t, documents.Config{
		AllowedExtensions:  []string{"pdf", "png", "jpg", "jpeg", "webp", "gif"},
		MaxBytes:           10 * 1024 * 1024,
		InboundSecret:      "test-inbound-secret",
		InboundDomain:      "inbox.example.test",
		InboundMaxBytes:    64 * 1024 * 1024,
		InboundAttachments: 25,
		InboundPerMinute:   60,
	})
}

func newDocumentsInboxEnvWithConfig(t *testing.T, config documents.Config) *documentsInboxEnv {
	t.Helper()
	app := core.NewBaseApp(core.BaseAppConfig{DataDir: migratedTemplate(t)})
	if err := app.Bootstrap(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = app.ClearBootstrap() })
	app.Settings().Logs.MaxDays = 0
	if err := app.RunAppMigrations(); err != nil {
		t.Fatal(err)
	}
	policy := access.New()
	router, err := apis.NewRouter(app)
	if err != nil {
		t.Fatal(err)
	}
	ledgerService := ledger.NewService(app, policy)
	service := documents.New(app, policy, ledgerService, config)
	web.RegisterAttachmentRoutes(router, policy)
	web.RegisterDocumentRoutes(router, policy, service)
	web.RegisterInboxRoutes(router, policy, service)
	web.RegisterInboundEmailRoutes(router, service)
	web.RegisterInboxEmailSettingsRoutes(router, policy, service)
	mux, err := router.BuildMux()
	if err != nil {
		t.Fatal(err)
	}
	env := &documentsInboxEnv{t: t, app: app, policy: policy, ledger: ledgerService, docs: service, mux: mux}
	env.company = env.saveRecord("companies", map[string]any{
		"name": "Juniper US", "slug": "juniper-us", "active": true, "address_country": "US",
		"currency_code": "USD", "timezone": "UTC", "fiscal_year_start_month": 1,
		"setup_completed_at": time.Now().UTC(),
	})
	env.owner, env.ownerTok = env.createStaff(env.company, "Alice Owner", "alice-owner@example.test", auth.RoleOwner, nil)
	env.owner.Set("current_company", env.company.Id)
	if err := app.Save(env.owner); err != nil {
		t.Fatal(err)
	}
	return env
}

func (e *documentsInboxEnv) saveRecord(collection string, fields map[string]any) *core.Record {
	e.t.Helper()
	col, err := e.app.FindCollectionByNameOrId(collection)
	if err != nil {
		e.t.Fatalf("find collection %s: %v", collection, err)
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

func (e *documentsInboxEnv) createStaff(company *core.Record, name, email string, role auth.CompanyRole, sections []string) (*core.Record, string) {
	e.t.Helper()
	user := e.saveRecord("users", map[string]any{
		"name": name, "email": email, "password": "Password!12345", "verified": true, "active": true,
	})
	memberFields := map[string]any{"company": company.Id, "user": user.Id, "role": string(role), "active": true}
	if len(sections) > 0 {
		memberFields["sections"] = sections
	}
	e.saveRecord("company_members", memberFields)
	for _, doc := range e.policy.Options().RequiredLegalDocs {
		e.saveRecord("legal_acceptances", map[string]any{
			"user": user.Id, "document_key": doc.Key, "version": doc.Version, "accepted_at": time.Now().UTC(),
		})
	}
	token, err := user.NewAuthToken()
	if err != nil {
		e.t.Fatal(err)
	}
	return user, token
}

func (e *documentsInboxEnv) insertAccount(publicID int64, code, name, typ, subtype string) *core.Record {
	e.t.Helper()
	return e.saveRecord("accounts", map[string]any{
		"public_id": publicID, "company": e.company.Id, "code": code, "name": name,
		"type": typ, "subtype": subtype, "normal_balance": map[string]string{
			"asset": "debit", "expense": "debit", "liability": "credit", "income": "credit",
		}[typ], "is_active": true, "is_system": false, "balance_cents": 0,
	})
}

func (e *documentsInboxEnv) insertContact(publicID int64, name string, vendor, employee bool) *core.Record {
	e.t.Helper()
	return e.saveRecord("contacts", map[string]any{
		"public_id": publicID, "company": e.company.Id, "display_name": name,
		"is_vendor": vendor, "is_employee": employee, "is_active": true,
	})
}

func (e *documentsInboxEnv) doJSON(method, path, body, token string, want int) *httptest.ResponseRecorder {
	e.t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	e.mux.ServeHTTP(rec, req)
	if rec.Code != want {
		e.t.Fatalf("%s %s: status=%d want %d; body=%s", method, path, rec.Code, want, rec.Body.String())
	}
	return rec
}

func (e *documentsInboxEnv) uploadFiles(path, field, token string, files map[string][]byte, want int) *httptest.ResponseRecorder {
	e.t.Helper()
	buffer := &bytes.Buffer{}
	writer := multipart.NewWriter(buffer)
	for name, data := range files {
		part, err := writer.CreateFormFile(field, name)
		if err != nil {
			e.t.Fatal(err)
		}
		if _, err := part.Write(data); err != nil {
			e.t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		e.t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, path, buffer)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	e.mux.ServeHTTP(rec, req)
	if rec.Code != want {
		e.t.Fatalf("upload %s: status=%d want %d; body=%s", path, rec.Code, want, rec.Body.String())
	}
	return rec
}

func (e *documentsInboxEnv) attachmentPath(documentType string, documentID int64) string {
	return web.APIPrefix + "/companies/" + e.company.GetString("slug") + "/attachments?document_type=" +
		documentType + "&document_id=" + strconv.FormatInt(documentID, 10)
}

func (e *documentsInboxEnv) markAllInboxNeedsReview() []*core.Record {
	e.t.Helper()
	records, err := e.app.FindRecordsByFilter("inbox_items", "company = {:company}", "", 0, 0, dbx.Params{"company": e.company.Id})
	if err != nil {
		e.t.Fatal(err)
	}
	for _, rec := range records {
		rec.Set("status", "needs_review")
		if err := e.app.Save(rec); err != nil {
			e.t.Fatal(err)
		}
	}
	return records
}

func readJSONBody[T any](t *testing.T, rec *httptest.ResponseRecorder) T {
	t.Helper()
	var out T
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode response %q: %v", rec.Body.String(), err)
	}
	return out
}

func downloadAttachment(t *testing.T, env *documentsInboxEnv, token, attachmentID string) (*http.Response, []byte) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, web.APIPrefix+"/companies/"+env.company.GetString("slug")+
		"/attachments/"+attachmentID+"/download", nil)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	env.mux.ServeHTTP(rec, req)
	return rec.Result(), rec.Body.Bytes()
}
