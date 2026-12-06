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

func insertExpenseTestTaxAgency(
	t *testing.T,
	app core.App,
	companyID string,
	pubID int64,
	name string,
	liabilityAccID string,
) *core.Record {
	t.Helper()
	col, err := app.FindCollectionByNameOrId(ledger.CollectionTaxAgencies)
	if err != nil {
		t.Fatalf("find tax_agencies: %v", err)
	}
	rec := core.NewRecord(col)
	rec.Set("public_id", pubID)
	rec.Set("company", companyID)
	rec.Set("name", name)
	rec.Set("liability_account", liabilityAccID)
	rec.Set("is_active", true)
	if err := app.Save(rec); err != nil {
		t.Fatalf("save tax agency %s: %v", name, err)
	}
	return rec
}

func insertExpenseTestTaxCode(
	t *testing.T,
	app core.App,
	companyID string,
	pubID int64,
	agencyID string,
	code string,
	name string,
	rate string,
	appliesTo string,
	recoverable bool,
	active bool,
) *core.Record {
	t.Helper()
	col, err := app.FindCollectionByNameOrId(ledger.CollectionTaxCodes)
	if err != nil {
		t.Fatalf("find tax_codes: %v", err)
	}
	rec := core.NewRecord(col)
	rec.Set("public_id", pubID)
	rec.Set("company", companyID)
	if agencyID != "" {
		rec.Set("tax_agency", agencyID)
	}
	rec.Set("code", code)
	rec.Set("name", name)
	rec.Set("rate", rate)
	rec.Set("applies_to", appliesTo)
	rec.Set("is_recoverable", recoverable)
	rec.Set("is_active", active)
	if err := app.Save(rec); err != nil {
		t.Fatalf("save tax code %s: %v", code, err)
	}
	return rec
}

func insertExpenseTestTaxReturn(
	t *testing.T,
	app core.App,
	companyID string,
	pubID int64,
	agencyID string,
	start string,
	end string,
	status string,
) *core.Record {
	t.Helper()
	col, err := app.FindCollectionByNameOrId(ledger.CollectionTaxReturns)
	if err != nil {
		t.Fatalf("find tax_returns: %v", err)
	}
	rec := core.NewRecord(col)
	rec.Set("public_id", pubID)
	rec.Set("company", companyID)
	rec.Set("tax_agency", agencyID)
	rec.Set("period_start", start)
	rec.Set("period_end", end)
	rec.Set("status", status)
	rec.Set("sales_tax_cents", 0)
	rec.Set("input_tax_cents", 0)
	rec.Set("adjustments_cents", 0)
	rec.Set("net_tax_cents", 0)
	if status == "filed" {
		rec.Set("filed_at", time.Now().UTC())
	}
	if err := app.Save(rec); err != nil {
		t.Fatalf("save tax return %d: %v", pubID, err)
	}
	return rec
}

func findExpenseRecordByPubID(t *testing.T, app core.App, companyID string, pubID int64) *core.Record {
	t.Helper()
	rec, err := app.FindFirstRecordByFilter(
		ledger.CollectionExpenses,
		"company = {:c} && public_id = {:id}",
		dbx.Params{"c": companyID, "id": pubID},
	)
	if err != nil {
		t.Fatalf("find expense %d: %v", pubID, err)
	}
	return rec
}

func findExpenseLineRecords(t *testing.T, app core.App, companyID, expenseRecID string) []*core.Record {
	t.Helper()
	recs, err := app.FindRecordsByFilter(
		ledger.CollectionExpenseLines,
		"company = {:c} && expense = {:e}",
		"line_order,public_id",
		100,
		0,
		dbx.Params{"c": companyID, "e": expenseRecID},
	)
	if err != nil {
		t.Fatalf("find expense lines for %s: %v", expenseRecID, err)
	}
	return recs
}

// TestBankStatementRecordExpenseVendorBankAndCreditCard verifies home-currency
// vendor outflows on both bank and credit-card accounts, explicit expenses and
// expense_lines persistence, journal source linkage, contact on all legs,
// BankLineMemo formatting, and vendor default learning rules.
func TestBankStatementRecordExpenseVendorBankAndCreditCard(t *testing.T) {
	env := newAccountEnv(t)
	svc := ledger.NewService(env.app, env.access)
	ctx := context.Background()
	companyID := env.company.Id

	bank := insertBankRecTestAccount(t, env, env.company, 9601, "1000", "Operating Chequing", "asset", "bank", "debit", "")
	card := insertBankRecTestAccount(t, env, env.company, 9602, "2100", "Corporate Visa", "liability", "credit_card", "credit", "")
	expA := insertBankRecTestAccount(t, env, env.company, 9603, "6010", "Software", "expense", "expense", "debit", "")
	expB := insertBankRecTestAccount(t, env, env.company, 9604, "6020", "Office Supplies", "expense", "expense", "debit", "")
	equity := insertBankRecTestAccount(t, env, env.company, 9605, "3100", "Owner Draw", "equity", "equity", "credit", "")

	freshVendor := insertBillTestContact(t, env.app, companyID, 9611, "Socio Digital", true, false)
	settledVendor := insertBillTestContact(t, env.app, companyID, 9612, "Settled Vendor", true, false)
	settledVendor.Set("default_expense_account", expB.Id)
	if err := env.app.Save(settledVendor); err != nil {
		t.Fatalf("seed settled vendor default: %v", err)
	}
	noLearnVendor := insertBillTestContact(t, env.app, companyID, 9613, "Opt-Out Vendor", true, false)
	equityVendor := insertBillTestContact(t, env.app, companyID, 9614, "Owner Draw Payee", true, false)

	bankCommit := stageMatchAndCommitCSV(t, svc, env.actor, companyID, 9601, "exp-bank.csv",
		"Date,Description,Amount,Reference\n"+
			"2026-06-10,L SOCIO DIGITAL FEE/FRA,-2520.00,REF-901\n"+
			"2026-06-11,SETTLED PURCHASE,-20.00,\n"+
			"2026-06-12,OPT OUT PURCHASE,-30.00,\n"+
			"2026-06-13,OWNER DRAW,-40.00,\n",
		true,
	)

	// Pre-populate reference on line 0 to verify reference propagation into expense + JE memo + BankLineMemo.
	l0Rec, err := env.app.FindRecordById(ledger.CollectionBankStatementLines, bankCommit.Import.Lines[0].RecordID)
	if err != nil {
		t.Fatalf("load line 0: %v", err)
	}
	l0Rec.Set("reference", "REF-901")
	if err := env.app.Save(l0Rec); err != nil {
		t.Fatalf("save line 0 reference: %v", err)
	}

	res, err := svc.RecordBankStatementLine(ctx, env.actor, companyID, ledger.BankStatementLineRecordInput{
		StatementLineID: bankCommit.Import.Lines[0].ID,
		AccountID:       9603,
		ContactID:       int64Ptr(9611),
		IdempotencyKey:  "exp-bank-1",
	})
	if err != nil {
		t.Fatalf("RecordBankStatementLine vendor bank expense: %v", err)
	}
	if res.Replayed || res.ExpenseID == nil || *res.ExpenseID <= 0 || res.BillPaymentID != nil ||
		res.JournalEntryID <= 0 || res.BankJournalLineID <= 0 || res.ContraJournalLineID <= 0 {
		t.Fatalf("unexpected vendor expense record result: %+v", res)
	}
	if res.AmountCents != -252000 || res.HomeAmountCents != 252000 || res.AccountCurrency != "CAD" || res.HomeCurrency != "CAD" {
		t.Fatalf("unexpected amounts/currency: %+v", res)
	}

	// Inspect persisted expense & expense_lines.
	expRec := findExpenseRecordByPubID(t, env.app, companyID, *res.ExpenseID)
	if expRec.GetString("status") != ledger.ExpenseStatusPosted ||
		expRec.GetString("payment_account") != bank.Id ||
		expRec.GetString("payee_contact") != freshVendor.Id ||
		expRec.GetString("payee_name") != "Socio Digital" ||
		expRec.GetString("reference") != "REF-901" ||
		expRec.GetString("memo") != "L SOCIO DIGITAL FEE/FRA" ||
		expRec.GetString("expense_date") != "2026-06-10" ||
		expRec.GetInt64("amount_cents") != 252000 ||
		expRec.GetString("journal_entry") == "" {
		t.Fatalf("unexpected persisted expense: status=%q payAcc=%q payee=%q name=%q ref=%q memo=%q amt=%d je=%q",
			expRec.GetString("status"), expRec.GetString("payment_account"), expRec.GetString("payee_contact"),
			expRec.GetString("payee_name"), expRec.GetString("reference"), expRec.GetString("memo"),
			expRec.GetInt64("amount_cents"), expRec.GetString("journal_entry"))
	}
	expLines := findExpenseLineRecords(t, env.app, companyID, expRec.Id)
	if len(expLines) != 1 || expLines[0].GetString("account") != expA.Id ||
		expLines[0].GetInt64("amount_cents") != 252000 ||
		expLines[0].GetInt64("tax_cents") != 0 ||
		expLines[0].GetBool("has_tax_override") ||
		expLines[0].GetString("tax_code") != "" {
		t.Fatalf("unexpected expense lines: count=%d", len(expLines))
	}

	// Inspect posted journal entry and lines.
	jeRec, err := env.app.FindRecordById(ledger.CollectionJournalEntries, expRec.GetString("journal_entry"))
	if err != nil {
		t.Fatalf("load expense JE: %v", err)
	}
	if jeRec.GetString("source_kind") != ledger.ExpenseSourceKind ||
		int64(jeRec.GetFloat("source_public_id")) != *res.ExpenseID ||
		!jeRec.GetBool("has_source_public_id") ||
		jeRec.GetString("memo") != "Expense REF-901 \u2014 Socio Digital" {
		t.Fatalf("unexpected JE header: source_kind=%q source_pub=%v has_source_pub=%v memo=%q",
			jeRec.GetString("source_kind"), jeRec.GetFloat("source_public_id"),
			jeRec.GetBool("has_source_public_id"), jeRec.GetString("memo"))
	}
	jLines, err := env.app.FindRecordsByFilter(ledger.CollectionJournalLines, "company = {:c} && journal_entry = {:je}", "line_order", 10, 0, dbx.Params{"c": companyID, "je": jeRec.Id})
	if err != nil || len(jLines) != 2 {
		t.Fatalf("load JE lines: len=%d err=%v", len(jLines), err)
	}
	if jLines[0].GetString("account") != expA.Id || jLines[0].GetInt64("debit_cents") != 252000 ||
		jLines[0].GetString("contact") != freshVendor.Id || jLines[0].GetString("memo") != "L SOCIO DIGITAL FEE/FRA" {
		t.Fatalf("unexpected expense debit leg: acc=%q dr=%d contact=%q memo=%q",
			jLines[0].GetString("account"), jLines[0].GetInt64("debit_cents"), jLines[0].GetString("contact"), jLines[0].GetString("memo"))
	}
	if jLines[1].GetString("account") != bank.Id || jLines[1].GetInt64("credit_cents") != 252000 ||
		jLines[1].GetString("contact") != freshVendor.Id ||
		jLines[1].GetString("memo") != "Expense REF-901: L SOCIO DIGITAL FEE/FRA" {
		t.Fatalf("unexpected payment credit leg: acc=%q cr=%d contact=%q memo=%q",
			jLines[1].GetString("account"), jLines[1].GetInt64("credit_cents"), jLines[1].GetString("contact"), jLines[1].GetString("memo"))
	}

	// Statement line stamped atomically and balances updated.
	if res.Line.MatchStatus != ledger.StatementLineMatchStatusCreated ||
		res.Line.CreatedJournalEntryID == nil || *res.Line.CreatedJournalEntryID != res.JournalEntryID ||
		res.Line.MatchedJournalLineID == nil || *res.Line.MatchedJournalLineID != res.BankJournalLineID ||
		res.Line.SuggestedContactID == nil || *res.Line.SuggestedContactID != 9611 ||
		res.Line.SuggestedAccountID == nil || *res.Line.SuggestedAccountID != 9603 ||
		res.Line.SuggestionSource != ledger.StatementSuggestionSourceUser {
		t.Fatalf("unexpected stamped statement line: %+v", res.Line)
	}
	bankReloaded, _ := env.app.FindRecordById(ledger.CollectionAccounts, bank.Id)
	expAReloaded, _ := env.app.FindRecordById(ledger.CollectionAccounts, expA.Id)
	if bankReloaded.GetInt64("balance_cents") != -252000 || expAReloaded.GetInt64("balance_cents") != 252000 {
		t.Fatalf("unexpected account balances: bank=%d expA=%d", bankReloaded.GetInt64("balance_cents"), expAReloaded.GetInt64("balance_cents"))
	}

	// Vendor default learned when empty.
	freshReloaded, _ := env.app.FindRecordById(ledger.CollectionContacts, freshVendor.Id)
	if freshReloaded.GetString("default_expense_account") != expA.Id {
		t.Fatalf("fresh vendor default_expense_account = %q, want %q", freshReloaded.GetString("default_expense_account"), expA.Id)
	}

	// Settled vendor keeps existing default_expense_account (never overwritten).
	if _, err := svc.RecordBankStatementLine(ctx, env.actor, companyID, ledger.BankStatementLineRecordInput{
		StatementLineID: bankCommit.Import.Lines[1].ID,
		AccountID:       9603,
		ContactID:       int64Ptr(9612),
	}); err != nil {
		t.Fatalf("settled vendor expense: %v", err)
	}
	settledReloaded, _ := env.app.FindRecordById(ledger.CollectionContacts, settledVendor.Id)
	if settledReloaded.GetString("default_expense_account") != expB.Id {
		t.Fatalf("settled vendor default_expense_account overwritten: got %q want %q", settledReloaded.GetString("default_expense_account"), expB.Id)
	}

	// RememberVendorDefault=false skips vendor default learning.
	if _, err := svc.RecordBankStatementLine(ctx, env.actor, companyID, ledger.BankStatementLineRecordInput{
		StatementLineID:       bankCommit.Import.Lines[2].ID,
		AccountID:             9603,
		ContactID:             int64Ptr(9613),
		RememberVendorDefault: boolPtr(false),
	}); err != nil {
		t.Fatalf("opt-out vendor expense: %v", err)
	}
	noLearnReloaded, _ := env.app.FindRecordById(ledger.CollectionContacts, noLearnVendor.Id)
	if noLearnReloaded.GetString("default_expense_account") != "" {
		t.Fatalf("opt-out vendor learned default unexpectedly: %q", noLearnReloaded.GetString("default_expense_account"))
	}

	// Equity category posts cleanly, but is NOT saved as default_expense_account (not item-selectable).
	if _, err := svc.RecordBankStatementLine(ctx, env.actor, companyID, ledger.BankStatementLineRecordInput{
		StatementLineID: bankCommit.Import.Lines[3].ID,
		AccountID:       9605,
		ContactID:       int64Ptr(9614),
	}); err != nil {
		t.Fatalf("equity category expense: %v", err)
	}
	equityVendorReloaded, _ := env.app.FindRecordById(ledger.CollectionContacts, equityVendor.Id)
	if equityVendorReloaded.GetString("default_expense_account") != "" {
		t.Fatalf("equity category should not be saved as default_expense_account, got %q", equityVendorReloaded.GetString("default_expense_account"))
	}
	equityReloaded, _ := env.app.FindRecordById(ledger.CollectionAccounts, equity.Id)
	if equityReloaded.GetInt64("balance_cents") != -4000 {
		t.Fatalf("equity credit-normal balance after 4000 debit = %d, want -4000", equityReloaded.GetInt64("balance_cents"))
	}

	// Credit-card outflow with vendor records an expense paid from the credit card (liability increases on credit).
	cardCommit := stageMatchAndCommitCSV(t, svc, env.actor, companyID, 9602, "exp-card.csv",
		"Date,Description,Amount\n2026-06-14,SAAS SUBSCRIPTION,-50.00\n", true)
	cardRes, err := svc.RecordBankStatementLine(ctx, env.actor, companyID, ledger.BankStatementLineRecordInput{
		StatementLineID: cardCommit.Import.Lines[0].ID,
		AccountID:       9603,
		ContactID:       int64Ptr(9611),
	})
	if err != nil {
		t.Fatalf("credit-card vendor expense: %v", err)
	}
	if cardRes.ExpenseID == nil {
		t.Fatalf("expected ExpenseID on credit-card expense")
	}
	cardExp := findExpenseRecordByPubID(t, env.app, companyID, *cardRes.ExpenseID)
	if cardExp.GetString("payment_account") != card.Id || cardExp.GetInt64("amount_cents") != 5000 {
		t.Fatalf("unexpected card expense: payAcc=%q amt=%d", cardExp.GetString("payment_account"), cardExp.GetInt64("amount_cents"))
	}
	cardReloaded, _ := env.app.FindRecordById(ledger.CollectionAccounts, card.Id)
	if cardReloaded.GetInt64("balance_cents") != 5000 {
		t.Fatalf("credit-card liability balance = %d, want 5000", cardReloaded.GetInt64("balance_cents"))
	}
}

// TestBankStatementRecordExpenseTaxInclusiveRecoverableAndNonRecoverable covers
// primary & secondary tax-inclusive cent allocation, same-agency vs split-agency
// recoverable ITCs, non-recoverable gross-up, zero-rated codes, odd-cent
// remainders, payee-less taxed expenses, lone-secondary promotion, and vendor
// default tax learning.
func TestBankStatementRecordExpenseTaxInclusiveRecoverableAndNonRecoverable(t *testing.T) {
	env := newAccountEnv(t)
	svc := ledger.NewService(env.app, env.access)
	ctx := context.Background()
	companyID := env.company.Id

	bank := insertBankRecTestAccount(t, env, env.company, 9701, "1000", "Chequing", "asset", "bank", "debit", "")
	expAcc := insertBankRecTestAccount(t, env, env.company, 9702, "6010", "Supplies", "expense", "expense", "debit", "")
	gstPayable := insertBankRecTestAccount(t, env, env.company, 9703, "2200", "GST/QST Payable", "liability", "tax_payable", "credit", "")
	qstPayable := insertBankRecTestAccount(t, env, env.company, 9704, "2210", "QST Payable", "liability", "tax_payable", "credit", "")
	pstPayable := insertBankRecTestAccount(t, env, env.company, 9705, "2220", "PST Payable", "liability", "tax_payable", "credit", "")

	stateAgency := insertExpenseTestTaxAgency(t, env.app, companyID, 9721, "State Revenue / RQ", gstPayable.Id)
	rqSeparate := insertExpenseTestTaxAgency(t, env.app, companyID, 9722, "City Revenue", qstPayable.Id)
	bcFinance := insertExpenseTestTaxAgency(t, env.app, companyID, 9723, "BC Finance", pstPayable.Id)

	gst := insertExpenseTestTaxCode(t, env.app, companyID, 9731, stateAgency.Id, "GST", "GST 5%", "5", "both", true, true)
	qstSame := insertExpenseTestTaxCode(t, env.app, companyID, 9732, stateAgency.Id, "QST-SAME", "QST 9.975% (Same Agency)", "9.975", "both", true, true)
	qstSplit := insertExpenseTestTaxCode(t, env.app, companyID, 9733, rqSeparate.Id, "QST-SPLIT", "QST 9.975% (Split Agency)", "9.975", "purchase_only", true, true)
	pstNonRec := insertExpenseTestTaxCode(t, env.app, companyID, 9734, bcFinance.Id, "PST-NR", "PST 7% Non-Rec", "7", "purchase_only", false, true)
	hst := insertExpenseTestTaxCode(t, env.app, companyID, 9735, stateAgency.Id, "HST-ON", "HST 13%", "13", "both", true, true)
	exempt := insertExpenseTestTaxCode(t, env.app, companyID, 9736, "", "EXEMPT", "Tax Exempt 0%", "0", "both", true, true)

	freshVendor := insertBillTestContact(t, env.app, companyID, 9741, "Quebec Supplier", true, false)
	settledVendor := insertBillTestContact(t, env.app, companyID, 9742, "Ontario Supplier", true, false)
	settledVendor.Set("default_tax_code", hst.Id)
	if err := env.app.Save(settledVendor); err != nil {
		t.Fatalf("seed settled vendor tax default: %v", err)
	}
	promoVendor := insertBillTestContact(t, env.app, companyID, 9743, "Promo Vendor", true, false)

	commitRes := stageMatchAndCommitCSV(t, svc, env.actor, companyID, 9701, "taxed-expenses.csv",
		"Date,Description,Amount\n"+
			"2026-06-10,SAME AGENCY GST+QST,-114.98\n"+
			"2026-06-11,SPLIT AGENCY GST+QST,-114.98\n"+
			"2026-06-12,MIXED REC GST + NON-REC PST,-112.00\n"+
			"2026-06-13,NON-REC PST ONLY,-107.00\n"+
			"2026-06-14,PARKING METER,-105.00\n"+
			"2026-06-15,LONE SECONDARY PROMOTED,-105.00\n"+
			"2026-06-16,ODD CENT HST,-1.00\n"+
			"2026-06-17,ZERO RATED EXEMPT,-42.50\n"+
			"2026-06-18,SETTLED VENDOR TAX,-10.50\n",
		true,
	)

	// 1. Same-agency primary + secondary (GST 5% + QST 9.975% on -11498):
	//    net=10000, tax=500, sec=998 -> ONE grouped ITC leg of 1498 on gstPayable!
	r1, err := svc.RecordBankStatementLine(ctx, env.actor, companyID, ledger.BankStatementLineRecordInput{
		StatementLineID:    commitRes.Import.Lines[0].ID,
		AccountID:          9702,
		ContactID:          int64Ptr(9741),
		TaxCodeID:          int64Ptr(9731),
		SecondaryTaxCodeID: int64Ptr(9732),
	})
	if err != nil {
		t.Fatalf("case 1 same-agency GST+QST: %v", err)
	}
	exp1 := findExpenseRecordByPubID(t, env.app, companyID, *r1.ExpenseID)
	el1 := findExpenseLineRecords(t, env.app, companyID, exp1.Id)[0]
	if exp1.GetInt64("amount_cents") != 11498 ||
		el1.GetInt64("amount_cents") != 10000 ||
		el1.GetInt64("tax_cents") != 500 || !el1.GetBool("has_tax_override") || el1.GetInt64("tax_override_cents") != 500 ||
		el1.GetInt64("secondary_tax_cents") != 998 || !el1.GetBool("has_secondary_tax_override") || el1.GetInt64("secondary_tax_override_cents") != 998 ||
		el1.GetString("tax_code") != gst.Id || el1.GetString("secondary_tax_code") != qstSame.Id {
		t.Fatalf("case 1 expense line mismatch: amt=%d tax=%d/%v/%d sec=%d/%v/%d",
			el1.GetInt64("amount_cents"), el1.GetInt64("tax_cents"), el1.GetBool("has_tax_override"), el1.GetInt64("tax_override_cents"),
			el1.GetInt64("secondary_tax_cents"), el1.GetBool("has_secondary_tax_override"), el1.GetInt64("secondary_tax_override_cents"))
	}
	jl1, _ := env.app.FindRecordsByFilter(ledger.CollectionJournalLines, "company = {:c} && journal_entry = {:je}", "line_order", 10, 0, dbx.Params{"c": companyID, "je": exp1.GetString("journal_entry")})
	if len(jl1) != 3 ||
		jl1[0].GetString("account") != expAcc.Id || jl1[0].GetInt64("debit_cents") != 10000 ||
		jl1[1].GetString("account") != gstPayable.Id || jl1[1].GetInt64("debit_cents") != 1498 || jl1[1].GetString("memo") != "Input tax credit" ||
		jl1[2].GetString("account") != bank.Id || jl1[2].GetInt64("credit_cents") != 11498 {
		t.Fatalf("case 1 unexpected JE lines (len=%d)", len(jl1))
	}
	if r1.Line.SuggestedTaxCodeID == nil || *r1.Line.SuggestedTaxCodeID != 9731 ||
		r1.Line.SuggestedSecondaryTaxCodeID == nil || *r1.Line.SuggestedSecondaryTaxCodeID != 9732 {
		t.Fatalf("case 1 line tax suggestions mismatch: %+v", r1.Line)
	}
	freshReloaded, _ := env.app.FindRecordById(ledger.CollectionContacts, freshVendor.Id)
	if freshReloaded.GetString("default_tax_code") != gst.Id {
		t.Fatalf("fresh vendor default_tax_code = %q, want %q", freshReloaded.GetString("default_tax_code"), gst.Id)
	}

	// 2. Split-agency primary + secondary (GST -> gstPayable, QST -> qstPayable):
	//    TWO separate ITC legs (500 and 998)!
	r2, err := svc.RecordBankStatementLine(ctx, env.actor, companyID, ledger.BankStatementLineRecordInput{
		StatementLineID:    commitRes.Import.Lines[1].ID,
		AccountID:          9702,
		ContactID:          int64Ptr(9741),
		TaxCodeID:          int64Ptr(9731),
		SecondaryTaxCodeID: int64Ptr(9733),
	})
	if err != nil {
		t.Fatalf("case 2 split-agency GST+QST: %v", err)
	}
	exp2 := findExpenseRecordByPubID(t, env.app, companyID, *r2.ExpenseID)
	jl2, _ := env.app.FindRecordsByFilter(ledger.CollectionJournalLines, "company = {:c} && journal_entry = {:je}", "line_order", 10, 0, dbx.Params{"c": companyID, "je": exp2.GetString("journal_entry")})
	if len(jl2) != 4 ||
		jl2[0].GetString("account") != expAcc.Id || jl2[0].GetInt64("debit_cents") != 10000 ||
		jl2[1].GetString("account") != gstPayable.Id || jl2[1].GetInt64("debit_cents") != 500 ||
		jl2[2].GetString("account") != qstPayable.Id || jl2[2].GetInt64("debit_cents") != 998 ||
		jl2[3].GetString("account") != bank.Id || jl2[3].GetInt64("credit_cents") != 11498 {
		t.Fatalf("case 2 unexpected split-agency JE lines (len=%d)", len(jl2))
	}

	// 3. Mixed recoverable GST (5%) + non-recoverable PST (7%) on -11200:
	//    expense_line stores net=10000, tax=500, sec=700;
	//    GL grosses up non-recoverable PST into expense leg (10000 + 700 = 10700),
	//    posts recoverable GST (500) to gstPayable, credits bank 11200!
	r3, err := svc.RecordBankStatementLine(ctx, env.actor, companyID, ledger.BankStatementLineRecordInput{
		StatementLineID:    commitRes.Import.Lines[2].ID,
		AccountID:          9702,
		TaxCodeID:          int64Ptr(9731),
		SecondaryTaxCodeID: int64Ptr(9734),
	})
	if err != nil {
		t.Fatalf("case 3 mixed recoverable/non-recoverable: %v", err)
	}
	exp3 := findExpenseRecordByPubID(t, env.app, companyID, *r3.ExpenseID)
	el3 := findExpenseLineRecords(t, env.app, companyID, exp3.Id)[0]
	if el3.GetInt64("amount_cents") != 10000 || el3.GetInt64("tax_cents") != 500 || el3.GetInt64("secondary_tax_cents") != 700 {
		t.Fatalf("case 3 line split mismatch: net=%d tax=%d sec=%d", el3.GetInt64("amount_cents"), el3.GetInt64("tax_cents"), el3.GetInt64("secondary_tax_cents"))
	}
	jl3, _ := env.app.FindRecordsByFilter(ledger.CollectionJournalLines, "company = {:c} && journal_entry = {:je}", "line_order", 10, 0, dbx.Params{"c": companyID, "je": exp3.GetString("journal_entry")})
	if len(jl3) != 3 ||
		jl3[0].GetString("account") != expAcc.Id || jl3[0].GetInt64("debit_cents") != 10700 ||
		jl3[1].GetString("account") != gstPayable.Id || jl3[1].GetInt64("debit_cents") != 500 ||
		jl3[2].GetString("account") != bank.Id || jl3[2].GetInt64("credit_cents") != 11200 {
		t.Fatalf("case 3 unexpected mixed tax JE lines (len=%d)", len(jl3))
	}

	// 4. Fully non-recoverable PST (7%) on -10700 -> expense debit = 10700, NO ITC leg, bank credit = 10700.
	r4, err := svc.RecordBankStatementLine(ctx, env.actor, companyID, ledger.BankStatementLineRecordInput{
		StatementLineID: commitRes.Import.Lines[3].ID,
		AccountID:       9702,
		TaxCodeID:       int64Ptr(9734),
	})
	if err != nil {
		t.Fatalf("case 4 non-recoverable PST: %v", err)
	}
	exp4 := findExpenseRecordByPubID(t, env.app, companyID, *r4.ExpenseID)
	el4 := findExpenseLineRecords(t, env.app, companyID, exp4.Id)[0]
	if el4.GetInt64("amount_cents") != 10000 || el4.GetInt64("tax_cents") != 700 || el4.GetString("tax_code") != pstNonRec.Id {
		t.Fatalf("case 4 line mismatch: net=%d tax=%d", el4.GetInt64("amount_cents"), el4.GetInt64("tax_cents"))
	}
	jl4, _ := env.app.FindRecordsByFilter(ledger.CollectionJournalLines, "company = {:c} && journal_entry = {:je}", "line_order", 10, 0, dbx.Params{"c": companyID, "je": exp4.GetString("journal_entry")})
	if len(jl4) != 2 || jl4[0].GetInt64("debit_cents") != 10700 || jl4[1].GetInt64("credit_cents") != 10700 {
		t.Fatalf("case 4 unexpected non-recoverable JE lines (len=%d)", len(jl4))
	}

	// 5. Payee-less taxed outflow -> payee_contact="", payee_name="PARKING METER", net=10000, tax=500.
	r5, err := svc.RecordBankStatementLine(ctx, env.actor, companyID, ledger.BankStatementLineRecordInput{
		StatementLineID: commitRes.Import.Lines[4].ID,
		AccountID:       9702,
		TaxCodeID:       int64Ptr(9731),
	})
	if err != nil {
		t.Fatalf("case 5 payee-less taxed outflow: %v", err)
	}
	exp5 := findExpenseRecordByPubID(t, env.app, companyID, *r5.ExpenseID)
	if exp5.GetString("payee_contact") != "" || exp5.GetString("payee_name") != "PARKING METER" {
		t.Fatalf("case 5 payee mismatch: contact=%q name=%q", exp5.GetString("payee_contact"), exp5.GetString("payee_name"))
	}
	el5 := findExpenseLineRecords(t, env.app, companyID, exp5.Id)[0]
	if el5.GetInt64("amount_cents") != 10000 || el5.GetInt64("tax_cents") != 500 {
		t.Fatalf("case 5 line mismatch: net=%d tax=%d", el5.GetInt64("amount_cents"), el5.GetInt64("tax_cents"))
	}

	// 6. Lone secondary tax code promoted to primary (both on expense_line, statement line, and vendor default!).
	r6, err := svc.RecordBankStatementLine(ctx, env.actor, companyID, ledger.BankStatementLineRecordInput{
		StatementLineID:    commitRes.Import.Lines[5].ID,
		AccountID:          9702,
		ContactID:          int64Ptr(9743),
		SecondaryTaxCodeID: int64Ptr(9731),
	})
	if err != nil {
		t.Fatalf("case 6 lone secondary promoted: %v", err)
	}
	exp6 := findExpenseRecordByPubID(t, env.app, companyID, *r6.ExpenseID)
	el6 := findExpenseLineRecords(t, env.app, companyID, exp6.Id)[0]
	if el6.GetString("tax_code") != gst.Id || el6.GetString("secondary_tax_code") != "" ||
		el6.GetInt64("tax_cents") != 500 || el6.GetInt64("secondary_tax_cents") != 0 ||
		!el6.GetBool("has_tax_override") || el6.GetBool("has_secondary_tax_override") {
		t.Fatalf("case 6 promotion mismatch: tc=%q stc=%q tax=%d sec=%d", el6.GetString("tax_code"), el6.GetString("secondary_tax_code"), el6.GetInt64("tax_cents"), el6.GetInt64("secondary_tax_cents"))
	}
	if r6.Line.SuggestedTaxCodeID == nil || *r6.Line.SuggestedTaxCodeID != 9731 || r6.Line.SuggestedSecondaryTaxCodeID != nil {
		t.Fatalf("case 6 statement line tax promotion mismatch: %+v", r6.Line)
	}
	promoReloaded, _ := env.app.FindRecordById(ledger.CollectionContacts, promoVendor.Id)
	if promoReloaded.GetString("default_tax_code") != gst.Id {
		t.Fatalf("promoted primary tax not learned as vendor default: got %q want %q", promoReloaded.GetString("default_tax_code"), gst.Id)
	}

	// 7. Odd-cent remainder: -100 cents ($1.00) with HST 13% -> net 89, tax 11, override 11, balanced at 100.
	r7, err := svc.RecordBankStatementLine(ctx, env.actor, companyID, ledger.BankStatementLineRecordInput{
		StatementLineID: commitRes.Import.Lines[6].ID,
		AccountID:       9702,
		TaxCodeID:       int64Ptr(9735),
	})
	if err != nil {
		t.Fatalf("case 7 odd-cent HST: %v", err)
	}
	exp7 := findExpenseRecordByPubID(t, env.app, companyID, *r7.ExpenseID)
	el7 := findExpenseLineRecords(t, env.app, companyID, exp7.Id)[0]
	if exp7.GetInt64("amount_cents") != 100 || el7.GetInt64("amount_cents") != 89 || el7.GetInt64("tax_cents") != 11 || el7.GetInt64("tax_override_cents") != 11 {
		t.Fatalf("case 7 odd-cent split mismatch: exp=%d net=%d tax=%d ovr=%d", exp7.GetInt64("amount_cents"), el7.GetInt64("amount_cents"), el7.GetInt64("tax_cents"), el7.GetInt64("tax_override_cents"))
	}

	// 8. Zero-rated (0%) purchase tax code with no agency: net=4250, tax=0, override=0 (has_tax_override=true), no 0-cent ITC leg.
	r8, err := svc.RecordBankStatementLine(ctx, env.actor, companyID, ledger.BankStatementLineRecordInput{
		StatementLineID: commitRes.Import.Lines[7].ID,
		AccountID:       9702,
		TaxCodeID:       int64Ptr(9736),
	})
	if err != nil {
		t.Fatalf("case 8 zero-rated exempt: %v", err)
	}
	exp8 := findExpenseRecordByPubID(t, env.app, companyID, *r8.ExpenseID)
	el8 := findExpenseLineRecords(t, env.app, companyID, exp8.Id)[0]
	if el8.GetString("tax_code") != exempt.Id || el8.GetInt64("amount_cents") != 4250 || el8.GetInt64("tax_cents") != 0 ||
		!el8.GetBool("has_tax_override") || el8.GetInt64("tax_override_cents") != 0 {
		t.Fatalf("case 8 zero-rated mismatch: amt=%d tax=%d hasOvr=%v ovr=%d", el8.GetInt64("amount_cents"), el8.GetInt64("tax_cents"), el8.GetBool("has_tax_override"), el8.GetInt64("tax_override_cents"))
	}
	jl8, _ := env.app.FindRecordsByFilter(ledger.CollectionJournalLines, "company = {:c} && journal_entry = {:je}", "line_order", 10, 0, dbx.Params{"c": companyID, "je": exp8.GetString("journal_entry")})
	if len(jl8) != 2 {
		t.Fatalf("case 8 zero-rated should emit 2 JE lines (no 0-cent ITC leg), got %d", len(jl8))
	}

	// 9. Settled vendor with existing default_tax_code never has it overwritten.
	if _, err := svc.RecordBankStatementLine(ctx, env.actor, companyID, ledger.BankStatementLineRecordInput{
		StatementLineID: commitRes.Import.Lines[8].ID,
		AccountID:       9702,
		ContactID:       int64Ptr(9742),
		TaxCodeID:       int64Ptr(9731),
	}); err != nil {
		t.Fatalf("case 9 settled vendor tax: %v", err)
	}
	settledReloaded, _ := env.app.FindRecordById(ledger.CollectionContacts, settledVendor.Id)
	if settledReloaded.GetString("default_tax_code") != hst.Id {
		t.Fatalf("settled vendor default_tax_code overwritten: got %q want %q", settledReloaded.GetString("default_tax_code"), hst.Id)
	}
	_ = qstSplit
}

// TestBankStatementRecordExpenseGuardsLocksAndFiledTaxPeriods verifies
// category/payee/tax/currency/staged guards, lock_date, warn_date confirmation,
// and filed tax period locks (primary, secondary, non-recoverable, prepared/voided).
func TestBankStatementRecordExpenseGuardsLocksAndFiledTaxPeriods(t *testing.T) {
	env := newAccountEnv(t)
	svc := ledger.NewService(env.app, env.access)
	ctx := context.Background()
	companyID := env.company.Id

	insertBankRecTestAccount(t, env, env.company, 9801, "1000", "Chequing", "asset", "bank", "debit", "")
	insertBankRecTestAccount(t, env, env.company, 9802, "6010", "Expenses", "expense", "expense", "debit", "")
	insertBankRecTestAccount(t, env, env.company, 9803, "2000", "Accounts Payable", "liability", "accounts_payable", "credit", "")
	insertBankRecTestAccount(t, env, env.company, 9804, "1015", "USD Expense Cat", "asset", "bank", "debit", "USD")
	gstPayable := insertBankRecTestAccount(t, env, env.company, 9805, "2200", "GST Payable", "liability", "tax_payable", "credit", "")
	pstPayable := insertBankRecTestAccount(t, env, env.company, 9806, "2210", "PST Payable", "liability", "tax_payable", "credit", "")
	inactiveCat := insertBankRecTestAccount(t, env, env.company, 9807, "6099", "Inactive Cat", "expense", "expense", "debit", "")
	inactiveCat.Set("is_active", false)
	if err := env.app.Save(inactiveCat); err != nil {
		t.Fatalf("deactivate cat: %v", err)
	}

	vendor := insertBillTestContact(t, env.app, companyID, 9811, "Guard Vendor", true, false)

	stateAgency := insertExpenseTestTaxAgency(t, env.app, companyID, 9821, "State Revenue", gstPayable.Id)
	bc := insertExpenseTestTaxAgency(t, env.app, companyID, 9822, "BC", pstPayable.Id)

	insertExpenseTestTaxCode(t, env.app, companyID, 9831, stateAgency.Id, "GST", "GST", "5", "both", true, true)
	insertExpenseTestTaxCode(t, env.app, companyID, 9832, stateAgency.Id, "OLD", "Inactive", "5", "both", true, false)
	insertExpenseTestTaxCode(t, env.app, companyID, 9833, stateAgency.Id, "SALE", "Sales Only", "5", "sale_only", true, true)
	insertExpenseTestTaxCode(t, env.app, companyID, 9834, "", "NOAG", "Recoverable No Agency", "5", "both", true, true)
	insertExpenseTestTaxCode(t, env.app, companyID, 9835, bc.Id, "PST", "PST Non-Rec", "7", "purchase_only", false, true)

	otherCo := env.createCompany("Other Tax Co", "other-tax-co", true)
	otherPay := insertBankRecTestAccount(t, env, otherCo, 9891, "2200", "Other Tax Payable", "liability", "tax_payable", "credit", "")
	otherAg := insertExpenseTestTaxAgency(t, env.app, otherCo.Id, 9892, "Other State Revenue", otherPay.Id)
	insertExpenseTestTaxCode(t, env.app, otherCo.Id, 9893, otherAg.Id, "OGST", "Other GST", "5", "both", true, true)

	commitRes := stageMatchAndCommitCSV(t, svc, env.actor, companyID, 9801, "guards.csv",
		"Date,Description,Amount\n"+
			"2026-06-10,GUARD LINE 1,-105.00\n"+
			"2026-06-20,GUARD LINE 2,-105.00\n"+
			"2026-07-10,GUARD LINE 3,-105.00\n",
		true,
	)
	line1 := commitRes.Import.Lines[0]
	line2 := commitRes.Import.Lines[1]
	line3 := commitRes.Import.Lines[2]

	// Validation refusals must post nothing and leave vendor/lines untouched.
	invalidCases := []struct {
		name string
		in   ledger.BankStatementLineRecordInput
	}{
		{"missing category on vendor outflow", ledger.BankStatementLineRecordInput{StatementLineID: line1.ID, ContactID: int64Ptr(9811)}},
		{"missing category on taxed outflow", ledger.BankStatementLineRecordInput{StatementLineID: line1.ID, TaxCodeID: int64Ptr(9831)}},
		{"bank account as category", ledger.BankStatementLineRecordInput{StatementLineID: line1.ID, AccountID: 9801, ContactID: int64Ptr(9811)}},
		{"AP control account as category", ledger.BankStatementLineRecordInput{StatementLineID: line1.ID, AccountID: 9803, ContactID: int64Ptr(9811)}},
		{"inactive category", ledger.BankStatementLineRecordInput{StatementLineID: line1.ID, AccountID: 9807, ContactID: int64Ptr(9811)}},
		{"foreign category on home bank", ledger.BankStatementLineRecordInput{StatementLineID: line1.ID, AccountID: 9804, ContactID: int64Ptr(9811)}},
		{"inactive tax code", ledger.BankStatementLineRecordInput{StatementLineID: line1.ID, AccountID: 9802, ContactID: int64Ptr(9811), TaxCodeID: int64Ptr(9832)}},
		{"sale_only tax code", ledger.BankStatementLineRecordInput{StatementLineID: line1.ID, AccountID: 9802, ContactID: int64Ptr(9811), TaxCodeID: int64Ptr(9833)}},
		{"cross-tenant tax code", ledger.BankStatementLineRecordInput{StatementLineID: line1.ID, AccountID: 9802, ContactID: int64Ptr(9811), TaxCodeID: int64Ptr(9893)}},
		{"duplicate primary/secondary tax code", ledger.BankStatementLineRecordInput{StatementLineID: line1.ID, AccountID: 9802, ContactID: int64Ptr(9811), TaxCodeID: int64Ptr(9831), SecondaryTaxCodeID: int64Ptr(9831)}},
		{"recoverable tax code without agency payable account", ledger.BankStatementLineRecordInput{StatementLineID: line1.ID, AccountID: 9802, ContactID: int64Ptr(9811), TaxCodeID: int64Ptr(9834)}},
	}
	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := svc.RecordBankStatementLine(ctx, env.actor, companyID, tc.in); !errors.Is(err, ledger.ErrInvalidBankStatementImport) {
				t.Fatalf("%s: got %v, want ErrInvalidBankStatementImport", tc.name, err)
			}
		})
	}
	if countCompanyCollectionRecords(t, env.app, ledger.CollectionExpenses, companyID) != 0 {
		t.Fatalf("invalid calls leaked expense rows")
	}

	// Filed tax return covering 2026-06-01..2026-06-30 on BC (secondary/non-recoverable) AND prepared/voided returns on State Revenue.
	insertExpenseTestTaxReturn(t, env.app, companyID, 9841, bc.Id, "2026-06-01", "2026-06-30", "filed")
	insertExpenseTestTaxReturn(t, env.app, companyID, 9842, stateAgency.Id, "2026-06-01", "2026-06-30", "prepared")
	insertExpenseTestTaxReturn(t, env.app, companyID, 9843, stateAgency.Id, "2026-06-01", "2026-06-30", "voided")

	// Non-recoverable PST as primary in filed period -> ErrTaxPeriodFiled (zero writes).
	if _, err := svc.RecordBankStatementLine(ctx, env.actor, companyID, ledger.BankStatementLineRecordInput{
		StatementLineID: line1.ID,
		AccountID:       9802,
		ContactID:       int64Ptr(9811),
		TaxCodeID:       int64Ptr(9835),
	}); !errors.Is(err, ledger.ErrTaxPeriodFiled) {
		t.Fatalf("filed primary tax period err = %v, want ErrTaxPeriodFiled", err)
	}
	// Non-recoverable PST as secondary in filed period -> ErrTaxPeriodFiled (zero writes, vendor default untouched).
	if _, err := svc.RecordBankStatementLine(ctx, env.actor, companyID, ledger.BankStatementLineRecordInput{
		StatementLineID:    line1.ID,
		AccountID:          9802,
		ContactID:          int64Ptr(9811),
		TaxCodeID:          int64Ptr(9831),
		SecondaryTaxCodeID: int64Ptr(9835),
	}); !errors.Is(err, ledger.ErrTaxPeriodFiled) {
		t.Fatalf("filed secondary tax period err = %v, want ErrTaxPeriodFiled", err)
	}
	if countCompanyCollectionRecords(t, env.app, ledger.CollectionExpenses, companyID) != 0 ||
		countCompanyCollectionRecords(t, env.app, ledger.CollectionExpenseLines, companyID) != 0 {
		t.Fatalf("filed tax period refusal leaked expense rows")
	}
	vReloaded, _ := env.app.FindRecordById(ledger.CollectionContacts, vendor.Id)
	if vReloaded.GetString("default_expense_account") != "" || vReloaded.GetString("default_tax_code") != "" {
		t.Fatalf("filed tax period refusal leaked vendor defaults")
	}

	// Prepared and voided returns on State Revenue do NOT block posting on 2026-06-10!
	// Also test company warn_date (2026-06-25) and lock_date (2026-06-15).
	env.company.Set("lock_date", "2026-06-15")
	env.company.Set("warn_date", "2026-06-25")
	if err := env.app.Save(env.company); err != nil {
		t.Fatalf("set lock_date/warn_date: %v", err)
	}

	// Line 1 (2026-06-10 <= lock_date) -> ErrPeriodLocked (zero writes).
	if _, err := svc.RecordBankStatementLine(ctx, env.actor, companyID, ledger.BankStatementLineRecordInput{
		StatementLineID: line1.ID,
		AccountID:       9802,
		ContactID:       int64Ptr(9811),
		TaxCodeID:       int64Ptr(9831),
		ConfirmWarnings: true,
	}); !errors.Is(err, ledger.ErrPeriodLocked) {
		t.Fatalf("locked period err = %v, want ErrPeriodLocked", err)
	}
	if countCompanyCollectionRecords(t, env.app, ledger.CollectionExpenses, companyID) != 0 {
		t.Fatalf("locked period leaked expense rows")
	}

	// Line 2 (2026-06-20 > lock_date, <= warn_date) without ConfirmWarnings -> ErrWarningConfirmation.
	if _, err := svc.RecordBankStatementLine(ctx, env.actor, companyID, ledger.BankStatementLineRecordInput{
		StatementLineID: line2.ID,
		AccountID:       9802,
		ContactID:       int64Ptr(9811),
		TaxCodeID:       int64Ptr(9831),
	}); !errors.Is(err, ledger.ErrWarningConfirmation) {
		t.Fatalf("warn period err = %v, want ErrWarningConfirmation", err)
	}
	if countCompanyCollectionRecords(t, env.app, ledger.CollectionExpenses, companyID) != 0 {
		t.Fatalf("warn period refusal leaked expense rows")
	}

	// Line 2 with ConfirmWarnings=true succeeds (State Revenue only has prepared/voided returns, not filed).
	warnRes, err := svc.RecordBankStatementLine(ctx, env.actor, companyID, ledger.BankStatementLineRecordInput{
		StatementLineID: line2.ID,
		AccountID:       9802,
		ContactID:       int64Ptr(9811),
		TaxCodeID:       int64Ptr(9831),
		ConfirmWarnings: true,
	})
	if err != nil {
		t.Fatalf("warn-confirmed expense failed: %v", err)
	}
	if warnRes.ExpenseID == nil {
		t.Fatalf("expected ExpenseID on warn-confirmed expense")
	}

	// Line 3 (2026-07-10, after BC's filed June return) with BC PST succeeds!
	afterFiledRes, err := svc.RecordBankStatementLine(ctx, env.actor, companyID, ledger.BankStatementLineRecordInput{
		StatementLineID: line3.ID,
		AccountID:       9802,
		TaxCodeID:       int64Ptr(9835),
	})
	if err != nil {
		t.Fatalf("post after filed tax period failed: %v", err)
	}
	if afterFiledRes.ExpenseID == nil {
		t.Fatalf("expected ExpenseID after filed period")
	}
}

// TestBankStatementRecordExpenseAuthIdempotencyRollbackAndReconciliation
// verifies live Banking authorization, full atomic rollback on mid-transaction
// failure (including expense, expense_lines, journal, balances, contact
// defaults, audit, outbox), idempotency replay/clash, and completed
// reconciliation preservation.
func TestBankStatementRecordExpenseAuthIdempotencyRollbackAndReconciliation(t *testing.T) {
	env := newAccountEnv(t)
	svc := ledger.NewService(env.app, env.access)
	ctx := context.Background()
	companyID := env.company.Id

	bank := insertBankRecTestAccount(t, env, env.company, 9901, "1000", "Chequing", "asset", "bank", "debit", "")
	expAcc := insertBankRecTestAccount(t, env, env.company, 9902, "6010", "Hosting", "expense", "expense", "debit", "")
	income := insertBankRecTestAccount(t, env, env.company, 9903, "4000", "Sales", "income", "income", "credit", "")
	gstPayable := insertBankRecTestAccount(t, env, env.company, 9904, "2200", "GST Payable", "liability", "tax_payable", "credit", "")
	_ = income

	vendor := insertBillTestContact(t, env.app, companyID, 9911, "Rollback Vendor", true, false)
	stateAgency := insertExpenseTestTaxAgency(t, env.app, companyID, 9921, "State Revenue", gstPayable.Id)
	insertExpenseTestTaxCode(t, env.app, companyID, 9931, stateAgency.Id, "GST", "GST 5%", "5", "both", true, true)

	// Post opening deposit and complete an initial reconciliation.
	postManualEntryForBankRec(t, svc, env, env.company, "2026-07-01", 9901, 9903, 100000, "July Deposit")
	commitRes := stageMatchAndCommitCSV(t, svc, env.actor, companyID, 9901, "july-exp.csv",
		"Date,Description,Amount,Balance\n"+
			"2026-07-01,JULY DEPOSIT,1000.00,1000.00\n"+
			"2026-07-05,HOSTING WITH GST,-105.00,1000.00\n"+
			"2026-07-06,HOSTING 2,-52.50,1000.00\n",
		true,
	)
	line1 := commitRes.Import.Lines[1]
	line2 := commitRes.Import.Lines[2]

	completedRec, err := svc.CompleteBankReconciliation(ctx, env.actor, companyID, commitRes.Reconciliation.ID)
	if err != nil {
		t.Fatalf("complete initial rec: %v", err)
	}

	// Live Banking auth checks.
	bankingOnlyStaff := env.createStaff("banking-only-exp@example.com")
	env.acceptLegal(bankingOnlyStaff)
	env.addMembership(env.company, bankingOnlyStaff, auth.RoleCustom, []auth.Section{auth.SectionBanking})
	bankingOnlyPrincipal := env.principal(bankingOnlyStaff, env.company)

	vendorsOnlyStaff := env.createStaff("vendors-only-exp@example.com")
	env.acceptLegal(vendorsOnlyStaff)
	env.addMembership(env.company, vendorsOnlyStaff, auth.RoleCustom, []auth.Section{auth.SectionVendors})
	vendorsOnlyPrincipal := env.principal(vendorsOnlyStaff, env.company)

	bankingWriteKey, _ := access.NewAPIKeyPrincipal(env.app, "exp-banking-write", companyID, []string{"banking:write"})
	bankingReadKey, _ := access.NewAPIKeyPrincipal(env.app, "exp-banking-read", companyID, []string{"banking:read"})
	billsWriteKey, _ := access.NewAPIKeyPrincipal(env.app, "exp-bills-write", companyID, []string{"bills:write"})

	in1 := ledger.BankStatementLineRecordInput{
		StatementLineID: line1.ID,
		AccountID:       9902,
		ContactID:       int64Ptr(9911),
		TaxCodeID:       int64Ptr(9931),
		IdempotencyKey:  "exp-idem-1",
	}

	if _, err := svc.RecordBankStatementLine(ctx, vendorsOnlyPrincipal, companyID, in1); !errors.Is(err, access.ErrSectionForbidden) {
		t.Fatalf("vendors-only staff err = %v, want ErrSectionForbidden", err)
	}
	if _, err := svc.RecordBankStatementLine(ctx, bankingReadKey, companyID, in1); !errors.Is(err, access.ErrPermissionDenied) {
		t.Fatalf("banking:read key err = %v, want ErrPermissionDenied", err)
	}
	if _, err := svc.RecordBankStatementLine(ctx, billsWriteKey, companyID, in1); !errors.Is(err, access.ErrPermissionDenied) {
		t.Fatalf("bills:write key err = %v, want ErrPermissionDenied", err)
	}

	// All-or-nothing rollback on mid-transaction audit failure.
	expBefore := countCompanyCollectionRecords(t, env.app, ledger.CollectionExpenses, companyID)
	expLinesBefore := countCompanyCollectionRecords(t, env.app, ledger.CollectionExpenseLines, companyID)
	jeBefore := countCompanyCollectionRecords(t, env.app, ledger.CollectionJournalEntries, companyID)
	jlBefore := countCompanyCollectionRecords(t, env.app, ledger.CollectionJournalLines, companyID)
	outboxBefore := countCompanyOutbox(t, env.app, companyID)
	expAuditBefore := countAuditActions(t, env.app, companyID, "expense.posted")
	jeAuditBefore := countAuditActions(t, env.app, companyID, "journal_entry.posted")
	stmtAuditBefore := countAuditActions(t, env.app, companyID, "bank_statement_line.recorded")
	bankBalBefore := func() int64 {
		r, _ := env.app.FindRecordById(ledger.CollectionAccounts, bank.Id)
		return r.GetInt64("balance_cents")
	}()
	expBalBefore := func() int64 {
		r, _ := env.app.FindRecordById(ledger.CollectionAccounts, expAcc.Id)
		return r.GetInt64("balance_cents")
	}()
	gstBalBefore := func() int64 {
		r, _ := env.app.FindRecordById(ledger.CollectionAccounts, gstPayable.Id)
		return r.GetInt64("balance_cents")
	}()

	failAudit := true
	env.app.OnRecordCreate(audit.CollectionAuditRows).BindFunc(func(e *core.RecordEvent) error {
		if failAudit && e.Record.GetString("action") == "bank_statement_line.recorded" {
			return errors.New("injected expense statement audit failure")
		}
		return e.Next()
	})

	if _, err := svc.RecordBankStatementLine(ctx, bankingOnlyPrincipal, companyID, in1); err == nil {
		t.Fatalf("expected injected audit failure to fail RecordBankStatementLine")
	}

	// Assert total atomic rollback across EVERY table, balance, and contact default!
	if countCompanyCollectionRecords(t, env.app, ledger.CollectionExpenses, companyID) != expBefore ||
		countCompanyCollectionRecords(t, env.app, ledger.CollectionExpenseLines, companyID) != expLinesBefore ||
		countCompanyCollectionRecords(t, env.app, ledger.CollectionJournalEntries, companyID) != jeBefore ||
		countCompanyCollectionRecords(t, env.app, ledger.CollectionJournalLines, companyID) != jlBefore ||
		countCompanyOutbox(t, env.app, companyID) != outboxBefore ||
		countAuditActions(t, env.app, companyID, "expense.posted") != expAuditBefore ||
		countAuditActions(t, env.app, companyID, "journal_entry.posted") != jeAuditBefore ||
		countAuditActions(t, env.app, companyID, "bank_statement_line.recorded") != stmtAuditBefore {
		t.Fatalf("rollback leaked expense/ledger/audit/outbox rows")
	}
	if r, _ := env.app.FindRecordById(ledger.CollectionAccounts, bank.Id); r.GetInt64("balance_cents") != bankBalBefore {
		t.Fatalf("rollback leaked bank balance: got %d want %d", r.GetInt64("balance_cents"), bankBalBefore)
	}
	if r, _ := env.app.FindRecordById(ledger.CollectionAccounts, expAcc.Id); r.GetInt64("balance_cents") != expBalBefore {
		t.Fatalf("rollback leaked expense balance: got %d want %d", r.GetInt64("balance_cents"), expBalBefore)
	}
	if r, _ := env.app.FindRecordById(ledger.CollectionAccounts, gstPayable.Id); r.GetInt64("balance_cents") != gstBalBefore {
		t.Fatalf("rollback leaked gstPayable balance: got %d want %d", r.GetInt64("balance_cents"), gstBalBefore)
	}
	if v, _ := env.app.FindRecordById(ledger.CollectionContacts, vendor.Id); v.GetString("default_expense_account") != "" || v.GetString("default_tax_code") != "" {
		t.Fatalf("rollback leaked vendor defaults: acc=%q tax=%q", v.GetString("default_expense_account"), v.GetString("default_tax_code"))
	}
	if lnRec, _ := env.app.FindRecordById(ledger.CollectionBankStatementLines, line1.RecordID); lnRec.GetString("match_status") != ledger.StatementLineMatchStatusUnmatched || lnRec.GetString("created_journal_entry") != "" {
		t.Fatalf("rollback leaked bank_statement_line mutation")
	}

	// Disable fault injection and run with Banking-only staff + idempotency key.
	failAudit = false
	r1, err := svc.RecordBankStatementLine(ctx, bankingOnlyPrincipal, companyID, in1)
	if err != nil {
		t.Fatalf("banking-only staff expense record: %v", err)
	}
	if r1.Replayed || r1.ExpenseID == nil || *r1.ExpenseID <= 0 {
		t.Fatalf("unexpected first expense record result: %+v", r1)
	}

	// Idempotent replay returns identical result with Replayed=true and no duplicate writes.
	r1Replay, err := svc.RecordBankStatementLine(ctx, bankingOnlyPrincipal, companyID, in1)
	if err != nil {
		t.Fatalf("idempotent replay: %v", err)
	}
	if !r1Replay.Replayed || r1Replay.ExpenseID == nil || *r1Replay.ExpenseID != *r1.ExpenseID ||
		r1Replay.JournalEntryID != r1.JournalEntryID || r1Replay.BankJournalLineID != r1.BankJournalLineID {
		t.Fatalf("unexpected replay result: got %+v want ExpenseID=%d JE=%d", r1Replay, *r1.ExpenseID, r1.JournalEntryID)
	}
	if countCompanyCollectionRecords(t, env.app, ledger.CollectionExpenses, companyID) != expBefore+1 ||
		countAuditActions(t, env.app, companyID, "expense.posted") != expAuditBefore+1 ||
		countAuditActions(t, env.app, companyID, "journal_entry.posted") != jeAuditBefore+1 ||
		countAuditActions(t, env.app, companyID, "bank_statement_line.recorded") != stmtAuditBefore+1 ||
		countCompanyOutbox(t, env.app, companyID) != outboxBefore+1 {
		t.Fatalf("replay created duplicate expense/audit/outbox rows")
	}

	// Same idempotency key with different payload -> ErrV1IdempotencyClash.
	clashIn := in1
	clashIn.StatementLineID = line2.ID
	if _, err := svc.RecordBankStatementLine(ctx, bankingOnlyPrincipal, companyID, clashIn); !errors.Is(err, ledger.ErrV1IdempotencyClash) {
		t.Fatalf("idempotency clash err = %v, want ErrV1IdempotencyClash", err)
	}

	// Recording the already-created line without the same key -> ErrBankStatementImportConflict.
	if _, err := svc.RecordBankStatementLine(ctx, env.actor, companyID, ledger.BankStatementLineRecordInput{
		StatementLineID: line1.ID,
		AccountID:       9902,
		ContactID:       int64Ptr(9911),
		TaxCodeID:       int64Ptr(9931),
	}); !errors.Is(err, ledger.ErrBankStatementImportConflict) {
		t.Fatalf("double record err = %v, want ErrBankStatementImportConflict", err)
	}

	// banking:write API key succeeds on line 2.
	r2, err := svc.RecordBankStatementLine(ctx, bankingWriteKey, companyID, ledger.BankStatementLineRecordInput{
		StatementLineID: line2.ID,
		AccountID:       9902,
		TaxCodeID:       int64Ptr(9931),
	})
	if err != nil {
		t.Fatalf("banking:write API key expense record: %v", err)
	}
	if r2.ExpenseID == nil || *r2.ExpenseID <= 0 {
		t.Fatalf("expected ExpenseID for API key expense")
	}

	// Completed reconciliation remains untouched, and new expense bank lines are
	// uncleared so the next reconciliation can clear them cleanly.
	recReloaded, err := svc.GetBankReconciliation(ctx, env.actor, companyID, completedRec.ID)
	if err != nil {
		t.Fatalf("reload completed rec: %v", err)
	}
	if recReloaded.Status != "completed" || recReloaded.ClearedBalanceCents != completedRec.ClearedBalanceCents {
		t.Fatalf("completed reconciliation mutated: %+v", recReloaded)
	}
	bankJL, err := env.app.FindFirstRecordByFilter(
		ledger.CollectionJournalLines,
		"company = {:c} && public_id = {:id}",
		dbx.Params{"c": companyID, "id": r1.BankJournalLineID},
	)
	if err != nil {
		t.Fatalf("load expense bank journal line: %v", err)
	}
	if bankJL.GetString("cleared_at") != "" || bankJL.GetString("bank_reconciliation") != "" {
		t.Fatalf("new expense bank line should be uncleared for next reconciliation")
	}

	nextRec, err := svc.BeginBankReconciliation(ctx, env.actor, companyID, ledger.BankReconciliationBeginInput{
		AccountID:          9901,
		StatementDate:      "2026-07-31",
		EndingBalanceCents: 100000 - 10500 - 5250,
	})
	if err != nil {
		t.Fatalf("begin July 31 rec: %v", err)
	}
	if _, err := svc.MarkBankReconciliationLines(ctx, env.actor, companyID, nextRec.ID, []int64{r1.BankJournalLineID, r2.BankJournalLineID}); err != nil {
		t.Fatalf("mark expense bank lines: %v", err)
	}
	if _, err := svc.CompleteBankReconciliation(ctx, env.actor, companyID, nextRec.ID); err != nil {
		t.Fatalf("complete July 31 rec: %v", err)
	}

	if integrity, err := ledger.CheckIntegrity(ctx, env.app, companyID); err != nil || !integrity.OK {
		t.Fatalf("CheckIntegrity failed: %+v err=%v", integrity, err)
	}
	if auditRep, err := audit.Verify(env.app, companyID); err != nil || !auditRep.OK {
		t.Fatalf("audit.Verify failed: %+v err=%v", auditRep, err)
	}
}

// TestBankStatementRecordExpenseForeignCurrencyParity verifies foreign-currency
// bank-statement expense recording via the shared SaveExpense + ExpensePoster
// primitives (matching Laravel RecordStatementLine & ForeignStatementLinePostingTest):
//   - half-away-from-zero conversion identical to direct journal branch
//   - payee-less taxed foreign outflow (gross split in foreign currency, converted with plug)
//   - same-currency foreign category allowed, third-currency category refused
//   - missing exchange rate fails closed with zero writes / vendor default leaks
//   - Banking-only live authorization, idempotency replay preserving HomeAmountCents/FXRate,
//     atomic rollback on audit failure, and foreign bill payments kept separate.
func TestBankStatementRecordExpenseForeignCurrencyParity(t *testing.T) {
	env := newAccountEnv(t)
	svc := ledger.NewService(env.app, env.access)
	ctx := context.Background()
	companyID := env.company.Id

	usdBank := insertBankRecTestAccount(t, env, env.company, 9951, "1015", "USD Chequing", "asset", "bank", "debit", "USD")
	usdCard := insertBankRecTestAccount(t, env, env.company, 9952, "2105", "USD Visa", "liability", "credit_card", "credit", "USD")
	eurCard := insertBankRecTestAccount(t, env, env.company, 9953, "2110", "EUR Visa", "liability", "credit_card", "credit", "EUR")
	expAcc := insertBankRecTestAccount(t, env, env.company, 9954, "6010", "US Hosting", "expense", "expense", "debit", "")
	gstPay := insertBankRecTestAccount(t, env, env.company, 9955, "2200", "GST Payable", "liability", "tax_payable", "credit", "")
	_ = eurCard

	vendor := insertBillTestContact(t, env.app, companyID, 9961, "US Vendor", true, false)
	stateAgency := insertExpenseTestTaxAgency(t, env.app, companyID, 9971, "State Revenue", gstPay.Id)
	insertExpenseTestTaxCode(t, env.app, companyID, 9972, stateAgency.Id, "GST", "GST 5%", "5", "both", true, true)

	// Banking-only staff (SectionBanking, no SectionVendors) must be able to
	// record foreign statement expenses through Banking without broadening AP permissions.
	bankingOnlyStaff := env.createStaff("banking-only-fx-exp@example.com")
	env.acceptLegal(bankingOnlyStaff)
	env.addMembership(env.company, bankingOnlyStaff, auth.RoleCustom, []auth.Section{auth.SectionBanking})
	bankingPrincipal := env.principal(bankingOnlyStaff, env.company)

	// Seed USD->CAD = 1.35 starting 2026-03-01 (lines before 2026-03-01 have no rate!).
	if _, err := svc.SetManualExchangeRate(ctx, env.actor, companyID, ledger.ManualExchangeRateInput{
		ForeignCurrency: "USD",
		Rate:            "1.35",
		RateDate:        "2026-03-01",
	}); err != nil {
		t.Fatalf("seed USD rate: %v", err)
	}

	commitRes := stageMatchAndCommitCSV(t, svc, bankingPrincipal, companyID, 9951, "usd-expenses.csv",
		"Date,Description,Amount\n"+
			"2026-02-15,NO RATE OUTFLOW,-100.00\n"+
			"2026-03-01,HALF UP 30C VENDOR,-0.30\n"+
			"2026-03-01,HALF UP 30C DIRECT,-0.30\n"+
			"2026-03-02,TAXED PAYEELESS,-105.00\n"+
			"2026-03-03,PAY USD VISA,-123.45\n",
		true,
	)
	noRateLine := commitRes.Import.Lines[0]
	vendorHalfUp := commitRes.Import.Lines[1]
	directHalfUp := commitRes.Import.Lines[2]
	taxedLine := commitRes.Import.Lines[3]
	sameCurrLine := commitRes.Import.Lines[4]

	// 1. Missing exchange rate (2026-02-15 < 2026-03-01) fails closed with zero leaks.
	if _, err := svc.RecordBankStatementLine(ctx, bankingPrincipal, companyID, ledger.BankStatementLineRecordInput{
		StatementLineID: noRateLine.ID,
		AccountID:       9954,
		ContactID:       int64Ptr(9961),
	}); !errors.Is(err, ledger.ErrMissingExchangeRate) {
		t.Fatalf("missing rate foreign statement expense err = %v, want ErrMissingExchangeRate", err)
	}
	if countCompanyCollectionRecords(t, env.app, ledger.CollectionExpenses, companyID) != 0 ||
		countCompanyCollectionRecords(t, env.app, ledger.CollectionJournalEntries, companyID) != 0 {
		t.Fatalf("missing rate leaked expense or JE rows")
	}
	if v, _ := env.app.FindRecordById(ledger.CollectionContacts, vendor.Id); v.GetString("default_expense_account") != "" {
		t.Fatalf("missing rate leaked vendor default")
	}

	// 2. Third-currency category (EUR Visa on USD bank) is refused with zero writes.
	if _, err := svc.RecordBankStatementLine(ctx, bankingPrincipal, companyID, ledger.BankStatementLineRecordInput{
		StatementLineID: vendorHalfUp.ID,
		AccountID:       9953, // EUR Visa
		ContactID:       int64Ptr(9961),
	}); !errors.Is(err, ledger.ErrInvalidBankStatementImport) {
		t.Fatalf("third-currency category err = %v, want ErrInvalidBankStatementImport", err)
	}
	if countCompanyCollectionRecords(t, env.app, ledger.CollectionExpenses, companyID) != 0 {
		t.Fatalf("third-currency refusal leaked expense rows")
	}

	// 3. Atomic rollback on mid-tx audit failure for foreign statement expense.
	failAudit := true
	env.app.OnRecordCreate(audit.CollectionAuditRows).BindFunc(func(e *core.RecordEvent) error {
		if failAudit && e.Record.GetString("action") == "bank_statement_line.recorded" {
			return errors.New("injected fx statement audit failure")
		}
		return e.Next()
	})
	if _, err := svc.RecordBankStatementLine(ctx, bankingPrincipal, companyID, ledger.BankStatementLineRecordInput{
		StatementLineID: vendorHalfUp.ID,
		AccountID:       9954,
		ContactID:       int64Ptr(9961),
		IdempotencyKey:  "fx-stmt-exp-1",
	}); err == nil {
		t.Fatalf("expected injected audit failure to fail foreign statement expense")
	}
	failAudit = false
	if countCompanyCollectionRecords(t, env.app, ledger.CollectionExpenses, companyID) != 0 ||
		countCompanyCollectionRecords(t, env.app, ledger.CollectionJournalEntries, companyID) != 0 {
		t.Fatalf("audit rollback leaked foreign expense/JE rows")
	}

	// 4. USD -0.30 @ 1.35 -> 40.5 -> 41 CAD cents identically on expense branch AND direct journal branch!
	expRes, err := svc.RecordBankStatementLine(ctx, bankingPrincipal, companyID, ledger.BankStatementLineRecordInput{
		StatementLineID: vendorHalfUp.ID,
		AccountID:       9954,
		ContactID:       int64Ptr(9961),
		IdempotencyKey:  "fx-stmt-exp-1",
	})
	if err != nil {
		t.Fatalf("record foreign vendor expense: %v", err)
	}
	directRes, err := svc.RecordBankStatementLine(ctx, bankingPrincipal, companyID, ledger.BankStatementLineRecordInput{
		StatementLineID: directHalfUp.ID,
		AccountID:       9954,
	})
	if err != nil {
		t.Fatalf("record foreign direct journal: %v", err)
	}
	if expRes.ExpenseID == nil || *expRes.ExpenseID <= 0 ||
		expRes.AccountCurrency != "USD" || expRes.HomeCurrency != "CAD" ||
		expRes.AmountCents != -30 || expRes.HomeAmountCents != 41 || expRes.FXRate != "1.35" {
		t.Fatalf("unexpected foreign statement expense result: %+v", expRes)
	}
	if directRes.HomeAmountCents != expRes.HomeAmountCents || directRes.FXRate != expRes.FXRate {
		t.Fatalf("expense branch (%d @ %s) diverged from direct journal branch (%d @ %s)",
			expRes.HomeAmountCents, expRes.FXRate, directRes.HomeAmountCents, directRes.FXRate)
	}
	// Idempotent replay preserves HomeAmountCents and FXRate.
	expReplay, err := svc.RecordBankStatementLine(ctx, bankingPrincipal, companyID, ledger.BankStatementLineRecordInput{
		StatementLineID: vendorHalfUp.ID,
		AccountID:       9954,
		ContactID:       int64Ptr(9961),
		IdempotencyKey:  "fx-stmt-exp-1",
	})
	if err != nil || !expReplay.Replayed || expReplay.HomeAmountCents != 41 || expReplay.FXRate != "1.35" ||
		expReplay.ExpenseID == nil || *expReplay.ExpenseID != *expRes.ExpenseID {
		t.Fatalf("unexpected foreign statement expense replay: %+v err=%v", expReplay, err)
	}

	// 5. Payee-less taxed USD outflow (-105.00 USD with 5% GST @ 1.35):
	//    expense_line stores 10000 USD net + 500 USD tax = 10500 USD gross;
	//    GL posts DR expAcc 13500 CAD (10000 USD), DR gstPay 675 CAD (500 USD), CR usdBank 14175 CAD (10500 USD);
	//    expense.home_amount_cents == 14175, fx_rate == "1.35".
	taxedRes, err := svc.RecordBankStatementLine(ctx, bankingPrincipal, companyID, ledger.BankStatementLineRecordInput{
		StatementLineID: taxedLine.ID,
		AccountID:       9954,
		TaxCodeID:       int64Ptr(9972),
	})
	if err != nil {
		t.Fatalf("record foreign payee-less taxed expense: %v", err)
	}
	if taxedRes.ExpenseID == nil || taxedRes.HomeAmountCents != 14175 || taxedRes.FXRate != "1.35" {
		t.Fatalf("unexpected taxed foreign result: %+v", taxedRes)
	}
	taxedExp := findExpenseRecordByPubID(t, env.app, companyID, *taxedRes.ExpenseID)
	if taxedExp.GetString("currency_code") != "USD" || taxedExp.GetString("fx_rate") != "1.35" ||
		!taxedExp.GetBool("has_home_amount_cents") || taxedExp.GetInt64("home_amount_cents") != 14175 ||
		taxedExp.GetInt64("amount_cents") != 10500 {
		t.Fatalf("unexpected taxed foreign expense row: curr=%q rate=%q hasHome=%v home=%d amt=%d",
			taxedExp.GetString("currency_code"), taxedExp.GetString("fx_rate"),
			taxedExp.GetBool("has_home_amount_cents"), taxedExp.GetInt64("home_amount_cents"),
			taxedExp.GetInt64("amount_cents"))
	}
	taxedJLines, _ := env.app.FindRecordsByFilter(ledger.CollectionJournalLines, "company = {:c} && journal_entry = {:je}", "line_order", 10, 0, dbx.Params{"c": companyID, "je": taxedExp.GetString("journal_entry")})
	if len(taxedJLines) != 3 ||
		taxedJLines[0].GetString("account") != expAcc.Id || taxedJLines[0].GetInt64("debit_cents") != 13500 || taxedJLines[0].GetInt64("foreign_debit_cents") != 10000 ||
		taxedJLines[1].GetString("account") != gstPay.Id || taxedJLines[1].GetInt64("debit_cents") != 675 || taxedJLines[1].GetInt64("foreign_debit_cents") != 500 ||
		taxedJLines[2].GetString("account") != usdBank.Id || taxedJLines[2].GetInt64("credit_cents") != 14175 || taxedJLines[2].GetInt64("foreign_credit_cents") != 10500 {
		t.Fatalf("unexpected taxed foreign JE lines: len=%d", len(taxedJLines))
	}

	// 6. Same-currency category (USD Visa) with vendor: -123.45 USD @ 1.35 -> 16665.75 -> 16666 CAD.
	sameCurrRes, err := svc.RecordBankStatementLine(ctx, bankingPrincipal, companyID, ledger.BankStatementLineRecordInput{
		StatementLineID: sameCurrLine.ID,
		AccountID:       9952, // USD Visa
		ContactID:       int64Ptr(9961),
	})
	if err != nil {
		t.Fatalf("record same-currency foreign expense: %v", err)
	}
	if sameCurrRes.ExpenseID == nil || sameCurrRes.HomeAmountCents != 16666 || sameCurrRes.FXRate != "1.35" {
		t.Fatalf("unexpected same-currency foreign result: %+v", sameCurrRes)
	}
	usdCardReloaded, _ := env.app.FindRecordById(ledger.CollectionAccounts, usdCard.Id)
	if usdCardReloaded.GetInt64("balance_cents") != -16666 {
		t.Fatalf("usdCard balance = %d, want -16666", usdCardReloaded.GetInt64("balance_cents"))
	}

	// 7. Standalone Purchasing actor can void the foreign statement-created expense cleanly!
	voided, err := svc.VoidExpense(ctx, env.actor, companyID, ledger.VoidExpenseInput{
		ExpenseID: *taxedRes.ExpenseID,
		VoidDate:  "2026-03-05",
	})
	if err != nil || voided.Status != ledger.ExpenseStatusVoid || voided.ReversalJournalEntryID == nil {
		t.Fatalf("void foreign statement expense failed: res=%+v err=%v", voided, err)
	}

	if integrity, err := ledger.CheckIntegrity(ctx, env.app, companyID); err != nil || !integrity.OK {
		t.Fatalf("CheckIntegrity failed: %+v err=%v", integrity, err)
	}
	if auditRep, err := audit.Verify(env.app, companyID); err != nil || !auditRep.OK {
		t.Fatalf("audit.Verify failed: %+v err=%v", auditRep, err)
	}
}
