package postingtest

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/compdani/lineledger/internal/web"
)

func TestRecurringJournalGenerateNowPauseAndLease(t *testing.T) {
	f := newTemplateRouteFixture(t)
	base := web.APIPrefix + "/companies/template-fixture"
	accounts := base + "/accounts"
	f.do(t, http.MethodPost, accounts, `{"code":"1000","name":"Cash","subtype":"bank","active":true}`, nil, http.StatusCreated)
	f.do(t, http.MethodPost, accounts, `{"code":"4000","name":"Sales","subtype":"income","active":true}`, nil, http.StatusCreated)

	schedules := base + "/recurring-journal-entries"
	response := f.do(t, http.MethodPost, schedules,
		`{"name":"Monthly accrual","frequency":"monthly","day_anchor":"day_of_month","day_of_month":1,"start_date":"2026-01-01","end_type":"never","lines":[{"account_id":1,"debit_cents":1250},{"account_id":2,"credit_cents":1250}]}`,
		nil, http.StatusCreated)
	var schedule struct {
		ID      string
		NextRun string `json:"next_run_date"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &schedule); err != nil || schedule.ID == "" || schedule.NextRun != "2026-01-01" {
		t.Fatalf("schedule = %s (%v)", response.Body, err)
	}
	schedulePath := schedules + "/" + schedule.ID

	generated := f.do(t, http.MethodPost, schedulePath+"/generate", "", nil, http.StatusOK)
	var generatedResult struct {
		Generated struct {
			ID     int64 `json:"id"`
			Posted bool  `json:"posted"`
		} `json:"generated"`
		Schedule struct {
			Generated int64  `json:"occurrences_generated"`
			NextRun   string `json:"next_run_date"`
		} `json:"schedule"`
	}
	if err := json.Unmarshal(generated.Body.Bytes(), &generatedResult); err != nil {
		t.Fatal(err)
	}
	if generatedResult.Generated.ID == 0 || generatedResult.Generated.Posted ||
		generatedResult.Schedule.Generated != 1 || generatedResult.Schedule.NextRun != "2026-02-01" {
		t.Fatalf("generate now = %s", generated.Body)
	}
	list := f.do(t, http.MethodGet, schedulePath+"/generated", "", nil, http.StatusOK)
	if !strings.Contains(list.Body.String(), `"entry_no"`) || !strings.Contains(list.Body.String(), `"status":"draft"`) {
		t.Fatalf("generated list = %s", list.Body)
	}

	// Pausing is status-only: the stored template is not resubmitted.
	paused := f.do(t, http.MethodPost, schedulePath+"/pause", "", nil, http.StatusOK)
	if !strings.Contains(paused.Body.String(), `"is_active":false`) || !strings.Contains(paused.Body.String(), `"debit_cents":1250`) {
		t.Fatalf("pause = %s", paused.Body)
	}
	f.do(t, http.MethodPost, schedulePath+"/generate", "", nil, http.StatusUnprocessableEntity)
	resumed := f.do(t, http.MethodPost, schedulePath+"/resume", "", nil, http.StatusOK)
	if !strings.Contains(resumed.Body.String(), `"is_active":true`) {
		t.Fatalf("resume = %s", resumed.Body)
	}

	// A live lease held by another member refuses the pause.
	lease := f.doAs(t, f.clerkToken, http.MethodPost, base+"/edit-locks",
		`{"resource":"recurring_journal_entries","record_id":"`+schedule.ID+`"}`, nil, http.StatusOK)
	if !strings.Contains(lease.Body.String(), `"acquired":true`) {
		t.Fatalf("lease = %s", lease.Body)
	}
	f.do(t, http.MethodPost, schedulePath+"/pause", "", nil, http.StatusLocked)
}

func TestRecurringJournalGenerateNowRejectsDuplicateOccurrence(t *testing.T) {
	f := newTemplateRouteFixture(t)
	base := web.APIPrefix + "/companies/template-fixture"
	f.do(t, http.MethodPost, base+"/accounts", `{"code":"1000","name":"Cash","subtype":"bank","active":true}`, nil, http.StatusCreated)
	f.do(t, http.MethodPost, base+"/accounts", `{"code":"4000","name":"Sales","subtype":"income","active":true}`, nil, http.StatusCreated)
	response := f.do(t, http.MethodPost, base+"/recurring-journal-entries",
		`{"name":"Weekly accrual","frequency":"weekly","start_date":"2026-01-05","end_type":"never","lines":[{"account_id":1,"debit_cents":100},{"account_id":2,"credit_cents":100}]}`,
		nil, http.StatusCreated)
	var schedule struct {
		ID string
	}
	if err := json.Unmarshal(response.Body.Bytes(), &schedule); err != nil {
		t.Fatal(err)
	}
	f.do(t, http.MethodPost, base+"/recurring-journal-entries/"+schedule.ID+"/generate", "", nil, http.StatusOK)
	record, err := f.app.FindRecordById("recurring_journal_entries", schedule.ID)
	if err != nil {
		t.Fatal(err)
	}
	record.Set("next_run_date", "2026-01-05")
	if err := f.app.Save(record); err != nil {
		t.Fatal(err)
	}
	duplicate := f.do(t, http.MethodPost, base+"/recurring-journal-entries/"+schedule.ID+"/generate", "", nil, http.StatusUnprocessableEntity)
	if !strings.Contains(duplicate.Body.String(), "already been generated") {
		t.Fatalf("duplicate = %s", duplicate.Body)
	}
}

func TestRecurringJournalCRUDClonesTenantTemplate(t *testing.T) {
	f := newTemplateRouteFixture(t)
	base := web.APIPrefix + "/companies/template-fixture"
	path := base + "/recurring-journal-entries"
	f.do(t, http.MethodPost, base+"/accounts", `{"code":"1000","name":"Cash","subtype":"bank","active":true}`, nil, http.StatusCreated)
	f.do(t, http.MethodPost, base+"/accounts", `{"code":"4000","name":"Sales","subtype":"income","active":true}`, nil, http.StatusCreated)
	response := f.do(t, http.MethodPost, base+"/journal-entry-templates",
		`{"name":"Reusable","lines":[{"account_id":1,"debit":"12.30"},{"account_id":2,"credit":"12.30"}]}`, nil, http.StatusCreated)
	var template struct {
		ID int64
	}
	if err := json.Unmarshal(response.Body.Bytes(), &template); err != nil {
		t.Fatal(err)
	}
	input := fmt.Sprintf(`{"name":"Monthly","frequency":"monthly","day_anchor":"last_business_day","start_date":"2026-10-01","end_type":"never","journal_entry_template_id":%d}`, template.ID)
	response = f.do(t, http.MethodPost, path, input, nil, http.StatusCreated)
	var recurring struct {
		ID      string
		NextRun string `json:"next_run_date"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &recurring); err != nil || recurring.ID == "" || recurring.NextRun != "2026-10-30" {
		t.Fatalf("invalid schedule response %s (%v)", response.Body, err)
	}
	idPath := path + "/" + recurring.ID
	f.doAs(t, f.customToken, http.MethodGet, idPath, "", nil, http.StatusForbidden)
	f.do(t, http.MethodGet, strings.Replace(idPath, "/template-fixture/", "/other-fixture/", 1), "", nil, http.StatusNotFound)
	f.do(t, http.MethodDelete, fmt.Sprintf("%s/journal-entry-templates/%d", base, template.ID), "", nil, http.StatusNoContent)
	response = f.do(t, http.MethodGet, idPath, "", nil, http.StatusOK)
	if !strings.Contains(response.Body.String(), `"debit_cents":1230`) || !strings.Contains(response.Body.String(), `"memo":"Reusable"`) {
		t.Fatalf("snapshot missing from schedule %s", response.Body)
	}
	input = `{"name":"Edited","frequency":"weekly","start_date":"2027-01-01","end_type":"after_occurrences","max_occurrences":2,"lines":[{"account_id":1,"debit_cents":500},{"account_id":2,"credit_cents":500}]}`
	f.do(t, http.MethodPut, idPath, strings.TrimSuffix(input, "}")+`,"expected_updated":"stale"}`, nil, http.StatusConflict)
	response = f.do(t, http.MethodPut, idPath, input, nil, http.StatusOK)
	if !strings.Contains(response.Body.String(), `"next_run_date":"2027-01-01"`) {
		t.Fatalf("unedited next date %s", response.Body)
	}
	f.do(t, http.MethodGet, path, "", nil, http.StatusOK)
	f.do(t, http.MethodDelete, idPath, "", nil, http.StatusNoContent)
	f.do(t, http.MethodGet, idPath, "", nil, http.StatusNotFound)
}
