package postingtest

import (
	"net/http"
	"testing"

	"github.com/compdani/lineledger/internal/jobs"
	"github.com/compdani/lineledger/internal/maintenance"
)

func TestStaffReportEmailScheduleAndHistory(t *testing.T) {
	env := newReportTest(t)
	const base = "/companies/report-fixture/reports"
	var report, schedule struct{ ID string }
	env.request(t, http.MethodPost, base+"/memorized", map[string]any{
		"name": "Month end", "report_key": "reports.income-statement",
		"settings": map[string][]string{"range": {"this_month"}},
	}, http.StatusCreated, &report)
	input := map[string]any{
		"report": report.ID, "recipients": []string{"staff@example.test", "staff@example.test"},
		"start_date": "2026-10-31", "day_anchor": "last_business_day", "attach_xlsx": true,
	}
	env.request(t, http.MethodPost, base+"/email-schedules", input, http.StatusCreated, &schedule)
	var same struct {
		ID         string
		Next       string   `json:"next_run_date"`
		Recipients []string `json:"recipients"`
	}
	env.request(t, http.MethodPost, base+"/email-schedules", input, http.StatusOK, &same)
	if same.ID != schedule.ID || same.Next != "2026-10-30" || len(same.Recipients) != 1 {
		t.Fatalf("upsert did not preserve identity or recurrence: %+v", same)
	}
	path := "/email-schedules/" + schedule.ID
	payload := maintenance.ScheduledReportEmail{Schedule: schedule.ID, Report: report.ID, On: same.Next, Revision: 2}
	_, err := jobs.Enqueue(env.app, jobs.Outbox, jobs.Intent{
		CompanyID: env.company.Id, Kind: maintenance.ReportEmailKind, DedupeKey: "report-email:" + schedule.ID + ":2:" + same.Next + ":" + report.ID, Payload: payload,
	})
	if err != nil {
		t.Fatal(err)
	}
	var history struct {
		Items []struct {
			Report string
			State  string
		}
	}
	env.request(t, http.MethodGet, base+path+"/history", nil, http.StatusOK, &history)
	if len(history.Items) != 1 || history.Items[0].Report != report.ID || history.Items[0].State != "pending" {
		t.Fatalf("unexpected send history: %+v", history)
	}
	input["report"] = "not-owned"
	env.request(t, http.MethodPost, base+"/email-schedules", input, http.StatusBadRequest, nil)
	env.request(t, http.MethodDelete, base+path, nil, http.StatusNoContent, nil)
	env.get(t, path+"/history", http.StatusNotFound)
}
