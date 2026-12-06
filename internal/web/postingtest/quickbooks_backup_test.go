package postingtest

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/types"
	"github.com/compdani/lineledger/internal/jobs"
	"github.com/compdani/lineledger/internal/ledger"
	"github.com/compdani/lineledger/internal/quickbooks/backup"
	"github.com/compdani/lineledger/internal/web"
)

func TestQuickBooksBackupInspectionLifecycle(t *testing.T) {
	e := newParityEnv(t)
	web.RegisterQuickBooksJobs(e.router, e.policy, e.service)
	web.RegisterProtectedFileRoutes(e.router, e.policy)
	var err error
	e.mux, err = e.router.BuildMux()
	if err != nil {
		t.Fatal(err)
	}

	companyBase := e.base(e.company.GetString("slug"))
	base := companyBase + "/import-from-quickbooks"
	otherBase := e.base(e.other.GetString("slug")) + "/import-from-quickbooks"
	var run, otherRun ledger.QuickBooksMigrationRun
	e.json(http.MethodGet, base+"/run?mode=full_history", "", e.ownerTok, http.StatusOK, &run)
	e.json(http.MethodGet, otherBase+"/run", "", e.otherTok, http.StatusOK, &otherRun)
	path := base + "/run/" + run.ID + "/backup"

	postFile := func(path, name, token string, data []byte, fence int, want int) *httptest.ResponseRecorder {
		t.Helper()
		var body bytes.Buffer
		form := multipart.NewWriter(&body)
		if err := form.WriteField("fencing_token", strconv.Itoa(fence)); err != nil {
			t.Fatal(err)
		}
		part, err := form.CreateFormFile("file", name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := part.Write(data); err != nil {
			t.Fatal(err)
		}
		if err := form.Close(); err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(http.MethodPost, path, &body)
		req.Header.Set("Content-Type", form.FormDataContentType())
		req.Header.Set("Authorization", "Bearer "+token)
		return serveJSON(e, req, want)
	}
	submit := func(data []byte) ledger.QuickBooksJobView {
		t.Helper()
		res := postFile(path, "private-synthetic.qbb", e.ownerTok, data, run.FencingToken, http.StatusAccepted)
		var job ledger.QuickBooksJobView
		decodeInto(t, res.Body.Bytes(), &job)
		if job.Status != ledger.JobStatusQueued || job.RunID != run.ID {
			t.Fatalf("unexpected queued inspection: %+v", job)
		}
		return job
	}
	poll := func() *ledger.QuickBooksJobView {
		t.Helper()
		var res struct {
			Inspection *ledger.QuickBooksJobView `json:"inspection"`
		}
		e.json(http.MethodGet, path, "", e.ownerTok, http.StatusOK, &res)
		return res.Inspection
	}
	getUpload := func() *core.Record {
		t.Helper()
		rec, err := e.app.FindFirstRecordByFilter(ledger.CollectionQuickBooksUploads,
			"company = {:company} && run = {:run} && step = {:step}",
			dbx.Params{"company": e.company.Id, "run": run.ID, "step": ledger.QuickBooksBackupStep})
		if err != nil {
			t.Fatal(err)
		}
		return rec
	}
	assertRemoved := func(rec *core.Record) {
		t.Helper()
		if _, err := e.app.FindRecordById(ledger.CollectionQuickBooksUploads, rec.Id); !errors.Is(err, sql.ErrNoRows) {
			t.Fatalf("expected the staging record to be removed, got %v", err)
		}
		fsys, err := e.app.NewFilesystem()
		if err != nil {
			t.Fatal(err)
		}
		defer fsys.Close()
		key := rec.BaseFilesPath() + "/" + rec.GetString("file")
		deadline := time.Now().Add(2 * time.Second)
		for {
			exists, err := fsys.Exists(key)
			if err != nil {
				t.Fatal(err)
			}
			if !exists {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("backup staging file still exists")
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	handler := e.service.QuickBooksHandlers()[1]
	runWorker := func(wantErr error) {
		t.Helper()
		found, err := jobs.RunOne(context.Background(), e.app, handler)
		if !found || !errors.Is(err, wantErr) {
			t.Fatalf("worker found=%v err=%v, want %v", found, err, wantErr)
		}
	}
	dismiss := func(job ledger.QuickBooksJobView) {
		t.Helper()
		e.do(http.MethodDelete, path+"/"+job.ID, "", e.ownerTok, http.StatusNoContent)
		if poll() != nil {
			t.Fatal("dismissed inspection is still visible")
		}
	}
	expire := func(job ledger.QuickBooksJobView) {
		t.Helper()
		if _, err := e.app.DB().Update(ledger.CollectionJobs, dbx.Params{
			"created": time.Now().UTC().Add(-25 * time.Hour).Format(types.DefaultDateLayout),
		}, dbx.HashExp{"id": job.ID}).Execute(); err != nil {
			t.Fatal(err)
		}
		if poll() != nil {
			t.Fatal("expired inspection is still visible")
		}
	}
	checkReport := func(data []byte, format, diagnostic string, expanded int) map[string]any {
		t.Helper()
		job := poll()
		if job == nil || job.Status != ledger.JobStatusCompleted {
			t.Fatalf("expected completed inspection, got %+v", job)
		}
		var report map[string]any
		decodeInto(t, job.Result, &report)
		if report["format"] != format || report["diagnostic"] != diagnostic ||
			report["source_sha256"] != fmt.Sprintf("%x", sha256.Sum256(data)) ||
			report["decoder"] != "legacy-qbb-v7" || report["compressed_bytes"] != float64(len(data)) {
			t.Fatalf("unexpected report: %+v", report)
		}
		if expanded > 0 && report["expanded_bytes"] != float64(expanded) {
			t.Fatalf("unexpected expanded size: %+v", report)
		}
		for _, private := range []string{"private-synthetic", "synthetic-content", "private-description", "opaque-family-marker", `"options"`, `"parent_id"`, `"history_file"`, `"upload_id"`} {
			if bytes.Contains(job.Result, []byte(private)) {
				t.Fatalf("inspection leaked %q", private)
			}
		}
		return report
	}

	data := syntheticQuickBooksBackup(
		syntheticBackupAccount(40, 10, 20, "", "Unverified"),
		syntheticBackupAccount(30, 20, 15, "", "Heading"),
		syntheticBackupAccount(20, 10, 12, "05001.1", "Sub 1"),
		syntheticBackupAccount(10, 0, 12, "05001", "Parent"),
		syntheticBackupAccount(0xff110014, 20, 12, "", "Numberless"),
		syntheticBackupRow(3, 301, []byte("\x00\x00\x00opaque-family-marker\x00\xff\xff")),
		syntheticBackupRow(5, 300, []byte("\x00\x00\x00Net 30\x00\x02\x00\x1e\x00\x06\x00\x05\x00\xff\xff")),
		syntheticBackupRow(5, 301, []byte("\x00\x00\x00Synthetic term\x00\x02\x00\x14\x00\x06\x00\x05\x00\xff\xff")),
		syntheticBackupRow(5, 302, []byte("\x00\x00\x00Synthetic discount\x00\x02\x00\x1e\x00\x03\x00\x00\x00\x02\x00\x00\x00\x04\x00\x0a\x00\x06\x00\x05\x00\xff\xff")),
		syntheticBackupRow(5, 303, []byte("\x00\x00\x00Incomplete term\x00\x06\x00\x05\x00\xff\xff")),
		syntheticBackupRow(9, 300, []byte("\x00\x00\x00Cash\x00\xff\xff")),
		syntheticBackupRow(9, 301, []byte("\x00\x00\x00Synthetic method\x00\xff\xff")),
		syntheticBackupJournalSplit(400, 30),
		syntheticBackupJournalSplit(410, 10),
		syntheticBackupApplication(10, 12, 400, 410, 0),
		syntheticBackupApplication(12, 10, 410, 400, 1),
		syntheticBackupApplication(16, 18, 400, 410, 0),
	)
	accountsBefore := countJournalRows(t, e.app, ledger.CollectionAccounts, e.company.Id)
	e.do(http.MethodGet, path, "", "", http.StatusUnauthorized)
	e.do(http.MethodGet, path, "", e.otherTok, http.StatusNotFound)
	e.do(http.MethodGet, base+"/run/"+otherRun.ID+"/backup", "", e.ownerTok, http.StatusNotFound)
	postFile(path, "file.qbb", e.ownerTok, data, run.FencingToken+1, http.StatusConflict)
	postFile(base+"/chart/commit", "renamed.csv", e.ownerTok, data, run.FencingToken, http.StatusBadRequest)
	queued := submit(data)
	postFile(path, "second.qbb", e.ownerTok, data, run.FencingToken, http.StatusConflict)
	if resumed := poll(); resumed == nil || resumed.ID != queued.ID || resumed.Status != ledger.JobStatusQueued {
		t.Fatalf("queued inspection did not resume: %+v", resumed)
	}
	upload := getUpload()
	e.do(http.MethodGet, companyBase+"/protected-files/"+ledger.CollectionQuickBooksUploads+"/"+upload.Id, "", e.ownerTok, http.StatusNotFound)
	e.do(http.MethodGet, base+"/uploads/"+upload.Id, "", e.ownerTok, http.StatusNotFound)
	e.do(http.MethodPost, base+"/general-ledger/jobs", fmt.Sprintf(`{"upload_ids":[%q],"source_format":"csv"}`, upload.Id), e.ownerTok, http.StatusBadRequest)
	e.do(http.MethodDelete, path+"/"+queued.ID, "", e.otherTok, http.StatusNotFound)
	e.do(http.MethodDelete, otherBase+"/run/"+otherRun.ID+"/backup/"+queued.ID, "", e.otherTok, http.StatusNotFound)
	runWorker(nil)
	report := checkReport(data, "legacy_binary_qbb", "legacy_header_validated", 2048)
	chart, ok := report["chart"].(map[string]any)
	if !ok || report["chart_diagnostic"] != nil || chart["total_rows"] != float64(5) {
		t.Fatalf("unexpected chart: %+v", report)
	}
	rows, ok := chart["preview_rows"].([]any)
	if !ok || len(rows) != 5 {
		t.Fatalf("unexpected preview rows: %+v", chart)
	}
	for i, want := range []struct {
		name, number, nativeType string
		code                     float64
	}{
		{"Parent", "05001", "EXP", 12},
		{"Parent:Sub 1", "05001.1", "EXP", 12},
		{"Parent:Sub 1:Heading", "", "NONPOSTING", 15},
		{"Parent:Unverified", "", "", 20},
		{"Parent:Sub 1:Numberless", "", "EXP", 12},
	} {
		row := rows[i].(map[string]any)
		number, _ := row["number"].(string)
		nativeType, _ := row["native_type"].(string)
		if row["full_name"] != want.name || number != want.number || nativeType != want.nativeType || row["type_code"] != want.code {
			t.Errorf("unexpected row %d: %+v", i, row)
		}
	}
	var inspected struct {
		Journal backup.MAUIJournalPreview
	}
	decodeInto(t, poll().Result, &inspected)
	journal := inspected.Journal
	if journal.Splits.DecodedGroups != 2 || journal.Splits.NonpostingGroups != 1 ||
		journal.Splits.UnresolvedGroups != 1 || journal.Splits.PostingGroups != 0 ||
		journal.Applications.ReciprocalPairs != 1 ||
		journal.Applications.VendorCredits != 1 || journal.Applications.InvalidRecords != 1 ||
		len(journal.Applications.Samples) != 1 || journal.Applications.Samples[0].Cents != -129 {
		t.Fatalf("unexpected journal preview: %+v", journal)
	}
	for _, row := range report["coverage"].([]any) {
		entry := row.(map[string]any)
		if (entry["class"] == "transactions_splits" || entry["class"] == "applications") && entry["status"] != "preview" {
			t.Fatalf("unexpected journal coverage: %+v", entry)
		}
	}
	e.do(http.MethodGet, path, "", e.otherTok, http.StatusNotFound)
	e.do(http.MethodGet, base+"/general-ledger/jobs/"+queued.ID, "", e.ownerTok, http.StatusNotFound)
	if n := countJournalRows(t, e.app, ledger.CollectionAccounts, e.company.Id); n != accountsBefore {
		t.Fatalf("backup inspection changed the chart: %d accounts before, %d after", accountsBefore, n)
	}
	assertRemoved(upload)
	// The transaction history is staged beside the report: counted in the
	// report, stored privately, and removed with the inspection.
	if history, ok := report["history"].(map[string]any); !ok || history["transactions"] != float64(2) ||
		history["unreadable"] != float64(0) || report["history_diagnostic"] != nil {
		t.Fatalf("unexpected staged history: %+v", report["history"])
	}
	historyUpload := getUpload()
	if historyUpload.Id == upload.Id || historyUpload.GetString("filename") != "transaction-history.json.gz" {
		t.Fatalf("history was not staged: %+v", historyUpload)
	}
	e.do(http.MethodGet, companyBase+"/protected-files/"+ledger.CollectionQuickBooksUploads+"/"+historyUpload.Id, "", e.ownerTok, http.StatusNotFound)
	e.do(http.MethodGet, base+"/uploads/"+historyUpload.Id, "", e.ownerTok, http.StatusNotFound)
	chartPath := path + "/" + queued.ID + "/chart"
	var review ledger.QuickBooksBackupChartReview
	e.json(http.MethodGet, chartPath, "", e.ownerTok, http.StatusOK, &review)
	if len(review.Rows) != 5 || review.Rows[4].ID != 0xff110014 || review.Rows[4].ParentID != 20 ||
		review.Rows[2].Exclusion != "nonposting" || review.Rows[3].Exclusion != "unknown_type" {
		t.Fatalf("wrong chart review: %+v", review)
	}
	if bytes.Contains(poll().Result, []byte("staged_accounts")) {
		t.Fatal("Setup report disclosed staged account records")
	}
	e.do(http.MethodGet, chartPath, "", e.otherTok, http.StatusNotFound)
	e.do(http.MethodGet, otherBase+"/run/"+otherRun.ID+"/backup/"+queued.ID+"/chart", "", e.otherTok, http.StatusNotFound)
	req := ledger.QuickBooksBackupChartRequest{
		Fence: run.FencingToken, SourceHash: fmt.Sprintf("%x", sha256.Sum256(data)), SelectedIDs: []uint32{0xff110014, 20, 10},
	}
	callChart := func(path, mode string, req ledger.QuickBooksBackupChartRequest, status int, out any) {
		t.Helper()
		body, err := json.Marshal(req)
		if err != nil {
			t.Fatal(err)
		}
		if out == nil {
			e.do(http.MethodPost, path+"/"+mode, string(body), e.ownerTok, status)
			return
		}
		e.json(http.MethodPost, path+"/"+mode, string(body), e.ownerTok, status, out)
	}
	callChart(chartPath, "commit", req, http.StatusBadRequest, nil)
	bad := req
	bad.Fence++
	callChart(chartPath, "preview", bad, http.StatusConflict, nil)
	bad = req
	bad.SourceHash = fmt.Sprintf("%064d", 0)
	callChart(chartPath, "preview", bad, http.StatusConflict, nil)
	bad = req
	bad.SelectedIDs = []uint32{30}
	callChart(chartPath, "preview", bad, http.StatusBadRequest, nil)
	bad.SelectedIDs = []uint32{40}
	callChart(chartPath, "preview", bad, http.StatusBadRequest, nil)
	bad.SelectedIDs = []uint32{20}
	var missingParent ledger.QuickBooksBackupChartPlan
	callChart(chartPath, "preview", bad, http.StatusOK, &missingParent)
	if missingParent.Approval != "" || missingParent.Result.Summary.Errors != 1 {
		t.Fatalf("missing selected parent was approved: %+v", missingParent)
	}

	var plan ledger.QuickBooksBackupChartPlan
	callChart(chartPath, "preview", req, http.StatusOK, &plan)
	if plan.Approval == "" || !plan.Result.DryRun || plan.Result.Summary.WouldCreate != 3 ||
		len(plan.Result.PreviewRows) != 3 || plan.Result.PreviewRows[1].Code != "05001.1" ||
		plan.Result.PreviewRows[2].Parent == nil || *plan.Result.PreviewRows[2].Parent != "Parent:Sub 1" {
		t.Fatalf("wrong chart plan %+v", plan)
	}
	if n := countJournalRows(t, e.app, ledger.CollectionAccounts, e.company.Id); n != accountsBefore {
		t.Fatalf("preview created %d accounts", n-accountsBefore)
	}
	req.Approval = plan.Approval
	req.Destination = plan.Destination
	bad = req
	bad.SelectedIDs = []uint32{20, 10}
	callChart(chartPath, "commit", bad, http.StatusConflict, nil)
	bad = req
	bad.Destination = "Wrong destination"
	callChart(chartPath, "commit", bad, http.StatusBadRequest, nil)

	// Configuration and chart approvals can coexist within the same staged job.
	families, ok := report["unattributed_families"].([]any)
	if !ok || len(families) != 1 || families[0].(map[string]any)["group"] != float64(3) ||
		families[0].(map[string]any)["records"] != float64(1) {
		t.Fatalf("expected opaque family count, got %v", families)
	}
	if bytes.Contains(poll().Result, []byte("Incomplete term")) {
		t.Fatal("an unverified omitted due date was decoded")
	}
	configPath := path + "/" + queued.ID + "/configuration"
	callConfig := func(mode string, selection ledger.QuickBooksBackupConfigurationRequest, token string, want int, out any) {
		t.Helper()
		raw, err := json.Marshal(selection)
		if err != nil {
			t.Fatal(err)
		}
		if out == nil {
			e.do(http.MethodPost, configPath+"/"+mode, string(raw), token, want)
		} else {
			e.json(http.MethodPost, configPath+"/"+mode, string(raw), token, want, out)
		}
	}
	config := ledger.QuickBooksBackupConfigurationRequest{
		Fence: run.FencingToken, SourceHash: req.SourceHash, TermIDs: []uint32{301}, Methods: map[uint32]string{301: "card"},
	}
	callConfig("preview", config, e.otherTok, http.StatusNotFound, nil)
	callConfig("commit", config, e.ownerTok, http.StatusBadRequest, nil)
	badConfig := config
	badConfig.Fence++
	callConfig("preview", badConfig, e.ownerTok, http.StatusConflict, nil)
	badConfig = config
	badConfig.SourceHash = fmt.Sprintf("%064d", 0)
	callConfig("preview", badConfig, e.ownerTok, http.StatusConflict, nil)
	badConfig = config
	badConfig.TermIDs = []uint32{302}
	callConfig("preview", badConfig, e.ownerTok, http.StatusBadRequest, nil)
	badConfig.TermIDs = []uint32{303}
	callConfig("preview", badConfig, e.ownerTok, http.StatusBadRequest, nil)
	badConfig = config
	badConfig.Methods = map[uint32]string{301: ""}
	callConfig("preview", badConfig, e.ownerTok, http.StatusBadRequest, nil)
	configTerm := e.record("payment_terms", map[string]any{
		"company": e.company.Id, "name": "Synthetic term", "public_id": 873000, "days": 20, "is_active": true,
	})
	methodsBefore := countJournalRows(t, e.app, "payment_methods", e.company.Id)
	var configPlan ledger.QuickBooksBackupConfigurationPlan
	callConfig("preview", config, e.ownerTok, http.StatusOK, &configPlan)
	if configPlan.Approval == "" || len(configPlan.Rows) != 2 ||
		configPlan.Rows[0].Action != "match" || configPlan.Rows[1].Action != "create" {
		t.Fatalf("wrong configuration preview: %+v", configPlan)
	}
	if n := countJournalRows(t, e.app, "payment_methods", e.company.Id); n != methodsBefore {
		t.Fatal("configuration preview wrote payment methods")
	}
	config.Approval, config.Destination = configPlan.Approval, configPlan.Destination
	badConfig = config
	badConfig.Methods = map[uint32]string{301: "other"}
	callConfig("commit", badConfig, e.ownerTok, http.StatusConflict, nil)
	configTerm.Set("days", 19)
	if err := e.app.Save(configTerm); err != nil {
		t.Fatal(err)
	}
	callConfig("commit", config, e.ownerTok, http.StatusConflict, nil)
	configPlan = ledger.QuickBooksBackupConfigurationPlan{}
	callConfig("preview", config, e.ownerTok, http.StatusOK, &configPlan)
	if configPlan.Approval != "" || configPlan.Rows[0].Action != "conflict" {
		t.Fatalf("destination conflict was approved: %+v", configPlan)
	}
	configTerm.Set("days", 20)
	if err := e.app.Save(configTerm); err != nil {
		t.Fatal(err)
	}
	callConfig("preview", config, e.ownerTok, http.StatusOK, &configPlan)
	config.Approval, config.Destination = configPlan.Approval, configPlan.Destination
	var configReceipt, retryConfig ledger.QuickBooksBackupConfigurationPlan
	callConfig("commit", config, e.ownerTok, http.StatusOK, &configReceipt)
	callConfig("commit", config, e.ownerTok, http.StatusOK, &retryConfig)
	if configReceipt.Created != 1 || configReceipt.Matched != 1 ||
		retryConfig.Created != configReceipt.Created || retryConfig.Matched != configReceipt.Matched ||
		countJournalRows(t, e.app, "payment_methods", e.company.Id) != methodsBefore+1 {
		t.Fatalf("unexpected payment settings receipt: %+v, retry %+v", configReceipt, retryConfig)
	}
	configMethod, err := e.app.FindFirstRecordByFilter("payment_methods", "name = {:name} && company = {:company}",
		dbx.Params{"name": "Synthetic method", "company": e.company.Id})
	if err != nil || !configMethod.GetBool("is_active") || !configMethod.GetBool("is_card") || configMethod.GetBool("is_cheque") {
		t.Fatalf("explicit card mapping was not applied: %v", err)
	}
	if bytes.Contains(poll().Result, []byte(config.Approval)) {
		t.Fatal("Setup report disclosed payment settings approval")
	}

	// An intervening CSV create changes the unnumbered code allocation.
	template := []byte("code,name,subtype\nNumberless,Unrelated,expense\n")
	postFile(base+"/chart/commit", "change.csv", e.ownerTok, template, run.FencingToken, http.StatusOK)
	callChart(chartPath, "commit", req, http.StatusConflict, nil)
	if n := countJournalRows(t, e.app, ledger.CollectionAccounts, e.company.Id); n != accountsBefore+1 {
		t.Fatalf("stale commit wrote %d unexpected accounts", n-accountsBefore-1)
	}
	callChart(chartPath, "preview", req, http.StatusOK, &plan)
	req.Approval = plan.Approval
	var summary, retry ledger.QuickBooksChartSummary
	callChart(chartPath, "commit", req, http.StatusOK, &summary)
	callChart(chartPath, "commit", req, http.StatusOK, &retry)
	if summary.Created != 3 || retry != summary {
		t.Fatalf("restore/receipt mismatch: %+v %+v", summary, retry)
	}
	var resumed ledger.QuickBooksMigrationRun
	e.json(http.MethodGet, base+"/run", "", e.ownerTok, http.StatusOK, &resumed)
	if result, ok := resumed.StepResults["chart_of_accounts"].(map[string]any); !ok || result["source"] != "qbb" {
		t.Fatalf("chart restore was not recorded on the run: %+v", resumed.StepResults)
	}
	var parentRecordID string
	for _, code := range []string{"05001", "05001.1", "Numberless-2"} {
		record, err := e.app.FindFirstRecordByFilter(ledger.CollectionAccounts, "company = {:company} && code = {:code}",
			dbx.Params{"company": e.company.Id, "code": code})
		if err != nil {
			t.Fatal(err)
		}
		if !record.GetBool("is_active") || record.GetString("parent") != parentRecordID {
			t.Fatalf("bad restored account state for %s", code)
		}
		parentRecordID = record.Id
	}
	plan = ledger.QuickBooksBackupChartPlan{}
	callChart(chartPath, "preview", req, http.StatusOK, &plan)
	if plan.Result.Summary.SkippedExisting != 3 || plan.Result.Summary.WouldCreate != 0 || plan.Approval != "" {
		t.Fatalf("repeat preview did not skip mapped accounts: %+v", plan)
	}
	dismiss(queued)
	assertRemoved(historyUpload)
	callChart(chartPath, "commit", req, http.StatusNotFound, nil)
	callConfig("commit", config, e.ownerTok, http.StatusNotFound, nil)
	openBackup := syntheticQuickBooksBackup(
		syntheticBackupAccount(625, 0, 1, "", "Customer control"),
		syntheticBackupAccount(670, 0, 10, "", "Sales"),
		syntheticBackupRow(1, 12, []byte("\x00\x02\x00Synthetic customer\x00\xff\xff")),
		syntheticBackupSplit(531, 530, 532, 625, 12, []byte{0, 35, 10, 0, 0, 0}),
		syntheticBackupSplit(532, 530, 0, 670, 0, []byte{2, 35, 10, 0, 0, 0}),
	)
	queued = submit(openBackup)
	runWorker(nil)
	report = checkReport(openBackup, "legacy_binary_qbb", "legacy_header_validated", 2048)
	openBalances, ok := report["open_balances"].(map[string]any)
	if !ok || openBalances["provisional"] != true {
		t.Fatalf("missing provisional snapshot preview: %+v", openBalances)
	}
	receivables, ok := openBalances["receivables"].(map[string]any)
	if !ok || receivables["open_cents"] != "1035" || receivables["document_count"] != float64(1) ||
		receivables["unapplied_cents"] != "0" || openBalances["payables"] != nil {
		t.Fatalf("unexpected protected open balances: %+v", openBalances)
	}
	hasOpenCoverage := false
	for _, row := range report["coverage"].([]any) {
		entry := row.(map[string]any)
		if entry["class"] == "receivables_payables" {
			hasOpenCoverage = entry["status"] == "preview"
		}
	}
	if !hasOpenCoverage {
		t.Fatal("missing open balances in inspection coverage")
	}
	docs, ok := receivables["documents"].([]any)
	if !ok || len(docs) != 1 || docs[0].(map[string]any)["party_name"] != "Synthetic customer" {
		t.Fatalf("missing source contact on open document: %+v", docs)
	}
	e.do(http.MethodGet, path, "", e.otherTok, http.StatusNotFound)
	dismiss(queued)
	queued = submit(data)
	runWorker(nil)
	configPath = path + "/" + queued.ID + "/configuration"
	configPlan = ledger.QuickBooksBackupConfigurationPlan{}
	callConfig("preview", config, e.ownerTok, http.StatusOK, &configPlan)
	if configPlan.Rows[1].Action != "match" {
		t.Fatalf("same source did not retain payment method link: %+v", configPlan)
	}
	configMethod.Set("name", "Renamed synthetic method")
	if err := e.app.Save(configMethod); err != nil {
		t.Fatal(err)
	}
	configPlan = ledger.QuickBooksBackupConfigurationPlan{}
	callConfig("preview", config, e.ownerTok, http.StatusOK, &configPlan)
	if configPlan.Approval != "" || configPlan.Rows[1].Action != "conflict" {
		t.Fatalf("renamed destination would be imported again: %+v", configPlan)
	}
	chartPath = path + "/" + queued.ID + "/chart"
	plan = ledger.QuickBooksBackupChartPlan{}
	callChart(chartPath, "preview", req, http.StatusOK, &plan)
	if plan.Result.Summary.SkippedExisting != 3 || plan.Result.Summary.WouldCreate != 0 {
		t.Fatalf("same source uploaded again did not skip mapped accounts: %+v", plan)
	}
	expire(queued)
	callChart(chartPath, "commit", req, http.StatusNotFound, nil)
	callConfig("commit", config, e.ownerTok, http.StatusNotFound, nil)

	// Select all 205 records from the full chart, including rows outside the
	// bounded Setup sample. The approval covers every row of the dry run.
	var records [][]byte
	var ids []uint32
	for id := uint32(1); id <= 205; id++ {
		records = append(records, syntheticBackupAccount(id, 0, 12, fmt.Sprintf("QBB%03d", id), fmt.Sprintf("Expense %03d", id)))
		ids = append(ids, id)
	}
	large := syntheticQuickBooksBackup(records...)
	expiredHistory := getUpload()
	queued = submit(large)
	assertRemoved(expiredHistory)
	runWorker(nil)
	chartPath = path + "/" + queued.ID + "/chart"
	e.json(http.MethodGet, chartPath, "", e.ownerTok, http.StatusOK, &review)
	if len(review.Rows) != 205 {
		t.Fatalf("restore review was truncated to %d accounts", len(review.Rows))
	}
	largeReq := ledger.QuickBooksBackupChartRequest{
		Fence: run.FencingToken, SourceHash: fmt.Sprintf("%x", sha256.Sum256(large)), SelectedIDs: ids,
	}
	var largePlan ledger.QuickBooksBackupChartPlan
	callChart(chartPath, "preview", largeReq, http.StatusOK, &largePlan)
	if largePlan.Approval == "" || len(largePlan.Result.PreviewRows) != 205 || largePlan.Result.PreviewTruncated {
		t.Fatalf("restore approval did not cover the whole selection, planned %d of %d accounts",
			len(largePlan.Result.PreviewRows), largePlan.Result.Summary.Rows)
	}
	e.json(http.MethodGet, chartPath, "", e.ownerTok, http.StatusOK, &review)
	if len(review.SelectedIDs) != 205 || review.SelectedIDs[204] != 205 {
		t.Fatal("source-bound selection did not resume")
	}
	largeReq.Approval, largeReq.Destination = largePlan.Approval, largePlan.Destination
	largeReq.SelectedIDs = ids[:200]
	callChart(chartPath, "commit", largeReq, http.StatusConflict, nil)
	largeReq.SelectedIDs = ids[204:]
	callChart(chartPath, "preview", largeReq, http.StatusOK, &largePlan)
	largeReq.Approval = largePlan.Approval
	callChart(chartPath, "commit", largeReq, http.StatusOK, &summary)
	if summary.Created != 1 {
		t.Fatalf("selecting a row outside the Setup preview created %d accounts", summary.Created)
	}
	dismiss(queued)

	// A backup account under another code must not duplicate an existing
	// account with the same name and parent. The same kind of account is
	// reused under its existing code, as with built-in accounts such as
	// Accounts Receivable; another kind of account is an error. A child of
	// the reused account is created under it.
	samePath := syntheticQuickBooksBackup(
		syntheticBackupAccount(1, 0, 12, "ZZZ205", "Expense 205"),
		syntheticBackupAccount(2, 1, 12, "ZZZ205.1", "Child"),
		syntheticBackupAccount(3, 0, 10, "ZZZ204", "Parent"),
	)
	queued = submit(samePath)
	runWorker(nil)
	chartPath = path + "/" + queued.ID + "/chart"
	samePathReq := ledger.QuickBooksBackupChartRequest{
		Fence: run.FencingToken, SourceHash: fmt.Sprintf("%x", sha256.Sum256(samePath)), SelectedIDs: []uint32{1, 2},
	}
	var samePathPlan ledger.QuickBooksBackupChartPlan
	callChart(chartPath, "preview", samePathReq, http.StatusOK, &samePathPlan)
	if samePathPlan.Approval == "" || samePathPlan.Result.Summary.WouldCreate != 1 ||
		samePathPlan.Result.Summary.SkippedExisting != 1 || len(samePathPlan.Result.Errors) != 0 ||
		samePathPlan.Result.PreviewRows[0].Code != "QBB205" || samePathPlan.Result.PreviewRows[0].Action != ledger.QuickBooksChartActionSkipExists ||
		samePathPlan.Result.PreviewRows[1].Parent == nil || *samePathPlan.Result.PreviewRows[1].Parent != "Expense 205" {
		t.Fatalf("restore did not reuse the existing account: %+v", samePathPlan)
	}
	samePathReq.SelectedIDs = []uint32{3}
	samePathPlan = ledger.QuickBooksBackupChartPlan{}
	callChart(chartPath, "preview", samePathReq, http.StatusOK, &samePathPlan)
	if samePathPlan.Approval != "" || samePathPlan.Result.Summary.WouldCreate != 0 || len(samePathPlan.Result.Errors) != 1 {
		t.Fatalf("restore reused an existing account of another type: %+v", samePathPlan)
	}
	dismiss(queued)

	// The starting chart can hold a backup account's number under another
	// name. An account with the backup's name and type is reused; otherwise
	// the account is restored under a free number, and its child under it.
	// The history import maps both by the restore, not by number.
	clash := syntheticQuickBooksBackup(
		syntheticBackupAccount(1, 0, 12, "05001", "Expense 205"),
		syntheticBackupAccount(2, 0, 12, "05001.1", "Owner Draw"),
		syntheticBackupAccount(3, 2, 12, "OD1", "Sub"),
	)
	queued = submit(clash)
	runWorker(nil)
	chartPath = path + "/" + queued.ID + "/chart"
	clashReq := ledger.QuickBooksBackupChartRequest{
		Fence: run.FencingToken, SourceHash: fmt.Sprintf("%x", sha256.Sum256(clash)), SelectedIDs: []uint32{1, 2, 3},
	}
	var clashPlan ledger.QuickBooksBackupChartPlan
	callChart(chartPath, "preview", clashReq, http.StatusOK, &clashPlan)
	if rows := clashPlan.Result.PreviewRows; clashPlan.Approval == "" || len(clashPlan.Result.Errors) != 0 || len(rows) != 3 ||
		rows[0].Action != ledger.QuickBooksChartActionSkipExists || rows[0].Code != "QBB205" || rows[0].SourceCode != "05001" ||
		rows[1].Action != ledger.QuickBooksChartActionCreate || rows[1].Code != "05001.1-2" || rows[1].SourceCode != "05001.1" ||
		rows[2].Code != "OD1" || rows[2].Parent == nil || *rows[2].Parent != "Owner Draw" {
		t.Fatalf("restore did not resolve the number clashes: %+v", clashPlan)
	}
	clashReq.Approval, clashReq.Destination = clashPlan.Approval, clashPlan.Destination
	callChart(chartPath, "commit", clashReq, http.StatusOK, nil)
	clashReq.Approval, clashReq.Destination = "", ""
	clashPlan = ledger.QuickBooksBackupChartPlan{}
	callChart(chartPath, "preview", clashReq, http.StatusOK, &clashPlan)
	if clashPlan.Result.Summary.SkippedExisting != 3 || clashPlan.Result.Summary.WouldCreate != 0 || len(clashPlan.Result.Errors) != 0 {
		t.Fatalf("the restored clash accounts are not recognized again: %+v", clashPlan)
	}
	dismiss(queued)

	empty := syntheticQuickBooksBackup()
	queued = submit(empty)
	upload = getUpload()
	runWorker(nil)
	report = checkReport(empty, "legacy_binary_qbb", "legacy_header_validated", 2048)
	if report["chart"] != nil || report["chart_diagnostic"] != "no_accounts" {
		t.Fatalf("empty chart should retain format-only report: %+v", report)
	}
	assertRemoved(upload)
	dismiss(queued)

	cyclic := syntheticQuickBooksBackup(syntheticBackupAccount(1, 2, 0, "", "First"), syntheticBackupAccount(2, 1, 0, "", "Second"))
	queued = submit(cyclic)
	upload = getUpload()
	runWorker(nil)
	report = checkReport(cyclic, "legacy_binary_qbb", "legacy_header_validated", 2048)
	if report["chart"] != nil || report["chart_diagnostic"] != "invalid_chart" {
		t.Fatalf("invalid hierarchy should retain format-only report: %+v", report)
	}
	assertRemoved(upload)
	dismiss(queued)

	unsupported := []byte("\xd0\xcf\x11\xe0\xa1\xb1\x1a\xe1synthetic-content")
	queued = submit(unsupported)
	upload = getUpload()
	runWorker(nil)
	report = checkReport(unsupported, "compound_file", "unsupported_backup", 0)
	if report["chart"] != nil || report["chart_diagnostic"] != "chart_unavailable" {
		t.Fatalf("unsupported format should report chart unavailable: %+v", report)
	}
	assertRemoved(upload)
	e.do(http.MethodGet, base+"/templates/chart_of_accounts", "", e.ownerTok, http.StatusOK)
	dismiss(queued)

	// A small valid wrapper can exceed the independent expansion bound.
	expandedLimit := bytes.Clone(data)
	zeroRun := []byte{0xf0, 0xf0, 0xff, 0xff}
	expandedLimit = append(expandedLimit, bytes.Repeat(zeroRun, 8193)...)
	queued = submit(expandedLimit)
	upload = getUpload()
	runWorker(nil)
	report = checkReport(expandedLimit, "legacy_binary_qbb", "backup_limit", 0)
	if report["chart"] != nil {
		t.Fatalf("an incomplete extraction should not publish chart rows: %+v", report)
	}
	assertRemoved(upload)
	dismiss(queued)

	queued = submit(data)
	upload = getUpload()
	fsys, err := e.app.NewFilesystem()
	if err != nil {
		t.Fatal(err)
	}
	key := upload.BaseFilesPath() + "/" + upload.GetString("file")
	changed := bytes.Clone(data)
	changed[len(changed)-1] ^= 1
	if err := fsys.Upload(changed, key); err != nil {
		t.Fatal(err)
	}
	runWorker(jobs.ErrPermanent)
	if failed := poll(); failed == nil || failed.Status != ledger.JobStatusFailed || len(failed.Result) != 0 {
		t.Fatalf("changed bytes produced a report: %+v", failed)
	}
	if err := fsys.Upload(data, key); err != nil {
		t.Fatal(err)
	}
	fsys.Close()
	e.do(http.MethodPost, path+"/"+queued.ID+"/retry", "", e.ownerTok, http.StatusNoContent)
	runWorker(nil)
	checkReport(data, "legacy_binary_qbb", "legacy_header_validated", 2048)
	assertRemoved(upload)
	expire(queued)

	expiredID := queued.ID
	queued = submit(data)
	expired, err := e.app.FindRecordById(ledger.CollectionJobs, expiredID)
	if err != nil {
		t.Fatal(err)
	}
	if result := expired.GetString("result"); result != "" && result != "null" {
		t.Fatal("expired backup report was retained after replacement")
	}
	upload = getUpload()
	runWorker(nil)
	assertRemoved(upload)
	prunedHistory := getUpload()
	expire(queued)
	if err := ledger.RegisterQuickBooksBackupPrune(e.app); err != nil {
		t.Fatal(err)
	}
	assertRemoved(prunedHistory)

	queued = submit(data)
	upload = getUpload()
	dismiss(queued)
	assertRemoved(upload)
	if found, err := jobs.RunOne(context.Background(), e.app, handler); err != nil || found {
		t.Fatalf("canceled inspection was claimed: found=%v err=%v", found, err)
	}

	queued = submit(data)
	upload = getUpload()
	runInspection := handler.Run
	handler.Run = func(ctx context.Context, lease *jobs.Lease) error {
		dismiss(queued)
		return runInspection(ctx, lease)
	}
	runWorker(jobs.ErrJobCanceled)
	assertRemoved(upload)

	queued = submit(data)
	upload = getUpload()
	e.do(http.MethodPost, base+"/run/abandon", "", e.ownerTok, http.StatusOK)
	assertRemoved(upload)
	e.do(http.MethodGet, path, "", e.ownerTok, http.StatusConflict)
	var restarted ledger.QuickBooksMigrationRun
	e.json(http.MethodGet, base+"/run", "", e.ownerTok, http.StatusOK, &restarted)
	if restarted.FencingToken == run.FencingToken || poll() != nil {
		t.Fatal("abandoned inspection was reused")
	}
	postFile(path, "stale.qbb", e.ownerTok, data, run.FencingToken, http.StatusConflict)
	run = restarted
	_ = submit(data)
	upload = getUpload()
	e.do(http.MethodPost, base+"/run/finalize", "", e.ownerTok, http.StatusOK)
	assertRemoved(upload)
	if n := countJournalRows(t, e.app, "journal_entries", e.company.Id); n != 0 {
		t.Fatalf("backup inspection wrote %d journal entries", n)
	}
}

func syntheticQuickBooksBackup(records ...[]byte) []byte {
	var data []byte
	for _, record := range []struct{ kind, size, field uint16 }{
		{0, 6, 1}, {1, 0, 1}, {5, 0, 1}, {2, 0, 2}, {4, 0, 1},
	} {
		data = binary.LittleEndian.AppendUint16(data, 0x8645)
		data = binary.LittleEndian.AppendUint16(data, record.kind)
		data = binary.LittleEndian.AppendUint16(data, record.size)
		data = binary.LittleEndian.AppendUint16(data, record.field)
		data = append(data, make([]byte, record.size)...)
	}
	const pageSize = 1024
	payload := make([]byte, pageSize)
	copy(payload[0x60:], "MAUI")
	copy(payload[0x80:], "synthetic-content")
	for {
		page := make([]byte, pageSize)
		pos, count := 18, 0
		for count < len(records) && pos+len(records[count]) <= pageSize {
			pos += copy(page[pos:], records[count])
			count++
		}
		binary.LittleEndian.PutUint16(page[14:], uint16(count))
		binary.LittleEndian.PutUint16(page[16:], uint16(len(page)-pos))
		payload = append(payload, page...)
		records = records[count:]
		if len(records) == 0 {
			break
		}
	}
	binary.LittleEndian.PutUint32(payload[0x34:], uint32(len(payload)/pageSize-1))
	data = binary.LittleEndian.AppendUint16(data, 0xf077)
	data = binary.LittleEndian.AppendUint16(data, uint16(len(payload)))
	return append(data, payload...)
}

func syntheticBackupAccount(id uint32, parent uint16, code uint8, number, name string) []byte {
	fields := []byte{0, 0, 0}
	fields = append(fields, number...)
	fields = append(fields, 0, 1, 0)
	fields = append(fields, name...)
	fields = append(fields, 0, 7, 0)
	fields = binary.LittleEndian.AppendUint16(fields, parent)
	fields = append(fields, 8, 0, code, 4, 0, 0, 10, 0)
	fields = append(fields, "private-description"...)
	fields = append(fields, 0, 0xff, 0xff)

	return syntheticBackupRow(2, id, fields)
}

func syntheticBackupRow(group byte, id uint32, fields []byte) []byte {
	row := make([]byte, 9+len(fields))
	row[0], row[1], row[2], row[7] = byte(len(row)-1), 1, 0x80, group
	binary.LittleEndian.PutUint32(row[3:], id)
	for i, b := range fields {
		row[9+i] = b ^ byte(i)
	}
	return row
}

func syntheticBackupJournalSplit(group uint32, account uint16) []byte {
	return syntheticBackupSplit(group+1, group, 0, account, 0, []byte{0x10, 0, 0, 0, 0, 0})
}

func syntheticBackupSplit(id, group, next uint32, account, party uint16, amount []byte) []byte {
	payload := binary.LittleEndian.AppendUint32([]byte{0, 1, 0}, group)
	payload = append(payload, 2, 0, 1, 1, 0xe8, 7, 4, 0)
	payload = binary.LittleEndian.AppendUint16(payload, account)
	if party != 0 {
		payload = append(payload, 6, 0)
		payload = binary.LittleEndian.AppendUint16(payload, party)
	}
	payload = append(payload, 7, 0)
	payload = append(payload, amount...)
	if next != 0 {
		payload = append(payload, 9, 0)
		payload = binary.LittleEndian.AppendUint32(payload, next)
	}
	payload = append(payload, 0xff, 0xff)
	row := make([]byte, 8+len(payload))
	row[0], row[1], row[2] = byte(len(row)-1), 0x31, 0x80
	binary.LittleEndian.PutUint32(row[3:], id)
	for i, b := range payload {
		row[8+i] = b ^ (0x80 | byte(i&0x7f))
	}
	return row
}

func syntheticBackupApplication(id, reciprocal, document, related uint32, direction byte) []byte {
	row := []byte{44, 7, 0x80}
	for _, value := range []uint32{id, document, document + 1, related + 1, related} {
		row = binary.LittleEndian.AppendUint32(row, value)
	}
	row = append(row, 2, 29, 1, 0, 0, 0, 1, 1, 0xe8, 7)
	row = binary.LittleEndian.AppendUint32(row, reciprocal)
	return append(row, 8, direction, 0, 0, 0, 0, 0, 0)
}
