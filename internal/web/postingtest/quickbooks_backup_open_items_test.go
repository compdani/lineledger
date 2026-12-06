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

// TestQuickBooksBackupOpenItems creates a backup's open invoices, bills and
// unapplied credits as opening balances once the names are restored, and
// lists an item whose name was not restored.
func TestQuickBooksBackupOpenItems(t *testing.T) {
	e := newParityEnv(t)
	// Import companies start with this account; the parity company does not.
	e.account(3000, "3000", "Opening Balance Equity", "equity", "equity", "credit")
	web.RegisterQuickBooksJobs(e.router, e.policy, e.service)
	var err error
	if e.mux, err = e.router.BuildMux(); err != nil {
		t.Fatal(err)
	}
	base := e.base(e.company.GetString("slug")) + "/import-from-quickbooks"
	var run ledger.QuickBooksMigrationRun
	e.json(http.MethodGet, base+"/run?mode=opening_balance", "", e.ownerTok, http.StatusOK, &run)
	if run.Mode != ledger.QuickBooksModeOpeningBalance {
		t.Fatalf("run mode %s", run.Mode)
	}

	data := syntheticQuickBooksBackup(
		syntheticBackupAccount(1, 0, 0, "1810", "QB Checking"),
		syntheticBackupAccount(2, 0, 1, "1820", "QB Receivables"),
		syntheticBackupAccount(3, 0, 5, "2810", "QB Payables"),
		syntheticBackupAccount(4, 0, 10, "4810", "QB Sales"),
		syntheticBackupAccount(5, 0, 12, "6810", "QB Supplies"),
		syntheticBackupRow(1, 11, []byte("\x00\x00\x00\x01\x02\x00\x00\x02\x00Paper Vendor\x00\xff\xff")),
		syntheticBackupRow(1, 12, []byte("\x00\x02\x00Retail Customer\x00\xff\xff")),
		syntheticBackupRow(1, 13, []byte("\x00\x02\x00Unrestored Customer\x00\xff\xff")),
		syntheticBackupRow(1, 14, []byte("\x00\x02\x00Mixed Customer\x00\xff\xff")),

		// An invoice of 500.00 and one of 75.00 without a reference.
		syntheticBackupLine(101, 100, 102, 2, 12, 50000, 0, "INV-7"),
		syntheticBackupLine(102, 100, 0, 4, 12, -50000, 0, ""),
		syntheticBackupLine(201, 200, 202, 2, 12, 7500, 0, ""),
		syntheticBackupLine(202, 200, 0, 4, 12, -7500, 0, ""),
		// An unapplied payment of 120.00.
		syntheticBackupLine(301, 300, 302, 2, 12, -12000, 0, "PMT-1"),
		syntheticBackupLine(302, 300, 0, 1, 0, 12000, 0, ""),
		// A bill of 80.00.
		syntheticBackupLine(401, 400, 402, 3, 11, -8000, 0, "B-1"),
		syntheticBackupLine(402, 400, 0, 5, 11, 8000, 0, ""),
		// An invoice for a name the directory step leaves out.
		syntheticBackupLine(501, 500, 502, 2, 13, 3000, 0, "INV-9"),
		syntheticBackupLine(502, 500, 0, 4, 13, -3000, 0, ""),
		// An invoice of 300.00, and a 50.00 credit whose first split names
		// another party, so the open item model leaves it out.
		syntheticBackupLine(601, 600, 602, 2, 14, 30000, 0, "INV-20"),
		syntheticBackupLine(602, 600, 0, 4, 14, -30000, 0, ""),
		syntheticBackupLine(701, 700, 702, 4, 11, 5000, 0, ""),
		syntheticBackupLine(702, 700, 0, 2, 14, -5000, 0, ""),
	)
	sourceHash := fmt.Sprintf("%x", sha256.Sum256(data))
	backupPath := base + "/run/" + run.ID + "/backup"
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	_ = form.WriteField("fencing_token", strconv.Itoa(run.FencingToken))
	part, err := form.CreateFormFile("file", "open.qbb")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := form.Close(); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, backupPath, &body)
	req.Header.Set("Content-Type", form.FormDataContentType())
	req.Header.Set("Authorization", "Bearer "+e.ownerTok)
	var inspection ledger.QuickBooksJobView
	decodeInto(t, serveJSON(e, req, http.StatusAccepted).Body.Bytes(), &inspection)
	if found, err := jobs.RunOne(context.Background(), e.app, e.service.QuickBooksHandlers()[1]); err != nil || !found {
		t.Fatalf("inspect backup: found = %v, err = %v", found, err)
	}

	callJSON := func(path string, in any, want int, out any) {
		t.Helper()
		raw, err := json.Marshal(in)
		if err != nil {
			t.Fatal(err)
		}
		if out == nil {
			e.do(http.MethodPost, path, string(raw), e.ownerTok, want)
			return
		}
		e.json(http.MethodPost, path, string(raw), e.ownerTok, want, out)
	}
	jobPath := backupPath + "/" + inspection.ID
	openReq := ledger.QuickBooksBackupOpenItemsRequest{Fence: run.FencingToken, SourceHash: sourceHash}
	preview := func(side string) ledger.QuickBooksBackupOpenItemsPlan {
		t.Helper()
		var plan ledger.QuickBooksBackupOpenItemsPlan
		callJSON(jobPath+"/open/"+side+"/preview", openReq, http.StatusOK, &plan)
		return plan
	}
	commit := func(side string, plan ledger.QuickBooksBackupOpenItemsPlan, want int) ledger.QuickBooksBackupOpenItemsPlan {
		t.Helper()
		req := openReq
		req.Approval, req.Destination = plan.Approval, plan.Destination
		if want != http.StatusOK {
			callJSON(jobPath+"/open/"+side+"/commit", req, want, nil)
			return ledger.QuickBooksBackupOpenItemsPlan{}
		}
		var out ledger.QuickBooksBackupOpenItemsPlan
		callJSON(jobPath+"/open/"+side+"/commit", req, want, &out)
		return out
	}

	// Nothing can be created before the names are restored.
	if plan := preview("receivables"); plan.Approval != "" || plan.Unresolved != 5 || plan.Ready.Documents != 0 {
		t.Fatalf("preview before restore: %+v", plan)
	}
	dirReq := ledger.QuickBooksBackupDirectoryRequest{
		Fence: run.FencingToken, SourceHash: sourceHash, CreateAsActive: true,
		Selected: []ledger.QuickBooksBackupDirectoryKey{{Role: "vendor", ID: 11}, {Role: "customer", ID: 12}, {Role: "customer", ID: 14}},
	}
	var dirPlan ledger.QuickBooksBackupDirectoryPlan
	callJSON(jobPath+"/directory/preview", dirReq, http.StatusOK, &dirPlan)
	dirReq.Approval, dirReq.Destination = dirPlan.Approval, dirPlan.Destination
	callJSON(jobPath+"/directory/commit", dirReq, http.StatusOK, &dirPlan)

	receivables := preview("receivables")
	// Mixed Customer's open documents (300.00) do not add up to its balance
	// (250.00), so one balance-forward invoice carries the balance instead.
	if receivables.Approval == "" || receivables.Ready.Documents != 3 || receivables.Ready.DocumentCents != 82500 ||
		receivables.Ready.Credits != 1 || receivables.Ready.CreditCents != 12000 || receivables.Unresolved != 1 || len(receivables.Errors) != 0 ||
		receivables.ControlCents != 73500 || receivables.ItemsCents != 73500 || receivables.UnassignedCents != 0 || receivables.BalanceForward != 1 {
		t.Fatalf("receivables preview: %+v", receivables)
	}
	numbers := map[string]ledger.QuickBooksBackupOpenItem{}
	for _, item := range receivables.Items {
		numbers[item.Kind+":"+item.Number] = item
	}
	if numbers["invoice:INV-7"].AmountCents != 50000 || numbers["invoice:QB-200"].AmountCents != 7500 ||
		numbers["credit_memo:PMT-1"].AmountCents != 12000 || numbers["invoice:"].Reason != ledger.QuickBooksBackupOpenNameNotRestored ||
		numbers["invoice:"].Name != "Unrestored Customer" || numbers["invoice:INV-20"].Kind != "" ||
		!numbers["invoice:QB-BAL-14"].BalanceForward || numbers["invoice:QB-BAL-14"].AmountCents != 25000 || numbers["invoice:QB-BAL-14"].Name != "Mixed Customer" {
		t.Fatalf("receivable items: %+v", receivables.Items)
	}
	stale := receivables
	stale.Approval = "0" + stale.Approval[1:]
	commit("receivables", stale, http.StatusConflict)
	wrongCompany := receivables
	wrongCompany.Destination = "Another Company"
	commit("receivables", wrongCompany, http.StatusBadRequest)
	if done := commit("receivables", receivables, http.StatusOK); done.Created != 4 {
		t.Fatalf("receivables commit: %+v", done)
	}
	// Repeating the approved commit returns its result and creates nothing.
	if again := commit("receivables", receivables, http.StatusOK); again.Created != 4 {
		t.Fatalf("repeated commit: %+v", again)
	}

	payables := preview("payables")
	if payables.Approval == "" || payables.Ready.Documents != 1 || payables.Ready.DocumentCents != 8000 || payables.Ready.Credits != 0 {
		t.Fatalf("payables preview: %+v", payables)
	}
	if done := commit("payables", payables, http.StatusOK); done.Created != 1 {
		t.Fatalf("payables commit: %+v", done)
	}

	count := func(collection, filter string) int {
		t.Helper()
		var n int
		if err := e.app.DB().NewQuery("SELECT COUNT(*) FROM " + collection + " WHERE company = {:c} AND " + filter).
			Bind(dbx.Params{"c": e.company.Id}).Row(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n := count("invoices", "is_opening_balance = 1 AND status = 'posted' AND invoice_no IN ('INV-7', 'QB-200', 'QB-BAL-14')"); n != 3 {
		t.Fatalf("opening invoices: %d", n)
	}
	if n := count("credit_memos", "is_opening_balance = 1 AND status = 'posted' AND credit_memo_no = 'PMT-1' AND total_cents = 12000"); n != 1 {
		t.Fatalf("opening credit memos: %d", n)
	}
	if n := count("bills", "is_opening_balance = 1 AND status = 'posted' AND bill_no = 'B-1' AND total_cents = 8000"); n != 1 {
		t.Fatalf("opening bills: %d", n)
	}
	// A/R carries 575.00 less the 120.00 credit, plus Mixed Customer's
	// 250.00, and A/P 80.00, all against Opening Balance Equity.
	var ar, ap int64
	if err := e.app.DB().NewQuery(`SELECT
			COALESCE(SUM(CASE WHEN a.subtype = 'accounts_receivable' THEN jl.debit_cents - jl.credit_cents END), 0),
			COALESCE(SUM(CASE WHEN a.subtype = 'accounts_payable' THEN jl.credit_cents - jl.debit_cents END), 0)
		FROM journal_lines jl JOIN accounts a ON a.id = jl.account WHERE jl.company = {:c}`).
		Bind(dbx.Params{"c": e.company.Id}).Row(&ar, &ap); err != nil {
		t.Fatal(err)
	}
	if ar != 70500 || ap != 8000 {
		t.Fatalf("A/R %d, A/P %d", ar, ap)
	}

	// Once created, the items count as imported and nothing is offered.
	if again := preview("receivables"); again.Approval != "" || again.Imported != 4 || again.Unresolved != 1 {
		t.Fatalf("receivables after import: %+v", again)
	}
	if again := preview("payables"); again.Approval != "" || again.Imported != 1 {
		t.Fatalf("payables after import: %+v", again)
	}

	// The restored names and the created items mark their steps done.
	runRec, err := e.app.FindRecordById("data_migration_runs", run.ID)
	if err != nil {
		t.Fatal(err)
	}
	var results map[string]map[string]any
	if err := json.Unmarshal([]byte(runRec.GetString("step_results")), &results); err != nil {
		t.Fatal(err)
	}
	for _, step := range []string{"customers", "vendors", "open_invoices", "open_bills"} {
		if results[step]["committed_at"] == nil || results[step]["source"] != "qbb" {
			t.Fatalf("step %s not marked done: %+v", step, results)
		}
	}

	// The full history mode brings these in through the General ledger step.
	runRec.Set("mode", string(ledger.QuickBooksModeFullHistory))
	if err := e.app.Save(runRec); err != nil {
		t.Fatal(err)
	}
	callJSON(jobPath+"/open/receivables/preview", openReq, http.StatusBadRequest, nil)
	callJSON(jobPath+"/open/elsewhere/preview", openReq, http.StatusNotFound, nil)
}
