package ledger_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/audit"
	"github.com/compdani/lineledger/internal/ledger"
	"github.com/compdani/lineledger/internal/quickbooks"
)

func openQuickBooksFixture(t *testing.T, parts ...string) []byte {
	t.Helper()
	all := append([]string{"..", "..", "migration", "oracles", "fixtures", "quickbooks"}, parts...)
	data, err := os.ReadFile(filepath.Join(all...))
	if err != nil {
		t.Fatalf("read fixture %v: %v", parts, err)
	}
	return data
}

func journalCSVSource(data []byte) ledger.QuickBooksReplaySource {
	return func() (ledger.QuickBooksTransactionStream, error) {
		return quickbooks.NewJournalCSVReader(strings.NewReader(string(data)))
	}
}

func iifSource(data []byte) ledger.QuickBooksReplaySource {
	return func() (ledger.QuickBooksTransactionStream, error) {
		return quickbooks.NewIIFReader(strings.NewReader(string(data)))
	}
}

func TestQuickBooksReplayJournalCSVMatchesGoldenOracle(t *testing.T) {
	env := newAccountEnv(t)
	svc := ledger.NewService(env.app, env.access)
	ctx := context.Background()

	// Seed a baseline account so synthetic codes start at 9001 just like Laravel.
	env.insertAccount(t, env.company, 9001, "1000", "Chequing", "asset", "bank", "debit", false)

	listingBytes := openQuickBooksFixture(t, "full-history-journal-csv", "account-listing.csv")
	hints, err := quickbooks.ParseTypeHints(strings.NewReader(string(listingBytes)))
	if err != nil {
		t.Fatalf("parse type hints: %v", err)
	}

	csv2024 := openQuickBooksFixture(t, "full-history-journal-csv", "journal-2024.csv")
	csv2025 := openQuickBooksFixture(t, "full-history-journal-csv", "journal-2025.csv")
	csvOverlap := openQuickBooksFixture(t, "full-history-journal-csv", "journal-overlap.csv")
	csvDiag := openQuickBooksFixture(t, "full-history-journal-csv", "journal-diagnostics.csv")
	csvLocked := openQuickBooksFixture(t, "full-history-journal-csv", "journal-locked.csv")

	mainSources := []ledger.QuickBooksReplaySource{
		journalCSVSource(csv2024),
		journalCSVSource(csv2025),
		journalCSVSource(csvOverlap),
	}

	// 1. First-file preview must evaluate only file 1 and write nothing.
	preview, err := svc.PreviewQuickBooksReplay(ctx, env.actor, env.company.Id, mainSources, ledger.QuickBooksReplayOptions{
		AutoCreateAccounts: true,
		LinkContactNames:   true,
		TypeHints:          hints,
	})
	if err != nil {
		t.Fatalf("preview: %v", err)
	}
	if !preview.DryRun || !preview.OK() {
		t.Fatalf("preview = %+v", preview)
	}
	if preview.Summary.Transactions != 7 || preview.Summary.Committed != 0 || preview.Summary.SkippedZero != 1 || preview.Summary.RoundingAdjusted != 1 {
		t.Fatalf("preview summary = %+v", preview.Summary)
	}
	if preview.Summary.WouldCreateAccounts == 0 || len(preview.CreatedIDs) != 0 {
		t.Fatalf("preview should count accounts to create and commit nothing: %+v", preview)
	}
	if countCompanyAccounts(t, env.app, env.company.Id) != 1 || countCompanyAuditRows(t, env.app, env.company.Id) != 0 {
		t.Fatal("preview must not mutate accounts or audit rows")
	}

	// 2. Main 3-file replay with auto-create + type hints + chronological merge & overlap dedupe.
	var progressMarks []int
	mainRes, err := svc.CommitQuickBooksReplay(ctx, env.actor, env.company.Id, mainSources, ledger.QuickBooksReplayOptions{
		AutoCreateAccounts: true,
		LinkContactNames:   true,
		TypeHints:          hints,
		OnProgress: func(committed int) {
			progressMarks = append(progressMarks, committed)
		},
	})
	if err != nil {
		t.Fatalf("main commit: %v", err)
	}
	if mainRes.DryRun || !mainRes.OK() || len(mainRes.CreatedIDs) != 11 {
		t.Fatalf("main result = %+v", mainRes)
	}
	if len(progressMarks) == 0 || progressMarks[len(progressMarks)-1] != 11 {
		t.Fatalf("progress callbacks = %v, want final 11", progressMarks)
	}

	// Compare every summary field directly against the committed Laravel golden snapshot.
	goldenPath := filepath.Join("..", "..", "migration", "oracles", "golden", "quickbooks-full-history-journal-csv.json")
	goldenBytes, err := os.ReadFile(goldenPath)
	if err != nil {
		t.Fatalf("read golden snapshot: %v", err)
	}
	var golden struct {
		Evidence struct {
			Accounts []struct {
				Code               string `json:"code"`
				Name               string `json:"name"`
				Subtype            string `json:"subtype"`
				StoredBalanceCents int64  `json:"stored_balance_cents"`
			} `json:"accounts"`
			Imports []struct {
				Step   string `json:"step"`
				Result struct {
					CreatedRecords int                     `json:"created_records"`
					OK             bool                    `json:"ok"`
					Errors         []quickbooks.Diagnostic `json:"errors"`
					Summary        json.RawMessage         `json:"summary"`
				} `json:"result"`
			} `json:"imports"`
		} `json:"evidence"`
	}
	if err := json.Unmarshal(goldenBytes, &golden); err != nil {
		t.Fatalf("decode golden snapshot: %v", err)
	}

	var wantMain ledger.QuickBooksReplaySummary
	if err := json.Unmarshal(golden.Evidence.Imports[0].Result.Summary, &wantMain); err != nil {
		t.Fatalf("decode golden main summary: %v", err)
	}
	if mainRes.Summary.Transactions != wantMain.Transactions ||
		mainRes.Summary.Committed != wantMain.Committed ||
		mainRes.Summary.SkippedDuplicate != wantMain.SkippedDuplicate ||
		mainRes.Summary.SkippedZero != wantMain.SkippedZero ||
		mainRes.Summary.Lines != wantMain.Lines ||
		mainRes.Summary.Unbalanced != wantMain.Unbalanced ||
		mainRes.Summary.RoundingAdjusted != wantMain.RoundingAdjusted ||
		mainRes.Summary.ARBalanceCents != wantMain.ARBalanceCents ||
		mainRes.Summary.APBalanceCents != wantMain.APBalanceCents ||
		mainRes.Summary.UnmatchedNames != wantMain.UnmatchedNames ||
		*mainRes.Summary.DateMin != *wantMain.DateMin ||
		*mainRes.Summary.DateMax != *wantMain.DateMax {
		t.Fatalf("main summary mismatch:\ngot:  %+v\nwant: %+v", mainRes.Summary, wantMain)
	}

	// 3. Clean duplicate-only replay must skip all 13 non-zero occurrences and keep OK=true.
	dupRes, err := svc.CommitQuickBooksReplay(ctx, env.actor, env.company.Id, mainSources, ledger.QuickBooksReplayOptions{
		AutoCreateAccounts: true,
		LinkContactNames:   true,
		TypeHints:          hints,
	})
	if err != nil {
		t.Fatalf("duplicate replay: %v", err)
	}
	if !dupRes.OK() || dupRes.Summary.Committed != 0 || dupRes.Summary.SkippedDuplicate != 13 || dupRes.Summary.SkippedZero != 1 || dupRes.Summary.Lines != 2 {
		t.Fatalf("duplicate replay summary = %+v, errors=%+v", dupRes.Summary, dupRes.Errors)
	}

	// 4. Diagnostics with AutoCreateAccounts=false: valid txn commits, unknown account & large imbalance reported.
	diagRes, err := svc.CommitQuickBooksReplay(ctx, env.actor, env.company.Id, []ledger.QuickBooksReplaySource{journalCSVSource(csvDiag)}, ledger.QuickBooksReplayOptions{
		AutoCreateAccounts: false,
		LinkContactNames:   true,
	})
	if err != nil {
		t.Fatalf("diagnostics replay: %v", err)
	}
	if diagRes.OK() || diagRes.Summary.Committed != 1 || diagRes.Summary.Unbalanced != 1 || diagRes.Summary.Lines != 5 || diagRes.Summary.UnresolvedAccounts != 1 {
		t.Fatalf("diagnostics result = %+v", diagRes)
	}
	if len(diagRes.Errors) != 2 ||
		diagRes.Errors[0].Row != 2 || diagRes.Errors[0].Message != "Account '999 · Ghost Account' not found. Import it in the Chart of Accounts step, or enable auto-create." ||
		diagRes.Errors[1].Row != 3 || diagRes.Errors[1].Message != "Transaction does not balance: debits 100.00 vs credits 40.00." {
		t.Fatalf("diagnostics errors = %+v", diagRes.Errors)
	}

	// Compare every non-zero account code, name, subtype, and stored balance against golden snapshot!
	for _, wantAcc := range golden.Evidence.Accounts {
		if wantAcc.StoredBalanceCents == 0 {
			continue
		}
		got := accountByCode(t, env.app, env.company.Id, wantAcc.Code)
		if got.GetString("name") != wantAcc.Name || got.GetString("subtype") != wantAcc.Subtype || int64(got.GetFloat("balance_cents")) != wantAcc.StoredBalanceCents {
			t.Fatalf("account %s mismatch: got (%q, %q, %d), want (%q, %q, %d)",
				wantAcc.Code,
				got.GetString("name"), got.GetString("subtype"), int64(got.GetFloat("balance_cents")),
				wantAcc.Name, wantAcc.Subtype, wantAcc.StoredBalanceCents,
			)
		}
	}

	// 5. Locked company rejection.
	env.company.Set("lock_date", "2025-12-31")
	if err := env.app.Save(env.company); err != nil {
		t.Fatalf("lock company: %v", err)
	}
	lockedRes, err := svc.CommitQuickBooksReplay(ctx, env.actor, env.company.Id, []ledger.QuickBooksReplaySource{journalCSVSource(csvLocked)}, ledger.QuickBooksReplayOptions{
		AutoCreateAccounts: true,
	})
	if err != nil {
		t.Fatalf("locked replay returned transport err: %v", err)
	}
	if lockedRes.OK() || len(lockedRes.Errors) != 1 || lockedRes.Errors[0].Row != 0 ||
		lockedRes.Errors[0].Message != "Company is locked at 2025-12-31. Full transaction history can only be replayed into an unlocked company." {
		t.Fatalf("locked result = %+v", lockedRes)
	}

	// 6. Operator integrity check and audit chain check must both be 100% green.
	integrity, err := ledger.CheckIntegrity(ctx, env.app, env.company.Id)
	if err != nil {
		t.Fatalf("integrity check: %v", err)
	}
	if !integrity.OK || len(integrity.Issues) != 0 || integrity.CheckedEntries != 12 {
		t.Fatalf("integrity report = %+v", integrity)
	}
	auditReport, err := audit.Verify(env.app, env.company.Id)
	if err != nil {
		t.Fatalf("audit verify: %v", err)
	}
	if !auditReport.OK || auditReport.CheckedRows == 0 {
		t.Fatalf("audit report = %+v", auditReport)
	}
}

func TestQuickBooksReplayInterruptedResumeAndAuth(t *testing.T) {
	env := newAccountEnv(t)
	svc := ledger.NewService(env.app, env.access)

	listingBytes := openQuickBooksFixture(t, "full-history-journal-csv", "account-listing.csv")
	hints, err := quickbooks.ParseTypeHints(strings.NewReader(string(listingBytes)))
	if err != nil {
		t.Fatalf("parse type hints: %v", err)
	}
	csv2024 := openQuickBooksFixture(t, "full-history-journal-csv", "journal-2024.csv")
	csv2025 := openQuickBooksFixture(t, "full-history-journal-csv", "journal-2025.csv")

	sources := []ledger.QuickBooksReplaySource{
		journalCSVSource(csv2024),
		journalCSVSource(csv2025),
	}

	// Simulate an interrupted worker after 3 transactions via a custom stream wrapper.
	interruptedCtx, cancel := context.WithCancel(context.Background())
	committedSoFar := 0
	interruptingSource := func(raw []byte) ledger.QuickBooksReplaySource {
		return func() (ledger.QuickBooksTransactionStream, error) {
			inner, err := quickbooks.NewJournalCSVReader(strings.NewReader(string(raw)))
			if err != nil {
				return nil, err
			}
			return &cancelingStream{
				inner: inner,
				onRead: func() {
					if committedSoFar >= 3 {
						cancel()
					}
					committedSoFar++
				},
			}, nil
		}
	}

	_, err = svc.CommitQuickBooksReplay(interruptedCtx, env.actor, env.company.Id, []ledger.QuickBooksReplaySource{
		interruptingSource(csv2024),
		journalCSVSource(csv2025),
	}, ledger.QuickBooksReplayOptions{
		AutoCreateAccounts: true,
		TypeHints:          hints,
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("interrupted replay err = %v, want context.Canceled", err)
	}

	// Resume cleanly on a fresh context: already-committed entries are skipped, remaining post.
	resumed, err := svc.CommitQuickBooksReplay(context.Background(), env.actor, env.company.Id, sources, ledger.QuickBooksReplayOptions{
		AutoCreateAccounts: true,
		TypeHints:          hints,
	})
	if err != nil {
		t.Fatalf("resumed replay: %v", err)
	}
	if !resumed.OK() || resumed.Summary.SkippedDuplicate == 0 || resumed.Summary.Committed+resumed.Summary.SkippedDuplicate != 10 {
		t.Fatalf("resumed summary = %+v", resumed.Summary)
	}

	integrity, err := ledger.CheckIntegrity(context.Background(), env.app, env.company.Id)
	if err != nil || !integrity.OK || integrity.CheckedEntries != 10 {
		t.Fatalf("post-resume integrity = %+v, err=%v", integrity, err)
	}

	// Authorization check: anonymous & cross-company rejected fail-closed.
	if _, err := svc.PreviewQuickBooksReplay(context.Background(), nil, env.company.Id, sources, ledger.QuickBooksReplayOptions{}); !errors.Is(err, access.ErrInvalidActor) {
		t.Fatalf("nil actor err = %v, want ErrInvalidActor", err)
	}
	if _, err := svc.PreviewQuickBooksReplay(context.Background(), env.actor, env.other.Id, sources, ledger.QuickBooksReplayOptions{}); !errors.Is(err, access.ErrAccessDenied) {
		t.Fatalf("cross-company err = %v, want ErrAccessDenied", err)
	}
}

type cancelingStream struct {
	inner  ledger.QuickBooksTransactionStream
	onRead func()
}

func (c *cancelingStream) Next() (quickbooks.JournalTransaction, error) {
	if c.onRead != nil {
		c.onRead()
	}
	return c.inner.Next()
}

func TestQuickBooksReplayIIFMatchesGoldenOracle(t *testing.T) {
	env := newAccountEnv(t)
	svc := ledger.NewService(env.app, env.access)
	ctx := context.Background()

	// Seed the three baseline chart accounts that match by name in the Laravel
	// IIF golden fixture (2200 GST/HST Payable, 3000 Opening Balance Equity,
	// 6040 Office Supplies). All remaining IIF accounts auto-create at 9001..9006.
	env.insertAccount(t, env.company, 9001, "2200", "GST/HST Payable", "liability", "tax_payable", "credit", true)
	env.insertAccount(t, env.company, 9002, "3000", "Opening Balance Equity", "equity", "equity", "credit", false)
	env.insertAccount(t, env.company, 9003, "6040", "Office Supplies", "expense", "expense", "debit", false)

	accountsIIF := openQuickBooksFixture(t, "full-history-iif", "accounts.iif")
	tx2024 := openQuickBooksFixture(t, "full-history-iif", "transactions-2024.iif")
	tx2025 := openQuickBooksFixture(t, "full-history-iif", "transactions-2025.iif")
	txOverlap := openQuickBooksFixture(t, "full-history-iif", "transactions-overlap.iif")
	txDiag := openQuickBooksFixture(t, "full-history-iif", "transactions-diagnostics.iif")
	txLocked := openQuickBooksFixture(t, "full-history-iif", "transactions-locked.iif")

	iifTypes, err := quickbooks.ParseIIFAccountTypes(strings.NewReader(string(accountsIIF)))
	if err != nil {
		t.Fatalf("parse IIF account types: %v", err)
	}
	hints := quickbooks.TypeHints{ByName: iifTypes}

	mainSources := []ledger.QuickBooksReplaySource{
		iifSource(tx2024),
		iifSource(tx2025),
		iifSource(txOverlap),
	}

	mainRes, err := svc.CommitQuickBooksReplay(ctx, env.actor, env.company.Id, mainSources, ledger.QuickBooksReplayOptions{
		AutoCreateAccounts: true,
		LinkContactNames:   true,
		TypeHints:          hints,
	})
	if err != nil {
		t.Fatalf("IIF main replay: %v", err)
	}
	if !mainRes.OK() || len(mainRes.CreatedIDs) != 11 {
		t.Fatalf("IIF main result = %+v", mainRes)
	}

	goldenPath := filepath.Join("..", "..", "migration", "oracles", "golden", "quickbooks-full-history-iif.json")
	goldenBytes, err := os.ReadFile(goldenPath)
	if err != nil {
		t.Fatalf("read IIF golden snapshot: %v", err)
	}
	var golden struct {
		Evidence struct {
			Accounts []struct {
				Code               string `json:"code"`
				Name               string `json:"name"`
				Subtype            string `json:"subtype"`
				StoredBalanceCents int64  `json:"stored_balance_cents"`
			} `json:"accounts"`
			Imports []struct {
				Step   string `json:"step"`
				Result struct {
					Summary json.RawMessage `json:"summary"`
				} `json:"result"`
			} `json:"imports"`
		} `json:"evidence"`
	}
	if err := json.Unmarshal(goldenBytes, &golden); err != nil {
		t.Fatalf("decode IIF golden: %v", err)
	}

	var wantMain ledger.QuickBooksReplaySummary
	if err := json.Unmarshal(golden.Evidence.Imports[0].Result.Summary, &wantMain); err != nil {
		t.Fatalf("decode IIF golden main summary: %v", err)
	}
	if mainRes.Summary.Transactions != wantMain.Transactions ||
		mainRes.Summary.Committed != wantMain.Committed ||
		mainRes.Summary.SkippedDuplicate != wantMain.SkippedDuplicate ||
		mainRes.Summary.SkippedZero != wantMain.SkippedZero ||
		mainRes.Summary.Lines != wantMain.Lines ||
		mainRes.Summary.Unbalanced != wantMain.Unbalanced ||
		mainRes.Summary.RoundingAdjusted != wantMain.RoundingAdjusted ||
		mainRes.Summary.ARBalanceCents != wantMain.ARBalanceCents ||
		mainRes.Summary.APBalanceCents != wantMain.APBalanceCents ||
		mainRes.Summary.UnmatchedNames != wantMain.UnmatchedNames ||
		*mainRes.Summary.DateMin != *wantMain.DateMin ||
		*mainRes.Summary.DateMax != *wantMain.DateMax {
		t.Fatalf("IIF main summary mismatch:\ngot:  %+v\nwant: %+v", mainRes.Summary, wantMain)
	}

	// Duplicate replay.
	dupRes, err := svc.CommitQuickBooksReplay(ctx, env.actor, env.company.Id, mainSources, ledger.QuickBooksReplayOptions{
		AutoCreateAccounts: true,
		LinkContactNames:   true,
		TypeHints:          hints,
	})
	if err != nil || !dupRes.OK() || dupRes.Summary.Committed != 0 || dupRes.Summary.SkippedDuplicate != 13 || dupRes.Summary.SkippedZero != 1 {
		t.Fatalf("IIF duplicate replay = %+v, err=%v", dupRes, err)
	}

	// Diagnostics with AutoCreateAccounts=false.
	diagRes, err := svc.CommitQuickBooksReplay(ctx, env.actor, env.company.Id, []ledger.QuickBooksReplaySource{iifSource(txDiag)}, ledger.QuickBooksReplayOptions{
		AutoCreateAccounts: false,
		LinkContactNames:   true,
	})
	if err != nil || diagRes.OK() || diagRes.Summary.Committed != 1 || diagRes.Summary.Unbalanced != 1 || diagRes.Summary.UnresolvedAccounts != 1 {
		t.Fatalf("IIF diagnostics = %+v, err=%v", diagRes, err)
	}
	if len(diagRes.Errors) != 2 ||
		diagRes.Errors[0].Message != "Account 'Ghost Account' not found. Import it in the Chart of Accounts step, or enable auto-create." ||
		diagRes.Errors[1].Message != "Transaction does not balance: debits 100.00 vs credits 40.00." {
		t.Fatalf("IIF diagnostic errors = %+v", diagRes.Errors)
	}

	// Verify every non-zero account code, name, subtype, and stored cent balance against golden IIF snapshot!
	for _, wantAcc := range golden.Evidence.Accounts {
		if wantAcc.StoredBalanceCents == 0 {
			continue
		}
		got := accountByCode(t, env.app, env.company.Id, wantAcc.Code)
		if got.GetString("name") != wantAcc.Name || got.GetString("subtype") != wantAcc.Subtype || int64(got.GetFloat("balance_cents")) != wantAcc.StoredBalanceCents {
			t.Fatalf("IIF account %s mismatch: got (%q, %q, %d), want (%q, %q, %d)",
				wantAcc.Code,
				got.GetString("name"), got.GetString("subtype"), int64(got.GetFloat("balance_cents")),
				wantAcc.Name, wantAcc.Subtype, wantAcc.StoredBalanceCents,
			)
		}
	}

	// Locked company rejection.
	env.company.Set("lock_date", "2025-12-31")
	if err := env.app.Save(env.company); err != nil {
		t.Fatalf("lock company: %v", err)
	}
	lockedRes, err := svc.CommitQuickBooksReplay(ctx, env.actor, env.company.Id, []ledger.QuickBooksReplaySource{iifSource(txLocked)}, ledger.QuickBooksReplayOptions{
		AutoCreateAccounts: true,
	})
	if err != nil || lockedRes.OK() || len(lockedRes.Errors) != 1 || lockedRes.Errors[0].Row != 0 {
		t.Fatalf("IIF locked result = %+v, err=%v", lockedRes, err)
	}

	integrity, err := ledger.CheckIntegrity(ctx, env.app, env.company.Id)
	if err != nil || !integrity.OK || integrity.CheckedEntries != 12 {
		t.Fatalf("IIF integrity = %+v, err=%v", integrity, err)
	}
	auditReport, err := audit.Verify(env.app, env.company.Id)
	if err != nil || !auditReport.OK {
		t.Fatalf("IIF audit = %+v, err=%v", auditReport, err)
	}
}
