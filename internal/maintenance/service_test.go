package maintenance

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/pocketbase/apis"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	_ "ganigeorgiev.com/pocketbase/pocketbase/migrations"
	"github.com/compdani/lineledger/internal/jobs"
	"github.com/compdani/lineledger/internal/pbtest"
	_ "github.com/compdani/lineledger/migrations"
)

func TestScheduledRateFetchAndProbe(t *testing.T) {
	app := maintenanceApp(t)
	makeForeignCompany(t, app, "company-one")
	makeForeignCompany(t, app, "company-two")
	now := time.Now().UTC()
	expectedDate := now
	if now.Hour() < 6 {
		expectedDate = now.AddDate(0, 0, -1)
	}
	requests := make(chan string, 8)
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests <- r.URL.Path + " " + r.URL.Query().Get("base") + ":" + r.URL.Query().Get("symbols")
		fmt.Fprint(w, `{"rates":{"CAD":1.234567895,"GBP":0.5}}`)
	}))
	defer provider.Close()
	service := New(app, Settings{RateProvider: Frankfurter{BaseURL: provider.URL, Client: provider.Client()}})
	router, err := apis.NewRouter(app)
	if err != nil {
		t.Fatal(err)
	}
	service.RegisterRoutes(router)
	handler, err := router.BuildMux()
	if err != nil {
		t.Fatal(err)
	}
	getHealth := func(method string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(method, "/health/fx", nil))
		return rec
	}
	rec := getHealth(http.MethodGet)
	if rec.Code != 503 || !strings.Contains(rec.Body.String(), "never fetched") || !strings.Contains(rec.Body.String(), `"expected_pairs":1`) {
		t.Fatalf("initial probe = %d %s", rec.Code, rec.Body.String())
	}
	if err := service.Bind(); err != nil {
		t.Fatal(err)
	}
	if err := app.OnServe().Trigger(&core.ServeEvent{App: app, Router: router}); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-requests:
		want := "/" + expectedDate.Format(time.DateOnly) + " USD:CAD"
		if got != want {
			t.Fatalf("provider request = %q, want %q", got, want)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("scheduled fetch did not call provider")
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		rec = getHealth(http.MethodGet)
		if rec.Code == 200 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("post-fetch probe = %d %s", rec.Code, rec.Body.String())
		}
		time.Sleep(10 * time.Millisecond)
	}
	if rec := getHealth(http.MethodHead); rec.Code != 200 {
		t.Fatalf("HEAD status = %d", rec.Code)
	}
	rates, err := app.FindRecordsByFilter("exchange_rates", "source = 'api'", "", 0, 0)
	if err != nil || len(rates) != 1 || rates[0].GetString("rate") != "1.2345679" {
		t.Fatalf("stored rates = %v, error = %v", rates, err)
	}
}

func TestScheduledMonitorsQueueSanitizedAlerts(t *testing.T) {
	app := maintenanceApp(t)
	service := New(app, Settings{OpsAlertEmail: "ops@example.test", SecurityAlertEmail: "security@example.test"})
	now := time.Now().UTC().Truncate(time.Hour)
	col, err := app.FindCollectionByNameOrId("security_events")
	if err != nil {
		t.Fatal(err)
	}
	for range service.SecurityFailedLogins {
		event := core.NewRecord(col)
		event.Set("event", "login_failed")
		event.Set("recorded_at", now.Add(-time.Minute))
		event.Set("ip_address", "192.0.2.1")
		event.Set("attempted_email", "secret@example.test")
		if err := app.Save(event); err != nil {
			t.Fatal(err)
		}
	}
	queued, err := jobs.Enqueue(app, jobs.Job, jobs.Intent{Kind: "test.failure", DedupeKey: "one"})
	if err != nil {
		t.Fatal(err)
	}
	job, err := app.FindRecordById(string(jobs.Job), queued.ID)
	if err != nil {
		t.Fatal(err)
	}
	job.Set("status", "failed")
	job.Set("terminal_at", now.Add(-time.Minute))
	job.Set("last_error", "private provider error")
	if err := app.Save(job); err != nil {
		t.Fatal(err)
	}
	if err := service.Bind(); err != nil {
		t.Fatal(err)
	}
	if err := app.OnServe().Trigger(&core.ServeEvent{App: app}); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		alerts, err := app.FindRecordsByFilter(string(jobs.Outbox), "kind = 'ops.alert-email'", "", 0, 0)
		if err != nil {
			t.Fatal(err)
		}
		if len(alerts) == 2 {
			for _, alert := range alerts {
				payload := alert.GetString("payload")
				for _, private := range []string{"192.0.2.1", "secret@example.test", "private provider error"} {
					if strings.Contains(payload, private) {
						t.Fatalf("alert contains private data: %s", payload)
					}
				}
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("queued alerts = %d, want 2", len(alerts))
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func maintenanceApp(t *testing.T) *core.BaseApp {
	t.Helper()
	app := core.NewBaseApp(core.BaseAppConfig{DataDir: pbtest.Dir(t)})
	app.OnServe().Unbind("__pbCronStart__")
	if err := app.Bootstrap(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := app.ClearBootstrap(); err != nil {
			t.Error(err)
		}
	})
	if _, err := core.NewMigrationsRunner(app, core.AppMigrations).Up(); err != nil {
		t.Fatal(err)
	}
	return app
}

func makeForeignCompany(t *testing.T, app core.App, slug string) {
	t.Helper()
	companies, err := app.FindCollectionByNameOrId("companies")
	if err != nil {
		t.Fatal(err)
	}
	company := core.NewRecord(companies)
	company.Set("name", slug)
	company.Set("slug", slug)
	company.Set("country_code", "CA")
	company.Set("currency_code", "CAD")
	company.Set("fiscal_year_start_month", 1)
	company.Set("timezone", "America/Toronto")
	company.Set("active", true)
	company.Set("multicurrency_enabled", true)
	company.Set("features_payroll", true)
	if err := app.Save(company); err != nil {
		t.Fatal(err)
	}
	currencies, err := app.FindCollectionByNameOrId("company_currencies")
	if err != nil {
		t.Fatal(err)
	}
	currency := core.NewRecord(currencies)
	currency.Set("company", company.Id)
	currency.Set("currency_code", "USD")
	currency.Set("is_active", true)
	if err := app.Save(currency); err != nil {
		t.Fatal(err)
	}
}
