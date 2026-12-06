package backup

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/audit"
	"github.com/compdani/lineledger/internal/ledger"
	"github.com/compdani/lineledger/internal/reporting"
)

type fullFixture struct {
	richFixture
	invoice      *ledger.InvoiceResult
	taxReturn    ledger.TaxReturnResult
	payRunDraft  ledger.PayRunResult
	reconcile    ledger.BankReconciliationResult
	asset        ledger.AssetResult
	recurringDoc *core.Record
	recurringJE  *core.Record
	folder       *core.Record
}

func fullCompany(t *testing.T) fullFixture {
	t.Helper()
	base := richCompany(t)
	app, actor, company := base.app, base.actor, base.company
	ctx := context.Background()
	j := ledger.NewService(app, testPolicy)
	date := "2026-06-15"
	bank := account(t, app, company.Id, "1000")
	sales := account(t, app, company.Id, "4000")
	expense := account(t, app, company.Id, "6040")
	contact := findRecord(t, app, "contacts", "company = {:c} && display_name = 'Buyer and Supplier'", dbx.Params{"c": company.Id})
	contactID := contact.GetInt64("public_id")

	// Opening balances: one asset line, finalized so the run has an applied journal.
	check(t, j.SaveOpeningBalance(ctx, actor, company.Id, "", ledger.OpeningBalanceCommand{Action: "save", AsOf: "2025-12-31"}))
	check(t, j.SaveOpeningBalance(ctx, actor, company.Id, "trial-balance", ledger.OpeningBalanceCommand{
		Action: "save", ID: account(t, app, company.Id, "1300"), Debit: 2500,
	}))
	check(t, j.SaveOpeningBalance(ctx, actor, company.Id, "", ledger.OpeningBalanceCommand{Action: "finalize"}))

	// Sales tax agency and a taxed invoice; the filed return settles through the bank.
	agency, err := j.SaveTaxAgency(ctx, actor, company.Id, ledger.TaxAgencyInput{
		Name: "Washington DOR", RegistrationNumber: "WA-1", LiabilityAccountID: account(t, app, company.Id, "2200"), IsActive: true,
	})
	check(t, err)
	taxCode, err := j.SaveTaxCode(ctx, actor, company.Id, ledger.TaxCodeInput{
		TaxAgencyID: agency.ID, Code: "WA", Name: "Washington sales tax", Rate: "10.000", IsActive: true,
	})
	check(t, err)
	taxed, err := j.SaveInvoice(ctx, actor, company.Id, ledger.InvoiceInput{
		ContactID: contactID, InvoiceDate: date, DueDate: date, Memo: "Taxed June sale",
		Lines: []ledger.DocumentLineInput{{AccountID: sales, Description: "Taxed", Quantity: "1", UnitPriceCents: 10000, TaxCodeID: taxCode.ID}},
	})
	check(t, err)
	_, err = j.PostInvoice(ctx, actor, company.Id, taxed.ID)
	check(t, err)
	taxReturn, err := j.PrepareTaxReturn(ctx, actor, company.Id, ledger.TaxReturnInput{
		TaxAgencyID: agency.ID, PeriodStart: "2026-06-01", PeriodEnd: "2026-06-30", Notes: "June filing",
	})
	check(t, err)
	taxReturn, err = j.FileTaxReturn(ctx, actor, company.Id, taxReturn.ID, bank)
	check(t, err)

	// Every remaining document type: posted, and a second one voided.
	postInvoice := func(memo string, amount ledger.Cents, void bool) *ledger.InvoiceResult {
		t.Helper()
		inv, err := j.SaveInvoice(ctx, actor, company.Id, ledger.InvoiceInput{
			ContactID: contactID, InvoiceDate: date, DueDate: date, Memo: memo,
			Lines: []ledger.DocumentLineInput{{AccountID: sales, Quantity: "1", UnitPriceCents: amount}},
		})
		check(t, err)
		posted, err := j.PostInvoice(ctx, actor, company.Id, inv.ID)
		check(t, err)
		if void {
			_, err = j.VoidInvoice(ctx, actor, company.Id, posted.ID)
			check(t, err)
		}
		return &posted
	}
	invoice := postInvoice("Posted invoice", 3200, false)
	postInvoice("Voided invoice", 1700, true)
	bill := func(memo string, amount ledger.Cents, void bool) {
		t.Helper()
		b, err := j.SaveBill(ctx, actor, company.Id, ledger.BillInput{
			ContactID: contactID, BillType: "vendor", BillDate: date, DueDate: date, Memo: memo,
			Lines: []ledger.DocumentLineInput{{AccountID: expense, Quantity: "1", UnitPriceCents: amount}},
		})
		check(t, err)
		posted, err := j.PostBill(ctx, actor, company.Id, b.ID)
		check(t, err)
		if void {
			_, err = j.VoidBill(ctx, actor, company.Id, posted.ID)
			check(t, err)
		}
	}
	bill("Posted bill", 1100, false)
	bill("Voided bill", 900, true)
	memo := func(amount ledger.Cents, void bool) {
		t.Helper()
		m, err := j.SaveCreditMemo(ctx, actor, company.Id, ledger.CreditMemoInput{
			ContactID: contactID, CreditMemoDate: date, Memo: "Credit",
			Lines: []ledger.DocumentLineInput{{AccountID: sales, Quantity: "1", UnitPriceCents: amount}},
		})
		check(t, err)
		posted, err := j.PostCreditMemo(ctx, actor, company.Id, m.ID)
		check(t, err)
		if void {
			_, err = j.VoidCreditMemo(ctx, actor, company.Id, posted.ID)
			check(t, err)
		}
	}
	memo(700, false)
	memo(600, true)
	vendorCredit := func(amount ledger.Cents, void bool) {
		t.Helper()
		credit, err := j.SaveVendorCredit(ctx, actor, company.Id, ledger.VendorCreditInput{
			ContactID: contactID, CreditDate: date, Memo: "Vendor credit",
			Lines: []ledger.VendorCreditLineInput{{AccountID: expense, Quantity: "1", UnitPriceCents: amount}},
		})
		check(t, err)
		posted, err := j.PostVendorCredit(ctx, actor, company.Id, credit.ID)
		check(t, err)
		if void {
			_, err = j.VoidVendorCredit(ctx, actor, company.Id, posted.ID)
			check(t, err)
		}
	}
	vendorCredit(500, false)
	vendorCredit(400, true)
	customerReceipt := func(amount ledger.Cents, void bool) {
		t.Helper()
		r, err := j.SaveCustomerReceipt(ctx, actor, company.Id, ledger.CustomerReceiptInput{
			ContactID: contactID, ReceiptDate: date, DepositToAccountID: bank, AmountCents: amount,
			Applications: []ledger.ReceiptApplicationInput{{InvoiceID: invoice.ID, AmountCents: amount}},
		})
		check(t, err)
		posted, err := j.PostCustomerReceipt(ctx, actor, company.Id, r.ID)
		check(t, err)
		if void {
			_, err = j.VoidCustomerReceipt(ctx, actor, company.Id, posted.ID)
			check(t, err)
		}
	}
	customerReceipt(100, false)
	customerReceipt(100, true)
	salesReceipt := func(amount ledger.Cents, void bool) {
		t.Helper()
		r, err := j.SaveSalesReceipt(ctx, actor, company.Id, ledger.SalesReceiptInput{
			ContactID: contactID, ReceiptDate: date, DepositToAccountID: bank,
			Lines: []ledger.SalesReceiptLineInput{{DocumentLineInput: ledger.DocumentLineInput{AccountID: sales, Quantity: "1", UnitPriceCents: amount}}},
		})
		check(t, err)
		posted, err := j.PostSalesReceipt(ctx, actor, company.Id, r.ID)
		check(t, err)
		if void {
			_, err = j.VoidSalesReceipt(ctx, actor, company.Id, posted.ID)
			check(t, err)
		}
	}
	salesReceipt(800, false)
	salesReceipt(300, true)
	cheque := func(amount ledger.Cents, void bool) {
		t.Helper()
		c, err := j.SaveCheque(ctx, actor, company.Id, ledger.ChequeInput{
			BankAccountID: bank, PayeeName: "Supplier", ChequeNo: "101", ChequeDate: date,
			Lines: []ledger.BankingLineInput{{AccountID: expense, Description: "Cheque", AmountCents: amount}},
		})
		check(t, err)
		posted, err := j.PostCheque(ctx, actor, company.Id, c.ID)
		check(t, err)
		if void {
			_, err = j.VoidCheque(ctx, actor, company.Id, posted.ID)
			check(t, err)
		}
	}
	cheque(600, false)
	cheque(200, true)
	transfer := func(amount ledger.Cents, void bool) {
		t.Helper()
		tr, err := j.SaveTransfer(ctx, actor, company.Id, ledger.TransferInput{
			FromAccountID: bank, ToAccountID: account(t, app, company.Id, "1010"), TransferDate: date,
			FromAmountCents: amount, ToAmountCents: amount,
		})
		check(t, err)
		posted, err := j.PostTransfer(ctx, actor, company.Id, tr.ID)
		check(t, err)
		if void {
			_, err = j.VoidTransfer(ctx, actor, company.Id, posted.ID)
			check(t, err)
		}
	}
	transfer(450, false)
	transfer(150, true)
	expenses := func(amount ledger.Cents, void bool) {
		t.Helper()
		draft, err := j.SaveExpense(ctx, actor, company.Id, ledger.ExpenseInput{
			PaymentAccountID: bank, ExpenseDate: date, PayeeName: "Vendor", Memo: "Expense",
			Lines: []ledger.ExpenseLineInput{{AccountID: expense, Description: "Expense", AmountCents: amount}},
		})
		check(t, err)
		posted, err := j.PostExpense(ctx, actor, company.Id, ledger.PostExpenseInput{ExpenseID: draft.ID})
		check(t, err)
		if void {
			_, err = j.VoidExpense(ctx, actor, company.Id, ledger.VoidExpenseInput{ExpenseID: posted.ID})
			check(t, err)
		}
	}
	expenses(250, false)
	expenses(125, true)

	// FX: a EUR invoice marked to a new closing rate and backed out next day.
	_, err = j.EnableCompanyCurrency(ctx, actor, company.Id, "EUR")
	check(t, err)
	_, err = j.SetManualExchangeRate(ctx, actor, company.Id, ledger.ManualExchangeRateInput{
		ForeignCurrency: "EUR", HomeCurrency: "USD", Rate: "1.10", RateDate: "2026-06-01",
	})
	check(t, err)
	foreign, err := j.SaveInvoice(ctx, actor, company.Id, ledger.InvoiceInput{
		ContactID: contactID, InvoiceDate: date, DueDate: date, CurrencyCode: "EUR", Memo: "EUR invoice",
		Lines: []ledger.DocumentLineInput{{AccountID: sales, Quantity: "1", UnitPriceCents: 1000}},
	})
	check(t, err)
	_, err = j.PostInvoice(ctx, actor, company.Id, foreign.ID)
	check(t, err)
	_, err = j.RevalueCurrency(ctx, actor, company.Id, "2026-06-30", map[string]string{"EUR": "1.20"})
	check(t, err)

	// Inventory: the existing item used FIFO; a second item uses weighted average.
	company.Set("inventory_costing_method", "weighted_average")
	check(t, app.Save(company))
	inventory, avg := account(t, app, company.Id, "1400"), account(t, app, company.Id, "5000")
	avgItem, err := j.SaveItem(ctx, actor, company.Id, ledger.ItemInput{
		Name: "Average Widget", Type: "inventory", TrackInventory: true, IncomeAccountID: sales,
		ExpenseAccountID: expense, InventoryAssetAccountID: inventory, COGSAccountID: avg, Active: true,
	})
	check(t, err)
	for _, cost := range []int64{500, 700} {
		unit := cost
		adj, err := j.CreateStockAdjustment(ctx, actor, company.Id, ledger.StockAdjustmentInput{
			AdjustmentDate: date, Reason: "other",
			Lines: []ledger.StockAdjustmentLineInput{{ItemID: avgItem.ID, QtyChange: "10", UnitCostCents: &unit}},
		})
		check(t, err)
		_, err = j.PostStockAdjustment(ctx, actor, company.Id, adj.ID, expense)
		check(t, err)
	}

	// Fixed asset acquisition and one month of depreciation.
	depExpense := account(t, app, company.Id, "6200")
	asset, err := j.SaveAsset(ctx, actor, company.Id, ledger.AssetInput{
		Name: "Laptop", AssetNo: "FA-1", AssetAccountID: account(t, app, company.Id, "1500"),
		AccumDepreciationAccountID: account(t, app, company.Id, "1510"), DepreciationExpenseAcctID: depExpense,
		AcquiredDate: "2026-01-05", InServiceDate: "2026-01-05", CostCents: 120000, UsefulLifeMonths: 12,
	})
	check(t, err)
	_, err = j.V1CreateJournalEntry(ctx, actor, company.Id, ledger.V1JournalSaveInput{
		EntryDate: "2026-01-05", Memo: "Acquire Laptop", Post: true,
		Lines: []ledger.V1JournalLineInput{
			{AccountID: account(t, app, company.Id, "1500"), DebitCents: 120000},
			{AccountID: bank, CreditCents: 120000},
		},
	})
	check(t, err)
	_, err = j.PostAssetDepreciation(ctx, actor, company.Id, asset.ID, "2026-06")
	check(t, err)

	// A soft-deleted asset keeps its row (and its depreciation link) in the
	// bundle, exactly as Laravel's SoftDeletes row survives a backup.
	deletedAsset, err := j.SaveAsset(ctx, actor, company.Id, ledger.AssetInput{
		Name: "Old Printer", AssetNo: "FA-DELETED", AssetAccountID: account(t, app, company.Id, "1500"),
		AccumDepreciationAccountID: account(t, app, company.Id, "1510"), DepreciationExpenseAcctID: depExpense,
		AcquiredDate: "2026-01-05", InServiceDate: "2026-01-05", CostCents: 50000, UsefulLifeMonths: 12,
	})
	check(t, err)
	deletedRecord := findRecord(t, app, "assets", "company = {:c} && public_id = {:id}",
		dbx.Params{"c": company.Id, "id": deletedAsset.ID})
	deletedRecord.Set("deleted_at", time.Now().UTC())
	check(t, app.Save(deletedRecord))

	// A calculated payroll draft after the posted run from richCompany.
	employee := findRecord(t, app, "contacts", "company = {:c} && display_name = 'Employee'", dbx.Params{"c": company.Id})
	draft, err := j.CreateAndCalculatePayRun(ctx, actor, company.Id, ledger.PayRunInput{
		PayFrequency: "biweekly", PeriodStart: "2026-06-16", PeriodEnd: "2026-06-29", PayDate: "2026-06-30",
		Items: []ledger.PayRunLineInput{{ContactID: employee.GetInt64("public_id"), Hours: "40"}},
	})
	check(t, err)

	// Funds, budgets, recurring schedules, folders and the inbox are tenant rows.
	fund := saveFixture(t, app, "funds", map[string]any{
		"company": company.Id, "public_id": 9001, "name": "General Fund", "fund_type": "general", "is_active": true,
	})
	budget := saveFixture(t, app, "budgets", map[string]any{
		"company": company.Id, "public_id": 9101, "name": "Operating Budget", "fiscal_year": 2026,
	})
	saveFixture(t, app, "budget_lines", map[string]any{
		"budget": budget.Id, "account": findRecord(t, app, "accounts", "company = {:c} && public_id = {:id}", dbx.Params{"c": company.Id, "id": sales}).Id,
		"line_order": 1, "month_1_cents": 1000,
	})
	recurringDoc := saveFixture(t, app, "recurring_documents", map[string]any{
		"company": company.Id, "name": "Monthly invoice", "document_kind": "invoice", "frequency": "monthly",
		"day_anchor": "day_of_month", "day_of_month": 1, "start_date": "2026-01-01", "next_run_date": "2026-07-01",
		"end_type": "never", "is_active": true, "automation_mode": "draft",
		"template": map[string]any{"contact_id": contactID, "memo": "Recurring", "lines": []map[string]any{
			{"account_id": sales, "quantity": "1", "unit_price_cents": 500},
		}},
	})
	recurringJE := saveFixture(t, app, "recurring_journal_entries", map[string]any{
		"company": company.Id, "name": "Monthly accrual", "frequency": "monthly",
		"day_anchor": "day_of_month", "day_of_month": 1, "start_date": "2026-01-01", "next_run_date": "2026-07-01",
		"end_type": "never", "is_active": true,
		"template": map[string]any{"memo": "Accrual", "lines": []map[string]any{
			{"account_id": expense, "debit_cents": 100, "credit_cents": 0, "memo": "Accrual"},
			{"account_id": account(t, app, company.Id, "2000"), "debit_cents": 0, "credit_cents": 100, "memo": "Accrual"},
		}},
	})
	saveFixture(t, app, "ll_recurring_occurrences", map[string]any{
		"company": company.Id, "schedule_kind": "recurring_documents", "schedule_id": recurringDoc.Id, "scheduled_on": "2026-07-01",
	})
	folder := saveFixture(t, app, "document_folders", map[string]any{
		"company": company.Id, "public_id": 9201, "name": "Restored folder", "created_by_user": base.owner.Id,
	})
	saveFixture(t, app, "inbox_items", map[string]any{
		"company": company.Id, "public_id": 9301, "source": "upload", "status": "needs_review",
		"original_filename": "receipt.pdf", "mime": "application/pdf",
		"extracted": map[string]any{"vendor": "Vendor", "amount_cents": 4321, "suggested_account_id": expense},
	})
	saveFixture(t, app, "budgets", map[string]any{"company": company.Id, "public_id": 9102, "name": "Fund budget", "fiscal_year": 2026,
		"notes": "fund " + fund.GetString("name")})

	// Complete a bank reconciliation over every posted bank line at today's balance.
	bankLines, err := app.FindRecordsByFilter("journal_lines", "company = {:c} && account = {:a} && is_posted = true", "public_id", 0, 0,
		dbx.Params{"c": company.Id, "a": findRecord(t, app, "accounts", "company = {:c} && public_id = {:id}", dbx.Params{"c": company.Id, "id": bank}).Id})
	check(t, err)
	var ids []int64
	var balance ledger.Cents
	for _, line := range bankLines {
		ids = append(ids, line.GetInt64("public_id"))
		balance += ledger.Cents(line.GetInt64("debit_cents") - line.GetInt64("credit_cents"))
	}
	rec, err := j.BeginBankReconciliation(ctx, actor, company.Id, ledger.BankReconciliationBeginInput{
		AccountID: bank, StatementDate: "2026-06-30", EndingBalanceCents: balance,
	})
	check(t, err)
	rec, err = j.ReplaceBankReconciliationMarkedLines(ctx, actor, company.Id, rec.ID, ids)
	check(t, err)
	rec, err = j.CompleteBankReconciliation(ctx, actor, company.Id, rec.ID)
	check(t, err)

	return fullFixture{richFixture: base, invoice: invoice, taxReturn: taxReturn, payRunDraft: draft,
		reconcile: rec, asset: asset, recurringDoc: recurringDoc, recurringJE: recurringJE, folder: folder}
}

func TestBackupFullFeatureRoundTripAndContinuation(t *testing.T) {
	source := fullCompany(t)
	filename, keys := writeExport(t, source.app, source.company.Id)
	sourceBefore, err := os.ReadFile(filename)
	check(t, err)
	before := fullSnapshot(t, source.app, source.actor, source.company)
	importer, actor := fixtureUser(t, source.app, "full-importer@example.test")
	created, err := Restore(t.Context(), source.app, filename, keys, importer.Id)
	check(t, err)
	restored, err := source.app.FindRecordById("companies", created.ID)
	check(t, err)
	after := fullSnapshot(t, source.app, actor, restored)
	if !reflect.DeepEqual(before, after) {
		t.Fatalf("full snapshot changed\nbefore=%+v\nafter=%+v", before, after)
	}
	restoredContact := findRecord(t, source.app, "contacts", "company = {:c} && display_name = 'Buyer and Supplier'", dbx.Params{"c": created.ID})
	restoredSales := findRecord(t, source.app, "accounts", "company = {:c} && code = '4000'", dbx.Params{"c": created.ID})
	var template struct {
		ContactID int64 `json:"contact_id"`
		Lines     []struct {
			AccountID int64 `json:"account_id"`
		} `json:"lines"`
	}
	recurring := findRecord(t, source.app, "recurring_documents", "company = {:c}", dbx.Params{"c": created.ID})
	if err := recurring.UnmarshalJSONField("template", &template); err != nil || template.ContactID != restoredContact.GetInt64("public_id") ||
		len(template.Lines) != 1 || template.Lines[0].AccountID != restoredSales.GetInt64("public_id") {
		t.Fatalf("recurring template references were not remapped: %+v %v", template, err)
	}
	occurrence := findRecord(t, source.app, "ll_recurring_occurrences", "company = {:c}", dbx.Params{"c": created.ID})
	if occurrence.GetString("schedule_id") != recurring.Id {
		t.Fatal("recurring occurrence schedule was not remapped")
	}
	if findRecord(t, source.app, "assets", "company = {:c} && asset_no = 'FA-DELETED'",
		dbx.Params{"c": created.ID}).GetString("deleted_at") == "" {
		t.Fatal("soft-deleted asset did not round-trip")
	}
	if findRecord(t, source.app, "tax_returns", "company = {:c}", dbx.Params{"c": created.ID}).GetString("status") != "filed" {
		t.Fatal("filed tax return did not round-trip")
	}
	if findRecord(t, source.app, "bank_reconciliations", "company = {:c}", dbx.Params{"c": created.ID}).GetString("status") != "completed" {
		t.Fatal("completed reconciliation did not round-trip")
	}
	if findRecord(t, source.app, "document_folders", "company = {:c}", dbx.Params{"c": created.ID}).GetString("name") == "" ||
		findRecord(t, source.app, "funds", "company = {:c}", dbx.Params{"c": created.ID}).GetString("name") == "" ||
		findRecord(t, source.app, "budgets", "company = {:c}", dbx.Params{"c": created.ID}).GetString("name") == "" {
		t.Fatal("folder, fund or budget did not round-trip")
	}
	if verified, err := audit.Verify(source.app, created.ID); !must(t, verified, err).OK {
		t.Fatalf("restored audit chain is invalid: %+v", verified)
	}
	// The restored company keeps working and the source stays byte-identical.
	j := ledger.NewService(source.app, testPolicy)
	date := "2026-07-15"
	bank := account(t, source.app, created.ID, "1000")
	contact := findRecord(t, source.app, "contacts", "company = {:c} && display_name = 'Buyer and Supplier'", dbx.Params{"c": created.ID})
	newInvoice, err := j.SaveInvoice(t.Context(), actor, created.ID, ledger.InvoiceInput{
		ContactID: contact.GetInt64("public_id"), InvoiceDate: date, DueDate: date,
		Lines: []ledger.DocumentLineInput{{AccountID: account(t, source.app, created.ID, "4000"), Quantity: "1", UnitPriceCents: 4200}},
	})
	check(t, err)
	posted, err := j.PostInvoice(t.Context(), actor, created.ID, newInvoice.ID)
	check(t, err)
	if _, err := j.VoidInvoice(t.Context(), actor, created.ID, posted.ID); err != nil {
		t.Fatal(err)
	}
	bill, err := j.SaveBill(t.Context(), actor, created.ID, ledger.BillInput{
		ContactID: contact.GetInt64("public_id"), BillType: "vendor", BillDate: date, DueDate: date,
		Lines: []ledger.DocumentLineInput{{AccountID: account(t, source.app, created.ID, "6040"), Quantity: "1", UnitPriceCents: 900}},
	})
	check(t, err)
	postedBill, err := j.PostBill(t.Context(), actor, created.ID, bill.ID)
	check(t, err)
	if _, err := j.VoidBill(t.Context(), actor, created.ID, postedBill.ID); err != nil {
		t.Fatal(err)
	}
	lines, err := source.app.FindRecordsByFilter("journal_lines", "company = {:c} && account = {:a} && is_posted = true && cleared_at = ''", "public_id", 0, 0,
		dbx.Params{"c": created.ID, "a": findRecord(t, source.app, "accounts", "company = {:c} && public_id = {:id}", dbx.Params{"c": created.ID, "id": bank}).Id})
	check(t, err)
	var ids []int64
	var balance ledger.Cents
	for _, line := range lines {
		ids = append(ids, line.GetInt64("public_id"))
		balance += ledger.Cents(line.GetInt64("debit_cents") - line.GetInt64("credit_cents"))
	}
	var previousEnd int64
	check(t, source.app.DB().NewQuery(`SELECT COALESCE(ending_balance_cents,0) FROM bank_reconciliations
		WHERE company = {:company} AND account = {:account} AND status = 'completed' ORDER BY public_id DESC LIMIT 1`).
		Bind(dbx.Params{"company": created.ID, "account": findRecord(t, source.app, "accounts", "company = {:c} && public_id = {:id}",
			dbx.Params{"c": created.ID, "id": bank}).Id}).Row(&previousEnd))
	rec, err := j.BeginBankReconciliation(t.Context(), actor, created.ID, ledger.BankReconciliationBeginInput{
		AccountID: bank, StatementDate: "2026-07-31", EndingBalanceCents: ledger.Cents(previousEnd) + balance,
	})
	check(t, err)
	if _, err := j.ReplaceBankReconciliationMarkedLines(t.Context(), actor, created.ID, rec.ID, ids); err != nil {
		t.Fatal(err)
	}
	if _, err := j.CompleteBankReconciliation(t.Context(), actor, created.ID, rec.ID); err != nil {
		t.Fatal(err)
	}
	employee := findRecord(t, source.app, "contacts", "company = {:c} && display_name = 'Employee'", dbx.Params{"c": created.ID})
	draft := findRecord(t, source.app, "pay_runs", "company = {:c} && status = 'calculated'", dbx.Params{"c": created.ID})
	if _, err := j.PostPayRun(t.Context(), actor, created.ID, draft.GetInt64("public_id"), ledger.PayRunPostingAccounts{}); err != nil {
		t.Fatalf("post restored calculated payroll: %v", err)
	}
	next, err := j.CreateAndCalculatePayRun(t.Context(), actor, created.ID, ledger.PayRunInput{
		PayFrequency: "biweekly", PeriodStart: "2026-07-01", PeriodEnd: "2026-07-14", PayDate: "2026-07-15",
		Items: []ledger.PayRunLineInput{{ContactID: employee.GetInt64("public_id"), Hours: "40"}},
	})
	check(t, err)
	if _, err := j.PostPayRun(t.Context(), actor, created.ID, next.ID, ledger.PayRunPostingAccounts{}); err != nil {
		t.Fatalf("post next payroll run: %v", err)
	}
	if next.PayRunNo <= draft.GetString("pay_run_no") {
		t.Fatalf("pay run numbering did not continue: %s then %s", draft.GetString("pay_run_no"), next.PayRunNo)
	}
	sourceAfter, err := writeExportBytes(t, source.app, source.company.Id)
	check(t, err)
	if !bytes.Equal(sourceBefore, sourceAfter) {
		t.Fatal("continuing in the restored company changed the source company")
	}
}

func fullSnapshot(t *testing.T, app core.App, actor *access.Principal, company *core.Record) []string {
	t.Helper()
	result := financialSnapshot(t, app, actor, company)
	asOf := "2026-12-31"
	tax, err := reporting.SalesTax(context.Background(), app, mustTenant(t, app, actor, company), reporting.Parameters{Period: reporting.Period{Start: "2026-01-01", End: asOf}})
	check(t, err)
	result = append(result, fmtSnapshot("tax", tax))
	payrollYTD := payrollYTDSnapshot(t, app, company.Id)
	result = append(result, payrollYTD)
	verified, err := audit.Verify(app, company.Id)
	check(t, err)
	if !verified.OK {
		t.Fatalf("audit chain invalid: %+v", verified)
	}
	result = append(result, fmt.Sprintf("audit rows=%d", verified.CheckedRows))
	return result
}

func fmtSnapshot(label string, tables []reporting.Table) string {
	var out []string
	for _, table := range tables {
		for _, row := range table.Rows {
			values := map[string]any{}
			for key, value := range row.Values {
				if key == "id" || strings.HasSuffix(key, "_id") {
					continue
				}
				values[key] = value
			}
			out = append(out, fmt.Sprintf("%s %s %v", label, table.Key, values))
		}
	}
	return strings.Join(out, "\n")
}

func payrollYTDSnapshot(t *testing.T, app core.App, company string) string {
	t.Helper()
	var row struct {
		Gross     int64 `db:"gross"`
		Tax       int64 `db:"tax"`
		Deduction int64 `db:"deduction"`
		Net       int64 `db:"net"`
		Employer  int64 `db:"employer"`
	}
	check(t, app.DB().NewQuery(`SELECT COALESCE(SUM(i.gross_cents),0) gross, COALESCE(SUM(i.tax_withheld_cents),0) tax,
		COALESCE(SUM(i.employee_deductions_cents),0) deduction, COALESCE(SUM(i.net_pay_cents),0) net,
		COALESCE(SUM(i.employer_contributions_cents),0) employer
		FROM pay_run_items i JOIN pay_runs r ON r.id = i.pay_run AND r.company = i.company
		WHERE i.company = {:company} AND r.status IN ('posted','paid')`).Bind(dbx.Params{"company": company}).One(&row))
	return fmt.Sprintf("payroll ytd %+v", row)
}

func mustTenant(t *testing.T, app core.App, actor *access.Principal, company *core.Record) *access.AuthorizedTenant {
	t.Helper()
	tenant, err := testPolicy.AuthorizeCompanyByID(app, actor, company.Id, access.CompanyAuthOptions{})
	check(t, err)
	return tenant
}

func writeExportBytes(t *testing.T, app core.App, company string) ([]byte, error) {
	t.Helper()
	var buf bytes.Buffer
	if err := Export(context.Background(), app, company, &buf); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
