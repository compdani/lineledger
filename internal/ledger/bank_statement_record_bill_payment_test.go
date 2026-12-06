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
	"github.com/compdani/lineledger/internal/bankstatement"
	"github.com/compdani/lineledger/internal/ledger"
)

func insertSystemControlAccount(
	t *testing.T,
	app core.App,
	company *core.Record,
	pubID int64,
	code, name, typ, subtype, normal string,
) *core.Record {
	t.Helper()
	col, err := app.FindCollectionByNameOrId(ledger.CollectionAccounts)
	if err != nil {
		t.Fatalf("find accounts collection: %v", err)
	}
	rec := core.NewRecord(col)
	rec.Set("public_id", pubID)
	rec.Set("company", company.Id)
	rec.Set("code", code)
	rec.Set("name", name)
	rec.Set("type", typ)
	rec.Set("subtype", subtype)
	rec.Set("normal_balance", normal)
	rec.Set("is_system", true)
	rec.Set("is_active", true)
	rec.Set("balance_cents", 0)
	if err := app.Save(rec); err != nil {
		t.Fatalf("save system control account %s: %v", code, err)
	}
	return rec
}

func insertBillTestContact(
	t *testing.T,
	app core.App,
	companyID string,
	pubID int64,
	name string,
	isVendor bool,
	isEmployee bool,
) *core.Record {
	t.Helper()
	col, err := app.FindCollectionByNameOrId(ledger.CollectionContacts)
	if err != nil {
		t.Fatalf("find contacts collection: %v", err)
	}
	rec := core.NewRecord(col)
	rec.Set("public_id", pubID)
	rec.Set("company", companyID)
	rec.Set("display_name", name)
	rec.Set("is_vendor", isVendor)
	rec.Set("is_employee", isEmployee)
	rec.Set("is_active", true)
	if err := app.Save(rec); err != nil {
		t.Fatalf("save contact %s: %v", name, err)
	}
	return rec
}

func createAndPostBill(
	t *testing.T,
	svc *ledger.Service,
	actor *access.Principal,
	companyID string,
	contactID int64,
	billType string,
	expenseAccID int64,
	billNo string,
	date string,
	amountCents ledger.Cents,
) ledger.BillResult {
	t.Helper()
	ctx := context.Background()
	draft, err := svc.SaveBill(ctx, actor, companyID, ledger.BillInput{
		ContactID: contactID,
		BillType:  billType,
		BillNo:    billNo,
		BillDate:  date,
		DueDate:   date,
		Lines: []ledger.DocumentLineInput{{
			AccountID:      expenseAccID,
			Description:    "Services",
			Quantity:       "1",
			UnitPriceCents: amountCents,
		}},
	})
	if err != nil {
		t.Fatalf("SaveBill %s: %v", billNo, err)
	}
	posted, err := svc.PostBill(ctx, actor, companyID, draft.ID)
	if err != nil {
		t.Fatalf("PostBill %s: %v", billNo, err)
	}
	return posted
}

func findBillRecordByPubID(t *testing.T, app core.App, companyID string, pubID int64) *core.Record {
	t.Helper()
	rec, err := app.FindFirstRecordByFilter(
		ledger.CollectionBills,
		"company = {:c} && public_id = {:id}",
		dbx.Params{"c": companyID, "id": pubID},
	)
	if err != nil {
		t.Fatalf("find bill %d: %v", pubID, err)
	}
	return rec
}

func findBillPaymentRecordByPubID(t *testing.T, app core.App, companyID string, pubID int64) *core.Record {
	t.Helper()
	rec, err := app.FindFirstRecordByFilter(
		ledger.CollectionBillPayments,
		"company = {:c} && public_id = {:id}",
		dbx.Params{"c": companyID, "id": pubID},
	)
	if err != nil {
		t.Fatalf("find bill payment %d: %v", pubID, err)
	}
	return rec
}

func findBillPaymentApps(t *testing.T, app core.App, companyID, paymentRecID string) []*core.Record {
	t.Helper()
	recs, err := app.FindRecordsByFilter(
		ledger.CollectionBillPaymentApplications,
		"company = {:c} && bill_payment = {:p}",
		"public_id",
		100,
		0,
		dbx.Params{"c": companyID, "p": paymentRecID},
	)
	if err != nil {
		t.Fatalf("find bill payment apps for %s: %v", paymentRecID, err)
	}
	return recs
}

// TestBankStatementRecordBillPaymentSingleAndCreditCard verifies Laravel
// RecordStatementLine's single-bill payment branch on both bank and credit-card
// accounts: BillPayment + BillPaymentApplication creation, bill status -> paid,
// journal_entries source_kind = "bill_payment" + source_public_id, DR AP (with
// vendor contact) / CR bank (no contact), statement line linkage & suggestion
// stamping (clearing tax, preserving existing suggestion_source / category),
// manual-void source lock, integrity, and hash-chained audit verification.
func TestBankStatementRecordBillPaymentSingleAndCreditCard(t *testing.T) {
	env := newAccountEnv(t)
	svc := ledger.NewService(env.app, env.access)
	ctx := context.Background()
	companyID := env.company.Id

	bank := insertBankRecTestAccount(t, env, env.company, 9101, "1000", "Operating Chequing", "asset", "bank", "debit", "")
	card := insertBankRecTestAccount(t, env, env.company, 9102, "2100", "Corporate Visa", "liability", "credit_card", "credit", "")
	ap := insertSystemControlAccount(t, env.app, env.company, 9103, "2000", "Accounts Payable", "liability", "accounts_payable", "credit")
	expense := insertBankRecTestAccount(t, env, env.company, 9104, "6010", "Consulting", "expense", "expense", "debit", "")
	vendor := insertBillTestContact(t, env.app, companyID, 9111, "Northwind Vendor", true, false)

	// Open vendor bills: $2,520.00 (paid from chequing) and $500.00 (paid from credit card).
	bill1 := createAndPostBill(t, svc, env.actor, companyID, 9111, "vendor", 9104, "BILL-BP-1", "2026-06-01", 252000)
	bill2 := createAndPostBill(t, svc, env.actor, companyID, 9111, "vendor", 9104, "BILL-BP-2", "2026-06-02", 50000)

	// Seed a purchase tax code to verify tax codes passed on the bill path are ignored & cleared.
	taxCol, err := env.app.FindCollectionByNameOrId(ledger.CollectionTaxCodes)
	if err != nil {
		t.Fatalf("find tax_codes: %v", err)
	}
	gst := core.NewRecord(taxCol)
	gst.Set("public_id", int64(9191))
	gst.Set("company", companyID)
	gst.Set("code", "GST-BP")
	gst.Set("name", "GST")
	gst.Set("rate", "5.0000")
	gst.Set("applies_to", "both")
	gst.Set("is_recoverable", true)
	gst.Set("is_active", true)
	if err := env.app.Save(gst); err != nil {
		t.Fatalf("save GST tax code: %v", err)
	}

	bankCommit := stageMatchAndCommitCSV(t, svc, env.actor, companyID, 9101, "bp-bank.csv",
		"Date,Description,Amount,Reference\n2026-06-10,WIRE NORTHWIND,-2520.00,WIRE-881\n", true)
	bankLine := bankCommit.Import.Lines[0]

	// Pre-populate suggested_account, suggested_tax_code, and suggestion_source = "open_bill"
	// to confirm RecordBankStatementLine preserves suggestion_source and existing category
	// when AccountID==0, while clearing tax suggestions.
	lineRec, err := env.app.FindRecordById(ledger.CollectionBankStatementLines, bankLine.RecordID)
	if err != nil {
		t.Fatalf("find bank statement line: %v", err)
	}
	lineRec.Set("reference", "WIRE-881")
	lineRec.Set("suggested_account", expense.Id)
	lineRec.Set("suggested_tax_code", gst.Id)
	lineRec.Set("suggestion_source", ledger.StatementSuggestionSourceOpenBill)
	if err := env.app.Save(lineRec); err != nil {
		t.Fatalf("seed line suggestions: %v", err)
	}

	res, err := svc.RecordBankStatementLine(ctx, env.actor, companyID, ledger.BankStatementLineRecordInput{
		StatementLineID: bankLine.ID,
		ContactID:       int64Ptr(9111),
		BillID:          int64Ptr(bill1.ID),
		TaxCodeID:       int64Ptr(9191), // ignored on bill path
		IdempotencyKey:  "bp-single-1",
	})
	if err != nil {
		t.Fatalf("RecordBankStatementLine single bill: %v", err)
	}
	if res.Replayed || res.BillPaymentID == nil || *res.BillPaymentID <= 0 || res.BillPaymentNo == "" ||
		res.JournalEntryID <= 0 || res.BankJournalLineID <= 0 || res.ContraJournalLineID <= 0 {
		t.Fatalf("unexpected bill-payment record result: %+v", res)
	}
	if res.AmountCents != -252000 || res.HomeAmountCents != 252000 ||
		res.AccountCurrency != "CAD" || res.HomeCurrency != "CAD" || res.FXRate != "" {
		t.Fatalf("unexpected amounts/currency: %+v", res)
	}

	// Verify statement line stamping & linkage.
	if res.Line.MatchStatus != ledger.StatementLineMatchStatusCreated ||
		res.Line.CreatedJournalEntryID == nil || *res.Line.CreatedJournalEntryID != res.JournalEntryID ||
		res.Line.MatchedJournalLineID == nil || *res.Line.MatchedJournalLineID != res.BankJournalLineID ||
		res.Line.SuggestedContactID == nil || *res.Line.SuggestedContactID != 9111 ||
		res.Line.SuggestedBillID == nil || *res.Line.SuggestedBillID != bill1.ID ||
		len(res.Line.SuggestedBillAllocations) != 0 ||
		res.Line.SuggestedTaxCodeID != nil || res.Line.SuggestedSecondaryTaxCodeID != nil ||
		res.Line.SuggestedAccountID == nil || *res.Line.SuggestedAccountID != 9104 ||
		res.Line.SuggestionSource != ledger.StatementSuggestionSourceOpenBill {
		t.Fatalf("unexpected stamped statement line: %+v", res.Line)
	}

	// Verify BillPayment + BillPaymentApplication + Bill state.
	bpRec := findBillPaymentRecordByPubID(t, env.app, companyID, *res.BillPaymentID)
	if bpRec.GetString("status") != "posted" ||
		bpRec.GetString("payment_type") != "vendor" ||
		bpRec.GetString("payment_date") != "2026-06-10" ||
		bpRec.GetInt64("amount_cents") != 252000 ||
		bpRec.GetString("paid_from_account") != bank.Id ||
		bpRec.GetString("contact") != vendor.Id ||
		bpRec.GetString("reference") != "WIRE-881" ||
		bpRec.GetString("memo") != "WIRE NORTHWIND" {
		t.Fatalf("unexpected bill_payments record: status=%q type=%q date=%q amt=%d ref=%q memo=%q",
			bpRec.GetString("status"), bpRec.GetString("payment_type"), bpRec.GetString("payment_date"),
			bpRec.GetInt64("amount_cents"), bpRec.GetString("reference"), bpRec.GetString("memo"))
	}
	apps := findBillPaymentApps(t, env.app, companyID, bpRec.Id)
	if len(apps) != 1 || apps[0].GetInt64("amount_cents") != 252000 {
		t.Fatalf("unexpected bill_payment_applications: count=%d", len(apps))
	}
	bill1After := findBillRecordByPubID(t, env.app, companyID, bill1.ID)
	if bill1After.GetString("status") != "paid" || bill1After.GetInt64("amount_paid_cents") != 252000 {
		t.Fatalf("bill1 not paid: status=%q paid=%d", bill1After.GetString("status"), bill1After.GetInt64("amount_paid_cents"))
	}

	// Verify journal entry source association: source_kind == "bill_payment", source_public_id == billPaymentID!
	jeRec, err := env.app.FindFirstRecordByFilter(
		ledger.CollectionJournalEntries,
		"company = {:c} && public_id = {:id}",
		dbx.Params{"c": companyID, "id": res.JournalEntryID},
	)
	if err != nil {
		t.Fatalf("find JE: %v", err)
	}
	if jeRec.GetString("source_kind") != ledger.BillPaymentSourceKind ||
		jeRec.GetInt64("source_public_id") != *res.BillPaymentID ||
		!jeRec.GetBool("has_source_public_id") ||
		bpRec.GetString("journal_entry") != jeRec.Id {
		t.Fatalf("wrong JE source association: source_kind=%q source_pub=%d has=%v bp_je=%q je=%q",
			jeRec.GetString("source_kind"), jeRec.GetInt64("source_public_id"), jeRec.GetBool("has_source_public_id"),
			bpRec.GetString("journal_entry"), jeRec.Id)
	}

	// Verify legs: DR AP with vendor contact, CR bank with no contact.
	bankJL := findJournalLineRecord(t, env.app, companyID, res.BankJournalLineID)
	contraJL := findJournalLineRecord(t, env.app, companyID, res.ContraJournalLineID)
	if bankJL.GetString("account") != bank.Id || bankJL.GetInt64("credit_cents") != 252000 || bankJL.GetInt64("debit_cents") != 0 || bankJL.GetString("contact") != "" {
		t.Fatalf("unexpected bank leg: acc=%s debit=%d credit=%d contact=%q", bankJL.GetString("account"), bankJL.GetInt64("debit_cents"), bankJL.GetInt64("credit_cents"), bankJL.GetString("contact"))
	}
	if contraJL.GetString("account") != ap.Id || contraJL.GetInt64("debit_cents") != 252000 || contraJL.GetInt64("credit_cents") != 0 || contraJL.GetString("contact") != vendor.Id {
		t.Fatalf("unexpected AP leg: acc=%s debit=%d credit=%d contact=%q", contraJL.GetString("account"), contraJL.GetInt64("debit_cents"), contraJL.GetInt64("credit_cents"), contraJL.GetString("contact"))
	}

	// Manual journal void must be blocked on source-linked bill payment entry.
	if _, err := svc.Execute(ctx, env.actor, companyID, ledger.Command{
		Action:          ledger.ActionVoid,
		EntryID:         res.JournalEntryID,
		Revision:        1,
		Date:            "2026-06-15",
		ConfirmWarnings: true,
	}); !errors.Is(err, ledger.ErrJournalConflict) {
		t.Fatalf("expected ErrJournalConflict voiding bill-payment JE directly, got %v", err)
	}

	// Pay bill2 from a home-currency credit-card statement line (verifying check_number -> reference fallback).
	cardCommit := stageMatchAndCommitCSV(t, svc, env.actor, companyID, 9102, "bp-card.csv",
		"Date,Description,Amount\n2026-06-12,VISA PAY NORTHWIND,-500.00\n", true)
	cardLineRec, err := env.app.FindRecordById(ledger.CollectionBankStatementLines, cardCommit.Import.Lines[0].RecordID)
	if err != nil {
		t.Fatalf("find card statement line: %v", err)
	}
	cardLineRec.Set("check_number", "CHK-77")
	if err := env.app.Save(cardLineRec); err != nil {
		t.Fatalf("seed card check_number: %v", err)
	}
	cardRes, err := svc.RecordBankStatementLine(ctx, env.actor, companyID, ledger.BankStatementLineRecordInput{
		StatementLineID: cardCommit.Import.Lines[0].ID,
		ContactID:       int64Ptr(9111),
		BillID:          int64Ptr(bill2.ID),
	})
	if err != nil {
		t.Fatalf("RecordBankStatementLine credit-card bill payment: %v", err)
	}
	if cardRes.Line.SuggestionSource != ledger.StatementSuggestionSourceUser {
		t.Fatalf("expected default suggestion_source=user, got %q", cardRes.Line.SuggestionSource)
	}
	cardBP := findBillPaymentRecordByPubID(t, env.app, companyID, *cardRes.BillPaymentID)
	if cardBP.GetString("reference") != "CHK-77" {
		t.Fatalf("credit-card bill payment reference=%q, want CHK-77", cardBP.GetString("reference"))
	}

	// Check live account balances:
	// AP: +252000 + 50000 - 252000 - 50000 = 0
	// Bank (debit-normal): -252000
	// Credit card (credit-normal): +50000
	// Expense (debit-normal): +302000
	reloadBal := func(id string) int64 {
		r, rErr := env.app.FindRecordById(ledger.CollectionAccounts, id)
		if rErr != nil {
			t.Fatalf("reload account %s: %v", id, rErr)
		}
		return r.GetInt64("balance_cents")
	}
	if got := reloadBal(ap.Id); got != 0 {
		t.Fatalf("AP balance=%d, want 0", got)
	}
	if got := reloadBal(bank.Id); got != -252000 {
		t.Fatalf("bank balance=%d, want -252000", got)
	}
	if got := reloadBal(card.Id); got != 50000 {
		t.Fatalf("card balance=%d, want 50000", got)
	}
	if got := reloadBal(expense.Id); got != 302000 {
		t.Fatalf("expense balance=%d, want 302000", got)
	}

	// Import created_count synced to 1 on both imports.
	impAfter, err := svc.GetBankStatementImport(ctx, env.actor, companyID, bankCommit.Import.ID)
	if err != nil || impAfter.CreatedCount != 1 {
		t.Fatalf("bank import created_count=%d err=%v, want 1", impAfter.CreatedCount, err)
	}

	if countAuditActions(t, env.app, companyID, "bill_payment.posted") != 2 {
		t.Fatalf("expected 2 bill_payment.posted audit rows, got %d", countAuditActions(t, env.app, companyID, "bill_payment.posted"))
	}
	if countAuditActions(t, env.app, companyID, "bank_statement_line.recorded") != 2 {
		t.Fatalf("expected 2 bank_statement_line.recorded audit rows, got %d", countAuditActions(t, env.app, companyID, "bank_statement_line.recorded"))
	}
	if integrity, err := ledger.CheckIntegrity(ctx, env.app, companyID); err != nil || !integrity.OK {
		t.Fatalf("CheckIntegrity failed: %+v err=%v", integrity, err)
	}
	if auditRep, err := audit.Verify(env.app, companyID); err != nil || !auditRep.OK {
		t.Fatalf("audit.Verify failed: %+v err=%v", auditRep, err)
	}
}

// TestBankStatementRecordBillPaymentMultiBillPartialAndPrecedence verifies
// explicit multi-bill allocations (with partials allowed), single-bill explicit
// partial allocation, BillAllocations precedence over BillID, and suggested-line
// replacement.
func TestBankStatementRecordBillPaymentMultiBillPartialAndPrecedence(t *testing.T) {
	env := newAccountEnv(t)
	svc := ledger.NewService(env.app, env.access)
	ctx := context.Background()
	companyID := env.company.Id

	insertBankRecTestAccount(t, env, env.company, 9201, "1000", "Chequing", "asset", "bank", "debit", "")
	ap := insertSystemControlAccount(t, env.app, env.company, 9202, "2000", "Accounts Payable", "liability", "accounts_payable", "credit")
	insertBankRecTestAccount(t, env, env.company, 9203, "6010", "Supplies", "expense", "expense", "debit", "")
	insertBillTestContact(t, env.app, companyID, 9211, "Multi Bill Supplier", true, false)

	// 3 bills for multi-bill payment (400 + 250 + 200 -> paying 400 + 250 + 75 = 725).
	billA := createAndPostBill(t, svc, env.actor, companyID, 9211, "vendor", 9203, "MB-A", "2026-06-01", 40000)
	billB := createAndPostBill(t, svc, env.actor, companyID, 9211, "vendor", 9203, "MB-B", "2026-06-02", 25000)
	billC := createAndPostBill(t, svc, env.actor, companyID, 9211, "vendor", 9203, "MB-C", "2026-06-03", 20000)

	// Precedence test bills: single bill (30.00) vs explicit pair (10.00 + 20.00).
	billSingle := createAndPostBill(t, svc, env.actor, companyID, 9211, "vendor", 9203, "MB-SINGLE", "2026-06-04", 3000)
	billP1 := createAndPostBill(t, svc, env.actor, companyID, 9211, "vendor", 9203, "MB-P1", "2026-06-04", 1000)
	billP2 := createAndPostBill(t, svc, env.actor, companyID, 9211, "vendor", 9203, "MB-P2", "2026-06-04", 2000)

	// Existing far-dated entry of -125.00 so line 3 is marked "suggested" before recording.
	_, farLines := postManualEntryForBankRec(t, svc, env, env.company, "2026-06-28", 9203, 9201, 12500, "Far manual charge")

	commitRes := stageMatchAndCommitCSV(t, svc, env.actor, companyID, 9201, "multi.csv",
		"Date,Description,Amount\n"+
			"2026-06-10,BATCH PAY,-725.00\n"+
			"2026-06-11,PRECEDENCE PAY,-30.00\n"+
			"2026-06-05,REMAINDER OF BILL C,-125.00\n",
		true,
	)
	var batchLine, precLine, remLine ledger.BankStatementLineResult
	for _, ln := range commitRes.Import.Lines {
		switch ln.Description {
		case "BATCH PAY":
			batchLine = ln
		case "PRECEDENCE PAY":
			precLine = ln
		case "REMAINDER OF BILL C":
			remLine = ln
		}
	}
	if remLine.MatchStatus != ledger.StatementLineMatchStatusSuggested {
		t.Fatalf("expected suggested status on remLine, got %q", remLine.MatchStatus)
	}

	// 1. Multi-bill payment across A (full), B (full), C (partial 75.00 of 200.00).
	batchRes, err := svc.RecordBankStatementLine(ctx, env.actor, companyID, ledger.BankStatementLineRecordInput{
		StatementLineID: batchLine.ID,
		ContactID:       int64Ptr(9211),
		BillAllocations: []ledger.BankStatementBillAllocation{
			{BillID: billA.ID, AmountCents: 40000},
			{BillID: billB.ID, AmountCents: 25000},
			{BillID: billC.ID, AmountCents: 7500},
		},
	})
	if err != nil {
		t.Fatalf("record multi-bill payment: %v", err)
	}
	if batchRes.BillPaymentID == nil {
		t.Fatalf("expected BillPaymentID on multi-bill result")
	}
	bpRec := findBillPaymentRecordByPubID(t, env.app, companyID, *batchRes.BillPaymentID)
	if apps := findBillPaymentApps(t, env.app, companyID, bpRec.Id); len(apps) != 3 {
		t.Fatalf("expected 3 bill_payment_applications, got %d", len(apps))
	}
	if a := findBillRecordByPubID(t, env.app, companyID, billA.ID); a.GetString("status") != "paid" || a.GetInt64("amount_paid_cents") != 40000 {
		t.Fatalf("billA state: status=%q paid=%d", a.GetString("status"), a.GetInt64("amount_paid_cents"))
	}
	if b := findBillRecordByPubID(t, env.app, companyID, billB.ID); b.GetString("status") != "paid" || b.GetInt64("amount_paid_cents") != 25000 {
		t.Fatalf("billB state: status=%q paid=%d", b.GetString("status"), b.GetInt64("amount_paid_cents"))
	}
	if c := findBillRecordByPubID(t, env.app, companyID, billC.ID); c.GetString("status") != "partial" || c.GetInt64("amount_paid_cents") != 7500 {
		t.Fatalf("billC state: status=%q paid=%d", c.GetString("status"), c.GetInt64("amount_paid_cents"))
	}
	if batchRes.Line.SuggestedBillID != nil || len(batchRes.Line.SuggestedBillAllocations) != 3 {
		t.Fatalf("expected nil suggested_bill_id and 3 suggested_bill_allocations, got bill=%v allocs=%+v",
			batchRes.Line.SuggestedBillID, batchRes.Line.SuggestedBillAllocations)
	}

	// 2. BillAllocations takes precedence over BillID.
	precRes, err := svc.RecordBankStatementLine(ctx, env.actor, companyID, ledger.BankStatementLineRecordInput{
		StatementLineID: precLine.ID,
		ContactID:       int64Ptr(9211),
		BillID:          int64Ptr(billSingle.ID),
		BillAllocations: []ledger.BankStatementBillAllocation{
			{BillID: billP1.ID, AmountCents: 1000},
			{BillID: billP2.ID, AmountCents: 2000},
		},
	})
	if err != nil {
		t.Fatalf("record precedence payment: %v", err)
	}
	if s := findBillRecordByPubID(t, env.app, companyID, billSingle.ID); s.GetString("status") != "posted" || s.GetInt64("amount_paid_cents") != 0 {
		t.Fatalf("billSingle should remain untouched posted, got status=%q paid=%d", s.GetString("status"), s.GetInt64("amount_paid_cents"))
	}
	if p1 := findBillRecordByPubID(t, env.app, companyID, billP1.ID); p1.GetString("status") != "paid" {
		t.Fatalf("billP1 should be paid, got %q", p1.GetString("status"))
	}
	if p2 := findBillRecordByPubID(t, env.app, companyID, billP2.ID); p2.GetString("status") != "paid" {
		t.Fatalf("billP2 should be paid, got %q", p2.GetString("status"))
	}
	if precRes.Line.SuggestedBillID != nil || len(precRes.Line.SuggestedBillAllocations) != 2 {
		t.Fatalf("expected suggested_bill_id=nil and 2 allocations, got %+v", precRes.Line)
	}

	// 3. Suggested line pays exact remaining balance of partially-paid billC (125.00),
	// replacing its suggested candidate match cleanly.
	remRes, err := svc.RecordBankStatementLine(ctx, env.actor, companyID, ledger.BankStatementLineRecordInput{
		StatementLineID: remLine.ID,
		ContactID:       int64Ptr(9211),
		BillID:          int64Ptr(billC.ID),
	})
	if err != nil {
		t.Fatalf("record remainder of billC: %v", err)
	}
	if remRes.BankJournalLineID == farLines[9201] {
		t.Fatalf("must create new bank line instead of reusing suggested candidate %d", farLines[9201])
	}
	if remRes.Line.MatchConfidence != nil || remRes.Line.MatchReason != "" {
		t.Fatalf("expected cleared match confidence/reason on recorded suggested line, got conf=%v reason=%q", remRes.Line.MatchConfidence, remRes.Line.MatchReason)
	}
	if c := findBillRecordByPubID(t, env.app, companyID, billC.ID); c.GetString("status") != "paid" || c.GetInt64("amount_paid_cents") != 20000 {
		t.Fatalf("billC should now be paid (20000), got status=%q paid=%d", c.GetString("status"), c.GetInt64("amount_paid_cents"))
	}

	// Remaining AP balance is only billSingle (3000).
	apAfter, _ := env.app.FindRecordById(ledger.CollectionAccounts, ap.Id)
	if apAfter.GetInt64("balance_cents") != 3000 {
		t.Fatalf("AP balance=%d, want 3000", apAfter.GetInt64("balance_cents"))
	}
	if integrity, err := ledger.CheckIntegrity(ctx, env.app, companyID); err != nil || !integrity.OK {
		t.Fatalf("CheckIntegrity failed: %+v err=%v", integrity, err)
	}
	if auditRep, err := audit.Verify(env.app, companyID); err != nil || !auditRep.OK {
		t.Fatalf("audit.Verify failed: %+v err=%v", auditRep, err)
	}
}

// TestBankStatementRecordBillPaymentEmployeeReimbursement verifies paying
// employee reimbursement bills against Employee Reimbursements Payable without
// touching Accounts Payable, plus missing-control-account and mixed-type guards.
func TestBankStatementRecordBillPaymentEmployeeReimbursement(t *testing.T) {
	env := newAccountEnv(t)
	svc := ledger.NewService(env.app, env.access)
	ctx := context.Background()
	companyID := env.company.Id

	insertBankRecTestAccount(t, env, env.company, 9301, "1000", "Chequing", "asset", "bank", "debit", "")
	ap := insertSystemControlAccount(t, env.app, env.company, 9302, "2000", "Accounts Payable", "liability", "accounts_payable", "credit")
	reimbPayable := insertSystemControlAccount(t, env.app, env.company, 9303, "2300", "Employee Reimbursements Payable", "liability", "current_liability", "credit")
	insertBankRecTestAccount(t, env, env.company, 9304, "6010", "Travel", "expense", "expense", "debit", "")

	// Contact who is BOTH vendor and employee to test mixed-type guard too.
	dualContact := insertBillTestContact(t, env.app, companyID, 9311, "Dana Employee", true, true)
	vendorOnly := insertBillTestContact(t, env.app, companyID, 9312, "Only Vendor", true, false)
	_ = dualContact
	_ = vendorOnly

	claim1 := createAndPostBill(t, svc, env.actor, companyID, 9311, "employee_reimbursement", 9304, "REIM-1", "2026-06-01", 10000)
	claim2 := createAndPostBill(t, svc, env.actor, companyID, 9311, "employee_reimbursement", 9304, "REIM-2", "2026-06-02", 4000)
	vendBill := createAndPostBill(t, svc, env.actor, companyID, 9311, "vendor", 9304, "VEND-1", "2026-06-02", 6000)

	// Verify initial balances: reimbPayable=14000, AP=6000.
	apBeforeRec, _ := env.app.FindRecordById(ledger.CollectionAccounts, ap.Id)
	reimbBeforeRec, _ := env.app.FindRecordById(ledger.CollectionAccounts, reimbPayable.Id)
	if apBeforeRec.GetInt64("balance_cents") != 6000 || reimbBeforeRec.GetInt64("balance_cents") != 14000 {
		t.Fatalf("unexpected initial balances: AP=%d reimb=%d", apBeforeRec.GetInt64("balance_cents"), reimbBeforeRec.GetInt64("balance_cents"))
	}

	commitRes := stageMatchAndCommitCSV(t, svc, env.actor, companyID, 9301, "reimb.csv",
		"Date,Description,Amount\n"+
			"2026-06-10,E-TRANSFER DANA,-100.00\n"+
			"2026-06-11,MIXED TRY,-100.00\n"+
			"2026-06-12,SECOND CLAIM,-40.00\n",
		true,
	)

	// 1. Mixing vendor bill and employee reimbursement in one payment is refused.
	if _, err := svc.RecordBankStatementLine(ctx, env.actor, companyID, ledger.BankStatementLineRecordInput{
		StatementLineID: commitRes.Import.Lines[1].ID,
		ContactID:       int64Ptr(9311),
		BillAllocations: []ledger.BankStatementBillAllocation{
			{BillID: claim2.ID, AmountCents: 4000},
			{BillID: vendBill.ID, AmountCents: 6000},
		},
	}); !errors.Is(err, ledger.ErrInvalidBankStatementImport) {
		t.Fatalf("expected ErrInvalidBankStatementImport mixing vendor & reimbursement bills, got %v", err)
	}

	// 2. Paying reimbursement claim1 posts payment_type="employee_reimbursement" against reimbPayable, leaving AP untouched.
	res, err := svc.RecordBankStatementLine(ctx, env.actor, companyID, ledger.BankStatementLineRecordInput{
		StatementLineID: commitRes.Import.Lines[0].ID,
		ContactID:       int64Ptr(9311),
		BillID:          int64Ptr(claim1.ID),
	})
	if err != nil {
		t.Fatalf("record reimbursement payment: %v", err)
	}
	bpRec := findBillPaymentRecordByPubID(t, env.app, companyID, *res.BillPaymentID)
	if bpRec.GetString("payment_type") != "employee_reimbursement" {
		t.Fatalf("payment_type=%q, want employee_reimbursement", bpRec.GetString("payment_type"))
	}
	apMid, _ := env.app.FindRecordById(ledger.CollectionAccounts, ap.Id)
	reimbMid, _ := env.app.FindRecordById(ledger.CollectionAccounts, reimbPayable.Id)
	if apMid.GetInt64("balance_cents") != 6000 || reimbMid.GetInt64("balance_cents") != 4000 {
		t.Fatalf("after claim1 payment: AP=%d (want 6000) reimb=%d (want 4000)", apMid.GetInt64("balance_cents"), reimbMid.GetInt64("balance_cents"))
	}

	// 3. Demote Employee Reimbursements Payable (is_system=false) -> clean client-safe error & zero payments created.
	reimbFresh, err := env.app.FindRecordById(ledger.CollectionAccounts, reimbPayable.Id)
	if err != nil {
		t.Fatalf("reload reimbPayable: %v", err)
	}
	reimbFresh.Set("is_system", false)
	if err := env.app.Save(reimbFresh); err != nil {
		t.Fatalf("demote reimbPayable: %v", err)
	}
	bpBefore := countCompanyCollectionRecords(t, env.app, ledger.CollectionBillPayments, companyID)
	if _, err := svc.RecordBankStatementLine(ctx, env.actor, companyID, ledger.BankStatementLineRecordInput{
		StatementLineID: commitRes.Import.Lines[2].ID,
		ContactID:       int64Ptr(9311),
		BillID:          int64Ptr(claim2.ID),
	}); !errors.Is(err, ledger.ErrInvalidBankStatementImport) {
		t.Fatalf("expected ErrInvalidBankStatementImport when Employee Reimbursements Payable missing, got %v", err)
	}
	if got := countCompanyCollectionRecords(t, env.app, ledger.CollectionBillPayments, companyID); got != bpBefore {
		t.Fatalf("failed reimbursement created %d unexpected bill payments", got-bpBefore)
	}

	if integrity, err := ledger.CheckIntegrity(ctx, env.app, companyID); err != nil || !integrity.OK {
		t.Fatalf("CheckIntegrity failed: %+v err=%v", integrity, err)
	}
}

// TestBankStatementRecordBillPaymentCurrencyValidationAndStaleGuards verifies
// same company/account currency enforcement (refusing foreign-currency bank
// accounts and statement currency mismatches), vendor/open-bill/exact-allocation
// validation, stale bill balances (paid elsewhere & drifted cache), period
// lock/warn dates, and staged-import rejection.
func TestBankStatementRecordBillPaymentCurrencyValidationAndStaleGuards(t *testing.T) {
	env := newAccountEnv(t)
	svc := ledger.NewService(env.app, env.access)
	ctx := context.Background()
	companyID := env.company.Id

	insertBankRecTestAccount(t, env, env.company, 9401, "1000", "CAD Chequing", "asset", "bank", "debit", "CAD")
	insertBankRecTestAccount(t, env, env.company, 9402, "1015", "USD Chequing", "asset", "bank", "debit", "USD")
	insertSystemControlAccount(t, env.app, env.company, 9403, "2000", "Accounts Payable", "liability", "accounts_payable", "credit")
	insertBankRecTestAccount(t, env, env.company, 9404, "6010", "Expenses", "expense", "expense", "debit", "")

	vendorA := insertBillTestContact(t, env.app, companyID, 9411, "Vendor A", true, false)
	vendorB := insertBillTestContact(t, env.app, companyID, 9412, "Vendor B", true, false)
	customerOnly := insertBillTestContact(t, env.app, companyID, 9413, "Customer Only", false, false)
	_ = vendorA
	_ = vendorB
	_ = customerOnly

	// Other tenant with its own vendor & bill.
	otherCo := env.createCompany("Other BP Co", "other-bp-co", true)
	otherStaff := env.createStaff("other-bp-owner@example.com")
	env.acceptLegal(otherStaff)
	env.addMembership(otherCo, otherStaff, auth.RoleOwner, nil)
	otherActor := env.principal(otherStaff, otherCo)
	insertSystemControlAccount(t, env.app, otherCo, 9451, "2000", "Other AP", "liability", "accounts_payable", "credit")
	insertBankRecTestAccount(t, env, otherCo, 9452, "6010", "Other Exp", "expense", "expense", "debit", "")
	insertBillTestContact(t, env.app, otherCo.Id, 9453, "Other Vendor", true, false)
	otherBill := createAndPostBill(t, svc, otherActor, otherCo.Id, 9453, "vendor", 9452, "OTHER-1", "2026-06-01", 10000)

	// Bills in main company.
	open100 := createAndPostBill(t, svc, env.actor, companyID, 9411, "vendor", 9404, "GUARD-100", "2026-06-01", 10000)
	open60 := createAndPostBill(t, svc, env.actor, companyID, 9411, "vendor", 9404, "GUARD-60", "2026-06-01", 6000)
	open40 := createAndPostBill(t, svc, env.actor, companyID, 9411, "vendor", 9404, "GUARD-40", "2026-06-01", 4000)
	vendorBBill := createAndPostBill(t, svc, env.actor, companyID, 9412, "vendor", 9404, "GUARD-VB", "2026-06-01", 10000)
	draftBill, err := svc.SaveBill(ctx, env.actor, companyID, ledger.BillInput{
		ContactID: 9411, BillType: "vendor", BillNo: "GUARD-DRAFT", BillDate: "2026-06-01", DueDate: "2026-06-01",
		Lines: []ledger.DocumentLineInput{{AccountID: 9404, Quantity: "1", UnitPriceCents: 10000}},
	})
	if err != nil {
		t.Fatalf("save draft bill: %v", err)
	}
	voidBill := createAndPostBill(t, svc, env.actor, companyID, 9411, "vendor", 9404, "GUARD-VOID", "2026-06-01", 10000)
	if _, err := svc.VoidBill(ctx, env.actor, companyID, voidBill.ID); err != nil {
		t.Fatalf("void bill: %v", err)
	}
	deletedBill := createAndPostBill(t, svc, env.actor, companyID, 9411, "vendor", 9404, "GUARD-DEL", "2026-06-01", 10000)
	deletedBillRec := findBillRecordByPubID(t, env.app, companyID, deletedBill.ID)
	deletedBillRec.Set("deleted_at", time.Now().UTC())
	if err := env.app.Save(deletedBillRec); err != nil {
		t.Fatalf("soft-delete bill: %v", err)
	}

	// Paid-elsewhere bill (open40 paid via standalone AP SaveBillPayment+PostBillPayment).
	elsePay, err := svc.SaveBillPayment(ctx, env.actor, companyID, ledger.BillPaymentInput{
		ContactID:         9411,
		PaymentType:       "vendor",
		PaymentDate:       "2026-06-05",
		PaidFromAccountID: 9401,
		AmountCents:       4000,
		Applications:      []ledger.BillPaymentApplicationInput{{BillID: open40.ID, AmountCents: 4000}},
	})
	if err != nil {
		t.Fatalf("SaveBillPayment elsewhere: %v", err)
	}
	if _, err := svc.PostBillPayment(ctx, env.actor, companyID, elsePay.ID); err != nil {
		t.Fatalf("PostBillPayment elsewhere: %v", err)
	}

	// Drifted-cache bill: paid 5000 via standalone AP, then amount_paid_cents tampered back to 0!
	driftedBill := createAndPostBill(t, svc, env.actor, companyID, 9411, "vendor", 9404, "GUARD-DRIFT", "2026-06-01", 10000)
	driftPay, err := svc.SaveBillPayment(ctx, env.actor, companyID, ledger.BillPaymentInput{
		ContactID:         9411,
		PaymentType:       "vendor",
		PaymentDate:       "2026-06-05",
		PaidFromAccountID: 9401,
		AmountCents:       5000,
		Applications:      []ledger.BillPaymentApplicationInput{{BillID: driftedBill.ID, AmountCents: 5000}},
	})
	if err != nil {
		t.Fatalf("SaveBillPayment drift: %v", err)
	}
	if _, err := svc.PostBillPayment(ctx, env.actor, companyID, driftPay.ID); err != nil {
		t.Fatalf("PostBillPayment drift: %v", err)
	}
	driftRec := findBillRecordByPubID(t, env.app, companyID, driftedBill.ID)
	driftRec.Set("amount_paid_cents", 0)
	driftRec.Set("status", "posted")
	if err := env.app.Save(driftRec); err != nil {
		t.Fatalf("tamper drift bill cache: %v", err)
	}

	// Staged (uncommitted) import must refuse bill-payment recording.
	stagedOnly, err := svc.PreviewBankStatementImport(ctx, env.actor, companyID, ledger.BankStatementImportPreviewInput{
		AccountID:        9401,
		OriginalFilename: "staged-bp.csv",
		SourceFormat:     bankstatement.FormatCSV,
		Data:             []byte("Date,Description,Amount\n2026-06-10,STAGED PAY,-100.00\n"),
	})
	if err != nil {
		t.Fatalf("stage preview: %v", err)
	}
	if _, err := svc.RecordBankStatementLine(ctx, env.actor, companyID, ledger.BankStatementLineRecordInput{
		StatementLineID: stagedOnly.Lines[0].ID,
		ContactID:       int64Ptr(9411),
		BillID:          int64Ptr(open100.ID),
	}); !errors.Is(err, ledger.ErrBankStatementImportConflict) {
		t.Fatalf("expected ErrBankStatementImportConflict on staged import, got %v", err)
	}

	// Foreign-currency (USD) bank account must refuse paying home-currency (CAD) bills.
	usdCommit := stageMatchAndCommitCSV(t, svc, env.actor, companyID, 9402, "usd-bp.csv",
		"Date,Description,Amount\n2026-06-10,USD WIRE,-100.00\n", true)
	if _, err := svc.RecordBankStatementLine(ctx, env.actor, companyID, ledger.BankStatementLineRecordInput{
		StatementLineID: usdCommit.Import.Lines[0].ID,
		ContactID:       int64Ptr(9411),
		BillID:          int64Ptr(open100.ID),
	}); !errors.Is(err, ledger.ErrInvalidBankStatementImport) {
		t.Fatalf("expected ErrInvalidBankStatementImport for foreign bank account bill payment, got %v", err)
	}

	// Committed CAD import with lines for validation, stale, and period guards.
	cadCommit := stageMatchAndCommitCSV(t, svc, env.actor, companyID, 9401, "cad-bp.csv",
		"Date,Description,Amount\n"+
			"2026-06-10,PAY 100,-100.00\n"+
			"2026-06-11,PAY 50,-50.00\n"+
			"2026-01-15,LOCKED PAY,-100.00\n"+
			"2026-02-15,WARN PAY,-100.00\n",
		true,
	)
	line100 := cadCommit.Import.Lines[0]
	line50 := cadCommit.Import.Lines[1]
	lineLocked := cadCommit.Import.Lines[2]
	lineWarn := cadCommit.Import.Lines[3]

	bpBefore := countCompanyCollectionRecords(t, env.app, ledger.CollectionBillPayments, companyID)

	// Domain validation failures -> ErrInvalidBankStatementImport.
	invalidCases := []struct {
		name string
		in   ledger.BankStatementLineRecordInput
	}{
		{"wrong vendor bill", ledger.BankStatementLineRecordInput{StatementLineID: line100.ID, ContactID: int64Ptr(9411), BillID: int64Ptr(vendorBBill.ID)}},
		{"non-vendor contact", ledger.BankStatementLineRecordInput{StatementLineID: line100.ID, ContactID: int64Ptr(9413), BillID: int64Ptr(open100.ID)}},
		{"cross-tenant bill", ledger.BankStatementLineRecordInput{StatementLineID: line100.ID, ContactID: int64Ptr(9411), BillID: int64Ptr(otherBill.ID)}},
		{"soft-deleted bill", ledger.BankStatementLineRecordInput{StatementLineID: line100.ID, ContactID: int64Ptr(9411), BillID: int64Ptr(deletedBill.ID)}},
		{"single bill underpayment requires explicit allocations", ledger.BankStatementLineRecordInput{StatementLineID: line50.ID, ContactID: int64Ptr(9411), BillID: int64Ptr(open100.ID)}},
		{"multi-bill sum under total", ledger.BankStatementLineRecordInput{
			StatementLineID: line100.ID, ContactID: int64Ptr(9411),
			BillAllocations: []ledger.BankStatementBillAllocation{{BillID: open60.ID, AmountCents: 6000}},
		}},
		{"multi-bill sum over total", ledger.BankStatementLineRecordInput{
			StatementLineID: line50.ID, ContactID: int64Ptr(9411),
			BillAllocations: []ledger.BankStatementBillAllocation{{BillID: open60.ID, AmountCents: 6000}},
		}},
		{"duplicate bill_id in allocations", ledger.BankStatementLineRecordInput{
			StatementLineID: line100.ID, ContactID: int64Ptr(9411),
			BillAllocations: []ledger.BankStatementBillAllocation{
				{BillID: open100.ID, AmountCents: 5000},
				{BillID: open100.ID, AmountCents: 5000},
			},
		}},
	}
	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := svc.RecordBankStatementLine(ctx, env.actor, companyID, tc.in); !errors.Is(err, ledger.ErrInvalidBankStatementImport) {
				t.Fatalf("%s: got %v, want ErrInvalidBankStatementImport", tc.name, err)
			}
		})
	}

	// Stale/conflict bill states -> ErrBankStatementImportConflict.
	conflictCases := []struct {
		name string
		in   ledger.BankStatementLineRecordInput
	}{
		{"draft bill", ledger.BankStatementLineRecordInput{StatementLineID: line100.ID, ContactID: int64Ptr(9411), BillID: int64Ptr(draftBill.ID)}},
		{"voided bill", ledger.BankStatementLineRecordInput{StatementLineID: line100.ID, ContactID: int64Ptr(9411), BillID: int64Ptr(voidBill.ID)}},
		{"already-paid single bill", ledger.BankStatementLineRecordInput{StatementLineID: line100.ID, ContactID: int64Ptr(9411), BillID: int64Ptr(open40.ID)}},
		{"multi-bill with one bill paid elsewhere", ledger.BankStatementLineRecordInput{
			StatementLineID: line100.ID, ContactID: int64Ptr(9411),
			BillAllocations: []ledger.BankStatementBillAllocation{
				{BillID: open60.ID, AmountCents: 6000},
				{BillID: open40.ID, AmountCents: 4000},
			},
		}},
		{"single bill amount exceeds open balance", ledger.BankStatementLineRecordInput{StatementLineID: line100.ID, ContactID: int64Ptr(9411), BillID: int64Ptr(open60.ID)}},
		{"stale drifted cache caught via live applications sum", ledger.BankStatementLineRecordInput{StatementLineID: line100.ID, ContactID: int64Ptr(9411), BillID: int64Ptr(driftedBill.ID)}},
	}
	for _, tc := range conflictCases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := svc.RecordBankStatementLine(ctx, env.actor, companyID, tc.in); !errors.Is(err, ledger.ErrBankStatementImportConflict) {
				t.Fatalf("%s: got %v, want ErrBankStatementImportConflict", tc.name, err)
			}
		})
	}

	// Statement currency mismatch in parse_meta refuses bill payment.
	impRec, err := env.app.FindRecordById(ledger.CollectionBankStatementImports, cadCommit.Import.RecordID)
	if err != nil {
		t.Fatalf("find cad import: %v", err)
	}
	impRec.Set("parse_meta", map[string]any{"currency": "EUR"})
	if err := env.app.Save(impRec); err != nil {
		t.Fatalf("tamper parse_meta: %v", err)
	}
	if _, err := svc.RecordBankStatementLine(ctx, env.actor, companyID, ledger.BankStatementLineRecordInput{
		StatementLineID: line100.ID,
		ContactID:       int64Ptr(9411),
		BillID:          int64Ptr(open100.ID),
	}); !errors.Is(err, ledger.ErrInvalidBankStatementImport) {
		t.Fatalf("expected ErrInvalidBankStatementImport on statement currency mismatch, got %v", err)
	}
	impRec.Set("parse_meta", map[string]any{"currency": "CAD"})
	if err := env.app.Save(impRec); err != nil {
		t.Fatalf("restore parse_meta: %v", err)
	}

	// Period lock_date & warn_date enforcement.
	env.company.Set("lock_date", "2026-01-31")
	env.company.Set("warn_date", "2026-02-28")
	if err := env.app.Save(env.company); err != nil {
		t.Fatalf("set lock/warn dates: %v", err)
	}
	if _, err := svc.RecordBankStatementLine(ctx, env.actor, companyID, ledger.BankStatementLineRecordInput{
		StatementLineID: lineLocked.ID,
		ContactID:       int64Ptr(9411),
		BillID:          int64Ptr(open100.ID),
		ConfirmWarnings: true,
	}); !errors.Is(err, ledger.ErrPeriodLocked) {
		t.Fatalf("expected ErrPeriodLocked, got %v", err)
	}
	if _, err := svc.RecordBankStatementLine(ctx, env.actor, companyID, ledger.BankStatementLineRecordInput{
		StatementLineID: lineWarn.ID,
		ContactID:       int64Ptr(9411),
		BillID:          int64Ptr(open100.ID),
	}); !errors.Is(err, ledger.ErrWarningConfirmation) {
		t.Fatalf("expected ErrWarningConfirmation, got %v", err)
	}

	// None of the rejected calls wrote any bill payment or mutated open60/open100!
	if got := countCompanyCollectionRecords(t, env.app, ledger.CollectionBillPayments, companyID); got != bpBefore {
		t.Fatalf("rejected calls created %d unexpected bill payments", got-bpBefore)
	}
	if b := findBillRecordByPubID(t, env.app, companyID, open60.ID); b.GetString("status") != "posted" || b.GetInt64("amount_paid_cents") != 0 {
		t.Fatalf("open60 mutated by rejected call: status=%q paid=%d", b.GetString("status"), b.GetInt64("amount_paid_cents"))
	}

	// Confirming warn_date succeeds and stamps warning metadata on all 3 audit rows.
	if _, err := svc.RecordBankStatementLine(ctx, env.actor, companyID, ledger.BankStatementLineRecordInput{
		StatementLineID: lineWarn.ID,
		ContactID:       int64Ptr(9411),
		BillID:          int64Ptr(open100.ID),
		ConfirmWarnings: true,
	}); err != nil {
		t.Fatalf("record warn-date bill payment with ConfirmWarnings=true: %v", err)
	}
	for _, action := range []string{"bill_payment.posted", "journal_entry.posted", "bank_statement_line.recorded"} {
		payload := latestAuditPayload(t, env.app, companyID, action)
		if payload["warnings_confirmed"] != true || payload["warn_date"] != "2026-02-28" {
			t.Fatalf("%s audit missing warning metadata: %+v", action, payload)
		}
	}

	// Explicit single-bill partial allocation (50.00 against open60's 60.00) succeeds!
	partialRes, err := svc.RecordBankStatementLine(ctx, env.actor, companyID, ledger.BankStatementLineRecordInput{
		StatementLineID: line50.ID,
		ContactID:       int64Ptr(9411),
		BillAllocations: []ledger.BankStatementBillAllocation{
			{BillID: open60.ID, AmountCents: 5000},
		},
	})
	if err != nil {
		t.Fatalf("explicit single-bill partial allocation failed: %v", err)
	}
	if b := findBillRecordByPubID(t, env.app, companyID, open60.ID); b.GetString("status") != "partial" || b.GetInt64("amount_paid_cents") != 5000 {
		t.Fatalf("open60 expected partial(5000), got status=%q paid=%d", b.GetString("status"), b.GetInt64("amount_paid_cents"))
	}
	if partialRes.Line.SuggestedBillID != nil || len(partialRes.Line.SuggestedBillAllocations) != 1 {
		t.Fatalf("unexpected partial line snapshot: %+v", partialRes.Line)
	}

	// The stale-cache fixture is deliberately tampered above to prove the live
	// application sum wins. Repair it before the healthy-book assertion; the
	// integrity command reports (and --fix repairs) this drift in production.
	driftRec = findBillRecordByPubID(t, env.app, companyID, driftedBill.ID)
	driftRec.Set("amount_paid_cents", 5000)
	driftRec.Set("status", "partial")
	if err := env.app.Save(driftRec); err != nil {
		t.Fatal(err)
	}
	if integrity, err := ledger.CheckIntegrity(ctx, env.app, companyID); err != nil || !integrity.OK {
		t.Fatalf("CheckIntegrity failed: %+v err=%v", integrity, err)
	}
	if auditRep, err := audit.Verify(env.app, companyID); err != nil || !auditRep.OK {
		t.Fatalf("audit.Verify failed: %+v err=%v", auditRep, err)
	}
}

// TestBankStatementRecordBillPaymentAuthIdempotencyRollbackAndReconciliation
// verifies live Banking auth without broadening standalone AP permissions,
// full atomic rollback on mid-transaction failure, idempotency replay/clash,
// subsequent import one-to-one protection, completed reconciliation preservation,
// and VoidBillPayment compatibility / reconciled-void lock.
func TestBankStatementRecordBillPaymentAuthIdempotencyRollbackAndReconciliation(t *testing.T) {
	env := newAccountEnv(t)
	svc := ledger.NewService(env.app, env.access)
	ctx := context.Background()
	companyID := env.company.Id

	bank := insertBankRecTestAccount(t, env, env.company, 9501, "1000", "Chequing", "asset", "bank", "debit", "")
	ap := insertSystemControlAccount(t, env.app, env.company, 9502, "2000", "Accounts Payable", "liability", "accounts_payable", "credit")
	insertBankRecTestAccount(t, env, env.company, 9503, "6010", "Hosting", "expense", "expense", "debit", "")
	insertBankRecTestAccount(t, env, env.company, 9504, "4000", "Sales", "income", "income", "credit", "")
	insertBillTestContact(t, env.app, companyID, 9511, "Cloud Host", true, false)

	bill1 := createAndPostBill(t, svc, env.actor, companyID, 9511, "vendor", 9503, "AUTH-1", "2026-07-01", 10000)
	bill2 := createAndPostBill(t, svc, env.actor, companyID, 9511, "vendor", 9503, "AUTH-2", "2026-07-02", 20000)
	bill3 := createAndPostBill(t, svc, env.actor, companyID, 9511, "vendor", 9503, "AUTH-3", "2026-07-03", 15000)

	// Opening deposit so we can complete an earlier reconciliation cleanly.
	_, depLines := postManualEntryForBankRec(t, svc, env, env.company, "2026-07-01", 9501, 9504, 100000, "July Deposit")
	commitRes := stageMatchAndCommitCSV(t, svc, env.actor, companyID, 9501, "july-bp.csv",
		"Date,Description,Amount,Balance\n"+
			"2026-07-01,JULY DEPOSIT,1000.00,1000.00\n"+
			"2026-07-05,CLOUD HOST BILL 1,-100.00,1000.00\n"+
			"2026-07-06,CLOUD HOST BILL 2,-200.00,1000.00\n"+
			"2026-07-07,CLOUD HOST BILL 3,-150.00,1000.00\n",
		true,
	)
	_ = depLines
	line1 := commitRes.Import.Lines[1]
	line2 := commitRes.Import.Lines[2]
	line3 := commitRes.Import.Lines[3]

	// Complete the initial reconciliation covering only the July deposit.
	completedRec, err := svc.CompleteBankReconciliation(ctx, env.actor, companyID, commitRes.Reconciliation.ID)
	if err != nil {
		t.Fatalf("complete initial rec: %v", err)
	}

	// 1. Live Banking auth without broadening standalone AP permissions!
	bankingOnlyStaff := env.createStaff("banking-only-bp@example.com")
	env.acceptLegal(bankingOnlyStaff)
	env.addMembership(env.company, bankingOnlyStaff, auth.RoleCustom, []auth.Section{auth.SectionBanking})
	bankingOnlyPrincipal := env.principal(bankingOnlyStaff, env.company)

	vendorsOnlyStaff := env.createStaff("vendors-only-bp@example.com")
	env.acceptLegal(vendorsOnlyStaff)
	env.addMembership(env.company, vendorsOnlyStaff, auth.RoleCustom, []auth.Section{auth.SectionVendors})
	vendorsOnlyPrincipal := env.principal(vendorsOnlyStaff, env.company)

	bankingOnlyKey, _ := access.NewAPIKeyPrincipal(env.app, "bp-banking-write-key", companyID, []string{"banking:write"})
	billsOnlyKey, _ := access.NewAPIKeyPrincipal(env.app, "bp-bills-write-key", companyID, []string{"bills:write"})

	// Vendors-only staff and bills:write-only API key are DENIED on RecordBankStatementLine.
	if _, err := svc.RecordBankStatementLine(ctx, vendorsOnlyPrincipal, companyID, ledger.BankStatementLineRecordInput{
		StatementLineID: line1.ID,
		ContactID:       int64Ptr(9511),
		BillID:          int64Ptr(bill1.ID),
	}); !errors.Is(err, access.ErrSectionForbidden) {
		t.Fatalf("expected ErrSectionForbidden for vendors-only staff on RecordBankStatementLine, got %v", err)
	}
	if _, err := svc.RecordBankStatementLine(ctx, billsOnlyKey, companyID, ledger.BankStatementLineRecordInput{
		StatementLineID: line1.ID,
		ContactID:       int64Ptr(9511),
		BillID:          int64Ptr(bill1.ID),
	}); !errors.Is(err, access.ErrPermissionDenied) {
		t.Fatalf("expected ErrPermissionDenied for bills:write-only key on RecordBankStatementLine, got %v", err)
	}

	// Standalone AP SaveBillPayment / PostBillPayment STILL reject Banking-only staff and banking:write-only key!
	if _, err := svc.SaveBillPayment(ctx, bankingOnlyPrincipal, companyID, ledger.BillPaymentInput{
		ContactID: 9511, PaymentType: "vendor", PaymentDate: "2026-07-05", PaidFromAccountID: 9501, AmountCents: 10000,
		Applications: []ledger.BillPaymentApplicationInput{{BillID: bill1.ID, AmountCents: 10000}},
	}); !errors.Is(err, access.ErrSectionForbidden) {
		t.Fatalf("standalone SaveBillPayment must reject banking-only staff, got %v", err)
	}
	if _, err := svc.SaveBillPayment(ctx, bankingOnlyKey, companyID, ledger.BillPaymentInput{
		ContactID: 9511, PaymentType: "vendor", PaymentDate: "2026-07-05", PaidFromAccountID: 9501, AmountCents: 10000,
		Applications: []ledger.BillPaymentApplicationInput{{BillID: bill1.ID, AmountCents: 10000}},
	}); !errors.Is(err, access.ErrPermissionDenied) {
		t.Fatalf("standalone SaveBillPayment must reject banking:write-only key, got %v", err)
	}

	// 2. All-or-nothing rollback on mid-transaction audit failure.
	bpBefore := countCompanyCollectionRecords(t, env.app, ledger.CollectionBillPayments, companyID)
	appsBefore := countCompanyCollectionRecords(t, env.app, ledger.CollectionBillPaymentApplications, companyID)
	jeBefore := countCompanyCollectionRecords(t, env.app, ledger.CollectionJournalEntries, companyID)
	jlBefore := countCompanyCollectionRecords(t, env.app, ledger.CollectionJournalLines, companyID)
	outboxBefore := countCompanyOutbox(t, env.app, companyID)
	bpAuditBefore := countAuditActions(t, env.app, companyID, "bill_payment.posted")
	jeAuditBefore := countAuditActions(t, env.app, companyID, "journal_entry.posted")
	stmtAuditBefore := countAuditActions(t, env.app, companyID, "bank_statement_line.recorded")
	bankBalBefore := func() int64 {
		r, _ := env.app.FindRecordById(ledger.CollectionAccounts, bank.Id)
		return r.GetInt64("balance_cents")
	}()
	apBalBefore := func() int64 {
		r, _ := env.app.FindRecordById(ledger.CollectionAccounts, ap.Id)
		return r.GetInt64("balance_cents")
	}()

	failAudit := true
	env.app.OnRecordCreate(audit.CollectionAuditRows).BindFunc(func(e *core.RecordEvent) error {
		if failAudit && e.Record.GetString("action") == "bank_statement_line.recorded" {
			return errors.New("injected bill-payment statement audit failure")
		}
		return e.Next()
	})

	in1 := ledger.BankStatementLineRecordInput{
		StatementLineID: line1.ID,
		ContactID:       int64Ptr(9511),
		BillID:          int64Ptr(bill1.ID),
		IdempotencyKey:  "bp-idem-1",
	}
	if _, err := svc.RecordBankStatementLine(ctx, bankingOnlyPrincipal, companyID, in1); err == nil {
		t.Fatalf("expected injected audit failure to fail RecordBankStatementLine")
	}

	// Assert total atomic rollback across EVERY table & balance!
	if countCompanyCollectionRecords(t, env.app, ledger.CollectionBillPayments, companyID) != bpBefore ||
		countCompanyCollectionRecords(t, env.app, ledger.CollectionBillPaymentApplications, companyID) != appsBefore ||
		countCompanyCollectionRecords(t, env.app, ledger.CollectionJournalEntries, companyID) != jeBefore ||
		countCompanyCollectionRecords(t, env.app, ledger.CollectionJournalLines, companyID) != jlBefore ||
		countCompanyOutbox(t, env.app, companyID) != outboxBefore ||
		countAuditActions(t, env.app, companyID, "bill_payment.posted") != bpAuditBefore ||
		countAuditActions(t, env.app, companyID, "journal_entry.posted") != jeAuditBefore ||
		countAuditActions(t, env.app, companyID, "bank_statement_line.recorded") != stmtAuditBefore {
		t.Fatalf("rollback leaked bill-payment/ledger/audit/outbox rows")
	}
	if b := findBillRecordByPubID(t, env.app, companyID, bill1.ID); b.GetString("status") != "posted" || b.GetInt64("amount_paid_cents") != 0 {
		t.Fatalf("rollback leaked bill1 mutation: status=%q paid=%d", b.GetString("status"), b.GetInt64("amount_paid_cents"))
	}
	if r, _ := env.app.FindRecordById(ledger.CollectionAccounts, bank.Id); r.GetInt64("balance_cents") != bankBalBefore {
		t.Fatalf("rollback leaked bank balance: got %d want %d", r.GetInt64("balance_cents"), bankBalBefore)
	}
	if r, _ := env.app.FindRecordById(ledger.CollectionAccounts, ap.Id); r.GetInt64("balance_cents") != apBalBefore {
		t.Fatalf("rollback leaked AP balance: got %d want %d", r.GetInt64("balance_cents"), apBalBefore)
	}
	if impFail, err := svc.GetBankStatementImport(ctx, env.actor, companyID, commitRes.Import.ID); err != nil || impFail.CreatedCount != 0 || impFail.Lines[1].MatchStatus != ledger.StatementLineMatchStatusUnmatched {
		t.Fatalf("rollback leaked statement line/import state: %+v err=%v", impFail, err)
	}

	// 3. Disable failure hook -> retry with SAME idempotency key succeeds using banking-only staff!
	failAudit = false
	r1, err := svc.RecordBankStatementLine(ctx, bankingOnlyPrincipal, companyID, in1)
	if err != nil || r1.Replayed || r1.BillPaymentID == nil {
		t.Fatalf("first bill payment record after rollback: res=%+v err=%v", r1, err)
	}

	// Same actor + same key + same payload -> idempotent replay returning identical BillPaymentID/No.
	r2, err := svc.RecordBankStatementLine(ctx, bankingOnlyPrincipal, companyID, in1)
	if err != nil || !r2.Replayed || r2.BillPaymentID == nil || *r2.BillPaymentID != *r1.BillPaymentID ||
		r2.BillPaymentNo != r1.BillPaymentNo || r2.JournalEntryID != r1.JournalEntryID || r2.BankJournalLineID != r1.BankJournalLineID {
		t.Fatalf("idempotent replay mismatch: r1=%+v r2=%+v err=%v", r1, r2, err)
	}
	if countCompanyCollectionRecords(t, env.app, ledger.CollectionBillPayments, companyID) != bpBefore+1 {
		t.Fatalf("idempotent replay created duplicate bill payment")
	}

	// Same actor + same key + different BillID -> ErrV1IdempotencyClash.
	clashIn := in1
	clashIn.BillID = int64Ptr(bill2.ID)
	if _, err := svc.RecordBankStatementLine(ctx, bankingOnlyPrincipal, companyID, clashIn); !errors.Is(err, ledger.ErrV1IdempotencyClash) {
		t.Fatalf("expected ErrV1IdempotencyClash on bill_id change, got %v", err)
	}

	// Different actor + same key -> independent idempotency scope, hits live already-recorded conflict.
	if _, err := svc.RecordBankStatementLine(ctx, env.actor, companyID, in1); !errors.Is(err, ledger.ErrBankStatementImportConflict) {
		t.Fatalf("expected ErrBankStatementImportConflict for different actor on recorded line, got %v", err)
	}

	// Banking:write-only API key succeeds on line2 -> bill2.
	rLine2, err := svc.RecordBankStatementLine(ctx, bankingOnlyKey, companyID, ledger.BankStatementLineRecordInput{
		StatementLineID: line2.ID,
		ContactID:       int64Ptr(9511),
		BillID:          int64Ptr(bill2.ID),
	})
	if err != nil || rLine2.BillPaymentID == nil {
		t.Fatalf("banking:write-only API key failed on bill payment line2: %v", err)
	}

	// Completed earlier reconciliation is completely untouched.
	completedAfter, err := svc.GetBankReconciliation(ctx, env.actor, companyID, completedRec.ID)
	if err != nil || completedAfter.ClearedBalanceCents != 100000 || len(completedAfter.MarkedLineIDs) != 1 {
		t.Fatalf("completed rec disturbed: %+v err=%v", completedAfter, err)
	}

	// 4. Subsequent import matching respects duplicate fingerprint and one-to-one protection
	// on bill-payment bank lines (renamed line with same date & amount cannot claim r1.BankJournalLineID).
	imp2Staged, imp2Matched := stageAndMatchCSV(t, svc, env.actor, companyID, 9501, "july-imp2.csv",
		"Date,Description,Amount\n"+
			"2026-07-05,CLOUD HOST BILL 1,-100.00\n"+
			"2026-07-05,RENAMED SAME AMOUNT,-100.00\n",
	)
	if imp2Matched.Summary.Duplicate != 1 || imp2Matched.Summary.Unmatched != 1 {
		t.Fatalf("expected 1 duplicate + 1 unmatched on imp2, got %+v", imp2Matched.Summary)
	}
	var renamedLine ledger.BankStatementLineResult
	for _, ln := range imp2Staged.Lines {
		if ln.Description == "RENAMED SAME AMOUNT" {
			renamedLine = ln
		}
	}
	if _, err := svc.ConfirmBankStatementMatches(ctx, env.actor, companyID, ledger.BankStatementConfirmMatchesInput{
		ImportID: imp2Staged.ID,
		Selections: []ledger.BankStatementMatchSelection{
			{StatementLineID: renamedLine.ID, JournalLineID: int64Ptr(r1.BankJournalLineID)},
		},
	}); !errors.Is(err, ledger.ErrBankStatementImportConflict) {
		t.Fatalf("expected ErrBankStatementImportConflict binding imp2 line to bill payment bank line, got %v", err)
	}

	// 5. Next bank reconciliation clears r1.BankJournalLineID cleanly, locking it against VoidBillPayment,
	// while unreconciled bill payment rLine2 can still be voided cleanly by AP-authorized staff.
	rLine3, err := svc.RecordBankStatementLine(ctx, env.actor, companyID, ledger.BankStatementLineRecordInput{
		StatementLineID: line3.ID,
		ContactID:       int64Ptr(9511),
		BillID:          int64Ptr(bill3.ID),
	})
	if err != nil {
		t.Fatalf("record line3: %v", err)
	}
	nextRec, err := svc.BeginBankReconciliation(ctx, env.actor, companyID, ledger.BankReconciliationBeginInput{
		AccountID:          9501,
		StatementDate:      "2026-07-31",
		EndingBalanceCents: 90000, // 100000 - 10000
	})
	if err != nil {
		t.Fatalf("begin July 31 rec: %v", err)
	}
	if _, err := svc.MarkBankReconciliationLines(ctx, env.actor, companyID, nextRec.ID, []int64{r1.BankJournalLineID}); err != nil {
		t.Fatalf("mark r1 bank line: %v", err)
	}
	if _, err := svc.CompleteBankReconciliation(ctx, env.actor, companyID, nextRec.ID); err != nil {
		t.Fatalf("complete July 31 rec: %v", err)
	}

	// Reconciled bill payment r1 cannot be voided via VoidBillPayment.
	if _, err := svc.VoidBillPayment(ctx, env.actor, companyID, *r1.BillPaymentID); !errors.Is(err, ledger.ErrJournalConflict) {
		t.Fatalf("expected ErrJournalConflict voiding reconciled bill payment, got %v", err)
	}
	// Unreconciled bill payment rLine3 can be voided cleanly, reverting bill3 to posted/unpaid.
	if _, err := svc.VoidBillPayment(ctx, env.actor, companyID, *rLine3.BillPaymentID); err != nil {
		t.Fatalf("void unreconciled bill payment rLine3: %v", err)
	}
	if b3 := findBillRecordByPubID(t, env.app, companyID, bill3.ID); b3.GetString("status") != "posted" || b3.GetInt64("amount_paid_cents") != 0 {
		t.Fatalf("bill3 should revert to posted(0) after voiding payment, got status=%q paid=%d", b3.GetString("status"), b3.GetInt64("amount_paid_cents"))
	}

	if integrity, err := ledger.CheckIntegrity(ctx, env.app, companyID); err != nil || !integrity.OK {
		t.Fatalf("CheckIntegrity failed: %+v err=%v", integrity, err)
	}
	if auditRep, err := audit.Verify(env.app, companyID); err != nil || !auditRep.OK {
		t.Fatalf("audit.Verify failed: %+v err=%v", auditRep, err)
	}
}
