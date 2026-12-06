package ledger_test

import (
	"context"
	"errors"
	"testing"

	"ganigeorgiev.com/pocketbase/dbx"

	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/audit"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/ledger"
)

func TestBankStatementForeignBillPaymentOpenBillsSettlementMultiBillAndVoid(t *testing.T) {
	env := newAccountEnv(t)
	svc := ledger.NewService(env.app, env.access)
	ctx := context.Background()
	companyID := env.company.Id

	env.company.Set("currency_code", "CAD")
	if err := env.app.Save(env.company); err != nil {
		t.Fatalf("set company CAD: %v", err)
	}

	cadBank := insertBankRecTestAccount(t, env, env.company, 9601, "1000", "CAD Chequing", "asset", "bank", "debit", "")
	usdBank := insertBankRecTestAccount(t, env, env.company, 9602, "1015", "USD Chequing", "asset", "bank", "debit", "USD")
	usdCard := insertBankRecTestAccount(t, env, env.company, 9603, "2115", "USD Visa", "liability", "credit_card", "credit", "USD")
	insertSystemControlAccount(t, env.app, env.company, 9604, "1100", "Accounts Receivable", "asset", "accounts_receivable", "debit")
	apCAD := insertSystemControlAccount(t, env.app, env.company, 9605, "2000", "Accounts Payable", "liability", "accounts_payable", "credit")
	insertSystemControlAccount(t, env.app, env.company, 9606, "2150", "Employee Reimbursements Payable", "liability", "current_liability", "credit")
	insertBankRecTestAccount(t, env, env.company, 9607, "6010", "Cloud Hosting", "expense", "expense", "debit", "")
	_ = cadBank

	// Enable USD and EUR on company (creates 2000-USD AP, 2000-EUR AP, 7990 Exchange Gain or Loss, 7991 Unrealized Gain or Loss).
	usdCurr, err := svc.EnableCompanyCurrency(ctx, env.actor, companyID, "USD")
	if err != nil {
		t.Fatalf("EnableCompanyCurrency(USD): %v", err)
	}
	if _, err := svc.EnableCompanyCurrency(ctx, env.actor, companyID, "EUR"); err != nil {
		t.Fatalf("EnableCompanyCurrency(EUR): %v", err)
	}
	usdAP, err := env.app.FindFirstRecordByFilter(
		ledger.CollectionAccounts,
		"company = {:c} && public_id = {:id}",
		dbx.Params{"c": companyID, "id": usdCurr.APAccountID},
	)
	if err != nil {
		t.Fatalf("find USD AP: %v", err)
	}
	fxAcc, err := env.app.FindFirstRecordByFilter(
		ledger.CollectionAccounts,
		"company = {:c} && public_id = {:id}",
		dbx.Params{"c": companyID, "id": usdCurr.ExchangeGainLossAccountID},
	)
	if err != nil {
		t.Fatalf("find Exchange Gain or Loss account: %v", err)
	}

	// Dual vendor+employee contact with USD currency, plus CAD-only vendor.
	usdVendor := insertBillTestContact(t, env.app, companyID, 9611, "US Cloud Supplier", true, true)
	usdVendor.Set("currency_code", "USD")
	if err := env.app.Save(usdVendor); err != nil {
		t.Fatalf("set usdVendor currency: %v", err)
	}

	// Post bills for usdVendor:
	//   - USD Bill 1: 1,000.00 USD @ 1.30 (due 2026-03-10) -> 130,000 CAD
	//   - USD Bill 2:   600.00 USD @ 1.40 (due 2026-03-15) ->  84,000 CAD
	//   - USD Bill 3:   500.00 USD @ 1.38 (due 2026-03-20) ->  69,000 CAD
	//   - CAD Bill:     100.00 CAD (must NOT appear on USD bank open bills or be payable from USD bank!)
	//   - EUR Bill:     100.00 EUR @ 1.45 (must NOT appear on USD bank open bills or be payable from USD bank!)
	//   - Employee reimbursement: 100.00 CAD (must NOT appear on USD bank open bills or be payable from USD bank!)
	postForeignBill := func(no, date, due, curr, rate string, amt ledger.Cents) ledger.BillResult {
		t.Helper()
		d, err := svc.SaveBill(ctx, env.actor, companyID, ledger.BillInput{
			ContactID: 9611, BillType: "vendor", BillNo: no, BillDate: date, DueDate: due,
			CurrencyCode: curr, FXRate: rate,
			Lines: []ledger.DocumentLineInput{{AccountID: 9607, Description: no, Quantity: "1", UnitPriceCents: amt}},
		})
		if err != nil {
			t.Fatalf("SaveBill(%s): %v", no, err)
		}
		p, err := svc.PostBill(ctx, env.actor, companyID, d.ID)
		if err != nil {
			t.Fatalf("PostBill(%s): %v", no, err)
		}
		return p
	}
	usdBill1 := postForeignBill("STMT-USD-1", "2026-02-15", "2026-03-10", "USD", "1.30", 100000)
	usdBill2 := postForeignBill("STMT-USD-2", "2026-02-20", "2026-03-15", "USD", "1.40", 60000)
	usdBill3 := postForeignBill("STMT-USD-3", "2026-02-25", "2026-03-20", "USD", "1.38", 50000)
	cadBill := postForeignBill("STMT-CAD-1", "2026-02-15", "2026-03-01", "CAD", "", 10000)
	eurBill := postForeignBill("STMT-EUR-1", "2026-02-15", "2026-03-02", "EUR", "1.45", 10000)
	reimbDraft, err := svc.SaveBill(ctx, env.actor, companyID, ledger.BillInput{
		ContactID: 9611, BillType: "employee_reimbursement", BillDate: "2026-02-15", BillNo: "STMT-REIMB-1",
		CurrencyCode: "CAD", Lines: []ledger.DocumentLineInput{{AccountID: 9607, Quantity: "1", UnitPriceCents: 10000}},
	})
	if err != nil {
		t.Fatal(err)
	}
	reimbBill, err := svc.PostBill(ctx, env.actor, companyID, reimbDraft.ID)
	if err != nil {
		t.Fatal(err)
	}

	// Commit USD bank statement with lines:
	//   - 2026-02-01 -1000.00 (no rate yet -> rollback test)
	//   - 2026-03-01 -1000.00 (pays usdBill1 @ 1.35 -> +5,000 realized loss)
	//   - 2026-03-05  -800.00 (multi-bill: 600 full on usdBill2 @ 1.40 + 200 partial on usdBill3 @ 1.38, paid @ 1.32 -> realized gain!)
	usdCommit := stageMatchAndCommitCSV(t, svc, env.actor, companyID, 9602, "usd-stmt.csv",
		"Date,Description,Amount\n"+
			"2026-02-01,EARLY WIRE NO RATE,-1000.00\n"+
			"2026-03-01,USD WIRE BILL 1,-1000.00\n"+
			"2026-03-05,USD BATCH BILL 2+3,-800.00\n",
		true,
	)
	lineNoRate := usdCommit.Import.Lines[0]
	lineSingle := usdCommit.Import.Lines[1]
	lineMulti := usdCommit.Import.Lines[2]

	// Seed rates starting 2026-03-01 (1.35) and 2026-03-05 (1.32). None on/before 2026-02-01!
	if _, err := ledger.UpsertExchangeRate(env.app, ledger.ExchangeRateWriteInput{
		CompanyID: companyID, BaseCode: "USD", QuoteCode: "CAD", Rate: "1.35", RateDate: "2026-03-01", Source: ledger.ExchangeRateSourceManual,
	}); err != nil {
		t.Fatalf("seed rate 1.35: %v", err)
	}
	if _, err := ledger.UpsertExchangeRate(env.app, ledger.ExchangeRateWriteInput{
		CompanyID: companyID, BaseCode: "USD", QuoteCode: "CAD", Rate: "1.32", RateDate: "2026-03-05", Source: ledger.ExchangeRateSourceManual,
	}); err != nil {
		t.Fatalf("seed rate 1.32: %v", err)
	}

	// 1. Banking-only staff (no Vendors section) can list ONLY the 3 open USD vendor bills!
	//    CAD bill, EUR bill, and employee reimbursement MUST be excluded.
	bankingOnlyStaff := env.createStaff("fx-stmt-banking@example.test")
	env.acceptLegal(bankingOnlyStaff)
	env.addMembership(env.company, bankingOnlyStaff, auth.RoleCustom, []auth.Section{auth.SectionBanking})
	bankingOnly := env.principal(bankingOnlyStaff, env.company)

	openUSD, err := svc.ListBankStatementLineOpenBills(ctx, bankingOnly, companyID, lineSingle.ID, 9611)
	if err != nil {
		t.Fatalf("ListBankStatementLineOpenBills USD: %v", err)
	}
	if len(openUSD) != 3 || openUSD[0].ID != usdBill1.ID || openUSD[1].ID != usdBill2.ID || openUSD[2].ID != usdBill3.ID {
		t.Fatalf("open USD bills = %+v, want [%d, %d, %d]", openUSD, usdBill1.ID, usdBill2.ID, usdBill3.ID)
	}

	// 2. Refusals on USD bank statement: CAD bill, EUR bill, reimbursement, and missing rate (full rollback).
	for _, tc := range []struct {
		name   string
		lineID int64
		billID int64
		want   error
	}{
		{"CAD bill on USD bank refused", lineSingle.ID, cadBill.ID, ledger.ErrInvalidBankStatementImport},
		{"EUR bill on USD bank refused", lineSingle.ID, eurBill.ID, ledger.ErrInvalidBankStatementImport},
		{"reimbursement on USD bank refused", lineSingle.ID, reimbBill.ID, ledger.ErrInvalidBankStatementImport},
		{"missing FX rate on 2026-02-01 rolls back", lineNoRate.ID, usdBill1.ID, ledger.ErrMissingExchangeRate},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bpBefore := countCompanyCollectionRecords(t, env.app, ledger.CollectionBillPayments, companyID)
			jeBefore := countCompanyCollectionRecords(t, env.app, ledger.CollectionJournalEntries, companyID)
			if _, err := svc.RecordBankStatementLine(ctx, bankingOnly, companyID, ledger.BankStatementLineRecordInput{
				StatementLineID: tc.lineID,
				ContactID:       int64Ptr(9611),
				BillID:          int64Ptr(tc.billID),
			}); !errors.Is(err, tc.want) {
				t.Fatalf("%s: err = %v, want %v", tc.name, err, tc.want)
			}
			if countCompanyCollectionRecords(t, env.app, ledger.CollectionBillPayments, companyID) != bpBefore ||
				countCompanyCollectionRecords(t, env.app, ledger.CollectionJournalEntries, companyID) != jeBefore {
				t.Fatalf("%s: leaked bill_payment or journal_entry on failure", tc.name)
			}
		})
	}

	// Standalone AP SaveBillPayment STILL refuses Banking-only staff (no permission broadening!).
	if _, err := svc.SaveBillPayment(ctx, bankingOnly, companyID, ledger.BillPaymentInput{
		ContactID: 9611, PaymentDate: "2026-03-01", PaidFromAccountID: 9602, AmountCents: 100000,
		Applications: []ledger.BillPaymentApplicationInput{{BillID: usdBill1.ID, AmountCents: 100000}},
	}); !errors.Is(err, access.ErrSectionForbidden) {
		t.Fatalf("standalone SaveBillPayment must reject banking-only staff, got %v", err)
	}

	// 3. Single USD bill payment via Banking (1,000 USD @ 1.35 vs bill @ 1.30 -> +5,000 realized loss).
	singleRes, err := svc.RecordBankStatementLine(ctx, bankingOnly, companyID, ledger.BankStatementLineRecordInput{
		StatementLineID: lineSingle.ID,
		ContactID:       int64Ptr(9611),
		BillID:          int64Ptr(usdBill1.ID),
		IdempotencyKey:  "fx-stmt-single-1",
	})
	if err != nil {
		t.Fatalf("RecordBankStatementLine single USD bill: %v", err)
	}
	if singleRes.BillPaymentID == nil || singleRes.AccountCurrency != "USD" || singleRes.HomeCurrency != "CAD" ||
		singleRes.AmountCents != -100000 || singleRes.HomeAmountCents != 135000 || singleRes.FXRate != "1.35" {
		t.Fatalf("unexpected single USD statement result: %+v", singleRes)
	}
	// Idempotent replay preserves exact HomeAmountCents and FXRate.
	singleReplay, err := svc.RecordBankStatementLine(ctx, bankingOnly, companyID, ledger.BankStatementLineRecordInput{
		StatementLineID: lineSingle.ID,
		ContactID:       int64Ptr(9611),
		BillID:          int64Ptr(usdBill1.ID),
		IdempotencyKey:  "fx-stmt-single-1",
	})
	if err != nil || !singleReplay.Replayed || singleReplay.HomeAmountCents != 135000 || singleReplay.FXRate != "1.35" ||
		singleReplay.BillPaymentID == nil || *singleReplay.BillPaymentID != *singleRes.BillPaymentID {
		t.Fatalf("unexpected single USD replay: %+v err=%v", singleReplay, err)
	}

	// Verify bank leg carries USD @ 1.35 foreign credit 100,000, home credit 135,000.
	bankJL := findJournalLineRecord(t, env.app, companyID, singleRes.BankJournalLineID)
	if bankJL.GetString("account") != usdBank.Id || bankJL.GetInt64("credit_cents") != 135000 ||
		bankJL.GetString("currency_code") != "USD" || bankJL.GetString("fx_rate") != "1.35" ||
		bankJL.GetInt64("foreign_credit_cents") != 100000 {
		t.Fatalf("unexpected USD statement bank leg: cr=%d cc=%q rate=%q fCr=%d",
			bankJL.GetInt64("credit_cents"), bankJL.GetString("currency_code"),
			bankJL.GetString("fx_rate"), bankJL.GetInt64("foreign_credit_cents"))
	}
	bp1 := findBillPaymentRecordByPubID(t, env.app, companyID, *singleRes.BillPaymentID)
	if bp1.GetString("currency_code") != "USD" || bp1.GetString("fx_rate") != "1.35" ||
		!bp1.GetBool("has_home_amount_cents") || bp1.GetInt64("home_amount_cents") != 135000 {
		t.Fatalf("unexpected bill_payments FX fields: cc=%q rate=%q has=%v home=%d",
			bp1.GetString("currency_code"), bp1.GetString("fx_rate"),
			bp1.GetBool("has_home_amount_cents"), bp1.GetInt64("home_amount_cents"))
	}
	if b1 := findBillRecordByPubID(t, env.app, companyID, usdBill1.ID); b1.GetString("status") != "paid" || b1.GetInt64("amount_paid_cents") != 100000 {
		t.Fatalf("usdBill1 not paid: status=%q paid=%d", b1.GetString("status"), b1.GetInt64("amount_paid_cents"))
	}

	// 4. Multi-bill USD payment via Banking across different bill rates (full usdBill2 + partial usdBill3):
	//    600 USD @ 1.40 = 84,000 CAD + 200 USD @ 1.38 = 27,600 CAD -> AP cleared = 111,600 CAD.
	//    Bank pays 800 USD @ 1.32 = 105,600 CAD -> realized GAIN = 6,000 CAD (credit)!
	multiRes, err := svc.RecordBankStatementLine(ctx, bankingOnly, companyID, ledger.BankStatementLineRecordInput{
		StatementLineID: lineMulti.ID,
		ContactID:       int64Ptr(9611),
		BillAllocations: []ledger.BankStatementBillAllocation{
			{BillID: usdBill2.ID, AmountCents: 60000},
			{BillID: usdBill3.ID, AmountCents: 20000},
		},
	})
	if err != nil {
		t.Fatalf("RecordBankStatementLine multi USD bills: %v", err)
	}
	if multiRes.HomeAmountCents != 105600 || multiRes.FXRate != "1.32" {
		t.Fatalf("unexpected multi USD result: %+v", multiRes)
	}
	if b2 := findBillRecordByPubID(t, env.app, companyID, usdBill2.ID); b2.GetString("status") != "paid" {
		t.Fatalf("usdBill2 status = %q, want paid", b2.GetString("status"))
	}
	if b3 := findBillRecordByPubID(t, env.app, companyID, usdBill3.ID); b3.GetString("status") != "partial" || b3.GetInt64("amount_paid_cents") != 20000 {
		t.Fatalf("usdBill3 state = %q/%d, want partial/20000", b3.GetString("status"), b3.GetInt64("amount_paid_cents"))
	}
	// Open bills selector now exposes ONLY usdBill3 with 30,000 USD open!
	usdCardCommit := stageMatchAndCommitCSV(t, svc, env.actor, companyID, 9603, "usd-card.csv",
		"Date,Description,Amount\n2026-03-06,USD VISA REMAINDER,-300.00\n", true)
	cardLine := usdCardCommit.Import.Lines[0]
	remainingOpen, err := svc.ListBankStatementLineOpenBills(ctx, bankingOnly, companyID, cardLine.ID, 9611)
	if err != nil {
		t.Fatalf("ListBankStatementLineOpenBills remaining: %v", err)
	}
	if len(remainingOpen) != 1 || remainingOpen[0].ID != usdBill3.ID || remainingOpen[0].OpenBalanceCents != 30000 {
		t.Fatalf("remaining open USD bills = %+v, want only usdBill3(30000)", remainingOpen)
	}

	// Pay remaining 300 USD of usdBill3 from USD credit card @ 1.32 (39,600 CAD vs 41,400 CAD carrying -> 1,800 CAD gain).
	cardRes, err := svc.RecordBankStatementLine(ctx, bankingOnly, companyID, ledger.BankStatementLineRecordInput{
		StatementLineID: cardLine.ID,
		ContactID:       int64Ptr(9611),
		BillID:          int64Ptr(usdBill3.ID),
	})
	if err != nil {
		t.Fatalf("RecordBankStatementLine USD credit card: %v", err)
	}
	if cardRes.HomeAmountCents != 39600 || cardRes.FXRate != "1.32" {
		t.Fatalf("unexpected USD card result: %+v", cardRes)
	}
	_ = usdCard

	// All 3 USD bills are now paid -> USD AP balance = 0; home AP still equals only cadBill (10,000).
	// Net realized FX = +5,000 (loss) - 6,000 (gain) - 1,800 (gain) = -2,800!
	reloadBal := func(id string) int64 {
		r, rErr := env.app.FindRecordById(ledger.CollectionAccounts, id)
		if rErr != nil {
			t.Fatalf("reload %s: %v", id, rErr)
		}
		return r.GetInt64("balance_cents")
	}
	if got := reloadBal(usdAP.Id); got != 0 {
		t.Fatalf("USD AP balance = %d, want 0", got)
	}
	if got := reloadBal(apCAD.Id); got != 10000 {
		t.Fatalf("home AP balance = %d, want 10000 (cadBill only)", got)
	}
	if got := reloadBal(fxAcc.Id); got != -2800 {
		t.Fatalf("FX gain/loss balance = %d, want -2800", got)
	}

	// 5. Voiding the USD card payment via VoidBillPayment (AP-authorized actor) cleanly reverses home+foreign+FX
	//    and re-opens usdBill3 to partial(20000).
	if _, err := svc.VoidBillPayment(ctx, env.actor, companyID, *cardRes.BillPaymentID); err != nil {
		t.Fatalf("VoidBillPayment on statement USD card payment: %v", err)
	}
	if b3 := findBillRecordByPubID(t, env.app, companyID, usdBill3.ID); b3.GetString("status") != "partial" || b3.GetInt64("amount_paid_cents") != 20000 {
		t.Fatalf("usdBill3 after void = %q/%d, want partial/20000", b3.GetString("status"), b3.GetInt64("amount_paid_cents"))
	}
	if got := reloadBal(usdAP.Id); got != 41400 {
		t.Fatalf("USD AP balance after card payment void = %d, want 41400 (300 USD @ 1.38)", got)
	}
	if got := reloadBal(fxAcc.Id); got != -1000 {
		t.Fatalf("FX gain/loss balance after card payment void = %d, want -1000 (+5000 - 6000)", got)
	}

	// Period lock_date blocks foreign statement bill payment too (statement committed before the lock).
	lockedCommit := stageMatchAndCommitCSV(t, svc, env.actor, companyID, 9602, "usd-locked.csv",
		"Date,Description,Amount\n2026-03-10,LOCKED USD PAY,-300.00\n", true)
	env.company.Set("lock_date", "2026-03-31")
	if err := env.app.Save(env.company); err != nil {
		t.Fatalf("set lock_date: %v", err)
	}
	if _, err := svc.RecordBankStatementLine(ctx, bankingOnly, companyID, ledger.BankStatementLineRecordInput{
		StatementLineID: lockedCommit.Import.Lines[0].ID,
		ContactID:       int64Ptr(9611),
		BillID:          int64Ptr(usdBill3.ID),
	}); !errors.Is(err, ledger.ErrPeriodLocked) {
		t.Fatalf("locked foreign statement bill payment err = %v, want ErrPeriodLocked", err)
	}

	if integrity, err := ledger.CheckIntegrity(ctx, env.app, companyID); err != nil || !integrity.OK {
		t.Fatalf("CheckIntegrity failed: %+v err=%v", integrity, err)
	}
	if auditRep, err := audit.Verify(env.app, companyID); err != nil || !auditRep.OK {
		t.Fatalf("audit.Verify failed: %+v err=%v", auditRep, err)
	}
}
