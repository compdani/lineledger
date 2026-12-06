package apiv1

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/compdani/lineledger/internal/editlock"
	"github.com/compdani/lineledger/internal/ledger"
)

// Mirrors ReceiptPoster::void: a refund that sits on a live deposit can't be
// voided until it comes off the deposit, and a voided receipt keeps its
// applications as history while the invoice it paid becomes open again.
func TestReceiptVoidRefundOnDepositAndKeptApplications(t *testing.T) {
	a := newAPITest(t)
	invoices := a.issue(a.path, a.token, `["invoices:write"]`)
	receipts := a.issue(a.path, a.token, `["receipts:write"]`)
	deposits := a.issue(a.path, a.token, `["deposits:write"]`)
	customer := setupInvoiceBooks(t, a)
	bank := a.bankRecAccount(a.company.Id, 1000, "1000", "Chequing", "asset", "bank", "debit", "")
	undeposited := a.bankRecAccount(a.company.Id, 1200, "1200", "Undeposited", "asset", "undeposited_funds", "debit", "")
	contactID := int64(customer.GetInt("public_id"))
	bankID := itoa(int64(bank.GetInt("public_id")))
	undepositedID := itoa(int64(undeposited.GetInt("public_id")))

	invoice := readData[invoiceResource](t, a.request(http.MethodPost, "/api/v1/invoices", invoices.Plaintext, "", invoiceBody("INV-RV-1", int(contactID), true), http.StatusCreated))
	overpay := readData[receiptResource](t, a.request(http.MethodPost, "/api/v1/receipts", receipts.Plaintext, "",
		`{"post":true,"contact_id":`+itoa(contactID)+`,"receipt_date":"2026-05-02","deposit_to_account_id":`+bankID+`,"amount_cents":30000,"applications":[{"invoice_id":`+itoa(invoice.ID)+`,"amount_cents":25000}]}`,
		http.StatusCreated))
	refund := readData[receiptResource](t, a.request(http.MethodPost, "/api/v1/invoices/"+itoa(invoice.ID)+"/refund", invoices.Plaintext, "",
		`{"refunded_receipt_id":`+itoa(overpay.ID)+`,"refund_date":"2026-05-03","amount_cents":2000,"deposit_to_account_id":`+undepositedID+`,"reference":"CARD-RV"}`,
		http.StatusCreated))

	deposit := readData[depositResource](t, a.request(http.MethodPost, "/api/v1/deposits", deposits.Plaintext, "",
		`{"post":true,"bank_account_id":`+bankID+`,"deposit_date":"2026-05-04","lines":[{"customer_receipt_id":`+itoa(refund.ID)+`}]}`,
		http.StatusCreated))

	blocked := a.request(http.MethodDelete, "/api/v1/receipts/"+itoa(refund.ID), receipts.Plaintext, "", "", http.StatusUnprocessableEntity)
	if !strings.Contains(blocked.Body.String(), "Remove it from the deposit first") {
		t.Fatalf("void of a deposited refund = %s", blocked.Body.String())
	}
	if got := readData[receiptResource](t, a.request(http.MethodGet, "/api/v1/receipts/"+itoa(refund.ID), receipts.Plaintext, "", "", http.StatusOK)); got.Status != "posted" {
		t.Fatalf("refund status after refused void = %q", got.Status)
	}

	// Off the deposit (deposit voided), the refund can be voided.
	a.request(http.MethodDelete, "/api/v1/deposits/"+itoa(deposit.ID), deposits.Plaintext, "", "", http.StatusOK)
	a.request(http.MethodDelete, "/api/v1/receipts/"+itoa(refund.ID), receipts.Plaintext, "", "", http.StatusOK)

	// A plain receipt fully paying a second invoice.
	second := readData[invoiceResource](t, a.request(http.MethodPost, "/api/v1/invoices", invoices.Plaintext, "", invoiceBody("INV-RV-2", int(contactID), true), http.StatusCreated))
	payment := readData[receiptResource](t, a.request(http.MethodPost, "/api/v1/receipts", receipts.Plaintext, "",
		`{"post":true,"contact_id":`+itoa(contactID)+`,"receipt_date":"2026-05-05","deposit_to_account_id":`+bankID+`,"amount_cents":25000,"applications":[{"invoice_id":`+itoa(second.ID)+`,"amount_cents":25000}]}`,
		http.StatusCreated))
	if paid := readData[invoiceResource](t, a.request(http.MethodGet, "/api/v1/invoices/"+itoa(second.ID), invoices.Plaintext, "", "", http.StatusOK)); paid.BalanceCents != 0 {
		t.Fatalf("second invoice before void = %+v", paid)
	}

	a.request(http.MethodDelete, "/api/v1/receipts/"+itoa(payment.ID), receipts.Plaintext, "", "", http.StatusOK)
	voided := readData[receiptResource](t, a.request(http.MethodGet, "/api/v1/receipts/"+itoa(payment.ID), receipts.Plaintext, "", "", http.StatusOK))
	if voided.Status != "void" || len(voided.Applications) != 1 || voided.Applications[0].InvoiceID != second.ID || voided.Applications[0].AmountCents != 25000 {
		t.Fatalf("voided receipt = %+v", voided)
	}
	reopened := readData[invoiceResource](t, a.request(http.MethodGet, "/api/v1/invoices/"+itoa(second.ID), invoices.Plaintext, "", "", http.StatusOK))
	if reopened.BalanceCents != 25000 || reopened.Status != "posted" {
		t.Fatalf("second invoice after receipt void = %+v", reopened)
	}
}

// Mirrors RefundInvoiceTest "answers 423 while the invoice or its payment is
// being edited": the route-bound invoice lease guards the refund too.
func TestInvoiceRefundRespectsTheInvoiceLease(t *testing.T) {
	a := newAPITest(t)
	invoices := a.issue(a.path, a.token, `["invoices:write"]`)
	receipts := a.issue(a.path, a.token, `["receipts:write"]`)
	customer := setupInvoiceBooks(t, a)
	bank := a.bankRecAccount(a.company.Id, 1000, "1000", "Chequing", "asset", "bank", "debit", "")
	undeposited := a.bankRecAccount(a.company.Id, 1200, "1200", "Undeposited", "asset", "undeposited_funds", "debit", "")
	contactID := int64(customer.GetInt("public_id"))

	invoice := readData[invoiceResource](t, a.request(http.MethodPost, "/api/v1/invoices", invoices.Plaintext, "", invoiceBody("INV-RL", int(contactID), true), http.StatusCreated))
	overpay := readData[receiptResource](t, a.request(http.MethodPost, "/api/v1/receipts", receipts.Plaintext, "",
		`{"post":true,"contact_id":`+itoa(contactID)+`,"receipt_date":"2026-05-02","deposit_to_account_id":`+itoa(int64(bank.GetInt("public_id")))+`,"amount_cents":30000,"applications":[{"invoice_id":`+itoa(invoice.ID)+`,"amount_cents":25000}]}`,
		http.StatusCreated))

	row := bankingRecord(t, a, ledger.CollectionInvoices, invoice.ID)
	token := leaseStaffRecord(t, a, editlock.ResourceInvoices, row.Id, "invoice")
	body := `{"refunded_receipt_id":` + itoa(overpay.ID) + `,"refund_date":"2026-05-03","amount_cents":2000,"deposit_to_account_id":` + itoa(int64(undeposited.GetInt("public_id"))) + `}`
	assertMachineLocked(t, a, http.MethodPost, "/api/v1/invoices/"+itoa(invoice.ID)+"/refund", invoices.Plaintext, body,
		"This invoice is being edited by someone else in LineLedger. Try again shortly.", token)
	if source := readData[receiptResource](t, a.request(http.MethodGet, "/api/v1/receipts/"+itoa(overpay.ID), receipts.Plaintext, "", "", http.StatusOK)); source.RefundedCents != 0 {
		t.Fatalf("refused refund still refunded %d", source.RefundedCents)
	}
}

func assertFieldError(t *testing.T, body []byte, field string) {
	t.Helper()
	var payload struct {
		Errors map[string][]string `json:"errors"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatalf("decode %s: %v", body, err)
	}
	if len(payload.Errors[field]) == 0 {
		t.Fatalf("errors.%s missing from %s", field, body)
	}
}

// Laravel reports these as FormRequest / ValidationException failures: 422
// with an errors object keyed by field (RefundInvoiceTest, RefundCreditMemoTest,
// InvoiceLifecycleTest, StoreInvoiceRequest's Rule::unique on invoice_no).
func TestDocumentValidationErrorsAreKeyedLikeLaravel(t *testing.T) {
	a := newAPITest(t)
	invoices := a.issue(a.path, a.token, `["invoices:write"]`)
	receipts := a.issue(a.path, a.token, `["receipts:write"]`)
	customer := setupInvoiceBooks(t, a)
	bank := a.bankRecAccount(a.company.Id, 1000, "1000", "Chequing", "asset", "bank", "debit", "")
	undeposited := a.bankRecAccount(a.company.Id, 1200, "1200", "Undeposited", "asset", "undeposited_funds", "debit", "")
	contactID := int64(customer.GetInt("public_id"))

	invoice := readData[invoiceResource](t, a.request(http.MethodPost, "/api/v1/invoices", invoices.Plaintext, "", invoiceBody("INV-KEY", int(contactID), true), http.StatusCreated))
	dup := a.request(http.MethodPost, "/api/v1/invoices", invoices.Plaintext, "", invoiceBody("INV-KEY", int(contactID), false), http.StatusUnprocessableEntity)
	assertFieldError(t, dup.Body.Bytes(), "invoice_no")

	draft := readData[invoiceResource](t, a.request(http.MethodPost, "/api/v1/invoices", invoices.Plaintext, "", invoiceBody("INV-KEY-2", int(contactID), false), http.StatusCreated))
	credit := a.request(http.MethodPatch, "/api/v1/invoices/"+itoa(draft.ID), invoices.Plaintext, "",
		`{"contact_id":`+itoa(contactID)+`,"invoice_date":"2026-05-01","due_date":"2026-05-31","lines":[{"account_id":4000,"quantity":"1","unit_price_cents":1000},{"account_id":4000,"quantity":"1","unit_price_cents":-1500}]}`,
		http.StatusUnprocessableEntity)
	assertFieldError(t, credit.Body.Bytes(), "lines")
	applicationBody := func(invoiceID int64, post bool) string {
		flag := "false"
		if post {
			flag = "true"
		}
		return `{"post":` + flag + `,"contact_id":` + itoa(contactID) + `,"receipt_date":"2026-05-02","deposit_to_account_id":1000,"amount_cents":30000,"applications":[{"invoice_id":` + itoa(invoiceID) + `,"amount_cents":25000}]}`
	}
	draftApplication := a.request(http.MethodPost, "/api/v1/receipts", receipts.Plaintext, "", applicationBody(draft.ID, false), http.StatusUnprocessableEntity)
	assertFieldError(t, draftApplication.Body.Bytes(), "applications.0.invoice_id")

	overpay := readData[receiptResource](t, a.request(http.MethodPost, "/api/v1/receipts", receipts.Plaintext, "",
		`{"post":true,"contact_id":`+itoa(contactID)+`,"receipt_no":"RCPT-TAKEN","receipt_date":"2026-05-02","deposit_to_account_id":`+itoa(int64(bank.GetInt("public_id")))+`,"amount_cents":30000,"applications":[{"invoice_id":`+itoa(invoice.ID)+`,"amount_cents":25000}]}`,
		http.StatusCreated))
	paidApplication := a.request(http.MethodPost, "/api/v1/receipts", receipts.Plaintext, "", applicationBody(invoice.ID, false), http.StatusUnprocessableEntity)
	assertFieldError(t, paidApplication.Body.Bytes(), "applications.0.invoice_id")
	a.request(http.MethodPatch, "/api/v1/receipts/"+itoa(overpay.ID), receipts.Plaintext, "", applicationBody(invoice.ID, false), http.StatusOK)
	refundURL := "/api/v1/invoices/" + itoa(invoice.ID) + "/refund"
	refund := func(extra string) string {
		return `{"refunded_receipt_id":` + itoa(overpay.ID) + `,"refund_date":"2026-05-03","deposit_to_account_id":` + itoa(int64(undeposited.GetInt("public_id"))) + `,` + extra + `}`
	}
	tooMuch := a.request(http.MethodPost, refundURL, invoices.Plaintext, "", refund(`"amount_cents":5001`), http.StatusUnprocessableEntity)
	assertFieldError(t, tooMuch.Body.Bytes(), "amount_cents")
	taken := a.request(http.MethodPost, refundURL, invoices.Plaintext, "", refund(`"amount_cents":100,"receipt_no":"RCPT-TAKEN"`), http.StatusUnprocessableEntity)
	assertFieldError(t, taken.Body.Bytes(), "receipt_no")
	long := a.request(http.MethodPost, refundURL, invoices.Plaintext, "", refund(`"amount_cents":100,"receipt_no":"`+strings.Repeat("R", 51)+`"`), http.StatusUnprocessableEntity)
	assertFieldError(t, long.Body.Bytes(), "receipt_no")
	early := a.request(http.MethodPost, refundURL, invoices.Plaintext, "",
		`{"refunded_receipt_id":`+itoa(overpay.ID)+`,"refund_date":"2026-05-01","amount_cents":100,"deposit_to_account_id":`+itoa(int64(undeposited.GetInt("public_id")))+`}`,
		http.StatusUnprocessableEntity)
	assertFieldError(t, early.Body.Bytes(), "refund_date")
}
