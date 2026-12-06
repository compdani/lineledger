package ops

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"ganigeorgiev.com/pocketbase/pocketbase/apis"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tests"
)

const testOperatorIP = "127.0.0.1"

func nativeMux(t *testing.T, app *tests.TestApp) http.Handler {
	t.Helper()

	router, err := apis.NewRouter(app)
	if err != nil {
		t.Fatalf("build native PocketBase router: %v", err)
	}

	serveEvent := new(core.ServeEvent)
	serveEvent.App = app
	serveEvent.Router = router

	// Exercise HTTP and database behavior without the wall-clock scheduler.
	app.OnServe().Unbind("__pbCronStart__")
	if err := app.OnServe().Trigger(serveEvent, func(se *core.ServeEvent) error {
		return se.Next()
	}); err != nil {
		t.Fatalf("trigger serve hooks: %v", err)
	}

	mux, err := router.BuildMux()
	if err != nil {
		t.Fatalf("build native mux: %v", err)
	}
	return mux
}

func createSuperuser(t *testing.T, app *tests.TestApp) *core.Record {
	t.Helper()

	collection, err := app.FindCachedCollectionByNameOrId(core.CollectionNameSuperusers)
	if err != nil {
		t.Fatalf("find superusers collection: %v", err)
	}
	record := core.NewRecord(collection)
	record.SetEmail("operator@example.test")
	record.SetPassword("CorrectHorseBattery9!")
	if err := app.Save(record); err != nil {
		t.Fatalf("create test superuser: %v", err)
	}
	return record
}

func nativeJSON(t *testing.T, mux http.Handler, method, path, body, token string) *httptest.ResponseRecorder {
	t.Helper()

	request := httptest.NewRequest(method, path, bytes.NewBufferString(body))
	request.RemoteAddr = testOperatorIP + ":12345"
	request.Header.Set("Content-Type", "application/json")
	if token != "" {
		request.Header.Set("Authorization", token)
	}

	recorder := httptest.NewRecorder()
	mux.ServeHTTP(recorder, request)
	return recorder
}

func TestNativeSuperuserMFAAndIPAllowlist(t *testing.T) {
	t.Setenv("pb_test_env", strings.Repeat("k", 32))
	app := newTestApp(t)

	if _, err := Apply(app, testProductionConfig()); err != nil {
		t.Fatalf("apply production settings: %v", err)
	}
	superuser := createSuperuser(t, app)
	mux := nativeMux(t, app)

	// First factor is password. Native MFA returns an mfaId instead of a token.
	passwordResponse := nativeJSON(t, mux, http.MethodPost,
		"/api/collections/_superusers/auth-with-password",
		`{"identity":"operator@example.test","password":"CorrectHorseBattery9!"}`, "")
	if passwordResponse.Code != http.StatusUnauthorized {
		t.Fatalf("password auth status = %d, want 401; body=%s", passwordResponse.Code, passwordResponse.Body.String())
	}
	var challenge struct {
		MFAID string `json:"mfaId"`
	}
	if err := json.Unmarshal(passwordResponse.Body.Bytes(), &challenge); err != nil {
		t.Fatalf("decode MFA challenge: %v; body=%s", err, passwordResponse.Body.String())
	}
	if challenge.MFAID == "" {
		t.Fatalf("password auth did not return a native mfaId: %s", passwordResponse.Body.String())
	}

	// Create the second-factor OTP through the native model. The request route
	// would send mail in the background; this test is about native MFA
	// completion, not SMTP delivery.
	collection, err := app.FindCachedCollectionByNameOrId(core.CollectionNameSuperusers)
	if err != nil {
		t.Fatal(err)
	}
	otp := core.NewOTP(app)
	otp.SetCollectionRef(collection.Id)
	otp.SetRecordRef(superuser.Id)
	otp.SetPassword("12345678")
	if err := app.Save(otp); err != nil {
		t.Fatalf("create native OTP: %v", err)
	}

	otpResponse := nativeJSON(t, mux, http.MethodPost,
		"/api/collections/_superusers/auth-with-otp",
		`{"otpId":"`+otp.Id+`","password":"12345678","mfaId":"`+challenge.MFAID+`"}`, "")
	if otpResponse.Code != http.StatusOK {
		t.Fatalf("OTP+MFA auth status = %d, want 200; body=%s", otpResponse.Code, otpResponse.Body.String())
	}
	var auth struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(otpResponse.Body.Bytes(), &auth); err != nil {
		t.Fatalf("decode auth response: %v", err)
	}
	if auth.Token == "" {
		t.Fatal("native OTP+MFA auth did not issue a token")
	}

	// The configured operator address is allowed to use the issued token.
	listResponse := nativeJSON(t, mux, http.MethodGet,
		"/api/collections/_superusers/records?perPage=1", "", auth.Token)
	if listResponse.Code != http.StatusOK {
		t.Fatalf("inside allowlist status = %d, want 200; body=%s", listResponse.Code, listResponse.Body.String())
	}
}

func TestNativeSuperuserAllowlistRejectsOutsideIP(t *testing.T) {
	t.Setenv("pb_test_env", strings.Repeat("k", 32))
	app := newTestApp(t)

	cfg := testProductionConfig()
	cfg.Superuser.IPs = []string{"10.0.0.0/8"}
	if _, err := Apply(app, cfg); err != nil {
		t.Fatalf("apply restricted production settings: %v", err)
	}

	// Generate the token through the native model so the test does not need a
	// second settings write after HTTP traffic starts.
	superuser := createSuperuser(t, app)
	token, err := superuser.NewAuthToken()
	if err != nil {
		t.Fatalf("create superuser token: %v", err)
	}
	mux := nativeMux(t, app)

	response := nativeJSON(t, mux, http.MethodGet,
		"/api/collections/_superusers/records?perPage=1", "", token)
	if response.Code != http.StatusForbidden {
		t.Fatalf("outside allowlist status = %d, want 403; body=%s", response.Code, response.Body.String())
	}
}

func TestNativeSuperuserAllowlistUsesConfiguredClientIPSource(t *testing.T) {
	t.Setenv("pb_test_env", strings.Repeat("k", 32))
	app := newTestApp(t)
	cfg := testProductionConfig()
	cfg.Superuser.IPs = []string{"192.0.2.0/24"}
	superuser := createSuperuser(t, app)
	token, err := superuser.NewAuthToken()
	if err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		trust bool
		want  int
	}{
		{true, http.StatusOK},
		{false, http.StatusForbidden},
	} {
		cfg.TrustForwardedFor = tc.trust
		if _, err := Apply(app, cfg); err != nil {
			t.Fatal(err)
		}
		mux := nativeMux(t, app)
		req := httptest.NewRequest(http.MethodGet, "/api/collections/_superusers/records?perPage=1", nil)
		req.RemoteAddr = "198.51.100.2:12345"
		req.Header.Set("Authorization", token)
		req.Header.Set(TrustedProxyHeader, "192.0.2.10")
		response := httptest.NewRecorder()
		mux.ServeHTTP(response, req)
		if response.Code != tc.want {
			t.Fatalf("trust forwarded addresses = %v: status = %d, want %d", tc.trust, response.Code, tc.want)
		}
	}
}

func TestNativeLocalDefaultsAllowPasswordOnlySuperuser(t *testing.T) {
	app := newTestApp(t)

	if _, err := Apply(app, DefaultConfig()); err != nil {
		t.Fatalf("apply local defaults: %v", err)
	}
	createSuperuser(t, app)
	mux := nativeMux(t, app)

	response := nativeJSON(t, mux, http.MethodPost,
		"/api/collections/_superusers/auth-with-password",
		`{"identity":"operator@example.test","password":"CorrectHorseBattery9!"}`, "")
	if response.Code != http.StatusOK {
		t.Fatalf("local password auth status = %d, want 200; body=%s", response.Code, response.Body.String())
	}
	var auth struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &auth); err != nil {
		t.Fatalf("decode auth response: %v", err)
	}
	if auth.Token == "" {
		t.Fatal("local password-only superuser login did not issue a token")
	}
}
