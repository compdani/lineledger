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

func stageMatchAndCommitCSV(
	t *testing.T,
	svc *ledger.Service,
	actor *access.Principal,
	companyID string,
	accountID int64,
	filename string,
	csvBody string,
	leaveUnconfirmed bool,
) ledger.BankStatementCommitResult {
	t.Helper()
	ctx := context.Background()
	staged, _ := stageAndMatchCSV(t, svc, actor, companyID, accountID, filename, csvBody)
	res, err := svc.CommitBankStatementImport(ctx, actor, companyID, ledger.BankStatementCommitInput{
		ImportID:         staged.ID,
		LeaveUnconfirmed: leaveUnconfirmed,
		ConfirmWarnings:  true,
	})
	if err != nil {
		t.Fatalf("commit %s: %v", filename, err)
	}
	return res
}

func countCompanyOutbox(t *testing.T, app core.App, companyID string) int {
	t.Helper()
	return countCompanyCollectionRecords(t, app, ledger.CollectionOutbox, companyID)
}

// TestBankStatementRecordDirectJournalInflowOutflowAndCreditCard verifies the
// direct journal branch of Laravel RecordStatementLine/AddStatementLineEntry:
// plain outflow, inflow with contact on contra leg only, blank-description memo
// fallback, equity category allowance, suggested-line replacement, credit-card
// sign/balance behavior, source-link protection, audit chain, and integrity.
func TestBankStatementRecordDirectJournalInflowOutflowAndCreditCard(t *testing.T) {
	env := newAccountEnv(t)
	svc := ledger.NewService(env.app, env.access)
	ctx := context.Background()
	companyID := env.company.Id

	bank := insertBankRecTestAccount(t, env, env.company, 8101, "1000", "Operating Bank", "asset", "bank", "debit", "")
	income := insertBankRecTestAccount(t, env, env.company, 8102, "4000", "Sales", "income", "income", "credit", "")
	expense := insertBankRecTestAccount(t, env, env.company, 8103, "6010", "Bank Charges", "expense", "expense", "debit", "")
	equity := insertBankRecTestAccount(t, env, env.company, 8104, "3000", "Owner Equity", "equity", "equity", "credit", "")
	card := insertBankRecTestAccount(t, env, env.company, 8105, "2100", "Corporate Visa", "liability", "credit_card", "credit", "")
	customer := insertMatchTestContact(t, env.app, companyID, 8111, "Acme Customer", true, nil, nil)

	// Existing posted entry far off in date so the matching pass flags line 4 as "suggested".
	_, farPostedLines := postManualEntryForBankRec(t, svc, env, env.company, "2026-06-28", 8103, 8101, 7500, "Old recurring fee")

	csv := "Date,Description,Amount\n" +
		"2026-06-10,COFFEE SHOP,-45.00\n" +
		"2026-06-11,CUSTOMER REFUND,100.00\n" +
		"2026-06-12,,250.00\n" +
		"2026-06-05,MONTHLY HOSTING,-75.00\n"
	commitRes := stageMatchAndCommitCSV(t, svc, env.actor, companyID, 8101, "jun.csv", csv, true)
	if commitRes.Import.Status != ledger.BankStatementImportStatusCommitted || commitRes.CreatedCount != 0 {
		t.Fatalf("unexpected commit result: %+v", commitRes)
	}

	var coffeeLine, refundLine, blankLine, suggestedLine ledger.BankStatementLineResult
	for _, ln := range commitRes.Import.Lines {
		switch ln.TxnDate {
		case "2026-06-10":
			coffeeLine = ln
		case "2026-06-11":
			refundLine = ln
		case "2026-06-12":
			blankLine = ln
		case "2026-06-05":
			suggestedLine = ln
		}
	}
	if suggestedLine.MatchStatus != ledger.StatementLineMatchStatusSuggested {
		t.Fatalf("expected suggested status on 2026-06-05 line, got %q", suggestedLine.MatchStatus)
	}

	// Pre-populate suggestion_source on refundLine to verify RecordStatementLine preserves it.
	refundRec, err := env.app.FindRecordById(ledger.CollectionBankStatementLines, refundLine.RecordID)
	if err != nil {
		t.Fatalf("find refund line: %v", err)
	}
	refundRec.Set("suggestion_source", ledger.StatementSuggestionSourceRule)
	if err := env.app.Save(refundRec); err != nil {
		t.Fatalf("seed suggestion_source: %v", err)
	}

	// 1. Plain outflow (no contact, no tax, no bill).
	outRes, err := svc.RecordBankStatementLine(ctx, env.actor, companyID, ledger.BankStatementLineRecordInput{
		StatementLineID: coffeeLine.ID,
		AccountID:       8103,
		IdempotencyKey:  "rec-coffee-1",
	})
	if err != nil {
		t.Fatalf("record plain outflow: %v", err)
	}
	if outRes.Replayed || outRes.JournalEntryID <= 0 || outRes.BankJournalLineID <= 0 || outRes.ContraJournalLineID <= 0 {
		t.Fatalf("unexpected outflow record result: %+v", outRes)
	}
	if outRes.AmountCents != -4500 || outRes.HomeAmountCents != 4500 || outRes.AccountCurrency != "CAD" || outRes.HomeCurrency != "CAD" || outRes.FXRate != "" {
		t.Fatalf("unexpected outflow amounts/currency: %+v", outRes)
	}
	if outRes.Line.MatchStatus != ledger.StatementLineMatchStatusCreated ||
		outRes.Line.CreatedJournalEntryID == nil || *outRes.Line.CreatedJournalEntryID != outRes.JournalEntryID ||
		outRes.Line.MatchedJournalLineID == nil || *outRes.Line.MatchedJournalLineID != outRes.BankJournalLineID ||
		outRes.Line.SuggestedAccountID == nil || *outRes.Line.SuggestedAccountID != 8103 ||
		outRes.Line.SuggestedContactID != nil ||
		outRes.Line.SuggestionSource != ledger.StatementSuggestionSourceUser {
		t.Fatalf("unexpected stamped coffee line: %+v", outRes.Line)
	}

	// Verify journal entry header & legs.
	outJE, err := env.app.FindFirstRecordByFilter(ledger.CollectionJournalEntries, "company = {:c} && public_id = {:id}", dbx.Params{"c": companyID, "id": outRes.JournalEntryID})
	if err != nil {
		t.Fatalf("find outflow JE: %v", err)
	}
	if outJE.GetString("source_kind") != ledger.BankStatementImportSourceKind ||
		outJE.GetInt64("source_public_id") != commitRes.Import.ID ||
		!outJE.GetBool("has_source_public_id") ||
		!outJE.GetBool("is_posted") ||
		outJE.GetString("memo") != "COFFEE SHOP" ||
		outJE.GetString("entry_date") != "2026-06-10" {
		t.Fatalf("unexpected outflow JE header: source_kind=%q source_pub=%d memo=%q", outJE.GetString("source_kind"), outJE.GetInt64("source_public_id"), outJE.GetString("memo"))
	}
	outBankJL := findJournalLineRecord(t, env.app, companyID, outRes.BankJournalLineID)
	outContraJL := findJournalLineRecord(t, env.app, companyID, outRes.ContraJournalLineID)
	if outBankJL.GetInt64("credit_cents") != 4500 || outBankJL.GetInt64("debit_cents") != 0 || outBankJL.GetString("currency_code") != "" || outBankJL.GetString("contact") != "" {
		t.Fatalf("unexpected outflow bank leg: debit=%d credit=%d cur=%q", outBankJL.GetInt64("debit_cents"), outBankJL.GetInt64("credit_cents"), outBankJL.GetString("currency_code"))
	}
	if outContraJL.GetInt64("debit_cents") != 4500 || outContraJL.GetInt64("credit_cents") != 0 || outContraJL.GetString("contact") != "" {
		t.Fatalf("unexpected outflow contra leg: debit=%d credit=%d", outContraJL.GetInt64("debit_cents"), outContraJL.GetInt64("credit_cents"))
	}

	// Source-linked journal entry cannot be voided via manual journal command.
	if _, err := svc.Execute(ctx, env.actor, companyID, ledger.Command{
		Action:          ledger.ActionVoid,
		EntryID:         outRes.JournalEntryID,
		Revision:        1,
		Date:            "2026-06-15",
		ConfirmWarnings: true,
	}); !errors.Is(err, ledger.ErrJournalConflict) {
		t.Fatalf("expected ErrJournalConflict voiding source-linked statement entry, got %v", err)
	}

	// 2. Inflow with a contact -> contact goes on contra leg ONLY, bank leg has no contact,
	// existing suggestion_source ("rule") is preserved.
	inRes, err := svc.RecordBankStatementLine(ctx, env.actor, companyID, ledger.BankStatementLineRecordInput{
		StatementLineID: refundLine.ID,
		AccountID:       8102,
		ContactID:       int64Ptr(8111),
	})
	if err != nil {
		t.Fatalf("record inflow with contact: %v", err)
	}
	if inRes.Line.SuggestionSource != ledger.StatementSuggestionSourceRule ||
		inRes.Line.SuggestedContactID == nil || *inRes.Line.SuggestedContactID != 8111 {
		t.Fatalf("unexpected inflow stamped line: %+v", inRes.Line)
	}
	inBankJL := findJournalLineRecord(t, env.app, companyID, inRes.BankJournalLineID)
	inContraJL := findJournalLineRecord(t, env.app, companyID, inRes.ContraJournalLineID)
	if inBankJL.GetInt64("debit_cents") != 10000 || inBankJL.GetString("contact") != "" {
		t.Fatalf("inflow bank leg should debit 10000 with empty contact, got debit=%d contact=%q", inBankJL.GetInt64("debit_cents"), inBankJL.GetString("contact"))
	}
	if inContraJL.GetInt64("credit_cents") != 10000 || inContraJL.GetString("contact") != customer.Id {
		t.Fatalf("inflow contra leg should credit 10000 with customer contact %s, got credit=%d contact=%q", customer.Id, inContraJL.GetInt64("credit_cents"), inContraJL.GetString("contact"))
	}

	// 3. Blank description inflow to Equity account -> memo falls back to "Bank statement import".
	eqRes, err := svc.RecordBankStatementLine(ctx, env.actor, companyID, ledger.BankStatementLineRecordInput{
		StatementLineID: blankLine.ID,
		AccountID:       8104,
	})
	if err != nil {
		t.Fatalf("record equity inflow: %v", err)
	}
	eqJE, err := env.app.FindFirstRecordByFilter(ledger.CollectionJournalEntries, "company = {:c} && public_id = {:id}", dbx.Params{"c": companyID, "id": eqRes.JournalEntryID})
	if err != nil {
		t.Fatalf("find equity JE: %v", err)
	}
	if eqJE.GetString("memo") != "Bank statement import" {
		t.Fatalf("blank description entry memo=%q, want %q", eqJE.GetString("memo"), "Bank statement import")
	}

	// 4. Recording a "suggested" line replaces its suggested matched_journal_line
	// with the newly created bank leg and leaves the old suggested candidate untouched.
	sugRes, err := svc.RecordBankStatementLine(ctx, env.actor, companyID, ledger.BankStatementLineRecordInput{
		StatementLineID: suggestedLine.ID,
		AccountID:       8103,
	})
	if err != nil {
		t.Fatalf("record suggested line: %v", err)
	}
	if sugRes.BankJournalLineID == farPostedLines[8101] {
		t.Fatalf("suggested line must create a new bank line rather than reuse candidate %d", farPostedLines[8101])
	}
	if sugRes.Line.MatchConfidence != nil || sugRes.Line.MatchReason != "" {
		t.Fatalf("expected cleared stale match confidence/reason on recorded suggested line, got conf=%v reason=%q", sugRes.Line.MatchConfidence, sugRes.Line.MatchReason)
	}

	// Import created_count synced to 4.
	impAfter, err := svc.GetBankStatementImport(ctx, env.actor, companyID, commitRes.Import.ID)
	if err != nil || impAfter.CreatedCount != 4 {
		t.Fatalf("import created_count=%d err=%v, want 4", impAfter.CreatedCount, err)
	}

	// 5. Credit-card outflow (-85.00) and inflow (+20.00) update liability balance accurately.
	ccCommit := stageMatchAndCommitCSV(t, svc, env.actor, companyID, 8105, "visa.csv",
		"Date,Description,Amount\n2026-06-14,SAAS CHARGE,-85.00\n2026-06-15,CASHBACK CREDIT,20.00\n", true)
	for _, ln := range ccCommit.Import.Lines {
		catID := int64(8103)
		if ln.AmountCents > 0 {
			catID = 8102
		}
		if _, err := svc.RecordBankStatementLine(ctx, env.actor, companyID, ledger.BankStatementLineRecordInput{
			StatementLineID: ln.ID,
			AccountID:       catID,
		}); err != nil {
			t.Fatalf("record credit card line %d: %v", ln.ID, err)
		}
	}

	// Check live account balances:
	// Bank: -7500 (initial manual) - 4500 (coffee) + 10000 (refund) + 25000 (equity) - 7500 (hosting) = +15500
	// Credit card (credit-normal): +8500 (charge) - 2000 (credit) = +6500
	// Expense: +7500 + 4500 + 7500 + 8500 = +28000
	// Income (credit-normal): +10000 + 2000 = +12000
	// Equity (credit-normal): +25000
	reloadBal := func(id string) int64 {
		r, rErr := env.app.FindRecordById(ledger.CollectionAccounts, id)
		if rErr != nil {
			t.Fatalf("reload account %s: %v", id, rErr)
		}
		return r.GetInt64("balance_cents")
	}
	if got := reloadBal(bank.Id); got != 15500 {
		t.Fatalf("bank balance=%d, want 15500", got)
	}
	if got := reloadBal(card.Id); got != 6500 {
		t.Fatalf("credit card balance=%d, want 6500", got)
	}
	if got := reloadBal(expense.Id); got != 28000 {
		t.Fatalf("expense balance=%d, want 28000", got)
	}
	if got := reloadBal(income.Id); got != 12000 {
		t.Fatalf("income balance=%d, want 12000", got)
	}
	if got := reloadBal(equity.Id); got != 25000 {
		t.Fatalf("equity balance=%d, want 25000", got)
	}

	if countAuditActions(t, env.app, companyID, "bank_statement_line.recorded") != 6 {
		t.Fatalf("expected 6 bank_statement_line.recorded audit rows, got %d", countAuditActions(t, env.app, companyID, "bank_statement_line.recorded"))
	}
	integrity, err := ledger.CheckIntegrity(ctx, env.app, companyID)
	if err != nil || !integrity.OK {
		t.Fatalf("CheckIntegrity failed: %+v err=%v", integrity, err)
	}
	auditReport, err := audit.Verify(env.app, companyID)
	if err != nil || !auditReport.OK {
		t.Fatalf("audit.Verify failed: %+v err=%v", auditReport, err)
	}
}

// TestBankStatementRecordPreservesExpenseTaxAndBillPaymentBranches verifies that
// foreign-currency vendor/taxed outflows are explicitly rejected for the
// deferred foreign expense path (never silently downgraded to plain JEs) and
// that Laravel's contact/bill/tax validation guards are preserved.
func TestBankStatementRecordPreservesExpenseTaxAndBillPaymentBranches(t *testing.T) {
	env := newAccountEnv(t)
	svc := ledger.NewService(env.app, env.access)
	ctx := context.Background()
	companyID := env.company.Id

	insertBankRecTestAccount(t, env, env.company, 8201, "1000", "Chequing", "asset", "bank", "debit", "")
	insertBankRecTestAccount(t, env, env.company, 8204, "1015", "USD Chequing", "asset", "bank", "debit", "USD")
	insertBankRecTestAccount(t, env, env.company, 8202, "4000", "Sales", "income", "income", "credit", "")
	insertBankRecTestAccount(t, env, env.company, 8203, "6010", "Expenses", "expense", "expense", "debit", "")
	vendor := insertMatchTestContact(t, env.app, companyID, 8211, "Vendor Co", true, nil, nil)
	deletedContact := insertMatchTestContact(t, env.app, companyID, 8212, "Deleted Vendor", true, nil, nil)
	deletedContact.Set("deleted_at", time.Now().UTC())
	if err := env.app.Save(deletedContact); err != nil {
		t.Fatalf("soft-delete contact: %v", err)
	}

	otherCompany := env.createCompany("Other Branch Co", "other-branch-co", true)
	insertMatchTestContact(t, env.app, otherCompany.Id, 8213, "Foreign Tenant Contact", true, nil, nil)

	commitRes := stageMatchAndCommitCSV(t, svc, env.actor, companyID, 8201, "branches.csv",
		"Date,Description,Amount\n2026-06-10,VENDOR OUTFLOW,-250.00\n2026-06-11,INFLOW,100.00\n", true)
	outLineID := commitRes.Import.Lines[0].ID
	inLineID := commitRes.Import.Lines[1].ID

	fxCommitRes := stageMatchAndCommitCSV(t, svc, env.actor, companyID, 8204, "fx-branches.csv",
		"Date,Description,Amount\n2026-06-10,USD VENDOR OUTFLOW,-250.00\n", true)
	fxOutLineID := fxCommitRes.Import.Lines[0].ID

	entriesBefore := countCompanyCollectionRecords(t, env.app, ledger.CollectionJournalEntries, companyID)
	expensesBefore := countCompanyCollectionRecords(t, env.app, ledger.CollectionExpenses, companyID)

	// Foreign-currency outflows routed to the expense branch now use the shared
	// foreign expense primitives: missing exchange rate fails closed with
	// ErrMissingExchangeRate (zero writes), while invalid tax codes fail
	// validation before any rate lookup.
	if _, err := svc.RecordBankStatementLine(ctx, env.actor, companyID, ledger.BankStatementLineRecordInput{
		StatementLineID: fxOutLineID,
		AccountID:       8203,
		ContactID:       int64Ptr(8211),
	}); !errors.Is(err, ledger.ErrMissingExchangeRate) {
		t.Fatalf("foreign vendor outflow without rate: got %v, want ErrMissingExchangeRate", err)
	}
	if _, err := svc.RecordBankStatementLine(ctx, env.actor, companyID, ledger.BankStatementLineRecordInput{
		StatementLineID: fxOutLineID,
		AccountID:       8203,
		TaxCodeID:       int64Ptr(1),
	}); !errors.Is(err, ledger.ErrInvalidBankStatementImport) {
		t.Fatalf("foreign outflow with unknown tax code: got %v, want ErrInvalidBankStatementImport", err)
	}
	if _, err := svc.RecordBankStatementLine(ctx, env.actor, companyID, ledger.BankStatementLineRecordInput{
		StatementLineID:    fxOutLineID,
		AccountID:          8203,
		SecondaryTaxCodeID: int64Ptr(2),
	}); !errors.Is(err, ledger.ErrInvalidBankStatementImport) {
		t.Fatalf("foreign outflow with unknown secondary tax code: got %v, want ErrInvalidBankStatementImport", err)
	}

	// Laravel RecordStatementLine validation errors (not branch rejections),
	// including bill-payment inputs targeting non-existent bills and unknown tax codes.
	validationCases := []struct {
		name string
		in   ledger.BankStatementLineRecordInput
	}{
		{
			name: "missing category without bill",
			in:   ledger.BankStatementLineRecordInput{StatementLineID: outLineID},
		},
		{
			name: "bill without vendor",
			in:   ledger.BankStatementLineRecordInput{StatementLineID: outLineID, BillID: int64Ptr(500)},
		},
		{
			name: "bill on inflow",
			in:   ledger.BankStatementLineRecordInput{StatementLineID: inLineID, ContactID: int64Ptr(8211), BillID: int64Ptr(500)},
		},
		{
			name: "unknown single bill on bill-payment branch",
			in: ledger.BankStatementLineRecordInput{
				StatementLineID: outLineID,
				ContactID:       int64Ptr(8211),
				BillID:          int64Ptr(500),
			},
		},
		{
			name: "unknown multi-bill allocations on bill-payment branch",
			in: ledger.BankStatementLineRecordInput{
				StatementLineID: outLineID,
				ContactID:       int64Ptr(8211),
				BillAllocations: []ledger.BankStatementBillAllocation{
					{BillID: 500, AmountCents: 15000},
					{BillID: 501, AmountCents: 10000},
				},
			},
		},
		{
			name: "unknown tax code on home outflow",
			in:   ledger.BankStatementLineRecordInput{StatementLineID: outLineID, AccountID: 8203, TaxCodeID: int64Ptr(99999)},
		},
		{
			name: "duplicate primary and secondary tax code",
			in:   ledger.BankStatementLineRecordInput{StatementLineID: outLineID, AccountID: 8203, TaxCodeID: int64Ptr(7), SecondaryTaxCodeID: int64Ptr(7)},
		},
		{
			name: "tax code on inflow",
			in:   ledger.BankStatementLineRecordInput{StatementLineID: inLineID, AccountID: 8202, TaxCodeID: int64Ptr(7)},
		},
		{
			name: "soft-deleted contact",
			in:   ledger.BankStatementLineRecordInput{StatementLineID: inLineID, AccountID: 8202, ContactID: int64Ptr(8212)},
		},
		{
			name: "cross-tenant contact",
			in:   ledger.BankStatementLineRecordInput{StatementLineID: inLineID, AccountID: 8202, ContactID: int64Ptr(8213)},
		},
	}
	for _, tc := range validationCases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := svc.RecordBankStatementLine(ctx, env.actor, companyID, tc.in)
			if !errors.Is(err, ledger.ErrInvalidBankStatementImport) || errors.Is(err, ledger.ErrBankStatementRecordUnsupportedBranch) {
				t.Fatalf("%s: got %v, want ErrInvalidBankStatementImport (non-branch)", tc.name, err)
			}
		})
	}
	_ = vendor

	// Nothing was posted and all lines remain untouched.
	if got := countCompanyCollectionRecords(t, env.app, ledger.CollectionJournalEntries, companyID); got != entriesBefore {
		t.Fatalf("rejected branches posted %d unexpected entries", got-entriesBefore)
	}
	if got := countCompanyCollectionRecords(t, env.app, ledger.CollectionExpenses, companyID); got != expensesBefore {
		t.Fatalf("rejected branches persisted %d unexpected expenses", got-expensesBefore)
	}
	for _, impID := range []int64{commitRes.Import.ID, fxCommitRes.Import.ID} {
		imp, err := svc.GetBankStatementImport(ctx, env.actor, companyID, impID)
		if err != nil {
			t.Fatalf("reload import %d: %v", impID, err)
		}
		for _, ln := range imp.Lines {
			if ln.MatchStatus != ledger.StatementLineMatchStatusUnmatched || ln.CreatedJournalEntryID != nil {
				t.Fatalf("line %d mutated by rejected call: %+v", ln.ID, ln)
			}
		}
	}
}

// TestBankStatementRecordForeignCurrencyAndCurrencyGuards verifies USD->CAD
// conversion with half-away-from-zero rounding, foreign memos on both legs,
// same-foreign category allowance, third-currency category refusal, foreign
// category on home bank refusal, missing exchange rate refusal, statement
// currency mismatch refusal, and foreign bank reconciliation balance parity.
func TestBankStatementRecordForeignCurrencyAndCurrencyGuards(t *testing.T) {
	env := newAccountEnv(t)
	svc := ledger.NewService(env.app, env.access)
	ctx := context.Background()
	companyID := env.company.Id

	usdBank := insertBankRecTestAccount(t, env, env.company, 8301, "1015", "USD Chequing", "asset", "bank", "debit", "USD")
	usdCard := insertBankRecTestAccount(t, env, env.company, 8302, "2105", "USD Visa", "liability", "credit_card", "credit", "USD")
	insertBankRecTestAccount(t, env, env.company, 8303, "2110", "EUR Visa", "liability", "credit_card", "credit", "EUR")
	insertBankRecTestAccount(t, env, env.company, 8304, "1000", "CAD Chequing", "asset", "bank", "debit", "")
	income := insertBankRecTestAccount(t, env, env.company, 8305, "4000", "Sales", "income", "income", "credit", "")
	insertBankRecTestAccount(t, env, env.company, 8306, "6010", "Expenses", "expense", "expense", "debit", "")
	customer := insertMatchTestContact(t, env.app, companyID, 8311, "US Customer", true, nil, nil)

	// Store USD->CAD = 1.35 on 2026-03-01 (no rate before 2026-03-01).
	if _, err := svc.SetManualExchangeRate(ctx, env.actor, companyID, ledger.ManualExchangeRateInput{
		ForeignCurrency: "USD",
		HomeCurrency:    "CAD",
		Rate:            "1.35",
		RateDate:        "2026-03-01",
	}); err != nil {
		t.Fatalf("set USD->CAD rate: %v", err)
	}

	usdCSV := "Date,Description,Amount\n" +
		"2026-03-01,USD SALE,100.00\n" +
		"2026-03-01,HALF UP,-0.30\n" +
		"2026-03-01,FRACTION,-123.45\n" +
		"2026-03-01,PAY USD VISA,-50.00\n" +
		"2026-02-01,BEFORE RATE,10.00\n"
	usdCommit := stageMatchAndCommitCSV(t, svc, env.actor, companyID, 8301, "usd.csv", usdCSV, true)

	linesByDesc := make(map[string]ledger.BankStatementLineResult)
	for _, ln := range usdCommit.Import.Lines {
		linesByDesc[ln.Description] = ln
	}

	// 1. Third-currency category (EUR Visa on USD Chequing) refused with zero postings.
	if _, err := svc.RecordBankStatementLine(ctx, env.actor, companyID, ledger.BankStatementLineRecordInput{
		StatementLineID: linesByDesc["PAY USD VISA"].ID,
		AccountID:       8303,
	}); !errors.Is(err, ledger.ErrInvalidBankStatementImport) {
		t.Fatalf("expected ErrInvalidBankStatementImport for third-currency category, got %v", err)
	}

	// 2. Missing exchange rate (2026-02-01 before stored rate) refused with ErrMissingExchangeRate.
	if _, err := svc.RecordBankStatementLine(ctx, env.actor, companyID, ledger.BankStatementLineRecordInput{
		StatementLineID: linesByDesc["BEFORE RATE"].ID,
		AccountID:       8305,
	}); !errors.Is(err, ledger.ErrMissingExchangeRate) {
		t.Fatalf("expected ErrMissingExchangeRate before earliest rate date, got %v", err)
	}

	// 3. USD inflow (+100.00 USD @ 1.35 = 135.00 CAD) with customer contact.
	saleRes, err := svc.RecordBankStatementLine(ctx, env.actor, companyID, ledger.BankStatementLineRecordInput{
		StatementLineID: linesByDesc["USD SALE"].ID,
		AccountID:       8305,
		ContactID:       int64Ptr(8311),
	})
	if err != nil {
		t.Fatalf("record USD sale: %v", err)
	}
	if saleRes.HomeAmountCents != 13500 || saleRes.AmountCents != 10000 || saleRes.FXRate != "1.35" || saleRes.AccountCurrency != "USD" || saleRes.HomeCurrency != "CAD" {
		t.Fatalf("unexpected USD sale conversion: %+v", saleRes)
	}
	saleBankJL := findJournalLineRecord(t, env.app, companyID, saleRes.BankJournalLineID)
	saleContraJL := findJournalLineRecord(t, env.app, companyID, saleRes.ContraJournalLineID)
	if saleBankJL.GetInt64("debit_cents") != 13500 || saleBankJL.GetString("currency_code") != "USD" ||
		saleBankJL.GetString("fx_rate") != "1.35" || saleBankJL.GetInt64("foreign_debit_cents") != 10000 ||
		saleBankJL.GetInt64("foreign_credit_cents") != 0 || saleBankJL.GetString("contact") != "" {
		t.Fatalf("unexpected USD sale bank leg: %+v", saleBankJL)
	}
	if saleContraJL.GetInt64("credit_cents") != 13500 || saleContraJL.GetString("currency_code") != "USD" ||
		saleContraJL.GetInt64("foreign_credit_cents") != 10000 || saleContraJL.GetString("contact") != customer.Id {
		t.Fatalf("unexpected USD sale contra leg: %+v", saleContraJL)
	}

	// 4. Half-away-from-zero rounding parity: -0.30 USD -> 41 CAD, -123.45 USD -> 16666 CAD.
	halfUpRes, err := svc.RecordBankStatementLine(ctx, env.actor, companyID, ledger.BankStatementLineRecordInput{
		StatementLineID: linesByDesc["HALF UP"].ID,
		AccountID:       8306,
	})
	if err != nil || halfUpRes.HomeAmountCents != 41 {
		t.Fatalf("half-up -0.30 USD @ 1.35: got home=%d err=%v, want 41", halfUpRes.HomeAmountCents, err)
	}
	fracRes, err := svc.RecordBankStatementLine(ctx, env.actor, companyID, ledger.BankStatementLineRecordInput{
		StatementLineID: linesByDesc["FRACTION"].ID,
		AccountID:       8306,
	})
	if err != nil || fracRes.HomeAmountCents != 16666 {
		t.Fatalf("fraction -123.45 USD @ 1.35: got home=%d err=%v, want 16666", fracRes.HomeAmountCents, err)
	}

	// 5. Same foreign currency category (USD Visa paid from USD Chequing) succeeds with USD memo on both legs.
	visaRes, err := svc.RecordBankStatementLine(ctx, env.actor, companyID, ledger.BankStatementLineRecordInput{
		StatementLineID: linesByDesc["PAY USD VISA"].ID,
		AccountID:       8302,
	})
	if err != nil || visaRes.HomeAmountCents != 6750 {
		t.Fatalf("USD Visa payment: got home=%d err=%v, want 6750", visaRes.HomeAmountCents, err)
	}
	visaContraJL := findJournalLineRecord(t, env.app, companyID, visaRes.ContraJournalLineID)
	if visaContraJL.GetString("currency_code") != "USD" || visaContraJL.GetInt64("foreign_debit_cents") != 5000 || visaContraJL.GetInt64("debit_cents") != 6750 {
		t.Fatalf("unexpected USD Visa leg: cur=%q fdebit=%d debit=%d", visaContraJL.GetString("currency_code"), visaContraJL.GetInt64("foreign_debit_cents"), visaContraJL.GetInt64("debit_cents"))
	}

	// USD bank reconciliation balances in USD foreign units: +10000 - 30 - 12345 - 5000 = -7375 USD!
	if _, err := svc.UpdateBankReconciliationDetails(ctx, env.actor, companyID, ledger.BankReconciliationUpdateDetailsInput{
		ReconciliationID:   usdCommit.Reconciliation.ID,
		StatementDate:      "2026-03-31",
		EndingBalanceCents: -7375,
	}); err != nil {
		t.Fatalf("update USD rec ending balance: %v", err)
	}
	markedRec, err := svc.MarkBankReconciliationLines(ctx, env.actor, companyID, usdCommit.Reconciliation.ID, []int64{
		saleRes.BankJournalLineID,
		halfUpRes.BankJournalLineID,
		fracRes.BankJournalLineID,
		visaRes.BankJournalLineID,
	})
	if err != nil {
		t.Fatalf("mark USD rec lines: %v", err)
	}
	if markedRec.ClearedBalanceCents != -7375 || markedRec.DifferenceCents != 0 {
		t.Fatalf("USD reconciliation should balance in USD (-7375), got cleared=%d diff=%d", markedRec.ClearedBalanceCents, markedRec.DifferenceCents)
	}

	// 6. Foreign category (USD Visa) on a home-currency (CAD) bank account is refused.
	cadCommit := stageMatchAndCommitCSV(t, svc, env.actor, companyID, 8304, "cad.csv",
		"Date,Description,Amount\n2026-03-05,CROSS CURRENCY,-100.00\n", true)
	if _, err := svc.RecordBankStatementLine(ctx, env.actor, companyID, ledger.BankStatementLineRecordInput{
		StatementLineID: cadCommit.Import.Lines[0].ID,
		AccountID:       8302,
	}); !errors.Is(err, ledger.ErrInvalidBankStatementImport) {
		t.Fatalf("expected ErrInvalidBankStatementImport for foreign category on home bank, got %v", err)
	}

	// 7. Statement currency mismatch in parse_meta is refused.
	impRec, err := env.app.FindRecordById(ledger.CollectionBankStatementImports, cadCommit.Import.RecordID)
	if err != nil {
		t.Fatalf("find cad import rec: %v", err)
	}
	impRec.Set("parse_meta", map[string]any{"currency": "EUR"})
	if err := env.app.Save(impRec); err != nil {
		t.Fatalf("tamper parse_meta currency: %v", err)
	}
	if _, err := svc.RecordBankStatementLine(ctx, env.actor, companyID, ledger.BankStatementLineRecordInput{
		StatementLineID: cadCommit.Import.Lines[0].ID,
		AccountID:       8306,
	}); !errors.Is(err, ledger.ErrInvalidBankStatementImport) {
		t.Fatalf("expected ErrInvalidBankStatementImport on statement currency mismatch, got %v", err)
	}

	_ = usdBank
	_ = usdCard
	_ = income
	integrity, err := ledger.CheckIntegrity(ctx, env.app, companyID)
	if err != nil || !integrity.OK {
		t.Fatalf("CheckIntegrity failed: %+v err=%v", integrity, err)
	}
}

// TestBankStatementRecordAccountCategoryPeriodAndDateGuards verifies self-category,
// AR/AP/Undeposited Funds control accounts, inactive/deleted/cross-tenant
// accounts, zero-amount / bad-date guards, and company lock_date / warn_date
// period safeguards (including audit warning metadata).
func TestBankStatementRecordAccountCategoryPeriodAndDateGuards(t *testing.T) {
	env := newAccountEnv(t)
	svc := ledger.NewService(env.app, env.access)
	ctx := context.Background()
	companyID := env.company.Id

	bank := insertBankRecTestAccount(t, env, env.company, 8401, "1000", "Chequing", "asset", "bank", "debit", "")
	insertBankRecTestAccount(t, env, env.company, 8402, "6010", "Fees", "expense", "expense", "debit", "")
	insertBankRecTestAccount(t, env, env.company, 8403, "1200", "AR", "asset", "accounts_receivable", "debit", "")
	insertBankRecTestAccount(t, env, env.company, 8404, "2000", "AP", "liability", "accounts_payable", "credit", "")
	insertBankRecTestAccount(t, env, env.company, 8405, "1050", "Undeposited", "asset", "undeposited_funds", "debit", "")
	inactiveCat := insertBankRecTestAccount(t, env, env.company, 8406, "6090", "Inactive Exp", "expense", "expense", "debit", "")
	inactiveCat.Set("is_active", false)
	if err := env.app.Save(inactiveCat); err != nil {
		t.Fatalf("deactivate cat: %v", err)
	}
	deletedCat := insertBankRecTestAccount(t, env, env.company, 8407, "6091", "Deleted Exp", "expense", "expense", "debit", "")
	deletedCat.Set("deleted_at", time.Now().UTC())
	if err := env.app.Save(deletedCat); err != nil {
		t.Fatalf("delete cat: %v", err)
	}
	otherCompany := env.createCompany("Other Cat Co", "other-cat-co", true)
	insertBankRecTestAccount(t, env, otherCompany, 8408, "6010", "Other Exp", "expense", "expense", "debit", "")

	commitRes := stageMatchAndCommitCSV(t, svc, env.actor, companyID, 8401, "guards.csv",
		"Date,Description,Amount\n2026-01-15,LOCKED LINE,-10.00\n2026-02-15,WARN LINE,-20.00\n2026-03-15,OPEN LINE,-30.00\n", true)
	lockedID := commitRes.Import.Lines[0].ID
	warnID := commitRes.Import.Lines[1].ID
	openLine := commitRes.Import.Lines[2]

	// Category & account guards on openLine.
	for _, tc := range []struct {
		name      string
		accountID int64
	}{
		{"self bank account", 8401},
		{"accounts_receivable control", 8403},
		{"accounts_payable control", 8404},
		{"undeposited_funds control", 8405},
		{"inactive category", 8406},
		{"deleted category", 8407},
		{"cross-tenant category", 8408},
		{"unknown category", 999999},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := svc.RecordBankStatementLine(ctx, env.actor, companyID, ledger.BankStatementLineRecordInput{
				StatementLineID: openLine.ID,
				AccountID:       tc.accountID,
			}); !errors.Is(err, ledger.ErrInvalidBankStatementImport) {
				t.Fatalf("%s: got %v, want ErrInvalidBankStatementImport", tc.name, err)
			}
		})
	}

	// Period lock_date = 2026-01-31, warn_date = 2026-02-28.
	env.company.Set("lock_date", "2026-01-31")
	env.company.Set("warn_date", "2026-02-28")
	if err := env.app.Save(env.company); err != nil {
		t.Fatalf("set lock/warn dates: %v", err)
	}

	// Locked date fails even with ConfirmWarnings=true.
	if _, err := svc.RecordBankStatementLine(ctx, env.actor, companyID, ledger.BankStatementLineRecordInput{
		StatementLineID: lockedID,
		AccountID:       8402,
		ConfirmWarnings: true,
	}); !errors.Is(err, ledger.ErrPeriodLocked) {
		t.Fatalf("expected ErrPeriodLocked, got %v", err)
	}

	// Warn date fails without ConfirmWarnings, succeeds with ConfirmWarnings=true and audits warning metadata.
	if _, err := svc.RecordBankStatementLine(ctx, env.actor, companyID, ledger.BankStatementLineRecordInput{
		StatementLineID: warnID,
		AccountID:       8402,
	}); !errors.Is(err, ledger.ErrWarningConfirmation) {
		t.Fatalf("expected ErrWarningConfirmation, got %v", err)
	}
	warnRes, err := svc.RecordBankStatementLine(ctx, env.actor, companyID, ledger.BankStatementLineRecordInput{
		StatementLineID: warnID,
		AccountID:       8402,
		ConfirmWarnings: true,
	})
	if err != nil {
		t.Fatalf("record warn-date line with ConfirmWarnings=true: %v", err)
	}
	for _, action := range []string{"journal_entry.posted", "bank_statement_line.recorded"} {
		payload := latestAuditPayload(t, env.app, companyID, action)
		if payload["warnings_confirmed"] != true || payload["warn_date"] != "2026-02-28" {
			t.Fatalf("%s audit missing warning confirmation: %+v", action, payload)
		}
	}
	_ = warnRes

	// Zero-amount line rejected cleanly.
	openRec, err := env.app.FindRecordById(ledger.CollectionBankStatementLines, openLine.RecordID)
	if err != nil {
		t.Fatalf("find open line: %v", err)
	}
	openRec.Set("amount_cents", 0)
	if err := env.app.Save(openRec); err != nil {
		t.Fatalf("set zero amount: %v", err)
	}
	if _, err := svc.RecordBankStatementLine(ctx, env.actor, companyID, ledger.BankStatementLineRecordInput{
		StatementLineID: openLine.ID,
		AccountID:       8402,
	}); !errors.Is(err, ledger.ErrInvalidBankStatementImport) {
		t.Fatalf("expected ErrInvalidBankStatementImport on zero amount, got %v", err)
	}
	openRec.Set("amount_cents", -3000)
	if err := env.app.Save(openRec); err != nil {
		t.Fatalf("restore amount: %v", err)
	}

	// Inactive/deleted bank account fails with ErrBankStatementImportConflict.
	bank.Set("is_active", false)
	if err := env.app.Save(bank); err != nil {
		t.Fatalf("deactivate bank: %v", err)
	}
	if _, err := svc.RecordBankStatementLine(ctx, env.actor, companyID, ledger.BankStatementLineRecordInput{
		StatementLineID: openLine.ID,
		AccountID:       8402,
	}); !errors.Is(err, ledger.ErrBankStatementImportConflict) {
		t.Fatalf("expected ErrBankStatementImportConflict on inactive bank account, got %v", err)
	}
}

// TestBankStatementRecordStagedVsCommittedStaleDuplicateAndReconciledGuards
// verifies staged vs committed review semantics, duplicate fingerprint guards
// (without false positives from duplicate-marked re-uploads), matched/ignored/
// duplicate/already-created status guards, reconciled-line guards, and
// completed-reconciliation preservation.
func TestBankStatementRecordStagedVsCommittedStaleDuplicateAndReconciledGuards(t *testing.T) {
	env := newAccountEnv(t)
	svc := ledger.NewService(env.app, env.access)
	ctx := context.Background()
	companyID := env.company.Id

	insertBankRecTestAccount(t, env, env.company, 8501, "1000", "Chequing", "asset", "bank", "debit", "")
	insertBankRecTestAccount(t, env, env.company, 8502, "4000", "Sales", "income", "income", "credit", "")
	insertBankRecTestAccount(t, env, env.company, 8503, "6010", "Fees", "expense", "expense", "debit", "")

	// 1. Staged imports (parsed, ready) must refuse direct recording and stay zero-posting.
	parsedOnly, err := svc.PreviewBankStatementImport(ctx, env.actor, companyID, ledger.BankStatementImportPreviewInput{
		AccountID:        8501,
		OriginalFilename: "staged.csv",
		SourceFormat:     bankstatement.FormatCSV,
		Data:             []byte("Date,Description,Amount\n2026-04-05,STAGED FEE,-15.00\n"),
	})
	if err != nil || parsedOnly.Status != ledger.BankStatementImportStatusParsed {
		t.Fatalf("stage parsed: status=%q err=%v", parsedOnly.Status, err)
	}
	if _, err := svc.RecordBankStatementLine(ctx, env.actor, companyID, ledger.BankStatementLineRecordInput{
		StatementLineID: parsedOnly.Lines[0].ID,
		AccountID:       8503,
	}); !errors.Is(err, ledger.ErrBankStatementImportConflict) {
		t.Fatalf("expected ErrBankStatementImportConflict on parsed import, got %v", err)
	}

	if _, err := svc.MatchBankStatementImport(ctx, env.actor, companyID, ledger.BankStatementMatchInput{
		ImportID: parsedOnly.ID,
	}); err != nil {
		t.Fatalf("match staged import: %v", err)
	}
	if _, err := svc.RecordBankStatementLine(ctx, env.actor, companyID, ledger.BankStatementLineRecordInput{
		StatementLineID: parsedOnly.Lines[0].ID,
		AccountID:       8503,
	}); !errors.Is(err, ledger.ErrBankStatementImportConflict) {
		t.Fatalf("expected ErrBankStatementImportConflict on ready (uncommitted) import, got %v", err)
	}

	// 2. Commit an import with 1 matched deposit + 1 unmatched fee + 1 ignored line;
	// complete its reconciliation (balancing the matched deposit).
	_, depLines := postManualEntryForBankRec(t, svc, env, env.company, "2026-04-01", 8501, 8502, 100000, "April deposit")
	imp1Commit := stageMatchAndCommitCSV(t, svc, env.actor, companyID, 8501, "apr.csv",
		"Date,Description,Amount,Balance\n"+
			"2026-04-01,APRIL DEPOSIT,1000.00,1000.00\n"+
			"2026-04-10,REVIEW FEE,-25.00,1000.00\n"+
			"2026-04-12,IGNORE ME,-5.00,1000.00\n",
		true,
	)
	matchedLine := imp1Commit.Import.Lines[0]
	reviewFeeLine := imp1Commit.Import.Lines[1]
	ignoreLine := imp1Commit.Import.Lines[2]

	// Mark ignoreLine as ignored.
	ignRec, _ := env.app.FindRecordById(ledger.CollectionBankStatementLines, ignoreLine.RecordID)
	ignRec.Set("match_status", ledger.StatementLineMatchStatusIgnored)
	if err := env.app.Save(ignRec); err != nil {
		t.Fatalf("set ignored: %v", err)
	}

	// Complete the reconciliation (ending balance 100000 matches depLines[8501] -> diff 0).
	completedRec, err := svc.CompleteBankReconciliation(ctx, env.actor, companyID, imp1Commit.Reconciliation.ID)
	if err != nil {
		t.Fatalf("complete april rec: %v", err)
	}
	_ = depLines

	// Matched (and now reconciled) line refused with ErrBankStatementImportConflict.
	if _, err := svc.RecordBankStatementLine(ctx, env.actor, companyID, ledger.BankStatementLineRecordInput{
		StatementLineID: matchedLine.ID,
		AccountID:       8502,
	}); !errors.Is(err, ledger.ErrBankStatementImportConflict) {
		t.Fatalf("expected ErrBankStatementImportConflict on reconciled matched line, got %v", err)
	}

	// Ignored line refused.
	if _, err := svc.RecordBankStatementLine(ctx, env.actor, companyID, ledger.BankStatementLineRecordInput{
		StatementLineID: ignoreLine.ID,
		AccountID:       8503,
	}); !errors.Is(err, ledger.ErrBankStatementImportConflict) {
		t.Fatalf("expected ErrBankStatementImportConflict on ignored line, got %v", err)
	}

	// 3. Re-upload overlapping late-April statement (ending after completed 2026-04-12 rec) ->
	// second import marks REVIEW FEE as duplicate. Recording the duplicate line fails, while
	// recording the ORIGINAL reviewFeeLine succeeds!
	imp2Commit := stageMatchAndCommitCSV(t, svc, env.actor, companyID, 8501, "apr-overlap.csv",
		"Date,Description,Amount\n2026-04-10,REVIEW FEE,-25.00\n2026-04-25,LATE APRIL LINE,-10.00\n", true)
	var dupLine ledger.BankStatementLineResult
	for _, ln := range imp2Commit.Import.Lines {
		if ln.Description == "REVIEW FEE" {
			dupLine = ln
		}
	}
	if dupLine.MatchStatus != ledger.StatementLineMatchStatusDuplicate {
		t.Fatalf("expected duplicate status on overlapping import, got %q", dupLine.MatchStatus)
	}
	if _, err := svc.RecordBankStatementLine(ctx, env.actor, companyID, ledger.BankStatementLineRecordInput{
		StatementLineID: dupLine.ID,
		AccountID:       8503,
	}); !errors.Is(err, ledger.ErrBankStatementImportConflict) {
		t.Fatalf("expected ErrBankStatementImportConflict on duplicate line, got %v", err)
	}

	// Original reviewFeeLine succeeds even though:
	// (a) imp1's reconciliation is completed, and
	// (b) imp2 has a duplicate-marked sibling with the same fingerprint.
	recRes, err := svc.RecordBankStatementLine(ctx, env.actor, companyID, ledger.BankStatementLineRecordInput{
		StatementLineID: reviewFeeLine.ID,
		AccountID:       8503,
	})
	if err != nil {
		t.Fatalf("record reviewFeeLine after completed rec: %v", err)
	}

	// Completed reconciliation is completely undisturbed; new bank line is uncleared/unreconciled
	// and can clear on the next reconciliation!
	completedAfter, err := svc.GetBankReconciliation(ctx, env.actor, companyID, completedRec.ID)
	if err != nil {
		t.Fatalf("reload completed rec: %v", err)
	}
	if completedAfter.ClearedBalanceCents != 100000 || completedAfter.DifferenceCents != 0 || len(completedAfter.MarkedLineIDs) != 1 {
		t.Fatalf("completed reconciliation was mutated: %+v", completedAfter)
	}
	newBankJL := findJournalLineRecord(t, env.app, companyID, recRes.BankJournalLineID)
	if newBankJL.GetString("cleared_at") != "" || newBankJL.GetString("bank_reconciliation") != "" {
		t.Fatalf("new bank line should be uncleared/unreconciled for next rec")
	}

	// Recording the same line twice fails without idempotency key.
	if _, err := svc.RecordBankStatementLine(ctx, env.actor, companyID, ledger.BankStatementLineRecordInput{
		StatementLineID: reviewFeeLine.ID,
		AccountID:       8503,
	}); !errors.Is(err, ledger.ErrBankStatementImportConflict) {
		t.Fatalf("expected ErrBankStatementImportConflict recording line twice, got %v", err)
	}

	// Stale duplicate fingerprint guard: even if dupLine's status was tampered back
	// to "unmatched", recording it is blocked because reviewFeeLine already claimed
	// that fingerprint as "created".
	dupRec, _ := env.app.FindRecordById(ledger.CollectionBankStatementLines, dupLine.RecordID)
	dupRec.Set("match_status", ledger.StatementLineMatchStatusUnmatched)
	if err := env.app.Save(dupRec); err != nil {
		t.Fatalf("tamper dupLine to unmatched: %v", err)
	}
	if _, err := svc.RecordBankStatementLine(ctx, env.actor, companyID, ledger.BankStatementLineRecordInput{
		StatementLineID: dupLine.ID,
		AccountID:       8503,
	}); !errors.Is(err, ledger.ErrBankStatementImportConflict) {
		t.Fatalf("expected ErrBankStatementImportConflict for stale duplicate fingerprint, got %v", err)
	}

	// Stale unmatched line with lingering matched_journal_line is refused.
	staleCommit := stageMatchAndCommitCSV(t, svc, env.actor, companyID, 8501, "stale-link.csv",
		"Date,Description,Amount\n2026-04-20,STALE LINK,-9.00\n", true)
	staleRec, _ := env.app.FindRecordById(ledger.CollectionBankStatementLines, staleCommit.Import.Lines[0].RecordID)
	staleRec.Set("matched_journal_line", newBankJL.Id)
	if err := env.app.Save(staleRec); err != nil {
		t.Fatalf("seed stale matched_journal_line: %v", err)
	}
	if _, err := svc.RecordBankStatementLine(ctx, env.actor, companyID, ledger.BankStatementLineRecordInput{
		StatementLineID: staleCommit.Import.Lines[0].ID,
		AccountID:       8503,
	}); !errors.Is(err, ledger.ErrBankStatementImportConflict) {
		t.Fatalf("expected ErrBankStatementImportConflict on stale unmatched matched_journal_line, got %v", err)
	}

	// Cancel the open reconciliation from imp2Commit/staleCommit and open a May rec to clear newBankJL.
	if _, err := svc.CancelBankReconciliation(ctx, env.actor, companyID, imp2Commit.Reconciliation.ID); err != nil {
		t.Fatalf("cancel open rec: %v", err)
	}
	mayRec, err := svc.BeginBankReconciliation(ctx, env.actor, companyID, ledger.BankReconciliationBeginInput{
		AccountID:          8501,
		StatementDate:      "2026-05-31",
		EndingBalanceCents: 97500, // 100000 - 2500
	})
	if err != nil {
		t.Fatalf("begin may rec: %v", err)
	}
	if _, err := svc.MarkBankReconciliationLines(ctx, env.actor, companyID, mayRec.ID, []int64{recRes.BankJournalLineID}); err != nil {
		t.Fatalf("mark newBankJL on may rec: %v", err)
	}
	if _, err := svc.CompleteBankReconciliation(ctx, env.actor, companyID, mayRec.ID); err != nil {
		t.Fatalf("complete may rec: %v", err)
	}
}

// TestBankStatementRecordExistingMatchCommitCompatibility verifies full
// round-trip compatibility between CommitBankStatementImport (existing-match
// commit), RecordBankStatementLine (committed For Review direct posting), and
// subsequent imports' matching, one-to-one protection, history suggestions, and
// commit.
func TestBankStatementRecordExistingMatchCommitCompatibility(t *testing.T) {
	env := newAccountEnv(t)
	svc := ledger.NewService(env.app, env.access)
	ctx := context.Background()
	companyID := env.company.Id

	insertBankRecTestAccount(t, env, env.company, 8601, "1000", "Chequing", "asset", "bank", "debit", "")
	insertBankRecTestAccount(t, env, env.company, 8602, "4000", "Sales", "income", "income", "credit", "")
	insertBankRecTestAccount(t, env, env.company, 8603, "6010", "Coffee & Meals", "expense", "expense", "debit", "")

	// Existing posted deposit for Import 1 + another for Import 2.
	_, dep1 := postManualEntryForBankRec(t, svc, env, env.company, "2026-05-01", 8601, 8602, 50000, "May Deposit 1")
	_, dep2 := postManualEntryForBankRec(t, svc, env, env.company, "2026-05-15", 8601, 8602, 60000, "May Deposit 2")

	// Import 1: 1 existing match + 1 unmatched coffee expense.
	imp1Commit := stageMatchAndCommitCSV(t, svc, env.actor, companyID, 8601, "imp1.csv",
		"Date,Description,Amount\n2026-05-01,MAY DEP 1,500.00\n2026-05-03,TIM HORTONS STORE 4412,-12.50\n", true)
	if imp1Commit.MatchedCount != 1 || imp1Commit.PreservedForReviewCount != 1 {
		t.Fatalf("unexpected imp1 commit: %+v", imp1Commit)
	}
	coffeeLine := imp1Commit.Import.Lines[1]

	// Record the preserved coffee line through direct journal branch.
	coffeeRec, err := svc.RecordBankStatementLine(ctx, env.actor, companyID, ledger.BankStatementLineRecordInput{
		StatementLineID: coffeeLine.ID,
		AccountID:       8603,
	})
	if err != nil {
		t.Fatalf("record coffee line: %v", err)
	}

	// Import 2 contains:
	// - Exact match for dep2 (+600.00)
	// - Exact re-upload of coffeeLine (same fingerprint -> duplicate)
	// - Renamed description with SAME amount & date as coffeeLine (-12.50 on 2026-05-03):
	//   must NOT match coffeeRec.BankJournalLineID because committed Import 1 owns it!
	// - New Tim Hortons charge (-18.75 on 2026-05-16): must receive history suggestion for 8603!
	imp2Staged, imp2Matched := stageAndMatchCSV(t, svc, env.actor, companyID, 8601, "imp2.csv",
		"Date,Description,Amount\n"+
			"2026-05-15,MAY DEP 2,600.00\n"+
			"2026-05-03,TIM HORTONS STORE 4412,-12.50\n"+
			"2026-05-03,OTHER COFFEE SAME AMT,-12.50\n"+
			"2026-05-16,TIM HORTONS STORE 9901,-18.75\n",
	)
	if imp2Matched.Summary.Matched != 1 || imp2Matched.Summary.Duplicate != 1 || imp2Matched.Summary.Unmatched != 2 {
		t.Fatalf("unexpected imp2 match summary: %+v", imp2Matched.Summary)
	}

	var renamedLine, nextTimLine ledger.BankStatementLineResult
	for _, ln := range imp2Staged.Lines {
		switch ln.Description {
		case "OTHER COFFEE SAME AMT":
			renamedLine = ln
		case "TIM HORTONS STORE 9901":
			nextTimLine = ln
		}
	}
	if renamedLine.MatchedJournalLineID != nil {
		t.Fatalf("renamed line must not match Import 1's created bank line, got %v", *renamedLine.MatchedJournalLineID)
	}
	if nextTimLine.SuggestedAccountID == nil || *nextTimLine.SuggestedAccountID != 8603 || nextTimLine.SuggestionSource != ledger.StatementSuggestionSourceHistory {
		t.Fatalf("expected history suggestion for 8603 on nextTimLine, got %+v", nextTimLine)
	}

	// ConfirmBankStatementMatches must also refuse explicitly binding renamedLine to Import 1's created bank line.
	if _, err := svc.ConfirmBankStatementMatches(ctx, env.actor, companyID, ledger.BankStatementConfirmMatchesInput{
		ImportID: imp2Staged.ID,
		Selections: []ledger.BankStatementMatchSelection{
			{StatementLineID: renamedLine.ID, JournalLineID: int64Ptr(coffeeRec.BankJournalLineID)},
		},
	}); !errors.Is(err, ledger.ErrBankStatementImportConflict) {
		t.Fatalf("expected ErrBankStatementImportConflict binding to Import 1's created bank line, got %v", err)
	}

	// Commit Import 2 with LeaveUnconfirmed=true -> reuses open reconciliation and marks dep2 cleanly.
	imp2Commit, err := svc.CommitBankStatementImport(ctx, env.actor, companyID, ledger.BankStatementCommitInput{
		ImportID:         imp2Staged.ID,
		LeaveUnconfirmed: true,
	})
	if err != nil {
		t.Fatalf("commit imp2: %v", err)
	}
	if !imp2Commit.ReconciliationReused || imp2Commit.MatchedCount != 1 || imp2Commit.DuplicateCount != 1 || imp2Commit.UnconfirmedSuggestionCount != 1 {
		t.Fatalf("unexpected imp2 commit result: %+v", imp2Commit)
	}
	if len(imp2Commit.MarkedJournalLineIDs) != 1 || imp2Commit.MarkedJournalLineIDs[0] != dep2[8601] {
		t.Fatalf("unexpected imp2 marked lines: %v (dep1=%d dep2=%d)", imp2Commit.MarkedJournalLineIDs, dep1[8601], dep2[8601])
	}

	integrity, err := ledger.CheckIntegrity(ctx, env.app, companyID)
	if err != nil || !integrity.OK {
		t.Fatalf("CheckIntegrity failed: %+v err=%v", integrity, err)
	}
}

// TestBankStatementRecordAuthorizationIdempotencyAndAtomicRollback verifies
// live staff/API-key/portal/tenant authorization, idempotency replay and clash
// semantics, and full transactional rollback on mid-write failure.
func TestBankStatementRecordAuthorizationIdempotencyAndAtomicRollback(t *testing.T) {
	env := newAccountEnv(t)
	svc := ledger.NewService(env.app, env.access)
	ctx := context.Background()
	companyID := env.company.Id

	bank := insertBankRecTestAccount(t, env, env.company, 8701, "1000", "Chequing", "asset", "bank", "debit", "")
	exp := insertBankRecTestAccount(t, env, env.company, 8702, "6010", "Bank Fees", "expense", "expense", "debit", "")
	insertBankRecTestAccount(t, env, env.company, 8703, "6020", "Office", "expense", "expense", "debit", "")

	commitRes := stageMatchAndCommitCSV(t, svc, env.actor, companyID, 8701, "auth.csv",
		"Date,Description,Amount\n2026-07-05,FEE ONE,-20.00\n2026-07-06,FEE TWO,-30.00\n", true)
	line1 := commitRes.Import.Lines[0]
	line2 := commitRes.Import.Lines[1]

	// 1. Authorization boundaries.
	noBankingStaff := env.createStaff("no-banking-rec@example.com")
	env.acceptLegal(noBankingStaff)
	env.addMembership(env.company, noBankingStaff, auth.RoleCustom, []auth.Section{auth.SectionReports})
	if _, err := svc.RecordBankStatementLine(ctx, env.principal(noBankingStaff, env.company), companyID, ledger.BankStatementLineRecordInput{
		StatementLineID: line1.ID,
		AccountID:       8702,
	}); !errors.Is(err, access.ErrSectionForbidden) {
		t.Fatalf("expected ErrSectionForbidden for non-banking staff, got %v", err)
	}

	revokedStaff := env.createStaff("revoked-rec@example.com")
	env.acceptLegal(revokedStaff)
	env.addMembership(env.company, revokedStaff, auth.RoleCustom, []auth.Section{auth.SectionBanking})
	revokedPrincipal := env.principal(revokedStaff, env.company)
	mem, err := env.app.FindFirstRecordByFilter(auth.CollectionCompanyMembers, "company = {:c} && user = {:u}", dbx.Params{"c": companyID, "u": revokedStaff.Id})
	if err != nil {
		t.Fatalf("find membership: %v", err)
	}
	mem.Set("active", false)
	mem.Set("revoked_at", time.Now().UTC())
	if err := env.app.Save(mem); err != nil {
		t.Fatalf("revoke membership: %v", err)
	}
	if _, err := svc.RecordBankStatementLine(ctx, revokedPrincipal, companyID, ledger.BankStatementLineRecordInput{
		StatementLineID: line1.ID,
		AccountID:       8702,
	}); !errors.Is(err, access.ErrAccessDenied) {
		t.Fatalf("expected ErrAccessDenied for revoked staff, got %v", err)
	}

	readKey, _ := access.NewAPIKeyPrincipal(env.app, "rec-read-key", companyID, []string{"banking:read"})
	recOnlyKey, _ := access.NewAPIKeyPrincipal(env.app, "rec-reconly-key", companyID, []string{"bank-reconciliations:write"})
	writeKey, _ := access.NewAPIKeyPrincipal(env.app, "rec-write-key", companyID, []string{"banking:write"})
	for _, denied := range []*access.Principal{readKey, recOnlyKey} {
		if _, err := svc.RecordBankStatementLine(ctx, denied, companyID, ledger.BankStatementLineRecordInput{
			StatementLineID: line1.ID,
			AccountID:       8702,
		}); !errors.Is(err, access.ErrPermissionDenied) {
			t.Fatalf("expected ErrPermissionDenied for %s, got %v", denied.ActorID, err)
		}
	}

	// Forged unverified principal fails closed with ErrInvalidActor.
	forgedPrincipal := &access.Principal{
		Kind:       access.ActorCustomer,
		Collection: auth.CollectionCustomerPortal,
		ActorID:    "portal-cust-1",
	}
	if _, err := svc.RecordBankStatementLine(ctx, forgedPrincipal, companyID, ledger.BankStatementLineRecordInput{
		StatementLineID: line1.ID,
		AccountID:       8702,
	}); !errors.Is(err, access.ErrInvalidActor) {
		t.Fatalf("expected ErrInvalidActor for unverified principal, got %v", err)
	}

	// Real verified customer portal principal is denied with ErrAudienceForbidden.
	portalCol, err := env.app.FindCollectionByNameOrId(auth.CollectionCustomerPortal)
	if err != nil {
		t.Fatalf("find customer portal collection: %v", err)
	}
	portalAcc := core.NewRecord(portalCol)
	portalAcc.SetEmail("portal-rec-test@example.com")
	portalAcc.SetPassword("PortalTestPass!1234")
	portalAcc.SetVerified(true)
	portalAcc.Set("name", "Portal Customer")
	portalAcc.Set("active", true)
	portalAcc.Set("has_active_link", true)
	if err := env.app.Save(portalAcc); err != nil {
		t.Fatalf("save portal account: %v", err)
	}
	portalLinkCol, err := env.app.FindCollectionByNameOrId(auth.CollectionPortalContactLinks)
	if err != nil {
		t.Fatalf("find portal_contact_links: %v", err)
	}
	portalLink := core.NewRecord(portalLinkCol)
	portalLink.Set("company", companyID)
	portalLink.Set("audience", string(auth.AudienceCustomer))
	portalLink.Set("account_id", portalAcc.Id)
	portalLink.Set("contact_ref", "contact-8799")
	portalLink.Set("normalized_email", "portal-rec-test@example.com")
	portalLink.Set("status", string(auth.PortalLinkActive))
	if err := env.app.Save(portalLink); err != nil {
		t.Fatalf("save portal contact link: %v", err)
	}
	portalPrincipal, err := env.access.ResolvePrincipal(env.app, portalAcc)
	if err != nil {
		t.Fatalf("authenticate portal account: %v", err)
	}
	if _, err := svc.RecordBankStatementLine(ctx, portalPrincipal, companyID, ledger.BankStatementLineRecordInput{
		StatementLineID: line1.ID,
		AccountID:       8702,
	}); !errors.Is(err, access.ErrAudienceForbidden) {
		t.Fatalf("expected ErrAudienceForbidden for verified customer portal actor, got %v", err)
	}

	otherCompany := env.createCompany("Other Tenant Rec", "other-tenant-rec", true)
	otherStaff := env.createStaff("other-tenant-rec@example.com")
	env.acceptLegal(otherStaff)
	env.addMembership(otherCompany, otherStaff, auth.RoleOwner, nil)
	if _, err := svc.RecordBankStatementLine(ctx, env.principal(otherStaff, otherCompany), otherCompany.Id, ledger.BankStatementLineRecordInput{
		StatementLineID: line1.ID,
		AccountID:       8702,
	}); !errors.Is(err, ledger.ErrBankStatementLineNotFound) {
		t.Fatalf("expected ErrBankStatementLineNotFound cross-tenant, got %v", err)
	}

	// 2. Atomic rollback on mid-transaction audit failure (verifies journal entry,
	// lines, account balances, statement line, import created_count, audit rows,
	// outbox, and idempotency key all roll back cleanly).
	entriesBefore := countCompanyCollectionRecords(t, env.app, ledger.CollectionJournalEntries, companyID)
	linesBefore := countCompanyCollectionRecords(t, env.app, ledger.CollectionJournalLines, companyID)
	outboxBefore := countCompanyOutbox(t, env.app, companyID)
	jeAuditBefore := countAuditActions(t, env.app, companyID, "journal_entry.posted")
	stmtAuditBefore := countAuditActions(t, env.app, companyID, "bank_statement_line.recorded")

	failAudit := true
	env.app.OnRecordCreate(audit.CollectionAuditRows).BindFunc(func(e *core.RecordEvent) error {
		if failAudit && e.Record.GetString("action") == "bank_statement_line.recorded" {
			return errors.New("injected audit failure")
		}
		return e.Next()
	})

	in1 := ledger.BankStatementLineRecordInput{
		StatementLineID: line1.ID,
		AccountID:       8702,
		IdempotencyKey:  "idem-record-1",
	}
	if _, err := svc.RecordBankStatementLine(ctx, writeKey, companyID, in1); err == nil {
		t.Fatalf("expected injected audit failure to fail RecordBankStatementLine")
	}

	// Assert total rollback.
	if got := countCompanyCollectionRecords(t, env.app, ledger.CollectionJournalEntries, companyID); got != entriesBefore {
		t.Fatalf("rollback leaked journal_entries: %d -> %d", entriesBefore, got)
	}
	if got := countCompanyCollectionRecords(t, env.app, ledger.CollectionJournalLines, companyID); got != linesBefore {
		t.Fatalf("rollback leaked journal_lines: %d -> %d", linesBefore, got)
	}
	if got := countCompanyOutbox(t, env.app, companyID); got != outboxBefore {
		t.Fatalf("rollback leaked outbox rows: %d -> %d", outboxBefore, got)
	}
	if got := countAuditActions(t, env.app, companyID, "journal_entry.posted"); got != jeAuditBefore {
		t.Fatalf("rollback leaked journal_entry.posted audit row")
	}
	if got := countAuditActions(t, env.app, companyID, "bank_statement_line.recorded"); got != stmtAuditBefore {
		t.Fatalf("rollback leaked bank_statement_line.recorded audit row")
	}
	bankAfterFail, _ := env.app.FindRecordById(ledger.CollectionAccounts, bank.Id)
	expAfterFail, _ := env.app.FindRecordById(ledger.CollectionAccounts, exp.Id)
	if bankAfterFail.GetInt64("balance_cents") != 0 || expAfterFail.GetInt64("balance_cents") != 0 {
		t.Fatalf("rollback leaked balance mutation: bank=%d exp=%d", bankAfterFail.GetInt64("balance_cents"), expAfterFail.GetInt64("balance_cents"))
	}
	impAfterFail, err := svc.GetBankStatementImport(ctx, env.actor, companyID, commitRes.Import.ID)
	if err != nil || impAfterFail.CreatedCount != 0 || impAfterFail.Lines[0].MatchStatus != ledger.StatementLineMatchStatusUnmatched || impAfterFail.Lines[0].CreatedJournalEntryID != nil {
		t.Fatalf("rollback leaked statement import/line mutation: %+v err=%v", impAfterFail, err)
	}

	// 3. Disable failure hook -> retrying with the SAME idempotency key succeeds!
	failAudit = false
	r1, err := svc.RecordBankStatementLine(ctx, writeKey, companyID, in1)
	if err != nil || r1.Replayed {
		t.Fatalf("first successful record after rollback: replayed=%v err=%v", r1.Replayed, err)
	}

	// Same actor + same key + same payload -> idempotent replay (no duplicate entries/audit/outbox).
	r2, err := svc.RecordBankStatementLine(ctx, writeKey, companyID, in1)
	if err != nil || !r2.Replayed || r2.JournalEntryID != r1.JournalEntryID || r2.BankJournalLineID != r1.BankJournalLineID {
		t.Fatalf("idempotent replay mismatch: r1=%+v r2=%+v err=%v", r1, r2, err)
	}
	if countCompanyCollectionRecords(t, env.app, ledger.CollectionJournalEntries, companyID) != entriesBefore+1 ||
		countAuditActions(t, env.app, companyID, "journal_entry.posted") != jeAuditBefore+1 ||
		countAuditActions(t, env.app, companyID, "bank_statement_line.recorded") != stmtAuditBefore+1 ||
		countCompanyOutbox(t, env.app, companyID) != outboxBefore+1 {
		t.Fatalf("idempotent replay wrote duplicate ledger/audit/outbox rows")
	}

	// Same actor + same key + different payload -> ErrV1IdempotencyClash.
	clashIn := in1
	clashIn.AccountID = 8703
	if _, err := svc.RecordBankStatementLine(ctx, writeKey, companyID, clashIn); !errors.Is(err, ledger.ErrV1IdempotencyClash) {
		t.Fatalf("expected ErrV1IdempotencyClash on payload change, got %v", err)
	}

	// Different actor + same key -> independent idempotency scope, hits live already-recorded conflict.
	if _, err := svc.RecordBankStatementLine(ctx, env.actor, companyID, in1); !errors.Is(err, ledger.ErrBankStatementImportConflict) {
		t.Fatalf("expected ErrBankStatementImportConflict for different actor reusing key on recorded line, got %v", err)
	}

	// Second line records cleanly with staff actor too.
	if _, err := svc.RecordBankStatementLine(ctx, env.actor, companyID, ledger.BankStatementLineRecordInput{
		StatementLineID: line2.ID,
		AccountID:       8703,
	}); err != nil {
		t.Fatalf("record line2 with staff actor: %v", err)
	}

	integrity, err := ledger.CheckIntegrity(ctx, env.app, companyID)
	if err != nil || !integrity.OK {
		t.Fatalf("CheckIntegrity failed: %+v err=%v", integrity, err)
	}
	auditReport, err := audit.Verify(env.app, companyID)
	if err != nil || !auditReport.OK {
		t.Fatalf("audit.Verify failed: %+v err=%v", auditReport, err)
	}
}
