package postingtest

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/jobs"
	"github.com/compdani/lineledger/internal/ledger"
	"github.com/compdani/lineledger/internal/web"
)

// TestQuickBooksBackupReplay imports a backup's transactions after its chart
// and directory were restored: each kind becomes its document, linked to the
// restored accounts and contacts, and a transaction on an account the restore
// left out is listed instead of imported.
func TestQuickBooksBackupReplay(t *testing.T) {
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

	const (
		kindCharge   = 0x01
		kindDeposit  = 0x02
		kindCheck    = 0x03
		kindJournal  = 0x08
		kindCredit   = 0x0b
		kindTransfer = 0x1a
	)
	data := syntheticQuickBooksBackup(
		syntheticBackupAccount(1, 0, 0, "1810", "QB Checking"),
		syntheticBackupAccount(2, 0, 0, "1820", "QB Savings"),
		syntheticBackupAccount(3, 0, 6, "2810", "QB Visa"),
		syntheticBackupAccount(4, 0, 10, "4810", "Sales"),
		syntheticBackupAccount(5, 0, 12, "6810", "QB Supplies"),
		syntheticBackupAccount(6, 0, 9, "3810", "QB Equity"),
		syntheticBackupAccount(7, 0, 12, "6820", "QB Not Restored"),
		syntheticBackupRow(1, 11, []byte("\x00\x00\x00\x01\x02\x00\x00\x02\x00Paper Vendor\x00\xff\xff")),
		syntheticBackupRow(1, 12, []byte("\x00\x02\x00Retail Customer\x00\xff\xff")),

		syntheticBackupLine(101, 100, 102, 1, 11, -15000, kindCheck, "1001"),
		syntheticBackupLine(102, 100, 0, 5, 11, 15000, 0, ""),
		syntheticBackupHeader(100, 1),
		syntheticBackupLine(201, 200, 202, 1, 0, 30000, kindDeposit, ""),
		syntheticBackupLine(202, 200, 0, 4, 12, -30000, 0, ""),
		syntheticBackupHeader(200, 2),
		syntheticBackupLine(301, 300, 302, 3, 11, -4500, kindCharge, ""),
		syntheticBackupLine(302, 300, 0, 5, 11, 4500, 0, ""),
		syntheticBackupHeader(300, 3),
		syntheticBackupLine(401, 400, 402, 3, 11, 1000, kindCredit, ""),
		syntheticBackupLine(402, 400, 0, 5, 11, -1000, 0, ""),
		syntheticBackupHeader(400, 4),
		syntheticBackupLine(501, 500, 502, 6, 0, -100000, kindJournal, ""),
		syntheticBackupLine(502, 500, 0, 1, 0, 100000, 0, ""),
		syntheticBackupHeader(500, 5),
		syntheticBackupLine(601, 600, 602, 1, 0, -20000, kindTransfer, ""),
		syntheticBackupLine(602, 600, 0, 2, 0, 20000, 0, ""),
		syntheticBackupHeader(600, 6),
		syntheticBackupLine(701, 700, 702, 1, 11, -2000, kindCheck, "1002"),
		syntheticBackupLine(702, 700, 0, 7, 11, 2000, 0, ""),
		syntheticBackupHeader(700, 7),
	)
	sourceHash := fmt.Sprintf("%x", sha256.Sum256(data))

	backupPath := base + "/run/" + run.ID + "/backup"
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	if err := form.WriteField("fencing_token", strconv.Itoa(run.FencingToken)); err != nil {
		t.Fatal(err)
	}
	part, err := form.CreateFormFile("file", "history.qbb")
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
	handlers := e.service.QuickBooksHandlers()
	if found, err := jobs.RunOne(context.Background(), e.app, handlers[1]); err != nil || !found {
		t.Fatalf("inspect backup: found = %v, err = %v", found, err)
	}
	var inspected struct {
		Inspection *ledger.QuickBooksJobView `json:"inspection"`
	}
	e.json(http.MethodGet, backupPath, "", e.ownerTok, http.StatusOK, &inspected)
	var report struct {
		History struct{ Transactions, Lines, Unreadable int } `json:"history"`
	}
	decodeInto(t, inspected.Inspection.Result, &report)
	if report.History.Transactions != 7 || report.History.Lines != 14 || report.History.Unreadable != 0 {
		t.Fatalf("staged history: %+v", report.History)
	}

	historyPath := backupPath + "/" + inspection.ID + "/history"
	historyReq := func() ledger.QuickBooksBackupHistoryRequest {
		return ledger.QuickBooksBackupHistoryRequest{Fence: run.FencingToken, SourceHash: sourceHash}
	}
	preview := func() ledger.QuickBooksBackupHistoryPlan {
		t.Helper()
		raw, _ := json.Marshal(historyReq())
		var plan ledger.QuickBooksBackupHistoryPlan
		e.json(http.MethodPost, historyPath+"/preview", string(raw), e.ownerTok, http.StatusOK, &plan)
		return plan
	}
	commit := func(plan ledger.QuickBooksBackupHistoryPlan, acceptMissing bool, want int) ledger.QuickBooksJobView {
		t.Helper()
		req := historyReq()
		req.Approval, req.Destination, req.AcceptMissingAccounts = plan.Approval, plan.Destination, acceptMissing
		raw, _ := json.Marshal(req)
		var job ledger.QuickBooksJobView
		if want != http.StatusAccepted {
			e.do(http.MethodPost, historyPath+"/commit", string(raw), e.ownerTok, want)
			return job
		}
		e.json(http.MethodPost, historyPath+"/commit", string(raw), e.ownerTok, want, &job)
		return job
	}
	// Backup imports start only from an approved preview.
	e.do(http.MethodPost, base+"/general-ledger/jobs", fmt.Sprintf(`{"backup_job_id":%q}`, inspection.ID), e.ownerTok, http.StatusBadRequest)
	commit(ledger.QuickBooksBackupHistoryPlan{}, false, http.StatusBadRequest)
	// Before the chart is restored nothing can be imported: every
	// transaction is listed with the accounts it needs.
	if plan := preview(); plan.Approval != "" || plan.Result.Backup == nil || plan.Result.Backup.UnresolvedTotal != 7 {
		t.Fatalf("preview before restore: %+v", plan)
	}

	// Restore every account but "QB Not Restored", then both names. The
	// company already has Sales, so the restore reuses it.
	chartPath := backupPath + "/" + inspection.ID + "/chart"
	chartReq := ledger.QuickBooksBackupChartRequest{Fence: run.FencingToken, SourceHash: sourceHash, SelectedIDs: []uint32{1, 2, 3, 4, 5, 6}}
	callJSON := func(path string, in any, out any) {
		t.Helper()
		raw, err := json.Marshal(in)
		if err != nil {
			t.Fatal(err)
		}
		e.json(http.MethodPost, path, string(raw), e.ownerTok, http.StatusOK, out)
	}
	var chartPlan ledger.QuickBooksBackupChartPlan
	callJSON(chartPath+"/preview", chartReq, &chartPlan)
	if chartPlan.Approval == "" {
		t.Fatalf("chart preview: %+v", chartPlan)
	}
	chartReq.Approval, chartReq.Destination = chartPlan.Approval, chartPlan.Destination
	var chartSummary json.RawMessage
	callJSON(chartPath+"/commit", chartReq, &chartSummary)

	// Reused accounts have a durable link, even if the original path changes.
	sales, err := e.app.FindFirstRecordByFilter("accounts", "company = {:c} && name = 'Sales'", dbx.Params{"c": e.company.Id})
	if err != nil {
		t.Fatal(err)
	}
	sales.Set("name", "Renamed Sales")
	if err := e.app.Save(sales); err != nil {
		t.Fatal(err)
	}

	directoryPath := backupPath + "/" + inspection.ID + "/directory"
	dirReq := ledger.QuickBooksBackupDirectoryRequest{
		Fence: run.FencingToken, SourceHash: sourceHash, CreateAsActive: true,
		Selected: []ledger.QuickBooksBackupDirectoryKey{{Role: "vendor", ID: 11}, {Role: "customer", ID: 12}},
	}
	var dirPlan ledger.QuickBooksBackupDirectoryPlan
	callJSON(directoryPath+"/preview", dirReq, &dirPlan)
	if dirPlan.Approval == "" {
		t.Fatalf("directory preview: %+v", dirPlan)
	}
	dirReq.Approval, dirReq.Destination = dirPlan.Approval, dirPlan.Destination
	var dirResult json.RawMessage
	callJSON(directoryPath+"/commit", dirReq, &dirResult)

	contactID := func(name string) string {
		t.Helper()
		rec, err := e.app.FindFirstRecordByFilter("contacts", "company = {:c} && display_name = {:n}", dbx.Params{"c": e.company.Id, "n": name})
		if err != nil {
			t.Fatalf("contact %s: %v", name, err)
		}
		return rec.Id
	}
	vendorID, customerID := contactID("Paper Vendor"), contactID("Retail Customer")
	account := func(name string) *core.Record {
		t.Helper()
		rec, err := e.app.FindFirstRecordByFilter("accounts", "company = {:c} && name = {:name} && deleted_at = ''", dbx.Params{"c": e.company.Id, "name": name})
		if err != nil {
			t.Fatalf("account %s: %v", name, err)
		}
		return rec
	}

	plan := preview()
	if plan.Approval == "" || plan.Destination == "" || plan.Result.Summary.Transactions != 6 || len(plan.Result.PreviewRows) != 6 ||
		plan.Result.PreviewRows[0].Trans != "1" || len(plan.Types) != 6 || plan.Result.Backup.UnresolvedTotal != 1 ||
		plan.Result.Backup.UnresolvedByReason[ledger.QuickBooksBackupUnresolvedAccountsGap] != 1 ||
		countJournalRows(t, e.app, "journal_entries", e.company.Id) != 0 {
		t.Fatalf("history preview: %+v", plan)
	}
	commit(plan, false, http.StatusBadRequest)
	stale := plan
	stale.Approval = "0" + plan.Approval[1:]
	if stale.Approval == plan.Approval {
		stale.Approval = "1" + plan.Approval[1:]
	}
	commit(stale, true, http.StatusConflict)
	queued := commit(preview(), true, http.StatusAccepted)
	if found, err := jobs.RunOne(context.Background(), e.app, handlers[0]); err != nil || !found {
		t.Fatalf("replay backup: found = %v, err = %v", found, err)
	}
	var done ledger.QuickBooksJobView
	e.json(http.MethodGet, base+"/general-ledger/jobs/"+queued.ID, "", e.ownerTok, http.StatusOK, &done)
	var result ledger.QuickBooksReplayResult
	decodeInto(t, done.Result, &result)
	if done.Status != ledger.JobStatusCompleted || result.Summary.Committed != 6 || result.Summary.DocumentsCreated != 4 ||
		len(result.Errors) != 0 || result.Backup == nil || result.Backup.UnresolvedTotal != 1 || result.Backup.UnlinkedNames != 0 {
		t.Fatalf("replay result: status %s, %+v, backup %+v", done.Status, result, result.Backup)
	}
	if missing := result.Backup.Unresolved[0]; missing.Trans != "7" || missing.Type != "Check" || missing.Num != "1002" ||
		missing.Name != "Paper Vendor" || missing.AmountCents != 2000 || missing.Reason != ledger.QuickBooksBackupUnresolvedAccountsGap ||
		len(missing.Accounts) != 1 || missing.Accounts[0] != "QB Not Restored" {
		t.Fatalf("unresolved transaction: %+v", missing)
	}

	one := func(collection string) *core.Record {
		t.Helper()
		records, err := e.app.FindRecordsByFilter(collection, "company = {:c}", "", 0, 0, dbx.Params{"c": e.company.Id})
		if err != nil || len(records) != 1 {
			t.Fatalf("%s: %d records, %v", collection, len(records), err)
		}
		if records[0].GetString("journal_entry") == "" {
			t.Fatalf("%s is not linked to its journal entry", collection)
		}
		return records[0]
	}
	check := one("cheques")
	if check.GetString("bank_account") != account("QB Checking").Id || check.GetString("payee_contact") != vendorID ||
		check.GetString("cheque_no") != "1001" || check.GetInt("amount_cents") != 15000 {
		t.Fatalf("check: %+v", check.FieldsData())
	}
	deposit := one("deposits")
	depositLine, err := e.app.FindFirstRecordByFilter("deposit_lines", "deposit = {:d}", dbx.Params{"d": deposit.Id})
	if err != nil || deposit.GetInt("amount_cents") != 30000 || depositLine.GetString("contact") != customerID ||
		depositLine.GetString("account") != sales.Id {
		t.Fatalf("deposit: %+v %v", deposit.FieldsData(), err)
	}
	expense := one("expenses")
	if expense.GetString("payment_account") != account("QB Visa").Id || expense.GetString("payee_contact") != vendorID ||
		expense.GetString("payee_name") != "Paper Vendor" || expense.GetInt("amount_cents") != 4500 || expense.GetString("status") != "posted" {
		t.Fatalf("expense: %+v", expense.FieldsData())
	}
	transfer := one("transfers")
	if transfer.GetString("from_account") != account("QB Checking").Id || transfer.GetString("to_account") != account("QB Savings").Id ||
		transfer.GetInt("from_amount_cents") != 20000 || transfer.GetString("status") != "posted" {
		t.Fatalf("transfer: %+v", transfer.FieldsData())
	}
	if n := countJournalRows(t, e.app, "journal_entries", e.company.Id); n != 6 {
		t.Fatalf("journal entries: %d, want 6", n)
	}
	// Checking: -150 + 300 + 1,000 - 200; the card credit and the journal stay
	// journal entries.
	balance := func(name string) int {
		t.Helper()
		var cents int
		err := e.app.DB().NewQuery(`SELECT COALESCE(SUM(debit_cents - credit_cents), 0) FROM journal_lines WHERE company = {:c} AND account = {:a}`).
			Bind(dbx.Params{"c": e.company.Id, "a": account(name).Id}).Row(&cents)
		if err != nil {
			t.Fatal(err)
		}
		return cents
	}
	for name, want := range map[string]int{"QB Checking": 95000, "QB Savings": 20000, "QB Visa": -3500, "Renamed Sales": -30000, "QB Supplies": 18500, "QB Equity": -100000} {
		if got := balance(name); got != want {
			t.Errorf("account %s balance %d, want %d", name, got, want)
		}
	}

	// Once imported, the preview counts every transaction as posted and
	// offers nothing to approve.
	if again := preview(); again.Approval != "" || again.Result.Summary.SkippedDuplicate != 6 {
		t.Fatalf("preview after import: %+v", again.Result.Summary)
	}

	// Once the inspection is dismissed its history is gone.
	e.do(http.MethodDelete, backupPath+"/"+inspection.ID, "", e.ownerTok, http.StatusNoContent)
	commit(plan, true, http.StatusBadRequest)
}

// syntheticBackupLine is a split dated 2024-01-01. A head split (id = group +
// 1) with a kind carries the document kind, and a reference is its Num.
func syntheticBackupLine(id, group, next uint32, account, party uint16, cents int64, kind uint16, reference string) []byte {
	payload := binary.LittleEndian.AppendUint32([]byte{0, 1, 0}, group)
	payload = append(payload, 2, 0, 1, 1, 0xe8, 7, 4, 0)
	payload = binary.LittleEndian.AppendUint16(payload, account)
	if party != 0 {
		payload = append(payload, 6, 0)
		payload = binary.LittleEndian.AppendUint16(payload, party)
	}
	flag := byte(0)
	if cents < 0 {
		flag, cents = 2, -cents
	}
	payload = append(payload, 7, 0, flag, byte(cents%100))
	payload = binary.LittleEndian.AppendUint32(payload, uint32(cents/100))
	if reference != "" {
		payload = append(payload, 8, 0)
		payload = append(payload, reference...)
		payload = append(payload, 0)
	}
	if next != 0 {
		payload = append(payload, 9, 0)
		payload = binary.LittleEndian.AppendUint32(payload, next)
	}
	if kind != 0 {
		payload = append(payload, 0x13, 0)
		payload = binary.LittleEndian.AppendUint16(payload, kind)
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

// syntheticBackupHeader is the document header carrying a group's Journal
// transaction number.
func syntheticBackupHeader(group, number uint32) []byte {
	payload := make([]byte, 27)
	binary.LittleEndian.PutUint32(payload[3:], number)
	binary.LittleEndian.PutUint16(payload[7:], 1)
	binary.LittleEndian.PutUint16(payload[13:], 2)
	binary.LittleEndian.PutUint16(payload[19:], 3)
	binary.LittleEndian.PutUint32(payload[21:], 2024<<16|1<<8|1)
	payload[25], payload[26] = 0xff, 0xff
	frame := make([]byte, 11+len(payload))
	frame[0], frame[1], frame[2] = byte(len(frame)-1), 0x08, 0x80
	binary.LittleEndian.PutUint32(frame[3:], group)
	for i, value := range payload {
		frame[11+i] = value ^ (0x80 | byte(i&0x7f))
	}
	return frame
}
