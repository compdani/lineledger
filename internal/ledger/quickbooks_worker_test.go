package ledger_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/filesystem"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/audit"
	"github.com/compdani/lineledger/internal/jobs"
	"github.com/compdani/lineledger/internal/ledger"
)

func runQuickBooksReplayJob(t *testing.T, app core.App, svc *ledger.Service, ctx context.Context, actor *access.Principal, companyID, jobID string) ledger.QuickBooksJobView {
	t.Helper()
	found, err := jobs.RunOne(ctx, app, svc.QuickBooksHandlers()[0])
	if err != nil {
		t.Fatalf("durable replay worker: %v", err)
	}
	if !found {
		t.Fatal("durable replay worker found no queued work")
	}
	job, err := svc.GetQuickBooksJob(ctx, actor, companyID, jobID)
	if err != nil {
		t.Fatalf("read replayed job: %v", err)
	}
	return job
}

// phpPutCSV formats one CSV record identically to PHP's fputcsv() default
// rules (quoting any field containing whitespace, comma, or quote).
func phpPutCSV(buf *bytes.Buffer, fields []string) {
	for i, f := range fields {
		if i > 0 {
			buf.WriteByte(',')
		}
		if strings.ContainsAny(f, " \t\n\r,\"") {
			buf.WriteByte('"')
			buf.WriteString(strings.ReplaceAll(f, `"`, `""`))
			buf.WriteByte('"')
		} else {
			buf.WriteString(f)
		}
	}
	buf.WriteByte('\n')
}

// buildLargeQuickBooksCSV reproduces ScenarioRunner::buildLargeQuickBooksCsv
// from migration/oracles/src/ScenarioRunner.php byte-for-byte.
func buildLargeQuickBooksCSV() (journalCSV, accountListingCSV []byte) {
	accounts := []struct {
		label string
		typ   string
	}{
		{"9101 · Operating Bank", "Bank"},
		{"9102 · Trade Receivable Control", "Accounts Receivable"},
		{"9103 · Sales Tax Payable", "Other Current Liability"},
		{"9104 · Opening Equity", "Equity"},
		{"9105 · Service Revenue", "Income"},
		{"9106 · Subcontract Expense", "Expense"},
		{"9107 · Rent Expense", "Expense"},
		{"9108 · Payroll Expense", "Expense"},
		{"9109 · Software Expense", "Expense"},
		{"9110 · Travel Expense", "Expense"},
	}

	var chartBuf bytes.Buffer
	phpPutCSV(&chartBuf, []string{"Account", "Type", "Accnt. #"})
	for _, a := range accounts {
		code := strings.SplitN(a.label, " ", 2)[0]
		phpPutCSV(&chartBuf, []string{a.label, a.typ, code})
	}

	var journalBuf bytes.Buffer
	phpPutCSV(&journalBuf, []string{"Trans #", "Type", "Date", "Num", "Name", "Memo", "Account", "Debit", "Credit"})

	type line struct {
		account string
		debit   int64
		credit  int64
	}
	formatCents := func(c int64) string {
		if c == 0 {
			return ""
		}
		return fmt.Sprintf("%d.%02d", c/100, c%100)
	}
	writeTxn := func(trans, typ, date, num, name string, lines []line) {
		for i, ln := range lines {
			tVal, typVal, dateVal, numVal := "", "", "", ""
			if i == 0 {
				tVal, typVal, dateVal, numVal = trans, typ, date, num
			}
			phpPutCSV(&journalBuf, []string{
				tVal, typVal, dateVal, numVal, name, "", ln.account,
				formatCents(ln.debit), formatCents(ln.credit),
			})
		}
	}

	writeTxn("L-000000", "Deposit", "2023-01-02", "", "Synthetic Opening", []line{
		{"9101 · Operating Bank", 10_000_000, 0},
		{"9104 · Opening Equity", 0, 10_000_000},
	})

	for i := 1; i <= 2000; i++ {
		year := 2023 + (i % 3)
		month := ((i - 1) % 12) + 1
		day := ((i - 1) % 27) + 2
		date := fmt.Sprintf("%04d-%02d-%02d", year, month, day)
		base := int64(10_000 + ((i * 137) % 90_000))
		txn := i % 5
		amount := base
		if txn <= 1 {
			amount = base * 4
		}
		trans := fmt.Sprintf("L-%06d", i)

		switch txn {
		case 0:
			tax := amount / 20
			writeTxn(trans, "Invoice", date, fmt.Sprintf("INV-%d", i), "Synthetic Customer", []line{
				{"9102 · Trade Receivable Control", amount, 0},
				{"9105 · Service Revenue", 0, amount - tax},
				{"9103 · Sales Tax Payable", 0, tax},
			})
		case 1:
			writeTxn(trans, "Payment", date, "", "Synthetic Customer", []line{
				{"9101 · Operating Bank", amount, 0},
				{"9102 · Trade Receivable Control", 0, amount},
			})
		case 2:
			exp := "9107 · Rent Expense"
			if i%2 == 0 {
				exp = "9106 · Subcontract Expense"
			}
			writeTxn(trans, "Bill", date, fmt.Sprintf("BILL-%d", i), "Synthetic Vendor", []line{
				{exp, amount, 0},
				{"9101 · Operating Bank", 0, amount},
			})
		case 3:
			writeTxn(trans, "Cheque", date, fmt.Sprintf("CHQ-%d", i), "Synthetic Payroll", []line{
				{"9108 · Payroll Expense", amount, 0},
				{"9101 · Operating Bank", 0, amount},
			})
		default:
			exp := "9110 · Travel Expense"
			if i%2 == 0 {
				exp = "9109 · Software Expense"
			}
			writeTxn(trans, "Journal", date, fmt.Sprintf("JE-%d", i), "Synthetic Operations", []line{
				{exp, amount, 0},
				{"9101 · Operating Bank", 0, amount},
			})
		}
	}

	return journalBuf.Bytes(), chartBuf.Bytes()
}

// buildScaleQuickBooksCSV generates a deterministic production-scale journal
// split into three files. The third file repeats the first fifty transactions,
// so a full replay must deduplicate overlap while still committing every unique
// transaction exactly once. The account listing is shared.
func buildScaleQuickBooksCSV(uniqueTransactions int) (files [][]byte, chart []byte) {
	accounts := []struct {
		label string
		typ   string
	}{
		{"9201 · Operating Bank", "Bank"},
		{"9202 · Trade Receivable Control", "Accounts Receivable"},
		{"9203 · Sales Tax Payable", "Other Current Liability"},
		{"9204 · Opening Equity", "Equity"},
		{"9205 · Service Revenue", "Income"},
		{"9206 · Subcontract Expense", "Expense"},
		{"9207 · Rent Expense", "Expense"},
		{"9208 · Payroll Expense", "Expense"},
		{"9209 · Software Expense", "Expense"},
		{"9210 · Travel Expense", "Expense"},
	}

	var chartBuf bytes.Buffer
	phpPutCSV(&chartBuf, []string{"Account", "Type", "Accnt. #"})
	for _, a := range accounts {
		code := strings.SplitN(a.label, " ", 2)[0]
		phpPutCSV(&chartBuf, []string{a.label, a.typ, code})
	}

	type line struct {
		account string
		debit   int64
		credit  int64
	}
	formatCents := func(c int64) string {
		if c == 0 {
			return ""
		}
		return fmt.Sprintf("%d.%02d", c/100, c%100)
	}
	writeTxn := func(buf *bytes.Buffer, trans, typ, date, num, name string, lines []line) {
		for i, ln := range lines {
			tVal, typVal, dateVal, numVal := "", "", "", ""
			if i == 0 {
				tVal, typVal, dateVal, numVal = trans, typ, date, num
			}
			phpPutCSV(buf, []string{
				tVal, typVal, dateVal, numVal, name, "", ln.account,
				formatCents(ln.debit), formatCents(ln.credit),
			})
		}
	}
	writeUnique := func(buf *bytes.Buffer, i int) {
		year := 2020 + (i % 5)
		month := ((i - 1) % 12) + 1
		day := ((i - 1) % 27) + 2
		date := fmt.Sprintf("%04d-%02d-%02d", year, month, day)
		base := int64(10_000 + ((i * 197) % 190_000))
		amount := base
		switch i % 4 {
		case 0:
			amount = base * 3
		case 1:
			amount = base * 2
		}
		trans := fmt.Sprintf("S-%07d", i)
		switch i % 5 {
		case 0:
			tax := amount / 20
			writeTxn(buf, trans, "Invoice", date, fmt.Sprintf("INV-S-%d", i), "Scale Customer", []line{
				{"9202 · Trade Receivable Control", amount, 0},
				{"9205 · Service Revenue", 0, amount - tax},
				{"9203 · Sales Tax Payable", 0, tax},
			})
		case 1:
			writeTxn(buf, trans, "Payment", date, "", "Scale Customer", []line{
				{"9201 · Operating Bank", amount, 0},
				{"9202 · Trade Receivable Control", 0, amount},
			})
		case 2:
			exp := "9207 · Rent Expense"
			if i%2 == 0 {
				exp = "9206 · Subcontract Expense"
			}
			writeTxn(buf, trans, "Bill", date, fmt.Sprintf("BILL-S-%d", i), "Scale Vendor", []line{
				{exp, amount, 0},
				{"9201 · Operating Bank", 0, amount},
			})
		case 3:
			writeTxn(buf, trans, "Cheque", date, fmt.Sprintf("CHQ-S-%d", i), "Scale Payroll", []line{
				{"9208 · Payroll Expense", amount, 0},
				{"9201 · Operating Bank", 0, amount},
			})
		default:
			exp := "9210 · Travel Expense"
			if i%2 == 0 {
				exp = "9209 · Software Expense"
			}
			writeTxn(buf, trans, "Journal", date, fmt.Sprintf("JE-S-%d", i), "Scale Operations", []line{
				{exp, amount, 0},
				{"9201 · Operating Bank", 0, amount},
			})
		}
	}

	header := func(buf *bytes.Buffer) {
		phpPutCSV(buf, []string{"Trans #", "Type", "Date", "Num", "Name", "Memo", "Account", "Debit", "Credit"})
	}
	bounds := []int{1, uniqueTransactions/3 + 1, 2*uniqueTransactions/3 + 1, uniqueTransactions + 1}
	for part := 0; part < 3; part++ {
		var buf bytes.Buffer
		header(&buf)
		if part == 0 {
			writeTxn(&buf, "S-0000000", "Deposit", "2019-01-02", "", "Scale Opening", []line{
				{"9201 · Operating Bank", 50_000_000, 0},
				{"9204 · Opening Equity", 0, 50_000_000},
			})
		}
		for i := bounds[part]; i < bounds[part+1]; i++ {
			writeUnique(&buf, i)
		}
		if part == 2 {
			for i := 1; i <= 50; i++ {
				writeUnique(&buf, i)
			}
		}
		files = append(files, buf.Bytes())
	}
	return files, chartBuf.Bytes()
}

func stageUploadRecord(t *testing.T, app core.App, companyID, runID, step, filename string, data []byte) *core.Record {
	t.Helper()
	col, err := app.FindCollectionByNameOrId(ledger.CollectionQuickBooksUploads)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	pbFile, err := filesystem.NewFileFromBytes(data, filename)
	if err != nil {
		t.Fatal(err)
	}
	rec := core.NewRecord(col)
	rec.Set("company", companyID)
	rec.Set("run", runID)
	rec.Set("step", step)
	rec.Set("filename", filename)
	rec.Set("sha256", hex.EncodeToString(sum[:]))
	rec.Set("size_bytes", int64(len(data)))
	rec.Set("file", pbFile)
	if err := app.Save(rec); err != nil {
		t.Fatal(err)
	}
	return rec
}

func TestQuickBooksLargeImport2001TransactionsMatchesGoldenOracle(t *testing.T) {
	journalCSV, chartCSV := buildLargeQuickBooksCSV()

	goldenPath := filepath.Join("..", "..", "migration", "oracles", "golden", "quickbooks-large-import.json")
	goldenBytes, err := os.ReadFile(goldenPath)
	if err != nil {
		t.Fatalf("read golden snapshot: %v", err)
	}
	var golden struct {
		Evidence struct {
			GeneratedFixture struct {
				AccountListingSHA256 string `json:"account_listing_sha256"`
				JournalCSVBytes      int    `json:"journal_csv_bytes"`
				JournalCSVSHA256     string `json:"journal_csv_sha256"`
				Transactions         int    `json:"transactions"`
			} `json:"generated_fixture"`
			Import struct {
				Summary ledger.QuickBooksReplaySummary `json:"summary"`
			} `json:"import"`
			JournalTotals struct {
				Entries     int   `json:"entries"`
				Lines       int   `json:"lines"`
				DebitCents  int64 `json:"debit_cents"`
				CreditCents int64 `json:"credit_cents"`
			} `json:"journal_totals"`
			Accounts []struct {
				Code               string `json:"code"`
				StoredBalanceCents int64  `json:"stored_balance_cents"`
			} `json:"accounts"`
			TrialBalance struct {
				AsOf string `json:"as_of"`
				Rows []struct {
					AccountCode   string `json:"account_code"`
					BalanceCents  int64  `json:"balance_cents"`
					NormalBalance string `json:"normal_balance"`
				} `json:"rows"`
			} `json:"trial_balance"`
		} `json:"evidence"`
	}
	if err := json.Unmarshal(goldenBytes, &golden); err != nil {
		t.Fatalf("unmarshal golden: %v", err)
	}

	// Prove the generated fixture is byte-for-byte identical to the Laravel oracle input.
	gotChartSum := sha256.Sum256(chartCSV)
	gotJournalSum := sha256.Sum256(journalCSV)
	if hex.EncodeToString(gotChartSum[:]) != golden.Evidence.GeneratedFixture.AccountListingSHA256 {
		t.Fatalf("account listing sha256 = %x, want %s", gotChartSum, golden.Evidence.GeneratedFixture.AccountListingSHA256)
	}
	if len(journalCSV) != golden.Evidence.GeneratedFixture.JournalCSVBytes ||
		hex.EncodeToString(gotJournalSum[:]) != golden.Evidence.GeneratedFixture.JournalCSVSHA256 {
		t.Fatalf("journal csv bytes=%d sha256=%x, want bytes=%d sha256=%s",
			len(journalCSV), gotJournalSum, golden.Evidence.GeneratedFixture.JournalCSVBytes, golden.Evidence.GeneratedFixture.JournalCSVSHA256)
	}

	env := newAccountEnv(t)
	svc := ledger.NewService(env.app, env.access)
	ctx := context.Background()

	// Seed Retained Earnings (3900) so FiscalTrialBalance rolls prior-year net income into 3900 just like Laravel.
	env.insertAccount(t, env.company, 9300, "3900", "Retained Earnings", "equity", "retained_earnings", "credit", true)

	run, err := svc.StartOrResumeQuickBooksMigration(ctx, env.actor, env.company.Id, ledger.QuickBooksModeFullHistory, "")
	if err != nil {
		t.Fatalf("start run: %v", err)
	}

	journalUpload := stageUploadRecord(t, env.app, env.company.Id, run.ID, "general_ledger", "large-journal.csv", journalCSV)
	chartUpload := stageUploadRecord(t, env.app, env.company.Id, run.ID, "general_ledger", "large-accounts.csv", chartCSV)

	job, err := svc.EnqueueQuickBooksReplayJob(ctx, env.actor, env.company.Id, ledger.QuickBooksReplayJobPayload{
		UploadIDs:            []string{journalUpload.Id},
		AccountTypesUploadID: chartUpload.Id,
		SourceFormat:         "csv",
		AutoCreateAccounts:   true,
		LinkContactNames:     false,
		ReconstructDocuments: false,
	})
	if err != nil {
		t.Fatalf("enqueue job: %v", err)
	}
	if job.Status != ledger.JobStatusQueued {
		t.Fatalf("enqueued job status = %q, want queued", job.Status)
	}

	done := runQuickBooksReplayJob(t, env.app, svc, ctx, env.actor, env.company.Id, job.ID)
	if done.Status != ledger.JobStatusCompleted || done.ProgressDone != 2001 || done.ProgressTotal != 2001 {
		t.Fatalf("completed job = %+v", done)
	}

	var replayRes ledger.QuickBooksReplayResult
	if err := json.Unmarshal(done.Result, &replayRes); err != nil {
		t.Fatalf("unmarshal job result: %v", err)
	}
	wantSummary := golden.Evidence.Import.Summary
	if !replayRes.OK() ||
		replayRes.Summary.Transactions != wantSummary.Transactions ||
		replayRes.Summary.Committed != wantSummary.Committed ||
		replayRes.Summary.Lines != wantSummary.Lines ||
		replayRes.Summary.ARBalanceCents != wantSummary.ARBalanceCents ||
		replayRes.Summary.APBalanceCents != wantSummary.APBalanceCents {
		t.Fatalf("replay summary = %+v, want %+v", replayRes.Summary, wantSummary)
	}

	// Verify journal totals in DB.
	var totals struct {
		Entries int   `db:"entries"`
		Lines   int   `db:"lines"`
		Debit   int64 `db:"debit"`
		Credit  int64 `db:"credit"`
	}
	if err := env.app.DB().NewQuery(`
		SELECT
			(SELECT COUNT(*) FROM journal_entries WHERE company = {:company}) AS entries,
			COUNT(*) AS lines,
			COALESCE(SUM(debit_cents), 0) AS debit,
			COALESCE(SUM(credit_cents), 0) AS credit
		FROM journal_lines
		WHERE company = {:company}
	`).Bind(dbx.Params{"company": env.company.Id}).One(&totals); err != nil {
		t.Fatal(err)
	}
	if totals.Entries != golden.Evidence.JournalTotals.Entries ||
		totals.Lines != golden.Evidence.JournalTotals.Lines ||
		totals.Debit != golden.Evidence.JournalTotals.DebitCents ||
		totals.Credit != golden.Evidence.JournalTotals.CreditCents {
		t.Fatalf("journal totals = %+v, want %+v", totals, golden.Evidence.JournalTotals)
	}

	// Verify every non-zero account balance matches the golden snapshot to the cent.
	for _, wantAcc := range golden.Evidence.Accounts {
		if wantAcc.StoredBalanceCents == 0 {
			continue
		}
		acc := accountByCode(t, env.app, env.company.Id, wantAcc.Code)
		if got := int64(acc.GetFloat("balance_cents")); got != wantAcc.StoredBalanceCents {
			t.Fatalf("account %s balance_cents = %d, want %d", wantAcc.Code, got, wantAcc.StoredBalanceCents)
		}
	}

	// Verify FiscalTrialBalance as of 2025-12-31 matches golden trial balance rows to the cent.
	tb, err := svc.FiscalTrialBalance(ctx, env.actor, env.company.Id, golden.Evidence.TrialBalance.AsOf)
	if err != nil {
		t.Fatalf("fiscal trial balance: %v", err)
	}
	if tb.TotalDebitCents != tb.TotalCreditCents {
		t.Fatalf("trial balance unbalanced: debit=%d credit=%d", tb.TotalDebitCents, tb.TotalCreditCents)
	}
	gotByCode := make(map[string]int64, len(tb.Accounts))
	for _, row := range tb.Accounts {
		if row.DebitCents > 0 {
			gotByCode[row.Code] = int64(row.DebitCents)
		} else {
			gotByCode[row.Code] = int64(row.CreditCents)
		}
	}
	if len(gotByCode) != len(golden.Evidence.TrialBalance.Rows) {
		t.Fatalf("trial balance row count = %d, want %d", len(gotByCode), len(golden.Evidence.TrialBalance.Rows))
	}
	for _, wantRow := range golden.Evidence.TrialBalance.Rows {
		if got := gotByCode[wantRow.AccountCode]; got != wantRow.BalanceCents {
			t.Fatalf("trial balance %s = %d, want %d", wantRow.AccountCode, got, wantRow.BalanceCents)
		}
	}

	integrity, err := ledger.CheckIntegrity(ctx, env.app, env.company.Id)
	if err != nil || !integrity.OK || integrity.CheckedEntries != 2001 {
		t.Fatalf("integrity = %+v, err=%v", integrity, err)
	}
	auditRep, err := audit.Verify(env.app, env.company.Id)
	if err != nil || !auditRep.OK {
		t.Fatalf("audit = %+v, err=%v", auditRep, err)
	}
}

func TestQuickBooksLargeImportProductionScaleAndInterruptedRetry(t *testing.T) {
	const uniqueTransactions = 12_000
	files, chartCSV := buildScaleQuickBooksCSV(uniqueTransactions)

	env := newAccountEnv(t)
	svc := ledger.NewService(env.app, env.access)
	ctx := context.Background()

	run, err := svc.StartOrResumeQuickBooksMigration(ctx, env.actor, env.company.Id, ledger.QuickBooksModeFullHistory, "")
	if err != nil {
		t.Fatalf("start run: %v", err)
	}
	uploadIDs := make([]string, 0, len(files))
	for i, data := range files {
		upload := stageUploadRecord(t, env.app, env.company.Id, run.ID, "general_ledger", fmt.Sprintf("scale-%d.csv", i+1), data)
		uploadIDs = append(uploadIDs, upload.Id)
	}
	chartUpload := stageUploadRecord(t, env.app, env.company.Id, run.ID, "general_ledger", "scale-accounts.csv", chartCSV)

	job, err := svc.EnqueueQuickBooksReplayJob(ctx, env.actor, env.company.Id, ledger.QuickBooksReplayJobPayload{
		UploadIDs:            uploadIDs,
		AccountTypesUploadID: chartUpload.Id,
		SourceFormat:         "csv",
		AutoCreateAccounts:   true,
		LinkContactNames:     false,
		ReconstructDocuments: false,
	})
	if err != nil {
		t.Fatalf("enqueue job: %v", err)
	}

	handler := svc.QuickBooksHandlers()[0]
	firstDone := make(chan error, 1)
	go func() {
		found, err := jobs.RunOne(ctx, env.app, handler)
		if !found && err == nil {
			err = errors.New("first worker found no work")
		}
		firstDone <- err
	}()

	// Wait for real committed progress before ending the worker's lease. This is
	// the same lease row the durable claim reads, not a test-only flag.
	// Only bounds this wait: a race build on a busy machine needs several minutes.
	progressDeadline := time.Now().Add(10 * time.Minute)
	var committedBeforeKill int
	for time.Now().Before(progressDeadline) {
		record, findErr := env.app.FindRecordById(ledger.CollectionJobs, job.ID)
		if findErr != nil {
			t.Fatalf("read replay progress: %v", findErr)
		}
		committedBeforeKill = record.GetInt("progress_done")
		if committedBeforeKill >= 1_000 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if committedBeforeKill < 1_000 {
		t.Fatalf("worker committed only %d transactions before the kill window", committedBeforeKill)
	}

	past := time.Now().Add(-time.Minute).UTC().Format("2006-01-02 15:04:05.000Z")
	if _, err := env.app.DB().NewQuery(`
		UPDATE ll_jobs SET lease_deadline = {:past}
		WHERE kind = {:kind} AND status = 'running'
	`).Bind(dbx.Params{"past": past, "kind": ledger.QuickBooksReplayQueueKind}).Execute(); err != nil {
		t.Fatalf("expire worker lease: %v", err)
	}

	select {
	case err := <-firstDone:
		if !errors.Is(err, jobs.ErrLeaseLost) {
			t.Fatalf("killed worker returned %v, want ErrLeaseLost", err)
		}
	case <-time.After(90 * time.Second):
		t.Fatal("killed worker did not stop after its lease ended")
	}

	beforeRetry := countTableRows(t, env.app, ledger.CollectionJournalEntries, env.company.Id)
	wantCommitted := uniqueTransactions + 1
	if beforeRetry <= 0 {
		t.Fatal("the interrupted attempt committed nothing, so resume was not exercised")
	}
	if beforeRetry >= wantCommitted {
		t.Fatalf("killed worker kept committing after its lease ended: %d of %d entries", beforeRetry, wantCommitted)
	}

	found, err := jobs.RunOne(ctx, env.app, handler)
	if err != nil || !found {
		t.Fatalf("replacement worker: found=%v err=%v", found, err)
	}
	finished, err := svc.GetQuickBooksJob(ctx, env.actor, env.company.Id, job.ID)
	if err != nil {
		t.Fatalf("read finished job: %v", err)
	}
	wantProcessed := wantCommitted + 50
	if finished.Status != ledger.JobStatusCompleted ||
		finished.ProgressDone != wantProcessed ||
		finished.ProgressTotal != wantProcessed {
		t.Fatalf("completed production replay = %+v, want processed=%d committed=%d", finished, wantProcessed, wantCommitted)
	}
	if finished.Attempts < 2 {
		t.Fatalf("attempts = %d, want at least 2", finished.Attempts)
	}

	var totals struct {
		Entries     int `db:"entries"`
		DistinctIDs int `db:"distinct_ids"`
	}
	if err := env.app.DB().NewQuery(`
		SELECT COUNT(*) AS entries, COUNT(DISTINCT source_external_id) AS distinct_ids
		FROM journal_entries WHERE company = {:company}
	`).Bind(dbx.Params{"company": env.company.Id}).One(&totals); err != nil {
		t.Fatal(err)
	}
	if totals.Entries != wantCommitted || totals.DistinctIDs != wantCommitted {
		t.Fatalf("journal entries = %+v, want %d unique (no double posting)", totals, wantCommitted)
	}

	integrity, err := ledger.CheckIntegrity(ctx, env.app, env.company.Id)
	if err != nil || !integrity.OK || integrity.CheckedEntries != int64(wantCommitted) {
		t.Fatalf("integrity after interrupted retry = %+v, err=%v", integrity, err)
	}
	auditReport, err := audit.Verify(env.app, env.company.Id)
	if err != nil || !auditReport.OK {
		t.Fatalf("audit after interrupted retry = %+v, err=%v", auditReport, err)
	}
	var replayAudit, replayCompleted int
	if err := env.app.DB().NewQuery(`
		SELECT COUNT(*), COALESCE(SUM(CASE WHEN action = 'quickbooks.replay_completed' THEN 1 ELSE 0 END), 0)
		FROM ll_audit_rows WHERE company = {:company}
		  AND action IN ('quickbooks.replay_started', 'quickbooks.replay_completed')
	`).Bind(dbx.Params{"company": env.company.Id}).Row(&replayAudit, &replayCompleted); err != nil {
		t.Fatal(err)
	}
	if replayAudit < 3 || replayCompleted != 1 {
		t.Fatalf("replay audit rows = %d (completed=%d), want attempt starts and one completion", replayAudit, replayCompleted)
	}
}

func TestQuickBooksRunningReplayCancelLeavesResumableState(t *testing.T) {
	const uniqueTransactions = 4_000
	files, chartCSV := buildScaleQuickBooksCSV(uniqueTransactions)

	env := newAccountEnv(t)
	svc := ledger.NewService(env.app, env.access)
	ctx := context.Background()
	run, err := svc.StartOrResumeQuickBooksMigration(ctx, env.actor, env.company.Id, ledger.QuickBooksModeFullHistory, "")
	if err != nil {
		t.Fatalf("start run: %v", err)
	}
	uploadIDs := make([]string, 0, len(files))
	for i, data := range files {
		upload := stageUploadRecord(t, env.app, env.company.Id, run.ID, "general_ledger", fmt.Sprintf("cancel-%d.csv", i+1), data)
		uploadIDs = append(uploadIDs, upload.Id)
	}
	chartUpload := stageUploadRecord(t, env.app, env.company.Id, run.ID, "general_ledger", "cancel-accounts.csv", chartCSV)
	payload := ledger.QuickBooksReplayJobPayload{
		UploadIDs:            uploadIDs,
		AccountTypesUploadID: chartUpload.Id,
		SourceFormat:         "csv",
		AutoCreateAccounts:   true,
	}
	job, err := svc.EnqueueQuickBooksReplayJob(ctx, env.actor, env.company.Id, payload)
	if err != nil {
		t.Fatalf("enqueue job: %v", err)
	}

	handler := svc.QuickBooksHandlers()[0]
	workerDone := make(chan error, 1)
	go func() {
		found, err := jobs.RunOne(ctx, env.app, handler)
		if !found && err == nil {
			err = errors.New("worker found no work")
		}
		workerDone <- err
	}()

	progressDeadline := time.Now().Add(60 * time.Second)
	for time.Now().Before(progressDeadline) {
		record, findErr := env.app.FindRecordById(ledger.CollectionJobs, job.ID)
		if findErr != nil {
			t.Fatalf("read progress: %v", findErr)
		}
		if record.GetInt("progress_done") >= 250 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	canceled, err := svc.CancelQuickBooksReplayJob(ctx, env.actor, env.company.Id, job.ID)
	if err != nil || canceled.Status != ledger.JobStatusCanceled {
		t.Fatalf("cancel running replay = %+v, err=%v", canceled, err)
	}
	select {
	case err := <-workerDone:
		if err != nil {
			t.Fatalf("canceled worker returned %v, want nil after fencing", err)
		}
	case <-time.After(60 * time.Second):
		t.Fatal("canceled worker did not stop before its next commit")
	}

	// Nothing stays running, the run is still open, and every staged file is
	// still available for a fresh attempt.
	after, err := svc.GetQuickBooksJob(ctx, env.actor, env.company.Id, job.ID)
	if err != nil || after.Status != ledger.JobStatusCanceled {
		t.Fatalf("canceled job = %+v, err=%v", after, err)
	}
	current, err := svc.StartOrResumeQuickBooksMigration(ctx, env.actor, env.company.Id, "", "")
	if err != nil {
		t.Fatalf("resume canceled run: %v", err)
	}
	if current.Status != "in_progress" {
		t.Fatalf("run status after cancel = %q, want in_progress", current.Status)
	}
	step, _ := current.StepResults["general_ledger"].(map[string]any)
	if step["status"] != "canceled" || step["committed_at"] != "" {
		t.Fatalf("general_ledger step after cancel = %#v", step)
	}
	for _, id := range append(append([]string(nil), uploadIDs...), chartUpload.Id) {
		if _, err := env.app.FindRecordById(ledger.CollectionQuickBooksUploads, id); err != nil {
			t.Fatalf("staged upload %s was removed by cancel: %v", id, err)
		}
	}
	if n := countTableRows(t, env.app, ledger.CollectionJournalEntries, env.company.Id); n <= 0 || n >= uniqueTransactions+1 {
		t.Fatalf("canceled worker committed %d entries, want a partial book", n)
	}

	// Starting again with the same staged files resumes from the committed
	// fingerprints and finishes without double posting.
	second, err := svc.EnqueueQuickBooksReplayJob(ctx, env.actor, env.company.Id, payload)
	if err != nil {
		t.Fatalf("restart after cancel: %v", err)
	}
	found, err := jobs.RunOne(ctx, env.app, handler)
	if err != nil || !found {
		t.Fatalf("restart worker: found=%v err=%v", found, err)
	}
	finished, err := svc.GetQuickBooksJob(ctx, env.actor, env.company.Id, second.ID)
	if err != nil || finished.Status != ledger.JobStatusCompleted ||
		finished.ProgressDone != uniqueTransactions+1+50 {
		t.Fatalf("restarted replay = %+v, err=%v", finished, err)
	}
	if n := countTableRows(t, env.app, ledger.CollectionJournalEntries, env.company.Id); n != uniqueTransactions+1 {
		t.Fatalf("journals after restart = %d, want %d", n, uniqueTransactions+1)
	}
	auditReport, err := audit.Verify(env.app, env.company.Id)
	if err != nil || !auditReport.OK {
		t.Fatalf("audit after cancel/restart = %+v, err=%v", auditReport, err)
	}
}

func TestQuickBooksReplayWorkerFencingOnRollback(t *testing.T) {
	env := newAccountEnv(t)
	svc := ledger.NewService(env.app, env.access)
	ctx := context.Background()

	run, err := svc.StartOrResumeQuickBooksMigration(ctx, env.actor, env.company.Id, ledger.QuickBooksModeFullHistory, "")
	if err != nil {
		t.Fatalf("start run: %v", err)
	}

	sampleCSV := []byte("Trans #,Type,Date,Num,Name,Memo,Account,Debit,Credit\n" +
		"1,Deposit,2024-01-05,DEP-1,Ada,,1000 · Chequing,100.00,\n" +
		",,,,,,4000 · Sales,,100.00\n")
	upload := stageUploadRecord(t, env.app, env.company.Id, run.ID, "general_ledger", "sample.csv", sampleCSV)
	// Only a file staged for this step may be replayed.
	wrongStep := stageUploadRecord(t, env.app, env.company.Id, run.ID, "customers", "wrong-step.csv", sampleCSV)
	for name, payload := range map[string]ledger.QuickBooksReplayJobPayload{
		"file of another step":     {UploadIDs: []string{wrongStep.Id}, SourceFormat: "csv"},
		"accounts of another step": {UploadIDs: []string{upload.Id}, AccountTypesUploadID: wrongStep.Id, SourceFormat: "csv"},
	} {
		if _, err := svc.EnqueueQuickBooksReplayJob(ctx, env.actor, env.company.Id, payload); !errors.Is(err, ledger.ErrInvalidCommand) {
			t.Fatalf("%s = %v", name, err)
		}
	}

	job, err := svc.EnqueueQuickBooksReplayJob(ctx, env.actor, env.company.Id, ledger.QuickBooksReplayJobPayload{
		UploadIDs:          []string{upload.Id},
		SourceFormat:       "csv",
		AutoCreateAccounts: true,
	})
	if err != nil {
		t.Fatalf("enqueue job: %v", err)
	}

	// Rollback advances fencing_token and cancels queued/running jobs immediately.
	if _, err := svc.RollbackQuickBooksFullHistory(ctx, env.actor, env.company.Id); err != nil {
		t.Fatalf("rollback: %v", err)
	}

	after, err := svc.GetQuickBooksJob(ctx, env.actor, env.company.Id, job.ID)
	if err != nil {
		t.Fatalf("get job after rollback: %v", err)
	}
	if after.Status != ledger.JobStatusCanceled {
		t.Fatalf("job status after rollback = %q, want canceled", after.Status)
	}

	// A durable replay claimed after the rollback is a safe no-op and posts 0 entries.
	handler := svc.QuickBooksHandlers()[0]
	found, err := jobs.RunOne(ctx, env.app, handler)
	if err != nil || !found {
		t.Fatalf("run canceled job: found=%v err=%v", found, err)
	}
	ran, err := svc.GetQuickBooksJob(ctx, env.actor, env.company.Id, job.ID)
	if err != nil || ran.Status != ledger.JobStatusCanceled {
		t.Fatalf("run canceled job = %+v, err=%v", ran, err)
	}
	if n := countTableRows(t, env.app, ledger.CollectionJournalEntries, env.company.Id); n != 0 {
		t.Fatalf("fenced worker posted %d entries, want 0", n)
	}

	// Direct CheckFence test: a mid-flight fence rejection aborts replay immediately.
	_, err = svc.CommitQuickBooksReplay(ctx, env.actor, env.company.Id, []ledger.QuickBooksReplaySource{
		journalCSVSource(sampleCSV),
	}, ledger.QuickBooksReplayOptions{
		AutoCreateAccounts: true,
		CheckFence: func(core.App) error {
			return ledger.ErrJobFenced
		},
	})
	if !errors.Is(err, ledger.ErrJobFenced) {
		t.Fatalf("expected ErrJobFenced, got %v", err)
	}
	if n := countTableRows(t, env.app, ledger.CollectionJournalEntries, env.company.Id); n != 0 {
		t.Fatalf("mid-flight fenced replay posted %d entries, want 0", n)
	}
}
