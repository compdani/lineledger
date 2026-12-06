package ledger_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/audit"
	"github.com/compdani/lineledger/internal/ledger"
)

func TestQuickBooksTrialBalanceMatchesOpeningBalanceOracle(t *testing.T) {
	env := newAccountEnv(t)
	svc := ledger.NewService(env.app, env.access)
	ctx := context.Background()

	// Seed the accounts referenced by opening-balance/trial-balance.csv plus OBE.
	env.insertAccount(t, env.company, 1, "8801", "Operating Account", "asset", "bank", "debit", false)
	env.insertAccount(t, env.company, 2, "1300", "Prepaid Expenses", "asset", "current_asset", "debit", false)
	env.insertAccount(t, env.company, 3, "8810", "Merchant Fees", "expense", "expense", "debit", false)
	env.insertAccount(t, env.company, 4, "6040", "Office Supplies", "expense", "expense", "debit", false)
	env.insertAccount(t, env.company, 5, "2100", "Credit Card", "liability", "credit_card", "credit", false)
	env.insertAccount(t, env.company, 6, "4000", "Sales", "income", "income", "credit", false)
	env.insertAccount(t, env.company, 7, "4900", "Other Income", "income", "other_income", "credit", false)
	env.insertAccount(t, env.company, 8, "3000", "Opening Balance Equity", "equity", "equity", "credit", false)

	rows := []ledger.QuickBooksTrialBalanceRow{
		{Row: 2, AccountCode: "8801", DebitCents: 1200000},
		{Row: 3, AccountCode: "1300", DebitCents: 90000},
		{Row: 4, AccountCode: "8810", DebitCents: 30000},
		{Row: 5, AccountCode: "6040", DebitCents: 100000},
		{Row: 6, AccountCode: "2100", CreditCents: 120000},
		{Row: 7, AccountCode: "4000", CreditCents: 1000000},
		{Row: 8, AccountCode: "4900", DebitCents: 0, CreditCents: 0}, // skipped silently
	}

	preview, err := svc.PreviewQuickBooksTrialBalance(ctx, env.actor, env.company.Id, "2026-07-31", rows)
	if err != nil {
		t.Fatalf("preview: %v", err)
	}
	if !preview.DryRun || !preview.OK() || len(preview.CreatedIDs) != 0 {
		t.Fatalf("preview = %+v", preview)
	}
	if preview.Summary.Rows != 7 || preview.Summary.Accepted != 6 ||
		preview.Summary.TotalDebitCents != 1420000 || preview.Summary.TotalCreditCents != 1120000 ||
		preview.Summary.PlugCents != 300000 {
		t.Fatalf("preview summary = %+v", preview.Summary)
	}
	if len(preview.PreviewRows) != 6 || preview.PreviewRows[0].Debit != "12,000.00" || preview.PreviewRows[5].Credit != "10,000.00" {
		t.Fatalf("preview rows = %+v", preview.PreviewRows)
	}
	if countCompanyAuditRows(t, env.app, env.company.Id) != 0 {
		t.Fatal("preview must not write audit rows")
	}

	committed, err := svc.CommitQuickBooksTrialBalance(ctx, env.actor, env.company.Id, "2026-07-31", rows)
	if err != nil {
		t.Fatalf("commit: %v", err)
	}
	if committed.DryRun || !committed.OK() || len(committed.CreatedIDs) != 1 {
		t.Fatalf("committed = %+v", committed)
	}

	// Opening Balance Equity received credit plug of 300,000 cents (credit-normal -> +300,000).
	obe := accountByCode(t, env.app, env.company.Id, "3000")
	if got := int64(obe.GetFloat("balance_cents")); got != 300000 {
		t.Fatalf("OBE balance_cents = %d, want 300000", got)
	}
	bank := accountByCode(t, env.app, env.company.Id, "8801")
	if got := int64(bank.GetFloat("balance_cents")); got != 1200000 {
		t.Fatalf("8801 balance_cents = %d, want 1200000", got)
	}
	cc := accountByCode(t, env.app, env.company.Id, "2100")
	if got := int64(cc.GetFloat("balance_cents")); got != 120000 {
		t.Fatalf("2100 balance_cents = %d, want 120000", got)
	}

	integrity, err := ledger.CheckIntegrity(ctx, env.app, env.company.Id)
	if err != nil || !integrity.OK || integrity.CheckedEntries != 1 {
		t.Fatalf("integrity = %+v, err=%v", integrity, err)
	}
	auditReport, err := audit.Verify(env.app, env.company.Id)
	// Seven lines include the equity plug. The draft header, its lines and
	// the subsequent posting each contribute their own audit evidence.
	if err != nil || !auditReport.OK || auditReport.CheckedRows != 9 {
		t.Fatalf("audit = %+v, err=%v", auditReport, err)
	}
}

func TestQuickBooksTrialBalanceValidationNonProfitAndAuth(t *testing.T) {
	ctx := context.Background()

	t.Run("missing opening balance equity", func(t *testing.T) {
		env := newAccountEnv(t)
		svc := ledger.NewService(env.app, env.access)
		env.insertAccount(t, env.company, 1, "1000", "Cash", "asset", "bank", "debit", false)

		res, err := svc.CommitQuickBooksTrialBalance(ctx, env.actor, env.company.Id, "2026-07-31", []ledger.QuickBooksTrialBalanceRow{
			{Row: 2, AccountCode: "1000", DebitCents: 1000},
		})
		if err != nil {
			t.Fatalf("err = %v", err)
		}
		if res.OK() || len(res.Errors) != 1 || res.Errors[0].Row != 0 || res.Errors[0].Message != "Missing 'Opening Balance Equity' account." {
			t.Fatalf("res = %+v", res)
		}
	})

	t.Run("blocked control accounts accumulated depreciation and row diagnostics", func(t *testing.T) {
		env := newAccountEnv(t)
		svc := ledger.NewService(env.app, env.access)
		env.insertAccount(t, env.company, 1, "3000", "Opening Balance Net Assets", "equity", "equity", "credit", false)
		env.insertAccount(t, env.company, 2, "1100", "Accounts Receivable", "asset", "accounts_receivable", "debit", true)
		env.insertAccount(t, env.company, 3, "2000", "Accounts Payable", "liability", "accounts_payable", "credit", true)
		env.insertAccount(t, env.company, 4, "1400", "Inventory Asset", "asset", "inventory", "debit", true)
		env.insertAccount(t, env.company, 5, "1510", "Accumulated Depreciation", "asset", "fixed_asset", "debit", false)
		env.insertAccount(t, env.company, 6, "2100", "Credit Card", "liability", "credit_card", "credit", false)

		res, err := svc.CommitQuickBooksTrialBalance(ctx, env.actor, env.company.Id, "2026-07-31", []ledger.QuickBooksTrialBalanceRow{
			{Row: 2, AccountCode: "", DebitCents: 100},
			{Row: 3, AccountCode: "2100", DebitCents: 100, CreditCents: 200},
			{Row: 4, AccountCode: "9999", DebitCents: 100},
			{Row: 5, AccountCode: "1100", DebitCents: 100},
			{Row: 6, AccountCode: "2000", CreditCents: 100},
			{Row: 7, AccountCode: "1400", DebitCents: 100},
			{Row: 8, AccountCode: "1510", CreditCents: 100},
		})
		if err != nil {
			t.Fatalf("err = %v", err)
		}
		if res.OK() || len(res.Errors) != 7 || len(res.CreatedIDs) != 0 {
			t.Fatalf("res = %+v", res)
		}
		if !strings.Contains(res.Errors[3].Message, "Accounts Receivable control account") ||
			!strings.Contains(res.Errors[6].Message, "Fixed Assets import") {
			t.Fatalf("unexpected error messages: %+v", res.Errors)
		}

		// Negative plug (credits > debits) debits Opening Balance Net Assets cleanly.
		okRes, err := svc.CommitQuickBooksTrialBalance(ctx, env.actor, env.company.Id, "2026-07-31", []ledger.QuickBooksTrialBalanceRow{
			{Row: 2, AccountCode: "2100", CreditCents: 25000},
		})
		if err != nil || !okRes.OK() || okRes.Summary.PlugCents != -25000 || len(okRes.CreatedIDs) != 1 {
			t.Fatalf("non-profit negative plug res = %+v, err=%v", okRes, err)
		}
		obe := accountByCode(t, env.app, env.company.Id, "3000")
		if got := int64(obe.GetFloat("balance_cents")); got != -25000 {
			t.Fatalf("OBE balance_cents = %d, want -25000", got)
		}
		integrity, err := ledger.CheckIntegrity(ctx, env.app, env.company.Id)
		if err != nil || !integrity.OK {
			t.Fatalf("integrity = %+v, err=%v", integrity, err)
		}

		if _, err := svc.PreviewQuickBooksTrialBalance(ctx, nil, env.company.Id, "2026-07-31", nil); !errors.Is(err, access.ErrInvalidActor) {
			t.Fatalf("nil actor err = %v", err)
		}
		if _, err := svc.PreviewQuickBooksTrialBalance(ctx, env.actor, env.other.Id, "2026-07-31", nil); !errors.Is(err, access.ErrAccessDenied) {
			t.Fatalf("cross-company err = %v", err)
		}
	})
}
