package ledger_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/audit"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/bankstatement"
	"github.com/compdani/lineledger/internal/ledger"
)

func int64Ptr(v int64) *int64 { return &v }

func stageAndMatchCSV(
	t *testing.T,
	svc *ledger.Service,
	actor *access.Principal,
	companyID string,
	accountID int64,
	filename string,
	csvBody string,
) (ledger.BankStatementImportResult, ledger.BankStatementMatchResult) {
	t.Helper()
	ctx := context.Background()
	staged, err := svc.PreviewBankStatementImport(ctx, actor, companyID, ledger.BankStatementImportPreviewInput{
		AccountID:        accountID,
		OriginalFilename: filename,
		SourceFormat:     bankstatement.FormatCSV,
		Data:             []byte(csvBody),
	})
	if err != nil {
		t.Fatalf("stage csv %s: %v", filename, err)
	}
	matched, err := svc.MatchBankStatementImport(ctx, actor, companyID, ledger.BankStatementMatchInput{
		ImportID: staged.ID,
	})
	if err != nil {
		t.Fatalf("match csv %s: %v", filename, err)
	}
	refreshed, err := svc.GetBankStatementImport(ctx, actor, companyID, staged.ID)
	if err != nil {
		t.Fatalf("get matched import %d: %v", staged.ID, err)
	}
	return refreshed, matched
}

func countAuditActions(t *testing.T, app core.App, companyID, action string) int {
	t.Helper()
	recs, err := app.FindRecordsByFilter(
		audit.CollectionAuditRows,
		"company = {:company} && action = {:action}",
		"",
		0,
		0,
		dbx.Params{"company": companyID, "action": action},
	)
	if err != nil {
		t.Fatalf("count audit action %q: %v", action, err)
	}
	return len(recs)
}

func latestAuditPayload(t *testing.T, app core.App, companyID, action string) map[string]any {
	t.Helper()
	recs, err := app.FindRecordsByFilter(
		audit.CollectionAuditRows,
		"company = {:company} && action = {:action}",
		"-created,-id",
		1,
		0,
		dbx.Params{"company": companyID, "action": action},
	)
	if err != nil || len(recs) == 0 {
		t.Fatalf("find latest audit action %q: len=%d err=%v", action, len(recs), err)
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(recs[0].GetString("payload")), &payload); err != nil {
		t.Fatalf("decode audit payload %q: %v", action, err)
	}
	return payload
}

// TestBankStatementCommitEndToEndOpensReconciliationWithoutPostings verifies the
// full lifecycle: stage -> match -> confirm suggested match -> commit -> open
// in-progress reconciliation (seeding beginning balance from prior completed
// rec and auto-marking legacy cleared lines) -> complete reconciliation ->
// verify zero new postings and clean integrity.
func TestBankStatementCommitEndToEndOpensReconciliationWithoutPostings(t *testing.T) {
	env := newAccountEnv(t)
	svc := ledger.NewService(env.app, env.access)
	ctx := context.Background()
	companyID := env.company.Id

	bank := insertBankRecTestAccount(t, env, env.company, 9101, "1000", "Chequing", "asset", "bank", "debit", "")
	insertBankRecTestAccount(t, env, env.company, 9102, "4000", "Sales", "income", "income", "credit", "")
	insertBankRecTestAccount(t, env, env.company, 9103, "6010", "Bank Fees", "expense", "expense", "debit", "")

	// Prior completed reconciliation on 2026-01-31 with ending balance +100000 ($1,000.00).
	_, openLines := postManualEntryForBankRec(t, svc, env, env.company, "2026-01-05", 9101, 9102, 100000, "Opening deposit")
	janRec, err := svc.BeginBankReconciliation(ctx, env.actor, companyID, ledger.BankReconciliationBeginInput{
		AccountID:          9101,
		StatementDate:      "2026-01-31",
		EndingBalanceCents: 100000,
	})
	if err != nil {
		t.Fatalf("begin jan rec: %v", err)
	}
	if _, err := svc.MarkBankReconciliationLines(ctx, env.actor, companyID, janRec.ID, []int64{openLines[9101]}); err != nil {
		t.Fatalf("mark jan rec: %v", err)
	}
	if _, err := svc.CompleteBankReconciliation(ctx, env.actor, companyID, janRec.ID); err != nil {
		t.Fatalf("complete jan rec: %v", err)
	}

	// Legacy cleared line (cleared_at != '', bank_reconciliation == '') must be
	// auto-marked when commit opens the fresh February reconciliation.
	_, legacyLines := postManualEntryForBankRec(t, svc, env, env.company, "2026-02-02", 9101, 9102, 5000, "Legacy cleared")
	legacyJL := findJournalLineRecord(t, env.app, companyID, legacyLines[9101])
	legacyJL.Set("cleared_at", time.Now().UTC())
	if err := env.app.Save(legacyJL); err != nil {
		t.Fatalf("mark legacy cleared_at: %v", err)
	}

	// Two posted February bank lines:
	// - Exact match on 2026-02-05 (+200000)
	// - Pass C suggested match on 2026-02-25 (-15000, statement dated 2026-02-10 -> 15 days off)
	_, depLines := postManualEntryForBankRec(t, svc, env, env.company, "2026-02-05", 9101, 9102, 200000, "Payroll deposit")
	_, feeLines := postManualEntryForBankRec(t, svc, env, env.company, "2026-02-25", 9103, 9101, 15000, "Hydro withdrawal")

	// Closing balance: 100000 (beg) + 5000 (legacy) + 200000 (dep) - 15000 (fee) = 290000 ($2,900.00).
	csv := "Date,Description,Amount,Balance\n" +
		"2026-02-05,PAYROLL,2000.00,3050.00\n" +
		"2026-02-10,HYDRO,-150.00,2900.00\n"
	staged, matched := stageAndMatchCSV(t, svc, env.actor, companyID, 9101, "feb.csv", csv)
	if matched.Summary.Matched != 1 || matched.Summary.Suggested != 1 {
		t.Fatalf("unexpected match summary: %+v", matched.Summary)
	}

	var suggestedLineID int64
	for _, ln := range staged.Lines {
		if ln.MatchStatus == ledger.StatementLineMatchStatusSuggested {
			suggestedLineID = ln.ID
		}
	}
	if suggestedLineID == 0 {
		t.Fatalf("expected one suggested line")
	}

	entriesBefore := countCompanyCollectionRecords(t, env.app, ledger.CollectionJournalEntries, companyID)
	linesBefore := countCompanyCollectionRecords(t, env.app, ledger.CollectionJournalLines, companyID)
	bankBefore, _ := env.app.FindRecordById(ledger.CollectionAccounts, bank.Id)
	balanceBefore := bankBefore.GetInt64("balance_cents")

	// Step 1: Confirm the suggested match (without specifying JournalLineID -> confirms stored suggestion).
	confirmRes, err := svc.ConfirmBankStatementMatches(ctx, env.actor, companyID, ledger.BankStatementConfirmMatchesInput{
		ImportID: staged.ID,
		Selections: []ledger.BankStatementMatchSelection{
			{StatementLineID: suggestedLineID},
		},
		IdempotencyKey: "confirm-feb-1",
	})
	if err != nil {
		t.Fatalf("ConfirmBankStatementMatches: %v", err)
	}
	if confirmRes.ConfirmedCount != 1 || len(confirmRes.ConfirmedLineIDs) != 1 || confirmRes.ConfirmedLineIDs[0] != suggestedLineID {
		t.Fatalf("unexpected confirm result: %+v", confirmRes)
	}
	if confirmRes.Import.Status != ledger.BankStatementImportStatusReady || confirmRes.Import.MatchedCount != 2 {
		t.Fatalf("import after confirm: status=%q matched=%d", confirmRes.Import.Status, confirmRes.Import.MatchedCount)
	}
	if countAuditActions(t, env.app, companyID, "bank_statement_import.matches_confirmed") != 1 {
		t.Fatalf("expected 1 matches_confirmed audit row")
	}

	// Confirming created zero postings and zero new reconciliations.
	if countCompanyCollectionRecords(t, env.app, ledger.CollectionBankReconciliations, companyID) != 1 {
		t.Fatalf("confirm should not open reconciliation")
	}

	// Step 2: Commit the ready statement.
	commitRes, err := svc.CommitBankStatementImport(ctx, env.actor, companyID, ledger.BankStatementCommitInput{
		ImportID:       staged.ID,
		IdempotencyKey: "commit-feb-1",
	})
	if err != nil {
		t.Fatalf("CommitBankStatementImport: %v", err)
	}
	if commitRes.ReconciliationReused {
		t.Fatalf("expected fresh reconciliation, got reused=true")
	}
	if commitRes.Import.Status != ledger.BankStatementImportStatusCommitted {
		t.Fatalf("import status=%q, want committed", commitRes.Import.Status)
	}
	if commitRes.Import.BankReconciliationID == nil || *commitRes.Import.BankReconciliationID != commitRes.Reconciliation.ID {
		t.Fatalf("import bank_reconciliation_id=%v, want %d", commitRes.Import.BankReconciliationID, commitRes.Reconciliation.ID)
	}
	if commitRes.MatchedCount != 2 || commitRes.CreatedCount != 0 || commitRes.PreservedForReviewCount != 0 {
		t.Fatalf("unexpected commit counts: %+v", commitRes)
	}
	if commitRes.Reconciliation.Status != ledger.BankReconciliationStatusInProgress {
		t.Fatalf("rec status=%q, want in_progress", commitRes.Reconciliation.Status)
	}
	if commitRes.Reconciliation.StatementDate != "2026-02-10" ||
		commitRes.Reconciliation.BeginningBalanceCents != 100000 ||
		commitRes.Reconciliation.EndingBalanceCents != 290000 ||
		commitRes.Reconciliation.ClearedBalanceCents != 290000 ||
		commitRes.Reconciliation.DifferenceCents != 0 {
		t.Fatalf("unexpected reconciliation figures: %+v", commitRes.Reconciliation)
	}
	// Marked set includes legacy cleared + both matched statement lines.
	if len(commitRes.Reconciliation.MarkedLineIDs) != 3 {
		t.Fatalf("expected 3 marked lines (legacy+2 matches), got %v", commitRes.Reconciliation.MarkedLineIDs)
	}

	// Zero new journal entries/lines and zero balance mutations.
	if got := countCompanyCollectionRecords(t, env.app, ledger.CollectionJournalEntries, companyID); got != entriesBefore {
		t.Fatalf("journal_entries changed: %d -> %d", entriesBefore, got)
	}
	if got := countCompanyCollectionRecords(t, env.app, ledger.CollectionJournalLines, companyID); got != linesBefore {
		t.Fatalf("journal_lines changed: %d -> %d", linesBefore, got)
	}
	bankAfter, _ := env.app.FindRecordById(ledger.CollectionAccounts, bank.Id)
	if bankAfter.GetInt64("balance_cents") != balanceBefore {
		t.Fatalf("bank balance changed: %d -> %d", balanceBefore, bankAfter.GetInt64("balance_cents"))
	}

	// Journal lines are NOT stamped cleared yet — CompleteBankReconciliation owns clearing.
	for _, jlID := range []int64{depLines[9101], feeLines[9101]} {
		jl := findJournalLineRecord(t, env.app, companyID, jlID)
		if jl.GetString("cleared_at") != "" || jl.GetString("bank_reconciliation") != "" {
			t.Fatalf("journal line %d should not be cleared/stamped until reconciliation completes", jlID)
		}
	}

	// Complete the resulting reconciliation and verify ledger integrity.
	completed, err := svc.CompleteBankReconciliation(ctx, env.actor, companyID, commitRes.Reconciliation.ID)
	if err != nil {
		t.Fatalf("CompleteBankReconciliation: %v", err)
	}
	if completed.Status != ledger.BankReconciliationStatusCompleted {
		t.Fatalf("completed status=%q", completed.Status)
	}
	for _, jlID := range []int64{depLines[9101], feeLines[9101]} {
		jl := findJournalLineRecord(t, env.app, companyID, jlID)
		if jl.GetString("cleared_at") == "" || jl.GetString("bank_reconciliation") != completed.RecordID {
			t.Fatalf("journal line %d not stamped on complete", jlID)
		}
	}
	if countAuditActions(t, env.app, companyID, "bank_statement_import.committed") != 1 {
		t.Fatalf("expected 1 bank_statement_import.committed audit row")
	}

	integrity, err := ledger.CheckIntegrity(ctx, env.app, companyID)
	if err != nil || !integrity.OK {
		t.Fatalf("CheckIntegrity failed: %+v err=%v", integrity, err)
	}
}

// TestBankStatementCommitReusesInProgressReconciliation verifies that committing
// a ready statement when an in-progress reconciliation already exists reuses it
// without modifying its statement date or balances and merges newly marked lines.
func TestBankStatementCommitReusesInProgressReconciliation(t *testing.T) {
	env := newAccountEnv(t)
	svc := ledger.NewService(env.app, env.access)
	ctx := context.Background()
	companyID := env.company.Id

	insertBankRecTestAccount(t, env, env.company, 9201, "1000", "Chequing", "asset", "bank", "debit", "")
	insertBankRecTestAccount(t, env, env.company, 9202, "4000", "Sales", "income", "income", "credit", "")

	_, dep1 := postManualEntryForBankRec(t, svc, env, env.company, "2026-03-01", 9201, 9202, 40000, "Deposit 1")
	_, dep2 := postManualEntryForBankRec(t, svc, env, env.company, "2026-03-10", 9201, 9202, 60000, "Deposit 2")

	// Open an in-progress reconciliation and manually tick dep1.
	openRec, err := svc.BeginBankReconciliation(ctx, env.actor, companyID, ledger.BankReconciliationBeginInput{
		AccountID:          9201,
		StatementDate:      "2026-03-31",
		EndingBalanceCents: 100000,
	})
	if err != nil {
		t.Fatalf("begin open rec: %v", err)
	}
	if _, err := svc.MarkBankReconciliationLines(ctx, env.actor, companyID, openRec.ID, []int64{dep1[9201]}); err != nil {
		t.Fatalf("mark dep1: %v", err)
	}

	// Stage & match a mid-month statement containing dep2 with a different closing balance.
	csv := "Date,Description,Amount,Balance\n2026-03-10,DEPOSIT 2,600.00,600.00\n"
	staged, _ := stageAndMatchCSV(t, svc, env.actor, companyID, 9201, "mid.csv", csv)

	commitRes, err := svc.CommitBankStatementImport(ctx, env.actor, companyID, ledger.BankStatementCommitInput{
		ImportID: staged.ID,
	})
	if err != nil {
		t.Fatalf("commit into reused rec: %v", err)
	}
	if !commitRes.ReconciliationReused || commitRes.Reconciliation.ID != openRec.ID {
		t.Fatalf("expected reused rec %d, got reused=%v id=%d", openRec.ID, commitRes.ReconciliationReused, commitRes.Reconciliation.ID)
	}
	// Statement date and ending balance on the reused reconciliation stay untouched.
	if commitRes.Reconciliation.StatementDate != "2026-03-31" || commitRes.Reconciliation.EndingBalanceCents != 100000 {
		t.Fatalf("reused rec header mutated: %+v", commitRes.Reconciliation)
	}
	if len(commitRes.Reconciliation.MarkedLineIDs) != 2 ||
		commitRes.Reconciliation.ClearedBalanceCents != 100000 ||
		commitRes.Reconciliation.DifferenceCents != 0 {
		t.Fatalf("reused rec marked/balances unexpected: %+v", commitRes.Reconciliation)
	}
	if len(commitRes.MarkedJournalLineIDs) != 1 || commitRes.MarkedJournalLineIDs[0] != dep2[9201] {
		t.Fatalf("expected MarkedJournalLineIDs=[%d], got %v", dep2[9201], commitRes.MarkedJournalLineIDs)
	}
	if countCompanyCollectionRecords(t, env.app, ledger.CollectionBankReconciliations, companyID) != 1 {
		t.Fatalf("expected exactly 1 reconciliation record")
	}
}

// TestBankStatementCommitPreservesUnmatchedAndGuardsUnconfirmedSuggestions
// verifies Laravel StatementImportCommitter's unconfirmed-suggestion guard and
// that unmatched + unconfirmed suggested lines are preserved without silently
// committing or posting them.
func TestBankStatementCommitPreservesUnmatchedAndGuardsUnconfirmedSuggestions(t *testing.T) {
	env := newAccountEnv(t)
	svc := ledger.NewService(env.app, env.access)
	ctx := context.Background()
	companyID := env.company.Id

	insertBankRecTestAccount(t, env, env.company, 9301, "1000", "Chequing", "asset", "bank", "debit", "")
	insertBankRecTestAccount(t, env, env.company, 9302, "4000", "Sales", "income", "income", "credit", "")
	expAcc := insertBankRecTestAccount(t, env, env.company, 9303, "6010", "Bank Fees", "expense", "expense", "debit", "")

	// Exact matched deposit + different-date suggested withdrawal.
	_, depLines := postManualEntryForBankRec(t, svc, env, env.company, "2026-04-05", 9301, 9302, 100000, "Deposit")
	postManualEntryForBankRec(t, svc, env, env.company, "2026-04-25", 9303, 9301, 7500, "Far date withdrawal")

	csv := "Date,Description,Amount,Balance\n" +
		"2026-04-05,DEPOSIT,1000.00,1000.00\n" +
		"2026-04-06,POSSIBLE MATCH,-75.00,925.00\n" +
		"2026-04-07,UNMATCHED PLAIN,-10.00,915.00\n" +
		"2026-04-08,UNMATCHED SUGGESTED FEE,-5.00,910.00\n"
	staged, _ := stageAndMatchCSV(t, svc, env.actor, companyID, 9301, "apr.csv", csv)

	// Pre-fill a suggested_account on the 2026-04-08 unmatched line (leaving it unconfirmed).
	var suggestedCatLineRec *core.Record
	for _, ln := range staged.Lines {
		if ln.Description == "UNMATCHED SUGGESTED FEE" {
			rec, err := env.app.FindRecordById(ledger.CollectionBankStatementLines, ln.RecordID)
			if err != nil {
				t.Fatalf("find line rec: %v", err)
			}
			rec.Set("suggested_account", expAcc.Id)
			rec.Set("suggestion_source", ledger.StatementSuggestionSourceHistory)
			if err := env.app.Save(rec); err != nil {
				t.Fatalf("save suggested_account: %v", err)
			}
			suggestedCatLineRec = rec
		}
	}
	if suggestedCatLineRec == nil {
		t.Fatalf("missing unmatched suggested line")
	}

	unconfirmedCount, err := svc.CountBankStatementUnconfirmedSuggestions(ctx, env.actor, companyID, staged.ID)
	if err != nil || unconfirmedCount != 1 {
		t.Fatalf("CountBankStatementUnconfirmedSuggestions = %d, err=%v; want 1", unconfirmedCount, err)
	}

	// Default Commit (LeaveUnconfirmed=false) must refuse atomically.
	_, err = svc.CommitBankStatementImport(ctx, env.actor, companyID, ledger.BankStatementCommitInput{
		ImportID:       staged.ID,
		IdempotencyKey: "commit-unconfirmed-1",
	})
	var unconfirmedErr *ledger.BankStatementUnconfirmedSuggestionsError
	if !errors.Is(err, ledger.ErrBankStatementUnconfirmedSuggestions) ||
		!errors.Is(err, ledger.ErrBankStatementImportConflict) ||
		!errors.As(err, &unconfirmedErr) || unconfirmedErr.Count != 1 {
		t.Fatalf("expected BankStatementUnconfirmedSuggestionsError(1), got %v", err)
	}
	if countCompanyCollectionRecords(t, env.app, ledger.CollectionBankReconciliations, companyID) != 0 {
		t.Fatalf("refused commit must not create reconciliation")
	}
	if countAuditActions(t, env.app, companyID, "bank_statement_import.committed") != 0 {
		t.Fatalf("refused commit must not write audit row")
	}

	// Committing with LeaveUnconfirmed=true succeeds, marks ONLY the confirmed
	// match, and preserves the suggested & unmatched lines completely untouched.
	commitRes, err := svc.CommitBankStatementImport(ctx, env.actor, companyID, ledger.BankStatementCommitInput{
		ImportID:         staged.ID,
		LeaveUnconfirmed: true,
		IdempotencyKey:   "commit-unconfirmed-1", // failed attempt did not consume key
	})
	if err != nil {
		t.Fatalf("commit with LeaveUnconfirmed=true: %v", err)
	}
	if commitRes.MatchedCount != 1 ||
		commitRes.PreservedUnmatchedCount != 2 ||
		commitRes.PreservedSuggestedCount != 1 ||
		commitRes.PreservedForReviewCount != 3 ||
		commitRes.UnconfirmedSuggestionCount != 1 ||
		commitRes.CreatedCount != 0 {
		t.Fatalf("unexpected preserved counts: %+v", commitRes)
	}
	if len(commitRes.MarkedJournalLineIDs) != 1 || commitRes.MarkedJournalLineIDs[0] != depLines[9301] {
		t.Fatalf("expected only exact matched line marked, got %v", commitRes.MarkedJournalLineIDs)
	}

	// Verify preserved lines retained their statuses and suggestion fields untouched.
	byDesc := make(map[string]ledger.BankStatementLineResult)
	for _, ln := range commitRes.Import.Lines {
		byDesc[ln.Description] = ln
	}
	if byDesc["POSSIBLE MATCH"].MatchStatus != ledger.StatementLineMatchStatusSuggested {
		t.Fatalf("suggested line was mutated: %+v", byDesc["POSSIBLE MATCH"])
	}
	if byDesc["UNMATCHED PLAIN"].MatchStatus != ledger.StatementLineMatchStatusUnmatched {
		t.Fatalf("unmatched plain line was mutated: %+v", byDesc["UNMATCHED PLAIN"])
	}
	if byDesc["UNMATCHED SUGGESTED FEE"].MatchStatus != ledger.StatementLineMatchStatusUnmatched ||
		byDesc["UNMATCHED SUGGESTED FEE"].SuggestedAccountID == nil ||
		*byDesc["UNMATCHED SUGGESTED FEE"].SuggestedAccountID != 9303 ||
		byDesc["UNMATCHED SUGGESTED FEE"].CreatedJournalEntryID != nil {
		t.Fatalf("unmatched suggested line was not preserved intact: %+v", byDesc["UNMATCHED SUGGESTED FEE"])
	}
}

// TestBankStatementCommitRejectsCreatedLinesAndNonReadyStates verifies lifecycle
// boundaries: created lines (new postings) and non-ready imports are refused.
func TestBankStatementCommitRejectsCreatedLinesAndNonReadyStates(t *testing.T) {
	env := newAccountEnv(t)
	svc := ledger.NewService(env.app, env.access)
	ctx := context.Background()
	companyID := env.company.Id

	insertBankRecTestAccount(t, env, env.company, 9401, "1000", "Chequing", "asset", "bank", "debit", "")
	expAcc := insertBankRecTestAccount(t, env, env.company, 9402, "6010", "Bank Fees", "expense", "expense", "debit", "")

	// 1. NeedsMapping import cannot confirm or commit.
	needsMap, err := svc.PreviewBankStatementImport(ctx, env.actor, companyID, ledger.BankStatementImportPreviewInput{
		AccountID:        9401,
		OriginalFilename: "weird.csv",
		SourceFormat:     bankstatement.FormatCSV,
		Data:             []byte("ColA,ColB,ColC\n2026-01-05,Fee,-5.00\n"),
	})
	if err != nil || needsMap.Status != ledger.BankStatementImportStatusNeedsMapping {
		t.Fatalf("stage needs_mapping: status=%q err=%v", needsMap.Status, err)
	}
	if _, err := svc.CommitBankStatementImport(ctx, env.actor, companyID, ledger.BankStatementCommitInput{
		ImportID: needsMap.ID,
	}); !errors.Is(err, ledger.ErrBankStatementImportConflict) {
		t.Fatalf("expected ErrBankStatementImportConflict for needs_mapping commit, got %v", err)
	}

	// 2. Parsed (not yet matched/ready) import cannot confirm or commit.
	parsedOnly, err := svc.PreviewBankStatementImport(ctx, env.actor, companyID, ledger.BankStatementImportPreviewInput{
		AccountID:        9401,
		OriginalFilename: "parsed.csv",
		SourceFormat:     bankstatement.FormatCSV,
		Data:             []byte("Date,Description,Amount\n2026-01-05,FEE,-5.00\n"),
	})
	if err != nil || parsedOnly.Status != ledger.BankStatementImportStatusParsed {
		t.Fatalf("stage parsed: status=%q err=%v", parsedOnly.Status, err)
	}
	if _, err := svc.ConfirmBankStatementMatches(ctx, env.actor, companyID, ledger.BankStatementConfirmMatchesInput{
		ImportID: parsedOnly.ID,
		Selections: []ledger.BankStatementMatchSelection{
			{StatementLineID: parsedOnly.Lines[0].ID, JournalLineID: int64Ptr(1)},
		},
	}); !errors.Is(err, ledger.ErrBankStatementImportConflict) {
		t.Fatalf("expected ErrBankStatementImportConflict for parsed confirm, got %v", err)
	}
	if _, err := svc.CommitBankStatementImport(ctx, env.actor, companyID, ledger.BankStatementCommitInput{
		ImportID: parsedOnly.ID,
	}); !errors.Is(err, ledger.ErrBankStatementImportConflict) {
		t.Fatalf("expected ErrBankStatementImportConflict for parsed commit, got %v", err)
	}

	// 3. Ready import containing a line in status "created" must be rejected
	// rather than silently skipped or faking a posting.
	if _, err := svc.MatchBankStatementImport(ctx, env.actor, companyID, ledger.BankStatementMatchInput{
		ImportID: parsedOnly.ID,
	}); err != nil {
		t.Fatalf("match parsedOnly: %v", err)
	}
	lineRec, err := env.app.FindRecordById(ledger.CollectionBankStatementLines, parsedOnly.Lines[0].RecordID)
	if err != nil {
		t.Fatalf("load line rec: %v", err)
	}
	lineRec.Set("match_status", ledger.StatementLineMatchStatusCreated)
	lineRec.Set("suggested_account", expAcc.Id)
	if err := env.app.Save(lineRec); err != nil {
		t.Fatalf("set created status: %v", err)
	}
	if _, err := svc.CommitBankStatementImport(ctx, env.actor, companyID, ledger.BankStatementCommitInput{
		ImportID: parsedOnly.ID,
	}); !errors.Is(err, ledger.ErrBankStatementImportConflict) {
		t.Fatalf("expected ErrBankStatementImportConflict for created line on commit, got %v", err)
	}
	if countCompanyCollectionRecords(t, env.app, ledger.CollectionBankReconciliations, companyID) != 0 {
		t.Fatalf("rejected commit created reconciliation")
	}
}

// TestBankStatementCommitConsistentValidationChecks verifies posted, voided,
// unsettled-void, account, tenant, currency, foreign-currency, amount, and
// credit-card checks across both ConfirmBankStatementMatches and CommitBankStatementImport.
func TestBankStatementCommitConsistentValidationChecks(t *testing.T) {
	env := newAccountEnv(t)
	svc := ledger.NewService(env.app, env.access)
	ctx := context.Background()
	companyID := env.company.Id

	bank1 := insertBankRecTestAccount(t, env, env.company, 9501, "1000", "CAD Chequing", "asset", "bank", "debit", "")
	insertBankRecTestAccount(t, env, env.company, 9502, "1010", "CAD Savings", "asset", "bank", "debit", "")
	income := insertBankRecTestAccount(t, env, env.company, 9503, "4000", "Sales", "income", "income", "credit", "")
	expense := insertBankRecTestAccount(t, env, env.company, 9504, "6010", "Bank Fees", "expense", "expense", "debit", "")
	usdBank := insertBankRecTestAccount(t, env, env.company, 9505, "1015", "USD Chequing", "asset", "bank", "debit", "USD")
	insertBankRecTestAccount(t, env, env.company, 9506, "2100", "Corporate Visa", "liability", "credit_card", "credit", "")

	// Draft (unposted) journal entry.
	draftRes, err := svc.V1CreateJournalEntry(ctx, env.actor, companyID, ledger.V1JournalSaveInput{
		Post:      false,
		EntryDate: "2026-05-05",
		Memo:      "Draft deposit",
		Lines: []ledger.V1JournalLineInput{
			{AccountID: 9501, DebitCents: 10000},
			{AccountID: 9503, CreditCents: 10000},
		},
	})
	if err != nil {
		t.Fatalf("create draft: %v", err)
	}
	draftJLID := journalLinePublicIDsByAccount(t, env.app, companyID, draftRes.EntryID)[9501]

	// Voided journal entry and its unsettled void reversal.
	voidEntryID, voidLines := postManualEntryForBankRec(t, svc, env, env.company, "2026-05-05", 9501, 9503, 10000, "Soon voided")
	voidRes, err := svc.Execute(ctx, env.actor, companyID, ledger.Command{
		Action:          ledger.ActionVoid,
		EntryID:         voidEntryID,
		Revision:        2,
		Date:            "2026-05-06",
		Memo:            "Void test",
		ConfirmWarnings: true,
	})
	if err != nil {
		t.Fatalf("void entry: %v", err)
	}
	voidReversalJLID := journalLinePublicIDsByAccount(t, env.app, companyID, voidRes.ReversalID)[9501]

	// Wrong account (Savings 9502) and wrong amount (+12000) and opposite sign (-10000) entries.
	_, savingsLines := postManualEntryForBankRec(t, svc, env, env.company, "2026-05-05", 9502, 9503, 10000, "Wrong account")
	_, wrongAmtLines := postManualEntryForBankRec(t, svc, env, env.company, "2026-05-05", 9501, 9503, 12000, "Wrong amount")
	_, wrongSignLines := postManualEntryForBankRec(t, svc, env, env.company, "2026-05-05", 9504, 9501, 10000, "Opposite sign")

	// Cross-company journal line.
	otherCompany := env.createCompany("Other Stmt Co", "other-stmt-co", true)
	insertBankRecTestAccount(t, env, otherCompany, 9591, "1000", "Other Bank", "asset", "bank", "debit", "")
	insertBankRecTestAccount(t, env, otherCompany, 9592, "4000", "Other Sales", "income", "income", "credit", "")
	otherStaff := env.createStaff("other-stmt-owner@example.com")
	env.acceptLegal(otherStaff)
	env.addMembership(otherCompany, otherStaff, auth.RoleOwner, nil)
	otherActor := env.principal(otherStaff, otherCompany)
	otherEntryRes, err := svc.V1CreateJournalEntry(ctx, otherActor, otherCompany.Id, ledger.V1JournalSaveInput{
		Post:      true,
		EntryDate: "2026-05-05",
		Memo:      "Other company deposit",
		Lines: []ledger.V1JournalLineInput{
			{AccountID: 9591, DebitCents: 10000},
			{AccountID: 9592, CreditCents: 10000},
		},
	})
	if err != nil {
		t.Fatalf("other company post: %v", err)
	}
	otherCompanyJLID := journalLinePublicIDsByAccount(t, env.app, otherCompany.Id, otherEntryRes.EntryID)[9591]

	// Stage a ready import with one +100.00 line (10000 cents) and one -100.00 line (-10000 cents).
	csv := "Date,Description,Amount\n2026-05-05,INFLOW,100.00\n2026-05-06,OUTFLOW,-100.00\n"
	staged, _ := stageAndMatchCSV(t, svc, env.actor, companyID, 9501, "checks.csv", csv)
	inflowLineID := staged.Lines[0].ID
	outflowLineID := staged.Lines[1].ID

	// Reject draft, wrong account, wrong amount, wrong sign, cross-company.
	for _, tc := range []struct {
		name      string
		stmtID    int64
		jlID      int64
		wantErrIs error
	}{
		{"draft entry", inflowLineID, draftJLID, ledger.ErrInvalidBankStatementImport},
		{"voided entry", inflowLineID, voidLines[9501], ledger.ErrBankStatementImportConflict},
		{"unsettled void reversal", outflowLineID, voidReversalJLID, ledger.ErrBankStatementImportConflict},
		{"wrong bank account", inflowLineID, savingsLines[9502], ledger.ErrInvalidBankStatementImport},
		{"wrong amount", inflowLineID, wrongAmtLines[9501], ledger.ErrInvalidBankStatementImport},
		{"wrong sign", inflowLineID, wrongSignLines[9501], ledger.ErrInvalidBankStatementImport},
		{"cross-company journal line", inflowLineID, otherCompanyJLID, ledger.ErrInvalidBankStatementImport},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := svc.ConfirmBankStatementMatches(ctx, env.actor, companyID, ledger.BankStatementConfirmMatchesInput{
				ImportID: staged.ID,
				Selections: []ledger.BankStatementMatchSelection{
					{StatementLineID: tc.stmtID, JournalLineID: int64Ptr(tc.jlID)},
				},
			})
			if !errors.Is(err, tc.wantErrIs) {
				t.Fatalf("%s: got %v, want errors.Is(%v)", tc.name, err, tc.wantErrIs)
			}
		})
	}

	// Re-validation at commit time: match live entry, then void it before commit.
	liveEntryID, liveLines := postManualEntryForBankRec(t, svc, env, env.company, "2026-05-12", 9501, 9503, 33300, "Will void before commit")
	stagedVoidRace, _ := stageAndMatchCSV(t, svc, env.actor, companyID, 9501, "void-race.csv", "Date,Description,Amount\n2026-05-12,LIVE,333.00\n")
	if stagedVoidRace.MatchedCount != 1 {
		t.Fatalf("expected matched_count=1 before void")
	}
	if _, err := svc.Execute(ctx, env.actor, companyID, ledger.Command{
		Action:          ledger.ActionVoid,
		EntryID:         liveEntryID,
		Revision:        2,
		Date:            "2026-05-13",
		Memo:            "Voided after match",
		ConfirmWarnings: true,
	}); err != nil {
		t.Fatalf("void after match: %v", err)
	}
	if _, err := svc.CommitBankStatementImport(ctx, env.actor, companyID, ledger.BankStatementCommitInput{
		ImportID: stagedVoidRace.ID,
	}); !errors.Is(err, ledger.ErrBankStatementImportConflict) {
		t.Fatalf("expected ErrBankStatementImportConflict when matched entry voided before commit, got %v (line %d)", err, liveLines[9501])
	}

	// Foreign-currency USD bank account: USD statement matches USD foreign memo,
	// rejects home-only revaluation line and EUR currency mismatch.
	_, usdBankLine := postFXBankJournalEntry(t, env.app, companyID, usdBank, income, "2026-05-05", 140000, "USD", "1.40", 100000, "", "USD sale")
	_, revalLine := postFXBankJournalEntry(t, env.app, companyID, usdBank, expense, "2026-05-06", 100000, "", "", 0, "", "FX reval home-only")
	usdLinePubID := usdBankLine.GetInt64("public_id")
	revalLinePubID := revalLine.GetInt64("public_id")

	usdOFX := "OFXHEADER:100\nDATA:OFXSGML\n\n<OFX><BANKMSGSRSV1><STMTTRNRS><STMTRS><CURDEF>USD" +
		"<BANKTRANLIST><DTSTART>20260501<DTEND>20260531" +
		"<STMTTRN><DTPOSTED>20260505<TRNAMT>1000.00<FITID>USD-1<NAME>USD SALE</STMTTRN>" +
		"</BANKTRANLIST><LEDGERBAL><BALAMT>1000.00<DTASOF>20260531</LEDGERBAL>" +
		"</STMTRS></STMTTRNRS></BANKMSGSRSV1></OFX>"
	usdStaged, err := svc.PreviewBankStatementImport(ctx, env.actor, companyID, ledger.BankStatementImportPreviewInput{
		AccountID:        9505,
		OriginalFilename: "usd.ofx",
		SourceFormat:     bankstatement.FormatOFX,
		Data:             []byte(usdOFX),
	})
	if err != nil {
		t.Fatalf("stage usd ofx: %v", err)
	}
	if _, err := svc.MatchBankStatementImport(ctx, env.actor, companyID, ledger.BankStatementMatchInput{ImportID: usdStaged.ID}); err != nil {
		t.Fatalf("match usd ofx: %v", err)
	}
	// Reject rebinding USD statement line to a home-only revaluation line.
	if _, err := svc.ConfirmBankStatementMatches(ctx, env.actor, companyID, ledger.BankStatementConfirmMatchesInput{
		ImportID: usdStaged.ID,
		Selections: []ledger.BankStatementMatchSelection{
			{StatementLineID: usdStaged.Lines[0].ID, JournalLineID: int64Ptr(revalLinePubID)},
		},
	}); !errors.Is(err, ledger.ErrInvalidBankStatementImport) {
		t.Fatalf("expected ErrInvalidBankStatementImport for home-only line on USD bank, got %v", err)
	}
	// Commit USD statement cleanly -> reconciliation balances in USD (100000 USD, not 140000 CAD).
	usdCommit, err := svc.CommitBankStatementImport(ctx, env.actor, companyID, ledger.BankStatementCommitInput{
		ImportID: usdStaged.ID,
	})
	if err != nil {
		t.Fatalf("commit usd statement: %v", err)
	}
	if len(usdCommit.MarkedJournalLineIDs) != 1 || usdCommit.MarkedJournalLineIDs[0] != usdLinePubID ||
		usdCommit.Reconciliation.ClearedBalanceCents != 100000 || usdCommit.Reconciliation.DifferenceCents != 0 {
		t.Fatalf("unexpected USD commit result: %+v", usdCommit)
	}

	// Statement currency mismatch (EUR OFX staged on USD bank) must fail commit.
	eurOFX := strings.ReplaceAll(usdOFX, "<CURDEF>USD", "<CURDEF>EUR")
	eurOFX = strings.ReplaceAll(eurOFX, "USD-1", "EUR-1")
	eurStaged, err := svc.PreviewBankStatementImport(ctx, env.actor, companyID, ledger.BankStatementImportPreviewInput{
		AccountID:        9505,
		OriginalFilename: "eur.ofx",
		SourceFormat:     bankstatement.FormatOFX,
		Data:             []byte(eurOFX),
	})
	if err != nil {
		t.Fatalf("stage eur ofx: %v", err)
	}
	if _, err := svc.MatchBankStatementImport(ctx, env.actor, companyID, ledger.BankStatementMatchInput{ImportID: eurStaged.ID}); err != nil {
		t.Fatalf("match eur ofx: %v", err)
	}
	if _, err := svc.CommitBankStatementImport(ctx, env.actor, companyID, ledger.BankStatementCommitInput{
		ImportID: eurStaged.ID,
	}); !errors.Is(err, ledger.ErrInvalidBankStatementImport) {
		t.Fatalf("expected ErrInvalidBankStatementImport on currency mismatch commit, got %v", err)
	}

	// Credit-card account commits cleanly.
	_, ccLines := postManualEntryForBankRec(t, svc, env, env.company, "2026-05-15", 9504, 9506, 8500, "CC charge")
	ccStaged, _ := stageAndMatchCSV(t, svc, env.actor, companyID, 9506, "visa.csv", "Date,Description,Amount,Balance\n2026-05-15,OFFICE SUPPLIES,-85.00,-85.00\n")
	ccCommit, err := svc.CommitBankStatementImport(ctx, env.actor, companyID, ledger.BankStatementCommitInput{
		ImportID: ccStaged.ID,
	})
	if err != nil {
		t.Fatalf("credit card commit: %v", err)
	}
	if len(ccCommit.MarkedJournalLineIDs) != 1 || ccCommit.MarkedJournalLineIDs[0] != ccLines[9506] || ccCommit.Reconciliation.DifferenceCents != 0 {
		t.Fatalf("unexpected credit card commit: %+v", ccCommit)
	}

	// Deleted bank account fails commit.
	_ = bank1
	bankDel := insertBankRecTestAccount(t, env, env.company, 9507, "1099", "Closed Bank", "asset", "bank", "debit", "")
	delStaged, _ := stageAndMatchCSV(t, svc, env.actor, companyID, 9507, "closed.csv", "Date,Description,Amount\n2026-05-15,TXN,-10.00\n")
	bankDel.Set("deleted_at", time.Now().UTC())
	if err := env.app.Save(bankDel); err != nil {
		t.Fatalf("soft-delete bank: %v", err)
	}
	if _, err := svc.CommitBankStatementImport(ctx, env.actor, companyID, ledger.BankStatementCommitInput{
		ImportID: delStaged.ID,
	}); !errors.Is(err, ledger.ErrBankStatementImportConflict) {
		t.Fatalf("expected ErrBankStatementImportConflict on deleted bank account, got %v", err)
	}
}

// TestBankStatementCommitDuplicateAndOneToOneContention verifies:
//  1. Overlapping staged imports cannot commit duplicate fingerprints.
//  2. Different-fingerprint imports cannot double-claim a journal line already
//     matched on another committed import (even after its rec is cancelled!).
//  3. Within one import, two lines cannot claim the same journal line, while an
//     atomic swap in one ConfirmBankStatementMatches batch succeeds.
func TestBankStatementCommitDuplicateAndOneToOneContention(t *testing.T) {
	env := newAccountEnv(t)
	svc := ledger.NewService(env.app, env.access)
	ctx := context.Background()
	companyID := env.company.Id

	insertBankRecTestAccount(t, env, env.company, 9601, "1000", "Chequing", "asset", "bank", "debit", "")
	insertBankRecTestAccount(t, env, env.company, 9602, "4000", "Sales", "income", "income", "credit", "")

	_, j1Lines := postManualEntryForBankRec(t, svc, env, env.company, "2026-06-05", 9601, 9602, 50000, "Deposit A")
	_, j2Lines := postManualEntryForBankRec(t, svc, env, env.company, "2026-06-05", 9601, 9602, 50000, "Deposit B")
	j1ID := j1Lines[9601]
	j2ID := j2Lines[9601]

	// 1. Intra-import contention + atomic swap.
	swapCSV := "Date,Description,Amount\n2026-06-05,DEP ONE,500.00\n2026-06-05,DEP TWO,500.00\n"
	swapStaged, _ := stageAndMatchCSV(t, svc, env.actor, companyID, 9601, "swap.csv", swapCSV)
	s1 := swapStaged.Lines[0].ID
	s2 := swapStaged.Lines[1].ID

	// Reject confirming both s1 and s2 to j1.
	if _, err := svc.ConfirmBankStatementMatches(ctx, env.actor, companyID, ledger.BankStatementConfirmMatchesInput{
		ImportID: swapStaged.ID,
		Selections: []ledger.BankStatementMatchSelection{
			{StatementLineID: s1, JournalLineID: int64Ptr(j1ID)},
			{StatementLineID: s2, JournalLineID: int64Ptr(j1ID)},
		},
	}); !errors.Is(err, ledger.ErrBankStatementImportConflict) {
		t.Fatalf("expected one-to-one conflict within batch, got %v", err)
	}
	// Reject confirming s2 against the journal line already held by untouched s1.
	if _, err := svc.ConfirmBankStatementMatches(ctx, env.actor, companyID, ledger.BankStatementConfirmMatchesInput{
		ImportID: swapStaged.ID,
		Selections: []ledger.BankStatementMatchSelection{
			{StatementLineID: s2, JournalLineID: swapStaged.Lines[0].MatchedJournalLineID},
		},
	}); !errors.Is(err, ledger.ErrBankStatementImportConflict) {
		t.Fatalf("expected conflict against untouched matched sibling, got %v", err)
	}
	// Atomic swap (s1 -> j2, s2 -> j1) succeeds!
	swapped, err := svc.ConfirmBankStatementMatches(ctx, env.actor, companyID, ledger.BankStatementConfirmMatchesInput{
		ImportID: swapStaged.ID,
		Selections: []ledger.BankStatementMatchSelection{
			{StatementLineID: s1, JournalLineID: int64Ptr(j2ID)},
			{StatementLineID: s2, JournalLineID: int64Ptr(j1ID)},
		},
	})
	if err != nil {
		t.Fatalf("atomic swap failed: %v", err)
	}
	if *swapped.Import.Lines[0].MatchedJournalLineID != j2ID || *swapped.Import.Lines[1].MatchedJournalLineID != j1ID {
		t.Fatalf("swap did not persist: line0=%v line1=%v", swapped.Import.Lines[0].MatchedJournalLineID, swapped.Import.Lines[1].MatchedJournalLineID)
	}

	// 2. Two overlapping imports staged & matched concurrently before either commits.
	_, j3Lines := postManualEntryForBankRec(t, svc, env, env.company, "2026-06-10", 9601, 9602, 75000, "Deposit C")
	j3ID := j3Lines[9601]
	overlapCSV := "Date,Description,Amount\n2026-06-10,SHARED TXN,750.00\n"
	diffDescCSV := "Date,Description,Amount\n2026-06-10,RENAMED TXN,750.00\n"

	impA, _ := stageAndMatchCSV(t, svc, env.actor, companyID, 9601, "impA.csv", overlapCSV)
	impB, _ := stageAndMatchCSV(t, svc, env.actor, companyID, 9601, "impB.csv", overlapCSV)
	impC, _ := stageAndMatchCSV(t, svc, env.actor, companyID, 9601, "impC.csv", diffDescCSV)

	// Commit impA -> succeeds.
	commitA, err := svc.CommitBankStatementImport(ctx, env.actor, companyID, ledger.BankStatementCommitInput{
		ImportID: impA.ID,
	})
	if err != nil {
		t.Fatalf("commit impA: %v", err)
	}

	// impB (same fingerprint) must be refused on both confirm and commit until re-matched.
	if _, err := svc.CommitBankStatementImport(ctx, env.actor, companyID, ledger.BankStatementCommitInput{
		ImportID: impB.ID,
	}); !errors.Is(err, ledger.ErrBankStatementImportConflict) {
		t.Fatalf("expected duplicate fingerprint conflict on impB commit, got %v", err)
	}

	// Re-running MatchBankStatementImport on impB marks its line as duplicate; then
	// impB can commit with 0 newly marked lines while preserving duplicate status!
	rematchedB, err := svc.MatchBankStatementImport(ctx, env.actor, companyID, ledger.BankStatementMatchInput{
		ImportID: impB.ID,
	})
	if err != nil || rematchedB.Summary.Duplicate != 1 {
		t.Fatalf("rematch impB: summary=%+v err=%v", rematchedB.Summary, err)
	}
	// Duplicate line cannot be confirmed.
	if _, err := svc.ConfirmBankStatementMatches(ctx, env.actor, companyID, ledger.BankStatementConfirmMatchesInput{
		ImportID: impB.ID,
		Selections: []ledger.BankStatementMatchSelection{
			{StatementLineID: rematchedB.Lines[0].Line.ID, JournalLineID: int64Ptr(j3ID)},
		},
	}); !errors.Is(err, ledger.ErrBankStatementImportConflict) {
		t.Fatalf("expected duplicate line confirm conflict, got %v", err)
	}
	commitB, err := svc.CommitBankStatementImport(ctx, env.actor, companyID, ledger.BankStatementCommitInput{
		ImportID: impB.ID,
	})
	if err != nil || commitB.DuplicateCount != 1 || commitB.MatchedCount != 0 || !commitB.ReconciliationReused {
		t.Fatalf("commit rematched impB: res=%+v err=%v", commitB, err)
	}

	// Cancel impA's reconciliation so j3 is NO LONGER in inProgressMarked.
	if _, err := svc.CancelBankReconciliation(ctx, env.actor, companyID, commitA.Reconciliation.ID); err != nil {
		t.Fatalf("cancel impA rec: %v", err)
	}

	// impC has a DIFFERENT fingerprint, and no open rec holds j3, yet impC MUST
	// STILL be blocked because committed impA already claimed j3 one-to-one!
	if _, err := svc.CommitBankStatementImport(ctx, env.actor, companyID, ledger.BankStatementCommitInput{
		ImportID: impC.ID,
	}); !errors.Is(err, ledger.ErrBankStatementImportConflict) {
		t.Fatalf("expected committed-import one-to-one conflict on impC even after rec cancel, got %v", err)
	}
}

// TestBankStatementCommitPeriodAndReconciliationSafeguards verifies:
//   - lock_date blocks commit (ErrPeriodLocked) and rolls back inline ConfirmMatches
//   - warn_date blocks without ConfirmWarnings (ErrWarningConfirmation), succeeds
//     with ConfirmWarnings=true and audits warnings_confirmed
//   - prior-period posted cheque clearing on open-period statement is allowed
//   - chronological completed-reconciliation safeguard blocks opening a new rec on
//     or before a completed reconciliation's statement_date
func TestBankStatementCommitPeriodAndReconciliationSafeguards(t *testing.T) {
	env := newAccountEnv(t)
	svc := ledger.NewService(env.app, env.access)
	ctx := context.Background()
	companyID := env.company.Id

	insertBankRecTestAccount(t, env, env.company, 9701, "1000", "Chequing", "asset", "bank", "debit", "")
	insertBankRecTestAccount(t, env, env.company, 9702, "4000", "Sales", "income", "income", "credit", "")
	insertBankRecTestAccount(t, env, env.company, 9703, "6010", "Expenses", "expense", "expense", "debit", "")

	// Post entries across Dec 2025, Jan 2026, Feb 2026, Mar 2026 before setting locks.
	_, decCheque := postManualEntryForBankRec(t, svc, env, env.company, "2025-12-28", 9703, 9701, 5000, "Dec cheque")
	_, janDep := postManualEntryForBankRec(t, svc, env, env.company, "2026-01-15", 9701, 9702, 20000, "Jan dep")
	_, febDep := postManualEntryForBankRec(t, svc, env, env.company, "2026-02-20", 9701, 9702, 30000, "Feb dep")
	_, marDep := postManualEntryForBankRec(t, svc, env, env.company, "2026-03-10", 9701, 9702, 40000, "Mar dep")

	// Set lock_date = 2026-01-31 and warn_date = 2026-02-28.
	env.company.Set("lock_date", "2026-01-31")
	env.company.Set("warn_date", "2026-02-28")
	if err := env.app.Save(env.company); err != nil {
		t.Fatalf("set lock/warn dates: %v", err)
	}

	// 1. Statement ending 2026-01-31 (<= lock_date) must fail with ErrPeriodLocked
	// and roll back any inline ConfirmMatches atomically.
	janStaged, _ := stageAndMatchCSV(t, svc, env.actor, companyID, 9701, "jan-locked.csv",
		"Date,Description,Amount\n2026-01-31,JAN DEP,200.00\n") // 16 days off -> Suggested
	if janStaged.Lines[0].MatchStatus != ledger.StatementLineMatchStatusSuggested {
		t.Fatalf("expected suggested line on janStaged, got %q", janStaged.Lines[0].MatchStatus)
	}
	if _, err := svc.CommitBankStatementImport(ctx, env.actor, companyID, ledger.BankStatementCommitInput{
		ImportID: janStaged.ID,
		ConfirmMatches: []ledger.BankStatementMatchSelection{
			{StatementLineID: janStaged.Lines[0].ID, JournalLineID: int64Ptr(janDep[9701])},
		},
		ConfirmWarnings: true,
		IdempotencyKey:  "commit-locked-jan",
	}); !errors.Is(err, ledger.ErrPeriodLocked) {
		t.Fatalf("expected ErrPeriodLocked, got %v", err)
	}
	// Verify inline confirm rolled back completely (line still suggested, import still ready).
	janAfter, err := svc.GetBankStatementImport(ctx, env.actor, companyID, janStaged.ID)
	if err != nil || janAfter.Status != ledger.BankStatementImportStatusReady || janAfter.Lines[0].MatchStatus != ledger.StatementLineMatchStatusSuggested {
		t.Fatalf("failed locked commit did not roll back inline confirm: %+v err=%v", janAfter, err)
	}

	// 2. Statement ending 2026-02-20 (<= warn_date, > lock_date) including a
	// prior-period Dec 2025 cheque clearing in Feb 2026!
	febStaged, _ := stageAndMatchCSV(t, svc, env.actor, companyID, 9701, "feb-warn.csv",
		"Date,Description,Amount,Balance\n2026-02-02,DEC CHEQUE,-50.00,-50.00\n2026-02-20,FEB DEP,300.00,250.00\n")
	// Dec cheque is 36 days off -> Suggested; confirm it inline!
	var decStmtLineID int64
	for _, ln := range febStaged.Lines {
		if ln.Description == "DEC CHEQUE" {
			decStmtLineID = ln.ID
		}
	}

	// Without ConfirmWarnings -> ErrWarningConfirmation.
	if _, err := svc.CommitBankStatementImport(ctx, env.actor, companyID, ledger.BankStatementCommitInput{
		ImportID: febStaged.ID,
		ConfirmMatches: []ledger.BankStatementMatchSelection{
			{StatementLineID: decStmtLineID, JournalLineID: int64Ptr(decCheque[9701])},
		},
	}); !errors.Is(err, ledger.ErrWarningConfirmation) {
		t.Fatalf("expected ErrWarningConfirmation, got %v", err)
	}

	// With ConfirmWarnings=true -> succeeds (prior-period Dec cheque clears cleanly!),
	// and writes warnings_confirmed metadata in audit payload.
	febCommit, err := svc.CommitBankStatementImport(ctx, env.actor, companyID, ledger.BankStatementCommitInput{
		ImportID: febStaged.ID,
		ConfirmMatches: []ledger.BankStatementMatchSelection{
			{StatementLineID: decStmtLineID, JournalLineID: int64Ptr(decCheque[9701])},
		},
		ConfirmWarnings: true,
	})
	if err != nil {
		t.Fatalf("commit feb with ConfirmWarnings=true: %v", err)
	}
	if febCommit.MatchedCount != 2 || febCommit.Reconciliation.DifferenceCents != 0 {
		t.Fatalf("unexpected feb commit: %+v", febCommit)
	}
	payload := latestAuditPayload(t, env.app, companyID, "bank_statement_import.committed")
	if payload["warnings_confirmed"] != true || payload["warn_date"] != "2026-02-28" {
		t.Fatalf("expected warning audit fields, got %+v", payload)
	}
	_ = febDep

	// Complete March reconciliation through 2026-03-31 (first complete Feb rec).
	if _, err := svc.CompleteBankReconciliation(ctx, env.actor, companyID, febCommit.Reconciliation.ID); err != nil {
		t.Fatalf("complete feb rec: %v", err)
	}
	marRec, err := svc.BeginBankReconciliation(ctx, env.actor, companyID, ledger.BankReconciliationBeginInput{
		AccountID:          9701,
		StatementDate:      "2026-03-31",
		EndingBalanceCents: 25000 + 40000,
	})
	if err != nil {
		t.Fatalf("begin mar rec: %v", err)
	}
	if _, err := svc.MarkBankReconciliationLines(ctx, env.actor, companyID, marRec.ID, []int64{marDep[9701]}); err != nil {
		t.Fatalf("mark mar rec: %v", err)
	}
	if _, err := svc.CompleteBankReconciliation(ctx, env.actor, companyID, marRec.ID); err != nil {
		t.Fatalf("complete mar rec: %v", err)
	}

	// 3. Attempting to commit an earlier March statement (2026-03-15 <= completed 2026-03-31)
	// opening a NEW reconciliation must fail with ErrBankReconciliationConflict.
	lateStaged, _ := stageAndMatchCSV(t, svc, env.actor, companyID, 9701, "late-mar.csv",
		"Date,Description,Amount\n2026-03-15,UNMATCHED,-10.00\n")
	if _, err := svc.CommitBankStatementImport(ctx, env.actor, companyID, ledger.BankStatementCommitInput{
		ImportID:        lateStaged.ID,
		ConfirmWarnings: true,
	}); !errors.Is(err, ledger.ErrBankReconciliationConflict) {
		t.Fatalf("expected ErrBankReconciliationConflict for statement on/before completed rec, got %v", err)
	}
}

// TestBankStatementCommitAuthorizationAndIdempotency verifies live tenant /
// Banking authorization, API key scope boundaries, and idempotency replay &
// clash rules (including replay after the reconciliation is later cancelled).
func TestBankStatementCommitAuthorizationAndIdempotency(t *testing.T) {
	env := newAccountEnv(t)
	svc := ledger.NewService(env.app, env.access)
	ctx := context.Background()
	companyID := env.company.Id

	insertBankRecTestAccount(t, env, env.company, 9801, "1000", "Chequing", "asset", "bank", "debit", "")
	insertBankRecTestAccount(t, env, env.company, 9802, "4000", "Sales", "income", "income", "credit", "")

	_, depLines := postManualEntryForBankRec(t, svc, env, env.company, "2026-07-20", 9801, 9802, 50000, "Suggested dep")
	staged, _ := stageAndMatchCSV(t, svc, env.actor, companyID, 9801, "jul.csv",
		"Date,Description,Amount,Balance\n2026-07-05,DEP,500.00,500.00\n")
	stmtLineID := staged.Lines[0].ID

	// 1. API key scopes: banking:read allowed on Count, denied on Confirm & Commit;
	// bank-reconciliations:write-only denied on Confirm & Commit; banking:write allowed.
	readKey, err := access.NewAPIKeyPrincipal(env.app, "key-read", companyID, []string{"banking:read"})
	if err != nil {
		t.Fatalf("read key: %v", err)
	}
	recOnlyKey, err := access.NewAPIKeyPrincipal(env.app, "key-reconly", companyID, []string{"bank-reconciliations:write"})
	if err != nil {
		t.Fatalf("rec-only key: %v", err)
	}
	writeKey, err := access.NewAPIKeyPrincipal(env.app, "key-write", companyID, []string{"banking:write"})
	if err != nil {
		t.Fatalf("write key: %v", err)
	}

	if _, err := svc.CountBankStatementUnconfirmedSuggestions(ctx, readKey, companyID, staged.ID); err != nil {
		t.Fatalf("banking:read should be allowed on Count: %v", err)
	}
	for _, denied := range []*access.Principal{readKey, recOnlyKey} {
		if _, err := svc.ConfirmBankStatementMatches(ctx, denied, companyID, ledger.BankStatementConfirmMatchesInput{
			ImportID:   staged.ID,
			Selections: []ledger.BankStatementMatchSelection{{StatementLineID: stmtLineID}},
		}); !errors.Is(err, access.ErrPermissionDenied) {
			t.Fatalf("expected ErrPermissionDenied on Confirm for %s, got %v", denied.ActorID, err)
		}
		if _, err := svc.CommitBankStatementImport(ctx, denied, companyID, ledger.BankStatementCommitInput{
			ImportID: staged.ID,
		}); !errors.Is(err, access.ErrPermissionDenied) {
			t.Fatalf("expected ErrPermissionDenied on Commit for %s, got %v", denied.ActorID, err)
		}
	}

	// Custom staff member without SectionBanking is denied live.
	noBankingStaff := env.createStaff("no-banking-commit@example.com")
	env.acceptLegal(noBankingStaff)
	env.addMembership(env.company, noBankingStaff, auth.RoleCustom, []auth.Section{auth.SectionReports})
	if _, err := svc.CommitBankStatementImport(ctx, env.principal(noBankingStaff, env.company), companyID, ledger.BankStatementCommitInput{
		ImportID: staged.ID,
	}); !errors.Is(err, access.ErrSectionForbidden) {
		t.Fatalf("expected ErrSectionForbidden without SectionBanking, got %v", err)
	}

	// 2. Revoked staff membership fails live auth.
	revokedUser := env.createStaff("revoked-commit@example.com")
	env.acceptLegal(revokedUser)
	env.addMembership(env.company, revokedUser, auth.RoleCustom, []auth.Section{auth.SectionBanking})
	revokedPrincipal := env.principal(revokedUser, env.company)
	mem, err := env.app.FindFirstRecordByFilter(
		auth.CollectionCompanyMembers,
		"company = {:company} && user = {:user}",
		dbx.Params{"company": companyID, "user": revokedUser.Id},
	)
	if err != nil {
		t.Fatalf("find membership to revoke: %v", err)
	}
	mem.Set("active", false)
	mem.Set("revoked_at", time.Now().UTC())
	if err := env.app.Save(mem); err != nil {
		t.Fatalf("revoke membership: %v", err)
	}
	if _, err := svc.CommitBankStatementImport(ctx, revokedPrincipal, companyID, ledger.BankStatementCommitInput{
		ImportID: staged.ID,
	}); !errors.Is(err, access.ErrAccessDenied) {
		t.Fatalf("expected ErrAccessDenied for revoked staff, got %v", err)
	}

	// 3. Cross-tenant import ID returns ErrBankStatementImportNotFound.
	otherCompany := env.createCompany("Other Auth Co", "other-auth-co", true)
	otherUser := env.createStaff("other-auth-owner@example.com")
	env.acceptLegal(otherUser)
	env.addMembership(otherCompany, otherUser, auth.RoleOwner, nil)
	if _, err := svc.CommitBankStatementImport(ctx, env.principal(otherUser, otherCompany), otherCompany.Id, ledger.BankStatementCommitInput{
		ImportID: staged.ID,
	}); !errors.Is(err, ledger.ErrBankStatementImportNotFound) {
		t.Fatalf("expected ErrBankStatementImportNotFound cross-tenant, got %v", err)
	}

	// 4. ConfirmBankStatementMatches idempotency: replay returns Replayed=true
	// without duplicate audit rows; different payload clashes.
	confirmIn := ledger.BankStatementConfirmMatchesInput{
		ImportID:       staged.ID,
		Selections:     []ledger.BankStatementMatchSelection{{StatementLineID: stmtLineID, JournalLineID: int64Ptr(depLines[9801])}},
		IdempotencyKey: "idem-confirm-1",
	}
	c1, err := svc.ConfirmBankStatementMatches(ctx, writeKey, companyID, confirmIn)
	if err != nil || c1.Replayed {
		t.Fatalf("first confirm: replayed=%v err=%v", c1.Replayed, err)
	}
	c2, err := svc.ConfirmBankStatementMatches(ctx, writeKey, companyID, confirmIn)
	if err != nil || !c2.Replayed || c2.ConfirmedCount != 1 {
		t.Fatalf("replay confirm: %+v err=%v", c2, err)
	}
	if countAuditActions(t, env.app, companyID, "bank_statement_import.matches_confirmed") != 1 {
		t.Fatalf("confirm replay must not append duplicate audit row")
	}
	clashConfirm := confirmIn
	clashConfirm.Selections = []ledger.BankStatementMatchSelection{{StatementLineID: stmtLineID}}
	if _, err := svc.ConfirmBankStatementMatches(ctx, writeKey, companyID, clashConfirm); !errors.Is(err, ledger.ErrV1IdempotencyClash) {
		t.Fatalf("expected ErrV1IdempotencyClash on confirm clash, got %v", err)
	}

	// 5. CommitBankStatementImport idempotency: replay succeeds even after import
	// is committed AND even after the reconciliation is later cancelled!
	commitIn := ledger.BankStatementCommitInput{
		ImportID:       staged.ID,
		IdempotencyKey: "idem-commit-1",
	}
	cm1, err := svc.CommitBankStatementImport(ctx, writeKey, companyID, commitIn)
	if err != nil || cm1.Replayed {
		t.Fatalf("first commit: replayed=%v err=%v", cm1.Replayed, err)
	}
	cm2, err := svc.CommitBankStatementImport(ctx, writeKey, companyID, commitIn)
	if err != nil || !cm2.Replayed || cm2.Reconciliation.ID != cm1.Reconciliation.ID {
		t.Fatalf("replay commit: %+v err=%v", cm2, err)
	}
	if countAuditActions(t, env.app, companyID, "bank_statement_import.committed") != 1 {
		t.Fatalf("commit replay must not append duplicate audit row")
	}
	// Same key with different payload clashes.
	clashCommit := commitIn
	clashCommit.LeaveUnconfirmed = true
	if _, err := svc.CommitBankStatementImport(ctx, writeKey, companyID, clashCommit); !errors.Is(err, ledger.ErrV1IdempotencyClash) {
		t.Fatalf("expected ErrV1IdempotencyClash on commit clash, got %v", err)
	}
	// Without idempotency key, committing an already-committed import fails with conflict.
	if _, err := svc.CommitBankStatementImport(ctx, writeKey, companyID, ledger.BankStatementCommitInput{
		ImportID: staged.ID,
	}); !errors.Is(err, ledger.ErrBankStatementImportConflict) {
		t.Fatalf("expected ErrBankStatementImportConflict on second commit without key, got %v", err)
	}

	// Replay still works even if the reconciliation was later cancelled.
	if _, err := svc.CancelBankReconciliation(ctx, env.actor, companyID, cm1.Reconciliation.ID); err != nil {
		t.Fatalf("cancel rec: %v", err)
	}
	cm3, err := svc.CommitBankStatementImport(ctx, writeKey, companyID, commitIn)
	if err != nil || !cm3.Replayed || cm3.Reconciliation.ID != cm1.Reconciliation.ID {
		t.Fatalf("replay commit after rec cancel: %+v err=%v", cm3, err)
	}
}
