package postingtest

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/pocketbase/apis"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/web"
	_ "github.com/compdani/lineledger/migrations"
)

func TestLogoutAllAndPasswordConfirmation(t *testing.T) {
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
	web.RegisterSessionRoutes(router, policy)
	mux, err := router.BuildMux()
	if err != nil {
		t.Fatal(err)
	}
	col, err := app.FindCollectionByNameOrId(auth.CollectionUsers)
	if err != nil {
		t.Fatal(err)
	}
	staff := core.NewRecord(col)
	staff.SetEmail("session@example.test")
	staff.Set("name", "Session")
	staff.Set("active", true)
	staff.SetPassword("CorrectHorse9!")
	staff.SetVerified(true)
	if err := app.Save(staff); err != nil {
		t.Fatal(err)
	}
	token, err := staff.NewAuthToken()
	if err != nil {
		t.Fatal(err)
	}
	otherDevice, err := staff.NewAuthToken()
	if err != nil {
		t.Fatal(err)
	}
	do := func(path, body, authToken string, want int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if authToken != "" {
			req.Header.Set("Authorization", "Bearer "+authToken)
		}
		res := httptest.NewRecorder()
		mux.ServeHTTP(res, req)
		if res.Code != want {
			t.Fatalf("%s status = %d, want %d; body=%s", path, res.Code, want, res.Body)
		}
		return res
	}

	do(web.APIPrefix+"/auth/confirm-password", `{"password":"nope"}`, "", http.StatusUnauthorized)
	bad := do(web.APIPrefix+"/auth/confirm-password", `{"password":"nope"}`, token, http.StatusUnprocessableEntity)
	if !strings.Contains(bad.Body.String(), "password") {
		t.Fatalf("validation = %s", bad.Body.String())
	}
	do(web.APIPrefix+"/auth/confirm-password", `{"password":"CorrectHorse9!"}`, token, http.StatusNoContent)

	events, err := app.FindRecordsByFilter(auth.CollectionSecurityEvents, "event = {:event}", "", 0, 0, map[string]any{"event": auth.EventPasswordConfirmed})
	if err != nil || len(events) == 0 {
		t.Fatalf("confirmation event missing: %v %d", err, len(events))
	}

	loggedOut := do(web.APIPrefix+"/auth/logout-all", `{"password":"CorrectHorse9!"}`, token, http.StatusOK)
	var continued struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(loggedOut.Body.Bytes(), &continued); err != nil {
		t.Fatal(err)
	}
	if continued.Token == "" || continued.Token == token || continued.Token == otherDevice {
		t.Fatalf("continuation token = %q", continued.Token)
	}
	// The caller stays signed in with the replacement token. The bearer used
	// for the call and every other device's token stop working.
	do(web.APIPrefix+"/auth/confirm-password", `{"password":"CorrectHorse9!"}`, continued.Token, http.StatusNoContent)
	do(web.APIPrefix+"/auth/confirm-password", `{"password":"CorrectHorse9!"}`, token, http.StatusUnauthorized)
	do(web.APIPrefix+"/auth/confirm-password", `{"password":"CorrectHorse9!"}`, otherDevice, http.StatusUnauthorized)

	fresh, err := app.FindRecordById(auth.CollectionUsers, staff.Id)
	if err != nil {
		t.Fatal(err)
	}
	next, err := fresh.NewAuthToken()
	if err != nil {
		t.Fatal(err)
	}
	do(web.APIPrefix+"/auth/logout-all", `{"password":"wrong"}`, next, http.StatusUnprocessableEntity)
	// That is this user's sixth password attempt in a minute, so Fortify's
	// 5-per-minute throttle refuses it. The 429 (not 401) still shows the
	// session survived the wrong-password logout-all: auth runs first.
	throttled := do(web.APIPrefix+"/auth/confirm-password", `{"password":"CorrectHorse9!"}`, continued.Token, http.StatusTooManyRequests)
	if throttled.Header().Get("Retry-After") == "" {
		t.Fatal("throttled password attempt omitted Retry-After")
	}
	if time.Since(fresh.GetDateTime("updated").Time()) < 0 {
		t.Fatal("updated timestamp moved backwards")
	}
}
