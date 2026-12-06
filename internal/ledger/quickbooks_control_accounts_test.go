package ledger_test

import (
	"context"
	"errors"
	"testing"

	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/audit"
	"github.com/compdani/lineledger/internal/ledger"
)

func TestQuickBooksControlAccountsMappingAndRetyping(t *testing.T) {
	env := newAccountEnv(t)
	svc := ledger.NewService(env.app, env.access)
	ctx := context.Background()

	// Seed default system accounts and imported QuickBooks candidates.
	env.insertAccount(t, env.company, 1, "1100", "Accounts Receivable", "asset", "accounts_receivable", "debit", true)
	env.insertAccount(t, env.company, 2, "2000", "Accounts Payable", "liability", "accounts_payable", "credit", true)
	env.insertAccount(t, env.company, 3, "1200", "Undeposited Funds", "asset", "undeposited_funds", "debit", true)
	env.insertAccount(t, env.company, 4, "2200", "Sales Tax Payable", "liability", "tax_payable", "credit", true)
	env.insertAccount(t, env.company, 5, "2300", "Employee Reimbursements Payable", "liability", "current_liability", "credit", true)
	env.insertAccount(t, env.company, 6, "1400", "Inventory Asset", "asset", "inventory", "debit", true)
	env.insertAccount(t, env.company, 7, "5000", "Cost of Goods Sold", "expense", "cost_of_goods_sold", "debit", true)
	env.insertAccount(t, env.company, 8, "3900", "Retained Earnings", "equity", "retained_earnings", "credit", true)
	env.insertAccount(t, env.company, 9, "3000", "Opening Balance Equity", "equity", "equity", "credit", false)

	// Imported QB accounts to remap onto.
	env.insertAccount(t, env.company, 10, "8802", "Trade Receivables", "asset", "accounts_receivable", "debit", false)
	env.insertAccount(t, env.company, 11, "3950", "QB Retained Earnings", "equity", "equity", "credit", false)
	env.insertAccount(t, env.company, 12, "3050", "QB Opening Equity", "equity", "equity", "credit", false)

	// Other company's account (must be rejected on remap).
	env.insertAccount(t, env.other, 13, "1100", "Other AR", "asset", "accounts_receivable", "debit", true)

	state, err := svc.GetQuickBooksControlAccounts(ctx, env.actor, env.company.Id)
	if err != nil {
		t.Fatalf("get control accounts: %v", err)
	}
	if len(state.Roles) != 9 || len(state.Candidates) != 12 {
		t.Fatalf("roles=%d candidates=%d", len(state.Roles), len(state.Candidates))
	}
	if state.Mapping["accounts_receivable"] == nil || state.Mapping["accounts_receivable"].ID != 1 ||
		state.Mapping["retained_earnings"] == nil || state.Mapping["retained_earnings"].ID != 8 ||
		state.Mapping["opening_balance_equity"] == nil || state.Mapping["opening_balance_equity"].ID != 9 {
		t.Fatalf("unexpected initial mapping: %+v", state.Mapping)
	}

	// Duplicate account across roles must be rejected before writing.
	if _, err := svc.CommitQuickBooksControlAccounts(ctx, env.actor, env.company.Id, map[string]int64{
		"accounts_receivable": 10,
		"accounts_payable":    10,
	}); !errors.Is(err, ledger.ErrInvalidAccount) {
		t.Fatalf("duplicate role err = %v, want ErrInvalidAccount", err)
	}

	// Cross-company account must be rejected.
	if _, err := svc.CommitQuickBooksControlAccounts(ctx, env.actor, env.company.Id, map[string]int64{
		"accounts_receivable": 13,
	}); !errors.Is(err, ledger.ErrAccountNotFound) {
		t.Fatalf("cross-company account err = %v, want ErrAccountNotFound", err)
	}

	// Remap AR (same subtype), Retained Earnings (retype equity -> retained_earnings),
	// and Opening Balance Equity (name-based swap with " (replaced)" suffix).
	updated, err := svc.CommitQuickBooksControlAccounts(ctx, env.actor, env.company.Id, map[string]int64{
		"accounts_receivable":    10,
		"retained_earnings":      11,
		"opening_balance_equity": 12,
	})
	if err != nil {
		t.Fatalf("commit control accounts: %v", err)
	}
	if updated.Mapping["accounts_receivable"].ID != 10 || !updated.Mapping["accounts_receivable"].System {
		t.Fatalf("AR mapping = %+v", updated.Mapping["accounts_receivable"])
	}
	if updated.Mapping["retained_earnings"].ID != 11 || updated.Mapping["retained_earnings"].Subtype != "retained_earnings" || !updated.Mapping["retained_earnings"].System {
		t.Fatalf("RE mapping = %+v", updated.Mapping["retained_earnings"])
	}
	if updated.Mapping["opening_balance_equity"].ID != 12 || updated.Mapping["opening_balance_equity"].Name != "Opening Balance Equity" {
		t.Fatalf("OBE mapping = %+v", updated.Mapping["opening_balance_equity"])
	}

	oldAR := accountByCode(t, env.app, env.company.Id, "1100")
	if oldAR.GetBool("is_system") {
		t.Fatal("previous AR account must be demoted")
	}
	oldRE := accountByCode(t, env.app, env.company.Id, "3900")
	if oldRE.GetBool("is_system") {
		t.Fatal("previous Retained Earnings account must be demoted")
	}
	oldOBE := accountByCode(t, env.app, env.company.Id, "3000")
	if oldOBE.GetString("name") != "Opening Balance Equity (replaced)" {
		t.Fatalf("previous OBE name = %q, want replaced suffix", oldOBE.GetString("name"))
	}

	auditCount := countCompanyAuditRows(t, env.app, env.company.Id)
	if auditCount != 6 {
		t.Fatalf("audit rows = %d, want 6 (3 demotions + 3 promotions)", auditCount)
	}

	// Repeat-safe: committing the same mapping again is a no-op with zero new audit rows.
	if _, err := svc.CommitQuickBooksControlAccounts(ctx, env.actor, env.company.Id, map[string]int64{
		"accounts_receivable":    10,
		"retained_earnings":      11,
		"opening_balance_equity": 12,
	}); err != nil {
		t.Fatalf("repeat commit: %v", err)
	}
	if got := countCompanyAuditRows(t, env.app, env.company.Id); got != auditCount {
		t.Fatalf("repeat commit wrote extra audit rows: %d -> %d", auditCount, got)
	}

	auditReport, err := audit.Verify(env.app, env.company.Id)
	if err != nil || !auditReport.OK || auditReport.CheckedRows != int64(auditCount) {
		t.Fatalf("audit report = %+v, err=%v", auditReport, err)
	}

	if _, err := svc.GetQuickBooksControlAccounts(ctx, nil, env.company.Id); !errors.Is(err, access.ErrInvalidActor) {
		t.Fatalf("nil actor err = %v", err)
	}
	if _, err := svc.GetQuickBooksControlAccounts(ctx, env.actor, env.other.Id); !errors.Is(err, access.ErrAccessDenied) {
		t.Fatalf("cross-company err = %v", err)
	}
}
