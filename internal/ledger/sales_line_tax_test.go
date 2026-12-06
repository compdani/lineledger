package ledger_test

import (
	"context"
	"testing"

	"github.com/compdani/lineledger/internal/ledger"
)

// TestInvoiceAndCreditMemoLineTaxAndItems mirrors InvoicePostingTest
// "posts an invoice with GST tax to per-agency payable account",
// InvoiceSecondaryTaxTest "saves both GST and PST on one invoice line",
// InvoiceItemPickKeepsPriceTest, TaxCalculator per-line rounding, and
// SalesPurchaseInventoryReportTest "counts a negative-quantity credit memo
// line as sold on sales by item" for the stored item and the reversed tax.
func TestInvoiceAndCreditMemoLineTaxAndItems(t *testing.T) {
	env := newAccountEnv(t)
	svc := ledger.NewService(env.app, env.access)
	ctx := context.Background()

	ar := env.insertAccount(t, env.company, 9811100, "1100", "Accounts Receivable", "asset", "accounts_receivable", "debit", true)
	systemTax := env.insertAccount(t, env.company, 9812200, "2200", "System Tax Payable", "liability", "tax_payable", "credit", true)
	gstPay := env.insertAccount(t, env.company, 9812210, "2210", "GST Payable", "liability", "tax_payable", "credit", false)
	pstPay := env.insertAccount(t, env.company, 9812220, "2220", "PST Payable", "liability", "tax_payable", "credit", false)
	qstPay := env.insertAccount(t, env.company, 9812230, "2230", "QST Payable", "liability", "tax_payable", "credit", false)
	income := env.insertAccount(t, env.company, 9814000, "4000", "Sales", "income", "income", "credit", false)
	otherIncome := env.insertAccount(t, env.company, 9814100, "4100", "Other sales", "income", "income", "credit", false)
	inventory := env.insertAccount(t, env.company, 9811300, "1300", "Inventory", "asset", "inventory", "debit", false)
	cogs := env.insertAccount(t, env.company, 9815000, "5000", "COGS", "expense", "cost_of_goods_sold", "debit", false)

	gstAgency, err := svc.SaveTaxAgency(ctx, env.actor, env.company.Id, ledger.TaxAgencyInput{
		Name: "State Revenue", LiabilityAccountID: accountPublicID(gstPay), IsActive: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	pstAgency, err := svc.SaveTaxAgency(ctx, env.actor, env.company.Id, ledger.TaxAgencyInput{
		Name: "BC", LiabilityAccountID: accountPublicID(pstPay), IsActive: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	qstAgency, err := svc.SaveTaxAgency(ctx, env.actor, env.company.Id, ledger.TaxAgencyInput{
		Name: "RQ", LiabilityAccountID: accountPublicID(qstPay), IsActive: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	gst, err := svc.SaveTaxCode(ctx, env.actor, env.company.Id, ledger.TaxCodeInput{
		TaxAgencyID: gstAgency.ID, Code: "GST", Name: "GST 5%", Rate: "5", IsRecoverable: true, IsActive: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	pst, err := svc.SaveTaxCode(ctx, env.actor, env.company.Id, ledger.TaxCodeInput{
		TaxAgencyID: pstAgency.ID, Code: "PST-BC", Name: "PST 7%", Rate: "7", IsRecoverable: true, IsActive: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	qst, err := svc.SaveTaxCode(ctx, env.actor, env.company.Id, ledger.TaxCodeInput{
		TaxAgencyID: qstAgency.ID, Code: "QST", Name: "QST 9.975%", Rate: "9.975", IsRecoverable: true, IsActive: true,
	})
	if err != nil {
		t.Fatal(err)
	}

	cust, err := svc.SaveContact(ctx, env.actor, env.company.Id, ledger.ContactInput{DisplayName: "Acme", IsCustomer: true, Active: true})
	if err != nil {
		t.Fatal(err)
	}
	item, err := svc.SaveItem(ctx, env.actor, env.company.Id, ledger.ItemInput{
		Name: "No Service", Description: "Simple cremation, no service", Type: "service", Active: true,
		IncomeAccountID: accountPublicID(income), DefaultPriceCents: 99300,
		DefaultTaxCodeID: gst.ID, DefaultSecondaryTaxCodeID: pst.ID,
		DefaultTaxCodeSet: true, DefaultSecondaryTaxCodeSet: true,
	})
	if err != nil {
		t.Fatal(err)
	}

	// A blank line adopts the item's income account, description, price, and
	// usable sales tax codes. GST and PST stay separate and are not compounded.
	fresh, err := svc.SaveInvoice(ctx, env.actor, env.company.Id, ledger.InvoiceInput{
		ContactID: cust.ID, InvoiceDate: "2026-05-01",
		Lines: []ledger.DocumentLineInput{{ItemID: item.ID, Quantity: "1"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if fresh.SubtotalCents != 99300 || fresh.TaxCents != 4965+6951 || fresh.TotalCents != 111216 {
		t.Fatalf("fresh item line totals = %+v", fresh)
	}
	if len(fresh.Lines) != 1 || fresh.Lines[0].AccountID != accountPublicID(income) ||
		fresh.Lines[0].Description != "Simple cremation, no service" ||
		fresh.Lines[0].UnitPriceCents != 99300 || fresh.Lines[0].ItemID != item.ID ||
		fresh.Lines[0].TaxCodeID != gst.ID || fresh.Lines[0].SecondaryTaxCodeID != pst.ID ||
		fresh.Lines[0].LineTaxCents != 4965 || fresh.Lines[0].SecondaryTaxCents != 6951 {
		t.Fatalf("fresh item line = %+v", fresh.Lines)
	}

	// A priced line keeps its price, description, and tax treatment. The
	// account still follows the item when the line did not name one.
	kept, err := svc.SaveInvoice(ctx, env.actor, env.company.Id, ledger.InvoiceInput{
		ContactID: cust.ID, InvoiceDate: "2026-05-02",
		Lines: []ledger.DocumentLineInput{{
			ItemID: item.ID, Description: "Professional services", Quantity: "1", UnitPriceCents: 349500,
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if kept.Lines[0].UnitPriceCents != 349500 || kept.Lines[0].Description != "Professional services" ||
		kept.Lines[0].TaxCodeID != 0 || kept.Lines[0].LineTaxCents != 0 || kept.Lines[0].AccountID != accountPublicID(income) ||
		kept.TotalCents != 349500 {
		t.Fatalf("priced item line = %+v total %d", kept.Lines[0], kept.TotalCents)
	}

	// Per-line rounding: 5% of 333 cents is 16.65, which rounds half away to 17
	// on each line (34), not 5% of the combined 666 cents (33).
	rounded, err := svc.SaveInvoice(ctx, env.actor, env.company.Id, ledger.InvoiceInput{
		ContactID: cust.ID, InvoiceDate: "2026-05-03",
		Lines: []ledger.DocumentLineInput{
			{AccountID: accountPublicID(income), Description: "A", Quantity: "1", UnitPriceCents: 333, TaxCodeID: gst.ID},
			{AccountID: accountPublicID(income), Description: "B", Quantity: "1", UnitPriceCents: 333, TaxCodeID: gst.ID},
		},
	})
	if err != nil || rounded.TaxCents != 34 || rounded.Lines[0].LineTaxCents != 17 || rounded.Lines[1].LineTaxCents != 17 {
		t.Fatalf("per-line rounding = %+v err=%v", rounded, err)
	}

	// QST 9.975% of 100.00 is 9.98, computed on the same net as GST, not on GST-inclusive amount.
	compound, err := svc.SaveInvoice(ctx, env.actor, env.company.Id, ledger.InvoiceInput{
		ContactID: cust.ID, InvoiceDate: "2026-05-04",
		Lines: []ledger.DocumentLineInput{{
			AccountID: accountPublicID(income), Description: "Quebec", Quantity: "1", UnitPriceCents: 10000,
			TaxCodeID: gst.ID, SecondaryTaxCodeID: qst.ID,
		}},
	})
	if err != nil || compound.Lines[0].LineTaxCents != 500 || compound.Lines[0].SecondaryTaxCents != 998 || compound.TotalCents != 11498 {
		t.Fatalf("non-compound GST+QST = %+v err=%v", compound, err)
	}
	postedCompound, err := svc.PostInvoice(ctx, env.actor, env.company.Id, compound.ID)
	if err != nil {
		t.Fatal(err)
	}
	entry := journalByPublicID(t, env, postedCompound.JournalEntryID)
	lines := journalLines(t, env, entry.Id)
	assertJournalLeg(t, lines, ar.Id, 11498, 0)
	assertJournalLeg(t, lines, income.Id, 0, 10000)
	assertJournalLeg(t, lines, gstPay.Id, 0, 500)
	assertJournalLeg(t, lines, qstPay.Id, 0, 998)
	if got := env.accountByPublicID(t, env.company.Id, accountPublicID(systemTax)).GetInt("balance_cents"); got != 0 {
		t.Fatalf("system tax payable = %d, want 0", got)
	}
	if _, err := svc.VoidInvoice(ctx, env.actor, env.company.Id, compound.ID); err != nil {
		t.Fatal(err)
	}
	if got := env.accountByPublicID(t, env.company.Id, accountPublicID(gstPay)).GetInt("balance_cents"); got != 0 {
		t.Fatalf("GST payable after void = %d", got)
	}
	if got := env.accountByPublicID(t, env.company.Id, accountPublicID(qstPay)).GetInt("balance_cents"); got != 0 {
		t.Fatalf("QST payable after void = %d", got)
	}

	dual, err := svc.SaveInvoice(ctx, env.actor, env.company.Id, ledger.InvoiceInput{
		ContactID: cust.ID, InvoiceDate: "2026-05-05",
		Lines: []ledger.DocumentLineInput{{
			AccountID: accountPublicID(income), Description: "Service", Quantity: "1", UnitPriceCents: 10000,
			TaxCodeID: gst.ID, SecondaryTaxCodeID: pst.ID,
		}},
	})
	if err != nil || dual.TaxCents != 1200 || dual.TotalCents != 11200 {
		t.Fatalf("GST+PST = %+v err=%v", dual, err)
	}
	postedDual, err := svc.PostInvoice(ctx, env.actor, env.company.Id, dual.ID)
	if err != nil {
		t.Fatal(err)
	}
	reposted, err := svc.SaveInvoice(ctx, env.actor, env.company.Id, ledger.InvoiceInput{
		ID: dual.ID, ContactID: cust.ID, InvoiceDate: "2026-05-05",
		Lines: []ledger.DocumentLineInput{{
			AccountID: accountPublicID(income), Description: "Service", Quantity: "1", UnitPriceCents: 10000,
			TaxCodeID: gst.ID,
		}},
	})
	if err != nil || reposted.Status != "posted" || reposted.JournalEntryID != postedDual.JournalEntryID || reposted.TaxCents != 500 || reposted.TotalCents != 10500 {
		t.Fatalf("repost = %+v, original journal %d, err=%v", reposted, postedDual.JournalEntryID, err)
	}
	if got := env.accountByPublicID(t, env.company.Id, accountPublicID(pstPay)).GetInt("balance_cents"); got != 0 {
		t.Fatalf("PST payable after repost = %d", got)
	}
	if got := env.accountByPublicID(t, env.company.Id, accountPublicID(gstPay)).GetInt("balance_cents"); got != 500 {
		t.Fatalf("GST payable after repost = %d", got)
	}

	tracked, err := svc.SaveItem(ctx, env.actor, env.company.Id, ledger.ItemInput{
		Name: "Widget", Type: "inventory", Active: true, TrackInventory: true,
		IncomeAccountID: accountPublicID(income), InventoryAssetAccountID: accountPublicID(inventory),
		COGSAccountID: accountPublicID(cogs), DefaultPriceCents: 2500,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SaveInvoice(ctx, env.actor, env.company.Id, ledger.InvoiceInput{
		ContactID: cust.ID, InvoiceDate: "2026-05-06",
		Lines: []ledger.DocumentLineInput{{
			ItemID: tracked.ID, AccountID: accountPublicID(income), Description: "Widget", Quantity: "1", UnitPriceCents: 2500,
		}},
	}); err != nil {
		t.Fatalf("tracked item err = %v", err)
	}

	memo, err := svc.SaveCreditMemo(ctx, env.actor, env.company.Id, ledger.CreditMemoInput{
		ContactID: cust.ID, CreditMemoDate: "2026-05-07",
		Lines: []ledger.DocumentLineInput{
			{AccountID: accountPublicID(income), ItemID: item.ID, Description: "Premium", Quantity: "1", UnitPriceCents: 20000},
			{AccountID: accountPublicID(otherIncome), Description: "Standard", Quantity: "-1", UnitPriceCents: 10000, TaxCodeID: gst.ID},
		},
	})
	if err != nil || memo.SubtotalCents != 10000 || memo.TaxCents != -500 || memo.TotalCents != 9500 {
		t.Fatalf("credit memo = %+v err=%v", memo, err)
	}
	if memo.Lines[0].ItemID != item.ID || memo.Lines[1].LineTaxCents != -500 || memo.Lines[1].TaxCodeID != gst.ID {
		t.Fatalf("credit memo lines = %+v", memo.Lines)
	}
	postedMemo, err := svc.PostCreditMemo(ctx, env.actor, env.company.Id, memo.ID)
	if err != nil {
		t.Fatal(err)
	}
	memoLines := journalLines(t, env, journalByPublicID(t, env, postedMemo.JournalEntryID).Id)
	assertJournalLeg(t, memoLines, income.Id, 20000, 0)
	assertJournalLeg(t, memoLines, otherIncome.Id, 0, 10000)
	assertJournalLeg(t, memoLines, gstPay.Id, 0, 500)
	assertJournalLeg(t, memoLines, ar.Id, 0, 9500)

	order, err := svc.SaveSalesOrder(ctx, env.actor, env.company.Id, ledger.SalesOrderInput{
		ContactID: cust.ID, OrderDate: "2026-05-08",
		Lines: []ledger.SalesOrderLineInput{{
			AccountID: accountPublicID(income), Description: "Fulfilled", Quantity: "1", UnitPriceCents: 10000,
			ItemID: item.ID, TaxCodeID: gst.ID,
		}},
	})
	if err != nil || len(order.Lines) != 1 {
		t.Fatalf("sales order = %+v err=%v", order, err)
	}
	fulfilled, err := svc.FulfillSalesOrder(ctx, env.actor, env.company.Id, order.ID, []ledger.SalesOrderFulfillment{{
		LineID: order.Lines[0].ID, Quantity: "1",
	}})
	if err != nil || fulfilled.Lines[0].ItemID != item.ID || fulfilled.Lines[0].TaxCodeID != gst.ID || fulfilled.Lines[0].LineTaxCents != 500 {
		t.Fatalf("fulfilled = %+v err=%v", fulfilled, err)
	}
	postedFulfillment, err := svc.PostInvoice(ctx, env.actor, env.company.Id, fulfilled.ID)
	if err != nil {
		t.Fatal(err)
	}
	fulfillLines := journalLines(t, env, journalByPublicID(t, env, postedFulfillment.JournalEntryID).Id)
	assertJournalLeg(t, fulfillLines, gstPay.Id, 0, 500)
	assertJournalLeg(t, fulfillLines, ar.Id, 10500, 0)
}
