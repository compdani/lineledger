package ledger_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"ganigeorgiev.com/pocketbase/dbx"

	"github.com/compdani/lineledger/internal/audit"
	"github.com/compdani/lineledger/internal/ledger"
)

func TestBankingAssetsAndFinancialStatements(t *testing.T) {
	env := newAccountEnv(t)
	svc := ledger.NewService(env.app, env.access)
	ctx := context.Background()

	env.insertAccount(t, env.company, 9701, "1000", "Chequing", "asset", "bank", "debit", false)
	env.insertAccount(t, env.company, 9702, "1500", "Equipment", "asset", "fixed_asset", "debit", false)
	env.insertAccount(t, env.company, 9703, "1510", "Accumulated Depreciation", "asset", "fixed_asset", "credit", false)
	env.insertAccount(t, env.company, 9704, "2200", "GST/HST Payable", "liability", "tax_payable", "credit", true)
	env.insertAccount(t, env.company, 9705, "3100", "Owner Equity", "equity", "equity", "credit", false)
	env.insertAccount(t, env.company, 9706, "3900", "Retained Earnings", "equity", "retained_earnings", "credit", true)
	env.insertAccount(t, env.company, 9707, "4000", "Sales", "income", "income", "credit", false)
	env.insertAccount(t, env.company, 9708, "4900", "Gain/Loss on Disposal", "income", "other_income", "credit", false)
	env.insertAccount(t, env.company, 9709, "5000", "COGS", "expense", "cost_of_goods_sold", "debit", true)
	env.insertAccount(t, env.company, 9710, "6100", "Bank Fees", "expense", "expense", "debit", false)
	env.insertAccount(t, env.company, 9711, "6900", "Depreciation Expense", "expense", "other_expense", "debit", false)

	// 1. Signed Deposit (+100,000 sales, -2,500 bank fee -> net 97,500 into Chequing).
	dep, err := svc.SaveDeposit(ctx, env.actor, env.company.Id, ledger.DepositInput{
		BankAccountID: 9701, DepositDate: "2026-01-05", Memo: "Stripe payout",
		Lines: []ledger.BankingLineInput{
			{AccountID: 9707, Description: "Gross sales", AmountCents: 100000},
			{AccountID: 9710, Description: "Processing fee", AmountCents: -2500},
		},
	})
	if err != nil || dep.AmountCents != 97500 {
		t.Fatalf("save deposit = %+v, err=%v", dep, err)
	}
	created, err := env.app.FindFirstRecordByFilter("ll_audit_rows", "company = {:company} && action = 'deposit.created'",
		dbx.Params{"company": env.company.Id})
	if err != nil {
		t.Fatalf("legacy deposit creation audit: %v", err)
	}
	var payload struct {
		Attributes struct {
			AmountCents int64 `json:"amount_cents"`
		}
	}
	if err := json.Unmarshal([]byte(created.GetString("payload")), &payload); err != nil || payload.Attributes.AmountCents != 97500 {
		t.Fatalf("legacy deposit audit amount = %d: %v, payload %s", payload.Attributes.AmountCents, err, created.GetString("payload"))
	}
	if _, err := svc.PostDeposit(ctx, env.actor, env.company.Id, dep.ID); err != nil {
		t.Fatalf("post deposit: %v", err)
	}

	// 2. Repeated cheque numbers allowed (two cheques numbered "1001").
	chq1, err := svc.SaveCheque(ctx, env.actor, env.company.Id, ledger.ChequeInput{
		BankAccountID: 9701, PayeeName: "Supplier A", ChequeNo: "1001", ChequeDate: "2026-01-10",
		Memo:  "Office move",
		Lines: []ledger.BankingLineInput{{AccountID: 9709, Description: "Materials", AmountCents: 30000}},
	})
	if err != nil {
		t.Fatalf("save cheque 1: %v", err)
	}
	if _, err := svc.PostCheque(ctx, env.actor, env.company.Id, chq1.ID); err != nil {
		t.Fatalf("post cheque 1: %v", err)
	}
	chq2, err := svc.SaveCheque(ctx, env.actor, env.company.Id, ledger.ChequeInput{
		BankAccountID: 9701, PayeeName: "Equipment Co", ChequeNo: "1001", ChequeDate: "2026-01-12",
		Lines: []ledger.BankingLineInput{{AccountID: 9702, Description: "Laptop", AmountCents: 24000}},
	})
	if err != nil {
		t.Fatalf("save cheque 2 (repeated cheque_no): %v", err)
	}
	if _, err := svc.PostCheque(ctx, env.actor, env.company.Id, chq2.ID); err != nil {
		t.Fatalf("post cheque 2: %v", err)
	}

	// 3. Account Register on Chequing: +97500 - 30000 - 24000 = 43500.
	reg, err := svc.AccountRegister(ctx, env.actor, env.company.Id, 9701, "2026-01-01", "2026-01-31", "")
	if err != nil || len(reg.Entries) != 3 || reg.ClosingBalanceCents != 43500 {
		t.Fatalf("register = %+v, err=%v", reg, err)
	}
	// BankLineMemo::forSource: the label plus the operator memo.
	wantBankMemos := []string{"Deposit: Stripe payout", "Cheque 1001: Office move", "Cheque 1001"}
	for i, want := range wantBankMemos {
		if reg.Entries[i].Memo != want {
			t.Fatalf("bank memo %d = %q, want %q (entries=%+v)", i, reg.Entries[i].Memo, want, reg.Entries)
		}
	}
	// Reposts rebuild the same journal from the new document memo.
	if _, err := svc.V1UpdateDeposit(ctx, env.actor, env.company.Id, ledger.V1DepositSaveInput{
		DepositID: dep.ID, BankAccountID: 9701, DepositNo: dep.DepositNo, DepositDate: "2026-01-05",
		Memo: "Stripe payout corrected",
		Lines: []ledger.V1DepositLineInput{
			{AccountID: 9707, Description: "Gross sales", AmountCents: 100000, AmountSet: true},
			{AccountID: 9710, Description: "Processing fee", AmountCents: -2500, AmountSet: true},
		},
	}); err != nil {
		t.Fatalf("repost deposit: %v", err)
	}
	if _, err := svc.V1UpdateCheque(ctx, env.actor, env.company.Id, ledger.V1ChequeSaveInput{
		ChequeID: chq1.ID, BankAccountID: 9701, ChequeNo: "1001", ChequeDate: "2026-01-10",
		PayeeName: "Supplier A", Memo: "Office move corrected",
		Lines: []ledger.V1ChequeLineInput{{AccountID: 9709, Description: "Materials", AmountCents: 30000}},
	}); err != nil {
		t.Fatalf("repost cheque: %v", err)
	}
	reg, err = svc.AccountRegister(ctx, env.actor, env.company.Id, 9701, "2026-01-01", "2026-01-31", "")
	if err != nil || len(reg.Entries) != 3 ||
		reg.Entries[0].Memo != "Deposit: Stripe payout corrected" ||
		reg.Entries[1].Memo != "Cheque 1001: Office move corrected" {
		t.Fatalf("reposted bank memos = %+v, err=%v", reg.Entries, err)
	}

	// Transfers use the composed label on both legs.
	env.insertAccount(t, env.company, 9712, "1010", "Savings", "asset", "bank", "debit", false)
	transfer, err := svc.SaveTransfer(ctx, env.actor, env.company.Id, ledger.TransferInput{
		TransferDate: "2026-01-20", FromAccountID: 9701, ToAccountID: 9712,
		FromAmountCents: 1000, ToAmountCents: 1000, Memo: "Reserve move",
	})
	if err != nil {
		t.Fatalf("save transfer: %v", err)
	}
	if _, err := svc.PostTransfer(ctx, env.actor, env.company.Id, transfer.ID); err != nil {
		t.Fatalf("post transfer: %v", err)
	}
	for _, account := range []int64{9701, 9712} {
		got, err := svc.AccountRegister(ctx, env.actor, env.company.Id, account, "2026-01-01", "2026-01-31", "")
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, entry := range got.Entries {
			if entry.Memo == "Transfer "+transfer.TransferNo+": Reserve move" {
				found = true
			}
		}
		if !found {
			t.Fatalf("transfer memo missing on account %d: %+v", account, got.Entries)
		}
	}

	// 4. Fixed Asset: register -> idempotent monthly depreciation (2026-01: 24000/12 = 2000) -> repeat no-op -> dispose for 25000 (NBV 22000 -> gain 3000).
	asset, err := svc.SaveAsset(ctx, env.actor, env.company.Id, ledger.AssetInput{
		Name: "Laptop", AssetAccountID: 9702, AccumDepreciationAccountID: 9703, DepreciationExpenseAcctID: 9711,
		AcquiredDate: "2026-01-12", CostCents: 24000, SalvageValueCents: 0, UsefulLifeMonths: 12,
	})
	if err != nil {
		t.Fatalf("save asset: %v", err)
	}
	storedAsset := documentByNumber(t, env.app, env.company.Id, ledger.CollectionAssets, "asset_no", asset.AssetNo)
	if !storedAsset.GetBool("is_active") {
		t.Fatal("asset created by staff is inactive")
	}
	storedAsset.Set("status", "sold")
	if err := env.app.Save(storedAsset); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.PostAssetDepreciation(ctx, env.actor, env.company.Id, asset.ID, "2026-01"); !errors.Is(err, ledger.ErrDocumentConflict) {
		t.Fatalf("depreciation on a retired asset returned %v", err)
	}
	storedAsset.Set("status", "active")
	if err := env.app.Save(storedAsset); err != nil {
		t.Fatal(err)
	}
	dep1, err := svc.PostAssetDepreciation(ctx, env.actor, env.company.Id, asset.ID, "2026-01")
	if err != nil || dep1.AlreadyPosted || dep1.AmountCents != 2000 || dep1.Asset.NetBookValueCents != 22000 {
		t.Fatalf("depreciate pass 1 = %+v, err=%v", dep1, err)
	}
	dep2, err := svc.PostAssetDepreciation(ctx, env.actor, env.company.Id, asset.ID, "2026-01")
	if err != nil || !dep2.AlreadyPosted {
		t.Fatalf("depreciate pass 2 must be idempotent, got %+v err=%v", dep2, err)
	}
	disp, err := svc.DisposeAsset(ctx, env.actor, env.company.Id, asset.ID, ledger.AssetDisposalInput{
		DisposalDate: "2026-02-01", ProceedsCents: 25000, ProceedsAccountID: 9701, GainLossAccountID: 9708,
	})
	if err != nil || disp.GainLossCents != 3000 || disp.Asset.Status != "disposed" {
		t.Fatalf("dispose = %+v, err=%v", disp, err)
	}
	disposedAsset := documentByNumber(t, env.app, env.company.Id, ledger.CollectionAssets, "asset_no", asset.AssetNo)
	if disposedAsset.GetString("disposed_at") != "2026-02-01" {
		t.Fatalf("asset disposal date = %q", disposedAsset.GetString("disposed_at"))
	}

	// 5. Profit & Loss (2026-01-01 to 2026-02-28):
	// Income = 100000 (Sales) + 3000 (Gain) = 103000
	// COGS = 30000 -> Gross Profit = 73000
	// Expenses = 2500 (Bank Fees) + 2000 (Dep) = 4500 -> Net Income = 68500
	pnl, err := svc.ProfitAndLoss(ctx, env.actor, env.company.Id, "2026-01-01", "2026-02-28")
	if err != nil || pnl.TotalIncomeCents != 103000 || pnl.TotalCOGSCents != 30000 || pnl.GrossProfitCents != 73000 || pnl.TotalExpensesCents != 4500 || pnl.NetIncomeCents != 68500 {
		t.Fatalf("P&L = %+v, err=%v", pnl, err)
	}

	// 6. Balance Sheet as of 2026-02-28:
	// Assets = Chequing (43500 + 25000 = 68500), Liabilities = 0, Equity = CurrentNetIncome (68500), Balanced = true!
	bs, err := svc.BalanceSheet(ctx, env.actor, env.company.Id, "2026-02-28")
	if err != nil || !bs.Balanced || bs.TotalAssetsCents != 68500 || bs.TotalEquityCents != 68500 || bs.CurrentNetIncomeCents != 68500 {
		t.Fatalf("Balance Sheet = %+v, err=%v", bs, err)
	}

	// 7. Integrity & audit chain.
	integrity, err := ledger.CheckIntegrity(ctx, env.app, env.company.Id)
	if err != nil || !integrity.OK {
		t.Fatalf("integrity = %+v, err=%v", integrity, err)
	}
	auditRep, err := audit.Verify(env.app, env.company.Id)
	if err != nil || !auditRep.OK {
		t.Fatalf("audit = %+v, err=%v", auditRep, err)
	}
}
