package postingtest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/audit"
	"github.com/compdani/lineledger/internal/jobs"
	"github.com/compdani/lineledger/internal/ledger"
	"github.com/compdani/lineledger/internal/web"
)

func TestQuickBooksBackupDirectoryRestore(t *testing.T) {
	e := newParityEnv(t)
	web.RegisterQuickBooksJobs(e.router, e.policy, e.service)
	var err error
	e.mux, err = e.router.BuildMux()
	if err != nil {
		t.Fatal(err)
	}
	base := e.base(e.company.GetString("slug")) + "/import-from-quickbooks"
	var run ledger.QuickBooksMigrationRun
	e.json(http.MethodGet, base+"/run?mode=full_history", "", e.ownerTok, http.StatusOK, &run)

	uploadPath := base + "/run/" + run.ID + "/backup"
	data := syntheticQuickBooksBackup(
		syntheticBackupRow(1, 11, []byte("\x00\x02\x00Directory Customer\x00\xff\xff")),
		syntheticBackupRow(1, 12, []byte("\x00\x00\x00\x10\x00\x00\x00\x02\x00Directory Job\x00\x1a\x00\x0b\x00\x1c\x00\x10\x00\x00\x00\xff\xff")),
		syntheticBackupRow(1, 13, []byte("\x00\x00\x00\x01\x02\x00\x00\x02\x00Directory Vendor\x00\xff\xff")),
		syntheticBackupRow(1, 14, []byte("\x00\x00\x00\x03\x00\x00\x00\x02\x00Directory Payee\x00\xff\xff")),
		syntheticBackupRow(1, 15, []byte("\x00\x00\x00\x02\x00\x00\x00\x02\x00Excluded Person\x00\xff\xff")),
		syntheticBackupRow(4, 11, []byte("\x00\x00\x00Directory Class\x00\xff\xff")),
		syntheticBackupRow(4, 18, []byte("\x00\x00\x00Nested:Class\x00\xff\xff")),
	)
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	if err := form.WriteField("fencing_token", strconv.Itoa(run.FencingToken)); err != nil {
		t.Fatal(err)
	}
	part, err := form.CreateFormFile("file", "directory.qbb")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := form.Close(); err != nil {
		t.Fatal(err)
	}
	upload := httptest.NewRequest(http.MethodPost, uploadPath, &body)
	upload.Header.Set("Content-Type", form.FormDataContentType())
	upload.Header.Set("Authorization", "Bearer "+e.ownerTok)
	var inspection ledger.QuickBooksJobView
	decodeInto(t, serveJSON(e, upload, http.StatusAccepted).Body.Bytes(), &inspection)
	found, err := jobs.RunOne(context.Background(), e.app, e.service.QuickBooksHandlers()[1])
	if err != nil || !found {
		t.Fatalf("run directory backup inspection: found = %v, err = %v", found, err)
	}

	path := uploadPath + "/" + inspection.ID + "/directory"
	var review ledger.QuickBooksBackupDirectoryReview
	e.do(http.MethodGet, path, "", e.otherTok, http.StatusNotFound)
	e.json(http.MethodGet, path, "", e.ownerTok, http.StatusOK, &review)
	if review.SourceHash == "" || review.Fence != run.FencingToken || review.Truncated || len(review.Rows) != 6 {
		t.Fatalf("unexpected directory review: %+v", review)
	}
	job := ledger.QuickBooksBackupDirectoryKey{Role: "job", ID: 12}
	customer := ledger.QuickBooksBackupDirectoryKey{Role: "customer", ID: 11}
	vendor := ledger.QuickBooksBackupDirectoryKey{Role: "vendor", ID: 13}
	payee := ledger.QuickBooksBackupDirectoryKey{Role: "payee", ID: 14}
	class := ledger.QuickBooksBackupDirectoryKey{Role: "class", ID: 11}
	selection := ledger.QuickBooksBackupDirectoryRequest{Fence: review.Fence, SourceHash: review.SourceHash}
	call := func(mode string, req ledger.QuickBooksBackupDirectoryRequest, want int) ledger.QuickBooksBackupDirectoryPlan {
		t.Helper()
		body, err := json.Marshal(req)
		if err != nil {
			t.Fatal(err)
		}
		var plan ledger.QuickBooksBackupDirectoryPlan
		if want == http.StatusOK {
			e.json(http.MethodPost, path+"/"+mode, string(body), e.ownerTok, want, &plan)
		} else {
			e.do(http.MethodPost, path+"/"+mode, string(body), e.ownerTok, want)
		}
		return plan
	}
	expectReason := func(plan ledger.QuickBooksBackupDirectoryPlan, reason string) {
		t.Helper()
		if len(plan.Rows) != 1 || plan.Rows[0].Reason != reason || plan.Approval != "" {
			t.Fatalf("preview = %+v, want %s", plan, reason)
		}
	}
	// A selection may cover the decoder's whole list, even with the largest
	// keys, but no more. These keys are not in the backup, so a selection
	// within the limit reaches the unknown-ID check.
	if review.SelectionLimit != 2000 {
		t.Fatalf("selection limit = %d", review.SelectionLimit)
	}
	oversized := selection
	oversized.Selected = make([]ledger.QuickBooksBackupDirectoryKey, review.SelectionLimit+1)
	for i := range oversized.Selected {
		oversized.Selected[i] = ledger.QuickBooksBackupDirectoryKey{Role: "customer", ID: 4294967295 - uint32(i)}
	}
	for _, tc := range []struct {
		keys int
		want string
	}{{review.SelectionLimit + 1, "select between 1 and 2000"}, {review.SelectionLimit, "duplicate or unknown directory IDs"}} {
		req := oversized
		req.Selected = oversized.Selected[:tc.keys]
		body, err := json.Marshal(req)
		if err != nil {
			t.Fatal(err)
		}
		if got := e.do(http.MethodPost, path+"/preview", string(body), e.ownerTok, http.StatusBadRequest).Body.String(); !strings.Contains(got, tc.want) {
			t.Fatalf("%d keys: %s", tc.keys, got)
		}
	}

	selection.Selected = []ledger.QuickBooksBackupDirectoryKey{{Role: "class", ID: 18}}
	expectReason(call("preview", selection, http.StatusOK), "class_hierarchy_unsupported")
	selection.Selected = []ledger.QuickBooksBackupDirectoryKey{job}
	expectReason(call("preview", selection, http.StatusOK), "job_parent_not_restored_or_selected")

	existing := e.record("contacts", map[string]any{
		"company": e.company.Id, "public_id": 981111, "display_name": "Directory Vendor", "is_active": true, "is_customer": true,
	})
	selection.Selected = []ledger.QuickBooksBackupDirectoryKey{vendor}
	expectReason(call("preview", selection, http.StatusOK), "incompatible_destination_role")
	existing.Set("is_customer", false)
	existing.Set("is_vendor", true)
	existing.Set("notes", "Keep this native profile")
	if err := e.app.Save(existing); err != nil {
		t.Fatal(err)
	}
	e.record("contacts", map[string]any{
		"company": e.other.Id, "public_id": 981112, "display_name": "Directory Customer", "is_active": true, "is_employee": true,
	})

	selection.Selected = []ledger.QuickBooksBackupDirectoryKey{job, customer, vendor, payee, class}
	contactCount := countJournalRows(t, e.app, "contacts", e.company.Id)
	classCount := countJournalRows(t, e.app, "classifications", e.company.Id)
	journalCount := countJournalRows(t, e.app, "journal_entries", e.company.Id)
	plan := call("preview", selection, http.StatusOK)
	if !plan.RequiresActiveApproval || plan.Approval != "" || len(plan.Rows) != 5 {
		t.Fatalf("preview without active approval: %+v", plan)
	}
	selection.CreateAsActive = true
	plan = call("preview", selection, http.StatusOK)
	if plan.Approval == "" || plan.RequiresActiveApproval || len(plan.Rows) != 5 ||
		countJournalRows(t, e.app, "contacts", e.company.Id) != contactCount ||
		countJournalRows(t, e.app, "classifications", e.company.Id) != classCount {
		t.Fatalf("preview did not remain read-only for directory records: %+v", plan)
	}
	selection.Approval, selection.Destination = plan.Approval, plan.Destination
	mutated := selection
	mutated.Fence++
	call("commit", mutated, http.StatusConflict)
	mutated = selection
	mutated.SourceHash = "different"
	call("commit", mutated, http.StatusConflict)
	mutated = selection
	mutated.CreateAsActive = false
	call("commit", mutated, http.StatusConflict)
	mutated = selection
	mutated.Selected = selection.Selected[1:]
	call("commit", mutated, http.StatusConflict)

	// A compatible contact inserted after approval changes the approved plan
	// from creation to matching and requires a new preview.
	intervening := e.record("contacts", map[string]any{
		"company": e.company.Id, "public_id": 981113, "display_name": "Directory Payee", "is_active": true, "is_other_name": true,
	})
	call("commit", selection, http.StatusConflict)
	if err := e.app.Delete(intervening); err != nil {
		t.Fatal(err)
	}
	plan = call("preview", selection, http.StatusOK)
	selection.Approval, selection.Destination = plan.Approval, plan.Destination

	failJobs := true
	e.app.OnRecordCreate("contacts").BindFunc(func(event *core.RecordEvent) error {
		if failJobs && event.Record.GetString("display_name") == "Directory Job" {
			return errors.New("synthetic job creation failure")
		}
		return event.Next()
	})
	call("commit", selection, http.StatusInternalServerError)
	if countJournalRows(t, e.app, "contacts", e.company.Id) != contactCount ||
		countJournalRows(t, e.app, "classifications", e.company.Id) != classCount {
		t.Fatal("failed restore left directory records")
	}
	failJobs = false
	result := call("commit", selection, http.StatusOK)
	if result.Created != 4 || result.Matched != 1 {
		t.Fatalf("restore receipt = %+v", result)
	}
	retry := call("commit", selection, http.StatusOK)
	if retry.Created != result.Created || retry.Matched != result.Matched ||
		countJournalRows(t, e.app, "contacts", e.company.Id) != contactCount+3 ||
		countJournalRows(t, e.app, "classifications", e.company.Id) != classCount+1 ||
		countJournalRows(t, e.app, "journal_entries", e.company.Id) != journalCount {
		t.Fatalf("retry or no-posting invariant failed: %+v", retry)
	}
	contact := func(name string) *core.Record {
		t.Helper()
		record, err := e.app.FindFirstRecordByFilter("contacts", "company = {:company} && display_name = {:name}",
			dbx.Params{"company": e.company.Id, "name": name})
		if err != nil {
			t.Fatal(err)
		}
		return record
	}
	gotJob, gotPayee := contact("Directory Job"), contact("Directory Payee")
	if !gotJob.GetBool("is_customer") || gotJob.GetString("parent") != contact("Directory Customer").Id ||
		!gotJob.GetBool("is_active") || gotJob.GetString("tax_number") != "" || gotJob.GetString("billing_line1") != "" ||
		!gotPayee.GetBool("is_other_name") || gotPayee.GetBool("is_vendor") || gotPayee.GetBool("is_customer") ||
		contact("Directory Vendor").GetString("notes") != "Keep this native profile" {
		t.Fatal("restored contact fields or existing profile differ")
	}
	selection.Selected, selection.CreateAsActive = []ledger.QuickBooksBackupDirectoryKey{job}, false
	plan = call("preview", selection, http.StatusOK)
	if len(plan.Rows) != 1 || plan.Rows[0].Action != "match" || plan.Approval == "" {
		t.Fatalf("matching a job with a linked parent: %+v", plan)
	}
	selection.Approval, selection.Destination = plan.Approval, plan.Destination
	call("commit", selection, http.StatusOK)
	var linkCount int
	if err := e.app.DB().NewQuery(`SELECT COUNT(*) FROM ` + audit.CollectionAuditRows + `
		WHERE company = {:company} AND action = 'quickbooks_migration.backup_directory_linked'
			AND json_extract(payload, '$.sha256') = {:hash}
	`).Bind(dbx.Params{"company": e.company.Id, "hash": selection.SourceHash}).Row(&linkCount); err != nil || linkCount != 5 {
		t.Fatalf("source identity links = %d, err = %v", linkCount, err)
	}
	gotJob.Set("display_name", "Locally renamed job")
	if err := e.app.Save(gotJob); err != nil {
		t.Fatal(err)
	}
	expectReason(call("preview", selection, http.StatusOK), "source_link_changed")
}
