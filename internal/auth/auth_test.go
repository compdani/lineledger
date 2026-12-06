package auth_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"ganigeorgiev.com/pocketbase/pocketbase/apis"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	_ "ganigeorgiev.com/pocketbase/pocketbase/migrations"
	"ganigeorgiev.com/pocketbase/pocketbase/tests"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/hook"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/security"

	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/pbtest"
	"github.com/compdani/lineledger/internal/web"
	_ "github.com/compdani/lineledger/migrations"
)

const (
	testAppURL       = "https://ledger.example.test"
	testStaffPass    = "CorrectHorseBattery9!"
	testNewStaffPass = "FreshBatteryHorse11!"
)

var (
	otpCodeRe  = regexp.MustCompile(`<strong>(\d{4,10})</strong>`)
	jwtTokenRe = regexp.MustCompile(`[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+`)
)

type testEnv struct {
	t      testing.TB
	app    *core.BaseApp
	mailer *tests.TestMailer
	mux    http.Handler
}

func newTestEnv(t testing.TB, opts ...auth.Options) *testEnv {
	t.Helper()

	app := core.NewBaseApp(core.BaseAppConfig{
		DataDir: pbtest.Dir(t),
	})
	if err := app.Bootstrap(); err != nil {
		t.Fatalf("bootstrap fresh temp app: %v", err)
	}
	if err := app.RunAppMigrations(); err != nil {
		t.Fatalf("run phase 1 app migrations: %v", err)
	}
	if err := app.ReloadCachedCollections(); err != nil {
		t.Fatalf("reload cached collections: %v", err)
	}

	app.Settings().Meta.AppName = "LineLedger"
	app.Settings().Meta.AppURL = testAppURL
	app.Settings().Meta.SenderName = "LineLedger Auth"
	app.Settings().Meta.SenderAddress = "no-reply@ledger.example.test"
	app.Settings().Logs.MaxDays = 0
	app.Settings().TrustedProxy.Headers = []string{"X-Forwarded-For"}
	if err := app.Save(app.Settings()); err != nil {
		t.Fatalf("save test settings: %v", err)
	}

	capturedMailer := &tests.TestMailer{}
	app.OnMailerSend().Bind(&hook.Handler[*core.MailerEvent]{
		Func: func(e *core.MailerEvent) error {
			e.Mailer = capturedMailer
			return e.Next()
		},
		Priority: -99999,
	})

	app.OnServe().BindFunc(func(e *core.ServeEvent) error {
		if err := web.RegisterSPA(e.Router, fstest.MapFS{"index.html": {Data: []byte("<html>LineLedger</html>")}}); err != nil {
			return err
		}
		return e.Next()
	})

	if len(opts) > 0 {
		auth.RegisterWithOptions(app, opts[0])
	} else {
		auth.Register(app)
	}

	t.Cleanup(func() {
		_ = app.ClearBootstrap()
		capturedMailer.Reset()
	})

	router, err := apis.NewRouter(app)
	if err != nil {
		t.Fatalf("build PocketBase router: %v", err)
	}
	serveEvent := new(core.ServeEvent)
	serveEvent.App = app
	serveEvent.Router = router
	// This harness exercises HTTP and database behavior without the wall-clock scheduler.
	app.OnServe().Unbind("__pbCronStart__")
	if err := app.OnServe().Trigger(serveEvent, func(se *core.ServeEvent) error {
		return se.Next()
	}); err != nil {
		t.Fatalf("trigger serve hooks: %v", err)
	}
	mux, err := router.BuildMux()
	if err != nil {
		t.Fatalf("build router mux: %v", err)
	}

	return &testEnv{
		t:      t,
		app:    app,
		mailer: capturedMailer,
		mux:    mux,
	}
}

type httpRes struct {
	status int
	body   []byte
	header http.Header
}

func (r httpRes) json(t testing.TB) map[string]any {
	t.Helper()
	out := map[string]any{}
	if len(r.body) > 0 {
		if err := json.Unmarshal(r.body, &out); err != nil {
			t.Fatalf("decode JSON %q: %v", string(r.body), err)
		}
	}
	return out
}

func (e *testEnv) do(method, path string, body any, token string) httpRes {
	return e.doWithHeaders(method, path, body, token, nil)
}

func (e *testEnv) doWithHeaders(method, path string, body any, token string, headers map[string]string) httpRes {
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
			e.t.Fatalf("marshal body: %v", err)
		}
		reader = bytes.NewReader(raw)
	}

	req := httptest.NewRequest(method, path, reader)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "LineLedgerTest/1.0")
	req.RemoteAddr = "198.51.100.10:12345"
	if token != "" {
		req.Header.Set("Authorization", token)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}

	rec := httptest.NewRecorder()
	e.mux.ServeHTTP(rec, req)
	res := rec.Result()
	defer res.Body.Close()

	return httpRes{
		status: res.StatusCode,
		body:   rec.Body.Bytes(),
		header: res.Header.Clone(),
	}
}

func expectStatus(t testing.TB, res httpRes, want int, label string) {
	t.Helper()
	if res.status != want {
		t.Fatalf("%s: status = %d, want %d; body=%s", label, res.status, want, string(res.body))
	}
}

func (e *testEnv) createStaff(email string, active, verified bool) *core.Record {
	e.t.Helper()
	col, err := e.app.FindCachedCollectionByNameOrId(auth.CollectionUsers)
	if err != nil {
		e.t.Fatal(err)
	}
	rec := core.NewRecord(col)
	rec.SetEmail(email)
	rec.Set("name", strings.Split(email, "@")[0])
	rec.Set("active", active)
	rec.SetPassword(testStaffPass)
	rec.SetVerified(verified)
	if err := e.app.Save(rec); err != nil {
		e.t.Fatalf("create staff %q: %v", email, err)
	}
	return rec
}

func (e *testEnv) createCompany(name, slug string, active bool) *core.Record {
	e.t.Helper()
	col, err := e.app.FindCachedCollectionByNameOrId(auth.CollectionCompanies)
	if err != nil {
		e.t.Fatal(err)
	}
	rec := core.NewRecord(col)
	rec.Set("name", name)
	rec.Set("slug", slug)
	rec.Set("fiscal_year_start_month", 1)
	rec.Set("active", active)
	if err := e.app.Save(rec); err != nil {
		e.t.Fatalf("create company %q: %v", slug, err)
	}
	return rec
}

func (e *testEnv) createMembership(companyID, userID string, role auth.CompanyRole, sections []auth.Section, active bool) *core.Record {
	e.t.Helper()
	col, err := e.app.FindCachedCollectionByNameOrId(auth.CollectionCompanyMembers)
	if err != nil {
		e.t.Fatal(err)
	}
	rec := core.NewRecord(col)
	rec.Set("company", companyID)
	rec.Set("user", userID)
	rec.Set("role", string(role))
	secVals := make([]string, 0, len(sections))
	for _, s := range sections {
		secVals = append(secVals, string(s))
	}
	rec.Set("sections", secVals)
	rec.Set("active", active)
	if err := e.app.Save(rec); err != nil {
		e.t.Fatalf("create membership: %v", err)
	}
	return rec
}

func (e *testEnv) latestSecurityEvent(name string) *core.Record {
	e.t.Helper()
	records, err := e.app.FindRecordsByFilter(auth.CollectionSecurityEvents, "event = {:event}", "-recorded_at", 1, 0, map[string]any{"event": name})
	if err != nil || len(records) == 0 {
		return nil
	}
	return records[0]
}

func (e *testEnv) createSuperuser(email, password string) *core.Record {
	e.t.Helper()
	col, err := e.app.FindCachedCollectionByNameOrId(core.CollectionNameSuperusers)
	if err != nil {
		e.t.Fatal(err)
	}
	rec := core.NewRecord(col)
	rec.SetEmail(email)
	rec.SetPassword(password)
	if err := e.app.Save(rec); err != nil {
		e.t.Fatalf("create superuser: %v", err)
	}
	return rec
}

func (e *testEnv) requestOTP(collection, email string) string {
	e.t.Helper()
	e.mailer.Reset()
	res := e.do(http.MethodPost, "/api/collections/"+collection+"/request-otp", map[string]any{
		"email": email,
	}, "")
	expectStatus(e.t, res, http.StatusOK, "request OTP")
	otpID, _ := res.json(e.t)["otpId"].(string)
	if otpID == "" {
		e.t.Fatalf("request OTP missing otpId: %s", string(res.body))
	}

	// PocketBase stamps the OTP's sentTo field from the background mailer
	// goroutine, after the message has already been captured. Native OTP
	// completion only marks the record verified when sentTo matches its
	// email, so redeeming the code the instant the mail appears can race that
	// write and leave the AuthRule (verified = true) denying with 403.
	// Wait for the OTP record itself to reflect the delivery before returning.
	e.waitForOTPSentTo(otpID, email, 3*time.Second)
	return otpID
}

func (e *testEnv) waitForOTPSentTo(otpID, email string, timeout time.Duration) {
	e.t.Helper()

	deadline := time.Now().Add(timeout)
	for {
		otp, err := e.app.FindOTPById(otpID)
		if err == nil && strings.EqualFold(otp.SentTo(), email) {
			return
		}
		if time.Now().After(deadline) {
			e.t.Fatalf("timed out waiting for OTP %s sentTo %q to persist", otpID, email)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func (e *testEnv) waitForMail(to string, timeout time.Duration) string {
	e.t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		msgs := e.mailer.Messages()
		for i := len(msgs) - 1; i >= 0; i-- {
			for _, addr := range msgs[i].To {
				if strings.EqualFold(addr.Address, to) {
					return msgs[i].HTML
				}
			}
		}
		if time.Now().After(deadline) {
			e.t.Fatalf("timed out waiting for mail to %s (sent=%d)", to, e.mailer.TotalSend())
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func (e *testEnv) waitForMailContaining(to, needle string, timeout time.Duration) string {
	e.t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		msgs := e.mailer.Messages()
		for i := len(msgs) - 1; i >= 0; i-- {
			if !strings.Contains(msgs[i].HTML, needle) && !strings.Contains(msgs[i].Subject, needle) {
				continue
			}
			for _, addr := range msgs[i].To {
				if strings.EqualFold(addr.Address, to) {
					return msgs[i].HTML
				}
			}
		}
		if time.Now().After(deadline) {
			e.t.Fatalf("timed out waiting for mail to %s containing %q (sent=%d)", to, needle, e.mailer.TotalSend())
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func extractOTP(t testing.TB, html string) string {
	t.Helper()
	m := otpCodeRe.FindStringSubmatch(html)
	if len(m) != 2 {
		t.Fatalf("OTP code not found in mail: %s", html)
	}
	return m[1]
}

func extractToken(t testing.TB, html, marker string) string {
	t.Helper()
	idx := strings.Index(html, marker)
	if idx < 0 {
		t.Fatalf("marker %q not found in mail: %s", marker, html)
	}
	tok := jwtTokenRe.FindString(html[idx+len(marker):])
	if tok == "" {
		t.Fatalf("token not found after %q in mail: %s", marker, html)
	}
	return tok
}

func (e *testEnv) startStaffPasswordMFA(email, password string, clientHeaders ...map[string]string) string {
	e.t.Helper()
	var headers map[string]string
	if len(clientHeaders) > 0 {
		headers = clientHeaders[0]
	}
	res := e.doWithHeaders(http.MethodPost, "/api/collections/"+auth.CollectionUsers+"/auth-with-password", map[string]any{
		"identity": email,
		"password": password,
	}, "", headers)
	expectStatus(e.t, res, http.StatusUnauthorized, "staff password first factor")
	mfaID, _ := res.json(e.t)["mfaId"].(string)
	if mfaID == "" {
		e.t.Fatalf("missing mfaId: %s", string(res.body))
	}
	return mfaID
}

func (e *testEnv) signInStaff(email, password string, headers map[string]string) string {
	e.t.Helper()
	mfaID := e.startStaffPasswordMFA(email, password, headers)
	otpID := e.requestOTP(auth.CollectionUsers, email)
	mailHTML := e.waitForMail(email, 3*time.Second)
	code := extractOTP(e.t, mailHTML)

	res := e.doWithHeaders(http.MethodPost, "/api/collections/"+auth.CollectionUsers+"/auth-with-otp", map[string]any{
		"otpId":    otpID,
		"password": code,
		"mfaId":    mfaID,
	}, "", headers)
	expectStatus(e.t, res, http.StatusOK, "staff OTP second factor")
	tok, _ := res.json(e.t)["token"].(string)
	if tok == "" {
		e.t.Fatalf("staff auth response missing token: %s", string(res.body))
	}
	return tok
}

func (e *testEnv) signInPortal(collection, email string) string {
	e.t.Helper()
	otpID := e.requestOTP(collection, email)
	mailHTML := e.waitForMail(email, 3*time.Second)
	code := extractOTP(e.t, mailHTML)

	res := e.do(http.MethodPost, "/api/collections/"+collection+"/auth-with-otp", map[string]any{
		"otpId":    otpID,
		"password": code,
	}, "")
	expectStatus(e.t, res, http.StatusOK, "portal OTP auth")
	tok, _ := res.json(e.t)["token"].(string)
	if tok == "" {
		e.t.Fatalf("portal auth response missing token: %s", string(res.body))
	}
	return tok
}

// ---------------------------------------------------------------------------
// 1. Staff password-first MFA, eligibility, logout-all, suspension, step-up
// ---------------------------------------------------------------------------

func TestStaffPasswordFirstMFAAndLifecycle(t *testing.T) {
	env := newTestEnv(t)

	staff := env.createStaff("Alice.Staff@Example.Test", true, true)
	if staff.Email() != "alice.staff@example.test" {
		t.Fatalf("email was not normalized on save: %q", staff.Email())
	}
	other := env.createStaff("bob.staff@example.test", true, true)
	unverified := env.createStaff("unverified.staff@example.test", true, false)
	inactive := env.createStaff("inactive.staff@example.test", false, true)

	// Unverified staff cannot start password sign-in or receive OTPs.
	res := env.do(http.MethodPost, "/api/collections/users/auth-with-password", map[string]any{
		"identity": unverified.Email(),
		"password": testStaffPass,
	}, "")
	expectStatus(t, res, http.StatusForbidden, "unverified staff password auth")
	if _, hasMFA := res.json(t)["mfaId"]; hasMFA {
		t.Fatal("unverified staff must not receive mfaId")
	}

	env.mailer.Reset()
	res = env.do(http.MethodPost, "/api/collections/users/request-otp", map[string]any{
		"email": unverified.Email(),
	}, "")
	expectStatus(t, res, http.StatusOK, "unverified staff request-otp dummy response")
	time.Sleep(50 * time.Millisecond)
	if env.mailer.TotalSend() != 0 {
		t.Fatalf("unverified staff request-otp sent %d mail(s), want 0", env.mailer.TotalSend())
	}

	// Even with a server-created OTP and forged/other MFA, unverified staff
	// cannot complete auth-with-otp and cannot flip verified=true.
	serverOTP := core.NewOTP(env.app)
	serverOTP.SetCollectionRef(unverified.Collection().Id)
	serverOTP.SetRecordRef(unverified.Id)
	serverOTP.SetPassword("12345678")
	serverOTP.SetSentTo(unverified.Email())
	if err := env.app.Save(serverOTP); err != nil {
		t.Fatal(err)
	}
	unverifiedMFA := core.NewMFA(env.app)
	unverifiedMFA.SetCollectionRef(unverified.Collection().Id)
	unverifiedMFA.SetRecordRef(unverified.Id)
	unverifiedMFA.SetMethod(core.MFAMethodPassword)
	if err := env.app.Save(unverifiedMFA); err != nil {
		t.Fatal(err)
	}
	res = env.do(http.MethodPost, "/api/collections/users/auth-with-otp", map[string]any{
		"otpId":    serverOTP.Id,
		"password": "12345678",
		"mfaId":    unverifiedMFA.Id,
	}, "")
	expectStatus(t, res, http.StatusForbidden, "unverified staff auth-with-otp denied")
	reloadedUnverified, err := env.app.FindRecordById(auth.CollectionUsers, unverified.Id)
	if err != nil {
		t.Fatal(err)
	}
	if reloadedUnverified.Verified() {
		t.Fatal("denied staff OTP attempt must not mark unverified staff verified")
	}

	// Inactive staff denied at password and OTP request.
	res = env.do(http.MethodPost, "/api/collections/users/auth-with-password", map[string]any{
		"identity": inactive.Email(),
		"password": testStaffPass,
	}, "")
	expectStatus(t, res, http.StatusForbidden, "inactive staff password auth")

	// Wrong password fails without MFA challenge.
	res = env.do(http.MethodPost, "/api/collections/users/auth-with-password", map[string]any{
		"identity": staff.Email(),
		"password": "wrong-password-123",
	}, "")
	expectStatus(t, res, http.StatusBadRequest, "wrong staff password")

	// First factor (case-insensitive email lookup): password returns 401 + mfaId.
	mfaID := env.startStaffPasswordMFA("ALICE.STAFF@EXAMPLE.TEST", testStaffPass)
	otherMFAID := env.startStaffPasswordMFA(other.Email(), testStaffPass)

	// Password cannot be submitted as a second factor with an existing mfaId.
	res = env.do(http.MethodPost, "/api/collections/users/auth-with-password", map[string]any{
		"identity": staff.Email(),
		"password": testStaffPass,
		"mfaId":    mfaID,
	}, "")
	expectStatus(t, res, http.StatusBadRequest, "password cannot accept mfaId")

	// Reject bad/missing/mismatched/other-identity MFA challenges on a dedicated
	// staff record so we stay well below PocketBase's native 5-attempts/180s
	// per-record @pb_otp_ rate limit for alice's subsequent login-alert/relogin steps.
	guardStaff := env.createStaff("guard.staff@example.test", true, true)
	guardMFA := env.startStaffPasswordMFA(guardStaff.Email(), testStaffPass)
	guardOTP := env.requestOTP(auth.CollectionUsers, guardStaff.Email())
	guardCode := extractOTP(t, env.waitForMail(guardStaff.Email(), 3*time.Second))

	res = env.do(http.MethodPost, "/api/collections/users/auth-with-otp", map[string]any{
		"otpId":    guardOTP,
		"password": guardCode,
	}, "")
	expectStatus(t, res, http.StatusBadRequest, "staff OTP without mfaId")

	res = env.do(http.MethodPost, "/api/collections/users/auth-with-otp", map[string]any{
		"otpId":    guardOTP,
		"password": guardCode,
		"mfaId":    "doesnotexist000",
	}, "")
	expectStatus(t, res, http.StatusBadRequest, "staff OTP with unknown mfaId")

	res = env.do(http.MethodPost, "/api/collections/users/auth-with-otp", map[string]any{
		"otpId":    guardOTP,
		"password": guardCode,
		"mfaId":    otherMFAID,
	}, "")
	expectStatus(t, res, http.StatusBadRequest, "staff OTP with another staff record's mfaId")

	res = env.do(http.MethodPost, "/api/collections/users/auth-with-otp?mfaId="+otherMFAID, map[string]any{
		"otpId":    guardOTP,
		"password": guardCode,
		"mfaId":    guardMFA,
	}, "")
	expectStatus(t, res, http.StatusBadRequest, "staff OTP with mismatched query/body mfaId")

	// Reject a non-password MFA record (e.g. method="otp") for the same staff user.
	nonPasswordMFA := core.NewMFA(env.app)
	nonPasswordMFA.SetCollectionRef(guardStaff.Collection().Id)
	nonPasswordMFA.SetRecordRef(guardStaff.Id)
	nonPasswordMFA.SetMethod(core.MFAMethodOTP)
	if err := env.app.Save(nonPasswordMFA); err != nil {
		t.Fatal(err)
	}
	res = env.do(http.MethodPost, "/api/collections/users/auth-with-otp", map[string]any{
		"otpId":    guardOTP,
		"password": guardCode,
		"mfaId":    nonPasswordMFA.Id,
	}, "")
	expectStatus(t, res, http.StatusBadRequest, "staff OTP with non-password MFA method rejected")

	// Reject an expired password MFA challenge (> 5m old).
	expiredStaff := env.createStaff("expired.mfa@example.test", true, true)
	expiredMFA := env.startStaffPasswordMFA(expiredStaff.Email(), testStaffPass)
	if _, err := env.app.DB().NewQuery("UPDATE _mfas SET created = {:old} WHERE id = {:id}").Bind(map[string]any{
		"old": time.Now().UTC().Add(-6 * time.Minute).Format("2006-01-02 15:04:05.000Z"),
		"id":  expiredMFA,
	}).Execute(); err != nil {
		t.Fatal(err)
	}
	expiredOTP := env.requestOTP(auth.CollectionUsers, expiredStaff.Email())
	expiredCode := extractOTP(t, env.waitForMail(expiredStaff.Email(), 3*time.Second))
	res = env.do(http.MethodPost, "/api/collections/users/auth-with-otp", map[string]any{
		"otpId":    expiredOTP,
		"password": expiredCode,
		"mfaId":    expiredMFA,
	}, "")
	expectStatus(t, res, http.StatusBadRequest, "staff OTP with expired MFA challenge rejected")

	// Live mid-flow deactivation blocks auth-with-otp even with valid password MFA + OTP.
	midDeact := env.createStaff("mid.deactivate@example.test", true, true)
	midMFA := env.startStaffPasswordMFA(midDeact.Email(), testStaffPass)
	midOTP := env.requestOTP(auth.CollectionUsers, midDeact.Email())
	midCode := extractOTP(t, env.waitForMail(midDeact.Email(), 3*time.Second))
	midDeact.Set("active", false)
	if err := env.app.Save(midDeact); err != nil {
		t.Fatal(err)
	}
	res = env.do(http.MethodPost, "/api/collections/users/auth-with-otp", map[string]any{
		"otpId":    midOTP,
		"password": midCode,
		"mfaId":    midMFA,
	}, "")
	expectStatus(t, res, http.StatusBadRequest, "deactivated staff mid-flow challenge removed")

	// Native OTP attempt rate limit: 5 wrong attempts return 400, 6th returns 429.
	rateStaff := env.createStaff("otp.ratelimit@example.test", true, true)
	rateMFA := env.startStaffPasswordMFA(rateStaff.Email(), testStaffPass)
	rateOTP := env.requestOTP(auth.CollectionUsers, rateStaff.Email())
	for i := 0; i < 5; i++ {
		res = env.do(http.MethodPost, "/api/collections/users/auth-with-otp", map[string]any{
			"otpId":    rateOTP,
			"password": "00000000",
			"mfaId":    rateMFA,
		}, "")
		expectStatus(t, res, http.StatusBadRequest, fmt.Sprintf("wrong OTP attempt %d", i+1))
	}
	res = env.do(http.MethodPost, "/api/collections/users/auth-with-otp", map[string]any{
		"otpId":    rateOTP,
		"password": "00000000",
		"mfaId":    rateMFA,
	}, "")
	expectStatus(t, res, http.StatusTooManyRequests, "6th wrong OTP attempt hits native rate limit")

	// Request second-factor OTP for alice.
	otpID := env.requestOTP(auth.CollectionUsers, staff.Email())
	code := extractOTP(t, env.waitForMail(staff.Email(), 3*time.Second))
	if len(code) != 8 {
		t.Fatalf("OTP length = %d, want 8", len(code))
	}

	// Valid password-first MFA + OTP succeeds and issues an 8-hour native token.
	res = env.do(http.MethodPost, "/api/collections/users/auth-with-otp", map[string]any{
		"otpId":    otpID,
		"password": code,
		"mfaId":    mfaID,
	}, "")
	expectStatus(t, res, http.StatusOK, "staff password+OTP completion")
	if bytes.Contains(res.body, []byte("tokenKey")) || bytes.Contains(res.body, []byte(`"password"`)) {
		t.Fatalf("auth response leaked hidden fields: %s", string(res.body))
	}
	token, _ := res.json(t)["token"].(string)
	claims, err := security.ParseUnverifiedJWT(token)
	if err != nil {
		t.Fatal(err)
	}
	if claims["type"] != core.TokenTypeAuth || claims["id"] != staff.Id || claims["refreshable"] != true {
		t.Fatalf("unexpected staff token claims: %#v", claims)
	}
	if _, hasIAT := claims["iat"]; hasIAT {
		t.Fatalf("unexpected iat claim on pinned PB token: %#v", claims)
	}
	expUnix, _ := claims["exp"].(float64)
	if rem := time.Until(time.Unix(int64(expUnix), 0)); rem < auth.StaffTokenDuration-time.Minute || rem > auth.StaffTokenDuration {
		t.Fatalf("staff token lifetime = %v, want ~%v", rem, auth.StaffTokenDuration)
	}

	// Sequential reuse is rejected and reservation row exists with expiry after challenge window.
	res = env.do(http.MethodPost, "/api/collections/users/auth-with-otp", map[string]any{
		"otpId":    otpID,
		"password": code,
		"mfaId":    mfaID,
	}, "")
	expectStatus(t, res, http.StatusBadRequest, "reused staff OTP/MFA")

	resRow, err := env.app.FindFirstRecordByFilter(auth.CollectionChallengeReservations, "otp_id = {:otp}", map[string]any{"otp": otpID})
	if err != nil {
		t.Fatalf("find reservation row: %v", err)
	}
	if resRow.GetString("mfa_id") != mfaID {
		t.Fatalf("reservation mfa_id = %q, want %q", resRow.GetString("mfa_id"), mfaID)
	}
	if !resRow.GetDateTime("expires_at").Time().After(time.Now().UTC().Add(auth.OTPDuration)) {
		t.Fatalf("reservation expires_at (%v) must be strictly after underlying challenge expiry", resRow.GetDateTime("expires_at"))
	}

	// PruneExpiredReservations leaves unexpired rows intact and deletes past rows.
	prunedNow, err := auth.PruneExpiredReservations(env.app, time.Now().UTC())
	if err != nil || prunedNow != 0 {
		t.Fatalf("pruned unexpired reservations = %d, err=%v", prunedNow, err)
	}
	prunedFuture, err := auth.PruneExpiredReservations(env.app, resRow.GetDateTime("expires_at").Time().Add(time.Second))
	if err != nil || prunedFuture != 1 {
		t.Fatalf("pruned expired reservations = %d, err=%v", prunedFuture, err)
	}

	// Login alert fires on sign-in from a new User-Agent (not on first login).
	if old := env.latestSecurityEvent(auth.EventLoginFromNewDevice); old != nil {
		t.Fatalf("unexpected new-device security event on first login: %s", old.Id)
	}
	env.mailer.Reset()
	_ = env.signInStaff(staff.Email(), testStaffPass, map[string]string{
		"User-Agent": "LineLedgerNewDevice/2.0",
	})
	alertHTML := env.waitForMailContaining(staff.Email(), "new device", 3*time.Second)
	if !strings.Contains(alertHTML, "LineLedgerNewDevice/2.0") {
		t.Fatalf("login alert missing device info: %s", alertHTML)
	}
	newDevice := env.latestSecurityEvent(auth.EventLoginFromNewDevice)
	if newDevice == nil || newDevice.GetString("user") != staff.Id ||
		newDevice.GetString("user_agent") != "LineLedgerNewDevice/2.0" || newDevice.GetString("ip_address") == "" {
		t.Fatalf("new-device security event missing attribution: %+v", newDevice)
	}

	// App-user auth-refresh is denied.
	res = env.do(http.MethodPost, "/api/collections/users/auth-refresh", nil, token)
	expectStatus(t, res, http.StatusForbidden, "staff auth-refresh denial")

	// Native self-update and delete on users stay locked; self view works, other view 404.
	res = env.do(http.MethodPatch, "/api/collections/users/records/"+staff.Id, map[string]any{"name": "Forged"}, token)
	expectStatus(t, res, http.StatusForbidden, "staff native update locked")
	res = env.do(http.MethodDelete, "/api/collections/users/records/"+staff.Id, nil, token)
	expectStatus(t, res, http.StatusForbidden, "staff native delete locked")
	res = env.do(http.MethodGet, "/api/collections/users/records/"+staff.Id, nil, token)
	expectStatus(t, res, http.StatusOK, "staff self view")
	res = env.do(http.MethodGet, "/api/collections/users/records/"+other.Id, nil, token)
	expectStatus(t, res, http.StatusNotFound, "staff cannot view other staff")

	// Step-up check (Plan 12.4): accepts fresh token, rejects old token, rejects static token.
	now := time.Now().UTC()
	if verifiedRec, err := auth.VerifyRecentStaffToken(env.app, token, auth.StepUpMaxAge, now); err != nil || verifiedRec.Id != staff.Id {
		t.Fatalf("VerifyRecentStaffToken fresh token failed: rec=%v err=%v", verifiedRec, err)
	}
	if _, err := auth.VerifyRecentStaffToken(env.app, token, auth.StepUpMaxAge, now.Add(11*time.Minute)); !errors.Is(err, auth.ErrTokenTooOld) {
		t.Fatalf("VerifyRecentStaffToken aged token err = %v, want ErrTokenTooOld", err)
	}
	staticToken, err := staff.NewStaticAuthToken(time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := auth.VerifyRecentStaffToken(env.app, staticToken, auth.StepUpMaxAge, now); !errors.Is(err, auth.ErrTokenNotRefreshable) {
		t.Fatalf("VerifyRecentStaffToken static token err = %v, want ErrTokenNotRefreshable", err)
	}

	// LogoutAll rotates tokenKey and immediately invalidates existing auth and file tokens.
	fileRes := env.do(http.MethodPost, "/api/files/token", nil, token)
	expectStatus(t, fileRes, http.StatusOK, "mint file token")
	if err := auth.LogoutAll(env.app, auth.CollectionUsers, staff.Id, "user_requested"); err != nil {
		t.Fatalf("LogoutAll: %v", err)
	}
	res = env.do(http.MethodGet, "/api/collections/users/records/"+staff.Id, nil, token)
	expectStatus(t, res, http.StatusUnauthorized, "old staff token after LogoutAll")

	// Fresh sign-in works after LogoutAll; suspension immediately blocks existing token and logins.
	token2 := env.signInStaff(staff.Email(), testStaffPass, nil)
	if err := auth.SuspendStaff(env.app, staff.Id, other.Id, "policy_hold"); err != nil {
		t.Fatalf("SuspendStaff: %v", err)
	}
	res = env.do(http.MethodGet, "/api/collections/users/records/"+staff.Id, nil, token2)
	expectStatus(t, res, http.StatusUnauthorized, "suspended staff old token invalidated")
	anotherIP := map[string]string{"X-Forwarded-For": "203.0.113.91"}
	res = env.doWithHeaders(http.MethodPost, "/api/collections/users/auth-with-password", map[string]any{
		"identity": staff.Email(),
		"password": testStaffPass,
	}, "", anotherIP)
	expectStatus(t, res, http.StatusForbidden, "suspended staff cannot start login")

	// Re-enabling restores login, and changing AuthToken.Duration rotates AuthToken.Secret automatically.
	if err := auth.EnableStaff(env.app, staff.Id, other.Id); err != nil {
		t.Fatalf("EnableStaff: %v", err)
	}
	token3 := env.signInStaff(staff.Email(), testStaffPass, anotherIP)
	usersCol, err := env.app.FindCollectionByNameOrId(auth.CollectionUsers)
	if err != nil {
		t.Fatal(err)
	}
	oldSecret := usersCol.AuthToken.Secret
	usersCol.AuthToken.Duration = 4 * 3600
	if err := env.app.Save(usersCol); err != nil {
		t.Fatal(err)
	}
	if usersCol.AuthToken.Secret == oldSecret {
		t.Fatal("changing AuthToken.Duration must rotate AuthToken.Secret")
	}
	res = env.do(http.MethodGet, "/api/collections/users/records/"+staff.Id, nil, token3)
	expectStatus(t, res, http.StatusUnauthorized, "old token invalid after lifetime/secret change")
}

// ---------------------------------------------------------------------------
// 2. Concurrent single-use OTP & MFA redemption (staff + both portals)
// ---------------------------------------------------------------------------

func TestConcurrentSingleUseChallengeRedemption(t *testing.T) {
	t.Run("staff same otpId and mfaId repeated trials", func(t *testing.T) {
		env := newTestEnv(t)

		const trials = 15
		const workers = 4

		// Use a fresh synthetic staff record per trial so all 4 concurrent
		// requests pass PocketBase's native 5-attempts/180s per-record OTP
		// rate limit and genuinely race our atomic reservation hook.
		for trial := 0; trial < trials; trial++ {
			staff := env.createStaff(fmt.Sprintf("race.same.%d@example.test", trial), true, true)
			mfaID := env.startStaffPasswordMFA(staff.Email(), testStaffPass)
			otpID := env.requestOTP(auth.CollectionUsers, staff.Email())
			code := extractOTP(t, env.waitForMail(staff.Email(), 3*time.Second))

			body := map[string]any{"otpId": otpID, "password": code, "mfaId": mfaID}
			statuses := runConcurrentRequests(workers, func() int {
				return env.do(http.MethodPost, "/api/collections/users/auth-with-otp", body, "").status
			})

			assertExactlyOneOK(t, fmt.Sprintf("staff same otp+mfa trial %d", trial+1), statuses)
		}
	})

	t.Run("staff same mfaId with two distinct valid OTPs", func(t *testing.T) {
		env := newTestEnv(t)

		const trials = 10
		for trial := 0; trial < trials; trial++ {
			staff := env.createStaff(fmt.Sprintf("race.mfa.%d@example.test", trial), true, true)
			mfaID := env.startStaffPasswordMFA(staff.Email(), testStaffPass)

			otp1 := env.requestOTP(auth.CollectionUsers, staff.Email())
			code1 := extractOTP(t, env.waitForMail(staff.Email(), 3*time.Second))

			otp2 := env.requestOTP(auth.CollectionUsers, staff.Email())
			code2 := extractOTP(t, env.waitForMail(staff.Email(), 3*time.Second))

			bodies := []map[string]any{
				{"otpId": otp1, "password": code1, "mfaId": mfaID},
				{"otpId": otp2, "password": code2, "mfaId": mfaID},
			}
			statuses := runConcurrentIndexed(len(bodies), func(i int) int {
				return env.do(http.MethodPost, "/api/collections/users/auth-with-otp", bodies[i], "").status
			})

			assertExactlyOneOK(t, fmt.Sprintf("staff shared mfaId trial %d", trial+1), statuses)
		}
	})

	t.Run("staff same otpId with two distinct valid mfaIds", func(t *testing.T) {
		env := newTestEnv(t)

		const trials = 10
		for trial := 0; trial < trials; trial++ {
			staff := env.createStaff(fmt.Sprintf("race.otp.%d@example.test", trial), true, true)
			mfa1 := env.startStaffPasswordMFA(staff.Email(), testStaffPass)
			mfa2 := env.startStaffPasswordMFA(staff.Email(), testStaffPass)

			otpID := env.requestOTP(auth.CollectionUsers, staff.Email())
			code := extractOTP(t, env.waitForMail(staff.Email(), 3*time.Second))

			bodies := []map[string]any{
				{"otpId": otpID, "password": code, "mfaId": mfa1},
				{"otpId": otpID, "password": code, "mfaId": mfa2},
			}
			statuses := runConcurrentIndexed(len(bodies), func(i int) int {
				return env.do(http.MethodPost, "/api/collections/users/auth-with-otp", bodies[i], "").status
			})

			assertExactlyOneOK(t, fmt.Sprintf("staff shared otpId trial %d", trial+1), statuses)
		}
	})

	for _, tc := range []struct {
		name     string
		audience auth.PortalAudience
	}{
		{name: "customer portal concurrent OTP", audience: auth.AudienceCustomer},
		{name: "employee portal concurrent OTP", audience: auth.AudienceEmployee},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := newTestEnv(t)
			admin := env.createStaff("admin.portalrace@example.test", true, true)
			company := env.createCompany("Portal Race Co", "portal-race-co", true)

			const trials = 10
			const workers = 4
			colName := tc.audience.CollectionName()
			for trial := 0; trial < trials; trial++ {
				email := fmt.Sprintf("%s.race.%d@example.test", tc.audience, trial)
				resEnroll, err := auth.EnrollPortalContact(env.app, auth.EnrollPortalContactInput{
					Audience:   tc.audience,
					CompanyID:  company.Id,
					ContactRef: fmt.Sprintf("contact-race-%d", trial),
					Email:      email,
					EnrolledBy: admin.Id,
				})
				if err != nil || resEnroll.Ambiguous {
					t.Fatalf("enroll portal contact %d: res=%+v err=%v", trial, resEnroll, err)
				}

				otpID := env.requestOTP(colName, email)
				code := extractOTP(t, env.waitForMail(email, 3*time.Second))

				body := map[string]any{"otpId": otpID, "password": code}
				statuses := runConcurrentRequests(workers, func() int {
					return env.do(http.MethodPost, "/api/collections/"+colName+"/auth-with-otp", body, "").status
				})

				assertExactlyOneOK(t, fmt.Sprintf("%s trial %d", tc.name, trial+1), statuses)
			}
		})
	}

	t.Run("failure after reservation requires a fresh challenge", func(t *testing.T) {
		env := newTestEnv(t)
		staff := env.createStaff("fail.after.reserve@example.test", true, true)

		var injectFail atomic.Bool
		injectFail.Store(true)
		env.app.OnRecordAuthRequest(auth.CollectionUsers).BindFunc(func(e *core.RecordAuthRequestEvent) error {
			if e.AuthMethod == core.MFAMethodOTP && injectFail.CompareAndSwap(true, false) {
				return e.InternalServerError("simulated downstream auth failure", nil)
			}
			return e.Next()
		})

		mfaID := env.startStaffPasswordMFA(staff.Email(), testStaffPass)
		otpID := env.requestOTP(auth.CollectionUsers, staff.Email())
		code := extractOTP(t, env.waitForMail(staff.Email(), 3*time.Second))

		res := env.do(http.MethodPost, "/api/collections/users/auth-with-otp", map[string]any{
			"otpId":    otpID,
			"password": code,
			"mfaId":    mfaID,
		}, "")
		expectStatus(t, res, http.StatusInternalServerError, "simulated failure after reservation")

		// Even if a fresh OTP is created for the same mfaId, the reserved mfaId
		// cannot be reused; the user must start a fresh password+OTP challenge.
		otpID2 := env.requestOTP(auth.CollectionUsers, staff.Email())
		code2 := extractOTP(t, env.waitForMail(staff.Email(), 3*time.Second))
		res = env.do(http.MethodPost, "/api/collections/users/auth-with-otp", map[string]any{
			"otpId":    otpID2,
			"password": code2,
			"mfaId":    mfaID,
		}, "")
		expectStatus(t, res, http.StatusBadRequest, "reserved mfaId rejected after downstream failure")

		// A fresh password+OTP flow succeeds.
		_ = env.signInStaff(staff.Email(), testStaffPass, nil)
	})
}

func runConcurrentRequests(n int, fn func() int) []int {
	return runConcurrentIndexed(n, func(int) int { return fn() })
}

func runConcurrentIndexed(n int, fn func(int) int) []int {
	start := make(chan struct{})
	statuses := make([]int, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			statuses[idx] = fn(idx)
		}(i)
	}
	close(start)
	wg.Wait()
	return statuses
}

func assertExactlyOneOK(t *testing.T, label string, statuses []int) {
	t.Helper()
	okCount := 0
	for _, st := range statuses {
		switch st {
		case http.StatusOK:
			okCount++
		case http.StatusBadRequest:
			// expected loser rejected by atomic reservation / consumed challenge
		default:
			t.Fatalf("%s: unexpected HTTP status %d (all=%v)", label, st, statuses)
		}
	}
	if okCount != 1 {
		t.Fatalf("%s: got %d HTTP 200 responses, want exactly 1 (all=%v)", label, okCount, statuses)
	}
}

// ---------------------------------------------------------------------------
// 3. Separate portals, identity isolation, links, ambiguity, revocation
// ---------------------------------------------------------------------------

func TestStaffDeactivationAtModelBoundaryRevokesToken(t *testing.T) {
	env := newTestEnv(t)
	staff := env.createStaff("direct.deactivation@example.test", true, true)
	token, err := staff.NewAuthToken()
	if err != nil {
		t.Fatal(err)
	}
	expectStatus(t, env.do(http.MethodGet, "/api/collections/_authOrigins/records", nil, token), http.StatusOK, "active staff session")
	staff.Set("active", false)
	if err := env.app.Save(staff); err != nil {
		t.Fatal(err)
	}
	if _, err := env.app.FindAuthRecordByToken(token, core.TokenTypeAuth); err == nil {
		t.Fatal("direct deactivation left the staff token valid")
	}
	expectStatus(t, env.do(http.MethodGet, "/api/collections/users/records/"+staff.Id, nil, token), http.StatusUnauthorized, "direct deactivation revokes staff token")
}

func TestSeparatePortalsAndContactLinks(t *testing.T) {
	env := newTestEnv(t)

	admin := env.createStaff("admin.links@example.test", true, true)
	companyA := env.createCompany("Acme North", "acme-north", true)
	companyB := env.createCompany("Acme South", "acme-south", true)

	const sharedEmail = "shared.person@example.test"
	staffRec := env.createStaff(sharedEmail, true, true)

	// Enroll the SAME email in both customer and employee portals -> distinct identities.
	custEnroll, err := auth.EnrollPortalContact(env.app, auth.EnrollPortalContactInput{
		Audience:    auth.AudienceCustomer,
		CompanyID:   companyA.Id,
		ContactRef:  "cust-contact-1",
		Email:       "  Shared.Person@Example.Test ",
		DisplayName: "Shared Customer",
		EnrolledBy:  admin.Id,
	})
	if err != nil || custEnroll.Ambiguous {
		t.Fatalf("enroll customer: res=%+v err=%v", custEnroll, err)
	}

	empEnroll, err := auth.EnrollPortalContact(env.app, auth.EnrollPortalContactInput{
		Audience:    auth.AudienceEmployee,
		CompanyID:   companyA.Id,
		ContactRef:  "emp-contact-1",
		Email:       sharedEmail,
		DisplayName: "Shared Employee",
		EnrolledBy:  admin.Id,
	})
	if err != nil || empEnroll.Ambiguous {
		t.Fatalf("enroll employee: res=%+v err=%v", empEnroll, err)
	}

	// Password auth is disabled on both portal collections.
	for _, colName := range []string{auth.CollectionCustomerPortal, auth.CollectionEmployeePortal} {
		res := env.do(http.MethodPost, "/api/collections/"+colName+"/auth-with-password", map[string]any{
			"identity": sharedEmail,
			"password": "any-password-123",
		}, "")
		expectStatus(t, res, http.StatusForbidden, colName+" password auth disabled")
	}

	// Sign in across all 3 audiences with the same email -> 3 distinct tokens/identities.
	staffToken := env.signInStaff(sharedEmail, testStaffPass, nil)
	custToken := env.signInPortal(auth.CollectionCustomerPortal, sharedEmail)
	empToken := env.signInPortal(auth.CollectionEmployeePortal, sharedEmail)

	// Portal tokens have 1-hour lifetime and mark verified=true on first OTP.
	custClaims, err := security.ParseUnverifiedJWT(custToken)
	if err != nil {
		t.Fatal(err)
	}
	empClaims, err := security.ParseUnverifiedJWT(empToken)
	if err != nil {
		t.Fatal(err)
	}
	staffClaims, err := security.ParseUnverifiedJWT(staffToken)
	if err != nil {
		t.Fatal(err)
	}
	if custClaims["collectionId"] == empClaims["collectionId"] ||
		custClaims["collectionId"] == staffClaims["collectionId"] ||
		empClaims["collectionId"] == staffClaims["collectionId"] {
		t.Fatalf("collections must be distinct: staff=%v cust=%v emp=%v", staffClaims, custClaims, empClaims)
	}
	expUnix, _ := custClaims["exp"].(float64)
	if rem := time.Until(time.Unix(int64(expUnix), 0)); rem < auth.PortalTokenDuration-time.Minute || rem > auth.PortalTokenDuration {
		t.Fatalf("customer portal token lifetime = %v, want ~%v", rem, auth.PortalTokenDuration)
	}

	// Cross-collection OTP and token isolation.
	staffOTP := env.requestOTP(auth.CollectionUsers, sharedEmail)
	staffCode := extractOTP(t, env.waitForMail(sharedEmail, 3*time.Second))
	res := env.do(http.MethodPost, "/api/collections/"+auth.CollectionCustomerPortal+"/auth-with-otp", map[string]any{
		"otpId":    staffOTP,
		"password": staffCode,
	}, "")
	expectStatus(t, res, http.StatusBadRequest, "staff OTP rejected on customer portal")

	custOTP := env.requestOTP(auth.CollectionCustomerPortal, sharedEmail)
	custCode := extractOTP(t, env.waitForMail(sharedEmail, 3*time.Second))
	res = env.do(http.MethodPost, "/api/collections/"+auth.CollectionEmployeePortal+"/auth-with-otp", map[string]any{
		"otpId":    custOTP,
		"password": custCode,
	}, "")
	expectStatus(t, res, http.StatusBadRequest, "customer OTP rejected on employee portal")

	// Portal tokens cannot access each other's collection or staff records, cannot refresh, cannot change email.
	expectStatus(t, env.do(http.MethodGet, "/api/collections/"+auth.CollectionEmployeePortal+"/records/"+empEnroll.Account.Id, nil, custToken), http.StatusNotFound, "customer token on employee record")
	expectStatus(t, env.do(http.MethodGet, "/api/collections/"+auth.CollectionUsers+"/records/"+staffRec.Id, nil, custToken), http.StatusNotFound, "customer token on staff record")
	expectStatus(t, env.do(http.MethodPost, "/api/collections/"+auth.CollectionCustomerPortal+"/auth-refresh", nil, custToken), http.StatusForbidden, "customer portal auth-refresh denied")
	expectStatus(t, env.do(http.MethodPost, "/api/collections/"+auth.CollectionEmployeePortal+"/auth-refresh", nil, empToken), http.StatusForbidden, "employee portal auth-refresh denied")
	expectStatus(t, env.do(http.MethodPost, "/api/collections/"+auth.CollectionCustomerPortal+"/request-email-change", map[string]any{"newEmail": "hijack@example.test"}, custToken), http.StatusForbidden, "customer portal email change blocked")

	// Server-side tenant/contact resolution works for linked company and rejects unlinked tenant.
	ctxA, err := auth.ResolvePortalAccess(env.app, auth.AudienceCustomer, custEnroll.Account.Id, "acme-north")
	if err != nil || ctxA.ContactRef != "cust-contact-1" || ctxA.Company.Id != companyA.Id {
		t.Fatalf("ResolvePortalAccess acme-north failed: ctx=%+v err=%v", ctxA, err)
	}
	if _, err := auth.ResolvePortalAccess(env.app, auth.AudienceCustomer, custEnroll.Account.Id, "acme-south"); !errors.Is(err, auth.ErrPortalAccessDenied) {
		t.Fatalf("ResolvePortalAccess unlinked tenant err = %v, want ErrPortalAccessDenied", err)
	}

	// Unknown portal email returns dummy 200, sends 0 mail, and never auto-creates an account.
	env.mailer.Reset()
	res = env.do(http.MethodPost, "/api/collections/"+auth.CollectionCustomerPortal+"/request-otp", map[string]any{
		"email": "ghost.customer@example.test",
	}, "")
	expectStatus(t, res, http.StatusOK, "unknown portal email dummy response")
	if id, _ := res.json(t)["otpId"].(string); id == "" {
		t.Fatal("unknown portal email missing dummy otpId")
	}
	time.Sleep(50 * time.Millisecond)
	if env.mailer.TotalSend() != 0 {
		t.Fatalf("unknown portal email sent %d mail(s), want 0", env.mailer.TotalSend())
	}
	if _, err := env.app.FindAuthRecordByEmail(auth.CollectionCustomerPortal, "ghost.customer@example.test"); err == nil {
		t.Fatal("request-otp must never auto-create portal identities")
	}

	env.mailer.Reset()
	for _, portalCollection := range []string{auth.CollectionCustomerPortal, auth.CollectionEmployeePortal} {
		expectStatus(t, env.do(http.MethodPost, "/api/collections/"+portalCollection+"/request-verification", map[string]any{
			"email": sharedEmail,
		}, ""), http.StatusNoContent, "portal verification mail no-op")
	}
	if env.mailer.TotalSend() != 0 {
		t.Fatal("standalone verification unexpectedly sent portal mail")
	}

	// Mailbox verification alone NEVER grants access without an active link.
	custCol, err := env.app.FindCachedCollectionByNameOrId(auth.CollectionCustomerPortal)
	if err != nil {
		t.Fatal(err)
	}
	unlinkedPortal := core.NewRecord(custCol)
	unlinkedPortal.SetEmail("unlinked.customer@example.test")
	unlinkedPortal.Set("active", true)
	unlinkedPortal.Set("has_active_link", false)
	unlinkedPortal.SetVerified(false)
	unlinkedPortal.SetRandomPassword()
	if err := env.app.Save(unlinkedPortal); err != nil {
		t.Fatal(err)
	}
	verToken, err := unlinkedPortal.NewVerificationToken()
	if err != nil {
		t.Fatal(err)
	}
	res = env.do(http.MethodPost, "/api/collections/"+auth.CollectionCustomerPortal+"/confirm-verification", map[string]any{
		"token": verToken,
	}, "")
	expectStatus(t, res, http.StatusForbidden, "confirm verification on unlinked portal")
	env.mailer.Reset()
	res = env.do(http.MethodPost, "/api/collections/"+auth.CollectionCustomerPortal+"/request-otp", map[string]any{
		"email": unlinkedPortal.Email(),
	}, "")
	expectStatus(t, res, http.StatusOK, "unlinked verified portal request-otp dummy response")
	time.Sleep(50 * time.Millisecond)
	if env.mailer.TotalSend() != 0 {
		t.Fatalf("unlinked verified portal sent %d mail(s), want 0", env.mailer.TotalSend())
	}
	// Even with a server-created OTP, auth-with-otp is denied (403).
	unlinkedOTP := core.NewOTP(env.app)
	unlinkedOTP.SetCollectionRef(custCol.Id)
	unlinkedOTP.SetRecordRef(unlinkedPortal.Id)
	unlinkedOTP.SetPassword("87654321")
	unlinkedOTP.SetSentTo(unlinkedPortal.Email())
	if err := env.app.Save(unlinkedOTP); err != nil {
		t.Fatal(err)
	}
	res = env.do(http.MethodPost, "/api/collections/"+auth.CollectionCustomerPortal+"/auth-with-otp", map[string]any{
		"otpId":    unlinkedOTP.Id,
		"password": "87654321",
	}, "")
	expectStatus(t, res, http.StatusForbidden, "unlinked verified portal denied at auth-with-otp")

	// Multi-tenant reuse: enroll same customer email in Company B -> reuses the same portal account.
	custEnrollB, err := auth.EnrollPortalContact(env.app, auth.EnrollPortalContactInput{
		Audience:   auth.AudienceCustomer,
		CompanyID:  companyB.Id,
		ContactRef: "cust-b-1",
		Email:      sharedEmail,
		EnrolledBy: admin.Id,
	})
	if err != nil || custEnrollB.Ambiguous || custEnrollB.Account.Id != custEnroll.Account.Id {
		t.Fatalf("expected same customer portal account across tenants: A=%s B=%+v err=%v", custEnroll.Account.Id, custEnrollB, err)
	}

	// Revoking Company A link keeps Company B active WITHOUT rotating tokenKey.
	if err := auth.RevokePortalContactLink(env.app, auth.AudienceCustomer, companyA.Id, "cust-contact-1", admin.Id, "disabled_in_a"); err != nil {
		t.Fatal(err)
	}
	expectStatus(t, env.do(http.MethodGet, "/api/collections/"+auth.CollectionCustomerPortal+"/records/"+custEnroll.Account.Id, nil, custToken), http.StatusOK, "portal token still valid while Company B link active")
	if _, err := auth.ResolvePortalAccess(env.app, auth.AudienceCustomer, custEnroll.Account.Id, "acme-north"); !errors.Is(err, auth.ErrPortalAccessDenied) {
		t.Fatalf("revoked tenant A must be denied, got %v", err)
	}
	if _, err := auth.ResolvePortalAccess(env.app, auth.AudienceCustomer, custEnroll.Account.Id, "acme-south"); err != nil {
		t.Fatalf("remaining tenant B should stay accessible, got %v", err)
	}

	// Revoking the LAST active link (Company B) rotates tokenKey immediately and blocks existing tokens + OTPs.
	if err := auth.RevokePortalContactLink(env.app, auth.AudienceCustomer, companyB.Id, "cust-b-1", admin.Id, "disabled_in_b"); err != nil {
		t.Fatal(err)
	}
	expectStatus(t, env.do(http.MethodGet, "/api/collections/"+auth.CollectionCustomerPortal+"/records/"+custEnroll.Account.Id, nil, custToken), http.StatusUnauthorized, "portal token invalidated when last link revoked")
	env.mailer.Reset()
	res = env.do(http.MethodPost, "/api/collections/"+auth.CollectionCustomerPortal+"/request-otp", map[string]any{
		"email": sharedEmail,
	}, "")
	expectStatus(t, res, http.StatusOK, "revoked portal request-otp dummy response")
	time.Sleep(50 * time.Millisecond)
	if env.mailer.TotalSend() != 0 {
		t.Fatalf("revoked portal sent %d mail(s), want 0", env.mailer.TotalSend())
	}

	// Ambiguous same-tenant emails enter reconciliation and suspend portal access until explicitly resolved.
	const dupEmail = "ambiguous.customer@example.test"
	firstDup, err := auth.EnrollPortalContact(env.app, auth.EnrollPortalContactInput{
		Audience:   auth.AudienceCustomer,
		CompanyID:  companyA.Id,
		ContactRef: "dup-contact-1",
		Email:      dupEmail,
		EnrolledBy: admin.Id,
	})
	if err != nil || firstDup.Ambiguous {
		t.Fatalf("first enrollment failed: %+v err=%v", firstDup, err)
	}
	dupToken := env.signInPortal(auth.CollectionCustomerPortal, dupEmail)

	secondDup, err := auth.EnrollPortalContact(env.app, auth.EnrollPortalContactInput{
		Audience:   auth.AudienceCustomer,
		CompanyID:  companyA.Id,
		ContactRef: "dup-contact-2",
		Email:      dupEmail,
		EnrolledBy: admin.Id,
	})
	if err != nil || !secondDup.Ambiguous {
		t.Fatalf("expected ambiguity reconciliation, got res=%+v err=%v", secondDup, err)
	}
	expectStatus(t, env.do(http.MethodGet, "/api/collections/"+auth.CollectionCustomerPortal+"/records/"+firstDup.Account.Id, nil, dupToken), http.StatusUnauthorized, "ambiguous email rotated tokenKey")
	if _, err := auth.ResolvePortalAccess(env.app, auth.AudienceCustomer, firstDup.Account.Id, "acme-north"); !errors.Is(err, auth.ErrPortalAccessDenied) {
		t.Fatalf("ambiguous email must deny portal access, got %v", err)
	}

	retry, err := auth.EnrollPortalContact(env.app, auth.EnrollPortalContactInput{
		Audience: auth.AudienceCustomer, CompanyID: companyA.Id, ContactRef: "dup-contact-2",
		Email: dupEmail, EnrolledBy: admin.Id,
	})
	if err != nil || !retry.Ambiguous || retry.Link.Id != secondDup.Link.Id {
		t.Fatalf("reconciliation enrollment retry did not reuse the link: %+v, err=%v", retry, err)
	}
	movedPending, err := auth.EnrollPortalContact(env.app, auth.EnrollPortalContactInput{
		Audience: auth.AudienceCustomer, CompanyID: companyA.Id, ContactRef: "dup-contact-1",
		Email: "moved.pending@example.test", EnrolledBy: admin.Id,
	})
	if err != nil || movedPending.Ambiguous {
		t.Fatalf("move pending contact to another mailbox: %+v, err=%v", movedPending, err)
	}
	oldPending, err := env.app.FindRecordById(auth.CollectionPortalContactLinks, firstDup.Link.Id)
	if err != nil || oldPending.GetString("status") != auth.PortalLinkRevoked {
		t.Fatalf("old pending link not revoked: %v, err=%v", oldPending, err)
	}

	// Explicit resolution restores access to the chosen contact only.
	resolvedLink, err := auth.ResolvePortalLinkAmbiguity(env.app, auth.AudienceCustomer, companyA.Id, dupEmail, "dup-contact-2", admin.Id)
	if err != nil || resolvedLink.GetString("contact_ref") != "dup-contact-2" {
		t.Fatalf("ResolvePortalLinkAmbiguity failed: link=%v err=%v", resolvedLink, err)
	}
	_ = env.signInPortal(auth.CollectionCustomerPortal, dupEmail)
	resolvedCtx, err := auth.ResolvePortalAccess(env.app, auth.AudienceCustomer, firstDup.Account.Id, "acme-north")
	if err != nil || resolvedCtx.ContactRef != "dup-contact-2" {
		t.Fatalf("expected resolved access for dup-contact-2, got ctx=%+v err=%v", resolvedCtx, err)
	}

	// Changing a contact's email immediately revokes the prior link and rotates the old account's tokenKey.
	oldTok := env.signInPortal(auth.CollectionCustomerPortal, dupEmail)
	moved, err := auth.EnrollPortalContact(env.app, auth.EnrollPortalContactInput{
		Audience:   auth.AudienceCustomer,
		CompanyID:  companyA.Id,
		ContactRef: "dup-contact-2",
		Email:      "moved.customer@example.test",
		EnrolledBy: admin.Id,
	})
	if err != nil || moved.Ambiguous {
		t.Fatalf("move contact email: res=%+v err=%v", moved, err)
	}
	expectStatus(t, env.do(http.MethodGet, "/api/collections/"+auth.CollectionCustomerPortal+"/records/"+firstDup.Account.Id, nil, oldTok), http.StatusUnauthorized, "prior portal account token invalidated on contact email change")
	_ = env.signInPortal(auth.CollectionCustomerPortal, "moved.customer@example.test")

	// Soft-deleting the company immediately blocks live OTP login and portal resolution.
	movedOTP := env.requestOTP(auth.CollectionCustomerPortal, "moved.customer@example.test")
	movedCode := extractOTP(t, env.waitForMail("moved.customer@example.test", 3*time.Second))
	companyA.Set("deleted_at", time.Now().UTC())
	if err := env.app.Save(companyA); err != nil {
		t.Fatal(err)
	}
	res = env.do(http.MethodPost, "/api/collections/"+auth.CollectionCustomerPortal+"/auth-with-otp", map[string]any{
		"otpId":    movedOTP,
		"password": movedCode,
	}, "")
	expectStatus(t, res, http.StatusForbidden, "deleted company blocks live portal OTP redemption")
	if _, err := auth.ResolvePortalAccess(env.app, auth.AudienceCustomer, moved.Account.Id, "acme-north"); !errors.Is(err, auth.ErrPortalAccessDenied) {
		t.Fatalf("deleted company must deny ResolvePortalAccess, got %v", err)
	}
}

// ---------------------------------------------------------------------------
// 4. Native verification, password reset, and email change with canonical URLs
// ---------------------------------------------------------------------------

func TestNativeVerificationPasswordResetAndEmailChange(t *testing.T) {
	env := newTestEnv(t)

	// Verification
	staff := env.createStaff("verify.me@example.test", true, false)
	env.mailer.Reset()
	res := env.do(http.MethodPost, "/api/collections/users/request-verification", map[string]any{
		"email": staff.Email(), "verification_request_token": env.verificationRequestToken(staff.Email()),
	}, "")
	expectStatus(t, res, http.StatusNoContent, "request staff verification")
	verMail := env.waitForMail(staff.Email(), 3*time.Second)
	verMarker := testAppURL + "/auth/confirm-verification#token="
	verTok := extractToken(t, verMail, verMarker)
	expectStatus(t, env.do(http.MethodGet, "/auth/confirm-verification", nil, ""), http.StatusOK, "SPA email landing route")

	// Verification token cannot be used on a portal collection.
	res = env.do(http.MethodPost, "/api/collections/"+auth.CollectionCustomerPortal+"/confirm-verification", map[string]any{
		"token": verTok,
	}, "")
	expectStatus(t, res, http.StatusBadRequest, "staff verification token on portal collection")

	res = env.do(http.MethodPost, "/api/collections/users/confirm-verification", map[string]any{
		"token": verTok,
	}, "")
	expectStatus(t, res, http.StatusNoContent, "confirm staff verification")

	// Verified staff can now sign in with password + OTP.
	token := env.signInStaff(staff.Email(), testStaffPass, nil)

	// Email change (canonical URL, case-insensitive normalization)
	env.mailer.Reset()
	expectStatus(t, env.do(http.MethodPost, "/api/collections/users/request-email-change", map[string]any{
		"newEmail": strings.ToUpper(staff.Email()),
	}, token), http.StatusBadRequest, "case-only email change")
	if env.mailer.TotalSend() != 0 {
		t.Fatal("case-only email change sent mail")
	}
	res = env.do(http.MethodPost, "/api/collections/users/request-email-change", map[string]any{
		"newEmail": "Renamed.Staff@Example.Test",
	}, token)
	expectStatus(t, res, http.StatusNoContent, "request staff email change")
	changeMail := env.waitForMail("renamed.staff@example.test", 3*time.Second)
	changeTok := extractToken(t, changeMail, testAppURL+"/auth/confirm-email-change#token=")
	expectStatus(t, env.do(http.MethodGet, "/auth/confirm-email-change", nil, ""), http.StatusOK, "SPA email landing route")

	res = env.do(http.MethodPost, "/api/collections/users/confirm-email-change", map[string]any{
		"token":    changeTok,
		"password": testStaffPass,
	}, "")
	expectStatus(t, res, http.StatusNoContent, "confirm staff email change")

	reloaded, err := env.app.FindRecordById(auth.CollectionUsers, staff.Id)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.Email() != "renamed.staff@example.test" {
		t.Fatalf("email after change = %q, want renamed.staff@example.test", reloaded.Email())
	}

	// Password reset (canonical URL, invalidates old auth & reset tokens)
	oldToken := env.signInStaff(reloaded.Email(), testStaffPass, nil)
	env.mailer.Reset()
	res = env.do(http.MethodPost, "/api/collections/users/request-password-reset", map[string]any{
		"email": reloaded.Email(),
	}, "")
	expectStatus(t, res, http.StatusNoContent, "request password reset")
	resetMail := env.waitForMail(reloaded.Email(), 3*time.Second)
	resetTok := extractToken(t, resetMail, testAppURL+"/auth/confirm-password-reset#token=")
	expectStatus(t, env.do(http.MethodGet, "/auth/confirm-password-reset", nil, ""), http.StatusOK, "SPA email landing route")

	expectStatus(t, env.do(http.MethodPost, "/api/collections/users/confirm-password-reset", map[string]any{
		"token": resetTok, "password": "lowercasepassword", "passwordConfirm": "lowercasepassword",
	}, ""), http.StatusBadRequest, "weak password reset")
	res = env.do(http.MethodPost, "/api/collections/users/confirm-password-reset", map[string]any{
		"token":           resetTok,
		"password":        testNewStaffPass,
		"passwordConfirm": testNewStaffPass,
	}, "")
	expectStatus(t, res, http.StatusNoContent, "confirm password reset")

	// Old token and old reset token are invalidated; new password + MFA succeeds.
	expectStatus(t, env.do(http.MethodGet, "/api/collections/users/records/"+staff.Id, nil, oldToken), http.StatusUnauthorized, "old auth token after password reset")
	res = env.do(http.MethodPost, "/api/collections/users/confirm-password-reset", map[string]any{
		"token":           resetTok,
		"password":        "AnotherPassword99!",
		"passwordConfirm": "AnotherPassword99!",
	}, "")
	expectStatus(t, res, http.StatusBadRequest, "reused password reset token")

	_ = env.signInStaff(reloaded.Email(), testNewStaffPass, nil)
}

// ---------------------------------------------------------------------------
// 5. Public signup default closed + controlled open + Turnstile + legal
// ---------------------------------------------------------------------------

func TestSignupClosedByDefaultAndControlledOpen(t *testing.T) {
	env := newTestEnv(t, auth.Options{
		Turnstile: &auth.TurnstilePolicy{
			Enabled: true,
			Verify: func(_ context.Context, token, _ string, failOpen bool) error {
				if token != "valid-turnstile-token" {
					if failOpen {
						t.Fatal("registration must fail closed")
					}
					return errors.New("bad turnstile token")
				}
				return nil
			},
		},
		RequireLegalAcceptance: true,
		LegalTermsVersion:      "2026-01",
		LegalPrivacyVersion:    "2026-01",
	})

	// Public registration must default to closed.
	enabled, err := auth.RegistrationsEnabled(env.app)
	if err != nil || enabled {
		t.Fatalf("RegistrationsEnabled default = (%v, %v), want (false, nil)", enabled, err)
	}

	// Setting an unrelated site setting (maintenance_mode=true) must NOT open registration!
	maint, err := env.app.FindFirstRecordByFilter(auth.CollectionSiteSettings, "key = 'maintenance_mode'")
	if err != nil {
		t.Fatal(err)
	}
	maint.Set("enabled", true)
	if err := env.app.Save(maint); err != nil {
		t.Fatal(err)
	}

	res := env.do(http.MethodPost, "/api/collections/users/records", map[string]any{
		"name":            "Closed Signup",
		"email":           "closed.signup@example.test",
		"password":        testStaffPass,
		"passwordConfirm": testStaffPass,
		"turnstileToken":  "valid-turnstile-token",
		"terms":           true,
	}, "")
	expectStatus(t, res, http.StatusForbidden, "closed registration")
	events, err := env.app.FindRecordsByFilter(auth.CollectionSecurityEvents, "event = {:event}", "", 0, 0, map[string]any{"event": auth.EventSignupBlocked})
	if err != nil || len(events) != 1 || !strings.Contains(events[0].GetString("metadata"), "registrations_closed") {
		t.Fatalf("closed signup should be recorded once, got %d records: %v", len(events), err)
	}

	// Superuser can still provision staff records while public signup is closed.
	su := env.createSuperuser("operator@example.test", "OperatorSuperPass9!")
	suToken, err := su.NewAuthToken()
	if err != nil {
		t.Fatal(err)
	}
	res = env.do(http.MethodPost, "/api/collections/users/records", map[string]any{
		"name":            "Operator Provisioned",
		"email":           "provisioned@example.test",
		"password":        testStaffPass,
		"passwordConfirm": testStaffPass,
		"active":          true,
		"site_admin":      true,
	}, suToken)
	expectStatus(t, res, http.StatusOK, "superuser can create staff while signup closed")

	// Open public registration explicitly.
	if err := auth.SetRegistrationsEnabled(env.app, true); err != nil {
		t.Fatal(err)
	}

	// Privilege escalation / server-controlled field injection is rejected.
	res = env.do(http.MethodPost, "/api/collections/users/records", map[string]any{
		"name":            "Escalator",
		"email":           "escalator@example.test",
		"password":        testStaffPass,
		"passwordConfirm": testStaffPass,
		"site_admin":      true,
		"turnstileToken":  "valid-turnstile-token",
		"terms":           true,
	}, "")
	expectStatus(t, res, http.StatusBadRequest, "signup rejects site_admin injection")

	// Missing/invalid Turnstile token rejected.
	res = env.do(http.MethodPost, "/api/collections/users/records", map[string]any{
		"name":            "Bad Turnstile",
		"email":           "bad.turnstile@example.test",
		"password":        testStaffPass,
		"passwordConfirm": testStaffPass,
		"turnstileToken":  "wrong",
		"terms":           true,
	}, "")
	expectStatus(t, res, http.StatusBadRequest, "signup rejects invalid turnstile token")

	// Missing legal acceptance rejected.
	res = env.do(http.MethodPost, "/api/collections/users/records", map[string]any{
		"name":            "No Terms",
		"email":           "no.terms@example.test",
		"password":        testStaffPass,
		"passwordConfirm": testStaffPass,
		"turnstileToken":  "valid-turnstile-token",
	}, "")
	expectStatus(t, res, http.StatusBadRequest, "signup rejects missing terms acceptance")

	// Valid public signup creates active, unverified, non-admin user and records legal acceptances.
	res = env.do(http.MethodPost, "/api/collections/users/records", map[string]any{
		"name":            "New Staff",
		"email":           "New.Signup@Example.Test",
		"password":        testStaffPass,
		"passwordConfirm": testStaffPass,
		"turnstileToken":  "valid-turnstile-token",
		"terms":           true,
	}, "")
	expectStatus(t, res, http.StatusOK, "valid public signup")
	newID, _ := res.json(t)["id"].(string)

	createdUser, err := env.app.FindRecordById(auth.CollectionUsers, newID)
	if err != nil {
		t.Fatal(err)
	}
	if createdUser.Email() != "new.signup@example.test" ||
		!createdUser.GetBool("active") ||
		createdUser.GetBool("site_admin") ||
		createdUser.Verified() {
		t.Fatalf("unexpected created staff state: email=%q active=%v site_admin=%v verified=%v",
			createdUser.Email(), createdUser.GetBool("active"), createdUser.GetBool("site_admin"), createdUser.Verified())
	}

	env.waitForMail(createdUser.Email(), 3*time.Second)

	legalRows, err := env.app.FindRecordsByFilter(auth.CollectionLegalAcceptances, "user = {:u}", "", 0, 0, map[string]any{"u": newID})
	if err != nil || len(legalRows) != 2 {
		t.Fatalf("expected 2 legal acceptance rows (terms + privacy), got %d, err=%v", len(legalRows), err)
	}

	legal, err := env.app.FindCollectionByNameOrId(auth.CollectionLegalAcceptances)
	if err != nil {
		t.Fatal(err)
	}
	env.app.OnRecordCreate(legal.Id).BindFunc(func(_ *core.RecordEvent) error {
		return errors.New("test registration legal-write failure")
	})
	res = env.do(http.MethodPost, "/api/collections/users/records", map[string]any{
		"name": "Legal Write Failure", "email": "failed.acceptance@example.test",
		"password": testStaffPass, "passwordConfirm": testStaffPass,
		"terms": true, "turnstileToken": "valid-turnstile-token",
	}, "")
	expectStatus(t, res, http.StatusInternalServerError, "atomic registration")
	if _, err := env.app.FindAuthRecordByEmail(auth.CollectionUsers, "failed.acceptance@example.test"); err == nil {
		t.Fatal("registration persisted despite a legal-write failure")
	}

	// Closing registration again blocks further public signups.
	if err := auth.SetRegistrationsEnabled(env.app, false); err != nil {
		t.Fatal(err)
	}
	res = env.do(http.MethodPost, "/api/collections/users/records", map[string]any{
		"name":            "After Close",
		"email":           "after.close@example.test",
		"password":        testStaffPass,
		"passwordConfirm": testStaffPass,
		"turnstileToken":  "valid-turnstile-token",
		"terms":           true,
	}, "")
	if res.status != http.StatusBadRequest && res.status != http.StatusForbidden {
		t.Fatalf("signup after re-closing status = %d, want 400 or 403", res.status)
	}
}

// ---------------------------------------------------------------------------
// 6. Superuser separation & locked policy/internal collections
// ---------------------------------------------------------------------------

func TestSuperuserSeparationAndLockedCollections(t *testing.T) {
	env := newTestEnv(t)

	const suPass = "SuperuserOperatorPass9!"
	su := env.createSuperuser("ops.admin@example.test", suPass)
	staff := env.createStaff("regular.staff@example.test", true, true)
	staffToken := env.signInStaff(staff.Email(), testStaffPass, nil)

	// Superuser password auth issues a token directly without staff MFA hook interference.
	res := env.do(http.MethodPost, "/api/collections/_superusers/auth-with-password", map[string]any{
		"identity": su.Email(),
		"password": suPass,
	}, "")
	expectStatus(t, res, http.StatusOK, "superuser native password auth")
	suToken, _ := res.json(t)["token"].(string)
	if suToken == "" {
		t.Fatal("superuser auth response missing token")
	}

	// Superuser auth-refresh remains enabled while app-user refresh is blocked.
	res = env.do(http.MethodPost, "/api/collections/_superusers/auth-refresh", nil, suToken)
	expectStatus(t, res, http.StatusOK, "superuser native auth-refresh stays enabled")

	// Superuser token is rejected by staff step-up verification (strictly separate from app roles).
	if _, err := auth.VerifyRecentStaffToken(env.app, suToken, auth.StepUpMaxAge, time.Now().UTC()); !errors.Is(err, auth.ErrTokenInvalid) {
		t.Fatalf("superuser token must not satisfy VerifyRecentStaffToken, got %v", err)
	}

	// Locked collections reject staff tokens on list/view/create.
	lockedCollections := []string{
		auth.CollectionSiteSettings,
		auth.CollectionCompanies,
		auth.CollectionCompanyMembers,
		auth.CollectionChallengeReservations,
		auth.CollectionPortalContactLinks,
		auth.CollectionCompanyInvitations,
		auth.CollectionLegalAcceptances,
		auth.CollectionSecurityEvents,
		auth.CollectionAuditRows,
	}
	for _, col := range lockedCollections {
		expectStatus(t, env.do(http.MethodGet, "/api/collections/"+col+"/records", nil, staffToken), http.StatusForbidden, "staff list locked "+col)
		expectStatus(t, env.do(http.MethodPost, "/api/collections/"+col+"/records", map[string]any{}, staffToken), http.StatusForbidden, "staff create locked "+col)
	}
}

// ---------------------------------------------------------------------------
// 7. Company roles, sections, live membership, and single-use invitations
// ---------------------------------------------------------------------------

func TestCompanyRolesSectionsAndInvitations(t *testing.T) {
	env := newTestEnv(t)

	owner := env.createStaff("owner@example.test", true, true)
	accountant := env.createStaff("accountant@example.test", true, true)
	customUser := env.createStaff("custom@example.test", true, true)
	invitee := env.createStaff("invitee@example.test", true, true)
	wrongUser := env.createStaff("wrong.user@example.test", true, true)
	unverifiedInvitee := env.createStaff("unverified.invitee@example.test", true, false)

	company := env.createCompany("Ledger Works", "ledger-works", true)

	ownerMem := env.createMembership(company.Id, owner.Id, auth.RoleOwner, nil, true)
	accMem := env.createMembership(company.Id, accountant.Id, auth.RoleAccountant, nil, true)
	customMem := env.createMembership(company.Id, customUser.Id, auth.RoleCustom, []auth.Section{auth.SectionCustomers, auth.SectionReports}, true)

	// Role & section parity with app/Enums/CompanyRole.php and Section.php.
	if !auth.CanAccessSection(ownerMem, auth.SectionSettings) || !auth.HasCompanyPermission(ownerMem, auth.PermDeleteCompany) {
		t.Fatal("owner should have settings section and delete-company permission")
	}
	if auth.CanAccessSection(accMem, auth.SectionSettings) || !auth.CanAccessSection(accMem, auth.SectionAccounting) || auth.HasCompanyPermission(accMem, auth.PermUpdateCompany) {
		t.Fatal("accountant should access accounting but not settings or management permissions")
	}
	if !auth.CanAccessSection(customMem, auth.SectionCustomers) || !auth.CanAccessSection(customMem, auth.SectionReports) || auth.CanAccessSection(customMem, auth.SectionPayroll) {
		t.Fatal("custom role should only access explicitly assigned sections")
	}

	// Live membership reflects revocation and company deletion immediately.
	if _, err := auth.FindActiveMembership(env.app, company.Id, accountant.Id); err != nil {
		t.Fatalf("expected active membership for accountant: %v", err)
	}
	accMem.Set("active", false)
	if err := env.app.Save(accMem); err != nil {
		t.Fatal(err)
	}
	if _, err := auth.FindActiveMembership(env.app, company.Id, accountant.Id); !errors.Is(err, auth.ErrMembershipNotFound) {
		t.Fatalf("deactivated membership err = %v, want ErrMembershipNotFound", err)
	}

	if _, err := auth.CreateInvitation(env.app, auth.CreateInvitationInput{
		CompanyID: company.Id, Email: customUser.Email(), Role: auth.RoleAccountant, InvitedBy: owner.Id,
	}); !errors.Is(err, auth.ErrAlreadyCompanyMember) {
		t.Fatalf("invite active member error = %v, want ErrAlreadyCompanyMember", err)
	}

	// Invitation validation: owner not assignable, custom needs sections, preset forbids sections.
	if _, err := auth.CreateInvitation(env.app, auth.CreateInvitationInput{
		CompanyID: company.Id,
		Email:     invitee.Email(),
		Role:      auth.RoleOwner,
		InvitedBy: owner.Id,
	}); !errors.Is(err, auth.ErrInvalidRole) {
		t.Fatalf("owner invitation err = %v, want ErrInvalidRole", err)
	}
	if _, err := auth.CreateInvitation(env.app, auth.CreateInvitationInput{
		CompanyID: company.Id,
		Email:     invitee.Email(),
		Role:      auth.RoleCustom,
		InvitedBy: owner.Id,
	}); !errors.Is(err, auth.ErrInvalidSections) {
		t.Fatalf("custom invitation without sections err = %v, want ErrInvalidSections", err)
	}
	if _, err := auth.CreateInvitation(env.app, auth.CreateInvitationInput{
		CompanyID: company.Id,
		Email:     invitee.Email(),
		Role:      auth.RoleAdmin,
		Sections:  []auth.Section{auth.SectionCustomers},
		InvitedBy: owner.Id,
	}); !errors.Is(err, auth.ErrInvalidSections) {
		t.Fatalf("admin invitation with custom sections err = %v, want ErrInvalidSections", err)
	}

	// Create valid invitation -> stores SHA-256 hash, never plaintext.
	inv, err := auth.CreateInvitation(env.app, auth.CreateInvitationInput{
		CompanyID: company.Id,
		Email:     "Invitee@Example.Test",
		Role:      auth.RoleCustom,
		Sections:  []auth.Section{auth.SectionBanking, auth.SectionReports},
		InvitedBy: owner.Id,
		TTL:       time.Hour,
	})
	if err != nil {
		t.Fatalf("CreateInvitation: %v", err)
	}
	if inv.Record.GetString("token_hash") == inv.PlainToken || len(inv.Record.GetString("token_hash")) != 64 {
		t.Fatalf("invitation token_hash must be a 64-char SHA-256 hex digest, not plaintext")
	}

	// Duplicate active pending invitation rejected.
	if _, err := auth.CreateInvitation(env.app, auth.CreateInvitationInput{
		CompanyID: company.Id,
		Email:     invitee.Email(),
		Role:      auth.RoleAccountant,
		InvitedBy: owner.Id,
	}); !errors.Is(err, auth.ErrInvitationDuplicate) {
		t.Fatalf("duplicate invitation err = %v, want ErrInvitationDuplicate", err)
	}

	// Wrong token, wrong email, and unverified user all rejected.
	if _, err := auth.RedeemInvitation(env.app, invitee.Id, "definitely-wrong-token"); !errors.Is(err, auth.ErrInvitationInvalid) {
		t.Fatalf("wrong invitation token err = %v, want ErrInvitationInvalid", err)
	}
	if _, err := auth.RedeemInvitation(env.app, wrongUser.Id, inv.PlainToken); !errors.Is(err, auth.ErrInvitationEmailMismatch) {
		t.Fatalf("wrong recipient err = %v, want ErrInvitationEmailMismatch", err)
	}

	unverifiedInv, err := auth.CreateInvitation(env.app, auth.CreateInvitationInput{
		CompanyID: company.Id,
		Email:     unverifiedInvitee.Email(),
		Role:      auth.RoleAccountant,
		InvitedBy: owner.Id,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := auth.RedeemInvitation(env.app, unverifiedInvitee.Id, unverifiedInv.PlainToken); !errors.Is(err, auth.ErrIneligibleAccount) {
		t.Fatalf("unverified recipient err = %v, want ErrIneligibleAccount", err)
	}

	// Cancelled invitation rejected.
	if err := auth.CancelInvitation(env.app, unverifiedInv.Record.Id, owner.Id); err != nil {
		t.Fatal(err)
	}
	unverifiedInvitee.SetVerified(true)
	if err := env.app.Save(unverifiedInvitee); err != nil {
		t.Fatal(err)
	}
	if _, err := auth.RedeemInvitation(env.app, unverifiedInvitee.Id, unverifiedInv.PlainToken); !errors.Is(err, auth.ErrInvitationCancelled) {
		t.Fatalf("cancelled invitation err = %v, want ErrInvitationCancelled", err)
	}

	// Expired invitation is rejected and can be superseded by a fresh invitation.
	expiredUser := env.createStaff("expired.invitee@example.test", true, true)
	expiredInv, err := auth.CreateInvitation(env.app, auth.CreateInvitationInput{
		CompanyID: company.Id,
		Email:     expiredUser.Email(),
		Role:      auth.RoleAccountant,
		InvitedBy: owner.Id,
		TTL:       time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	expiredInv.Record.Set("expires_at", time.Now().UTC().Add(-time.Minute))
	if err := env.app.Save(expiredInv.Record); err != nil {
		t.Fatal(err)
	}
	if _, err := auth.RedeemInvitation(env.app, expiredUser.Id, expiredInv.PlainToken); !errors.Is(err, auth.ErrInvitationExpired) {
		t.Fatalf("expired invitation err = %v, want ErrInvitationExpired", err)
	}
	reissuedInv, err := auth.CreateInvitation(env.app, auth.CreateInvitationInput{
		CompanyID: company.Id,
		Email:     expiredUser.Email(),
		Role:      auth.RoleAccountant,
		InvitedBy: owner.Id,
		TTL:       time.Hour,
	})
	if err != nil {
		t.Fatalf("reissue invitation after expiry: %v", err)
	}
	if _, err := auth.RedeemInvitation(env.app, expiredUser.Id, reissuedInv.PlainToken); err != nil {
		t.Fatalf("redeem reissued invitation: %v", err)
	}

	// Concurrent invitation redemption: exactly one caller wins.
	const contenders = 6
	start := make(chan struct{})
	errs := make([]error, contenders)
	var wg sync.WaitGroup
	for i := 0; i < contenders; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			_, errs[idx] = auth.RedeemInvitation(env.app, invitee.Id, inv.PlainToken)
		}(i)
	}
	close(start)
	wg.Wait()

	wins := 0
	for _, e := range errs {
		switch {
		case e == nil:
			wins++
		case errors.Is(e, auth.ErrInvitationAlreadyAccepted):
			// expected loser
		default:
			t.Fatalf("unexpected concurrent invitation redemption error: %v (all=%v)", e, errs)
		}
	}
	if wins != 1 {
		t.Fatalf("concurrent invitation redemption wins = %d, want exactly 1 (errs=%v)", wins, errs)
	}

	liveMem, err := auth.FindActiveMembership(env.app, company.Id, invitee.Id)
	if err != nil {
		t.Fatalf("expected active membership after invitation redemption: %v", err)
	}
	if !auth.CanAccessSection(liveMem, auth.SectionBanking) || !auth.CanAccessSection(liveMem, auth.SectionReports) || auth.CanAccessSection(liveMem, auth.SectionSettings) {
		t.Fatalf("unexpected invited custom sections: %v", liveMem.GetStringSlice("sections"))
	}
}

// ---------------------------------------------------------------------------
// 8. Company membership management and invitation lifecycle
// ---------------------------------------------------------------------------

// Covers tests/Feature/Companies/CompanyMemberTest.php,
// tests/Feature/Companies/MemberSectionAccessTest.php and
// tests/Feature/Audit/MembershipSecurityLogTest.php.
func TestCompanyMemberManagementRulesAndAudit(t *testing.T) {
	env := newTestEnv(t)

	owner := env.createStaff("owner@example.test", true, true)
	secondOwner := env.createStaff("second.owner@example.test", true, true)
	admin := env.createStaff("admin@example.test", true, true)
	member := env.createStaff("member@example.test", true, true)
	other := env.createStaff("other@example.test", true, true)

	company := env.createCompany("Ledger Works", "ledger-works", true)
	otherCompany := env.createCompany("Other Works", "other-works", true)
	env.createMembership(company.Id, owner.Id, auth.RoleOwner, nil, true)
	env.createMembership(company.Id, secondOwner.Id, auth.RoleOwner, nil, true)
	env.createMembership(company.Id, admin.Id, auth.RoleAdmin, nil, true)
	memberMembership := env.createMembership(company.Id, member.Id, auth.RoleAccountant, nil, true)
	env.createMembership(otherCompany.Id, other.Id, auth.RoleAccountant, nil, true)

	// Owner changes an accountant to admin.
	change, err := auth.UpdateMemberAccess(env.app, company.Id, owner.Id, member.Id, auth.RoleAdmin, nil)
	if err != nil {
		t.Fatalf("owner update member role: %v", err)
	}
	if !change.Changed || change.Downgraded || change.Membership.GetString("role") != string(auth.RoleAdmin) {
		t.Fatalf("unexpected change = %#v", change)
	}
	event := env.latestSecurityEvent(auth.EventCompanyMemberRoleChanged)
	if event == nil || event.GetString("user") != owner.Id {
		t.Fatalf("role change event = %#v", event)
	}
	if event.GetString("metadata") == "" {
		t.Fatalf("role change event metadata missing: %#v", event)
	}

	// Custom sections are stored; a preset role clears them.
	if _, err := auth.UpdateMemberAccess(env.app, company.Id, owner.Id, member.Id, auth.RoleCustom,
		[]string{string(auth.SectionBanking), string(auth.SectionReports)}); err != nil {
		t.Fatalf("owner update custom sections: %v", err)
	}
	customMembership, err := auth.FindActiveMembership(env.app, company.Id, member.Id)
	if err != nil || !auth.CanAccessSection(customMembership, auth.SectionBanking) || auth.CanAccessSection(customMembership, auth.SectionCustomers) {
		t.Fatalf("custom membership sections = %v, err=%v", customMembership, err)
	}
	if _, err := auth.UpdateMemberAccess(env.app, company.Id, owner.Id, member.Id, auth.RoleAccountant, nil); err != nil {
		t.Fatalf("preset role clears sections: %v", err)
	}
	presetMembership, err := auth.FindActiveMembership(env.app, company.Id, member.Id)
	if err != nil || len(presetMembership.GetStringSlice("sections")) != 0 {
		t.Fatalf("preset membership sections = %v, err=%v", presetMembership.GetStringSlice("sections"), err)
	}

	// Only an owner can manage members. An admin is refused.
	if _, err := auth.UpdateMemberAccess(env.app, company.Id, admin.Id, member.Id, auth.RoleCustom, []string{"banking"}); !errors.Is(err, auth.ErrMemberPermissionDenied) {
		t.Fatalf("admin update member err = %v, want ErrMemberPermissionDenied", err)
	}
	if _, err := auth.RemoveMember(env.app, company.Id, admin.Id, member.Id); !errors.Is(err, auth.ErrMemberPermissionDenied) {
		t.Fatalf("admin remove member err = %v, want ErrMemberPermissionDenied", err)
	}

	// Members cannot elevate or otherwise modify themselves.
	if _, err := auth.UpdateMemberAccess(env.app, company.Id, member.Id, member.Id, auth.RoleAdmin, nil); !errors.Is(err, auth.ErrCannotModifySelf) {
		t.Fatalf("self elevation err = %v, want ErrCannotModifySelf", err)
	}
	if _, err := auth.RemoveMember(env.app, company.Id, owner.Id, owner.Id); !errors.Is(err, auth.ErrCannotModifySelf) {
		t.Fatalf("self removal err = %v, want ErrCannotModifySelf", err)
	}

	// A member from another company is not addressable.
	if _, err := auth.UpdateMemberAccess(env.app, company.Id, owner.Id, other.Id, auth.RoleAdmin, nil); !errors.Is(err, auth.ErrMemberNotFound) {
		t.Fatalf("cross-company update err = %v, want ErrMemberNotFound", err)
	}

	// A second owner may be demoted; the sole remaining owner stays protected by
	// the self guard.
	if _, err := auth.UpdateMemberAccess(env.app, company.Id, owner.Id, secondOwner.Id, auth.RoleAdmin, nil); err != nil {
		t.Fatalf("demote a second owner: %v", err)
	}
	if _, err := auth.UpdateMemberAccess(env.app, company.Id, owner.Id, owner.Id, auth.RoleAdmin, nil); !errors.Is(err, auth.ErrCannotModifySelf) {
		t.Fatalf("sole owner self-demotion err = %v, want ErrCannotModifySelf", err)
	}
	var owners int
	if err := env.app.DB().NewQuery("SELECT COUNT(*) FROM company_members WHERE company = {:company} AND role = 'owner' AND active = 1 AND revoked_at = ''").
		Bind(map[string]any{"company": company.Id}).Row(&owners); err != nil || owners != 1 {
		t.Fatalf("active owners after demotion = %d, err=%v", owners, err)
	}

	// Removal deactivates the membership, records the event and rotates the
	// target's token so the revoked session stops working immediately.
	memberToken, err := member.NewAuthToken()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := auth.RemoveMember(env.app, company.Id, owner.Id, member.Id); err != nil {
		t.Fatalf("owner remove member: %v", err)
	}
	if _, err := auth.FindActiveMembership(env.app, company.Id, member.Id); !errors.Is(err, auth.ErrMembershipNotFound) {
		t.Fatalf("removed membership lookup err = %v, want ErrMembershipNotFound", err)
	}
	if _, err := env.app.FindAuthRecordByToken(memberToken, core.TokenTypeAuth); err == nil {
		t.Fatal("removed member's existing token must stop working after removal")
	}
	if event := env.latestSecurityEvent(auth.EventCompanyMemberRemoved); event == nil || event.GetString("user") != owner.Id {
		t.Fatalf("removal event = %#v", event)
	}

	// Cross-company membership of the actor remains untouched.
	if _, err := auth.FindActiveMembership(env.app, otherCompany.Id, other.Id); err != nil {
		t.Fatalf("other company membership should be active: %v", err)
	}
	_ = memberMembership
}

// Covers tests/Feature/Companies/CompanyInvitationTest.php and
// tests/Feature/Companies/MemberSectionAccessTest.php.
func TestInvitationResendPreviewExpiryReuseAndEmail(t *testing.T) {
	env := newTestEnv(t)

	owner := env.createStaff("owner@example.test", true, true)
	invitee := env.createStaff("invitee@example.test", true, true)
	company := env.createCompany("Ledger Works", "ledger-works", true)
	env.createMembership(company.Id, owner.Id, auth.RoleOwner, nil, true)

	created, err := auth.CreateInvitation(env.app, auth.CreateInvitationInput{
		CompanyID: company.Id,
		Email:     "invitee@example.test",
		Role:      auth.RoleCustom,
		Sections:  []auth.Section{auth.SectionBanking},
		InvitedBy: owner.Id,
	})
	if err != nil {
		t.Fatal(err)
	}

	preview, err := auth.PreviewInvitation(env.app, created.PlainToken)
	if err != nil {
		t.Fatalf("preview invitation: %v", err)
	}
	if preview.CompanySlug != company.GetString("slug") || preview.Email != "invitee@example.test" ||
		preview.Status != "pending" || preview.Role != string(auth.RoleCustom) {
		t.Fatalf("preview = %#v", preview)
	}

	// Resend rotates the token and extends the expiry; the old link stops working.
	oldToken := created.PlainToken
	resend, err := auth.ResendInvitation(env.app, company.Id, created.Record.Id, owner.Id, time.Hour)
	if err != nil {
		t.Fatalf("resend invitation: %v", err)
	}
	if resend.PlainToken == oldToken {
		t.Fatal("resend must issue a new plaintext token")
	}
	if _, err := auth.FindInvitationByToken(env.app, oldToken); !errors.Is(err, auth.ErrInvitationInvalid) {
		t.Fatalf("old invitation token err = %v, want ErrInvitationInvalid", err)
	}

	// With SMTP off the mail path logs and skips delivery without failing the
	// invitation.
	env.mailer.Reset()
	if sent, err := auth.SendInvitationEmail(env.app, resend); err != nil || sent || env.mailer.TotalSend() != 0 {
		t.Fatalf("disabled SMTP send sent=%v err=%v total=%d", sent, err, env.mailer.TotalSend())
	}

	// The invitation email goes through PocketBase's MailClient when SMTP is on.
	env.app.Settings().SMTP.Enabled = true
	if err := env.app.Save(env.app.Settings()); err != nil {
		t.Fatal(err)
	}
	env.mailer.Reset()
	sent, err := auth.SendInvitationEmail(env.app, resend)
	if err != nil || !sent || env.mailer.TotalSend() != 1 {
		t.Fatalf("send invitation email sent=%v err=%v total=%d", sent, err, env.mailer.TotalSend())
	}
	message := env.mailer.LastMessage()
	if !strings.Contains(message.Subject, "Ledger Works") || !strings.Contains(message.Text, resend.PlainToken) {
		t.Fatalf("invitation email = %#v", message)
	}

	// Expired invitations cannot be redeemed, and resending an expired invitation
	// issues a working replacement.
	resend.Record.Set("expires_at", time.Now().UTC().Add(-time.Minute))
	if err := env.app.Save(resend.Record); err != nil {
		t.Fatal(err)
	}
	if _, err := auth.RedeemInvitation(env.app, invitee.Id, resend.PlainToken); !errors.Is(err, auth.ErrInvitationExpired) {
		t.Fatalf("expired invitation err = %v, want ErrInvitationExpired", err)
	}
	replacement, err := auth.ResendInvitation(env.app, company.Id, resend.Record.Id, owner.Id, time.Hour)
	if err != nil {
		t.Fatalf("resend expired invitation: %v", err)
	}
	membership, err := auth.RedeemInvitation(env.app, invitee.Id, replacement.PlainToken)
	if err != nil {
		t.Fatalf("redeem replacement invitation: %v", err)
	}
	if membership.GetString("role") != string(auth.RoleCustom) {
		t.Fatalf("replacement membership role = %q", membership.GetString("role"))
	}

	// Single-use: the same link cannot be redeemed again.
	if _, err := auth.RedeemInvitation(env.app, invitee.Id, replacement.PlainToken); !errors.Is(err, auth.ErrInvitationAlreadyAccepted) {
		t.Fatalf("reused invitation err = %v, want ErrInvitationAlreadyAccepted", err)
	}
}

// Covers tests/Feature/Companies/CompanyInvitationTest.php and
// tests/Feature/Auth/RegistrationTest.php for the invitation-link registration
// gates.
func TestInvitationRegistrationRespectsRegistrationsTermsAndReuse(t *testing.T) {
	env := newTestEnv(t)

	owner := env.createStaff("owner@example.test", true, true)
	company := env.createCompany("Ledger Works", "ledger-works", true)
	env.createMembership(company.Id, owner.Id, auth.RoleOwner, nil, true)

	created, err := auth.CreateInvitation(env.app, auth.CreateInvitationInput{
		CompanyID: company.Id,
		Email:     "new.hire@example.test",
		Role:      auth.RoleCustom,
		Sections:  []auth.Section{auth.SectionReports},
		InvitedBy: owner.Id,
	})
	if err != nil {
		t.Fatal(err)
	}
	input := auth.InvitationRegistrationInput{
		Name:            "New Hire",
		Email:           "new.hire@example.test",
		Password:        testStaffPass,
		PasswordConfirm: testStaffPass,
		Terms:           true,
	}

	if _, err := auth.RegisterInvitationUser(env.app, created.PlainToken, input); !errors.Is(err, auth.ErrRegistrationsClosed) {
		t.Fatalf("closed registration err = %v, want ErrRegistrationsClosed", err)
	}
	if err := auth.SetRegistrationsEnabled(env.app, true); err != nil {
		t.Fatal(err)
	}
	noTerms := input
	noTerms.Terms = false
	if _, err := auth.RegisterInvitationUser(env.app, created.PlainToken, noTerms); !errors.Is(err, auth.ErrTermsNotAccepted) {
		t.Fatalf("missing terms err = %v, want ErrTermsNotAccepted", err)
	}
	weak := input
	weak.Password, weak.PasswordConfirm = "short", "short"
	if _, err := auth.RegisterInvitationUser(env.app, created.PlainToken, weak); !errors.Is(err, auth.ErrWeakPassword) {
		t.Fatalf("weak password err = %v, want ErrWeakPassword", err)
	}

	result, err := auth.RegisterInvitationUser(env.app, created.PlainToken, input)
	if err != nil {
		t.Fatalf("register via invitation: %v", err)
	}
	if !result.User.Verified() || !result.User.GetBool("active") || result.User.GetBool("site_admin") {
		t.Fatalf("registered user = %#v", result.User)
	}
	if result.Membership.GetString("role") != string(auth.RoleCustom) ||
		!auth.CanAccessSection(result.Membership, auth.SectionReports) ||
		auth.CanAccessSection(result.Membership, auth.SectionCustomers) {
		t.Fatalf("registered membership sections = %v", result.Membership.GetStringSlice("sections"))
	}
	acceptances, err := env.app.FindRecordsByFilter(auth.CollectionLegalAcceptances, "user = {:user}", "", 0, 0, map[string]any{"user": result.User.Id})
	if err != nil || len(acceptances) != 2 {
		t.Fatalf("legal acceptances = %d, err=%v", len(acceptances), err)
	}

	// The token is single-use.
	if _, err := auth.RegisterInvitationUser(env.app, created.PlainToken, input); !errors.Is(err, auth.ErrInvitationAlreadyAccepted) {
		t.Fatalf("reused registration token err = %v, want ErrInvitationAlreadyAccepted", err)
	}

	// An existing account cannot re-register through an invitation.
	existingUser := env.createStaff("existing@example.test", true, true)
	second, err := auth.CreateInvitation(env.app, auth.CreateInvitationInput{
		CompanyID: company.Id, Email: existingUser.Email(), Role: auth.RoleAccountant, InvitedBy: owner.Id,
	})
	if err != nil {
		t.Fatal(err)
	}
	existing := input
	existing.Email = existingUser.Email()
	if _, err := auth.RegisterInvitationUser(env.app, second.PlainToken, existing); !errors.Is(err, auth.ErrEmailAlreadyRegistered) {
		t.Fatalf("existing account err = %v, want ErrEmailAlreadyRegistered", err)
	}
}

func TestPortalOTPRequestPerEmailThrottle(t *testing.T) {
	env := newTestEnv(t)
	admin := env.createStaff("portal.throttle.admin@example.test", true, true)
	company := env.createCompany("Portal Throttle Co", "portal-throttle-co", true)
	email := "portal.throttle@example.test"
	if _, err := auth.EnrollPortalContact(env.app, auth.EnrollPortalContactInput{
		Audience: auth.AudienceEmployee, CompanyID: company.Id,
		ContactRef: "contact-throttle", Email: email, EnrolledBy: admin.Id,
	}); err != nil {
		t.Fatal(err)
	}

	request := func(want int) httpRes {
		t.Helper()
		res := env.do(http.MethodPost, "/api/collections/"+auth.CollectionEmployeePortal+"/request-otp",
			map[string]any{"email": email}, "")
		expectStatus(t, res, want, "portal request OTP")
		return res
	}
	for i := 0; i < 5; i++ {
		request(http.StatusOK)
	}
	refused := request(http.StatusTooManyRequests)
	if refused.header.Get("Retry-After") == "" {
		t.Fatal("throttled portal request is missing Retry-After")
	}

	// An address nobody has is limited the same way, so the limit does not tell
	// a caller which addresses exist.
	for i, want := range []int{200, 200, 200, 200, 200, 429} {
		expectStatus(t, env.do(http.MethodPost, "/api/collections/"+auth.CollectionEmployeePortal+"/request-otp",
			map[string]any{"email": "nobody@example.test"}, ""), want, fmt.Sprintf("unknown address request %d", i+1))
	}
	// So is an address spelled with different capitals.
	expectStatus(t, env.do(http.MethodPost, "/api/collections/"+auth.CollectionEmployeePortal+"/request-otp",
		map[string]any{"email": strings.ToUpper(email)}, ""), http.StatusTooManyRequests, "same address in capitals")

	// Another email still has its own budget.
	other := "portal.throttle.other@example.test"
	if _, err := auth.EnrollPortalContact(env.app, auth.EnrollPortalContactInput{
		Audience: auth.AudienceEmployee, CompanyID: company.Id,
		ContactRef: "contact-throttle-other", Email: other, EnrolledBy: admin.Id,
	}); err != nil {
		t.Fatal(err)
	}
	expectStatus(t, env.do(http.MethodPost, "/api/collections/"+auth.CollectionEmployeePortal+"/request-otp",
		map[string]any{"email": other}, ""), http.StatusOK, "other portal email request OTP")
}
