package ledger_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/audit"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/ledger"
)

func insertBankRecTestAccount(t *testing.T, env *accountEnv, company *core.Record, pubID int64, code, name, typ, subtype, normal, currency string) *core.Record {
	t.Helper()
	rec := env.insertAccount(t, company, pubID, code, name, typ, subtype, normal, false)
	if currency != "" {
		rec.Set("currency_code", currency)
		if err := env.app.Save(rec); err != nil {
			t.Fatalf("set currency_code on account %d: %v", pubID, err)
		}
	}
	return rec
}

func postManualEntryForBankRec(t *testing.T, svc *ledger.Service, env *accountEnv, company *core.Record, date string, debitAcc, creditAcc int64, cents ledger.Cents, memo string) (int64, map[int64]int64) {
	t.Helper()
	ctx := context.Background()
	res, err := svc.V1CreateJournalEntry(ctx, env.actor, company.Id, ledger.V1JournalSaveInput{
		Post:      true,
		EntryDate: date,
		Memo:      memo,
		Lines: []ledger.V1JournalLineInput{
			{AccountID: debitAcc, DebitCents: cents},
			{AccountID: creditAcc, CreditCents: cents},
		},
	})
	if err != nil {
		t.Fatalf("post manual entry %q: %v", memo, err)
	}
	return res.EntryID, journalLinePublicIDsByAccount(t, env.app, company.Id, res.EntryID)
}

func journalLinePublicIDsByAccount(t *testing.T, app core.App, companyID string, entryPubID int64) map[int64]int64 {
	t.Helper()
	type row struct {
		LineID    int64 `db:"line_id"`
		AccountID int64 `db:"account_id"`
	}
	var rows []row
	if err := app.DB().NewQuery(`
		SELECT jl.public_id AS line_id, a.public_id AS account_id
		FROM journal_lines AS jl
		INNER JOIN journal_entries AS je ON je.id = jl.journal_entry AND je.company = jl.company
		INNER JOIN accounts AS a ON a.id = jl.account AND a.company = jl.company
		WHERE jl.company = {:company} AND je.public_id = {:entry}
	`).Bind(dbx.Params{"company": companyID, "entry": entryPubID}).All(&rows); err != nil {
		t.Fatalf("lookup journal line ids for entry %d: %v", entryPubID, err)
	}
	out := make(map[int64]int64, len(rows))
	for _, r := range rows {
		out[r.AccountID] = r.LineID
	}
	return out
}

func findJournalLineRecord(t *testing.T, app core.App, companyID string, linePubID int64) *core.Record {
	t.Helper()
	rec, err := app.FindFirstRecordByFilter(
		ledger.CollectionJournalLines,
		"company = {:company} && public_id = {:id}",
		dbx.Params{"company": companyID, "id": linePubID},
	)
	if err != nil {
		t.Fatalf("find journal line %d: %v", linePubID, err)
	}
	return rec
}

func TestBankReconciliationBlocksSubledgerVoidUntilUndo(t *testing.T) {
	env := newAccountEnv(t)
	svc := ledger.NewService(env.app, env.access)
	ctx := context.Background()
	company := env.company.Id
	bank := insertBankRecTestAccount(t, env, env.company, 8101, "1000", "Chequing", "asset", "bank", "debit", "")
	insertBankRecTestAccount(t, env, env.company, 8102, "4000", "Sales", "income", "income", "credit", "")

	deposit, err := svc.SaveDeposit(ctx, env.actor, company, ledger.DepositInput{
		BankAccountID: 8101, DepositDate: "2026-04-10",
		Lines: []ledger.BankingLineInput{{AccountID: 8102, AmountCents: 5000}},
	})
	if err != nil {
		t.Fatal(err)
	}
	posted, err := svc.PostDeposit(ctx, env.actor, company, deposit.ID)
	if err != nil {
		t.Fatal(err)
	}
	bankLine := journalLinePublicIDsByAccount(t, env.app, company, posted.JournalEntryID)[8101]
	rec, err := svc.BeginBankReconciliation(ctx, env.actor, company, ledger.BankReconciliationBeginInput{
		AccountID: 8101, StatementDate: "2026-04-30", EndingBalanceCents: 5000,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ReplaceBankReconciliationMarkedLines(ctx, env.actor, company, rec.ID, []int64{bankLine}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CompleteBankReconciliation(ctx, env.actor, company, rec.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.VoidDeposit(ctx, env.actor, company, deposit.ID); !errors.Is(err, ledger.ErrJournalConflict) {
		t.Fatalf("void of reconciled deposit: %v", err)
	}
	current, err := env.app.FindRecordById(ledger.CollectionAccounts, bank.Id)
	if err != nil || current.GetInt64("balance_cents") != 5000 {
		t.Fatalf("rejected void altered bank balance: %v", err)
	}

	if _, err := svc.UndoBankReconciliation(ctx, env.actor, company, rec.ID); err != nil {
		t.Fatal(err)
	}
	voided, err := svc.VoidDeposit(ctx, env.actor, company, deposit.ID)
	if err != nil || voided.Status != "voided" {
		t.Fatalf("void after undo: %+v, %v", voided, err)
	}
	originalID := findJournalLineRecord(t, env.app, company, bankLine).GetString("journal_entry")
	original, err := env.app.FindRecordById(ledger.CollectionJournalEntries, originalID)
	if err != nil {
		t.Fatal(err)
	}
	reversal, err := env.app.FindRecordById(ledger.CollectionJournalEntries, original.GetString("reversed_by_entry"))
	if err != nil || reversal.GetString("reverses_entry") != originalID {
		t.Fatalf("deposit journal and reversal are not linked in both directions: %v", err)
	}
}

func TestBankReconciliationFullLifecycleAndJournalLocks(t *testing.T) {
	env := newAccountEnv(t)
	svc := ledger.NewService(env.app, env.access)
	ctx := context.Background()

	bank1 := insertBankRecTestAccount(t, env, env.company, 8101, "1000", "Operating Chequing", "asset", "bank", "debit", "")
	bank2 := insertBankRecTestAccount(t, env, env.company, 8102, "1010", "Savings", "asset", "bank", "debit", "")
	cc := insertBankRecTestAccount(t, env, env.company, 8103, "2100", "Corporate Visa", "liability", "credit_card", "credit", "")
	income := insertBankRecTestAccount(t, env, env.company, 8104, "4000", "Sales", "income", "income", "credit", "")
	interestInc := insertBankRecTestAccount(t, env, env.company, 8105, "4900", "Interest Income", "income", "other_income", "credit", "")
	bankFees := insertBankRecTestAccount(t, env, env.company, 8106, "6010", "Bank Charges", "expense", "expense", "debit", "")

	// Post three entries on bank1 and one on bank2.
	depEntryID, depLines := postManualEntryForBankRec(t, svc, env, env.company, "2026-04-10", 8101, 8104, 10000, "April sale")
	depBankLineID := depLines[8101]

	unclearedEntryID, _ := postManualEntryForBankRec(t, svc, env, env.company, "2026-04-12", 8101, 8104, 2500, "Uncleared deposit")
	legacyEntryID, legacyLines := postManualEntryForBankRec(t, svc, env, env.company, "2026-04-08", 8106, 8101, 2000, "Legacy cleared payment")
	legacyBankLineID := legacyLines[8101]
	legacyLineRec := findJournalLineRecord(t, env.app, env.company.Id, legacyBankLineID)
	legacyLineRec.Set("cleared_at", time.Now().UTC())
	if err := env.app.Save(legacyLineRec); err != nil {
		t.Fatalf("mark legacy cleared: %v", err)
	}
	_ = legacyEntryID

	bank2EntryID, bank2Lines := postManualEntryForBankRec(t, svc, env, env.company, "2026-04-14", 8102, 8104, 4000, "Savings transfer")
	bank2LineID := bank2Lines[8102]

	// Record bank1 balance before opening reconciliation: 10000 + 2500 - 2000 = 10500.
	reloadedBank1, err := env.app.FindRecordById(ledger.CollectionAccounts, bank1.Id)
	if err != nil {
		t.Fatal(err)
	}
	balanceBeforeRec := int64(reloadedBank1.GetFloat("balance_cents"))
	if balanceBeforeRec != 10500 {
		t.Fatalf("bank1 balance before rec = %d, want 10500", balanceBeforeRec)
	}

	// Non-bank / non-credit-card account is refused.
	if _, err := svc.BeginBankReconciliation(ctx, env.actor, env.company.Id, ledger.BankReconciliationBeginInput{
		AccountID:          8104, // income
		StatementDate:      "2026-04-30",
		EndingBalanceCents: 0,
	}); err == nil {
		t.Fatal("expected income account to be rejected for bank reconciliation")
	}

	// Begin reconciliation on bank1 with service charge (-500) and interest (+100).
	// Expected balanced ending = 0 (beginning) + 10000 (dep) - 2000 (legacy) - 500 (sc) + 100 (int) = 7600.
	rec, err := svc.BeginBankReconciliation(ctx, env.actor, env.company.Id, ledger.BankReconciliationBeginInput{
		AccountID:          8101,
		StatementDate:      "2026-04-30",
		EndingBalanceCents: 7600,
		ServiceCharge:      &ledger.BankReconciliationAdjustmentInput{Cents: 500, AccountID: 8106},
		InterestEarned:     &ledger.BankReconciliationAdjustmentInput{Cents: 100, AccountID: 8105},
	})
	if err != nil {
		t.Fatalf("begin bank reconciliation: %v", err)
	}
	if rec.Status != ledger.BankReconciliationStatusInProgress || rec.BeginningBalanceCents != 0 || rec.EndingBalanceCents != 7600 {
		t.Fatalf("unexpected begin result: %+v", rec)
	}
	if rec.ServiceChargeEntryID == nil || rec.InterestEarnedEntryID == nil {
		t.Fatalf("expected service charge and interest entries to be posted: %+v", rec)
	}
	// Auto-marked lines must include service charge bank line, interest bank line, and legacy cleared line (3 lines).
	if len(rec.MarkedLineIDs) != 3 {
		t.Fatalf("expected 3 auto-marked lines, got %v", rec.MarkedLineIDs)
	}
	if rec.ClearedBalanceCents != -2400 || rec.DifferenceCents != 10000 {
		t.Fatalf("cleared=%d diff=%d, want -2400 / 10000", rec.ClearedBalanceCents, rec.DifferenceCents)
	}

	// Second in-progress reconciliation on the same account is refused.
	if _, err := svc.BeginBankReconciliation(ctx, env.actor, env.company.Id, ledger.BankReconciliationBeginInput{
		AccountID:          8101,
		StatementDate:      "2026-05-31",
		EndingBalanceCents: 7600,
	}); !errors.Is(err, ledger.ErrBankReconciliationAlreadyInProgress) {
		t.Fatalf("duplicate in-progress err = %v, want ErrBankReconciliationAlreadyInProgress", err)
	}

	// Another bank account (and credit card) in the same company CAN open concurrently.
	ccRec, err := svc.BeginBankReconciliation(ctx, env.actor, env.company.Id, ledger.BankReconciliationBeginInput{
		AccountID:          8103,
		StatementDate:      "2026-04-30",
		EndingBalanceCents: 0,
	})
	if err != nil {
		t.Fatalf("begin credit card reconciliation: %v", err)
	}
	if _, err := svc.CancelBankReconciliation(ctx, env.actor, env.company.Id, ccRec.ID); err != nil {
		t.Fatalf("cancel credit card reconciliation: %v", err)
	}
	_ = cc
	_ = bank2
	_ = income
	_ = interestInc
	_ = bankFees

	// Service-charge entry is source-linked and cannot be edited/voided manually.
	if _, err := svc.V1DeleteOrVoidJournalEntry(ctx, env.actor, env.company.Id, ledger.V1JournalActionInput{
		EntryID: *rec.ServiceChargeEntryID,
	}); !errors.Is(err, ledger.ErrV1SourceLinked) {
		t.Fatalf("expected service charge entry void to fail as source-linked, got %v", err)
	}

	// The one source-linked kind the general journal may edit: a reconciliation
	// adjustment keeps its accounts and amounts, but its header date and memo can
	// be corrected. The reconciliation's stored adjustment date follows.
	scEntry, err := env.app.FindFirstRecordByFilter(ledger.CollectionJournalEntries,
		"company = {:c} && public_id = {:id}", dbx.Params{"c": env.company.Id, "id": *rec.ServiceChargeEntryID})
	if err != nil {
		t.Fatal(err)
	}
	scLinesBefore, err := env.app.FindRecordsByFilter(ledger.CollectionJournalLines, "journal_entry = {:e}", "", 0, 0, dbx.Params{"e": scEntry.Id})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Execute(ctx, env.actor, env.company.Id, ledger.Command{
		Action:   ledger.ActionUpdate,
		EntryID:  *rec.ServiceChargeEntryID,
		Revision: int64(scEntry.GetFloat("revision")),
		Date:     "2026-04-15",
		Memo:     "Corrected bank fee date",
	}); err != nil {
		t.Fatalf("edit reconciliation adjustment header: %v", err)
	}
	updatedSC, err := env.app.FindFirstRecordByFilter(ledger.CollectionJournalEntries,
		"company = {:c} && id = {:id}", dbx.Params{"c": env.company.Id, "id": scEntry.Id})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(updatedSC.GetString("entry_date"), "2026-04-15") || updatedSC.GetString("memo") != "Corrected bank fee date" {
		t.Fatalf("updated adjustment header = date %q memo %q", updatedSC.GetString("entry_date"), updatedSC.GetString("memo"))
	}
	scLinesAfter, err := env.app.FindRecordsByFilter(ledger.CollectionJournalLines, "journal_entry = {:e}", "", 0, 0, dbx.Params{"e": scEntry.Id})
	if err != nil || len(scLinesAfter) != len(scLinesBefore) {
		t.Fatalf("adjustment lines changed: before=%d after=%d err=%v", len(scLinesBefore), len(scLinesAfter), err)
	}
	freshRec, err := svc.GetBankReconciliation(ctx, env.actor, env.company.Id, rec.ID)
	if err != nil || !strings.HasPrefix(freshRec.ServiceChargeDate, "2026-04-15") {
		t.Fatalf("reconciliation service charge date = %q, err=%v", freshRec.ServiceChargeDate, err)
	}

	// Attempting to mark a journal line from bank2 on bank1's reconciliation fails.
	if _, err := svc.ReplaceBankReconciliationMarkedLines(ctx, env.actor, env.company.Id, rec.ID, []int64{bank2LineID}); err == nil {
		t.Fatal("expected bank2 line to be rejected on bank1 reconciliation")
	}

	// Incomplete / out-of-balance completion fails and leaves status in_progress.
	_, err = svc.CompleteBankReconciliation(ctx, env.actor, env.company.Id, rec.ID)
	var oob *ledger.BankReconciliationOutOfBalanceError
	if !errors.As(err, &oob) || oob.DifferenceCents != 10000 {
		t.Fatalf("expected out-of-balance 10000, got %v", err)
	}

	// Mark the April deposit line. While still in_progress, manual editing of depEntryID is STILL allowed!
	rec, err = svc.ToggleBankReconciliationMark(ctx, env.actor, env.company.Id, rec.ID, depBankLineID)
	if err != nil {
		t.Fatalf("toggle mark deposit: %v", err)
	}
	if rec.ClearedBalanceCents != 7600 || rec.DifferenceCents != 0 {
		t.Fatalf("after marking deposit: cleared=%d diff=%d, want 7600 / 0", rec.ClearedBalanceCents, rec.DifferenceCents)
	}

	// Verify depEntryID is still editable while rec is in_progress (note: replacing lines creates new line IDs,
	// so re-mark the new bank line afterward).
	if _, err := svc.V1UpdateJournalEntry(ctx, env.actor, env.company.Id, ledger.V1JournalSaveInput{
		EntryID:   depEntryID,
		EntryDate: "2026-04-10",
		Memo:      "April sale (edited before completion)",
		Lines: []ledger.V1JournalLineInput{
			{AccountID: 8101, DebitCents: 10000},
			{AccountID: 8104, CreditCents: 10000},
		},
	}); err != nil {
		t.Fatalf("editing marked-but-uncompleted journal entry should succeed, got %v", err)
	}
	newDepBankLineID := journalLinePublicIDsByAccount(t, env.app, env.company.Id, depEntryID)[8101]
	newMarked := make([]int64, 0, len(rec.MarkedLineIDs))
	for _, id := range rec.MarkedLineIDs {
		if id == depBankLineID {
			newMarked = append(newMarked, newDepBankLineID)
		} else {
			newMarked = append(newMarked, id)
		}
	}
	rec, err = svc.ReplaceBankReconciliationMarkedLines(ctx, env.actor, env.company.Id, rec.ID, newMarked)
	if err != nil {
		t.Fatalf("replace marked lines with updated deposit line: %v", err)
	}

	// Complete the balanced reconciliation!
	completed, err := svc.CompleteBankReconciliation(ctx, env.actor, env.company.Id, rec.ID)
	if err != nil {
		t.Fatalf("complete bank reconciliation: %v", err)
	}
	if completed.Status != ledger.BankReconciliationStatusCompleted || completed.CompletedAt == "" || completed.CompletedByUser != env.actor.ActorID {
		t.Fatalf("unexpected completed result: %+v", completed)
	}

	// Deposit bank line now has cleared_at and bank_reconciliation stamped.
	stampedDepLine := findJournalLineRecord(t, env.app, env.company.Id, newDepBankLineID)
	if stampedDepLine.GetString("cleared_at") == "" || stampedDepLine.GetString("bank_reconciliation") != completed.RecordID {
		t.Fatalf("deposit line not stamped: cleared_at=%q rec=%q want %q", stampedDepLine.GetString("cleared_at"), stampedDepLine.GetString("bank_reconciliation"), completed.RecordID)
	}

	// Completed reconciliation cannot be updated or completed again.
	if _, err := svc.ReplaceBankReconciliationMarkedLines(ctx, env.actor, env.company.Id, completed.ID, newMarked); !errors.Is(err, ledger.ErrBankReconciliationConflict) {
		t.Fatalf("updating completed rec err = %v, want conflict", err)
	}
	if _, err := svc.CompleteBankReconciliation(ctx, env.actor, env.company.Id, completed.ID); !errors.Is(err, ledger.ErrBankReconciliationConflict) {
		t.Fatalf("re-completing rec err = %v, want conflict", err)
	}

	// Journal editing AND voiding of reconciled entry are now BLOCKED (both v1 and Execute kernel).
	if _, err := svc.V1UpdateJournalEntry(ctx, env.actor, env.company.Id, ledger.V1JournalSaveInput{
		EntryID:   depEntryID,
		EntryDate: "2026-04-10",
		Memo:      "Try overwrite reconciled",
		Lines: []ledger.V1JournalLineInput{
			{AccountID: 8101, DebitCents: 9999},
			{AccountID: 8104, CreditCents: 9999},
		},
	}); !errors.Is(err, ledger.ErrV1ReconciledLocked) {
		t.Fatalf("expected ErrV1ReconciledLocked on update, got %v", err)
	}
	if _, err := svc.V1DeleteOrVoidJournalEntry(ctx, env.actor, env.company.Id, ledger.V1JournalActionInput{
		EntryID: depEntryID,
	}); !errors.Is(err, ledger.ErrV1ReconciledLocked) {
		t.Fatalf("expected ErrV1ReconciledLocked on void, got %v", err)
	}
	depEntryRec, err := env.app.FindFirstRecordByFilter(ledger.CollectionJournalEntries, "company = {:c} && public_id = {:id}", dbx.Params{"c": env.company.Id, "id": depEntryID})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Execute(ctx, env.actor, env.company.Id, ledger.Command{
		Action:          ledger.ActionVoid,
		EntryID:         depEntryID,
		Revision:        int64(depEntryRec.GetFloat("revision")),
		ConfirmWarnings: true,
	}); !errors.Is(err, ledger.ErrJournalConflict) {
		t.Fatalf("expected ErrJournalConflict on Execute void, got %v", err)
	}

	// Uncleared entry dated inside the reconciled period CAN still be edited and voided,
	// and bank2's entry is unaffected.
	if _, err := svc.V1UpdateJournalEntry(ctx, env.actor, env.company.Id, ledger.V1JournalSaveInput{
		EntryID:   unclearedEntryID,
		EntryDate: "2026-04-12",
		Memo:      "Uncleared deposit edited",
		Lines: []ledger.V1JournalLineInput{
			{AccountID: 8101, DebitCents: 2600},
			{AccountID: 8104, CreditCents: 2600},
		},
	}); err != nil {
		t.Fatalf("editing uncleared entry inside reconciled period failed: %v", err)
	}
	if _, err := svc.V1DeleteOrVoidJournalEntry(ctx, env.actor, env.company.Id, ledger.V1JournalActionInput{
		EntryID: bank2EntryID,
	}); err != nil {
		t.Fatalf("voiding entry on another bank account failed: %v", err)
	}

	// Start a second reconciliation: beginning balance seeds from 7600!
	// Marking a line already claimed by completed rec #1 is refused.
	rec2, err := svc.BeginBankReconciliation(ctx, env.actor, env.company.Id, ledger.BankReconciliationBeginInput{
		AccountID:          8101,
		StatementDate:      "2026-05-31",
		EndingBalanceCents: 7600,
	})
	if err != nil {
		t.Fatalf("begin second reconciliation: %v", err)
	}
	if rec2.BeginningBalanceCents != 7600 || rec2.DifferenceCents != 0 {
		t.Fatalf("rec2 beginning=%d diff=%d, want 7600 / 0", rec2.BeginningBalanceCents, rec2.DifferenceCents)
	}
	if _, err := svc.ReplaceBankReconciliationMarkedLines(ctx, env.actor, env.company.Id, rec2.ID, []int64{newDepBankLineID}); err == nil {
		t.Fatal("expected marking a line already claimed by completed rec #1 to fail")
	}
	completed2, err := svc.CompleteBankReconciliation(ctx, env.actor, env.company.Id, rec2.ID)
	if err != nil {
		t.Fatalf("complete second reconciliation: %v", err)
	}

	// Undoing the OLDER completed rec (#1) is refused while #2 exists.
	if _, err := svc.UndoBankReconciliation(ctx, env.actor, env.company.Id, completed.ID); !errors.Is(err, ledger.ErrBankReconciliationNotLatest) {
		t.Fatalf("undo non-latest rec err = %v, want ErrBankReconciliationNotLatest", err)
	}

	// Undo #2, then undo #1.
	if _, err := svc.UndoBankReconciliation(ctx, env.actor, env.company.Id, completed2.ID); err != nil {
		t.Fatalf("undo rec2: %v", err)
	}
	undoRes, err := svc.UndoBankReconciliation(ctx, env.actor, env.company.Id, completed.ID)
	if err != nil {
		t.Fatalf("undo rec1: %v", err)
	}
	if !undoRes.WasCompleted || undoRes.ServiceChargeReversalID == 0 || undoRes.InterestEarnedReversalID == 0 {
		t.Fatalf("unexpected undo result: %+v", undoRes)
	}

	// Lines are un-cleared & un-stamped, adjustment entries are voided, and bank1 balance is restored (+100 from uncleared edit).
	unstampedDepLine := findJournalLineRecord(t, env.app, env.company.Id, newDepBankLineID)
	if unstampedDepLine.GetString("cleared_at") != "" || unstampedDepLine.GetString("bank_reconciliation") != "" {
		t.Fatalf("deposit line still stamped after undo: cleared_at=%q rec=%q", unstampedDepLine.GetString("cleared_at"), unstampedDepLine.GetString("bank_reconciliation"))
	}
	reloadedBank1, _ = env.app.FindRecordById(ledger.CollectionAccounts, bank1.Id)
	if got := int64(reloadedBank1.GetFloat("balance_cents")); got != balanceBeforeRec+100 {
		t.Fatalf("bank1 balance after undo = %d, want %d", got, balanceBeforeRec+100)
	}

	// Previously locked manual entry can now be voided!
	if _, err := svc.V1DeleteOrVoidJournalEntry(ctx, env.actor, env.company.Id, ledger.V1JournalActionInput{
		EntryID: depEntryID,
	}); err != nil {
		t.Fatalf("voiding entry after reconciliation undo failed: %v", err)
	}

	// Verify full ledger integrity and audit chain!
	integrity, err := ledger.CheckIntegrity(ctx, env.app, env.company.Id)
	if err != nil || !integrity.OK {
		t.Fatalf("integrity check failed: ok=%v err=%v issues=%+v", integrity.OK, err, integrity.Issues)
	}
	auditRep, err := audit.Verify(env.app, env.company.Id)
	if err != nil || !auditRep.OK {
		t.Fatalf("audit verify failed: ok=%v err=%v", auditRep.OK, err)
	}
}

func TestBankReconciliationUpdateDetailsAndUntickedServiceCharge(t *testing.T) {
	env := newAccountEnv(t)
	svc := ledger.NewService(env.app, env.access)
	ctx := context.Background()

	insertBankRecTestAccount(t, env, env.company, 8201, "1000", "Chequing", "asset", "bank", "debit", "")
	insertBankRecTestAccount(t, env, env.company, 8202, "6010", "Bank Fees", "expense", "expense", "debit", "")
	insertBankRecTestAccount(t, env, env.company, 8203, "4900", "Interest", "income", "other_income", "credit", "")

	rec, err := svc.BeginBankReconciliation(ctx, env.actor, env.company.Id, ledger.BankReconciliationBeginInput{
		AccountID:          8201,
		StatementDate:      "2026-04-30",
		EndingBalanceCents: -1000,
		ServiceCharge:      &ledger.BankReconciliationAdjustmentInput{Cents: 1500, Date: "2026-04-30", AccountID: 8202},
		InterestEarned:     &ledger.BankReconciliationAdjustmentInput{Cents: 500, Date: "2026-04-30", AccountID: 8203},
	})
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	origSCEntryID := *rec.ServiceChargeEntryID
	origIntEntryID := *rec.InterestEarnedEntryID

	// Re-saving unchanged adjustments leaves GL entries untouched.
	updated, err := svc.UpdateBankReconciliationDetails(ctx, env.actor, env.company.Id, ledger.BankReconciliationUpdateDetailsInput{
		ReconciliationID:      rec.ID,
		StatementDate:         "2026-04-30",
		BeginningBalanceCents: 0,
		EndingBalanceCents:    -1500,
		ServiceCharge:         &ledger.BankReconciliationAdjustmentInput{Cents: 1500, Date: "2026-04-30", AccountID: 8202},
		InterestEarned:        &ledger.BankReconciliationAdjustmentInput{Cents: 500, Date: "2026-04-30", AccountID: 8203},
	})
	if err != nil {
		t.Fatalf("update unchanged details: %v", err)
	}
	if *updated.ServiceChargeEntryID != origSCEntryID || *updated.InterestEarnedEntryID != origIntEntryID {
		t.Fatalf("unchanged adjustments churned GL entries: sc %d->%d int %d->%d", origSCEntryID, *updated.ServiceChargeEntryID, origIntEntryID, *updated.InterestEarnedEntryID)
	}

	// Replacing service charge (1500 -> 2000) and removing interest reverses old entries, unstamps old lines, posts new charge.
	oldSCBankLineID := journalLinePublicIDsByAccount(t, env.app, env.company.Id, origSCEntryID)[8201]
	updated, err = svc.UpdateBankReconciliationDetails(ctx, env.actor, env.company.Id, ledger.BankReconciliationUpdateDetailsInput{
		ReconciliationID:      rec.ID,
		StatementDate:         "2026-04-30",
		BeginningBalanceCents: 0,
		EndingBalanceCents:    0,
		ServiceCharge:         &ledger.BankReconciliationAdjustmentInput{Cents: 2000, Date: "2026-04-30", AccountID: 8202},
		InterestEarned:        nil,
	})
	if err != nil {
		t.Fatalf("replace adjustments: %v", err)
	}
	if updated.ServiceChargeEntryID == nil || *updated.ServiceChargeEntryID == origSCEntryID || updated.InterestEarnedEntryID != nil {
		t.Fatalf("unexpected replaced adjustment state: %+v", updated)
	}
	oldSCBankLine := findJournalLineRecord(t, env.app, env.company.Id, oldSCBankLineID)
	if oldSCBankLine.GetString("cleared_at") != "" || oldSCBankLine.GetString("bank_reconciliation") != "" {
		t.Fatalf("replaced service charge bank line stayed stamped")
	}

	// Untick the new service charge line and complete with ending_balance_cents=0:
	// the unticked service charge line must be unstamped on completion.
	newSCBankLineID := journalLinePublicIDsByAccount(t, env.app, env.company.Id, *updated.ServiceChargeEntryID)[8201]
	updated, err = svc.ReplaceBankReconciliationMarkedLines(ctx, env.actor, env.company.Id, rec.ID, []int64{})
	if err != nil {
		t.Fatalf("clear marked lines: %v", err)
	}
	if _, err := svc.CompleteBankReconciliation(ctx, env.actor, env.company.Id, updated.ID); err != nil {
		t.Fatalf("complete with unticked charge: %v", err)
	}
	newSCBankLine := findJournalLineRecord(t, env.app, env.company.Id, newSCBankLineID)
	if newSCBankLine.GetString("cleared_at") != "" || newSCBankLine.GetString("bank_reconciliation") != "" {
		t.Fatalf("unticked service charge line stayed stamped after completion")
	}

	integrity, err := ledger.CheckIntegrity(ctx, env.app, env.company.Id)
	if err != nil || !integrity.OK {
		t.Fatalf("integrity failed: %+v err=%v", integrity, err)
	}
}

func TestBankReconciliationForeignCurrencyAndAtomicRollback(t *testing.T) {
	env := newAccountEnv(t)
	svc := ledger.NewService(env.app, env.access)
	ctx := context.Background()

	usdBank := insertBankRecTestAccount(t, env, env.company, 8301, "1015", "USD Chequing", "asset", "bank", "debit", "USD")
	insertBankRecTestAccount(t, env, env.company, 8302, "4000", "Sales", "income", "income", "credit", "")
	insertBankRecTestAccount(t, env, env.company, 8303, "6010", "Bank Fees", "expense", "expense", "debit", "")

	// Missing FX rate for a USD service charge must fail atomically with no rec or lines persisted.
	if _, err := svc.BeginBankReconciliation(ctx, env.actor, env.company.Id, ledger.BankReconciliationBeginInput{
		AccountID:          8301,
		StatementDate:      "2026-02-28",
		EndingBalanceCents: -500,
		ServiceCharge:      &ledger.BankReconciliationAdjustmentInput{Cents: 500, Date: "2026-02-15", AccountID: 8303},
	}); !errors.Is(err, ledger.ErrMissingExchangeRate) {
		t.Fatalf("expected ErrMissingExchangeRate, got %v", err)
	}
	if recs, err := env.app.FindRecordsByFilter(ledger.CollectionBankReconciliations, "company = {:c}", "", 0, 0, dbx.Params{"c": env.company.Id}); err != nil || len(recs) != 0 {
		t.Fatalf("failed begin left behind %d recs (err=%v)", len(recs), err)
	}

	// Set manual USD->CAD rate 1.35 on 2026-03-01.
	if _, err := svc.SetManualExchangeRate(ctx, env.actor, env.company.Id, ledger.ManualExchangeRateInput{
		ForeignCurrency: "USD",
		Rate:            "1.35",
		RateDate:        "2026-03-01",
	}); err != nil {
		t.Fatalf("set manual rate: %v", err)
	}

	// Post a 1,000.00 USD deposit at 1.40 -> 1,400.00 CAD home cents.
	depRes, err := svc.V1CreateJournalEntry(ctx, env.actor, env.company.Id, ledger.V1JournalSaveInput{
		Post:      true,
		EntryDate: "2026-03-05",
		Memo:      "USD deposit",
		Lines: []ledger.V1JournalLineInput{
			{AccountID: 8301, DebitCents: 140000, CurrencyCode: "USD", FXRate: "1.40", ForeignDebitCents: 100000},
			{AccountID: 8302, CreditCents: 140000},
		},
	})
	if err != nil {
		t.Fatalf("post USD deposit: %v", err)
	}
	usdDepLineID := journalLinePublicIDsByAccount(t, env.app, env.company.Id, depRes.EntryID)[8301]

	// Attempting to reconcile against home CAD cents (140,000) fails out-of-balance by 40,000 USD cents.
	badRec, err := svc.BeginBankReconciliation(ctx, env.actor, env.company.Id, ledger.BankReconciliationBeginInput{
		AccountID:          8301,
		StatementDate:      "2026-03-31",
		EndingBalanceCents: 140000,
	})
	if err != nil {
		t.Fatalf("begin bad USD rec: %v", err)
	}
	badRec, err = svc.ReplaceBankReconciliationMarkedLines(ctx, env.actor, env.company.Id, badRec.ID, []int64{usdDepLineID})
	if err != nil {
		t.Fatalf("mark USD deposit: %v", err)
	}
	if badRec.ClearedBalanceCents != 100000 || badRec.DifferenceCents != 40000 {
		t.Fatalf("USD cleared=%d diff=%d, want 100000 / 40000", badRec.ClearedBalanceCents, badRec.DifferenceCents)
	}
	if _, err := svc.CompleteBankReconciliation(ctx, env.actor, env.company.Id, badRec.ID); !errors.Is(err, ledger.ErrBankReconciliationOutOfBalance) {
		t.Fatalf("expected out of balance for CAD ending on USD account, got %v", err)
	}
	if _, err := svc.CancelBankReconciliation(ctx, env.actor, env.company.Id, badRec.ID); err != nil {
		t.Fatalf("cancel bad USD rec: %v", err)
	}

	// Reconcile in USD: +100,000 USD deposit - 500 USD fee (675 CAD at 1.35) = 99,500 USD.
	rec, err := svc.BeginBankReconciliation(ctx, env.actor, env.company.Id, ledger.BankReconciliationBeginInput{
		AccountID:          8301,
		StatementDate:      "2026-03-31",
		EndingBalanceCents: 99500,
		ServiceCharge:      &ledger.BankReconciliationAdjustmentInput{Cents: 500, Date: "2026-03-31", AccountID: 8303},
	})
	if err != nil {
		t.Fatalf("begin USD rec: %v", err)
	}
	feeBankLineID := journalLinePublicIDsByAccount(t, env.app, env.company.Id, *rec.ServiceChargeEntryID)[8301]
	feeBankLine := findJournalLineRecord(t, env.app, env.company.Id, feeBankLineID)
	if int64(feeBankLine.GetFloat("credit_cents")) != 675 || int64(feeBankLine.GetFloat("foreign_credit_cents")) != 500 || feeBankLine.GetString("currency_code") != "USD" {
		t.Fatalf("unexpected USD service charge line: credit=%v fCredit=%v cc=%q", feeBankLine.GetFloat("credit_cents"), feeBankLine.GetFloat("foreign_credit_cents"), feeBankLine.GetString("currency_code"))
	}

	rec, err = svc.MarkBankReconciliationLines(ctx, env.actor, env.company.Id, rec.ID, []int64{usdDepLineID})
	if err != nil {
		t.Fatalf("mark USD deposit: %v", err)
	}
	if rec.ClearedBalanceCents != 99500 || rec.DifferenceCents != 0 {
		t.Fatalf("USD rec cleared=%d diff=%d, want 99500 / 0", rec.ClearedBalanceCents, rec.DifferenceCents)
	}
	if _, err := svc.CompleteBankReconciliation(ctx, env.actor, env.company.Id, rec.ID); err != nil {
		t.Fatalf("complete USD rec: %v", err)
	}
	reloadedUSD, _ := env.app.FindRecordById(ledger.CollectionAccounts, usdBank.Id)
	if got := int64(reloadedUSD.GetFloat("balance_cents")); got != 140000-675 {
		t.Fatalf("USD account home balance = %d, want %d", got, 140000-675)
	}

	integrity, err := ledger.CheckIntegrity(ctx, env.app, env.company.Id)
	if err != nil || !integrity.OK {
		t.Fatalf("integrity failed: %+v err=%v", integrity, err)
	}
}

func TestBankReconciliationCrossCompanyIsolation(t *testing.T) {
	env := newAccountEnv(t)
	svc := ledger.NewService(env.app, env.access)
	ctx := context.Background()

	otherCompany := env.createCompany("Second Co", "second-co", true)
	otherStaff := env.createStaff("other-bankrec@example.test")
	env.acceptLegal(otherStaff)
	env.addMembership(otherCompany, otherStaff, auth.RoleOwner, nil)
	otherActor := env.principal(otherStaff, otherCompany)

	insertBankRecTestAccount(t, env, env.company, 8401, "1000", "Co1 Bank", "asset", "bank", "debit", "")
	insertBankRecTestAccount(t, env, otherCompany, 8402, "1000", "Co2 Bank", "asset", "bank", "debit", "")
	insertBankRecTestAccount(t, env, otherCompany, 8403, "4000", "Co2 Sales", "income", "income", "credit", "")

	// Co1 cannot begin a reconciliation using Co2's bank account.
	if _, err := svc.BeginBankReconciliation(ctx, env.actor, env.company.Id, ledger.BankReconciliationBeginInput{
		AccountID:          8402,
		StatementDate:      "2026-04-30",
		EndingBalanceCents: 0,
	}); err == nil {
		t.Fatal("expected cross-company account to be rejected")
	}

	// Post an entry in Co2 and verify Co1 cannot mark Co2's line ID.
	depRes, err := svc.V1CreateJournalEntry(ctx, otherActor, otherCompany.Id, ledger.V1JournalSaveInput{
		Post:      true,
		EntryDate: "2026-04-10",
		Memo:      "Co2 sale",
		Lines: []ledger.V1JournalLineInput{
			{AccountID: 8402, DebitCents: 5000},
			{AccountID: 8403, CreditCents: 5000},
		},
	})
	if err != nil {
		t.Fatalf("post co2 entry: %v", err)
	}
	co2LineID := journalLinePublicIDsByAccount(t, env.app, otherCompany.Id, depRes.EntryID)[8402]

	rec, err := svc.BeginBankReconciliation(ctx, env.actor, env.company.Id, ledger.BankReconciliationBeginInput{
		AccountID:          8401,
		StatementDate:      "2026-04-30",
		EndingBalanceCents: 0,
	})
	if err != nil {
		t.Fatalf("begin co1 rec: %v", err)
	}
	if _, err := svc.ReplaceBankReconciliationMarkedLines(ctx, env.actor, env.company.Id, rec.ID, []int64{co2LineID}); err == nil {
		t.Fatal("expected Co2 journal line to be rejected on Co1 reconciliation")
	}
	if _, err := svc.GetBankReconciliation(ctx, otherActor, otherCompany.Id, rec.ID); !errors.Is(err, ledger.ErrBankReconciliationNotFound) {
		t.Fatalf("expected ErrBankReconciliationNotFound across tenants, got %v", err)
	}
}
