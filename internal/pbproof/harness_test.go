// Package pbproof contains disposable, executable proofs for the PocketBase
// migration plan (work item 02). Every file in this package is a test or test
// helper; it is not production scaffolding.
//
// The proofs run against the pinned PocketBase module using its native router,
// auth flows, rules, file API, and SQLite storage. Each test gets a cloned,
// disposable data directory and a capturing mailer.
package pbproof

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/pocketbase/apis"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tests"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/filesystem"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/security"
)

const (
	staffCollection     = "llproof_staff"
	portalCollection    = "llproof_portal_customer"
	companiesCollection = "llproof_companies"
	membersCollection   = "llproof_company_members"
	documentsCollection = "llproof_documents"
	notesCollection     = "llproof_notes"
	journalsCollection  = "llproof_journals"
	outboxCollection    = "llproof_outbox"
	entriesCollection   = "llproof_ledger_entries"
	countersCollection  = "llproof_counters"
	limitsCollection    = "llproof_limits"

	canonicalAppURL = "https://ledger.example.test"

	staffPassword  = "CorrectHorseBattery9!"
	portalPassword = "unused-random-password"

	staffTokenDuration  = 8 * time.Hour
	portalTokenDuration = time.Hour
)

var jwtRegexp = regexp.MustCompile(`[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+`)

type proofEnv struct {
	t   testing.TB
	app *tests.TestApp
	mux http.Handler

	staffCol     *core.Collection
	portalCol    *core.Collection
	companiesCol *core.Collection
	documentsCol *core.Collection
	journalsCol  *core.Collection
	outboxCol    *core.Collection
}

func newProofEnv(t testing.TB) *proofEnv {
	t.Helper()

	app, err := tests.NewTestApp()
	if err != nil {
		t.Fatalf("create disposable PocketBase test app: %v", err)
	}
	t.Cleanup(app.Cleanup)

	app.Settings().Meta.AppURL = canonicalAppURL
	app.Settings().Meta.SenderName = "LineLedger Proofs"
	app.Settings().Meta.SenderAddress = "proofs@ledger.example.test"
	if err := app.Save(app.Settings()); err != nil {
		t.Fatalf("save test settings: %v", err)
	}

	env := &proofEnv{t: t, app: app}
	env.createSchema()
	installAuthPolicyHooks(app)
	env.startRouter()

	return env
}

func (e *proofEnv) startRouter() {
	e.t.Helper()

	router, err := apis.NewRouter(e.app)
	if err != nil {
		e.t.Fatalf("build native PocketBase router: %v", err)
	}

	serveEvent := new(core.ServeEvent)
	serveEvent.App = e.app
	serveEvent.Router = router

	// This harness exercises HTTP and database behavior without the wall-clock scheduler.
	e.app.OnServe().Unbind("__pbCronStart__")
	if err := e.app.OnServe().Trigger(serveEvent, func(se *core.ServeEvent) error {
		return se.Next()
	}); err != nil {
		e.t.Fatalf("trigger serve hooks: %v", err)
	}

	mux, err := router.BuildMux()
	if err != nil {
		e.t.Fatalf("build router mux: %v", err)
	}
	e.mux = mux
}

// installAuthPolicyHooks models the two auth boundary rules from plan item 12:
// staff OTP verification requires a password-first MFA challenge for the same
// staff record, and app-user token refresh is disabled.
func installAuthPolicyHooks(app core.App) {
	app.OnRecordAuthWithOTPRequest(staffCollection).BindFunc(func(e *core.RecordAuthWithOTPRequestEvent) error {
		info, err := e.RequestInfo()
		if err != nil {
			return e.BadRequestError("Failed to read request context.", err)
		}

		mfaID, _ := info.Body["mfaId"].(string)
		if mfaID == "" {
			return e.BadRequestError("A password-first MFA challenge is required.", nil)
		}

		mfa, err := e.App.FindMFAById(mfaID)
		if err != nil ||
			mfa.RecordRef() != e.Record.Id ||
			mfa.CollectionRef() != e.Record.Collection().Id ||
			mfa.Method() != core.MFAMethodPassword ||
			mfa.HasExpired(e.Record.Collection().MFA.DurationTime()) {
			return e.BadRequestError("Invalid or expired MFA challenge.", err)
		}

		return e.Next()
	})

	app.OnRecordAuthRefreshRequest().BindFunc(func(e *core.RecordAuthRefreshRequestEvent) error {
		if e.Record.IsSuperuser() {
			return e.Next()
		}
		return e.ForbiddenError("App-user token refresh is disabled.", nil)
	})
}

func (e *proofEnv) createSchema() {
	e.t.Helper()

	staff := core.NewAuthCollection(staffCollection)
	staff.Fields.Add(
		&core.TextField{Name: "name", Max: 120, Required: true},
		&core.BoolField{Name: "active"},
		&core.BoolField{Name: "site_admin"},
	)
	staff.AuthRule = ptr("verified = true && active = true")
	staff.ListRule = ptr("id = @request.auth.id")
	staff.ViewRule = ptr("id = @request.auth.id")
	staff.PasswordAuth.Enabled = true
	staff.PasswordAuth.IdentityFields = []string{core.FieldNameEmail}
	staff.OTP.Enabled = true
	staff.OTP.Duration = 300
	staff.OTP.Length = 8
	staff.MFA.Enabled = true
	staff.MFA.Duration = 300
	staff.MFA.Rule = ""
	staff.AuthToken.Duration = int64(staffTokenDuration / time.Second)
	staff.FileToken.Duration = 300
	staff.AuthAlert.Enabled = false
	e.saveCollection(staff)
	e.staffCol = staff

	portal := core.NewAuthCollection(portalCollection)
	portal.Fields.Add(
		&core.TextField{Name: "name", Max: 120},
		&core.BoolField{Name: "active"},
		&core.BoolField{Name: "contact_linked"},
	)
	portal.AuthRule = ptr("verified = true && active = true && contact_linked = true")
	portal.ListRule = ptr("id = @request.auth.id")
	portal.ViewRule = ptr("id = @request.auth.id")
	portal.PasswordAuth.Enabled = false
	portal.OTP.Enabled = true
	portal.OTP.Duration = 300
	portal.OTP.Length = 8
	portal.MFA.Enabled = false
	portal.AuthToken.Duration = int64(portalTokenDuration / time.Second)
	portal.AuthAlert.Enabled = false
	e.saveCollection(portal)
	e.portalCol = portal

	companies := core.NewBaseCollection(companiesCollection)
	companies.Fields.Add(
		&core.TextField{Name: "name", Max: 120, Required: true},
		&core.RelationField{
			Name:         "members",
			CollectionId: staff.Id,
			MaxSelect:    999,
		},
	)
	companies.ListRule = ptr("members.id ?= @request.auth.id && @request.auth.active = true && @request.auth.verified = true")
	companies.ViewRule = ptr("members.id ?= @request.auth.id && @request.auth.active = true && @request.auth.verified = true")
	e.saveCollection(companies)
	e.companiesCol = companies

	members := core.NewBaseCollection(membersCollection)
	members.Fields.Add(
		&core.RelationField{Name: "company", CollectionId: companies.Id, Required: true, MaxSelect: 1},
		&core.RelationField{Name: "user", CollectionId: staff.Id, Required: true, MaxSelect: 1},
		&core.TextField{Name: "role", Max: 40},
		&core.BoolField{Name: "active"},
	)
	members.Indexes = append(members.Indexes,
		"CREATE UNIQUE INDEX `idx_llproof_company_members_company_user` ON `llproof_company_members` (`company`, `user`)",
	)
	members.ListRule = ptr("user = @request.auth.id && active = true && @request.auth.active = true")
	members.ViewRule = ptr("user = @request.auth.id && active = true && @request.auth.active = true")
	e.saveCollection(members)

	documents := core.NewBaseCollection(documentsCollection)
	documents.Fields.Add(
		&core.RelationField{Name: "company", CollectionId: companies.Id, Required: true, MaxSelect: 1},
		&core.TextField{Name: "title", Max: 200, Required: true},
		&core.NumberField{Name: "amount_cents", OnlyInt: true, Min: ptrFloat(0), Max: ptrFloat(9007199254740991)},
		&core.FileField{Name: "attachment", MaxSize: 1 << 20, MaxSelect: 1, Protected: true},
	)
	documents.ListRule = ptr("company.members.id ?= @request.auth.id && @request.auth.active = true && @request.auth.verified = true")
	documents.ViewRule = ptr("company.members.id ?= @request.auth.id && @request.auth.active = true && @request.auth.verified = true")
	e.saveCollection(documents)
	e.documentsCol = documents

	notes := core.NewBaseCollection(notesCollection)
	notes.Fields.Add(
		&core.RelationField{Name: "owner", CollectionId: staff.Id, Required: true, MaxSelect: 1},
		&core.RelationField{Name: "company", CollectionId: companies.Id, Required: true, MaxSelect: 1},
		&core.TextField{Name: "title", Max: 200, Required: true},
	)
	notes.ListRule = ptr("owner = @request.auth.id && @request.auth.active = true")
	notes.ViewRule = ptr("owner = @request.auth.id && @request.auth.active = true")
	e.saveCollection(notes)

	journals := core.NewBaseCollection(journalsCollection)
	journals.Fields.Add(
		&core.RelationField{Name: "company", CollectionId: companies.Id, Required: true, MaxSelect: 1},
		&core.TextField{Name: "memo", Max: 500},
		&core.TextField{Name: "idempotency_key", Max: 200, Required: true},
		&core.NumberField{Name: "amount_cents", OnlyInt: true},
	)
	journals.Indexes = append(journals.Indexes,
		"CREATE UNIQUE INDEX `idx_llproof_journals_idempotency` ON `llproof_journals` (`idempotency_key`)",
	)
	e.saveCollection(journals)
	e.journalsCol = journals

	outbox := core.NewBaseCollection(outboxCollection)
	outbox.Fields.Add(
		&core.RelationField{Name: "company", CollectionId: companies.Id, Required: true, MaxSelect: 1},
		&core.TextField{Name: "event_type", Max: 100, Required: true},
		&core.TextField{Name: "dedupe_key", Max: 200, Required: true},
		&core.TextField{Name: "payload", Max: 10000},
	)
	outbox.Indexes = append(outbox.Indexes,
		"CREATE UNIQUE INDEX `idx_llproof_outbox_dedupe` ON `llproof_outbox` (`dedupe_key`)",
	)
	e.saveCollection(outbox)
	e.outboxCol = outbox

	entries := core.NewBaseCollection(entriesCollection)
	entries.Fields.Add(
		&core.RelationField{Name: "company", CollectionId: companies.Id, Required: true, MaxSelect: 1},
		&core.TextField{Name: "account", Max: 100, Required: true},
		&core.NumberField{Name: "amount_cents", OnlyInt: true},
		&core.DateField{Name: "occurred_at", Required: true},
	)
	entries.Indexes = append(entries.Indexes,
		"CREATE INDEX `idx_llproof_ledger_company_account_date` ON `llproof_ledger_entries` (`company`, `account`, `occurred_at`)",
	)
	e.saveCollection(entries)

	counters := core.NewBaseCollection(countersCollection)
	counters.Fields.Add(
		&core.TextField{Name: "key", Max: 100, Required: true},
		&core.NumberField{Name: "value", OnlyInt: true},
	)
	counters.Indexes = append(counters.Indexes,
		"CREATE UNIQUE INDEX `idx_llproof_counters_key` ON `llproof_counters` (`key`)",
	)
	e.saveCollection(counters)

	limits := core.NewBaseCollection(limitsCollection)
	limits.Fields.Add(
		&core.TextField{Name: "note", Max: 20},
		&core.NumberField{Name: "amount_cents", OnlyInt: true, Min: ptrFloat(0), Max: ptrFloat(9007199254740991)},
	)
	limits.CreateRule = ptr("@request.auth.id != ''")
	e.saveCollection(limits)
}

func (e *proofEnv) saveCollection(c *core.Collection) {
	e.t.Helper()
	if err := e.app.Save(c); err != nil {
		e.t.Fatalf("save collection %q: %v", c.Name, err)
	}
}

// ---------------------------------------------------------------------------
// Records and HTTP helpers
// ---------------------------------------------------------------------------

func (e *proofEnv) createStaff(email string, active, verified bool) *core.Record {
	e.t.Helper()

	rec := core.NewRecord(e.staffCol)
	rec.Set("email", email)
	rec.Set("name", strings.Split(email, "@")[0])
	rec.Set("active", active)
	rec.SetPassword(staffPassword)
	rec.SetVerified(verified)
	if err := e.app.Save(rec); err != nil {
		e.t.Fatalf("create staff %q: %v", email, err)
	}
	return rec
}

func (e *proofEnv) createPortalAccount(email string, active, verified, linked bool) *core.Record {
	e.t.Helper()

	rec := core.NewRecord(e.portalCol)
	rec.Set("email", email)
	rec.Set("name", strings.Split(email, "@")[0])
	rec.Set("active", active)
	rec.Set("contact_linked", linked)
	rec.SetPassword(portalPassword)
	rec.SetVerified(verified)
	if err := e.app.Save(rec); err != nil {
		e.t.Fatalf("create portal account %q: %v", email, err)
	}
	return rec
}

func (e *proofEnv) createCompany(name string, members ...*core.Record) *core.Record {
	e.t.Helper()

	rec := core.NewRecord(e.companiesCol)
	rec.Set("name", name)
	if len(members) > 0 {
		ids := make([]string, 0, len(members))
		for _, m := range members {
			ids = append(ids, m.Id)
		}
		rec.Set("members", ids)
	}
	if err := e.app.Save(rec); err != nil {
		e.t.Fatalf("create company %q: %v", name, err)
	}
	return rec
}

func (e *proofEnv) createMembership(company, user *core.Record, role string, active bool) *core.Record {
	e.t.Helper()

	rec := core.NewRecord(e.mustCollection(membersCollection))
	rec.Set("company", company.Id)
	rec.Set("user", user.Id)
	rec.Set("role", role)
	rec.Set("active", active)
	if err := e.app.Save(rec); err != nil {
		e.t.Fatalf("create membership: %v", err)
	}
	return rec
}

func (e *proofEnv) createDocument(company *core.Record, title string, amount int64, content string) *core.Record {
	e.t.Helper()

	rec := core.NewRecord(e.documentsCol)
	rec.Set("company", company.Id)
	rec.Set("title", title)
	rec.Set("amount_cents", amount)
	if content != "" {
		file, err := filesystem.NewFileFromBytes([]byte(content), strings.ReplaceAll(strings.ToLower(title), " ", "-")+".txt")
		if err != nil {
			e.t.Fatalf("build test attachment: %v", err)
		}
		rec.Set("attachment", file)
	}
	if err := e.app.Save(rec); err != nil {
		e.t.Fatalf("create document %q: %v", title, err)
	}
	return rec
}

func (e *proofEnv) createNote(owner *core.Record, company *core.Record, title string) *core.Record {
	e.t.Helper()

	rec := core.NewRecord(e.mustCollection(notesCollection))
	rec.Set("owner", owner.Id)
	rec.Set("company", company.Id)
	rec.Set("title", title)
	if err := e.app.Save(rec); err != nil {
		e.t.Fatalf("create note %q: %v", title, err)
	}
	return rec
}

func (e *proofEnv) mustCollection(name string) *core.Collection {
	e.t.Helper()
	c, err := e.app.FindCachedCollectionByNameOrId(name)
	if err != nil {
		e.t.Fatalf("find collection %q: %v", name, err)
	}
	return c
}

type httpResult struct {
	status int
	body   []byte
	header http.Header
}

func (r httpResult) json(t *testing.T) map[string]any {
	t.Helper()
	out := map[string]any{}
	if len(r.body) > 0 {
		if err := json.Unmarshal(r.body, &out); err != nil {
			t.Fatalf("decode JSON response %q: %v", string(r.body), err)
		}
	}
	return out
}

func (e *proofEnv) do(method, path string, body any, token string) httpResult {
	e.t.Helper()

	var reader *bytes.Reader
	switch v := body.(type) {
	case nil:
		reader = bytes.NewReader(nil)
	case string:
		reader = bytes.NewReader([]byte(v))
	case []byte:
		reader = bytes.NewReader(v)
	default:
		raw, err := json.Marshal(body)
		if err != nil {
			e.t.Fatalf("encode request body: %v", err)
		}
		reader = bytes.NewReader(raw)
	}

	req := httptest.NewRequest(method, path, reader)
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", token)
	}

	rec := httptest.NewRecorder()
	e.mux.ServeHTTP(rec, req)
	res := rec.Result()
	defer res.Body.Close()

	raw := rec.Body.Bytes()
	return httpResult{status: res.StatusCode, body: raw, header: res.Header.Clone()}
}

func (e *proofEnv) expectStatus(t *testing.T, res httpResult, want int, label string) {
	t.Helper()
	if res.status != want {
		t.Fatalf("%s: expected status %d, got %d; body=%s", label, want, res.status, string(res.body))
	}
}

func (e *proofEnv) requestOTP(t *testing.T, collection, email string) string {
	t.Helper()

	e.app.TestMailer.Reset()
	res := e.do(http.MethodPost, "/api/collections/"+collection+"/request-otp", map[string]any{"email": email}, "")
	e.expectStatus(t, res, http.StatusOK, "request OTP")

	otpID, _ := res.json(t)["otpId"].(string)
	if otpID == "" {
		t.Fatalf("request OTP: response has no otpId: %s", string(res.body))
	}

	// PocketBase stamps the OTP's sentTo field from the background mailer
	// goroutine, after the message has already been captured. Native OTP
	// completion only marks the record verified when sentTo matches its
	// email, so redeeming the code the instant the mail appears can race that
	// write and leave the AuthRule (verified = true) denying with 403.
	// Wait for the OTP record itself to reflect the delivery before returning.
	e.waitForOTPSentTo(t, otpID, email, 3*time.Second)
	return otpID
}

func (e *proofEnv) waitForOTPSentTo(t *testing.T, otpID, email string, timeout time.Duration) {
	t.Helper()

	deadline := time.Now().Add(timeout)
	for {
		otp, err := e.app.FindOTPById(otpID)
		if err == nil && strings.EqualFold(otp.SentTo(), email) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for OTP %s sentTo %q to persist", otpID, email)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func (e *proofEnv) waitForMail(t *testing.T, to string, timeout time.Duration) string {
	t.Helper()

	deadline := time.Now().Add(timeout)
	for {
		messages := e.app.TestMailer.Messages()
		for i := len(messages) - 1; i >= 0; i-- {
			m := messages[i]
			for _, addr := range m.To {
				if strings.EqualFold(addr.Address, to) {
					return m.HTML
				}
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for captured mail to %s (captured=%d)", to, e.app.TestMailer.TotalSend())
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func otpFromMail(t *testing.T, html string) string {
	t.Helper()
	m := regexp.MustCompile(`<strong>(\d{4,10})</strong>`).FindStringSubmatch(html)
	if len(m) != 2 {
		t.Fatalf("cannot find OTP in captured mail: %s", html)
	}
	return m[1]
}

func tokenFromMail(t *testing.T, html, marker string) string {
	t.Helper()
	idx := strings.Index(html, marker)
	if idx < 0 {
		t.Fatalf("cannot find %q in captured mail: %s", marker, html)
	}
	token := jwtRegexp.FindString(html[idx:])
	if token == "" {
		t.Fatalf("cannot find token after %q in captured mail: %s", marker, html)
	}
	return token
}

func (e *proofEnv) signInStaff(t *testing.T, email string) string {
	t.Helper()
	return e.signInStaffWithPassword(t, email, staffPassword)
}

func (e *proofEnv) signInStaffWithPassword(t *testing.T, email, password string) string {
	t.Helper()

	res := e.do(http.MethodPost, "/api/collections/"+staffCollection+"/auth-with-password", map[string]any{
		"identity": email,
		"password": password,
	}, "")
	e.expectStatus(t, res, http.StatusUnauthorized, "staff password first factor")
	mfaID, _ := res.json(t)["mfaId"].(string)
	if mfaID == "" {
		t.Fatalf("staff password first factor: response has no mfaId: %s", string(res.body))
	}

	otpID := e.requestOTP(t, staffCollection, email)
	mail := e.waitForMail(t, email, 3*time.Second)
	code := otpFromMail(t, mail)

	res = e.do(http.MethodPost, "/api/collections/"+staffCollection+"/auth-with-otp", map[string]any{
		"otpId":    otpID,
		"password": code,
		"mfaId":    mfaID,
	}, "")
	e.expectStatus(t, res, http.StatusOK, "staff OTP second factor")

	return authToken(t, res)
}

func (e *proofEnv) signInPortal(t *testing.T, email string) string {
	t.Helper()

	otpID := e.requestOTP(t, portalCollection, email)
	mail := e.waitForMail(t, email, 3*time.Second)
	code := otpFromMail(t, mail)

	res := e.do(http.MethodPost, "/api/collections/"+portalCollection+"/auth-with-otp", map[string]any{
		"otpId":    otpID,
		"password": code,
	}, "")
	e.expectStatus(t, res, http.StatusOK, "portal OTP auth")

	return authToken(t, res)
}

func authToken(t *testing.T, res httpResult) string {
	t.Helper()
	token, _ := res.json(t)["token"].(string)
	if token == "" {
		t.Fatalf("auth response has no token: %s", string(res.body))
	}
	return token
}

func tokenClaims(t *testing.T, token string) map[string]any {
	t.Helper()
	claims, err := security.ParseUnverifiedJWT(token)
	if err != nil {
		t.Fatalf("parse token claims: %v", err)
	}
	return claims
}

func (e *proofEnv) fileToken(t *testing.T, token string) string {
	t.Helper()
	res := e.do(http.MethodPost, "/api/files/token", nil, token)
	e.expectStatus(t, res, http.StatusOK, "issue protected file token")
	fileToken, _ := res.json(t)["token"].(string)
	if fileToken == "" {
		t.Fatalf("file token response has no token: %s", string(res.body))
	}
	return fileToken
}

func ptr(s string) *string { return &s }

func ptrFloat(f float64) *float64 { return &f }
