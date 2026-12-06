package postingtest

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/apis"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/editlock"
	"github.com/compdani/lineledger/internal/ledger"
	"github.com/compdani/lineledger/internal/web"
)

func TestInvoiceDetailApplicationsAndRefund(t *testing.T) {
	env := newBankRecTestEnv(t)
	env.insertAccount(env.company, 982001, "1000", "Chequing", "asset", "bank", "debit", "")
	env.insertAccount(env.company, 982002, "1100", "Undeposited Funds", "asset", "undeposited_funds", "debit", "")
	ar := env.insertAccount(env.company, 982003, "1200", "Accounts Receivable", "asset", "accounts_receivable", "debit", "")
	ar.Set("is_system", true)
	if err := env.app.Save(ar); err != nil {
		t.Fatal(err)
	}
	env.insertAccount(env.company, 982004, "4000", "Sales", "income", "income", "credit", "")
	env.saveRecord(ledger.CollectionContacts, map[string]any{
		"public_id": 982010, "company": env.company.Id, "display_name": "Northwind Customer",
		"is_customer": true, "is_active": true, "deleted_at": "",
	})
	env.saveRecord(ledger.CollectionContacts, map[string]any{
		"public_id": 982011, "company": env.company.Id, "display_name": "Sam Rep",
		"is_employee": true, "is_active": true, "deleted_at": "",
	})
	env.saveRecord("payment_terms", map[string]any{
		"public_id": 982020, "company": env.company.Id, "name": "Net 30", "days": 30, "is_active": true,
	})
	env.saveRecord("payment_methods", map[string]any{
		"public_id": 982030, "company": env.company.Id, "name": "Visa", "is_active": true, "is_card": true,
	})

	r, err := apis.NewRouter(env.app)
	if err != nil {
		t.Fatal(err)
	}
	web.RegisterSubledgerDocumentRoutes(r, env.policy, env.service)
	web.RegisterSalesDocumentOptionsRoutes(r, env.policy)
	env.mux, err = r.BuildMux()
	if err != nil {
		t.Fatal(err)
	}
	const base = web.APIPrefix + "/companies/juniper-co"
	owner := env.ownerTok
	_, vendorsTok := env.createStaffMember(env.company, "Victor Vendor", "victor-sales@example.test", auth.RoleCustom, []string{string(auth.SectionVendors)})

	options := env.doJSON(http.MethodGet, base+"/invoices/options", "", owner, http.StatusOK)
	if !strings.Contains(options.Body.String(), `"next_invoice_number":"INV-000001"`) ||
		!strings.Contains(options.Body.String(), `"Net 30"`) ||
		!strings.Contains(options.Body.String(), `"email_default_message":"Please find your invoice attached. You can view and pay it online using the button below."`) {
		t.Fatalf("invoice options = %s", options.Body)
	}
	env.doJSON(http.MethodGet, base+"/invoices/options", "", vendorsTok, http.StatusForbidden)
	billOptions := env.doJSON(http.MethodGet, base+"/bills/options", "", env.ownerTok, http.StatusOK)
	if !strings.Contains(billOptions.Body.String(), `"Visa"`) {
		t.Fatalf("bill options = %s", billOptions.Body)
	}

	invRes := env.doJSON(http.MethodPost, base+"/invoices",
		`{"contact_id":982010,"sales_rep_id":982011,"terms_id":982020,"invoice_no":"INV-DETAIL-1","invoice_date":"2026-08-01","due_date":"2026-08-31","memo":"Work","lines":[{"account_id":982004,"description":"Consulting","quantity":"1","unit_price_cents":10000}]}`,
		owner, http.StatusCreated)
	var invoice ledger.InvoiceResult
	if err := json.Unmarshal(invRes.Body.Bytes(), &invoice); err != nil {
		t.Fatal(err)
	}
	if invoice.SalesRepID != 982011 || invoice.TermsID != 982020 {
		t.Fatalf("invoice did not keep sales rep/terms: %s", invRes.Body)
	}
	env.doJSON(http.MethodPost, base+"/invoices/"+strconv.FormatInt(invoice.ID, 10)+"/actions/post", "", owner, http.StatusOK)

	// Receipt overpays the invoice by 2,000.
	recRes := env.doJSON(http.MethodPost, base+"/customer-receipts",
		`{"contact_id":982010,"receipt_date":"2026-08-05","deposit_to_account_id":982002,"payment_method_id":982030,"reference":"CARD-1","amount_cents":12000,"applications":[{"invoice_id":`+strconv.FormatInt(invoice.ID, 10)+`,"amount_cents":10000}]}`,
		owner, http.StatusCreated)
	var receipt ledger.CustomerReceiptResult
	if err := json.Unmarshal(recRes.Body.Bytes(), &receipt); err != nil {
		t.Fatal(err)
	}
	if receipt.PaymentMethodID != 982030 || receipt.UnappliedCents != 2000 {
		t.Fatalf("receipt projection = %+v", receipt)
	}
	env.doJSON(http.MethodPost, base+"/customer-receipts/"+strconv.FormatInt(receipt.ID, 10)+"/actions/post", "", owner, http.StatusOK)

	detailRes := env.doJSON(http.MethodGet, base+"/invoices/"+strconv.FormatInt(invoice.ID, 10), "", owner, http.StatusOK)
	var detail struct {
		ledger.InvoiceResult
		ContactName  string `json:"contact_name"`
		SalesRepName string `json:"sales_rep_name"`
		TermsName    string `json:"terms_name"`
		Payments     []struct {
			ReceiptNo   string `json:"receipt_no"`
			AmountCents int64  `json:"amount_cents"`
		} `json:"payments"`
		Overpayments []struct {
			ReceiptNo      string `json:"receipt_no"`
			RemainingCents int64  `json:"remaining_cents"`
		} `json:"overpayments"`
	}
	if err := json.Unmarshal(detailRes.Body.Bytes(), &detail); err != nil {
		t.Fatal(err)
	}
	if detail.ContactName != "Northwind Customer" || detail.SalesRepName != "Sam Rep" || detail.TermsName != "Net 30" {
		t.Fatalf("invoice detail names = %s", detailRes.Body)
	}
	if detail.Status != "paid" || len(detail.Payments) != 1 || detail.Payments[0].AmountCents != 10000 {
		t.Fatalf("invoice payments = %s", detailRes.Body)
	}
	if len(detail.Overpayments) != 1 || detail.Overpayments[0].RemainingCents != 2000 {
		t.Fatalf("invoice overpayments = %s", detailRes.Body)
	}

	// Vendor members cannot open an invoice detail; the invoice section wins.
	env.doJSON(http.MethodGet, base+"/invoices/"+strconv.FormatInt(invoice.ID, 10), "", vendorsTok, http.StatusForbidden)

	// Refund the 2,000 overpayment by card from the invoice.
	refundRes := env.doJSON(http.MethodPost, base+"/invoices/"+strconv.FormatInt(invoice.ID, 10)+"/actions/refund",
		`{"method":"card","amount_cents":2000,"refund_date":"2026-08-06","deposit_to_account_id":982002,"payment_method_id":982030,"refunded_receipt_id":`+strconv.FormatInt(receipt.ID, 10)+`}`,
		owner, http.StatusOK)
	var refund ledger.CustomerRefundResult
	if err := json.Unmarshal(refundRes.Body.Bytes(), &refund); err != nil {
		t.Fatal(err)
	}
	if refund.Kind != "card" || refund.Receipt.AmountCents != -2000 {
		t.Fatalf("card refund = %s", refundRes.Body)
	}
	afterRes := env.doJSON(http.MethodGet, base+"/invoices/"+strconv.FormatInt(invoice.ID, 10), "", owner, http.StatusOK)
	if err := json.Unmarshal(afterRes.Body.Bytes(), &detail); err != nil {
		t.Fatal(err)
	}
	if len(detail.Overpayments) != 0 {
		t.Fatalf("refunded invoice still shows overpayments: %s", afterRes.Body)
	}
	receiptDetail := env.doJSON(http.MethodGet, base+"/customer-receipts/"+strconv.FormatInt(receipt.ID, 10), "", owner, http.StatusOK)
	if !strings.Contains(receiptDetail.Body.String(), `"refunded_cents":2000`) ||
		!strings.Contains(receiptDetail.Body.String(), `"kind":"card"`) ||
		!strings.Contains(receiptDetail.Body.String(), `"invoice_no":"INV-DETAIL-1"`) {
		t.Fatalf("receipt detail did not show the refund/application: %s", receiptDetail.Body)
	}
	receiptList := env.doJSON(http.MethodGet, base+"/customer-receipts?q=Northwind", "", owner, http.StatusOK)
	if !strings.Contains(receiptList.Body.String(), `"payment_method":"Visa"`) {
		t.Fatalf("receipt list did not include the payment method: %s", receiptList.Body)
	}
}

func TestReceiptReallocationAndCreditMemoRefund(t *testing.T) {
	env := newBankRecTestEnv(t)
	env.insertAccount(env.company, 983001, "1000", "Chequing", "asset", "bank", "debit", "")
	env.insertAccount(env.company, 983002, "1100", "Undeposited Funds", "asset", "undeposited_funds", "debit", "")
	ar := env.insertAccount(env.company, 983003, "1200", "Accounts Receivable", "asset", "accounts_receivable", "debit", "")
	ar.Set("is_system", true)
	if err := env.app.Save(ar); err != nil {
		t.Fatal(err)
	}
	env.insertAccount(env.company, 983004, "4000", "Sales", "income", "income", "credit", "")
	env.saveRecord(ledger.CollectionContacts, map[string]any{
		"public_id": 983010, "company": env.company.Id, "display_name": "Reallocate Customer",
		"is_customer": true, "is_active": true, "deleted_at": "",
	})
	r, err := apis.NewRouter(env.app)
	if err != nil {
		t.Fatal(err)
	}
	web.RegisterSubledgerDocumentRoutes(r, env.policy, env.service)
	env.mux, err = r.BuildMux()
	if err != nil {
		t.Fatal(err)
	}
	const base = web.APIPrefix + "/companies/juniper-co"
	owner := env.ownerTok

	createInvoice := func(no string) int64 {
		res := env.doJSON(http.MethodPost, base+"/invoices",
			`{"contact_id":983010,"invoice_no":"`+no+`","invoice_date":"2026-09-01","due_date":"2026-09-30","lines":[{"account_id":983004,"description":"Work","quantity":"1","unit_price_cents":5000}]}`,
			owner, http.StatusCreated)
		var inv ledger.InvoiceResult
		if err := json.Unmarshal(res.Body.Bytes(), &inv); err != nil {
			t.Fatal(err)
		}
		env.doJSON(http.MethodPost, base+"/invoices/"+strconv.FormatInt(inv.ID, 10)+"/actions/post", "", owner, http.StatusOK)
		return inv.ID
	}
	first := createInvoice("INV-REALLOC-1")
	second := createInvoice("INV-REALLOC-2")

	recRes := env.doJSON(http.MethodPost, base+"/customer-receipts",
		`{"contact_id":983010,"receipt_date":"2026-09-05","deposit_to_account_id":983002,"amount_cents":6000,"applications":[{"invoice_id":`+strconv.FormatInt(first, 10)+`,"amount_cents":5000},{"invoice_id":`+strconv.FormatInt(second, 10)+`,"amount_cents":1000}]}`,
		owner, http.StatusCreated)
	var receipt ledger.CustomerReceiptResult
	if err := json.Unmarshal(recRes.Body.Bytes(), &receipt); err != nil {
		t.Fatal(err)
	}
	env.doJSON(http.MethodPost, base+"/customer-receipts/"+strconv.FormatInt(receipt.ID, 10)+"/actions/post", "", owner, http.StatusOK)

	// Reallocate: 3,000 to each invoice and repost the receipt in place.
	update := env.doJSON(http.MethodPut, base+"/customer-receipts/"+strconv.FormatInt(receipt.ID, 10),
		`{"contact_id":983010,"receipt_no":"`+receipt.ReceiptNo+`","receipt_date":"2026-09-05","deposit_to_account_id":983002,"amount_cents":6000,"applications":[{"invoice_id":`+strconv.FormatInt(first, 10)+`,"amount_cents":3000},{"invoice_id":`+strconv.FormatInt(second, 10)+`,"amount_cents":3000}]}`,
		owner, http.StatusOK)
	var updated ledger.CustomerReceiptResult
	if err := json.Unmarshal(update.Body.Bytes(), &updated); err != nil {
		t.Fatal(err)
	}
	if len(updated.Applications) != 2 || updated.Applications[0].InvoiceNo == "" {
		t.Fatalf("receipt applications lack invoice numbers: %s", update.Body)
	}
	for _, id := range []int64{first, second} {
		res := env.doJSON(http.MethodGet, base+"/invoices/"+strconv.FormatInt(id, 10), "", owner, http.StatusOK)
		var inv ledger.InvoiceResult
		if err := json.Unmarshal(res.Body.Bytes(), &inv); err != nil {
			t.Fatal(err)
		}
		if inv.AmountPaidCents != 3000 || inv.Status != "partial" {
			t.Fatalf("invoice %d after reallocation = %s", id, res.Body)
		}
	}

	// Credit memo detail, then a cheque refund of 1,000.
	cmRes := env.doJSON(http.MethodPost, base+"/credit-memos",
		`{"contact_id":983010,"credit_memo_no":"CM-DETAIL-1","credit_memo_date":"2026-09-10","memo":"Credit","lines":[{"account_id":983004,"description":"Return","quantity":"1","unit_price_cents":2500}]}`,
		owner, http.StatusCreated)
	var memo ledger.CreditMemoResult
	if err := json.Unmarshal(cmRes.Body.Bytes(), &memo); err != nil {
		t.Fatal(err)
	}
	env.doJSON(http.MethodPost, base+"/credit-memos/"+strconv.FormatInt(memo.ID, 10)+"/actions/post", "", owner, http.StatusOK)
	cmDetail := env.doJSON(http.MethodGet, base+"/credit-memos/"+strconv.FormatInt(memo.ID, 10), "", owner, http.StatusOK)
	if !strings.Contains(cmDetail.Body.String(), `"contact_name":"Reallocate Customer"`) ||
		!strings.Contains(cmDetail.Body.String(), `"refunded_cents":0`) {
		t.Fatalf("credit memo detail = %s", cmDetail.Body)
	}
	refund := env.doJSON(http.MethodPost, base+"/credit-memos/"+strconv.FormatInt(memo.ID, 10)+"/actions/refund",
		`{"method":"cheque","amount_cents":1000,"refund_date":"2026-09-11","bank_account_id":983001}`,
		owner, http.StatusOK)
	var refundResult ledger.CustomerRefundResult
	if err := json.Unmarshal(refund.Body.Bytes(), &refundResult); err != nil {
		t.Fatal(err)
	}
	if refundResult.Kind != "cheque" || refundResult.ChequeID == 0 || refundResult.ChequeNo == "" {
		t.Fatalf("cheque refund = %s", refund.Body)
	}
	after := env.doJSON(http.MethodGet, base+"/credit-memos/"+strconv.FormatInt(memo.ID, 10), "", owner, http.StatusOK)
	if !strings.Contains(after.Body.String(), `"refunded_cents":1000`) ||
		!strings.Contains(after.Body.String(), `"kind":"cheque"`) {
		t.Fatalf("credit memo refund projection = %s", after.Body)
	}
}

func TestInvoiceEditorLeaseAndConflict(t *testing.T) {
	env := newBankRecTestEnv(t)
	ar := env.insertAccount(env.company, 984001, "1200", "Accounts Receivable", "asset", "accounts_receivable", "debit", "")
	ar.Set("is_system", true)
	if err := env.app.Save(ar); err != nil {
		t.Fatal(err)
	}
	env.insertAccount(env.company, 984002, "4000", "Sales", "income", "income", "credit", "")
	env.saveRecord(ledger.CollectionContacts, map[string]any{
		"public_id": 984010, "company": env.company.Id, "display_name": "Lease Customer",
		"is_customer": true, "is_active": true, "deleted_at": "",
	})
	r, err := apis.NewRouter(env.app)
	if err != nil {
		t.Fatal(err)
	}
	web.RegisterSubledgerDocumentRoutes(r, env.policy, env.service)
	env.mux, err = r.BuildMux()
	if err != nil {
		t.Fatal(err)
	}
	const base = web.APIPrefix + "/companies/juniper-co"
	res := env.doJSON(http.MethodPost, base+"/invoices",
		`{"contact_id":984010,"invoice_no":"INV-LEASE-1","invoice_date":"2026-10-01","due_date":"2026-10-31","lines":[{"account_id":984002,"description":"Work","quantity":"1","unit_price_cents":4000}]}`,
		env.ownerTok, http.StatusCreated)
	var invoice ledger.InvoiceResult
	if err := json.Unmarshal(res.Body.Bytes(), &invoice); err != nil {
		t.Fatal(err)
	}
	record, err := env.app.FindFirstRecordByFilter(ledger.CollectionInvoices,
		"company = {:company} && public_id = {:id}", dbx.Params{"company": env.company.Id, "id": invoice.ID})
	if err != nil {
		t.Fatal(err)
	}
	colleague, _ := env.createStaffMember(env.company, "Colleague Editor", "colleague-lease@example.test", auth.RoleOwner, nil)
	held, err := editlock.New(nil, nil).Acquire(env.app, colleague.Id, env.company.Id, editlock.ResourceInvoices, record.Id, false)
	if err != nil || !held.Acquired {
		t.Fatalf("acquire = %+v, %v", held, err)
	}
	path := base + "/invoices/" + strconv.FormatInt(invoice.ID, 10)
	env.doJSON(http.MethodPut, path,
		`{"contact_id":984010,"invoice_no":"INV-LEASE-1","invoice_date":"2026-10-01","due_date":"2026-10-31","lines":[{"account_id":984002,"description":"Changed","quantity":"1","unit_price_cents":4000}]}`,
		env.ownerTok, http.StatusLocked)
	env.doJSON(http.MethodPost, path+"/actions/post", "", env.ownerTok, http.StatusLocked)

	if err := editlock.New(nil, nil).Release(env.app, colleague.Id, held.Token); err != nil {
		t.Fatal(err)
	}
	own, err := editlock.New(nil, nil).Acquire(env.app, env.owner.Id, env.company.Id, editlock.ResourceInvoices, record.Id, false)
	if err != nil || !own.Acquired {
		t.Fatalf("owner acquire = %+v, %v", own, err)
	}

	// A stale version is a 409, not a silent overwrite.
	req := func(method, url, body string, leaseToken, leaseVersion string) *httptest.ResponseRecorder {
		t.Helper()
		request := httptest.NewRequest(method, url, strings.NewReader(body))
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("Authorization", "Bearer "+env.ownerTok)
		request.Header.Set("X-Edit-Lock-Token", leaseToken)
		request.Header.Set("X-Edit-Lock-Version", leaseVersion)
		recorder := httptest.NewRecorder()
		env.mux.ServeHTTP(recorder, request)
		return recorder
	}
	if recorder := req(http.MethodPut, path,
		`{"contact_id":984010,"invoice_no":"INV-LEASE-1","invoice_date":"2026-10-01","due_date":"2026-10-31","lines":[{"account_id":984002,"description":"Changed","quantity":"1","unit_price_cents":4000}]}`,
		own.Token, "stale-version"); recorder.Code != http.StatusConflict {
		t.Fatalf("stale version status=%d, want 409; body=%s", recorder.Code, recorder.Body)
	}
	if recorder := req(http.MethodPost, path+"/actions/post", "", own.Token, own.Version); recorder.Code != http.StatusOK {
		t.Fatalf("post with own lease status=%d, want 200; body=%s", recorder.Code, recorder.Body)
	}
}
