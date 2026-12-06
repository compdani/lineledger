package ledger_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"

	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/audit"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/ledger"
)

func (f *billFXTestFixture) reloadCompany() *core.Record {
	f.env.t.Helper()
	fresh, err := f.env.app.FindRecordById("companies", f.company.Id)
	if err != nil {
		f.env.t.Fatalf("reload company: %v", err)
	}
	return fresh
}

func (f *billFXTestFixture) exchangeGainLossAccount() *core.Record {
	f.env.t.Helper()
	comp := f.reloadCompany()
	accID := comp.GetString("exchange_gain_loss_account")
	if accID == "" {
		f.env.t.Fatal("company has no exchange_gain_loss_account")
	}
	acc, err := f.env.app.FindRecordById(ledger.CollectionAccounts, accID)
	if err != nil {
		f.env.t.Fatalf("load exchange_gain_loss_account: %v", err)
	}
	return acc
}

func (f *billFXTestFixture) postUSDBill(no, date, rate string, foreignCents ledger.Cents) ledger.BillResult {
	f.env.t.Helper()
	ctx := context.Background()
	draft, err := f.svc.SaveBill(ctx, f.env.actor, f.company.Id, ledger.BillInput{
		ContactID:    int64(f.vendorUSD.GetFloat("public_id")),
		BillType:     "vendor",
		BillNo:       no,
		BillDate:     date,
		DueDate:      date,
		CurrencyCode: "USD",
		FXRate:       rate,
		Lines: []ledger.DocumentLineInput{{
			AccountID:      7106,
			Description:    "Imported service " + no,
			Quantity:       "1",
			UnitPriceCents: foreignCents,
		}},
	})
	if err != nil {
		f.env.t.Fatalf("SaveBill(%s): %v", no, err)
	}
	posted, err := f.svc.PostBill(ctx, f.env.actor, f.company.Id, draft.ID)
	if err != nil {
		f.env.t.Fatalf("PostBill(%s): %v", no, err)
	}
	return posted
}

func (f *billFXTestFixture) reloadBillPaymentByPublicID(pubID int64) *core.Record {
	f.env.t.Helper()
	rec, err := f.env.app.FindFirstRecordByFilter(
		ledger.CollectionBillPayments,
		"company = {:company} && public_id = {:id}",
		dbx.Params{"company": f.company.Id, "id": pubID},
	)
	if err != nil {
		f.env.t.Fatalf("reload bill payment %d: %v", pubID, err)
	}
	return rec
}

func TestEnableCompanyCurrencyCreatesFXAccountsIdempotently(t *testing.T) {
	ctx := context.Background()
	f := newBillFXTestFixture(t, false)

	// Pre-occupy code "7990" so code collision fallback ("7990-2") is exercised too.
	pre7990 := core.NewRecord(f.env.collection(ledger.CollectionAccounts))
	pre7990.Set("public_id", 7198)
	pre7990.Set("company", f.company.Id)
	pre7990.Set("code", "7990")
	pre7990.Set("name", "Existing Custom 7990")
	pre7990.Set("type", "expense")
	pre7990.Set("subtype", "other_expense")
	pre7990.Set("normal_balance", "debit")
	pre7990.Set("is_system", false)
	pre7990.Set("is_active", true)
	pre7990.Set("balance_cents", int64(0))
	f.env.save(pre7990, "pre-existing 7990")

	usdRes, err := f.svc.EnableCompanyCurrency(ctx, f.env.actor, f.company.Id, "USD")
	if err != nil {
		t.Fatalf("EnableCompanyCurrency(USD): %v", err)
	}
	if usdRes.ExchangeGainLossAccountID <= 0 || usdRes.UnrealizedGainLossAccountID <= 0 {
		t.Fatalf("expected FX account IDs on CompanyCurrencyResult, got %+v", usdRes)
	}

	comp := f.reloadCompany()
	if !comp.GetBool("multicurrency_enabled") {
		t.Fatal("expected company.multicurrency_enabled = true")
	}
	realizedAcc := f.exchangeGainLossAccount()
	if realizedAcc.GetString("code") != "7990-2" || realizedAcc.GetString("name") != "Exchange Gain or Loss" ||
		realizedAcc.GetString("type") != "expense" || realizedAcc.GetString("subtype") != "other_expense" ||
		realizedAcc.GetString("normal_balance") != "debit" || realizedAcc.GetString("currency_code") != "" ||
		!realizedAcc.GetBool("is_system") || !realizedAcc.GetBool("is_active") {
		t.Fatalf("unexpected realized FX account: code=%q name=%q type=%q sub=%q curr=%q sys=%v",
			realizedAcc.GetString("code"), realizedAcc.GetString("name"), realizedAcc.GetString("type"),
			realizedAcc.GetString("subtype"), realizedAcc.GetString("currency_code"), realizedAcc.GetBool("is_system"))
	}
	unrealizedAcc, err := f.env.app.FindRecordById(ledger.CollectionAccounts, comp.GetString("unrealized_gain_loss_account"))
	if err != nil {
		t.Fatalf("load unrealized FX account: %v", err)
	}
	if unrealizedAcc.GetString("code") != "7991" || unrealizedAcc.GetString("name") != "Unrealized Gain or Loss" ||
		unrealizedAcc.GetString("currency_code") != "" || !unrealizedAcc.GetBool("is_system") {
		t.Fatalf("unexpected unrealized FX account: code=%q name=%q", unrealizedAcc.GetString("code"), unrealizedAcc.GetString("name"))
	}

	// Enabling a second currency (EUR) reuses the exact same company FX accounts without duplicates.
	eurRes, err := f.svc.EnableCompanyCurrency(ctx, f.env.actor, f.company.Id, "EUR")
	if err != nil {
		t.Fatalf("EnableCompanyCurrency(EUR): %v", err)
	}
	if eurRes.ExchangeGainLossAccountID != usdRes.ExchangeGainLossAccountID ||
		eurRes.UnrealizedGainLossAccountID != usdRes.UnrealizedGainLossAccountID {
		t.Fatalf("second currency duplicated FX accounts: usd=%+v eur=%+v", usdRes, eurRes)
	}

	f.assertIntegrityAndAudit()
}

func TestForeignBillPaymentRealizedLossGainAndZeroResidualHomeAndForeignBank(t *testing.T) {
	ctx := context.Background()
	f := newBillFXTestFixture(t, true)
	vendorUSDID := int64(f.vendorUSD.GetFloat("public_id"))
	fxAcc := f.exchangeGainLossAccount()

	// 1. Exchange LOSS paid from HOME (CAD) bank:
	//    Bill 1,000 USD @ 1.30 = 1,300 CAD; pay @ 1.35 = 1,350 CAD -> 50.00 CAD realized loss (debit).
	//    Home bank leg must NOT carry a foreign memo; USD AP leg MUST carry USD @ 1.30.
	billLoss := f.postUSDBill("FX-LOSS-1", "2026-03-01", "1.30", 100000)
	draftLoss, err := f.svc.SaveBillPayment(ctx, f.env.actor, f.company.Id, ledger.BillPaymentInput{
		ContactID:         vendorUSDID,
		PaymentNo:         "PAY-LOSS-CAD",
		PaymentDate:       "2026-04-01",
		PaidFromAccountID: 7101, // CAD Chequing
		FXRate:            "1.35",
		AmountCents:       100000,
		Memo:              "Wire  for   March   invoice",
		Applications:      []ledger.BillPaymentApplicationInput{{BillID: billLoss.ID, AmountCents: 100000}},
	})
	if err != nil {
		t.Fatalf("SaveBillPayment loss: %v", err)
	}
	if draftLoss.CurrencyCode != "USD" || draftLoss.FXRate != "1.35" || draftLoss.HomeAmountCents != nil {
		t.Fatalf("unexpected draft loss payment: %+v", draftLoss)
	}
	postedLoss, err := f.svc.PostBillPayment(ctx, f.env.actor, f.company.Id, draftLoss.ID)
	if err != nil {
		t.Fatalf("PostBillPayment loss: %v", err)
	}
	if postedLoss.Status != "posted" || postedLoss.CurrencyCode != "USD" || postedLoss.FXRate != "1.35" ||
		postedLoss.HomeAmountCents == nil || *postedLoss.HomeAmountCents != 135000 || postedLoss.JournalEntryID <= 0 {
		t.Fatalf("unexpected posted loss payment: %+v", postedLoss)
	}

	// Verify journal header source link & lines.
	jeLoss, err := f.env.app.FindFirstRecordByFilter(
		ledger.CollectionJournalEntries,
		"company = {:company} && public_id = {:id}",
		dbx.Params{"company": f.company.Id, "id": postedLoss.JournalEntryID},
	)
	if err != nil {
		t.Fatalf("load loss JE: %v", err)
	}
	if jeLoss.GetString("source_kind") != ledger.BillPaymentSourceKind ||
		int64(jeLoss.GetFloat("source_public_id")) != postedLoss.ID ||
		!jeLoss.GetBool("has_source_public_id") ||
		jeLoss.GetString("memo") != "Payment PAY-LOSS-CAD — Acme US Corp" {
		t.Fatalf("unexpected loss JE header: source_kind=%q source_pub=%v memo=%q",
			jeLoss.GetString("source_kind"), jeLoss.GetFloat("source_public_id"), jeLoss.GetString("memo"))
	}

	lossLines := f.env.loadJournalLinesForEntry(f.company.Id, postedLoss.JournalEntryID)
	if len(lossLines) != 3 {
		t.Fatalf("loss JE lines = %d, want 3 (AP, bank, realized loss)", len(lossLines))
	}
	// Line 0: DR USD AP 130,000 CAD (USD @ 1.30, fDr=100,000)
	if lossLines[0].GetString("account") != f.usdAPAccount.Id ||
		int64(lossLines[0].GetFloat("debit_cents")) != 130000 ||
		int64(lossLines[0].GetFloat("credit_cents")) != 0 ||
		lossLines[0].GetString("currency_code") != "USD" ||
		lossLines[0].GetString("fx_rate") != "1.3" ||
		int64(lossLines[0].GetFloat("foreign_debit_cents")) != 100000 ||
		int64(lossLines[0].GetFloat("foreign_credit_cents")) != 0 ||
		lossLines[0].GetString("contact") != f.vendorUSD.Id ||
		lossLines[0].GetString("memo") != "Bill — Acme US Corp" {
		t.Fatalf("unexpected AP line on loss JE: acc=%s dr=%v cc=%q rate=%q fDr=%v memo=%q",
			lossLines[0].GetString("account"), lossLines[0].GetFloat("debit_cents"),
			lossLines[0].GetString("currency_code"), lossLines[0].GetString("fx_rate"),
			lossLines[0].GetFloat("foreign_debit_cents"), lossLines[0].GetString("memo"))
	}
	// Line 1: CR CAD Bank 135,000 CAD (plain home leg: NO foreign memo!)
	if lossLines[1].GetString("account") != f.bankCAD.Id ||
		int64(lossLines[1].GetFloat("debit_cents")) != 0 ||
		int64(lossLines[1].GetFloat("credit_cents")) != 135000 ||
		lossLines[1].GetString("currency_code") != "" ||
		lossLines[1].GetString("fx_rate") != "" ||
		int64(lossLines[1].GetFloat("foreign_debit_cents")) != 0 ||
		int64(lossLines[1].GetFloat("foreign_credit_cents")) != 0 ||
		lossLines[1].GetString("memo") != "Payment: Wire for March invoice" {
		t.Fatalf("unexpected CAD bank line on loss JE: acc=%s cr=%v cc=%q fCr=%v memo=%q",
			lossLines[1].GetString("account"), lossLines[1].GetFloat("credit_cents"),
			lossLines[1].GetString("currency_code"), lossLines[1].GetFloat("foreign_credit_cents"),
			lossLines[1].GetString("memo"))
	}
	// Line 2: DR Exchange Gain or Loss 5,000 CAD (NO foreign memo)
	if lossLines[2].GetString("account") != fxAcc.Id ||
		int64(lossLines[2].GetFloat("debit_cents")) != 5000 ||
		int64(lossLines[2].GetFloat("credit_cents")) != 0 ||
		lossLines[2].GetString("currency_code") != "" ||
		int64(lossLines[2].GetFloat("foreign_debit_cents")) != 0 ||
		lossLines[2].GetString("memo") != "Realized exchange loss" {
		t.Fatalf("unexpected realized FX loss line: acc=%s dr=%v cr=%v cc=%q memo=%q",
			lossLines[2].GetString("account"), lossLines[2].GetFloat("debit_cents"),
			lossLines[2].GetFloat("credit_cents"), lossLines[2].GetString("currency_code"),
			lossLines[2].GetString("memo"))
	}
	// Foreign AP control fully cleared in both home and foreign units; home AP untouched.
	if got := int64(f.reloadAccount(f.usdAPAccount).GetFloat("balance_cents")); got != 0 {
		t.Fatalf("USD AP home balance = %d, want 0", got)
	}
	if got := f.postedAccountNet(f.usdAPAccount.Id, true); got != 0 {
		t.Fatalf("USD AP foreign net = %d, want 0", got)
	}
	if got := int64(f.reloadAccount(f.apCAD).GetFloat("balance_cents")); got != 0 {
		t.Fatalf("home AP balance = %d, want 0", got)
	}
	if got := int64(f.reloadAccount(fxAcc).GetFloat("balance_cents")); got != 5000 {
		t.Fatalf("FX gain/loss balance = %d, want +5000 (loss)", got)
	}

	// 2. Exchange GAIN paid from FOREIGN (USD) bank using stored rate (as-of date, no override):
	//    Bill 1,000 USD @ 1.35 = 1,350 CAD; stored rate 1.30 -> pay 1,300 CAD -> 50.00 CAD realized gain (credit).
	//    USD bank leg MUST carry foreign memo USD @ 1.3, fCr=100,000!
	if _, err := ledger.UpsertSharedProviderExchangeRate(f.env.app, "USD", "CAD", "1.32", "2026-04-05", "boc", time.Now().UTC()); err != nil {
		t.Fatalf("seed shared rate: %v", err)
	}
	if _, err := ledger.UpsertExchangeRate(f.env.app, ledger.ExchangeRateWriteInput{
		CompanyID: f.company.Id,
		BaseCode:  "USD",
		QuoteCode: "CAD",
		Rate:      "1.30",
		RateDate:  "2026-04-05",
		Source:    ledger.ExchangeRateSourceManual,
	}); err != nil {
		t.Fatalf("seed manual rate: %v", err)
	}
	billGain := f.postUSDBill("FX-GAIN-1", "2026-04-01", "1.35", 100000)
	draftGain, err := f.svc.SaveBillPayment(ctx, f.env.actor, f.company.Id, ledger.BillPaymentInput{
		ContactID:         vendorUSDID,
		PaymentNo:         "PAY-GAIN-USD",
		PaymentDate:       "2026-04-10",
		PaidFromAccountID: 7102, // USD Chequing
		AmountCents:       100000,
		Applications:      []ledger.BillPaymentApplicationInput{{BillID: billGain.ID, AmountCents: 100000}},
	})
	if err != nil {
		t.Fatalf("SaveBillPayment gain: %v", err)
	}
	postedGain, err := f.svc.PostBillPayment(ctx, f.env.actor, f.company.Id, draftGain.ID)
	if err != nil {
		t.Fatalf("PostBillPayment gain: %v", err)
	}
	if postedGain.FXRate != "1.3" || postedGain.HomeAmountCents == nil || *postedGain.HomeAmountCents != 130000 {
		t.Fatalf("unexpected posted gain payment: %+v", postedGain)
	}
	gainLines := f.env.loadJournalLinesForEntry(f.company.Id, postedGain.JournalEntryID)
	if len(gainLines) != 3 {
		t.Fatalf("gain JE lines = %d, want 3", len(gainLines))
	}
	// Bank leg (USD bank) carries foreign memo!
	if gainLines[1].GetString("account") != f.bankUSD.Id ||
		int64(gainLines[1].GetFloat("credit_cents")) != 130000 ||
		gainLines[1].GetString("currency_code") != "USD" ||
		gainLines[1].GetString("fx_rate") != "1.3" ||
		int64(gainLines[1].GetFloat("foreign_credit_cents")) != 100000 ||
		int64(gainLines[1].GetFloat("foreign_debit_cents")) != 0 ||
		gainLines[1].GetString("memo") != "Payment" {
		t.Fatalf("unexpected USD bank line on gain JE: cc=%q rate=%q fCr=%v memo=%q",
			gainLines[1].GetString("currency_code"), gainLines[1].GetString("fx_rate"),
			gainLines[1].GetFloat("foreign_credit_cents"), gainLines[1].GetString("memo"))
	}
	if got := f.postedAccountNet(f.bankUSD.Id, true); got != -100000 {
		t.Fatalf("USD bank foreign net = %d, want -100000", got)
	}
	// Realized gain = credit 5,000 CAD -> nets FX account from +5,000 back to 0!
	if gainLines[2].GetString("account") != fxAcc.Id ||
		int64(gainLines[2].GetFloat("debit_cents")) != 0 ||
		int64(gainLines[2].GetFloat("credit_cents")) != 5000 ||
		gainLines[2].GetString("currency_code") != "" ||
		gainLines[2].GetString("memo") != "Realized exchange gain" {
		t.Fatalf("unexpected realized FX gain line: dr=%v cr=%v memo=%q",
			gainLines[2].GetFloat("debit_cents"), gainLines[2].GetFloat("credit_cents"), gainLines[2].GetString("memo"))
	}
	if got := int64(f.reloadAccount(fxAcc).GetFloat("balance_cents")); got != 0 {
		t.Fatalf("FX gain/loss balance after +5000 loss and -5000 gain = %d, want 0", got)
	}

	// 3. ZERO residual (payment rate == bill rate): must emit ONLY 2 journal lines (no FX gain/loss line).
	billFlat := f.postUSDBill("FX-FLAT-1", "2026-04-06", "1.30", 50000)
	draftFlat, err := f.svc.SaveBillPayment(ctx, f.env.actor, f.company.Id, ledger.BillPaymentInput{
		ContactID:         vendorUSDID,
		PaymentNo:         "PAY-FLAT-USD",
		PaymentDate:       "2026-04-12",
		PaidFromAccountID: 7102,
		AmountCents:       50000,
		Applications:      []ledger.BillPaymentApplicationInput{{BillID: billFlat.ID, AmountCents: 50000}},
	})
	if err != nil {
		t.Fatalf("SaveBillPayment flat: %v", err)
	}
	postedFlat, err := f.svc.PostBillPayment(ctx, f.env.actor, f.company.Id, draftFlat.ID)
	if err != nil {
		t.Fatalf("PostBillPayment flat: %v", err)
	}
	flatLines := f.env.loadJournalLinesForEntry(f.company.Id, postedFlat.JournalEntryID)
	if len(flatLines) != 2 {
		t.Fatalf("zero-residual JE lines = %d, want 2 (no gain/loss line)", len(flatLines))
	}

	f.assertIntegrityAndAudit()
}

func TestForeignBillPaymentPartialMultiBillAndExactVoidReversal(t *testing.T) {
	ctx := context.Background()
	f := newBillFXTestFixture(t, true)
	vendorUSDID := int64(f.vendorUSD.GetFloat("public_id"))
	fxAcc := f.exchangeGainLossAccount()

	// Two USD bills booked at DIFFERENT locked rates:
	//   Bill A: 1,000.00 USD @ 1.30 = 1,300.00 CAD carrying value
	//   Bill B: 1,000.00 USD @ 1.40 = 1,400.00 CAD carrying value
	// Total USD AP before payment: 2,000.00 USD / 2,700.00 CAD.
	billA := f.postUSDBill("MULTI-A", "2026-03-01", "1.30", 100000)
	billB := f.postUSDBill("MULTI-B", "2026-03-05", "1.40", 100000)

	// Payment 1: 1,500.00 USD @ 1.35 from USD bank (bankHome = 202,500 CAD),
	// applied 1,000.00 USD (full) to Bill A (130,000 CAD) + 500.00 USD (partial) to Bill B (70,000 CAD).
	// Total AP cleared = 200,000 CAD; bankHome = 202,500 CAD -> realized loss = +2,500 CAD!
	pay1Draft, err := f.svc.SaveBillPayment(ctx, f.env.actor, f.company.Id, ledger.BillPaymentInput{
		ContactID:         vendorUSDID,
		PaymentNo:         "PAY-MULTI-1",
		PaymentDate:       "2026-04-01",
		PaidFromAccountID: 7102, // USD Chequing
		FXRate:            "1.35",
		AmountCents:       150000,
		Applications: []ledger.BillPaymentApplicationInput{
			{BillID: billA.ID, AmountCents: 100000},
			{BillID: billB.ID, AmountCents: 50000},
		},
	})
	if err != nil {
		t.Fatalf("SaveBillPayment multi 1: %v", err)
	}
	pay1, err := f.svc.PostBillPayment(ctx, f.env.actor, f.company.Id, pay1Draft.ID)
	if err != nil {
		t.Fatalf("PostBillPayment multi 1: %v", err)
	}

	p1Lines := f.env.loadJournalLinesForEntry(f.company.Id, pay1.JournalEntryID)
	if len(p1Lines) != 4 {
		t.Fatalf("multi-bill JE lines = %d, want 4 (AP A, AP B, USD bank, realized loss)", len(p1Lines))
	}
	// Verify per-line distinct bill rates on AP lines!
	if int64(p1Lines[0].GetFloat("debit_cents")) != 130000 || p1Lines[0].GetString("fx_rate") != "1.3" || int64(p1Lines[0].GetFloat("foreign_debit_cents")) != 100000 {
		t.Fatalf("AP line 0 mismatch: dr=%v rate=%q fDr=%v", p1Lines[0].GetFloat("debit_cents"), p1Lines[0].GetString("fx_rate"), p1Lines[0].GetFloat("foreign_debit_cents"))
	}
	if int64(p1Lines[1].GetFloat("debit_cents")) != 70000 || p1Lines[1].GetString("fx_rate") != "1.4" || int64(p1Lines[1].GetFloat("foreign_debit_cents")) != 50000 {
		t.Fatalf("AP line 1 mismatch: dr=%v rate=%q fDr=%v", p1Lines[1].GetFloat("debit_cents"), p1Lines[1].GetString("fx_rate"), p1Lines[1].GetFloat("foreign_debit_cents"))
	}
	if int64(p1Lines[2].GetFloat("credit_cents")) != 202500 || p1Lines[2].GetString("fx_rate") != "1.35" || int64(p1Lines[2].GetFloat("foreign_credit_cents")) != 150000 {
		t.Fatalf("Bank line mismatch: cr=%v rate=%q fCr=%v", p1Lines[2].GetFloat("credit_cents"), p1Lines[2].GetString("fx_rate"), p1Lines[2].GetFloat("foreign_credit_cents"))
	}
	if p1Lines[3].GetString("account") != fxAcc.Id || int64(p1Lines[3].GetFloat("debit_cents")) != 2500 || p1Lines[3].GetString("memo") != "Realized exchange loss" {
		t.Fatalf("FX line mismatch: acc=%s dr=%v memo=%q", p1Lines[3].GetString("account"), p1Lines[3].GetFloat("debit_cents"), p1Lines[3].GetString("memo"))
	}

	// Verify bill statuses & remaining USD AP carrying value (500 USD @ 1.40 = 700 CAD).
	if a := f.reloadBillByPublicID(billA.ID); a.GetString("status") != "paid" || int64(a.GetFloat("amount_paid_cents")) != 100000 {
		t.Fatalf("billA state: status=%q paid=%v", a.GetString("status"), a.GetFloat("amount_paid_cents"))
	}
	if b := f.reloadBillByPublicID(billB.ID); b.GetString("status") != "partial" || int64(b.GetFloat("amount_paid_cents")) != 50000 {
		t.Fatalf("billB state: status=%q paid=%v", b.GetString("status"), b.GetFloat("amount_paid_cents"))
	}
	if got := int64(f.reloadAccount(f.usdAPAccount).GetFloat("balance_cents")); got != 70000 {
		t.Fatalf("remaining USD AP home balance = %d, want 70000", got)
	}
	if got := f.postedAccountNet(f.usdAPAccount.Id, true); got != -50000 {
		t.Fatalf("remaining USD AP foreign net (debit-credit) = %d, want -50000", got)
	}

	// Payment 2: settle remaining 500.00 USD of Bill B @ 1.32 from CAD bank (bankHome = 66,000 CAD vs 70,000 CAD carrying -> 4,000 CAD realized gain).
	pay2Draft, err := f.svc.SaveBillPayment(ctx, f.env.actor, f.company.Id, ledger.BillPaymentInput{
		ContactID:         vendorUSDID,
		PaymentNo:         "PAY-MULTI-2",
		PaymentDate:       "2026-04-15",
		PaidFromAccountID: 7101, // CAD bank
		FXRate:            "1.32",
		AmountCents:       50000,
		Applications:      []ledger.BillPaymentApplicationInput{{BillID: billB.ID, AmountCents: 50000}},
	})
	if err != nil {
		t.Fatalf("SaveBillPayment multi 2: %v", err)
	}
	pay2, err := f.svc.PostBillPayment(ctx, f.env.actor, f.company.Id, pay2Draft.ID)
	if err != nil {
		t.Fatalf("PostBillPayment multi 2: %v", err)
	}
	if b := f.reloadBillByPublicID(billB.ID); b.GetString("status") != "paid" || int64(b.GetFloat("amount_paid_cents")) != 100000 {
		t.Fatalf("billB after pay2: status=%q paid=%v", b.GetString("status"), b.GetFloat("amount_paid_cents"))
	}
	if got := int64(f.reloadAccount(f.usdAPAccount).GetFloat("balance_cents")); got != 0 {
		t.Fatalf("USD AP home balance after pay2 = %d, want 0", got)
	}
	if got := f.postedAccountNet(f.usdAPAccount.Id, true); got != 0 {
		t.Fatalf("USD AP foreign net after pay2 = %d, want 0", got)
	}
	// Net realized FX = +2,500 loss - 4,000 gain = -1,500 (net gain).
	if got := int64(f.reloadAccount(fxAcc).GetFloat("balance_cents")); got != -1500 {
		t.Fatalf("net FX gain/loss balance = %d, want -1500", got)
	}

	// Mutate stored USD rate to 1.99 AFTER posting — VoidBillPayment MUST reverse exact locked original amounts/rates!
	if _, err := ledger.UpsertExchangeRate(f.env.app, ledger.ExchangeRateWriteInput{
		CompanyID: f.company.Id,
		BaseCode:  "USD",
		QuoteCode: "CAD",
		Rate:      "1.99",
		RateDate:  "2026-04-01",
		Source:    ledger.ExchangeRateSourceManual,
	}); err != nil {
		t.Fatalf("upsert post-posting rate 1.99: %v", err)
	}

	// Void Payment 2 first -> Bill B reverts cleanly from paid -> partial (50,000 paid from pay1 still live!).
	void2, err := f.svc.VoidBillPayment(ctx, f.env.actor, f.company.Id, pay2.ID)
	if err != nil {
		t.Fatalf("VoidBillPayment pay2: %v", err)
	}
	if void2.Status != "voided" || void2.CurrencyCode != "USD" || void2.FXRate != "1.32" ||
		void2.HomeAmountCents == nil || *void2.HomeAmountCents != 66000 || len(void2.Applications) != 1 {
		t.Fatalf("void2 lost locked FX or history: %+v", void2)
	}
	if b := f.reloadBillByPublicID(billB.ID); b.GetString("status") != "partial" || int64(b.GetFloat("amount_paid_cents")) != 50000 {
		t.Fatalf("billB after void2: status=%q paid=%v, want partial/50000", b.GetString("status"), b.GetFloat("amount_paid_cents"))
	}
	if got := int64(f.reloadAccount(fxAcc).GetFloat("balance_cents")); got != 2500 {
		t.Fatalf("FX balance after void2 = %d, want 2500", got)
	}

	// Void Payment 1 -> Bill A and Bill B BOTH revert to posted/0; USD bank, CAD bank, and FX all return to 0!
	void1, err := f.svc.VoidBillPayment(ctx, f.env.actor, f.company.Id, pay1.ID)
	if err != nil {
		t.Fatalf("VoidBillPayment pay1: %v", err)
	}
	if void1.Status != "voided" || len(void1.Applications) != 2 {
		t.Fatalf("unexpected void1 result: %+v", void1)
	}
	// Verify reversal JE lines mirror p1Lines with both home & foreign swapped and original rates preserved.
	origJE1, err := f.env.app.FindFirstRecordByFilter(
		ledger.CollectionJournalEntries,
		"company = {:c} && public_id = {:id}",
		dbx.Params{"c": f.company.Id, "id": pay1.JournalEntryID},
	)
	if err != nil {
		t.Fatalf("load origJE1: %v", err)
	}
	revJE1, err := f.env.app.FindRecordById(ledger.CollectionJournalEntries, origJE1.GetString("reversed_by_entry"))
	if err != nil {
		t.Fatalf("load revJE1: %v", err)
	}
	rev1Lines := f.env.loadJournalLinesForEntry(f.company.Id, int64(revJE1.GetFloat("public_id")))
	if len(rev1Lines) != len(p1Lines) {
		t.Fatalf("rev1Lines = %d, want %d", len(rev1Lines), len(p1Lines))
	}
	for i, origLn := range p1Lines {
		revLn := rev1Lines[i]
		if revLn.GetString("account") != origLn.GetString("account") ||
			int64(revLn.GetFloat("debit_cents")) != int64(origLn.GetFloat("credit_cents")) ||
			int64(revLn.GetFloat("credit_cents")) != int64(origLn.GetFloat("debit_cents")) ||
			int64(revLn.GetFloat("foreign_debit_cents")) != int64(origLn.GetFloat("foreign_credit_cents")) ||
			int64(revLn.GetFloat("foreign_credit_cents")) != int64(origLn.GetFloat("foreign_debit_cents")) ||
			revLn.GetString("currency_code") != origLn.GetString("currency_code") ||
			revLn.GetString("fx_rate") != origLn.GetString("fx_rate") {
			t.Fatalf("reversal line[%d] mismatch against original", i)
		}
	}

	if a := f.reloadBillByPublicID(billA.ID); a.GetString("status") != "posted" || int64(a.GetFloat("amount_paid_cents")) != 0 {
		t.Fatalf("billA after void1: status=%q paid=%v", a.GetString("status"), a.GetFloat("amount_paid_cents"))
	}
	if b := f.reloadBillByPublicID(billB.ID); b.GetString("status") != "posted" || int64(b.GetFloat("amount_paid_cents")) != 0 {
		t.Fatalf("billB after void1: status=%q paid=%v", b.GetString("status"), b.GetFloat("amount_paid_cents"))
	}
	// USD AP returns to exact 270,000 CAD / -200,000 USD; banks & FX account return to 0!
	if got := int64(f.reloadAccount(f.usdAPAccount).GetFloat("balance_cents")); got != 270000 {
		t.Fatalf("USD AP home balance after void1 = %d, want 270000", got)
	}
	if got := f.postedAccountNet(f.usdAPAccount.Id, true); got != -200000 {
		t.Fatalf("USD AP foreign net after void1 = %d, want -200000", got)
	}
	for _, acc := range []*core.Record{f.bankCAD, f.bankUSD, fxAcc} {
		if got := int64(f.reloadAccount(acc).GetFloat("balance_cents")); got != 0 {
			t.Fatalf("account %s home balance = %d, want 0 after voiding both payments", acc.GetString("code"), got)
		}
		if got := f.postedAccountNet(acc.Id, true); got != 0 {
			t.Fatalf("account %s foreign net = %d, want 0 after voiding both payments", acc.GetString("code"), got)
		}
	}

	// Double-void fails closed.
	if _, err := f.svc.VoidBillPayment(ctx, f.env.actor, f.company.Id, pay1.ID); !errors.Is(err, ledger.ErrDocumentConflict) {
		t.Fatalf("double VoidBillPayment: err = %v, want ErrDocumentConflict", err)
	}
	// Both bills can now be voided cleanly!
	if _, err := f.svc.VoidBill(ctx, f.env.actor, f.company.Id, billA.ID); err != nil {
		t.Fatalf("VoidBill(billA) after payment voids: %v", err)
	}
	if _, err := f.svc.VoidBill(ctx, f.env.actor, f.company.Id, billB.ID); err != nil {
		t.Fatalf("VoidBill(billB) after payment voids: %v", err)
	}
	if got := int64(f.reloadAccount(f.usdAPAccount).GetFloat("balance_cents")); got != 0 {
		t.Fatalf("USD AP balance = %d, want 0 after voiding all bills", got)
	}
	if got := f.postedAccountNet(f.usdAPAccount.Id, true); got != 0 {
		t.Fatalf("USD AP foreign net = %d, want 0 after voiding all bills", got)
	}

	f.assertIntegrityAndAudit()
}

func TestForeignBillPaymentRefusesMixedCurrencyApplications(t *testing.T) {
	ctx := context.Background()
	f := newBillFXTestFixture(t, true)
	vendorUSDID := int64(f.vendorUSD.GetFloat("public_id"))
	vendorCADID := int64(f.vendorCAD.GetFloat("public_id"))
	empID := int64(f.employee.GetFloat("public_id"))

	// Also enable EUR + add EUR bank and EUR bill for third-currency tests.
	if _, err := f.svc.EnableCompanyCurrency(ctx, f.env.actor, f.company.Id, "EUR"); err != nil {
		t.Fatalf("EnableCompanyCurrency(EUR): %v", err)
	}
	bankEUR := core.NewRecord(f.env.collection(ledger.CollectionAccounts))
	bankEUR.Set("public_id", 7180)
	bankEUR.Set("company", f.company.Id)
	bankEUR.Set("code", "1020")
	bankEUR.Set("name", "EUR Chequing")
	bankEUR.Set("type", "asset")
	bankEUR.Set("subtype", "bank")
	bankEUR.Set("normal_balance", "debit")
	bankEUR.Set("currency_code", "EUR")
	bankEUR.Set("is_active", true)
	bankEUR.Set("balance_cents", int64(0))
	f.env.save(bankEUR, "EUR bank")

	usdBill := f.postUSDBill("MIX-USD-1", "2026-03-01", "1.30", 10000)

	eurDraft, err := f.svc.SaveBill(ctx, f.env.actor, f.company.Id, ledger.BillInput{
		ContactID: vendorUSDID, BillNo: "MIX-EUR-1", BillDate: "2026-03-01", DueDate: "2026-03-31",
		CurrencyCode: "EUR", FXRate: "1.45",
		Lines: []ledger.DocumentLineInput{{AccountID: 7106, Description: "EU", Quantity: "1", UnitPriceCents: 10000}},
	})
	if err != nil {
		t.Fatalf("SaveBill EUR: %v", err)
	}
	eurBill, err := f.svc.PostBill(ctx, f.env.actor, f.company.Id, eurDraft.ID)
	if err != nil {
		t.Fatalf("PostBill EUR: %v", err)
	}

	cadDraft, err := f.svc.SaveBill(ctx, f.env.actor, f.company.Id, ledger.BillInput{
		ContactID: vendorCADID, BillNo: "MIX-CAD-1", BillDate: "2026-03-01", DueDate: "2026-03-31",
		Lines: []ledger.DocumentLineInput{{AccountID: 7106, Description: "CA", Quantity: "1", UnitPriceCents: 10000}},
	})
	if err != nil {
		t.Fatalf("SaveBill CAD: %v", err)
	}
	cadBill, err := f.svc.PostBill(ctx, f.env.actor, f.company.Id, cadDraft.ID)
	if err != nil {
		t.Fatalf("PostBill CAD: %v", err)
	}

	reimbDraft, err := f.svc.SaveBill(ctx, f.env.actor, f.company.Id, ledger.BillInput{
		ContactID: empID, BillType: "employee_reimbursement", BillNo: "MIX-REIMB-1", BillDate: "2026-03-01", DueDate: "2026-03-31",
		Lines: []ledger.DocumentLineInput{{AccountID: 7106, Description: "Travel", Quantity: "1", UnitPriceCents: 5000}},
	})
	if err != nil {
		t.Fatalf("SaveBill reimb: %v", err)
	}
	reimbBill, err := f.svc.PostBill(ctx, f.env.actor, f.company.Id, reimbDraft.ID)
	if err != nil {
		t.Fatalf("PostBill reimb: %v", err)
	}

	cases := []struct {
		name  string
		input ledger.BillPaymentInput
		want  error
	}{
		{
			name: "USD payment from EUR (third-currency) bank refused",
			input: ledger.BillPaymentInput{
				ContactID: vendorUSDID, PaymentDate: "2026-03-15", PaidFromAccountID: 7180,
				CurrencyCode: "USD", FXRate: "1.35", AmountCents: 10000,
				Applications: []ledger.BillPaymentApplicationInput{{BillID: usdBill.ID, AmountCents: 10000}},
			},
			want: ledger.ErrUnsupportedForeignBillPayment,
		},
		{
			name: "CAD payment from USD bank refused",
			input: ledger.BillPaymentInput{
				ContactID: vendorCADID, PaymentDate: "2026-03-15", PaidFromAccountID: 7102,
				AmountCents:  10000,
				Applications: []ledger.BillPaymentApplicationInput{{BillID: cadBill.ID, AmountCents: 10000}},
			},
			want: ledger.ErrUnsupportedForeignBillPayment,
		},
		{
			name: "USD payment applying EUR bill refused",
			input: ledger.BillPaymentInput{
				ContactID: vendorUSDID, PaymentDate: "2026-03-15", PaidFromAccountID: 7102,
				CurrencyCode: "USD", FXRate: "1.35", AmountCents: 10000,
				Applications: []ledger.BillPaymentApplicationInput{{BillID: eurBill.ID, AmountCents: 10000}},
			},
			want: ledger.ErrUnsupportedForeignBillPayment,
		},
		{
			name: "USD payment mixing USD bill and EUR bill refused",
			input: ledger.BillPaymentInput{
				ContactID: vendorUSDID, PaymentDate: "2026-03-15", PaidFromAccountID: 7102,
				CurrencyCode: "USD", FXRate: "1.35", AmountCents: 20000,
				Applications: []ledger.BillPaymentApplicationInput{
					{BillID: usdBill.ID, AmountCents: 10000},
					{BillID: eurBill.ID, AmountCents: 10000},
				},
			},
			want: ledger.ErrUnsupportedForeignBillPayment,
		},
		{
			name: "USD reimbursement payment cannot settle a CAD reimbursement",
			input: ledger.BillPaymentInput{
				ContactID: empID, PaymentType: "employee_reimbursement", PaymentDate: "2026-03-15",
				PaidFromAccountID: 7101, CurrencyCode: "USD", AmountCents: 5000,
				Applications: []ledger.BillPaymentApplicationInput{{BillID: reimbBill.ID, AmountCents: 5000}},
			},
			want: ledger.ErrUnsupportedForeignBillPayment,
		},
		{
			name: "Employee reimbursement from USD bank refused",
			input: ledger.BillPaymentInput{
				ContactID: empID, PaymentType: "employee_reimbursement", PaymentDate: "2026-03-15",
				PaidFromAccountID: 7102, AmountCents: 5000,
				Applications: []ledger.BillPaymentApplicationInput{{BillID: reimbBill.ID, AmountCents: 5000}},
			},
			want: ledger.ErrUnsupportedForeignBillPayment,
		},
		{
			name: "Duplicate bill_id exceeding open balance refused on save",
			input: ledger.BillPaymentInput{
				ContactID: vendorUSDID, PaymentDate: "2026-03-15", PaidFromAccountID: 7101,
				CurrencyCode: "USD", FXRate: "1.35", AmountCents: 12000,
				Applications: []ledger.BillPaymentApplicationInput{
					{BillID: usdBill.ID, AmountCents: 6000},
					{BillID: usdBill.ID, AmountCents: 6000},
				},
			},
			want: ledger.ErrDocumentConflict,
		},
	}

	bpBefore := f.countCompanyRecords(ledger.CollectionBillPayments)
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := f.svc.SaveBillPayment(ctx, f.env.actor, f.company.Id, tc.input); !errors.Is(err, tc.want) {
				t.Fatalf("SaveBillPayment(%s): err = %v, want %v", tc.name, err, tc.want)
			}
		})
	}
	if f.countCompanyRecords(ledger.CollectionBillPayments) != bpBefore {
		t.Fatal("rejected SaveBillPayment calls created unexpected rows")
	}

	f.assertIntegrityAndAudit()
}

func TestForeignBillPaymentRollbacksOnMissingRateBalanceAndFXAccount(t *testing.T) {
	ctx := context.Background()
	f := newBillFXTestFixture(t, true)
	vendorUSDID := int64(f.vendorUSD.GetFloat("public_id"))
	bill := f.postUSDBill("RB-USD-1", "2026-03-01", "1.30", 10000)

	// 1. Missing exchange rate -> atomic rollback (no JE, bill stays posted/unpaid, payment stays draft).
	draftNoRate, err := f.svc.SaveBillPayment(ctx, f.env.actor, f.company.Id, ledger.BillPaymentInput{
		ContactID:         vendorUSDID,
		PaymentNo:         "PAY-NORATE",
		PaymentDate:       "2026-03-15",
		PaidFromAccountID: 7102,
		AmountCents:       10000,
		Applications:      []ledger.BillPaymentApplicationInput{{BillID: bill.ID, AmountCents: 10000}},
	})
	if err != nil {
		t.Fatalf("SaveBillPayment no-rate draft: %v", err)
	}
	jeBefore := f.countCompanyRecords(ledger.CollectionJournalEntries)
	auditBefore := f.countCompanyRecords(audit.CollectionAuditRows)
	if _, err := f.svc.PostBillPayment(ctx, f.env.actor, f.company.Id, draftNoRate.ID); !errors.Is(err, ledger.ErrMissingExchangeRate) {
		t.Fatalf("PostBillPayment missing rate: err = %v, want ErrMissingExchangeRate", err)
	}
	if f.countCompanyRecords(ledger.CollectionJournalEntries) != jeBefore || f.countCompanyRecords(audit.CollectionAuditRows) != auditBefore {
		t.Fatal("missing-rate failure leaked JE or audit row")
	}
	if p := f.reloadBillPaymentByPublicID(draftNoRate.ID); p.GetString("status") != "draft" || p.GetString("journal_entry") != "" || p.GetString("fx_rate") != "" {
		t.Fatalf("missing-rate failure mutated payment: status=%q je=%q rate=%q", p.GetString("status"), p.GetString("journal_entry"), p.GetString("fx_rate"))
	}
	if b := f.reloadBillByPublicID(bill.ID); b.GetString("status") != "posted" || int64(b.GetFloat("amount_paid_cents")) != 0 {
		t.Fatalf("missing-rate failure mutated bill: status=%q paid=%v", b.GetString("status"), b.GetFloat("amount_paid_cents"))
	}

	// 2. Missing/miswired exchange_gain_loss_account when residual != 0 -> fails closed with full rollback!
	if _, err := ledger.UpsertExchangeRate(f.env.app, ledger.ExchangeRateWriteInput{
		CompanyID: f.company.Id,
		BaseCode:  "USD",
		QuoteCode: "CAD",
		Rate:      "1.35",
		RateDate:  "2026-03-10",
		Source:    ledger.ExchangeRateSourceManual,
	}); err != nil {
		t.Fatalf("seed rate 1.35: %v", err)
	}
	comp := f.reloadCompany()
	origFXAccID := comp.GetString("exchange_gain_loss_account")
	comp.Set("exchange_gain_loss_account", "")
	f.env.save(comp, "clear company exchange_gain_loss_account")

	if _, err := f.svc.PostBillPayment(ctx, f.env.actor, f.company.Id, draftNoRate.ID); !errors.Is(err, ledger.ErrMissingControlAccount) {
		t.Fatalf("PostBillPayment without exchange_gain_loss_account: err = %v, want ErrMissingControlAccount", err)
	}
	if f.countCompanyRecords(ledger.CollectionJournalEntries) != jeBefore || f.reloadBillByPublicID(bill.ID).GetString("status") != "posted" {
		t.Fatal("missing FX account failure leaked mutations")
	}
	// Restore FX account.
	comp.Set("exchange_gain_loss_account", origFXAccID)
	f.env.save(comp, "restore exchange_gain_loss_account")

	// 3. Stale/over-applied balance rollback: two drafts both targeting full 10,000 of the same bill;
	//    first posts, second fails closed on PostBillPayment without mutating ledger or bill!
	draftCompeting, err := f.svc.SaveBillPayment(ctx, f.env.actor, f.company.Id, ledger.BillPaymentInput{
		ContactID:         vendorUSDID,
		PaymentNo:         "PAY-COMPETE",
		PaymentDate:       "2026-03-16",
		PaidFromAccountID: 7102,
		AmountCents:       10000,
		Applications:      []ledger.BillPaymentApplicationInput{{BillID: bill.ID, AmountCents: 10000}},
	})
	if err != nil {
		t.Fatalf("SaveBillPayment competing: %v", err)
	}
	if _, err := f.svc.PostBillPayment(ctx, f.env.actor, f.company.Id, draftNoRate.ID); err != nil {
		t.Fatalf("PostBillPayment first: %v", err)
	}
	jeAfterFirst := f.countCompanyRecords(ledger.CollectionJournalEntries)
	usdBankBalAfterFirst := int64(f.reloadAccount(f.bankUSD).GetFloat("balance_cents"))
	if _, err := f.svc.PostBillPayment(ctx, f.env.actor, f.company.Id, draftCompeting.ID); !errors.Is(err, ledger.ErrDocumentConflict) {
		t.Fatalf("PostBillPayment competing over-balance: err = %v, want ErrDocumentConflict", err)
	}
	if f.countCompanyRecords(ledger.CollectionJournalEntries) != jeAfterFirst ||
		int64(f.reloadAccount(f.bankUSD).GetFloat("balance_cents")) != usdBankBalAfterFirst ||
		f.reloadBillPaymentByPublicID(draftCompeting.ID).GetString("status") != "draft" {
		t.Fatal("over-balance PostBillPayment failure leaked mutations")
	}

	f.assertIntegrityAndAudit()
}

func TestForeignBillPaymentAuthIdempotencyAndTenantIsolation(t *testing.T) {
	ctx := context.Background()
	f := newBillFXTestFixture(t, true)
	env := f.env
	vendorUSDID := int64(f.vendorUSD.GetFloat("public_id"))

	if _, err := ledger.UpsertExchangeRate(env.app, ledger.ExchangeRateWriteInput{
		CompanyID: f.company.Id, BaseCode: "USD", QuoteCode: "CAD", Rate: "1.35", RateDate: "2026-03-01", Source: ledger.ExchangeRateSourceManual,
	}); err != nil {
		t.Fatalf("seed rate: %v", err)
	}
	bill := f.postUSDBill("AUTH-BP-1", "2026-03-01", "1.30", 10000)

	// Staff without Vendors section (Banking-only) and read-only API key are denied.
	createCustomStaff := func(email string, sections []string) (*access.Principal, *core.Record) {
		staff := env.createStaff(email)
		env.acceptCurrentLegal(staff)
		mem := core.NewRecord(env.collection(auth.CollectionCompanyMembers))
		mem.Set("company", f.company.Id)
		mem.Set("user", staff.Id)
		mem.Set("role", string(auth.RoleCustom))
		mem.Set("sections", sections)
		mem.Set("active", true)
		env.save(mem, "membership "+email)
		p, err := env.access.ResolvePrincipal(env.app, staff)
		if err != nil {
			t.Fatalf("ResolvePrincipal(%s): %v", email, err)
		}
		return p, mem
	}
	bankingOnly, _ := createCustomStaff("bp-banking@example.test", []string{string(auth.SectionBanking)})
	vendorsStaff, vendorsMem := createCustomStaff("bp-vendors@example.test", []string{string(auth.SectionVendors)})
	readOnlyKey, err := access.NewAPIKeyPrincipal(env.app, "bp-read-key", f.company.Id, []string{"bills:read"})
	if err != nil {
		t.Fatalf("NewAPIKeyPrincipal: %v", err)
	}

	payIn := ledger.BillPaymentInput{
		ContactID:         vendorUSDID,
		PaymentNo:         "PAY-IDEM-1",
		PaymentDate:       "2026-03-10",
		PaidFromAccountID: 7102,
		AmountCents:       10000,
		IdempotencyKey:    "bp-save-idem-1",
		Applications:      []ledger.BillPaymentApplicationInput{{BillID: bill.ID, AmountCents: 10000}},
	}
	if _, err := f.svc.SaveBillPayment(ctx, nil, f.company.Id, payIn); !errors.Is(err, access.ErrInvalidActor) {
		t.Fatalf("nil actor err = %v, want ErrInvalidActor", err)
	}
	if _, err := f.svc.SaveBillPayment(ctx, bankingOnly, f.company.Id, payIn); !errors.Is(err, access.ErrSectionForbidden) {
		t.Fatalf("banking-only SaveBillPayment err = %v, want ErrSectionForbidden", err)
	}
	if _, err := f.svc.SaveBillPayment(ctx, readOnlyKey, f.company.Id, payIn); !errors.Is(err, access.ErrPermissionDenied) {
		t.Fatalf("read-only key SaveBillPayment err = %v, want ErrPermissionDenied", err)
	}

	// Vendors staff saves with idempotency; replay returns same payment; mutated payload clashes!
	first, err := f.svc.SaveBillPayment(ctx, vendorsStaff, f.company.Id, payIn)
	if err != nil || first.Replayed {
		t.Fatalf("first SaveBillPayment: res=%+v err=%v", first, err)
	}
	replayed, err := f.svc.SaveBillPayment(ctx, vendorsStaff, f.company.Id, payIn)
	if err != nil || !replayed.Replayed || replayed.ID != first.ID {
		t.Fatalf("replayed SaveBillPayment: res=%+v err=%v", replayed, err)
	}
	clash := payIn
	clash.FXRate = "1.36"
	if _, err := f.svc.SaveBillPayment(ctx, vendorsStaff, f.company.Id, clash); !errors.Is(err, ledger.ErrV1IdempotencyClash) {
		t.Fatalf("idempotency clash err = %v, want ErrV1IdempotencyClash", err)
	}

	// Live membership revocation blocks PostBillPayment!
	vendorsMem.Set("active", false)
	env.save(vendorsMem, "revoke vendors staff")
	if _, err := f.svc.PostBillPayment(ctx, vendorsStaff, f.company.Id, first.ID); !errors.Is(err, access.ErrAccessDenied) {
		t.Fatalf("revoked PostBillPayment err = %v, want ErrAccessDenied", err)
	}

	// Owner posts cleanly.
	posted, err := f.svc.PostBillPayment(ctx, env.actor, f.company.Id, first.ID)
	if err != nil {
		t.Fatalf("owner PostBillPayment: %v", err)
	}

	// Cross-tenant isolation: Tenant B cannot post or void Tenant A's payment and cannot use Tenant A's rate!
	companyB := env.createCompany("Tenant B BP Ltd", "tenant-b-bp")
	staffB := env.createStaff("tenantb-bp@example.test")
	env.acceptCurrentLegal(staffB)
	env.addMembership(companyB, staffB)
	actorB, err := env.access.ResolvePrincipal(env.app, staffB)
	if err != nil {
		t.Fatalf("ResolvePrincipal(staffB): %v", err)
	}
	if _, err := f.svc.VoidBillPayment(ctx, actorB, f.company.Id, posted.ID); !errors.Is(err, access.ErrAccessDenied) {
		t.Fatalf("cross-tenant VoidBillPayment(companyA): err = %v, want ErrAccessDenied", err)
	}
	if _, err := f.svc.VoidBillPayment(ctx, actorB, companyB.Id, posted.ID); !errors.Is(err, ledger.ErrDocumentNotFound) {
		t.Fatalf("cross-tenant VoidBillPayment(companyB with A pubID): err = %v, want ErrDocumentNotFound", err)
	}

	f.assertIntegrityAndAudit()
}

func TestForeignBillPaymentPostsUnappliedCreditAtPaymentRate(t *testing.T) {
	ctx := context.Background()
	f := newBillFXTestFixture(t, true)
	bill := f.postUSDBill("PART-USD", "2026-03-01", "1.30", 10000)
	bp, err := f.svc.SaveBillPayment(ctx, f.env.actor, f.company.Id, ledger.BillPaymentInput{
		ContactID: f.vendorUSD.GetInt64("public_id"), PaymentDate: "2026-03-15",
		PaidFromAccountID: f.bankUSD.GetInt64("public_id"), CurrencyCode: "USD",
		FXRate: "1.35", AmountCents: 15000,
		Applications: []ledger.BillPaymentApplicationInput{{BillID: bill.ID, AmountCents: 10000}},
	})
	if err != nil {
		t.Fatal(err)
	}
	bp, err = f.svc.PostBillPayment(ctx, f.env.actor, f.company.Id, bp.ID)
	if err != nil || bp.HomeAmountCents == nil || *bp.HomeAmountCents != 20250 {
		t.Fatalf("partly applied payment = %+v, err=%v", bp, err)
	}
	if home, foreign := f.postedAccountNet(f.usdAPAccount.Id, false), f.postedAccountNet(f.usdAPAccount.Id, true); home != 6750 || foreign != 5000 {
		t.Fatalf("unapplied credit home=%d USD=%d", home, foreign)
	}

	credit, err := f.svc.SaveBillPayment(ctx, f.env.actor, f.company.Id, ledger.BillPaymentInput{
		ContactID: f.vendorUSD.GetInt64("public_id"), PaymentDate: "2026-03-15",
		PaidFromAccountID: f.bankUSD.GetInt64("public_id"), CurrencyCode: "USD",
		FXRate: "1.35", AmountCents: 2000,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.PostBillPayment(ctx, f.env.actor, f.company.Id, credit.ID); err != nil {
		t.Fatal(err)
	}
	if home, foreign := f.postedAccountNet(f.usdAPAccount.Id, false), f.postedAccountNet(f.usdAPAccount.Id, true); home != 9450 || foreign != 7000 {
		t.Fatalf("additional unapplied credit home=%d USD=%d", home, foreign)
	}
	if _, err := f.svc.VoidBillPayment(ctx, f.env.actor, f.company.Id, bp.ID); err != nil {
		t.Fatal(err)
	}
	if home, foreign := f.postedAccountNet(f.usdAPAccount.Id, false), f.postedAccountNet(f.usdAPAccount.Id, true); home != -10300 || foreign != -8000 {
		t.Fatalf("restored AP carrying value home=%d USD=%d", home, foreign)
	}
	f.assertIntegrityAndAudit()
}
