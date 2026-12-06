package ledger_test

import (
	"context"
	"errors"
	"testing"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/editlock"
	"github.com/compdani/lineledger/internal/ledger"
)

// TestDraftSoftDeletesHideRowsAndKeepNumbers covers every document type Laravel
// marks SoftDeletes. Deleting a draft keeps the row (and its document number)
// but every read, write, post, application and lease treats it as gone.
func TestDraftSoftDeletesHideRowsAndKeepNumbers(t *testing.T) {
	env := newAccountEnv(t)
	svc := ledger.NewService(env.app, env.access)
	ctx := context.Background()

	env.insertAccount(t, env.company, 9810, "1010", "Operating Bank", "asset", "bank", "debit", false)
	env.insertAccount(t, env.company, 9811, "1100", "Accounts Receivable", "asset", "accounts_receivable", "debit", true)
	env.insertAccount(t, env.company, 9812, "2000", "Accounts Payable", "liability", "accounts_payable", "credit", true)
	env.insertAccount(t, env.company, 9813, "4000", "Sales", "income", "income", "credit", false)
	env.insertAccount(t, env.company, 9814, "6000", "Supplies", "expense", "expense", "debit", false)
	env.insertAccount(t, env.company, 9815, "1020", "Savings Bank", "asset", "bank", "debit", false)

	customer, err := svc.SaveContact(ctx, env.actor, env.company.Id, ledger.ContactInput{
		DisplayName: "Soft Delete Customer", IsCustomer: true, Active: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	vendor, err := svc.SaveContact(ctx, env.actor, env.company.Id, ledger.ContactInput{
		DisplayName: "Soft Delete Vendor", IsVendor: true, Active: true,
	})
	if err != nil {
		t.Fatal(err)
	}

	deleted := func(collection, recordID string) bool {
		t.Helper()
		rec, err := env.app.FindRecordById(collection, recordID)
		if err != nil {
			t.Fatalf("find %s %s: %v", collection, recordID, err)
		}
		return rec.GetString("deleted_at") != ""
	}
	lineCount := func(collection, field, recordID string) int64 {
		t.Helper()
		var count int64
		if err := env.app.DB().NewQuery("SELECT COUNT(*) FROM `" + collection + "` WHERE `" + field + "` = {:id}").
			Bind(dbx.Params{"id": recordID}).Row(&count); err != nil {
			t.Fatal(err)
		}
		return count
	}
	leaseRecord := func(collection, recordID string) error {
		t.Helper()
		_, err := editlock.New(nil, nil).Acquire(env.app, env.actor.ActorID, env.company.Id, collection, recordID, false)
		return err
	}

	// Invoice: soft-deleted, lines removed, number still taken, lease refused.
	invoice, err := svc.SaveInvoice(ctx, env.actor, env.company.Id, ledger.InvoiceInput{
		ContactID: customer.ID, InvoiceNo: "INV-SOFT-1", InvoiceDate: "2026-03-01",
		Lines: []ledger.DocumentLineInput{{AccountID: 9813, Description: "Work", Quantity: "1", UnitPriceCents: 5000}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.DeleteDraftInvoice(ctx, env.actor, env.company.Id, invoice.ID); err != nil {
		t.Fatal(err)
	}
	invoiceRec, err := env.app.FindFirstRecordByFilter(ledger.CollectionInvoices, "company = {:company} && public_id = {:id}",
		dbx.Params{"company": env.company.Id, "id": invoice.ID})
	if err != nil {
		t.Fatal(err)
	}
	if !deleted(ledger.CollectionInvoices, invoiceRec.Id) {
		t.Fatal("invoice row was removed instead of soft-deleted")
	}
	if got := lineCount(ledger.CollectionInvoiceLines, "invoice", invoiceRec.Id); got != 0 {
		t.Fatalf("invoice lines = %d, want 0", got)
	}
	if _, err := svc.PostInvoice(ctx, env.actor, env.company.Id, invoice.ID); !errors.Is(err, ledger.ErrDocumentNotFound) {
		t.Fatalf("post deleted invoice = %v", err)
	}
	if _, err := svc.SaveInvoice(ctx, env.actor, env.company.Id, ledger.InvoiceInput{
		ID: invoice.ID, ContactID: customer.ID, InvoiceDate: "2026-03-02",
		Lines: []ledger.DocumentLineInput{{AccountID: 9813, Quantity: "1", UnitPriceCents: 100}},
	}); !errors.Is(err, ledger.ErrDocumentNotFound) {
		t.Fatalf("edit deleted invoice = %v", err)
	}
	if err := leaseRecord(editlock.ResourceInvoices, invoiceRec.Id); !errors.Is(err, access.ErrCrossTenantRecord) {
		t.Fatalf("lease deleted invoice = %v", err)
	}
	if _, err := svc.SaveInvoice(ctx, env.actor, env.company.Id, ledger.InvoiceInput{
		ContactID: customer.ID, InvoiceNo: "INV-SOFT-1", InvoiceDate: "2026-03-03",
		Lines: []ledger.DocumentLineInput{{AccountID: 9813, Quantity: "1", UnitPriceCents: 100}},
	}); err == nil {
		t.Fatal("deleted invoice number was reused")
	}
	receiptToDeleted, err := svc.SaveCustomerReceipt(ctx, env.actor, env.company.Id, ledger.CustomerReceiptInput{
		ContactID: customer.ID, ReceiptNo: "RCPT-APPLY-DELETED", ReceiptDate: "2026-03-04",
		DepositToAccountID: 9810, AmountCents: 100,
		Applications: []ledger.ReceiptApplicationInput{{InvoiceID: invoice.ID, AmountCents: 100}},
	})
	if err == nil {
		if _, err := svc.PostCustomerReceipt(ctx, env.actor, env.company.Id, receiptToDeleted.ID); err == nil {
			t.Fatal("receipt applied to a deleted invoice")
		}
		if err := svc.DeleteDraftCustomerReceipt(ctx, env.actor, env.company.Id, receiptToDeleted.ID); err != nil {
			t.Fatal(err)
		}
	}

	// Credit memo.
	creditMemo, err := svc.SaveCreditMemo(ctx, env.actor, env.company.Id, ledger.CreditMemoInput{
		ContactID: customer.ID, CreditMemoNo: "CM-SOFT-1", CreditMemoDate: "2026-03-05",
		Lines: []ledger.DocumentLineInput{{AccountID: 9813, Description: "Return", Quantity: "1", UnitPriceCents: 200}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.DeleteDraftCreditMemo(ctx, env.actor, env.company.Id, creditMemo.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.PostCreditMemo(ctx, env.actor, env.company.Id, creditMemo.ID); !errors.Is(err, ledger.ErrDocumentNotFound) {
		t.Fatalf("post deleted credit memo = %v", err)
	}
	if _, err := svc.SaveCreditMemo(ctx, env.actor, env.company.Id, ledger.CreditMemoInput{
		ContactID: customer.ID, CreditMemoNo: "CM-SOFT-1", CreditMemoDate: "2026-03-06",
		Lines: []ledger.DocumentLineInput{{AccountID: 9813, Quantity: "1", UnitPriceCents: 100}},
	}); err == nil {
		t.Fatal("deleted credit memo number was reused")
	}

	// Customer receipt.
	receipt, err := svc.SaveCustomerReceipt(ctx, env.actor, env.company.Id, ledger.CustomerReceiptInput{
		ContactID: customer.ID, ReceiptNo: "RCPT-SOFT-1", ReceiptDate: "2026-03-07",
		DepositToAccountID: 9810, AmountCents: 500,
	})
	if err != nil {
		t.Fatal(err)
	}
	receiptRec, err := env.app.FindFirstRecordByFilter(ledger.CollectionCustomerReceipts, "company = {:company} && public_id = {:id}",
		dbx.Params{"company": env.company.Id, "id": receipt.ID})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.DeleteDraftCustomerReceipt(ctx, env.actor, env.company.Id, receipt.ID); err != nil {
		t.Fatal(err)
	}
	if !deleted(ledger.CollectionCustomerReceipts, receiptRec.Id) {
		t.Fatal("receipt row was removed instead of soft-deleted")
	}
	if _, err := svc.PostCustomerReceipt(ctx, env.actor, env.company.Id, receipt.ID); !errors.Is(err, ledger.ErrDocumentNotFound) {
		t.Fatalf("post deleted receipt = %v", err)
	}
	if _, err := svc.SaveCustomerReceipt(ctx, env.actor, env.company.Id, ledger.CustomerReceiptInput{
		ContactID: customer.ID, ReceiptNo: "RCPT-SOFT-1", ReceiptDate: "2026-03-08",
		DepositToAccountID: 9810, AmountCents: 100,
	}); err == nil {
		t.Fatal("deleted receipt number was reused")
	}

	// Bill.
	bill, err := svc.SaveBill(ctx, env.actor, env.company.Id, ledger.BillInput{
		ContactID: vendor.ID, BillNo: "BILL-SOFT-1", BillDate: "2026-03-09",
		Lines: []ledger.DocumentLineInput{{AccountID: 9814, Description: "Paper", Quantity: "1", UnitPriceCents: 700}},
	})
	if err != nil {
		t.Fatal(err)
	}
	billRec, err := env.app.FindFirstRecordByFilter(ledger.CollectionBills, "company = {:company} && public_id = {:id}",
		dbx.Params{"company": env.company.Id, "id": bill.ID})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.DeleteDraftBill(ctx, env.actor, env.company.Id, bill.ID); err != nil {
		t.Fatal(err)
	}
	if !deleted(ledger.CollectionBills, billRec.Id) {
		t.Fatal("bill row was removed instead of soft-deleted")
	}
	if got := lineCount(ledger.CollectionBillLines, "bill", billRec.Id); got != 0 {
		t.Fatalf("bill lines = %d, want 0", got)
	}
	if _, err := svc.PostBill(ctx, env.actor, env.company.Id, bill.ID); !errors.Is(err, ledger.ErrDocumentNotFound) {
		t.Fatalf("post deleted bill = %v", err)
	}
	if err := leaseRecord(editlock.ResourceBills, billRec.Id); !errors.Is(err, access.ErrCrossTenantRecord) {
		t.Fatalf("lease deleted bill = %v", err)
	}
	if _, err := svc.SaveBill(ctx, env.actor, env.company.Id, ledger.BillInput{
		ContactID: vendor.ID, BillNo: "BILL-SOFT-1", BillDate: "2026-03-10",
		Lines: []ledger.DocumentLineInput{{AccountID: 9814, Quantity: "1", UnitPriceCents: 100}},
	}); err == nil {
		t.Fatal("deleted bill number was reused")
	}

	// Bill payment.
	payment, err := svc.SaveBillPayment(ctx, env.actor, env.company.Id, ledger.BillPaymentInput{
		ContactID: vendor.ID, PaymentNo: "PAY-SOFT-1", PaymentDate: "2026-03-11",
		PaidFromAccountID: 9810, AmountCents: 200,
	})
	if err != nil {
		t.Fatal(err)
	}
	paymentRec, err := env.app.FindFirstRecordByFilter(ledger.CollectionBillPayments, "company = {:company} && public_id = {:id}",
		dbx.Params{"company": env.company.Id, "id": payment.ID})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.DeleteDraftBillPayment(ctx, env.actor, env.company.Id, payment.ID); err != nil {
		t.Fatal(err)
	}
	if !deleted(ledger.CollectionBillPayments, paymentRec.Id) {
		t.Fatal("bill payment row was removed instead of soft-deleted")
	}
	if _, err := svc.PostBillPayment(ctx, env.actor, env.company.Id, payment.ID); !errors.Is(err, ledger.ErrDocumentNotFound) {
		t.Fatalf("post deleted bill payment = %v", err)
	}
	if _, err := svc.SaveBillPayment(ctx, env.actor, env.company.Id, ledger.BillPaymentInput{
		ContactID: vendor.ID, PaymentNo: "PAY-SOFT-1", PaymentDate: "2026-03-12",
		PaidFromAccountID: 9810, AmountCents: 100,
	}); err == nil {
		t.Fatal("deleted bill payment number was reused")
	}

	// Sales order.
	order, err := svc.SaveSalesOrder(ctx, env.actor, env.company.Id, ledger.SalesOrderInput{
		ContactID: customer.ID, OrderNo: "SO-SOFT-1", OrderDate: "2026-03-13",
		Lines: []ledger.SalesOrderLineInput{{AccountID: 9813, Description: "Work", Quantity: "1", UnitPriceCents: 900}},
	})
	if err != nil {
		t.Fatal(err)
	}
	orderRec, err := env.app.FindFirstRecordByFilter(ledger.CollectionSalesOrders, "company = {:company} && public_id = {:id}",
		dbx.Params{"company": env.company.Id, "id": order.ID})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.DeleteSalesOrder(ctx, env.actor, env.company.Id, order.ID); err != nil {
		t.Fatal(err)
	}
	if !deleted(ledger.CollectionSalesOrders, orderRec.Id) {
		t.Fatal("sales order row was removed instead of soft-deleted")
	}
	if _, err := svc.FulfillSalesOrder(ctx, env.actor, env.company.Id, order.ID, []ledger.SalesOrderFulfillment{{LineID: order.Lines[0].ID, Quantity: "1"}}); !errors.Is(err, ledger.ErrDocumentNotFound) {
		t.Fatalf("fulfill deleted sales order = %v", err)
	}
	if _, err := svc.SaveSalesOrder(ctx, env.actor, env.company.Id, ledger.SalesOrderInput{
		ID: order.ID, ContactID: customer.ID, OrderDate: "2026-03-14",
		Lines: []ledger.SalesOrderLineInput{{AccountID: 9813, Quantity: "1", UnitPriceCents: 100}},
	}); !errors.Is(err, ledger.ErrDocumentNotFound) {
		t.Fatalf("edit deleted sales order = %v", err)
	}
	if err := leaseRecord(editlock.ResourceSalesOrders, orderRec.Id); !errors.Is(err, access.ErrCrossTenantRecord) {
		t.Fatalf("lease deleted sales order = %v", err)
	}
	if _, err := svc.SaveSalesOrder(ctx, env.actor, env.company.Id, ledger.SalesOrderInput{
		ContactID: customer.ID, OrderNo: "SO-SOFT-1", OrderDate: "2026-03-15",
		Lines: []ledger.SalesOrderLineInput{{AccountID: 9813, Quantity: "1", UnitPriceCents: 100}},
	}); err == nil {
		t.Fatal("deleted sales order number was reused")
	}

	// Transfer.
	transfer, err := svc.SaveTransfer(ctx, env.actor, env.company.Id, ledger.TransferInput{
		FromAccountID: 9810, ToAccountID: 9815, TransferNo: "TRF-SOFT-1", TransferDate: "2026-03-16",
		FromAmountCents: 300, ToAmountCents: 300,
	})
	if err != nil {
		t.Fatal(err)
	}
	transferRec, err := env.app.FindFirstRecordByFilter(ledger.CollectionTransfers, "company = {:company} && public_id = {:id}",
		dbx.Params{"company": env.company.Id, "id": transfer.ID})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.DeleteDraftTransfer(ctx, env.actor, env.company.Id, transfer.ID); err != nil {
		t.Fatal(err)
	}
	if !deleted(ledger.CollectionTransfers, transferRec.Id) {
		t.Fatal("transfer row was removed instead of soft-deleted")
	}
	if _, err := svc.PostTransfer(ctx, env.actor, env.company.Id, transfer.ID); !errors.Is(err, ledger.ErrDocumentNotFound) {
		t.Fatalf("post deleted transfer = %v", err)
	}
	if err := leaseRecord(editlock.ResourceTransfers, transferRec.Id); !errors.Is(err, access.ErrCrossTenantRecord) {
		t.Fatalf("lease deleted transfer = %v", err)
	}
	if _, err := svc.SaveTransfer(ctx, env.actor, env.company.Id, ledger.TransferInput{
		FromAccountID: 9810, ToAccountID: 9815, TransferNo: "TRF-SOFT-1", TransferDate: "2026-03-17",
		FromAmountCents: 100, ToAmountCents: 100,
	}); err == nil {
		t.Fatal("deleted transfer number was reused")
	}

	integrity, err := ledger.CheckIntegrity(ctx, env.app, env.company.Id)
	if err != nil || !integrity.OK {
		t.Fatalf("integrity = %+v, err=%v", integrity, err)
	}
}
