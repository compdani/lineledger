package ledger_test

import (
	"context"
	"testing"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"

	"github.com/compdani/lineledger/internal/ledger"
)

func insertDimensionReference(t *testing.T, app core.App, companyID, collection, name string, publicID int64) int64 {
	t.Helper()
	col, err := app.FindCollectionByNameOrId(collection)
	if err != nil {
		t.Fatal(err)
	}
	rec := core.NewRecord(col)
	rec.Set("public_id", publicID)
	rec.Set("company", companyID)
	rec.Set("name", name)
	rec.Set("is_active", true)
	if collection == "funds" {
		rec.Set("fund_type", "general")
	}
	if err := app.Save(rec); err != nil {
		t.Fatalf("save %s: %v", collection, err)
	}
	return publicID
}

// TestInvoiceAndBillLineDiscountsAndDimensions mirrors
// tests/Feature/Accounting/TaxCalculatorTest.php, DimensionTaggingTest.php and
// the invoice/bill line-discount posting tests: gross truncates toward zero,
// the discount is taken off the marked-up base before tax, and the income or
// expense journal leg keeps the class and location.
func TestInvoiceAndBillLineDiscountsAndDimensions(t *testing.T) {
	env := newAccountEnv(t)
	svc := ledger.NewService(env.app, env.access)
	ctx := context.Background()

	env.insertAccount(t, env.company, 9821100, "1100", "Accounts Receivable", "asset", "accounts_receivable", "debit", true)
	env.insertAccount(t, env.company, 9822100, "2100", "Accounts Payable", "liability", "accounts_payable", "credit", true)
	income := env.insertAccount(t, env.company, 9824000, "4000", "Sales", "income", "income", "credit", false)
	expense := env.insertAccount(t, env.company, 9825000, "5000", "Supplies", "expense", "expense", "debit", false)

	class := insertDimensionReference(t, env.app, env.company.Id, "classifications", "East Region", 9829001)
	west := insertDimensionReference(t, env.app, env.company.Id, "classifications", "West Region", 9829002)
	location := insertDimensionReference(t, env.app, env.company.Id, "locations", "Chapel A", 9829011)

	customer, err := svc.SaveContact(ctx, env.actor, env.company.Id, ledger.ContactInput{DisplayName: "Dimension Co", IsCustomer: true, Active: true})
	if err != nil {
		t.Fatal(err)
	}
	vendor, err := svc.SaveContact(ctx, env.actor, env.company.Id, ledger.ContactInput{DisplayName: "Supplies Co", IsVendor: true, Active: true})
	if err != nil {
		t.Fatal(err)
	}

	invoice, err := svc.SaveInvoice(ctx, env.actor, env.company.Id, ledger.InvoiceInput{
		ContactID: customer.ID, InvoiceDate: "2026-05-01",
		Lines: []ledger.DocumentLineInput{
			{AccountID: accountPublicID(income), Description: "Discounted", Quantity: "2", UnitPriceCents: 10000, LineDiscountPct: "10", ClassID: class, LocationID: location},
			{AccountID: accountPublicID(income), Description: "Marked up", Quantity: "1", UnitPriceCents: 5000, LineMarkupPct: "10", ClassID: west},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	// 20,000 less 10% = 18,000; 5,000 plus 10% = 5,500.
	if invoice.SubtotalCents != 23500 || invoice.TotalCents != 23500 {
		t.Fatalf("invoice totals = %+v", invoice)
	}
	if invoice.Lines[0].LineDiscountCents != 2000 || invoice.Lines[0].LineDiscountPct != "10" ||
		invoice.Lines[0].ClassID != class || invoice.Lines[0].LocationID != location {
		t.Fatalf("discounted line = %+v", invoice.Lines[0])
	}
	if invoice.Lines[1].LineMarkupCents != 500 || invoice.Lines[1].LineMarkupPct != "10" || invoice.Lines[1].ClassID != west {
		t.Fatalf("marked-up line = %+v", invoice.Lines[1])
	}

	posted, err := svc.PostInvoice(ctx, env.actor, env.company.Id, invoice.ID)
	if err != nil {
		t.Fatal(err)
	}
	entry, err := env.app.FindFirstRecordByFilter(ledger.CollectionJournalEntries,
		"company = {:company} && public_id = {:public}",
		dbx.Params{"company": env.company.Id, "public": posted.JournalEntryID})
	if err != nil {
		t.Fatal(err)
	}
	lines, err := env.app.FindRecordsByFilter(ledger.CollectionJournalLines,
		"company = {:company} && journal_entry = {:entry}",
		"line_order,public_id", 0, 0,
		dbx.Params{"company": env.company.Id, "entry": entry.Id})
	if err != nil {
		t.Fatal(err)
	}
	var revenue []*core.Record
	for _, line := range lines {
		if line.GetString("account") == incomeRecordID(t, env.app, accountPublicID(income)) {
			revenue = append(revenue, line)
		}
	}
	if len(revenue) != 2 {
		t.Fatalf("revenue journal lines = %d, want 2", len(revenue))
	}
	if revenue[0].GetInt64("credit_cents") != 18000 || revenue[0].GetString("class") != classRecordID(t, env.app, class) {
		t.Fatalf("first revenue line = %+v", revenue[0])
	}
	if revenue[1].GetInt64("credit_cents") != 5500 || revenue[1].GetString("class") != classRecordID(t, env.app, west) {
		t.Fatalf("second revenue line = %+v", revenue[1])
	}

	// Editing a posted invoice reposts the same journal with the new net lines,
	// then voiding it reverses those discounted legs.
	updated, err := svc.SaveInvoice(ctx, env.actor, env.company.Id, ledger.InvoiceInput{
		ID: invoice.ID, ContactID: customer.ID, InvoiceDate: "2026-05-01",
		Lines: []ledger.DocumentLineInput{
			{AccountID: accountPublicID(income), Description: "Discounted", Quantity: "2", UnitPriceCents: 10000, LineDiscountPct: "20", ClassID: class, LocationID: location},
			{AccountID: accountPublicID(income), Description: "Marked up", Quantity: "1", UnitPriceCents: 5000, LineMarkupPct: "10", ClassID: west},
		},
	})
	if err != nil {
		t.Fatalf("repost discounted invoice: %v", err)
	}
	if updated.SubtotalCents != 21500 {
		t.Fatalf("reposted invoice subtotal = %d, want 21500", updated.SubtotalCents)
	}
	repostedLines, err := env.app.FindRecordsByFilter(ledger.CollectionJournalLines,
		"company = {:company} && journal_entry = {:entry}",
		"line_order,public_id", 0, 0,
		dbx.Params{"company": env.company.Id, "entry": entry.Id})
	if err != nil {
		t.Fatal(err)
	}
	var repostedRevenue []int64
	for _, line := range repostedLines {
		if line.GetString("account") == incomeRecordID(t, env.app, accountPublicID(income)) {
			repostedRevenue = append(repostedRevenue, line.GetInt64("credit_cents"))
		}
	}
	if len(repostedRevenue) != 2 || repostedRevenue[0] != 16000 || repostedRevenue[1] != 5500 {
		t.Fatalf("reposted revenue = %v, want [16000 5500]", repostedRevenue)
	}
	if voided, err := svc.VoidInvoice(ctx, env.actor, env.company.Id, invoice.ID); err != nil || voided.Status != "voided" {
		t.Fatalf("void discounted invoice = %+v err=%v", voided, err)
	}

	bill, err := svc.SaveBill(ctx, env.actor, env.company.Id, ledger.BillInput{
		ContactID: vendor.ID, BillDate: "2026-05-02",
		Lines: []ledger.DocumentLineInput{{
			AccountID: accountPublicID(expense), Description: "Supplies", Quantity: "1",
			UnitPriceCents: 10000, LineDiscountPct: "10", ClassID: class, LocationID: location,
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if bill.SubtotalCents != 9000 || bill.TotalCents != 9000 {
		t.Fatalf("bill totals = %+v", bill)
	}
	postedBill, err := svc.PostBill(ctx, env.actor, env.company.Id, bill.ID)
	if err != nil {
		t.Fatal(err)
	}
	billEntry, err := env.app.FindFirstRecordByFilter(ledger.CollectionJournalEntries,
		"company = {:company} && public_id = {:public}",
		dbx.Params{"company": env.company.Id, "public": postedBill.JournalEntryID})
	if err != nil {
		t.Fatal(err)
	}
	billLines, err := env.app.FindRecordsByFilter(ledger.CollectionJournalLines,
		"company = {:company} && journal_entry = {:entry}",
		"line_order,public_id", 0, 0,
		dbx.Params{"company": env.company.Id, "entry": billEntry.Id})
	if err != nil {
		t.Fatal(err)
	}
	foundExpense := false
	for _, line := range billLines {
		if line.GetString("account") == expenseRecordID(t, env.app, accountPublicID(expense)) {
			foundExpense = true
			if line.GetInt64("debit_cents") != 9000 || line.GetString("class") != classRecordID(t, env.app, class) ||
				line.GetString("location") != locationRecordID(t, env.app, location) {
				t.Fatalf("bill expense line = %+v", line)
			}
		}
	}
	if !foundExpense {
		t.Fatal("bill posting has no expense leg")
	}

	deposit := env.insertAccount(t, env.company, 9821200, "1200", "Checking", "asset", "bank", "debit", false)
	receipt, err := svc.SaveSalesReceipt(ctx, env.actor, env.company.Id, ledger.SalesReceiptInput{
		ContactID: customer.ID, ReceiptDate: "2026-05-03", DepositToAccountID: accountPublicID(deposit),
		Memo: "Front counter",
		Lines: []ledger.SalesReceiptLineInput{{
			DocumentLineInput: ledger.DocumentLineInput{
				AccountID: accountPublicID(income), Description: "Discounted sale", Quantity: "2",
				UnitPriceCents: 10000, LineDiscountPct: "10", ClassID: class,
			},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if receipt.SubtotalCents != 18000 || receipt.TotalCents != 18000 || receipt.Lines[0].LineDiscountCents != 2000 {
		t.Fatalf("discounted sales receipt = %+v", receipt)
	}
	postedReceipt, err := svc.PostSalesReceipt(ctx, env.actor, env.company.Id, receipt.ID)
	if err != nil {
		t.Fatal(err)
	}
	receiptEntry, err := env.app.FindFirstRecordByFilter(ledger.CollectionJournalEntries,
		"company = {:company} && public_id = {:public}",
		dbx.Params{"company": env.company.Id, "public": postedReceipt.JournalEntryID})
	if err != nil {
		t.Fatal(err)
	}
	receiptLines, err := env.app.FindRecordsByFilter(ledger.CollectionJournalLines,
		"company = {:company} && journal_entry = {:entry} && account = {:account}",
		"line_order,public_id", 0, 0,
		dbx.Params{"company": env.company.Id, "entry": receiptEntry.Id, "account": deposit.Id})
	if err != nil || len(receiptLines) != 1 || receiptLines[0].GetString("memo") != "Deposit: Front counter" {
		t.Fatalf("sales receipt bank memo = %+v, err=%v", receiptLines, err)
	}

	memo, err := svc.SaveCreditMemo(ctx, env.actor, env.company.Id, ledger.CreditMemoInput{
		ContactID: customer.ID, CreditMemoDate: "2026-05-04",
		Lines: []ledger.DocumentLineInput{{
			AccountID: accountPublicID(income), Description: "Discounted credit", Quantity: "1",
			UnitPriceCents: 10000, LineDiscountPct: "10", ClassID: class,
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if memo.SubtotalCents != 9000 || memo.TotalCents != 9000 || memo.Lines[0].LineDiscountCents != 1000 {
		t.Fatalf("discounted credit memo = %+v", memo)
	}
	postedMemo, err := svc.PostCreditMemo(ctx, env.actor, env.company.Id, memo.ID)
	if err != nil {
		t.Fatal(err)
	}
	memoEntry, err := env.app.FindFirstRecordByFilter(ledger.CollectionJournalEntries,
		"company = {:company} && public_id = {:public}",
		dbx.Params{"company": env.company.Id, "public": postedMemo.JournalEntryID})
	if err != nil {
		t.Fatal(err)
	}
	memoLines, err := env.app.FindRecordsByFilter(ledger.CollectionJournalLines,
		"company = {:company} && journal_entry = {:entry}",
		"line_order,public_id", 0, 0,
		dbx.Params{"company": env.company.Id, "entry": memoEntry.Id})
	if err != nil {
		t.Fatal(err)
	}
	foundCredit := false
	for _, line := range memoLines {
		if line.GetString("account") == incomeRecordID(t, env.app, accountPublicID(income)) {
			foundCredit = true
			if line.GetInt64("debit_cents") != 9000 {
				t.Fatalf("credit memo income line = %+v", line)
			}
		}
	}
	if !foundCredit {
		t.Fatal("credit memo posting has no income leg")
	}
}

func incomeRecordID(t *testing.T, app core.App, publicID int64) string {
	t.Helper()
	rec, err := app.FindFirstRecordByFilter(ledger.CollectionAccounts,
		"public_id = {:id}", dbx.Params{"id": publicID})
	if err != nil {
		t.Fatal(err)
	}
	return rec.Id
}

func expenseRecordID(t *testing.T, app core.App, publicID int64) string {
	return incomeRecordID(t, app, publicID)
}

func classRecordID(t *testing.T, app core.App, publicID int64) string {
	t.Helper()
	rec, err := app.FindFirstRecordByFilter(ledger.CollectionClassifications,
		"public_id = {:id}", dbx.Params{"id": publicID})
	if err != nil {
		t.Fatal(err)
	}
	return rec.Id
}

func locationRecordID(t *testing.T, app core.App, publicID int64) string {
	t.Helper()
	rec, err := app.FindFirstRecordByFilter(ledger.CollectionLocations,
		"public_id = {:id}", dbx.Params{"id": publicID})
	if err != nil {
		t.Fatal(err)
	}
	return rec.Id
}
