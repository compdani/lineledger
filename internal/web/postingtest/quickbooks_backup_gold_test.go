package postingtest

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"runtime"
	"runtime/debug"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/compdani/lineledger/internal/admin"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/jobs"
	"github.com/compdani/lineledger/internal/ledger"
	"github.com/compdani/lineledger/internal/web"
	"github.com/xuri/excelize/v2"
)

// TestQuickBooksBackupGoldImport restores a private backup's whole chart and
// directory, imports its transactions, and compares every account's balance
// with the totals of QuickBooks' own Journal report for the same company. It
// runs only when both paths are supplied, so no private data is needed in the
// repository:
//
//	QBB_GOLD=/path/company.qbb QBB_GOLD_JOURNAL=/path/Journal.xlsx \
//	  go test ./internal/web/postingtest -run TestQuickBooksBackupGoldImport -v
func TestQuickBooksBackupGoldImport(t *testing.T) {
	qbbPath, journalPath := os.Getenv("QBB_GOLD"), os.Getenv("QBB_GOLD_JOURNAL")
	// QBB_GOLD_MODE=opening_balance creates the open items instead of
	// importing the transactions.
	mode := ledger.QuickBooksModeFullHistory
	if os.Getenv("QBB_GOLD_MODE") == string(ledger.QuickBooksModeOpeningBalance) {
		mode = ledger.QuickBooksModeOpeningBalance
	}
	if qbbPath == "" {
		t.Skip("set QBB_GOLD (and QBB_GOLD_JOURNAL to compare) to import a private backup")
	}
	data, err := os.ReadFile(qbbPath)
	if err != nil {
		t.Fatal(err)
	}
	var (
		reportTotals map[string]int64
		byTrans      map[string]map[string]int64
	)
	if journalPath != "" {
		reportTotals, byTrans = readGoldJournalTotals(t, journalPath)
	}
	reportTxns := len(byTrans)

	e := newParityEnv(t)
	web.RegisterQuickBooksJobs(e.router, e.policy, e.service)
	if os.Getenv("QBB_GOLD_WIPE") != "" {
		admin.RegisterRoutes(e.router, admin.New(e.app, e.policy, admin.Settings{}))
	}
	if e.mux, err = e.router.BuildMux(); err != nil {
		t.Fatal(err)
	}
	// A company set up to import from QuickBooks, so it starts from the same
	// chart a real import does rather than the parity company's.
	recordCompanyStepUp(t, e.app, e.ownerTok)
	var newCompany struct {
		ID string `json:"id"`
	}
	e.json(http.MethodPost, "/api/lineledger/companies",
		`{"name":"Backup Import Co","region":"WA","start_mode":"import","import_mode":"`+string(mode)+`"}`, e.ownerTok, http.StatusCreated, &newCompany)
	if e.company, err = e.app.FindRecordById("companies", newCompany.ID); err != nil {
		t.Fatal(err)
	}
	base := e.base(e.company.GetString("slug")) + "/import-from-quickbooks"
	var run ledger.QuickBooksMigrationRun
	e.json(http.MethodGet, base+"/run?mode="+string(mode), "", e.ownerTok, http.StatusOK, &run)
	sourceHash := fmt.Sprintf("%x", sha256.Sum256(data))
	// QBB_GOLD_CHART_ONLY=1 uses only the backup's accounts.
	if os.Getenv("QBB_GOLD_CHART_ONLY") == "1" {
		e.json(http.MethodPatch, base+"/run/setup", `{"backup_chart_only":true}`, e.ownerTok, http.StatusOK, &run)
	}

	backupPath := base + "/run/" + run.ID + "/backup"
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	_ = form.WriteField("fencing_token", strconv.Itoa(run.FencingToken))
	part, err := form.CreateFormFile("file", "company.qbb")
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
	runAll := func(handler int) {
		t.Helper()
		for {
			found, err := jobs.RunOne(context.Background(), e.app, handlers[handler])
			if err != nil {
				t.Fatal(err)
			}
			if !found {
				return
			}
		}
	}
	runAll(1)
	var inspected struct {
		Inspection *ledger.QuickBooksJobView `json:"inspection"`
	}
	e.json(http.MethodGet, backupPath, "", e.ownerTok, http.StatusOK, &inspected)
	var report struct {
		History struct{ Transactions, Lines, Unreadable int } `json:"history"`
	}
	decodeInto(t, inspected.Inspection.Result, &report)
	t.Logf("staged history: %+v; Journal report: %d transactions", report.History, reportTxns)

	callJSON := func(path string, in any, out any) {
		t.Helper()
		raw, err := json.Marshal(in)
		if err != nil {
			t.Fatal(err)
		}
		e.json(http.MethodPost, path, string(raw), e.ownerTok, http.StatusOK, out)
	}

	// The whole chart.
	chartPath := backupPath + "/" + inspection.ID + "/chart"
	var chart ledger.QuickBooksBackupChartReview
	e.json(http.MethodGet, chartPath, "", e.ownerTok, http.StatusOK, &chart)
	chartReq := ledger.QuickBooksBackupChartRequest{Fence: run.FencingToken, SourceHash: sourceHash}
	excluded := map[string]int{}
	for _, row := range chart.Rows {
		if row.Exclusion != "" {
			t.Logf("excluded account %d %q %q type code %d: %s", row.ID, row.Number, row.Path, row.TypeCode, row.Exclusion)
			excluded[row.Exclusion]++
			continue
		}
		chartReq.SelectedIDs = append(chartReq.SelectedIDs, row.ID)
	}
	var chartPlan ledger.QuickBooksBackupChartPlan
	callJSON(chartPath+"/preview", chartReq, &chartPlan)
	if chartPlan.Approval == "" {
		for _, diag := range chartPlan.Result.Errors {
			if i := diag.Row - 1; i >= 0 && i < len(chart.Rows) {
				row := chart.Rows[i]
				t.Logf("row %d is backup account %d %q %q %s", diag.Row, row.ID, row.Number, row.Path, row.NativeType)
				var existing []struct {
					Code    string `db:"code"`
					Name    string `db:"name"`
					Subtype string `db:"subtype"`
					Parent  string `db:"parent"`
				}
				_ = e.app.DB().NewQuery(`SELECT code, name, subtype, COALESCE(parent, '') AS parent FROM accounts WHERE company = {:c} AND (lower(code) = lower({:code}) OR lower(name) = lower({:name}))`).
					Bind(dbx.Params{"c": e.company.Id, "code": row.Number, "name": row.Name}).All(&existing)
				t.Logf("existing accounts with that code or name: %+v", existing)
			}
		}
		t.Fatalf("chart preview has no approval: %+v, errors %+v", chartPlan.Result.Summary, chartPlan.Result.Errors)
	}
	chartReq.Approval, chartReq.Destination = chartPlan.Approval, chartPlan.Destination
	var chartSummary json.RawMessage
	callJSON(chartPath+"/commit", chartReq, &chartSummary)
	t.Logf("chart: %d rows, %d selected, excluded %v, summary %s", len(chart.Rows), len(chartReq.SelectedIDs), excluded, chartSummary)
	for _, starter := range chartPlan.Result.Starter {
		t.Logf("starting account %s %q: %s %s %s %q", starter.Code, starter.Name, starter.Action, starter.Reason, starter.NewCode, starter.NewName)
	}

	// The whole directory, in batches the restore accepts.
	directoryPath := backupPath + "/" + inspection.ID + "/directory"
	var directory ledger.QuickBooksBackupDirectoryReview
	e.json(http.MethodGet, directoryPath, "", e.ownerTok, http.StatusOK, &directory)
	actions := map[string]int{}
	var keys []ledger.QuickBooksBackupDirectoryKey
	for _, row := range directory.Rows {
		actions[row.Action]++
		keys = append(keys, row.QuickBooksBackupDirectoryKey)
	}
	created, matched := 0, 0
	for start := 0; start < len(keys); start += directory.SelectionLimit {
		end := min(start+directory.SelectionLimit, len(keys))
		dirReq := ledger.QuickBooksBackupDirectoryRequest{Fence: run.FencingToken, SourceHash: sourceHash, CreateAsActive: true, Selected: keys[start:end]}
		var dirPlan ledger.QuickBooksBackupDirectoryPlan
		callJSON(directoryPath+"/preview", dirReq, &dirPlan)
		if dirPlan.Approval == "" {
			t.Fatalf("directory preview %d-%d has no approval", start, end)
		}
		dirReq.Approval, dirReq.Destination = dirPlan.Approval, dirPlan.Destination
		var dirResult ledger.QuickBooksBackupDirectoryPlan
		callJSON(directoryPath+"/commit", dirReq, &dirResult)
		created += dirResult.Created
		matched += dirResult.Matched
	}
	t.Logf("directory: %d rows (truncated %v), actions %v, created %d, matched %d", len(directory.Rows), directory.Truncated, actions, created, matched)

	if mode == ledger.QuickBooksModeOpeningBalance {
		goldOpenItems(t, e, backupPath+"/"+inspection.ID, ledger.QuickBooksBackupOpenItemsRequest{Fence: run.FencingToken, SourceHash: sourceHash})
		return
	}

	// Preview, approve and import the transactions.
	historyPath := backupPath + "/" + inspection.ID + "/history"
	var plan ledger.QuickBooksBackupHistoryPlan
	callJSON(historyPath+"/preview", ledger.QuickBooksBackupHistoryRequest{Fence: run.FencingToken, SourceHash: sourceHash}, &plan)
	t.Logf("preview: %d transactions, %d errors, types %+v", plan.Result.Summary.Transactions, len(plan.Result.Errors), plan.Types)
	if plan.Result.Backup != nil {
		t.Logf("preview: unresolved %d, nonposting %d, unlinked names %d", plan.Result.Backup.UnresolvedTotal, plan.Result.Backup.Nonposting, plan.Result.Backup.UnlinkedNames)
	}
	for i, msg := range plan.Result.Errors {
		if i == 20 {
			break
		}
		t.Logf("preview error: %+v", msg)
	}
	if plan.Approval == "" {
		t.Fatal("history preview has no approval")
	}
	raw, _ := json.Marshal(ledger.QuickBooksBackupHistoryRequest{Fence: run.FencingToken, SourceHash: sourceHash, Approval: plan.Approval, Destination: plan.Destination, AcceptMissingAccounts: true})
	var queued ledger.QuickBooksJobView
	e.json(http.MethodPost, historyPath+"/commit", string(raw), e.ownerTok, http.StatusAccepted, &queued)
	runAll(0)
	var done ledger.QuickBooksJobView
	e.json(http.MethodGet, base+"/general-ledger/jobs/"+queued.ID, "", e.ownerTok, http.StatusOK, &done)
	var result ledger.QuickBooksReplayResult
	decodeInto(t, done.Result, &result)
	t.Logf("import: status %s, committed %d, documents %d, skipped duplicate %d, skipped zero %d, errors %d",
		done.Status, result.Summary.Committed, result.Summary.DocumentsCreated, result.Summary.SkippedDuplicate, result.Summary.SkippedZero, len(result.Errors))
	if os.Getenv("QBB_GOLD_WIPE") != "" {
		goldMeasureWipe(t, e, os.Getenv("QBB_GOLD_WIPE") == "purge")
		return
	}
	for i, msg := range result.Errors {
		if i == 20 {
			break
		}
		t.Logf("import error: %+v", msg)
	}
	if result.Backup != nil {
		for _, missing := range result.Backup.Unresolved {
			t.Logf("unresolved: Trans #%s %s %s %s %q %d cents (%s) %v",
				missing.Trans, missing.Date, missing.Type, missing.Num, missing.Name, missing.AmountCents, missing.Reason, missing.Accounts)
		}
	}
	for _, collection := range []string{"journal_entries", "cheques", "deposits", "expenses", "transfers", "invoices", "bills", "payments_received", "bill_payments", "sales_receipts", "credit_notes", "vendor_credits"} {
		var n int
		if err := e.app.DB().NewQuery("SELECT COUNT(*) FROM " + collection + " WHERE company = {:c}").Bind(dbx.Params{"c": e.company.Id}).Row(&n); err == nil {
			t.Logf("%s: %d", collection, n)
		}
	}

	if journalPath == "" {
		// Without a report, list each account's balance so it can be read
		// against the QuickBooks trial balance by hand.
		var rows []struct {
			Code  string `db:"code"`
			Name  string `db:"name"`
			Type  string `db:"type"`
			Cents int64  `db:"cents"`
			Cache int64  `db:"cache"`
			Side  string `db:"side"`
		}
		if err := e.app.DB().NewQuery(`SELECT a.code AS code, a.name AS name, a.type AS type, a.balance_cents AS cache, a.normal_balance AS side, SUM(jl.debit_cents - jl.credit_cents) AS cents
			FROM journal_lines jl JOIN accounts a ON a.id = jl.account WHERE jl.company = {:c} GROUP BY jl.account ORDER BY a.code`).
			Bind(dbx.Params{"c": e.company.Id}).All(&rows); err != nil {
			t.Fatal(err)
		}
		for _, r := range rows {
			t.Logf("balance %s %q (%s, %s normal): %s, shown %s", r.Code, r.Name, r.Type, r.Side, goldMoney(r.Cents), goldMoney(r.Cache))
		}
		var years []struct {
			Year   string `db:"year"`
			Income int64  `db:"income"`
			Cash   int64  `db:"cash"`
		}
		if err := e.app.DB().NewQuery(`SELECT substr(jl.entry_date, 1, 4) AS year,
			SUM(CASE WHEN a.type IN ('income','expense') THEN jl.credit_cents - jl.debit_cents ELSE 0 END) AS income,
			SUM(CASE WHEN a.subtype = 'bank' THEN jl.debit_cents - jl.credit_cents ELSE 0 END) AS cash
			FROM journal_lines jl JOIN accounts a ON a.id = jl.account WHERE jl.company = {:c} GROUP BY year ORDER BY year`).
			Bind(dbx.Params{"c": e.company.Id}).All(&years); err != nil {
			t.Fatal(err)
		}
		for _, y := range years {
			t.Logf("year %s: net income %s, bank change %s", y.Year, goldMoney(y.Income), goldMoney(y.Cash))
		}
		t.Log("no Journal report: the import was not compared")
		return
	}
	// Trial balance: every backup account's balance against the report, less
	// the transactions listed for manual entry.
	expected := maps.Clone(reportTotals)
	if result.Backup != nil {
		if len(result.Backup.Unresolved) != result.Backup.UnresolvedTotal {
			t.Fatalf("unresolved list is truncated: %d of %d", len(result.Backup.Unresolved), result.Backup.UnresolvedTotal)
		}
		for _, missing := range result.Backup.Unresolved {
			lines, ok := byTrans[missing.Trans]
			if !ok {
				t.Fatalf("unresolved Trans #%s is not in the Journal report", missing.Trans)
			}
			for key, cents := range lines {
				expected[key] -= cents
			}
		}
	}
	var links []struct {
		SourceID uint32 `db:"source_id"`
		RecordID string `db:"resource_id"`
	}
	if err := e.app.DB().NewQuery(`SELECT json_extract(payload, '$.quickbooks_backup.id') AS source_id, resource_id FROM ll_audit_rows
		WHERE company = {:c} AND action = 'account.created' AND json_extract(payload, '$.quickbooks_backup.sha256') = {:h}`).
		Bind(dbx.Params{"c": e.company.Id, "h": sourceHash}).All(&links); err != nil {
		t.Fatal(err)
	}
	recordKey := map[string]string{}
	for _, link := range links {
		for _, row := range chart.Rows {
			if row.ID == link.SourceID {
				key := row.Number
				if key == "" {
					key = strings.ToLower(row.Name)
				}
				recordKey[link.RecordID] = key
			}
		}
	}
	linked := map[uint32]bool{}
	for _, link := range links {
		linked[link.SourceID] = true
	}
	// Accounts the restore reused instead of creating are matched by name.
	reusedKey := map[string]string{}
	for _, row := range chart.Rows {
		if !linked[row.ID] {
			key := row.Number
			if key == "" {
				key = strings.ToLower(row.Name)
			}
			reusedKey[strings.ToLower(row.Name)] = key
		}
	}
	var balances []struct {
		Account string `db:"account"`
		Name    string `db:"name"`
		Cents   int64  `db:"cents"`
	}
	if err := e.app.DB().NewQuery(`SELECT jl.account AS account, a.name AS name, SUM(jl.debit_cents - jl.credit_cents) AS cents
		FROM journal_lines jl JOIN accounts a ON a.id = jl.account WHERE jl.company = {:c} GROUP BY jl.account`).
		Bind(dbx.Params{"c": e.company.Id}).All(&balances); err != nil {
		t.Fatal(err)
	}
	app := map[string]int64{}
	var debits, credits int64
	for _, b := range balances {
		key, ok := recordKey[b.Account]
		if !ok {
			if key, ok = reusedKey[strings.ToLower(b.Name)]; !ok {
				key = "app:" + strings.ToLower(b.Name)
			}
		}
		app[key] += b.Cents
		if b.Cents > 0 {
			debits += b.Cents
		} else {
			credits -= b.Cents
		}
	}
	keys2 := map[string]bool{}
	for k := range app {
		keys2[k] = true
	}
	for k := range expected {
		keys2[k] = true
	}
	sorted := make([]string, 0, len(keys2))
	for k := range keys2 {
		sorted = append(sorted, k)
	}
	sort.Strings(sorted)
	var matchedAccounts, wrong int
	for _, k := range sorted {
		if app[k] == expected[k] {
			if app[k] != 0 {
				matchedAccounts++
			}
			continue
		}
		wrong++
		t.Logf("account %s: app %s, report less manual entries %s, difference %s", k, goldMoney(app[k]), goldMoney(expected[k]), goldMoney(app[k]-expected[k]))
	}
	t.Logf("trial balance: %d accounts match, %d differ; app debits %s credits %s", matchedAccounts, wrong, goldMoney(debits), goldMoney(credits))
	for k, cents := range reportTotals {
		if app[k] != cents {
			t.Logf("before manual entry, account %s differs from the full report by %s", k, goldMoney(app[k]-cents))
		}
	}
	if wrong != 0 {
		t.Errorf("%d accounts differ from the Journal report", wrong)
	}
}

// readGoldJournalTotals sums the Journal report per account, keyed like the
// backup: the account number, or the lower-case name when it has none.
func readGoldJournalTotals(t *testing.T, path string) (map[string]int64, map[string]map[string]int64) {
	t.Helper()
	book, err := excelize.OpenFile(path)
	if err != nil {
		t.Fatal(err)
	}
	defer book.Close()
	rows, err := book.GetRows(book.GetSheetName(0), excelize.Options{RawCellValue: true})
	if err != nil {
		t.Fatal(err)
	}
	header := -1
	col := map[string]int{}
	for i, row := range rows {
		for _, cell := range row {
			if strings.TrimSpace(cell) == "Trans #" {
				header = i
				for k, name := range row {
					col[strings.TrimSpace(name)] = k
				}
			}
		}
		if header >= 0 {
			break
		}
	}
	if header < 0 {
		t.Fatal("Journal report has no Trans # header")
	}
	cell := func(row []string, name string) string {
		if i, ok := col[name]; ok && i < len(row) {
			return strings.TrimSpace(row[i])
		}
		return ""
	}
	cents := func(raw string) int64 {
		if raw == "" {
			return 0
		}
		value, err := strconv.ParseFloat(strings.ReplaceAll(raw, ",", ""), 64)
		if err != nil {
			t.Fatalf("unrecognized amount %q", raw)
		}
		return int64(math.Round(value * 100))
	}
	totals := map[string]int64{}
	byTrans := map[string]map[string]int64{}
	var current map[string]int64
	for _, row := range rows[header+1:] {
		if number := cell(row, "Trans #"); number != "" {
			current = map[string]int64{}
			byTrans[number] = current
		}
		account := cell(row, "Account")
		if current == nil || account == "" {
			continue
		}
		key := strings.ToLower(account)
		if number, _, ok := strings.Cut(account, " — "); ok {
			key = strings.TrimSpace(number)
		}
		net := cents(cell(row, "Debit")) - cents(cell(row, "Credit"))
		totals[key] += net
		current[key] += net
	}
	return totals, byTrans
}

func goldMoney(cents int64) string {
	sign := ""
	if cents < 0 {
		sign, cents = "-", -cents
	}
	return fmt.Sprintf("%s%d.%02d", sign, cents/100, cents%100)
}

// goldOpenItems creates both sides' open items and checks that A/R and A/P
// then hold the backup's open totals, less the items left out.
func goldOpenItems(t *testing.T, e *parityEnv, jobPath string, req ledger.QuickBooksBackupOpenItemsRequest) {
	t.Helper()
	balance := map[string]int64{}
	for _, side := range []string{ledger.QuickBooksBackupOpenReceivables, ledger.QuickBooksBackupOpenPayables} {
		raw, _ := json.Marshal(req)
		var plan ledger.QuickBooksBackupOpenItemsPlan
		e.json(http.MethodPost, jobPath+"/open/"+side+"/preview", string(raw), e.ownerTok, http.StatusOK, &plan)
		t.Logf("%s preview: ready %+v, imported %d, left out %d, errors %d", side, plan.Ready, plan.Imported, plan.Unresolved, len(plan.Errors))
		var expected int64
		for _, item := range plan.Items {
			cents := item.AmountCents
			if item.Kind == "credit_memo" || item.Kind == "vendor_credit" {
				cents = -cents
			}
			if item.Status == ledger.QuickBooksBackupOpenUnresolved {
				t.Logf("left out: %s %s %q %s %d cents (%s)", item.Kind, item.Reference, item.Name, item.Date, item.AmountCents, item.Reason)
				continue
			}
			expected += cents
		}
		for i, diag := range plan.Errors {
			if i == 20 {
				break
			}
			t.Logf("%s error: %s", side, diag.Message)
		}
		if plan.Approval == "" {
			t.Logf("%s: nothing to create", side)
			balance[side] = expected
			continue
		}
		commit := req
		commit.Approval, commit.Destination = plan.Approval, plan.Destination
		raw, _ = json.Marshal(commit)
		var done ledger.QuickBooksBackupOpenItemsPlan
		e.json(http.MethodPost, jobPath+"/open/"+side+"/commit", string(raw), e.ownerTok, http.StatusOK, &done)
		t.Logf("%s commit: created %d", side, done.Created)
		balance[side] = expected
	}
	var ar, ap int64
	if err := e.app.DB().NewQuery(`SELECT
			COALESCE(SUM(CASE WHEN a.subtype = 'accounts_receivable' THEN jl.debit_cents - jl.credit_cents END), 0),
			COALESCE(SUM(CASE WHEN a.subtype = 'accounts_payable' THEN jl.credit_cents - jl.debit_cents END), 0)
		FROM journal_lines jl JOIN accounts a ON a.id = jl.account WHERE jl.company = {:c}`).
		Bind(dbx.Params{"c": e.company.Id}).Row(&ar, &ap); err != nil {
		t.Fatal(err)
	}
	t.Logf("A/R %s (backup items %s), A/P %s (backup items %s)", goldMoney(ar), goldMoney(balance[ledger.QuickBooksBackupOpenReceivables]),
		goldMoney(ap), goldMoney(balance[ledger.QuickBooksBackupOpenPayables]))
	if ar != balance[ledger.QuickBooksBackupOpenReceivables] || ap != balance[ledger.QuickBooksBackupOpenPayables] {
		t.Error("A/R or A/P differs from the backup's open items")
	}
}

// goldMeasureWipe (QBB_GOLD_WIPE=1) wipes, then permanently deletes, the
// imported company while sampling memory, to tell a leak from peak use: after
// each operation and a GC the heap should fall back to its baseline.
// QBB_GOLD_WIPE=purge deletes the imported company permanently without a wipe.
func goldMeasureWipe(t *testing.T, e *parityEnv, purgeOnly bool) {
	t.Helper()
	owner, err := e.app.FindAuthRecordByToken(e.ownerTok)
	if err != nil {
		t.Fatal(err)
	}
	owner.Set("site_admin", true)
	if err := e.app.Save(owner); err != nil {
		t.Fatal(err)
	}
	if err := auth.RecordStaffPasswordConfirmed(e.app, owner, e.ownerTok); err != nil {
		t.Fatal(err)
	}
	heap := func() (inuse, sys uint64) {
		runtime.GC()
		debug.FreeOSMemory()
		var m runtime.MemStats
		runtime.ReadMemStats(&m)
		return m.HeapInuse, m.Sys
	}
	rss := func() string {
		out, _ := exec.Command("ps", "-o", "rss=", "-p", strconv.Itoa(os.Getpid())).Output()
		return strings.TrimSpace(string(out)) + " KB"
	}
	measure := func(label, path, body string) {
		before, sysBefore := heap()
		t.Logf("%s: before heap %d MB, sys %d MB, rss %s", label, before>>20, sysBefore>>20, rss())
		stop := make(chan struct{})
		peak := make(chan uint64)
		go func() {
			var top uint64
			ticker := time.NewTicker(20 * time.Millisecond)
			defer ticker.Stop()
			for {
				var m runtime.MemStats
				runtime.ReadMemStats(&m)
				top = max(top, m.HeapInuse)
				select {
				case <-stop:
					peak <- top
					return
				case <-ticker.C:
				}
			}
		}()
		start := time.Now()
		e.json(http.MethodPost, path, body, e.ownerTok, http.StatusOK, nil)
		close(stop)
		top := <-peak
		after, sysAfter := heap()
		t.Logf("%s: %s, peak heap %d MB, after GC heap %d MB, sys %d MB, rss %s", label, time.Since(start).Round(time.Millisecond),
			top>>20, after>>20, sysAfter>>20, rss())
	}
	var rows int
	_ = e.app.DB().NewQuery("SELECT COUNT(*) FROM journal_lines WHERE company = {:c}").Bind(dbx.Params{"c": e.company.Id}).Row(&rows)
	t.Logf("journal lines before the wipe: %d", rows)
	name := e.company.GetString("name")
	for i := 0; i < 4 && !purgeOnly; i++ {
		measure(fmt.Sprintf("wipe %d", i+1), "/api/lineledger/admin/companies/"+e.company.Id+"/wipe", fmt.Sprintf(`{"name":%q,"confirm":"WIPE"}`, name))
	}
	e.json(http.MethodPost, "/api/lineledger/admin/companies/"+e.company.Id+"/delete", "", e.ownerTok, http.StatusOK, nil)
	measure("purge", "/api/lineledger/admin/companies/"+e.company.Id+"/purge", fmt.Sprintf(`{"name":%q}`, name))
}
