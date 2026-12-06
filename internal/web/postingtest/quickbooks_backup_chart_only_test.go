package postingtest

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/compdani/lineledger/internal/jobs"
	"github.com/compdani/lineledger/internal/ledger"
	"github.com/compdani/lineledger/internal/web"
)

// With "use only the backup's accounts", built-in accounts take over the
// backup's matching accounts (number and name), a kept built-in account moves
// off a number the backup uses, and unused starting accounts are removed.
func TestQuickBooksBackupChartOnlyReplacesStartingChart(t *testing.T) {
	e := newParityEnv(t)
	web.RegisterQuickBooksJobs(e.router, e.policy, e.service)
	var err error
	if e.mux, err = e.router.BuildMux(); err != nil {
		t.Fatal(err)
	}
	recordCompanyStepUp(t, e.app, e.ownerTok)
	var newCompany struct {
		ID string `json:"id"`
	}
	e.json(http.MethodPost, "/api/lineledger/companies",
		`{"name":"Chart Only Co","region":"WA","start_mode":"import","import_mode":"full_history"}`, e.ownerTok, http.StatusCreated, &newCompany)
	if e.company, err = e.app.FindRecordById("companies", newCompany.ID); err != nil {
		t.Fatal(err)
	}
	companyBase := e.base(e.company.GetString("slug"))
	e.do(http.MethodPost, companyBase+"/accounts", `{"code":"6100","name":"Custom Expenses","subtype":"expense","active":true}`, e.ownerTok, http.StatusCreated)
	base := companyBase + "/import-from-quickbooks"
	var run ledger.QuickBooksMigrationRun
	e.json(http.MethodGet, base+"/run?mode=full_history", "", e.ownerTok, http.StatusOK, &run)
	e.json(http.MethodPatch, base+"/run/setup", `{"backup_chart_only":true}`, e.ownerTok, http.StatusOK, &run)
	if !run.BackupChartOnly {
		t.Fatalf("setup did not keep the choice: %+v", run)
	}

	// Type codes: 1 AR, 2 OCASSET, 7 OCLIAB, 9 EQUITY, 12 EXP.
	data := syntheticQuickBooksBackup(
		syntheticBackupAccount(1, 0, 1, "1200", "Accounts Receivable"),
		syntheticBackupAccount(2, 0, 2, "1499", "Undeposited Funds"),
		syntheticBackupAccount(3, 0, 7, "2300", "Payroll Liabilities"),
		syntheticBackupAccount(4, 0, 9, "3000", "Opening Bal Equity"),
		syntheticBackupAccount(5, 0, 9, "3900", "Retained Earnings"),
		syntheticBackupAccount(6, 0, 12, "6000", "Rent"),
	)
	backupPath := base + "/run/" + run.ID + "/backup"
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	_ = form.WriteField("fencing_token", strconv.Itoa(run.FencingToken))
	part, _ := form.CreateFormFile("file", "company.qbb")
	_, _ = part.Write(data)
	_ = form.Close()
	req := httptest.NewRequest(http.MethodPost, backupPath, &body)
	req.Header.Set("Content-Type", form.FormDataContentType())
	req.Header.Set("Authorization", "Bearer "+e.ownerTok)
	var job ledger.QuickBooksJobView
	decodeInto(t, serveJSON(e, req, http.StatusAccepted).Body.Bytes(), &job)
	for {
		found, err := jobs.RunOne(context.Background(), e.app, e.service.QuickBooksHandlers()[1])
		if err != nil {
			t.Fatal(err)
		}
		if !found {
			break
		}
	}
	chartPath := backupPath + "/" + job.ID + "/chart"
	call := func(action string, in ledger.QuickBooksBackupChartRequest, out any) {
		t.Helper()
		raw, _ := json.Marshal(in)
		e.json(http.MethodPost, chartPath+"/"+action, string(raw), e.ownerTok, http.StatusOK, out)
	}
	chartReq := ledger.QuickBooksBackupChartRequest{
		Fence: run.FencingToken, SourceHash: fmt.Sprintf("%x", sha256.Sum256(data)), SelectedIDs: []uint32{1, 2, 4, 5},
	}
	checking, err := e.app.FindFirstRecordByFilter("accounts", "company = {:c} && code = '1000'", dbx.Params{"c": e.company.Id})
	if err != nil {
		t.Fatal(err)
	}
	template := e.record("recurring_journal_entries", map[string]any{
		"company": e.company.Id, "name": "Recurring entry", "frequency": "monthly", "day_anchor": "day_of_month",
		"start_date": "2024-01-01", "end_type": "never",
		"template": map[string]any{"lines": []map[string]any{{"account_id": checking.GetInt64("public_id")}}},
	})
	var plan ledger.QuickBooksBackupChartPlan
	call("preview", chartReq, &plan)
	assertCheckingKept := func() {
		t.Helper()
		for _, row := range plan.Result.Starter {
			if row.Code == "1000" && row.Action == ledger.QuickBooksStarterKept && row.Reason == "in_use" {
				return
			}
		}
		t.Fatalf("Checking should be kept when referenced only in JSON: %+v", plan.Result.Starter)
	}
	assertCheckingKept()
	if err := e.app.Delete(template); err != nil {
		t.Fatal(err)
	}
	// Exercise the company JSON scope independently of the recurring template.
	setInvoiceSettings := func(accountID any) {
		t.Helper()
		var settings map[string]any
		if err := e.company.UnmarshalJSONField("settings", &settings); err != nil {
			t.Fatal(err)
		}
		settings["invoice_settings"] = map[string]any{"default_sales_account_id": accountID}
		e.company.Set("settings", settings)
		if err := e.app.Save(e.company); err != nil {
			t.Fatal(err)
		}
	}
	setInvoiceSettings(checking.GetInt64("public_id"))
	plan = ledger.QuickBooksBackupChartPlan{}
	call("preview", chartReq, &plan)
	assertCheckingKept()
	setInvoiceSettings(nil)
	plan = ledger.QuickBooksBackupChartPlan{}
	call("preview", chartReq, &plan)
	if plan.Approval == "" || len(plan.Result.Errors) != 0 {
		t.Fatalf("preview: %+v", plan.Result)
	}
	got := map[string]string{}
	for _, row := range plan.Result.Starter {
		got[row.Name] = row.Action + " " + row.Reason + " " + row.NewCode + " " + row.NewName
	}
	want := map[string]string{
		"Checking":               "removed   ",
		"Accounts Receivable":    "adopted  1200 Accounts Receivable",
		"Undeposited Funds":      "adopted  1499 Undeposited Funds",
		"Opening Balance Equity": "adopted  3000 Opening Bal Equity",
		// Already the backup's number and name: nothing to change.
		"Retained Earnings": "",
	}
	for name, expected := range want {
		if got[name] != expected {
			t.Errorf("starting account %q: got %q, want %q", name, got[name], expected)
		}
	}
	// Nothing changes before the commit.
	countAccounts := func() int {
		var n int
		if err := e.app.DB().NewQuery("SELECT COUNT(*) FROM accounts WHERE company = {:c}").Bind(dbx.Params{"c": e.company.Id}).Row(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	before := countAccounts()
	if plan.Result.Summary.WouldCreate != 0 || plan.Result.Summary.SkippedExisting != 4 || plan.Result.Summary.LinkedExisting != 4 {
		t.Fatalf("summary: %+v", plan.Result.Summary)
	}

	chartReq.Approval, chartReq.Destination = plan.Approval, plan.Destination
	var receipt ledger.QuickBooksChartSummary
	call("commit", chartReq, &receipt)
	if receipt.Created != 0 || receipt.LinkedExisting != 4 {
		t.Fatalf("adoption receipt: %+v", receipt)
	}
	if after := countAccounts(); after != before-1 {
		t.Fatalf("accounts: %d before, %d after adopting and removing starters", before, after)
	}
	var linked string
	if err := e.app.DB().NewQuery(`SELECT a.name FROM ll_audit_rows AS ar JOIN accounts AS a ON a.id = ar.resource_id
		WHERE ar.company = {:c} AND ar.action = 'account.created'
		  AND json_extract(ar.payload, '$.quickbooks_backup.sha256') = {:hash}
		  AND json_extract(ar.payload, '$.quickbooks_backup.id') = 4`).
		Bind(dbx.Params{"c": e.company.Id, "hash": chartReq.SourceHash}).Row(&linked); err != nil || linked != "Opening Bal Equity" {
		t.Fatalf("persisted opening equity mapping = %q, %v", linked, err)
	}

	// Restore only the previously skipped rows. The adopted and exactly
	// reused accounts must survive even though they are outside the selection.
	chartReq.SelectedIDs, chartReq.Approval, chartReq.Destination = []uint32{3, 6}, "", ""
	plan = ledger.QuickBooksBackupChartPlan{}
	call("preview", chartReq, &plan)
	if plan.Approval == "" || plan.Result.Summary.WouldCreate != 2 {
		t.Fatalf("follow-up preview: %+v", plan)
	}
	chartReq.Approval, chartReq.Destination = plan.Approval, plan.Destination
	call("commit", chartReq, nil)
	if after := countAccounts(); after != before+2-1 {
		t.Fatalf("accounts: %d before, %d after commit", before, after)
	}
	var rows []struct {
		Code    string `db:"code"`
		Name    string `db:"name"`
		Subtype string `db:"subtype"`
		System  bool   `db:"is_system"`
	}
	if err := e.app.DB().NewQuery("SELECT code, name, subtype, is_system FROM accounts WHERE company = {:c} ORDER BY code").
		Bind(dbx.Params{"c": e.company.Id}).All(&rows); err != nil {
		t.Fatal(err)
	}
	byCode := map[string]string{}
	for _, row := range rows {
		byCode[row.Code] = fmt.Sprintf("%s/%s/%v", row.Name, row.Subtype, row.System)
	}
	for code, expected := range map[string]string{
		"1200": "Accounts Receivable/accounts_receivable/true",
		"1499": "Undeposited Funds/undeposited_funds/true",
		"2300": "Payroll Liabilities/current_liability/false",
		"2301": "Employee Reimbursements Payable/current_liability/true",
		"3000": "Opening Bal Equity/equity/false",
		"3900": "Retained Earnings/retained_earnings/true",
		"6000": "Rent/expense/false",
		"6100": "Custom Expenses/expense/false",
	} {
		if byCode[code] != expected {
			t.Errorf("account %s: got %q, want %q (chart %v)", code, byCode[code], expected, byCode)
		}
	}
	if _, ok := byCode["1000"]; ok {
		t.Errorf("the unused Checking account was not removed: %v", byCode)
	}

	// The restored chart is recognized again, and nothing else moves.
	chartReq.SelectedIDs, chartReq.Approval, chartReq.Destination = []uint32{1, 2, 3, 4, 5, 6}, "", ""
	plan = ledger.QuickBooksBackupChartPlan{}
	call("preview", chartReq, &plan)
	if plan.Approval != "" || plan.Result.Summary.WouldCreate != 0 || plan.Result.Summary.SkippedExisting != 6 || len(plan.Result.Errors) != 0 {
		t.Fatalf("second preview: %+v", plan.Result)
	}
	for _, row := range plan.Result.Starter {
		if row.Action != ledger.QuickBooksStarterKept || row.NewCode != "" {
			t.Errorf("second preview changes a starting account: %+v", row)
		}
	}
}
