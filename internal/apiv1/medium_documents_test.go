package apiv1

import (
	"net/http"
	"strings"
	"testing"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/compdani/lineledger/internal/editlock"
	"github.com/compdani/lineledger/internal/ledger"
)

func TestReceiptsV1ApplicationsAbilityAndEditLock(t *testing.T) {
	a := newAPITest(t)
	writer := a.issue(a.path, a.token, `["receipts:write"]`)
	reader := a.issue(a.path, a.token, `["receipts:read"]`)
	sales := a.issue(a.path, a.token, `["sales:read"]`)
	invoicesOnly := a.issue(a.path, a.token, `["invoices:write"]`)
	customer := setupInvoiceBooks(t, a)
	bank := a.bankRecAccount(a.company.Id, 1000, "1000", "Chequing", "asset", "bank", "debit", "")
	contactID := int64(customer.GetInt("public_id"))

	invoice := readData[invoiceResource](t, a.request(http.MethodPost, "/api/v1/invoices", invoicesOnly.Plaintext, "", invoiceBody("INV-RCPT", int(contactID), true), http.StatusCreated))
	bankID := int64(bank.GetInt("public_id"))
	a.request(http.MethodGet, "/api/v1/receipts", reader.Plaintext, "", "", http.StatusOK)
	a.request(http.MethodPost, "/api/v1/receipts", reader.Plaintext, "", receiptBody("REC-API", contactID, bankID, invoice.ID, false), http.StatusForbidden)
	a.request(http.MethodGet, "/api/v1/receipts", invoicesOnly.Plaintext, "", "", http.StatusForbidden)

	created := readData[receiptResource](t, a.request(http.MethodPost, "/api/v1/receipts", writer.Plaintext, "", receiptBody("REC-API", contactID, bankID, invoice.ID, false), http.StatusCreated))
	if created.Status != "draft" || created.AmountCents != 25000 || len(created.Applications) != 1 || created.Applications[0].AmountCents != 10000 || created.UnappliedCents != 15000 {
		t.Fatalf("draft receipt = %+v", created)
	}
	shown := readData[receiptResource](t, a.request(http.MethodGet, "/api/v1/receipts/"+itoa(created.ID), sales.Plaintext, "", "", http.StatusOK))
	if shown.ID != created.ID || shown.ReceiptDate != "2026-05-02" {
		t.Fatalf("show = %+v", shown)
	}

	row := bankingRecord(t, a, ledger.CollectionCustomerReceipts, created.ID)
	token := leaseStaffRecord(t, a, editlock.ResourceCustomerReceipts, row.Id, "receipt")
	const message = "This receipt is being edited by someone else in LineLedger. Try again shortly."
	assertMachineLocked(t, a, http.MethodPost, "/api/v1/receipts/"+itoa(created.ID)+"/post", writer.Plaintext, "", message, token)
	a.request(http.MethodPost, "/api/lineledger/edit-locks/release", a.token, "", `{"token":"`+token+`"}`, 204)

	posted := readData[receiptResource](t, a.request(http.MethodPost, "/api/v1/receipts/"+itoa(created.ID)+"/post", writer.Plaintext, "", "", http.StatusOK))
	if posted.Status != "posted" || posted.JournalEntryID == nil || posted.UnappliedCents != 15000 {
		t.Fatalf("posted = %+v", posted)
	}
	partial := readData[invoiceResource](t, a.request(http.MethodGet, "/api/v1/invoices/"+itoa(invoice.ID), invoicesOnly.Plaintext, "", "", http.StatusOK))
	if partial.Status != "partial" || partial.AmountPaidCents != 10000 {
		t.Fatalf("applied invoice = %+v", partial)
	}
	// Mirrors ReceiptPoster::repost: the same receipt number and journal stay posted.
	repostedReceipt := readData[receiptResource](t, a.request(http.MethodPatch, "/api/v1/receipts/"+itoa(created.ID), writer.Plaintext, "", receiptBody("REC-API", contactID, bankID, invoice.ID, false), http.StatusOK))
	if repostedReceipt.Status != "posted" || repostedReceipt.JournalEntryID == nil || *repostedReceipt.JournalEntryID != *posted.JournalEntryID {
		t.Fatalf("receipt repost = %+v", repostedReceipt)
	}

	voided := readData[receiptResource](t, a.request(http.MethodDelete, "/api/v1/receipts/"+itoa(created.ID), writer.Plaintext, "", "", http.StatusOK))
	if voided.Status != "void" {
		t.Fatalf("void status = %s", voided.Status)
	}
	restored := readData[invoiceResource](t, a.request(http.MethodGet, "/api/v1/invoices/"+itoa(invoice.ID), invoicesOnly.Plaintext, "", "", http.StatusOK))
	if restored.Status != "posted" || restored.AmountPaidCents != 0 {
		t.Fatalf("voided receipt left invoice = %+v", restored)
	}

	draft := readData[receiptResource](t, a.request(http.MethodPost, "/api/v1/receipts", writer.Plaintext, "", receiptBody("REC-DRAFT", contactID, bankID, 0, false), http.StatusCreated))
	a.request(http.MethodDelete, "/api/v1/receipts/"+itoa(draft.ID), writer.Plaintext, "", "", http.StatusNoContent)
	listed := a.request(http.MethodGet, "/api/v1/receipts?search=REC-API&status=void&sort=receipt_no", reader.Plaintext, "", "", http.StatusOK)
	if !strings.Contains(listed.Body.String(), `"receipt_no":"REC-API"`) {
		t.Fatalf("filtered list = %s", listed.Body.String())
	}
	over := a.request(http.MethodPost, "/api/v1/receipts", writer.Plaintext, "",
		`{"post":false,"contact_id":`+itoa(contactID)+`,"receipt_date":"2026-05-02","deposit_to_account_id":1000,"amount_cents":100,"applications":[{"invoice_id":`+itoa(invoice.ID)+`,"amount_cents":200}]}`,
		http.StatusUnprocessableEntity)
	if !strings.Contains(over.Body.String(), "applications") {
		t.Fatalf("over-apply body = %s", over.Body.String())
	}
}

func TestSalesOrdersV1FulfillCancelAndEditLock(t *testing.T) {
	a := newAPITest(t)
	writer := a.issue(a.path, a.token, `["sales-orders:write"]`)
	reader := a.issue(a.path, a.token, `["sales-orders:read"]`)
	invoicesOnly := a.issue(a.path, a.token, `["invoices:write"]`)
	customer := setupInvoiceBooks(t, a)
	contactID := int64(customer.GetInt("public_id"))

	a.request(http.MethodPost, "/api/v1/sales-orders", reader.Plaintext, "", salesOrderBody(contactID, "2"), http.StatusForbidden)
	a.request(http.MethodGet, "/api/v1/sales-orders", invoicesOnly.Plaintext, "", "", http.StatusForbidden)
	created := readData[salesOrderResource](t, a.request(http.MethodPost, "/api/v1/sales-orders", writer.Plaintext, "", salesOrderBody(contactID, "2"), http.StatusCreated))
	if created.Status != "open" || created.OrderNo == "" || created.TotalCents != 20000 || created.Lines[0].QtyOrdered != "2.0000" || created.Lines[0].QtyBackordered != "2.0000" {
		t.Fatalf("created = %+v", created)
	}
	row := bankingRecord(t, a, ledger.CollectionSalesOrders, created.ID)
	token := leaseStaffRecord(t, a, editlock.ResourceSalesOrders, row.Id, "sales order")
	assertMachineLocked(t, a, http.MethodPost, "/api/v1/sales-orders/"+itoa(created.ID)+"/cancel", writer.Plaintext, "", "This sales order is being edited by someone else in LineLedger. Try again shortly.", token)
	a.request(http.MethodPost, "/api/lineledger/edit-locks/release", a.token, "", `{"token":"`+token+`"}`, 204)

	invoice := readData[invoiceResource](t, a.request(http.MethodPost, "/api/v1/sales-orders/"+itoa(created.ID)+"/fulfill", writer.Plaintext, "",
		`{"lines":{"`+itoa(created.Lines[0].ID)+`":"1"}}`, http.StatusCreated))
	if invoice.Status != "draft" || invoice.TotalCents != 10000 || invoice.SalesOrderID == nil || *invoice.SalesOrderID != created.ID {
		t.Fatalf("fulfillment invoice = %+v", invoice)
	}
	partial := readData[salesOrderResource](t, a.request(http.MethodGet, "/api/v1/sales-orders/"+itoa(created.ID), reader.Plaintext, "", "", http.StatusOK))
	if partial.Status != "partial" || partial.Lines[0].QtyInvoiced != "1.0000" || partial.Lines[0].QtyBackordered != "1.0000" {
		t.Fatalf("partial = %+v line=%+v", partial, partial.Lines[0])
	}
	a.request(http.MethodPatch, "/api/v1/sales-orders/"+itoa(created.ID), writer.Plaintext, "", salesOrderBody(contactID, "3"), http.StatusConflict)
	_ = readData[invoiceResource](t, a.request(http.MethodPost, "/api/v1/sales-orders/"+itoa(created.ID)+"/fulfill", writer.Plaintext, "",
		`{"lines":{"`+itoa(created.Lines[0].ID)+`":"1"}}`, http.StatusCreated))
	closed := readData[salesOrderResource](t, a.request(http.MethodGet, "/api/v1/sales-orders/"+itoa(created.ID), reader.Plaintext, "", "", http.StatusOK))
	if closed.Status != "closed" {
		t.Fatalf("closed = %+v", closed)
	}
	a.request(http.MethodPost, "/api/v1/sales-orders/"+itoa(created.ID)+"/cancel", writer.Plaintext, "", "", http.StatusConflict)
	a.request(http.MethodDelete, "/api/v1/sales-orders/"+itoa(created.ID), writer.Plaintext, "", "", http.StatusConflict)

	open := readData[salesOrderResource](t, a.request(http.MethodPost, "/api/v1/sales-orders", writer.Plaintext, "", salesOrderBody(contactID, "1"), http.StatusCreated))
	cancelled := readData[salesOrderResource](t, a.request(http.MethodPost, "/api/v1/sales-orders/"+itoa(open.ID)+"/cancel", writer.Plaintext, "", "", http.StatusOK))
	if cancelled.Status != "cancelled" {
		t.Fatalf("cancelled = %+v", cancelled)
	}
	a.request(http.MethodDelete, "/api/v1/sales-orders/"+itoa(open.ID), writer.Plaintext, "", "", http.StatusNoContent)
}

func TestBillsAndPaymentsV1PostVoidFXAndAbility(t *testing.T) {
	a := newAPITest(t)
	bills := a.issue(a.path, a.token, `["bills:write"]`)
	payments := a.issue(a.path, a.token, `["bill-payments:write"]`)
	reader := a.issue(a.path, a.token, `["bills:read"]`)
	setupInvoiceBooks(t, a)
	ap := a.bankRecAccount(a.company.Id, 2000, "2000", "Accounts Payable", "liability", "accounts_payable", "credit", "")
	ap.Set("is_system", true)
	if err := a.app.Save(ap); err != nil {
		t.Fatal(err)
	}
	expense := a.bankRecAccount(a.company.Id, 6000, "6000", "Supplies", "expense", "expense", "debit", "")
	bank := a.bankRecAccount(a.company.Id, 1000, "1000", "Chequing", "asset", "bank", "debit", "")
	usd := a.bankRecAccount(a.company.Id, 1010, "1010", "USD Bank", "asset", "bank", "debit", "USD")
	vendor := a.save(ledger.CollectionContacts, map[string]any{
		"public_id": int64(701), "company": a.company.Id, "display_name": "Office Store",
		"is_vendor": true, "is_active": true,
	})
	vendorID := int64(vendor.GetInt("public_id"))

	a.request(http.MethodPost, "/api/v1/bills", payments.Plaintext, "", billBody(vendorID, int64(expense.GetInt("public_id")), false), http.StatusForbidden)
	created := readData[billResource](t, a.request(http.MethodPost, "/api/v1/bills", bills.Plaintext, "", billBody(vendorID, int64(expense.GetInt("public_id")), false), http.StatusCreated))
	if created.Status != "draft" || created.BillType != "vendor" || created.TotalCents != 10000 {
		t.Fatalf("draft bill = %+v", created)
	}
	row := bankingRecord(t, a, ledger.CollectionBills, created.ID)
	token := leaseStaffRecord(t, a, editlock.ResourceBills, row.Id, "bill")
	assertMachineLocked(t, a, http.MethodPost, "/api/v1/bills/"+itoa(created.ID)+"/post", bills.Plaintext, "", "This bill is being edited by someone else in LineLedger. Try again shortly.", token)
	a.request(http.MethodPost, "/api/lineledger/edit-locks/release", a.token, "", `{"token":"`+token+`"}`, 204)

	posted := readData[billResource](t, a.request(http.MethodPost, "/api/v1/bills/"+itoa(created.ID)+"/post", bills.Plaintext, "", "", http.StatusOK))
	if posted.Status != "posted" || posted.JournalEntryID == nil {
		t.Fatalf("posted bill = %+v", posted)
	}
	a.request(http.MethodPost, "/api/v1/bill-payments", bills.Plaintext, "", billPaymentBody(vendorID, int64(bank.GetInt("public_id")), created.ID, false), http.StatusForbidden)
	payDraft := readData[billPaymentResource](t, a.request(http.MethodPost, "/api/v1/bill-payments", payments.Plaintext, "", billPaymentBody(vendorID, int64(bank.GetInt("public_id")), created.ID, false), http.StatusCreated))
	if payDraft.Status != "draft" || len(payDraft.Applications) != 1 || payDraft.Applications[0].AmountCents != 4000 {
		t.Fatalf("draft payment = %+v", payDraft)
	}
	payRow := bankingRecord(t, a, ledger.CollectionBillPayments, payDraft.ID)
	payToken := leaseStaffRecord(t, a, editlock.ResourceBillPayments, payRow.Id, "bill payment")
	assertMachineLocked(t, a, http.MethodPost, "/api/v1/bill-payments/"+itoa(payDraft.ID)+"/post", payments.Plaintext, "", "This bill payment is being edited by someone else in LineLedger. Try again shortly.", payToken)
	a.request(http.MethodPost, "/api/lineledger/edit-locks/release", a.token, "", `{"token":"`+payToken+`"}`, 204)

	paid := readData[billPaymentResource](t, a.request(http.MethodPost, "/api/v1/bill-payments/"+itoa(payDraft.ID)+"/post", payments.Plaintext, "", "", http.StatusOK))
	if paid.Status != "posted" || paid.JournalEntryID == nil {
		t.Fatalf("posted payment = %+v", paid)
	}
	partial := readData[billResource](t, a.request(http.MethodGet, "/api/v1/bills/"+itoa(created.ID), reader.Plaintext, "", "", http.StatusOK))
	if partial.Status != "partial" || partial.AmountPaidCents != 4000 {
		t.Fatalf("partial bill = %+v", partial)
	}
	voidedPay := readData[billPaymentResource](t, a.request(http.MethodDelete, "/api/v1/bill-payments/"+itoa(payDraft.ID), payments.Plaintext, "", "", http.StatusOK))
	if voidedPay.Status != "void" {
		t.Fatalf("void payment = %+v", voidedPay)
	}
	voidedBill := readData[billResource](t, a.request(http.MethodDelete, "/api/v1/bills/"+itoa(created.ID), bills.Plaintext, "", "", http.StatusOK))
	if voidedBill.Status != "void" {
		t.Fatalf("void bill = %+v", voidedBill)
	}

	_ = a.save(ledger.CollectionContacts, map[string]any{
		"public_id": int64(702), "company": a.company.Id, "display_name": "USD Vendor",
		"is_vendor": true, "is_active": true, "currency_code": "USD",
	})
	fxBody := `{"post":true,"contact_id":702,"bill_date":"2026-05-01","lines":[{"account_id":6000,"description":"Supplies","quantity":"1","unit_price_cents":10000}]}`
	fx := a.requestWithHeaders(http.MethodPost, "/api/v1/bills", bills.Plaintext, nil, fxBody, http.StatusUnprocessableEntity)
	if !strings.Contains(strings.ToLower(fx.Body.String()), "currency") && !strings.Contains(fx.Body.String(), "document") && !strings.Contains(strings.ToLower(fx.Body.String()), "rate") {
		t.Fatalf("foreign bill body = %s", fx.Body.String())
	}
	usdPay := a.request(http.MethodPost, "/api/v1/bill-payments", payments.Plaintext, "",
		`{"post":false,"contact_id":`+itoa(vendorID)+`,"payment_date":"2026-05-03","paid_from_account_id":`+itoa(int64(usd.GetInt("public_id")))+`,"amount_cents":1000}`,
		http.StatusUnprocessableEntity)
	if !strings.Contains(strings.ToLower(usdPay.Body.String()), "currency") && !strings.Contains(usdPay.Body.String(), "document") {
		t.Fatalf("usd payment body = %s", usdPay.Body.String())
	}

	idemBody := strings.Replace(billBody(vendorID, int64(expense.GetInt("public_id")), false), "BILL-API", "BILL-IDEM", 1)
	first := readData[billResource](t, a.requestWithHeaders(http.MethodPost, "/api/v1/bills", bills.Plaintext, map[string]string{"Idempotency-Key": "bill-1"}, idemBody, http.StatusCreated))
	second := readData[billResource](t, a.requestWithHeaders(http.MethodPost, "/api/v1/bills", bills.Plaintext, map[string]string{"Idempotency-Key": "bill-1"}, idemBody, http.StatusCreated))
	if first.ID != second.ID {
		t.Fatalf("idempotent create = %d then %d", first.ID, second.ID)
	}
	_ = bank
}

func TestTransfersV1PostVoidAndHomeCurrency(t *testing.T) {
	a := newAPITest(t)
	writer := a.issue(a.path, a.token, `["transfers:write"]`)
	reader := a.issue(a.path, a.token, `["transfers:read"]`)
	deposits := a.issue(a.path, a.token, `["deposits:write"]`)
	from := a.bankRecAccount(a.company.Id, 1000, "1000", "Chequing", "asset", "bank", "debit", "")
	to := a.bankRecAccount(a.company.Id, 1010, "1010", "Savings", "asset", "bank", "debit", "")
	usd := a.bankRecAccount(a.company.Id, 1020, "1020", "USD", "asset", "bank", "debit", "USD")

	a.request(http.MethodGet, "/api/v1/transfers", deposits.Plaintext, "", "", http.StatusForbidden)
	a.request(http.MethodPost, "/api/v1/transfers", reader.Plaintext, "", transferBody(from.GetInt("public_id"), to.GetInt("public_id"), 5000, 5000, false), http.StatusForbidden)
	created := readData[transferResource](t, a.request(http.MethodPost, "/api/v1/transfers", writer.Plaintext, "", transferBody(from.GetInt("public_id"), to.GetInt("public_id"), 5000, 5000, false), http.StatusCreated))
	if created.Status != "draft" || created.HomeAmountCents != nil || created.FromAmountCents != 5000 {
		t.Fatalf("draft transfer = %+v", created)
	}
	row := bankingRecord(t, a, ledger.CollectionTransfers, created.ID)
	token := leaseStaffRecord(t, a, editlock.ResourceTransfers, row.Id, "transfer")
	assertMachineLocked(t, a, http.MethodPost, "/api/v1/transfers/"+itoa(created.ID)+"/post", writer.Plaintext, "", "This transfer is being edited by someone else in LineLedger. Try again shortly.", token)
	a.request(http.MethodPost, "/api/lineledger/edit-locks/release", a.token, "", `{"token":"`+token+`"}`, 204)

	posted := readData[transferResource](t, a.request(http.MethodPost, "/api/v1/transfers/"+itoa(created.ID)+"/post", writer.Plaintext, "", "", http.StatusOK))
	if posted.Status != "posted" || posted.JournalEntryID == nil || posted.HomeAmountCents == nil || *posted.HomeAmountCents != 5000 {
		t.Fatalf("posted transfer = %+v", posted)
	}
	entry, err := a.app.FindFirstRecordByFilter(ledger.CollectionJournalEntries, "company = {:company} && public_id = {:id}", dbx.Params{
		"company": a.company.Id, "id": *posted.JournalEntryID,
	})
	if err != nil {
		t.Fatal(err)
	}
	lines, err := a.app.FindRecordsByFilter(ledger.CollectionJournalLines, "journal_entry = {:entry}", "line_order", 0, 0, dbx.Params{"entry": entry.Id})
	if err != nil {
		t.Fatal(err)
	}
	assertAPIJournalLeg(t, lines, to.Id, 5000, 0)
	assertAPIJournalLeg(t, lines, from.Id, 0, 5000)
	a.request(http.MethodPatch, "/api/v1/transfers/"+itoa(created.ID), writer.Plaintext, "", transferBody(from.GetInt("public_id"), to.GetInt("public_id"), 6000, 6000, false), http.StatusConflict)
	voided := readData[transferResource](t, a.request(http.MethodDelete, "/api/v1/transfers/"+itoa(created.ID), writer.Plaintext, "", "", http.StatusOK))
	if voided.Status != "void" {
		t.Fatalf("void transfer = %+v", voided)
	}
	a.request(http.MethodPost, "/api/v1/transfers", writer.Plaintext, "", transferBody(from.GetInt("public_id"), to.GetInt("public_id"), 5000, 4000, false), http.StatusUnprocessableEntity)
	a.request(http.MethodPost, "/api/v1/transfers", writer.Plaintext, "", transferBody(usd.GetInt("public_id"), to.GetInt("public_id"), 5000, 5000, false), http.StatusUnprocessableEntity)
	draft := readData[transferResource](t, a.request(http.MethodPost, "/api/v1/transfers", writer.Plaintext, "", transferBody(from.GetInt("public_id"), to.GetInt("public_id"), 1000, 1000, false), http.StatusCreated))
	a.request(http.MethodDelete, "/api/v1/transfers/"+itoa(draft.ID), writer.Plaintext, "", "", http.StatusNoContent)
	listed := a.request(http.MethodGet, "/api/v1/transfers?search="+posted.TransferNo+"&status=void", reader.Plaintext, "", "", http.StatusOK)
	if !strings.Contains(listed.Body.String(), posted.TransferNo) {
		t.Fatalf("filtered transfers = %s", listed.Body.String())
	}
}

func receiptBody(number string, contactID, accountID, invoiceID int64, post bool) string {
	flag := "false"
	if post {
		flag = "true"
	}
	apps := "[]"
	if invoiceID > 0 {
		apps = `[{"invoice_id":` + itoa(invoiceID) + `,"amount_cents":10000}]`
	}
	return `{"post":` + flag + `,"receipt_no":"` + number + `","contact_id":` + itoa(contactID) + `,"receipt_date":"2026-05-02","deposit_to_account_id":` + itoa(accountID) + `,"amount_cents":25000,"memo":"May","applications":` + apps + `}`
}

func salesOrderBody(contactID int64, quantity string) string {
	return `{"contact_id":` + itoa(contactID) + `,"order_date":"2026-05-01","expected_date":"2026-05-15","memo":"Order","customer_message":"Thanks","lines":[{"account_id":4000,"description":"Work","quantity":"` + quantity + `","unit_price_cents":10000}]}`
}

func billBody(contactID, accountID int64, post bool) string {
	flag := "false"
	if post {
		flag = "true"
	}
	return `{"post":` + flag + `,"bill_no":"BILL-API","contact_id":` + itoa(contactID) + `,"bill_date":"2026-05-01","due_date":"2026-05-31","vendor_reference":"V-1","memo":"Supplies","lines":[{"account_id":` + itoa(accountID) + `,"description":"Paper","quantity":"1","unit_price_cents":10000}]}`
}

func billPaymentBody(contactID, accountID, billID int64, post bool) string {
	flag := "false"
	if post {
		flag = "true"
	}
	return `{"post":` + flag + `,"payment_no":"PAY-API","contact_id":` + itoa(contactID) + `,"payment_date":"2026-05-03","paid_from_account_id":` + itoa(accountID) + `,"amount_cents":4000,"memo":"Part","applications":[{"bill_id":` + itoa(billID) + `,"amount_cents":4000}]}`
}

func transferBody(fromID, toID int, fromAmount, toAmount int64, post bool) string {
	flag := "false"
	if post {
		flag = "true"
	}
	return `{"post":` + flag + `,"from_account_id":` + itoa(int64(fromID)) + `,"to_account_id":` + itoa(int64(toID)) + `,"transfer_date":"2026-05-04","from_amount_cents":` + itoa(fromAmount) + `,"to_amount_cents":` + itoa(toAmount) + `,"memo":"Move"}`
}

// Mirrors FulfillSalesOrder going through SaveInvoice, whose
// resolveCurrencyCode defaults to the customer's currency: fulfilling a USD
// customer's order makes a USD invoice, not a home-currency one.
func TestSalesOrderFulfillmentInvoiceUsesCustomerCurrency(t *testing.T) {
	a := newAPITest(t)
	writer := a.issue(a.path, a.token, `["sales-orders:write"]`)
	setupInvoiceBooks(t, a)
	usdCustomer := a.save(ledger.CollectionContacts, map[string]any{
		"public_id": int64(611), "company": a.company.Id, "display_name": "USD Customer",
		"is_customer": true, "is_active": true, "currency_code": "USD",
	})
	order := readData[salesOrderResource](t, a.request(http.MethodPost, "/api/v1/sales-orders", writer.Plaintext, "",
		salesOrderBody(int64(usdCustomer.GetInt("public_id")), "1"), http.StatusCreated))
	invoice := readData[invoiceResource](t, a.request(http.MethodPost, "/api/v1/sales-orders/"+itoa(order.ID)+"/fulfill", writer.Plaintext, "",
		`{"lines":{"`+itoa(order.Lines[0].ID)+`":"1"}}`, http.StatusCreated))
	if got := bankingRecord(t, a, ledger.CollectionInvoices, invoice.ID).GetString("currency_code"); got != "USD" {
		t.Fatalf("fulfillment invoice currency = %q, want USD", got)
	}
}
