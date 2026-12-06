package postingtest

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/audit"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/reporting"
)

func TestStaffAuditReportOwnerGateAndFilters(t *testing.T) {
	env := newReportTest(t)
	date := time.Date(2026, 3, 5, 20, 0, 0, 0, time.UTC)
	if err := env.app.RunInTransaction(func(tx core.App) error {
		if err := audit.Append(tx, audit.Event{
			CompanyID: env.company.Id, Action: "contact.updated", ResourceType: "contact",
			ResourceID: "synthetic-contact", OccurredAt: date.AddDate(0, 0, -1),
			Payload: map[string]any{"change": "Other audit entry"},
		}); err != nil {
			return err
		}
		return audit.Append(tx, audit.Event{
			RequestDetails: audit.RequestDetails{ActorIP: "192.0.2.14"},
			CompanyID:      env.company.Id, ActorCollection: "users", ActorID: env.member.GetString("user"),
			Action: "contact.updated", ResourceType: "contact", ResourceID: "synthetic-contact", OccurredAt: date,
			Payload: map[string]any{"change": "Oracle audit entry"},
		})
	}); err != nil {
		t.Fatal(err)
	}
	saveJournalRouteRecord(t, env.app, "security_events", map[string]any{
		"recorded_at": date.AddDate(0, 0, -1), "company": env.company.Id, "event": "login_failed", "ip_address": "192.0.2.4",
	})
	saveJournalRouteRecord(t, env.app, "security_events", map[string]any{
		"recorded_at": date, "company": env.company.Id, "event": "login_failed", "ip_address": "192.0.2.5",
	})
	const bounded = "&start=2026-03-05&end=2026-03-05"
	var snapshot struct {
		Evidence struct {
			Audit map[string]any `json:"audit_log"`
		} `json:"evidence"`
	}
	readReportOracle(t, "staff-reports", &snapshot)
	for _, path := range []string{"/audit-log?action=contact.updated&q=Oracle", "/audit-log?view=security&event=login_failed&q=192.0.2"} {
		var result reporting.Result
		if err := json.Unmarshal(env.get(t, path+bounded, http.StatusOK), &result); err != nil {
			t.Fatal(err)
		}
		if len(result.Tables[0].Rows) != 1 || result.Tables[0].Totals["count"] != float64(1) {
			t.Fatalf("wrong audit table: %+v", result.Tables[0])
		}
		table := result.Tables[0]
		row := table.Rows[0].Values
		projected := map[string]any{"date": row["recorded_at"].(string)[:10], "event": row["event"]}
		if table.Key == "security" {
			projected["ip"] = row["ip"]
		} else {
			var payload map[string]any
			if err := json.Unmarshal([]byte(row["payload"].(string)), &payload); err != nil {
				t.Fatal(err)
			}
			if row["ip"] != "192.0.2.14" {
				t.Fatalf("accounting audit IP = %v", row["ip"])
			}
			projected["payload"], projected["sequence"] = payload, row["sequence"]
		}
		assertReportOracle(t, table.Key, snapshot.Evidence.Audit[table.Key], []map[string]any{projected})
	}
	var chain audit.Report
	if err := json.Unmarshal(env.get(t, "/audit-log/verify", http.StatusOK), &chain); err != nil {
		t.Fatal(err)
	}
	assertReportOracle(t, "Laravel audit verification", snapshot.Evidence.Audit["chain_ok"], chain.OK)
	if !chain.OK || chain.CheckedRows != 2 {
		t.Fatalf("unexpected verification: %+v", chain)
	}
	env.member.Set("role", auth.RoleAdmin)
	if err := env.app.Save(env.member); err != nil {
		t.Fatal(err)
	}
	env.get(t, "/audit-log?view=security", http.StatusForbidden)
	env.get(t, "/audit-log/verify", http.StatusForbidden)
	env.get(t, "/audit-log/export/xlsx", http.StatusForbidden)
}
