package scheduler

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/jobs"
	"github.com/compdani/lineledger/internal/maintenance"
)

// TestAnomalyQueuesIntegrityAlert proves the 04:00 schedule emails the same
// ledger-integrity alert the operator command sends: the dedicated recipient,
// Laravel's subject/body with the concrete issue, and one message per window
// even when the run or the enqueue is repeated. It only writes the durable
// outbox, so no SMTP server is touched.
func TestAnomalyQueuesIntegrityAlert(t *testing.T) {
	t.Setenv("LEDGER_INTEGRITY_ALERT_EMAIL", "ops@example.test")
	t.Setenv("EXCHANGE_RATE_HEALTH_ALERT_EMAIL", "")
	app := newSchedApp(t)
	company := newCompany(t, app, "Alert Books", "alert-books", true)
	newAccount(t, app, company, 50)
	now := time.Date(2026, 11, 26, 12, 0, 0, 0, time.UTC)

	first, err := Tick(context.Background(), app, now, withNow(Options{}, now))
	if err != nil {
		t.Fatalf("tick: %v", err)
	}
	if first.Anomalies != 1 {
		t.Fatalf("tick = %+v", first)
	}

	deliveries := outboxFor(t, app, company.Id)
	if len(deliveries) != 1 {
		t.Fatalf("outbox rows = %d, want 1", len(deliveries))
	}
	var alert maintenance.Alert
	if err := json.Unmarshal([]byte(deliveries[0].GetString("payload")), &alert); err != nil {
		t.Fatalf("decode alert payload: %v", err)
	}
	if deliveries[0].GetString("kind") != maintenance.OperatorMailKind ||
		alert.Recipient != "ops@example.test" ||
		alert.Subject != maintenance.IntegrityAlertSubject ||
		alert.MaxAttempts != 1 ||
		!strings.Contains(alert.Text, "Company "+company.Id+":") ||
		!strings.Contains(alert.Text, "balance_cache_mismatch") {
		t.Fatalf("alert = kind %q payload %+v", deliveries[0].GetString("kind"), alert)
	}

	// A second tick for the same window does not email again.
	secondAt := now.Add(time.Minute)
	if _, err := Tick(context.Background(), app, secondAt, withNow(Options{}, secondAt)); err != nil {
		t.Fatalf("second tick: %v", err)
	}
	if got := len(outboxFor(t, app, company.Id)); got != 1 {
		t.Fatalf("repeat tick outbox rows = %d, want 1", got)
	}

	// Directly queueing the same window is idempotent; a new window emails.
	window, _ := MostRecentWindow(now)
	if _, err := maintenance.QueueIntegrityAlert(context.Background(), app, company.Id, window.On,
		[]string{"balance_cache_mismatch: drift"}, now); err != nil {
		t.Fatalf("repeat queue: %v", err)
	}
	if got := len(outboxFor(t, app, company.Id)); got != 1 {
		t.Fatalf("repeat queue outbox rows = %d, want 1", got)
	}
	if _, err := maintenance.QueueIntegrityAlert(context.Background(), app, company.Id, "2026-11-27",
		[]string{"balance_cache_mismatch: drift"}, now.Add(24*time.Hour)); err != nil {
		t.Fatalf("next window queue: %v", err)
	}
	if got := len(outboxFor(t, app, company.Id)); got != 2 {
		t.Fatalf("next window outbox rows = %d, want 2", got)
	}
}

func outboxFor(t *testing.T, app core.App, companyID string) []*core.Record {
	t.Helper()
	records, err := app.FindRecordsByFilter(string(jobs.Outbox), "company = {:company}", "created", 0, 0,
		dbx.Params{"company": companyID})
	if err != nil {
		t.Fatalf("list outbox: %v", err)
	}
	return records
}
