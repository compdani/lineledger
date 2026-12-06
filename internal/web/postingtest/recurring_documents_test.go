package postingtest

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/compdani/lineledger/internal/web"
)

func TestRecurringDocumentStaffCRUD(t *testing.T) {
	f := newTemplateRouteFixture(t)
	base := web.APIPrefix + "/companies/template-fixture"
	invoices := base + "/recurring-documents/invoice"
	bills := base + "/recurring-documents/bill"
	company, err := f.app.FindFirstRecordByFilter("companies", "slug = {:slug}", dbx.Params{"slug": "template-fixture"})
	if err != nil {
		t.Fatal(err)
	}
	saveJournalRouteRecord(t, f.app, "contacts", map[string]any{
		"company": company.Id, "public_id": 11, "display_name": "Customer",
		"is_active": true, "is_customer": true, "is_vendor": true,
	})
	f.do(t, http.MethodPost, base+"/accounts", `{"code":"4000","name":"Sales","subtype":"income","active":true}`, nil, http.StatusCreated)
	input := `{"frequency":"monthly","day_anchor":"last_day","start_date":"2026-09-02","end_type":"never","automation_mode":"post_and_email","contact_id":11,"lines":[{"account_id":1,"quantity":"1.2500","unit_price_cents":200}]}`
	read := func(res []byte) (view struct {
		ID      string
		Mode    string `json:"automation_mode"`
		NextRun string `json:"next_run_date"`
	}) {
		t.Helper()
		if err := json.Unmarshal(res, &view); err != nil {
			t.Fatal(err)
		}
		return view
	}
	invoice := read(f.do(t, http.MethodPost, invoices, input, nil, http.StatusCreated).Body.Bytes())
	if invoice.Mode != "post_and_email" || invoice.NextRun != "2026-09-30" || invoice.ID == "" {
		t.Fatalf("invoice schedule = %+v", invoice)
	}
	f.do(t, http.MethodGet, bills+"/"+invoice.ID, "", nil, http.StatusNotFound)
	f.do(t, http.MethodPut, invoices+"/"+invoice.ID, strings.TrimSuffix(input, "}")+`,"expected_updated":"stale"}`, nil, http.StatusConflict)
	f.do(t, http.MethodGet, invoices+"/"+invoice.ID, "", nil, http.StatusOK)
	f.do(t, http.MethodGet, invoices, "", nil, http.StatusOK)
	f.do(t, http.MethodDelete, invoices+"/"+invoice.ID, "", nil, http.StatusNoContent)
	f.do(t, http.MethodGet, invoices+"/"+invoice.ID, "", nil, http.StatusNotFound)

	bill := read(f.do(t, http.MethodPost, bills, input, nil, http.StatusCreated).Body.Bytes())
	if bill.Mode != "draft" || bill.NextRun != "2026-09-30" {
		t.Fatalf("bill schedule = %+v", bill)
	}
}

func TestRecurringDocumentGenerateNowPostingPauseAndLease(t *testing.T) {
	f := newTemplateRouteFixture(t)
	base := web.APIPrefix + "/companies/template-fixture"
	company, err := f.app.FindFirstRecordByFilter("companies", "slug = {:slug}", dbx.Params{"slug": "template-fixture"})
	if err != nil {
		t.Fatal(err)
	}
	for _, account := range []struct {
		id, code, name, kind, subtype, balance string
		system                                 bool
	}{
		{"1200", "1200", "Accounts Receivable", "asset", "accounts_receivable", "debit", true},
		{"4000", "4000", "Sales", "income", "income", "credit", false},
	} {
		saveJournalRouteRecord(t, f.app, "accounts", map[string]any{
			"company": company.Id, "public_id": account.id, "code": account.code, "name": account.name,
			"type": account.kind, "subtype": account.subtype, "normal_balance": account.balance,
			"is_active": true, "is_system": account.system,
		})
	}
	saveJournalRouteRecord(t, f.app, "contacts", map[string]any{
		"company": company.Id, "public_id": 11, "display_name": "Customer",
		"is_active": true, "is_customer": true,
	})
	invoices := base + "/recurring-documents/invoice"
	response := f.do(t, http.MethodPost, invoices,
		`{"name":"Monthly retainer","frequency":"monthly","day_anchor":"day_of_month","day_of_month":1,"start_date":"2026-01-01","end_type":"never","automation_mode":"post","contact_id":11,"lines":[{"account_id":4000,"quantity":"1","unit_price_cents":2500}]}`,
		nil, http.StatusCreated)
	var schedule struct {
		ID string
	}
	if err := json.Unmarshal(response.Body.Bytes(), &schedule); err != nil || schedule.ID == "" {
		t.Fatalf("schedule = %s (%v)", response.Body, err)
	}
	path := invoices + "/" + schedule.ID

	generated := f.do(t, http.MethodPost, path+"/generate", "", nil, http.StatusOK)
	var result struct {
		Generated struct {
			ID     int64 `json:"id"`
			Posted bool  `json:"posted"`
		} `json:"generated"`
		Schedule struct {
			Generated int64 `json:"occurrences_generated"`
		} `json:"schedule"`
	}
	if err := json.Unmarshal(generated.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.Generated.ID == 0 || !result.Generated.Posted || result.Schedule.Generated != 1 {
		t.Fatalf("generate now = %s", generated.Body)
	}
	list := f.do(t, http.MethodGet, path+"/generated", "", nil, http.StatusOK)
	if !strings.Contains(list.Body.String(), `"document_no":"INV-`) || !strings.Contains(list.Body.String(), `"status":"posted"`) {
		t.Fatalf("generated documents = %s", list.Body)
	}

	// The stored occurrence prevents a second document for the same date.
	record, err := f.app.FindRecordById("recurring_documents", schedule.ID)
	if err != nil {
		t.Fatal(err)
	}
	record.Set("next_run_date", "2026-01-01")
	if err := f.app.Save(record); err != nil {
		t.Fatal(err)
	}
	duplicate := f.do(t, http.MethodPost, path+"/generate", "", nil, http.StatusUnprocessableEntity)
	if !strings.Contains(duplicate.Body.String(), "already been generated") {
		t.Fatalf("duplicate = %s", duplicate.Body)
	}

	// Pause changes only is_active and keeps the stored template.
	paused := f.do(t, http.MethodPost, path+"/pause", "", nil, http.StatusOK)
	if !strings.Contains(paused.Body.String(), `"is_active":false`) || !strings.Contains(paused.Body.String(), `"unit_price_cents":2500`) {
		t.Fatalf("pause = %s", paused.Body)
	}
	f.doAs(t, f.clerkToken, http.MethodPost, base+"/edit-locks",
		`{"resource":"recurring_documents","record_id":"`+schedule.ID+`"}`, nil, http.StatusOK)
	f.do(t, http.MethodPost, path+"/resume", "", nil, http.StatusLocked)
}

func TestRecurringBillGenerateNowStaysDraft(t *testing.T) {
	f := newTemplateRouteFixture(t)
	base := web.APIPrefix + "/companies/template-fixture"
	company, err := f.app.FindFirstRecordByFilter("companies", "slug = {:slug}", dbx.Params{"slug": "template-fixture"})
	if err != nil {
		t.Fatal(err)
	}
	saveJournalRouteRecord(t, f.app, "accounts", map[string]any{
		"company": company.Id, "public_id": 2000, "code": "2000", "name": "Accounts Payable",
		"type": "liability", "subtype": "accounts_payable", "normal_balance": "credit",
		"is_active": true, "is_system": true,
	})
	saveJournalRouteRecord(t, f.app, "accounts", map[string]any{
		"company": company.Id, "public_id": 6000, "code": "6000", "name": "Supplies",
		"type": "expense", "subtype": "expense", "normal_balance": "debit",
		"is_active": true,
	})
	saveJournalRouteRecord(t, f.app, "contacts", map[string]any{
		"company": company.Id, "public_id": 12, "display_name": "Vendor",
		"is_active": true, "is_vendor": true,
	})
	bills := base + "/recurring-documents/bill"
	response := f.do(t, http.MethodPost, bills,
		`{"name":"Monthly rent","frequency":"monthly","day_anchor":"day_of_month","day_of_month":1,"start_date":"2026-01-01","end_type":"never","automation_mode":"draft","contact_id":12,"lines":[{"account_id":6000,"quantity":"1","unit_price_cents":3000}]}`,
		nil, http.StatusCreated)
	var schedule struct {
		ID string
	}
	if err := json.Unmarshal(response.Body.Bytes(), &schedule); err != nil {
		t.Fatal(err)
	}
	generated := f.do(t, http.MethodPost, bills+"/"+schedule.ID+"/generate", "", nil, http.StatusOK)
	if !strings.Contains(generated.Body.String(), `"posted":false`) || !strings.Contains(generated.Body.String(), `"document_type":"bill"`) {
		t.Fatalf("bill generate = %s", generated.Body)
	}
	created := observedRouteAudits(t, f.app, company.Id, "bill.created")
	updated := observedRouteAudits(t, f.app, company.Id, "bill.updated")
	if len(created) != 1 || len(updated) != 1 {
		t.Fatalf("generated bill audit rows = %d creates, %d updates", len(created), len(updated))
	}
	changes := updated[0].payload(t).Changes
	if diff := changes["recurring_document_id"]; len(changes) != 1 || diff.From != nil || diff.To != schedule.ID {
		t.Fatalf("recurring bill changes = %+v", changes)
	}
	list := f.do(t, http.MethodGet, bills+"/"+schedule.ID+"/generated", "", nil, http.StatusOK)
	if !strings.Contains(list.Body.String(), `"status":"draft"`) || !strings.Contains(list.Body.String(), `"document_no":"BILL-`) {
		t.Fatalf("bill generated list = %s", list.Body)
	}
}
