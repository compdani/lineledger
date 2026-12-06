package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"testing"

	"ganigeorgiev.com/pocketbase/pocketbase/apis"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tests"
	"ganigeorgiev.com/pocketbase/pocketbase/ui"
)

// TestRoutesRespectPocketBaseReservations mounts the application routes on a
// real PocketBase router and proves that the application namespace and SPA
// catch-all do not shadow native APIs.
func TestRoutesRespectPocketBaseReservations(t *testing.T) {
	app, err := tests.NewTestApp()
	if err != nil {
		t.Fatalf("create disposable PocketBase app: %v", err)
	}
	t.Cleanup(app.Cleanup)

	router, err := apis.NewRouter(app)
	if err != nil {
		t.Fatalf("build PocketBase router: %v", err)
	}

	router.GET("/_/{path...}", apis.Static(ui.DistDirFS, false))

	app.OnServe().BindFunc(func(se *core.ServeEvent) error {
		RegisterHealthRoutes(
			se.Router,
			NewLivenessHandler("test-version"),
			NewReadinessHandler("test-version", PocketBaseReadinessChecks(se.App)...),
		)

		if err := RegisterSPA(se.Router, testWebFS()); err != nil {
			return err
		}

		return se.Next()
	})

	serveEvent := &core.ServeEvent{
		App:    app,
		Router: router,
	}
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

	do := func(method, target string) *httptest.ResponseRecorder {
		t.Helper()

		req := httptest.NewRequest(method, target, nil)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec
	}

	t.Run("liveness", func(t *testing.T) {
		rec := do(http.MethodGet, LivenessPath)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want %d; body=%s", rec.Code, http.StatusOK, rec.Body.String())
		}

		var body healthResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("decode body: %v", err)
		}
		if body.Status != "ok" || body.Version != "test-version" {
			t.Fatalf("body = %+v", body)
		}
	})

	t.Run("readiness fails closed without application migrations", func(t *testing.T) {
		rec := do(http.MethodGet, ReadinessPath)
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("status = %d, want %d; body=%s", rec.Code, http.StatusServiceUnavailable, rec.Body.String())
		}

		var body healthResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("decode body: %v", err)
		}
		if body.Status != "not_ready" {
			t.Fatalf("status field = %q, want not_ready", body.Status)
		}

		statuses := map[string]string{}
		for _, check := range body.Checks {
			statuses[check.Name] = check.Status
		}
		if statuses["database"] != "ok" {
			t.Fatalf("database check = %q, want ok; body=%s", statuses["database"], rec.Body.String())
		}
		if statuses["schema"] != "failed" {
			t.Fatalf("schema check = %q, want failed; body=%s", statuses["schema"], rec.Body.String())
		}

		applied, err := AppliedMigrations(t.Context(), app)
		if err != nil {
			t.Fatalf("AppliedMigrations: %v", err)
		}
		if len(applied) == 0 {
			t.Fatal("AppliedMigrations returned no system migration rows")
		}
	})

	t.Run("native health API remains reachable", func(t *testing.T) {
		rec := do(http.MethodGet, "/api/health")
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want %d; body=%s", rec.Code, http.StatusOK, rec.Body.String())
		}
	})

	t.Run("native collections API is not shadowed", func(t *testing.T) {
		rec := do(http.MethodGet, "/api/collections")
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want %d; body=%s", rec.Code, http.StatusUnauthorized, rec.Body.String())
		}
	})

	t.Run("unknown app API path is JSON 404, not SPA", func(t *testing.T) {
		rec := do(http.MethodGet, "/api/lineledger/does-not-exist")
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want %d; body=%s", rec.Code, http.StatusNotFound, rec.Body.String())
		}
		if rec.Body.String() == testIndexHTML {
			t.Fatal("unknown API path received the SPA index")
		}
	})

	t.Run("native operator path is not SPA", func(t *testing.T) {
		rec := do(http.MethodGet, "/_/")
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want %d; body=%s", rec.Code, http.StatusOK, rec.Body.String())
		}
		if rec.Body.String() == testIndexHTML {
			t.Fatal("operator path received the SPA index")
		}
	})

	t.Run("client route receives SPA shell", func(t *testing.T) {
		rec := do(http.MethodGet, "/companies/acme/invoices")
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want %d; body=%s", rec.Code, http.StatusOK, rec.Body.String())
		}
		if rec.Body.String() != testIndexHTML {
			t.Fatalf("body = %q, want SPA index", rec.Body.String())
		}
	})

	t.Run("every documentation and welcome page receives the SPA shell", func(t *testing.T) {
		source, err := os.ReadFile("../../old/routes/docs.php")
		if err != nil {
			t.Fatal(err)
		}
		matches := regexp.MustCompile(`Route::livewire\('([^']+)'`).FindAllStringSubmatch(string(source), -1)
		if len(matches) != 36 {
			t.Fatalf("routes/docs.php declares %d documentation pages, want 36", len(matches))
		}
		for _, match := range matches {
			rec := do(http.MethodGet, "/"+match[1])
			if rec.Code != http.StatusOK || rec.Body.String() != testIndexHTML {
				t.Fatalf("GET /%s = %d %q, want SPA index", match[1], rec.Code, rec.Body.String())
			}
		}
		rec := do(http.MethodGet, "/welcome")
		if rec.Code != http.StatusOK || rec.Body.String() != testIndexHTML {
			t.Fatalf("GET /welcome = %d %q, want SPA index", rec.Code, rec.Body.String())
		}
	})

	t.Run("asset is served", func(t *testing.T) {
		rec := do(http.MethodGet, "/assets/app-abc123.js")
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want %d; body=%s", rec.Code, http.StatusOK, rec.Body.String())
		}
		if rec.Body.String() != "console.log('LineLedger');" {
			t.Fatalf("body = %q", rec.Body.String())
		}
	})
}
