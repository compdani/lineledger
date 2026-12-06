package ledger_test

import (
	"context"
	"errors"
	"testing"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/compdani/lineledger/internal/ledger"
)

func TestForeignReceivablesLockRatesAndReverseRealizedFX(t *testing.T) {
	f := newBillFXTestFixture(t, true)
	ctx := context.Background()
	actor, company, svc := f.env.actor, f.company.Id, f.svc
	customer := f.createContact("USD Customer", false, false, "USD")
	customer.Set("is_customer", true)
	f.env.save(customer, "foreign customer")
	customerID := customer.GetInt64("public_id")
	account := func(publicID int64) string {
		t.Helper()
		rec, err := f.env.app.FindFirstRecordByFilter(ledger.CollectionAccounts,
			"company = {:company} && public_id = {:id}", dbx.Params{"company": company, "id": publicID})
		if err != nil {
			t.Fatal(err)
		}
		return rec.Id
	}
	arID := account(f.usdCurrency.ARAccountID)
	book, err := f.env.app.FindRecordById("companies", company)
	if err != nil {
		t.Fatal(err)
	}
	gainLoss := book.GetString("exchange_gain_loss_account")
	seed := func(date, rate string) {
		t.Helper()
		_, err := ledger.UpsertExchangeRate(f.env.app, ledger.ExchangeRateWriteInput{
			CompanyID: company, BaseCode: "USD", QuoteCode: "CAD", Rate: rate,
			RateDate: ledger.DateOnly(date), Source: ledger.ExchangeRateSourceManual,
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	lines := []ledger.DocumentLineInput{
		{AccountID: 7106, Quantity: "1", UnitPriceCents: 1},
		{AccountID: 7107, Quantity: "1", UnitPriceCents: 501},
	}
	input := ledger.InvoiceInput{ContactID: customerID, InvoiceDate: "2026-04-01", Lines: lines}
	invoice, err := svc.SaveInvoice(ctx, actor, company, input)
	if err != nil || invoice.CurrencyCode != "USD" || invoice.FXRate != "" {
		t.Fatalf("invoice draft = %+v, %v", invoice, err)
	}
	if _, err := svc.PostInvoice(ctx, actor, company, invoice.ID); !errors.Is(err, ledger.ErrMissingExchangeRate) {
		t.Fatalf("posting before rate: %v", err)
	}
	if balance := f.postedAccountNet(arID, false); balance != 0 {
		t.Fatalf("failed post left AR balance %d", balance)
	}
	seed("2026-04-01", "1.5")
	invoice, err = svc.PostInvoice(ctx, actor, company, invoice.ID)
	if err != nil || invoice.FXRate != "1.5" || invoice.HomeTotalCents != 753 {
		t.Fatalf("posted invoice = %+v, error=%v", invoice, err)
	}
	seed("2026-04-01", "1.7")
	input.ID = invoice.ID
	edit, err := svc.SaveInvoice(ctx, actor, company, input)
	if err != nil || edit.FXRate != "1.5" || edit.JournalEntryID != invoice.JournalEntryID {
		t.Fatalf("invoice repost = %+v, error=%v", edit, err)
	}
	if got := f.postedAccountNet(account(7106), false); got != -2 {
		t.Fatalf("first income leg = %d, want -2", got)
	}
	if got := f.postedAccountNet(account(7107), false); got != -751 {
		t.Fatalf("second income leg with rounding adjustment = %d, want -751", got)
	}

	seed("2026-04-15", "1.6")
	receipt, err := svc.SaveCustomerReceipt(ctx, actor, company, ledger.CustomerReceiptInput{
		ContactID: customerID, ReceiptDate: "2026-04-15", Memo: "Customer April",
		DepositToAccountID: f.bankUSD.GetInt64("public_id"), AmountCents: 200,
		Applications: []ledger.ReceiptApplicationInput{{InvoiceID: invoice.ID, AmountCents: 200}},
	})
	if err != nil {
		t.Fatal(err)
	}
	receipt, err = svc.PostCustomerReceipt(ctx, actor, company, receipt.ID)
	if err != nil || receipt.HomeAmountCents != 320 || receipt.FXRate != "1.6" {
		t.Fatalf("posted receipt = %+v, error=%v", receipt, err)
	}
	if got := f.postedAccountNet(gainLoss, false); got != -20 {
		t.Fatalf("realized exchange gain = %d, want -20", got)
	}
	if got := f.postedAccountNet(arID, false); got != 453 {
		t.Fatalf("open AR = %d, want 453", got)
	}
	if got := f.postedAccountNet(f.bankUSD.Id, true); got != 200 {
		t.Fatalf("USD bank movement = %d, want 200", got)
	}
	receiptEntry, err := f.env.app.FindFirstRecordByFilter(ledger.CollectionJournalEntries,
		"company = {:company} && public_id = {:public}",
		dbx.Params{"company": company, "public": receipt.JournalEntryID})
	if err != nil {
		t.Fatal(err)
	}
	receiptLines, err := f.env.app.FindRecordsByFilter(ledger.CollectionJournalLines,
		"company = {:company} && journal_entry = {:entry} && account = {:account}",
		"line_order,public_id", 0, 0,
		dbx.Params{"company": company, "entry": receiptEntry.Id, "account": f.bankUSD.Id})
	if err != nil || len(receiptLines) != 1 || receiptLines[0].GetString("memo") != "Deposit: Customer April" {
		t.Fatalf("customer receipt bank memo = %+v, err=%v", receiptLines, err)
	}
	aging, err := svc.AgingReport(ctx, actor, company, "2026-04-20", ledger.AgingReceivable)
	if err != nil || aging.Totals.Total != 453 {
		t.Fatalf("AR aging = %+v, error=%v", aging, err)
	}
	if _, err := svc.VoidCustomerReceipt(ctx, actor, company, receipt.ID); err != nil {
		t.Fatal(err)
	}
	if home, foreign, realized := f.postedAccountNet(arID, false), f.postedAccountNet(arID, true), f.postedAccountNet(gainLoss, false); home != 753 || foreign != 502 || realized != 0 {
		t.Fatalf("after void AR home=%d foreign=%d gain/loss=%d", home, foreign, realized)
	}

	memo, err := svc.SaveCreditMemo(ctx, actor, company, ledger.CreditMemoInput{
		ContactID: customerID, CreditMemoDate: "2026-04-15",
		Lines: []ledger.DocumentLineInput{{AccountID: 7106, Quantity: "1", UnitPriceCents: 501}},
	})
	if err != nil {
		t.Fatal(err)
	}
	memo, err = svc.PostCreditMemo(ctx, actor, company, memo.ID)
	if err != nil || memo.HomeTotalCents != 802 || memo.FXRate != "1.6" {
		t.Fatalf("posted credit memo = %+v, error=%v", memo, err)
	}
	seed("2026-04-21", "1.8")
	refund, err := svc.RefundCustomerCredit(ctx, actor, company, ledger.CustomerRefundInput{
		CreditMemoID: memo.ID, Method: "card", AmountCents: 100, RefundDate: "2026-04-21",
		DepositToAccountID: f.bankUSD.GetInt64("public_id"),
	})
	if err != nil || refund.Receipt.CurrencyCode != "USD" || refund.Receipt.HomeAmountCents != -180 {
		t.Fatalf("foreign refund = %+v, error=%v", refund, err)
	}
	refundEntry, err := f.env.app.FindFirstRecordByFilter(ledger.CollectionJournalEntries,
		"company = {:company} && public_id = {:public}",
		dbx.Params{"company": company, "public": refund.Receipt.JournalEntryID})
	if err != nil {
		t.Fatal(err)
	}
	refundLines, err := f.env.app.FindRecordsByFilter(ledger.CollectionJournalLines,
		"company = {:company} && journal_entry = {:entry} && account = {:account}",
		"line_order,public_id", 0, 0,
		dbx.Params{"company": company, "entry": refundEntry.Id, "account": f.bankUSD.Id})
	if err != nil || len(refundLines) != 1 ||
		refundLines[0].GetString("memo") != "Refund: Refund of credit memo "+memo.CreditMemoNo {
		t.Fatalf("refund receipt bank memo = %+v, err=%v", refundLines, err)
	}
	if got := f.postedAccountNet(gainLoss, false); got != 20 {
		t.Fatalf("refund exchange loss = %d, want 20", got)
	}
	if _, err := svc.VoidCustomerReceipt(ctx, actor, company, refund.Receipt.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.VoidCreditMemo(ctx, actor, company, memo.ID); err != nil {
		t.Fatal(err)
	}
	f.assertIntegrityAndAudit()
}

func TestThirdCurrencyFundingAndForeignReimbursement(t *testing.T) {
	f := newBillFXTestFixture(t, true)
	ctx := context.Background()
	if _, err := f.svc.EnableCompanyCurrency(ctx, f.env.actor, f.company.Id, "EUR"); err != nil {
		t.Fatal(err)
	}
	f.expenseEUR.Set("subtype", "bank")
	f.env.save(f.expenseEUR, "EUR bank")
	for currency, rate := range map[string]string{"EUR": "1.5", "USD": "1.4"} {
		if _, err := ledger.UpsertExchangeRate(f.env.app, ledger.ExchangeRateWriteInput{
			CompanyID: f.company.Id, BaseCode: currency, QuoteCode: "CAD", Rate: rate,
			RateDate: "2026-05-01", Source: ledger.ExchangeRateSourceManual,
		}); err != nil {
			t.Fatal(err)
		}
	}
	employeeID := f.employee.GetInt64("public_id")
	bill, err := f.svc.SaveBill(ctx, f.env.actor, f.company.Id, ledger.BillInput{
		ContactID: employeeID, BillType: "employee_reimbursement", BillDate: "2026-05-01",
		CurrencyCode: "USD", FXRate: "1.3",
		Lines: []ledger.DocumentLineInput{{AccountID: 7106, Quantity: "1", UnitPriceCents: 10000}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.PostBill(ctx, f.env.actor, f.company.Id, bill.ID); err != nil {
		t.Fatal(err)
	}
	if got := f.postedAccountNet(f.reimbPayable.Id, false); got != -13000 {
		t.Fatalf("reimbursement liability = %d, want -13000", got)
	}
	payment, err := f.svc.SaveBillPayment(ctx, f.env.actor, f.company.Id, ledger.BillPaymentInput{
		ContactID: employeeID, PaymentType: "employee_reimbursement", PaymentDate: "2026-05-15",
		CurrencyCode: "USD", AmountCents: 10000, PaidFromAccountID: f.expenseEUR.GetInt64("public_id"),
		FundingAmountCents: 9500, Applications: []ledger.BillPaymentApplicationInput{{BillID: bill.ID, AmountCents: 10000}},
	})
	if err != nil {
		t.Fatal(err)
	}
	payment, err = f.svc.PostBillPayment(ctx, f.env.actor, f.company.Id, payment.ID)
	if err != nil || payment.HomeAmountCents == nil || *payment.HomeAmountCents != 14250 ||
		payment.FundingCurrencyCode != "EUR" || payment.FundingFXRate != "1.5" {
		t.Fatalf("third-currency payment = %+v, err=%v", payment, err)
	}
	if got := f.postedAccountNet(f.reimbPayable.Id, false); got != 0 {
		t.Fatalf("settled reimbursement liability = %d, want 0", got)
	}
	if got := f.postedAccountNet(f.expenseEUR.Id, true); got != -9500 {
		t.Fatalf("EUR bank movement = %d, want -9500", got)
	}
	company, err := f.env.app.FindRecordById("companies", f.company.Id)
	if err != nil {
		t.Fatal(err)
	}
	gainLoss := company.GetString("exchange_gain_loss_account")
	if got := f.postedAccountNet(gainLoss, false); got != 1250 {
		t.Fatalf("realized FX loss = %d, want 1250", got)
	}
	if _, err := f.svc.VoidBillPayment(ctx, f.env.actor, f.company.Id, payment.ID); err != nil {
		t.Fatal(err)
	}
	if home, foreign := f.postedAccountNet(f.expenseEUR.Id, false), f.postedAccountNet(f.expenseEUR.Id, true); home != 0 || foreign != 0 {
		t.Fatalf("EUR bank after void: home %d EUR %d", home, foreign)
	}
	f.assertIntegrityAndAudit()
}

func TestForeignTransferAndPeriodEndRevaluation(t *testing.T) {
	f := newBillFXTestFixture(t, true)
	ctx := context.Background()
	actor, company, svc := f.env.actor, f.company.Id, f.svc
	transfer, err := svc.SaveTransfer(ctx, actor, company, ledger.TransferInput{
		FromAccountID: f.bankCAD.GetInt64("public_id"), ToAccountID: f.bankUSD.GetInt64("public_id"),
		TransferDate: "2026-05-15", FromAmountCents: 13500, ToAmountCents: 10000,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.PostTransfer(ctx, actor, company, transfer.ID); !errors.Is(err, ledger.ErrMissingExchangeRate) {
		t.Fatalf("missing transfer rate error = %v", err)
	}
	if _, err := ledger.UpsertExchangeRate(f.env.app, ledger.ExchangeRateWriteInput{
		CompanyID: company, BaseCode: "USD", QuoteCode: "CAD", Rate: "1.4",
		RateDate: "2026-05-15", Source: ledger.ExchangeRateSourceManual,
	}); err != nil {
		t.Fatal(err)
	}
	transfer, err = svc.PostTransfer(ctx, actor, company, transfer.ID)
	if err != nil || transfer.HomeAmountCents != 13500 {
		t.Fatalf("posted transfer = %+v, err=%v", transfer, err)
	}
	owner, err := f.env.app.FindRecordById("companies", company)
	if err != nil {
		t.Fatal(err)
	}
	gainLoss := owner.GetString("exchange_gain_loss_account")
	if got := f.postedAccountNet(gainLoss, false); got != -500 {
		t.Fatalf("transfer gain = %d, want -500", got)
	}

	result, err := svc.RevalueCurrency(ctx, actor, company, "2026-05-31", map[string]string{"USD": "1.5"})
	if err != nil || result == nil || result.RateSnapshot["USD"] != "1.5" {
		t.Fatalf("revaluation = %+v, err=%v", result, err)
	}
	if _, err := svc.RevalueCurrency(ctx, actor, company, "2026-05-31", nil); !errors.Is(err, ledger.ErrDocumentConflict) {
		t.Fatalf("duplicate revaluation error = %v", err)
	}
	balanceOn := func(date string) (home, foreign int64) {
		t.Helper()
		var row struct {
			Home    int64 `db:"home_cents"`
			Foreign int64 `db:"foreign_cents"`
		}
		err := f.env.app.DB().NewQuery(`SELECT SUM(debit_cents - credit_cents) AS home_cents,
			SUM(foreign_debit_cents - foreign_credit_cents) AS foreign_cents
			FROM journal_lines WHERE company = {:company} AND account = {:account} AND is_posted = 1 AND entry_date <= {:date}`).
			Bind(dbx.Params{"company": company, "account": f.bankUSD.Id, "date": date}).One(&row)
		if err != nil {
			t.Fatal(err)
		}
		return row.Home, row.Foreign
	}
	if home, foreign := balanceOn("2026-05-31"); home != 15000 || foreign != 10000 {
		t.Fatalf("closing balance home=%d USD=%d", home, foreign)
	}
	if home, foreign := balanceOn("2026-06-01"); home != 14000 || foreign != 10000 {
		t.Fatalf("opening balance home=%d USD=%d", home, foreign)
	}
	if _, err := svc.VoidTransfer(ctx, actor, company, transfer.ID); err != nil {
		t.Fatal(err)
	}
	if got := f.postedAccountNet(gainLoss, false); got != 0 {
		t.Fatalf("transfer gain after void = %d", got)
	}
	f.assertIntegrityAndAudit()
}
