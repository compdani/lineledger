package ledger_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/audit"
	"github.com/compdani/lineledger/internal/ledger"
	"github.com/compdani/lineledger/internal/quickbooks"
)

func TestQuickBooksWizardLifecycleModeSwitchBindingRollbackAndLocks(t *testing.T) {
	env := newAccountEnv(t)
	svc := ledger.NewService(env.app, env.access)
	ctx := context.Background()

	// 1. Start defaults to opening_balance and latest fiscal year-end conversion date.
	run, err := svc.StartOrResumeQuickBooksMigration(ctx, env.actor, env.company.Id, "", "")
	if err != nil {
		t.Fatalf("start migration: %v", err)
	}
	if run.Mode != ledger.QuickBooksModeOpeningBalance || run.Status != ledger.QuickBooksStatusInProgress ||
		run.CurrentStep != 1 || run.StepKey != "setup" || len(run.Steps) != 12 || !run.Fresh ||
		!run.OpenInvoicesUseOriginalDate || !run.OpenBillsUseOriginalDate ||
		run.AutoCreateAccounts || !run.LinkContactNames || run.ReconstructDocuments {
		t.Fatalf("unexpected default run: %+v", run)
	}

	// 2. While fresh, switching to full_history is honored.
	run, err = svc.StartOrResumeQuickBooksMigration(ctx, env.actor, env.company.Id, ledger.QuickBooksModeFullHistory, "")
	if err != nil {
		t.Fatalf("switch to full_history: %v", err)
	}
	if run.Mode != ledger.QuickBooksModeFullHistory || len(run.Steps) != 9 || run.Revision != 2 {
		t.Fatalf("switched run = %+v", run)
	}

	// Update setup options (history_start_date, auto_create_accounts).
	histDate := "2024-01-01"
	autoCreate := true
	run, err = svc.UpdateQuickBooksMigrationSetup(ctx, env.actor, env.company.Id, ledger.QuickBooksMigrationSetupInput{
		HistoryStartDate:   &histDate,
		AutoCreateAccounts: &autoCreate,
	})
	if err != nil {
		t.Fatalf("update setup: %v", err)
	}
	if run.HistoryStartDate != "2024-01-01" || !run.AutoCreateAccounts || run.Revision != 3 {
		t.Fatalf("updated run = %+v", run)
	}

	// 3. Step-bound commit binds mode, step, revision, file fingerprint, and options.
	calls := 0
	binding := ledger.QuickBooksStepBinding{
		Step:             "chart_of_accounts",
		ExpectedRevision: run.Revision,
		IdempotencyKey:   "chart-commit-1",
		FileSHA256:       strings.Repeat("a", 64),
		Options:          map[string]any{"format": "template"},
	}
	raw1, replayed1, err := svc.CommitQuickBooksStepBound(ctx, env.actor, env.company.Id, binding, func(txApp core.App, tenant *access.AuthorizedTenant, r *core.Record) (any, error) {
		calls++
		return map[string]any{"created": 5}, nil
	})
	if err != nil || replayed1 || calls != 1 {
		t.Fatalf("first bound commit: err=%v replayed=%v calls=%d", err, replayed1, calls)
	}

	// Exact replay returns stored outcome without re-running callback.
	raw2, replayed2, err := svc.CommitQuickBooksStepBound(ctx, env.actor, env.company.Id, binding, func(txApp core.App, tenant *access.AuthorizedTenant, r *core.Record) (any, error) {
		calls++
		return map[string]any{"created": 999}, nil
	})
	if err != nil || !replayed2 || calls != 1 || string(raw2) != string(raw1) {
		t.Fatalf("replayed bound commit: err=%v replayed=%v calls=%d raw1=%s raw2=%s", err, replayed2, calls, raw1, raw2)
	}

	// Same key with changed file fingerprint must fail with ErrJournalConflict.
	badBinding := binding
	badBinding.FileSHA256 = strings.Repeat("b", 64)
	if _, _, err := svc.CommitQuickBooksStepBound(ctx, env.actor, env.company.Id, badBinding, func(txApp core.App, tenant *access.AuthorizedTenant, r *core.Record) (any, error) {
		return nil, nil
	}); !errors.Is(err, ledger.ErrJournalConflict) {
		t.Fatalf("mismatched fingerprint err = %v, want ErrJournalConflict", err)
	}

	// Once a step past setup is committed, switching mode is ignored by StartOrResume
	// and rejected by UpdateSetup.
	resumed, err := svc.StartOrResumeQuickBooksMigration(ctx, env.actor, env.company.Id, ledger.QuickBooksModeOpeningBalance, "")
	if err != nil || resumed.Mode != ledger.QuickBooksModeFullHistory || resumed.Fresh {
		t.Fatalf("committed run must not switch mode: %+v, err=%v", resumed, err)
	}
	obMode := ledger.QuickBooksModeOpeningBalance
	if _, err := svc.UpdateQuickBooksMigrationSetup(ctx, env.actor, env.company.Id, ledger.QuickBooksMigrationSetupInput{
		Mode: &obMode,
	}); !errors.Is(err, ledger.ErrJournalConflict) {
		t.Fatalf("mode switch after commit err = %v, want ErrJournalConflict", err)
	}

	// Skip optional step and jump back without losing committed results.
	skipped, err := svc.SkipQuickBooksMigrationStep(ctx, env.actor, env.company.Id, "customers")
	if err != nil || skipped.StepResults["chart_of_accounts"] == nil || skipped.StepResults["customers"] == nil {
		t.Fatalf("skip step = %+v, err=%v", skipped, err)
	}
	jumped, err := svc.JumpToQuickBooksMigrationStep(ctx, env.actor, env.company.Id, 2)
	if err != nil || jumped.CurrentStep != 2 || jumped.StepKey != "chart_of_accounts" {
		t.Fatalf("jump = %+v, err=%v", jumped, err)
	}

	// 4. Full-history rollback removes ONLY replay-owned entries, preserves manual entries,
	// rebuilds account balances, and is repeat-safe.
	cash, err := svc.SaveAccount(ctx, env.actor, env.company.Id, ledger.AccountInput{
		Code: "102", Name: "Bank of Montreal", Subtype: "bank", Active: true,
	})
	if err != nil {
		t.Fatalf("create bank account: %v", err)
	}
	rev, err := svc.SaveAccount(ctx, env.actor, env.company.Id, ledger.AccountInput{
		Code: "703", Name: "Funeral Services Revenue", Subtype: "income", Active: true,
	})
	if err != nil {
		t.Fatalf("create revenue account: %v", err)
	}

	// Post one manual entry (must survive rollback!).
	draft, err := svc.Execute(ctx, env.actor, env.company.Id, ledger.Command{
		Action:         ledger.ActionCreateDraft,
		IdempotencyKey: "manual-keep-1",
		Date:           "2024-01-01",
		Memo:           "Manual entry to preserve",
		Lines: []ledger.LineInput{
			{AccountID: cash.ID, DebitCents: 50000},
			{AccountID: rev.ID, CreditCents: 50000},
		},
	})
	if err != nil {
		t.Fatalf("create manual draft: %v", err)
	}
	if _, err := svc.Execute(ctx, env.actor, env.company.Id, ledger.Command{
		Action:         ledger.ActionPost,
		EntryID:        draft.EntryID,
		Revision:       draft.Revision,
		IdempotencyKey: "manual-keep-post-1",
	}); err != nil {
		t.Fatalf("post manual entry: %v", err)
	}

	// Replay QuickBooks transactions on top.
	listingBytes := openQuickBooksFixture(t, "full-history-journal-csv", "account-listing.csv")
	hints, _ := quickbooks.ParseTypeHints(strings.NewReader(string(listingBytes)))
	csv2024 := openQuickBooksFixture(t, "full-history-journal-csv", "journal-2024.csv")
	replayRes, err := svc.CommitQuickBooksReplay(ctx, env.actor, env.company.Id, []ledger.QuickBooksReplaySource{
		journalCSVSource(csv2024),
	}, ledger.QuickBooksReplayOptions{
		AutoCreateAccounts: true,
		TypeHints:          hints,
	})
	if err != nil || !replayRes.OK() || replayRes.Summary.Committed != 6 {
		t.Fatalf("replay 2024 = %+v, err=%v", replayRes, err)
	}

	// Roll back full-history replay: only the 6 replay entries are removed; manual $500 stays!
	removed, err := svc.RollbackQuickBooksFullHistory(ctx, env.actor, env.company.Id)
	if err != nil || removed != 6 {
		t.Fatalf("rollback removed=%d err=%v, want 6", removed, err)
	}
	// Repeat rollback is safe and removes 0.
	removedAgain, err := svc.RollbackQuickBooksFullHistory(ctx, env.actor, env.company.Id)
	if err != nil || removedAgain != 0 {
		t.Fatalf("repeat rollback removed=%d err=%v, want 0", removedAgain, err)
	}

	bankRec := accountByCode(t, env.app, env.company.Id, "102")
	if got := int64(bankRec.GetFloat("balance_cents")); got != 50000 {
		t.Fatalf("bank balance after rollback = %d, want 50000 (manual entry preserved)", got)
	}
	integrity, err := ledger.CheckIntegrity(ctx, env.app, env.company.Id)
	if err != nil || !integrity.OK || integrity.CheckedEntries != 1 {
		t.Fatalf("integrity after rollback = %+v, err=%v", integrity, err)
	}

	// 5. Finalize full-history with lockBooks=false leaves lock_date empty; re-run & lockBooks=true locks at history_start_date.
	finOpen, err := svc.FinalizeQuickBooksMigration(ctx, env.actor, env.company.Id, false)
	if err != nil || finOpen.Status != ledger.QuickBooksStatusCompleted {
		t.Fatalf("finalize open = %+v, err=%v", finOpen, err)
	}
	comp, err := env.app.FindRecordById("companies", env.company.Id)
	if err != nil || comp.GetString("lock_date") != "" {
		t.Fatalf("default full-history finalize must leave lock_date empty, got %q", comp.GetString("lock_date"))
	}

	// Restart full_history and finalize with explicit lockBooks=true.
	if _, err := svc.StartOrResumeQuickBooksMigration(ctx, env.actor, env.company.Id, ledger.QuickBooksModeFullHistory, ""); err != nil {
		t.Fatalf("restart full_history: %v", err)
	}
	if _, err := svc.UpdateQuickBooksMigrationSetup(ctx, env.actor, env.company.Id, ledger.QuickBooksMigrationSetupInput{
		HistoryStartDate: &histDate,
	}); err != nil {
		t.Fatalf("set history_start_date: %v", err)
	}
	if _, err := svc.FinalizeQuickBooksMigration(ctx, env.actor, env.company.Id, true); err != nil {
		t.Fatalf("finalize locked: %v", err)
	}
	comp, _ = env.app.FindRecordById("companies", env.company.Id)
	if comp.GetString("lock_date") != "2024-01-01" {
		t.Fatalf("explicit lock_date = %q, want 2024-01-01", comp.GetString("lock_date"))
	}

	// 6. Opening-balance abandon preserves committed entries; opening-balance finalize locks at conversion_date.
	comp.Set("lock_date", "")
	_ = env.app.Save(comp)
	if _, err := svc.StartOrResumeQuickBooksMigration(ctx, env.actor, env.company.Id, ledger.QuickBooksModeOpeningBalance, "2026-07-31"); err != nil {
		t.Fatalf("start opening balance: %v", err)
	}
	abandoned, removedOB, err := svc.AbandonQuickBooksMigration(ctx, env.actor, env.company.Id)
	if err != nil || abandoned.Status != ledger.QuickBooksStatusAbandoned || removedOB != 0 {
		t.Fatalf("abandon opening balance = %+v removed=%d err=%v", abandoned, removedOB, err)
	}
	if _, err := svc.StartOrResumeQuickBooksMigration(ctx, env.actor, env.company.Id, ledger.QuickBooksModeOpeningBalance, "2026-07-31"); err != nil {
		t.Fatalf("restart opening balance: %v", err)
	}
	if _, err := svc.FinalizeQuickBooksMigration(ctx, env.actor, env.company.Id, false); err != nil {
		t.Fatalf("finalize opening balance: %v", err)
	}
	comp, _ = env.app.FindRecordById("companies", env.company.Id)
	if comp.GetString("lock_date") != "2026-07-31" {
		t.Fatalf("opening balance lock_date = %q, want 2026-07-31", comp.GetString("lock_date"))
	}

	// Audit chain must verify end-to-end across all journal, account, rollback, abandon, and finalize events.
	auditRep, err := audit.Verify(env.app, env.company.Id)
	if err != nil || !auditRep.OK {
		t.Fatalf("audit verify = %+v, err=%v", auditRep, err)
	}
	_ = json.Valid(raw1)
}
