package ledger_test

import (
	"context"
	"errors"
	"testing"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"

	"github.com/compdani/lineledger/internal/ledger"
)

// negativeLineFixture is the shared chart and master data for the negative
// unit-price tests. It mirrors the seeded chart used by
// tests/Feature/Api/V1/CreateInvoiceTest.php: a sales income account, a
// contra-revenue discount account, a system tax payable account and an agency
// payable account.
type negativeLineFixture struct {
	env       *accountEnv
	svc       *ledger.Service
	ar        *core.Record
	ap        *core.Record
	taxPay    *core.Record
	gstPay    *core.Record
	income    *core.Record
	discounts *core.Record
	expense   *core.Record
	customer  ledger.ContactResult
	vendor    ledger.ContactResult
	gst       ledger.TaxCodeResult
}

func newNegativeLineFixture(t *testing.T) *negativeLineFixture {
	t.Helper()
	env := newAccountEnv(t)
	svc := ledger.NewService(env.app, env.access)
	ctx := context.Background()

	ar := env.insertAccount(t, env.company, 9941100, "1100", "Accounts Receivable", "asset", "accounts_receivable", "debit", true)
	ap := env.insertAccount(t, env.company, 9942000, "2000", "Accounts Payable", "liability", "accounts_payable", "credit", true)
	taxPay := env.insertAccount(t, env.company, 9942200, "2200", "System Tax Payable", "liability", "tax_payable", "credit", true)
	gstPay := env.insertAccount(t, env.company, 9942210, "2210", "GST Payable", "liability", "tax_payable", "credit", false)
	income := env.insertAccount(t, env.company, 9944000, "4000", "Sales", "income", "income", "credit", false)
	discounts := env.insertAccount(t, env.company, 9944100, "4100", "Discounts", "income", "income", "credit", false)
	expense := env.insertAccount(t, env.company, 9946000, "6000", "Supplies", "expense", "expense", "debit", false)

	agency, err := svc.SaveTaxAgency(ctx, env.actor, env.company.Id, ledger.TaxAgencyInput{
		Name: "State Revenue", LiabilityAccountID: accountPublicID(gstPay), IsActive: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	gst, err := svc.SaveTaxCode(ctx, env.actor, env.company.Id, ledger.TaxCodeInput{
		TaxAgencyID: agency.ID, Code: "GST", Name: "GST 5%", Rate: "5",
		IsRecoverable: true, IsActive: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	customer, err := svc.SaveContact(ctx, env.actor, env.company.Id, ledger.ContactInput{
		DisplayName: "North Customer", IsCustomer: true, Active: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	vendor, err := svc.SaveContact(ctx, env.actor, env.company.Id, ledger.ContactInput{
		DisplayName: "Paper Mill", IsVendor: true, Active: true,
	})
	if err != nil {
		t.Fatal(err)
	}

	return &negativeLineFixture{
		env: env, svc: svc, ar: ar, ap: ap, taxPay: taxPay, gstPay: gstPay,
		income: income, discounts: discounts, expense: expense,
		customer: customer, vendor: vendor, gst: gst,
	}
}

func journalSidesForAccount(lines []*core.Record, accountID string) (debit, credit int64) {
	for _, line := range lines {
		if line.GetString("account") != accountID {
			continue
		}
		debit += line.GetInt64("debit_cents")
		credit += line.GetInt64("credit_cents")
	}
	return debit, credit
}

func assertJournalSides(t *testing.T, lines []*core.Record, accountID string, wantDebit, wantCredit int64) {
	t.Helper()
	debit, credit := journalSidesForAccount(lines, accountID)
	if debit != wantDebit || credit != wantCredit {
		t.Fatalf("account %s journal sides = %d/%d, want %d/%d", accountID, debit, credit, wantDebit, wantCredit)
	}
}

// TestInvoiceNegativeLinePostsNetAndTaxLegs mirrors
// tests/Feature/Api/V1/CreateInvoiceTest.php "accepts a negative line and posts
// it as a debit to its account" and TaxCalculator::line signed math. The
// discount line lands on a contra-revenue account as a debit, and its tax
// reduces the agency payable instead of being dropped.
func TestInvoiceNegativeLinePostsNetAndTaxLegs(t *testing.T) {
	f := newNegativeLineFixture(t)
	ctx := context.Background()

	invoice, err := f.svc.SaveInvoice(ctx, f.env.actor, f.env.company.Id, ledger.InvoiceInput{
		ContactID: f.customer.ID, InvoiceDate: "2026-09-04",
		Lines: []ledger.DocumentLineInput{
			{AccountID: accountPublicID(f.income), Description: "Simple Cremation", Quantity: "1", UnitPriceCents: 10000, TaxCodeID: f.gst.ID},
			{AccountID: accountPublicID(f.discounts), Description: "Member discount", Quantity: "1", UnitPriceCents: -1500, TaxCodeID: f.gst.ID},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if invoice.SubtotalCents != 8500 || invoice.TaxCents != 425 || invoice.TotalCents != 8925 {
		t.Fatalf("invoice totals = %+v", invoice)
	}
	if len(invoice.Lines) != 2 ||
		invoice.Lines[1].UnitPriceCents != -1500 ||
		invoice.Lines[1].LineSubtotalCents != -1500 ||
		invoice.Lines[1].LineTaxCents != -75 ||
		invoice.Lines[1].LineTotalCents != -1575 {
		t.Fatalf("discount line = %+v", invoice.Lines)
	}

	posted, err := f.svc.PostInvoice(ctx, f.env.actor, f.env.company.Id, invoice.ID)
	if err != nil {
		t.Fatal(err)
	}
	lines := journalLines(t, f.env, journalByPublicID(t, f.env, posted.JournalEntryID).Id)
	debit, credit := journalTotals(lines)
	// The discount line adds its own debit; the entry is balanced at 10425.
	if debit != 10425 || credit != 10425 {
		t.Fatalf("invoice journal totals = %d/%d", debit, credit)
	}
	assertJournalSides(t, lines, f.ar.Id, 8925, 0)
	assertJournalSides(t, lines, f.income.Id, 0, 10000)
	assertJournalSides(t, lines, f.discounts.Id, 1500, 0)
	assertJournalSides(t, lines, f.gstPay.Id, 0, 425)
	assertJournalSides(t, lines, f.taxPay.Id, 0, 0)
}

// TestInvoiceNetCreditRefused mirrors tests/Feature/Api/V1/CreateInvoiceTest.php
// "rejects an invoice whose lines net to a credit" and "... exactly zero".
// InvoiceLineRules checks the pre-tax subtotal before the poster runs.
func TestInvoiceNetCreditRefused(t *testing.T) {
	f := newNegativeLineFixture(t)
	ctx := context.Background()

	for _, tc := range []struct {
		name  string
		lines []ledger.DocumentLineInput
	}{
		{
			name: "credit",
			lines: []ledger.DocumentLineInput{
				{AccountID: accountPublicID(f.income), Quantity: "1", UnitPriceCents: 1000},
				{AccountID: accountPublicID(f.income), Quantity: "1", UnitPriceCents: -1500},
			},
		},
		{
			name: "zero",
			lines: []ledger.DocumentLineInput{
				{AccountID: accountPublicID(f.income), Quantity: "2", UnitPriceCents: 500},
				{AccountID: accountPublicID(f.income), Quantity: "1", UnitPriceCents: -1000},
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := f.svc.SaveInvoice(ctx, f.env.actor, f.env.company.Id, ledger.InvoiceInput{
				ContactID: f.customer.ID, InvoiceDate: "2026-09-04", Lines: tc.lines,
			})
			if !errors.Is(err, ledger.ErrInvoiceTotal) {
				t.Fatalf("error = %v, want ErrInvoiceTotal", err)
			}
			if err.Error() != "The invoice total must be greater than zero. Use a credit memo for a net credit." {
				t.Fatalf("message = %q", err.Error())
			}
		})
	}
}

// TestBillNegativeLinePostsCreditedExpense mirrors
// tests/Feature/Accounting/BillPostingTest.php "posts a vendor bill with
// recoverable tax" and BillPoster::writeExpenseAndControlLines: a negative
// expense line credits its account, and negative recoverable tax credits the
// agency payable (reversing the input tax credit).
func TestBillNegativeLinePostsCreditedExpense(t *testing.T) {
	f := newNegativeLineFixture(t)
	ctx := context.Background()

	bill, err := f.svc.SaveBill(ctx, f.env.actor, f.env.company.Id, ledger.BillInput{
		ContactID: f.vendor.ID, BillDate: "2026-09-05",
		Lines: []ledger.DocumentLineInput{
			{AccountID: accountPublicID(f.expense), Description: "Supplies", Quantity: "1", UnitPriceCents: 10000, TaxCodeID: f.gst.ID},
			{AccountID: accountPublicID(f.expense), Description: "Vendor discount", Quantity: "1", UnitPriceCents: -1500, TaxCodeID: f.gst.ID},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if bill.SubtotalCents != 8500 || bill.TaxCents != 425 || bill.TotalCents != 8925 {
		t.Fatalf("bill totals = %+v", bill)
	}
	posted, err := f.svc.PostBill(ctx, f.env.actor, f.env.company.Id, bill.ID)
	if err != nil {
		t.Fatal(err)
	}
	lines := journalLines(t, f.env, journalByPublicID(t, f.env, posted.JournalEntryID).Id)
	debit, credit := journalTotals(lines)
	if debit != 8925 || credit != 8925 {
		t.Fatalf("bill journal totals = %d/%d", debit, credit)
	}
	assertJournalSides(t, lines, f.expense.Id, 8500, 0)
	assertJournalSides(t, lines, f.gstPay.Id, 425, 0)
	assertJournalSides(t, lines, f.ap.Id, 0, 8925)

	// A discount line whose tax exceeds the positive line's tax makes the net
	// input tax negative, so the agency leg must flip to a credit.
	flipped, err := f.svc.SaveBill(ctx, f.env.actor, f.env.company.Id, ledger.BillInput{
		ContactID: f.vendor.ID, BillDate: "2026-09-06",
		Lines: []ledger.DocumentLineInput{
			{AccountID: accountPublicID(f.expense), Description: "Supplies", Quantity: "1", UnitPriceCents: 2000},
			{AccountID: accountPublicID(f.expense), Description: "Vendor discount", Quantity: "1", UnitPriceCents: -1500, TaxCodeID: f.gst.ID},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if flipped.SubtotalCents != 500 || flipped.TaxCents != -75 || flipped.TotalCents != 425 {
		t.Fatalf("flipped bill totals = %+v", flipped)
	}
	postedFlipped, err := f.svc.PostBill(ctx, f.env.actor, f.env.company.Id, flipped.ID)
	if err != nil {
		t.Fatal(err)
	}
	flippedLines := journalLines(t, f.env, journalByPublicID(t, f.env, postedFlipped.JournalEntryID).Id)
	assertJournalSides(t, flippedLines, f.expense.Id, 500, 0)
	assertJournalSides(t, flippedLines, f.gstPay.Id, 0, 75)
	assertJournalSides(t, flippedLines, f.ap.Id, 0, 425)
}

// TestSalesOrderDiscountLineFulfillsAndPosts mirrors SaveSalesOrder and
// FulfillSalesOrder: the order stores the signed line, and the fulfillment
// invoice posts the same debit to the contra-revenue account as
// tests/Feature/Api/V1/CreateInvoiceTest.php "accepts a negative line and
// posts it as a debit to its account".
func TestSalesOrderDiscountLineFulfillsAndPosts(t *testing.T) {
	f := newNegativeLineFixture(t)
	ctx := context.Background()

	order, err := f.svc.SaveSalesOrder(ctx, f.env.actor, f.env.company.Id, ledger.SalesOrderInput{
		ContactID: f.customer.ID, OrderDate: "2026-09-07",
		Lines: []ledger.SalesOrderLineInput{
			{AccountID: accountPublicID(f.income), Description: "Work", Quantity: "1", UnitPriceCents: 10000},
			{AccountID: accountPublicID(f.discounts), Description: "Discount", Quantity: "1", UnitPriceCents: -1500},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if order.SubtotalCents != 8500 || order.TotalCents != 8500 || len(order.Lines) != 2 || order.Lines[1].UnitPriceCents != -1500 {
		t.Fatalf("sales order = %+v", order)
	}

	invoice, err := f.svc.FulfillSalesOrder(ctx, f.env.actor, f.env.company.Id, order.ID, []ledger.SalesOrderFulfillment{
		{LineID: order.Lines[0].ID, Quantity: "1"},
		{LineID: order.Lines[1].ID, Quantity: "1"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if invoice.TotalCents != 8500 || invoice.Lines[1].UnitPriceCents != -1500 || invoice.Lines[1].LineSubtotalCents != -1500 {
		t.Fatalf("fulfillment invoice = %+v", invoice)
	}
	posted, err := f.svc.PostInvoice(ctx, f.env.actor, f.env.company.Id, invoice.ID)
	if err != nil {
		t.Fatal(err)
	}
	lines := journalLines(t, f.env, journalByPublicID(t, f.env, posted.JournalEntryID).Id)
	assertJournalSides(t, lines, f.ar.Id, 8500, 0)
	assertJournalSides(t, lines, f.income.Id, 0, 10000)
	assertJournalSides(t, lines, f.discounts.Id, 1500, 0)
}

// TestForeignInvoiceDiscountLine mirrors InvoicePoster::writeArAndRevenueLines
// with a foreign currency: both signed legs convert at the locked rate and keep
// their foreign memo.
func TestForeignInvoiceDiscountLine(t *testing.T) {
	f := newBillFXTestFixture(t, true)
	ctx := context.Background()
	company, svc := f.company.Id, f.svc

	customer := f.createContact("USD Customer", false, false, "USD")
	customer.Set("is_customer", true)
	f.env.save(customer, "foreign customer")

	if _, err := ledger.UpsertExchangeRate(f.env.app, ledger.ExchangeRateWriteInput{
		CompanyID: company, BaseCode: "USD", QuoteCode: "CAD", Rate: "1.5",
		RateDate: "2026-04-01", Source: ledger.ExchangeRateSourceManual,
	}); err != nil {
		t.Fatal(err)
	}

	invoice, err := svc.SaveInvoice(ctx, f.env.actor, company, ledger.InvoiceInput{
		ContactID: customer.GetInt64("public_id"), InvoiceDate: "2026-04-01",
		Lines: []ledger.DocumentLineInput{
			{AccountID: 7106, Description: "Work", Quantity: "1", UnitPriceCents: 10000},
			{AccountID: 7107, Description: "Discount", Quantity: "1", UnitPriceCents: -1500},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	posted, err := svc.PostInvoice(ctx, f.env.actor, company, invoice.ID)
	if err != nil {
		t.Fatal(err)
	}
	if posted.FXRate != "1.5" || posted.HomeTotalCents != 12750 || posted.TotalCents != 8500 {
		t.Fatalf("posted FX invoice = %+v", posted)
	}
	if net := f.postedAccountNet(mustAccountRecordID(t, f.env.app, f.company.Id, f.usdCurrency.ARAccountID), false); net != 12750 {
		t.Fatalf("AR home net = %d, want 12750", net)
	}
	if net := f.postedAccountNet(mustAccountRecordID(t, f.env.app, f.company.Id, f.usdCurrency.ARAccountID), true); net != 8500 {
		t.Fatalf("AR foreign net = %d, want 8500", net)
	}
	if net := f.postedAccountNet(mustAccountRecordID(t, f.env.app, f.company.Id, 7106), false); net != -15000 {
		t.Fatalf("income home net = %d, want -15000", net)
	}
	if net := f.postedAccountNet(mustAccountRecordID(t, f.env.app, f.company.Id, 7106), true); net != -10000 {
		t.Fatalf("income foreign net = %d, want -10000", net)
	}
	if net := f.postedAccountNet(mustAccountRecordID(t, f.env.app, f.company.Id, 7107), false); net != 2250 {
		t.Fatalf("discount home net = %d, want 2250", net)
	}
	if net := f.postedAccountNet(mustAccountRecordID(t, f.env.app, f.company.Id, 7107), true); net != 1500 {
		t.Fatalf("discount foreign net = %d, want 1500", net)
	}
}

func mustAccountRecordID(t *testing.T, app core.App, companyID string, publicID int64) string {
	t.Helper()
	rec, err := app.FindFirstRecordByFilter(
		ledger.CollectionAccounts,
		"company = {:company} && public_id = {:id}",
		dbx.Params{"company": companyID, "id": publicID},
	)
	if err != nil {
		t.Fatalf("account %d: %v", publicID, err)
	}
	return rec.Id
}

// TestForeignBillNegativeLine mirrors BillPoster::writeExpenseAndControlLines
// with a foreign currency: the negative expense leg converts to a credit and
// keeps its foreign memo side.
func TestForeignBillNegativeLine(t *testing.T) {
	f := newBillFXTestFixture(t, true)
	ctx := context.Background()
	company := f.company.Id

	if _, err := ledger.UpsertExchangeRate(f.env.app, ledger.ExchangeRateWriteInput{
		CompanyID: company, BaseCode: "USD", QuoteCode: "CAD", Rate: "1.5",
		RateDate: "2026-04-01", Source: ledger.ExchangeRateSourceManual,
	}); err != nil {
		t.Fatal(err)
	}
	bill, err := f.svc.SaveBill(ctx, f.env.actor, company, ledger.BillInput{
		ContactID: f.vendorUSD.GetInt64("public_id"), BillDate: "2026-04-01",
		CurrencyCode: "USD",
		Lines: []ledger.DocumentLineInput{
			{AccountID: 7106, Description: "Supplies", Quantity: "1", UnitPriceCents: 10000},
			{AccountID: 7107, Description: "Vendor discount", Quantity: "1", UnitPriceCents: -1500},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	posted, err := f.svc.PostBill(ctx, f.env.actor, company, bill.ID)
	if err != nil {
		t.Fatal(err)
	}
	if posted.FXRate != "1.5" || posted.HomeTotalCents == nil || *posted.HomeTotalCents != 12750 || posted.TotalCents != 8500 {
		t.Fatalf("posted FX bill = %+v", posted)
	}
	if net := f.postedAccountNet(f.usdAPAccount.Id, false); net != -12750 {
		t.Fatalf("AP home net = %d, want -12750", net)
	}
	if net := f.postedAccountNet(f.usdAPAccount.Id, true); net != -8500 {
		t.Fatalf("AP foreign net = %d, want -8500", net)
	}
	if net := f.postedAccountNet(mustAccountRecordID(t, f.env.app, company, 7106), false); net != 15000 {
		t.Fatalf("expense home net = %d, want 15000", net)
	}
	if net := f.postedAccountNet(mustAccountRecordID(t, f.env.app, company, 7106), true); net != 10000 {
		t.Fatalf("expense foreign net = %d, want 10000", net)
	}
	if net := f.postedAccountNet(mustAccountRecordID(t, f.env.app, company, 7107), false); net != -2250 {
		t.Fatalf("discount home net = %d, want -2250", net)
	}
	if net := f.postedAccountNet(mustAccountRecordID(t, f.env.app, company, 7107), true); net != -1500 {
		t.Fatalf("discount foreign net = %d, want -1500", net)
	}
}

// TestMixedSignLineTaxRoundingBoundary covers tests/Feature/Accounting/
// TaxCalculatorTest.php "rounds tax half-up on odd cents" on both signs plus
// TaxCalculator::line truncation toward zero: -999 × 5% is -49.95 and rounds
// to -50.00, while -333 × 0.3333 truncates to -110.
func TestMixedSignLineTaxRoundingBoundary(t *testing.T) {
	f := newNegativeLineFixture(t)
	ctx := context.Background()

	invoice, err := f.svc.SaveInvoice(ctx, f.env.actor, f.env.company.Id, ledger.InvoiceInput{
		ContactID: f.customer.ID, InvoiceDate: "2026-09-08",
		Lines: []ledger.DocumentLineInput{
			{AccountID: accountPublicID(f.income), Description: "Positive", Quantity: "1", UnitPriceCents: 1200, TaxCodeID: f.gst.ID},
			{AccountID: accountPublicID(f.discounts), Description: "Negative boundary", Quantity: "1", UnitPriceCents: -999, TaxCodeID: f.gst.ID},
			{AccountID: accountPublicID(f.discounts), Description: "Truncating", Quantity: "0.3333", UnitPriceCents: -333},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if invoice.SubtotalCents != 91 || invoice.TaxCents != 10 || invoice.TotalCents != 101 {
		t.Fatalf("mixed-sign totals = %+v", invoice)
	}
	if invoice.Lines[0].LineTaxCents != 60 || invoice.Lines[1].LineTaxCents != -50 || invoice.Lines[2].LineSubtotalCents != -110 {
		t.Fatalf("mixed-sign lines = %+v", invoice.Lines)
	}

	posted, err := f.svc.PostInvoice(ctx, f.env.actor, f.env.company.Id, invoice.ID)
	if err != nil {
		t.Fatal(err)
	}
	lines := journalLines(t, f.env, journalByPublicID(t, f.env, posted.JournalEntryID).Id)
	assertJournalSides(t, lines, f.ar.Id, 101, 0)
	assertJournalSides(t, lines, f.income.Id, 0, 1200)
	assertJournalSides(t, lines, f.discounts.Id, 1109, 0)
	assertJournalSides(t, lines, f.gstPay.Id, 0, 10)
}
