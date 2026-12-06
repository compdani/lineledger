package apiv1

import (
	"context"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"net/http"
	"strings"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/ledger"
)

// TestPostedDocumentRepostKeepsJournalAndLocks mirrors
// tests/Feature/Api/V1/InvoiceLifecycleTest.php "reposts a posted invoice in place via update"
// and InvoicePoster::repost lock-date, reconciliation, and filed-period checks.
func TestPostedDocumentRepostKeepsJournalAndLocks(t *testing.T) {
	a := newAPITest(t)
	writer := a.issue(a.path, a.token, `["invoices:write","bills:write","bill-payments:write"]`)
	customer := setupInvoiceBooks(t, a)
	expense := a.bankRecAccount(a.company.Id, 6000, "6000", "Supplies", "expense", "expense", "debit", "")
	bank := a.bankRecAccount(a.company.Id, 1000, "1000", "Chequing", "asset", "bank", "debit", "")
	ap := a.bankRecAccount(a.company.Id, 2000, "2000", "Accounts Payable", "liability", "accounts_payable", "credit", "")
	ap.Set("is_system", true)
	if err := a.app.Save(ap); err != nil {
		t.Fatal(err)
	}
	vendor := a.save(ledger.CollectionContacts, map[string]any{
		"public_id": int64(701), "company": a.company.Id, "display_name": "Office Store",
		"is_vendor": true, "is_active": true,
	})
	contactID := customer.GetInt("public_id")

	posted := readData[invoiceResource](t, a.request(http.MethodPost, "/api/v1/invoices", writer.Plaintext, "", invoiceBody("INV-REPOST", contactID, true), http.StatusCreated))
	if posted.JournalEntryID == nil || posted.Status != "posted" || posted.TotalCents != 25000 {
		t.Fatalf("posted invoice = %+v", posted)
	}
	changed := strings.Replace(invoiceBody("INV-REPOST", contactID, false), `"unit_price_cents":25000`, `"unit_price_cents":12300`, 1)
	reposted := readData[invoiceResource](t, a.request(http.MethodPatch, "/api/v1/invoices/"+itoa(posted.ID), writer.Plaintext, "", changed, http.StatusOK))
	if reposted.Status != "posted" || reposted.TotalCents != 12300 || reposted.JournalEntryID == nil || *reposted.JournalEntryID != *posted.JournalEntryID {
		t.Fatalf("repost kept neither the journal nor the new total: %+v", reposted)
	}
	entry, err := a.app.FindFirstRecordByFilter(ledger.CollectionJournalEntries, "company = {:company} && public_id = {:id}", dbx.Params{
		"company": a.company.Id, "id": *reposted.JournalEntryID,
	})
	if err != nil {
		t.Fatal(err)
	}
	lines, err := a.app.FindRecordsByFilter(ledger.CollectionJournalLines, "journal_entry = {:entry}", "line_order", 0, 0, dbx.Params{"entry": entry.Id})
	if err != nil || len(lines) < 2 {
		t.Fatalf("repost lines = %d err=%v", len(lines), err)
	}
	var arDebit int64
	for _, line := range lines {
		if line.GetInt("debit_cents") > 0 && line.GetString("account") != "" {
			if line.GetInt("debit_cents") == 12300 {
				arDebit = 12300
			}
		}
	}
	if arDebit != 12300 {
		t.Fatalf("rebuilt AR debit = %d, want 12300", arDebit)
	}

	a.company.Set("lock_date", "2026-05-01")
	if err := a.app.Save(a.company); err != nil {
		t.Fatal(err)
	}
	locked := a.request(http.MethodPatch, "/api/v1/invoices/"+itoa(posted.ID), writer.Plaintext, "", changed, http.StatusUnprocessableEntity)
	if !strings.Contains(locked.Body.String(), "locked") {
		t.Fatalf("lock date body = %s", locked.Body.String())
	}
	a.company.Set("lock_date", "")
	if err := a.app.Save(a.company); err != nil {
		t.Fatal(err)
	}

	recon := a.save("bank_reconciliations", map[string]any{
		"public_id": int64(1), "company": a.company.Id, "account": bank.Id,
		"statement_date": "2026-05-31", "status": "completed", "completed_at": time.Now().UTC(),
	})
	lines[0].Set("bank_reconciliation", recon.Id)
	if err := a.app.Save(lines[0]); err != nil {
		t.Fatal(err)
	}
	blocked := a.request(http.MethodPatch, "/api/v1/invoices/"+itoa(posted.ID), writer.Plaintext, "", strings.Replace(changed, "12300", "12400", 1), http.StatusUnprocessableEntity)
	if !strings.Contains(blocked.Body.String(), "reconciled") {
		t.Fatalf("reconciliation body = %s", blocked.Body.String())
	}
	lines[0].Set("bank_reconciliation", "")
	if err := a.app.Save(lines[0]); err != nil {
		t.Fatal(err)
	}

	liability := a.bankRecAccount(a.company.Id, 2200, "2200", "GST Payable", "liability", "tax_payable", "credit", "")
	agency := a.save(ledger.CollectionTaxAgencies, map[string]any{
		"public_id": int64(1), "company": a.company.Id, "name": "State Revenue",
		"liability_account": liability.Id, "is_active": true,
	})
	code := a.save(ledger.CollectionTaxCodes, map[string]any{
		"public_id": int64(1), "company": a.company.Id, "tax_agency": agency.Id,
		"code": "GST", "name": "GST", "rate": "5", "is_active": true, "applies_to": "both",
	})
	lines[0].Set("tax_code", code.Id)
	if err := a.app.Save(lines[0]); err != nil {
		t.Fatal(err)
	}
	a.save(ledger.CollectionTaxReturns, map[string]any{
		"public_id": int64(1), "company": a.company.Id, "tax_agency": agency.Id,
		"period_start": "2026-05-01", "period_end": "2026-05-31", "status": "filed", "filed_at": time.Now().UTC(),
	})
	filed := a.request(http.MethodPatch, "/api/v1/invoices/"+itoa(posted.ID), writer.Plaintext, "", changed, http.StatusUnprocessableEntity)
	if !strings.Contains(filed.Body.String(), "filed") {
		t.Fatalf("filed period body = %s", filed.Body.String())
	}

	// Bill terms set the due date and item and tax codes survive draft saves.
	// Mirrors SaveBill::resolveDueDate and StoreBillRequest item lines.
	employee := a.save(ledger.CollectionContacts, map[string]any{
		"public_id": int64(801), "company": a.company.Id, "display_name": "Ada Rep",
		"is_employee": true, "is_active": true,
	})
	terms := a.save("payment_terms", map[string]any{
		"public_id": int64(7), "company": a.company.Id, "name": "Net 30", "days": 30, "is_active": true,
	})
	// Mirrors StoreInvoiceRequest sales_rep_id and terms_id. An omitted due date
	// comes from the term. form_style_id is a company style reference.
	style := a.save(ledger.CollectionFormStyles, map[string]any{
		"public_id": int64(3), "company": a.company.Id, "name": "Modern", "layout": "airy",
		"show_logo": true, "accent_color": "#2563eb", "is_active": true, "is_default": false,
	})
	repBody := `{"post":false,"contact_id":` + itoa(int64(contactID)) + `,"sales_rep_id":801,"invoice_date":"2026-05-01","terms_id":7,"form_style_id":3,"lines":[{"account_id":4000,"quantity":"1","unit_price_cents":1000}]}`
	withRep := readData[invoiceResource](t, a.request(http.MethodPost, "/api/v1/invoices", writer.Plaintext, "", repBody, http.StatusCreated))
	if withRep.SalesRepID == nil || *withRep.SalesRepID != 801 || withRep.TermsID == nil || *withRep.TermsID != 7 || withRep.DueDate != "2026-05-31" ||
		withRep.FormStyleID == nil || *withRep.FormStyleID != 3 {
		t.Fatalf("sales rep, terms and form style = %+v", withRep)
	}
	_ = style
	refusedStyle := a.request(http.MethodPost, "/api/v1/invoices", writer.Plaintext, "",
		`{"post":false,"contact_id":501,"invoice_date":"2026-05-01","form_style_id":999,"lines":[{"account_id":4000,"quantity":"1","unit_price_cents":100}]}`,
		http.StatusUnprocessableEntity)
	if !strings.Contains(refusedStyle.Body.String(), "form_style") && !strings.Contains(refusedStyle.Body.String(), "invalid") {
		t.Fatalf("form style = %s", refusedStyle.Body.String())
	}
	_ = employee
	item := a.save(ledger.CollectionItems, map[string]any{
		"public_id": int64(9), "company": a.company.Id, "name": "Paper", "type": "service", "is_active": true,
	})
	billBody := `{"post":true,"contact_id":701,"bill_date":"2026-05-01","terms_id":` + itoa(int64(terms.GetInt("public_id"))) +
		`,"lines":[{"account_id":` + itoa(int64(expense.GetInt("public_id"))) + `,"description":"Paper","quantity":"1","unit_price_cents":8000,"item_id":` + itoa(int64(item.GetInt("public_id"))) + `}]}`
	bill := readData[billResource](t, a.request(http.MethodPost, "/api/v1/bills", writer.Plaintext, "", billBody, http.StatusCreated))
	if bill.DueDate != "2026-05-31" || bill.TermsID == nil || *bill.TermsID != int64(terms.GetInt("public_id")) || bill.Lines[0].ItemID == nil || *bill.Lines[0].ItemID != int64(item.GetInt("public_id")) {
		t.Fatalf("bill terms/item = %+v line=%+v", bill, bill.Lines[0])
	}
	taxed := readData[billResource](t, a.request(http.MethodPost, "/api/v1/bills", writer.Plaintext, "",
		`{"post":false,"contact_id":701,"bill_date":"2026-04-30","lines":[{"account_id":6000,"quantity":"1","unit_price_cents":100,"tax_code_id":1}]}`,
		http.StatusCreated))
	if len(taxed.Lines) != 1 || taxed.Lines[0].TaxCodeID == nil || *taxed.Lines[0].TaxCodeID != 1 {
		t.Fatalf("bill tax code projection = %+v", taxed.Lines)
	}
	billJournal := *bill.JournalEntryID
	edited := strings.Replace(billBody, `"unit_price_cents":8000`, `"unit_price_cents":9000`, 1)
	edited = strings.Replace(edited, `"post":true`, `"post":false`, 1)
	billAgain := readData[billResource](t, a.request(http.MethodPatch, "/api/v1/bills/"+itoa(bill.ID), writer.Plaintext, "", edited, http.StatusOK))
	if billAgain.Status != "posted" || billAgain.TotalCents != 9000 || billAgain.JournalEntryID == nil || *billAgain.JournalEntryID != billJournal {
		t.Fatalf("bill repost = %+v", billAgain)
	}

	payBody := `{"post":true,"contact_id":701,"payment_date":"2026-05-03","paid_from_account_id":` + itoa(int64(bank.GetInt("public_id"))) +
		`,"amount_cents":4000,"applications":[{"bill_id":` + itoa(bill.ID) + `,"amount_cents":4000}]}`
	payment := readData[billPaymentResource](t, a.request(http.MethodPost, "/api/v1/bill-payments", writer.Plaintext, "", payBody, http.StatusCreated))
	payJournal := *payment.JournalEntryID
	payAgain := readData[billPaymentResource](t, a.request(http.MethodPatch, "/api/v1/bill-payments/"+itoa(payment.ID), writer.Plaintext, "", strings.Replace(payBody, `"post":true`, `"post":false`, 1), http.StatusOK))
	if payAgain.Status != "posted" || payAgain.JournalEntryID == nil || *payAgain.JournalEntryID != payJournal {
		t.Fatalf("payment repost = %+v", payAgain)
	}
	_ = vendor
}

// TestReceiptRefundsCardChequeAndDuplicate mirrors
// tests/Feature/Api/V1/RefundInvoiceTest.php, tests/Feature/Api/V1/RefundCreditMemoTest.php,
// and tests/Feature/Accounting/CreditMemoRefundTest.php cheque versus card handling.
func TestReceiptRefundsCardChequeAndDuplicate(t *testing.T) {
	a := newAPITest(t)
	invoices := a.issue(a.path, a.token, `["invoices:write"]`)
	receipts := a.issue(a.path, a.token, `["receipts:write"]`)
	memos := a.issue(a.path, a.token, `["credit-memos:write"]`)
	customer := setupInvoiceBooks(t, a)
	bank := a.bankRecAccount(a.company.Id, 1000, "1000", "Chequing", "asset", "bank", "debit", "")
	undeposited := a.bankRecAccount(a.company.Id, 1200, "1200", "Undeposited", "asset", "undeposited_funds", "debit", "")
	customer.Set("billing_line1", "45 Main Street")
	customer.Set("billing_city", "Chicago")
	customer.Set("billing_country", "us")
	if err := a.app.Save(customer); err != nil {
		t.Fatal(err)
	}
	contactID := int64(customer.GetInt("public_id"))

	invoice := readData[invoiceResource](t, a.request(http.MethodPost, "/api/v1/invoices", invoices.Plaintext, "", invoiceBody("INV-REF", int(contactID), true), http.StatusCreated))
	overpay := readData[receiptResource](t, a.request(http.MethodPost, "/api/v1/receipts", receipts.Plaintext, "",
		`{"post":true,"contact_id":`+itoa(contactID)+`,"receipt_date":"2026-05-02","deposit_to_account_id":`+itoa(int64(bank.GetInt("public_id")))+`,"amount_cents":30000,"applications":[{"invoice_id":`+itoa(invoice.ID)+`,"amount_cents":25000}]}`,
		http.StatusCreated))
	if overpay.UnappliedCents != 5000 || overpay.RefundedCents != 0 {
		t.Fatalf("overpayment = %+v", overpay)
	}
	refund := readData[receiptResource](t, a.request(http.MethodPost, "/api/v1/invoices/"+itoa(invoice.ID)+"/refund", invoices.Plaintext, "",
		`{"refunded_receipt_id":`+itoa(overpay.ID)+`,"refund_date":"2026-05-03","amount_cents":2000,"deposit_to_account_id":`+itoa(int64(undeposited.GetInt("public_id")))+`,"reference":"CARD-1"}`,
		http.StatusCreated))
	if refund.AmountCents != -2000 || refund.Status != "posted" || refund.RefundedReceiptID == nil || *refund.RefundedReceiptID != overpay.ID || refund.FromInvoiceID == nil || *refund.FromInvoiceID != invoice.ID || refund.UnappliedCents != 0 {
		t.Fatalf("card refund = %+v", refund)
	}
	source := readData[receiptResource](t, a.request(http.MethodGet, "/api/v1/receipts/"+itoa(overpay.ID), receipts.Plaintext, "", "", http.StatusOK))
	if source.RefundedCents != 2000 || source.UnappliedCents != 3000 {
		t.Fatalf("source after refund = %+v", source)
	}
	early := a.request(http.MethodPost, "/api/v1/invoices/"+itoa(invoice.ID)+"/refund", invoices.Plaintext, "",
		`{"refunded_receipt_id":`+itoa(overpay.ID)+`,"refund_date":"2026-05-01","amount_cents":100,"deposit_to_account_id":`+itoa(int64(undeposited.GetInt("public_id")))+`}`,
		http.StatusUnprocessableEntity)
	if !strings.Contains(early.Body.String(), "before the payment") {
		t.Fatalf("early refund = %s", early.Body.String())
	}

	// A payroll cheque already used the first number on this account.
	payroll, err := a.app.FindCollectionByNameOrId(ledger.CollectionPayrollCheques)
	if err != nil {
		t.Fatal(err)
	}
	used := core.NewRecord(payroll)
	used.Set("company", a.company.Id)
	used.Set("bank_account", bank.Id)
	used.Set("cheque_no", "1001")
	used.Set("public_id", 991)
	if err := a.app.SaveNoValidate(used); err != nil {
		t.Fatal(err)
	}
	keys := NewKeys(access.New())
	principal, err := keys.AuthenticateAPIKey(context.Background(), a.app, receipts.Plaintext)
	if err != nil {
		t.Fatal(err)
	}
	cheque, err := ledger.NewService(a.app, access.New()).RefundCustomerCredit(context.Background(), principal, a.company.Id, ledger.CustomerRefundInput{
		Method: "cheque", AmountCents: 3000, RefundDate: "2026-05-04", BankAccountID: int64(bank.GetInt("public_id")),
		RefundedReceiptID: overpay.ID, FromInvoiceID: invoice.ID,
	})
	if err != nil || cheque.Kind != "cheque" || cheque.ChequeID == 0 {
		t.Fatalf("cheque refund = %+v err=%v", cheque, err)
	}
	stored := bankingRecord(t, a, ledger.CollectionCheques, cheque.ChequeID)
	if cheque.ChequeNo != "1002" || stored.GetString("payee_line1") != "45 Main Street" ||
		stored.GetString("payee_city") != "Chicago" || stored.GetString("payee_country") != "US" {
		t.Fatalf("refund cheque defaults: %+v %v", cheque, stored.PublicExport())
	}
	held := a.request(http.MethodPost, "/api/v1/invoices/"+itoa(invoice.ID)+"/refund", invoices.Plaintext, "",
		`{"refunded_receipt_id":`+itoa(overpay.ID)+`,"refund_date":"2026-05-04","amount_cents":1,"deposit_to_account_id":`+itoa(int64(undeposited.GetInt("public_id")))+`}`,
		http.StatusUnprocessableEntity)
	if !strings.Contains(held.Body.String(), "cannot exceed") {
		t.Fatalf("duplicate refund = %s", held.Body.String())
	}

	a.save(ledger.CollectionContacts, map[string]any{
		"public_id": int64(802), "company": a.company.Id, "display_name": "Memo Rep",
		"is_employee": true, "is_active": true,
	})
	memoBody := strings.Replace(creditMemoBody("CM-REF", int(contactID), true), `"contact_id":`, `"sales_rep_id":802,"contact_id":`, 1)
	memo := readData[creditMemoResource](t, a.request(http.MethodPost, "/api/v1/credit-memos", memos.Plaintext, "", memoBody, http.StatusCreated))
	if memo.SalesRepID == nil || *memo.SalesRepID != 802 {
		t.Fatalf("credit memo sales rep = %+v", memo)
	}
	memoRefund := readData[receiptResource](t, a.request(http.MethodPost, "/api/v1/credit-memos/"+itoa(memo.ID)+"/refund", memos.Plaintext, "",
		`{"refund_date":"2026-05-02","amount_cents":10000,"deposit_to_account_id":`+itoa(int64(undeposited.GetInt("public_id")))+`}`,
		http.StatusCreated))
	if memoRefund.AmountCents != -10000 || memoRefund.CreditMemoID == nil || *memoRefund.CreditMemoID != memo.ID || memoRefund.Status != "posted" {
		t.Fatalf("credit memo refund = %+v", memoRefund)
	}
	shrunk := a.request(http.MethodPatch, "/api/v1/credit-memos/"+itoa(memo.ID), memos.Plaintext, "",
		`{"contact_id":501,"credit_memo_date":"2026-05-01","lines":[{"account_id":4000,"quantity":"1","unit_price_cents":5000}]}`,
		http.StatusUnprocessableEntity)
	if !strings.Contains(shrunk.Body.String(), "already been refunded") {
		t.Fatalf("shrink refunded memo = %s", shrunk.Body.String())
	}
	voidBlocked := a.request(http.MethodDelete, "/api/v1/credit-memos/"+itoa(memo.ID), memos.Plaintext, "", "", http.StatusUnprocessableEntity)
	if !strings.Contains(voidBlocked.Body.String(), "has been refunded") {
		t.Fatalf("void refunded memo = %s", voidBlocked.Body.String())
	}
}

// TestSalesOrderTaxTermsAndCompanyDate mirrors SaveSalesOrder tax and item
// storage and FulfillSalesOrder using the company timezone.
func TestSalesOrderTaxTermsAndCompanyDate(t *testing.T) {
	a := newAPITest(t)
	writer := a.issue(a.path, a.token, `["sales-orders:write"]`)
	customer := setupInvoiceBooks(t, a)
	a.company.Set("timezone", "Pacific/Kiritimati")
	if err := a.app.Save(a.company); err != nil {
		t.Fatal(err)
	}
	liability := a.bankRecAccount(a.company.Id, 2200, "2200", "GST Payable", "liability", "tax_payable", "credit", "")
	agency := a.save(ledger.CollectionTaxAgencies, map[string]any{
		"public_id": int64(1), "company": a.company.Id, "name": "State Revenue",
		"liability_account": liability.Id, "is_active": true,
	})
	code := a.save(ledger.CollectionTaxCodes, map[string]any{
		"public_id": int64(5), "company": a.company.Id, "tax_agency": agency.Id,
		"code": "GST", "name": "GST", "rate": "5", "is_active": true, "applies_to": "both",
	})
	terms := a.save("payment_terms", map[string]any{
		"public_id": int64(3), "company": a.company.Id, "name": "Net 15", "days": 15, "is_active": true,
	})
	item := a.save(ledger.CollectionItems, map[string]any{
		"public_id": int64(4), "company": a.company.Id, "name": "Labour", "type": "service", "is_active": true,
	})
	contactID := int64(customer.GetInt("public_id"))
	body := `{"contact_id":` + itoa(contactID) + `,"order_date":"2026-05-01","terms_id":` + itoa(int64(terms.GetInt("public_id"))) +
		`,"lines":[{"account_id":4000,"description":"Labour","quantity":"2","unit_price_cents":10000,"item_id":` + itoa(int64(item.GetInt("public_id"))) +
		`,"tax_code_id":` + itoa(int64(code.GetInt("public_id"))) + `}]}`
	order := readData[salesOrderResource](t, a.request(http.MethodPost, "/api/v1/sales-orders", writer.Plaintext, "", body, http.StatusCreated))
	if order.TermsID == nil || *order.TermsID != int64(terms.GetInt("public_id")) || order.TaxCents != 1000 || order.TotalCents != 21000 {
		t.Fatalf("sales order tax/terms = %+v", order)
	}
	if order.Lines[0].ItemID == nil || *order.Lines[0].ItemID != int64(item.GetInt("public_id")) || order.Lines[0].TaxCodeID == nil || order.Lines[0].LineTaxCents != 1000 {
		t.Fatalf("sales order line = %+v", order.Lines[0])
	}
	invoice := readData[invoiceResource](t, a.request(http.MethodPost, "/api/v1/sales-orders/"+itoa(order.ID)+"/fulfill", writer.Plaintext, "",
		`{"lines":{"`+itoa(order.Lines[0].ID)+`":"1"}}`, http.StatusCreated))
	wantDate := time.Now().In(mustLocation(t, "Pacific/Kiritimati")).Format("2006-01-02")
	if invoice.InvoiceDate != wantDate || invoice.DueDate != addISODate(t, wantDate, 15) || invoice.TaxCents != 500 || invoice.TotalCents != 10500 {
		t.Fatalf("fulfillment date/tax = %+v want date %s", invoice, wantDate)
	}
	if invoice.Lines[0].ItemID == nil || invoice.Lines[0].TaxCodeID == nil || *invoice.Lines[0].TaxCodeID != int64(code.GetInt("public_id")) || invoice.Lines[0].LineTaxCents != 500 {
		t.Fatalf("fulfillment line = %+v", invoice.Lines[0])
	}
	if invoice.TermsID == nil || *invoice.TermsID != int64(terms.GetInt("public_id")) {
		t.Fatalf("fulfillment terms = %+v", invoice.TermsID)
	}
}

func mustLocation(t *testing.T, name string) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation(name)
	if err != nil {
		t.Fatal(err)
	}
	return loc
}

func addISODate(t *testing.T, date string, days int) string {
	t.Helper()
	parsed, err := time.Parse("2006-01-02", date)
	if err != nil {
		t.Fatal(err)
	}
	return parsed.AddDate(0, 0, days).Format("2006-01-02")
}
