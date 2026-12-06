package ledger_test

import (
	"context"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"

	"github.com/compdani/lineledger/internal/ledger"
)

// chequeTaxAgency is one agency plus the tax code and payable account used by
// the cheque tests.
type chequeTaxAgency struct {
	agency    ledger.TaxAgencyResult
	code      ledger.TaxCodeResult
	liability *core.Record
}

// chequeTaxFixture is a disposable company with a USD bank, a CAD bank, a
// system tax payable account, and two agencies, ready for native cheque posts.
type chequeTaxFixture struct {
	env     *accountEnv
	svc     *ledger.Service
	ctx     context.Context
	usdBank *core.Record
	cadBank *core.Record
	expense *core.Record
	system  *core.Record
	gst     chequeTaxAgency
	pst     chequeTaxAgency
	nonRec  ledger.TaxCodeResult
}

func newChequeTaxFixture(t *testing.T) *chequeTaxFixture {
	t.Helper()
	env := newAccountEnv(t)
	svc := ledger.NewService(env.app, env.access)
	ctx := context.Background()

	usdBank := env.insertAccount(t, env.company, 951001, "1100", "USD Bank", "asset", "bank", "debit", false)
	usdBank.Set("currency_code", "USD")
	env.save(usdBank, "USD bank")
	cadBank := env.insertAccount(t, env.company, 951002, "1000", "CAD Bank", "asset", "bank", "debit", false)
	expense := env.insertAccount(t, env.company, 951003, "5000", "Office", "expense", "expense", "debit", false)
	system := env.insertAccount(t, env.company, 951004, "2200", "System Tax Payable", "liability", "tax_payable", "credit", true)
	gstLiability := env.insertAccount(t, env.company, 951005, "2210", "GST Payable", "liability", "tax_payable", "credit", false)
	pstLiability := env.insertAccount(t, env.company, 951006, "2220", "PST Payable", "liability", "tax_payable", "credit", false)

	gstAgency, err := svc.SaveTaxAgency(ctx, env.actor, env.company.Id, ledger.TaxAgencyInput{
		Name: "GST", LiabilityAccountID: publicID(t, gstLiability), IsActive: true,
	})
	if err != nil {
		t.Fatalf("save GST agency: %v", err)
	}
	pstAgency, err := svc.SaveTaxAgency(ctx, env.actor, env.company.Id, ledger.TaxAgencyInput{
		Name: "PST", LiabilityAccountID: publicID(t, pstLiability), IsActive: true,
	})
	if err != nil {
		t.Fatalf("save PST agency: %v", err)
	}
	gstCode, err := svc.SaveTaxCode(ctx, env.actor, env.company.Id, ledger.TaxCodeInput{
		TaxAgencyID: gstAgency.ID, Code: "GST", Name: "GST 5%", Rate: "5.0000", IsRecoverable: true, IsActive: true,
	})
	if err != nil {
		t.Fatalf("save GST code: %v", err)
	}
	pstCode, err := svc.SaveTaxCode(ctx, env.actor, env.company.Id, ledger.TaxCodeInput{
		TaxAgencyID: pstAgency.ID, Code: "PST", Name: "PST 8%", Rate: "8.0000", IsRecoverable: true, IsActive: true,
	})
	if err != nil {
		t.Fatalf("save PST code: %v", err)
	}
	nonRec, err := svc.SaveTaxCode(ctx, env.actor, env.company.Id, ledger.TaxCodeInput{
		TaxAgencyID: gstAgency.ID, Code: "NRT", Name: "Non-recoverable 7%", Rate: "7.0000", IsRecoverable: false, IsActive: true,
	})
	if err != nil {
		t.Fatalf("save non-recoverable code: %v", err)
	}
	if _, err := ledger.UpsertSharedProviderExchangeRate(
		env.app, "USD", "CAD", "1.35000000", "2026-01-01", "test-provider", time.Now().UTC(),
	); err != nil {
		t.Fatalf("save USD/CAD rate: %v", err)
	}

	return &chequeTaxFixture{
		env: env, svc: svc, ctx: ctx,
		usdBank: usdBank, cadBank: cadBank, expense: expense, system: system,
		gst:    chequeTaxAgency{agency: gstAgency, code: gstCode, liability: gstLiability},
		pst:    chequeTaxAgency{agency: pstAgency, code: pstCode, liability: pstLiability},
		nonRec: nonRec,
	}
}

func (f *chequeTaxFixture) postForeignCheque(t *testing.T, chequeDate string, lines []ledger.V1ChequeLineInput) int64 {
	t.Helper()
	id, err := f.svc.V1CreateCheque(f.ctx, f.env.actor, f.env.company.Id, ledger.V1ChequeSaveInput{
		Post:          true,
		BankAccountID: publicID(t, f.usdBank),
		ChequeNo:      "CHQ-FX-" + chequeDate,
		ChequeDate:    chequeDate,
		PayeeName:     "Foreign Supplier",
		Lines:         lines,
	})
	if err != nil {
		t.Fatalf("post foreign cheque: %v", err)
	}
	return id
}

func (f *chequeTaxFixture) cheque(t *testing.T, chequePublicID int64) *core.Record {
	t.Helper()
	rec, err := f.env.app.FindFirstRecordByFilter(
		ledger.CollectionCheques,
		"company = {:company} && public_id = {:id}",
		dbx.Params{"company": f.env.company.Id, "id": chequePublicID},
	)
	if err != nil {
		t.Fatalf("find cheque %d: %v", chequePublicID, err)
	}
	return rec
}

func (f *chequeTaxFixture) journalLines(t *testing.T, cheque *core.Record) []*core.Record {
	t.Helper()
	journalID := cheque.GetString("journal_entry")
	if journalID == "" {
		t.Fatalf("cheque %s has no journal_entry", cheque.GetString("cheque_no"))
	}
	lines, err := f.env.app.FindRecordsByFilter(
		ledger.CollectionJournalLines,
		"company = {:company} && journal_entry = {:journal}",
		"line_order,public_id",
		0,
		0,
		dbx.Params{"company": f.env.company.Id, "journal": journalID},
	)
	if err != nil {
		t.Fatalf("load cheque journal lines: %v", err)
	}
	return lines
}

func (f *chequeTaxFixture) prepareReturn(t *testing.T, agencyID int64, start, end string) ledger.TaxReturnResult {
	t.Helper()
	out, err := f.svc.PrepareTaxReturn(f.ctx, f.env.actor, f.env.company.Id, ledger.TaxReturnInput{
		TaxAgencyID: agencyID, PeriodStart: start, PeriodEnd: end,
	})
	if err != nil {
		t.Fatalf("prepare return %s..%s: %v", start, end, err)
	}
	return out
}

func TestTaxChequeAgencyJournalHomeCurrency(t *testing.T) {
	f := newChequeTaxFixture(t)
	chequeID := f.postForeignCheque(t, "2026-02-10", []ledger.V1ChequeLineInput{
		{
			AccountID: publicID(t, f.expense), Description: "Consulting",
			AmountCents: 10000, TaxCodeID: f.gst.code.ID, SecondaryTaxCodeID: f.pst.code.ID,
		},
		{
			AccountID: publicID(t, f.expense), Description: "Meals",
			AmountCents: 5000, TaxCodeID: f.nonRec.ID,
		},
	})

	cheque := f.cheque(t, chequeID)
	if got := cheque.GetInt64("amount_cents"); got != 16650 {
		// The document keeps the bank's statement-currency total.
		t.Fatalf("cheque amount = %d, want 16650 USD", got)
	}
	lines := f.journalLines(t, cheque)
	// Home-currency journal amounts at 1.35: the 5% GST and 8% PST legs are
	// recoverable and separate; the 7% non-recoverable tax is grossed into the
	// expense leg and has no agency line. The 0.5-cent rounding on 5350 lands
	// in the 7223 expense leg and the bank total.
	assertJournalAccount(t, lines, f.expense.Id, 13500+7223, 0)
	assertJournalAccount(t, lines, f.gst.liability.Id, 675, 0)
	assertJournalAccount(t, lines, f.pst.liability.Id, 1080, 0)
	assertJournalAccount(t, lines, f.usdBank.Id, 0, 22478)

	gstReturn := f.prepareReturn(t, f.gst.agency.ID, "2026-02-01", "2026-02-28")
	if gstReturn.SalesTaxCents != 0 || gstReturn.InputTaxCents != 675 || gstReturn.NetTaxCents != -675 {
		t.Fatalf("GST return = %+v, want input 675 (home, recoverable only)", gstReturn)
	}
	pstReturn := f.prepareReturn(t, f.pst.agency.ID, "2026-02-01", "2026-02-28")
	if pstReturn.SalesTaxCents != 0 || pstReturn.InputTaxCents != 1080 || pstReturn.NetTaxCents != -1080 {
		t.Fatalf("PST return = %+v, want input 1080 (home, its own agency)", pstReturn)
	}

	// Tenant isolation: another company's posted cheque and agency must not
	// change this company's figures.
	otherBank := f.env.insertAccount(t, f.env.other, 952001, "1000", "Other Bank", "asset", "bank", "debit", false)
	otherExpense := f.env.insertAccount(t, f.env.other, 952002, "5000", "Other Office", "expense", "expense", "debit", false)
	otherLiability := f.env.insertAccount(t, f.env.other, 952003, "2210", "Other GST", "liability", "tax_payable", "credit", false)
	otherAgency, err := f.svc.SaveTaxAgency(f.ctx, f.env.otherActor, f.env.other.Id, ledger.TaxAgencyInput{
		Name: "GST", LiabilityAccountID: publicID(t, otherLiability), IsActive: true,
	})
	if err != nil {
		t.Fatalf("save other agency: %v", err)
	}
	otherCode, err := f.svc.SaveTaxCode(f.ctx, f.env.otherActor, f.env.other.Id, ledger.TaxCodeInput{
		TaxAgencyID: otherAgency.ID, Code: "GST", Name: "GST 5%", Rate: "5.0000", IsRecoverable: true, IsActive: true,
	})
	if err != nil {
		t.Fatalf("save other code: %v", err)
	}
	if _, err := f.svc.V1CreateCheque(f.ctx, f.env.otherActor, f.env.other.Id, ledger.V1ChequeSaveInput{
		Post:          true,
		BankAccountID: publicID(t, otherBank),
		ChequeNo:      "OTHER-1",
		ChequeDate:    "2026-02-10",
		PayeeName:     "Other Supplier",
		Lines: []ledger.V1ChequeLineInput{{
			AccountID: publicID(t, otherExpense), Description: "Other expense",
			AmountCents: 10000, TaxCodeID: otherCode.ID,
		}},
	}); err != nil {
		t.Fatalf("post other company cheque: %v", err)
	}
	otherReturn, err := f.svc.PrepareTaxReturn(f.ctx, f.env.otherActor, f.env.other.Id, ledger.TaxReturnInput{
		TaxAgencyID: otherAgency.ID, PeriodStart: "2026-02-01", PeriodEnd: "2026-02-28",
	})
	if err != nil {
		t.Fatalf("prepare other return: %v", err)
	}
	if otherReturn.InputTaxCents != 500 || otherReturn.NetTaxCents != -500 {
		t.Fatalf("other company return = %+v, want its own input 500", otherReturn)
	}
	isolated := f.prepareReturn(t, f.gst.agency.ID, "2026-02-01", "2026-02-28")
	if isolated.InputTaxCents != 675 {
		t.Fatalf("isolated GST return input = %d, want 675", isolated.InputTaxCents)
	}
}

func TestTaxChequeVoidReversalFollowsPostingDate(t *testing.T) {
	f := newChequeTaxFixture(t)
	chequeID := f.postForeignCheque(t, "2026-01-15", []ledger.V1ChequeLineInput{{
		AccountID: publicID(t, f.expense), Description: "Consulting",
		AmountCents: 10000, TaxCodeID: f.gst.code.ID,
	}})

	original := f.prepareReturn(t, f.gst.agency.ID, "2026-01-01", "2026-01-31")
	if original.InputTaxCents != 675 {
		t.Fatalf("January before void input = %d, want 675", original.InputTaxCents)
	}

	if _, err := f.svc.V1DeleteCheque(f.ctx, f.env.actor, f.env.company.Id, chequeID); err != nil {
		t.Fatalf("void cheque: %v", err)
	}
	// Laravel's JournalPoster::void dates the reversal on the company's current
	// date, so January keeps the original input tax.
	januaryAfterVoid := f.prepareReturn(t, f.gst.agency.ID, "2026-01-01", "2026-01-31")
	if januaryAfterVoid.InputTaxCents != 675 {
		t.Fatalf("January after void input = %d, want 675", januaryAfterVoid.InputTaxCents)
	}

	cheque := f.cheque(t, chequeID)
	originalEntry, err := f.env.app.FindRecordById(ledger.CollectionJournalEntries, cheque.GetString("journal_entry"))
	if err != nil {
		t.Fatalf("load original cheque journal: %v", err)
	}
	reversal, err := f.env.app.FindRecordById(ledger.CollectionJournalEntries, originalEntry.GetString("reversed_by_entry"))
	if err != nil {
		t.Fatalf("load cheque reversal journal: %v", err)
	}
	if reversal.GetString("reverses_entry") != originalEntry.Id {
		t.Fatalf("reversal header = reverses %q, want %q", reversal.GetString("reverses_entry"), originalEntry.Id)
	}
	if reversal.GetString("entry_date") == "2026-01-15" {
		t.Fatalf("cheque reversal dated on the original entry date; want the company's current date")
	}
	// Pin the reversal to a fixed month so the assertions don't depend on the
	// day the test runs, and prove each return uses each entry's own date.
	moveJournalEntryDate(t, f.env, reversal, "2026-03-10")

	januaryAfterMove := f.prepareReturn(t, f.gst.agency.ID, "2026-01-01", "2026-01-31")
	if januaryAfterMove.InputTaxCents != 675 {
		t.Fatalf("January after moving reversal input = %d, want 675", januaryAfterMove.InputTaxCents)
	}
	march := f.prepareReturn(t, f.gst.agency.ID, "2026-03-01", "2026-03-31")
	if march.InputTaxCents != -675 || march.NetTaxCents != 675 {
		t.Fatalf("March reversal return = %+v, want input -675 / net +675", march)
	}
}

func TestTaxChequeLegacySystemTaxExcluded(t *testing.T) {
	f := newChequeTaxFixture(t)
	f.postForeignCheque(t, "2026-02-10", []ledger.V1ChequeLineInput{{
		AccountID: publicID(t, f.expense), Description: "Consulting",
		AmountCents: 10000, TaxCodeID: f.gst.code.ID,
	}})

	// The older SaveCheque/PostCheque writer accepts tax_cents without a tax
	// code and posts that tax to the system tax payable account, not an agency.
	// It therefore cannot be credited to a specific agency return.
	legacy, err := f.svc.SaveCheque(f.ctx, f.env.actor, f.env.company.Id, ledger.ChequeInput{
		BankAccountID: publicID(t, f.cadBank), PayeeName: "Legacy Supplier", ChequeNo: "LEGACY-1",
		ChequeDate: "2026-02-12",
		Lines: []ledger.BankingLineInput{{
			AccountID: publicID(t, f.expense), Description: "Legacy expense",
			AmountCents: 2000, TaxCents: 250,
		}},
	})
	if err != nil {
		t.Fatalf("save legacy cheque: %v", err)
	}
	if _, err := f.svc.PostCheque(f.ctx, f.env.actor, f.env.company.Id, legacy.ID); err != nil {
		t.Fatalf("post legacy cheque: %v", err)
	}
	legacyLines := f.journalLines(t, f.cheque(t, legacy.ID))
	assertJournalAccount(t, legacyLines, f.system.Id, 250, 0)
	assertNoJournalAccount(t, legacyLines, f.gst.liability.Id)

	// A cheque paid straight to the agency payable is a remittance, not an
	// input tax credit. Laravel's shape test excludes it; so must the selector.
	remittanceID, err := f.svc.V1CreateCheque(f.ctx, f.env.actor, f.env.company.Id, ledger.V1ChequeSaveInput{
		Post:          true,
		BankAccountID: publicID(t, f.cadBank),
		ChequeNo:      "REMITTANCE-1",
		ChequeDate:    "2026-02-14",
		PayeeName:     "Tax Agency",
		Lines: []ledger.V1ChequeLineInput{{
			AccountID: publicID(t, f.gst.liability), Description: "GST remittance",
			AmountCents: 4000,
		}},
	})
	if err != nil {
		t.Fatalf("post agency remittance cheque: %v", err)
	}
	remittanceLines := f.journalLines(t, f.cheque(t, remittanceID))
	assertJournalAccount(t, remittanceLines, f.gst.liability.Id, 4000, 0)
	assertJournalAccount(t, remittanceLines, f.cadBank.Id, 0, 4000)

	gstReturn := f.prepareReturn(t, f.gst.agency.ID, "2026-02-01", "2026-02-28")
	if gstReturn.InputTaxCents != 675 {
		t.Fatalf("GST return input = %d, want 675 from the coded cheque only", gstReturn.InputTaxCents)
	}
}

func assertJournalAccount(t *testing.T, lines []*core.Record, accountID string, debit, credit int64) {
	t.Helper()
	var gotDebit, gotCredit int64
	found := false
	for _, line := range lines {
		if line.GetString("account") != accountID {
			continue
		}
		found = true
		gotDebit += line.GetInt64("debit_cents")
		gotCredit += line.GetInt64("credit_cents")
	}
	if !found {
		t.Fatalf("journal has no line for account %s", accountID)
	}
	if gotDebit != debit || gotCredit != credit {
		t.Fatalf("journal account %s = debit %d / credit %d, want debit %d / credit %d", accountID, gotDebit, gotCredit, debit, credit)
	}
}

func assertNoJournalAccount(t *testing.T, lines []*core.Record, accountID string) {
	t.Helper()
	for _, line := range lines {
		if line.GetString("account") == accountID {
			t.Fatalf("journal unexpectedly has a line for account %s", accountID)
		}
	}
}

func moveJournalEntryDate(t *testing.T, env *accountEnv, entry *core.Record, date string) {
	t.Helper()
	entry.Set("entry_date", date)
	env.save(entry, "moved journal entry")
	lines, err := env.app.FindRecordsByFilter(
		ledger.CollectionJournalLines,
		"company = {:company} && journal_entry = {:journal}",
		"",
		0,
		0,
		dbx.Params{"company": entry.GetString("company"), "journal": entry.Id},
	)
	if err != nil {
		t.Fatalf("load moved journal lines: %v", err)
	}
	for _, line := range lines {
		line.Set("entry_date", date)
		env.save(line, "moved journal line")
	}
}

func TestTaxExpenseToAgencyPayableIsRemittance(t *testing.T) {
	f := newChequeTaxFixture(t)
	draft, err := f.svc.SaveExpense(f.ctx, f.env.actor, f.env.company.Id, ledger.ExpenseInput{
		PaymentAccountID: publicID(t, f.cadBank),
		ExpenseDate:      "2026-02-10",
		PayeeName:        "Tax Agency",
		Lines: []ledger.ExpenseLineInput{{
			AccountID: publicID(t, f.gst.liability), AmountCents: 2500,
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.PostExpense(f.ctx, f.env.actor, f.env.company.Id, ledger.PostExpenseInput{ExpenseID: draft.ID}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.VoidExpense(f.ctx, f.env.actor, f.env.company.Id, ledger.VoidExpenseInput{
		ExpenseID: draft.ID, VoidDate: "2026-03-10",
	}); err != nil {
		t.Fatal(err)
	}
	for _, period := range [][2]string{{"2026-02-01", "2026-02-28"}, {"2026-03-01", "2026-03-31"}} {
		report := f.prepareReturn(t, f.gst.agency.ID, period[0], period[1])
		if report.InputTaxCents != 0 {
			t.Fatalf("remittance counted as input tax for %s: %+v", period[0], report)
		}
	}
	for _, tc := range []struct {
		start, end string
		effect     ledger.Cents
	}{{"2026-02-01", "2026-02-28", -2500}, {"2026-03-01", "2026-03-31", 2500}} {
		result, err := f.svc.PreviewTaxFiling(f.ctx, f.env.actor, f.env.company.Id, ledger.FilingInput{
			TaxAgencyID: f.gst.agency.ID, PeriodStart: tc.start, PeriodEnd: tc.end,
		})
		if err != nil {
			t.Fatal(err)
		}
		lines := result.LedgerOnlyLines
		if len(lines) != 1 || lines[0].Bucket != "payment" || lines[0].AmountCents != tc.effect ||
			result.Lines == nil || len(*result.Lines) != 0 {
			t.Fatalf("remittance reconciliation for %s = %+v, return lines = %v", tc.start, lines, result.Lines)
		}
	}
}
