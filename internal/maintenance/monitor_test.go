package maintenance

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/jobs"
)

func siteAdmin(t *testing.T, app core.App, email string) *core.Record {
	t.Helper()
	col, err := app.FindCollectionByNameOrId("users")
	if err != nil {
		t.Fatal(err)
	}
	rec := core.NewRecord(col)
	rec.Set("name", "Operator")
	rec.SetEmail(email)
	rec.SetPassword("CorrectHorseBattery9!")
	rec.Set("verified", true)
	rec.Set("active", true)
	rec.Set("site_admin", true)
	if err := app.Save(rec); err != nil {
		t.Fatal(err)
	}
	return rec
}

func TestOperatorAlertsFallBackToSiteAdminsAndDedupe(t *testing.T) {
	app := maintenanceApp(t)
	first := siteAdmin(t, app, "first@example.test")
	second := siteAdmin(t, app, "second@example.test")
	service := New(app, Settings{})
	start := time.Now().UTC().Truncate(time.Hour).Add(time.Hour)
	recorded := start.Add(-time.Minute)
	col, err := app.FindCollectionByNameOrId("security_events")
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < service.SecurityFailedLogins; i++ {
		event := core.NewRecord(col)
		event.Set("event", "login_failed")
		event.Set("recorded_at", recorded)
		event.Set("ip_address", "198.51.100.7")
		event.Set("attempted_email", "attacker@example.test")
		if err := app.Save(event); err != nil {
			t.Fatal(err)
		}
	}
	result, err := service.RunSecurityMonitor(context.Background(), start, time.Hour, true)
	if err != nil {
		t.Fatal(err)
	}
	if result.IPSpikes == 0 {
		t.Fatalf("findings = %+v", result)
	}
	alerts, err := app.FindRecordsByFilter(string(jobs.Outbox), "kind = {:kind}", "created", 0, 0, dbx.Params{"kind": OperatorMailKind})
	if err != nil {
		t.Fatal(err)
	}
	if len(alerts) != 2 {
		t.Fatalf("fallback alerts = %d, want 2 site admins", len(alerts))
	}
	recipients := map[string]bool{}
	for _, alert := range alerts {
		var payload Alert
		if err := alert.UnmarshalJSONField("payload", &payload); err != nil {
			t.Fatal(err)
		}
		recipients[payload.Recipient] = true
		if !payload.SiteAdminOnly {
			t.Fatalf("fallback alert is not marked site-admin-only: %+v", payload)
		}
	}
	if !recipients[first.Email()] || !recipients[second.Email()] {
		t.Fatalf("recipients = %v", recipients)
	}
	// Re-running the same window is a dedupe no-op.
	if _, err := service.RunSecurityMonitor(context.Background(), start, time.Hour, true); err != nil {
		t.Fatal(err)
	}
	alerts, _ = app.FindRecordsByFilter(string(jobs.Outbox), "kind = {:kind}", "created", 0, 0, dbx.Params{"kind": OperatorMailKind})
	if len(alerts) != 2 {
		t.Fatalf("dedupe produced %d alerts", len(alerts))
	}
	// --no-alert reports without queueing.
	if _, err := service.RunSecurityMonitor(context.Background(), start.Add(time.Hour), time.Hour, false); err != nil {
		t.Fatal(err)
	}
	alerts, _ = app.FindRecordsByFilter(string(jobs.Outbox), "kind = {:kind}", "created", 0, 0, dbx.Params{"kind": OperatorMailKind})
	if len(alerts) != 2 {
		t.Fatalf("no-alert queued %d alerts", len(alerts))
	}
}

func TestFailedJobAlertFallsBackAndRechecksAtSend(t *testing.T) {
	app := maintenanceApp(t)
	admin := siteAdmin(t, app, "ops@example.test")
	service := New(app, Settings{})
	now := time.Now().UTC()
	queued, err := jobs.Enqueue(app, jobs.Job, jobs.Intent{Kind: "test.recheck", DedupeKey: "recheck:one"})
	if err != nil {
		t.Fatal(err)
	}
	job, err := app.FindRecordById(string(jobs.Job), queued.ID)
	if err != nil {
		t.Fatal(err)
	}
	job.Set("status", "failed")
	job.Set("terminal_at", now)
	job.Set("last_error", "provider secret")
	if err := app.Save(job); err != nil {
		t.Fatal(err)
	}
	start := now.Truncate(time.Hour).Add(time.Hour)
	total, err := service.RunFailedJobsMonitor(context.Background(), start, time.Hour, true)
	if err != nil || total == 0 {
		t.Fatalf("failed jobs = %d, err = %v", total, err)
	}
	alerts, err := app.FindRecordsByFilter(string(jobs.Outbox), "kind = {:kind}", "", 0, 0, dbx.Params{"kind": OperatorMailKind})
	if err != nil || len(alerts) != 1 {
		t.Fatalf("alerts = %d, err = %v", len(alerts), err)
	}
	var payload Alert
	if err := alerts[0].UnmarshalJSONField("payload", &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Recipient != admin.Email() || payload.Check != "failed_jobs" {
		t.Fatalf("payload = %+v", payload)
	}
	if strings.Contains(alerts[0].GetString("payload"), "provider secret") {
		t.Fatal("alert leaked the provider error")
	}

	// Recipient loses the site-admin flag before delivery: the alert is marked
	// delivered with an ineligible reason instead of being emailed.
	admin.Set("site_admin", false)
	if err := app.Save(admin); err != nil {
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
		row, err := app.FindRecordById(string(jobs.Outbox), alerts[0].Id)
		if err != nil {
			t.Fatal(err)
		}
		if row.GetString("state") == "delivered" {
			if row.GetString("delivery_receipt") != "rechecked:ineligible" {
				t.Fatalf("receipt = %q", row.GetString("delivery_receipt"))
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("alert state = %q", row.GetString("state"))
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestScheduledTaskFailureEmailsOpsInlineWithoutRetry(t *testing.T) {
	app := maintenanceApp(t)
	service := New(app, Settings{OpsAlertEmail: "ops@example.test"})
	if err := service.Bind(); err != nil {
		t.Fatal(err)
	}
	handler := jobs.Handler{Queue: jobs.Job, Kind: "recurring.generate", Run: func(context.Context, *jobs.Lease) error {
		return errors.New("boom")
	}}
	if _, err := jobs.Enqueue(app, jobs.Job, jobs.Intent{
		Kind: "recurring.generate", DedupeKey: "cron:recurring.generate:2026-11-29T02:00:00Z", MaxAttempts: 1,
	}); err != nil {
		t.Fatal(err)
	}
	if found, err := jobs.RunOne(context.Background(), app, handler); err == nil || !found {
		t.Fatalf("run scheduled work: found=%v err=%v", found, err)
	}
	alerts, err := app.FindRecordsByFilter(string(jobs.Outbox), "kind = {:kind}", "", 0, 0, dbx.Params{"kind": OperatorMailKind})
	if err != nil || len(alerts) != 1 {
		t.Fatalf("scheduled failure alerts = %d, err=%v", len(alerts), err)
	}
	if alerts[0].GetInt("max_attempts") != 1 {
		t.Fatalf("alert retry rule = %d, want one inline attempt", alerts[0].GetInt("max_attempts"))
	}
	payload := alerts[0].GetString("payload")
	for _, want := range []string{
		`"recipient":"ops@example.test"`,
		`"subject":"LineLedger: scheduled task failed — recurring:generate"`,
		"The scheduled command `recurring:generate` did not complete successfully.",
	} {
		if !strings.Contains(payload, want) {
			t.Fatalf("alert payload %s missing %q", payload, want)
		}
	}

	// A user-facing queued job is covered by the hourly failed-jobs digest, not
	// this immediate scheduled-task alert.
	if _, err := jobs.Enqueue(app, jobs.Job, jobs.Intent{
		Kind: "invoice.reminder", DedupeKey: "invoice-reminder:1:1", MaxAttempts: 1,
	}); err != nil {
		t.Fatal(err)
	}
	userHandler := jobs.Handler{Queue: jobs.Job, Kind: "invoice.reminder", Run: func(context.Context, *jobs.Lease) error {
		return errors.New("smtp down")
	}}
	if found, err := jobs.RunOne(context.Background(), app, userHandler); err == nil || !found {
		t.Fatalf("run user work: found=%v err=%v", found, err)
	}
	after, err := app.FindRecordsByFilter(string(jobs.Outbox), "kind = {:kind}", "", 0, 0, dbx.Params{"kind": OperatorMailKind})
	if err != nil || len(after) != 1 {
		t.Fatalf("user-facing failure added a scheduled-task alert: %d, %v", len(after), err)
	}
}

func TestAlertRecheckSkipsAnAgedOutWindow(t *testing.T) {
	app := maintenanceApp(t)
	service := New(app, Settings{})
	start := time.Now().UTC().Add(-2 * time.Hour).Truncate(time.Hour)
	if err := service.enqueueManualAlert(Alert{
		Recipient: "ops@example.test", Subject: "Security anomalies detected", Text: "old window",
		Check: "security", WindowStart: start.Add(-time.Hour), WindowEnd: start,
	}, "security:monitor", start); err != nil {
		t.Fatal(err)
	}
	alerts, err := app.FindRecordsByFilter(string(jobs.Outbox), "kind = {:kind}", "", 0, 0, dbx.Params{"kind": OperatorMailKind})
	if err != nil || len(alerts) != 1 {
		t.Fatalf("alerts = %d, err = %v", len(alerts), err)
	}
	if err := service.Bind(); err != nil {
		t.Fatal(err)
	}
	if err := app.OnServe().Trigger(&core.ServeEvent{App: app}); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		row, err := app.FindRecordById(string(jobs.Outbox), alerts[0].Id)
		if err != nil {
			t.Fatal(err)
		}
		if row.GetString("state") == "delivered" {
			if row.GetString("delivery_receipt") != "rechecked:clear" {
				t.Fatalf("receipt = %q", row.GetString("delivery_receipt"))
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("alert state = %q", row.GetString("state"))
		}
		time.Sleep(10 * time.Millisecond)
	}
}
